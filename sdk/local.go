package sdk

import (
	"context"
	"io"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
)

type localBackend struct {
	eng            *engine.Engine
	maxUploadBytes int64
}

// NewLocal constructs an in-process *Client backed directly by eng.
func NewLocal(eng *engine.Engine, opts ...Option) *Client {
	lb := &localBackend{eng: eng}
	c := NewFromBackend(lb, opts...)
	lb.maxUploadBytes = c.maxUploadBytes
	return c
}

func (l *localBackend) ListProviders(_ context.Context, filter engine.ProviderFilter) ([]provider.ProviderDescriptor, error) {
	return l.eng.ListProviders(filter), nil
}
func (l *localBackend) GetProvider(_ context.Context, providerID string) (provider.ProviderDescriptor, error) {
	return l.eng.GetProvider(providerID)
}
func (l *localBackend) ListAccounts(ctx context.Context, filter storage.AccountFilter) ([]domain.Account, error) {
	return l.eng.ListAccounts(ctx, filter)
}
func (l *localBackend) GetAccount(ctx context.Context, accountID string) (domain.Account, error) {
	return l.eng.GetAccount(ctx, accountID)
}
func (l *localBackend) CreateAccount(ctx context.Context, req engine.CreateAccountRequest) (domain.Account, error) {
	return l.eng.CreateAccount(ctx, req)
}
func (l *localBackend) UpdateAccount(ctx context.Context, req engine.UpdateAccountRequest) (domain.Account, error) {
	return l.eng.UpdateAccount(ctx, req)
}
func (l *localBackend) DeleteAccount(ctx context.Context, accountID string, force bool) error {
	return l.eng.DeleteAccount(ctx, accountID, force)
}
func (l *localBackend) StartAccount(ctx context.Context, accountID string) (domain.Account, error) {
	return l.eng.StartAccount(ctx, accountID)
}
func (l *localBackend) StopAccount(ctx context.Context, accountID string) (domain.Account, error) {
	return l.eng.StopAccount(ctx, accountID)
}
func (l *localBackend) SetWriteEnabled(ctx context.Context, accountID string, enabled bool, reason string) (domain.Account, error) {
	return l.eng.SetWriteEnabled(ctx, accountID, enabled, reason)
}
func (l *localBackend) SetCooldown(ctx context.Context, accountID string, defaultCooldown time.Duration, bucketOverrides map[capability.CooldownBucket]time.Duration) (domain.Account, error) {
	return l.eng.SetCooldown(ctx, accountID, defaultCooldown, bucketOverrides)
}
func (l *localBackend) GetCapabilities(ctx context.Context, accountID string) (capability.Report, error) {
	return l.eng.GetCapabilities(ctx, accountID)
}
func (l *localBackend) StartAuth(ctx context.Context, accountID string, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	return l.eng.StartAuth(ctx, accountID, req)
}
func (l *localBackend) GetAuth(ctx context.Context, accountID, sessionID string) (domain.AuthChallenge, error) {
	return l.eng.GetAuth(ctx, accountID, sessionID)
}
func (l *localBackend) SubmitAuth(ctx context.Context, accountID string, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	return l.eng.SubmitAuth(ctx, accountID, sub)
}
func (l *localBackend) WatchAuth(ctx context.Context, accountID, sessionID string) (<-chan domain.AuthChallenge, error) {
	return l.eng.WatchAuth(ctx, accountID, sessionID)
}
func (l *localBackend) CancelAuth(ctx context.Context, accountID, sessionID string) error {
	return l.eng.CancelAuth(ctx, accountID, sessionID)
}
func (l *localBackend) LogoutAccount(ctx context.Context, accountID string) (domain.Account, error) {
	return l.eng.LogoutAccount(ctx, accountID)
}
func (l *localBackend) GetEntity(ctx context.Context, accountID string, req provider.GetEntityRequest) (domain.Entity, error) {
	return l.eng.GetEntity(ctx, accountID, req)
}
func (l *localBackend) ListEntities(ctx context.Context, accountID string, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	return l.eng.ListEntities(ctx, accountID, req)
}
func (l *localBackend) UpdateEntity(ctx context.Context, accountID string, req provider.UpdateEntityRequest) (domain.Entity, error) {
	return l.eng.UpdateEntity(ctx, accountID, req)
}
func (l *localBackend) SyncEntities(ctx context.Context, accountID string, req provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	return l.eng.SyncEntities(ctx, accountID, req)
}
func (l *localBackend) ListRelations(ctx context.Context, accountID string, req provider.ListRelationsRequest) (provider.ListRelationsResult, error) {
	return l.eng.ListRelations(ctx, accountID, req)
}
func (l *localBackend) ActRelation(ctx context.Context, accountID string, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	return l.eng.ActRelation(ctx, accountID, req)
}
func (l *localBackend) CreateRoom(ctx context.Context, accountID string, req provider.CreateRoomRequest) (domain.Entity, error) {
	return l.eng.CreateRoom(ctx, accountID, req)
}
func (l *localBackend) LeaveRoom(ctx context.Context, accountID string, req provider.LeaveRoomRequest) error {
	return l.eng.LeaveRoom(ctx, accountID, req)
}
func (l *localBackend) ListRoomMembers(ctx context.Context, accountID string, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	return l.eng.ListRoomMembers(ctx, accountID, req)
}
func (l *localBackend) MutateRoomMembers(ctx context.Context, accountID string, req provider.MutateRoomMembersRequest) (provider.MutateRoomMembersResult, error) {
	return l.eng.MutateRoomMembers(ctx, accountID, req)
}
func (l *localBackend) RestrictRoomMember(ctx context.Context, accountID string, req provider.RestrictRoomMemberRequest) (provider.RestrictRoomMemberResult, error) {
	return l.eng.RestrictRoomMember(ctx, accountID, req)
}
func (l *localBackend) SendMessage(ctx context.Context, accountID string, req provider.SendMessageRequest) (domain.Message, error) {
	return l.eng.SendMessage(ctx, accountID, req)
}
func (l *localBackend) ListMessages(ctx context.Context, accountID string, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	return l.eng.ListMessages(ctx, accountID, req)
}
func (l *localBackend) EditMessage(ctx context.Context, accountID string, req provider.EditMessageRequest) (domain.Message, error) {
	return l.eng.EditMessage(ctx, accountID, req)
}
func (l *localBackend) ForwardMessage(ctx context.Context, accountID string, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	return l.eng.ForwardMessage(ctx, accountID, req)
}
func (l *localBackend) SetConversationState(ctx context.Context, accountID string, req provider.SetConversationStateRequest) error {
	return l.eng.SetConversationState(ctx, accountID, req)
}
func (l *localBackend) GetContent(ctx context.Context, accountID string, req provider.GetContentRequest) (domain.Publication, error) {
	return l.eng.GetContent(ctx, accountID, req)
}
func (l *localBackend) ListContent(ctx context.Context, accountID string, req provider.ListContentRequest) (provider.ListContentResult, error) {
	return l.eng.ListContent(ctx, accountID, req)
}
func (l *localBackend) PublishContent(ctx context.Context, accountID string, req provider.PublishContentRequest) (domain.Publication, error) {
	return l.eng.PublishContent(ctx, accountID, req)
}
func (l *localBackend) ListComments(ctx context.Context, accountID string, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	return l.eng.ListComments(ctx, accountID, req)
}
func (l *localBackend) PostComment(ctx context.Context, accountID string, req provider.PostCommentRequest) (domain.Comment, error) {
	return l.eng.PostComment(ctx, accountID, req)
}
func (l *localBackend) SaveDraft(ctx context.Context, accountID string, req engine.SaveDraftRequest) (domain.ContentDraft, error) {
	return l.eng.SaveDraft(ctx, accountID, req)
}
func (l *localBackend) GetDraft(ctx context.Context, accountID, draftID string) (domain.ContentDraft, error) {
	return l.eng.GetDraft(ctx, accountID, draftID)
}
func (l *localBackend) ListDrafts(ctx context.Context, accountID string) ([]domain.ContentDraft, error) {
	return l.eng.ListDrafts(ctx, accountID)
}
func (l *localBackend) DeleteDraft(ctx context.Context, accountID, draftID string) error {
	return l.eng.DeleteDraft(ctx, accountID, draftID)
}
func (l *localBackend) RunDueSchedules(ctx context.Context, accountID string) (int, error) {
	return l.eng.RunDueSchedules(ctx, accountID)
}
func (l *localBackend) SetReaction(ctx context.Context, accountID string, req provider.SetReactionRequest) (bool, error) {
	return l.eng.SetReaction(ctx, accountID, req)
}
func (l *localBackend) SetPinned(ctx context.Context, accountID string, req provider.SetPinnedRequest) (bool, error) {
	return l.eng.SetPinned(ctx, accountID, req)
}
func (l *localBackend) DeleteSubject(ctx context.Context, accountID string, req provider.DeleteSubjectRequest) error {
	return l.eng.DeleteSubject(ctx, accountID, req)
}
func (l *localBackend) ListCollections(ctx context.Context, accountID string, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	return l.eng.ListCollections(ctx, accountID, req)
}
func (l *localBackend) GetCollection(ctx context.Context, accountID string, subject domain.SubjectRef) (domain.CollectionItem, error) {
	return l.eng.GetCollection(ctx, accountID, subject)
}
func (l *localBackend) SaveCollection(ctx context.Context, accountID string, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	return l.eng.SaveCollection(ctx, accountID, req)
}
func (l *localBackend) UpdateCollection(ctx context.Context, accountID string, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	return l.eng.UpdateCollection(ctx, accountID, req)
}
func (l *localBackend) ListTags(ctx context.Context, accountID string, scope domain.TagScope) ([]domain.Tag, error) {
	return l.eng.ListTags(ctx, accountID, scope)
}
func (l *localBackend) CreateTag(ctx context.Context, accountID string, req provider.CreateTagRequest) (domain.Tag, error) {
	return l.eng.CreateTag(ctx, accountID, req)
}
func (l *localBackend) DeleteTag(ctx context.Context, accountID string, req provider.DeleteTagRequest) error {
	return l.eng.DeleteTag(ctx, accountID, req)
}
func (l *localBackend) AssignTags(ctx context.Context, accountID string, req provider.AssignTagsRequest) error {
	return l.eng.AssignTags(ctx, accountID, req)
}
func (l *localBackend) AddWatch(ctx context.Context, accountID string, req engine.AddWatchRequest) (domain.WatchRule, error) {
	return l.eng.AddWatch(ctx, accountID, req)
}
func (l *localBackend) ListWatches(ctx context.Context, accountID string) ([]domain.WatchRule, error) {
	return l.eng.ListWatches(ctx, accountID)
}
func (l *localBackend) RemoveWatch(ctx context.Context, accountID, ruleID string) error {
	return l.eng.RemoveWatch(ctx, accountID, ruleID)
}
func (l *localBackend) PollWatchesNow(ctx context.Context, accountID string) (int, error) {
	return l.eng.PollWatchesNow(ctx, accountID)
}
func (l *localBackend) UploadMedia(ctx context.Context, accountID string, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	return l.eng.UploadMedia(ctx, accountID, req)
}
func (l *localBackend) DownloadMedia(ctx context.Context, accountID string, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	return l.eng.DownloadMedia(ctx, accountID, ref)
}
func (l *localBackend) ResolveMediaRef(ctx context.Context, accountID string, ref domain.MediaRef) (domain.MediaRef, error) {
	return l.eng.ResolveMediaRef(ctx, accountID, ref)
}
func (l *localBackend) UploadBlobStream(ctx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, bool, error) {
	if l.maxUploadBytes > 0 {
		r = io.LimitReader(r, l.maxUploadBytes)
	}
	return l.eng.UploadBlobStream(ctx, meta, r)
}
func (l *localBackend) OpenBlob(ctx context.Context, sha256 string) (domain.ReadSeekCloser, domain.BlobMeta, error) {
	return l.eng.OpenBlob(ctx, sha256)
}
func (l *localBackend) GetBlobMeta(ctx context.Context, sha256 string) (domain.BlobMeta, error) {
	return l.eng.GetBlobMeta(ctx, sha256)
}
func (l *localBackend) CreateSignedURL(ctx context.Context, sha256 string, ttl time.Duration) (string, time.Time, error) {
	return l.eng.CreateSignedMediaURL(ctx, sha256, ttl)
}
func (l *localBackend) GetMetrics(ctx context.Context, accountID string, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	return l.eng.GetMetrics(ctx, accountID, req)
}
func (l *localBackend) ExtractArticle(ctx context.Context, accountID string, req provider.ExtractArticleRequest) (domain.ArticleContent, error) {
	return l.eng.ExtractArticle(ctx, accountID, req)
}
func (l *localBackend) SubscribeEvents(ctx context.Context, opts engine.SubscribeOptions) (<-chan engine.EventFrame, error) {
	return l.eng.SubscribeEvents(ctx, opts)
}
func (l *localBackend) GetIdempotencyStatus(ctx context.Context, ref engine.IdempotencyRef) (engine.IdempotencyStatus, error) {
	return l.eng.GetIdempotencyStatus(ctx, ref)
}
func (l *localBackend) ResolveIdempotency(ctx context.Context, ref engine.IdempotencyRef, attemptID string, outcome domain.IdempotencyState) error {
	return l.eng.ResolveIdempotency(ctx, ref, attemptID, outcome)
}
func (l *localBackend) Close(ctx context.Context) error {
	return l.eng.Shutdown(ctx)
}
