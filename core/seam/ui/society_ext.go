package ui

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/eslizn/society/core/i18n"
)

// Society v2 IM & Social Management SDUI Component Kinds.
const (
	KindCapabilityMatrix Kind = "capability_matrix"
	KindQRAuth           Kind = "qr_auth"
	KindActivityFeed     Kind = "activity_feed"
	KindPermissionBadges Kind = "permission_badges"
	KindPublishPreview   Kind = "publish_preview"

	// KindRawHTML is a disallowed raw HTML alias rejected by SanitizeDeclarativeNode.
	KindRawHTML Kind = "raw_html"
)

// SocietyKinds returns the incremental Society v2 IM/social SDUI component kinds in canonical order.
func SocietyKinds() []Kind {
	return []Kind{
		KindCapabilityMatrix,
		KindQRAuth,
		KindActivityFeed,
		KindPermissionBadges,
		KindPublishPreview,
	}
}

// Standard Society v2 UI slot identifiers.
// Shared Harness slots (SlotDashboardWidgets = "dashboard.widgets",
// SlotSettingsTabs = "settings.tabs", SlotHeaderUser = "header.user")
// are defined in registry.go.
const (
	SlotProviderCards   = "providers.cards"
	SlotAccountDetail   = "account.detail"
	SlotAccountActions  = "account.actions"
	SlotActivityActions = "activity.actions"
	SlotPluginInspect   = "plugin.inspect"
)

// CapabilityMatrixItem represents one entry in KindCapabilityMatrix, comparing
// a provider's static capability against an account's active runtime state and
// any disabled reason (e.g. write disabled, cooldown active, auth required).
type CapabilityMatrixItem struct {
	Key            string    `json:"key"`
	Label          i18n.Text `json:"label"`
	Category       string    `json:"category,omitempty"`
	StaticEnabled  bool      `json:"static_enabled"`
	ActiveEnabled  bool      `json:"active_enabled"`
	DisabledReason i18n.Text `json:"disabled_reason,omitempty"`
	Tone           string    `json:"tone,omitempty"` // "success"|"warning"|"error"|"gray"
}

// QRAuthSpec configures KindQRAuth for multi-step QR scan, OAuth, SMS, or 2FA login flows.
type QRAuthSpec struct {
	AccountID     string     `json:"account_id,omitempty"`
	SessionID     string     `json:"session_id,omitempty"`
	ChallengeID   string     `json:"challenge_id,omitempty"`
	StepKind      string     `json:"step_kind,omitempty"` // "qr"|"oauth"|"sms"|"password"|"2fa"|"done"|"failed"
	Status        string     `json:"status,omitempty"`    // "pending"|"scanned"|"confirmed"|"expired"|"error"
	QRCodeData    string     `json:"qr_code_data,omitempty"`
	QRImageSrc    string     `json:"qr_image_src,omitempty"`
	AuthURL       string     `json:"auth_url,omitempty"`
	ExpiresAt     string     `json:"expires_at,omitempty"`
	ExpiresInSec  int        `json:"expires_in_sec,omitempty"`
	PollPath      string     `json:"poll_path,omitempty"`
	RefreshAction *ActionRef `json:"refresh_action,omitempty"`
	SubmitAction  *ActionRef `json:"submit_action,omitempty"`
}

// ActivityFeedItem represents one normalized IM/social event or audit entry in KindActivityFeed.
type ActivityFeedItem struct {
	ID        string      `json:"id"`
	Seq       int64       `json:"seq,omitempty"`
	AccountID string      `json:"account_id,omitempty"`
	Platform  string      `json:"platform,omitempty"`
	EventKind string      `json:"event_kind,omitempty"` // e.g. "message.received", "post.published"
	Time      string      `json:"time,omitempty"`
	Title     i18n.Text   `json:"title"`
	Summary   i18n.Text   `json:"summary,omitempty"`
	Tone      string      `json:"tone,omitempty"`
	Actor     *AvatarSpec `json:"actor,omitempty"`
	Badges    []Node      `json:"badges,omitempty"`
	Actions   []Node      `json:"actions,omitempty"`
	Body      []Node      `json:"body,omitempty"`
}

