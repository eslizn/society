// Package web embeds the precompiled TailAdmin v4 + Alpine.js v3 + HTMX 2
// Server-Driven UI control plane for Society v2 with zero external JS build chain,
// a 3-way MuxServerTransport (Web UI / Webhooks & Signed Media / Argos RPC & MCP),
// reversible Cordis-style UI/i18n slots, and optional OAuth 2.0/OIDC protection.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/argos-io/argos/core/config"
	"github.com/argos-io/argos/core/plugin"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/ui"
	"github.com/eslizn/society/core/seam/webhook"
	"github.com/eslizn/society/core/security"
	"github.com/eslizn/society/plugin/auth/oauth"
	"github.com/eslizn/society/plugin/builtin"
	mcpbridge "github.com/eslizn/society/plugin/mcp/bridge"
)

//go:embed assets/*
var assetsFS embed.FS

//go:embed locales/*.json
var localesFS embed.FS

const (
	langCookieName   = "society_lang"
	maxActionBodyLen = 2 << 20 // 2 MiB
)

// StorageSummary describes redacted storage metadata shown on /settings.
type StorageSummary struct {
	Driver      string
	RedactedDSN string
}

// Options configures a Society v2 Web SDUI Server.
type Options struct {
	AppName            string
	Version            string
	ListenAddr         string
	DefaultLocale      string
	Engine             *engine.Engine
	RootScope          *scope.Scope
	Catalog            *i18n.Catalog
	Registry           *ui.Registry
	Store              storage.Store
	SecretBox          *security.SecretBox
	Webhooks           webhook.Registry
	ScriptRuntime      script.Runtime
	BuiltinPlugins     *builtin.Registry
	OAuthManager       *oauth.Manager
	MCPBridge          *mcpbridge.Bridge
	StorageInfo        StorageSummary
	ExternalAPIEnabled *bool // defaults to true if nil
	MCPEnabled         *bool // defaults to mcpBridge.Enabled() or false
	TrustProxy         bool
}

// Server serves the Society v2 TailAdmin SDUI console, static assets, HTMX actions,
// SSE live streams, and implements oauth.WebHost for reversible OAuth middleware mounting.
type Server struct {
	appName        string
	version        string
	listenAddr     string
	eng            *engine.Engine
	root           *scope.Scope
	catalog        *i18n.Catalog
	registry       *ui.Registry
	store          storage.Store
	secretBox      *security.SecretBox
	webhooks       webhook.Registry
	scriptRuntime  script.Runtime
	builtinPlugins *builtin.Registry
	oauthManager   *oauth.Manager
	mcpBridge      *mcpbridge.Bridge
	storageInfo    StorageSummary
	trustProxy     bool
	renderer       *Renderer
	assets         http.Handler

	extMu       sync.RWMutex
	nextExtID   uint64
	middlewares []middlewareEntry
	httpRoutes  []httpRouteEntry

	externalAPIEnabled atomic.Bool
	mcpEnabled         atomic.Bool

	streamCtx     context.Context
	cancelStreams context.CancelFunc
}

type middlewareEntry struct {
	token uint64
	mw    func(http.Handler) http.Handler
}

type httpRouteEntry struct {
	token  uint64
	prefix string
	h      http.Handler
}

