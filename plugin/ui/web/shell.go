package web

import (
	"context"
	"strings"

	"github.com/eslizn/society/core/seam/ui"
)

type shellOptions struct {
	AppName         string
	Version         string
	PlaintextSecret bool
}

func (r *Renderer) renderHeaderUserSlotInner(ctx context.Context, locale, activePath string) string {
	if r.registry == nil {
		return ""
	}
	entries := r.registry.SlotEntries(ui.SlotHeaderUser)
	if len(entries) == 0 {
		return ""
	}
	var b strings.Builder
	for _, entry := range entries {
		node, err := entry.Render(&ui.Request{Ctx: ctx, Locale: locale, Path: activePath})
		if err != nil {
			continue
		}
		b.WriteString(r.RenderNode(locale, node))
	}
	return b.String()
}

func (r *Renderer) renderToastStack() string {
	return `  <!-- Toast Stack -->
  <div class="pointer-events-none fixed top-4 right-4 z-999999 flex max-w-sm flex-col gap-2" aria-live="polite">
    <template x-for="toast in $store.ui.toasts" :key="toast.id">
      <div class="pointer-events-auto flex items-start gap-2.5 rounded-xl border px-4 py-3 text-sm font-medium shadow-theme-lg transition"
        :class="{
          'border-green-200 bg-white text-green-700 dark:border-green-500/30 dark:bg-gray-900 dark:text-green-400': toast.tone === 'success',
          'border-red-200 bg-white text-red-700 dark:border-red-500/30 dark:bg-gray-900 dark:text-red-400': toast.tone === 'error',
          'border-amber-200 bg-white text-amber-700 dark:border-amber-500/30 dark:bg-gray-900 dark:text-amber-400': toast.tone === 'warning',
          'border-gray-200 bg-white text-gray-800 dark:border-gray-700 dark:bg-gray-900 dark:text-gray-100': !toast.tone || toast.tone === 'info'
        }">
        <span class="mt-1.5 size-2 shrink-0 rounded-full"
          :class="{
            'bg-green-500': toast.tone === 'success',
            'bg-red-500': toast.tone === 'error',
            'bg-amber-500': toast.tone === 'warning',
            'bg-sky-500': !toast.tone || toast.tone === 'info'
          }"></span>
        <span class="min-w-0 flex-1 break-words" x-text="toast.message"></span>
        <button type="button" @click="$store.ui.toasts = $store.ui.toasts.filter(t => t.id !== toast.id)"
          aria-label="Dismiss"
          class="shrink-0 rounded-lg p-1 text-gray-400 transition hover:bg-black/5 hover:text-gray-700 dark:hover:bg-white/10 dark:hover:text-gray-200">` + iconSVG("close", "size-3.5") + `</button>
      </div>
    </template>
  </div>`
}

