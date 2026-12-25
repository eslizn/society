package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// MessagingPort dispatch
// -----------------------------------------------------------------------------

// SendMessage dispatches an outbound message with write/cooldown guardrails,
// 24h idempotency deduplication, 3-state MediaRef validation, and
// TopicHookOutboundSendMessage Waterfall interception.
func (e *Engine) SendMessage(ctx context.Context, accountID string, req provider.SendMessageRequest) (domain.Message, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Message{}, err
	}
	if err := validateMediaRefs(req.Media, nil); err != nil {
		return domain.Message{}, err
	}

	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Message{}, err
	}
	defer release()

	port, err := requirePort[provider.MessagingPort](ctx, rt.driver, "MessagingPort", capability.MessagingSend)
	if err != nil {
		return domain.Message{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "message"); err != nil {
		return domain.Message{}, err
	}

	return runIdempotent(ctx, e, accountID, "SendMessage", req.IdempotencyKey, req, func() (domain.Message, error) {
		hooked, err := event.Waterfall(ctx, e.eventBus, TopicHookOutboundSendMessage, OutboundSendMessageHook{
			AccountID: accountID,
			Request:   req,
		})
		if err != nil {
			return domain.Message{}, err
		}
		msg, err := port.SendMessage(ctx, hooked.Request)
		if err != nil {
			return domain.Message{}, err
		}
		e.recordWriteCooldown(ctx, accountID)
		return msg, nil
	})
}

// ReplyMessage sends a reply message with write/cooldown guardrails, idempotency,
// and TopicHookOutboundSendMessage Waterfall interception.
func (e *Engine) ReplyMessage(ctx context.Context, accountID string, req provider.ReplyMessageRequest) (domain.Message, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Message{}, err
	}
	if err := validateMediaRefs(req.Media, nil); err != nil {
		return domain.Message{}, err
	}

	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Message{}, err
	}
	defer release()

	port, err := requirePort[provider.MessagingPort](ctx, rt.driver, "MessagingPort", capability.MessagingReply)
	if err != nil {
		return domain.Message{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "message"); err != nil {
		return domain.Message{}, err
	}

	return runIdempotent(ctx, e, accountID, "ReplyMessage", req.IdempotencyKey, req, func() (domain.Message, error) {
		hooked, err := event.Waterfall(ctx, e.eventBus, TopicHookOutboundSendMessage, OutboundSendMessageHook{
			AccountID: accountID,
			Request: provider.SendMessageRequest{
				IdempotencyKey: req.IdempotencyKey,
				TargetID:       req.TargetID,
				TargetKind:     req.TargetKind,
				Kind:           req.Kind,
				Text:           req.Text,
				Media:          req.Media,
				MentionIDs:     req.MentionIDs,
				Extras:         req.Extras,
			},
		})
		if err != nil {
			return domain.Message{}, err
		}
		req.Text = hooked.Request.Text
		req.Media = hooked.Request.Media
		req.Extras = hooked.Request.Extras
		msg, err := port.ReplyMessage(ctx, req)
		if err != nil {
			return domain.Message{}, err
		}
		e.recordWriteCooldown(ctx, accountID)
		return msg, nil
	})
}

// RecallMessage revokes a previously sent message.
func (e *Engine) RecallMessage(ctx context.Context, accountID string, req provider.RecallMessageRequest) error {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return err
	}
	defer release()

	port, err := requirePort[provider.MessagingPort](ctx, rt.driver, "MessagingPort", capability.MessagingRecall)
	if err != nil {
		return err
	}
	if err := port.RecallMessage(ctx, req); err != nil {
		return err
	}
	e.recordWriteCooldown(ctx, accountID)
	return nil
}

