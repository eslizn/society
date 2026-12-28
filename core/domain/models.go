package domain

import (
	"time"

	"github.com/eslizn/society/core/capability"
)

// DefaultIdempotencyTTL is the default retention window (24h) for write
// operation idempotency records.
const DefaultIdempotencyTTL = 24 * time.Hour

// Account represents a configured social or messaging platform account managed by Society.
type Account struct {
	AccountID        string             `json:"account_id"`
	ProviderID       string             `json:"provider_id"`
	Platform         string             `json:"platform"`
	DisplayName      string             `json:"display_name,omitempty"`
	Handle           string             `json:"handle,omitempty"`
	AvatarURL        string             `json:"avatar_url,omitempty"`
	Status           AccountStatus      `json:"status"`
	StatusMessage    string             `json:"status_message,omitempty"`
	WriteEnabled     bool               `json:"write_enabled"`
	Cooldown         time.Duration      `json:"cooldown,omitempty"`
	CoolingDownUntil time.Time          `json:"cooling_down_until,omitempty"`
	Labels           map[string]string  `json:"labels,omitempty"`
	Config           map[string]any     `json:"config,omitempty"`
	Capabilities     *capability.Report `json:"capabilities,omitempty"`
	CreatedAt        time.Time          `json:"created_at,omitempty"`
	UpdatedAt        time.Time          `json:"updated_at,omitempty"`
	LastSeenAt       time.Time          `json:"last_seen_at,omitempty"`
	Extras           Extras             `json:"extras,omitempty"`
}

// Target represents a conversation destination (user, room, channel, thread, or broadcast).
type Target struct {
	TargetID       string     `json:"target_id"`
	AccountID      string     `json:"account_id"`
	Platform       string     `json:"platform,omitempty"`
	Kind           TargetKind `json:"kind"`
	Name           string     `json:"name,omitempty"`
	Alias          string     `json:"alias,omitempty"`
	AvatarURL      string     `json:"avatar_url,omitempty"`
	MemberCount    int32      `json:"member_count,omitempty"`
	Muted          bool       `json:"muted,omitempty"`
	Pinned         bool       `json:"pinned,omitempty"`
	UnreadCount    int32      `json:"unread_count,omitempty"`
	LastActivityAt time.Time  `json:"last_activity_at,omitempty"`
	Extras         Extras     `json:"extras,omitempty"`
}

// Contact represents a user or peer in an account's contact directory.
type Contact struct {
	ContactID string    `json:"contact_id"`
	AccountID string    `json:"account_id"`
	Platform  string    `json:"platform,omitempty"`
	Name      string    `json:"name,omitempty"`
	Alias     string    `json:"alias,omitempty"`
	Handle    string    `json:"handle,omitempty"`
	AvatarURL string    `json:"avatar_url,omitempty"`
	Bio       string    `json:"bio,omitempty"`
	IsFriend  bool      `json:"is_friend,omitempty"`
	IsBlocked bool      `json:"is_blocked,omitempty"`
	Tags      []string  `json:"tags,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
	Extras    Extras    `json:"extras,omitempty"`
}

// Room represents metadata for a multi-participant group chat or channel.
type Room struct {
	RoomID       string    `json:"room_id"`
	AccountID    string    `json:"account_id"`
	Platform     string    `json:"platform,omitempty"`
	Topic        string    `json:"topic,omitempty"`
	Announcement string    `json:"announcement,omitempty"`
	AvatarURL    string    `json:"avatar_url,omitempty"`
	OwnerID      string    `json:"owner_id,omitempty"`
	MemberCount  int32     `json:"member_count,omitempty"`
	CreatedAt    time.Time `json:"created_at,omitempty"`
	Extras       Extras    `json:"extras,omitempty"`
}

// RoomQRCode holds an invite QR code image and/or decoded URL for a group room.
type RoomQRCode struct {
	RoomID    string    `json:"room_id"`
	AccountID string    `json:"account_id,omitempty"`
	Platform  string    `json:"platform,omitempty"`
	QRCodeURL string    `json:"qr_code_url,omitempty"`
	QRCodePNG []byte    `json:"qr_code_png,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	Extras    Extras    `json:"extras,omitempty"`
}

// RoomMember represents a participant in a group room or channel.
type RoomMember struct {
	MemberID  string    `json:"member_id"`
	RoomID    string    `json:"room_id"`
	Name      string    `json:"name,omitempty"`
	RoomAlias string    `json:"room_alias,omitempty"`
	AvatarURL string    `json:"avatar_url,omitempty"`
	Role      string    `json:"role,omitempty"`
	Muted     bool      `json:"muted,omitempty"`
	JoinedAt  time.Time `json:"joined_at,omitempty"`
	Extras    Extras    `json:"extras,omitempty"`
}

