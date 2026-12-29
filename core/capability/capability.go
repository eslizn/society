// Package capability defines canonical platform capability keys, dual-layer
// static/runtime Capability Reports, and engine guardrail overlays (read-only
// and cooldown enforcement).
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

// Canonical capability constants covering runtime tiers and all 14 optional ports.
const (
	// Runtime tier capabilities.
	RuntimeOfficialAPI    Cap = "runtime.official_api"
	RuntimeBotAPI         Cap = "runtime.bot_api"
	RuntimeMTProto        Cap = "runtime.mtproto"
	RuntimeNativeProtocol Cap = "runtime.native_protocol"
	// RuntimePrivateWeb marks unofficial/private web and creator-center signing protocol adapters.
	RuntimePrivateWeb Cap = "runtime.private_web"

	// AuthPort capabilities.
	AuthQR    Cap = "auth.qr"
	AuthCode  Cap = "auth.code"
	AuthOAuth Cap = "auth.oauth"

	// MessagingPort capabilities.
	MessagingSend     Cap = "messaging.send"
	MessagingReply    Cap = "messaging.reply"
	MessagingRecall   Cap = "messaging.recall"
	MessagingEdit     Cap = "messaging.edit"
	MessagingForward  Cap = "messaging.forward"
	MessagingHistory  Cap = "messaging.history"
	MessagingMarkRead Cap = "messaging.mark_read"

	// DirectoryPort capabilities.
	DirectoryTargets  Cap = "directory.targets"
	DirectoryContacts Cap = "directory.contacts"
	DirectoryAlias    Cap = "directory.alias"
	DirectorySync     Cap = "directory.sync"

	// RoomModerationPort capabilities.
	RoomRead       Cap = "room.read"
	RoomMembers    Cap = "room.members"
	RoomTopic      Cap = "room.topic"
	RoomAnnounce   Cap = "room.announce"
	RoomModerate   Cap = "room.moderate"
	RoomPin        Cap = "room.pin"
	RoomFriendship Cap = "room.friendship"

	// PublishingPort capabilities.
	PublishText        Cap = "publish.text"
	PublishImage       Cap = "publish.image"
	PublishGallery     Cap = "publish.gallery"
	PublishVideo       Cap = "publish.video"
	PublishArticleHTML Cap = "publish.article_html"
	PublishDraft       Cap = "publish.draft"
	PublishSchedule    Cap = "publish.schedule"
	PublishDelete      Cap = "publish.delete"

	// EngagementPort capabilities.
	EngageCommentsRead   Cap = "engage.comments_read"
	EngageCommentsReply  Cap = "engage.comments_reply"
	EngageCommentsDelete Cap = "engage.comments_delete"
	EngageCommentsPin    Cap = "engage.comments_pin"
	EngageReaction       Cap = "engage.reaction"

	// MediaPort capabilities.
	MediaUpload   Cap = "media.upload"
	MediaDownload Cap = "media.download"

	// AnalyticsPort capabilities.
	AnalyticsAccount Cap = "analytics.account"
	AnalyticsContent Cap = "analytics.content"

	// WebhookInboundPort capabilities.
	WebhookInbound Cap = "webhook.inbound"

	// ProfilePort capabilities.
	ProfileRead    Cap = "profile.read"
	ProfileWrite   Cap = "profile.write"
	ProfileStatus  Cap = "profile.status"
	PresenceTyping Cap = "presence.typing"

	// ConversationPort capabilities.
	MessagingSearch         Cap = "messaging.search"
	MessagingTranslate      Cap = "messaging.translate"
	MessagingTranscribe     Cap = "messaging.transcribe"
	DirectoryTargetSettings Cap = "directory.target_settings"
	DirectoryContactManage  Cap = "directory.contact_manage"
	DirectoryLabelsRead     Cap = "directory.labels_read"
	RoomCreate              Cap = "room.create"
	RoomLeave               Cap = "room.leave"
	RoomSettings            Cap = "room.settings"
	RoomQRCode              Cap = "room.qr_code"
	RoomFriendshipRead      Cap = "room.friendship_read"

	// FeedPort capabilities.
	FeedRead          Cap = "feed.read"
	FeedPin           Cap = "feed.pin"
	FeedArticleRead   Cap = "feed.article_read"
	SubscriptionRead  Cap = "subscription.read"
	SubscriptionWrite Cap = "subscription.write"

	// CollectionPort capabilities.
	CollectionRead  Cap = "collection.read"
	CollectionWrite Cap = "collection.write"

	// PaymentPort capabilities.
	PaymentRead Cap = "payment.read"
	PaymentAct  Cap = "payment.act"
)

