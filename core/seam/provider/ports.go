package provider

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/eslizn/society/core/domain"
)

// -----------------------------------------------------------------------------
// 1. AuthPort
// -----------------------------------------------------------------------------

// StartAuthRequest initiates an interactive authentication flow.
type StartAuthRequest struct {
	Method string         `json:"method,omitempty"`
	Params map[string]any `json:"params,omitempty"`
	Extras domain.Extras  `json:"extras,omitempty"`
}

// AuthPort manages interactive login flows (QR, SMS/TOTP, OAuth2, cookies) and logout.
type AuthPort interface {
	StartAuth(ctx context.Context, req StartAuthRequest) (domain.AuthChallenge, error)
	SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error)
	WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error)
	Logout(ctx context.Context) error
}

// -----------------------------------------------------------------------------
// 2. MessagingPort
// -----------------------------------------------------------------------------

// SendMessageRequest sends a new message to a target conversation.
type SendMessageRequest struct {
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	TargetID       string             `json:"target_id"`
	TargetKind     domain.TargetKind  `json:"target_kind,omitempty"`
	Kind           domain.MessageKind `json:"kind"`
	Text           string             `json:"text,omitempty"`
	Media          []domain.MediaRef  `json:"media,omitempty"`
	MentionIDs     []string           `json:"mention_ids,omitempty"`
	Extras         domain.Extras      `json:"extras,omitempty"`
}

// ReplyMessageRequest sends a reply referencing an existing message.
type ReplyMessageRequest struct {
	IdempotencyKey   string             `json:"idempotency_key,omitempty"`
	TargetID         string             `json:"target_id"`
	TargetKind       domain.TargetKind  `json:"target_kind,omitempty"`
	ReplyToMessageID string             `json:"reply_to_message_id"`
	Kind             domain.MessageKind `json:"kind"`
	Text             string             `json:"text,omitempty"`
	Media            []domain.MediaRef  `json:"media,omitempty"`
	MentionIDs       []string           `json:"mention_ids,omitempty"`
	Extras           domain.Extras      `json:"extras,omitempty"`
}

// RecallMessageRequest revokes or deletes a previously sent message.
type RecallMessageRequest struct {
	TargetID  string        `json:"target_id"`
	MessageID string        `json:"message_id"`
	Extras    domain.Extras `json:"extras,omitempty"`
}

// EditMessageRequest edits text or attachments of an existing message.
type EditMessageRequest struct {
	TargetID  string            `json:"target_id"`
	MessageID string            `json:"message_id"`
	Text      string            `json:"text,omitempty"`
	Media     []domain.MediaRef `json:"media,omitempty"`
	Extras    domain.Extras     `json:"extras,omitempty"`
}

// ForwardMessageRequest forwards an existing message to one or more destinations.
type ForwardMessageRequest struct {
	IdempotencyKey       string        `json:"idempotency_key,omitempty"`
	SourceTargetID       string        `json:"source_target_id"`
	MessageID            string        `json:"message_id"`
	DestinationTargetIDs []string      `json:"destination_target_ids"`
	Comment              string        `json:"comment,omitempty"`
	Extras               domain.Extras `json:"extras,omitempty"`
}

// ListMessagesRequest queries historical messages in a target conversation.
type ListMessagesRequest struct {
	TargetID        string `json:"target_id"`
	BeforeMessageID string `json:"before_message_id,omitempty"`
	AfterMessageID  string `json:"after_message_id,omitempty"`
	PageSize        int32  `json:"page_size,omitempty"`
	PageToken       string `json:"page_token,omitempty"`
}

// ListMessagesResult holds a paginated slice of historical messages.
type ListMessagesResult struct {
	Messages      []domain.Message `json:"messages"`
	NextPageToken string           `json:"next_page_token,omitempty"`
}

// MarkReadRequest marks messages in a conversation as read up to a given message.
type MarkReadRequest struct {
	TargetID      string        `json:"target_id"`
	UpToMessageID string        `json:"up_to_message_id,omitempty"`
	Extras        domain.Extras `json:"extras,omitempty"`
}

