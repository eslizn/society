package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/capabilities"
	"app/connectors"
	"app/i18n"
	"app/models"
	"app/plugins"
	"app/services"
)

var (
	ErrContentNotFound     = errors.New("content item not found")
	ErrPublicationNotFound = errors.New("content publication not found")
)

type ContentItemInput struct {
	Title         string
	Summary       string
	BodyMarkdown  string
	Tags          []string
	CoverAssetID  *int64
	MediaAssetIDs []int64
}

type PublishDestinationInput struct {
	AccountID   int64
	TargetID    *int64
	PublishMode string
	ScheduledAt *time.Time
	Override    models.PublicationOverride
}

func CreateContentItem(ctx context.Context, ownerID int64, input ContentItemInput) (*models.ContentItem, error) {
	title := strings.TrimSpace(input.Title)
	if title == "" {
		return nil, errors.New("title is required")
	}

	coverID, mediaIDs, err := filterOwnedMediaIDs(ctx, ownerID, input.CoverAssetID, input.MediaAssetIDs)
	if err != nil {
		return nil, err
	}

	item := models.ContentItem{
		OwnerUserID:  ownerID,
		Title:        title,
		Summary:      strings.TrimSpace(input.Summary),
		BodyMarkdown: strings.TrimSpace(input.BodyMarkdown),
		CoverAssetID: coverID,
		Status:       models.ContentStatusDraft,
	}
	item.SetTags(input.Tags)
	item.SetMediaAssetIDs(mediaIDs)

	if err := model.Create(ctx, &item); err != nil {
		return nil, err
	}

	return &item, nil
}

func UpdateContentItem(ctx context.Context, ownerID, itemID int64, input ContentItemInput) (*models.ContentItem, error) {
	item, err := FindOwnedContentItem(ctx, ownerID, itemID)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, ErrContentNotFound
	}

	title := strings.TrimSpace(input.Title)
	if title == "" {
		return nil, errors.New("title is required")
	}

	coverID, mediaIDs, err := filterOwnedMediaIDs(ctx, ownerID, input.CoverAssetID, input.MediaAssetIDs)
	if err != nil {
		return nil, err
	}

	item.Title = title
	item.Summary = strings.TrimSpace(input.Summary)
	item.BodyMarkdown = strings.TrimSpace(input.BodyMarkdown)
	item.CoverAssetID = coverID
	item.SetTags(input.Tags)
	item.SetMediaAssetIDs(mediaIDs)

	if err := model.Save(ctx, item); err != nil {
		return nil, err
	}

	return item, nil
}

func DeleteContentItem(ctx context.Context, ownerID, itemID int64) error {
	item, err := FindOwnedContentItem(ctx, ownerID, itemID)
	if err != nil {
		return err
	}
	if item == nil {
		return ErrContentNotFound
	}

	return model.Delete(ctx, item)
}

func FindOwnedContentItem(ctx context.Context, ownerID, itemID int64) (*models.ContentItem, error) {
	rows, err := model.Query[models.ContentItem]().
		WhereEq("id", itemID).
		WhereEq("owner_user_id", ownerID).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}

	return &rows[0], nil
}

func filterOwnedMediaIDs(ctx context.Context, ownerID int64, coverID *int64, mediaIDs []int64) (*int64, []int64, error) {
	wanted := make([]int64, 0, len(mediaIDs)+1)
	if coverID != nil && *coverID > 0 {
		wanted = append(wanted, *coverID)
	}
	for _, id := range mediaIDs {
		if id > 0 {
			wanted = append(wanted, id)
		}
	}
	if len(wanted) == 0 {
		return nil, []int64{}, nil
	}

	rows, err := model.Query[models.MediaAsset]().
		WhereEq("owner_user_id", ownerID).
		WhereIn("id", wanted).
		Get(ctx)
	if err != nil {
		return nil, nil, err
	}
	owned := make(map[int64]bool, len(rows))
	for _, r := range rows {
		owned[r.ID] = true
	}

	var validCover *int64
	if coverID != nil && owned[*coverID] {
		validCover = new(*coverID)
	}
	validMedia := make([]int64, 0, len(mediaIDs))
	for _, id := range mediaIDs {
		if owned[id] {
			validMedia = append(validMedia, id)
		}
	}

	return validCover, validMedia, nil
}

