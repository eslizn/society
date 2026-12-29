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

// SessionPersistenceHook is an optional hook implemented by drivers whose
// interactive authentication flows acquire or rotate credentials that should be
// encrypted and persisted in Account.Config and cleared on Logout.
type SessionPersistenceHook interface {
	// GetSessionConfigPatch returns updated config keys (for example cookies,
	// tokens, or session strings) to encrypt and merge into Account.Config.
	GetSessionConfigPatch(ctx context.Context) (map[string]any, error)
	// ClearSessionConfigKeys returns Account.Config keys to remove when Logout succeeds.
	ClearSessionConfigKeys() []string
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

// -----------------------------------------------------------------------------
// 10. ProfilePort
// -----------------------------------------------------------------------------

// GetOwnProfileRequest fetches the authenticated account's own profile.
type GetOwnProfileRequest struct {
	Refresh       bool          `json:"refresh,omitempty"`
	IncludeQRCode bool          `json:"include_qr_code,omitempty"`
	Extras        domain.Extras `json:"extras,omitempty"`
}

// UpdateOwnProfileRequest patches mutable fields on the authenticated account's profile.
type UpdateOwnProfileRequest struct {
	DisplayName *string          `json:"display_name,omitempty"`
	Gender      *string          `json:"gender,omitempty"`
	Country     *string          `json:"country,omitempty"`
	Province    *string          `json:"province,omitempty"`
	City        *string          `json:"city,omitempty"`
	Bio         *string          `json:"bio,omitempty"`
	PatSuffix   *string          `json:"pat_suffix,omitempty"`
	Avatar      *domain.MediaRef `json:"avatar,omitempty"`
	Cover       *domain.MediaRef `json:"cover,omitempty"`
	Extras      domain.Extras    `json:"extras,omitempty"`
}

// SetTextStatusRequest publishes or replaces the account's personal text status.
type SetTextStatusRequest struct {
	IdempotencyKey     string        `json:"idempotency_key,omitempty"`
	IconID             string        `json:"icon_id,omitempty"`
	IconLabel          string        `json:"icon_label,omitempty"`
	Text               string        `json:"text,omitempty"`
	Visibility         string        `json:"visibility,omitempty"`
	VisibilityUsers    []string      `json:"visibility_users,omitempty"`
	VisibilityLabelIDs []int64       `json:"visibility_label_ids,omitempty"`
	Extras             domain.Extras `json:"extras,omitempty"`
}

// SetTypingRequest sets or clears a typing or voice-recording indicator in a conversation.
type SetTypingRequest struct {
	TargetID string            `json:"target_id"`
	Active   bool              `json:"active"`
	Mode     domain.TypingMode `json:"mode,omitempty"`
	Extras   domain.Extras     `json:"extras,omitempty"`
}

// SetTypingResult reports best-effort delivery outcome for a typing indicator.
type SetTypingResult struct {
	TargetID  string            `json:"target_id"`
	Active    bool              `json:"active"`
	Mode      domain.TypingMode `json:"mode,omitempty"`
	Delivered bool              `json:"delivered"`
	Status    string            `json:"status,omitempty"`
}

// ProfilePort manages the account's own profile, ephemeral text status, and presence indicators.
type ProfilePort interface {
	GetOwnProfile(ctx context.Context, req GetOwnProfileRequest) (domain.OwnProfile, error)
	UpdateOwnProfile(ctx context.Context, req UpdateOwnProfileRequest) (domain.OwnProfile, error)
	GetTextStatus(ctx context.Context) (domain.TextStatus, error)
	SetTextStatus(ctx context.Context, req SetTextStatusRequest) (domain.TextStatus, error)
	ClearTextStatus(ctx context.Context) error
	SetTyping(ctx context.Context, req SetTypingRequest) (SetTypingResult, error)
}

// -----------------------------------------------------------------------------
// 11. ConversationPort
// -----------------------------------------------------------------------------

// SearchMessagesRequest searches stored messages across one or all conversations.
type SearchMessagesRequest struct {
	TargetID  string        `json:"target_id,omitempty"`
	Query     string        `json:"query"`
	PageSize  int32         `json:"page_size,omitempty"`
	PageToken string        `json:"page_token,omitempty"`
	Extras    domain.Extras `json:"extras,omitempty"`
}

// TranslateMessageRequest translates or clears a translation on a message.
type TranslateMessageRequest struct {
	TargetID       string        `json:"target_id,omitempty"`
	MessageID      string        `json:"message_id"`
	TargetLanguage string        `json:"target_language,omitempty"`
	Clear          bool          `json:"clear,omitempty"`
	Extras         domain.Extras `json:"extras,omitempty"`
}

// TranscribeMessageRequest requests voice-to-text transcription for an audio message.
type TranscribeMessageRequest struct {
	TargetID  string        `json:"target_id,omitempty"`
	MessageID string        `json:"message_id"`
	Extras    domain.Extras `json:"extras,omitempty"`
}

// SetTargetSettingsRequest updates per-conversation mute, pin, fold, or unread mark flags.
type SetTargetSettingsRequest struct {
	TargetID   string        `json:"target_id"`
	Muted      *bool         `json:"muted,omitempty"`
	Pinned     *bool         `json:"pinned,omitempty"`
	Folded     *bool         `json:"folded,omitempty"`
	MarkUnread *bool         `json:"mark_unread,omitempty"`
	Extras     domain.Extras `json:"extras,omitempty"`
}

// CreateRoomRequest creates a new multi-participant group room.
type CreateRoomRequest struct {
	IdempotencyKey string        `json:"idempotency_key,omitempty"`
	Topic          string        `json:"topic,omitempty"`
	MemberIDs      []string      `json:"member_ids"`
	Extras         domain.Extras `json:"extras,omitempty"`
}

// LeaveRoomRequest leaves a joined group room.
type LeaveRoomRequest struct {
	IdempotencyKey string        `json:"idempotency_key,omitempty"`
	RoomID         string        `json:"room_id"`
	Extras         domain.Extras `json:"extras,omitempty"`
}

// UpdateRoomSettingsRequest updates group settings, admins, personal group remark/name, or invite QR.
type UpdateRoomSettingsRequest struct {
	RoomID          string        `json:"room_id"`
	JoinApproval    *bool         `json:"join_approval,omitempty"`
	MyDisplayName   *string       `json:"my_display_name,omitempty"`
	Remark          *string       `json:"remark,omitempty"`
	SavedToContacts *bool         `json:"saved_to_contacts,omitempty"`
	AddAdminIDs     []string      `json:"add_admin_ids,omitempty"`
	RemoveAdminIDs  []string      `json:"remove_admin_ids,omitempty"`
	FetchInviteQR   bool          `json:"fetch_invite_qr,omitempty"`
	Extras          domain.Extras `json:"extras,omitempty"`
}

// UpdateContactRequest updates rich contact metadata, labels, star/block, or feed privacy flags.
type UpdateContactRequest struct {
	ContactID       string        `json:"contact_id"`
	Alias           *string       `json:"alias,omitempty"`
	Description     *string       `json:"description,omitempty"`
	LabelIDs        []string      `json:"label_ids,omitempty"`
	ReplaceLabels   bool          `json:"replace_labels,omitempty"`
	Starred         *bool         `json:"starred,omitempty"`
	Blocked         *bool         `json:"blocked,omitempty"`
	ChatsOnly       *bool         `json:"chats_only,omitempty"`
	HideMyFeed      *bool         `json:"hide_my_feed,omitempty"`
	HideTheirFeed   *bool         `json:"hide_their_feed,omitempty"`
	ExpectedVersion string        `json:"expected_version,omitempty"`
	Extras          domain.Extras `json:"extras,omitempty"`
}

// ListFriendRequestsRequest queries incoming and outgoing contact requests.
type ListFriendRequestsRequest struct {
	Direction      string `json:"direction,omitempty"`
	ActionableOnly bool   `json:"actionable_only,omitempty"`
	Query          string `json:"query,omitempty"`
	PageSize       int32  `json:"page_size,omitempty"`
	PageToken      string `json:"page_token,omitempty"`
}

// ListFriendRequestsResult holds a paginated slice of friend requests.
type ListFriendRequestsResult struct {
	Requests      []domain.FriendRequest `json:"requests"`
	NextPageToken string                 `json:"next_page_token,omitempty"`
}

// CreateContactLabelRequest creates a new contact label or tag.
type CreateContactLabelRequest struct {
	IdempotencyKey string        `json:"idempotency_key,omitempty"`
	Name           string        `json:"name"`
	Extras         domain.Extras `json:"extras,omitempty"`
}

// DeleteContactLabelRequest deletes a contact label or tag by ID or name.
type DeleteContactLabelRequest struct {
	LabelID string        `json:"label_id,omitempty"`
	Name    string        `json:"name,omitempty"`
	Extras  domain.Extras `json:"extras,omitempty"`
}

// ConversationPort provides message search/translation/transcription, conversation
// settings, group lifecycle/settings/invite QR, rich contact management, label CRUD,
// and friend requests.
type ConversationPort interface {
	SearchMessages(ctx context.Context, req SearchMessagesRequest) (ListMessagesResult, error)
	TranslateMessage(ctx context.Context, req TranslateMessageRequest) (domain.MessageTranslation, error)
	TranscribeMessage(ctx context.Context, req TranscribeMessageRequest) (domain.MessageTranscript, error)
	SetTargetSettings(ctx context.Context, req SetTargetSettingsRequest) (domain.Target, error)
	CreateRoom(ctx context.Context, req CreateRoomRequest) (domain.Room, error)
	LeaveRoom(ctx context.Context, req LeaveRoomRequest) error
	UpdateRoomSettings(ctx context.Context, req UpdateRoomSettingsRequest) (domain.Room, error)
	GetRoomQRCode(ctx context.Context, roomID string) (domain.RoomQRCode, error)
	UpdateContact(ctx context.Context, req UpdateContactRequest) (domain.Contact, error)
	ListContactLabels(ctx context.Context) ([]domain.ContactLabel, error)
	CreateContactLabel(ctx context.Context, req CreateContactLabelRequest) (domain.ContactLabel, error)
	DeleteContactLabel(ctx context.Context, req DeleteContactLabelRequest) error
	ListFriendRequests(ctx context.Context, req ListFriendRequestsRequest) (ListFriendRequestsResult, error)
}

// -----------------------------------------------------------------------------
// 12. FeedPort
// -----------------------------------------------------------------------------

// ListFeedRequest queries social feed posts, author albums, or article feeds.
type ListFeedRequest struct {
	FeedKind   string        `json:"feed_kind,omitempty"`
	AuthorID   string        `json:"author_id,omitempty"`
	Query      string        `json:"query,omitempty"`
	PinnedOnly bool          `json:"pinned_only,omitempty"`
	PageSize   int32         `json:"page_size,omitempty"`
	PageToken  string        `json:"page_token,omitempty"`
	Extras     domain.Extras `json:"extras,omitempty"`
}

// ListFeedResult holds a paginated slice of feed publications.
type ListFeedResult struct {
	Partial       bool                   `json:"partial,omitempty"`
	Failures      []domain.TargetFailure `json:"failures,omitempty"`
	Items         []domain.Publication   `json:"items"`
	NextPageToken string                 `json:"next_page_token,omitempty"`
}

// GetFeedItemRequest retrieves a single feed post by ID.
type GetFeedItemRequest struct {
	ItemID  string        `json:"item_id"`
	Refresh bool          `json:"refresh,omitempty"`
	Extras  domain.Extras `json:"extras,omitempty"`
}

// PinFeedItemRequest pins or unpins one of the account's own feed posts.
type PinFeedItemRequest struct {
	ItemID string        `json:"item_id"`
	Pinned bool          `json:"pinned"`
	Extras domain.Extras `json:"extras,omitempty"`
}

// ReadArticleRequest extracts a linked article as Markdown from a message, moment, or favorite.
type ReadArticleRequest struct {
	SourceKind string        `json:"source_kind"` // "message"|"moment"|"collection"
	SourceID   string        `json:"source_id"`
	ItemIndex  int32         `json:"item_index,omitempty"`
	Extras     domain.Extras `json:"extras,omitempty"`
}

// ListSubscriptionsRequest lists or searches followed subscriptions/official accounts.
type ListSubscriptionsRequest struct {
	Query         string `json:"query,omitempty"`
	Kind          string `json:"kind,omitempty"`
	StarredOnly   bool   `json:"starred_only,omitempty"`
	IncludeRemote bool   `json:"include_remote,omitempty"`
	PageSize      int32  `json:"page_size,omitempty"`
	PageToken     string `json:"page_token,omitempty"`
}

// ListSubscriptionsResult holds a paginated slice of subscriptions.
type ListSubscriptionsResult struct {
	Subscriptions []domain.Subscription `json:"subscriptions"`
	NextPageToken string                `json:"next_page_token,omitempty"`
}

// HandleSubscriptionRequest follows, unfollows, stars/unstars, or triggers a menu action.
type HandleSubscriptionRequest struct {
	IdempotencyKey string                    `json:"idempotency_key,omitempty"`
	SubscriptionID string                    `json:"subscription_id,omitempty"`
	TargetRef      string                    `json:"target_ref,omitempty"`
	Action         domain.SubscriptionAction `json:"action"`
	MenuKey        string                    `json:"menu_key,omitempty"`
	Extras         domain.Extras             `json:"extras,omitempty"`
}

// HandleSubscriptionResult reports the outcome of a subscription action.
type HandleSubscriptionResult struct {
	Handled      bool                 `json:"handled"`
	Subscription *domain.Subscription `json:"subscription,omitempty"`
	Extras       domain.Extras        `json:"extras,omitempty"`
}

// FeedPort manages social feed browsing/pinning, article extraction, and subscription management.
type FeedPort interface {
	ListFeed(ctx context.Context, req ListFeedRequest) (ListFeedResult, error)
	GetFeedItem(ctx context.Context, req GetFeedItemRequest) (domain.Publication, error)
	PinFeedItem(ctx context.Context, req PinFeedItemRequest) (domain.Publication, error)
	ReadArticle(ctx context.Context, req ReadArticleRequest) (domain.ArticleContent, error)
	ListSubscriptions(ctx context.Context, req ListSubscriptionsRequest) (ListSubscriptionsResult, error)
	HandleSubscription(ctx context.Context, req HandleSubscriptionRequest) (HandleSubscriptionResult, error)
}

// -----------------------------------------------------------------------------
// 13. CollectionPort
// -----------------------------------------------------------------------------

// ListCollectionsRequest lists or searches saved favorites, bookmarks, or notes.
type ListCollectionsRequest struct {
	Kind        string `json:"kind,omitempty"`
	Tag         string `json:"tag,omitempty"`
	StarredOnly bool   `json:"starred_only,omitempty"`
	Query       string `json:"query,omitempty"`
	PageSize    int32  `json:"page_size,omitempty"`
	PageToken   string `json:"page_token,omitempty"`
}

// ListCollectionsResult holds a paginated slice of collection items.
type ListCollectionsResult struct {
	Items         []domain.CollectionItem `json:"items"`
	NextPageToken string                  `json:"next_page_token,omitempty"`
}

// SaveCollectionRequest saves a message, text snippet, or rich note into Collections.
type SaveCollectionRequest struct {
	IdempotencyKey  string            `json:"idempotency_key,omitempty"`
	Kind            string            `json:"kind,omitempty"`
	SourceMessageID string            `json:"source_message_id,omitempty"`
	Title           string            `json:"title,omitempty"`
	Text            string            `json:"text,omitempty"`
	Media           []domain.MediaRef `json:"media,omitempty"`
	Tags            []string          `json:"tags,omitempty"`
	Extras          domain.Extras     `json:"extras,omitempty"`
}

// UpdateCollectionRequest updates note content, tags, or star state on a collection item.
type UpdateCollectionRequest struct {
	ItemID     string        `json:"item_id"`
	Text       *string       `json:"text,omitempty"`
	AddTags    []string      `json:"add_tags,omitempty"`
	RemoveTags []string      `json:"remove_tags,omitempty"`
	Starred    *bool         `json:"starred,omitempty"`
	Extras     domain.Extras `json:"extras,omitempty"`
}

// CollectionPort manages saved favorites, bookmarks, rich notes, and tags.
type CollectionPort interface {
	ListCollections(ctx context.Context, req ListCollectionsRequest) (ListCollectionsResult, error)
	GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error)
	SaveCollection(ctx context.Context, req SaveCollectionRequest) (domain.CollectionItem, error)
	UpdateCollection(ctx context.Context, req UpdateCollectionRequest) (domain.CollectionItem, error)
	DeleteCollection(ctx context.Context, itemID string) error
	ListCollectionTags(ctx context.Context) ([]domain.CollectionTag, error)
}

