package provider

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/eslizn/society/core/domain"
)

// -----------------------------------------------------------------------------
// 1. AuthPort (7 methods)
// -----------------------------------------------------------------------------

// StartAuthRequest initiates an interactive authentication flow.
type StartAuthRequest struct {
	Method domain.AuthMethod `json:"method,omitempty"`
	Params map[string]any    `json:"params,omitempty"`
	Extras domain.Extras     `json:"extras,omitempty"`
}

// SessionState reports credential patches to persist encrypted in Account.Config
// and config keys to clear upon Logout.
type SessionState struct {
	Patch     map[string]any `json:"patch,omitempty"`
	ClearKeys []string       `json:"clear_keys,omitempty"`
}

// AuthPort manages interactive login flows (QR, SMS/TOTP, OAuth2, ticket) and logout.
type AuthPort interface {
	StartAuth(ctx context.Context, req StartAuthRequest) (domain.AuthChallenge, error)
	GetAuth(ctx context.Context, sessionID string) (domain.AuthChallenge, error)
	SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error)
	WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error)
	CancelAuth(ctx context.Context, sessionID string) error
	Logout(ctx context.Context) error
	SessionState(ctx context.Context) (SessionState, error)
}

// -----------------------------------------------------------------------------
// 2. EntityPort (4 methods)
// -----------------------------------------------------------------------------

// GetEntityRequest fetches a single entity addressed by SubjectRef.
// Set IncludeQRCode to populate Entity.QRCode for SubjectSelf or SubjectRoom.
type GetEntityRequest struct {
	Subject       domain.SubjectRef `json:"subject"`
	Refresh       bool              `json:"refresh,omitempty"`
	IncludeQRCode bool              `json:"include_qr_code,omitempty"`
	Extras        domain.Extras     `json:"extras,omitempty"`
}

// ListEntitiesRequest lists or searches entities of a given SubjectKind.
type ListEntitiesRequest struct {
	Kind          domain.SubjectKind `json:"kind"`
	Query         string             `json:"query,omitempty"`
	IncludeRemote bool               `json:"include_remote,omitempty"`
	PageSize      int32              `json:"page_size,omitempty"`
	PageToken     string             `json:"page_token,omitempty"`
	Extras        domain.Extras      `json:"extras,omitempty"`
}

// ListEntitiesResult holds a paginated slice of entities.
type ListEntitiesResult struct {
	Entities      []domain.Entity `json:"entities"`
	NextPageToken string          `json:"next_page_token,omitempty"`
}

// UpdateEntityRequest patches mutable metadata on self, user/contact, conversation, or room entities.
type UpdateEntityRequest struct {
	Subject         domain.SubjectRef `json:"subject"`
	DisplayName     *string           `json:"display_name,omitempty"`
	Alias           *string           `json:"alias,omitempty"`
	Bio             *string           `json:"bio,omitempty"`
	Gender          *string           `json:"gender,omitempty"`
	Country         *string           `json:"country,omitempty"`
	Province        *string           `json:"province,omitempty"`
	City            *string           `json:"city,omitempty"`
	PatSuffix       *string           `json:"pat_suffix,omitempty"`
	Avatar          *domain.MediaRef  `json:"avatar,omitempty"`
	Cover           *domain.MediaRef  `json:"cover,omitempty"`
	Topic           *string           `json:"topic,omitempty"`
	Announcement    *string           `json:"announcement,omitempty"`
	Muted           *bool             `json:"muted,omitempty"`
	Pinned          *bool             `json:"pinned,omitempty"`
	Folded          *bool             `json:"folded,omitempty"`
	MarkUnread      *bool             `json:"mark_unread,omitempty"`
	JoinApproval    *bool             `json:"join_approval,omitempty"`
	MyDisplayName   *string           `json:"my_display_name,omitempty"`
	SavedToContacts *bool             `json:"saved_to_contacts,omitempty"`
	ChatsOnly       *bool             `json:"chats_only,omitempty"`
	HideMyFeed      *bool             `json:"hide_my_feed,omitempty"`
	HideTheirFeed   *bool             `json:"hide_their_feed,omitempty"`
	Starred         *bool             `json:"starred,omitempty"`
	Blocked         *bool             `json:"blocked,omitempty"`
	ExpectedVersion string            `json:"expected_version,omitempty"`
	Extras          domain.Extras     `json:"extras,omitempty"`
}

