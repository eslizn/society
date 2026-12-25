package web

import (
	"fmt"
	"slices"
	"strings"

	"github.com/eslizn/society/core/seam/ui"
)

// renderCapabilityMatrix renders ui.KindCapabilityMatrix displaying dual-layer
// static vs. active capabilities and disabled reasons with TailAdmin badges.
func (r *Renderer) renderCapabilityMatrix(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div class="rounded-2xl border border-gray-200 bg-white p-5 dark:border-gray-800 dark:bg-white/[0.03]">`)
	if !n.Title.IsZero() {
		b.WriteString(`<div class="mb-3 flex items-center justify-between gap-2"><h4 class="text-sm font-semibold text-gray-900 dark:text-white">`)
		b.WriteString(esc(r.txt(locale, n.Title)))
		b.WriteString(`</h4><span class="text-xs text-gray-400">`)
		b.WriteString(fmt.Sprintf("%d", len(n.CapabilityItems)))
		b.WriteString(`</span></div>`)
	}
	if len(n.CapabilityItems) == 0 {
		b.WriteString(`<p class="text-xs text-gray-400">` + esc(r.t(locale, "ui.common.none")) + `</p></div>`)
		return b.String()
	}
	b.WriteString(`<div class="flex flex-wrap gap-2">`)
	for _, item := range n.CapabilityItems {
		label := r.txt(locale, item.Label)
		if label == "" {
			label = item.Key
		}
		tone := item.Tone
		statusLabel := r.t(locale, "ui.cap.active")
		dotCls := "bg-green-500"
		switch {
		case !item.StaticEnabled:
			if tone == "" {
				tone = "gray"
			}
			statusLabel = r.t(locale, "ui.cap.unsupported")
			dotCls = "bg-gray-400"
		case !item.ActiveEnabled:
			if tone == "" {
				tone = "warning"
			}
			statusLabel = r.t(locale, "ui.cap.disabled")
			dotCls = "bg-amber-500"
		default:
			if tone == "" {
				tone = "success"
			}
		}
		reason := r.txt(locale, item.DisabledReason)
		titleAttr := label + " (" + statusLabel + ")"
		if reason != "" {
			titleAttr += ": " + reason
		}
		b.WriteString(`<div title="` + escAttr(titleAttr) + `" class="inline-flex items-center gap-1.5 rounded-lg border border-gray-200 bg-gray-50/70 px-2.5 py-1.5 text-xs dark:border-gray-800 dark:bg-gray-900/60">`)
		b.WriteString(`<span class="size-2 shrink-0 rounded-full ` + dotCls + `"></span>`)
		b.WriteString(`<span class="font-medium text-gray-800 dark:text-gray-100">` + esc(label) + `</span>`)
		b.WriteString(`<span class="` + escAttr(badgeClasses(tone, "light")) + `">` + esc(statusLabel) + `</span>`)
		if reason != "" {
			b.WriteString(`<span class="max-w-[220px] truncate text-[11px] text-amber-600 dark:text-amber-400">` + esc(reason) + `</span>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

// renderQRAuth renders ui.KindQRAuth for interactive QR scan, OAuth, SMS, or 2FA login flows.
func (r *Renderer) renderQRAuth(locale string, n ui.Node) string {
	spec := ui.QRAuthSpec{}
	if n.QRAuth != nil {
		spec = *n.QRAuth
	}
	id := n.ID
	if id == "" {
		id = r.nextID("qrauth")
	}

	var b strings.Builder
	b.WriteString(`<div id="` + escAttr(id) + `" class="rounded-2xl border border-gray-200 bg-white p-5 dark:border-gray-800 dark:bg-white/[0.03]">`)
	b.WriteString(`<div class="flex items-start justify-between gap-3"><div>`)
	if !n.Title.IsZero() {
		b.WriteString(`<h4 class="text-base font-semibold text-gray-900 dark:text-white">` + esc(r.txt(locale, n.Title)) + `</h4>`)
	}
	if !n.Description.IsZero() {
		b.WriteString(`<p class="mt-1 text-xs text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Description)) + `</p>`)
	} else {
		b.WriteString(`<p class="mt-1 text-xs text-gray-500 dark:text-gray-400">` + esc(r.t(locale, "ui.qr.scan_hint")) + `</p>`)
	}
	b.WriteString(`</div>`)
	if spec.Status != "" {
		tone := "info"
		switch spec.Status {
		case "confirmed", "completed", "done":
			tone = "success"
		case "expired", "error", "failed":
			tone = "error"
		case "scanned", "pending":
			tone = "warning"
		}
		b.WriteString(`<span class="` + escAttr(badgeClasses(tone, "light")) + `">` + esc(spec.Status) + `</span>`)
	}
	b.WriteString(`</div>`)

	b.WriteString(`<div class="mt-4 flex flex-col items-center gap-3 rounded-xl border border-dashed border-gray-200 bg-gray-50/70 p-4 dark:border-gray-700 dark:bg-gray-900/50">`)
	if spec.QRImageSrc != "" {
		b.WriteString(`<img src="` + escAttr(spec.QRImageSrc) + `" alt="QR Code" class="size-44 rounded-lg border border-gray-200 bg-white p-2 dark:border-gray-700">`)
	} else if spec.QRCodeData != "" {
		b.WriteString(`<div class="flex flex-col items-center gap-2 text-center">`)
		b.WriteString(`<span class="flex size-12 items-center justify-center rounded-xl bg-brand-50 text-brand-600 dark:bg-brand-500/15 dark:text-brand-400">` + iconSVG("qr", "size-7") + `</span>`)
		b.WriteString(`<code class="max-w-full break-all rounded-lg bg-white px-3 py-2 font-mono text-xs text-gray-700 shadow-theme-xs dark:bg-gray-950 dark:text-gray-200">` + esc(spec.QRCodeData) + `</code>`)
		b.WriteString(`</div>`)
	}
	if spec.AuthURL != "" {
		b.WriteString(`<a href="` + escAttr(spec.AuthURL) + `" target="_blank" rel="noopener noreferrer" class="` + escAttr(buttonVariantClasses("primary", "sm")) + `">` + iconSVG("external", "size-4") + esc(r.t(locale, "ui.qr.open_oauth")) + `</a>`)
	}
	if spec.ExpiresAt != "" || spec.ExpiresInSec > 0 {
		expText := spec.ExpiresAt
		if expText == "" {
			expText = fmt.Sprintf("%ds", spec.ExpiresInSec)
		}
		b.WriteString(`<div class="inline-flex items-center gap-1.5 text-xs text-gray-500 dark:text-gray-400">` + iconSVG("clock", "size-3.5") + `<span>` + esc(expText) + `</span></div>`)
	}
	b.WriteString(`</div>`)

	if spec.RefreshAction != nil || spec.SubmitAction != nil {
		b.WriteString(`<div class="mt-4 flex flex-wrap items-center justify-end gap-2">`)
		if spec.RefreshAction != nil {
			b.WriteString(`<button type="button" class="` + escAttr(buttonVariantClasses("outline", "sm")) + `"` + r.actionAttrs(locale, spec.RefreshAction) + `>` + iconSVG("refresh", "size-4") + esc(r.t(locale, "ui.common.refresh")) + `</button>`)
		}
		if spec.SubmitAction != nil {
			b.WriteString(`<button type="button" class="` + escAttr(buttonVariantClasses("primary", "sm")) + `"` + r.actionAttrs(locale, spec.SubmitAction) + `>` + esc(r.t(locale, "ui.common.save")) + `</button>`)
		}
		b.WriteString(`</div>`)
	}

	if spec.PollPath != "" {
		b.WriteString(`<div id="` + escAttr(id) + `-live" class="mt-2 text-[11px] text-gray-400" data-sse-url="` + escAttr(spec.PollPath) + `"></div>`)
		b.WriteString(`<script>(function(){var el=document.getElementById('` + escJS(id) + `-live');if(!el||!window.EventSource)return;var es=new EventSource('` + escJS(spec.PollPath) + `');es.onmessage=function(ev){el.textContent=ev.data;};es.onerror=function(){es.close();};})();</script>`)
	}

	b.WriteString(`</div>`)
	return b.String()
}

// renderActivityFeed renders ui.KindActivityFeed as a structured chronological event stream.
func (r *Renderer) renderActivityFeed(locale string, n ui.Node) string {
	id := n.ID
	if id == "" {
		id = r.nextID("feed")
	}
	var b strings.Builder
	b.WriteString(`<div id="` + escAttr(id) + `" class="rounded-2xl border border-gray-200 bg-white dark:border-gray-800 dark:bg-white/[0.03]">`)
	if !n.Title.IsZero() {
		b.WriteString(`<div class="flex items-center justify-between border-b border-gray-100 px-5 py-3.5 dark:border-gray-800">`)
		b.WriteString(`<h4 class="text-sm font-semibold text-gray-900 dark:text-white">` + esc(r.txt(locale, n.Title)) + `</h4>`)
		b.WriteString(`<span class="text-xs text-gray-400">` + fmt.Sprintf("%d", len(n.ActivityItems)) + `</span></div>`)
	}
	if len(n.ActivityItems) == 0 {
		b.WriteString(`<div class="p-6 text-center text-xs text-gray-400">` + esc(r.t(locale, "ui.activity.empty")) + `</div></div>`)
		return b.String()
	}
	b.WriteString(`<ul class="divide-y divide-gray-100 dark:divide-gray-800">`)
	for _, item := range n.ActivityItems {
		b.WriteString(`<li class="flex items-start justify-between gap-4 px-5 py-3.5">`)
		b.WriteString(`<div class="min-w-0 flex-1">`)
		b.WriteString(`<div class="flex flex-wrap items-center gap-2">`)
		if item.Seq > 0 {
			b.WriteString(`<span class="font-mono text-[11px] text-gray-400">#` + fmt.Sprintf("%d", item.Seq) + `</span>`)
		}
		if item.Platform != "" {
			b.WriteString(`<span class="` + escAttr(badgeClasses("brand", "light")) + `">` + esc(item.Platform) + `</span>`)
		}
		if item.EventKind != "" {
			tone := item.Tone
			if tone == "" {
				tone = "info"
			}
			b.WriteString(`<span class="` + escAttr(badgeClasses(tone, "light")) + `">` + esc(item.EventKind) + `</span>`)
		}
		if item.AccountID != "" {
			b.WriteString(`<span class="font-mono text-[11px] text-gray-500 dark:text-gray-400">` + esc(item.AccountID) + `</span>`)
		}
		for _, bg := range item.Badges {
			b.WriteString(r.RenderNode(locale, bg))
		}
		b.WriteString(`</div>`)
		if !item.Title.IsZero() {
			b.WriteString(`<div class="mt-1 text-sm font-medium text-gray-900 dark:text-white">` + esc(r.txt(locale, item.Title)) + `</div>`)
		}
		if !item.Summary.IsZero() {
			b.WriteString(`<p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, item.Summary)) + `</p>`)
		}
		if len(item.Body) > 0 {
			b.WriteString(`<div class="mt-2">` + r.renderChildren(locale, item.Body) + `</div>`)
		}
		b.WriteString(`</div>`)
		b.WriteString(`<div class="flex shrink-0 flex-col items-end gap-1.5">`)
		if item.Time != "" {
			b.WriteString(`<time class="font-mono text-[11px] text-gray-400">` + esc(item.Time) + `</time>`)
		}
		if len(item.Actions) > 0 {
			b.WriteString(`<div class="flex items-center gap-1.5">` + r.renderChildren(locale, item.Actions) + `</div>`)
		}
		b.WriteString(`</div></li>`)
	}
	b.WriteString(`</ul></div>`)
	return b.String()
}

// renderPermissionBadges renders ui.KindPermissionBadges visualizing plugin least-privilege grants.
func (r *Renderer) renderPermissionBadges(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div class="flex flex-col gap-2">`)
	if !n.Title.IsZero() {
		b.WriteString(`<div class="text-xs font-semibold text-gray-700 dark:text-gray-300">` + esc(r.txt(locale, n.Title)) + `</div>`)
	}
	if len(n.Permissions) == 0 {
		b.WriteString(`<span class="text-xs text-gray-400">` + esc(r.t(locale, "ui.common.none")) + `</span></div>`)
		return b.String()
	}
	b.WriteString(`<div class="flex flex-wrap gap-1.5">`)
	for _, p := range n.Permissions {
		label := r.txt(locale, p.Label)
		if label == "" {
			label = p.Permission
		}
		tone := p.Tone
		if tone == "" {
			switch {
			case p.Granted && p.Sensitive:
				tone = "warning"
			case p.Granted:
				tone = "success"
			default:
				tone = "gray"
			}
		}
		desc := r.txt(locale, p.Description)
		titleAttr := p.Permission
		if desc != "" {
			titleAttr += " — " + desc
		}
		b.WriteString(`<span title="` + escAttr(titleAttr) + `" class="` + escAttr(badgeClasses(tone, "light")) + `">`)
		if p.Sensitive {
			b.WriteString(iconSVG("shield", "size-3 mr-1 inline"))
		}
		b.WriteString(esc(label))
		b.WriteString(`</span>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

// renderChatWorkspace provides a compact TailAdmin-compatible view for Harness KindChatWorkspace nodes.
func (r *Renderer) renderChatWorkspace(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div class="rounded-2xl border border-gray-200 bg-white p-5 dark:border-gray-800 dark:bg-white/[0.03]">`)
	title := r.txt(locale, n.Title)
	if title == "" && n.ChatWorkspace != nil {
		title = n.ChatWorkspace.SessionTitle
	}
	if title != "" {
		b.WriteString(`<h4 class="mb-3 text-sm font-semibold text-gray-900 dark:text-white">` + esc(title) + `</h4>`)
	}
	if n.ChatWorkspace != nil && len(n.ChatWorkspace.Steps) > 0 {
		b.WriteString(r.renderChatTrajectory(locale, ui.Node{Kind: ui.KindChatTrajectory, Steps: n.ChatWorkspace.Steps}))
	} else {
		b.WriteString(`<p class="text-xs text-gray-400">` + esc(r.t(locale, "ui.common.none")) + `</p>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

// renderPublishPreview renders ui.KindPublishPreview as a structured social post preview card.
func (r *Renderer) renderPublishPreview(locale string, n ui.Node) string {
	spec := ui.PublishPreviewSpec{}
	if n.PublishPreview != nil {
		spec = *n.PublishPreview
	}
	var b strings.Builder
	b.WriteString(`<div class="rounded-2xl border border-gray-200 bg-white p-5 dark:border-gray-800 dark:bg-white/[0.03]">`)
	b.WriteString(`<div class="flex items-start justify-between gap-3">`)
	b.WriteString(`<div class="min-w-0">`)
	if !n.Title.IsZero() {
		b.WriteString(`<div class="mb-1 text-[11px] font-semibold uppercase tracking-wide text-gray-400">` + esc(r.txt(locale, n.Title)) + `</div>`)
	}
	name := spec.AccountName
	if name == "" {
		name = spec.Platform
	}
	if name != "" {
		b.WriteString(`<div class="flex flex-wrap items-center gap-2"><span class="text-sm font-semibold text-gray-900 dark:text-white">` + esc(name) + `</span>`)
		if spec.Handle != "" {
			b.WriteString(`<span class="font-mono text-xs text-gray-500 dark:text-gray-400">` + esc(spec.Handle) + `</span>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)
	b.WriteString(`<div class="flex shrink-0 flex-wrap items-center gap-1.5">`)
	if spec.Platform != "" {
		b.WriteString(`<span class="` + escAttr(badgeClasses("brand", "light")) + `">` + esc(spec.Platform) + `</span>`)
	}
	if spec.Visibility != "" {
		b.WriteString(`<span class="` + escAttr(badgeClasses("info", "light")) + `">` + esc(spec.Visibility) + `</span>`)
	}
	b.WriteString(`</div></div>`)

	if spec.Title != "" {
		b.WriteString(`<h4 class="mt-3 text-base font-semibold text-gray-900 dark:text-white">` + esc(spec.Title) + `</h4>`)
	}
	if spec.Body != "" {
		b.WriteString(`<p class="mt-2 whitespace-pre-wrap text-sm leading-relaxed text-gray-700 dark:text-gray-300">` + esc(spec.Body) + `</p>`)
	} else {
		b.WriteString(`<p class="mt-2 text-xs italic text-gray-400">` + esc(r.t(locale, "ui.common.none")) + `</p>`)
	}

	if len(spec.MediaURLs) > 0 {
		b.WriteString(`<div class="mt-3 grid grid-cols-2 gap-2">`)
		for _, u := range spec.MediaURLs {
			if strings.TrimSpace(u) == "" {
				continue
			}
			b.WriteString(`<div class="overflow-hidden rounded-xl border border-gray-200 bg-gray-50 p-2 dark:border-gray-700 dark:bg-gray-900"><a href="` + escAttr(u) + `" target="_blank" rel="noopener noreferrer" class="block truncate font-mono text-xs text-brand-600 dark:text-brand-400">` + esc(u) + `</a></div>`)
		}
		b.WriteString(`</div>`)
	}

	if len(spec.Tags) > 0 {
		b.WriteString(`<div class="mt-3 flex flex-wrap gap-1.5">`)
		for _, tag := range spec.Tags {
			if strings.TrimSpace(tag) == "" {
				continue
			}
			t := tag
			if !strings.HasPrefix(t, "#") {
				t = "#" + t
			}
			b.WriteString(`<span class="` + escAttr(badgeClasses("gray", "light")) + `">` + esc(t) + `</span>`)
		}
		b.WriteString(`</div>`)
	}

	if len(spec.ExtrasSummary) > 0 {
		keys := make([]string, 0, len(spec.ExtrasSummary))
		for k := range spec.ExtrasSummary {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		b.WriteString(`<dl class="mt-3 grid grid-cols-1 gap-1.5 rounded-xl border border-gray-100 bg-gray-50/70 p-3 text-xs sm:grid-cols-2 dark:border-gray-800 dark:bg-gray-900/50">`)
		for _, k := range keys {
			b.WriteString(`<div class="flex items-center justify-between gap-2"><dt class="font-mono text-gray-500 dark:text-gray-400">` + esc(k) + `</dt><dd class="truncate font-medium text-gray-800 dark:text-gray-200">` + esc(spec.ExtrasSummary[k]) + `</dd></div>`)
		}
		b.WriteString(`</dl>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}
