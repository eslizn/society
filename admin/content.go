package admin

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/storage"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/connectors"
	"app/i18n"
	"app/models"
)

type mediaAssetView struct {
	ID           int64  `json:"id"`
	OriginalName string `json:"original_name"`
	MimeType     string `json:"mime_type"`
	MediaKind    string `json:"media_kind"`
	SizeBytes    int64  `json:"size_bytes"`
	SHA256       string `json:"sha256"`
	FileURL      string `json:"file_url"`
	CreatedAt    string `json:"created_at"`
}

type contentPublicationView struct {
	ID            int64   `json:"id"`
	AccountID     int64   `json:"account_id"`
	AccountLabel  string  `json:"account_label"`
	Platform      string  `json:"platform"`
	PlatformLabel string  `json:"platform_label"`
	TargetID      *int64  `json:"target_id"`
	TargetLabel   string  `json:"target_label"`
	PublishMode   string  `json:"publish_mode"`
	Status        string  `json:"status"`
	RemotePostID  string  `json:"remote_post_id,omitempty"`
	RemoteURL     string  `json:"remote_url,omitempty"`
	ErrorMessage  *string `json:"error_message,omitempty"`
	ScheduledAt   string  `json:"scheduled_at,omitempty"`
	PublishedAt   string  `json:"published_at,omitempty"`
}

type contentItemView struct {
	ID            int64                    `json:"id"`
	Title         string                   `json:"title"`
	Summary       string                   `json:"summary"`
	BodyMarkdown  string                   `json:"body_markdown"`
	Tags          []string                 `json:"tags"`
	CoverAssetID  *int64                   `json:"cover_asset_id"`
	CoverURL      string                   `json:"cover_url,omitempty"`
	MediaAssetIDs []int64                  `json:"media_asset_ids"`
	Status        string                   `json:"status"`
	Publications  []contentPublicationView `json:"publications"`
	CreatedAt     string                   `json:"created_at"`
	UpdatedAt     string                   `json:"updated_at"`
}

func contentHubProps(r *web.Request) (string, inertia.Props, error) {
	user := models.CurrentUser(r)
	if user == nil {
		return "", nil, errors.New("unauthenticated")
	}

	mediaRows, err := model.Query[models.MediaAsset]().
		WhereEq("owner_user_id", user.ID).
		OrderByDesc("id").
		Get(r)
	if err != nil {
		return "", nil, err
	}

	mediaURLByID := make(map[int64]string, len(mediaRows))
	mediaViews := make([]mediaAssetView, 0, len(mediaRows))
	for _, m := range mediaRows {
		fileURL := "/media/" + strconv.FormatInt(m.ID, 10) + "/file"
		mediaURLByID[m.ID] = fileURL
		mediaViews = append(mediaViews, mediaAssetView{
			ID:           m.ID,
			OriginalName: m.OriginalName,
			MimeType:     m.MimeType,
			MediaKind:    m.MediaKind,
			SizeBytes:    m.SizeBytes,
			SHA256:       m.SHA256,
			FileURL:      fileURL,
			CreatedAt:    m.CreatedAt.UTC().Format("2006-01-02 15:04"),
		})
	}

	itemRows, err := model.Query[models.ContentItem]().
		WhereEq("owner_user_id", user.ID).
		OrderByDesc("id").
		Get(r)
	if err != nil {
		return "", nil, err
	}

	accountRows, err := model.Query[models.Account]().
		WhereEq("owner_user_id", user.ID).
		Get(r)
	if err != nil {
		return "", nil, err
	}
	accountMap := make(map[int64]models.Account, len(accountRows))
	accountIDs := make([]int64, 0, len(accountRows))
	for _, acc := range accountRows {
		accountMap[acc.ID] = acc
		accountIDs = append(accountIDs, acc.ID)
	}

	targetMap := map[int64]models.AccountTarget{}
	if len(accountIDs) > 0 {
		targetRows, err := model.Query[models.AccountTarget]().
			WhereIn("account_id", accountIDs).
			Get(r)
		if err != nil {
			return "", nil, err
		}
		for _, t := range targetRows {
			targetMap[t.ID] = t
		}
	}

	pubsByItem := map[int64][]contentPublicationView{}
	if len(itemRows) > 0 {
		itemIDs := make([]int64, 0, len(itemRows))
		for _, item := range itemRows {
			itemIDs = append(itemIDs, item.ID)
		}
		pubRows, err := model.Query[models.ContentPublication]().
			WhereIn("content_item_id", itemIDs).
			OrderByDesc("id").
			Get(r)
		if err != nil {
			return "", nil, err
		}
		for _, pub := range pubRows {
			accLabel := "#" + strconv.FormatInt(pub.AccountID, 10)
			platform := pub.Platform
			if acc, ok := accountMap[pub.AccountID]; ok {
				accLabel = acc.Label()
				if platform == "" {
					platform = acc.EffectivePlatform()
				}
			}
			targetLabel := ""
			if pub.TargetID != nil {
				if t, ok := targetMap[*pub.TargetID]; ok {
					targetLabel = t.Label()
				}
			}
			var schedStr, pubStr string
			if pub.ScheduledAt != nil {
				schedStr = pub.ScheduledAt.UTC().Format("2006-01-02 15:04")
			}
			if pub.PublishedAt != nil {
				pubStr = pub.PublishedAt.UTC().Format("2006-01-02 15:04")
			}
			pubsByItem[pub.ContentItemID] = append(pubsByItem[pub.ContentItemID], contentPublicationView{
				ID:            pub.ID,
				AccountID:     pub.AccountID,
				AccountLabel:  accLabel,
				Platform:      platform,
				PlatformLabel: i18n.Text(r, connectors.PlatformLabel(platform)),
				TargetID:      pub.TargetID,
				TargetLabel:   targetLabel,
				PublishMode:   pub.PublishMode,
				Status:        pub.Status,
				RemotePostID:  pub.RemotePostID,
				RemoteURL:     pub.RemoteURL,
				ErrorMessage:  pub.ErrorMessage,
				ScheduledAt:   schedStr,
				PublishedAt:   pubStr,
			})
		}
	}

	itemViews := make([]contentItemView, 0, len(itemRows))
	for _, item := range itemRows {
		coverURL := ""
		if item.CoverAssetID != nil {
			coverURL = mediaURLByID[*item.CoverAssetID]
		}
		pubs := pubsByItem[item.ID]
		if pubs == nil {
			pubs = []contentPublicationView{}
		}
		itemViews = append(itemViews, contentItemView{
			ID:            item.ID,
			Title:         item.Title,
			Summary:       item.Summary,
			BodyMarkdown:  item.BodyMarkdown,
			Tags:          item.Tags(),
			CoverAssetID:  item.CoverAssetID,
			CoverURL:      coverURL,
			MediaAssetIDs: item.MediaAssetIDs(),
			Status:        item.Status,
			Publications:  pubs,
			CreatedAt:     item.CreatedAt.UTC().Format("2006-01-02 15:04"),
			UpdatedAt:     item.UpdatedAt.UTC().Format("2006-01-02 15:04"),
		})
	}

	destinations, err := actions.ListPublishDestinations(r, user.ID)
	if err != nil {
		return "", nil, err
	}

	return "Panel/ContentHub", inertia.Props{
		"items":         itemViews,
		"media":         mediaViews,
		"destinations":  destinations,
		"max_upload_mb": actions.MaxMediaUploadBytes >> 20,
	}, nil
}

