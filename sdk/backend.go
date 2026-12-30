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

// Backend is the execution interface behind *sdk.Client covering all 13 domain
// ports, streaming blobs, local/remote drafts & schedules, and persistent watches.
type Backend interface {
	// Providers
	ListProviders(ctx context.Context, filter engine.ProviderFilter) ([]provider.ProviderDescriptor, error)
	GetProvider(ctx context.Context, providerID string) (provider.ProviderDescriptor, error)

	// Accounts, Lifecycle, Guardrails & Auth
	ListAccounts(ctx context.Context, filter storage.AccountFilter) ([]domain.Account, error)
	GetAccount(ctx context.Context, accountID string) (domain.Account, error)
	CreateAccount(ctx context.Context, req engine.CreateAccountRequest) (domain.Account, error)
	UpdateAccount(ctx context.Context, req engine.UpdateAccountRequest) (domain.Account, error)
	DeleteAccount(ctx context.Context, accountID string, force bool) error
	StartAccount(ctx context.Context, accountID string) (domain.Account, error)
	StopAccount(ctx context.Context, accountID string) (domain.Account, error)
	SetWriteEnabled(ctx context.Context, accountID string, enabled bool, reason string) (domain.Account, error)
	SetCooldown(ctx context.Context, accountID string, defaultCooldown time.Duration, bucketOverrides map[capability.CooldownBucket]time.Duration) (domain.Account, error)
	GetCapabilities(ctx context.Context, accountID string) (capability.Report, error)
	StartAuth(ctx context.Context, accountID string, req provider.StartAuthRequest) (domain.AuthChallenge, error)
	GetAuth(ctx context.Context, accountID, sessionID string) (domain.AuthChallenge, error)
	SubmitAuth(ctx context.Context, accountID string, sub domain.AuthSubmission) (domain.AuthChallenge, error)
	WatchAuth(ctx context.Context, accountID, sessionID string) (<-chan domain.AuthChallenge, error)
	CancelAuth(ctx context.Context, accountID, sessionID string) error
	LogoutAccount(ctx context.Context, accountID string) (domain.Account, error)

	// Entities
	GetEntity(ctx context.Context, accountID string, req provider.GetEntityRequest) (domain.Entity, error)
	ListEntities(ctx context.Context, accountID string, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error)
	UpdateEntity(ctx context.Context, accountID string, req provider.UpdateEntityRequest) (domain.Entity, error)
	SyncEntities(ctx context.Context, accountID string, req provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error)

	// Relations
	ListRelations(ctx context.Context, accountID string, req provider.ListRelationsRequest) (provider.ListRelationsResult, error)
	ActRelation(ctx context.Context, accountID string, req provider.ActRelationRequest) (provider.ActRelationResult, error)

	// Rooms
	CreateRoom(ctx context.Context, accountID string, req provider.CreateRoomRequest) (domain.Entity, error)
	LeaveRoom(ctx context.Context, accountID string, req provider.LeaveRoomRequest) error
	ListRoomMembers(ctx context.Context, accountID string, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error)
	MutateRoomMembers(ctx context.Context, accountID string, req provider.MutateRoomMembersRequest) (provider.MutateRoomMembersResult, error)
	RestrictRoomMember(ctx context.Context, accountID string, req provider.RestrictRoomMemberRequest) (provider.RestrictRoomMemberResult, error)

	// Messaging
	SendMessage(ctx context.Context, accountID string, req provider.SendMessageRequest) (domain.Message, error)
	ListMessages(ctx context.Context, accountID string, req provider.ListMessagesRequest) (provider.ListMessagesResult, error)
	EditMessage(ctx context.Context, accountID string, req provider.EditMessageRequest) (domain.Message, error)
	ForwardMessage(ctx context.Context, accountID string, req provider.ForwardMessageRequest) ([]domain.Message, error)
	SetConversationState(ctx context.Context, accountID string, req provider.SetConversationStateRequest) error

	// Content, Comments & Drafts
	GetContent(ctx context.Context, accountID string, req provider.GetContentRequest) (domain.Publication, error)
	ListContent(ctx context.Context, accountID string, req provider.ListContentRequest) (provider.ListContentResult, error)
	PublishContent(ctx context.Context, accountID string, req provider.PublishContentRequest) (domain.Publication, error)
	ListComments(ctx context.Context, accountID string, req provider.ListCommentsRequest) (provider.ListCommentsResult, error)
	PostComment(ctx context.Context, accountID string, req provider.PostCommentRequest) (domain.Comment, error)
	SaveDraft(ctx context.Context, accountID string, req engine.SaveDraftRequest) (domain.ContentDraft, error)
	GetDraft(ctx context.Context, accountID, draftID string) (domain.ContentDraft, error)
	ListDrafts(ctx context.Context, accountID string) ([]domain.ContentDraft, error)
	DeleteDraft(ctx context.Context, accountID, draftID string) error
	RunDueSchedules(ctx context.Context, accountID string) (int, error)

	// Interactions
	SetReaction(ctx context.Context, accountID string, req provider.SetReactionRequest) (bool, error)
	SetPinned(ctx context.Context, accountID string, req provider.SetPinnedRequest) (bool, error)
	DeleteSubject(ctx context.Context, accountID string, req provider.DeleteSubjectRequest) error

	// Collections
	ListCollections(ctx context.Context, accountID string, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error)
	GetCollection(ctx context.Context, accountID string, subject domain.SubjectRef) (domain.CollectionItem, error)
	SaveCollection(ctx context.Context, accountID string, req provider.SaveCollectionRequest) (domain.CollectionItem, error)
	UpdateCollection(ctx context.Context, accountID string, req provider.UpdateCollectionRequest) (domain.CollectionItem, error)

	// Taxonomy
	ListTags(ctx context.Context, accountID string, scope domain.TagScope) ([]domain.Tag, error)
	CreateTag(ctx context.Context, accountID string, req provider.CreateTagRequest) (domain.Tag, error)
	DeleteTag(ctx context.Context, accountID string, req provider.DeleteTagRequest) error
	AssignTags(ctx context.Context, accountID string, req provider.AssignTagsRequest) error

	// Watches
	AddWatch(ctx context.Context, accountID string, req engine.AddWatchRequest) (domain.WatchRule, error)
	ListWatches(ctx context.Context, accountID string) ([]domain.WatchRule, error)
	RemoveWatch(ctx context.Context, accountID, ruleID string) error
	PollWatchesNow(ctx context.Context, accountID string) (int, error)

	// Media & Streaming Blobs
	UploadMedia(ctx context.Context, accountID string, req provider.UploadMediaRequest) (domain.MediaRef, error)
	DownloadMedia(ctx context.Context, accountID string, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error)
	ResolveMediaRef(ctx context.Context, accountID string, ref domain.MediaRef) (domain.MediaRef, error)
	UploadBlobStream(ctx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, bool, error)
	OpenBlob(ctx context.Context, sha256 string) (domain.ReadSeekCloser, domain.BlobMeta, error)
	GetBlobMeta(ctx context.Context, sha256 string) (domain.BlobMeta, error)
	CreateSignedURL(ctx context.Context, sha256 string, ttl time.Duration) (string, time.Time, error)

	// Insights
	GetMetrics(ctx context.Context, accountID string, req provider.GetMetricsRequest) (domain.MetricSnapshot, error)
	ExtractArticle(ctx context.Context, accountID string, req provider.ExtractArticleRequest) (domain.ArticleContent, error)

	// Events & Lifecycle
	SubscribeEvents(ctx context.Context, opts engine.SubscribeOptions) (<-chan engine.EventFrame, error)
	Close(ctx context.Context) error
}

// IdempotencyBackend is an optional reconciliation extension for backends.
type IdempotencyBackend interface {
	GetIdempotencyStatus(context.Context, engine.IdempotencyRef) (engine.IdempotencyStatus, error)
	ResolveIdempotency(context.Context, engine.IdempotencyRef, string, domain.IdempotencyState) error
}
