package web

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/eslizn/society/core/seam/ui"
)

func toneHex(tone string) string {
	switch tone {
	case "success":
		return "#12b76a"
	case "warning":
		return "#f79009"
	case "error":
		return "#f04438"
	case "info":
		return "#0ea5e9"
	case "purple":
		return "#8b5cf6"
	case "gray":
		return "#667085"
	default:
		return "#465fff"
	}
}

func toneSeriesDefault(i int) string {
	palette := []string{"brand", "success", "warning", "info", "purple", "error"}
	return palette[i%len(palette)]
}

func (r *Renderer) renderRibbonBadge(locale string, rib *ui.RibbonSpec) string {
	if rib == nil || rib.Text.IsZero() {
		return ""
	}
	bg := "bg-brand-500 text-white"
	switch rib.Tone {
	case "success":
		bg = "bg-green-500 text-white"
	case "warning":
		bg = "bg-amber-500 text-white"
	case "error":
		bg = "bg-red-500 text-white"
	case "info":
		bg = "bg-sky-500 text-white"
	}
	text := esc(r.txt(locale, rib.Text))
	switch rib.Variant {
	case "corner":
		return `<span class="pointer-events-none absolute top-3 -right-8 z-10 w-28 rotate-45 py-1 text-center text-[10px] font-bold tracking-wider uppercase shadow-sm ` + bg + `">` + text + `</span>`
	case "rounded":
		return `<span class="absolute top-4 left-0 z-10 rounded-r-full px-3 py-1 text-[11px] font-semibold tracking-wide uppercase shadow-sm ` + bg + `">` + text + `</span>`
	default:
		return `<span class="absolute top-4 right-4 z-10 rounded-md px-2.5 py-1 text-[11px] font-semibold tracking-wide uppercase shadow-sm ` + bg + `">` + text + `</span>`
	}
}

