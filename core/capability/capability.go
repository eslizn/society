// Package capability defines canonical target-dimensional flat platform capability
// keys, cooldown buckets, dual-layer static/runtime Capability Reports, and
// engine guardrail overlays (read-only and bucketed cooldown enforcement).
package capability

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/eslizn/society/core/i18n"
)

// Cap is a canonical dot-namespaced capability identifier.
type Cap string

// CapKey is an alias for Cap for ergonomic alignment with architecture docs.
type CapKey = Cap

// CooldownBucket groups write operations into independent anti-risk-control
// locking and cooldown windows.
type CooldownBucket string

const (
	CooldownBucketNone        CooldownBucket = "none"
	CooldownBucketInteractive CooldownBucket = "interactive"
	CooldownBucketPublic      CooldownBucket = "public"
)

// Valid reports whether b is a canonical CooldownBucket value.
func (b CooldownBucket) Valid() bool {
	switch b {
	case CooldownBucketNone, CooldownBucketInteractive, CooldownBucketPublic:
		return true
	default:
		return false
	}
}

// String returns the string form of b.
func (b CooldownBucket) String() string { return string(b) }

// Canonical target-dimensional flat capability constants covering runtime tiers,
// auth methods, all 13 real-protocol-backed domain ports, and engine-derived local features.
const (
	// Runtime tier capabilities (5).
	RuntimeOfficialAPI    Cap = "runtime.official_api"
	RuntimeBotAPI         Cap = "runtime.bot_api"
	RuntimeMTProto        Cap = "runtime.mtproto"
	RuntimeNativeProtocol Cap = "runtime.native_protocol"
	RuntimePrivateWeb     Cap = "runtime.private_web"

	// AuthPort capabilities (4).
	AuthQR     Cap = "auth.qr"
	AuthCode   Cap = "auth.code"
	AuthOAuth  Cap = "auth.oauth"
	AuthTicket Cap = "auth.ticket"

	// EntityPort read capabilities (11).
	EntityReadSelf            Cap = "entity.read.self"
	EntityReadUser            Cap = "entity.read.user"
	EntityReadConversation    Cap = "entity.read.conversation"
	EntityReadRoom            Cap = "entity.read.room"
	EntityReadOfficialAccount Cap = "entity.read.official_account"
	EntityReadShop            Cap = "entity.read.shop"
	EntityReadSymbol          Cap = "entity.read.symbol"
	EntityReadWork            Cap = "entity.read.work"
	EntityQRSelf              Cap = "entity.qr.self"
	EntityQRRoom              Cap = "entity.qr.room"
	EntitySync                Cap = "entity.sync"

	// EntityPort write capabilities (4).
	EntityWriteSelf         Cap = "entity.write.self"
	EntityWriteUser         Cap = "entity.write.user"
	EntityWriteConversation Cap = "entity.write.conversation"
	EntityWriteRoom         Cap = "entity.write.room"

	// RelationPort capabilities (8).
	RelationReadFollow         Cap = "relation.read.follow"
	RelationReadFriend         Cap = "relation.read.friend"
	RelationReadBlock          Cap = "relation.read.block"
	RelationActUser            Cap = "relation.act.user"
	RelationActOfficialAccount Cap = "relation.act.official_account"
	RelationActShop            Cap = "relation.act.shop"
	RelationActSymbol          Cap = "relation.act.symbol"
	RelationActFriend          Cap = "relation.act.friend"

	// RoomPort capabilities (6).
	RoomMembersRead   Cap = "room.members_read"
	RoomCreate        Cap = "room.create"
	RoomLeave         Cap = "room.leave"
	RoomMembersAdd    Cap = "room.members_add"
	RoomMembersRemove Cap = "room.members_remove"
	RoomModerate      Cap = "room.moderate"

	// MessagingPort capabilities (7).
	MessagingHistory  Cap = "messaging.history"
	MessagingSearch   Cap = "messaging.search"
	MessagingMarkRead Cap = "messaging.mark_read"
	MessagingTyping   Cap = "messaging.typing"
	MessagingSend     Cap = "messaging.send"
	MessagingEdit     Cap = "messaging.edit"
	MessagingForward  Cap = "messaging.forward"

	// ContentPort & RemoteDraftPort capabilities (12) + Engine-derived local caps (3).
	ContentRead           Cap = "content.read"
	ContentSearch         Cap = "content.search"
	CommentRead           Cap = "comment.read"
	PublishRemoteDraft    Cap = "publish.remote_draft"
	PublishText           Cap = "publish.text"
	PublishImage          Cap = "publish.image"
	PublishGallery        Cap = "publish.gallery"
	PublishVideo          Cap = "publish.video"
	PublishArticleHTML    Cap = "publish.article_html"
	PublishReviewShop     Cap = "publish.review_shop"
	PublishRemoteSchedule Cap = "publish.remote_schedule"
	CommentWrite          Cap = "comment.write"
	DraftLocal            Cap = "draft.local"
	ScheduleLocal         Cap = "schedule.local"
	WatchLocal            Cap = "watch.local"

	// InteractionPort capabilities (11).
	ReactMessage      Cap = "react.message"
	ReactPublication  Cap = "react.publication"
	ReactComment      Cap = "react.comment"
	PinConversation   Cap = "pin.conversation"
	PinMessage        Cap = "pin.message"
	PinPublication    Cap = "pin.publication"
	PinComment        Cap = "pin.comment"
	DeleteMessage     Cap = "delete.message"
	DeletePublication Cap = "delete.publication"
	DeleteComment     Cap = "delete.comment"
	DeleteCollection  Cap = "delete.collection"

	// CollectionPort & TaxonomyPort capabilities (6).
	CollectionRead     Cap = "collection.read"
	CollectionBookmark Cap = "collection.bookmark"
	CollectionNote     Cap = "collection.note"
	TagRead            Cap = "tag.read"
	TagManage          Cap = "tag.manage"
	TagAssign          Cap = "tag.assign"

	// MediaPort, InsightPort & WebhookInboundPort capabilities (7).
	MediaUpload           Cap = "media.upload"
	MediaDownload         Cap = "media.download"
	InsightMetricsAccount Cap = "insight.metrics.account"
	InsightMetricsContent Cap = "insight.metrics.content"
	InsightMetricsEntity  Cap = "insight.metrics.entity"
	InsightArticleExtract Cap = "insight.article_extract"
	WebhookInbound        Cap = "webhook.inbound"
)

