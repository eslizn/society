// Package panel is an Inertia admin panel. The host renders the page
// components at resources/js/pages/Panel by re-exporting this module's
// React pages, and registers resources from panel.New.
package panel

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/head"
	"go.laravel.com/inertia"
	"go.laravel.com/rate"
	"go.laravel.com/routing"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"
)

// Account is the signed-in user shown in the panel. It carries no secrets.
type Account struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Package installs one panel. Pass it to laravel.Options.Packages.
type Package struct {
	configure func(*Panel)
}

// New returns a panel. configure runs on every application start.
func New(configure func(*Panel)) *Package {
	return &Package{configure: configure}
}

// Register adds the panel's routes to the application.
func (pkg *Package) Register(app *laravel.Registrar) error {
	p := &Panel{
		Path:  "/",
		Brand: app.Config().App.Name,
	}
	if pkg.configure != nil {
		pkg.configure(p)
	}
	p.normalize()
	if p.Brand == "" {
		p.Brand = app.Config().App.Name
	}
	if err := p.ready(); err != nil {
		return err
	}

	app.Web(p.routes)

	return nil
}

// Panel is the admin mounted at Path.
type Panel struct {
	// Path is the URL prefix. "/" mounts the panel at the site root.
	Path string
	// Brand is the name in the sidebar.
	Brand string

	resolve         func(context.Context) *Account
	resources       []Resource
	pages           []page
	stats           func(context.Context) ([]Stat, error)
	search          func(context.Context, string) ([]SearchHit, error)
	gets            []extraRoute
	posts           []extraRoute
	accountSwitcher func(context.Context) *AccountSwitcherData
	translate       func(context.Context, string) string
}

type extraRoute struct {
	path   string
	handle func(*web.Request) *web.Response
}

// SearchHit is one global-search result.
type SearchHit struct {
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Href   string `json:"href"`
}

// Notification is a Filament-style flash toast. Status is one of
// "success", "danger", "warning" or "info".
type Notification struct {
	Status string `json:"status"`
	Title  string `json:"title"`
	Body   string `json:"body,omitempty"`
}

// FlashNotification queues a toast for the next page render.
func FlashNotification(r *web.Request, notification Notification) {
	inertia.Flash(r, "notification", notification)
}

// AccountOption is one selectable IM or social account shown in the sidebar switcher.
type AccountOption struct {
	ID           int64  `json:"id"`
	Platform     string `json:"platform,omitempty"`
	Kind         string `json:"kind"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name,omitempty"`
	Enabled      bool   `json:"enabled"`
	WriteEnabled bool   `json:"write_enabled"`
	Status       string `json:"status,omitempty"`
}

// AccountSwitcherData supplies the sidebar account switcher. CurrentID is the
// selected account's internal ID (0 when none is selected), CurrentName its
// label used as the navigation group heading.
type AccountSwitcherData struct {
	Accounts    []AccountOption
	CurrentID   int64
	CurrentName string
}

// PageOptions controls sidebar visibility, scoping, and dynamic badges for a page.
type PageOptions struct {
	Scoped  bool
	Hidden  bool
	Visible func(*web.Request) bool
	Badge   func(*web.Request) string
}

// page is a dashboard reached from the sidebar.
type page struct {
	key     string
	label   string
	icon    string
	sort    int
	scoped  bool
	hidden  bool
	visible func(*web.Request) bool
	badge   func(*web.Request) string
	handle  func(*web.Request) *web.Response
	stats   func(context.Context) ([]Stat, error)
	render  func(*web.Request) (string, inertia.Props, error)
}

// Stat is one number on the dashboard.
type Stat struct {
	Label string    `json:"label"`
	Value string    `json:"value"`
	Hint  string    `json:"hint"`
	Chart []float64 `json:"chart,omitempty"`
	Color string    `json:"color,omitempty"`
	Icon  string    `json:"icon,omitempty"`
}

// Stats supplies the dashboard overview. The function runs on each visit.
func (p *Panel) Stats(load func(context.Context) ([]Stat, error)) {
	p.stats = load
}

// ResolveUser supplies the account shown in the sidebar.
func (p *Panel) ResolveUser(resolve func(context.Context) *Account) {
	p.resolve = resolve
}

// AccountSwitcher supplies the sidebar account switcher choices and selection.
func (p *Panel) AccountSwitcher(load func(context.Context) *AccountSwitcherData) {
	p.accountSwitcher = load
}

// Translate registers an optional phrase translator for panel navigation, titles, and messages.
func (p *Panel) Translate(fn func(context.Context, string) string) {
	p.translate = fn
}