// EditMessage updates text or attachments on an existing message.
func (e *Engine) EditMessage(ctx context.Context, accountID string, req provider.EditMessageRequest) (domain.Message, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Message{}, err
	}
	if err := validateMediaRefs(req.Media, nil); err != nil {
		return domain.Message{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Message{}, err
	}
	defer release()

	port, err := requirePort[provider.MessagingPort](ctx, rt.driver, "MessagingPort", capability.MessagingEdit)
	if err != nil {
		return domain.Message{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "message"); err != nil {
		return domain.Message{}, err
	}
	msg, err := port.EditMessage(ctx, req)
	if err != nil {
		return domain.Message{}, err
	}
	e.recordWriteCooldown(ctx, accountID)
	return msg, nil
}

// ForwardMessage forwards an existing message to one or more targets.
func (e *Engine) ForwardMessage(ctx context.Context, accountID string, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if err := req.Extras.Validate(); err != nil {
		return nil, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return nil, err
	}
	defer release()

	port, err := requirePort[provider.MessagingPort](ctx, rt.driver, "MessagingPort", capability.MessagingForward)
	if err != nil {
		return nil, err
	}
	return runIdempotent(ctx, e, accountID, "ForwardMessage", req.IdempotencyKey, req, func() ([]domain.Message, error) {
		msgs, err := port.ForwardMessage(ctx, req)
		if err != nil {
			return nil, err
		}
		e.recordWriteCooldown(ctx, accountID)
		return msgs, nil
	})
}

// ListMessages retrieves message history for a conversation (read-only).
func (e *Engine) ListMessages(ctx context.Context, accountID string, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	defer release()

	port, err := requirePort[provider.MessagingPort](ctx, rt.driver, "MessagingPort", capability.MessagingHistory)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	return port.ListMessages(ctx, req)
}

// MarkRead marks a conversation as read up to a given message ID.
func (e *Engine) MarkRead(ctx context.Context, accountID string, req provider.MarkReadRequest) error {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return err
	}
	defer release()

	port, err := requirePort[provider.MessagingPort](ctx, rt.driver, "MessagingPort", capability.MessagingMarkRead)
	if err != nil {
		return err
	}
	if err := port.MarkRead(ctx, req); err != nil {
		return err
	}
	e.recordWriteCooldown(ctx, accountID)
	return nil
}

// -----------------------------------------------------------------------------
// DirectoryPort dispatch
// -----------------------------------------------------------------------------

// ListTargets lists conversation destinations (read-only).
func (e *Engine) ListTargets(ctx context.Context, accountID string, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return provider.ListTargetsResult{}, err
	}
	defer release()

	port, err := requirePort[provider.DirectoryPort](ctx, rt.driver, "DirectoryPort", capability.DirectoryTargets)
	if err != nil {
		return provider.ListTargetsResult{}, err
	}
	return port.ListTargets(ctx, req)
}

// GetContact fetches a contact profile (read-only).
func (e *Engine) GetContact(ctx context.Context, accountID, contactID string) (domain.Contact, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.Contact{}, err
	}
	defer release()

	port, err := requirePort[provider.DirectoryPort](ctx, rt.driver, "DirectoryPort", capability.DirectoryContacts)
	if err != nil {
		return domain.Contact{}, err
	}
	return port.GetContact(ctx, contactID)
}

// SearchContacts searches local or remote contacts (read-only).
func (e *Engine) SearchContacts(ctx context.Context, accountID string, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return provider.SearchContactsResult{}, err
	}
	defer release()

	port, err := requirePort[provider.DirectoryPort](ctx, rt.driver, "DirectoryPort", capability.DirectoryContacts)
	if err != nil {
		return provider.SearchContactsResult{}, err
	}
	return port.SearchContacts(ctx, req)
}

// SetContactAlias assigns or clears a display alias on a contact.
func (e *Engine) SetContactAlias(ctx context.Context, accountID, contactID, alias string) (domain.Contact, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Contact{}, err
	}
	defer release()

	port, err := requirePort[provider.DirectoryPort](ctx, rt.driver, "DirectoryPort", capability.DirectoryAlias)
	if err != nil {
		return domain.Contact{}, err
	}
	c, err := port.SetContactAlias(ctx, contactID, alias)
	if err != nil {
		return domain.Contact{}, err
	}
	e.recordWriteCooldown(ctx, accountID)
	return c, nil
}

// SyncDirectory refreshes contacts and targets from the upstream platform (read-only).
func (e *Engine) SyncDirectory(ctx context.Context, accountID string, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	defer release()

	port, err := requirePort[provider.DirectoryPort](ctx, rt.driver, "DirectoryPort", capability.DirectorySync)
	if err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	return port.SyncDirectory(ctx, req)
}

