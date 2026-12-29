package engine

import (
	"context"
	"fmt"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// PublishingPort dispatch
// -----------------------------------------------------------------------------

// PublishContent publishes social content with write/cooldown guardrails,
// 24h idempotency, MediaRef validation, and TopicHookOutboundPublish Waterfall.
func (e *Engine) PublishContent(ctx context.Context, accountID string, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Publication{}, err
	}
	if err := validateMediaRefs(req.Media, req.Cover); err != nil {
		return domain.Publication{}, err
	}

	release, acc, rt, err := e.beginKeyedWrite(ctx, accountID)
	if err != nil {
		return domain.Publication{}, err
	}
	defer release()

	reqCap, err := resolvePublishCap(ctx, rt.driver, req.Kind, len(req.Media))
	if err != nil {
		return domain.Publication{}, err
	}
	port, err := requirePort[provider.PublishingPort](ctx, rt.driver, "PublishingPort", reqCap)
	if err != nil {
		return domain.Publication{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "publication"); err != nil {
		return domain.Publication{}, err
	}

	return runIdempotent(ctx, e, accountID, "PublishContent", req.IdempotencyKey, req, func() (domain.Publication, error) {
		hooked, err := event.Waterfall(ctx, e.eventBus, TopicHookOutboundPublish, OutboundPublishHook{
			AccountID: accountID,
			Request:   req,
		})
		if err != nil {
			return domain.Publication{}, preDispatchError{err: err}
		}
		if err := validateMediaRefs(hooked.Request.Media, hooked.Request.Cover); err != nil {
			return domain.Publication{}, preDispatchError{err: err}
		}
		if err := validateExtrasForScope(hooked.Request.Extras, rt.driver.Descriptor().ExtraSchemas, "publication"); err != nil {
			return domain.Publication{}, preDispatchError{err: err}
		}
		finalCap, err := resolvePublishCap(ctx, rt.driver, hooked.Request.Kind, len(hooked.Request.Media))
		if err != nil {
			return domain.Publication{}, preDispatchError{err: err}
		}
		if _, err := requirePort[provider.PublishingPort](ctx, rt.driver, "PublishingPort", finalCap); err != nil {
			return domain.Publication{}, preDispatchError{err: err}
		}
		pub, err := port.PublishContent(ctx, hooked.Request)
		if err != nil {
			return domain.Publication{}, domain.NormalizeError(err)
		}
		e.recordWriteCooldown(ctx, accountID)
		_, _ = e.IngestEvent(ctx, domain.EventEnvelope{
			Topic:       TopicPublication.Name(),
			AccountID:   accountID,
			Platform:    acc.Platform,
			Publication: &pub,
		})
		return pub, nil
	})
}

// SaveDraft saves or updates a content draft.
func (e *Engine) SaveDraft(ctx context.Context, accountID string, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.ContentDraft{}, err
	}
	if err := validateMediaRefs(req.Media, req.Cover); err != nil {
		return domain.ContentDraft{}, err
	}

	release, _, rt, err := e.beginStagingWrite(ctx, accountID)
	if err != nil {
		return domain.ContentDraft{}, err
	}
	defer release()

	port, err := requirePort[provider.PublishingPort](ctx, rt.driver, "PublishingPort", capability.PublishDraft)
	if err != nil {
		return domain.ContentDraft{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "draft"); err != nil {
		return domain.ContentDraft{}, err
	}
	draft, err := port.SaveDraft(ctx, req)
	if err != nil {
		return domain.ContentDraft{}, domain.NormalizeError(err)
	}
	if err := e.store.SaveDraft(ctx, draft); err != nil {
		return draft, domain.NormalizeError(err)
	}
	return draft, nil
}

// SchedulePublish schedules a future content publication.
func (e *Engine) SchedulePublish(ctx context.Context, accountID string, req provider.SchedulePublishRequest) (domain.Publication, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Publication{}, err
	}
	if err := validateMediaRefs(req.Media, req.Cover); err != nil {
		return domain.Publication{}, err
	}

	release, _, rt, err := e.beginKeyedWrite(ctx, accountID)
	if err != nil {
		return domain.Publication{}, err
	}
	defer release()

	port, err := requirePort[provider.PublishingPort](ctx, rt.driver, "PublishingPort", capability.PublishSchedule)
	if err != nil {
		return domain.Publication{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "publication"); err != nil {
		return domain.Publication{}, err
	}
	return runIdempotent(ctx, e, accountID, "SchedulePublish", req.IdempotencyKey, req, func() (domain.Publication, error) {
		pub, err := port.SchedulePublish(ctx, req)
		if err != nil {
			return domain.Publication{}, domain.NormalizeError(err)
		}
		e.recordWriteCooldown(ctx, accountID)
		return pub, nil
	})
}

// GetPublishStatus retrieves current status for a publication (read-only).
func (e *Engine) GetPublishStatus(ctx context.Context, accountID, publicationID string) (domain.Publication, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.Publication{}, err
	}
	defer release()

	port, err := requirePort[provider.PublishingPort](ctx, rt.driver, "PublishingPort", "")
	if err != nil {
		return domain.Publication{}, err
	}
	rep := rt.driver.ResolveCapabilities(ctx)
	if rep.StaticCaps.Len() > 0 && !rep.HasAny(
		capability.PublishText,
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishVideo,
		capability.PublishArticleHTML,
		capability.PublishDraft,
		capability.PublishSchedule,
		capability.PublishDelete,
	) {
		return domain.Publication{}, domain.WrapError(
			domain.ErrUnsupportedCapability,
			fmt.Sprintf("provider %q has no active publishing capabilities", rt.driver.Descriptor().Type),
		)
	}
	return checked(port.GetPublishStatus(ctx, publicationID))
}

