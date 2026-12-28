package sdk

import (
	"context"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// Typed Capability Sub-Clients
// -----------------------------------------------------------------------------

// MessagingClient exposes symmetrical messaging operations bound to one account.
type MessagingClient struct {
	b         Backend
	accountID string
}

// SendText is a Wechaty-style convenience helper for sending a plain text message.
func (m *MessagingClient) SendText(ctx context.Context, targetID, text string, idempotencyKey ...string) (domain.Message, error) {
	req := provider.SendMessageRequest{
		TargetID: targetID,
		Kind:     domain.MessageKindText,
		Text:     text,
	}
	if len(idempotencyKey) > 0 {
		req.IdempotencyKey = idempotencyKey[0]
	}
	return m.b.SendMessage(ctx, m.accountID, req)
}

func (m *MessagingClient) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	return m.b.SendMessage(ctx, m.accountID, req)
}

func (m *MessagingClient) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	return m.b.ReplyMessage(ctx, m.accountID, req)
}

func (m *MessagingClient) RecallMessage(ctx context.Context, req provider.RecallMessageRequest) error {
	return m.b.RecallMessage(ctx, m.accountID, req)
}

func (m *MessagingClient) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	return m.b.EditMessage(ctx, m.accountID, req)
}

func (m *MessagingClient) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	return m.b.ForwardMessage(ctx, m.accountID, req)
}

func (m *MessagingClient) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	return m.b.ListMessages(ctx, m.accountID, req)
}

func (m *MessagingClient) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	return m.b.MarkRead(ctx, m.accountID, req)
}

// DirectoryClient exposes conversation target, contact, alias, sync, and friendship operations.
type DirectoryClient struct {
	b         Backend
	accountID string
}

func (d *DirectoryClient) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	return d.b.ListTargets(ctx, d.accountID, req)
}

func (d *DirectoryClient) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	return d.b.GetContact(ctx, d.accountID, contactID)
}

func (d *DirectoryClient) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	return d.b.SearchContacts(ctx, d.accountID, req)
}

func (d *DirectoryClient) SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error) {
	return d.b.SetContactAlias(ctx, d.accountID, contactID, alias)
}

func (d *DirectoryClient) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	return d.b.SyncDirectory(ctx, d.accountID, req)
}

func (d *DirectoryClient) HandleFriendship(ctx context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return d.b.HandleFriendship(ctx, d.accountID, req)
}

// RoomModerationClient exposes group room inspection, membership, and moderation operations.
type RoomModerationClient struct {
	b         Backend
	accountID string
}

func (r *RoomModerationClient) GetRoom(ctx context.Context, roomID string) (domain.Room, error) {
	return r.b.GetRoom(ctx, r.accountID, roomID)
}

func (r *RoomModerationClient) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	return r.b.ListRoomMembers(ctx, r.accountID, req)
}

func (r *RoomModerationClient) AddRoomMembers(ctx context.Context, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	return r.b.AddRoomMembers(ctx, r.accountID, req)
}

func (r *RoomModerationClient) RemoveRoomMembers(ctx context.Context, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	return r.b.RemoveRoomMembers(ctx, r.accountID, req)
}

func (r *RoomModerationClient) SetRoomTopic(ctx context.Context, roomID, topic string) (domain.Room, error) {
	return r.b.SetRoomTopic(ctx, r.accountID, roomID, topic)
}

func (r *RoomModerationClient) SetRoomAnnounce(ctx context.Context, roomID, announcement string) (domain.Room, error) {
	return r.b.SetRoomAnnounce(ctx, r.accountID, roomID, announcement)
}

func (r *RoomModerationClient) RestrictMember(ctx context.Context, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	return r.b.RestrictMember(ctx, r.accountID, req)
}

func (r *RoomModerationClient) PinMessage(ctx context.Context, req provider.PinMessageRequest) (bool, error) {
	return r.b.PinMessage(ctx, r.accountID, req)
}