// HandleFriendship accepts, rejects, initiates, or removes a friendship relationship.
func (e *Engine) HandleFriendship(ctx context.Context, accountID string, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	if err := req.Extras.Validate(); err != nil {
		return provider.HandleFriendshipResult{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return provider.HandleFriendshipResult{}, err
	}
	defer release()

	port, err := requirePort[provider.DirectoryPort](ctx, rt.driver, "DirectoryPort", capability.RoomFriendship)
	if err != nil {
		return provider.HandleFriendshipResult{}, err
	}
	res, err := port.HandleFriendship(ctx, req)
	if err != nil {
		return provider.HandleFriendshipResult{}, err
	}
	e.recordWriteCooldown(ctx, accountID)
	return res, nil
}

// -----------------------------------------------------------------------------
// RoomModerationPort dispatch
// -----------------------------------------------------------------------------

// GetRoom fetches group room metadata (read-only).
func (e *Engine) GetRoom(ctx context.Context, accountID, roomID string) (domain.Room, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.Room{}, err
	}
	defer release()

	port, err := requirePort[provider.RoomModerationPort](ctx, rt.driver, "RoomModerationPort", capability.RoomRead)
	if err != nil {
		return domain.Room{}, err
	}
	return port.GetRoom(ctx, roomID)
}

// ListRoomMembers lists participants of a group room (read-only).
func (e *Engine) ListRoomMembers(ctx context.Context, accountID string, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	defer release()

	port, err := requirePort[provider.RoomModerationPort](ctx, rt.driver, "RoomModerationPort", capability.RoomRead)
	if err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	return port.ListRoomMembers(ctx, req)
}

// AddRoomMembers invites or adds members to a group room.
func (e *Engine) AddRoomMembers(ctx context.Context, accountID string, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	defer release()

	port, err := requirePort[provider.RoomModerationPort](ctx, rt.driver, "RoomModerationPort", capability.RoomMembers)
	if err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	res, err := port.AddRoomMembers(ctx, req)
	if err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	e.recordWriteCooldown(ctx, accountID)
	return res, nil
}

// RemoveRoomMembers removes members from a group room.
func (e *Engine) RemoveRoomMembers(ctx context.Context, accountID string, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	defer release()

	port, err := requirePort[provider.RoomModerationPort](ctx, rt.driver, "RoomModerationPort", capability.RoomMembers)
	if err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	res, err := port.RemoveRoomMembers(ctx, req)
	if err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	e.recordWriteCooldown(ctx, accountID)
	return res, nil
}

// SetRoomTopic updates a room's topic/title.
func (e *Engine) SetRoomTopic(ctx context.Context, accountID, roomID, topic string) (domain.Room, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Room{}, err
	}
	defer release()

	port, err := requirePort[provider.RoomModerationPort](ctx, rt.driver, "RoomModerationPort", capability.RoomTopic)
	if err != nil {
		return domain.Room{}, err
	}
	room, err := port.SetRoomTopic(ctx, roomID, topic)
	if err != nil {
		return domain.Room{}, err
	}
	e.recordWriteCooldown(ctx, accountID)
	return room, nil
}

// SetRoomAnnounce updates a room's pinned announcement.
func (e *Engine) SetRoomAnnounce(ctx context.Context, accountID, roomID, announcement string) (domain.Room, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Room{}, err
	}
	defer release()

	port, err := requirePort[provider.RoomModerationPort](ctx, rt.driver, "RoomModerationPort", capability.RoomAnnounce)
	if err != nil {
		return domain.Room{}, err
	}
	room, err := port.SetRoomAnnounce(ctx, roomID, announcement)
	if err != nil {
		return domain.Room{}, err
	}
	e.recordWriteCooldown(ctx, accountID)
	return room, nil
}

// RestrictMember applies or lifts a mute/ban/kick moderation restriction.
func (e *Engine) RestrictMember(ctx context.Context, accountID string, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return provider.RestrictMemberResult{}, err
	}
	defer release()

	port, err := requirePort[provider.RoomModerationPort](ctx, rt.driver, "RoomModerationPort", capability.RoomModerate)
	if err != nil {
		return provider.RestrictMemberResult{}, err
	}
	res, err := port.RestrictMember(ctx, req)
	if err != nil {
		return provider.RestrictMemberResult{}, err
	}
	e.recordWriteCooldown(ctx, accountID)
	return res, nil
}