// MessagingPort handles direct and group messaging operations using symmetrical verbs.
type MessagingPort interface {
	SendMessage(ctx context.Context, req SendMessageRequest) (domain.Message, error)
	ReplyMessage(ctx context.Context, req ReplyMessageRequest) (domain.Message, error)
	RecallMessage(ctx context.Context, req RecallMessageRequest) error
	EditMessage(ctx context.Context, req EditMessageRequest) (domain.Message, error)
	ForwardMessage(ctx context.Context, req ForwardMessageRequest) ([]domain.Message, error)
	ListMessages(ctx context.Context, req ListMessagesRequest) (ListMessagesResult, error)
	MarkRead(ctx context.Context, req MarkReadRequest) error
}

// -----------------------------------------------------------------------------
// 3. DirectoryPort
// -----------------------------------------------------------------------------

// ListTargetsRequest lists known conversation destinations for an account.
type ListTargetsRequest struct {
	Kind      domain.TargetKind `json:"kind,omitempty"`
	Query     string            `json:"query,omitempty"`
	PageSize  int32             `json:"page_size,omitempty"`
	PageToken string            `json:"page_token,omitempty"`
}

// ListTargetsResult holds a paginated list of targets.
type ListTargetsResult struct {
	Targets       []domain.Target `json:"targets"`
	NextPageToken string          `json:"next_page_token,omitempty"`
}

// SearchContactsRequest searches local or remote platform contacts.
type SearchContactsRequest struct {
	Query         string `json:"query"`
	IncludeRemote bool   `json:"include_remote,omitempty"`
	PageSize      int32  `json:"page_size,omitempty"`
	PageToken     string `json:"page_token,omitempty"`
}

// SearchContactsResult holds a paginated list of matching contacts.
type SearchContactsResult struct {
	Contacts      []domain.Contact `json:"contacts"`
	NextPageToken string           `json:"next_page_token,omitempty"`
}

// SyncDirectoryRequest triggers a directory refresh from the upstream platform.
type SyncDirectoryRequest struct {
	IncludeContacts bool `json:"include_contacts,omitempty"`
	IncludeRooms    bool `json:"include_rooms,omitempty"`
}

// SyncDirectoryResult summarizes directory synchronization counts.
type SyncDirectoryResult struct {
	ContactsSynced int32     `json:"contacts_synced"`
	TargetsSynced  int32     `json:"targets_synced"`
	SyncedAt       time.Time `json:"synced_at"`
}

// HandleFriendshipRequest accepts, rejects, requests, or removes a friendship.
type HandleFriendshipRequest struct {
	ContactID string                  `json:"contact_id,omitempty"`
	RequestID string                  `json:"request_id,omitempty"`
	Action    domain.FriendshipAction `json:"action"`
	Greeting  string                  `json:"greeting,omitempty"`
	Extras    domain.Extras           `json:"extras,omitempty"`
}

// HandleFriendshipResult reports the outcome of a friendship action.
type HandleFriendshipResult struct {
	Handled bool            `json:"handled"`
	Contact *domain.Contact `json:"contact,omitempty"`
}

// DirectoryPort manages targets, contact lookup/search, aliases, directory sync, and friendships.
type DirectoryPort interface {
	ListTargets(ctx context.Context, req ListTargetsRequest) (ListTargetsResult, error)
	GetContact(ctx context.Context, contactID string) (domain.Contact, error)
	SearchContacts(ctx context.Context, req SearchContactsRequest) (SearchContactsResult, error)
	SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error)
	SyncDirectory(ctx context.Context, req SyncDirectoryRequest) (SyncDirectoryResult, error)
	HandleFriendship(ctx context.Context, req HandleFriendshipRequest) (HandleFriendshipResult, error)
}

// -----------------------------------------------------------------------------
// 4. RoomModerationPort
// -----------------------------------------------------------------------------

// ListRoomMembersRequest lists members of a group room or channel.
type ListRoomMembersRequest struct {
	RoomID    string `json:"room_id"`
	PageSize  int32  `json:"page_size,omitempty"`
	PageToken string `json:"page_token,omitempty"`
}