// SyncEntitiesRequest triggers an upstream directory/entity refresh.
type SyncEntitiesRequest struct {
	Kinds  []domain.SubjectKind `json:"kinds,omitempty"`
	Extras domain.Extras        `json:"extras,omitempty"`
}

// SyncEntitiesResult reports synced entity counts by SubjectKind.
type SyncEntitiesResult struct {
	Counts   map[domain.SubjectKind]int32 `json:"counts,omitempty"`
	SyncedAt time.Time                    `json:"synced_at"`
}

// EntityPort unifies self profile, contacts, conversations, rooms, official accounts, shops, and symbols.
type EntityPort interface {
	GetEntity(ctx context.Context, req GetEntityRequest) (domain.Entity, error)
	ListEntities(ctx context.Context, req ListEntitiesRequest) (ListEntitiesResult, error)
	UpdateEntity(ctx context.Context, req UpdateEntityRequest) (domain.Entity, error)
	SyncEntities(ctx context.Context, req SyncEntitiesRequest) (SyncEntitiesResult, error)
}

// -----------------------------------------------------------------------------
// 3. RelationPort (2 methods)
// -----------------------------------------------------------------------------

// ListRelationsRequest queries social graph edges or pending requests.
type ListRelationsRequest struct {
	Kind           domain.RelationKind `json:"kind"`
	Direction      string              `json:"direction,omitempty"` // "incoming"|"outgoing"
	ActionableOnly bool                `json:"actionable_only,omitempty"`
	Query          string              `json:"query,omitempty"`
	PageSize       int32               `json:"page_size,omitempty"`
	PageToken      string              `json:"page_token,omitempty"`
	Extras         domain.Extras       `json:"extras,omitempty"`
}

// ListRelationsResult holds a paginated slice of relation edges.
type ListRelationsResult struct {
	Edges         []domain.RelationEdge `json:"edges"`
	NextPageToken string                `json:"next_page_token,omitempty"`
}

// ActRelationRequest mutates a social graph edge or triggers an official account menu click.
type ActRelationRequest struct {
	IdempotencyKey string                `json:"idempotency_key,omitempty"`
	Target         domain.SubjectRef     `json:"target"`
	Action         domain.RelationAction `json:"action"`
	RequestID      string                `json:"request_id,omitempty"`
	Greeting       string                `json:"greeting,omitempty"`
	MenuKey        string                `json:"menu_key,omitempty"`
	Extras         domain.Extras         `json:"extras,omitempty"`
}

// ActRelationResult reports the outcome of a relation mutation.
type ActRelationResult struct {
	Handled bool                 `json:"handled"`
	Edge    *domain.RelationEdge `json:"edge,omitempty"`
	Entity  *domain.Entity       `json:"entity,omitempty"`
}

// RelationPort manages follows, friendships, blocks, stars, and official account menu clicks.
type RelationPort interface {
	ListRelations(ctx context.Context, req ListRelationsRequest) (ListRelationsResult, error)
	ActRelation(ctx context.Context, req ActRelationRequest) (ActRelationResult, error)
}

// -----------------------------------------------------------------------------
// 4. RoomPort (5 methods)
// -----------------------------------------------------------------------------

// CreateRoomRequest creates a new group room or channel.
type CreateRoomRequest struct {
	IdempotencyKey string        `json:"idempotency_key,omitempty"`
	Topic          string        `json:"topic,omitempty"`
	MemberIDs      []string      `json:"member_ids"`
	Extras         domain.Extras `json:"extras,omitempty"`
}