var allCaps = []Cap{
	RuntimeOfficialAPI, RuntimeBotAPI, RuntimeMTProto, RuntimeNativeProtocol, RuntimePrivateWeb,
	AuthQR, AuthCode, AuthOAuth, AuthTicket,
	EntityReadSelf, EntityReadUser, EntityReadConversation, EntityReadRoom, EntityReadOfficialAccount,
	EntityReadShop, EntityReadSymbol, EntityReadWork, EntityQRSelf, EntityQRRoom, EntitySync,
	EntityWriteSelf, EntityWriteUser, EntityWriteConversation, EntityWriteRoom,
	RelationReadFollow, RelationReadFriend, RelationReadBlock,
	RelationActUser, RelationActOfficialAccount, RelationActShop, RelationActSymbol, RelationActFriend,
	RoomMembersRead, RoomCreate, RoomLeave, RoomMembersAdd, RoomMembersRemove, RoomModerate,
	MessagingHistory, MessagingSearch, MessagingMarkRead, MessagingTyping, MessagingSend, MessagingEdit, MessagingForward,
	ContentRead, ContentSearch, CommentRead, PublishRemoteDraft,
	PublishText, PublishImage, PublishGallery, PublishVideo, PublishArticleHTML, PublishReviewShop, PublishRemoteSchedule, CommentWrite,
	DraftLocal, ScheduleLocal, WatchLocal,
	ReactMessage, ReactPublication, ReactComment,
	PinConversation, PinMessage, PinPublication, PinComment,
	DeleteMessage, DeletePublication, DeleteComment, DeleteCollection,
	CollectionRead, CollectionBookmark, CollectionNote,
	TagRead, TagManage, TagAssign,
	MediaUpload, MediaDownload,
	InsightMetricsAccount, InsightMetricsContent, InsightMetricsEntity, InsightArticleExtract,
	WebhookInbound,
}