// PublishContentItem creates ContentPublication records for each selected
// destination and enqueues immediate delivery tasks (or leaves future ones in
// scheduled state for DispatchDuePublications).
func PublishContentItem(
	ctx context.Context,
	ownerID, itemID int64,
	destinations []PublishDestinationInput,
) ([]models.ContentPublication, error) {
	item, err := FindOwnedContentItem(ctx, ownerID, itemID)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, ErrContentNotFound
	}
	if len(destinations) == 0 {
		return nil, errors.New(i18n.Text(ctx, "Select at least one destination account or target."))
	}

	now := date.Now(ctx)
	var created []models.ContentPublication

	err = db.Transaction(ctx, func(ctx context.Context) error {
		for _, dest := range destinations {
			accounts, err := model.Query[models.Account]().
				WhereEq("id", dest.AccountID).
				WhereEq("owner_user_id", ownerID).
				Get(ctx)
			if err != nil {
				return err
			}
			if len(accounts) == 0 {
				return errors.New(i18n.Text(ctx, "One of the selected accounts was not found."))
			}
			acc := accounts[0]
			if !acc.Enabled {
				return errors.New(i18n.Format(ctx, "%s is disabled. Enable the account before publishing.", acc.Label()))
			}
			if !acc.WriteEnabled {
				return errors.New(i18n.Format(ctx, "%s is in Read-only Safe Mode. Enable active sending in Settings first.", acc.Label()))
			}

			var target *models.AccountTarget
			if dest.TargetID != nil && *dest.TargetID > 0 {
				targets, err := model.Query[models.AccountTarget]().
					WhereEq("id", *dest.TargetID).
					WhereEq("account_id", acc.ID).
					Get(ctx)
				if err != nil {
					return err
				}
				if len(targets) == 0 {
					return errors.New(i18n.Text(ctx, "One of the selected targets was not found."))
				}
				if !targets[0].Managed || !targets[0].IsActiveMembership() {
					return errors.New(i18n.Format(ctx, "Target %s is not managed.", targets[0].Label()))
				}
				target = &targets[0]
			} else if acc.IsTelegram() {
				return errors.New(i18n.Format(ctx, "Select a managed channel or group target for %s.", acc.Label()))
			}

			capCtx, err := capabilities.LoadContext(ctx, acc, target)
			if err != nil {
				return err
			}

			pubCfg := loadCrossPublisherConfig(ctx, acc.ID, target)
			mode := strings.TrimSpace(dest.PublishMode)
			if mode != models.PublishModeDraft && mode != models.PublishModePublish {
				mode = pubCfg.DefaultMode
			}
			if target != nil && target.IsSocialDraftBox() {
				mode = models.PublishModeDraft
			}

			if mode == models.PublishModeDraft && !capCtx.Has(capabilities.PublishDraft) {
				if capCtx.HasAny(capabilities.PublishText, capabilities.PublishImage, capabilities.PublishArticleHTML) {
					mode = models.PublishModePublish
				} else {
					return errors.New(capCtx.Reason(capabilities.PublishDraft))
				}
			}
			if mode == models.PublishModePublish && !capCtx.HasAny(capabilities.PublishText, capabilities.PublishImage, capabilities.PublishVideo, capabilities.PublishArticleHTML) {
				return errors.New(capCtx.Reason(capabilities.PublishText))
			}
			if (acc.IsInstagram() || acc.IsRemoteRPA()) && (item.CoverAssetID == nil || *item.CoverAssetID <= 0) && len(item.MediaAssetIDs()) == 0 {
				return errors.New(i18n.Format(ctx, "%s requires at least one image or video attachment.", acc.Label()))
			}

			pub := models.ContentPublication{
				ContentItemID: item.ID,
				AccountID:     acc.ID,
				Platform:      acc.EffectivePlatform(),
				PublishMode:   mode,
				ScheduledAt:   dest.ScheduledAt,
				Status:        models.PublicationStatusPending,
			}
			if target != nil {
				pub.TargetID = new(target.ID)
			}
			pub.SetOverride(dest.Override)

			if dest.ScheduledAt != nil && dest.ScheduledAt.After(now) {
				pub.Status = models.PublicationStatusScheduled
				if err := model.Create(ctx, &pub); err != nil {
					return err
				}
				created = append(created, pub)
				continue
			}

			if err := model.Create(ctx, &pub); err != nil {
				return err
			}
			if err := enqueuePublicationTask(ctx, *item, &pub, acc, target, pubCfg); err != nil {
				return err
			}
			created = append(created, pub)
		}

		return RecomputeContentItemStatus(ctx, item.ID)
	})
	if err != nil {
		return nil, err
	}

	return created, nil
}

