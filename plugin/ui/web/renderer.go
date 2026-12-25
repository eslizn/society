package web

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/ui"
)

// Renderer compiles ui.Node AST trees into authentic TailAdmin v4 + Alpine.js v3 + HTMX 2 HTML.
type Renderer struct {
	catalog  *i18n.Catalog
	registry *ui.Registry
	seq      atomic.Uint64
}

// NewRenderer creates a Renderer bound to catalog and registry.
func NewRenderer(catalog *i18n.Catalog, registry *ui.Registry) *Renderer {
	return &Renderer{
		catalog:  catalog,
		registry: registry,
	}
}

func (r *Renderer) nextID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, r.seq.Add(1))
}

func (r *Renderer) txt(locale string, t i18n.Text) string {
	return t.Resolve(r.catalog, locale)
}

func (r *Renderer) t(locale, key string, args ...any) string {
	var m map[string]any
	if len(args) >= 2 {
		m = make(map[string]any, len(args)/2)
		for i := 0; i+1 < len(args); i += 2 {
			m[fmt.Sprint(args[i])] = args[i+1]
		}
	}
	return r.catalog.T(locale, key, m)
}

// RenderNode renders n for locale as HTML.
func (r *Renderer) RenderNode(locale string, n ui.Node) string {
	switch n.Kind {
	case ui.KindGrid:
		return r.renderGrid(locale, n)
	case ui.KindCol:
		return r.renderCol(locale, n)
	case ui.KindStack:
		return r.renderStack(locale, n)
	case ui.KindCard:
		return r.renderCard(locale, n)
	case ui.KindTabs:
		return r.renderTabs(locale, n)
	case ui.KindAccordion:
		return r.renderAccordion(locale, n)
	case ui.KindBreadcrumb:
		return r.renderBreadcrumb(locale, n)
	case ui.KindPagination:
		return r.renderPagination(locale, n)
	case ui.KindStepper:
		return r.renderStepper(locale, n)
	case ui.KindLink:
		return r.renderLink(locale, n)
	case ui.KindEmptyState:
		return r.renderEmptyState(locale, n)
	case ui.KindDivider:
		return r.renderDivider(locale, n)
	case ui.KindStatMetric:
		return r.renderStatMetric(locale, n)
	case ui.KindBadge:
		return r.renderBadge(locale, n)
	case ui.KindAlert:
		return r.renderAlert(locale, n)
	case ui.KindRibbon:
		return r.renderRibbon(locale, n)
	case ui.KindNotification:
		return r.renderNotification(locale, n)
	case ui.KindSpinner:
		return r.renderSpinner(locale, n)
	case ui.KindSkeleton:
		return r.renderSkeleton(n)
	case ui.KindAvatar:
		return r.renderAvatar(n)
	case ui.KindAvatarGroup:
		return r.renderAvatarGroup(n)
	case ui.KindProgress:
		return r.renderProgress(locale, n)
	case ui.KindDescriptions:
		return r.renderDescriptions(locale, n)
	case ui.KindTable:
		return r.renderTable(locale, n)
	case ui.KindDataTable:
		return r.renderDataTable(locale, n)
	case ui.KindList:
		return r.renderList(locale, n)
	case ui.KindLineChart:
		return r.renderLineChart(locale, n)
	case ui.KindBarChart:
		return r.renderBarChart(locale, n)
	case ui.KindPieChart:
		return r.renderPieChart(locale, n)
	case ui.KindRadialChart:
		return r.renderRadialChart(locale, n)
	case ui.KindRadarChart:
		return r.renderRadarChart(locale, n)
	case ui.KindButton:
		return r.renderButton(locale, n)
	case ui.KindButtonGroup:
		return r.renderButtonGroup(locale, n)
	case ui.KindForm:
		return r.renderForm(locale, n)
	case ui.KindInput:
		return r.renderInput(locale, n)
	case ui.KindInputGroup:
		return r.renderInputGroup(locale, n)
	case ui.KindSelect:
		return r.renderSelect(locale, n)
	case ui.KindMultiSelect:
		return r.renderMultiSelect(locale, n)
	case ui.KindTextarea:
		return r.renderTextarea(locale, n)
	case ui.KindToggle:
		return r.renderToggle(locale, n)
	case ui.KindCheckbox:
		return r.renderCheckbox(locale, n)
	case ui.KindRadioGroup:
		return r.renderRadioGroup(locale, n)
	case ui.KindDatePicker:
		return r.renderDatePicker(locale, n)
	case ui.KindFileInput:
		return r.renderFileInput(locale, n)
	case ui.KindDropzone:
		return r.renderDropzone(locale, n)
	case ui.KindSlider:
		return r.renderSlider(locale, n)
	case ui.KindOTPInput:
		return r.renderOTPInput(locale, n)
	case ui.KindCopyBox:
		return r.renderCopyBox(locale, n)
	case ui.KindModal:
		return r.renderModal(locale, n, false)
	case ui.KindDrawer:
		return r.renderDrawer(locale, n, false)
	case ui.KindDropdown:
		return r.renderDropdown(locale, n)
	case ui.KindTooltip:
		return r.renderTooltip(locale, n)
	case ui.KindPopover:
		return r.renderPopover(locale, n)
	case ui.KindCarousel:
		return r.renderCarousel(locale, n)
	case ui.KindImageGrid:
		return r.renderImageGrid(locale, n)
	case ui.KindVideo:
		return r.renderVideo(locale, n)
	case ui.KindCountdown:
		return r.renderCountdown(locale, n)
	case ui.KindCalendar:
		return r.renderCalendar(locale, n)
	case ui.KindPricing:
		return r.renderPricing(locale, n)
	case ui.KindIntegrationCard:
		return r.renderIntegrationCard(locale, n)
	case ui.KindFileCard:
		return r.renderFileCard(locale, n)
	case ui.KindProfileCard:
		return r.renderProfileCard(locale, n)
	case ui.KindInvoice:
		return r.renderInvoice(locale, n)
	case ui.KindChatWorkspace:
		return r.renderChatWorkspace(locale, n)
	case ui.KindChatTrajectory:
		return r.renderChatTrajectory(locale, n)
	case ui.KindKanban:
		return r.renderKanban(locale, n)
	case ui.KindTimeline:
		return r.renderTimeline(locale, n)
	case ui.KindCodeBlock:
		return r.renderCodeBlock(locale, n)
	case ui.KindDiffViewer:
		return r.renderDiffViewer(locale, n)
	case ui.KindDAGGraph:
		return r.renderDAGGraph(locale, n)
	case ui.KindHTMLFragment:
		return n.HTML
	case ui.KindSandboxIsland:
		return r.renderSandboxIsland(locale, n)
	case ui.KindCapabilityMatrix:
		return r.renderCapabilityMatrix(locale, n)
	case ui.KindQRAuth:
		return r.renderQRAuth(locale, n)
	case ui.KindActivityFeed:
		return r.renderActivityFeed(locale, n)
	case ui.KindPermissionBadges:
		return r.renderPermissionBadges(locale, n)
	case ui.KindPublishPreview:
		return r.renderPublishPreview(locale, n)
	default:
		return ""
	}
}

func (r *Renderer) renderChildren(locale string, nodes []ui.Node) string {
	var b strings.Builder
	for _, child := range nodes {
		b.WriteString(r.RenderNode(locale, child))
	}
	return b.String()
}

func gridColsClass(cols int) string {
	switch cols {
	case 1:
		return "grid-cols-1"
	case 2:
		return "grid-cols-1 md:grid-cols-2"
	case 3:
		return "grid-cols-1 md:grid-cols-2 xl:grid-cols-3"
	case 4:
		return "grid-cols-1 sm:grid-cols-2 xl:grid-cols-4"
	case 6:
		return "grid-cols-2 md:grid-cols-3 xl:grid-cols-6"
	default:
		return "grid-cols-12"
	}
}

func colSpanClass(span, lgSpan, xlSpan int) string {
	var parts []string
	if span >= 1 && span <= 12 {
		parts = append(parts, "col-span-"+strconv.Itoa(span))
	} else {
		parts = append(parts, "col-span-12")
	}
	if lgSpan >= 1 && lgSpan <= 12 {
		parts = append(parts, "lg:col-span-"+strconv.Itoa(lgSpan))
	}
	if xlSpan >= 1 && xlSpan <= 12 {
		parts = append(parts, "xl:col-span-"+strconv.Itoa(xlSpan))
	}
	return strings.Join(parts, " ")
}

func gapClass(gap int) string {
	switch gap {
	case 1, 2, 3, 4, 5, 6, 8:
		return "gap-" + strconv.Itoa(gap)
	default:
		return "gap-5"
	}
}

func (r *Renderer) renderGrid(locale string, n ui.Node) string {
	cls := "grid " + gridColsClass(n.Cols) + " " + gapClass(n.Gap)
	if n.Class != "" {
		cls += " " + n.Class
	}
	return `<div class="` + escAttr(cls) + `">` + r.renderChildren(locale, n.Children) + `</div>`
}

func (r *Renderer) renderCol(locale string, n ui.Node) string {
	cls := colSpanClass(n.Span, n.LgSpan, n.XlSpan)
	if n.Class != "" {
		cls += " " + n.Class
	}
	return `<div class="` + escAttr(cls) + `">` + r.renderChildren(locale, n.Children) + `</div>`
}

func (r *Renderer) renderStack(locale string, n ui.Node) string {
	dir := "flex-col"
	if n.Direction == "row" {
		dir = "flex-row flex-wrap items-center"
	}
	cls := "flex " + dir + " " + gapClass(n.Gap)
	if n.Align != "" {
		cls += " " + n.Align
	}
	if n.Class != "" {
		cls += " " + n.Class
	}
	return `<div class="` + escAttr(cls) + `">` + r.renderChildren(locale, n.Children) + `</div>`
}