// LeaveRoomRequest leaves a joined group room.
type LeaveRoomRequest struct {
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	Room           domain.SubjectRef `json:"room"`
	Extras         domain.Extras     `json:"extras,omitempty"`
}

// ListRoomMembersRequest lists participants in a room or channel.
type ListRoomMembersRequest struct {
	Room      domain.SubjectRef `json:"room"`
	PageSize  int32             `json:"page_size,omitempty"`
	PageToken string            `json:"page_token,omitempty"`
	Extras    domain.Extras     `json:"extras,omitempty"`
}

// ListRoomMembersResult holds a paginated list of room members.
type ListRoomMembersResult struct {
	Members       []domain.RoomMember `json:"members"`
	NextPageToken string              `json:"next_page_token,omitempty"`
}

// MutateRoomMembersRequest adds/removes members or updates admin roles.
type MutateRoomMembersRequest struct {
	IdempotencyKey string                      `json:"idempotency_key,omitempty"`
	Room           domain.SubjectRef           `json:"room"`
	Action         domain.MemberMutationAction `json:"action"`
	MemberIDs      []string                    `json:"member_ids"`
	Message        string                      `json:"message,omitempty"`
	Extras         domain.Extras               `json:"extras,omitempty"`
}

// MutateRoomMembersResult reports succeeded and failed member IDs.
type MutateRoomMembersResult struct {
	SucceededIDs []string `json:"succeeded_ids,omitempty"`
	FailedIDs    []string `json:"failed_ids,omitempty"`
}

// RestrictRoomMemberRequest mutes, unmutes, bans, unbans, or kicks a room member.
type RestrictRoomMemberRequest struct {
	Room        domain.SubjectRef            `json:"room"`
	MemberID    string                       `json:"member_id"`
	Restriction domain.MemberRestrictionKind `json:"restriction"`
	Duration    time.Duration                `json:"duration,omitempty"`
	Reason      string                       `json:"reason,omitempty"`
	Extras      domain.Extras                `json:"extras,omitempty"`
}

// RestrictRoomMemberResult reports moderation outcome and optional expiry.
type RestrictRoomMemberResult struct {
	Applied bool      `json:"applied"`
	Until   time.Time `json:"until,omitempty"`
}

// RoomPort consolidates group lifecycle, membership, admin promotion, and moderation.
type RoomPort interface {
	CreateRoom(ctx context.Context, req CreateRoomRequest) (domain.Entity, error)
	LeaveRoom(ctx context.Context, req LeaveRoomRequest) error
	ListRoomMembers(ctx context.Context, req ListRoomMembersRequest) (ListRoomMembersResult, error)
	MutateRoomMembers(ctx context.Context, req MutateRoomMembersRequest) (MutateRoomMembersResult, error)
	RestrictRoomMember(ctx context.Context, req RestrictRoomMemberRequest) (RestrictRoomMemberResult, error)
}

// -----------------------------------------------------------------------------
// 5. MessagingPort (5 methods)
// -----------------------------------------------------------------------------

// SendMessageRequest sends a new message or reply (with optional ScheduledAt).
type SendMessageRequest struct {
	IdempotencyKey   string             `json:"idempotency_key,omitempty"`
	Target           domain.SubjectRef  `json:"target"`
	ReplyToMessageID string             `json:"reply_to_message_id,omitempty"`
	Kind             domain.MessageKind `json:"kind"`
	Text             string             `json:"text,omitempty"`
	Media            []domain.MediaRef  `json:"media,omitempty"`
	MentionIDs       []string           `json:"mention_ids,omitempty"`
	ScheduledAt      time.Time          `json:"scheduled_at,omitempty"`
	Extras           domain.Extras      `json:"extras,omitempty"`
}