// RetryPublication re-queues a failed or cancelled publication for delivery.
func RetryPublication(ctx context.Context, ownerID, publicationID int64) (*models.ContentPublication, error) {
	pub, err := model.Find[models.ContentPublication](ctx, publicationID)
	if err != nil {
		return nil, ErrPublicationNotFound
	}
	item, err := FindOwnedContentItem(ctx, ownerID, pub.ContentItemID)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, ErrPublicationNotFound
	}
	acc, err := model.Find[models.Account](ctx, pub.AccountID)
	if err != nil || acc.OwnerUserID != ownerID {
		return nil, ErrPublicationNotFound
	}
	if !acc.Enabled || !acc.WriteEnabled {
		return nil, errors.New(i18n.Format(ctx, "%s must be enabled with active write permission to retry.", acc.Label()))
	}

	var target *models.AccountTarget
	if pub.TargetID != nil {
		found, findErr := model.Find[models.AccountTarget](ctx, *pub.TargetID)
		if findErr == nil {
			target = &found
		}
	}

	pubCfg := loadCrossPublisherConfig(ctx, acc.ID, target)
	err = db.Transaction(ctx, func(ctx context.Context) error {
		pub.ErrorMessage = nil
		pub.DeliveryTaskID = nil
		if err := enqueuePublicationTask(ctx, *item, &pub, acc, target, pubCfg); err != nil {
			return err
		}

		return RecomputeContentItemStatus(ctx, item.ID)
	})
	if err != nil {
		return nil, err
	}

	return &pub, nil
}

// DispatchDuePublications enqueues any scheduled content publications whose
// scheduled_at timestamp has arrived.
func DispatchDuePublications(ctx context.Context) (int, error) {
	now := date.Now(ctx)
	due, err := model.Query[models.ContentPublication]().
		WhereEq("status", models.PublicationStatusScheduled).
		Where("scheduled_at", "<=", now).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return 0, err
	}

	dispatched := 0
	for i := range due {
		pub := due[i]
		item, err := model.Find[models.ContentItem](ctx, pub.ContentItemID)
		if err != nil {
			continue
		}
		acc, err := model.Find[models.Account](ctx, pub.AccountID)
		if err != nil || !acc.Enabled || !acc.WriteEnabled {
			msg := "account disabled or read-only"
			pub.Status = models.PublicationStatusFailed
			pub.ErrorMessage = &msg
			_ = model.Save(ctx, &pub)
			_ = RecomputeContentItemStatus(ctx, item.ID)
			continue
		}

		var target *models.AccountTarget
		if pub.TargetID != nil {
			if found, findErr := model.Find[models.AccountTarget](ctx, *pub.TargetID); findErr == nil {
				target = &found
			}
		}

		pubCfg := loadCrossPublisherConfig(ctx, acc.ID, target)
		if err := enqueuePublicationTask(ctx, item, &pub, acc, target, pubCfg); err != nil {
			continue
		}
		_ = RecomputeContentItemStatus(ctx, item.ID)
		dispatched++
	}

	return dispatched, nil
}

func loadCrossPublisherConfig(ctx context.Context, accountID int64, target *models.AccountTarget) plugins.CrossPublisherConfig {
	plugin, ok := plugins.Lookup(plugins.CrossPublisherKey)
	if !ok {
		return plugins.DecodeCrossPublisherConfig(nil)
	}
	binding, _, err := ResolveEffectiveBinding(ctx, accountID, target, plugin)
	if err != nil || binding == nil {
		return plugins.DecodeCrossPublisherConfig(nil)
	}

	return plugins.DecodeCrossPublisherConfig(json.RawMessage(binding.ConfigJSON))
}

