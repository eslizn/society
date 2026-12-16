// Package capabilities defines the platform-agnostic capability catalog and
// resolves live account/target capabilities via registered platform resolvers.
package capabilities

import (
	"context"
	"sync"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/model"

	"app/i18n"
	"app/models"
	"app/services"
)

type Cap string

const (
	// Execution runtime & protocol tiers.
	RuntimeOfficialAPI Cap = "runtime:official_api"
	RuntimeBotAPI      Cap = "runtime:bot_api"
	RuntimeMTProto     Cap = "runtime:mtproto"
	RuntimeRemoteRPA   Cap = "runtime:remote_rpa"

	// Target container types.
	TargetPrivate          Cap = "target:private"
	TargetGroup            Cap = "target:group"
	TargetChannel          Cap = "target:channel"
	TargetSocialFeed       Cap = "target:social_feed"
	TargetSocialDraftBox   Cap = "target:social_draft_box"
	TargetSocialCollection Cap = "target:social_collection"

	// IM reading & history capabilities.
	ReadPrivate Cap = "read:private"
	ReadGroup   Cap = "read:group"
	ReadChannel Cap = "read:channel"
	ReadHistory Cap = "read:history"

	// IM writing & moderation capabilities.
	WriteMessage  Cap = "write:message"
	WriteMedia    Cap = "write:media"
	WriteForward  Cap = "write:forward"
	WriteDelete   Cap = "write:delete"
	WriteRestrict Cap = "write:restrict"
	WritePin      Cap = "write:pin"

	// Content publishing capabilities (social & broadcast channels).
	PublishText           Cap = "publish:text"
	PublishImage          Cap = "publish:image"
	PublishGallery        Cap = "publish:gallery"
	PublishVideo          Cap = "publish:video"
	PublishArticleHTML    Cap = "publish:article_html"
	PublishDraft          Cap = "publish:draft"
	PublishScheduleNative Cap = "publish:schedule_native"
	PublishDelete         Cap = "publish:delete"

	// Audience engagement capabilities (comments & DMs).
	EngageReadComments     Cap = "engage:read_comments"
	EngageReplyComment     Cap = "engage:reply_comment"
	EngageDeleteComment    Cap = "engage:delete_comment"
	EngageReadDM           Cap = "engage:read_dm"
	EngageReplyDM          Cap = "engage:reply_dm"
	EngageKeywordAutoReply Cap = "engage:keyword_auto_reply"

	// Cross-account / cross-platform relay capabilities.
	RelayViaBotText    Cap = "relay:via_bot_text"
	RelayDirectMedia   Cap = "relay:direct_media"
	RelayReuploadMedia Cap = "relay:reupload_media"
	RelayReadFeed      Cap = "relay:read_feed"

	// Analytics & insight collection capabilities.
	AnalyticsAccount Cap = "analytics:account"
	AnalyticsPost    Cap = "analytics:post"
)

type Set map[Cap]bool

// SummaryChip is a user-facing capability badge shown on account and target pages.
type SummaryChip struct {
	Label string `json:"label"`
	Color string `json:"color"`
}

// ResolveInput supplies all domain context needed by a platform driver to
// compute live capabilities for (Account, Target).
type ResolveInput struct {
	Locale           i18n.Locale
	Account          models.Account
	Target           *models.AccountTarget
	ExecutorNode     *models.ExecutorNode
	OwnerAccounts    []models.Account
	OwnerTargets     []models.AccountTarget
	MediaBridgeMaxMB int
	Now              time.Time
}

// Resolution is the driver-computed capability set, missing reasons, and UI chips.
type Resolution struct {
	Caps           Set
	MissingReasons map[Cap]string
	Notes          []string
	SummaryChips   []SummaryChip
}

// PlatformResolver computes live capabilities for accounts belonging to one platform.
type PlatformResolver func(in ResolveInput) Resolution

var (
	resolversMu sync.RWMutex
	resolvers   = map[string]PlatformResolver{}
)