// ListMessagesRequest queries historical or searched messages in a conversation.
type ListMessagesRequest struct {
	Target          domain.SubjectRef `json:"target"`
	Query           string            `json:"query,omitempty"`
	BeforeMessageID string            `json:"before_message_id,omitempty"`
	AfterMessageID  string            `json:"after_message_id,omitempty"`
	PageSize        int32             `json:"page_size,omitempty"`
	PageToken       string            `json:"page_token,omitempty"`
	Extras          domain.Extras     `json:"extras,omitempty"`
}

// ListMessagesResult holds a paginated slice of messages.
type ListMessagesResult struct {
	Messages      []domain.Message `json:"messages"`
	NextPageToken string           `json:"next_page_token,omitempty"`
}

// EditMessageRequest edits text or media of an existing message.
type EditMessageRequest struct {
	Message domain.SubjectRef `json:"message"`
	Text    string            `json:"text,omitempty"`
	Media   []domain.MediaRef `json:"media,omitempty"`
	Extras  domain.Extras     `json:"extras,omitempty"`
}

// ForwardMessageRequest forwards a message to one or more destination conversations.
type ForwardMessageRequest struct {
	IdempotencyKey string              `json:"idempotency_key,omitempty"`
	Message        domain.SubjectRef   `json:"message"`
	Destinations   []domain.SubjectRef `json:"destinations"`
	Comment        string              `json:"comment,omitempty"`
	Extras         domain.Extras       `json:"extras,omitempty"`
}

// SetConversationStateRequest updates read receipts or typing/recording indicators.
type SetConversationStateRequest struct {
	Target        domain.SubjectRef `json:"target"`
	UpToMessageID string            `json:"up_to_message_id,omitempty"`
	Typing        *bool             `json:"typing,omitempty"`
	TypingMode    domain.TypingMode `json:"typing_mode,omitempty"`
	Extras        domain.Extras     `json:"extras,omitempty"`
}

// MessagingPort handles direct/group messaging, history/search, editing, forwarding, and conversation state.
type MessagingPort interface {
	SendMessage(ctx context.Context, req SendMessageRequest) (domain.Message, error)
	ListMessages(ctx context.Context, req ListMessagesRequest) (ListMessagesResult, error)
	EditMessage(ctx context.Context, req EditMessageRequest) (domain.Message, error)
	ForwardMessage(ctx context.Context, req ForwardMessageRequest) ([]domain.Message, error)
	SetConversationState(ctx context.Context, req SetConversationStateRequest) error
}

// -----------------------------------------------------------------------------
// 6. ContentPort (5 methods)
// -----------------------------------------------------------------------------

// GetContentRequest fetches a single publication or checks publish status by SubjectRef.
type GetContentRequest struct {
	Subject domain.SubjectRef `json:"subject"`
	Extras  domain.Extras     `json:"extras,omitempty"`
}

// ListContentRequest reads feeds (user/shop/symbol/topic/home/watch) or searches content.
type ListContentRequest struct {
	Target    domain.SubjectRef `json:"target"`
	FeedKind  string            `json:"feed_kind,omitempty"` // e.g. "home", "following", "explore", "posts", "reviews", "watch"
	Query     string            `json:"query,omitempty"`
	PageSize  int32             `json:"page_size,omitempty"`
	PageToken string            `json:"page_token,omitempty"`
	Extras    domain.Extras     `json:"extras,omitempty"`
}

// ListContentResult holds paginated content items and optional partial aggregation failures.
type ListContentResult struct {
	Items         []domain.Publication   `json:"items"`
	NextPageToken string                 `json:"next_page_token,omitempty"`
	Failures      []domain.TargetFailure `json:"failures,omitempty"`
	Partial       bool                   `json:"partial,omitempty"`
}