type uploadMediaForm struct {
	File *web.Upload `json:"file"`
}

func (f *uploadMediaForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.File, rule.Required, rule.Max(actions.MaxMediaUploadBytes>>10)),
	)
}

func uploadMediaAsset(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	form, err := r.Validate[uploadMediaForm]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := actions.StoreMediaUpload(r, user.ID, form.File); err != nil {
		return backError(r, "/content", i18n.Text(r, "Upload failed"), err.Error())
	}

	return backWith(r, "/content", i18n.Text(r, "Media asset uploaded"))
}

func serveMediaFile(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	assetID, err := strconv.ParseInt(r.PathValue("asset"), 10, 64)
	if err != nil || assetID <= 0 {
		return web.Abort(http.StatusNotFound)
	}

	asset, err := actions.FindOwnedMediaAsset(r, user.ID, assetID)
	if err != nil {
		return web.Fail(err)
	}
	if asset == nil {
		return web.Abort(http.StatusNotFound)
	}

	disk := storage.From(r)
	if asset.Disk != "" {
		disk = disk.Disk(asset.Disk)
	}

	return web.DiskFile(disk, asset.Path)
}

func deleteMediaAsset(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	assetID, err := strconv.ParseInt(r.PathValue("asset"), 10, 64)
	if err != nil || assetID <= 0 {
		return web.Abort(http.StatusNotFound)
	}

	if err := actions.DeleteMediaAsset(r, user.ID, assetID); errors.Is(err, actions.ErrMediaNotFound) {
		return web.Abort(http.StatusNotFound)
	} else if err != nil {
		return backError(r, "/content", i18n.Text(r, "Media asset not deleted"), err.Error())
	}

	return backWith(r, "/content", i18n.Text(r, "Media asset deleted"))
}

type contentItemForm struct {
	Title         string  `json:"title"`
	Summary       string  `json:"summary"`
	BodyMarkdown  string  `json:"body_markdown"`
	Tags          string  `json:"tags"`
	CoverAssetID  *int64  `json:"cover_asset_id"`
	MediaAssetIDs []int64 `json:"media_asset_ids"`
}

func (f *contentItemForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Title, rule.Required, rule.Max(255)),
	)
}

func splitTagList(raw string) []string {
	raw = strings.ReplaceAll(raw, "，", ",")
	var tags []string
	for part := range strings.SplitSeq(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			tags = append(tags, trimmed)
		}
	}

	return tags
}