func (p *Panel) tr(ctx context.Context, text string) string {
	if p.translate == nil {
		return text
	}

	return p.translate(ctx, text)
}

// Resource adds a model to the panel.
func (p *Panel) Resource(resource Resource) {
	p.resources = append(p.resources, resource)
}

// Page adds a dashboard at Path/key. key is a single path segment.
func (p *Panel) Page(key, label, icon string, sort int, stats func(context.Context) ([]Stat, error)) {
	p.pages = append(p.pages, page{key: key, label: label, icon: icon, sort: sort, stats: stats})
}

// Search supplies global-search results for the sidebar field.
func (p *Panel) Search(load func(context.Context, string) ([]SearchHit, error)) {
	p.search = load
}

// Get adds an authenticated route under the panel path, before resource routes.
func (p *Panel) Get(path string, handle func(*web.Request) *web.Response) {
	p.gets = append(p.gets, extraRoute{path: path, handle: handle})
}

// Post adds an authenticated POST route under the panel path, before
// resource routes.
func (p *Panel) Post(path string, handle func(*web.Request) *web.Response) {
	p.posts = append(p.posts, extraRoute{path: path, handle: handle})
}

// View adds a dashboard that renders its own Inertia component.
// load returns the component name and props. The panel shell is added automatically.
func (p *Panel) View(key, label, icon string, sort int, load func(*web.Request) (string, inertia.Props, error)) {
	p.pages = append(p.pages, page{key: key, label: label, icon: icon, sort: sort, render: load})
}

// ViewPage adds a dashboard handled directly by handle, which renders with
// Render and may redirect or abort.
func (p *Panel) ViewPage(key, label, icon string, sort int, scoped bool, handle func(*web.Request) *web.Response) {
	p.ViewPageWithOptions(key, label, icon, sort, PageOptions{Scoped: scoped}, handle)
}

// ViewPageWithOptions adds a page with custom scoping, visibility, and badge callbacks.
func (p *Panel) ViewPageWithOptions(key, label, icon string, sort int, opts PageOptions, handle func(*web.Request) *web.Response) {
	p.pages = append(p.pages, page{
		key:     key,
		label:   label,
		icon:    icon,
		sort:    sort,
		scoped:  opts.Scoped,
		hidden:  opts.Hidden,
		visible: opts.Visible,
		badge:   opts.Badge,
		handle:  handle,
	})
}

func (p *Panel) normalize() {
	if strings.TrimSpace(p.Path) == "" {
		p.Path = "/"
	}
	if !strings.HasPrefix(p.Path, "/") {
		p.Path = "/" + p.Path
	}
	if p.Path != "/" {
		p.Path = strings.TrimRight(p.Path, "/")
	}
}

// URL joins path onto the panel mount. A root mount stays a single slash.
func (p *Panel) URL(path string) string {
	base := p.Path
	if base == "/" {
		base = ""
	}
	path = strings.Trim(path, "/")
	if path == "" {
		if base == "" {
			return "/"
		}

		return base
	}

	return base + "/" + path
}

func (p *Panel) ready() error {
	seen := map[string]bool{}
	for _, resource := range p.resources {
		if err := resource.validate(); err != nil {
			return err
		}
		key := resource.meta().Key
		if seen[key] {
			return fmt.Errorf("panel: resource %q is registered twice", key)
		}
		seen[key] = true
	}
	for _, page := range p.pages {
		if !identifier.MatchString(page.key) || seen[page.key] || page.key == "login" || page.key == "logout" {
			return fmt.Errorf("panel: page %q must be a unique lowercase identifier", page.key)
		}
		seen[page.key] = true
	}

	return nil
}

func (p *Panel) routes(route *routing.Router, _ *config.Config) {
	route.Middleware(auth.RedirectIfAuthenticated{}).Group(func(route *routing.Router) {
		route.Get(p.URL("login"), p.showLogin).Name("login")
		route.Post(p.URL("login"), p.login)
	})

	route.Prefix(p.Path).Middleware(auth.Authenticate{}).Group(func(route *routing.Router) {
		route.Get("", p.dashboard).Name("dashboard")
		route.Get("/search", p.findRecords)
		route.Post("/logout", p.logout).Name("panel.logout")
		for _, page := range p.pages {
			route.Get("/"+page.key, p.overview(page))
		}
		for _, extra := range p.gets {
			route.Get(extra.path, extra.handle)
		}
		for _, extra := range p.posts {
			route.Post(extra.path, extra.handle)
		}
		if len(p.resources) > 0 {
			route.Get("/{resource}", p.index).Name("panel.resources.index")
			route.Get("/{resource}/create", p.create).Name("panel.resources.create")
			route.Post("/{resource}", p.store).Name("panel.resources.store")
			route.Get("/{resource}/{record}/edit", p.edit).Name("panel.resources.edit")
			route.Put("/{resource}/{record}", p.update).Name("panel.resources.update")
			route.Delete("/{resource}/{record}", p.destroy).Name("panel.resources.destroy")
		}
	})
}