func (r *Renderer) renderSidebarNav(locale, activePath string, pages []ui.PageSpec) string {
	var navMenu, navPlugins, navSystem strings.Builder
	for _, p := range pages {
		if p.Group == "hidden" {
			continue
		}
		active := p.Path == activePath || (p.Path == "/plugins" && strings.HasPrefix(activePath, "/plugins/"))
		itemCls := "menu-item-inactive"
		iconCls := "menu-item-icon-inactive"
		if active {
			itemCls = "menu-item-active"
			iconCls = "menu-item-icon-active"
		}
		title := esc(r.txt(locale, p.Title))
		ic := p.Icon
		if ic == "" {
			ic = "plugin"
		}
		badgeHTML := ""
		if p.Badge != "" {
			badgeHTML = `<span x-show="!sidebarToggle || window.innerWidth < 1280" class="ml-auto rounded-full bg-brand-50 px-2 py-0.5 text-[10px] font-semibold text-brand-600 uppercase dark:bg-brand-500/15 dark:text-brand-400">` + esc(p.Badge) + `</span>`
		}
		link := `<li><a href="` + escAttr(p.Path) + `" data-nav-label="` + escAttr(strings.ToLower(r.txt(locale, p.Title))) + `" class="group menu-item ` + itemCls + `">` +
			`<span class="` + iconCls + `">` + iconSVG(ic, "size-5 shrink-0") + `</span>` +
			`<span class="truncate" :class="sidebarToggle ? 'xl:hidden' : ''">` + title + `</span>` +
			badgeHTML + `</a></li>`
		switch p.Group {
		case "menu":
			navMenu.WriteString(link)
		case "system":
			navSystem.WriteString(link)
		default:
			navPlugins.WriteString(link)
		}
	}

	var pluginsSection string
	if navPlugins.Len() > 0 {
		pluginsSection = `<div class="mt-6">
			<h3 class="mb-3 px-3 text-xs font-medium tracking-wider text-gray-400 uppercase" :class="sidebarToggle ? 'xl:hidden' : ''">` + esc(r.t(locale, "ui.nav.group.plugins")) + `</h3>
			<ul class="flex flex-col gap-1">` + navPlugins.String() + `</ul>
		</div>`
	}

	return `<div>
          <h3 class="mb-3 px-3 text-xs font-medium tracking-wider text-gray-400 uppercase" :class="sidebarToggle ? 'xl:hidden' : ''">` + esc(r.t(locale, "ui.nav.group.menu")) + `</h3>
          <ul class="flex flex-col gap-1">` + navMenu.String() + `</ul>
        </div>
        ` + pluginsSection + `
        <div class="mt-6">
          <h3 class="mb-3 px-3 text-xs font-medium tracking-wider text-gray-400 uppercase" :class="sidebarToggle ? 'xl:hidden' : ''">` + esc(r.t(locale, "ui.nav.group.system")) + `</h3>
          <ul class="flex flex-col gap-1">` + navSystem.String() + `</ul>
        </div>`
}

func (r *Renderer) renderPlaintextBanner(locale string, enabled bool) string {
	if !enabled {
		return ""
	}
	return `<div id="secretbox-plaintext-banner" role="alert" class="border-b border-amber-300 bg-amber-50 px-4 py-2.5 text-xs text-amber-900 sm:px-6 dark:border-amber-500/40 dark:bg-amber-500/10 dark:text-amber-200">
        <div class="mx-auto flex max-w-[1536px] items-center gap-2.5">
          ` + iconSVG("warning", "size-4 shrink-0 text-amber-600 dark:text-amber-400") + `
          <span class="font-semibold">` + esc(r.t(locale, "ui.security.plaintext_title")) + `:</span>
          <span class="min-w-0 flex-1">` + esc(r.t(locale, "ui.security.plaintext_desc")) + `</span>
        </div>
      </div>`
}