// NewServer constructs a Society v2 Web UI Server with embedded locales, assets,
// all 6 core management pages, HTMX actions, and SSE live endpoints.
func NewServer(opts Options) *Server {
	if opts.AppName == "" {
		opts.AppName = "Society"
	}
	if opts.Version == "" {
		opts.Version = "2.0.0"
	}
	if opts.DefaultLocale == "" {
		opts.DefaultLocale = "zh-CN"
	}

	root := opts.RootScope
	if root == nil && opts.Engine != nil {
		root = opts.Engine.RootScope().Child("ui:web")
	}
	if root == nil {
		root = scope.NewRoot("ui:web")
	}

	cat := opts.Catalog
	if cat == nil {
		cat = i18n.NewCatalog(opts.DefaultLocale)
	}

	reg := opts.Registry
	if reg == nil && opts.Engine != nil {
		reg = opts.Engine.UIRegistry()
	}
	if reg == nil {
		reg = ui.NewRegistry()
	}

	st := opts.Store
	if st == nil && opts.Engine != nil {
		st = opts.Engine.Store()
	}

	sb := opts.SecretBox
	if sb == nil && opts.Engine != nil {
		sb = opts.Engine.SecretBox()
	}

	wh := opts.Webhooks
	if wh == nil && opts.Engine != nil {
		wh = opts.Engine.Webhooks()
	}

	sr := opts.ScriptRuntime
	if sr == nil && opts.Engine != nil {
		sr = opts.Engine.ScriptRuntime()
	}

	storageInfo := opts.StorageInfo
	if storageInfo.Driver == "" {
		storageInfo.Driver = "memory"
	}

	streamCtx, cancelStreams := context.WithCancel(context.Background())
	s := &Server{
		appName:        opts.AppName,
		version:        opts.Version,
		listenAddr:     opts.ListenAddr,
		eng:            opts.Engine,
		root:           root,
		catalog:        cat,
		registry:       reg,
		store:          st,
		secretBox:      sb,
		webhooks:       wh,
		scriptRuntime:  sr,
		builtinPlugins: opts.BuiltinPlugins,
		mcpBridge:      opts.MCPBridge,
		storageInfo:    storageInfo,
		trustProxy:     opts.TrustProxy,
		renderer:       NewRenderer(cat, reg),
		streamCtx:      streamCtx,
		cancelStreams:  cancelStreams,
	}

	// Default protocol toggles: ConnectRPC enabled by default, MCP follows bridge or false.
	extDefault := true
	if opts.ExternalAPIEnabled != nil {
		extDefault = *opts.ExternalAPIEnabled
	}
	s.externalAPIEnabled.Store(extDefault)

	mcpDefault := false
	if opts.MCPEnabled != nil {
		mcpDefault = *opts.MCPEnabled
	} else if opts.MCPBridge != nil {
		mcpDefault = opts.MCPBridge.Enabled()
	}
	s.mcpEnabled.Store(mcpDefault)

	// Restore persisted UI runtime settings from storage.ConfigStore if present.
	s.restorePersistedSettings(context.Background())

	s.loadBuiltinLocales()

	om := opts.OAuthManager
	if om == nil {
		if resolved, ok := scope.Resolve(s.root, oauth.ManagerKey); ok && resolved != nil {
			om = resolved
		} else {
			var cfgAdapter oauth.ConfigStore
			if s.store != nil {
				cfgAdapter = &oauthConfigStoreAdapter{store: s.store, now: s.now}
			}
			om = oauth.NewManager(oauth.Options{
				RootScope: s.root,
				Store:     cfgAdapter,
				SecretBox: s.secretBox,
				Host:      s,
				ExemptPrefixes: []string{
					"/webhooks/",
					"/media/signed/",
				},
			})
		}
	}
	s.oauthManager = om
	s.oauthManager.AttachHost(s)
	s.root.Effect(scope.Provide(s.root, oauth.ManagerKey, s.oauthManager))

	sub, err := fs.Sub(assetsFS, "assets")
	if err == nil {
		s.assets = http.StripPrefix("/assets/", http.FileServer(http.FS(sub)))
	}

	s.registerCorePagesAndActions()
	return s
}

func (s *Server) now() time.Time {
	if s.eng != nil {
		return s.eng.Now()
	}
	return time.Now()
}

func (s *Server) restorePersistedSettings(ctx context.Context) {
	if s.store == nil {
		return
	}
	entries, err := s.store.ListConfig(ctx, "ui.")
	if err != nil {
		return
	}
	for _, e := range entries {
		switch e.Key {
		case "ui.external_api_enabled":
			var v bool
			if json.Unmarshal([]byte(e.ValueJSON), &v) == nil {
				s.externalAPIEnabled.Store(v)
			}
		case "ui.mcp_enabled":
			var v bool
			if json.Unmarshal([]byte(e.ValueJSON), &v) == nil {
				s.SetMCPEnabled(v)
			}
		case "ui.default_locale":
			var loc string
			if json.Unmarshal([]byte(e.ValueJSON), &loc) == nil && loc != "" {
				s.catalog.SetDefaultLocale(loc)
			}
		}
	}
}