// AllCaps returns a defensive copy of all built-in canonical capabilities.
func AllCaps() []Cap {
	return slices.Clone(allCaps)
}

// Category returns the namespace prefix before the first '.' (e.g. "messaging").
func Category(c Cap) string {
	s := string(c)
	if idx := strings.IndexByte(s, '.'); idx >= 0 {
		return s[:idx]
	}
	return s
}

// IsWriteCap reports whether c represents an outbound mutation subject to the
// account-level WriteEnabled guardrail. Engine-local monitoring (WatchLocal)
// is intentionally read-only and never blocked when WriteEnabled is false.
func IsWriteCap(c Cap) bool {
	switch c {
	case EntityWriteSelf, EntityWriteUser, EntityWriteConversation, EntityWriteRoom,
		RelationActUser, RelationActOfficialAccount, RelationActShop, RelationActSymbol, RelationActFriend,
		RoomCreate, RoomLeave, RoomMembersAdd, RoomMembersRemove, RoomModerate,
		MessagingMarkRead, MessagingTyping, MessagingSend, MessagingEdit, MessagingForward,
		PublishRemoteDraft, PublishText, PublishImage, PublishGallery, PublishVideo,
		PublishArticleHTML, PublishReviewShop, PublishRemoteSchedule, CommentWrite,
		DraftLocal, ScheduleLocal,
		ReactMessage, ReactPublication, ReactComment,
		PinConversation, PinMessage, PinPublication, PinComment,
		DeleteMessage, DeletePublication, DeleteComment, DeleteCollection,
		CollectionBookmark, CollectionNote,
		TagManage, TagAssign,
		MediaUpload:
		return true
	default:
		return false
	}
}

// BucketOf returns the CooldownBucket governing c. Non-write capabilities and
// staging/ephemeral writes return CooldownBucketNone.
func BucketOf(c Cap) CooldownBucket {
	switch c {
	case MessagingSend, MessagingEdit, MessagingForward,
		ReactMessage, ReactPublication, ReactComment:
		return CooldownBucketInteractive
	case EntityWriteSelf, EntityWriteUser, EntityWriteConversation, EntityWriteRoom,
		RelationActUser, RelationActOfficialAccount, RelationActShop, RelationActSymbol, RelationActFriend,
		RoomCreate, RoomLeave, RoomMembersAdd, RoomMembersRemove, RoomModerate,
		PublishText, PublishImage, PublishGallery, PublishVideo,
		PublishArticleHTML, PublishReviewShop, PublishRemoteSchedule, CommentWrite,
		PinConversation, PinMessage, PinPublication, PinComment,
		DeleteMessage, DeletePublication, DeleteComment, DeleteCollection,
		CollectionBookmark, CollectionNote,
		TagManage, TagAssign:
		return CooldownBucketPublic
	default:
		return CooldownBucketNone
	}
}

// IsCooldownWriteCap reports whether c participates in a non-none cooldown bucket.
func IsCooldownWriteCap(c Cap) bool {
	return BucketOf(c) != CooldownBucketNone
}

// Set is a deduplicated collection of canonical capabilities with deterministic
// sorted serialization.
type Set map[Cap]struct{}

// NewSet builds a Set containing caps (ignoring empty entries).
func NewSet(caps ...Cap) Set {
	s := make(Set, len(caps))
	for _, c := range caps {
		if c != "" {
			s[c] = struct{}{}
		}
	}
	return s
}

// Has reports whether c is present in s.
func (s Set) Has(c Cap) bool {
	if len(s) == 0 {
		return false
	}
	_, ok := s[c]
	return ok
}

