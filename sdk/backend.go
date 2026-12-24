package sdk

import (
	"context"
	"io"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
)

// Backend is the transport-agnostic execution interface behind *sdk.Client.
// Both the zero-overhead in-process engine backend (NewLocal) and remote RPC
// backends (such as sdk/connect's connectsdk.Dial) implement Backend identically.
type Backend interface {
	// Providers & Remote Nodes
	ListProviders(ctx context.Context, filter engine.ProviderFilter) ([]provider.ProviderDescriptor, error)
	GetProvider(ctx context.Context, providerID string) (provider.ProviderDescriptor, error)
	ListRemoteNodes(ctx context.Context, filter storage.RemoteNodeFilter) ([]domain.RemoteNodeInfo, error)
	GetRemoteNode(ctx context.Context, nodeID string) (domain.RemoteNodeInfo, error)

	// Accounts, Lifecycle, Guardrails & Auth
	ListAccounts(ctx context.Context, filter storage.AccountFilter) ([]domain.Account, error)
	GetAccount(ctx context.Context, accountID string) (domain.Account, error)
	CreateAccount(ctx context.Context, req engine.CreateAccountRequest) (domain.Account, error)
	UpdateAccount(ctx context.Context, req engine.UpdateAccountRequest) (domain.Account, error)
	DeleteAccount(ctx context.Context, accountID string, force bool) error
	StartAccount(ctx context.Context, accountID string) (domain.Account, error)
	StopAccount(ctx context.Context, accountID string) (domain.Account, error)
	SetWriteEnabled(ctx context.Context, accountID string, enabled bool, reason string) (domain.Account, error)
	SetCooldown(ctx context.Context, accountID string, cooldown time.Duration) (domain.Account, error)
	GetCapabilities(ctx context.Context, accountID string) (capability.Report, error)
	StartAuth(ctx context.Context, accountID string, req provider.StartAuthRequest) (domain.AuthChallenge, error)
	SubmitAuth(ctx context.Context, accountID string, sub domain.AuthSubmission) (domain.AuthChallenge, error)
	WatchAuth(ctx context.Context, accountID, sessionID string) (<-chan domain.AuthChallenge, error)
	LogoutAccount(ctx context.Context, accountID string) (domain.Account, error)

	// Messaging
	SendMessage(ctx context.Context, accountID string, req provider.SendMessageRequest) (domain.Message, error)
	ReplyMessage(ctx context.Context, accountID string, req provider.ReplyMessageRequest) (domain.Message, error)
	RecallMessage(ctx context.Context, accountID string, req provider.RecallMessageRequest) error
	EditMessage(ctx context.Context, accountID string, req provider.EditMessageRequest) (domain.Message, error)
	ForwardMessage(ctx context.Context, accountID string, req provider.ForwardMessageRequest) ([]domain.Message, error)
	ListMessages(ctx context.Context, accountID string, req provider.ListMessagesRequest) (provider.ListMessagesResult, error)
	MarkRead(ctx context.Context, accountID string, req provider.MarkReadRequest) error

	// Directory
	ListTargets(ctx context.Context, accountID string, req provider.ListTargetsRequest) (provider.ListTargetsResult, error)
	GetContact(ctx context.Context, accountID, contactID string) (domain.Contact, error)
	SearchContacts(ctx context.Context, accountID string, req provider.SearchContactsRequest) (provider.SearchContactsResult, error)
	SetContactAlias(ctx context.Context, accountID, contactID, alias string) (domain.Contact, error)
	SyncDirectory(ctx context.Context, accountID string, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error)
	HandleFriendship(ctx context.Context, accountID string, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error)

	// Room Moderation
	GetRoom(ctx context.Context, accountID, roomID string) (domain.Room, error)
	ListRoomMembers(ctx context.Context, accountID string, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error)
	AddRoomMembers(ctx context.Context, accountID string, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error)
	RemoveRoomMembers(ctx context.Context, accountID string, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error)
	SetRoomTopic(ctx context.Context, accountID, roomID, topic string) (domain.Room, error)
	SetRoomAnnounce(ctx context.Context, accountID, roomID, announcement string) (domain.Room, error)
	RestrictMember(ctx context.Context, accountID string, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error)
	PinMessage(ctx context.Context, accountID string, req provider.PinMessageRequest) (bool, error)

	// Publishing
	PublishContent(ctx context.Context, accountID string, req provider.PublishContentRequest) (domain.Publication, error)
	SaveDraft(ctx context.Context, accountID string, req provider.SaveDraftRequest) (domain.ContentDraft, error)
	SchedulePublish(ctx context.Context, accountID string, req provider.SchedulePublishRequest) (domain.Publication, error)
	GetPublishStatus(ctx context.Context, accountID, publicationID string) (domain.Publication, error)
	DeletePublication(ctx context.Context, accountID string, req provider.DeletePublicationRequest) error

	// Engagement & Analytics
	ListComments(ctx context.Context, accountID string, req provider.ListCommentsRequest) (provider.ListCommentsResult, error)
	ReplyComment(ctx context.Context, accountID string, req provider.ReplyCommentRequest) (domain.Comment, error)
	DeleteComment(ctx context.Context, accountID string, req provider.DeleteCommentRequest) error
	PinComment(ctx context.Context, accountID string, req provider.PinCommentRequest) (domain.Comment, error)
	SetReaction(ctx context.Context, accountID string, req provider.SetReactionRequest) (bool, error)
	GetAccountMetrics(ctx context.Context, accountID string, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error)
	GetContentMetrics(ctx context.Context, accountID string, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error)

	// Media Blobs
	UploadBlob(ctx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, bool, error)
	DownloadBlob(ctx context.Context, sha256 string) (io.ReadCloser, domain.BlobMeta, error)
	GetBlobMeta(ctx context.Context, sha256 string) (domain.BlobMeta, error)
	CreateSignedURL(ctx context.Context, sha256 string, ttl time.Duration) (string, time.Time, error)

	// Events
	SubscribeEvents(ctx context.Context, opts engine.SubscribeOptions) (<-chan engine.EventFrame, error)

	// Plugins
	ListPlugins(ctx context.Context, filter storage.PluginFilter) ([]domain.PluginRecord, error)
	GetPlugin(ctx context.Context, pluginID string) (domain.PluginRecord, error)
	ValidatePlugin(ctx context.Context, rec domain.PluginRecord) (script.ValidationResult, error)
	SavePlugin(ctx context.Context, rec domain.PluginRecord) (domain.PluginRecord, error)
	SetPluginEnabled(ctx context.Context, pluginID string, enabled bool) (domain.PluginRecord, error)
	DeletePlugin(ctx context.Context, pluginID string, purgeKV bool) error
	GetPluginLogs(ctx context.Context, pluginID, level string, afterSeq int64, limit int) ([]script.LogEntry, error)
	ListPluginKV(ctx context.Context, pluginID, prefix string, limit int) ([]storage.PluginKVEntry, error)
	SetPluginKV(ctx context.Context, pluginID, key, valueJSON string) (storage.PluginKVEntry, error)
	DeletePluginKV(ctx context.Context, pluginID, key string) error

	// Lifecycle
	Close(ctx context.Context) error
}