// PermissionBadgeItem represents a single plugin permission grant or restriction badge.
type PermissionBadgeItem struct {
	Permission  string    `json:"permission"` // e.g. "events", "accounts:write", "http", "ui"
	Label       i18n.Text `json:"label,omitempty"`
	Granted     bool      `json:"granted"`
	Sensitive   bool      `json:"sensitive,omitempty"`
	Description i18n.Text `json:"description,omitempty"`
	Tone        string    `json:"tone,omitempty"` // "brand"|"success"|"warning"|"error"|"gray"
}

// CapabilityMatrix builds a KindCapabilityMatrix node displaying dual-layer
// static vs. active capabilities and disabled reasons for a provider or account.
func CapabilityMatrix(title i18n.Text, items []CapabilityMatrixItem) Node {
	return Node{
		Kind:            KindCapabilityMatrix,
		Title:           title,
		CapabilityItems: items,
	}
}

// QRAuthCard builds a KindQRAuth node for interactive QR/OAuth/2FA authentication flows.
func QRAuthCard(title, description i18n.Text, spec QRAuthSpec) Node {
	s := spec
	return Node{
		Kind:        KindQRAuth,
		Title:       title,
		Description: description,
		QRAuth:      &s,
	}
}

// ActivityFeed builds a KindActivityFeed node rendering a chronological stream
// of normalized IM/social events and account activity.
func ActivityFeed(title i18n.Text, items []ActivityFeedItem) Node {
	return Node{
		Kind:          KindActivityFeed,
		Title:         title,
		ActivityItems: items,
	}
}

// PermissionBadges builds a KindPermissionBadges node visualizing a plugin's
// requested and granted least-privilege permissions.
func PermissionBadges(title i18n.Text, items []PermissionBadgeItem) Node {
	return Node{
		Kind:        KindPermissionBadges,
		Title:       title,
		Permissions: items,
	}
}

// PublishPreviewSpec configures KindPublishPreview to render a structured
// pre-flight content preview card before publishing to a social platform.
type PublishPreviewSpec struct {
	Platform      string            `json:"platform,omitempty"`
	AccountName   string            `json:"account_name,omitempty"`
	Handle        string            `json:"handle,omitempty"`
	Title         string            `json:"title,omitempty"`
	Body          string            `json:"body,omitempty"`
	Tags          []string          `json:"tags,omitempty"`
	MediaURLs     []string          `json:"media_urls,omitempty"`
	Visibility    string            `json:"visibility,omitempty"`
	ExtrasSummary map[string]string `json:"extras_summary,omitempty"`
}

// PublishPreview builds a KindPublishPreview node rendering a platform-styled
// content preview card prior to publishing.
func PublishPreview(title i18n.Text, spec PublishPreviewSpec) Node {
	s := spec
	return Node{
		Kind:           KindPublishPreview,
		Title:          title,
		PublishPreview: &s,
	}
}

const maxDeclarativeDepth = 64

var reScriptTag = regexp.MustCompile(`(?i)<\s*/?\s*script\b`)

// SanitizeDeclarativeNode recursively validates a declarative SDUI AST node
// (such as one produced by a Goja plugin manifest or dynamic TestScope validation).
// It rejects disallowed raw HTML kinds (KindHTMLFragment, KindRawHTML), raw HTML
// payloads, embedded <script> tags, and dangerous URL schemes (javascript:, vbscript:,
// data:text/html).
func SanitizeDeclarativeNode(n *Node) error {
	return sanitizeDeclarativeNode(n, 0)
}

