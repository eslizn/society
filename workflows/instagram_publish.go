package workflows

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/model"
	"go.laravel.com/workflow"

	"app/models"
	"app/services"
)

const (
	defaultIGPollDelaySec = 5
	defaultIGMaxPolls     = 12
)

// InstagramMediaSpec describes one media item signed for Instagram container ingestion.
type InstagramMediaSpec struct {
	AssetID   int64  `json:"asset_id"`
	MediaKind string `json:"media_kind"` // "image" | "video"
	URL       string `json:"url"`
}

// InstagramPublishResult is stored as the durable output of an InstagramPublish workflow run.
type InstagramPublishResult struct {
	ContainerID  string `json:"container_id"`
	RemotePostID string `json:"remote_post_id"`
	RemoteURL    string `json:"remote_url"`
}

// InstagramPublish orchestrates Instagram Graph API's multi-step asynchronous
// publishing flow: create media container(s) -> poll transcoding status across
// durable sleeps -> call media_publish -> synchronize ContentPublication status.
type InstagramPublish struct {
	AccountID     int64                `json:"account_id"`
	PublicationID int64                `json:"publication_id"`
	Caption       string               `json:"caption"`
	Media         []InstagramMediaSpec `json:"media"`
	PollDelaySec  int                  `json:"poll_delay_sec,omitempty"`
	MaxPolls      int                  `json:"max_polls,omitempty"`
}

func (w InstagramPublish) Handle(run *workflow.Run) (InstagramPublishResult, error) {
	pollDelay := w.PollDelaySec
	if pollDelay <= 0 {
		pollDelay = defaultIGPollDelaySec
	}
	maxPolls := w.MaxPolls
	if maxPolls <= 0 {
		maxPolls = defaultIGMaxPolls
	}

	containerID, err := run.Step("create_container", w.createContainer, workflow.Tries(3))
	if err != nil {
		_ = run.Do("mark_failed", w.markFailed(err.Error()))
		return InstagramPublishResult{}, err
	}
	run.SetAttribute("container_id", containerID)

	ready := false
	for attempt := 1; attempt <= maxPolls; attempt++ {
		statusCode, statusErr := run.Step(
			fmt.Sprintf("check_status_%d", attempt),
			w.checkContainerStatus(containerID),
			workflow.Tries(3),
		)
		if statusErr != nil {
			_ = run.Do("mark_failed", w.markFailed(statusErr.Error()))
			return InstagramPublishResult{}, statusErr
		}

		switch strings.ToUpper(strings.TrimSpace(statusCode)) {
		case "FINISHED", "PUBLISHED":
			ready = true
		case "ERROR", "EXPIRED":
			failErr := fmt.Errorf("instagram container %s ended with status %s", containerID, statusCode)
			_ = run.Do("mark_failed", w.markFailed(failErr.Error()))
			return InstagramPublishResult{}, failErr
		default:
			if attempt < maxPolls {
				if err := run.Sleep(time.Duration(pollDelay) * time.Second); err != nil {
					return InstagramPublishResult{}, err
				}
			}
		}
		if ready {
			break
		}
	}

	if !ready {
		timeoutErr := fmt.Errorf("instagram container %s did not finish processing in time", containerID)
		_ = run.Do("mark_failed", w.markFailed(timeoutErr.Error()))
		return InstagramPublishResult{}, timeoutErr
	}

	res, err := run.Step("publish_container", w.publishContainer(containerID), workflow.Tries(3))
	if err != nil {
		_ = run.Do("mark_failed", w.markFailed(err.Error()))
		return InstagramPublishResult{}, err
	}

	return res, nil
}

func (w InstagramPublish) loadAccountToken(ctx context.Context) (models.Account, string, error) {
	acc, err := model.Find[models.Account](ctx, w.AccountID)
	if err != nil {
		return models.Account{}, "", workflow.Fatal(err)
	}
	token, _ := acc.CredentialsMap()["access_token"].(string)
	token = strings.TrimSpace(token)
	if token == "" {
		token = strings.TrimSpace(acc.TokenValue())
	}
	if token == "" {
		return models.Account{}, "", workflow.Fatal(errors.New("instagram access token is missing"))
	}

	return acc, token, nil
}