// RegisterResolver registers the capability resolver for platform. Connectors
// call this automatically upon registration.
func RegisterResolver(platform string, fn PlatformResolver) {
	resolversMu.Lock()
	defer resolversMu.Unlock()
	resolvers[platform] = fn
}

func lookupResolver(platform string) (PlatformResolver, bool) {
	resolversMu.RLock()
	defer resolversMu.RUnlock()
	fn, ok := resolvers[platform]

	return fn, ok
}

// Context carries the resolved account, optional target, owner-scoped choices,
// active capabilities, and human-readable reasons for missing capabilities.
type Context struct {
	Locale           i18n.Locale
	Platform         string
	Account          models.Account
	Target           *models.AccountTarget
	ExecutorNode     *models.ExecutorNode
	OwnerAccounts    []models.Account
	OwnerBots        []models.Account
	OwnerTargets     []models.AccountTarget
	MediaBridgeMaxMB int
	Caps             Set
	MissingReasons   map[Cap]string
	Notes            []string
	SummaryChips     []SummaryChip
}

func (c Context) Has(cap Cap) bool {
	return c.Caps[cap]
}

func (c Context) HasAny(caps ...Cap) bool {
	for _, cap := range caps {
		if c.Caps[cap] {
			return true
		}
	}

	return false
}

func (c Context) Reason(cap Cap) string {
	if reason := c.MissingReasons[cap]; reason != "" {
		return reason
	}

	return i18n.TextL(c.Locale, "This account or target does not currently have the required permission.")
}

// Summary produces concise capability chips for overview pages.
func (c Context) Summary() []SummaryChip {
	if len(c.SummaryChips) > 0 {
		out := make([]SummaryChip, len(c.SummaryChips))
		copy(out, c.SummaryChips)
		return out
	}

	tr := func(s string) string { return i18n.TextL(c.Locale, s) }
	chips := []SummaryChip{}
	if c.Has(RuntimeOfficialAPI) {
		chips = append(chips, SummaryChip{Label: tr("Official API"), Color: "info"})
	}
	if c.Has(RuntimeRemoteRPA) {
		chips = append(chips, SummaryChip{Label: tr("Remote RPA"), Color: "warning"})
	}
	if !c.Account.WriteEnabled {
		chips = append(chips, SummaryChip{Label: tr("Read-only safe mode"), Color: "warning"})
	} else if c.HasAny(WriteMessage, PublishText, PublishImage, PublishVideo, PublishArticleHTML) {
		chips = append(chips, SummaryChip{Label: tr("Active write"), Color: "success"})
	}

	return chips
}

// Resolve computes capabilities purely from in-memory domain objects (English fallback).
func Resolve(
	account models.Account,
	target *models.AccountTarget,
	ownerBots []models.Account,
	ownerTargets []models.AccountTarget,
	mediaBridgeMaxMB int,
) Context {
	return ResolveForLocale(i18n.LocaleEN, account, target, ownerBots, ownerTargets, mediaBridgeMaxMB)
}

// ResolveForLocale computes capabilities purely from in-memory domain objects for locale.
func ResolveForLocale(
	locale i18n.Locale,
	account models.Account,
	target *models.AccountTarget,
	ownerAccounts []models.Account,
	ownerTargets []models.AccountTarget,
	mediaBridgeMaxMB int,
) Context {
	return ResolveWithInput(ResolveInput{
		Locale:           locale,
		Account:          account,
		Target:           target,
		OwnerAccounts:    ownerAccounts,
		OwnerTargets:     ownerTargets,
		MediaBridgeMaxMB: mediaBridgeMaxMB,
		Now:              time.Now(),
	})
}