func sanitizeDeclarativeNode(n *Node, depth int) error {
	if n == nil {
		return nil
	}
	if depth > maxDeclarativeDepth {
		return fmt.Errorf("ui.SanitizeDeclarativeNode: node nesting exceeds maximum depth %d", maxDeclarativeDepth)
	}

	kindLower := strings.ToLower(strings.TrimSpace(string(n.Kind)))
	if kindLower == string(KindHTMLFragment) || kindLower == string(KindRawHTML) {
		return fmt.Errorf("ui.SanitizeDeclarativeNode: disallowed raw HTML node kind %q; use structured AST nodes or sandbox_island", n.Kind)
	}
	if strings.TrimSpace(n.HTML) != "" {
		return fmt.Errorf("ui.SanitizeDeclarativeNode: raw html payload is not allowed in declarative nodes")
	}

	if err := checkSafeString("src_doc", n.SrcDoc); err != nil {
		return err
	}
	if err := checkSafeString("value", n.Value); err != nil {
		return err
	}
	for _, tf := range []struct {
		name string
		txt  i18n.Text
	}{
		{"title", n.Title},
		{"subtitle", n.Subtitle},
		{"label", n.Label},
		{"description", n.Description},
		{"message", n.Message},
		{"hint", n.Hint},
		{"placeholder", n.Placeholder},
		{"link_text", n.LinkText},
		{"submit_label", n.SubmitLabel},
		{"cancel_label", n.CancelLabel},
	} {
		if err := checkSafeText(tf.name, tf.txt); err != nil {
			return err
		}
	}
	for _, uf := range []struct {
		name string
		url  string
	}{
		{"href", n.Href},
		{"link_href", n.LinkHref},
		{"src", n.Src},
		{"poster", n.Poster},
		{"href_pattern", n.HrefPattern},
	} {
		if err := checkSafeURL(uf.name, uf.url); err != nil {
			return err
		}
	}

	if n.Ribbon != nil {
		if err := checkSafeText("ribbon.text", n.Ribbon.Text); err != nil {
			return err
		}
	}
	if n.AvatarSpec != nil {
		if err := checkSafeURL("avatar_spec.src", n.AvatarSpec.Src); err != nil {
			return err
		}
	}
	for i := range n.Avatars {
		if err := checkSafeURL("avatars.src", n.Avatars[i].Src); err != nil {
			return err
		}
	}
	if n.Action != nil {
		if err := checkSafeText("action.confirm", n.Action.Confirm); err != nil {
			return err
		}
	}
	if n.ChatWorkspace != nil {
		if err := checkSafeURL("chat_workspace.new_chat_href", n.ChatWorkspace.NewChatHref); err != nil {
			return err
		}
	}
	if n.QRAuth != nil {
		if err := checkSafeURL("qr_auth.auth_url", n.QRAuth.AuthURL); err != nil {
			return err
		}
		if err := checkSafeURL("qr_auth.qr_image_src", n.QRAuth.QRImageSrc); err != nil {
			return err
		}
		if err := checkSafeURL("qr_auth.poll_path", n.QRAuth.PollPath); err != nil {
			return err
		}
		if err := checkSafeString("qr_auth.qr_code_data", n.QRAuth.QRCodeData); err != nil {
			return err
		}
	}
	if n.PublishPreview != nil {
		pp := n.PublishPreview
		for _, sf := range []struct {
			name string
			val  string
		}{
			{"publish_preview.platform", pp.Platform},
			{"publish_preview.account_name", pp.AccountName},
			{"publish_preview.handle", pp.Handle},
			{"publish_preview.title", pp.Title},
			{"publish_preview.body", pp.Body},
			{"publish_preview.visibility", pp.Visibility},
		} {
			if err := checkSafeString(sf.name, sf.val); err != nil {
				return err
			}
		}
		for _, tag := range pp.Tags {
			if err := checkSafeString("publish_preview.tags", tag); err != nil {
				return err
			}
		}
		for _, u := range pp.MediaURLs {
			if err := checkSafeURL("publish_preview.media_urls", u); err != nil {
				return err
			}
		}
		for k, v := range pp.ExtrasSummary {
			if err := checkSafeString("publish_preview.extras_summary.key", k); err != nil {
				return err
			}
			if err := checkSafeString("publish_preview.extras_summary.val", v); err != nil {
				return err
			}
		}
	}

	if err := sanitizeDeclarativeNode(n.Badge, depth+1); err != nil {
		return err
	}
	if err := sanitizeDeclarativeNode(n.Trailing, depth+1); err != nil {
		return err
	}
	for _, list := range [][]Node{n.Actions, n.Body, n.Children, n.Footer, n.Fields} {
		for i := range list {
			if err := sanitizeDeclarativeNode(&list[i], depth+1); err != nil {
				return err
			}
		}
	}
	for i := range n.Tabs {
		if err := checkSafeText("tabs.label", n.Tabs[i].Label); err != nil {
			return err
		}
		for j := range n.Tabs[i].Content {
			if err := sanitizeDeclarativeNode(&n.Tabs[i].Content[j], depth+1); err != nil {
				return err
			}
		}
	}
	for i := range n.Accordions {
		if err := checkSafeText("accordions.title", n.Accordions[i].Title); err != nil {
			return err
		}
		for j := range n.Accordions[i].Content {
			if err := sanitizeDeclarativeNode(&n.Accordions[i].Content[j], depth+1); err != nil {
				return err
			}
		}
	}
	for i := range n.Breadcrumbs {
		if err := checkSafeText("breadcrumbs.label", n.Breadcrumbs[i].Label); err != nil {
			return err
		}
		if err := checkSafeURL("breadcrumbs.href", n.Breadcrumbs[i].Href); err != nil {
			return err
		}
	}
	for i := range n.Rows {
		for j := range n.Rows[i] {
			cell := &n.Rows[i][j]
			if err := checkSafeString("rows.text", cell.Text); err != nil {
				return err
			}
			if err := checkSafeString("rows.subtitle", cell.Subtitle); err != nil {
				return err
			}
			if err := checkSafeText("rows.label", cell.Label); err != nil {
				return err
			}
			if cell.Avatar != nil {
				if err := checkSafeURL("rows.avatar.src", cell.Avatar.Src); err != nil {
					return err
				}
			}
			if err := sanitizeDeclarativeNode(cell.Node, depth+1); err != nil {
				return err
			}
		}
	}
	for i := range n.DescItems {
		if err := checkSafeText("desc_items.label", n.DescItems[i].Label); err != nil {
			return err
		}
		if err := checkSafeString("desc_items.value", n.DescItems[i].Value); err != nil {
			return err
		}
		if err := sanitizeDeclarativeNode(n.DescItems[i].Node, depth+1); err != nil {
			return err
		}
	}
	for i := range n.ListItems {
		li := &n.ListItems[i]
		if err := checkSafeText("list_items.title", li.Title); err != nil {
			return err
		}
		if err := checkSafeText("list_items.subtitle", li.Subtitle); err != nil {
			return err
		}
		if err := checkSafeURL("list_items.href", li.Href); err != nil {
			return err
		}
		if li.Avatar != nil {
			if err := checkSafeURL("list_items.avatar.src", li.Avatar.Src); err != nil {
				return err
			}
		}
		if err := sanitizeDeclarativeNode(li.Badge, depth+1); err != nil {
			return err
		}
		if err := sanitizeDeclarativeNode(li.Trailing, depth+1); err != nil {
			return err
		}
	}
	for i := range n.MenuItems {
		if err := checkSafeText("menu_items.label", n.MenuItems[i].Label); err != nil {
			return err
		}
		if err := checkSafeURL("menu_items.href", n.MenuItems[i].Href); err != nil {
			return err
		}
	}
	for i := range n.Slides {
		if err := checkSafeText("slides.title", n.Slides[i].Title); err != nil {
			return err
		}
		if err := checkSafeText("slides.subtitle", n.Slides[i].Subtitle); err != nil {
			return err
		}
		if err := checkSafeURL("slides.image_src", n.Slides[i].ImageSrc); err != nil {
			return err
		}
		for j := range n.Slides[i].Body {
			if err := sanitizeDeclarativeNode(&n.Slides[i].Body[j], depth+1); err != nil {
				return err
			}
		}
	}
	for i := range n.Images {
		if err := checkSafeURL("images.src", n.Images[i].Src); err != nil {
			return err
		}
		if err := checkSafeText("images.caption", n.Images[i].Caption); err != nil {
			return err
		}
	}
	for i := range n.Plans {
		if err := checkSafeText("plans.name", n.Plans[i].Name); err != nil {
			return err
		}
		if err := checkSafeText("plans.description", n.Plans[i].Description); err != nil {
			return err
		}
		if err := sanitizeDeclarativeNode(n.Plans[i].CTA, depth+1); err != nil {
			return err
		}
	}
	for i := range n.Timeline {
		if err := checkSafeText("timeline.title", n.Timeline[i].Title); err != nil {
			return err
		}
		if err := checkSafeText("timeline.subtitle", n.Timeline[i].Subtitle); err != nil {
			return err
		}
		for j := range n.Timeline[i].Badges {
			if err := sanitizeDeclarativeNode(&n.Timeline[i].Badges[j], depth+1); err != nil {
				return err
			}
		}
		for j := range n.Timeline[i].Body {
			if err := sanitizeDeclarativeNode(&n.Timeline[i].Body[j], depth+1); err != nil {
				return err
			}
		}
	}
	for i := range n.CapabilityItems {
		if err := checkSafeText("capability_items.label", n.CapabilityItems[i].Label); err != nil {
			return err
		}
		if err := checkSafeText("capability_items.disabled_reason", n.CapabilityItems[i].DisabledReason); err != nil {
			return err
		}
	}
	for i := range n.ActivityItems {
		item := &n.ActivityItems[i]
		if err := checkSafeText("activity_items.title", item.Title); err != nil {
			return err
		}
		if err := checkSafeText("activity_items.summary", item.Summary); err != nil {
			return err
		}
		if item.Actor != nil {
			if err := checkSafeURL("activity_items.actor.src", item.Actor.Src); err != nil {
				return err
			}
		}
		for j := range item.Badges {
			if err := sanitizeDeclarativeNode(&item.Badges[j], depth+1); err != nil {
				return err
			}
		}
		for j := range item.Actions {
			if err := sanitizeDeclarativeNode(&item.Actions[j], depth+1); err != nil {
				return err
			}
		}
		for j := range item.Body {
			if err := sanitizeDeclarativeNode(&item.Body[j], depth+1); err != nil {
				return err
			}
		}
	}
	for i := range n.Permissions {
		if err := checkSafeText("permissions.label", n.Permissions[i].Label); err != nil {
			return err
		}
		if err := checkSafeText("permissions.description", n.Permissions[i].Description); err != nil {
			return err
		}
	}

	return nil
}

func checkSafeString(field, s string) error {
	if s == "" {
		return nil
	}
	if reScriptTag.MatchString(s) {
		return fmt.Errorf("ui.SanitizeDeclarativeNode: unsafe <script> tag in field %q", field)
	}
	return nil
}

func checkSafeText(field string, t i18n.Text) error {
	if err := checkSafeString(field, t.Literal); err != nil {
		return err
	}
	for loc, val := range t.Locales {
		if err := checkSafeString(field+"["+loc+"]", val); err != nil {
			return err
		}
	}
	return nil
}

func checkSafeURL(field, raw string) error {
	if raw == "" {
		return nil
	}
	if err := checkSafeString(field, raw); err != nil {
		return err
	}
	// Strip ASCII control characters and whitespace to defeat scheme-obfuscation tricks.
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c <= 0x20 || c == 0x7f {
			continue
		}
		b.WriteByte(c)
	}
	norm := strings.ToLower(b.String())
	if strings.HasPrefix(norm, "javascript:") ||
		strings.HasPrefix(norm, "vbscript:") ||
		strings.HasPrefix(norm, "data:text/html") {
		return fmt.Errorf("ui.SanitizeDeclarativeNode: unsafe URL scheme in field %q", field)
	}
	return nil
}
