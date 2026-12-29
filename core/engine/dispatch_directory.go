package engine

import (
	"context"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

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
	return checked(port.ListTargets(ctx, req))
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
	return checked(port.GetContact(ctx, contactID))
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
	return checked(port.SearchContacts(ctx, req))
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
		return domain.Contact{}, domain.NormalizeError(err)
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
	return checked(port.SyncDirectory(ctx, req))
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
		return provider.HandleFriendshipResult{}, domain.NormalizeError(err)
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
	return checked(port.GetRoom(ctx, roomID))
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
	return checked(port.ListRoomMembers(ctx, req))
}

// AddRoomMembers invites or adds members to a group room.
func (e *Engine) AddRoomMembers(ctx context.Context, accountID string, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := req.Extras.Validate(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	defer release()

	port, err := requirePort[provider.RoomModerationPort](ctx, rt.driver, "RoomModerationPort", capability.RoomMembers)
	if err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "room"); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	res, err := port.AddRoomMembers(ctx, req)
	if err != nil {
		return provider.RoomMembersMutationResult{}, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return res, nil
}

// RemoveRoomMembers removes members from a group room.
func (e *Engine) RemoveRoomMembers(ctx context.Context, accountID string, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := req.Extras.Validate(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	defer release()

	port, err := requirePort[provider.RoomModerationPort](ctx, rt.driver, "RoomModerationPort", capability.RoomMembers)
	if err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "room"); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	res, err := port.RemoveRoomMembers(ctx, req)
	if err != nil {
		return provider.RoomMembersMutationResult{}, domain.NormalizeError(err)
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
		return domain.Room{}, domain.NormalizeError(err)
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
		return domain.Room{}, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return room, nil
}

// RestrictMember applies or lifts a mute/ban/kick moderation restriction.
func (e *Engine) RestrictMember(ctx context.Context, accountID string, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	if err := req.Extras.Validate(); err != nil {
		return provider.RestrictMemberResult{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return provider.RestrictMemberResult{}, err
	}
	defer release()

	port, err := requirePort[provider.RoomModerationPort](ctx, rt.driver, "RoomModerationPort", capability.RoomModerate)
	if err != nil {
		return provider.RestrictMemberResult{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "room"); err != nil {
		return provider.RestrictMemberResult{}, err
	}
	res, err := port.RestrictMember(ctx, req)
	if err != nil {
		return provider.RestrictMemberResult{}, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return res, nil
}

// PinMessage pins or unpins a message in a conversation.
func (e *Engine) PinMessage(ctx context.Context, accountID string, req provider.PinMessageRequest) (bool, error) {
	if err := req.Extras.Validate(); err != nil {
		return false, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return false, err
	}
	defer release()

	port, err := requirePort[provider.RoomModerationPort](ctx, rt.driver, "RoomModerationPort", capability.RoomPin)
	if err != nil {
		return false, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "room"); err != nil {
		return false, err
	}
	pinned, err := port.PinMessage(ctx, req)
	if err != nil {
		return false, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return pinned, nil
}