// ResolveWithInput computes live capabilities using explicit ResolveInput fields
// including optional ExecutorNode telemetry and caller timestamp.
func ResolveWithInput(in ResolveInput) Context {
	locale := in.Locale
	if locale == "" {
		locale = i18n.LocaleEN
	}
	in.Locale = locale
	if in.Now.IsZero() {
		in.Now = time.Now()
	}

	platform := in.Account.EffectivePlatform()
	ownerBots := make([]models.Account, 0, len(in.OwnerAccounts))
	for _, acc := range in.OwnerAccounts {
		if acc.IsBot() {
			ownerBots = append(ownerBots, acc)
		}
	}

	var res Resolution
	if resolver, ok := lookupResolver(platform); ok {
		res = resolver(in)
	} else {
		reason := i18n.TextL(locale, "No active platform driver is installed for this account.")
		res = Resolution{
			Caps:           Set{},
			MissingReasons: map[Cap]string{WriteMessage: reason, WriteMedia: reason, WriteForward: reason, PublishText: reason},
			Notes:          []string{reason},
		}
	}

	if res.Caps == nil {
		res.Caps = Set{}
	}
	if res.MissingReasons == nil {
		res.MissingReasons = map[Cap]string{}
	}

	// Enforce generic risk-control cooldown guardrail across all platforms.
	if in.Account.IsCoolingDown(in.Now) {
		cooldownReason := i18n.TextL(locale, "Account is temporarily in risk-control cooldown; outbound actions are paused.")
		for _, writeCap := range []Cap{
			WriteMessage, WriteMedia, WriteForward, WriteDelete, WriteRestrict, WritePin,
			PublishText, PublishImage, PublishGallery, PublishVideo, PublishArticleHTML, PublishDraft,
			EngageReplyComment, EngageReplyDM, EngageKeywordAutoReply, RelayDirectMedia,
		} {
			delete(res.Caps, writeCap)
			res.MissingReasons[writeCap] = cooldownReason
		}
		res.Notes = append(res.Notes, cooldownReason)
	}

	return Context{
		Locale:           locale,
		Platform:         platform,
		Account:          in.Account,
		Target:           in.Target,
		ExecutorNode:     in.ExecutorNode,
		OwnerAccounts:    in.OwnerAccounts,
		OwnerBots:        ownerBots,
		OwnerTargets:     in.OwnerTargets,
		MediaBridgeMaxMB: in.MediaBridgeMaxMB,
		Caps:             res.Caps,
		MissingReasons:   res.MissingReasons,
		Notes:            res.Notes,
		SummaryChips:     res.SummaryChips,
	}
}

// LoadContext loads the owner's accounts, targets, and bound executor node and resolves live capabilities.
func LoadContext(ctx context.Context, account models.Account, target *models.AccountTarget) (Context, error) {
	ownerAccounts, err := model.Query[models.Account]().
		WhereEq("owner_user_id", account.OwnerUserID).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return Context{}, err
	}

	accountIDs := make([]int64, 0, len(ownerAccounts))
	for _, acc := range ownerAccounts {
		accountIDs = append(accountIDs, acc.ID)
	}

	var ownerTargets []models.AccountTarget
	if len(accountIDs) > 0 {
		ownerTargets, err = model.Query[models.AccountTarget]().
			WhereIn("account_id", accountIDs).
			OrderBy("id").
			Get(ctx)
		if err != nil {
			return Context{}, err
		}
	}

	var node *models.ExecutorNode
	if account.ExecutorNodeID != nil && *account.ExecutorNodeID > 0 {
		nodes, err := model.Query[models.ExecutorNode]().
			WhereEq("id", *account.ExecutorNodeID).
			WhereEq("owner_user_id", account.OwnerUserID).
			Get(ctx)
		if err != nil {
			return Context{}, err
		}
		if len(nodes) > 0 {
			node = &nodes[0]
		}
	}

	maxMB := services.DefaultMediaBridgeMaxMB
	if svc := services.From(ctx); svc != nil {
		maxMB = svc.MediaBridgeMaxMB
	}

	return ResolveWithInput(ResolveInput{
		Locale:           i18n.From(ctx),
		Account:          account,
		Target:           target,
		ExecutorNode:     node,
		OwnerAccounts:    ownerAccounts,
		OwnerTargets:     ownerTargets,
		MediaBridgeMaxMB: maxMB,
		Now:              date.Now(ctx),
	}), nil
}