// ListRoomMembersResult holds a paginated list of room participants.
type ListRoomMembersResult struct {
	Members       []domain.RoomMember `json:"members"`
	NextPageToken string              `json:"next_page_token,omitempty"`
}

// AddRoomMembersRequest invites or adds members to a room.
type AddRoomMembersRequest struct {
	RoomID        string        `json:"room_id"`
	MemberIDs     []string      `json:"member_ids"`
	InviteMessage string        `json:"invite_message,omitempty"`
	Extras        domain.Extras `json:"extras,omitempty"`
}

// RemoveRoomMembersRequest removes members from a room.
type RemoveRoomMembersRequest struct {
	RoomID    string        `json:"room_id"`
	MemberIDs []string      `json:"member_ids"`
	Reason    string        `json:"reason,omitempty"`
	Extras    domain.Extras `json:"extras,omitempty"`
}

// RoomMembersMutationResult summarizes succeeded and failed member IDs.
type RoomMembersMutationResult struct {
	SucceededIDs []string `json:"succeeded_ids,omitempty"`
	FailedIDs    []string `json:"failed_ids,omitempty"`
}

// RestrictMemberRequest applies or lifts a moderation restriction on a room member.
type RestrictMemberRequest struct {
	RoomID      string                       `json:"room_id"`
	MemberID    string                       `json:"member_id"`
	Restriction domain.MemberRestrictionKind `json:"restriction"`
	Duration    time.Duration                `json:"duration,omitempty"`
	Reason      string                       `json:"reason,omitempty"`
	Extras      domain.Extras                `json:"extras,omitempty"`
}

