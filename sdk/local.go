package sdk

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
)

const defaultLocalMaxUploadBytes int64 = 64 << 20 // 64 MiB

type localBackend struct {
	eng            *engine.Engine
	maxUploadBytes int64
}

var _ Backend = (*localBackend)(nil)

// NewLocal constructs an in-process *Client directly backed by eng with zero
// serialization or network overhead.
func NewLocal(eng *engine.Engine, opts ...Option) *Client {
	lb := &localBackend{
		eng:            eng,
		maxUploadBytes: defaultLocalMaxUploadBytes,
	}
	c := NewFromBackend(lb, opts...)
	if c.maxUploadBytes > 0 {
		lb.maxUploadBytes = c.maxUploadBytes
	}
	return c
}

func (l *localBackend) requireEngine() error {
	if l == nil || l.eng == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "sdk local backend requires non-nil engine")
	}
	return nil
}

// Providers

func (l *localBackend) ListProviders(_ context.Context, filter engine.ProviderFilter) ([]provider.ProviderDescriptor, error) {
	if err := l.requireEngine(); err != nil {
		return nil, err
	}
	return l.eng.ListProviders(filter), nil
}

func (l *localBackend) GetProvider(_ context.Context, providerID string) (provider.ProviderDescriptor, error) {
	if err := l.requireEngine(); err != nil {
		return provider.ProviderDescriptor{}, err
	}
	return l.eng.GetProvider(providerID)
}

// Accounts & Auth

func (l *localBackend) ListAccounts(ctx context.Context, filter storage.AccountFilter) ([]domain.Account, error) {
	if err := l.requireEngine(); err != nil {
		return nil, err
	}
	return l.eng.ListAccounts(ctx, filter)
}

func (l *localBackend) GetAccount(ctx context.Context, accountID string) (domain.Account, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Account{}, err
	}
	return l.eng.GetAccount(ctx, accountID)
}

func (l *localBackend) CreateAccount(ctx context.Context, req engine.CreateAccountRequest) (domain.Account, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Account{}, err
	}
	return l.eng.CreateAccount(ctx, req)
}

func (l *localBackend) UpdateAccount(ctx context.Context, req engine.UpdateAccountRequest) (domain.Account, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Account{}, err
	}
	return l.eng.UpdateAccount(ctx, req)
}

func (l *localBackend) DeleteAccount(ctx context.Context, accountID string, force bool) error {
	if err := l.requireEngine(); err != nil {
		return err
	}
	return l.eng.DeleteAccount(ctx, accountID, force)
}

func (l *localBackend) StartAccount(ctx context.Context, accountID string) (domain.Account, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Account{}, err
	}
	return l.eng.StartAccount(ctx, accountID)
}

func (l *localBackend) StopAccount(ctx context.Context, accountID string) (domain.Account, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Account{}, err
	}
	return l.eng.StopAccount(ctx, accountID)
}

func (l *localBackend) SetWriteEnabled(ctx context.Context, accountID string, enabled bool, reason string) (domain.Account, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Account{}, err
	}
	return l.eng.SetWriteEnabled(ctx, accountID, enabled, reason)
}

func (l *localBackend) SetCooldown(ctx context.Context, accountID string, cooldown time.Duration) (domain.Account, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Account{}, err
	}
	return l.eng.SetCooldown(ctx, accountID, cooldown)
}

func (l *localBackend) GetCapabilities(ctx context.Context, accountID string) (capability.Report, error) {
	if err := l.requireEngine(); err != nil {
		return capability.Report{}, err
	}
	return l.eng.GetCapabilities(ctx, accountID)
}

func (l *localBackend) StartAuth(ctx context.Context, accountID string, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := l.requireEngine(); err != nil {
		return domain.AuthChallenge{}, err
	}
	return l.eng.StartAuth(ctx, accountID, req)
}

func (l *localBackend) SubmitAuth(ctx context.Context, accountID string, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if err := l.requireEngine(); err != nil {
		return domain.AuthChallenge{}, err
	}
	return l.eng.SubmitAuth(ctx, accountID, sub)
}

func (l *localBackend) WatchAuth(ctx context.Context, accountID, sessionID string) (<-chan domain.AuthChallenge, error) {
	if err := l.requireEngine(); err != nil {
		return nil, err
	}
	return l.eng.WatchAuth(ctx, accountID, sessionID)
}

func (l *localBackend) LogoutAccount(ctx context.Context, accountID string) (domain.Account, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Account{}, err
	}
	return l.eng.LogoutAccount(ctx, accountID)
}