// PublishContentRequest publishes a post, article, video, moment, shop review, or remote schedule.
type PublishContentRequest struct {
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	DraftID        string             `json:"draft_id,omitempty"`
	Destination    domain.SubjectRef  `json:"destination,omitempty"`
	ReplyTo        *domain.SubjectRef `json:"reply_to,omitempty"`
	Kind           domain.ContentKind `json:"kind"`
	Title          string             `json:"title,omitempty"`
	Body           string             `json:"body,omitempty"`
	Media          []domain.MediaRef  `json:"media,omitempty"`
	Cover          *domain.MediaRef   `json:"cover,omitempty"`
	Tags           []string           `json:"tags,omitempty"`
	Visibility     string             `json:"visibility,omitempty"`
	Location       string             `json:"location,omitempty"`
	ScheduledAt    time.Time          `json:"scheduled_at,omitempty"`
	Extras         domain.Extras      `json:"extras,omitempty"`
}

// ListCommentsRequest fetches comments on a publication, shop, or moment.
type ListCommentsRequest struct {
	Target          domain.SubjectRef `json:"target"`
	ParentCommentID string            `json:"parent_comment_id,omitempty"`
	PageSize        int32             `json:"page_size,omitempty"`
	PageToken       string            `json:"page_token,omitempty"`
	Extras          domain.Extras     `json:"extras,omitempty"`
}

// ListCommentsResult holds paginated comments.
type ListCommentsResult struct {
	Comments      []domain.Comment `json:"comments"`
	NextPageToken string           `json:"next_page_token,omitempty"`
}

// PostCommentRequest posts a top-level or nested comment reply.
type PostCommentRequest struct {
	IdempotencyKey  string            `json:"idempotency_key,omitempty"`
	Target          domain.SubjectRef `json:"target"`
	ParentCommentID string            `json:"parent_comment_id,omitempty"`
	Text            string            `json:"text"`
	Media           []domain.MediaRef `json:"media,omitempty"`
	Extras          domain.Extras     `json:"extras,omitempty"`
}

// ContentPort unifies feeds, search, content publishing, shop reviews, remote schedules, and comments.
type ContentPort interface {
	GetContent(ctx context.Context, req GetContentRequest) (domain.Publication, error)
	ListContent(ctx context.Context, req ListContentRequest) (ListContentResult, error)
	PublishContent(ctx context.Context, req PublishContentRequest) (domain.Publication, error)
	ListComments(ctx context.Context, req ListCommentsRequest) (ListCommentsResult, error)
	PostComment(ctx context.Context, req PostCommentRequest) (domain.Comment, error)
}

// -----------------------------------------------------------------------------
// 7. RemoteDraftPort (2 methods)
// -----------------------------------------------------------------------------

// SaveRemoteDraftRequest persists a draft explicitly to an upstream platform draft box.
type SaveRemoteDraftRequest struct {
	DraftID     string             `json:"draft_id,omitempty"`
	Destination domain.SubjectRef  `json:"destination,omitempty"`
	Kind        domain.ContentKind `json:"kind"`
	Title       string             `json:"title,omitempty"`
	Body        string             `json:"body,omitempty"`
	Media       []domain.MediaRef  `json:"media,omitempty"`
	Cover       *domain.MediaRef   `json:"cover,omitempty"`
	Tags        []string           `json:"tags,omitempty"`
	Visibility  string             `json:"visibility,omitempty"`
	Location    string             `json:"location,omitempty"`
	Extras      domain.Extras      `json:"extras,omitempty"`
}

// DeleteRemoteDraftRequest deletes an upstream platform draft.
type DeleteRemoteDraftRequest struct {
	RemoteDraftID string        `json:"remote_draft_id"`
	Extras        domain.Extras `json:"extras,omitempty"`
}

// RemoteDraftPort optionally syncs drafts upstream when DraftModeRemote is requested.
type RemoteDraftPort interface {
	SaveRemoteDraft(ctx context.Context, req SaveRemoteDraftRequest) (domain.ContentDraft, error)
	DeleteRemoteDraft(ctx context.Context, req DeleteRemoteDraftRequest) error
}

