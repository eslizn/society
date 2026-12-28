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
	if eng != nil {
		c.closeTimeout = eng.DrainTimeout()
	}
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
		return domain.BlobMeta{}, false, domain.NormalizeError(err)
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

func (l *localBackend) UploadMedia(ctx context.Context, accountID string, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := l.requireEngine(); err != nil {
		return domain.MediaRef{}, err
	}
	return l.eng.UploadMedia(ctx, accountID, req)
}

func (l *localBackend) DownloadMedia(ctx context.Context, accountID string, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := l.requireEngine(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	return l.eng.DownloadMedia(ctx, accountID, ref)
}

func (l *localBackend) ResolveMediaRef(ctx context.Context, accountID string, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := l.requireEngine(); err != nil {
		return domain.MediaRef{}, err
	}
	return l.eng.ResolveMediaRef(ctx, accountID, ref)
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

// Profile & Presence

func (l *localBackend) GetOwnProfile(ctx context.Context, accountID string, req provider.GetOwnProfileRequest) (domain.OwnProfile, error) {
	if err := l.requireEngine(); err != nil {
		return domain.OwnProfile{}, err
	}
	return l.eng.GetOwnProfile(ctx, accountID, req)
}

func (l *localBackend) UpdateOwnProfile(ctx context.Context, accountID string, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	if err := l.requireEngine(); err != nil {
		return domain.OwnProfile{}, err
	}
	return l.eng.UpdateOwnProfile(ctx, accountID, req)
}

func (l *localBackend) GetTextStatus(ctx context.Context, accountID string) (domain.TextStatus, error) {
	if err := l.requireEngine(); err != nil {
		return domain.TextStatus{}, err
	}
	return l.eng.GetTextStatus(ctx, accountID)
}

func (l *localBackend) SetTextStatus(ctx context.Context, accountID string, req provider.SetTextStatusRequest) (domain.TextStatus, error) {
	if err := l.requireEngine(); err != nil {
		return domain.TextStatus{}, err
	}
	return l.eng.SetTextStatus(ctx, accountID, req)
}

func (l *localBackend) ClearTextStatus(ctx context.Context, accountID string) error {
	if err := l.requireEngine(); err != nil {
		return err
	}
	return l.eng.ClearTextStatus(ctx, accountID)
}

func (l *localBackend) SetTyping(ctx context.Context, accountID string, req provider.SetTypingRequest) (provider.SetTypingResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.SetTypingResult{}, err
	}
	return l.eng.SetTyping(ctx, accountID, req)
}

// Conversation Extensions

func (l *localBackend) SearchMessages(ctx context.Context, accountID string, req provider.SearchMessagesRequest) (provider.ListMessagesResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	return l.eng.SearchMessages(ctx, accountID, req)
}

func (l *localBackend) TranslateMessage(ctx context.Context, accountID string, req provider.TranslateMessageRequest) (domain.MessageTranslation, error) {
	if err := l.requireEngine(); err != nil {
		return domain.MessageTranslation{}, err
	}
	return l.eng.TranslateMessage(ctx, accountID, req)
}

func (l *localBackend) TranscribeMessage(ctx context.Context, accountID string, req provider.TranscribeMessageRequest) (domain.MessageTranscript, error) {
	if err := l.requireEngine(); err != nil {
		return domain.MessageTranscript{}, err
	}
	return l.eng.TranscribeMessage(ctx, accountID, req)
}

func (l *localBackend) SetTargetSettings(ctx context.Context, accountID string, req provider.SetTargetSettingsRequest) (domain.Target, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Target{}, err
	}
	return l.eng.SetTargetSettings(ctx, accountID, req)
}

func (l *localBackend) CreateRoom(ctx context.Context, accountID string, req provider.CreateRoomRequest) (domain.Room, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Room{}, err
	}
	return l.eng.CreateRoom(ctx, accountID, req)
}

func (l *localBackend) LeaveRoom(ctx context.Context, accountID string, req provider.LeaveRoomRequest) error {
	if err := l.requireEngine(); err != nil {
		return err
	}
	return l.eng.LeaveRoom(ctx, accountID, req)
}

func (l *localBackend) UpdateRoomSettings(ctx context.Context, accountID string, req provider.UpdateRoomSettingsRequest) (domain.Room, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Room{}, err
	}
	return l.eng.UpdateRoomSettings(ctx, accountID, req)
}

func (l *localBackend) GetRoomQRCode(ctx context.Context, accountID, roomID string) (domain.RoomQRCode, error) {
	if err := l.requireEngine(); err != nil {
		return domain.RoomQRCode{}, err
	}
	return l.eng.GetRoomQRCode(ctx, accountID, roomID)
}

func (l *localBackend) UpdateContact(ctx context.Context, accountID string, req provider.UpdateContactRequest) (domain.Contact, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Contact{}, err
	}
	return l.eng.UpdateContact(ctx, accountID, req)
}

func (l *localBackend) ListContactLabels(ctx context.Context, accountID string) ([]domain.ContactLabel, error) {
	if err := l.requireEngine(); err != nil {
		return nil, err
	}
	return l.eng.ListContactLabels(ctx, accountID)
}

func (l *localBackend) CreateContactLabel(ctx context.Context, accountID string, req provider.CreateContactLabelRequest) (domain.ContactLabel, error) {
	if err := l.requireEngine(); err != nil {
		return domain.ContactLabel{}, err
	}
	return l.eng.CreateContactLabel(ctx, accountID, req)
}