func enqueuePublicationTask(
	ctx context.Context,
	item models.ContentItem,
	pub *models.ContentPublication,
	acc models.Account,
	target *models.AccountTarget,
	cfg plugins.CrossPublisherConfig,
) error {
	override := pub.Override()

	title := strings.TrimSpace(override.Title)
	if title == "" {
		title = item.Title
	}
	summary := strings.TrimSpace(override.Summary)
	if summary == "" {
		summary = item.Summary
	}
	body := strings.TrimSpace(override.Body)
	if body == "" {
		body = item.BodyMarkdown
	}
	if footer := strings.TrimSpace(cfg.FooterTemplate); footer != "" {
		if body != "" {
			body += "\n\n" + footer
		} else {
			body = footer
		}
	}
	if cfg.MaxLength > 0 {
		runes := []rune(body)
		if len(runes) > cfg.MaxLength {
			body = string(runes[:cfg.MaxLength-1]) + "…"
		}
	}

	author := strings.TrimSpace(override.Author)
	if author == "" {
		author = strings.TrimSpace(cfg.Author)
	}

	var tags []string
	if cfg.AppendTags {
		if len(override.Tags) > 0 {
			tags = override.Tags
		} else {
			tags = item.Tags()
		}
	}

	actionType := models.TaskActionPublishPost
	if pub.PublishMode == models.PublishModeDraft {
		actionType = models.TaskActionSaveDraft
	}

	var destChatID int64
	destChatType := models.ChatTypePrivate
	destExternalID := acc.EffectiveExternalID()
	destKind := models.TargetKindSocialFeed
	if pub.PublishMode == models.PublishModeDraft {
		destKind = models.TargetKindSocialDraftBox
	}
	if target != nil {
		destChatID = target.TelegramChatID
		if target.ChatType != "" {
			destChatType = target.ChatType
		}
		destExternalID = target.EffectiveExternalID()
		destKind = target.EffectiveTargetKind()
	}

	var coverID int64
	if item.CoverAssetID != nil {
		coverID = *item.CoverAssetID
	}

	payload := models.TaskPayload{
		PublicationID: pub.ID,
		PublishMode:   pub.PublishMode,
		Title:         title,
		Summary:       summary,
		Text:          body,
		BodyHTML:      item.BodyHTML,
		Author:        author,
		Tags:          tags,
		CoverAssetID:  coverID,
		MediaAssetIDs: item.MediaAssetIDs(),
		Silent:        cfg.Silent,
	}

	execKind := models.ExecutorKindNative
	var execNodeID *int64
	if acc.IsRemoteRPA() {
		execKind = models.ExecutorKindRemote
		execNodeID = acc.ExecutorNodeID
	}

	task := models.DeliveryTask{
		Platform:          acc.EffectivePlatform(),
		ExecutorKind:      execKind,
		ExecutorNodeID:    execNodeID,
		AccountID:         acc.ID,
		ExecutorAccountID: acc.ID,
		TargetID:          pub.TargetID,
		PluginKey:         plugins.CrossPublisherKey,
		DedupeKey:         fmt.Sprintf("pub:%d:%d", pub.ID, date.Now(ctx).UnixNano()),
		DestChatID:        destChatID,
		DestChatType:      destChatType,
		DestExternalID:    destExternalID,
		DestKind:          destKind,
		ActionType:        actionType,
		Status:            models.TaskPending,
	}
	task.SetPayload(payload)

	if err := model.Create(ctx, &task); err != nil {
		return err
	}

	pub.DeliveryTaskID = new(task.ID)
	pub.Status = models.PublicationStatusQueued
	pub.ErrorMessage = nil

	return model.Save(ctx, pub)
}