func (r *Renderer) renderRibbon(locale string, n ui.Node) string {
	rib := n.Ribbon
	if rib == nil {
		rib = &ui.RibbonSpec{Text: n.Label, Tone: n.Tone, Variant: n.Variant}
	}
	var b strings.Builder
	b.WriteString(`<div class="relative overflow-hidden rounded-2xl border border-gray-200 bg-white p-5 pt-10 dark:border-gray-800 dark:bg-white/[0.03]">`)
	b.WriteString(r.renderRibbonBadge(locale, rib))
	if !n.Title.IsZero() {
		b.WriteString(`<h4 class="text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h4>`)
	}
	if !n.Description.IsZero() {
		b.WriteString(`<p class="mt-1.5 text-sm text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Description)) + `</p>`)
	}
	if len(n.Body) > 0 {
		b.WriteString(`<div class="mt-3">` + r.renderChildren(locale, n.Body) + `</div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderPagination(locale string, n ui.Node) string {
	pageSize := n.PageSize
	if pageSize <= 0 {
		pageSize = 10
	}
	totalPages := 1
	if n.TotalItems > 0 {
		totalPages = (n.TotalItems + pageSize - 1) / pageSize
	} else if n.Page > 1 {
		totalPages = n.Page
	}
	cur := n.Page
	if cur < 1 {
		cur = 1
	}
	if cur > totalPages {
		cur = totalPages
	}
	hrefFor := func(p int) string {
		if n.HrefPattern != "" {
			return strings.ReplaceAll(n.HrefPattern, "{page}", strconv.Itoa(p))
		}
		return "#"
	}
	var b strings.Builder
	b.WriteString(`<nav aria-label="Pagination" class="flex flex-wrap items-center justify-between gap-3">`)
	if n.TotalItems > 0 {
		b.WriteString(`<p class="text-xs text-gray-500 dark:text-gray-400">` + esc(fmt.Sprintf("%d / %d (%d)", cur, totalPages, n.TotalItems)) + `</p>`)
	}
	b.WriteString(`<div class="inline-flex items-center gap-1 rounded-xl border border-gray-200 bg-white p-1 dark:border-gray-800 dark:bg-gray-900">`)
	prevCls := "rounded-lg px-2.5 py-1.5 text-xs font-medium text-gray-600 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-white/5"
	if cur == 1 {
		prevCls += " pointer-events-none opacity-40"
	}
	b.WriteString(`<a href="` + escAttr(hrefFor(max(1, cur-1))) + `" class="` + prevCls + `">‹</a>`)
	start := max(1, cur-2)
	end := min(totalPages, start+4)
	if end-start < 4 {
		start = max(1, end-4)
	}
	for p := start; p <= end; p++ {
		cls := "inline-flex min-w-8 items-center justify-center rounded-lg px-2.5 py-1.5 text-xs font-medium transition "
		if p == cur {
			cls += "bg-brand-500 text-white shadow-theme-xs"
		} else {
			cls += "text-gray-600 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-white/5"
		}
		b.WriteString(`<a href="` + escAttr(hrefFor(p)) + `" class="` + cls + `">` + strconv.Itoa(p) + `</a>`)
	}
	nextCls := "rounded-lg px-2.5 py-1.5 text-xs font-medium text-gray-600 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-white/5"
	if cur == totalPages {
		nextCls += " pointer-events-none opacity-40"
	}
	b.WriteString(`<a href="` + escAttr(hrefFor(min(totalPages, cur+1))) + `" class="` + nextCls + `">›</a>`)
	b.WriteString(`</div></nav>`)
	return b.String()
}

func (r *Renderer) renderStepper(locale string, n ui.Node) string {
	var b strings.Builder
	if n.Direction == "col" {
		b.WriteString(`<ol class="space-y-4">`)
		for i, st := range n.StepperItems {
			dotCls := "border-gray-300 bg-white text-gray-500 dark:border-gray-700 dark:bg-gray-900 dark:text-gray-400"
			label := strconv.Itoa(i + 1)
			switch st.Status {
			case "done":
				dotCls = "border-green-500 bg-green-500 text-white"
				label = "✓"
			case "current":
				dotCls = "border-brand-500 bg-brand-50 text-brand-600 ring-4 ring-brand-500/15 dark:bg-brand-500/20 dark:text-brand-300"
			}
			b.WriteString(`<li class="flex items-start gap-3"><span class="flex size-7 shrink-0 items-center justify-center rounded-full border-2 text-xs font-semibold ` + dotCls + `">` + label + `</span>`)
			b.WriteString(`<div class="min-w-0"><div class="text-sm font-medium text-gray-800 dark:text-white/90">` + esc(r.txt(locale, st.Title)) + `</div>`)
			if !st.Subtitle.IsZero() {
				b.WriteString(`<div class="text-xs text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, st.Subtitle)) + `</div>`)
			}
			b.WriteString(`</div></li>`)
		}
		b.WriteString(`</ol>`)
		return b.String()
	}

	b.WriteString(`<ol class="flex flex-wrap items-center gap-3 sm:gap-0">`)
	for i, st := range n.StepperItems {
		dotCls := "border-gray-300 bg-white text-gray-500 dark:border-gray-700 dark:bg-gray-900 dark:text-gray-400"
		lineCls := "bg-gray-200 dark:bg-gray-800"
		txtCls := "text-gray-500 dark:text-gray-400"
		mark := strconv.Itoa(i + 1)
		switch st.Status {
		case "done":
			dotCls = "border-green-500 bg-green-500 text-white"
			lineCls = "bg-green-500"
			txtCls = "text-gray-800 dark:text-white/90"
			mark = "✓"
		case "current":
			dotCls = "border-brand-500 bg-brand-50 text-brand-600 ring-4 ring-brand-500/15 dark:bg-brand-500/20 dark:text-brand-300"
			txtCls = "text-brand-600 dark:text-brand-400"
		}
		b.WriteString(`<li class="flex min-w-0 flex-1 items-center gap-2.5">`)
		b.WriteString(`<span class="flex size-8 shrink-0 items-center justify-center rounded-full border-2 text-xs font-semibold ` + dotCls + `">` + mark + `</span>`)
		b.WriteString(`<div class="min-w-0"><div class="truncate text-xs font-semibold ` + txtCls + `">` + esc(r.txt(locale, st.Title)) + `</div>`)
		if !st.Subtitle.IsZero() {
			b.WriteString(`<div class="truncate text-[11px] text-gray-400">` + esc(r.txt(locale, st.Subtitle)) + `</div>`)
		}
		b.WriteString(`</div>`)
		if i < len(n.StepperItems)-1 {
			b.WriteString(`<div class="mx-2 hidden h-0.5 flex-1 sm:block ` + lineCls + `"></div>`)
		}
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ol>`)
	return b.String()
}

func (r *Renderer) renderLink(locale string, n ui.Node) string {
	cls := "text-brand-500 hover:text-brand-600 dark:text-brand-400"
	switch n.Tone {
	case "gray":
		cls = "text-gray-600 hover:text-gray-900 dark:text-gray-300 dark:hover:text-white"
	case "success":
		cls = "text-green-600 hover:text-green-700 dark:text-green-400"
	case "warning":
		cls = "text-amber-600 hover:text-amber-700 dark:text-amber-400"
	case "error":
		cls = "text-red-600 hover:text-red-700 dark:text-red-400"
	case "info":
		cls = "text-sky-600 hover:text-sky-700 dark:text-sky-400"
	}
	if n.Underline {
		cls += " underline underline-offset-4"
	} else {
		cls += " hover:underline underline-offset-4"
	}
	href := n.Href
	if href == "" {
		href = "#"
	}
	extra := ""
	if n.External {
		extra = ` target="_blank" rel="noopener noreferrer"`
	}
	var icon string
	if n.Icon != "" {
		icon = iconSVG(n.Icon, "size-4 shrink-0")
	}
	trailing := ""
	if n.External {
		trailing = iconSVG("external", "size-3.5 shrink-0")
	}
	return `<a href="` + escAttr(href) + `"` + extra + ` class="inline-flex items-center gap-1.5 text-sm font-medium transition ` + cls + `">` + icon + esc(r.txt(locale, n.Label)) + trailing + `</a>`
}

func (r *Renderer) renderNotification(locale string, n ui.Node) string {
	ic := "info"
	icCls := "bg-sky-50 text-sky-600 dark:bg-sky-500/15 dark:text-sky-400"
	switch n.Tone {
	case "success":
		ic = "check"
		icCls = "bg-green-50 text-green-600 dark:bg-green-500/15 dark:text-green-400"
	case "warning":
		ic = "warning"
		icCls = "bg-amber-50 text-amber-600 dark:bg-amber-500/15 dark:text-amber-400"
	case "error":
		ic = "error"
		icCls = "bg-red-50 text-red-600 dark:bg-red-500/15 dark:text-red-400"
	}
	var b strings.Builder
	b.WriteString(`<div x-data="{ show: true }" x-show="show" x-cloak class="flex items-start justify-between gap-3 rounded-2xl border border-gray-200 bg-white p-4 shadow-theme-sm dark:border-gray-800 dark:bg-gray-900">`)
	b.WriteString(`<div class="flex min-w-0 items-start gap-3">`)
	b.WriteString(`<span class="flex size-9 shrink-0 items-center justify-center rounded-xl ` + icCls + `">` + iconSVG(ic, "size-4.5") + `</span>`)
	b.WriteString(`<div class="min-w-0">`)
	if !n.Title.IsZero() {
		b.WriteString(`<div class="text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</div>`)
	}
	if !n.Message.IsZero() {
		b.WriteString(`<p class="mt-0.5 text-xs leading-relaxed text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Message)) + `</p>`)
	}
	if len(n.Actions) > 0 {
		b.WriteString(`<div class="mt-2.5 flex flex-wrap gap-2">` + r.renderChildren(locale, n.Actions) + `</div>`)
	}
	b.WriteString(`</div></div>`)
	if n.Dismissible {
		b.WriteString(`<button type="button" @click="show = false" class="rounded-lg p-1 text-gray-400 hover:bg-gray-100 hover:text-gray-700 dark:hover:bg-white/10" aria-label="Dismiss">` + iconSVG("close", "size-4") + `</button>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderSpinner(locale string, n ui.Node) string {
	sz := "size-6 border-2"
	switch n.Size {
	case "sm":
		sz = "size-4 border-2"
	case "lg":
		sz = "size-9 border-3"
	}
	clr := "border-brand-500"
	switch n.Tone {
	case "success":
		clr = "border-green-500"
	case "warning":
		clr = "border-amber-500"
	case "error":
		clr = "border-red-500"
	case "gray":
		clr = "border-gray-500"
	}
	label := ""
	if !n.Label.IsZero() {
		label = `<span class="text-xs font-medium text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Label)) + `</span>`
	}
	return `<span class="inline-flex items-center gap-2" role="status"><span class="inline-block animate-spin rounded-full border-t-transparent ` + sz + ` ` + clr + `"></span>` + label + `</span>`
}

func (r *Renderer) renderSkeleton(n ui.Node) string {
	rows := n.RowsCount
	if rows <= 0 {
		rows = 3
	}
	var b strings.Builder
	b.WriteString(`<div class="animate-pulse space-y-3 rounded-2xl border border-gray-200 bg-white p-5 dark:border-gray-800 dark:bg-white/[0.03]" aria-hidden="true">`)
	if n.Variant == "card" {
		b.WriteString(`<div class="h-32 w-full rounded-xl bg-gray-200 dark:bg-gray-800"></div>`)
	}
	b.WriteString(`<div class="flex items-center gap-3"><div class="size-10 rounded-full bg-gray-200 dark:bg-gray-800"></div><div class="flex-1 space-y-2"><div class="h-3 w-1/3 rounded bg-gray-200 dark:bg-gray-800"></div><div class="h-2.5 w-1/2 rounded bg-gray-100 dark:bg-gray-800/70"></div></div></div>`)
	for i := 0; i < rows; i++ {
		w := "w-full"
		if i == rows-1 {
			w = "w-2/3"
		}
		b.WriteString(`<div class="h-3 rounded bg-gray-200/80 dark:bg-gray-800 ` + w + `"></div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderTooltip(locale string, n ui.Node) string {
	pos := "bottom-full left-1/2 -translate-x-1/2 mb-2"
	switch n.Placement {
	case "bottom":
		pos = "top-full left-1/2 -translate-x-1/2 mt-2"
	case "left":
		pos = "right-full top-1/2 -translate-y-1/2 mr-2"
	case "right":
		pos = "left-full top-1/2 -translate-y-1/2 ml-2"
	}
	trigger := `<button type="button" class="` + escAttr(buttonVariantClasses("outline", "sm")) + `">` + esc(r.txt(locale, n.Label)) + `</button>`
	if len(n.Children) > 0 {
		trigger = r.renderChildren(locale, n.Children)
	}
	return `<div x-data="{ open: false }" @mouseenter="open = true" @mouseleave="open = false" @focusin="open = true" @focusout="open = false" class="relative inline-flex">` +
		trigger +
		`<div x-show="open" x-cloak role="tooltip" class="pointer-events-none absolute z-50 w-max max-w-xs rounded-lg bg-gray-900 px-2.5 py-1.5 text-xs font-medium text-white shadow-theme-lg dark:bg-gray-800 ` + pos + `">` +
		esc(r.txt(locale, n.Description)) + `</div></div>`
}

func (r *Renderer) renderPopover(locale string, n ui.Node) string {
	pos := "top-full left-0 mt-2"
	if n.Placement == "top" {
		pos = "bottom-full left-0 mb-2"
	} else if n.Placement == "right" {
		pos = "top-0 left-full ml-2"
	}
	return `<div x-data="{ open: false }" @click.outside="open = false" class="relative inline-block">
		<button type="button" @click="open = !open" class="` + escAttr(buttonVariantClasses("outline", "sm")) + `">` + esc(r.txt(locale, n.Label)) + `</button>
		<div x-show="open" x-cloak class="absolute z-50 w-72 rounded-2xl border border-gray-200 bg-white p-4 shadow-theme-lg dark:border-gray-800 dark:bg-gray-900 ` + pos + `">
			<div class="text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</div>
			<p class="mt-1 text-xs leading-relaxed text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Description)) + `</p>
			` + r.renderChildren(locale, n.Body) + `
		</div></div>`
}

func (r *Renderer) renderCarousel(locale string, n ui.Node) string {
	if len(n.Slides) == 0 {
		return ""
	}
	total := len(n.Slides)
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<div x-data="{ idx: 0, total: %d }" class="overflow-hidden rounded-2xl border border-gray-200 bg-white dark:border-gray-800 dark:bg-white/[0.03]">`, total))
	b.WriteString(`<div class="relative min-h-[168px]">`)
	for i, sl := range n.Slides {
		bg := "from-brand-500/15 via-sky-500/10 to-transparent"
		switch sl.Tone {
		case "success":
			bg = "from-green-500/15 via-emerald-500/10 to-transparent"
		case "warning":
			bg = "from-amber-500/15 via-orange-500/10 to-transparent"
		}
		b.WriteString(fmt.Sprintf(`<div x-show="idx === %d" x-cloak class="bg-gradient-to-br %s p-6 sm:p-8">`, i, bg))
		if sl.Badge != "" {
			b.WriteString(`<div class="mb-2">` + r.renderBadge(locale, ui.Badge(ui.S(sl.Badge), sl.Tone, "light")) + `</div>`)
		}
		b.WriteString(`<h4 class="text-lg font-semibold text-gray-900 dark:text-white">` + esc(r.txt(locale, sl.Title)) + `</h4>`)
		if !sl.Subtitle.IsZero() {
			b.WriteString(`<p class="mt-1.5 max-w-xl text-sm text-gray-600 dark:text-gray-300">` + esc(r.txt(locale, sl.Subtitle)) + `</p>`)
		}
		if len(sl.Body) > 0 {
			b.WriteString(`<div class="mt-3">` + r.renderChildren(locale, sl.Body) + `</div>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)
	b.WriteString(`<div class="flex items-center justify-between border-t border-gray-100 px-4 py-3 dark:border-gray-800">`)
	b.WriteString(`<button type="button" @click="idx = (idx - 1 + total) % total" class="` + escAttr(buttonVariantClasses("outline", "sm")) + `">‹</button>`)
	b.WriteString(`<div class="flex items-center gap-1.5">`)
	for i := range n.Slides {
		b.WriteString(fmt.Sprintf(`<button type="button" @click="idx = %d" :class="idx === %d ? 'w-6 bg-brand-500' : 'w-2 bg-gray-300 dark:bg-gray-700'" class="h-2 rounded-full transition-all" aria-label="Slide %d"></button>`, i, i, i+1))
	}
	b.WriteString(`</div>`)
	b.WriteString(`<button type="button" @click="idx = (idx + 1) % total" class="` + escAttr(buttonVariantClasses("outline", "sm")) + `">›</button>`)
	b.WriteString(`</div></div>`)
	return b.String()
}

func (r *Renderer) renderImageGrid(locale string, n ui.Node) string {
	cols := n.Cols
	if cols <= 0 {
		cols = 3
	}
	var b strings.Builder
	b.WriteString(`<div class="grid ` + gridColsClass(cols) + ` gap-4">`)
	for i, img := range n.Images {
		b.WriteString(`<figure class="overflow-hidden rounded-2xl border border-gray-200 bg-white dark:border-gray-800 dark:bg-white/[0.03]">`)
		if img.Src != "" {
			b.WriteString(`<img src="` + escAttr(img.Src) + `" alt="` + escAttr(img.Alt) + `" class="aspect-video w-full object-cover">`)
		} else {
			tones := []string{"from-brand-500 to-sky-400", "from-emerald-500 to-teal-400", "from-amber-500 to-rose-400"}
			b.WriteString(`<div class="flex aspect-video w-full items-center justify-center bg-gradient-to-br ` + tones[i%len(tones)] + ` text-white/90">` + iconSVG("image", "size-10") + `</div>`)
		}
		if !img.Caption.IsZero() {
			b.WriteString(`<figcaption class="px-3.5 py-2.5 text-xs font-medium text-gray-600 dark:text-gray-300">` + esc(r.txt(locale, img.Caption)) + `</figcaption>`)
		}
		b.WriteString(`</figure>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderVideo(locale string, n ui.Node) string {
	ratioCls := "aspect-video"
	switch n.AspectRatio {
	case "4:3":
		ratioCls = "aspect-[4/3]"
	case "1:1":
		ratioCls = "aspect-square"
	case "21:9":
		ratioCls = "aspect-[21/9]"
	}
	if n.Src != "" {
		return `<div class="overflow-hidden rounded-2xl border border-gray-200 bg-black ` + ratioCls + ` dark:border-gray-800"><video controls poster="` + escAttr(n.Poster) + `" class="h-full w-full object-cover"><source src="` + escAttr(n.Src) + `"></video></div>`
	}
	return `<div class="relative flex ` + ratioCls + ` w-full flex-col items-center justify-center overflow-hidden rounded-2xl border border-gray-200 bg-gradient-to-br from-gray-900 via-brand-950 to-gray-900 text-white dark:border-gray-800">
		<div class="flex size-14 items-center justify-center rounded-full bg-white/15 ring-4 ring-white/10 backdrop-blur">` + iconSVG("play", "size-6 ml-0.5") + `</div>
		<div class="mt-3 text-sm font-medium">` + esc(r.txt(locale, n.Title)) + `</div>
		<div class="mt-0.5 text-xs text-white/60">` + esc(n.AspectRatio) + `</div>
	</div>`
}

func (r *Renderer) renderCountdown(locale string, n ui.Node) string {
	blocks := []struct {
		Val   int
		Label string
	}{
		{n.Days, "Days"},
		{n.Hours, "Hours"},
		{n.Minutes, "Min"},
		{n.Seconds, "Sec"},
	}
	var b strings.Builder
	b.WriteString(`<div class="grid grid-cols-2 gap-3 sm:grid-cols-4">`)
	for _, bl := range blocks {
		b.WriteString(`<div class="rounded-2xl border border-gray-200 bg-white px-4 py-3.5 text-center dark:border-gray-800 dark:bg-white/[0.03]">`)
		b.WriteString(fmt.Sprintf(`<div class="font-mono text-2xl font-bold tabular-nums text-brand-600 dark:text-brand-400">%02d</div>`, bl.Val))
		b.WriteString(`<div class="mt-0.5 text-xs font-medium text-gray-500 uppercase dark:text-gray-400">` + bl.Label + `</div></div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderInputGroup(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div>`)
	if !n.Label.IsZero() {
		b.WriteString(`<label class="mb-1.5 block text-sm font-medium text-gray-700 dark:text-gray-300">` + esc(r.txt(locale, n.Label)) + `</label>`)
	}
	b.WriteString(`<div class="flex h-11 overflow-hidden rounded-[10px] border border-gray-300 bg-white shadow-theme-xs focus-within:border-brand-300 focus-within:ring-3 focus-within:ring-brand-500/20 dark:border-gray-700 dark:bg-gray-900">`)
	if n.PrefixText != "" {
		b.WriteString(`<span class="inline-flex shrink-0 items-center border-r border-gray-200 bg-gray-50 px-3 text-xs font-medium text-gray-500 dark:border-gray-700 dark:bg-white/[0.04] dark:text-gray-400">` + esc(n.PrefixText) + `</span>`)
	}
	b.WriteString(`<input type="text"`)
	if n.FieldName != "" {
		b.WriteString(` name="` + escAttr(n.FieldName) + `"`)
	}
	if n.Value != "" {
		b.WriteString(` value="` + escAttr(n.Value) + `"`)
	}
	if !n.Placeholder.IsZero() {
		b.WriteString(` placeholder="` + escAttr(r.txt(locale, n.Placeholder)) + `"`)
	}
	b.WriteString(` class="min-w-0 flex-1 border-0 bg-transparent px-3.5 text-sm text-gray-800 outline-none placeholder:text-gray-400 focus:ring-0 dark:text-white/90">`)
	if n.SuffixText != "" {
		b.WriteString(`<span class="inline-flex shrink-0 items-center border-l border-gray-200 bg-gray-50 px-3 text-xs font-medium text-gray-500 dark:border-gray-700 dark:bg-white/[0.04] dark:text-gray-400">` + esc(n.SuffixText) + `</span>`)
	}
	b.WriteString(`</div>`)
	if !n.Hint.IsZero() {
		b.WriteString(`<p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Hint)) + `</p>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderMultiSelect(locale string, n ui.Node) string {
	initJSON, _ := json.Marshal(n.Values)
	if n.Values == nil {
		initJSON = []byte("[]")
	}
	var b strings.Builder
	b.WriteString(`<div x-data='{ open: false, selected: ` + string(initJSON) + `, toggle(v){ this.selected = this.selected.includes(v) ? this.selected.filter(x => x !== v) : [...this.selected, v]; } }' @click.outside="open = false" class="relative">`)
	if !n.Label.IsZero() {
		b.WriteString(`<label class="mb-1.5 block text-sm font-medium text-gray-700 dark:text-gray-300">` + esc(r.txt(locale, n.Label)) + `</label>`)
	}
	if n.FieldName != "" {
		b.WriteString(`<input type="hidden" name="` + escAttr(n.FieldName) + `" :value="selected.join(',')">`)
	}
	b.WriteString(`<button type="button" @click="open = !open" class="flex min-h-11 w-full flex-wrap items-center justify-between gap-2 rounded-[10px] border border-gray-300 bg-white px-3 py-2 text-left text-sm dark:border-gray-700 dark:bg-gray-900">`)
	b.WriteString(`<div class="flex flex-wrap gap-1.5">`)
	b.WriteString(`<template x-for="val in selected" :key="val"><span class="inline-flex items-center gap-1 rounded-md bg-brand-50 px-2 py-0.5 text-xs font-medium text-brand-600 dark:bg-brand-500/15 dark:text-brand-300"><span x-text="val"></span></span></template>`)
	b.WriteString(`<span x-show="selected.length === 0" class="text-gray-400">` + esc(r.txt(locale, n.Placeholder)) + `</span></div>`)
	b.WriteString(iconSVG("chevron-down", "size-4 text-gray-400 shrink-0") + `</button>`)
	b.WriteString(`<div x-show="open" x-cloak class="absolute z-40 mt-1.5 max-h-56 w-full overflow-y-auto rounded-xl border border-gray-200 bg-white p-1.5 shadow-theme-lg dark:border-gray-800 dark:bg-gray-900">`)
	for _, opt := range n.Options {
		v := escJS(opt.Value)
		b.WriteString(`<button type="button" @click="toggle('` + v + `')" class="flex w-full items-center justify-between rounded-lg px-3 py-2 text-left text-sm text-gray-700 hover:bg-gray-100 dark:text-gray-200 dark:hover:bg-white/5">`)
		b.WriteString(`<span>` + esc(r.txt(locale, opt.Label)) + `</span>`)
		b.WriteString(`<span x-show="selected.includes('` + v + `')" class="text-xs font-bold text-brand-500">✓</span></button>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func (r *Renderer) renderRadioGroup(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<fieldset class="space-y-2">`)
	if !n.Label.IsZero() {
		b.WriteString(`<legend class="mb-1.5 text-sm font-medium text-gray-700 dark:text-gray-300">` + esc(r.txt(locale, n.Label)) + `</legend>`)
	}
	layout := "flex flex-wrap gap-3"
	if n.Direction == "col" {
		layout = "space-y-2"
	}
	b.WriteString(`<div class="` + layout + `">`)
	for _, opt := range n.Options {
		chk := ""
		if opt.Value == n.Value {
			chk = " checked"
		}
		name := n.FieldName
		if name == "" {
			name = "radio-group"
		}
		b.WriteString(`<label class="inline-flex cursor-pointer items-center gap-2 rounded-xl border border-gray-200 bg-white px-3.5 py-2 text-sm text-gray-700 transition hover:border-brand-400 dark:border-gray-700 dark:bg-gray-900 dark:text-gray-200">`)
		b.WriteString(`<input type="radio" name="` + escAttr(name) + `" value="` + escAttr(opt.Value) + `"` + chk + ` class="size-4 border-gray-300 text-brand-500 focus:ring-brand-500/20">`)
		b.WriteString(`<span>` + esc(r.txt(locale, opt.Label)) + `</span></label>`)
	}
	b.WriteString(`</div></fieldset>`)
	return b.String()
}

func (r *Renderer) renderDatePicker(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div>`)
	if !n.Label.IsZero() {
		b.WriteString(`<label class="mb-1.5 block text-sm font-medium text-gray-700 dark:text-gray-300">` + esc(r.txt(locale, n.Label)) + `</label>`)
	}
	b.WriteString(`<input type="date"`)
	if n.FieldName != "" {
		b.WriteString(` name="` + escAttr(n.FieldName) + `"`)
	}
	if n.Value != "" {
		b.WriteString(` value="` + escAttr(n.Value) + `"`)
	}
	b.WriteString(` class="h-11 w-full rounded-[10px] border border-gray-300 bg-white px-4 text-sm text-gray-800 shadow-theme-xs outline-hidden focus:border-brand-300 focus:ring-3 focus:ring-brand-500/20 dark:border-gray-700 dark:bg-gray-900 dark:text-white/90">`)
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderFileInput(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div>`)
	if !n.Label.IsZero() {
		b.WriteString(`<label class="mb-1.5 block text-sm font-medium text-gray-700 dark:text-gray-300">` + esc(r.txt(locale, n.Label)) + `</label>`)
	}
	b.WriteString(`<input type="file"`)
	if n.FieldName != "" {
		b.WriteString(` name="` + escAttr(n.FieldName) + `"`)
	}
	if n.Accept != "" {
		b.WriteString(` accept="` + escAttr(n.Accept) + `"`)
	}
	b.WriteString(` class="block w-full cursor-pointer rounded-[10px] border border-gray-300 bg-white text-sm text-gray-500 file:mr-4 file:border-0 file:border-r file:border-gray-200 file:bg-gray-50 file:px-4 file:py-2.5 file:text-sm file:font-medium file:text-gray-700 hover:file:bg-gray-100 dark:border-gray-700 dark:bg-gray-900 dark:text-gray-400 dark:file:border-gray-700 dark:file:bg-gray-800 dark:file:text-gray-200">`)
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderSlider(locale string, n ui.Node) string {
	minV := n.Min
	maxV := n.MaxFloat
	if maxV <= minV {
		maxV = 100
	}
	step := n.Step
	if step <= 0 {
		step = 1
	}
	val := n.FloatVal
	if val < minV {
		val = minV
	}
	if val > maxV {
		val = maxV
	}
	return fmt.Sprintf(`<div x-data="{ v: %g }" class="space-y-1.5">
		<div class="flex items-center justify-between text-sm">
			<label class="font-medium text-gray-700 dark:text-gray-300">%s</label>
			<span class="font-mono text-xs font-semibold text-brand-600 dark:text-brand-400"><span x-text="v"></span>%s</span>
		</div>
		<input type="range" x-model="v" min="%g" max="%g" step="%g" class="h-2 w-full cursor-pointer appearance-none rounded-full bg-gray-200 accent-brand-500 dark:bg-gray-800">
	</div>`, val, esc(r.txt(locale, n.Label)), esc(n.Unit), minV, maxV, step)
}

func (r *Renderer) renderOTPInput(locale string, n ui.Node) string {
	digits := n.Digits
	if digits <= 0 || digits > 8 {
		digits = 6
	}
	var b strings.Builder
	b.WriteString(`<div>`)
	if !n.Label.IsZero() {
		b.WriteString(`<label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">` + esc(r.txt(locale, n.Label)) + `</label>`)
	}
	b.WriteString(`<div class="flex flex-wrap items-center gap-2">`)
	for i := 0; i < digits; i++ {
		b.WriteString(`<input type="text" maxlength="1" inputmode="numeric" aria-label="Digit ` + strconv.Itoa(i+1) + `" class="size-11 rounded-[10px] border border-gray-300 bg-white text-center font-mono text-base font-semibold text-gray-900 outline-none focus:border-brand-400 focus:ring-3 focus:ring-brand-500/20 dark:border-gray-700 dark:bg-gray-900 dark:text-white">`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func (r *Renderer) renderCopyBox(locale string, n ui.Node) string {
	display := n.Value
	if n.Masked && len(display) > 8 {
		display = display[:4] + "••••••••" + display[len(display)-4:]
	}
	var b strings.Builder
	b.WriteString(`<div>`)
	if !n.Label.IsZero() {
		b.WriteString(`<label class="mb-1.5 block text-sm font-medium text-gray-700 dark:text-gray-300">` + esc(r.txt(locale, n.Label)) + `</label>`)
	}
	b.WriteString(`<div class="flex items-center gap-2 rounded-[10px] border border-gray-200 bg-gray-50 px-3 py-2 dark:border-gray-700 dark:bg-gray-900">`)
	b.WriteString(`<code class="min-w-0 flex-1 truncate font-mono text-xs text-gray-800 dark:text-gray-200">` + esc(display) + `</code>`)
	b.WriteString(`<button type="button" data-copy="` + escAttr(n.Value) + `" onclick="window.harnessCopyText && window.harnessCopyText(this.dataset.copy, this)" class="inline-flex shrink-0 items-center gap-1 rounded-lg border border-gray-300 bg-white px-2.5 py-1 text-xs font-medium text-gray-700 hover:border-brand-400 hover:text-brand-600 dark:border-gray-700 dark:bg-gray-800 dark:text-gray-200">` + iconSVG("copy", "size-3.5") + `<span>Copy</span></button>`)
	b.WriteString(`</div></div>`)
	return b.String()
}

func (r *Renderer) renderDataTable(locale string, n ui.Node) string {
	var b strings.Builder
	pageSize := n.PageSize
	if pageSize <= 0 {
		pageSize = 5
	}
	b.WriteString(fmt.Sprintf(`<div x-data="{ q: '', tag: 'all', page: 1, pageSize: %d, sortAsc: true, selectedAll: false }" class="overflow-hidden rounded-2xl border border-gray-200 bg-white dark:border-gray-800 dark:bg-white/[0.03]">`, pageSize))
	b.WriteString(`<div class="flex flex-wrap items-center justify-between gap-3 border-b border-gray-100 px-5 py-4 dark:border-gray-800">`)
	b.WriteString(`<div class="flex flex-wrap items-center gap-2">`)
	if !n.Title.IsZero() {
		b.WriteString(`<h3 class="text-base font-medium text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h3>`)
	}
	for _, tg := range n.FilterTags {
		tEsc := escJS(tg)
		b.WriteString(`<button type="button" @click="tag = '` + tEsc + `'; page = 1" :class="tag === '` + tEsc + `' ? 'bg-brand-500 text-white' : 'bg-gray-100 text-gray-600 dark:bg-gray-800 dark:text-gray-300'" class="rounded-full px-2.5 py-0.5 text-xs font-medium transition">` + esc(tg) + `</button>`)
	}
	b.WriteString(`</div>`)
	b.WriteString(`<div class="relative w-full sm:w-64"><span class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-gray-400">` + iconSVG("search", "size-4") + `</span>`)
	b.WriteString(`<input x-model="q" @input="page = 1" type="text" placeholder="` + escAttr(r.t(locale, "ui.common.search")) + `" class="h-9 w-full rounded-lg border border-gray-300 bg-white pr-3 pl-9 text-xs text-gray-800 outline-none focus:border-brand-300 focus:ring-3 focus:ring-brand-500/20 dark:border-gray-700 dark:bg-gray-900 dark:text-white/90"></div></div>`)

	b.WriteString(`<div class="overflow-x-auto"><table class="w-full min-w-[560px] text-left text-sm"><thead class="border-b border-gray-100 bg-gray-50/80 text-xs font-medium text-gray-500 uppercase dark:border-gray-800 dark:bg-white/[0.02] dark:text-gray-400"><tr>`)
	if n.Selectable {
		b.WriteString(`<th class="w-10 px-4 py-3"><input type="checkbox" x-model="selectedAll" class="size-4 rounded border-gray-300 text-brand-500"></th>`)
	}
	for _, col := range n.Columns {
		align := "text-left"
		if col.Align == "right" {
			align = "text-right"
		} else if col.Align == "center" {
			align = "text-center"
		}
		if col.Sortable {
			b.WriteString(`<th class="px-5 py-3 ` + align + `"><button type="button" @click="sortAsc = !sortAsc" class="inline-flex items-center gap-1 uppercase hover:text-gray-800 dark:hover:text-white">` + esc(r.txt(locale, col.Label)) + iconSVG("sort", "size-3.5") + `</button></th>`)
		} else {
			b.WriteString(`<th class="px-5 py-3 ` + align + `">` + esc(r.txt(locale, col.Label)) + `</th>`)
		}
	}
	b.WriteString(`</tr></thead><tbody class="divide-y divide-gray-100 dark:divide-gray-800">`)
	for idx, row := range n.Rows {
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
			if cell.Node != nil {
				sb.WriteString(strings.ToLower(r.txt(locale, cell.Node.Label)))
				sb.WriteByte(' ')
			}
		}
		hay := escJS(sb.String())
		cond := fmt.Sprintf(`(!q || '%s'.includes(q.toLowerCase())) && (tag === 'all' || '%s'.includes(tag.toLowerCase())) && (q || tag !== 'all' || (%d >= (page-1)*pageSize && %d < page*pageSize))`, hay, hay, idx, idx)
		b.WriteString(`<tr x-show="` + cond + `" class="transition hover:bg-gray-50/80 dark:hover:bg-white/[0.02]">`)
		if n.Selectable {
			b.WriteString(`<td class="px-4 py-3"><input type="checkbox" :checked="selectedAll" class="size-4 rounded border-gray-300 text-brand-500"></td>`)
		}
		for i, cell := range row {
			align := "text-left"
			if i < len(n.Columns) {
				if n.Columns[i].Align == "right" {
					align = "text-right"
				} else if n.Columns[i].Align == "center" {
					align = "text-center"
				}
			}
			b.WriteString(`<td class="px-5 py-3 ` + align + ` text-gray-700 dark:text-gray-300">`)
			switch {
			case cell.Node != nil:
				b.WriteString(r.RenderNode(locale, *cell.Node))
			case cell.Avatar != nil:
				b.WriteString(`<div class="flex items-center gap-2.5">` + r.renderAvatarSpec(*cell.Avatar, "sm") + `<div><div class="font-medium text-gray-800 dark:text-white/90">` + esc(cell.Avatar.Name) + `</div>`)
				if cell.Subtitle != "" {
					b.WriteString(`<div class="text-xs text-gray-500">` + esc(cell.Subtitle) + `</div>`)
				}
				b.WriteString(`</div></div>`)
			case cell.Code:
				b.WriteString(`<code class="rounded bg-gray-100 px-1.5 py-0.5 font-mono text-xs dark:bg-gray-800">` + esc(cell.Text) + `</code>`)
			case !cell.Label.IsZero():
				b.WriteString(esc(r.txt(locale, cell.Label)))
			default:
				b.WriteString(esc(cell.Text))
			}
			b.WriteString(`</td>`)
		}
		b.WriteString(`</tr>`)
	}
	totalPages := max(1, (len(n.Rows)+pageSize-1)/pageSize)
	b.WriteString(`</tbody></table></div>`)
	b.WriteString(fmt.Sprintf(`<div class="flex items-center justify-between border-t border-gray-100 px-5 py-3 text-xs text-gray-500 dark:border-gray-800 dark:text-gray-400"><span>%d rows</span><div class="inline-flex items-center gap-1"><button type="button" @click="page = Math.max(1, page-1)" class="rounded-lg border border-gray-200 px-2.5 py-1 hover:bg-gray-50 dark:border-gray-700 dark:hover:bg-white/5">‹</button><span class="px-2 font-medium" x-text="page + ' / %d'"></span><button type="button" @click="page = Math.min(%d, page+1)" class="rounded-lg border border-gray-200 px-2.5 py-1 hover:bg-gray-50 dark:border-gray-700 dark:hover:bg-white/5">›</button></div></div></div>`, len(n.Rows), totalPages, totalPages))
	return b.String()
}

// ---------- Pure-Go SVG Charts ----------

func (r *Renderer) renderChartLegend(series []ui.ChartSeries) string {
	var b strings.Builder
	b.WriteString(`<div class="mt-3 flex flex-wrap items-center gap-4 text-xs text-gray-600 dark:text-gray-300">`)
	for i, s := range series {
		t := s.Tone
		if t == "" {
			t = toneSeriesDefault(i)
		}
		b.WriteString(`<span class="inline-flex items-center gap-1.5"><span class="size-2.5 rounded-full" style="background:` + toneHex(t) + `"></span>` + esc(s.Name) + `</span>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderLineChart(locale string, n ui.Node) string {
	w, h := 620.0, 240.0
	padL, padR, padT, padB := 42.0, 18.0, 20.0, 32.0
	plotW := w - padL - padR
	plotH := h - padT - padB
	maxVal := 1.0
	numPts := len(n.Categories)
	for _, s := range n.Series {
		if len(s.Values) > numPts {
			numPts = len(s.Values)
		}
		for _, v := range s.Values {
			if v > maxVal {
				maxVal = v
			}
		}
	}
	maxVal *= 1.15
	var b strings.Builder
	b.WriteString(`<div class="rounded-2xl border border-gray-200 bg-white p-5 dark:border-gray-800 dark:bg-white/[0.03]">`)
	if !n.Title.IsZero() {
		b.WriteString(`<h4 class="mb-3 text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h4>`)
	}
	b.WriteString(`<svg viewBox="0 0 620 240" class="w-full h-auto" role="img" aria-label="Line chart">`)
	for i := 0; i <= 4; i++ {
		y := padT + plotH*float64(i)/4.0
		val := maxVal * (1.0 - float64(i)/4.0)
		b.WriteString(fmt.Sprintf(`<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="currentColor" class="text-gray-200 dark:text-gray-800" stroke-dasharray="3 3"/>`, padL, y, w-padR, y))
		b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="end" font-size="11" fill="#98a2b3">%.0f</text>`, padL-6, y+4, val))
	}
	if numPts > 1 {
		for i, cat := range n.Categories {
			x := padL + plotW*float64(i)/float64(numPts-1)
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="middle" font-size="11" fill="#98a2b3">%s</text>`, x, h-10, esc(cat)))
		}
	}
	for si, s := range n.Series {
		if len(s.Values) == 0 {
			continue
		}
		tone := s.Tone
		if tone == "" {
			tone = toneSeriesDefault(si)
		}
		clr := toneHex(tone)
		var pts []string
		for i, v := range s.Values {
			x := padL
			if len(s.Values) > 1 {
				x = padL + plotW*float64(i)/float64(len(s.Values)-1)
			}
			y := padT + plotH*(1.0-v/maxVal)
			pts = append(pts, fmt.Sprintf("%.1f,%.1f", x, y))
		}
		if n.Area && len(pts) > 1 {
			firstX := padL
			lastX := padL + plotW
			baseY := padT + plotH
			b.WriteString(fmt.Sprintf(`<polygon points="%.1f,%.1f %s %.1f,%.1f" fill="%s" fill-opacity="0.14"/>`, firstX, baseY, strings.Join(pts, " "), lastX, baseY, clr))
		}
		b.WriteString(fmt.Sprintf(`<polyline points="%s" fill="none" stroke="%s" stroke-width="2.5" stroke-linejoin="round" stroke-linecap="round"/>`, strings.Join(pts, " "), clr))
		for i, v := range s.Values {
			x := padL
			if len(s.Values) > 1 {
				x = padL + plotW*float64(i)/float64(len(s.Values)-1)
			}
			y := padT + plotH*(1.0-v/maxVal)
			b.WriteString(fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="3.5" fill="#fff" stroke="%s" stroke-width="2"/>`, x, y, clr))
		}
	}
	b.WriteString(`</svg>` + r.renderChartLegend(n.Series) + `</div>`)
	return b.String()
}

func (r *Renderer) renderBarChart(locale string, n ui.Node) string {
	w, h := 620.0, 240.0
	padL, padR, padT, padB := 46.0, 18.0, 20.0, 32.0
	plotW := w - padL - padR
	plotH := h - padT - padB
	cats := len(n.Categories)
	if cats == 0 {
		for _, s := range n.Series {
			if len(s.Values) > cats {
				cats = len(s.Values)
			}
		}
	}
	if cats == 0 {
		return ""
	}
	maxVal := 1.0
	if n.Stacked {
		for ci := 0; ci < cats; ci++ {
			sum := 0.0
			for _, s := range n.Series {
				if ci < len(s.Values) {
					sum += s.Values[ci]
				}
			}
			if sum > maxVal {
				maxVal = sum
			}
		}
	} else {
		for _, s := range n.Series {
			for _, v := range s.Values {
				if v > maxVal {
					maxVal = v
				}
			}
		}
	}
	maxVal *= 1.15
	var b strings.Builder
	b.WriteString(`<div class="rounded-2xl border border-gray-200 bg-white p-5 dark:border-gray-800 dark:bg-white/[0.03]">`)
	if !n.Title.IsZero() {
		b.WriteString(`<h4 class="mb-3 text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h4>`)
	}
	b.WriteString(`<svg viewBox="0 0 620 240" class="w-full h-auto" role="img" aria-label="Bar chart">`)
	if n.Horizontal {
		rowH := plotH / float64(cats)
		for ci := 0; ci < cats; ci++ {
			label := ""
			if ci < len(n.Categories) {
				label = n.Categories[ci]
			}
			y := padT + rowH*float64(ci) + rowH*0.2
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="end" font-size="11" fill="#98a2b3">%s</text>`, padL-6, y+rowH*0.35, esc(label)))
			val := 0.0
			tone := toneSeriesDefault(ci)
			if len(n.Series) > 0 && ci < len(n.Series[0].Values) {
				val = n.Series[0].Values[ci]
				if n.Series[0].Tone != "" {
					tone = n.Series[0].Tone
				}
			}
			bw := plotW * (val / maxVal)
			b.WriteString(fmt.Sprintf(`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="5" fill="%s"/>`, padL, y, max(2, bw), rowH*0.56, toneHex(tone)))
		}
	} else {
		for i := 0; i <= 4; i++ {
			y := padT + plotH*float64(i)/4.0
			val := maxVal * (1.0 - float64(i)/4.0)
			b.WriteString(fmt.Sprintf(`<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="currentColor" class="text-gray-200 dark:text-gray-800" stroke-dasharray="3 3"/>`, padL, y, w-padR, y))
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="end" font-size="11" fill="#98a2b3">%.0f</text>`, padL-6, y+4, val))
		}
		groupW := plotW / float64(cats)
		ns := max(1, len(n.Series))
		for ci := 0; ci < cats; ci++ {
			cx := padL + groupW*float64(ci)
			if ci < len(n.Categories) {
				b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="middle" font-size="11" fill="#98a2b3">%s</text>`, cx+groupW/2, h-10, esc(n.Categories[ci])))
			}
			if n.Stacked {
				bw := groupW * 0.56
				stackY := padT + plotH
				for si, s := range n.Series {
					if ci >= len(s.Values) {
						continue
					}
					bh := plotH * (s.Values[ci] / maxVal)
					stackY -= bh
					t := s.Tone
					if t == "" {
						t = toneSeriesDefault(si)
					}
					b.WriteString(fmt.Sprintf(`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="3" fill="%s"/>`, cx+(groupW-bw)/2, stackY, bw, max(1, bh), toneHex(t)))
				}
			} else {
				bw := (groupW * 0.7) / float64(ns)
				for si, s := range n.Series {
					if ci >= len(s.Values) {
						continue
					}
					bh := plotH * (s.Values[ci] / maxVal)
					t := s.Tone
					if t == "" {
						t = toneSeriesDefault(si)
					}
					x := cx + groupW*0.15 + float64(si)*bw
					y := padT + plotH - bh
					b.WriteString(fmt.Sprintf(`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="4" fill="%s"/>`, x, y, max(3, bw-3), max(2, bh), toneHex(t)))
				}
			}
		}
	}
	b.WriteString(`</svg>` + r.renderChartLegend(n.Series) + `</div>`)
	return b.String()
}

func (r *Renderer) renderPieChart(locale string, n ui.Node) string {
	total := 0.0
	for _, sl := range n.Slices {
		total += max(0, sl.Value)
	}
	if total <= 0 {
		total = 1
	}
	cx, cy, rad := 95.0, 95.0, 78.0
	var b strings.Builder
	b.WriteString(`<div class="rounded-2xl border border-gray-200 bg-white p-5 dark:border-gray-800 dark:bg-white/[0.03]">`)
	if !n.Title.IsZero() {
		b.WriteString(`<h4 class="mb-3 text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h4>`)
	}
	b.WriteString(`<div class="flex flex-wrap items-center gap-6">`)
	b.WriteString(`<svg viewBox="0 0 190 190" class="size-44 shrink-0" role="img" aria-label="Pie chart">`)
	angle := -math.Pi / 2
	for i, sl := range n.Slices {
		frac := max(0, sl.Value) / total
		next := angle + frac*2*math.Pi
		t := sl.Tone
		if t == "" {
			t = toneSeriesDefault(i)
		}
		x1, y1 := cx+rad*math.Cos(angle), cy+rad*math.Sin(angle)
		x2, y2 := cx+rad*math.Cos(next), cy+rad*math.Sin(next)
		large := 0
		if frac > 0.5 {
			large = 1
		}
		if frac >= 0.999 {
			b.WriteString(fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s"/>`, cx, cy, rad, toneHex(t)))
		} else if frac > 0 {
			b.WriteString(fmt.Sprintf(`<path d="M %.2f %.2f L %.2f %.2f A %.2f %.2f 0 %d 1 %.2f %.2f Z" fill="%s"/>`, cx, cy, x1, y1, rad, rad, large, x2, y2, toneHex(t)))
		}
		angle = next
	}
	if n.Donut {
		b.WriteString(fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="48" class="fill-white dark:fill-gray-900"/>`, cx, cy))
		if n.CenterValue != "" {
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="middle" font-size="18" font-weight="700" class="fill-gray-900 dark:fill-white">%s</text>`, cx, cy+2, esc(n.CenterValue)))
		}
		if n.CenterLabel != "" {
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="middle" font-size="11" fill="#98a2b3">%s</text>`, cx, cy+19, esc(n.CenterLabel)))
		}
	}
	b.WriteString(`</svg><ul class="min-w-[140px] flex-1 space-y-2 text-xs">`)
	for i, sl := range n.Slices {
		t := sl.Tone
		if t == "" {
			t = toneSeriesDefault(i)
		}
		pct := (max(0, sl.Value) / total) * 100
		b.WriteString(`<li class="flex items-center justify-between gap-3"><span class="inline-flex items-center gap-2 text-gray-700 dark:text-gray-200"><span class="size-2.5 rounded-full" style="background:` + toneHex(t) + `"></span>` + esc(r.txt(locale, sl.Label)) + `</span><span class="font-mono font-semibold tabular-nums text-gray-800 dark:text-white">` + fmt.Sprintf("%.0f%%", pct) + `</span></li>`)
	}
	b.WriteString(`</ul></div></div>`)
	return b.String()
}

func (r *Renderer) renderRadialChart(locale string, n ui.Node) string {
	pct := max(0, min(100, n.Percent))
	rad := 56.0
	circ := 2 * math.Pi * rad
	offset := circ * (1 - float64(pct)/100.0)
	clr := toneHex(n.Tone)
	return fmt.Sprintf(`<div class="flex flex-col items-center rounded-2xl border border-gray-200 bg-white p-5 text-center dark:border-gray-800 dark:bg-white/[0.03]">
		<h4 class="mb-2 text-sm font-semibold text-gray-800 dark:text-white/90">%s</h4>
		<svg viewBox="0 0 140 140" class="size-36" role="img" aria-label="Radial gauge">
			<circle cx="70" cy="70" r="%.1f" fill="none" stroke-width="11" class="stroke-gray-100 dark:stroke-gray-800"/>
			<circle cx="70" cy="70" r="%.1f" fill="none" stroke="%s" stroke-width="11" stroke-linecap="round" stroke-dasharray="%.2f" stroke-dashoffset="%.2f" transform="rotate(-90 70 70)"/>
			<text x="70" y="72" text-anchor="middle" font-size="22" font-weight="700" class="fill-gray-900 dark:fill-white">%d%%</text>
			<text x="70" y="89" text-anchor="middle" font-size="11" fill="#98a2b3">%s</text>
		</svg>
		<p class="mt-2 text-xs text-gray-500 dark:text-gray-400">%s</p>
	</div>`, esc(r.txt(locale, n.Title)), rad, rad, clr, circ, offset, pct, esc(r.txt(locale, n.Label)), esc(n.CurrentText))
}

func (r *Renderer) renderRadarChart(locale string, n ui.Node) string {
	axes := n.Axes
	if len(axes) < 3 {
		return ""
	}
	cx, cy, rad := 150.0, 118.0, 82.0
	maxVal := 1.0
	for _, s := range n.Series {
		for _, v := range s.Values {
			if v > maxVal {
				maxVal = v
			}
		}
	}
	var b strings.Builder
	b.WriteString(`<div class="rounded-2xl border border-gray-200 bg-white p-5 dark:border-gray-800 dark:bg-white/[0.03]">`)
	if !n.Title.IsZero() {
		b.WriteString(`<h4 class="mb-2 text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h4>`)
	}
	b.WriteString(`<svg viewBox="0 0 300 236" class="mx-auto w-full max-w-xs h-auto" role="img" aria-label="Radar chart">`)
	for ring := 1; ring <= 4; ring++ {
		rr := rad * float64(ring) / 4.0
		var pts []string
		for i := range axes {
			a := -math.Pi/2 + 2*math.Pi*float64(i)/float64(len(axes))
			pts = append(pts, fmt.Sprintf("%.1f,%.1f", cx+rr*math.Cos(a), cy+rr*math.Sin(a)))
		}
		b.WriteString(`<polygon points="` + strings.Join(pts, " ") + `" fill="none" stroke="currentColor" class="text-gray-200 dark:text-gray-800"/>`)
	}
	for i, ax := range axes {
		a := -math.Pi/2 + 2*math.Pi*float64(i)/float64(len(axes))
		x, y := cx+rad*math.Cos(a), cy+rad*math.Sin(a)
		lx, ly := cx+(rad+18)*math.Cos(a), cy+(rad+16)*math.Sin(a)
		b.WriteString(fmt.Sprintf(`<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="currentColor" class="text-gray-200 dark:text-gray-800"/>`, cx, cy, x, y))
		b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="middle" font-size="11" fill="#98a2b3">%s</text>`, lx, ly+3, esc(ax)))
	}
	for si, s := range n.Series {
		t := s.Tone
		if t == "" {
			t = toneSeriesDefault(si)
		}
		clr := toneHex(t)
		var pts []string
		for i := range axes {
			v := 0.0
			if i < len(s.Values) {
				v = s.Values[i]
			}
			rr := rad * (max(0, v) / maxVal)
			a := -math.Pi/2 + 2*math.Pi*float64(i)/float64(len(axes))
			pts = append(pts, fmt.Sprintf("%.1f,%.1f", cx+rr*math.Cos(a), cy+rr*math.Sin(a)))
		}
		b.WriteString(fmt.Sprintf(`<polygon points="%s" fill="%s" fill-opacity="0.2" stroke="%s" stroke-width="2"/>`, strings.Join(pts, " "), clr, clr))
	}
	b.WriteString(`</svg>` + r.renderChartLegend(n.Series) + `</div>`)
	return b.String()
}

// ---------- App Views & Cards ----------

func (r *Renderer) renderCalendar(locale string, n ui.Node) string {
	days := n.DaysInMonth
	if days <= 0 {
		days = 31
	}
	start := n.StartWeekday
	if start < 0 || start > 6 {
		start = 0
	}
	evByDay := map[int][]ui.CalendarEvent{}
	for _, ev := range n.CalendarEvents {
		evByDay[ev.Day] = append(evByDay[ev.Day], ev)
	}
	weekdays := []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	var b strings.Builder
	b.WriteString(`<div class="overflow-hidden rounded-2xl border border-gray-200 bg-white dark:border-gray-800 dark:bg-white/[0.03]">`)
	b.WriteString(`<div class="flex items-center justify-between border-b border-gray-100 px-5 py-4 dark:border-gray-800"><h4 class="text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(n.CalendarMonth) + `</h4>` + r.renderBadge(locale, ui.Badge(ui.S(strconv.Itoa(len(n.CalendarEvents))+" events"), "brand", "light")) + `</div>`)
	b.WriteString(`<div class="grid grid-cols-7 border-b border-gray-100 bg-gray-50/70 text-center text-xs font-medium text-gray-500 dark:border-gray-800 dark:bg-white/[0.02]">`)
	for _, wd := range weekdays {
		b.WriteString(`<div class="py-2">` + wd + `</div>`)
	}
	b.WriteString(`</div><div class="grid grid-cols-7">`)
	for i := 0; i < start; i++ {
		b.WriteString(`<div class="min-h-20 border-r border-b border-gray-100 bg-gray-50/40 p-1.5 dark:border-gray-800 dark:bg-white/[0.01]"></div>`)
	}
	for d := 1; d <= days; d++ {
		dayCls := "text-gray-700 dark:text-gray-300"
		if d == n.Today {
			dayCls = "inline-flex size-6 items-center justify-center rounded-full bg-brand-500 text-white"
		}
		b.WriteString(`<div class="min-h-20 border-r border-b border-gray-100 p-1.5 dark:border-gray-800">`)
		b.WriteString(`<div class="mb-1 text-xs font-medium"><span class="` + dayCls + `">` + strconv.Itoa(d) + `</span></div>`)
		for _, ev := range evByDay[d] {
			b.WriteString(`<div class="mb-1 truncate rounded px-1.5 py-0.5 text-[11px] font-medium ` + badgeClasses(ev.Tone, "light") + `" title="` + escAttr(ev.Title) + `">` + esc(ev.Title) + `</div>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func (r *Renderer) renderPricing(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div class="grid grid-cols-1 gap-5 md:grid-cols-3">`)
	for _, pl := range n.Plans {
		border := "border-gray-200 dark:border-gray-800"
		if pl.Featured {
			border = "border-brand-500 ring-2 ring-brand-500/20"
		}
		b.WriteString(`<div class="relative flex flex-col rounded-2xl border bg-white p-6 dark:bg-white/[0.03] ` + border + `">`)
		if pl.Badge != "" {
			b.WriteString(`<div class="mb-3">` + r.renderBadge(locale, ui.Badge(ui.S(pl.Badge), "brand", "solid")) + `</div>`)
		}
		b.WriteString(`<h4 class="text-base font-semibold text-gray-900 dark:text-white">` + esc(r.txt(locale, pl.Name)) + `</h4>`)
		if !pl.Description.IsZero() {
			b.WriteString(`<p class="mt-1 text-xs text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, pl.Description)) + `</p>`)
		}
		b.WriteString(`<div class="mt-4 flex items-baseline gap-1"><span class="text-3xl font-bold text-gray-900 dark:text-white">` + esc(pl.Price) + `</span><span class="text-xs text-gray-500">` + esc(pl.Period) + `</span></div>`)
		b.WriteString(`<ul class="my-5 flex-1 space-y-2 text-xs text-gray-600 dark:text-gray-300">`)
		for _, f := range pl.Features {
			b.WriteString(`<li class="flex items-center gap-2"><span class="text-green-500">✓</span><span>` + esc(f) + `</span></li>`)
		}
		b.WriteString(`</ul>`)
		if pl.CTA != nil {
			b.WriteString(r.RenderNode(locale, *pl.CTA))
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderIntegrationCard(locale string, n ui.Node) string {
	ic := n.Icon
	if ic == "" {
		ic = "plugin"
	}
	var b strings.Builder
	b.WriteString(`<div class="flex flex-col justify-between rounded-2xl border border-gray-200 bg-white p-5 dark:border-gray-800 dark:bg-white/[0.03]">`)
	b.WriteString(`<div class="flex items-start justify-between gap-3"><div class="flex size-11 items-center justify-center rounded-xl bg-gray-100 text-brand-500 dark:bg-gray-800">` + iconSVG(ic, "size-5") + `</div>`)
	b.WriteString(r.renderToggle(locale, ui.Node{FieldName: n.FieldName, Checked: n.Checked, Label: ui.S("")}))
	b.WriteString(`</div><div class="mt-4"><h4 class="text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h4>`)
	b.WriteString(`<p class="mt-1 text-xs leading-relaxed text-gray-500 dark:text-gray-400">` + esc(r.txt(locale, n.Description)) + `</p></div>`)
	if len(n.Actions) > 0 {
		b.WriteString(`<div class="mt-4 flex flex-wrap gap-2 border-t border-gray-100 pt-3 dark:border-gray-800">` + r.renderChildren(locale, n.Actions) + `</div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func (r *Renderer) renderFileCard(locale string, n ui.Node) string {
	ic := n.Icon
	if ic == "" {
		ic = "folder"
	}
	pct := max(0, min(100, n.Percent))
	return `<div class="rounded-2xl border border-gray-200 bg-white p-5 dark:border-gray-800 dark:bg-white/[0.03]">
		<div class="flex items-center justify-between gap-2">
			<span class="flex size-10 items-center justify-center rounded-xl bg-brand-50 text-brand-500 dark:bg-brand-500/15 dark:text-brand-400">` + iconSVG(ic, "size-5") + `</span>
			` + r.renderBadge(locale, ui.Badge(ui.S(strconv.Itoa(pct)+"%"), n.Tone, "light")) + `
		</div>
		<h4 class="mt-4 text-sm font-semibold text-gray-800 dark:text-white/90">` + esc(r.txt(locale, n.Title)) + `</h4>
		<div class="mt-1 flex items-center justify-between text-xs text-gray-500 dark:text-gray-400"><span>` + esc(n.UsedText) + `</span><span>` + esc(n.TotalText) + `</span></div>
		<div class="mt-2.5 h-2 w-full overflow-hidden rounded-full bg-gray-100 dark:bg-gray-800"><div class="h-full rounded-full bg-brand-500" style="width:` + strconv.Itoa(pct) + `%"></div></div>
	</div>`
}

func (r *Renderer) renderProfileCard(locale string, n ui.Node) string {
	av := ui.AvatarSpec{Name: n.Name, Initials: n.Initials, Tone: "brand", Status: "online"}
	if n.AvatarSpec != nil {
		av = *n.AvatarSpec
	}
	var tagsHTML string
	for _, tg := range n.Tags {
		tagsHTML += r.renderBadge(locale, ui.Badge(ui.S(tg), "gray", "light"))
	}
	return `<div class="overflow-hidden rounded-2xl border border-gray-200 bg-white dark:border-gray-800 dark:bg-white/[0.03]">
		<div class="h-20 bg-gradient-to-r from-brand-500 via-brand-400 to-sky-400"></div>
		<div class="px-5 pb-5">
			<div class="-mt-8 flex flex-wrap items-end justify-between gap-3">
				<div class="rounded-full ring-4 ring-white dark:ring-gray-900">` + r.renderAvatarSpec(av, "lg") + `</div>
				<div class="flex gap-2">` + r.renderChildren(locale, n.Actions) + `</div>
			</div>
			<h4 class="mt-3 text-base font-semibold text-gray-900 dark:text-white">` + esc(av.Name) + `</h4>
			<p class="text-xs text-gray-500 dark:text-gray-400">` + esc(n.RoleText) + ` · ` + esc(n.Location) + `</p>
			<div class="mt-3 flex flex-wrap gap-1.5">` + tagsHTML + `</div>
		</div>
	</div>`
}

func (r *Renderer) renderInvoice(locale string, n ui.Node) string {
	var b strings.Builder
	b.WriteString(`<div class="overflow-hidden rounded-2xl border border-gray-200 bg-white p-6 dark:border-gray-800 dark:bg-white/[0.03]">`)
	b.WriteString(`<div class="flex flex-wrap items-start justify-between gap-4 border-b border-gray-100 pb-4 dark:border-gray-800">`)
	b.WriteString(`<div><div class="text-xs font-medium text-gray-400 uppercase">Invoice / Usage</div><h4 class="mt-0.5 font-mono text-lg font-bold text-gray-900 dark:text-white">` + esc(n.InvoiceID) + `</h4></div>`)
	b.WriteString(`<div class="text-right text-xs text-gray-500 dark:text-gray-400"><div>Issued: ` + esc(n.IssuedAt) + `</div><div class="mt-0.5 font-medium text-gray-800 dark:text-gray-200">` + esc(n.BilledTo) + `</div></div></div>`)
	b.WriteString(`<div class="mt-4 overflow-x-auto"><table class="w-full min-w-[400px] text-left text-xs"><thead class="border-b border-gray-100 text-gray-500 uppercase dark:border-gray-800"><tr><th class="py-2 pr-3">Item</th><th class="py-2 pr-3 text-right">Qty</th><th class="py-2 pr-3 text-right">Rate</th><th class="py-2 text-right">Amount</th></tr></thead><tbody class="divide-y divide-gray-100 dark:divide-gray-800">`)
	for _, it := range n.InvoiceItems {
		b.WriteString(`<tr><td class="py-2.5 pr-3 font-medium text-gray-800 dark:text-gray-200">` + esc(it.Name) + `</td><td class="py-2.5 pr-3 text-right font-mono">` + esc(it.Qty) + `</td><td class="py-2.5 pr-3 text-right font-mono">` + esc(it.UnitPrice) + `</td><td class="py-2.5 text-right font-mono font-semibold">` + esc(it.Amount) + `</td></tr>`)
	}
	b.WriteString(`</tbody></table></div>`)
	b.WriteString(`<div class="mt-4 ml-auto max-w-xs space-y-1.5 border-t border-gray-100 pt-3 text-xs dark:border-gray-800">`)
	b.WriteString(`<div class="flex justify-between text-gray-500"><span>Subtotal</span><span class="font-mono">` + esc(n.Subtotal) + `</span></div>`)
	b.WriteString(`<div class="flex justify-between text-gray-500"><span>Tax</span><span class="font-mono">` + esc(n.Tax) + `</span></div>`)
	b.WriteString(`<div class="flex justify-between text-sm font-bold text-gray-900 dark:text-white"><span>Total</span><span class="font-mono text-brand-600 dark:text-brand-400">` + esc(n.Total) + `</span></div>`)
	b.WriteString(`</div></div>`)
	return b.String()
}
