package domain

import (
	"time"

	"github.com/eslizn/society/core/capability"
)

// DefaultIdempotencyTTL is the default retention window (24h) for write
// operation idempotency records.
const DefaultIdempotencyTTL = 24 * time.Hour

// Canonical event topic constants shared between domain, engine, and SDK.
const (
	EventTopicInboundMessage     = "event.inbound.message"
	EventTopicInboundPublication = "event.inbound.publication"
	EventTopicAccountStatus      = "event.account.status"
	EventTopicAuthChallenge      = "event.auth.challenge"
	EventTopicEngagement         = "event.engagement"
	EventTopicPublication        = "event.publication"
	EventTopicRelation           = "event.relation"
	EventTopicMutation           = "event.mutation"
	EventTopicScheduleFailed     = "event.schedule.failed"
	EventTopicSystem             = "event.system"
)

// Account represents a configured social or messaging platform account managed by Society.
type Account struct {
	AccountID        string                                      `json:"account_id"`
	ProviderID       string                                      `json:"provider_id"`
	Platform         string                                      `json:"platform"`
	DisplayName      string                                      `json:"display_name,omitempty"`
	Handle           string                                      `json:"handle,omitempty"`
	AvatarURL        string                                      `json:"avatar_url,omitempty"`
	Status           AccountStatus                               `json:"status"`
	SessionTier      SessionTier                                 `json:"session_tier,omitempty"`
	StatusMessage    string                                      `json:"status_message,omitempty"`
	WriteEnabled     bool                                        `json:"write_enabled"`
	Cooldown         time.Duration                               `json:"cooldown,omitempty"`
	BucketCooldowns  map[capability.CooldownBucket]time.Duration `json:"bucket_cooldowns,omitempty"`
	CoolingDownUntil map[capability.CooldownBucket]time.Time     `json:"cooling_down_until,omitempty"`
	Labels           map[string]string                           `json:"labels,omitempty"`
	Config           map[string]any                              `json:"config,omitempty"`
	Capabilities     *capability.Report                          `json:"capabilities,omitempty"`
	CreatedAt        time.Time                                   `json:"created_at,omitempty"`
	UpdatedAt        time.Time                                   `json:"updated_at,omitempty"`
	LastSeenAt       time.Time                                   `json:"last_seen_at,omitempty"`
	Extras           Extras                                      `json:"extras,omitempty"`
}

// EffectiveCooldown resolves the configured inter-write cooldown for bucket,
// falling back to Account.Cooldown when no bucket override is configured.
func (a Account) EffectiveCooldown(bucket capability.CooldownBucket) time.Duration {
	if bucket == capability.CooldownBucketNone {
		return 0
	}
	if d, ok := a.BucketCooldowns[bucket]; ok && d >= 0 {
		return d
	}
	return a.Cooldown
}

// QRCode holds an invite or profile QR code image and/or URL for any Entity.
type QRCode struct {
	Subject   SubjectRef `json:"subject"`
	URL       string     `json:"url,omitempty"`
	PNG       []byte     `json:"png,omitempty"`
	ExpiresAt time.Time  `json:"expires_at,omitempty"`
	Extras    Extras     `json:"extras,omitempty"`
}

// ProfileFacet holds personal profile attributes on an Entity.
type ProfileFacet struct {
	Gender    string `json:"gender,omitempty"`
	Country   string `json:"country,omitempty"`
	Province  string `json:"province,omitempty"`
	City      string `json:"city,omitempty"`
	PatSuffix string `json:"pat_suffix,omitempty"`
}

// ConversationFacet holds chat thread state on an Entity.
type ConversationFacet struct {
	Muted          bool      `json:"muted,omitempty"`
	Pinned         bool      `json:"pinned,omitempty"`
	UnreadCount    int32     `json:"unread_count,omitempty"`
	LastActivityAt time.Time `json:"last_activity_at,omitempty"`
}

// RelationFacet holds pairwise relationship flags on an Entity.
type RelationFacet struct {
	IsFriend    bool `json:"is_friend,omitempty"`
	IsFollowing bool `json:"is_following,omitempty"`
	IsFollower  bool `json:"is_follower,omitempty"`
	IsBlocked   bool `json:"is_blocked,omitempty"`
	IsStarred   bool `json:"is_starred,omitempty"`
}