// -----------------------------------------------------------------------------
// 14. PaymentPort
// -----------------------------------------------------------------------------

// ListPaymentsRequest lists pending transfers or payment records.
type ListPaymentsRequest struct {
	Direction string `json:"direction,omitempty"`
	Kind      string `json:"kind,omitempty"`
	PageSize  int32  `json:"page_size,omitempty"`
	PageToken string `json:"page_token,omitempty"`
}

// ListPaymentsResult holds a paginated slice of payment items.
type ListPaymentsResult struct {
	Items         []domain.PaymentItem `json:"items"`
	NextPageToken string               `json:"next_page_token,omitempty"`
}

// GetPaymentRequest inspects a transfer or red-packet status without moving funds.
type GetPaymentRequest struct {
	MessageID string        `json:"message_id,omitempty"`
	PaymentID string        `json:"payment_id,omitempty"`
	Extras    domain.Extras `json:"extras,omitempty"`
}

// HandlePaymentRequest executes a financial action (requires explicit Confirm=true).
type HandlePaymentRequest struct {
	IdempotencyKey string               `json:"idempotency_key,omitempty"`
	MessageID      string               `json:"message_id,omitempty"`
	PaymentID      string               `json:"payment_id,omitempty"`
	Action         domain.PaymentAction `json:"action"`
	Confirm        bool                 `json:"confirm"`
	Extras         domain.Extras        `json:"extras,omitempty"`
}

// PaymentPort provides inspection and guardrail-protected handling of transfers and red packets.
type PaymentPort interface {
	ListPayments(ctx context.Context, req ListPaymentsRequest) (ListPaymentsResult, error)
	GetPayment(ctx context.Context, req GetPaymentRequest) (domain.PaymentItem, error)
	HandlePayment(ctx context.Context, req HandlePaymentRequest) (domain.PaymentActionResult, error)
}