func (r *Renderer) renderCard(locale string, n ui.Node) string {
	var b strings.Builder
	cls := "rounded-2xl border border-gray-200 bg-white dark:border-gray-800 dark:bg-white/[0.03]"
	if n.Ribbon != nil {
		cls += " relative overflow-hidden"
	}
	if n.Class != "" {
		cls += " " + n.Class
	}
	b.WriteString(`<section class="` + escAttr(cls) + `">`)
	if n.Ribbon != nil {
		b.WriteString(r.renderRibbonBadge(locale, n.Ribbon))
	}
	hasHeader := !n.Title.IsZero() || !n.Subtitle.IsZero() || n.Badge != nil || len(n.Actions) > 0
	if hasHeader {
		b.WriteString(`<div class="flex flex-wrap items-center justify-between gap-3 border-b border-gray-100 px-5 py-4 sm:px-6 dark:border-gray-800">`)
		b.WriteString(`<div class="min-w-0">`)
		b.WriteString(`<div class="flex flex-wrap items-center gap-2.5">`)
		if !n.Title.IsZero() {
			b.WriteString(`<h3 class="text-base font-medium text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h3>`)
		}
		if n.Badge != nil {
			b.WriteString(r.RenderNode(locale, *n.Badge))
		}
		b.WriteString(`</div>`)
		if !n.Subtitle.IsZero() {
			b.WriteString(`<p class="mt-1 text-sm text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Subtitle)) + `</p>`)
		}
		b.WriteString(`</div>`)
		if len(n.Actions) > 0 {
			b.WriteString(`<div class="flex flex-wrap items-center gap-2">`)
			b.WriteString(r.renderChildren(locale, n.Actions))
			b.WriteString(`</div>`)
		}
		b.WriteString(`</div>`)
	}
	if len(n.Body) > 0 || len(n.Children) > 0 {
		pad := "p-5 sm:p-6"
		if n.NoPadding {
			pad = ""
		}
		b.WriteString(`<div class="` + pad + `">`)
		b.WriteString(r.renderChildren(locale, n.Body))
		b.WriteString(r.renderChildren(locale, n.Children))
		b.WriteString(`</div>`)
	}
	if len(n.Footer) > 0 {
		b.WriteString(`<div class="flex flex-wrap items-center justify-end gap-2 border-t border-gray-100 px-5 py-3.5 sm:px-6 dark:border-gray-800">`)
		b.WriteString(r.renderChildren(locale, n.Footer))
		b.WriteString(`</div>`)
	}
	b.WriteString(`</section>`)
	return b.String()
}

func (r *Renderer) renderTabs(locale string, n ui.Node) string {
	if len(n.Tabs) == 0 {
		return ""
	}
	initial := n.Tabs[0].ID
	var b strings.Builder
	if n.Variant == "vertical" {
		b.WriteString(`<div x-data="{ activeTab: '` + escJS(initial) + `' }" class="flex flex-col gap-5 md:flex-row">`)
		b.WriteString(`<div class="flex shrink-0 flex-row gap-1 overflow-x-auto md:w-52 md:flex-col">`)
		for _, tab := range n.Tabs {
			id := escJS(tab.ID)
			b.WriteString(`<button type="button" @click="activeTab = '` + id + `'" :class="activeTab === '` + id + `' ? 'bg-brand-50 text-brand-600 dark:bg-brand-500/15 dark:text-brand-400' : 'text-gray-600 hover:bg-gray-100 dark:text-gray-400 dark:hover:bg-white/5'" class="inline-flex items-center gap-2 whitespace-nowrap rounded-lg px-3.5 py-2.5 text-left text-sm font-medium transition">`)
			if tab.Icon != "" {
				b.WriteString(iconSVG(tab.Icon, "size-4 shrink-0"))
			}
			b.WriteString(`<span>` + esc(r.txt(locale, tab.Label)) + `</span></button>`)
		}
		b.WriteString(`</div><div class="min-w-0 flex-1">`)
		for _, tab := range n.Tabs {
			b.WriteString(`<div x-show="activeTab === '` + escJS(tab.ID) + `'" x-cloak>` + r.renderChildren(locale, tab.Content) + `</div>`)
		}
		b.WriteString(`</div></div>`)
		return b.String()
	}
	if n.Variant == "underline" {
		b.WriteString(`<div x-data="{ activeTab: '` + escJS(initial) + `' }" class="space-y-5">`)
		b.WriteString(`<div class="no-scrollbar flex items-center gap-1 overflow-x-auto border-b border-gray-200 dark:border-gray-800">`)
		for _, tab := range n.Tabs {
			id := escJS(tab.ID)
			b.WriteString(`<button type="button" @click="activeTab = '` + id + `'" :class="activeTab === '` + id + `' ? 'border-brand-500 text-brand-600 dark:text-brand-400' : 'border-transparent text-gray-500 hover:text-gray-800 dark:text-gray-400 dark:hover:text-gray-200'" class="inline-flex items-center gap-2 whitespace-nowrap border-b-2 px-4 py-3 text-sm font-medium transition">`)
			if tab.Icon != "" {
				b.WriteString(iconSVG(tab.Icon, "size-4 shrink-0"))
			}
			b.WriteString(`<span>` + esc(r.txt(locale, tab.Label)) + `</span>`)
			if tab.Badge != "" {
				b.WriteString(`<span class="rounded-full bg-brand-50 px-2 py-0.5 text-xs font-medium text-brand-600 dark:bg-brand-500/15 dark:text-brand-400">` + esc(tab.Badge) + `</span>`)
			}
			b.WriteString(`</button>`)
		}
		b.WriteString(`</div>`)
		for _, tab := range n.Tabs {
			b.WriteString(`<div x-show="activeTab === '` + escJS(tab.ID) + `'" x-cloak>` + r.renderChildren(locale, tab.Content) + `</div>`)
		}
		b.WriteString(`</div>`)
		return b.String()
	}

	b.WriteString(`<div x-data="{ activeTab: '` + escJS(initial) + `' }" class="space-y-4">`)
	b.WriteString(`<div class="inline-flex flex-wrap items-center gap-1 rounded-xl border border-gray-200 bg-gray-100/80 p-1 dark:border-gray-800 dark:bg-gray-900">`)
	for _, tab := range n.Tabs {
		id := escJS(tab.ID)
		b.WriteString(`<button type="button" @click="activeTab = '` + id + `'" :class="activeTab === '` + id + `' ? 'bg-white text-gray-900 shadow-theme-xs dark:bg-gray-800 dark:text-white' : 'text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200'" class="inline-flex items-center gap-2 rounded-lg px-3.5 py-2 text-sm font-medium transition-all">`)
		if tab.Icon != "" {
			b.WriteString(iconSVG(tab.Icon, "size-4 shrink-0"))
		}
		b.WriteString(`<span>` + esc(r.txt(locale, tab.Label)) + `</span>`)
		if tab.Badge != "" {
			b.WriteString(`<span class="rounded-full bg-brand-50 px-2 py-0.5 text-xs font-medium text-brand-600 dark:bg-brand-500/15 dark:text-brand-400">` + esc(tab.Badge) + `</span>`)
		}
		b.WriteString(`</button>`)
	}
	b.WriteString(`</div>`)
	for _, tab := range n.Tabs {
		b.WriteString(`<div x-show="activeTab === '` + escJS(tab.ID) + `'" x-cloak>`)
		b.WriteString(r.renderChildren(locale, tab.Content))
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderAccordion(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div class="divide-y divide-gray-200 rounded-2xl border border-gray-200 bg-white dark:divide-gray-800 dark:border-gray-800 dark:bg-white/[0.03]">`)
	for _, item := range n.Accordions {
		openVal := "false"
		if item.Open {
			openVal = "true"
		}
		b.WriteString(`<div x-data="{ open: ` + openVal + ` }">`)
		b.WriteString(`<button type="button" @click="open = !open" class="flex w-full items-center justify-between gap-3 px-5 py-4 text-left text-sm font-medium text-gray-800 transition hover:bg-gray-50 dark:text-white/90 dark:hover:bg-white/[0.02]">`)
		b.WriteString(`<span>` + esc(r.txt(locale, item.Title)) + `</span>`)
		b.WriteString(`<span :class="open ? 'rotate-180' : ''" class="text-gray-400 transition-transform duration-200">` + iconSVG("chevron-down", "size-4") + `</span>`)
		b.WriteString(`</button>`)
		b.WriteString(`<div x-show="open" x-collapse x-cloak class="px-5 pb-4 text-sm text-gray-600 dark:text-gray-300">`)
		b.WriteString(r.renderChildren(locale, item.Content))
		b.WriteString(`</div></div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderBreadcrumb(locale string, n ui.Node) string {
	sep := iconSVG("chevron-right", "size-3.5 text-gray-400")
	if n.Variant == "slash" {
		sep = `<span class="text-gray-400">/</span>`
	} else if n.Variant == "dot" {
		sep = `<span class="size-1 rounded-full bg-gray-400"></span>`
	}
	var b strings.Builder
	b.WriteString(`<nav aria-label="breadcrumb"><ol class="flex flex-wrap items-center gap-1.5 text-sm">`)
	for i, item := range n.Breadcrumbs {
		last := i == len(n.Breadcrumbs)-1
		if !last && item.Href != "" {
			b.WriteString(`<li><a href="` + escAttr(item.Href) + `" class="inline-flex items-center gap-1.5 text-gray-500 hover:text-gray-800 dark:text-gray-400 dark:hover:text-white">` + esc(r.txt(locale, item.Label)) + sep + `</a></li>`)
		} else {
			b.WriteString(`<li class="font-medium text-gray-800 dark:text-white/90">` + esc(r.txt(locale, item.Label)) + `</li>`)
		}
	}
	b.WriteString(`</ol></nav>`)
	return b.String()
}

func (r *Renderer) renderEmptyState(locale string, n ui.Node) string {
	icon := n.Icon
	if icon == "" {
		icon = "layers"
	}
	var b strings.Builder
	b.WriteString(`<div class="flex flex-col items-center justify-center rounded-2xl border border-dashed border-gray-300 bg-gray-50/50 px-6 py-12 text-center dark:border-gray-700 dark:bg-white/[0.02]">`)
	b.WriteString(`<div class="mb-4 flex size-12 items-center justify-center rounded-xl bg-brand-50 text-brand-500 dark:bg-brand-500/15 dark:text-brand-400">` + iconSVG(icon, "size-6") + `</div>`)
	if !n.Title.IsZero() {
		b.WriteString(`<h4 class="text-base font-medium text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h4>`)
	}
	if !n.Description.IsZero() {
		b.WriteString(`<p class="mt-1.5 max-w-md text-sm text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Description)) + `</p>`)
	}
	if len(n.Actions) > 0 {
		b.WriteString(`<div class="mt-5 flex flex-wrap justify-center gap-2.5">` + r.renderChildren(locale, n.Actions) + `</div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderDivider(locale string, n ui.Node) string {
	if n.Label.IsZero() {
		return `<hr class="my-4 border-gray-200 dark:border-gray-800">`
	}
	return `<div class="my-5 flex items-center gap-3"><div class="h-px flex-1 bg-gray-200 dark:bg-gray-800"></div><span class="text-xs font-medium tracking-wide text-gray-400 uppercase">` + esc(r.txt(locale, n.Label)) + `</span><div class="h-px flex-1 bg-gray-200 dark:bg-gray-800"></div></div>`
}

func (r *Renderer) renderStatMetric(locale string, n ui.Node) string {
	icon := n.Icon
	if icon == "" {
		icon = "cpu"
	}
	trendCls := "bg-gray-100 text-gray-600 dark:bg-white/5 dark:text-gray-300"
	trendIcon := ""
	switch n.TrendDir {
	case "up":
		trendCls = "bg-green-50 text-green-600 dark:bg-green-500/15 dark:text-green-400"
		trendIcon = iconSVG("trend-up", "size-3.5")
	case "down":
		trendCls = "bg-red-50 text-red-600 dark:bg-red-500/15 dark:text-red-400"
		trendIcon = iconSVG("trend-down", "size-3.5")
	}
	var b strings.Builder
	b.WriteString(`<div class="rounded-2xl border border-gray-200 bg-white p-5 transition hover:border-gray-300 md:p-6 dark:border-gray-800 dark:bg-white/[0.03] dark:hover:border-gray-700">`)
	b.WriteString(`<div class="flex h-12 w-12 items-center justify-center rounded-xl bg-gray-100 text-gray-700 dark:bg-gray-800 dark:text-gray-200">` + iconSVG(icon, "size-5") + `</div>`)
	b.WriteString(`<div class="mt-5 flex items-end justify-between gap-3">`)
	b.WriteString(`<div class="min-w-0">`)
	b.WriteString(`<span class="block text-sm text-gray-500 break-words dark:text-gray-400">` + esc(r.txt(locale, n.Label)) + `</span>`)
	b.WriteString(`<h4 class="mt-1.5 text-2xl font-bold tracking-tight text-gray-800 dark:text-white/90">` + esc(n.Value) + `</h4>`)
	if !n.Hint.IsZero() {
		b.WriteString(`<p class="mt-1 text-xs text-gray-400 dark:text-gray-500">` + esc(r.txt(locale, n.Hint)) + `</p>`)
	}
	b.WriteString(`</div>`)
	if n.Trend != "" {
		b.WriteString(`<span class="inline-flex shrink-0 items-center gap-1 rounded-full px-2.5 py-0.5 text-xs font-medium ` + trendCls + `">` + trendIcon + esc(n.Trend) + `</span>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func badgeClasses(tone, style string) string {
	if tone == "" {
		tone = "brand"
	}
	if style == "" {
		style = "light"
	}
	switch style {
	case "solid":
		switch tone {
		case "success":
			return "bg-green-500 text-white"
		case "error":
			return "bg-red-500 text-white"
		case "warning":
			return "bg-amber-500 text-white"
		case "info":
			return "bg-sky-500 text-white"
		case "gray":
			return "bg-gray-700 text-white dark:bg-gray-600"
		default:
			return "bg-brand-500 text-white"
		}
	case "ghost":
		switch tone {
		case "success":
			return "border border-green-300 text-green-600 dark:border-green-500/40 dark:text-green-400"
		case "error":
			return "border border-red-300 text-red-600 dark:border-red-500/40 dark:text-red-400"
		case "warning":
			return "border border-amber-300 text-amber-600 dark:border-amber-500/40 dark:text-amber-400"
		case "info":
			return "border border-sky-300 text-sky-600 dark:border-sky-500/40 dark:text-sky-400"
		case "gray":
			return "border border-gray-300 text-gray-600 dark:border-gray-700 dark:text-gray-300"
		default:
			return "border border-brand-300 text-brand-600 dark:border-brand-500/40 dark:text-brand-400"
		}
	default: // light
		switch tone {
		case "success":
			return "bg-green-50 text-green-600 dark:bg-green-500/15 dark:text-green-400"
		case "error":
			return "bg-red-50 text-red-600 dark:bg-red-500/15 dark:text-red-400"
		case "warning":
			return "bg-amber-50 text-amber-600 dark:bg-amber-500/15 dark:text-amber-400"
		case "info":
			return "bg-sky-50 text-sky-600 dark:bg-sky-500/15 dark:text-sky-400"
		case "gray":
			return "bg-gray-100 text-gray-700 dark:bg-white/10 dark:text-gray-300"
		default:
			return "bg-brand-50 text-brand-500 dark:bg-brand-500/15 dark:text-brand-400"
		}
	}
}

func (r *Renderer) renderBadge(locale string, n ui.Node) string {
	text := r.txt(locale, n.Label)
	if text == "" {
		text = n.Value
	}
	lead, trail := "", ""
	if n.Icon != "" {
		lead = iconSVG(n.Icon, "size-3 shrink-0")
	}
	if n.TrailingIcon != "" {
		trail = iconSVG(n.TrailingIcon, "size-3 shrink-0")
	}
	cls := "inline-flex h-6 w-fit shrink-0 items-center justify-center gap-1 rounded-lg px-2.5 py-0.5 text-xs font-medium whitespace-nowrap " + badgeClasses(n.Tone, n.Style)
	return `<span class="` + escAttr(cls) + `">` + lead + esc(text) + trail + `</span>`
}

func (r *Renderer) renderAlert(locale string, n ui.Node) string {
	boxCls := "border-gray-200 bg-gray-50 dark:border-gray-700 dark:bg-white/[0.03]"
	iconCls := "text-gray-500 dark:text-gray-400"
	ic := "info"
	switch n.Tone {
	case "success":
		boxCls = "border-green-500/60 bg-green-50 dark:border-green-500/30 dark:bg-green-500/10"
		iconCls = "text-green-600 dark:text-green-400"
		ic = "check"
	case "warning":
		boxCls = "border-amber-500/60 bg-amber-50 dark:border-amber-500/30 dark:bg-amber-500/10"
		iconCls = "text-amber-600 dark:text-amber-400"
		ic = "warning"
	case "error":
		boxCls = "border-red-500/60 bg-red-50 dark:border-red-500/30 dark:bg-red-500/10"
		iconCls = "text-red-600 dark:text-red-400"
		ic = "error"
	case "info":
		boxCls = "border-sky-500/60 bg-sky-50 dark:border-sky-500/30 dark:bg-sky-500/10"
		iconCls = "text-sky-600 dark:text-sky-400"
		ic = "info"
	}
	var b strings.Builder
	dismissOpen := ""
	if n.Dismissible {
		dismissOpen = ` x-data="{ show: true }" x-show="show"`
	}
	b.WriteString(`<div` + dismissOpen + ` class="rounded-xl border p-4 text-sm text-gray-700 dark:text-gray-300 ` + boxCls + `"><div class="flex items-start gap-3">`)
	b.WriteString(`<div class="mt-0.5 shrink-0 ` + iconCls + `">` + iconSVG(ic, "size-5") + `</div><div class="min-w-0 flex-1">`)
	if !n.Title.IsZero() {
		b.WriteString(`<h4 class="text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h4>`)
	}
	if !n.Message.IsZero() {
		b.WriteString(`<p class="mt-1 text-sm text-gray-600 dark:text-gray-300">` + esc(r.txt(locale, n.Message)) + `</p>`)
	}
	if !n.LinkText.IsZero() && n.LinkHref != "" {
		b.WriteString(`<a href="` + escAttr(n.LinkHref) + `" class="mt-2 inline-block text-xs font-medium text-brand-600 underline hover:text-brand-700 dark:text-brand-400">` + esc(r.txt(locale, n.LinkText)) + `</a>`)
	}
	b.WriteString(`</div>`)
	if n.Dismissible {
		b.WriteString(`<button type="button" @click="show = false" class="shrink-0 rounded-lg p-1 text-gray-400 hover:bg-black/5 hover:text-gray-700 dark:hover:bg-white/10" aria-label="Dismiss">` + iconSVG("close", "size-4") + `</button>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func avatarBg(tone string) string {
	switch tone {
	case "success":
		return "bg-green-100 text-green-700 dark:bg-green-500/20 dark:text-green-300"
	case "warning":
		return "bg-amber-100 text-amber-700 dark:bg-amber-500/20 dark:text-amber-300"
	case "error":
		return "bg-red-100 text-red-700 dark:bg-red-500/20 dark:text-red-300"
	case "info":
		return "bg-sky-100 text-sky-700 dark:bg-sky-500/20 dark:text-sky-300"
	case "gray":
		return "bg-gray-200 text-gray-700 dark:bg-gray-700 dark:text-gray-200"
	default:
		return "bg-brand-100 text-brand-700 dark:bg-brand-500/20 dark:text-brand-300"
	}
}

func (r *Renderer) renderAvatarSpec(a ui.AvatarSpec, size string) string {
	sz := "size-10 text-xs"
	dot := "size-2.5"
	switch size {
	case "sm":
		sz = "size-8 text-[11px]"
		dot = "size-2"
	case "lg":
		sz = "size-12 text-sm"
		dot = "size-3"
	}
	initials := a.Initials
	if initials == "" && a.Name != "" {
		runes := []rune(a.Name)
		if len(runes) >= 2 {
			initials = strings.ToUpper(string(runes[:2]))
		} else {
			initials = strings.ToUpper(string(runes))
		}
	}
	inner := `<span class="flex h-full w-full items-center justify-center rounded-full font-semibold ` + avatarBg(a.Tone) + `">` + esc(initials) + `</span>`
	if a.Src != "" {
		inner = `<img src="` + escAttr(a.Src) + `" alt="` + escAttr(a.Name) + `" class="h-full w-full rounded-full object-cover">`
	}
	statusDot := ""
	switch a.Status {
	case "online":
		statusDot = `<span class="absolute right-0 bottom-0 block rounded-full bg-green-500 ring-2 ring-white dark:ring-gray-900 ` + dot + `"></span>`
	case "busy":
		statusDot = `<span class="absolute right-0 bottom-0 block rounded-full bg-amber-500 ring-2 ring-white dark:ring-gray-900 ` + dot + `"></span>`
	case "offline":
		statusDot = `<span class="absolute right-0 bottom-0 block rounded-full bg-gray-400 ring-2 ring-white dark:ring-gray-900 ` + dot + `"></span>`
	}
	return `<span class="relative inline-flex shrink-0 rounded-full ` + sz + `" title="` + escAttr(a.Name) + `">` + inner + statusDot + `</span>`
}

func (r *Renderer) renderAvatar(n ui.Node) string {
	return r.renderAvatarSpec(ui.AvatarSpec{Name: n.Name, Initials: n.Initials, Src: n.Src, Status: n.Status, Tone: n.Tone}, n.Size)
}

func (r *Renderer) renderAvatarGroup(n ui.Node) string {
	maxShow := n.Max
	if maxShow <= 0 || maxShow > len(n.Avatars) {
		maxShow = len(n.Avatars)
	}
	var b strings.Builder
	b.WriteString(`<div class="flex -space-x-2">`)
	for i := 0; i < maxShow; i++ {
		b.WriteString(`<span class="inline-flex rounded-full ring-2 ring-white dark:ring-gray-900">` + r.renderAvatarSpec(n.Avatars[i], "sm") + `</span>`)
	}
	if len(n.Avatars) > maxShow {
		b.WriteString(`<span class="inline-flex size-8 items-center justify-center rounded-full bg-gray-100 text-xs font-medium text-gray-600 ring-2 ring-white dark:bg-gray-800 dark:text-gray-300 dark:ring-gray-900">+` + strconv.Itoa(len(n.Avatars)-maxShow) + `</span>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderProgress(locale string, n ui.Node) string {
	barCls := "bg-brand-500"
	switch n.Tone {
	case "success":
		barCls = "bg-green-500"
	case "warning":
		barCls = "bg-amber-500"
	case "error":
		barCls = "bg-red-500"
	case "info":
		barCls = "bg-sky-500"
	}
	pct := max(0, min(100, n.Percent))
	if n.Variant == "inside" {
		return `<div class="space-y-1.5">
			<div class="text-sm font-medium text-gray-700 dark:text-gray-200">` + esc(r.txt(locale, n.Label)) + `</div>
			<div class="h-5 w-full overflow-hidden rounded-full bg-gray-100 dark:bg-gray-800">
				<div class="flex h-full items-center justify-center rounded-full text-[11px] font-semibold text-white transition-all duration-300 ` + barCls + `" style="width: ` + strconv.Itoa(max(12, pct)) + `%">` + strconv.Itoa(pct) + `%</div>
			</div>
		</div>`
	}
	stripeStyle := ""
	if n.Variant == "striped" {
		stripeStyle = `;background-image:linear-gradient(45deg,rgba(255,255,255,.2) 25%,transparent 25%,transparent 50%,rgba(255,255,255,.2) 50%,rgba(255,255,255,.2) 75%,transparent 75%,transparent);background-size:1rem 1rem`
	}
	return `<div class="space-y-1.5">
		<div class="flex items-center justify-between gap-2 text-sm">
			<span class="font-medium text-gray-700 dark:text-gray-200">` + esc(r.txt(locale, n.Label)) + `</span>
			<span class="text-xs font-medium text-gray-500 dark:text-gray-400">` + esc(n.CurrentText) + ` (` + strconv.Itoa(pct) + `%)</span>
		</div>
		<div class="h-2.5 w-full overflow-hidden rounded-full bg-gray-100 dark:bg-gray-800">
			<div class="h-full rounded-full transition-all duration-300 ` + barCls + `" style="width: ` + strconv.Itoa(pct) + `%` + stripeStyle + `"></div>
		</div>
	</div>`
}

func (r *Renderer) renderDescriptions(locale string, n ui.Node) string {
	cols := n.Cols
	if cols <= 0 {
		cols = 2
	}
	var b strings.Builder
	b.WriteString(`<dl class="grid ` + gridColsClass(cols) + ` gap-4">`)
	for _, it := range n.DescItems {
		b.WriteString(`<div class="min-w-0 rounded-xl border border-gray-100 bg-gray-50/70 px-4 py-3 dark:border-gray-800 dark:bg-white/[0.02]">`)
		b.WriteString(`<dt class="text-xs font-medium text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, it.Label)) + `</dt>`)
		if it.Node != nil {
			b.WriteString(`<dd class="mt-1 min-w-0">` + r.RenderNode(locale, *it.Node) + `</dd>`)
		} else {
			b.WriteString(`<dd class="mt-1 text-sm font-medium break-all text-gray-800 dark:text-white/90">` + esc(it.Value) + `</dd>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</dl>`)
	return b.String()
}

func (r *Renderer) renderTable(locale string, n ui.Node) string {
	var b strings.Builder
	if n.Searchable {
		b.WriteString(`<div x-data="{ q: '' }" class="overflow-hidden rounded-2xl border border-gray-200 bg-white dark:border-gray-800 dark:bg-white/[0.03]">`)
		b.WriteString(`<div class="flex flex-wrap items-center justify-between gap-3 border-b border-gray-100 px-5 py-4 dark:border-gray-800">`)
		if !n.Title.IsZero() {
			b.WriteString(`<h3 class="text-base font-medium text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h3>`)
		} else {
			b.WriteString(`<div></div>`)
		}
		b.WriteString(`<div class="relative w-full sm:w-64"><span class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-gray-400">` + iconSVG("search", "size-4") + `</span>`)
		b.WriteString(`<input x-model="q" type="text" placeholder="` + escAttr(r.t(locale, "ui.common.search")) + `" class="h-9 w-full rounded-lg border border-gray-300 bg-white pr-3 pl-9 text-sm text-gray-800 outline-none placeholder:text-gray-400 focus:border-brand-300 focus:ring-3 focus:ring-brand-500/20 dark:border-gray-700 dark:bg-gray-900 dark:text-white/90"></div></div>`)
	} else {
		b.WriteString(`<div class="overflow-hidden rounded-2xl border border-gray-200 bg-white dark:border-gray-800 dark:bg-white/[0.03]">`)
		if !n.Title.IsZero() {
			b.WriteString(`<div class="border-b border-gray-100 px-5 py-4 dark:border-gray-800"><h3 class="text-base font-medium text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h3></div>`)
		}
	}
	b.WriteString(`<div class="overflow-x-auto"><table class="w-full min-w-[520px] text-left text-sm">`)
	b.WriteString(`<thead class="border-b border-gray-100 bg-gray-50/80 text-xs font-medium text-gray-500 uppercase dark:border-gray-800 dark:bg-white/[0.02] dark:text-gray-400"><tr>`)
	for _, col := range n.Columns {
		align := "text-left"
		if col.Align == "right" {
			align = "text-right"
		} else if col.Align == "center" {
			align = "text-center"
		}
		b.WriteString(`<th class="px-5 py-3.5 whitespace-nowrap ` + align + `">` + esc(r.txt(locale, col.Label)) + `</th>`)
	}
	b.WriteString(`</tr></thead><tbody class="divide-y divide-gray-100 dark:divide-gray-800">`)
	for _, row := range n.Rows {
		rowSearch := ""
		if n.Searchable {
			var sb strings.Builder
			for _, cell := range row {
				sb.WriteString(strings.ToLower(cell.Text))
				sb.WriteByte(' ')
				sb.WriteString(strings.ToLower(r.txt(locale, cell.Label)))
				sb.WriteByte(' ')
				if cell.Avatar != nil {
					sb.WriteString(strings.ToLower(cell.Avatar.Name))
					sb.WriteByte(' ')
				}
			}
			rowSearch = ` x-show="!q || '` + escJS(sb.String()) + `'.includes(q.toLowerCase())"`
		}
		b.WriteString(`<tr class="transition hover:bg-gray-50/80 dark:hover:bg-white/[0.02]"` + rowSearch + `>`)
		for i, cell := range row {
			align := "text-left"
			if i < len(n.Columns) {
				if n.Columns[i].Align == "right" {
					align = "text-right"
				} else if n.Columns[i].Align == "center" {
					align = "text-center"
				}
			}
			b.WriteString(`<td class="px-5 py-3.5 ` + align + ` text-gray-700 dark:text-gray-300">`)
			switch {
			case cell.Node != nil:
				b.WriteString(r.RenderNode(locale, *cell.Node))
			case cell.Avatar != nil:
				b.WriteString(`<div class="flex items-center gap-3">` + r.renderAvatarSpec(*cell.Avatar, "sm") + `<div><div class="font-medium text-gray-800 dark:text-white/90">` + esc(cell.Avatar.Name) + `</div>`)
				if cell.Subtitle != "" {
					b.WriteString(`<div class="text-xs text-gray-500 dark:text-gray-400">` + esc(cell.Subtitle) + `</div>`)
				}
				b.WriteString(`</div></div>`)
			case cell.Code:
				b.WriteString(`<code class="rounded bg-gray-100 px-1.5 py-0.5 font-mono text-xs text-gray-800 dark:bg-gray-800 dark:text-gray-200">` + esc(cell.Text) + `</code>`)
			case !cell.Label.IsZero():
				b.WriteString(esc(r.txt(locale, cell.Label)))
			default:
				b.WriteString(esc(cell.Text))
			}
			b.WriteString(`</td>`)
		}
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody></table></div></div>`)
	return b.String()
}

func (r *Renderer) renderList(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<ul class="divide-y divide-gray-100 dark:divide-gray-800">`)
	for _, it := range n.ListItems {
		b.WriteString(`<li class="flex items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">`)
		b.WriteString(`<div class="flex min-w-0 items-center gap-3">`)
		if it.Checkable {
			chk := ""
			if it.Checked {
				chk = " checked"
			}
			b.WriteString(`<input type="checkbox"` + chk + ` class="size-4 shrink-0 rounded border-gray-300 text-brand-500 focus:ring-brand-500/20 dark:border-gray-600 dark:bg-gray-900">`)
		}
		if it.Avatar != nil {
			b.WriteString(r.renderAvatarSpec(*it.Avatar, "sm"))
		} else if it.Icon != "" {
			b.WriteString(`<div class="flex size-9 shrink-0 items-center justify-center rounded-lg bg-gray-100 text-gray-600 dark:bg-gray-800 dark:text-gray-300">` + iconSVG(it.Icon, "size-4") + `</div>`)
		}
		b.WriteString(`<div class="min-w-0">`)
		if it.Href != "" {
			b.WriteString(`<a href="` + escAttr(it.Href) + `" class="block truncate text-sm font-medium text-gray-800 hover:text-brand-600 dark:text-white/90 dark:hover:text-brand-400">` + esc(r.txt(locale, it.Title)) + `</a>`)
		} else {
			b.WriteString(`<div class="truncate text-sm font-medium text-gray-800 dark:text-white/90">` + esc(r.txt(locale, it.Title)) + `</div>`)
		}
		if !it.Subtitle.IsZero() {
			b.WriteString(`<div class="truncate text-xs text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, it.Subtitle)) + `</div>`)
		}
		b.WriteString(`</div></div>`)
		if it.Badge != nil || it.Trailing != nil {
			b.WriteString(`<div class="flex shrink-0 items-center gap-2">`)
			if it.Badge != nil {
				b.WriteString(r.RenderNode(locale, *it.Badge))
			}
			if it.Trailing != nil {
				b.WriteString(r.RenderNode(locale, *it.Trailing))
			}
			b.WriteString(`</div>`)
		}
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ul>`)
	return b.String()
}

func buttonVariantClasses(variant, size string) string {
	sz := "px-4 py-2.5 text-sm"
	switch size {
	case "sm":
		sz = "px-3 py-1.5 text-xs"
	case "lg":
		sz = "px-5 py-3 text-base"
	}
	base := "inline-flex shrink-0 items-center justify-center gap-2 whitespace-nowrap rounded-[10px] font-medium shadow-theme-xs transition-all outline-none select-none active:translate-y-px disabled:pointer-events-none disabled:opacity-50 " + sz + " "
	switch variant {
	case "destructive":
		return base + "border border-transparent bg-red-500 text-white hover:bg-red-600 focus-visible:ring-3 focus-visible:ring-red-500/20"
	case "outline":
		return base + "border border-gray-300 bg-transparent text-gray-700 hover:bg-gray-50 hover:text-gray-800 focus-visible:ring-3 focus-visible:ring-gray-300/50 dark:border-gray-700 dark:bg-gray-800 dark:text-gray-300 dark:hover:bg-gray-700/50 dark:hover:text-white"
	case "ghost":
		return "inline-flex shrink-0 items-center justify-center gap-2 whitespace-nowrap rounded-[10px] border-none bg-transparent font-medium text-gray-700 transition-all hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-white/5 " + sz
	case "link":
		return "inline-flex shrink-0 items-center justify-center gap-1.5 whitespace-nowrap text-sm font-medium text-brand-500 underline-offset-4 hover:underline dark:text-brand-400"
	default:
		return base + "border border-transparent bg-brand-500 text-white hover:bg-brand-600 focus-visible:ring-3 focus-visible:ring-brand-500/20"
	}
}

func (r *Renderer) actionAttrs(locale string, act *ui.ActionRef) string {
	if act == nil {
		return ""
	}
	endpoint := "/ui/actions/" + url.PathEscape(act.Plugin) + "/" + url.PathEscape(act.Action)
	var b strings.Builder
	b.WriteString(` hx-post="` + escAttr(endpoint) + `"`)
	target := act.Target
	if target == "" {
		target = "#ui-overlay"
	}
	b.WriteString(` hx-target="` + escAttr(target) + `"`)
	swap := act.Swap
	if swap == "" {
		swap = "innerHTML"
	}
	b.WriteString(` hx-swap="` + escAttr(swap) + `"`)
	if act.Include != "" {
		b.WriteString(` hx-include="` + escAttr(act.Include) + `"`)
	}
	if len(act.Params) > 0 {
		raw, _ := json.Marshal(act.Params)
		b.WriteString(` hx-vals='` + escAttr(string(raw)) + `'`)
	}
	if !act.Confirm.IsZero() {
		b.WriteString(` hx-confirm="` + escAttr(r.txt(locale, act.Confirm)) + `"`)
	}
	return b.String()
}

func (r *Renderer) renderButton(locale string, n ui.Node) string {
	cls := buttonVariantClasses(n.Variant, n.Size)
	icon := ""
	if n.Icon != "" {
		icon = iconSVG(n.Icon, "size-4 shrink-0")
	}
	label := esc(r.txt(locale, n.Label))
	if n.Href != "" {
		return `<a href="` + escAttr(n.Href) + `" class="` + escAttr(cls) + `">` + icon + label + `</a>`
	}
	var extra strings.Builder
	if n.Disabled {
		extra.WriteString(` disabled`)
	}
	if n.Action != nil {
		extra.WriteString(r.actionAttrs(locale, n.Action))
	}
	if n.ModalTarget != "" {
		extra.WriteString(` @click="$store.ui.openModal('` + escJS(n.ModalTarget) + `')"`)
	}
	if n.DrawerTarget != "" {
		extra.WriteString(` @click="$store.ui.openDrawer('` + escJS(n.DrawerTarget) + `')"`)
	}
	return `<button type="button" class="` + escAttr(cls) + `"` + extra.String() + `>` + icon + label + `</button>`
}

func (r *Renderer) renderButtonGroup(locale string, n ui.Node) string {
	if n.Variant == "segmented" {
		return `<div class="inline-flex w-fit items-center overflow-hidden rounded-[10px] border border-gray-300 bg-gray-50 p-0.5 dark:border-gray-700 dark:bg-gray-900">` + r.renderChildren(locale, n.Children) + `</div>`
	}
	return `<div class="flex flex-wrap items-center gap-2">` + r.renderChildren(locale, n.Children) + `</div>`
}

func (r *Renderer) renderForm(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<form class="space-y-5 rounded-2xl border border-gray-200 bg-white p-5 sm:p-6 dark:border-gray-800 dark:bg-white/[0.03]"`)
	if n.ID != "" {
		b.WriteString(` id="` + escAttr(n.ID) + `"`)
	}
	if n.Action != nil {
		b.WriteString(r.actionAttrs(locale, n.Action))
	}
	b.WriteString(`>`)
	if !n.Title.IsZero() || !n.Subtitle.IsZero() {
		b.WriteString(`<div class="border-b border-gray-100 pb-4 dark:border-gray-800">`)
		if !n.Title.IsZero() {
			b.WriteString(`<h3 class="text-base font-medium text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h3>`)
		}
		if !n.Subtitle.IsZero() {
			b.WriteString(`<p class="mt-1 text-sm text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Subtitle)) + `</p>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`<div class="space-y-4">`)
	b.WriteString(r.renderChildren(locale, n.Fields))
	b.WriteString(`</div>`)
	submit := r.txt(locale, n.SubmitLabel)
	if submit == "" {
		submit = r.t(locale, "ui.common.save")
	}
	b.WriteString(`<div class="flex items-center justify-end gap-2.5 border-t border-gray-100 pt-4 dark:border-gray-800">`)
	if !n.CancelLabel.IsZero() {
		b.WriteString(`<button type="reset" class="` + escAttr(buttonVariantClasses("outline", "md")) + `">` + esc(r.txt(locale, n.CancelLabel)) + `</button>`)
	}
	b.WriteString(`<button type="submit" class="` + escAttr(buttonVariantClasses("primary", "md")) + `">` + esc(submit) + `</button>`)
	b.WriteString(`</div></form>`)
	return b.String()
}

func (r *Renderer) renderInput(locale string, n ui.Node) string {
	typ := n.InputType
	if typ == "" {
		typ = "text"
	}
	borderCls := "border-gray-300 focus:border-brand-300 focus:ring-brand-500/20 dark:border-gray-700 dark:focus:border-brand-500/40"
	hintCls := "text-gray-500 dark:text-gray-400"
	if n.State == "error" {
		borderCls = "border-red-400 focus:border-red-500 focus:ring-red-500/20 dark:border-red-500/60"
		hintCls = "text-red-500 dark:text-red-400"
	} else if n.State == "success" {
		borderCls = "border-green-400 focus:border-green-500 focus:ring-green-500/20 dark:border-green-500/60"
		hintCls = "text-green-600 dark:text-green-400"
	}
	var b strings.Builder
	isPw := typ == "password"
	if isPw {
		b.WriteString(`<div x-data="{ showPw: false }">`)
	} else {
		b.WriteString(`<div>`)
	}
	if !n.Label.IsZero() {
		b.WriteString(`<label class="mb-1.5 block text-sm font-medium text-gray-700 dark:text-gray-300">` + esc(r.txt(locale, n.Label)))
		if n.Required {
			b.WriteString(` <span class="text-red-500">*</span>`)
		}
		b.WriteString(`</label>`)
	}
	if isPw {
		b.WriteString(`<div class="relative">`)
		b.WriteString(`<input :type="showPw ? 'text' : 'password'"`)
	} else {
		b.WriteString(`<input type="` + escAttr(typ) + `"`)
	}
	if n.FieldName != "" {
		b.WriteString(` name="` + escAttr(n.FieldName) + `"`)
	}
	if n.Value != "" {
		b.WriteString(` value="` + escAttr(n.Value) + `"`)
	}
	if !n.Placeholder.IsZero() {
		b.WriteString(` placeholder="` + escAttr(r.txt(locale, n.Placeholder)) + `"`)
	}
	if n.ReadOnly {
		b.WriteString(` readonly`)
	}
	if n.Required {
		b.WriteString(` required`)
	}
	padR := ""
	if isPw {
		padR = " pr-10"
	}
	b.WriteString(` class="h-11 w-full min-w-0 rounded-[10px] border bg-white px-4 py-2.5 text-sm text-gray-800 shadow-theme-xs outline-hidden transition-colors placeholder:text-gray-400 focus:ring-3 dark:bg-gray-900 dark:text-white/90 dark:placeholder:text-gray-500 ` + borderCls + padR + `">`)
	if isPw {
		b.WriteString(`<button type="button" @click="showPw = !showPw" class="absolute top-1/2 right-3 -translate-y-1/2 text-gray-400 hover:text-gray-700 dark:hover:text-gray-200" aria-label="Toggle password"><span x-show="!showPw">` + iconSVG("eye", "size-4") + `</span><span x-show="showPw" x-cloak>` + iconSVG("eye-off", "size-4") + `</span></button></div>`)
	}
	if !n.Hint.IsZero() {
		b.WriteString(`<p class="mt-1.5 text-xs ` + hintCls + `">` + esc(r.txt(locale, n.Hint)) + `</p>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderSelect(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div>`)
	if !n.Label.IsZero() {
		b.WriteString(`<label class="mb-1.5 block text-sm font-medium text-gray-700 dark:text-gray-300">` + esc(r.txt(locale, n.Label)) + `</label>`)
	}
	b.WriteString(`<select`)
	if n.FieldName != "" {
		b.WriteString(` name="` + escAttr(n.FieldName) + `"`)
	}
	b.WriteString(` class="h-11 w-full min-w-0 rounded-[10px] border border-gray-300 bg-white px-4 py-2.5 text-sm text-gray-800 shadow-theme-xs outline-hidden transition-colors focus:border-brand-300 focus:ring-3 focus:ring-brand-500/20 dark:border-gray-700 dark:bg-gray-900 dark:text-white/90">`)
	for _, opt := range n.Options {
		sel := ""
		if opt.Value == n.Value {
			sel = ` selected`
		}
		b.WriteString(`<option value="` + escAttr(opt.Value) + `"` + sel + `>` + esc(r.txt(locale, opt.Label)) + `</option>`)
	}
	b.WriteString(`</select>`)
	if !n.Hint.IsZero() {
		b.WriteString(`<p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Hint)) + `</p>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderTextarea(locale string, n ui.Node) string {
	rows := n.RowsCount
	if rows <= 0 {
		rows = 4
	}
	var b strings.Builder
	b.WriteString(`<div>`)
	if !n.Label.IsZero() {
		b.WriteString(`<label class="mb-1.5 block text-sm font-medium text-gray-700 dark:text-gray-300">` + esc(r.txt(locale, n.Label)) + `</label>`)
	}
	b.WriteString(`<textarea rows="` + strconv.Itoa(rows) + `"`)
	if n.FieldName != "" {
		b.WriteString(` name="` + escAttr(n.FieldName) + `"`)
	}
	if !n.Placeholder.IsZero() {
		b.WriteString(` placeholder="` + escAttr(r.txt(locale, n.Placeholder)) + `"`)
	}
	b.WriteString(` class="w-full rounded-[10px] border border-gray-300 bg-white px-4 py-2.5 text-sm text-gray-800 shadow-theme-xs outline-hidden transition-colors placeholder:text-gray-400 focus:border-brand-300 focus:ring-3 focus:ring-brand-500/20 dark:border-gray-700 dark:bg-gray-900 dark:text-white/90">` + esc(n.Value) + `</textarea>`)
	if !n.Hint.IsZero() {
		b.WriteString(`<p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Hint)) + `</p>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderToggle(locale string, n ui.Node) string {
	initVal := "false"
	if n.Checked {
		initVal = "true"
	}
	nameAttr := ""
	if n.FieldName != "" {
		nameAttr = `<input type="hidden" name="` + escAttr(n.FieldName) + `" :value="on ? 'true' : 'false'">`
	}
	return `<div x-data="{ on: ` + initVal + ` }" class="flex items-start justify-between gap-4 rounded-xl border border-gray-100 bg-gray-50/50 px-4 py-3 dark:border-gray-800 dark:bg-white/[0.02]">
		` + nameAttr + `
		<div class="min-w-0">
			<div class="text-sm font-medium text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Label)) + `</div>
			` + optionalDesc(r.txt(locale, n.Description)) + `
		</div>
		<button type="button" role="switch" :aria-checked="on.toString()" @click="on = !on"
			class="relative inline-flex h-5 w-11 shrink-0 cursor-pointer items-center rounded-full p-[1.5px] transition-colors outline-hidden"
			:class="on ? 'bg-brand-500' : 'bg-gray-200 dark:bg-gray-700'">
			<span class="pointer-events-none block h-[17px] w-[26px] rounded-full bg-white shadow-theme-sm transition-transform duration-150"
				:class="on ? 'translate-x-[15px]' : 'translate-x-0'"></span>
		</button>
	</div>`
}

func optionalDesc(s string) string {
	if s == "" {
		return ""
	}
	return `<p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">` + esc(s) + `</p>`
}

func (r *Renderer) renderCheckbox(locale string, n ui.Node) string {
	checked := ""
	if n.Checked {
		checked = " checked"
	}
	name := ""
	if n.FieldName != "" {
		name = ` name="` + escAttr(n.FieldName) + `"`
	}
	return `<label class="inline-flex cursor-pointer items-center gap-2.5 text-sm text-gray-700 dark:text-gray-300"><input type="checkbox"` + name + checked + ` class="size-4 rounded border-gray-300 text-brand-500 focus:ring-brand-500/20 dark:border-gray-600 dark:bg-gray-900"><span>` + esc(r.txt(locale, n.Label)) + `</span></label>`
}

func (r *Renderer) renderDropzone(locale string, n ui.Node) string {
	return `<div class="flex flex-col items-center justify-center rounded-2xl border-2 border-dashed border-gray-300 bg-gray-50/60 px-6 py-8 text-center transition hover:border-brand-400 dark:border-gray-700 dark:bg-white/[0.02] dark:hover:border-brand-500/60">
		<div class="mb-3 flex size-11 items-center justify-center rounded-full bg-white text-gray-600 shadow-theme-xs dark:bg-gray-800 dark:text-gray-300">` + iconSVG("upload", "size-5") + `</div>
		<p class="text-sm font-medium text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Label)) + `</p>
		<p class="mt-1 text-xs text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Hint)) + `</p>
	</div>`
}

func (r *Renderer) renderModal(locale string, n ui.Node, immediateOpen bool) string {
	id := n.ID
	if id == "" {
		id = r.nextID("modal")
	}
	xData := `x-show="$store.ui.modal === '` + escJS(id) + `'" @keydown.escape.window="$store.ui.closeModal()"`
	closeExpr := `$store.ui.closeModal()`
	if immediateOpen {
		xData = `x-data="{ open: true }" x-show="open" @keydown.escape.window="open = false; $store.ui.clearOverlay()"`
		closeExpr = `open = false; $store.ui.clearOverlay()`
	}
	var b strings.Builder
	b.WriteString(`<div ` + xData + ` x-cloak class="fixed inset-0 z-99999 flex items-center justify-center overflow-y-auto p-4 sm:p-5">`)
	b.WriteString(`<div @click="` + closeExpr + `" class="fixed inset-0 bg-gray-400/50 backdrop-blur-[12px] dark:bg-black/70"></div>`)
	b.WriteString(`<div class="relative flex max-h-[90vh] w-full max-w-xl flex-col overflow-y-auto rounded-3xl border border-gray-200 bg-white p-6 shadow-theme-xl sm:p-8 dark:border-gray-800 dark:bg-gray-900">`)
	b.WriteString(`<button type="button" @click="` + closeExpr + `" class="absolute top-5 right-5 flex size-9 items-center justify-center rounded-full bg-gray-100 text-gray-500 transition hover:bg-gray-200 dark:bg-white/5 dark:text-gray-400 dark:hover:bg-white/10" aria-label="Close">` + iconSVG("close", "size-4") + `</button>`)
	b.WriteString(`<div class="pr-10">`)
	if !n.Title.IsZero() {
		b.WriteString(`<h3 class="text-xl font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h3>`)
	}
	if !n.Subtitle.IsZero() {
		b.WriteString(`<p class="mt-1 text-sm text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Subtitle)) + `</p>`)
	}
	b.WriteString(`</div><div class="mt-5 space-y-4">` + r.renderChildren(locale, n.Body) + `</div>`)
	if len(n.Footer) > 0 {
		b.WriteString(`<div class="mt-6 flex flex-wrap justify-end gap-2.5 border-t border-gray-100 pt-4 dark:border-gray-800">` + r.renderChildren(locale, n.Footer) + `</div>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func (r *Renderer) renderDrawer(locale string, n ui.Node, immediateOpen bool) string {
	id := n.ID
	if id == "" {
		id = r.nextID("drawer")
	}
	xData := `x-show="$store.ui.drawer === '` + escJS(id) + `'" @keydown.escape.window="$store.ui.closeDrawer()"`
	closeExpr := `$store.ui.closeDrawer()`
	if immediateOpen {
		xData = `x-data="{ open: true }" x-show="open" @keydown.escape.window="open = false; $store.ui.clearOverlay()"`
		closeExpr = `open = false; $store.ui.clearOverlay()`
	}
	widthCls := "max-w-lg"
	if n.Width != "" {
		widthCls = n.Width
	}
	var b strings.Builder
	b.WriteString(`<div ` + xData + ` x-cloak class="fixed inset-0 z-99999 flex justify-end">`)
	b.WriteString(`<div @click="` + closeExpr + `" class="fixed inset-0 bg-gray-900/40 backdrop-blur-[4px] dark:bg-black/70"></div>`)
	b.WriteString(`<aside class="relative flex h-full w-full ` + escAttr(widthCls) + ` flex-col border-l border-gray-200 bg-white shadow-theme-xl dark:border-gray-800 dark:bg-gray-900">`)
	b.WriteString(`<div class="flex items-start justify-between gap-3 border-b border-gray-100 px-6 py-5 dark:border-gray-800">`)
	b.WriteString(`<div><h3 class="text-lg font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h3>`)
	if !n.Subtitle.IsZero() {
		b.WriteString(`<p class="mt-0.5 text-sm text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Subtitle)) + `</p>`)
	}
	b.WriteString(`</div><button type="button" @click="` + closeExpr + `" class="flex size-8 items-center justify-center rounded-lg text-gray-400 hover:bg-gray-100 hover:text-gray-700 dark:hover:bg-white/10">` + iconSVG("close", "size-4") + `</button></div>`)
	b.WriteString(`<div class="custom-scrollbar flex-1 space-y-4 overflow-y-auto px-6 py-5">` + r.renderChildren(locale, n.Body) + `</div>`)
	if len(n.Footer) > 0 {
		b.WriteString(`<div class="flex flex-wrap justify-end gap-2.5 border-t border-gray-100 px-6 py-4 dark:border-gray-800">` + r.renderChildren(locale, n.Footer) + `</div>`)
	}
	b.WriteString(`</aside></div>`)
	return b.String()
}

func (r *Renderer) renderDropdown(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div x-data="{ open: false }" @click.outside="open = false" class="relative inline-block text-left">`)
	b.WriteString(`<button type="button" @click="open = !open" class="` + escAttr(buttonVariantClasses("outline", "md")) + `">` + esc(r.txt(locale, n.Label)) + iconSVG("chevron-down", "size-4") + `</button>`)
	b.WriteString(`<div x-show="open" x-cloak class="absolute right-0 z-50 mt-2 w-48 rounded-xl border border-gray-200 bg-white p-1.5 shadow-theme-lg dark:border-gray-800 dark:bg-gray-900">`)
	for _, it := range n.MenuItems {
		txtCls := "text-gray-700 hover:bg-gray-100 dark:text-gray-200 dark:hover:bg-white/5"
		if it.Tone == "error" {
			txtCls = "text-red-600 hover:bg-red-50 dark:text-red-400 dark:hover:bg-red-500/10"
		}
		if it.Href != "" {
			b.WriteString(`<a href="` + escAttr(it.Href) + `" class="block rounded-lg px-3 py-2 text-sm ` + txtCls + `">` + esc(r.txt(locale, it.Label)) + `</a>`)
		} else {
			b.WriteString(`<button type="button" @click="open = false"` + r.actionAttrs(locale, it.Action) + ` class="block w-full rounded-lg px-3 py-2 text-left text-sm ` + txtCls + `">` + esc(r.txt(locale, it.Label)) + `</button>`)
		}
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func (r *Renderer) renderChatTrajectory(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div class="space-y-4">`)
	for _, st := range n.Steps {
		isUser := st.Role == "user"
		align := "justify-start"
		bubbleCls := "border-gray-200 bg-white dark:border-gray-800 dark:bg-white/[0.03]"
		if isUser {
			align = "justify-end"
			bubbleCls = "border-brand-200 bg-brand-50/70 dark:border-brand-500/30 dark:bg-brand-500/10"
		}
		b.WriteString(`<div class="flex ` + align + `"><div class="w-full max-w-4xl rounded-2xl border p-4 sm:p-5 ` + bubbleCls + `">`)
		b.WriteString(`<div class="mb-2.5 flex flex-wrap items-center justify-between gap-2">`)
		b.WriteString(`<div class="flex items-center gap-2">`)
		roleTone := "brand"
		if isUser {
			roleTone = "gray"
		}
		b.WriteString(r.renderBadge(locale, ui.Badge(ui.S(strings.ToUpper(st.Role)), roleTone, "light")))
		if st.Time != "" {
			b.WriteString(`<span class="text-xs text-gray-400">` + esc(st.Time) + `</span>`)
		}
		if st.Tokens > 0 {
			b.WriteString(`<span class="text-xs text-gray-400">` + strconv.Itoa(st.Tokens) + ` tok</span>`)
		}
		if st.Attempts > 1 {
			b.WriteString(r.renderBadge(locale, ui.Badge(ui.S(fmt.Sprintf("%d attempts", st.Attempts)), "warning", "ghost")))
		}
		b.WriteString(`</div>`)
		if st.ForkAction != nil {
			b.WriteString(r.RenderNode(locale, ui.ActionButton(ui.T("ui.conversations.fork"), "ghost", *st.ForkAction)))
		}
		b.WriteString(`</div>`)

		if st.Reasoning != "" {
			b.WriteString(`<div x-data="{ open: false }" class="mb-3 rounded-xl border border-gray-200 bg-gray-50/80 dark:border-gray-800 dark:bg-gray-900/60">`)
			b.WriteString(`<button type="button" @click="open = !open" class="flex w-full items-center justify-between px-3.5 py-2 text-xs font-medium text-gray-600 dark:text-gray-300">`)
			b.WriteString(`<span class="inline-flex items-center gap-1.5">` + iconSVG("sparkles", "size-3.5 text-brand-500") + esc(r.t(locale, "ui.conversations.reasoning")) + `</span>`)
			b.WriteString(iconSVG("chevron-down", "size-3.5") + `</button>`)
			b.WriteString(`<div x-show="open" x-collapse x-cloak class="border-t border-gray-200 px-3.5 py-2.5 text-xs leading-relaxed text-gray-500 dark:border-gray-800 dark:text-gray-400">` + esc(st.Reasoning) + `</div></div>`)
		}

		if st.PTCCode != "" {
			b.WriteString(`<div class="mb-3">` + r.renderCodeBlock(locale, ui.CodeBlock("typescript", ui.T("ui.conversations.ptc_trace"), st.PTCCode)) + `</div>`)
		}

		if st.Content != "" {
			b.WriteString(`<div class="text-sm leading-relaxed text-gray-800 dark:text-gray-100">` + esc(st.Content) + `</div>`)
		}

		for _, tc := range st.ToolCalls {
			// Check if any dynamically mounted plugin overrides this tool card slot!
			slotName := ui.SlotSessionToolCardPfx + tc.ToolName
			var customEntries []ui.SlotEntry
			if r.registry != nil {
				customEntries = r.registry.SlotEntries(slotName)
			}
			if len(customEntries) > 0 {
				b.WriteString(`<div class="mt-3 space-y-2">`)
				b.WriteString(`<div class="flex items-center gap-1.5 text-[11px] font-medium text-brand-600 dark:text-brand-400">` + iconSVG("plugin", "size-3.5") + esc(r.t(locale, "ui.conversations.custom_renderer_note")) + `</div>`)
				for _, entry := range customEntries {
					node, err := entry.Render(&ui.Request{Locale: locale, Payload: tc.OutputData})
					if err == nil {
						b.WriteString(r.RenderNode(locale, node))
					}
				}
				b.WriteString(`</div>`)
				continue
			}
			statusTone := "success"
			if tc.Status == "error" {
				statusTone = "error"
			} else if tc.Status == "running" {
				statusTone = "info"
			}
			b.WriteString(`<div class="mt-3 rounded-xl border border-gray-200 bg-gray-50/70 p-3.5 dark:border-gray-800 dark:bg-gray-900/50">`)
			b.WriteString(`<div class="flex flex-wrap items-center justify-between gap-2 text-xs">`)
			b.WriteString(`<div class="flex items-center gap-2 font-mono font-medium text-gray-800 dark:text-gray-200">` + iconSVG("terminal", "size-3.5 text-brand-500") + esc(tc.ToolName) + `</div>`)
			b.WriteString(`<div class="flex items-center gap-2">` + r.renderBadge(locale, ui.Badge(ui.S(tc.Status), statusTone, "light")))
			if tc.LatencyMS > 0 {
				b.WriteString(`<span class="text-gray-400">` + strconv.Itoa(tc.LatencyMS) + `ms</span>`)
			}
			b.WriteString(`</div></div>`)
			if tc.OutputJSON != "" {
				b.WriteString(`<pre class="custom-scrollbar mt-2 max-h-40 overflow-auto rounded-lg bg-gray-900 p-3 font-mono text-xs text-gray-100">` + esc(tc.OutputJSON) + `</pre>`)
			}
			b.WriteString(`</div>`)
		}

		b.WriteString(`</div></div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderKanban(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div class="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-4">`)
	for _, col := range n.KanbanCols {
		b.WriteString(`<div class="flex flex-col gap-3 rounded-2xl border border-gray-200 bg-gray-50/70 p-4 dark:border-gray-800 dark:bg-white/[0.02]">`)
		b.WriteString(`<div class="flex items-center justify-between"><h4 class="text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, col.Title)) + `</h4>`)
		b.WriteString(r.renderBadge(locale, ui.Badge(ui.S(strconv.Itoa(len(col.Cards))), col.BadgeTone, "light")))
		b.WriteString(`</div><div class="space-y-3">`)
		for _, card := range col.Cards {
			priTone := "gray"
			if card.Priority == "high" {
				priTone = "error"
			} else if card.Priority == "medium" {
				priTone = "warning"
			}
			b.WriteString(`<div class="rounded-xl border border-gray-200 bg-white p-4 shadow-theme-xs transition hover:border-brand-300 dark:border-gray-800 dark:bg-gray-900 dark:hover:border-brand-500/40">`)
			b.WriteString(`<div class="flex items-start justify-between gap-2"><div class="text-sm font-medium text-gray-800 dark:text-white/90">` + esc(r.txt(locale, card.Title)) + `</div>`)
			if card.Priority != "" {
				b.WriteString(r.renderBadge(locale, ui.Badge(ui.S(card.Priority), priTone, "light")))
			}
			b.WriteString(`</div>`)
			if !card.Subtitle.IsZero() {
				b.WriteString(`<p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, card.Subtitle)) + `</p>`)
			}
			b.WriteString(`<div class="mt-3 flex items-center justify-between gap-2"><div class="flex flex-wrap gap-1">`)
			for _, tag := range card.Tags {
				b.WriteString(`<span class="rounded bg-gray-100 px-1.5 py-0.5 text-[11px] text-gray-600 dark:bg-gray-800 dark:text-gray-300">` + esc(tag) + `</span>`)
			}
			b.WriteString(`</div>`)
			if card.Assignee != nil {
				b.WriteString(r.renderAvatarSpec(*card.Assignee, "sm"))
			}
			b.WriteString(`</div>`)
			if card.Action != nil {
				b.WriteString(`<div class="mt-2.5 flex justify-end border-t border-gray-100 pt-2 dark:border-gray-800"><button type="button"` + r.actionAttrs(locale, card.Action) + ` class="rounded-lg border border-gray-200 bg-gray-50 px-2 py-0.5 text-[11px] font-medium text-gray-600 transition hover:border-brand-400 hover:text-brand-600 dark:border-gray-700 dark:bg-gray-800 dark:text-gray-300">` + esc(r.t(locale, "ui.orchestration.advance_btn")) + `</button></div>`)
			}
			b.WriteString(`</div>`)
		}
		b.WriteString(`</div></div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderTimeline(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<ol class="relative ml-3 space-y-6 border-l border-gray-200 dark:border-gray-800">`)
	for _, it := range n.Timeline {
		dotCls := "bg-brand-500"
		switch it.Tone {
		case "success":
			dotCls = "bg-green-500"
		case "warning":
			dotCls = "bg-amber-500"
		case "error":
			dotCls = "bg-red-500"
		}
		b.WriteString(`<li class="ml-6"><span class="absolute -left-1.5 mt-1.5 size-3 rounded-full ring-4 ring-white dark:ring-gray-900 ` + dotCls + `"></span>`)
		b.WriteString(`<div class="flex flex-wrap items-center gap-2"><time class="text-xs font-medium text-gray-400">` + esc(it.Time) + `</time>`)
		for _, bg := range it.Badges {
			b.WriteString(r.RenderNode(locale, bg))
		}
		b.WriteString(`</div>`)
		b.WriteString(`<h4 class="mt-1 text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, it.Title)) + `</h4>`)
		if !it.Subtitle.IsZero() {
			b.WriteString(`<p class="mt-0.5 text-sm text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, it.Subtitle)) + `</p>`)
		}
		if len(it.Body) > 0 {
			b.WriteString(`<div class="mt-2">` + r.renderChildren(locale, it.Body) + `</div>`)
		}
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ol>`)
	return b.String()
}

func (r *Renderer) renderCodeBlock(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div class="overflow-hidden rounded-xl border border-gray-800 bg-gray-950 text-gray-100">`)
	b.WriteString(`<div class="flex items-center justify-between border-b border-gray-800 bg-gray-900 px-4 py-2 text-xs text-gray-400">`)
	title := r.txt(locale, n.Title)
	if title == "" {
		title = n.Language
	}
	b.WriteString(`<span class="font-medium text-gray-200">` + esc(title) + `</span>`)
	b.WriteString(`<div class="flex items-center gap-2">`)
	if n.Language != "" {
		b.WriteString(`<span class="rounded bg-gray-800 px-2 py-0.5 font-mono text-[11px] uppercase">` + esc(n.Language) + `</span>`)
	}
	b.WriteString(`<button type="button" onclick="window.harnessCopyCode && window.harnessCopyCode(this)" class="inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-xs font-medium text-gray-300 transition hover:bg-gray-800 hover:text-white">` + iconSVG("copy", "size-3.5") + `<span>Copy</span></button>`)
	b.WriteString(`</div></div>`)
	b.WriteString(`<pre class="custom-scrollbar overflow-x-auto p-4 font-mono text-xs leading-relaxed"><code>` + esc(n.Code) + `</code></pre></div>`)
	return b.String()
}

func (r *Renderer) renderDiffViewer(locale string, n ui.Node) string {
	hunks := n.Hunks
	adds, dels := n.StatsAdd, n.StatsDel
	if len(hunks) == 0 && n.DiffText != "" {
		hunks, adds, dels = ui.ParseUnifiedDiff(n.DiffText)
	}
	var b strings.Builder
	b.WriteString(`<div class="overflow-hidden rounded-2xl border border-gray-200 bg-white dark:border-gray-800 dark:bg-gray-950">`)
	b.WriteString(`<div class="flex flex-wrap items-center justify-between gap-2 border-b border-gray-200 bg-gray-50 px-4 py-3 dark:border-gray-800 dark:bg-gray-900">`)
	b.WriteString(`<div class="flex items-center gap-2.5"><span class="font-mono text-xs font-semibold text-gray-800 dark:text-gray-100">` + esc(n.FileName) + `</span>`)
	b.WriteString(`<span class="rounded bg-green-50 px-1.5 py-0.5 font-mono text-[11px] font-medium text-green-600 dark:bg-green-500/15 dark:text-green-400">+` + strconv.Itoa(adds) + `</span>`)
	b.WriteString(`<span class="rounded bg-red-50 px-1.5 py-0.5 font-mono text-[11px] font-medium text-red-600 dark:bg-red-500/15 dark:text-red-400">-` + strconv.Itoa(dels) + `</span></div>`)
	if len(n.Actions) > 0 {
		b.WriteString(`<div class="flex flex-wrap items-center gap-2">` + r.renderChildren(locale, n.Actions) + `</div>`)
	}
	b.WriteString(`</div><div class="custom-scrollbar overflow-x-auto font-mono text-xs">`)
	for _, h := range hunks {
		b.WriteString(`<div class="bg-sky-50/70 px-4 py-1 text-sky-700 dark:bg-sky-500/10 dark:text-sky-300">` + esc(h.Header) + `</div>`)
		for _, ln := range h.Lines {
			rowCls := "text-gray-700 dark:text-gray-300"
			sign := " "
			if ln.Kind == "add" {
				rowCls = "bg-green-50 text-green-800 dark:bg-green-500/10 dark:text-green-300"
				sign = "+"
			} else if ln.Kind == "del" {
				rowCls = "bg-red-50 text-red-800 dark:bg-red-500/10 dark:text-red-300"
				sign = "-"
			}
			oldNum, newNum := "", ""
			if ln.OldNum > 0 {
				oldNum = strconv.Itoa(ln.OldNum)
			}
			if ln.NewNum > 0 {
				newNum = strconv.Itoa(ln.NewNum)
			}
			b.WriteString(`<div class="flex whitespace-pre ` + rowCls + `"><span class="w-10 shrink-0 select-none border-r border-gray-200/70 px-2 py-0.5 text-right text-gray-400 dark:border-gray-800">` + oldNum + `</span><span class="w-10 shrink-0 select-none border-r border-gray-200/70 px-2 py-0.5 text-right text-gray-400 dark:border-gray-800">` + newNum + `</span><span class="w-5 shrink-0 select-none py-0.5 text-center">` + sign + `</span><span class="py-0.5 pr-4">` + esc(ln.Text) + `</span></div>`)
		}
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func (r *Renderer) renderDAGGraph(locale string, n ui.Node) string {
	layout := ui.ComputeDAGLayout(n.DAGNodes, n.DAGEdges)
	var b strings.Builder
	b.WriteString(`<div class="custom-scrollbar overflow-x-auto rounded-2xl border border-gray-200 bg-gray-50/70 p-4 dark:border-gray-800 dark:bg-gray-950/60">`)
	b.WriteString(fmt.Sprintf(`<svg viewBox="0 0 %d %d" width="%d" height="%d" class="mx-auto block max-w-full" role="img" aria-label="Workflow DAG">`, layout.Width, layout.Height, layout.Width, layout.Height))
	b.WriteString(`<defs><marker id="dag-arrow" markerWidth="8" markerHeight="8" refX="7" refY="4" orient="auto"><path d="M0,0 L8,4 L0,8 Z" fill="#98a2b3"/></marker></defs>`)
	for _, e := range layout.Edges {
		b.WriteString(`<path d="` + escAttr(e.PathD) + `" fill="none" stroke="#98a2b3" stroke-width="2" marker-end="url(#dag-arrow)" />`)
		if !e.Edge.Label.IsZero() {
			b.WriteString(fmt.Sprintf(`<text x="%d" y="%d" text-anchor="middle" font-size="11" fill="#667085">%s</text>`, e.LabelX, e.LabelY, esc(r.txt(locale, e.Edge.Label))))
		}
	}
	for _, pn := range layout.Nodes {
		stroke := "#d0d5dd"
		fill := "#ffffff"
		dot := "#98a2b3"
		switch pn.Node.Status {
		case "done":
			stroke = "#12b76a"
			dot = "#12b76a"
		case "running":
			stroke = "#465fff"
			dot = "#465fff"
		case "waiting":
			stroke = "#f79009"
			dot = "#f79009"
		case "failed":
			stroke = "#f04438"
			dot = "#f04438"
		}
		attrs := r.actionAttrs(locale, pn.Node.Action)
		cursor := ""
		if pn.Node.Action != nil {
			cursor = ` style="cursor:pointer"`
		}
		b.WriteString(`<g` + cursor + attrs + `>`)
		b.WriteString(fmt.Sprintf(`<rect x="%d" y="%d" width="%d" height="%d" rx="12" fill="%s" stroke="%s" stroke-width="2"/>`, pn.X, pn.Y, pn.W, pn.H, fill, stroke))
		b.WriteString(fmt.Sprintf(`<circle cx="%d" cy="%d" r="5" fill="%s"/>`, pn.X+16, pn.Y+22, dot))
		b.WriteString(fmt.Sprintf(`<text x="%d" y="%d" font-size="11" font-weight="600" fill="#667085">%s</text>`, pn.X+28, pn.Y+26, esc(strings.ToUpper(pn.Node.Kind))))
		b.WriteString(fmt.Sprintf(`<text x="%d" y="%d" font-size="13" font-weight="600" fill="#101828">%s</text>`, pn.X+16, pn.Y+47, esc(r.txt(locale, pn.Node.Label))))
		b.WriteString(`</g>`)
	}
	b.WriteString(`</svg></div>`)
	return b.String()
}

func (r *Renderer) renderSandboxIsland(locale string, n ui.Node) string {
	height := n.Height
	if height == "" {
		height = "220px"
	}
	title := r.txt(locale, n.Title)
	return `<div class="overflow-hidden rounded-2xl border border-gray-200 bg-white dark:border-gray-800 dark:bg-white/[0.03]">
		<div class="flex items-center justify-between border-b border-gray-100 px-4 py-2.5 text-xs font-medium text-gray-500 dark:border-gray-800 dark:text-gray-400">
			<span class="inline-flex items-center gap-1.5">` + iconSVG("plugin", "size-3.5 text-brand-500") + esc(title) + `</span>
			<span class="rounded bg-gray-100 px-1.5 py-0.5 font-mono text-[10px] dark:bg-gray-800">sandbox="allow-scripts"</span>
		</div>
		<iframe data-harness-island="true" sandbox="allow-scripts" onload="window.harnessSyncIslands && window.harnessSyncIslands(document.documentElement.classList.contains('dark'))" title="` + escAttr(title) + `" srcdoc="` + escAttr(n.SrcDoc) + `" style="height:` + escAttr(height) + `;width:100%;border:0;"></iframe>
	</div>`
}

func esc(s string) string     { return html.EscapeString(s) }
func escAttr(s string) string { return html.EscapeString(s) }
func escJS(s string) string {
	repl := strings.NewReplacer(
		`\`, `\\`,
		`'`, `\'`,
		`"`, `\x22`,
		`&`, `\x26`,
		"\n", `\n`,
		"\r", `\r`,
		"\u2028", `\u2028`,
		"\u2029", `\u2029`,
		`<`, `\x3c`,
		`>`, `\x3e`,
	)
	return repl.Replace(s)
}

// SortedKeys returns deterministic sorted keys helper.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