// HasAny reports whether at least one of caps is present in s.
func (s Set) HasAny(caps ...Cap) bool {
	for _, c := range caps {
		if s.Has(c) {
			return true
		}
	}
	return false
}

// HasAll reports whether every cap in caps is present in s.
func (s Set) HasAll(caps ...Cap) bool {
	for _, c := range caps {
		if !s.Has(c) {
			return false
		}
	}
	return true
}

// Add inserts caps into s.
func (s Set) Add(caps ...Cap) {
	for _, c := range caps {
		if c != "" {
			s[c] = struct{}{}
		}
	}
}

// Remove deletes caps from s.
func (s Set) Remove(caps ...Cap) {
	for _, c := range caps {
		delete(s, c)
	}
}

// Len returns the number of capabilities in s.
func (s Set) Len() int {
	return len(s)
}

// Clone returns a shallow copy of s.
func (s Set) Clone() Set {
	out := make(Set, len(s))
	maps.Copy(out, s)
	return out
}

// Slice returns the capabilities in s sorted lexicographically.
func (s Set) Slice() []Cap {
	if len(s) == 0 {
		return nil
	}
	out := make([]Cap, 0, len(s))
	for c := range s {
		out = append(out, c)
	}
	slices.Sort(out)
	return out
}

// Strings returns the capabilities in s as sorted strings.
func (s Set) Strings() []string {
	caps := s.Slice()
	if len(caps) == 0 {
		return nil
	}
	out := make([]string, len(caps))
	for i, c := range caps {
		out[i] = string(c)
	}
	return out
}

// MarshalJSON encodes Set as a deterministically sorted JSON array of strings.
func (s Set) MarshalJSON() ([]byte, error) {
	list := s.Slice()
	if list == nil {
		list = []Cap{}
	}
	return json.Marshal(list)
}

// UnmarshalJSON decodes a JSON array of capability strings into Set.
func (s *Set) UnmarshalJSON(data []byte) error {
	var list []Cap
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	*s = NewSet(list...)
	return nil
}

// SummaryChip summarizes one capability or guardrail badge for introspection.
type SummaryChip struct {
	Key      string    `json:"key"`
	Label    i18n.Text `json:"label"`
	Enabled  bool      `json:"enabled"`
	Tone     string    `json:"tone,omitempty"`
	Reason   i18n.Text `json:"reason,omitempty"`
	Category string    `json:"category,omitempty"`
}

// Report captures the dual-layer static vs. runtime-active capabilities for an account.
type Report struct {
	StaticCaps      Set               `json:"static_caps"`
	ActiveCaps      Set               `json:"active_caps"`
	DisabledReasons map[Cap]i18n.Text `json:"disabled_reasons,omitempty"`
	Notes           []i18n.Text       `json:"notes,omitempty"`
	SummaryChips    []SummaryChip     `json:"summary_chips,omitempty"`
}

// NewReport creates a Report where ActiveCaps starts equal to StaticCaps.
func NewReport(staticCaps ...Cap) Report {
	st := NewSet(staticCaps...)
	return Report{
		StaticCaps:      st,
		ActiveCaps:      st.Clone(),
		DisabledReasons: make(map[Cap]i18n.Text),
	}
}

// Clone returns a deep copy of r safe for independent mutation.
func (r Report) Clone() Report {
	out := Report{
		StaticCaps:      r.StaticCaps.Clone(),
		ActiveCaps:      r.ActiveCaps.Clone(),
		DisabledReasons: make(map[Cap]i18n.Text, len(r.DisabledReasons)),
	}
	maps.Copy(out.DisabledReasons, r.DisabledReasons)
	if len(r.Notes) > 0 {
		out.Notes = slices.Clone(r.Notes)
	}
	if len(r.SummaryChips) > 0 {
		out.SummaryChips = slices.Clone(r.SummaryChips)
	}
	return out
}