func (w InstagramPublish) createContainer(ctx context.Context) (string, error) {
	if len(w.Media) == 0 {
		return "", workflow.Fatal(errors.New("instagram publish requires at least one image or video"))
	}
	acc, token, err := w.loadAccountToken(ctx)
	if err != nil {
		return "", err
	}
	igUserID := acc.EffectiveExternalID()
	client := services.From(ctx).Instagram

	if len(w.Media) == 1 {
		item := w.Media[0]
		if item.MediaKind == models.MediaKindVideo {
			return client.CreateVideoContainer(ctx, token, igUserID, item.URL, w.Caption, false)
		}

		return client.CreateImageContainer(ctx, token, igUserID, item.URL, w.Caption, false)
	}

	children := make([]string, 0, len(w.Media))
	for _, item := range w.Media {
		var childID string
		if item.MediaKind == models.MediaKindVideo {
			childID, err = client.CreateVideoContainer(ctx, token, igUserID, item.URL, "", true)
		} else {
			childID, err = client.CreateImageContainer(ctx, token, igUserID, item.URL, "", true)
		}
		if err != nil {
			return "", err
		}
		children = append(children, childID)
	}

	return client.CreateCarouselContainer(ctx, token, igUserID, children, w.Caption)
}

func (w InstagramPublish) checkContainerStatus(containerID string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		_, token, err := w.loadAccountToken(ctx)
		if err != nil {
			return "", err
		}
		status, err := services.From(ctx).Instagram.GetContainerStatus(ctx, token, containerID)
		if err != nil {
			return "", err
		}

		return status.StatusCode, nil
	}
}

func (w InstagramPublish) publishContainer(containerID string) func(context.Context) (InstagramPublishResult, error) {
	return func(ctx context.Context) (InstagramPublishResult, error) {
		acc, token, err := w.loadAccountToken(ctx)
		if err != nil {
			return InstagramPublishResult{}, err
		}
		client := services.From(ctx).Instagram
		postID, err := client.PublishContainer(ctx, token, acc.EffectiveExternalID(), containerID)
		if err != nil {
			return InstagramPublishResult{}, err
		}

		permalink, _ := client.GetMediaPermalink(ctx, token, postID)
		if strings.TrimSpace(permalink) == "" {
			permalink = "https://www.instagram.com/"
		}

		result := InstagramPublishResult{
			ContainerID:  containerID,
			RemotePostID: postID,
			RemoteURL:    permalink,
		}

		if w.PublicationID > 0 {
			w.markPublished(ctx, result)
		}

		return result, nil
	}
}

func (w InstagramPublish) markPublished(ctx context.Context, res InstagramPublishResult) {
	pub, err := model.Find[models.ContentPublication](ctx, w.PublicationID)
	if err != nil {
		return
	}
	now := date.Now(ctx)
	pub.Status = models.PublicationStatusPublished
	pub.RemotePostID = res.RemotePostID
	pub.RemoteURL = res.RemoteURL
	pub.ErrorMessage = nil
	pub.PublishedAt = &now
	_ = model.Save(ctx, &pub)
	recomputeContentStatus(ctx, pub.ContentItemID)
}

func (w InstagramPublish) markFailed(reason string) func(context.Context) error {
	return func(ctx context.Context) error {
		if w.PublicationID <= 0 {
			return nil
		}
		pub, err := model.Find[models.ContentPublication](ctx, w.PublicationID)
		if err != nil {
			return nil
		}
		pub.Status = models.PublicationStatusFailed
		pub.ErrorMessage = new(reason)
		_ = model.Save(ctx, &pub)
		recomputeContentStatus(ctx, pub.ContentItemID)

		return nil
	}
}

func recomputeContentStatus(ctx context.Context, itemID int64) {
	item, err := model.Find[models.ContentItem](ctx, itemID)
	if err != nil {
		return
	}
	pubs, err := model.Query[models.ContentPublication]().
		WhereEq("content_item_id", itemID).
		Get(ctx)
	if err != nil {
		return
	}

	next := models.ContentStatusDraft
	if len(pubs) > 0 {
		var hasActive, hasScheduled, hasSuccess bool
		for _, p := range pubs {
			switch p.Status {
			case models.PublicationStatusPending, models.PublicationStatusPublishing:
				hasActive = true
			case models.PublicationStatusScheduled:
				hasScheduled = true
			case models.PublicationStatusPublished, models.PublicationStatusDraftSaved:
				hasSuccess = true
			}
		}
		switch {
		case hasActive:
			next = models.ContentStatusPublishing
		case hasSuccess:
			next = models.ContentStatusPublished
		case hasScheduled:
			next = models.ContentStatusScheduled
		}
	}

	if item.Status != next {
		item.Status = next
		_ = model.Save(ctx, &item)
	}
}