// -----------------------------------------------------------------------------
// 8. InteractionPort (3 methods)
// -----------------------------------------------------------------------------

// SetReactionRequest applies or removes a reaction/like on a message, publication, or comment.
type SetReactionRequest struct {
	Subject  domain.SubjectRef `json:"subject"`
	Reaction string            `json:"reaction,omitempty"` // e.g. "like", "👍"
	Active   bool              `json:"active"`
	Extras   domain.Extras     `json:"extras,omitempty"`
}

// SetPinnedRequest pins or unpins a conversation, message, publication, or comment.
type SetPinnedRequest struct {
	Subject domain.SubjectRef `json:"subject"`
	Pinned  bool              `json:"pinned"`
	Extras  domain.Extras     `json:"extras,omitempty"`
}

// DeleteSubjectRequest deletes or recalls a message, publication, comment, or collection item.
type DeleteSubjectRequest struct {
	Subject domain.SubjectRef `json:"subject"`
	Extras  domain.Extras     `json:"extras,omitempty"`
}

// InteractionPort unifies reactions, pinning, and recall/deletion across SubjectRef kinds.
type InteractionPort interface {
	SetReaction(ctx context.Context, req SetReactionRequest) (bool, error)
	SetPinned(ctx context.Context, req SetPinnedRequest) (bool, error)
	DeleteSubject(ctx context.Context, req DeleteSubjectRequest) error
}

// -----------------------------------------------------------------------------
// 9. CollectionPort (4 methods)
// -----------------------------------------------------------------------------

// ListCollectionsRequest queries saved bookmarks, favorites, or notes.
type ListCollectionsRequest struct {
	Kind      string        `json:"kind,omitempty"`
	Tag       string        `json:"tag,omitempty"`
	Query     string        `json:"query,omitempty"`
	PageSize  int32         `json:"page_size,omitempty"`
	PageToken string        `json:"page_token,omitempty"`
	Extras    domain.Extras `json:"extras,omitempty"`
}

// ListCollectionsResult holds paginated collection items.
type ListCollectionsResult struct {
	Items         []domain.CollectionItem `json:"items"`
	NextPageToken string                  `json:"next_page_token,omitempty"`
}

// SaveCollectionRequest bookmarks any SubjectRef or creates a rich note item.
type SaveCollectionRequest struct {
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	Source         *domain.SubjectRef `json:"source,omitempty"`
	Kind           string             `json:"kind,omitempty"`
	Title          string             `json:"title,omitempty"`
	Text           string             `json:"text,omitempty"`
	URL            string             `json:"url,omitempty"`
	Media          []domain.MediaRef  `json:"media,omitempty"`
	Tags           []string           `json:"tags,omitempty"`
	Starred        bool               `json:"starred,omitempty"`
	Extras         domain.Extras      `json:"extras,omitempty"`
}

// UpdateCollectionRequest edits an existing collection note/bookmark.
type UpdateCollectionRequest struct {
	Subject domain.SubjectRef `json:"subject"`
	Title   *string           `json:"title,omitempty"`
	Text    *string           `json:"text,omitempty"`
	Tags    []string          `json:"tags,omitempty"`
	Starred *bool             `json:"starred,omitempty"`
	Extras  domain.Extras     `json:"extras,omitempty"`
}

// CollectionPort manages cross-platform bookmarks, favorites, and rich notes.
type CollectionPort interface {
	ListCollections(ctx context.Context, req ListCollectionsRequest) (ListCollectionsResult, error)
	GetCollection(ctx context.Context, subject domain.SubjectRef) (domain.CollectionItem, error)
	SaveCollection(ctx context.Context, req SaveCollectionRequest) (domain.CollectionItem, error)
	UpdateCollection(ctx context.Context, req UpdateCollectionRequest) (domain.CollectionItem, error)
}