type shell struct {
	Brand            string          `json:"brand"`
	Path             string          `json:"path"`
	User             *Account        `json:"user"`
	Navigation       []navGroup      `json:"navigation"`
	Logout           string          `json:"logout"`
	Accounts         []AccountOption `json:"accounts"`
	CurrentAccountID int64           `json:"current_account_id"`
}

type navGroup struct {
	Group string    `json:"group"`
	Items []navItem `json:"items"`
}

type navItem struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Href  string `json:"href"`
	Icon  string `json:"icon"`
	Badge string `json:"badge,omitempty"`
	Exact bool   `json:"exact,omitempty"`
	group string
	sort  int
}

func (p *Panel) shell(r *web.Request) (shell, error) {
	var user *Account
	if p.resolve != nil {
		user = p.resolve(r)
	}

	var accountOptions []AccountOption
	var currentAccountID int64
	var currentAccountName string
	if p.accountSwitcher != nil {
		if data := p.accountSwitcher(r); data != nil {
			accountOptions = data.Accounts
			currentAccountID = data.CurrentID
			currentAccountName = data.CurrentName
		}
	}

	items := []navItem{{
		Key:   "welcome",
		Label: p.tr(r, "Welcome"),
		Href:  p.URL(""),
		Icon:  "home",
		Exact: true,
		group: "",
		sort:  -2,
	}}
	for _, page := range p.pages {
		if page.hidden {
			continue
		}
		group := ""
		href := p.URL(page.key)
		if page.scoped {
			if currentAccountID == 0 {
				continue
			}
			group = currentAccountName
			href += "?account=" + strconv.FormatInt(currentAccountID, 10)
		}
		if page.visible != nil && !page.visible(r) {
			continue
		}
		badge := ""
		if page.badge != nil {
			badge = page.badge(r)
		}
		items = append(items, navItem{
			Key:   page.key,
			Label: p.tr(r, page.label),
			Href:  href,
			Icon:  page.icon,
			Badge: badge,
			group: group,
			sort:  page.sort,
		})
	}
	for _, resource := range p.resources {
		meta := resource.meta()
		group := meta.Group
		if group == "" {
			group = p.tr(r, "Resources")
		}
		badge, err := resource.badge(r)
		if err != nil {
			return shell{}, err
		}
		items = append(items, navItem{
			Key:   meta.Key,
			Label: p.tr(r, meta.Label),
			Href:  p.URL(meta.Key),
			Icon:  meta.Icon,
			Badge: badge,
			group: group,
			sort:  meta.Sort,
		})
	}
	slices.SortStableFunc(items, func(a, b navItem) int {
		if rank := cmp.Compare(groupRank(a.group), groupRank(b.group)); rank != 0 {
			return rank
		}
		if rank := cmp.Compare(a.sort, b.sort); rank != 0 {
			return rank
		}

		return cmp.Compare(a.Label, b.Label)
	})

	order := []string{}
	grouped := map[string][]navItem{}
	for _, item := range items {
		if _, ok := grouped[item.group]; !ok {
			order = append(order, item.group)
		}
		grouped[item.group] = append(grouped[item.group], item)
	}

	navigation := make([]navGroup, 0, len(order))
	for _, group := range order {
		navigation = append(navigation, navGroup{Group: group, Items: grouped[group]})
	}

	return shell{
		Brand:            p.Brand,
		Path:             p.Path,
		User:             user,
		Navigation:       navigation,
		Logout:           p.URL("logout"),
		Accounts:         accountOptions,
		CurrentAccountID: currentAccountID,
	}, nil
}

// Render renders a page component with the panel shell, for handlers
// registered with ViewPage.
func (p *Panel) Render(r *web.Request, component, title string, props inertia.Props) *web.Response {
	return p.render(r, component, title, props)
}

func (p *Panel) render(r *web.Request, component, title string, props inertia.Props) *web.Response {
	head.Merge(r, head.Head{Title: p.tr(r, title)})
	inertia.ViewData(r, "filament", true)
	if props == nil {
		props = inertia.Props{}
	}
	navigation, err := p.shell(r)
	if err != nil {
		return web.Fail(err)
	}
	props["panel"] = navigation

	return inertia.Render(component, props)
}