// Has reports whether cap is currently active in r.
func (r Report) Has(cap Cap) bool {
	return r.ActiveCaps.Has(cap)
}

// HasStatic reports whether cap is statically declared by the provider.
func (r Report) HasStatic(cap Cap) bool {
	return r.StaticCaps.Has(cap)
}

// HasAny reports whether at least one of caps is currently active in r.
func (r Report) HasAny(caps ...Cap) bool {
	return r.ActiveCaps.HasAny(caps...)
}

// Reason returns the localized disabled reason for cap, if present.
func (r Report) Reason(cap Cap) (i18n.Text, bool) {
	if len(r.DisabledReasons) == 0 {
		return i18n.Text{}, false
	}
	reason, ok := r.DisabledReasons[cap]
	return reason, ok
}

// Disable removes cap from ActiveCaps and records its disabled reason.
func (r *Report) Disable(cap Cap, reason i18n.Text) {
	if r == nil || cap == "" {
		return
	}
	if r.ActiveCaps != nil {
		r.ActiveCaps.Remove(cap)
	}
	if r.DisabledReasons == nil {
		r.DisabledReasons = make(map[Cap]i18n.Text)
	}
	r.DisabledReasons[cap] = reason
}

// ApplyGuardrails overlays engine safety policies onto report without mutating
// the input Report:
//   - When writeEnabled is false, every active write capability (IsWriteCap) is
//     removed from ActiveCaps (WatchLocal remains active).
//   - For each CooldownBucket with an expiry strictly after now, only capabilities
//     assigned to that bucket are disabled; CooldownBucketNone and other buckets
//     remain active.
func ApplyGuardrails(report Report, writeEnabled bool, coolingUntil map[CooldownBucket]time.Time, now time.Time) Report {
	out := report.Clone()
	if out.DisabledReasons == nil {
		out.DisabledReasons = make(map[Cap]i18n.Text)
	}

	if !writeEnabled {
		reason := i18n.Text{
			Key:     "capability.disabled.write_disabled",
			Literal: "Write operations are disabled for this account",
		}
		for _, c := range out.ActiveCaps.Slice() {
			if IsWriteCap(c) {
				out.ActiveCaps.Remove(c)
				if _, exists := out.DisabledReasons[c]; !exists {
					out.DisabledReasons[c] = reason
				}
			}
		}
		out.Notes = append(out.Notes, reason)
		out.SummaryChips = append(out.SummaryChips, SummaryChip{
			Key:      "guardrail.write_disabled",
			Label:    i18n.Text{Key: "capability.chip.read_only", Literal: "Read-Only"},
			Enabled:  false,
			Tone:     "warning",
			Reason:   reason,
			Category: "guardrail",
		})
	}

	for _, bucket := range []CooldownBucket{CooldownBucketInteractive, CooldownBucketPublic} {
		until, ok := coolingUntil[bucket]
		if !ok || until.IsZero() || !until.After(now) {
			continue
		}
		remaining := until.Sub(now).Round(time.Millisecond)
		reason := i18n.Text{
			Key:     "capability.disabled.cooldown_active",
			Literal: "Account {{bucket}} cooldown active ({{remaining}} remaining)",
			Args: map[string]any{
				"bucket":    string(bucket),
				"remaining": remaining.String(),
				"until":     until.UTC().Format(time.RFC3339),
			},
		}
		for _, c := range out.ActiveCaps.Slice() {
			if BucketOf(c) == bucket {
				out.ActiveCaps.Remove(c)
				if _, exists := out.DisabledReasons[c]; !exists {
					out.DisabledReasons[c] = reason
				}
			}
		}
		out.Notes = append(out.Notes, reason)
		out.SummaryChips = append(out.SummaryChips, SummaryChip{
			Key:      "guardrail.cooldown." + string(bucket),
			Label:    i18n.Text{Key: "capability.chip.cooldown", Literal: "Cooldown Active"},
			Enabled:  false,
			Tone:     "warning",
			Reason:   reason,
			Category: "guardrail",
		})
	}

	return out
}