// RoomFacet holds multi-participant group metadata on an Entity.
type RoomFacet struct {
	Topic        string `json:"topic,omitempty"`
	Announcement string `json:"announcement,omitempty"`
	OwnerID      string `json:"owner_id,omitempty"`
	MemberCount  int32  `json:"member_count,omitempty"`
	Muted        bool   `json:"muted,omitempty"`
}

// OfficialFacet holds official/subscription account metadata on an Entity.
type OfficialFacet struct {
	MenuJSON string `json:"menu_json,omitempty"`
	Kind     string `json:"kind,omitempty"`
}

// ShopFacet holds merchant / POI metadata on a SubjectShop Entity (e.g. Dianping).
type ShopFacet struct {
	City        string  `json:"city,omitempty"`
	Address     string  `json:"address,omitempty"`
	Category    string  `json:"category,omitempty"`
	Rating      float64 `json:"rating,omitempty"`
	ReviewCount int64   `json:"review_count,omitempty"`
	PriceText   string  `json:"price_text,omitempty"`
	Obfuscated  bool    `json:"obfuscated,omitempty"`
}

// SymbolFacet holds financial ticker metadata on a SubjectSymbol Entity (e.g. Xueqiu).
type SymbolFacet struct {
	Market   string  `json:"market,omitempty"`
	Exchange string  `json:"exchange,omitempty"`
	Price    float64 `json:"price,omitempty"`
	Currency string  `json:"currency,omitempty"`
	Change   float64 `json:"change,omitempty"`
	Pct      float64 `json:"pct,omitempty"`
}

// WorkFacet holds cultural or media work metadata on a SubjectWork Entity
// (for example movies, books, music albums, or games on Douban).
type WorkFacet struct {
	Category      string   `json:"category,omitempty"` // e.g. "movie", "tv", "book", "music", "game"
	Subtitle      string   `json:"subtitle,omitempty"`
	Creators      []string `json:"creators,omitempty"`  // directors, authors, artists, developers
	Publisher     string   `json:"publisher,omitempty"` // press, studio, label
	ReleaseDate   string   `json:"release_date,omitempty"`
	ExternalID    string   `json:"external_id,omitempty"` // e.g. ISBN or IMDb ID
	Rating        float64  `json:"rating,omitempty"`
	RatingCount   int64    `json:"rating_count,omitempty"`
	UserMarkState string   `json:"user_mark_state,omitempty"` // "wish" | "do" | "collect"
	UserRating    int      `json:"user_rating,omitempty"`     // 1..5 stars
}