func (r *Renderer) renderShell(ctx context.Context, locale, activePath, pageTitle, bodyHTML string, pages []ui.PageSpec, opts shellOptions) string {
	nextLang := "en-US"
	nextLangLabel := "EN"
	curLangLabel := "中文"
	if locale == "en-US" {
		nextLang = "zh-CN"
		nextLangLabel = "中文"
		curLangLabel = "EN"
	}

	return `<!doctype html>
<html lang="` + escAttr(locale) + `">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>` + esc(pageTitle) + ` — ` + esc(opts.AppName) + `</title>
  <link rel="icon" type="image/svg+xml" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E%3Crect width='32' height='32' rx='8' fill='%23465fff'/%3E%3Cpath d='M16 6l2.6 7.4L26 16l-7.4 2.6L16 26l-2.6-7.4L6 16l7.4-2.6L16 6z' fill='%23fff'/%3E%3C/svg%3E">
  <script>
    (function() {
      try {
        var dark = JSON.parse(localStorage.getItem('darkMode') || 'false');
        if (dark) document.documentElement.classList.add('dark');
      } catch (e) {}
    })();
  </script>
  <link rel="stylesheet" href="/assets/tailadmin.min.css">
  <script defer src="/assets/vendor.min.js"></script>
</head>
<body class="bg-gray-50 font-outfit text-gray-800 antialiased dark:bg-gray-950 dark:text-gray-100"
  x-data="{
    darkMode: JSON.parse(localStorage.getItem('darkMode') || 'false'),
    sidebarToggle: false,
    navQuery: '',
    toggleDark() {
      this.darkMode = !this.darkMode;
      localStorage.setItem('darkMode', JSON.stringify(this.darkMode));
      document.documentElement.classList.toggle('dark', this.darkMode);
      window.harnessSyncIslands && window.harnessSyncIslands(this.darkMode);
    }
  }"
  x-init="document.documentElement.classList.toggle('dark', darkMode); window.harnessSyncIslands && window.harnessSyncIslands(darkMode);">

  <div class="flex h-screen overflow-hidden">
    <!-- Mobile Backdrop -->
    <div x-show="sidebarToggle" x-cloak @click="sidebarToggle = false"
      class="fixed inset-0 z-99 bg-gray-900/50 backdrop-blur-xs xl:hidden" aria-hidden="true"></div>

    <!-- TailAdmin Sidebar -->
    <aside :class="sidebarToggle ? 'translate-x-0 xl:w-22.5' : '-translate-x-full'"
      class="fixed top-0 left-0 z-9999 flex h-screen w-72.5 shrink-0 flex-col border-r border-gray-200 bg-white px-5 transition-all duration-300 xl:static xl:translate-x-0 dark:border-gray-800 dark:bg-gray-900"
      aria-label="Sidebar navigation">
      <!-- Brand Header -->
      <div class="flex h-20 items-center justify-between gap-3">
        <a href="/" class="flex items-center gap-3 overflow-hidden">
          <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-brand-500 text-white shadow-theme-sm">
            ` + iconSVG("sparkles", "size-5") + `
          </span>
          <div class="min-w-0" :class="sidebarToggle ? 'xl:hidden' : ''">
            <div class="truncate text-lg font-bold tracking-tight text-gray-900 dark:text-white">` + esc(opts.AppName) + `</div>
            <div class="truncate text-xs text-gray-400">` + esc(r.t(locale, "ui.brand.subtitle")) + ` · ` + esc(opts.Version) + `</div>
          </div>
        </a>
      </div>

      <!-- Nav Scroll Container -->
      <nav id="sidebar-nav" class="no-scrollbar flex flex-1 flex-col overflow-y-auto py-4">
        ` + r.renderSidebarNav(locale, activePath, pages) + `
      </nav>

      <!-- Footer Status Card -->
      <div :class="sidebarToggle ? 'xl:hidden' : ''" class="mb-5 rounded-2xl border border-gray-200 bg-gray-50 p-4 dark:border-gray-800 dark:bg-white/[0.03]">
        <div class="flex items-center justify-between gap-2">
          <span class="inline-flex items-center gap-1.5 text-xs font-semibold text-gray-800 dark:text-white/90">
            <span class="size-2 rounded-full bg-green-500"></span>
            ` + esc(r.t(locale, "ui.header.ready")) + `
          </span>
          <span class="font-mono text-[11px] text-gray-400">v2</span>
        </div>
        <p class="mt-1.5 text-[11px] leading-relaxed text-gray-500 dark:text-gray-400">` + esc(r.t(locale, "ui.header.ready_hint")) + `</p>
      </div>
    </aside>

    <!-- Main Content Shell -->
    <div class="relative flex flex-1 flex-col overflow-x-hidden overflow-y-auto">
      ` + r.renderPlaintextBanner(locale, opts.PlaintextSecret) + `
      <!-- Sticky TailAdmin Header -->
      <header class="sticky top-0 z-50 flex h-20 w-full shrink-0 items-center justify-between gap-3 border-b border-gray-200 bg-white/95 px-4 backdrop-blur-sm sm:px-6 dark:border-gray-800 dark:bg-gray-900/95"
        @keydown.window="(e) => { if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); $refs.navSearch?.focus(); } }">
        <div class="flex min-w-0 items-center gap-3 sm:gap-4">
          <button type="button" @click="sidebarToggle = !sidebarToggle"
            aria-label="` + escAttr(r.t(locale, "ui.header.toggle_sidebar")) + `"
            class="inline-flex size-10 shrink-0 items-center justify-center rounded-[10px] border border-gray-300 bg-transparent text-gray-600 shadow-theme-xs transition hover:bg-gray-50 hover:text-gray-900 dark:border-gray-700 dark:bg-gray-800 dark:text-gray-300 dark:hover:bg-gray-700/60">
            ` + iconSVG("menu", "size-5") + `
          </button>

          <div class="relative hidden w-72 sm:block lg:w-96">
            <span class="pointer-events-none absolute top-1/2 left-3.5 -translate-y-1/2 text-gray-400">` + iconSVG("search", "size-4") + `</span>
            <input x-ref="navSearch" x-model="navQuery" type="text"
              @keydown.enter="const first = Array.from(document.querySelectorAll('aside nav a[data-nav-label]')).find(a => a.dataset.navLabel.includes(navQuery.toLowerCase())); if (first) window.location.href = first.href;"
              placeholder="` + escAttr(r.t(locale, "ui.header.search")) + `"
              class="h-10 w-full rounded-[10px] border border-gray-200 bg-gray-50/70 pr-14 pl-10 text-sm text-gray-800 outline-none placeholder:text-gray-400 focus:border-brand-300 focus:bg-white focus:ring-3 focus:ring-brand-500/20 dark:border-gray-700 dark:bg-gray-800/80 dark:text-white/90">
            <kbd class="pointer-events-none absolute top-1/2 right-2.5 -translate-y-1/2 rounded border border-gray-200 bg-white px-1.5 py-0.5 text-[10px] font-medium text-gray-400 dark:border-gray-700 dark:bg-gray-900">⌘K</kbd>
          </div>
        </div>

        <div class="flex items-center gap-2.5">
          <!-- Language Switcher -->
          <a href="/ui/lang?set=` + escAttr(nextLang) + `&next=` + escAttr(activePath) + `"
            title="` + escAttr(r.t(locale, "ui.header.lang")) + `"
            class="inline-flex h-10 items-center gap-1.5 rounded-[10px] border border-gray-300 bg-transparent px-3 text-xs font-semibold text-gray-700 shadow-theme-xs transition hover:bg-gray-50 dark:border-gray-700 dark:bg-gray-800 dark:text-gray-200 dark:hover:bg-gray-700/60">
            ` + iconSVG("globe", "size-4 text-brand-500") + `
            <span>` + esc(curLangLabel) + `</span>
            <span class="text-gray-400">→ ` + esc(nextLangLabel) + `</span>
          </a>

          <!-- Theme Toggler -->
          <button type="button" @click="toggleDark()"
            aria-label="` + escAttr(r.t(locale, "ui.header.toggle_theme")) + `"
            class="inline-flex size-10 items-center justify-center rounded-[10px] border border-gray-300 bg-transparent text-gray-700 shadow-theme-xs transition hover:bg-gray-50 dark:border-gray-700 dark:bg-gray-800 dark:text-gray-200 dark:hover:bg-gray-700/60">
            <span x-show="darkMode" x-cloak>` + iconSVG("sun", "size-5 text-amber-400") + `</span>
            <span x-show="!darkMode">` + iconSVG("moon", "size-5 text-gray-600") + `</span>
          </button>

          <div id="header-user-slot" class="flex items-center gap-2">` + r.renderHeaderUserSlotInner(ctx, locale, activePath) + `</div>
        </div>
      </header>

      <!-- Page Body -->
      <main id="main-view" class="mx-auto w-full max-w-[1536px] flex-1 p-4 pb-16 md:p-6">
        <div id="page-content">` + bodyHTML + `</div>
      </main>
    </div>
  </div>

  <!-- Dynamic HTMX Modal / Drawer Injection Point -->
  <div id="ui-overlay"></div>

` + r.renderToastStack() + `
</body>
</html>`
}