func (s *Server) loadBuiltinLocales() {
	for _, loc := range []string{"zh-CN", "en-US"} {
		data, err := localesFS.ReadFile("locales/" + loc + ".json")
		if err != nil {
			continue
		}
		var flat map[string]string
		if err := json.Unmarshal(data, &flat); err != nil {
			continue
		}
		s.root.Effect(s.catalog.RegisterStrings("", loc, flat))
	}
}

// Verify compile-time conformance to oauth.WebHost.
var _ oauth.WebHost = (*Server)(nil)

// Registry exposes the UI Registry for Go/Goja/declarative plugin extensions.
func (s *Server) Registry() *ui.Registry { return s.registry }

// Catalog exposes the i18n Catalog.
func (s *Server) Catalog() *i18n.Catalog { return s.catalog }

// RootScope exposes the UI root Scope.
func (s *Server) RootScope() *scope.Scope { return s.root }

// OAuthManager exposes the optional OAuth 2.0 / OIDC manager.
func (s *Server) OAuthManager() *oauth.Manager { return s.oauthManager }

// TrustProxy reports whether proxy forwarding headers are trusted for origin/host checks.
func (s *Server) TrustProxy() bool { return s.trustProxy }

// ExternalAPIEnabled reports whether ConnectRPC/gRPC/HTTP-JSON API endpoints are currently enabled.
func (s *Server) ExternalAPIEnabled() bool { return s.externalAPIEnabled.Load() }

// SetExternalAPIEnabled toggles the live external ConnectRPC API endpoint switch.
func (s *Server) SetExternalAPIEnabled(v bool) { s.externalAPIEnabled.Store(v) }

// MCPEnabled reports whether the same-port /mcp endpoint is currently enabled.
func (s *Server) MCPEnabled() bool { return s.mcpEnabled.Load() }

// SetMCPEnabled toggles the live same-port /mcp endpoint flag and syncs with mcpBridge if attached.
func (s *Server) SetMCPEnabled(v bool) {
	s.mcpEnabled.Store(v)
	if s.mcpBridge != nil {
		s.mcpBridge.SetEnabled(v)
	}
}

// MuxOptions returns a pre-wired 3-way MuxOptions connecting Web UI, dynamic Webhooks,
// HMAC-signed media downloads, and live ConnectRPC/MCP protocol switches.
func (s *Server) MuxOptions() MuxOptions {
	whPrefix := "/webhooks"
	if s.webhooks != nil && s.webhooks.Prefix() != "" {
		whPrefix = s.webhooks.Prefix()
	}
	return MuxOptions{
		WebHandler:           s,
		IsWebPath:            s.IsWebPath,
		WebhookHandler:       s.WebhookHandler(),
		WebhookPrefix:        whPrefix,
		SignedMediaHandler:   s.SignedMediaHandler(),
		SignedMediaPrefix:    "/media/signed/",
		ExternalAPIEnabledFn: s.ExternalAPIEnabled,
		MCPEnabledFn:         s.MCPEnabled,
	}
}

// ListenMux binds a single 3-way MuxServerTransport on addr.
func (s *Server) ListenMux(addr string) (*MuxServerTransport, error) {
	return ListenMux(addr, s.MuxOptions())
}

// WebhookHandler returns the dynamic Scope-bound webhook router handler.
func (s *Server) WebhookHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.webhooks == nil {
			http.NotFound(w, r)
			return
		}
		s.webhooks.ServeHTTP(w, r)
	})
}

// SignedMediaHandler serves GET/HEAD /media/signed/{token} with HMAC-SHA256 verification
// and X-Content-Type-Options: nosniff, bypassing internal API and Web UI OAuth gates.
func (s *Server) SignedMediaHandler() http.Handler {
	return http.HandlerFunc(s.handleSignedMedia)
}

func (s *Server) handleSignedMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token := strings.TrimPrefix(r.URL.Path, "/media/signed/")
	token = strings.TrimSpace(token)
	if token == "" || strings.Contains(token, "/") {
		http.Error(w, "invalid media token", http.StatusForbidden)
		return
	}
	if s.eng == nil {
		http.Error(w, "media signer unavailable", http.StatusServiceUnavailable)
		return
	}
	digest, err := s.eng.VerifySignedMediaToken(token)
	if err != nil {
		http.Error(w, "invalid or expired media token", http.StatusForbidden)
		return
	}
	rc, meta, err := s.eng.DownloadBlob(r.Context(), digest)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "failed to load media blob", http.StatusInternalServerError)
		return
	}
	defer func() { _ = rc.Close() }()

	ct := strings.TrimSpace(meta.MimeType)
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=60")
	if meta.SizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(meta.SizeBytes, 10))
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, rc)
	}
}