// PinMessage pins or unpins a message in a conversation.
func (e *Engine) PinMessage(ctx context.Context, accountID string, req provider.PinMessageRequest) (bool, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return false, err
	}
	defer release()

	port, err := requirePort[provider.RoomModerationPort](ctx, rt.driver, "RoomModerationPort", capability.RoomPin)
	if err != nil {
		return false, err
	}
	pinned, err := port.PinMessage(ctx, req)
	if err != nil {
		return false, err
	}
	e.recordWriteCooldown(ctx, accountID)
	return pinned, nil
}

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

	release, acc, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Publication{}, err
	}
	defer release()

	port, err := requirePort[provider.PublishingPort](ctx, rt.driver, "PublishingPort", publishCapForKind(req.Kind))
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
			return domain.Publication{}, err
		}
		pub, err := port.PublishContent(ctx, hooked.Request)
		if err != nil {
			return domain.Publication{}, err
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

	release, _, rt, err := e.beginOp(ctx, accountID, true)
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
		return domain.ContentDraft{}, err
	}
	_ = e.store.SaveDraft(ctx, draft)
	e.recordWriteCooldown(ctx, accountID)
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

	release, _, rt, err := e.beginOp(ctx, accountID, true)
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
			return domain.Publication{}, err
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
	return port.GetPublishStatus(ctx, publicationID)
}

// DeletePublication deletes a scheduled or published content item.
func (e *Engine) DeletePublication(ctx context.Context, accountID string, req provider.DeletePublicationRequest) error {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return err
	}
	defer release()

	port, err := requirePort[provider.PublishingPort](ctx, rt.driver, "PublishingPort", capability.PublishDelete)
	if err != nil {
		return err
	}
	if err := port.DeletePublication(ctx, req); err != nil {
		return err
	}
	e.recordWriteCooldown(ctx, accountID)
	return nil
}

func publishCapForKind(kind domain.ContentKind) capability.Cap {
	switch kind {
	case domain.ContentKindArticle:
		return capability.PublishArticleHTML
	case domain.ContentKindImageGallery:
		return capability.PublishGallery
	case domain.ContentKindShortVideo, domain.ContentKindVideo:
		return capability.PublishVideo
	case domain.ContentKindPost, domain.ContentKindThread, domain.ContentKindStory, domain.ContentKindMoment:
		return capability.PublishText
	default:
		return ""
	}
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
	return port.ListComments(ctx, req)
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

	release, acc, rt, err := e.beginOp(ctx, accountID, true)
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
			return domain.Comment{}, err
		}
		comment, err := port.ReplyComment(ctx, hooked.Request)
		if err != nil {
			return domain.Comment{}, err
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
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return err
	}
	defer release()

	port, err := requirePort[provider.EngagementPort](ctx, rt.driver, "EngagementPort", capability.EngageCommentsDelete)
	if err != nil {
		return err
	}
	if err := port.DeleteComment(ctx, req); err != nil {
		return err
	}
	e.recordWriteCooldown(ctx, accountID)
	return nil
}

// PinComment pins or unpins a comment.
func (e *Engine) PinComment(ctx context.Context, accountID string, req provider.PinCommentRequest) (domain.Comment, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Comment{}, err
	}
	defer release()

	port, err := requirePort[provider.EngagementPort](ctx, rt.driver, "EngagementPort", capability.EngageCommentsPin)
	if err != nil {
		return domain.Comment{}, err
	}
	c, err := port.PinComment(ctx, req)
	if err != nil {
		return domain.Comment{}, err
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
		return false, err
	}
	e.recordWriteCooldown(ctx, accountID)
	return active, nil
}

// -----------------------------------------------------------------------------
// MediaPort & Hub Blob Relay helpers
// -----------------------------------------------------------------------------

// UploadMedia uploads media to a platform via the account's MediaPort.
func (e *Engine) UploadMedia(ctx context.Context, accountID string, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := req.Ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.MediaRef{}, err
	}
	defer release()

	port, err := requirePort[provider.MediaPort](ctx, rt.driver, "MediaPort", capability.MediaUpload)
	if err != nil {
		return domain.MediaRef{}, err
	}
	ref, err := port.UploadMedia(ctx, req)
	if err != nil {
		return domain.MediaRef{}, err
	}
	e.recordWriteCooldown(ctx, accountID)
	return ref, nil
}

