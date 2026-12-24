package remote

import (
	"context"
	"time"

	"github.com/eslizn/society/core/domain"
)

// Dispatcher is the zero-dependency transport abstraction bridging
// provider/remote to a remote worker hub (such as plugin/bridge.Hub).
// Keeping this interface in provider/remote ensures provider/remote depends
// solely on society/core and the Go standard library.
type Dispatcher interface {
	// Dispatch invokes method on remote worker nodeID for accountID with JSON
	// payload payloadJSON, returning the JSON result payload or a domain error.
	Dispatch(ctx context.Context, nodeID, accountID, method, payloadJSON string, timeout time.Duration) (resultJSON string, err error)

	// IsNodeOnline reports whether remote worker nodeID is currently connected
	// and passing heartbeat liveness checks.
	IsNodeOnline(nodeID string) bool

	// SubscribeNodeEvents subscribes to inbound domain events pushed by nodeID.
	// The returned unsubscribe function MUST be safe to call multiple times and
	// release all resources without leaking goroutines.
	SubscribeNodeEvents(nodeID string) (events <-chan domain.EventEnvelope, unsubscribe func())
}

// Canonical wire method names dispatched to remote bridge workers.
const (
	// Lifecycle methods.
	MethodAccountStart  = "account.start"
	MethodAccountStop   = "account.stop"
	MethodAccountHealth = "account.health"

	// 1. AuthPort methods.
	MethodAuthStart  = "auth.start"
	MethodAuthSubmit = "auth.submit"
	MethodAuthWatch  = "auth.watch"
	MethodAuthLogout = "auth.logout"

	// 2. MessagingPort methods.
	MethodMessagingSend     = "messaging.send"
	MethodMessagingReply    = "messaging.reply"
	MethodMessagingRecall   = "messaging.recall"
	MethodMessagingEdit     = "messaging.edit"
	MethodMessagingForward  = "messaging.forward"
	MethodMessagingList     = "messaging.list"
	MethodMessagingMarkRead = "messaging.mark_read"

	// 3. DirectoryPort methods.
	MethodDirectoryListTargets      = "directory.list_targets"
	MethodDirectoryGetContact       = "directory.get_contact"
	MethodDirectorySearchContacts   = "directory.search_contacts"
	MethodDirectorySetContactAlias  = "directory.set_contact_alias"
	MethodDirectorySync             = "directory.sync"
	MethodDirectoryHandleFriendship = "directory.handle_friendship"

	// 4. RoomModerationPort methods.
	MethodRoomGet            = "room.get"
	MethodRoomListMembers    = "room.list_members"
	MethodRoomAddMembers     = "room.add_members"
	MethodRoomRemoveMembers  = "room.remove_members"
	MethodRoomSetTopic       = "room.set_topic"
	MethodRoomSetAnnounce    = "room.set_announce"
	MethodRoomRestrictMember = "room.restrict_member"
	MethodRoomPinMessage     = "room.pin_message"

	// 5. PublishingPort methods.
	MethodPublishContent   = "publishing.publish"
	MethodPublishSaveDraft = "publishing.save_draft"
	MethodPublishSchedule  = "publishing.schedule"
	MethodPublishGetStatus = "publishing.get_status"
	MethodPublishDelete    = "publishing.delete"

	// 6. EngagementPort methods.
	MethodEngageListComments  = "engagement.list_comments"
	MethodEngageReplyComment  = "engagement.reply_comment"
	MethodEngageDeleteComment = "engagement.delete_comment"
	MethodEngagePinComment    = "engagement.pin_comment"
	MethodEngageSetReaction   = "engagement.set_reaction"

	// 7. MediaPort methods.
	MethodMediaUpload     = "media.upload"
	MethodMediaDownload   = "media.download"
	MethodMediaResolveRef = "media.resolve_ref"

	// 8. AnalyticsPort methods.
	MethodAnalyticsAccount = "analytics.account"
	MethodAnalyticsContent = "analytics.content"

	// 9. WebhookInboundPort methods.
	MethodWebhookHandle = "webhook.handle"
)

// Wire request/response envelopes for port methods that take scalar parameters
// or return non-struct / stream values.

type WatchAuthRequest struct {
	SessionID string `json:"session_id"`
}

type GetContactRequest struct {
	ContactID string `json:"contact_id"`
}

type SetContactAliasRequest struct {
	ContactID string `json:"contact_id"`
	Alias     string `json:"alias"`
}

type GetRoomRequest struct {
	RoomID string `json:"room_id"`
}

type SetRoomTopicRequest struct {
	RoomID string `json:"room_id"`
	Topic  string `json:"topic"`
}

type SetRoomAnnounceRequest struct {
	RoomID       string `json:"room_id"`
	Announcement string `json:"announcement"`
}

type PinMessageResponse struct {
	Pinned bool `json:"pinned"`
}

type GetPublishStatusRequest struct {
	PublicationID string `json:"publication_id"`
}

type SetReactionResponse struct {
	Active bool `json:"active"`
}

type ForwardMessageResponse struct {
	Messages []domain.Message `json:"messages"`
}

type DownloadMediaResponse struct {
	Meta       domain.BlobMeta `json:"meta"`
	Data       []byte          `json:"data,omitempty"`
	BlobSHA256 string          `json:"blob_sha256,omitempty"`
}