func (s *Server) shellOpts() shellOptions {
	return shellOptions{
		AppName:         s.appName,
		Version:         s.version,
		PlaintextSecret: s.secretBox != nil && s.secretBox.IsPlaintext(),
	}
}

// RenderStandalonePage renders a centered unauthenticated TailAdmin page without sidebar chrome.
func (s *Server) RenderStandalonePage(locale, title string, node ui.Node) string {
	body := s.renderer.RenderNode(locale, node)
	return s.renderer.renderStandaloneShell(locale, title, body, s.shellOpts())
}

// RegisterMiddleware attaches a reversible HTTP middleware executed around web routes (after /healthz).
func (s *Server) RegisterMiddleware(sc *scope.Scope, mw func(http.Handler) http.Handler) scope.DisposeFunc {
	if mw == nil {
		return func() {}
	}
	s.extMu.Lock()
	s.nextExtID++
	tok := s.nextExtID
	s.middlewares = append(s.middlewares, middlewareEntry{token: tok, mw: mw})
	s.extMu.Unlock()

	var once sync.Once
	dispose := func() {
		once.Do(func() {
			s.extMu.Lock()
			defer s.extMu.Unlock()
			for i, rec := range s.middlewares {
				if rec.token == tok {
					s.middlewares = append(s.middlewares[:i], s.middlewares[i+1:]...)
					return
				}
			}
		})
	}
	if sc != nil {
		sc.Effect(dispose)
	}
	return dispose
}

// RegisterHTTPRoute mounts a reversible HTTP handler under prefix (e.g. "/auth/" also matches "/auth").
func (s *Server) RegisterHTTPRoute(sc *scope.Scope, prefix string, h http.Handler) scope.DisposeFunc {
	if prefix == "" || h == nil {
		return func() {}
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	s.extMu.Lock()
	s.nextExtID++
	tok := s.nextExtID
	s.httpRoutes = append(s.httpRoutes, httpRouteEntry{token: tok, prefix: prefix, h: h})
	s.extMu.Unlock()

	var once sync.Once
	dispose := func() {
		once.Do(func() {
			s.extMu.Lock()
			defer s.extMu.Unlock()
			for i, rec := range s.httpRoutes {
				if rec.token == tok {
					s.httpRoutes = append(s.httpRoutes[:i], s.httpRoutes[i+1:]...)
					return
				}
			}
		})
	}
	if sc != nil {
		sc.Effect(dispose)
	}
	return dispose
}

func (s *Server) lookupHTTPRoute(path string) http.Handler {
	s.extMu.RLock()
	defer s.extMu.RUnlock()
	for i := len(s.httpRoutes) - 1; i >= 0; i-- {
		rec := s.httpRoutes[i]
		if strings.HasPrefix(path, rec.prefix) {
			return rec.h
		}
		if strings.HasSuffix(rec.prefix, "/") && path == strings.TrimSuffix(rec.prefix, "/") {
			return rec.h
		}
	}
	return nil
}

// IsWebPath reports whether path belongs to the embedded Web UI plane.
func (s *Server) IsWebPath(path string) bool {
	if path == "/" || path == "/healthz" || path == "/favicon.ico" ||
		strings.HasPrefix(path, "/assets/") ||
		strings.HasPrefix(path, "/ui/") ||
		strings.HasPrefix(path, "/p/") ||
		path == "/auth" || strings.HasPrefix(path, "/auth/") {
		return true
	}
	if s.lookupHTTPRoute(path) != nil {
		return true
	}
	_, ok := s.registry.LookupPage(path)
	return ok
}

// NegotiateLocale resolves locale from ?lang= query -> society_lang cookie -> Accept-Language -> default.
func (s *Server) NegotiateLocale(r *http.Request) string {
	var preferred []string
	if q := r.URL.Query().Get("lang"); q != "" {
		preferred = append(preferred, q)
	}
	if ck, err := r.Cookie(langCookieName); err == nil && ck.Value != "" {
		preferred = append(preferred, ck.Value)
	}
	return s.catalog.Negotiate(r.Header.Get("Accept-Language"), preferred...)
}

// ServeHTTP serves /healthz directly, applies registered middlewares, and dispatches web routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/healthz" {
		s.handleHealthz(w, r)
		return
	}
	s.extMu.RLock()
	var mws []func(http.Handler) http.Handler
	if len(s.middlewares) > 0 {
		mws = make([]func(http.Handler) http.Handler, len(s.middlewares))
		for i, rec := range s.middlewares {
			mws[i] = rec.mw
		}
	}
	s.extMu.RUnlock()
	if len(mws) == 0 {
		s.serveInner(w, r)
		return
	}
	var h http.Handler = http.HandlerFunc(s.serveInner)
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	h.ServeHTTP(w, r)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte("ok\n"))
	}
}