// Entity unifies OwnProfile, Contact, Target, Room, Subscription, Shop, Symbol, and Work
// into a single SubjectRef-addressed model with typed optional facets.
type Entity struct {
	Subject      SubjectRef         `json:"subject"`
	AccountID    string             `json:"account_id"`
	Platform     string             `json:"platform,omitempty"`
	Handle       string             `json:"handle,omitempty"`
	Name         string             `json:"name,omitempty"`
	Alias        string             `json:"alias,omitempty"`
	AvatarURL    string             `json:"avatar_url,omitempty"`
	CoverURL     string             `json:"cover_url,omitempty"`
	Bio          string             `json:"bio,omitempty"`
	Verified     bool               `json:"verified,omitempty"`
	Tags         []string           `json:"tags,omitempty"`
	QRCode       *QRCode            `json:"qr_code,omitempty"`
	Profile      *ProfileFacet      `json:"profile,omitempty"`
	Conversation *ConversationFacet `json:"conversation,omitempty"`
	Relation     *RelationFacet     `json:"relation,omitempty"`
	Room         *RoomFacet         `json:"room,omitempty"`
	Official     *OfficialFacet     `json:"official,omitempty"`
	Shop         *ShopFacet         `json:"shop,omitempty"`
	Symbol       *SymbolFacet       `json:"symbol,omitempty"`
	Work         *WorkFacet         `json:"work,omitempty"`
	CreatedAt    time.Time          `json:"created_at,omitempty"`
	UpdatedAt    time.Time          `json:"updated_at,omitempty"`
	Extras       Extras             `json:"extras,omitempty"`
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

// RelationEdge represents a typed social graph edge or incoming/outgoing request.
type RelationEdge struct {
	EdgeID    string       `json:"edge_id,omitempty"`
	AccountID string       `json:"account_id"`
	Platform  string       `json:"platform,omitempty"`
	Target    SubjectRef   `json:"target"`
	Kind      RelationKind `json:"kind"`
	Direction string       `json:"direction,omitempty"` // "incoming"|"outgoing"
	State     string       `json:"state,omitempty"`
	Greeting  string       `json:"greeting,omitempty"`
	MenuJSON  string       `json:"menu_json,omitempty"`
	Version   string       `json:"version,omitempty"`
	Entity    *Entity      `json:"entity,omitempty"`
	UpdatedAt time.Time    `json:"updated_at,omitempty"`
	Extras    Extras       `json:"extras,omitempty"`
}

// Message represents a normalized chat message sent or received on a platform.
type Message struct {
	Subject          SubjectRef  `json:"subject"`
	MessageID        string      `json:"message_id"`
	AccountID        string      `json:"account_id"`
	Platform         string      `json:"platform,omitempty"`
	Target           SubjectRef  `json:"target"`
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
	Pinned           bool        `json:"pinned,omitempty"`
	ScheduledAt      time.Time   `json:"scheduled_at,omitempty"`
	Timestamp        time.Time   `json:"timestamp,omitempty"`
	EditedAt         time.Time   `json:"edited_at,omitempty"`
	Extras           Extras      `json:"extras,omitempty"`
}

// ContentDraft represents an unpublished or scheduled social content draft.
type ContentDraft struct {
	Subject       SubjectRef  `json:"subject"`
	DraftID       string      `json:"draft_id"`
	AccountID     string      `json:"account_id"`
	Platform      string      `json:"platform,omitempty"`
	Mode          DraftMode   `json:"mode,omitempty"`
	State         DraftState  `json:"state,omitempty"`
	Destination   SubjectRef  `json:"destination,omitempty"`
	ReplyTo       *SubjectRef `json:"reply_to,omitempty"`
	Kind          ContentKind `json:"kind"`
	Title         string      `json:"title,omitempty"`
	Body          string      `json:"body,omitempty"`
	Media         []MediaRef  `json:"media,omitempty"`
	Cover         *MediaRef   `json:"cover,omitempty"`
	Tags          []string    `json:"tags,omitempty"`
	Visibility    string      `json:"visibility,omitempty"`
	Location      string      `json:"location,omitempty"`
	RemoteDraftID string      `json:"remote_draft_id,omitempty"`
	PublicationID string      `json:"publication_id,omitempty"`
	ScheduledAt   time.Time   `json:"scheduled_at,omitempty"`
	AttemptCount  int         `json:"attempt_count,omitempty"`
	MaxAttempts   int         `json:"max_attempts,omitempty"`
	NextAttemptAt time.Time   `json:"next_attempt_at,omitempty"`
	LeaseUntil    time.Time   `json:"lease_until,omitempty"`
	LastError     string      `json:"last_error,omitempty"`
	CreatedAt     time.Time   `json:"created_at,omitempty"`
	UpdatedAt     time.Time   `json:"updated_at,omitempty"`
	Extras        Extras      `json:"extras,omitempty"`
}

// Publication represents a scheduled, in-flight, or published social content item.
type Publication struct {
	Subject         SubjectRef    `json:"subject"`
	PublicationID   string        `json:"publication_id"`
	DraftID         string        `json:"draft_id,omitempty"`
	AccountID       string        `json:"account_id"`
	Platform        string        `json:"platform,omitempty"`
	Container       *SubjectRef   `json:"container,omitempty"`
	ReplyTo         *SubjectRef   `json:"reply_to,omitempty"`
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
	Visibility      string        `json:"visibility,omitempty"`
	Location        string        `json:"location,omitempty"`
	Pinned          bool          `json:"pinned,omitempty"`
	ErrorMessage    string        `json:"error_message,omitempty"`
	ScheduledAt     time.Time     `json:"scheduled_at,omitempty"`
	PublishedAt     time.Time     `json:"published_at,omitempty"`
	CreatedAt       time.Time     `json:"created_at,omitempty"`
	UpdatedAt       time.Time     `json:"updated_at,omitempty"`
	Extras          Extras        `json:"extras,omitempty"`
}

// Comment represents a comment or reply targeting a publication, shop, or moment.
type Comment struct {
	Subject         SubjectRef `json:"subject"`
	CommentID       string     `json:"comment_id"`
	AccountID       string     `json:"account_id"`
	Platform        string     `json:"platform,omitempty"`
	Target          SubjectRef `json:"target"`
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

// CollectionItem represents a saved bookmark, favorite, or rich note.
type CollectionItem struct {
	Subject   SubjectRef  `json:"subject"`
	ItemID    string      `json:"item_id"`
	AccountID string      `json:"account_id"`
	Platform  string      `json:"platform,omitempty"`
	Kind      string      `json:"kind,omitempty"`
	Title     string      `json:"title,omitempty"`
	Text      string      `json:"text,omitempty"`
	Source    *SubjectRef `json:"source,omitempty"`
	URL       string      `json:"url,omitempty"`
	Media     []MediaRef  `json:"media,omitempty"`
	Tags      []string    `json:"tags,omitempty"`
	Starred   bool        `json:"starred,omitempty"`
	CreatedAt time.Time   `json:"created_at,omitempty"`
	UpdatedAt time.Time   `json:"updated_at,omitempty"`
	Extras    Extras      `json:"extras,omitempty"`
}

// Tag unifies contact labels, collection tags/folders, and subscriber tags.
type Tag struct {
	Scope     TagScope `json:"scope"`
	TagID     string   `json:"tag_id"`
	Name      string   `json:"name"`
	Count     int64    `json:"count,omitempty"`
	SortOrder int64    `json:"sort_order,omitempty"`
	Extras    Extras   `json:"extras,omitempty"`
}

// ArticleContent represents a fetched article rendered as Markdown.
type ArticleContent struct {
	Subject     SubjectRef `json:"subject,omitempty"`
	Title       string     `json:"title,omitempty"`
	Author      string     `json:"author,omitempty"`
	SourceName  string     `json:"source_name,omitempty"`
	URL         string     `json:"url,omitempty"`
	Markdown    string     `json:"markdown,omitempty"`
	PublishedAt time.Time  `json:"published_at,omitempty"`
	Media       []MediaRef `json:"media,omitempty"`
	Extras      Extras     `json:"extras,omitempty"`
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

// MetricSnapshot aggregates point-in-time counters and optional time series for any SubjectRef.
type MetricSnapshot struct {
	Subject    SubjectRef         `json:"subject"`
	AccountID  string             `json:"account_id"`
	Platform   string             `json:"platform,omitempty"`
	CapturedAt time.Time          `json:"captured_at,omitempty"`
	Counters   map[string]float64 `json:"counters,omitempty"`
	Series     []MetricSeries     `json:"series,omitempty"`
	Extras     Extras             `json:"extras,omitempty"`
}

// WatchRule represents a persisted engine-managed monitoring subscription.
type WatchRule struct {
	RuleID         string        `json:"rule_id"`
	AccountID      string        `json:"account_id"`
	Target         SubjectRef    `json:"target"`
	FeedKind       string        `json:"feed_kind,omitempty"`
	Interval       time.Duration `json:"interval,omitempty"`
	BaselineSeeded bool          `json:"baseline_seeded,omitempty"`
	MaxNumericID   uint64        `json:"max_numeric_id,omitempty"`
	HighWaterTime  time.Time     `json:"high_water_time,omitempty"`
	RecentIDs      []string      `json:"recent_ids,omitempty"`
	NextPollAt     time.Time     `json:"next_poll_at,omitempty"`
	BackoffUntil   time.Time     `json:"backoff_until,omitempty"`
	FailureCount   int           `json:"failure_count,omitempty"`
	LastError      string        `json:"last_error,omitempty"`
	CreatedAt      time.Time     `json:"created_at,omitempty"`
	UpdatedAt      time.Time     `json:"updated_at,omitempty"`
	Extras         Extras        `json:"extras,omitempty"`
}

// InteractionEvent captures reaction or pin state transitions on any SubjectRef.
type InteractionEvent struct {
	Subject  SubjectRef `json:"subject"`
	ActorID  string     `json:"actor_id,omitempty"`
	Kind     string     `json:"kind"` // "reaction"|"pin"
	Reaction string     `json:"reaction,omitempty"`
	Active   bool       `json:"active"`
	Extras   Extras     `json:"extras,omitempty"`
}

// RelationEvent captures social graph edge updates.
type RelationEvent struct {
	Target SubjectRef     `json:"target"`
	Action RelationAction `json:"action"`
	Edge   *RelationEdge  `json:"edge,omitempty"`
	Extras Extras         `json:"extras,omitempty"`
}

// MutationEvent captures delete/recall/draft-schedule lifecycle mutations.
type MutationEvent struct {
	Subject SubjectRef `json:"subject"`
	Kind    string     `json:"kind"` // "deleted"|"recalled"|"schedule_failed"|"draft_published"
	Error   string     `json:"error,omitempty"`
	Extras  Extras     `json:"extras,omitempty"`
}

// EventEnvelope wraps a durable, cursor-ordered domain event emitted by Society.
type EventEnvelope struct {
	Cursor      int64             `json:"cursor"`
	EventID     string            `json:"event_id"`
	Topic       string            `json:"topic"`
	AccountID   string            `json:"account_id,omitempty"`
	Platform    string            `json:"platform,omitempty"`
	Subject     *SubjectRef       `json:"subject,omitempty"`
	Timestamp   time.Time         `json:"timestamp,omitempty"`
	PayloadJSON string            `json:"payload_json,omitempty"`
	Message     *Message          `json:"message,omitempty"`
	Comment     *Comment          `json:"comment,omitempty"`
	Publication *Publication      `json:"publication,omitempty"`
	Interaction *InteractionEvent `json:"interaction,omitempty"`
	Relation    *RelationEvent    `json:"relation,omitempty"`
	Mutation    *MutationEvent    `json:"mutation,omitempty"`
	Account     *Account          `json:"account,omitempty"`
	Extras      Extras            `json:"extras,omitempty"`
}

// ControlFrame carries stream lifecycle signals such as heartbeats or cursor
// expiration notices on event streams.
type ControlFrame struct {
	DeliveredCursor int64            `json:"delivered_cursor,omitempty"`
	Kind            EventControlKind `json:"kind"`
	EarliestCursor  int64            `json:"earliest_cursor,omitempty"`
	LatestCursor    int64            `json:"latest_cursor,omitempty"`
	Message         string           `json:"message,omitempty"`
	Timestamp       time.Time        `json:"timestamp,omitempty"`
}

// AuthChallenge describes one interactive step or challenge in an account
// authentication session.
type AuthChallenge struct {
	SessionID       string        `json:"session_id"`
	AccountID       string        `json:"account_id"`
	Method          AuthMethod    `json:"method,omitempty"`
	Kind            AuthStepKind  `json:"kind"`
	Prompt          string        `json:"prompt,omitempty"`
	QRCodeURL       string        `json:"qr_code_url,omitempty"`
	QRCodePNG       []byte        `json:"qr_code_png,omitempty"`
	OAuthURL        string        `json:"oauth_url,omitempty"`
	ChallengeID     string        `json:"challenge_id,omitempty"`
	RefreshCount    int           `json:"refresh_count,omitempty"`
	PollInterval    time.Duration `json:"poll_interval,omitempty"`
	ExpiresAt       time.Time     `json:"expires_at,omitempty"`
	ErrorMessage    string        `json:"error_message,omitempty"`
	FallbackMethods []AuthMethod  `json:"fallback_methods,omitempty"`
	Account         *Account      `json:"account,omitempty"`
	Extras          Extras        `json:"extras,omitempty"`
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