// SyncPublicationOutcome updates the linked ContentPublication and parent
// ContentItem status whenever a publishing DeliveryTask reaches a terminal state.
func SyncPublicationOutcome(
	ctx context.Context,
	publicationID int64,
	actionType string,
	taskStatus string,
	res *connectors.ExecResult,
	errCode string,
	errMsg string,
) {
	if publicationID <= 0 {
		return
	}
	pctx, cancel := persistContext(ctx)
	defer cancel()

	pub, err := model.Find[models.ContentPublication](pctx, publicationID)
	if err != nil {
		return
	}

	switch taskStatus {
	case models.TaskDone:
		now := date.Now(pctx)
		if actionType == models.TaskActionSaveDraft || (res != nil && res.ResultCode == "draft_saved") {
			pub.Status = models.PublicationStatusDraftSaved
		} else {
			pub.Status = models.PublicationStatusPublished
		}
		if res != nil {
			if res.RemotePostID != "" {
				pub.RemotePostID = res.RemotePostID
			}
			if res.RemoteURL != "" {
				pub.RemoteURL = res.RemoteURL
			}
		}
		pub.ErrorMessage = nil
		pub.PublishedAt = &now
	case models.TaskCancelled:
		pub.Status = models.PublicationStatusCancelled
		msg := errMsg
		if msg == "" {
			msg = errCode
		}
		if msg != "" {
			pub.ErrorMessage = &msg
		}
	default:
		pub.Status = models.PublicationStatusFailed
		msg := errMsg
		if msg == "" {
			msg = errCode
		}
		if msg != "" {
			pub.ErrorMessage = &msg
		}
	}

	if err := model.Save(pctx, &pub); err != nil {
		return
	}
	_ = RecomputeContentItemStatus(pctx, pub.ContentItemID)
}

// RecomputeContentItemStatus aggregates all publications under itemID into a
// single high-level ContentItem.Status value.
func RecomputeContentItemStatus(ctx context.Context, itemID int64) error {
	pubs, err := model.Query[models.ContentPublication]().
		WhereEq("content_item_id", itemID).
		Get(ctx)
	if err != nil {
		return err
	}

	status := models.ContentStatusDraft
	if len(pubs) > 0 {
		var succeeded, failed, active, scheduled int
		for _, pub := range pubs {
			switch pub.Status {
			case models.PublicationStatusPublished, models.PublicationStatusDraftSaved:
				succeeded++
			case models.PublicationStatusFailed, models.PublicationStatusCancelled:
				failed++
			case models.PublicationStatusScheduled:
				scheduled++
			default:
				active++
			}
		}
		switch {
		case active > 0:
			status = models.ContentStatusPublishing
		case scheduled > 0 && succeeded == 0 && failed == 0:
			status = models.ContentStatusScheduled
		case succeeded > 0 && failed == 0 && scheduled == 0:
			status = models.ContentStatusPublished
		case succeeded > 0 && (failed > 0 || scheduled > 0):
			status = models.ContentStatusPartialFailed
		case failed > 0:
			status = models.ContentStatusFailed
		}
	}

	_, err = model.Query[models.ContentItem]().
		WhereEq("id", itemID).
		Update(ctx, db.Values{"status": status})

	return err
}

// PublishDestinationSummary describes an account/target destination and its
// live publishing capability for the Content Hub distribution picker.
type PublishDestinationSummary struct {
	AccountID     int64                 `json:"account_id"`
	TargetID      *int64                `json:"target_id"`
	Platform      string                `json:"platform"`
	PlatformLabel string                `json:"platform_label"`
	AccountLabel  string                `json:"account_label"`
	TargetLabel   string                `json:"target_label"`
	TargetKind    string                `json:"target_kind"`
	Enabled       bool                  `json:"enabled"`
	WriteEnabled  bool                  `json:"write_enabled"`
	CanDraft      bool                  `json:"can_draft"`
	CanPublish    bool                  `json:"can_publish"`
	RequiresMedia bool                  `json:"requires_media"`
	SpecHint      string                `json:"spec_hint,omitempty"`
	DefaultMode   string                `json:"default_mode"`
	PluginEnabled bool                  `json:"plugin_enabled"`
	Support       plugins.SupportReport `json:"support"`
}