// DeletePublication deletes a scheduled or published content item.
func (e *Engine) DeletePublication(ctx context.Context, accountID string, req provider.DeletePublicationRequest) error {
	if err := req.Extras.Validate(); err != nil {
		return err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return err
	}
	defer release()

	port, err := requirePort[provider.PublishingPort](ctx, rt.driver, "PublishingPort", capability.PublishDelete)
	if err != nil {
		return err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "publication"); err != nil {
		return err
	}
	if err := port.DeletePublication(ctx, req); err != nil {
		return domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return nil
}

func resolvePublishCap(ctx context.Context, drv provider.AccountDriver, kind domain.ContentKind, mediaCount int) (capability.Cap, error) {
	if kind != "" && !kind.Valid() {
		return "", domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid content kind %q", kind))
	}
	var candidates []capability.Cap
	switch kind {
	case domain.ContentKindShortVideo, domain.ContentKindVideo:
		candidates = []capability.Cap{capability.PublishVideo}
	case domain.ContentKindImageGallery:
		candidates = []capability.Cap{capability.PublishGallery, capability.PublishImage}
	case domain.ContentKindArticle:
		candidates = []capability.Cap{capability.PublishArticleHTML, capability.PublishText}
	case domain.ContentKindPost, domain.ContentKindThread, domain.ContentKindStory, domain.ContentKindMoment, "":
		if mediaCount > 1 {
			candidates = []capability.Cap{capability.PublishGallery, capability.PublishImage, capability.PublishText}
		} else if mediaCount == 1 {
			candidates = []capability.Cap{capability.PublishImage, capability.PublishGallery, capability.PublishText}
		} else {
			candidates = []capability.Cap{capability.PublishText}
		}
	default:
		candidates = []capability.Cap{capability.PublishText}
	}
	rep := drv.ResolveCapabilities(ctx)
	if rep.StaticCaps.Len() > 0 {
		for _, c := range candidates {
			if rep.Has(c) {
				return c, nil
			}
		}
	}
	return candidates[0], nil
}

// -----------------------------------------------------------------------------
// EngagementPort dispatch
// -----------------------------------------------------------------------------

// ListComments retrieves comments for a published content item (read-only).
func (e *Engine) ListComments(ctx context.Context, accountID string, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	defer release()

	port, err := requirePort[provider.EngagementPort](ctx, rt.driver, "EngagementPort", capability.EngageCommentsRead)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	return checked(port.ListComments(ctx, req))
}

// ReplyComment replies to a comment with write/cooldown guardrails, 24h
// idempotency, MediaRef validation, and TopicHookOutboundReplyComment Waterfall.
func (e *Engine) ReplyComment(ctx context.Context, accountID string, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Comment{}, err
	}
	if err := validateMediaRefs(req.Media, nil); err != nil {
		return domain.Comment{}, err
	}

	release, acc, rt, err := e.beginKeyedWrite(ctx, accountID)
	if err != nil {
		return domain.Comment{}, err
	}
	defer release()

	port, err := requirePort[provider.EngagementPort](ctx, rt.driver, "EngagementPort", capability.EngageCommentsReply)
	if err != nil {
		return domain.Comment{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "comment"); err != nil {
		return domain.Comment{}, err
	}

	return runIdempotent(ctx, e, accountID, "ReplyComment", req.IdempotencyKey, req, func() (domain.Comment, error) {
		hooked, err := event.Waterfall(ctx, e.eventBus, TopicHookOutboundReplyComment, OutboundReplyCommentHook{
			AccountID: accountID,
			Request:   req,
		})
		if err != nil {
			return domain.Comment{}, preDispatchError{err: err}
		}
		if err := validateMediaRefs(hooked.Request.Media, nil); err != nil {
			return domain.Comment{}, preDispatchError{err: err}
		}
		if err := validateExtrasForScope(hooked.Request.Extras, rt.driver.Descriptor().ExtraSchemas, "comment"); err != nil {
			return domain.Comment{}, preDispatchError{err: err}
		}
		comment, err := port.ReplyComment(ctx, hooked.Request)
		if err != nil {
			return domain.Comment{}, domain.NormalizeError(err)
		}
		e.recordWriteCooldown(ctx, accountID)
		_, _ = e.IngestEvent(ctx, domain.EventEnvelope{
			Topic:     TopicEngagement.Name(),
			AccountID: accountID,
			Platform:  acc.Platform,
			Comment:   &comment,
		})
		return comment, nil
	})
}

// DeleteComment removes a comment.
func (e *Engine) DeleteComment(ctx context.Context, accountID string, req provider.DeleteCommentRequest) error {
	if err := req.Extras.Validate(); err != nil {
		return err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return err
	}
	defer release()

	port, err := requirePort[provider.EngagementPort](ctx, rt.driver, "EngagementPort", capability.EngageCommentsDelete)
	if err != nil {
		return err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "comment"); err != nil {
		return err
	}
	if err := port.DeleteComment(ctx, req); err != nil {
		return domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return nil
}

// PinComment pins or unpins a comment.
func (e *Engine) PinComment(ctx context.Context, accountID string, req provider.PinCommentRequest) (domain.Comment, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Comment{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Comment{}, err
	}
	defer release()

	port, err := requirePort[provider.EngagementPort](ctx, rt.driver, "EngagementPort", capability.EngageCommentsPin)
	if err != nil {
		return domain.Comment{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "comment"); err != nil {
		return domain.Comment{}, err
	}
	c, err := port.PinComment(ctx, req)
	if err != nil {
		return domain.Comment{}, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return c, nil
}

// SetReaction sets or clears a reaction on a message, comment, or content item.
func (e *Engine) SetReaction(ctx context.Context, accountID string, req provider.SetReactionRequest) (bool, error) {
	if err := req.Extras.Validate(); err != nil {
		return false, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return false, err
	}
	defer release()

	port, err := requirePort[provider.EngagementPort](ctx, rt.driver, "EngagementPort", capability.EngageReaction)
	if err != nil {
		return false, err
	}
	active, err := port.SetReaction(ctx, req)
	if err != nil {
		return false, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return active, nil
}