// Messaging

func (l *localBackend) SendMessage(ctx context.Context, accountID string, req provider.SendMessageRequest) (domain.Message, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Message{}, err
	}
	return l.eng.SendMessage(ctx, accountID, req)
}

func (l *localBackend) ReplyMessage(ctx context.Context, accountID string, req provider.ReplyMessageRequest) (domain.Message, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Message{}, err
	}
	return l.eng.ReplyMessage(ctx, accountID, req)
}

func (l *localBackend) RecallMessage(ctx context.Context, accountID string, req provider.RecallMessageRequest) error {
	if err := l.requireEngine(); err != nil {
		return err
	}
	return l.eng.RecallMessage(ctx, accountID, req)
}

func (l *localBackend) EditMessage(ctx context.Context, accountID string, req provider.EditMessageRequest) (domain.Message, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Message{}, err
	}
	return l.eng.EditMessage(ctx, accountID, req)
}

func (l *localBackend) ForwardMessage(ctx context.Context, accountID string, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if err := l.requireEngine(); err != nil {
		return nil, err
	}
	return l.eng.ForwardMessage(ctx, accountID, req)
}

func (l *localBackend) ListMessages(ctx context.Context, accountID string, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	return l.eng.ListMessages(ctx, accountID, req)
}

func (l *localBackend) MarkRead(ctx context.Context, accountID string, req provider.MarkReadRequest) error {
	if err := l.requireEngine(); err != nil {
		return err
	}
	return l.eng.MarkRead(ctx, accountID, req)
}

// Directory

func (l *localBackend) ListTargets(ctx context.Context, accountID string, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.ListTargetsResult{}, err
	}
	return l.eng.ListTargets(ctx, accountID, req)
}

func (l *localBackend) GetContact(ctx context.Context, accountID, contactID string) (domain.Contact, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Contact{}, err
	}
	return l.eng.GetContact(ctx, accountID, contactID)
}

func (l *localBackend) SearchContacts(ctx context.Context, accountID string, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.SearchContactsResult{}, err
	}
	return l.eng.SearchContacts(ctx, accountID, req)
}

func (l *localBackend) SetContactAlias(ctx context.Context, accountID, contactID, alias string) (domain.Contact, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Contact{}, err
	}
	return l.eng.SetContactAlias(ctx, accountID, contactID, alias)
}

func (l *localBackend) SyncDirectory(ctx context.Context, accountID string, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	return l.eng.SyncDirectory(ctx, accountID, req)
}

func (l *localBackend) HandleFriendship(ctx context.Context, accountID string, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.HandleFriendshipResult{}, err
	}
	return l.eng.HandleFriendship(ctx, accountID, req)
}

// Room Moderation

func (l *localBackend) GetRoom(ctx context.Context, accountID, roomID string) (domain.Room, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Room{}, err
	}
	return l.eng.GetRoom(ctx, accountID, roomID)
}

func (l *localBackend) ListRoomMembers(ctx context.Context, accountID string, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	return l.eng.ListRoomMembers(ctx, accountID, req)
}

func (l *localBackend) AddRoomMembers(ctx context.Context, accountID string, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	return l.eng.AddRoomMembers(ctx, accountID, req)
}

func (l *localBackend) RemoveRoomMembers(ctx context.Context, accountID string, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	return l.eng.RemoveRoomMembers(ctx, accountID, req)
}

func (l *localBackend) SetRoomTopic(ctx context.Context, accountID, roomID, topic string) (domain.Room, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Room{}, err
	}
	return l.eng.SetRoomTopic(ctx, accountID, roomID, topic)
}

func (l *localBackend) SetRoomAnnounce(ctx context.Context, accountID, roomID, announcement string) (domain.Room, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Room{}, err
	}
	return l.eng.SetRoomAnnounce(ctx, accountID, roomID, announcement)
}

func (l *localBackend) RestrictMember(ctx context.Context, accountID string, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.RestrictMemberResult{}, err
	}
	return l.eng.RestrictMember(ctx, accountID, req)
}

func (l *localBackend) PinMessage(ctx context.Context, accountID string, req provider.PinMessageRequest) (bool, error) {
	if err := l.requireEngine(); err != nil {
		return false, err
	}
	return l.eng.PinMessage(ctx, accountID, req)
}

// Publishing

func (l *localBackend) PublishContent(ctx context.Context, accountID string, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Publication{}, err
	}
	return l.eng.PublishContent(ctx, accountID, req)
}