func (r *Renderer) renderStandaloneShell(locale, pageTitle, bodyHTML string, opts shellOptions) string {
	nextLang := "en-US"
	nextLangLabel := "EN"
	curLangLabel := "中文"
	if locale == "en-US" {
		nextLang = "zh-CN"
		nextLangLabel = "中文"
		curLangLabel = "EN"
	}

	return `<!doctype html>
<html lang="` + escAttr(locale) + `">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>` + esc(pageTitle) + ` — ` + esc(opts.AppName) + `</title>
  <link rel="icon" type="image/svg+xml" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E%3Crect width='32' height='32' rx='8' fill='%23465fff'/%3E%3Cpath d='M16 6l2.6 7.4L26 16l-7.4 2.6L16 26l-2.6-7.4L6 16l7.4-2.6L16 6z' fill='%23fff'/%3E%3C/svg%3E">
  <script>
    (function() {
      try {
        var dark = JSON.parse(localStorage.getItem('darkMode') || 'false');
        if (dark) document.documentElement.classList.add('dark');
      } catch (e) {}
    })();
  </script>
  <link rel="stylesheet" href="/assets/tailadmin.min.css">
  <script defer src="/assets/vendor.min.js"></script>
</head>
<body class="bg-gray-50 font-outfit text-gray-800 antialiased dark:bg-gray-950 dark:text-gray-100"
  x-data="{
    darkMode: JSON.parse(localStorage.getItem('darkMode') || 'false'),
    toggleDark() {
      this.darkMode = !this.darkMode;
      localStorage.setItem('darkMode', JSON.stringify(this.darkMode));
      document.documentElement.classList.toggle('dark', this.darkMode);
      window.harnessSyncIslands && window.harnessSyncIslands(this.darkMode);
    }
  }"
  x-init="document.documentElement.classList.toggle('dark', darkMode); window.harnessSyncIslands && window.harnessSyncIslands(darkMode);">

  <div class="relative flex h-screen flex-col overflow-y-auto px-4 py-6 sm:px-6">
    <div class="flex w-full items-center justify-between gap-3">
      <div class="flex items-center gap-3">
        <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-brand-500 text-white shadow-theme-sm">
          ` + iconSVG("sparkles", "size-5") + `
        </span>
        <div>
          <div class="text-lg font-bold tracking-tight text-gray-900 dark:text-white">` + esc(opts.AppName) + `</div>
          <div class="text-xs text-gray-400">` + esc(r.t(locale, "ui.brand.subtitle")) + ` · ` + esc(opts.Version) + `</div>
        </div>
      </div>

      <div class="flex items-center gap-2.5">
        <a href="/ui/lang?set=` + escAttr(nextLang) + `&next=/"
          title="` + escAttr(r.t(locale, "ui.header.lang")) + `"
          class="inline-flex h-10 items-center gap-1.5 rounded-[10px] border border-gray-300 bg-transparent px-3 text-xs font-semibold text-gray-700 shadow-theme-xs transition hover:bg-gray-50 dark:border-gray-700 dark:bg-gray-800 dark:text-gray-200 dark:hover:bg-gray-700/60">
          ` + iconSVG("globe", "size-4 text-brand-500") + `
          <span>` + esc(curLangLabel) + `</span>
          <span class="text-gray-400">→ ` + esc(nextLangLabel) + `</span>
        </a>
        <button type="button" @click="toggleDark()"
          aria-label="` + escAttr(r.t(locale, "ui.header.toggle_theme")) + `"
          class="inline-flex size-10 items-center justify-center rounded-[10px] border border-gray-300 bg-transparent text-gray-700 shadow-theme-xs transition hover:bg-gray-50 dark:border-gray-700 dark:bg-gray-800 dark:text-gray-200 dark:hover:bg-gray-700/60">
          <span x-show="darkMode" x-cloak>` + iconSVG("sun", "size-5 text-amber-400") + `</span>
          <span x-show="!darkMode">` + iconSVG("moon", "size-5 text-gray-600") + `</span>
        </button>
      </div>
    </div>

    <main class="mx-auto flex w-full max-w-md flex-1 items-center justify-center py-6">
      <div class="w-full">` + bodyHTML + `</div>
    </main>
  </div>

` + r.renderToastStack() + `
</body>
</html>`
}