// RestrictMemberResult reports whether a restriction was applied and when it expires.
type RestrictMemberResult struct {
	Applied   bool      `json:"applied"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
}

// PinMessageRequest pins or unpins a message in a target conversation.
type PinMessageRequest struct {
	TargetID  string        `json:"target_id"`
	MessageID string        `json:"message_id"`
	Pinned    bool          `json:"pinned"`
	Extras    domain.Extras `json:"extras,omitempty"`
}

// RoomModerationPort handles group/channel metadata, membership, moderation, and message pinning.
type RoomModerationPort interface {
	GetRoom(ctx context.Context, roomID string) (domain.Room, error)
	ListRoomMembers(ctx context.Context, req ListRoomMembersRequest) (ListRoomMembersResult, error)
	AddRoomMembers(ctx context.Context, req AddRoomMembersRequest) (RoomMembersMutationResult, error)
	RemoveRoomMembers(ctx context.Context, req RemoveRoomMembersRequest) (RoomMembersMutationResult, error)
	SetRoomTopic(ctx context.Context, roomID, topic string) (domain.Room, error)
	SetRoomAnnounce(ctx context.Context, roomID, announcement string) (domain.Room, error)
	RestrictMember(ctx context.Context, req RestrictMemberRequest) (RestrictMemberResult, error)
	PinMessage(ctx context.Context, req PinMessageRequest) (bool, error)
}

// -----------------------------------------------------------------------------
// 5. PublishingPort
// -----------------------------------------------------------------------------

// PublishContentRequest immediately publishes a social content item.
type PublishContentRequest struct {
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	DraftID        string             `json:"draft_id,omitempty"`
	Kind           domain.ContentKind `json:"kind"`
	Title          string             `json:"title,omitempty"`
	Body           string             `json:"body,omitempty"`
	Media          []domain.MediaRef  `json:"media,omitempty"`
	Cover          *domain.MediaRef   `json:"cover,omitempty"`
	Tags           []string           `json:"tags,omitempty"`
	Visibility     string             `json:"visibility,omitempty"`
	Location       string             `json:"location,omitempty"`
	Extras         domain.Extras      `json:"extras,omitempty"`
}

// SaveDraftRequest creates or updates an unpublished content draft.
type SaveDraftRequest struct {
	DraftID    string             `json:"draft_id,omitempty"`
	Kind       domain.ContentKind `json:"kind"`
	Title      string             `json:"title,omitempty"`
	Body       string             `json:"body,omitempty"`
	Media      []domain.MediaRef  `json:"media,omitempty"`
	Cover      *domain.MediaRef   `json:"cover,omitempty"`
	Tags       []string           `json:"tags,omitempty"`
	Visibility string             `json:"visibility,omitempty"`
	Location   string             `json:"location,omitempty"`
	Extras     domain.Extras      `json:"extras,omitempty"`
}

// SchedulePublishRequest schedules a content item for future publication.
type SchedulePublishRequest struct {
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	DraftID        string             `json:"draft_id,omitempty"`
	Kind           domain.ContentKind `json:"kind"`
	Title          string             `json:"title,omitempty"`
	Body           string             `json:"body,omitempty"`
	Media          []domain.MediaRef  `json:"media,omitempty"`
	Cover          *domain.MediaRef   `json:"cover,omitempty"`
	Tags           []string           `json:"tags,omitempty"`
	Visibility     string             `json:"visibility,omitempty"`
	Location       string             `json:"location,omitempty"`
	ScheduledAt    time.Time          `json:"scheduled_at"`
	Extras         domain.Extras      `json:"extras,omitempty"`
}

// DeletePublicationRequest deletes a scheduled or published content item.
type DeletePublicationRequest struct {
	PublicationID string        `json:"publication_id"`
	RemoteID      string        `json:"remote_id,omitempty"`
	Extras        domain.Extras `json:"extras,omitempty"`
}

// PublishingPort manages social content publishing, drafting, scheduling, and deletion.
type PublishingPort interface {
	PublishContent(ctx context.Context, req PublishContentRequest) (domain.Publication, error)
	SaveDraft(ctx context.Context, req SaveDraftRequest) (domain.ContentDraft, error)
	SchedulePublish(ctx context.Context, req SchedulePublishRequest) (domain.Publication, error)
	GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error)
	DeletePublication(ctx context.Context, req DeletePublicationRequest) error
}

// -----------------------------------------------------------------------------
// 6. EngagementPort
// -----------------------------------------------------------------------------

// ListCommentsRequest retrieves comments on a published content item.
type ListCommentsRequest struct {
	ContentID       string `json:"content_id"`
	ParentCommentID string `json:"parent_comment_id,omitempty"`
	SortBy          string `json:"sort_by,omitempty"`
	PageSize        int32  `json:"page_size,omitempty"`
	PageToken       string `json:"page_token,omitempty"`
}

// ListCommentsResult holds a paginated list of comments.
type ListCommentsResult struct {
	Comments      []domain.Comment `json:"comments"`
	NextPageToken string           `json:"next_page_token,omitempty"`
}

// ReplyCommentRequest posts a comment or reply on a content item.
type ReplyCommentRequest struct {
	IdempotencyKey  string            `json:"idempotency_key,omitempty"`
	ContentID       string            `json:"content_id"`
	ParentCommentID string            `json:"parent_comment_id,omitempty"`
	Text            string            `json:"text"`
	Media           []domain.MediaRef `json:"media,omitempty"`
	Extras          domain.Extras     `json:"extras,omitempty"`
}

// DeleteCommentRequest removes a comment from a content item.
type DeleteCommentRequest struct {
	ContentID string        `json:"content_id"`
	CommentID string        `json:"comment_id"`
	Extras    domain.Extras `json:"extras,omitempty"`
}

// PinCommentRequest pins or unpins a comment on a content item.
type PinCommentRequest struct {
	ContentID string        `json:"content_id"`
	CommentID string        `json:"comment_id"`
	Pinned    bool          `json:"pinned"`
	Extras    domain.Extras `json:"extras,omitempty"`
}

// SetReactionRequest sets or clears a reaction on a message, comment, or content item.
type SetReactionRequest struct {
	TargetID    string        `json:"target_id,omitempty"`
	SubjectID   string        `json:"subject_id"`
	SubjectKind string        `json:"subject_kind"` // "message"|"comment"|"content"
	Reaction    string        `json:"reaction"`
	Active      bool          `json:"active"`
	Extras      domain.Extras `json:"extras,omitempty"`
}

// EngagementPort manages comments and reactions across published content and messages.
type EngagementPort interface {
	ListComments(ctx context.Context, req ListCommentsRequest) (ListCommentsResult, error)
	ReplyComment(ctx context.Context, req ReplyCommentRequest) (domain.Comment, error)
	DeleteComment(ctx context.Context, req DeleteCommentRequest) error
	PinComment(ctx context.Context, req PinCommentRequest) (domain.Comment, error)
	SetReaction(ctx context.Context, req SetReactionRequest) (bool, error)
}

// -----------------------------------------------------------------------------
// 7. MediaPort
// -----------------------------------------------------------------------------

// UploadMediaRequest uploads media to the upstream platform.
type UploadMediaRequest struct {
	Ref     domain.MediaRef `json:"ref"`
	Purpose string          `json:"purpose,omitempty"`
	Extras  domain.Extras   `json:"extras,omitempty"`
}

// MediaPort handles platform-side media upload, download, and reference resolution.
type MediaPort interface {
	UploadMedia(ctx context.Context, req UploadMediaRequest) (domain.MediaRef, error)
	DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error)
	ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error)
}

// -----------------------------------------------------------------------------
// 8. AnalyticsPort
// -----------------------------------------------------------------------------

// GetAccountMetricsRequest fetches follower, reach, and activity metrics for an account.
type GetAccountMetricsRequest struct {
	StartTime   time.Time `json:"start_time,omitempty"`
	EndTime     time.Time `json:"end_time,omitempty"`
	MetricNames []string  `json:"metric_names,omitempty"`
}

// GetContentMetricsRequest fetches engagement metrics for a published content item.
type GetContentMetricsRequest struct {
	ContentID   string    `json:"content_id"`
	StartTime   time.Time `json:"start_time,omitempty"`
	EndTime     time.Time `json:"end_time,omitempty"`
	MetricNames []string  `json:"metric_names,omitempty"`
}

// AnalyticsPort retrieves account-level and content-level analytics snapshots.
type AnalyticsPort interface {
	GetAccountMetrics(ctx context.Context, req GetAccountMetricsRequest) (domain.MetricSnapshot, error)
	GetContentMetrics(ctx context.Context, req GetContentMetricsRequest) (domain.MetricSnapshot, error)
}

// -----------------------------------------------------------------------------
// 9. WebhookInboundPort
// -----------------------------------------------------------------------------

// WebhookSpec declares metadata for a driver's Scope-mounted inbound webhook.
type WebhookSpec struct {
	Methods       []string `json:"methods,omitempty"`        // e.g. ["GET", "POST"]
	VerifyHeader  string   `json:"verify_header,omitempty"`  // e.g. "X-Telegram-Bot-Api-Secret-Token"
	MaxBodyBytes  int64    `json:"max_body_bytes,omitempty"` // default 4 MiB when <= 0
	AcceptSubpath bool     `json:"accept_subpath,omitempty"`
}

// WebhookRequest represents an HTTP webhook callback dispatched to an account driver.
type WebhookRequest struct {
	Method     string              `json:"method"`
	Path       string              `json:"path"`
	Subpath    string              `json:"subpath,omitempty"`
	Query      map[string][]string `json:"query,omitempty"`
	Headers    http.Header         `json:"headers,omitempty"`
	Body       []byte              `json:"body,omitempty"`
	RemoteAddr string              `json:"remote_addr,omitempty"`
}

// WebhookResponse is returned by WebhookInboundPort.HandleWebhook to answer the caller.
type WebhookResponse struct {
	StatusCode  int         `json:"status_code"`
	ContentType string      `json:"content_type,omitempty"`
	Headers     http.Header `json:"headers,omitempty"`
	Body        []byte      `json:"body,omitempty"`
}

// WebhookInboundPort allows drivers to receive platform webhooks dynamically
// mounted under /webhooks/{provider}/{account} bound to the account's Scope.
type WebhookInboundPort interface {
	WebhookSpec() WebhookSpec
	HandleWebhook(ctx context.Context, req WebhookRequest) (WebhookResponse, error)
}