func (l *localBackend) DeleteContactLabel(ctx context.Context, accountID string, req provider.DeleteContactLabelRequest) error {
	if err := l.requireEngine(); err != nil {
		return err
	}
	return l.eng.DeleteContactLabel(ctx, accountID, req)
}

func (l *localBackend) ListFriendRequests(ctx context.Context, accountID string, req provider.ListFriendRequestsRequest) (provider.ListFriendRequestsResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.ListFriendRequestsResult{}, err
	}
	return l.eng.ListFriendRequests(ctx, accountID, req)
}

// Feed, Articles & Subscriptions

func (l *localBackend) ListFeed(ctx context.Context, accountID string, req provider.ListFeedRequest) (provider.ListFeedResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.ListFeedResult{}, err
	}
	return l.eng.ListFeed(ctx, accountID, req)
}

func (l *localBackend) GetFeedItem(ctx context.Context, accountID string, req provider.GetFeedItemRequest) (domain.Publication, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Publication{}, err
	}
	return l.eng.GetFeedItem(ctx, accountID, req)
}

func (l *localBackend) PinFeedItem(ctx context.Context, accountID string, req provider.PinFeedItemRequest) (domain.Publication, error) {
	if err := l.requireEngine(); err != nil {
		return domain.Publication{}, err
	}
	return l.eng.PinFeedItem(ctx, accountID, req)
}

func (l *localBackend) ReadArticle(ctx context.Context, accountID string, req provider.ReadArticleRequest) (domain.ArticleContent, error) {
	if err := l.requireEngine(); err != nil {
		return domain.ArticleContent{}, err
	}
	return l.eng.ReadArticle(ctx, accountID, req)
}

func (l *localBackend) ListSubscriptions(ctx context.Context, accountID string, req provider.ListSubscriptionsRequest) (provider.ListSubscriptionsResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	return l.eng.ListSubscriptions(ctx, accountID, req)
}

func (l *localBackend) HandleSubscription(ctx context.Context, accountID string, req provider.HandleSubscriptionRequest) (provider.HandleSubscriptionResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	return l.eng.HandleSubscription(ctx, accountID, req)
}

// Collections

func (l *localBackend) ListCollections(ctx context.Context, accountID string, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	return l.eng.ListCollections(ctx, accountID, req)
}

func (l *localBackend) GetCollection(ctx context.Context, accountID, itemID string) (domain.CollectionItem, error) {
	if err := l.requireEngine(); err != nil {
		return domain.CollectionItem{}, err
	}
	return l.eng.GetCollection(ctx, accountID, itemID)
}

func (l *localBackend) SaveCollection(ctx context.Context, accountID string, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := l.requireEngine(); err != nil {
		return domain.CollectionItem{}, err
	}
	return l.eng.SaveCollection(ctx, accountID, req)
}

func (l *localBackend) UpdateCollection(ctx context.Context, accountID string, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	if err := l.requireEngine(); err != nil {
		return domain.CollectionItem{}, err
	}
	return l.eng.UpdateCollection(ctx, accountID, req)
}

func (l *localBackend) DeleteCollection(ctx context.Context, accountID, itemID string) error {
	if err := l.requireEngine(); err != nil {
		return err
	}
	return l.eng.DeleteCollection(ctx, accountID, itemID)
}

func (l *localBackend) ListCollectionTags(ctx context.Context, accountID string) ([]domain.CollectionTag, error) {
	if err := l.requireEngine(); err != nil {
		return nil, err
	}
	return l.eng.ListCollectionTags(ctx, accountID)
}

// Payments

func (l *localBackend) ListPayments(ctx context.Context, accountID string, req provider.ListPaymentsRequest) (provider.ListPaymentsResult, error) {
	if err := l.requireEngine(); err != nil {
		return provider.ListPaymentsResult{}, err
	}
	return l.eng.ListPayments(ctx, accountID, req)
}

func (l *localBackend) GetPayment(ctx context.Context, accountID string, req provider.GetPaymentRequest) (domain.PaymentItem, error) {
	if err := l.requireEngine(); err != nil {
		return domain.PaymentItem{}, err
	}
	return l.eng.GetPayment(ctx, accountID, req)
}

func (l *localBackend) HandlePayment(ctx context.Context, accountID string, req provider.HandlePaymentRequest) (domain.PaymentActionResult, error) {
	if err := l.requireEngine(); err != nil {
		return domain.PaymentActionResult{}, err
	}
	return l.eng.HandlePayment(ctx, accountID, req)
}

// Close is a no-op for localBackend because the caller owns Engine.Shutdown.
func (l *localBackend) Close(_ context.Context) error { return nil }

func (l *localBackend) GetIdempotencyStatus(ctx context.Context, ref engine.IdempotencyRef) (engine.IdempotencyStatus, error) {
	if err := l.requireEngine(); err != nil {
		return engine.IdempotencyStatus{}, err
	}
	return l.eng.GetIdempotencyStatus(ctx, ref)
}
func (l *localBackend) ResolveIdempotency(ctx context.Context, ref engine.IdempotencyRef, attemptID string, outcome domain.IdempotencyState) error {
	if err := l.requireEngine(); err != nil {
		return err
	}
	return l.eng.ResolveIdempotency(ctx, ref, attemptID, outcome)
}
