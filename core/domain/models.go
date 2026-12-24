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
	NodeID           string             `json:"node_id,omitempty"`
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

// Publication represents a scheduled, in-flight, or published social content item.
type Publication struct {
	PublicationID string        `json:"publication_id"`
	DraftID       string        `json:"draft_id,omitempty"`
	AccountID     string        `json:"account_id"`
	Platform      string        `json:"platform,omitempty"`
	Kind          ContentKind   `json:"kind"`
	Status        PublishStatus `json:"status"`
	RemoteID      string        `json:"remote_id,omitempty"`
	RemoteURL     string        `json:"remote_url,omitempty"`
	Title         string        `json:"title,omitempty"`
	Body          string        `json:"body,omitempty"`
	Media         []MediaRef    `json:"media,omitempty"`
	Cover         *MediaRef     `json:"cover,omitempty"`
	Tags          []string      `json:"tags,omitempty"`
	ErrorMessage  string        `json:"error_message,omitempty"`
	ScheduledAt   time.Time     `json:"scheduled_at,omitempty"`
	PublishedAt   time.Time     `json:"published_at,omitempty"`
	CreatedAt     time.Time     `json:"created_at,omitempty"`
	UpdatedAt     time.Time     `json:"updated_at,omitempty"`
	Extras        Extras        `json:"extras,omitempty"`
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
	Kind           EventControlKind `json:"kind"`
	EarliestCursor int64            `json:"earliest_cursor,omitempty"`
	LatestCursor   int64            `json:"latest_cursor,omitempty"`
	Message        string           `json:"message,omitempty"`
	Timestamp      time.Time        `json:"timestamp,omitempty"`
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

// PluginRecord represents the full persisted definition of an automation or
// integration plugin (including source code for Goja scripts).
type PluginRecord struct {
	PluginID         string             `json:"plugin_id"`
	Name             string             `json:"name"`
	Description      string             `json:"description,omitempty"`
	Version          string             `json:"version,omitempty"`
	Kind             PluginKind         `json:"kind"`
	Enabled          bool               `json:"enabled"`
	SubscribedTopics []string           `json:"subscribed_topics,omitempty"`
	Permissions      []PluginPermission `json:"permissions,omitempty"`
	AllowedHosts     []string           `json:"allowed_hosts,omitempty"`
	SourceCode       string             `json:"source_code,omitempty"`
	LastError        string             `json:"last_error,omitempty"`
	CreatedAt        time.Time          `json:"created_at,omitempty"`
	UpdatedAt        time.Time          `json:"updated_at,omitempty"`
	Extras           Extras             `json:"extras,omitempty"`
}

// Summary projects a lightweight PluginSummary without the plugin's SourceCode.
func (p PluginRecord) Summary() PluginSummary {
	return PluginSummary{
		PluginID:         p.PluginID,
		Name:             p.Name,
		Description:      p.Description,
		Version:          p.Version,
		Kind:             p.Kind,
		Enabled:          p.Enabled,
		SubscribedTopics: p.SubscribedTopics,
		Permissions:      p.Permissions,
		AllowedHosts:     p.AllowedHosts,
		LastError:        p.LastError,
		CreatedAt:        p.CreatedAt,
		UpdatedAt:        p.UpdatedAt,
	}
}

// PluginSummary is a lightweight listing view of a plugin without full source code.
type PluginSummary struct {
	PluginID         string             `json:"plugin_id"`
	Name             string             `json:"name"`
	Description      string             `json:"description,omitempty"`
	Version          string             `json:"version,omitempty"`
	Kind             PluginKind         `json:"kind"`
	Enabled          bool               `json:"enabled"`
	SubscribedTopics []string           `json:"subscribed_topics,omitempty"`
	Permissions      []PluginPermission `json:"permissions,omitempty"`
	AllowedHosts     []string           `json:"allowed_hosts,omitempty"`
	LastError        string             `json:"last_error,omitempty"`
	CreatedAt        time.Time          `json:"created_at,omitempty"`
	UpdatedAt        time.Time          `json:"updated_at,omitempty"`
}

// RemoteNodeInfo describes a connected remote bridge worker node.
type RemoteNodeInfo struct {
	NodeID          string            `json:"node_id"`
	Name            string            `json:"name,omitempty"`
	Version         string            `json:"version,omitempty"`
	Status          BridgeNodeStatus  `json:"status"`
	Platforms       []string          `json:"platforms,omitempty"`
	ProviderIDs     []string          `json:"provider_ids,omitempty"`
	Labels          map[string]string `json:"labels,omitempty"`
	ConnectedAt     time.Time         `json:"connected_at,omitempty"`
	LastHeartbeatAt time.Time         `json:"last_heartbeat_at,omitempty"`
	Extras          Extras            `json:"extras,omitempty"`
}

// IdempotencyRecord caches the request fingerprint and serialized result of an
// idempotent write operation for deduplication within its TTL window (default 24h).
type IdempotencyRecord struct {
	Key          string    `json:"key"`
	AccountID    string    `json:"account_id,omitempty"`
	Operation    string    `json:"operation"`
	RequestHash  string    `json:"request_hash"`
	ResponseJSON string    `json:"response_json,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// IsExpired reports whether r has expired at or before now.
func (r IdempotencyRecord) IsExpired(now time.Time) bool {
	if r.ExpiresAt.IsZero() {
		return false
	}
	return !now.Before(r.ExpiresAt)
}