func (l *localBackend) SaveDraft(ctx context.Context, accountID string, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	if err := l.requireEngine(); err != nil {
		return domain.ContentDraft{}, err
	}
	return l.eng.SaveDraft(ctx, accountID, req)
}

func (l *localBackend) SchedulePublish(ctx context.Context, accountID string, req provider.SchedulePublishRequest) (domain.Publication, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Publication{}, err
	}
	return l.eng.SchedulePublish(ctx, accountID, req)
}

func (l *localBackend) GetPublishStatus(ctx context.Context, accountID, publicationID string) (domain.Publication, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Publication{}, err
	}
	return l.eng.GetPublishStatus(ctx, accountID, publicationID)
}

func (l *localBackend) DeletePublication(ctx context.Context, accountID string, req provider.DeletePublicationRequest) error {
	if err := l.requireEngine(); err != nil {
		return err
	}
	return l.eng.DeletePublication(ctx, accountID, req)
}

// Engagement & Analytics

func (l *localBackend) ListComments(ctx context.Context, accountID string, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	return l.eng.ListComments(ctx, accountID, req)
}

func (l *localBackend) ReplyComment(ctx context.Context, accountID string, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Comment{}, err
	}
	return l.eng.ReplyComment(ctx, accountID, req)
}

func (l *localBackend) DeleteComment(ctx context.Context, accountID string, req provider.DeleteCommentRequest) error {
	if err := l.requireEngine(); err != nil {
		return err
	}
	return l.eng.DeleteComment(ctx, accountID, req)
}

func (l *localBackend) PinComment(ctx context.Context, accountID string, req provider.PinCommentRequest) (domain.Comment, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Comment{}, err
	}
	return l.eng.PinComment(ctx, accountID, req)
}

func (l *localBackend) SetReaction(ctx context.Context, accountID string, req provider.SetReactionRequest) (bool, error) {
	if err := l.requireEngine(); err != nil {
		return false, err
	}
	return l.eng.SetReaction(ctx, accountID, req)
}

func (l *localBackend) GetAccountMetrics(ctx context.Context, accountID string, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if err := l.requireEngine(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	return l.eng.GetAccountMetrics(ctx, accountID, req)
}

func (l *localBackend) GetContentMetrics(ctx context.Context, accountID string, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if err := l.requireEngine(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	return l.eng.GetContentMetrics(ctx, accountID, req)
}

// Media Blobs

func (l *localBackend) UploadBlob(ctx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, bool, error) {
	if err := l.requireEngine(); err != nil {
		return domain.BlobMeta{}, false, err
	}
	if r == nil {
		return domain.BlobMeta{}, false, domain.WrapError(domain.ErrInvalidArgument, "upload reader must not be nil")
	}
	if err := meta.Extras.Validate(); err != nil {
		return domain.BlobMeta{}, false, err
	}
	limit := l.maxUploadBytes
	if limit <= 0 {
		limit = defaultLocalMaxUploadBytes
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return domain.BlobMeta{}, false, err
	}
	if int64(len(data)) > limit {
		return domain.BlobMeta{}, false, domain.WrapError(
			domain.ErrPayloadTooLarge,
			fmt.Sprintf("uploaded blob exceeds maximum %d bytes", limit),
		)
	}
	return l.eng.UploadBlob(ctx, meta, data)
}

func (l *localBackend) DownloadBlob(ctx context.Context, sha256 string) (io.ReadCloser, domain.BlobMeta, error) {
	if err := l.requireEngine(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	return l.eng.DownloadBlob(ctx, sha256)
}

func (l *localBackend) GetBlobMeta(ctx context.Context, sha256 string) (domain.BlobMeta, error) {
	if err := l.requireEngine(); err != nil {
		return domain.BlobMeta{}, err
	}
	return l.eng.GetBlobMeta(ctx, sha256)
}

func (l *localBackend) CreateSignedURL(ctx context.Context, sha256 string, ttl time.Duration) (string, time.Time, error) {
	if err := l.requireEngine(); err != nil {
		return "", time.Time{}, err
	}
	return l.eng.CreateSignedMediaURL(ctx, sha256, ttl)
}

// Events

func (l *localBackend) SubscribeEvents(ctx context.Context, opts engine.SubscribeOptions) (<-chan engine.EventFrame, error) {
	if err := l.requireEngine(); err != nil {
		return nil, err
	}
	return l.eng.SubscribeEvents(ctx, opts)
}

// Close is a no-op for localBackend because the caller owns Engine.Shutdown.
func (l *localBackend) Close(_ context.Context) error { return nil }