var allCaps = []Cap{
	RuntimeOfficialAPI, RuntimeBotAPI, RuntimeMTProto, RuntimeNativeProtocol, RuntimePrivateWeb,
	AuthQR, AuthCode, AuthOAuth,
	MessagingSend, MessagingReply, MessagingRecall, MessagingEdit, MessagingForward, MessagingHistory, MessagingMarkRead,
	DirectoryTargets, DirectoryContacts, DirectoryAlias, DirectorySync,
	RoomRead, RoomMembers, RoomTopic, RoomAnnounce, RoomModerate, RoomPin, RoomFriendship,
	PublishText, PublishImage, PublishGallery, PublishVideo, PublishArticleHTML, PublishDraft, PublishSchedule, PublishDelete,
	EngageCommentsRead, EngageCommentsReply, EngageCommentsDelete, EngageCommentsPin, EngageReaction,
	MediaUpload, MediaDownload,
	AnalyticsAccount, AnalyticsContent,
	WebhookInbound,
	ProfileRead, ProfileWrite, ProfileStatus, PresenceTyping,
	MessagingSearch, MessagingTranslate, MessagingTranscribe, DirectoryTargetSettings, DirectoryContactManage, DirectoryLabelsRead, RoomCreate, RoomLeave, RoomSettings, RoomQRCode, RoomFriendshipRead,
	FeedRead, FeedPin, FeedArticleRead, SubscriptionRead, SubscriptionWrite,
	CollectionRead, CollectionWrite,
	PaymentRead, PaymentAct,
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

// IsWriteCap reports whether c represents an outbound write, publish,
// engagement mutation, or room moderation action subject to account-level
// WriteEnabled guardrails.
func IsWriteCap(c Cap) bool {
	switch c {
	case MessagingSend, MessagingReply, MessagingRecall, MessagingEdit, MessagingForward, MessagingMarkRead,
		DirectoryAlias, DirectoryTargetSettings, DirectoryContactManage,
		RoomMembers, RoomTopic, RoomAnnounce, RoomModerate, RoomPin, RoomFriendship, RoomCreate, RoomLeave, RoomSettings,
		PublishText, PublishImage, PublishGallery, PublishVideo, PublishArticleHTML, PublishDraft, PublishSchedule, PublishDelete,
		EngageCommentsReply, EngageCommentsDelete, EngageCommentsPin, EngageReaction,
		MediaUpload,
		ProfileWrite, ProfileStatus, PresenceTyping,
		FeedPin, SubscriptionWrite,
		CollectionWrite,
		PaymentAct:
		return true
	default:
		return false
	}
}

// IsCooldownWriteCap reports whether c is subject to the account-level write
// cooldown window. Staging writes (MediaUpload and PublishDraft) still require
// WriteEnabled=true but are exempt from cooldown enforcement.
func IsCooldownWriteCap(c Cap) bool {
	return IsWriteCap(c) && c != MediaUpload && c != PublishDraft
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
//   - When writeEnabled is false, every active write/publish/engage/moderate
//     capability is stripped from ActiveCaps, its DisabledReasons entry is
//     populated, and a warning SummaryChip ("guardrail.write_disabled") is appended.
//   - When coolingDownUntil is strictly after now, every remaining active
//     non-staging write capability (IsCooldownWriteCap) is stripped from
//     ActiveCaps, its DisabledReasons entry is populated with remaining duration
//     metadata, and a warning SummaryChip ("guardrail.cooldown") is appended.
func ApplyGuardrails(report Report, writeEnabled bool, coolingDownUntil time.Time, now time.Time) Report {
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

	if !coolingDownUntil.IsZero() && coolingDownUntil.After(now) {
		remaining := coolingDownUntil.Sub(now).Round(time.Millisecond)
		reason := i18n.Text{
			Key:     "capability.disabled.cooldown_active",
			Literal: "Account is cooling down ({{remaining}} remaining)",
			Args: map[string]any{
				"remaining": remaining.String(),
				"until":     coolingDownUntil.UTC().Format(time.RFC3339),
			},
		}
		for _, c := range out.ActiveCaps.Slice() {
			if IsCooldownWriteCap(c) {
				out.ActiveCaps.Remove(c)
				if _, exists := out.DisabledReasons[c]; !exists {
					out.DisabledReasons[c] = reason
				}
			}
		}
		out.Notes = append(out.Notes, reason)
		out.SummaryChips = append(out.SummaryChips, SummaryChip{
			Key:      "guardrail.cooldown",
			Label:    i18n.Text{Key: "capability.chip.cooldown", Literal: "Cooldown Active"},
			Enabled:  false,
			Tone:     "warning",
			Reason:   reason,
			Category: "guardrail",
		})
	}

	return out
}