// Message represents a normalized chat message sent or received on a platform.
type Message struct {
	MessageID        string      `json:"message_id"`
	AccountID        string      `json:"account_id"`
	Platform         string      `json:"platform,omitempty"`
	TargetID         string      `json:"target_id"`
	TargetKind       TargetKind  `json:"target_kind,omitempty"`
	SenderID         string      `json:"sender_id,omitempty"`
	SenderName       string      `json:"sender_name,omitempty"`
	Kind             MessageKind `json:"kind"`
	Text             string      `json:"text,omitempty"`
	Media            []MediaRef  `json:"media,omitempty"`
	ReplyToMessageID string      `json:"reply_to_message_id,omitempty"`
	MentionIDs       []string    `json:"mention_ids,omitempty"`
	IsOutgoing       bool        `json:"is_outgoing,omitempty"`
	IsRecalled       bool        `json:"is_recalled,omitempty"`
	IsEdited         bool        `json:"is_edited,omitempty"`
	Timestamp        time.Time   `json:"timestamp,omitempty"`
	EditedAt         time.Time   `json:"edited_at,omitempty"`
	Extras           Extras      `json:"extras,omitempty"`
}

// ContentDraft represents an unpublished social content draft.
type ContentDraft struct {
	DraftID    string      `json:"draft_id"`
	AccountID  string      `json:"account_id"`
	Platform   string      `json:"platform,omitempty"`
	Kind       ContentKind `json:"kind"`
	Title      string      `json:"title,omitempty"`
	Body       string      `json:"body,omitempty"`
	Media      []MediaRef  `json:"media,omitempty"`
	Cover      *MediaRef   `json:"cover,omitempty"`
	Tags       []string    `json:"tags,omitempty"`
	Visibility string      `json:"visibility,omitempty"`
	Location   string      `json:"location,omitempty"`
	CreatedAt  time.Time   `json:"created_at,omitempty"`
	UpdatedAt  time.Time   `json:"updated_at,omitempty"`
	Extras     Extras      `json:"extras,omitempty"`
}

// EventTopicInboundPublication is the canonical topic emitted when a provider
// ingests a new post/publication from a subscribed external user or feed.
// Distinct from outbound "event.publication" emitted by PublishingPort.
const EventTopicInboundPublication = "event.inbound.publication"

// Publication represents a scheduled, in-flight, or published social content item.
type Publication struct {
	PublicationID   string        `json:"publication_id"`
	DraftID         string        `json:"draft_id,omitempty"`
	AccountID       string        `json:"account_id"`
	Platform        string        `json:"platform,omitempty"`
	Kind            ContentKind   `json:"kind"`
	Status          PublishStatus `json:"status"`
	RemoteID        string        `json:"remote_id,omitempty"`
	RemoteURL       string        `json:"remote_url,omitempty"`
	AuthorID        string        `json:"author_id,omitempty"`
	AuthorName      string        `json:"author_name,omitempty"`
	AuthorHandle    string        `json:"author_handle,omitempty"`
	AuthorAvatarURL string        `json:"author_avatar_url,omitempty"`
	Title           string        `json:"title,omitempty"`
	Body            string        `json:"body,omitempty"`
	Media           []MediaRef    `json:"media,omitempty"`
	Cover           *MediaRef     `json:"cover,omitempty"`
	Tags            []string      `json:"tags,omitempty"`
	ErrorMessage    string        `json:"error_message,omitempty"`
	ScheduledAt     time.Time     `json:"scheduled_at,omitempty"`
	PublishedAt     time.Time     `json:"published_at,omitempty"`
	CreatedAt       time.Time     `json:"created_at,omitempty"`
	UpdatedAt       time.Time     `json:"updated_at,omitempty"`
	Extras          Extras        `json:"extras,omitempty"`
}

// Comment represents a comment or reply on a published content item.
type Comment struct {
	CommentID       string     `json:"comment_id"`
	AccountID       string     `json:"account_id"`
	Platform        string     `json:"platform,omitempty"`
	ContentID       string     `json:"content_id"`
	ParentCommentID string     `json:"parent_comment_id,omitempty"`
	AuthorID        string     `json:"author_id,omitempty"`
	AuthorName      string     `json:"author_name,omitempty"`
	AuthorAvatarURL string     `json:"author_avatar_url,omitempty"`
	Text            string     `json:"text,omitempty"`
	Media           []MediaRef `json:"media,omitempty"`
	LikeCount       int64      `json:"like_count,omitempty"`
	ReplyCount      int64      `json:"reply_count,omitempty"`
	Pinned          bool       `json:"pinned,omitempty"`
	CreatedAt       time.Time  `json:"created_at,omitempty"`
	Extras          Extras     `json:"extras,omitempty"`
}