func (s *Server) serveInner(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/favicon.ico":
		w.WriteHeader(http.StatusNoContent)
		return
	case strings.HasPrefix(path, "/assets/"):
		if s.assets != nil {
			w.Header().Set("Cache-Control", "public, max-age=3600")
			s.assets.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
		return
	case path == "/ui/lang":
		s.handleLangSwitch(w, r)
		return
	}
	if h := s.lookupHTTPRoute(path); h != nil {
		h.ServeHTTP(w, r)
		return
	}
	switch {
	case path == "/ui/stream/events":
		s.handleEventsSSE(w, r)
		return
	case strings.HasPrefix(path, "/ui/stream/auth/"):
		s.handleAuthSSE(w, r)
		return
	case strings.HasPrefix(path, "/ui/actions/"):
		s.handleAction(w, r)
		return
	}

	locale := s.NegotiateLocale(r)
	page, ok := s.registry.LookupPage(path)
	if !ok {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		body := s.renderer.RenderNode(locale, ui.Node{
			Kind:        ui.KindEmptyState,
			Icon:        "warning",
			Title:       ui.S("404 — Page Not Found"),
			Description: ui.S("No page or dynamic plugin is currently mounted at " + path),
			Actions:     []ui.Node{{Kind: ui.KindButton, Label: ui.T("ui.nav.overview"), Variant: "primary", Href: "/"}},
		})
		_, _ = w.Write([]byte(s.renderer.renderShell(r.Context(), locale, path, "404", body, s.registry.Pages(), s.shellOpts())))
		return
	}

	form := map[string]string{}
	for k, v := range r.URL.Query() {
		if len(v) > 0 {
			form[k] = v[0]
		}
	}
	node, err := page.Render(&ui.Request{Ctx: r.Context(), Locale: locale, Path: path, Form: form})
	var bodyHTML string
	if err != nil {
		bodyHTML = s.renderer.RenderNode(locale, ui.Alert("error", ui.S("Render Error"), ui.S(err.Error())))
	} else {
		bodyHTML = s.renderer.RenderNode(locale, node)
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	title := page.Title.Resolve(s.catalog, locale)
	_, _ = w.Write([]byte(s.renderer.renderShell(r.Context(), locale, path, title, bodyHTML, s.registry.Pages(), s.shellOpts())))
}

func (s *Server) handleLangSwitch(w http.ResponseWriter, r *http.Request) {
	loc := i18n.NormalizeLocale(r.URL.Query().Get("set"))
	if loc != "zh-CN" && loc != "en-US" {
		loc = s.catalog.DefaultLocale()
	}
	http.SetCookie(w, &http.Cookie{
		Name:     langCookieName,
		Value:    loc,
		Path:     "/",
		MaxAge:   365 * 24 * 3600,
		SameSite: http.SameSiteLaxMode,
	})
	next := r.URL.Query().Get("next")
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		next = "/"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func matchesAllowedHost(targetHost string, r *http.Request, trustProxy bool) bool {
	if strings.EqualFold(targetHost, r.Host) {
		return true
	}
	if trustProxy {
		if xfh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xfh != "" {
			first := strings.TrimSpace(strings.Split(xfh, ",")[0])
			if first != "" && strings.EqualFold(targetHost, first) {
				return true
			}
		}
	}
	return false
}

func (s *Server) isSameOriginActionRequest(r *http.Request) (bool, string) {
	if !s.trustProxy {
		if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
			if sfs != "same-origin" && sfs != "none" {
				return false, "cross-origin action forbidden"
			}
		}
		if orig := strings.TrimSpace(r.Header.Get("Origin")); orig != "" {
			u, err := url.Parse(orig)
			if err != nil || !strings.EqualFold(u.Host, r.Host) {
				return false, "origin mismatch forbidden"
			}
		}
		return true, ""
	}
	if orig := strings.TrimSpace(r.Header.Get("Origin")); orig != "" {
		u, err := url.Parse(orig)
		if err != nil || !matchesAllowedHost(u.Host, r, true) {
			return false, "origin mismatch forbidden"
		}
		return true, ""
	}
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		if sfs != "same-origin" && sfs != "same-site" && sfs != "none" {
			return false, "cross-origin action forbidden"
		}
	}
	return true, ""
}

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if ok, reason := s.isSameOriginActionRequest(r); !ok {
		http.Error(w, reason, http.StatusForbidden)
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/ui/actions/")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		http.Error(w, "invalid action path", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxActionBodyLen)
	if err := r.ParseForm(); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid form body", http.StatusBadRequest)
		return
	}
	form := make(map[string]string, len(r.Form))
	for k, vals := range r.Form {
		if len(vals) > 0 {
			form[k] = vals[0]
		}
	}
	locale := s.NegotiateLocale(r)
	resp, ok, err := s.registry.InvokeAction(parts[0], parts[1], &ui.Request{
		Ctx:    r.Context(),
		Locale: locale,
		Path:   r.URL.Path,
		Form:   form,
	})
	if !ok {
		http.Error(w, "action not found", http.StatusNotFound)
		return
	}
	if err != nil {
		triggerToast(w, err.Error(), "error")
		w.Header().Set("HX-Reswap", "none")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	if !resp.ToastMsg.IsZero() {
		tone := resp.Tone
		if tone == "" {
			tone = "info"
		}
		triggerToast(w, resp.ToastMsg.Resolve(s.catalog, locale), tone)
	}
	if resp.Redirect != "" {
		w.Header().Set("HX-Redirect", resp.Redirect)
	}
	if resp.PushURL != "" {
		w.Header().Set("HX-Push-Url", resp.PushURL)
	}
	if resp.Refresh || resp.Type == ui.ResponseReload {
		w.Header().Set("HX-Reswap", "none")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")

		rawTarget := ""
		switch {
		case strings.TrimSpace(resp.RefreshPath) != "":
			rawTarget = resp.RefreshPath
			if resp.PushURL == "" {
				w.Header().Set("HX-Push-Url", resp.RefreshPath)
			}
		case strings.TrimSpace(r.Header.Get("HX-Current-URL")) != "":
			rawTarget = r.Header.Get("HX-Current-URL")
		default:
			rawTarget = r.Header.Get("Referer")
		}
		targetPath, targetForm := parseTargetURL(rawTarget)

		var out strings.Builder
		out.WriteString(`<div id="ui-overlay" hx-swap-oob="innerHTML"></div>`)
		if targetPath != "" && strings.HasPrefix(targetPath, "/") && !strings.HasPrefix(targetPath, "//") {
			page, found := s.registry.LookupPage(targetPath)
			if !found && strings.HasPrefix(targetPath, "/p/") {
				targetPath = "/plugins"
				targetForm = map[string]string{}
				w.Header().Set("HX-Push-Url", "/plugins")
				page, found = s.registry.LookupPage("/plugins")
			}
			if found {
				node, rerr := page.Render(&ui.Request{
					Ctx:    r.Context(),
					Locale: locale,
					Path:   targetPath,
					Form:   targetForm,
				})
				var bodyHTML string
				if rerr != nil {
					bodyHTML = s.renderer.RenderNode(locale, ui.Alert("error", ui.S("Render Error"), ui.S(rerr.Error())))
				} else {
					bodyHTML = s.renderer.RenderNode(locale, node)
				}
				out.WriteString(`<div id="page-content" hx-swap-oob="innerHTML">`)
				out.WriteString(bodyHTML)
				out.WriteString(`</div><nav id="sidebar-nav" hx-swap-oob="innerHTML">`)
				out.WriteString(s.renderer.renderSidebarNav(locale, targetPath, s.registry.Pages()))
				out.WriteString(`</nav>`)
			}
		}
		out.WriteString(`<div id="header-user-slot" hx-swap-oob="innerHTML">`)
		out.WriteString(s.renderer.renderHeaderUserSlotInner(r.Context(), locale, targetPath))
		out.WriteString(`</div>`)
		_, _ = w.Write([]byte(out.String()))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if resp.Node == nil {
		w.Header().Set("HX-Reswap", "none")
		return
	}
	switch resp.Type {
	case ui.ResponseModal:
		_, _ = w.Write([]byte(s.renderer.renderModal(locale, *resp.Node, true)))
	case ui.ResponseDrawer:
		_, _ = w.Write([]byte(s.renderer.renderDrawer(locale, *resp.Node, true)))
	default:
		_, _ = w.Write([]byte(s.renderer.RenderNode(locale, *resp.Node)))
	}
}

// handleEventsSSE streams live domain events as Server-Sent Events on /ui/stream/events.
func (s *Server) handleEventsSSE(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.eng == nil {
		http.Error(w, "engine unavailable", http.StatusServiceUnavailable)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	q := r.URL.Query()
	var cursor int64
	if raw := strings.TrimSpace(q.Get("cursor")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			cursor = n
		}
	}
	filter := storage.EventFilter{}
	if v := strings.TrimSpace(q.Get("account_id")); v != "" {
		filter.AccountIDs = []string{v}
	}
	if v := strings.TrimSpace(q.Get("platform")); v != "" {
		filter.Platforms = []string{v}
	}
	if v := strings.TrimSpace(q.Get("topic")); v != "" {
		filter.Topics = []string{v}
	}

	streamCtx, cancelStream := s.streamContext(r.Context())
	defer cancelStream()
	if streamCtx.Err() != nil {
		return
	}

	ch, err := s.eng.SubscribeEvents(streamCtx, engine.SubscribeOptions{
		Cursor:            cursor,
		Filter:            filter,
		IncludeBackfill:   cursor > 0 || q.Get("backfill") == "1",
		HeartbeatInterval: 15 * time.Second,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	for {
		select {
		case <-streamCtx.Done():
			return
		case frame, open := <-ch:
			if !open {
				return
			}
			if frame.Event != nil {
				raw, _ := json.Marshal(frame.Event)
				_, _ = fmt.Fprintf(w, "id: %d\nevent: message\ndata: %s\n\n", frame.Event.Cursor, raw)
				flusher.Flush()
			} else if frame.Control != nil {
				raw, _ := json.Marshal(frame.Control)
				_, _ = fmt.Fprintf(w, "event: control\ndata: %s\n\n", raw)
				flusher.Flush()
			}
		}
	}
}

// handleAuthSSE streams interactive auth challenge updates on /ui/stream/auth/{accountID}.
func (s *Server) handleAuthSSE(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.eng == nil {
		http.Error(w, "engine unavailable", http.StatusServiceUnavailable)
		return
	}
	accountID := strings.TrimPrefix(r.URL.Path, "/ui/stream/auth/")
	accountID = strings.Trim(strings.TrimSpace(accountID), "/")
	if accountID == "" {
		http.Error(w, "account_id is required", http.StatusBadRequest)
		return
	}
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	streamCtx, cancelStream := s.streamContext(r.Context())
	defer cancelStream()
	if streamCtx.Err() != nil {
		return
	}

	ch, err := s.eng.WatchAuth(streamCtx, accountID, sessionID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": auth-stream\n\n")
	flusher.Flush()

	for {
		select {
		case <-streamCtx.Done():
			return
		case step, open := <-ch:
			if !open {
				return
			}
			raw, _ := json.Marshal(step)
			_, _ = fmt.Fprintf(w, "event: auth\ndata: %s\n\n", raw)
			flusher.Flush()
		}
	}
}

func (s *Server) streamContext(reqCtx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(reqCtx)
	if s.streamCtx == nil {
		return ctx, cancel
	}
	stopWatch := context.AfterFunc(s.streamCtx, cancel)
	return ctx, func() {
		stopWatch()
		cancel()
	}
}

func parseTargetURL(raw string) (string, map[string]string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", map[string]string{}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", map[string]string{}
	}
	path := u.Path
	if path == "" && u.Host != "" {
		path = "/"
	}
	form := map[string]string{}
	for k, v := range u.Query() {
		if len(v) > 0 {
			form[k] = v[0]
		}
	}
	return path, form
}

func triggerToast(w http.ResponseWriter, msg, tone string) {
	payload, err := json.Marshal(map[string]any{
		"harness:toast": map[string]string{
			"message": msg,
			"tone":    tone,
		},
	})
	if err == nil {
		w.Header().Set("HX-Trigger", string(payload))
	}
}

func (s *Server) renderSlotNodes(req *ui.Request, slot string) []ui.Node {
	if s.registry == nil {
		return nil
	}
	entries := s.registry.SlotEntries(slot)
	if len(entries) == 0 {
		return nil
	}
	out := make([]ui.Node, 0, len(entries))
	for _, entry := range entries {
		node, err := entry.Render(req)
		if err != nil {
			continue
		}
		out = append(out, node)
	}
	return out
}

func (s *Server) registerCorePagesAndActions() {
	s.registerOverviewAndProviders()
	s.registerAccountsPageAndActions()
	s.registerActivityPageAndActions()
	s.registerPluginsPageAndActions()
	s.registerSettingsPageAndActions()
}

// ConfigSchema returns the Argos JSON Schema for Web UI plugin settings.
func (s *Server) ConfigSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"default_locale": {"type": "string", "enum": ["zh-CN", "en-US"], "default": "zh-CN", "title": "Default Locale"},
			"external_api_enabled": {"type": "boolean", "default": true, "title": "Enable ConnectRPC API"},
			"mcp_enabled": {"type": "boolean", "default": false, "title": "Enable MCP Server"}
		}
	}`)
}

// Descriptor exposes the Society v2 Web UI Server as a stateless Argos plugin Descriptor.
func Descriptor(opts Options) *plugin.Descriptor {
	tmp := &Server{}
	return &plugin.Descriptor{
		Ref:          plugin.Ref{Kind: plugin.Kind("ui"), Name: "web"},
		Version:      "2.0.0",
		Description:  "Embedded TailAdmin v4 Server-Driven UI control plane for Society v2 with 3-way MuxServerTransport",
		ConfigPrefix: "ui",
		ConfigSchema: tmp.ConfigSchema(),
		New: func(_ context.Context, cfg config.Decoder, _ plugin.Resolver) (plugin.Instance, error) {
			o := opts
			if cfg != nil {
				if loc := cfg.String("default_locale", o.DefaultLocale); loc != "" {
					o.DefaultLocale = loc
				}
			}
			return NewServer(o), nil
		},
	}
}

// BeginShutdown cancels all active long-lived SSE streams (/ui/stream/events,
// /ui/stream/auth/*) so HTTP servers can drain immediately without waiting for
// client disconnects. Safe to call multiple times.
func (s *Server) BeginShutdown() {
	if s.cancelStreams != nil {
		s.cancelStreams()
	}
}

// Stop releases the Server's RootScope effects when managed by *app.App.
func (s *Server) Stop(_ context.Context) error {
	s.BeginShutdown()
	if s.oauthManager != nil {
		s.oauthManager.Close()
	}
	if s.root != nil {
		s.root.Close()
	}
	return nil
}

// oauthConfigStoreAdapter bridges storage.ConfigStore to oauth.ConfigStore.
type oauthConfigStoreAdapter struct {
	store storage.ConfigStore
	now   func() time.Time
}

func (a *oauthConfigStoreAdapter) GetConfig(ctx context.Context, key string) (string, bool, error) {
	rev, err := a.store.GetConfig(ctx, key)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	return rev.ValueJSON, true, nil
}

func (a *oauthConfigStoreAdapter) SetConfig(ctx context.Context, key, valueJSON string) error {
	_, err := a.store.SetConfig(ctx, key, valueJSON, "ui/oauth", a.now())
	return err
}