// DownloadMedia downloads media from a platform via the account's MediaPort (read-only).
func (e *Engine) DownloadMedia(ctx context.Context, accountID string, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := ref.Validate(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	defer release()

	port, err := requirePort[provider.MediaPort](ctx, rt.driver, "MediaPort", capability.MediaDownload)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	return port.DownloadMedia(ctx, ref)
}

// ResolveMediaRef resolves a platform MediaRef (read-only).
func (e *Engine) ResolveMediaRef(ctx context.Context, accountID string, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.MediaRef{}, err
	}
	defer release()

	port, err := requirePort[provider.MediaPort](ctx, rt.driver, "MediaPort", capability.MediaDownload)
	if err != nil {
		return domain.MediaRef{}, err
	}
	return port.ResolveMediaRef(ctx, ref)
}

// UploadBlob stores a content-addressed blob in the hub's BlobStore, computing
// its SHA-256 digest and verifying any caller-supplied expected digest.
func (e *Engine) UploadBlob(ctx context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, bool, error) {
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	if meta.BlobSHA256 != "" && meta.BlobSHA256 != digest {
		return domain.BlobMeta{}, false, domain.WrapError(
			domain.ErrInvalidArgument,
			fmt.Sprintf("blob SHA-256 mismatch: expected %s, got %s", meta.BlobSHA256, digest),
		)
	}
	meta.BlobSHA256 = digest
	meta.SizeBytes = int64(len(data))
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = e.Now()
	}
	return e.store.PutBlob(ctx, meta, data)
}

// DownloadBlob retrieves a stored blob stream and metadata by SHA-256 digest.
func (e *Engine) DownloadBlob(ctx context.Context, digest string) (io.ReadCloser, domain.BlobMeta, error) {
	return e.store.GetBlob(ctx, digest)
}

// GetBlobMeta retrieves metadata for a stored blob without reading its bytes.
func (e *Engine) GetBlobMeta(ctx context.Context, digest string) (domain.BlobMeta, error) {
	return e.store.GetBlobMeta(ctx, digest)
}

// CreateSignedMediaURL verifies that the blob exists and mints an HMAC-SHA256
// signed download URL at <BaseURL>/media/signed/{token}.
func (e *Engine) CreateSignedMediaURL(ctx context.Context, digest string, ttl time.Duration) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if _, err := e.store.GetBlobMeta(ctx, digest); err != nil {
		return "", time.Time{}, err
	}
	now := e.Now()
	token := e.mediaSigner.Sign(digest, ttl, now)
	expiresAt := now.Add(ttl)
	path := "/media/signed/" + token
	if e.baseURL != "" {
		return e.baseURL + path, expiresAt, nil
	}
	return path, expiresAt, nil
}

// VerifySignedMediaToken validates an HMAC-SHA256 media token using the engine's clock.
func (e *Engine) VerifySignedMediaToken(token string) (string, error) {
	digest, err := e.mediaSigner.Verify(token, e.Now())
	if err != nil {
		return "", domain.WrapError(domain.ErrPermissionDenied, err.Error())
	}
	return digest, nil
}

// -----------------------------------------------------------------------------
// AnalyticsPort dispatch
// -----------------------------------------------------------------------------

// GetAccountMetrics retrieves account-level analytics (read-only).
func (e *Engine) GetAccountMetrics(ctx context.Context, accountID string, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	defer release()

	port, err := requirePort[provider.AnalyticsPort](ctx, rt.driver, "AnalyticsPort", capability.AnalyticsAccount)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	return port.GetAccountMetrics(ctx, req)
}

// GetContentMetrics retrieves content-level analytics (read-only).
func (e *Engine) GetContentMetrics(ctx context.Context, accountID string, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	defer release()

	port, err := requirePort[provider.AnalyticsPort](ctx, rt.driver, "AnalyticsPort", capability.AnalyticsContent)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	return port.GetContentMetrics(ctx, req)
}

func readAllLimit(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, domain.WrapError(domain.ErrPayloadTooLarge, "blob exceeds read limit")
	}
	return data, nil
}