// MetricPoint represents a single timestamped observation in a metric series.
type MetricPoint struct {
	Timestamp time.Time         `json:"timestamp"`
	Value     float64           `json:"value"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// MetricSeries groups ordered MetricPoint samples under a named metric.
type MetricSeries struct {
	Name   string        `json:"name"`
	Unit   string        `json:"unit,omitempty"`
	Points []MetricPoint `json:"points,omitempty"`
}

// MetricSnapshot aggregates point-in-time counters and optional time series
// for an account or content item.
type MetricSnapshot struct {
	SubjectID  string             `json:"subject_id"`
	AccountID  string             `json:"account_id"`
	Platform   string             `json:"platform,omitempty"`
	CapturedAt time.Time          `json:"captured_at,omitempty"`
	Counters   map[string]float64 `json:"counters,omitempty"`
	Series     []MetricSeries     `json:"series,omitempty"`
	Extras     Extras             `json:"extras,omitempty"`
}

// EventEnvelope wraps a durable, cursor-ordered domain event emitted by Society.
type EventEnvelope struct {
	Cursor      int64        `json:"cursor"`
	EventID     string       `json:"event_id"`
	Topic       string       `json:"topic"`
	AccountID   string       `json:"account_id,omitempty"`
	Platform    string       `json:"platform,omitempty"`
	TargetID    string       `json:"target_id,omitempty"`
	Timestamp   time.Time    `json:"timestamp,omitempty"`
	PayloadJSON string       `json:"payload_json,omitempty"`
	Message     *Message     `json:"message,omitempty"`
	Comment     *Comment     `json:"comment,omitempty"`
	Publication *Publication `json:"publication,omitempty"`
	Account     *Account     `json:"account,omitempty"`
	Extras      Extras       `json:"extras,omitempty"`
}

// ControlFrame carries stream lifecycle signals such as heartbeats or cursor
// expiration notices on EventService and BridgeService streams.
type ControlFrame struct {
	// DeliveredCursor is the last matching event sent on this stream, not an ACK.
	DeliveredCursor int64            `json:"delivered_cursor,omitempty"`
	Kind            EventControlKind `json:"kind"`
	EarliestCursor  int64            `json:"earliest_cursor,omitempty"`
	LatestCursor    int64            `json:"latest_cursor,omitempty"`
	Message         string           `json:"message,omitempty"`
	Timestamp       time.Time        `json:"timestamp,omitempty"`
}

// AuthChallenge describes one interactive step or challenge in an account
// authentication session (QR code, SMS/TOTP code, OAuth URL, completion, etc.).
type AuthChallenge struct {
	SessionID    string       `json:"session_id"`
	AccountID    string       `json:"account_id"`
	Kind         AuthStepKind `json:"kind"`
	Prompt       string       `json:"prompt,omitempty"`
	QRCodeURL    string       `json:"qr_code_url,omitempty"`
	QRCodePNG    []byte       `json:"qr_code_png,omitempty"`
	OAuthURL     string       `json:"oauth_url,omitempty"`
	ChallengeID  string       `json:"challenge_id,omitempty"`
	ExpiresAt    time.Time    `json:"expires_at,omitempty"`
	ErrorMessage string       `json:"error_message,omitempty"`
	Account      *Account     `json:"account,omitempty"`
	Extras       Extras       `json:"extras,omitempty"`
}

// AuthSubmission carries user credentials, OTP codes, cookies, or challenge
// responses submitted to advance an interactive authentication session.
type AuthSubmission struct {
	AccountID   string            `json:"account_id"`
	SessionID   string            `json:"session_id"`
	ChallengeID string            `json:"challenge_id,omitempty"`
	Kind        AuthStepKind      `json:"kind"`
	Code        string            `json:"code,omitempty"`
	Secret      string            `json:"secret,omitempty"`
	Fields      map[string]string `json:"fields,omitempty"`
	Extras      Extras            `json:"extras,omitempty"`
}

// BlobMeta describes a stored content-addressed media object.
type BlobMeta struct {
	BlobSHA256 string    `json:"blob_sha256"`
	MimeType   string    `json:"mime_type,omitempty"`
	Filename   string    `json:"filename,omitempty"`
	SizeBytes  int64     `json:"size_bytes"`
	AccountID  string    `json:"account_id,omitempty"`
	CreatedAt  time.Time `json:"created_at,omitempty"`
	Extras     Extras    `json:"extras,omitempty"`
}

// IdempotencyState describes one attempt. Only terminal outcomes expire.
type IdempotencyState string

const (
	IdempotencyPending   IdempotencyState = "pending"
	IdempotencySucceeded IdempotencyState = "succeeded"
	IdempotencyFailed    IdempotencyState = "failed"
	IdempotencyUnknown   IdempotencyState = "unknown"
)

// IdempotencyRecord caches the request fingerprint and serialized result of an
// idempotent write operation for deduplication within its TTL window (default 24h).
type IdempotencyRecord struct {
	State        IdempotencyState `json:"state,omitempty"`
	AttemptID    string           `json:"attempt_id,omitempty"`
	Key          string           `json:"key"`
	AccountID    string           `json:"account_id,omitempty"`
	Operation    string           `json:"operation"`
	RequestHash  string           `json:"request_hash"`
	ResponseJSON string           `json:"response_json,omitempty"`
	CreatedAt    time.Time        `json:"created_at"`
	ExpiresAt    time.Time        `json:"expires_at"`
}

// IsExpired reports whether r has expired at or before now.
func (r IdempotencyRecord) IsExpired(now time.Time) bool {
	if r.State == IdempotencyUnknown || r.State == IdempotencyPending || r.ExpiresAt.IsZero() {
		return false
	}
	return !now.Before(r.ExpiresAt)
}

// OwnProfile represents the authenticated account's own personal profile.
type OwnProfile struct {
	AccountID   string    `json:"account_id"`
	Platform    string    `json:"platform,omitempty"`
	UserID      string    `json:"user_id,omitempty"`
	Handle      string    `json:"handle,omitempty"`
	DisplayName string    `json:"display_name,omitempty"`
	AvatarURL   string    `json:"avatar_url,omitempty"`
	CoverURL    string    `json:"cover_url,omitempty"`
	Bio         string    `json:"bio,omitempty"`
	Gender      string    `json:"gender,omitempty"`
	Country     string    `json:"country,omitempty"`
	Province    string    `json:"province,omitempty"`
	City        string    `json:"city,omitempty"`
	PatSuffix   string    `json:"pat_suffix,omitempty"`
	QRCodeURL   string    `json:"qr_code_url,omitempty"`
	QRCodePNG   []byte    `json:"qr_code_png,omitempty"`
	SyncedAt    time.Time `json:"synced_at,omitempty"`
	Extras      Extras    `json:"extras,omitempty"`
}

// TextStatus represents an ephemeral (e.g. 24-hour) personal text status.
type TextStatus struct {
	AccountID          string    `json:"account_id"`
	StatusID           string    `json:"status_id,omitempty"`
	Active             bool      `json:"active"`
	IconID             string    `json:"icon_id,omitempty"`
	IconLabel          string    `json:"icon_label,omitempty"`
	Text               string    `json:"text,omitempty"`
	Visibility         string    `json:"visibility,omitempty"`
	VisibilityUsers    []string  `json:"visibility_users,omitempty"`
	VisibilityLabelIDs []int64   `json:"visibility_label_ids,omitempty"`
	CreatedAt          time.Time `json:"created_at,omitempty"`
	ExpiresAt          time.Time `json:"expires_at,omitempty"`
	Extras             Extras    `json:"extras,omitempty"`
}

// ContactLabel represents a contact grouping label or tag.
type ContactLabel struct {
	LabelID   string `json:"label_id"`
	Name      string `json:"name"`
	SortOrder int64  `json:"sort_order,omitempty"`
	Extras    Extras `json:"extras,omitempty"`
}

// FriendRequest represents an incoming or outgoing contact request conversation.
type FriendRequest struct {
	RequestID   string    `json:"request_id"`
	AccountID   string    `json:"account_id"`
	Platform    string    `json:"platform,omitempty"`
	PeerID      string    `json:"peer_id"`
	DisplayName string    `json:"display_name,omitempty"`
	Direction   string    `json:"direction"` // "incoming"|"outgoing"
	Greeting    string    `json:"greeting,omitempty"`
	State       string    `json:"state,omitempty"`
	Actionable  bool      `json:"actionable,omitempty"`
	Version     string    `json:"version,omitempty"`
	UpdatedAt   time.Time `json:"updated_at,omitempty"`
	Extras      Extras    `json:"extras,omitempty"`
}

// MessageTranslation holds a platform-provided translation of a message.
type MessageTranslation struct {
	MessageID      string `json:"message_id"`
	Provider       string `json:"provider,omitempty"`
	TargetLanguage string `json:"target_language,omitempty"`
	Text           string `json:"text,omitempty"`
	Extras         Extras `json:"extras,omitempty"`
}

// MessageTranscript holds a voice-to-text transcript of an audio message.
type MessageTranscript struct {
	MessageID string `json:"message_id"`
	Provider  string `json:"provider,omitempty"`
	Status    string `json:"status,omitempty"`
	Text      string `json:"text,omitempty"`
	Extras    Extras `json:"extras,omitempty"`
}

// ArticleContent represents a fetched article rendered as Markdown.
type ArticleContent struct {
	Title       string     `json:"title,omitempty"`
	Author      string     `json:"author,omitempty"`
	SourceName  string     `json:"source_name,omitempty"`
	URL         string     `json:"url,omitempty"`
	Markdown    string     `json:"markdown,omitempty"`
	PublishedAt time.Time  `json:"published_at,omitempty"`
	Media       []MediaRef `json:"media,omitempty"`
	Extras      Extras     `json:"extras,omitempty"`
}

// Subscription represents a followed or searchable subscription/official account.
type Subscription struct {
	SubscriptionID string `json:"subscription_id"`
	AccountID      string `json:"account_id"`
	Platform       string `json:"platform,omitempty"`
	Name           string `json:"name,omitempty"`
	Handle         string `json:"handle,omitempty"`
	Description    string `json:"description,omitempty"`
	AvatarURL      string `json:"avatar_url,omitempty"`
	Kind           string `json:"kind,omitempty"`
	Starred        bool   `json:"starred,omitempty"`
	Verified       bool   `json:"verified,omitempty"`
	MenuJSON       string `json:"menu_json,omitempty"`
	Extras         Extras `json:"extras,omitempty"`
}

// CollectionItem represents a saved favorite, bookmark, or rich note.
type CollectionItem struct {
	ItemID     string     `json:"item_id"`
	AccountID  string     `json:"account_id"`
	Platform   string     `json:"platform,omitempty"`
	Kind       string     `json:"kind,omitempty"`
	Title      string     `json:"title,omitempty"`
	Text       string     `json:"text,omitempty"`
	SourceID   string     `json:"source_id,omitempty"`
	SourceName string     `json:"source_name,omitempty"`
	URL        string     `json:"url,omitempty"`
	Media      []MediaRef `json:"media,omitempty"`
	Tags       []string   `json:"tags,omitempty"`
	Starred    bool       `json:"starred,omitempty"`
	CreatedAt  time.Time  `json:"created_at,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at,omitempty"`
	Extras     Extras     `json:"extras,omitempty"`
}

// CollectionTag represents a tag applied to saved collection items.
type CollectionTag struct {
	TagID  string `json:"tag_id"`
	Name   string `json:"name"`
	Count  int64  `json:"count,omitempty"`
	Extras Extras `json:"extras,omitempty"`
}

// PaymentItem represents a transfer or red-packet record in a conversation.
type PaymentItem struct {
	PaymentID  string    `json:"payment_id"`
	AccountID  string    `json:"account_id"`
	Platform   string    `json:"platform,omitempty"`
	MessageID  string    `json:"message_id,omitempty"`
	TargetID   string    `json:"target_id,omitempty"`
	Kind       string    `json:"kind"`      // "transfer"|"red_packet"
	Direction  string    `json:"direction"` // "sent"|"received"
	Status     string    `json:"status,omitempty"`
	AmountText string    `json:"amount_text,omitempty"`
	Currency   string    `json:"currency,omitempty"`
	Memo       string    `json:"memo,omitempty"`
	SenderID   string    `json:"sender_id,omitempty"`
	ReceiverID string    `json:"receiver_id,omitempty"`
	ExpiresAt  time.Time `json:"expires_at,omitempty"`
	CreatedAt  time.Time `json:"created_at,omitempty"`
	Extras     Extras    `json:"extras,omitempty"`
}

// PaymentActionResult reports the outcome of accepting/refusing a transfer or opening a red packet.
type PaymentActionResult struct {
	PaymentID string        `json:"payment_id,omitempty"`
	MessageID string        `json:"message_id,omitempty"`
	Action    PaymentAction `json:"action"`
	Outcome   string        `json:"outcome,omitempty"`
	Status    string        `json:"status,omitempty"`
	Message   string        `json:"message,omitempty"`
	Payment   *PaymentItem  `json:"payment,omitempty"`
	Extras    Extras        `json:"extras,omitempty"`
}
