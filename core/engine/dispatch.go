package engine

import (
	"context"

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

	release, _, rt, err := e.beginKeyedWrite(ctx, accountID)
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
			return domain.Message{}, preDispatchError{err: err}
		}
		if err := validateMediaRefs(hooked.Request.Media, nil); err != nil {
			return domain.Message{}, preDispatchError{err: err}
		}
		if err := validateExtrasForScope(hooked.Request.Extras, rt.driver.Descriptor().ExtraSchemas, "message"); err != nil {
			return domain.Message{}, preDispatchError{err: err}
		}
		msg, err := port.SendMessage(ctx, hooked.Request)
		if err != nil {
			return domain.Message{}, domain.NormalizeError(err)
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

	release, _, rt, err := e.beginKeyedWrite(ctx, accountID)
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
			return domain.Message{}, preDispatchError{err: err}
		}
		if err := validateMediaRefs(hooked.Request.Media, nil); err != nil {
			return domain.Message{}, preDispatchError{err: err}
		}
		if err := validateExtrasForScope(hooked.Request.Extras, rt.driver.Descriptor().ExtraSchemas, "message"); err != nil {
			return domain.Message{}, preDispatchError{err: err}
		}
		req.TargetID = hooked.Request.TargetID
		req.TargetKind = hooked.Request.TargetKind
		req.Kind = hooked.Request.Kind
		req.Text = hooked.Request.Text
		req.Media = hooked.Request.Media
		req.MentionIDs = hooked.Request.MentionIDs
		req.Extras = hooked.Request.Extras
		msg, err := port.ReplyMessage(ctx, req)
		if err != nil {
			return domain.Message{}, domain.NormalizeError(err)
		}
		e.recordWriteCooldown(ctx, accountID)
		return msg, nil
	})
}

// RecallMessage revokes a previously sent message.
func (e *Engine) RecallMessage(ctx context.Context, accountID string, req provider.RecallMessageRequest) error {
	if err := req.Extras.Validate(); err != nil {
		return err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return err
	}
	defer release()

	port, err := requirePort[provider.MessagingPort](ctx, rt.driver, "MessagingPort", capability.MessagingRecall)
	if err != nil {
		return err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "message"); err != nil {
		return err
	}
	if err := port.RecallMessage(ctx, req); err != nil {
		return domain.NormalizeError(err)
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
		return domain.Message{}, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return msg, nil
}

// ForwardMessage forwards an existing message to one or more targets.
func (e *Engine) ForwardMessage(ctx context.Context, accountID string, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if err := req.Extras.Validate(); err != nil {
		return nil, err
	}
	release, _, rt, err := e.beginKeyedWrite(ctx, accountID)
	if err != nil {
		return nil, err
	}
	defer release()

	port, err := requirePort[provider.MessagingPort](ctx, rt.driver, "MessagingPort", capability.MessagingForward)
	if err != nil {
		return nil, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "message"); err != nil {
		return nil, err
	}
	return runIdempotent(ctx, e, accountID, "ForwardMessage", req.IdempotencyKey, req, func() ([]domain.Message, error) {
		msgs, err := port.ForwardMessage(ctx, req)
		if err != nil {
			return nil, domain.NormalizeError(err)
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
	return checked(port.ListMessages(ctx, req))
}

// MarkRead marks a conversation as read up to a given message ID.
func (e *Engine) MarkRead(ctx context.Context, accountID string, req provider.MarkReadRequest) error {
	if err := req.Extras.Validate(); err != nil {
		return err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return err
	}
	defer release()

	port, err := requirePort[provider.MessagingPort](ctx, rt.driver, "MessagingPort", capability.MessagingMarkRead)
	if err != nil {
		return err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "message"); err != nil {
		return err
	}
	if err := port.MarkRead(ctx, req); err != nil {
		return domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return nil
}
