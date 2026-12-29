package engine

import (
	"context"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// ProfilePort dispatch
// -----------------------------------------------------------------------------

// GetOwnProfile fetches the authenticated account's own personal profile (read-only).
func (e *Engine) GetOwnProfile(ctx context.Context, accountID string, req provider.GetOwnProfileRequest) (domain.OwnProfile, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.OwnProfile{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	defer release()

	port, err := requirePort[provider.ProfilePort](ctx, rt.driver, "ProfilePort", capability.ProfileRead)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	return checked(port.GetOwnProfile(ctx, req))
}

// UpdateOwnProfile patches mutable fields on the authenticated account's profile.
func (e *Engine) UpdateOwnProfile(ctx context.Context, accountID string, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.OwnProfile{}, err
	}
	if err := validateMediaRefs(nil, req.Avatar); err != nil {
		return domain.OwnProfile{}, err
	}
	if err := validateMediaRefs(nil, req.Cover); err != nil {
		return domain.OwnProfile{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	defer release()

	port, err := requirePort[provider.ProfilePort](ctx, rt.driver, "ProfilePort", capability.ProfileWrite)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	profile, err := port.UpdateOwnProfile(ctx, req)
	if err != nil {
		return domain.OwnProfile{}, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return profile, nil
}

// GetTextStatus retrieves the account's currently active personal text status (read-only).
func (e *Engine) GetTextStatus(ctx context.Context, accountID string) (domain.TextStatus, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.TextStatus{}, err
	}
	defer release()

	port, err := requirePort[provider.ProfilePort](ctx, rt.driver, "ProfilePort", capability.ProfileStatus)
	if err != nil {
		return domain.TextStatus{}, err
	}
	return checked(port.GetTextStatus(ctx))
}

// SetTextStatus publishes or replaces the account's personal text status with idempotency protection.
func (e *Engine) SetTextStatus(ctx context.Context, accountID string, req provider.SetTextStatusRequest) (domain.TextStatus, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.TextStatus{}, err
	}
	release, _, rt, err := e.beginKeyedWrite(ctx, accountID)
	if err != nil {
		return domain.TextStatus{}, err
	}
	defer release()

	port, err := requirePort[provider.ProfilePort](ctx, rt.driver, "ProfilePort", capability.ProfileStatus)
	if err != nil {
		return domain.TextStatus{}, err
	}
	return runIdempotent(ctx, e, accountID, "SetTextStatus", req.IdempotencyKey, req, func() (domain.TextStatus, error) {
		status, err := port.SetTextStatus(ctx, req)
		if err != nil {
			return domain.TextStatus{}, domain.NormalizeError(err)
		}
		e.recordWriteCooldown(ctx, accountID)
		return status, nil
	})
}

// ClearTextStatus ends the account's currently active personal text status.
func (e *Engine) ClearTextStatus(ctx context.Context, accountID string) error {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return err
	}
	defer release()

	port, err := requirePort[provider.ProfilePort](ctx, rt.driver, "ProfilePort", capability.ProfileStatus)
	if err != nil {
		return err
	}
	if err := port.ClearTextStatus(ctx); err != nil {
		return domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return nil
}

// SetTyping sends or clears a typing/recording indicator. It enforces WriteEnabled
// and respects active cooldowns via beginOp(..., true), but intentionally does NOT
// start a new cooldown window so an immediately following SendMessage is not blocked.
func (e *Engine) SetTyping(ctx context.Context, accountID string, req provider.SetTypingRequest) (provider.SetTypingResult, error) {
	if err := req.Extras.Validate(); err != nil {
		return provider.SetTypingResult{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return provider.SetTypingResult{}, err
	}
	defer release()

	port, err := requirePort[provider.ProfilePort](ctx, rt.driver, "ProfilePort", capability.PresenceTyping)
	if err != nil {
		return provider.SetTypingResult{}, err
	}
	return checked(port.SetTyping(ctx, req))
}

// -----------------------------------------------------------------------------
// ConversationPort dispatch
// -----------------------------------------------------------------------------

// SearchMessages searches stored messages across one or all conversations (read-only).
func (e *Engine) SearchMessages(ctx context.Context, accountID string, req provider.SearchMessagesRequest) (provider.ListMessagesResult, error) {
	if err := req.Extras.Validate(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.MessagingSearch)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	return checked(port.SearchMessages(ctx, req))
}

// TranslateMessage translates or clears a message translation (read-only).
func (e *Engine) TranslateMessage(ctx context.Context, accountID string, req provider.TranslateMessageRequest) (domain.MessageTranslation, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.MessageTranslation{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.MessageTranslation{}, err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.MessagingTranslate)
	if err != nil {
		return domain.MessageTranslation{}, err
	}
	return checked(port.TranslateMessage(ctx, req))
}

// TranscribeMessage requests voice-to-text transcription for an audio message (read-only).
func (e *Engine) TranscribeMessage(ctx context.Context, accountID string, req provider.TranscribeMessageRequest) (domain.MessageTranscript, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.MessageTranscript{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.MessageTranscript{}, err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.MessagingTranscribe)
	if err != nil {
		return domain.MessageTranscript{}, err
	}
	return checked(port.TranscribeMessage(ctx, req))
}

// SetTargetSettings updates conversation mute, pin, fold, or unread mark flags.
func (e *Engine) SetTargetSettings(ctx context.Context, accountID string, req provider.SetTargetSettingsRequest) (domain.Target, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Target{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Target{}, err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.DirectoryTargetSettings)
	if err != nil {
		return domain.Target{}, err
	}
	target, err := port.SetTargetSettings(ctx, req)
	if err != nil {
		return domain.Target{}, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return target, nil
}

// CreateRoom creates a new group room with idempotency protection.
func (e *Engine) CreateRoom(ctx context.Context, accountID string, req provider.CreateRoomRequest) (domain.Room, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Room{}, err
	}
	release, _, rt, err := e.beginKeyedWrite(ctx, accountID)
	if err != nil {
		return domain.Room{}, err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.RoomCreate)
	if err != nil {
		return domain.Room{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "room"); err != nil {
		return domain.Room{}, err
	}
	return runIdempotent(ctx, e, accountID, "CreateRoom", req.IdempotencyKey, req, func() (domain.Room, error) {
		room, err := port.CreateRoom(ctx, req)
		if err != nil {
			return domain.Room{}, domain.NormalizeError(err)
		}
		e.recordWriteCooldown(ctx, accountID)
		return room, nil
	})
}

// LeaveRoom leaves a joined group room with optional idempotency protection.
func (e *Engine) LeaveRoom(ctx context.Context, accountID string, req provider.LeaveRoomRequest) error {
	if err := req.Extras.Validate(); err != nil {
		return err
	}
	release, _, rt, err := e.beginKeyedWrite(ctx, accountID)
	if err != nil {
		return err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.RoomLeave)
	if err != nil {
		return err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "room"); err != nil {
		return err
	}
	_, err = runIdempotent(ctx, e, accountID, "LeaveRoom", req.IdempotencyKey, req, func() (struct{}, error) {
		if err := port.LeaveRoom(ctx, req); err != nil {
			return struct{}{}, domain.NormalizeError(err)
		}
		e.recordWriteCooldown(ctx, accountID)
		return struct{}{}, nil
	})
	return err
}

// UpdateRoomSettings updates group settings, admins, personal name/remark, or invite QR.
func (e *Engine) UpdateRoomSettings(ctx context.Context, accountID string, req provider.UpdateRoomSettingsRequest) (domain.Room, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Room{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Room{}, err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.RoomSettings)
	if err != nil {
		return domain.Room{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "room"); err != nil {
		return domain.Room{}, err
	}
	room, err := port.UpdateRoomSettings(ctx, req)
	if err != nil {
		return domain.Room{}, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return room, nil
}

// GetRoomQRCode retrieves a group room's invite QR code URL and/or PNG image (read-only).
func (e *Engine) GetRoomQRCode(ctx context.Context, accountID, roomID string) (domain.RoomQRCode, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.RoomQRCode{}, err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.RoomQRCode)
	if err != nil {
		return domain.RoomQRCode{}, err
	}
	return checked(port.GetRoomQRCode(ctx, roomID))
}

// UpdateContact updates rich contact metadata, labels, star/block, or feed privacy flags.
func (e *Engine) UpdateContact(ctx context.Context, accountID string, req provider.UpdateContactRequest) (domain.Contact, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Contact{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Contact{}, err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.DirectoryContactManage)
	if err != nil {
		return domain.Contact{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "contact"); err != nil {
		return domain.Contact{}, err
	}
	contact, err := port.UpdateContact(ctx, req)
	if err != nil {
		return domain.Contact{}, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return contact, nil
}

// ListContactLabels lists contact labels/tags for an account (read-only).
func (e *Engine) ListContactLabels(ctx context.Context, accountID string) ([]domain.ContactLabel, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return nil, err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.DirectoryLabelsRead)
	if err != nil {
		return nil, err
	}
	return checked(port.ListContactLabels(ctx))
}

// CreateContactLabel creates a new contact label/tag with write, cooldown, and idempotency guardrails.
func (e *Engine) CreateContactLabel(ctx context.Context, accountID string, req provider.CreateContactLabelRequest) (domain.ContactLabel, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.ContactLabel{}, err
	}
	release, _, rt, err := e.beginKeyedWrite(ctx, accountID)
	if err != nil {
		return domain.ContactLabel{}, err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.DirectoryContactManage)
	if err != nil {
		return domain.ContactLabel{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "contact"); err != nil {
		return domain.ContactLabel{}, err
	}
	return runIdempotent(ctx, e, accountID, "CreateContactLabel", req.IdempotencyKey, req, func() (domain.ContactLabel, error) {
		lbl, err := port.CreateContactLabel(ctx, req)
		if err != nil {
			return domain.ContactLabel{}, domain.NormalizeError(err)
		}
		e.recordWriteCooldown(ctx, accountID)
		return lbl, nil
	})
}

// DeleteContactLabel removes a contact label/tag by ID or name with write and cooldown guardrails.
func (e *Engine) DeleteContactLabel(ctx context.Context, accountID string, req provider.DeleteContactLabelRequest) error {
	if err := req.Extras.Validate(); err != nil {
		return err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.DirectoryContactManage)
	if err != nil {
		return err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "contact"); err != nil {
		return err
	}
	if err := port.DeleteContactLabel(ctx, req); err != nil {
		return domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return nil
}

// ListFriendRequests lists incoming and outgoing friend requests (read-only).
func (e *Engine) ListFriendRequests(ctx context.Context, accountID string, req provider.ListFriendRequestsRequest) (provider.ListFriendRequestsResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return provider.ListFriendRequestsResult{}, err
	}
	defer release()

	port, err := requirePort[provider.ConversationPort](ctx, rt.driver, "ConversationPort", capability.RoomFriendshipRead)
	if err != nil {
		return provider.ListFriendRequestsResult{}, err
	}
	return checked(port.ListFriendRequests(ctx, req))
}