// ListPublishDestinations returns all publishable account/target destinations
// owned by ownerID with real-time capability evaluations.
func ListPublishDestinations(ctx context.Context, ownerID int64) ([]PublishDestinationSummary, error) {
	accounts, err := model.Query[models.Account]().
		WhereEq("owner_user_id", ownerID).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return []PublishDestinationSummary{}, nil
	}

	ids := make([]int64, 0, len(accounts))
	for _, acc := range accounts {
		ids = append(ids, acc.ID)
	}
	targets, err := model.Query[models.AccountTarget]().
		WhereIn("account_id", ids).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil, err
	}

	targetsByAcc := map[int64][]models.AccountTarget{}
	for _, t := range targets {
		targetsByAcc[t.AccountID] = append(targetsByAcc[t.AccountID], t)
	}

	plugin, _ := plugins.Lookup(plugins.CrossPublisherKey)
	locale := i18n.From(ctx)
	maxMB := services.DefaultMediaBridgeMaxMB
	if svc := services.From(ctx); svc != nil {
		maxMB = svc.MediaBridgeMaxMB
	}

	var out []PublishDestinationSummary
	for _, acc := range accounts {
		accTargets := targetsByAcc[acc.ID]
		platform := acc.EffectivePlatform()
		platformLabel := i18n.TextL(locale, connectors.PlatformLabel(platform))

		if acc.IsWeChatOA() {
			capCtx := capabilities.ResolveForLocale(locale, acc, nil, accounts, targets, maxMB)
			report := plugin.Evaluate(capCtx)
			binding, enabled, _ := ResolveEffectiveBinding(ctx, acc.ID, nil, plugin)
			cfg := plugins.DecodeCrossPublisherConfig(nil)
			if binding != nil {
				cfg = plugins.DecodeCrossPublisherConfig(json.RawMessage(binding.ConfigJSON))
			}
			mode := cfg.DefaultMode
			if mode == "" || mode == models.PublishModePublish && !capCtx.Has(capabilities.PublishArticleHTML) {
				mode = models.PublishModeDraft
			}
			out = append(out, PublishDestinationSummary{
				AccountID:     acc.ID,
				TargetID:      nil,
				Platform:      platform,
				PlatformLabel: platformLabel,
				AccountLabel:  acc.Label(),
				TargetLabel:   i18n.TextL(locale, "Draft Box / Official Feed"),
				TargetKind:    models.TargetKindSocialDraftBox,
				Enabled:       acc.Enabled,
				WriteEnabled:  acc.WriteEnabled,
				CanDraft:      capCtx.Has(capabilities.PublishDraft),
				CanPublish:    capCtx.HasAny(capabilities.PublishArticleHTML, capabilities.PublishText),
				SpecHint:      i18n.TextL(locale, "Rich HTML article · Draft Box or FreePublish"),
				DefaultMode:   mode,
				PluginEnabled: enabled,
				Support:       report,
			})
			continue
		}

		for i := range accTargets {
			t := accTargets[i]
			if !t.Managed || !t.IsActiveMembership() || t.IsPrivate() {
				continue
			}
			capCtx := capabilities.ResolveForLocale(locale, acc, &t, accounts, targets, maxMB)
			report := plugin.Evaluate(capCtx)
			binding, enabled, _ := ResolveEffectiveBinding(ctx, acc.ID, &t, plugin)
			cfg := plugins.DecodeCrossPublisherConfig(nil)
			if binding != nil {
				cfg = plugins.DecodeCrossPublisherConfig(json.RawMessage(binding.ConfigJSON))
			}
			var specHint string
			requiresMedia := false
			switch platform {
			case models.PlatformX:
				specHint = i18n.TextL(locale, "280 chars · Auto-thread · Up to 4 images")
			case models.PlatformInstagram:
				requiresMedia = true
				specHint = i18n.TextL(locale, "Image or video required · Async workflow")
			case models.PlatformXiaohongshu:
				requiresMedia = true
				specHint = i18n.TextL(locale, "Image carousel or video + note · Draft or Publish via RPA")
			case models.PlatformDouyin:
				requiresMedia = true
				specHint = i18n.TextL(locale, "Short video or photo slides · Draft or Publish via RPA")
			case models.PlatformWeChatChannels:
				requiresMedia = true
				specHint = i18n.TextL(locale, "Short video · Draft or Publish via RPA")
			}
			out = append(out, PublishDestinationSummary{
				AccountID:     acc.ID,
				TargetID:      new(t.ID),
				Platform:      platform,
				PlatformLabel: platformLabel,
				AccountLabel:  acc.Label(),
				TargetLabel:   t.Label(),
				TargetKind:    t.EffectiveTargetKind(),
				Enabled:       acc.Enabled,
				WriteEnabled:  acc.WriteEnabled,
				CanDraft:      capCtx.Has(capabilities.PublishDraft),
				CanPublish:    capCtx.HasAny(capabilities.PublishText, capabilities.PublishImage, capabilities.PublishVideo),
				RequiresMedia: requiresMedia,
				SpecHint:      specHint,
				DefaultMode:   cfg.DefaultMode,
				PluginEnabled: enabled,
				Support:       report,
			})
		}
	}

	return out, nil
}