// -----------------------------------------------------------------------------
// 10. TaxonomyPort (4 methods)
// -----------------------------------------------------------------------------

// CreateTagRequest creates a label/tag/folder in a given TagScope.
type CreateTagRequest struct {
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	Scope          domain.TagScope `json:"scope"`
	Name           string          `json:"name"`
	Extras         domain.Extras   `json:"extras,omitempty"`
}

// DeleteTagRequest deletes a label/tag/folder in a given TagScope.
type DeleteTagRequest struct {
	Scope  domain.TagScope `json:"scope"`
	TagID  string          `json:"tag_id"`
	Extras domain.Extras   `json:"extras,omitempty"`
}

// AssignTagsRequest attaches or replaces tags on any SubjectRef.
type AssignTagsRequest struct {
	Scope   domain.TagScope   `json:"scope"`
	Subject domain.SubjectRef `json:"subject"`
	TagIDs  []string          `json:"tag_ids"`
	Replace bool              `json:"replace,omitempty"`
	Extras  domain.Extras     `json:"extras,omitempty"`
}

// TaxonomyPort unifies contact labels, subscriber tags, and collection tags/folders.
type TaxonomyPort interface {
	ListTags(ctx context.Context, scope domain.TagScope) ([]domain.Tag, error)
	CreateTag(ctx context.Context, req CreateTagRequest) (domain.Tag, error)
	DeleteTag(ctx context.Context, req DeleteTagRequest) error
	AssignTags(ctx context.Context, req AssignTagsRequest) error
}

// -----------------------------------------------------------------------------
// 11. MediaPort (3 methods)
// -----------------------------------------------------------------------------

// UploadMediaRequest streams media bytes to a platform upload endpoint.
type UploadMediaRequest struct {
	Reader  io.ReadSeeker   `json:"-"`
	Ref     domain.MediaRef `json:"ref,omitempty"`
	Meta    domain.BlobMeta `json:"meta,omitempty"`
	Purpose string          `json:"purpose,omitempty"`
	Extras  domain.Extras   `json:"extras,omitempty"`
}

// MediaPort handles streaming media uploads, downloads, and ref resolution.
type MediaPort interface {
	UploadMedia(ctx context.Context, req UploadMediaRequest) (domain.MediaRef, error)
	DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error)
	ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error)
}

// -----------------------------------------------------------------------------
// 12. InsightPort (2 methods)
// -----------------------------------------------------------------------------

// GetMetricsRequest queries analytics counters/time-series for any SubjectRef.
type GetMetricsRequest struct {
	Subject domain.SubjectRef `json:"subject"`
	Since   time.Time         `json:"since,omitempty"`
	Until   time.Time         `json:"until,omitempty"`
	Period  string            `json:"period,omitempty"`
	Metrics []string          `json:"metrics,omitempty"`
	Extras  domain.Extras     `json:"extras,omitempty"`
}

// ExtractArticleRequest fetches full-text article Markdown for a SubjectRef or URL.
type ExtractArticleRequest struct {
	Subject domain.SubjectRef `json:"subject,omitempty"`
	URL     string            `json:"url,omitempty"`
	Extras  domain.Extras     `json:"extras,omitempty"`
}

// InsightPort provides polymorphic metrics and full-text article extraction.
type InsightPort interface {
	GetMetrics(ctx context.Context, req GetMetricsRequest) (domain.MetricSnapshot, error)
	ExtractArticle(ctx context.Context, req ExtractArticleRequest) (domain.ArticleContent, error)
}

// -----------------------------------------------------------------------------
// 13. WebhookInboundPort (2 methods)
// -----------------------------------------------------------------------------

// WebhookSpec declares metadata for a driver's Scope-mounted inbound webhook.
type WebhookSpec struct {
	Methods       []string `json:"methods,omitempty"`
	VerifyHeader  string   `json:"verify_header,omitempty"`
	MaxBodyBytes  int64    `json:"max_body_bytes,omitempty"`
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