func (p *Panel) findRecords(r *web.Request) *web.Response {
	query, err := r.Query[struct {
		Q string `json:"q"`
	}]()
	if err != nil {
		return web.Fail(err)
	}
	if p.search == nil || strings.TrimSpace(query.Q) == "" {
		return web.JSON([]SearchHit{})
	}
	hits, err := p.search(r, strings.TrimSpace(query.Q))
	if err != nil {
		return web.Fail(err)
	}
	if hits == nil {
		hits = []SearchHit{}
	}

	return web.JSON(hits)
}

type loginForm struct {
	Email    string `json:"email" transform:"lowercase"`
	Password string `json:"password"`
	Remember bool   `json:"remember"`
}

func (f *loginForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Email, rule.Required, rule.Email),
		rule.Field(&f.Password, rule.Required),
	)
}

func (p *Panel) showLogin(r *web.Request) *web.Response {
	return p.render(r, "Panel/Login", "Sign in", nil)
}

func (p *Panel) login(r *web.Request) *web.Response {
	form, err := r.Validate[loginForm]()
	if err != nil {
		return web.Fail(err)
	}

	limit := rate.PerMinute(5)
	key := "panel-login:" + form.Email + "|" + r.IP()
	if _, err := rate.Check(r, key, limit); err != nil {
		var tooMany *rate.TooManyAttemptsError
		if errors.As(err, &tooMany) {
			return web.Fail(tooMany.On("email", p.tr(r, "Too many login attempts. Please try again later.")))
		}

		return web.Fail(err)
	}

	if err := auth.Attempt(r, form.Email, form.Password, form.Remember); err != nil {
		if hitErr := rate.Hit(r, key, limit); hitErr != nil {
			return web.Fail(hitErr)
		}

		return web.Fail(err)
	}
	_ = rate.Clear(r, key)

	FlashNotification(r, Notification{Status: "success", Title: p.tr(r, "Signed in.")})

	return auth.RedirectIntendedRoute("dashboard")
}

func (p *Panel) logout(r *web.Request) *web.Response {
	if err := auth.Logout(r); err != nil {
		return web.Fail(err)
	}
	inertia.ClearHistory(r)

	return web.RedirectRoute("login")
}

func groupRank(group string) int {
	switch group {
	case "":
		return -1
	case "Shop":
		return 0
	case "HR":
		return 1
	case "Projects":
		return 2
	case "Blog":
		return 3
	default:
		return 4
	}
}

func (p *Panel) dashboard(r *web.Request) *web.Response {
	var stats []Stat
	if p.stats != nil {
		loaded, err := p.stats(r)
		if err != nil {
			return web.Fail(err)
		}
		stats = loaded
	}

	return p.render(r, "Panel/Dashboard", "Welcome", inertia.Props{"stats": stats})
}

func (p *Panel) overview(page page) func(*web.Request) *web.Response {
	return func(r *web.Request) *web.Response {
		if page.handle != nil {
			return page.handle(r)
		}
		if page.render != nil {
			component, props, err := page.render(r)
			if err != nil {
				return web.Fail(err)
			}

			return p.render(r, component, page.label, props)
		}
		var stats []Stat
		if page.stats != nil {
			loaded, err := page.stats(r)
			if err != nil {
				return web.Fail(err)
			}
			stats = loaded
		}

		return p.render(r, "Panel/Overview", page.label, inertia.Props{
			"heading": p.tr(r, page.label),
			"stats":   stats,
		})
	}
}

func (p *Panel) find(r *web.Request) (Resource, *web.Response) {
	key := r.PathValue("resource")
	for _, resource := range p.resources {
		if resource.meta().Key == key {
			return resource, nil
		}
	}

	return nil, web.Abort(http.StatusNotFound)
}

func (p *Panel) index(r *web.Request) *web.Response {
	resource, failed := p.find(r)
	if failed != nil {
		return failed
	}

	return resource.index(p, r)
}

func (p *Panel) create(r *web.Request) *web.Response {
	resource, failed := p.find(r)
	if failed != nil {
		return failed
	}

	return resource.create(p, r)
}

func (p *Panel) store(r *web.Request) *web.Response {
	resource, failed := p.find(r)
	if failed != nil {
		return failed
	}

	return resource.store(p, r)
}

func (p *Panel) edit(r *web.Request) *web.Response {
	resource, failed := p.find(r)
	if failed != nil {
		return failed
	}

	return resource.edit(p, r)
}

func (p *Panel) update(r *web.Request) *web.Response {
	resource, failed := p.find(r)
	if failed != nil {
		return failed
	}

	return resource.update(p, r)
}

func (p *Panel) destroy(r *web.Request) *web.Response {
	resource, failed := p.find(r)
	if failed != nil {
		return failed
	}

	return resource.destroy(p, r)
}