func createContentItem(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	form, err := r.Validate[contentItemForm]()
	if err != nil {
		return web.Fail(err)
	}

	_, err = actions.CreateContentItem(r, user.ID, actions.ContentItemInput{
		Title:         form.Title,
		Summary:       form.Summary,
		BodyMarkdown:  form.BodyMarkdown,
		Tags:          splitTagList(form.Tags),
		CoverAssetID:  form.CoverAssetID,
		MediaAssetIDs: form.MediaAssetIDs,
	})
	if err != nil {
		return backError(r, "/content", i18n.Text(r, "Draft not saved"), err.Error())
	}

	return backWith(r, "/content", i18n.Text(r, "Draft saved"))
}

func updateContentItem(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	itemID, err := strconv.ParseInt(r.PathValue("item"), 10, 64)
	if err != nil || itemID <= 0 {
		return web.Abort(http.StatusNotFound)
	}

	form, err := r.Validate[contentItemForm]()
	if err != nil {
		return web.Fail(err)
	}

	_, err = actions.UpdateContentItem(r, user.ID, itemID, actions.ContentItemInput{
		Title:         form.Title,
		Summary:       form.Summary,
		BodyMarkdown:  form.BodyMarkdown,
		Tags:          splitTagList(form.Tags),
		CoverAssetID:  form.CoverAssetID,
		MediaAssetIDs: form.MediaAssetIDs,
	})
	if errors.Is(err, actions.ErrContentNotFound) {
		return web.Abort(http.StatusNotFound)
	}
	if err != nil {
		return backError(r, "/content", i18n.Text(r, "Draft not updated"), err.Error())
	}

	return backWith(r, "/content", i18n.Text(r, "Draft updated"))
}

func deleteContentItem(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	itemID, err := strconv.ParseInt(r.PathValue("item"), 10, 64)
	if err != nil || itemID <= 0 {
		return web.Abort(http.StatusNotFound)
	}

	if err := actions.DeleteContentItem(r, user.ID, itemID); errors.Is(err, actions.ErrContentNotFound) {
		return web.Abort(http.StatusNotFound)
	} else if err != nil {
		return backError(r, "/content", i18n.Text(r, "Draft not deleted"), err.Error())
	}

	return backWith(r, "/content", i18n.Text(r, "Draft deleted"))
}

type publishDestinationPayload struct {
	AccountID   int64  `json:"account_id"`
	TargetID    *int64 `json:"target_id"`
	PublishMode string `json:"publish_mode"`
}

type publishContentForm struct {
	Destinations []publishDestinationPayload `json:"destinations"`
	ScheduledAt  string                      `json:"scheduled_at"`
}

func publishContentItem(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	itemID, err := strconv.ParseInt(r.PathValue("item"), 10, 64)
	if err != nil || itemID <= 0 {
		return web.Abort(http.StatusNotFound)
	}

	form, err := r.Bind[publishContentForm]()
	if err != nil {
		return web.Fail(err)
	}
	if len(form.Destinations) == 0 {
		return backError(r, "/content", i18n.Text(r, "Distribution not queued"), i18n.Text(r, "Select at least one destination account or target."))
	}

	var scheduledAt *time.Time
	if raw := strings.TrimSpace(form.ScheduledAt); raw != "" {
		parsed, parseErr := parseScheduleTime(raw)
		if parseErr != nil {
			return backError(r, "/content", i18n.Text(r, "Distribution not queued"), i18n.Text(r, "Invalid scheduled timestamp format."))
		}
		scheduledAt = &parsed
	}

	inputs := make([]actions.PublishDestinationInput, 0, len(form.Destinations))
	for _, d := range form.Destinations {
		inputs = append(inputs, actions.PublishDestinationInput{
			AccountID:   d.AccountID,
			TargetID:    d.TargetID,
			PublishMode: d.PublishMode,
			ScheduledAt: scheduledAt,
		})
	}

	pubs, err := actions.PublishContentItem(r, user.ID, itemID, inputs)
	if errors.Is(err, actions.ErrContentNotFound) {
		return web.Abort(http.StatusNotFound)
	}
	if err != nil {
		return backError(r, "/content", i18n.Text(r, "Distribution not queued"), err.Error())
	}

	if scheduledAt != nil {
		return backWith(r, "/content", i18n.Format(r, "Scheduled %d publication(s)", len(pubs)))
	}

	return backWith(r, "/content", i18n.Format(r, "Queued %d publication(s) for delivery", len(pubs)))
}

func parseScheduleTime(raw string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), nil
		}
	}

	return time.Time{}, errors.New("invalid schedule time")
}

func retryPublication(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	pubID, err := strconv.ParseInt(r.PathValue("publication"), 10, 64)
	if err != nil || pubID <= 0 {
		return web.Abort(http.StatusNotFound)
	}

	if _, err := actions.RetryPublication(r, user.ID, pubID); errors.Is(err, actions.ErrPublicationNotFound) {
		return web.Abort(http.StatusNotFound)
	} else if err != nil {
		return backError(r, "/content", i18n.Text(r, "Retry failed"), err.Error())
	}

	return backWith(r, "/content", i18n.Text(r, "Publication re-queued"))
}
