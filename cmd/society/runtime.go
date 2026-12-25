package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/argos-io/argos/core/app"
	"github.com/argos-io/argos/core/server"
	"github.com/argos-io/argos/plugin/codec/httpjson"
	protocodec "github.com/argos-io/argos/plugin/codec/proto"
	"github.com/argos-io/argos/plugin/transport/ws"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/scheduler"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/ui"
	"github.com/eslizn/society/core/seam/webhook"
	"github.com/eslizn/society/core/security"
	"github.com/eslizn/society/plugin/auth/oauth"
	"github.com/eslizn/society/plugin/bridge"
	bridgews "github.com/eslizn/society/plugin/bridge/ws"
	"github.com/eslizn/society/plugin/builtin"
	mcpbridge "github.com/eslizn/society/plugin/mcp/bridge"
	connectrpc "github.com/eslizn/society/plugin/rpc/connect"
	gojascript "github.com/eslizn/society/plugin/script/goja"
	cbsstore "github.com/eslizn/society/plugin/storage/cbs"
	"github.com/eslizn/society/plugin/storage/memory"
	"github.com/eslizn/society/plugin/ui/web"
	"github.com/eslizn/society/provider/mock"
	"github.com/eslizn/society/provider/remote"
	"github.com/eslizn/society/provider/telegram"
	"github.com/eslizn/society/provider/tiktok"
	wechatoa "github.com/eslizn/society/provider/wechat_oa"
	xprovider "github.com/eslizn/society/provider/x"
)

// RuntimeOptions configures full Society v2 runtime assembly.
type RuntimeOptions struct {
	Config    ConfigLoadOptions
	Logger    *slog.Logger
	LogOutput io.Writer
}

// Runtime owns the fully assembled Society v2 composition root.
type Runtime struct {
	resolved  *ResolvedConfig
	logger    *slog.Logger
	store     storage.Store
	secretBox *security.SecretBox
	sched     *scheduler.CoreScheduler
	webhooks  *webhook.Router
	gojaScope *scope.Scope
	gojaRT    *gojascript.Runtime
	eng       *engine.Engine
	builtins  *builtin.Registry
	hub       *bridge.Hub
	oauthMgr  *oauth.Manager
	mcpBridge *mcpbridge.Bridge
	webSrv    *web.Server
	muxTr     *web.MuxServerTransport
	rpcSrv    *server.Server
	wsAddr    string
	argosApp  *app.App

	baseURL  string
	addr     string
	stopOnce sync.Once
}

// NewRuntime wires every Society v2 subsystem in deterministic dependency order
// with zero environment variable reads.
func NewRuntime(ctx context.Context, opts RuntimeOptions) (_ *Runtime, retErr error) {
	if ctx == nil {
		ctx = context.Background()
	}

	logger := opts.Logger
	if logger == nil {
		out := opts.LogOutput
		if out == nil {
			out = os.Stderr
		}
		logger = slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}

	// Track cleanup callbacks so any error during initialization tears down cleanly.
	var cleanups []func()
	defer func() {
		if retErr != nil {
			for i := len(cleanups) - 1; i >= 0; i-- {
				cleanups[i]()
			}
		}
	}()

	// Step 1: Resolve bootstrap config (layers 1, 2, 4, 5) to open storage backend.
	bootResolved, err := LoadConfig(ctx, opts.Config)
	if err != nil {
		return nil, fmt.Errorf("resolve bootstrap config: %w", err)
	}
	bootCfg := bootResolved.Config

	// Step 2: Open storage backend (memory default or CBS 6-table compact store).
	var (
		store          storage.Store
		storageSummary web.StorageSummary
	)
	switch bootCfg.Storage {
	case "memory":
		store = memory.New()
		storageSummary = web.StorageSummary{
			Driver:      "memory",
			RedactedDSN: ":memory:",
		}
	case "cbs":
		cs, openErr := cbsstore.Open(ctx, bootCfg.DSN)
		if openErr != nil {
			return nil, fmt.Errorf("open cbs storage: %w", openErr)
		}
		store = cs
		_, redacted := cbsstore.ClassifyAndRedactDSN(bootCfg.DSN)
		storageSummary = web.StorageSummary{
			Driver:      "cbs",
			RedactedDSN: redacted,
		}
	default:
		return nil, fmt.Errorf("unsupported storage driver %q", bootCfg.Storage)
	}
	cleanups = append(cleanups, func() { _ = store.Close() })

	// Step 3: Re-resolve full 5-layer config with Layer 3 persisted store hydrated.
	fullOpts := opts.Config
	fullOpts.PersistedStore = store
	fullOpts.ProbeCBSIfExists = false
	resolved, err := LoadConfig(ctx, fullOpts)
	if err != nil {
		return nil, fmt.Errorf("resolve 5-layer config: %w", err)
	}
	cfg := resolved.Config

	// Step 4: Initialize SecretBox (master key file or explicit dev plaintext fallback).
	var secretBox *security.SecretBox
	if cfg.SecretKeyFile != "" {
		sb, sbErr := security.LoadSecretBoxFromFile(cfg.SecretKeyFile)
		if sbErr != nil {
			return nil, fmt.Errorf("load secret key file %q: %w", cfg.SecretKeyFile, sbErr)
		}
		secretBox = sb
	} else {
		secretBox = security.NewPlaintextBox()
		logger.Warn("SecretBox is running in development plaintext mode; configure --secret-key-file for AES-256-GCM encryption at rest",
			"storage", cfg.Storage,
			"mode", "plaintext_dev",
		)
	}

	// Step 5: Construct core primitives (event bus, i18n catalog, UI registry, scheduler, webhook router).
	bus := event.NewBus()
	cat := i18n.NewCatalog(cfg.DefaultLocale)
	uiReg := ui.NewRegistry()
	sched := scheduler.NewCoreScheduler()
	whRouter := webhook.NewRouter("/webhooks")

	// Step 6: Bind TCP listener early so 127.0.0.1:0 resolves the actual port for BaseURL & Web UI.
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("listen %q: %w", cfg.Listen, err)
	}
	actualAddr := ln.Addr().String()
	baseURL := cfg.PublicBaseURL
	if baseURL == "" {
		baseURL = "http://" + actualAddr
	}
	listenerOwnedByMux := false
	cleanups = append(cleanups, func() {
		if !listenerOwnedByMux {
			_ = ln.Close()
		}
	})

	// Step 7: Construct Goja runtime + core Engine using late-bound host proxy to break cycle.
	gojaScope := scope.NewRoot("society.goja")
	cleanups = append(cleanups, func() { gojaScope.Close() })

	hostProxy := &engineHostProxy{}
	gojaRT := gojascript.New(gojascript.Options{
		RootScope:   gojaScope,
		Host:        hostProxy,
		Store:       store,
		KVStore:     store,
		Catalog:     cat,
		EvalTimeout: cfg.GojaTimeout,
	})
	cleanups = append(cleanups, func() { _ = gojaRT.Close(context.Background()) })

	eng, err := engine.New(engine.Options{
		Store:         store,
		SecretBox:     secretBox,
		EventBus:      bus,
		Catalog:       cat,
		UIRegistry:    uiReg,
		Scheduler:     sched,
		Webhooks:      whRouter,
		ScriptRuntime: gojaRT,
		BaseURL:       baseURL,
		Logger:        logger,
	})
	if err != nil {
		return nil, fmt.Errorf("init engine: %w", err)
	}
	hostProxy.Bind(eng)
	cleanups = append(cleanups, func() { _ = eng.Shutdown(context.Background()) })

	// Step 8: Register all 6 built-in Go providers onto Engine.
	builtinFactories := []provider.ProviderFactory{
		mock.NewFactory(),
		telegram.NewBotFactory(),
		telegram.NewMTProtoFactory(),
		wechatoa.NewFactory(),
		xprovider.NewFactory(),
		tiktok.NewFactory(),
	}
	for _, f := range builtinFactories {
		if _, regErr := eng.RegisterProvider(eng.RootScope(), f); regErr != nil {
			return nil, fmt.Errorf("register provider %q: %w", f.Descriptor().Type, regErr)
		}
	}

	// Step 9: Register built-in Go automation & safety plugins and restore persisted state.
	builtins, err := builtin.DefaultRegistry(eng.RootScope(), eng)
	if err != nil {
		return nil, fmt.Errorf("init builtin plugins: %w", err)
	}
	if err := builtins.SyncFromStore(ctx); err != nil {
		return nil, fmt.Errorf("sync builtin plugins: %w", err)
	}

	// Step 10: Sync persisted Goja plugins from storage.
	if err := gojaRT.SyncFromStore(ctx); err != nil {
		return nil, fmt.Errorf("sync goja plugins: %w", err)
	}

	// Step 11: Wire Remote Bridge Hub with provider/remote.NewFactory.
	hub, err := bridge.NewHub(
		eng,
		bridge.WithScope(eng.RootScope().Child("bridge")),
		bridge.WithFactoryBuilder(func(desc provider.ProviderDescriptor, disp bridge.Dispatcher) (provider.ProviderFactory, error) {
			return remote.NewFactory(desc, disp)
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("init remote bridge hub: %w", err)
	}
	cleanups = append(cleanups, func() { _ = hub.Close() })

	// Step 12: Wire OAuth 2.0 / OIDC manager (unmounted / open mode unless enabled).
	oauthMgr := oauth.NewManager(oauth.Options{
		RootScope: eng.RootScope().Child("oauth"),
		Store:     &oauthStoreAdapter{store: store, now: eng.Now},
		SecretBox: secretBox,
		ExemptPrefixes: []string{
			"/webhooks/",
			"/media/signed/",
		},
	})
	cleanups = append(cleanups, func() { oauthMgr.Close() })

	if err := oauthMgr.SyncFromStore(ctx); err != nil {
		logger.Warn("failed to sync persisted oauth config; continuing in open mode", "error", err)
	}
	if hasExplicitOAuthConfig(cfg, resolved.Sources) {
		oauthCfg := oauthMgr.Config()
		oauthCfg.Enabled = cfg.OAuthEnabled
		if cfg.OAuthProvider != "" {
			oauthCfg.Provider = cfg.OAuthProvider
		}
		if cfg.OAuthIssuerURL != "" {
			oauthCfg.IssuerURL = cfg.OAuthIssuerURL
		}
		if cfg.OAuthAuthURL != "" {
			oauthCfg.AuthURL = cfg.OAuthAuthURL
		}
		if cfg.OAuthTokenURL != "" {
			oauthCfg.TokenURL = cfg.OAuthTokenURL
		}
		if cfg.OAuthUserInfoURL != "" {
			oauthCfg.UserInfoURL = cfg.OAuthUserInfoURL
		}
		if cfg.OAuthRedirectURL != "" {
			oauthCfg.RedirectURL = cfg.OAuthRedirectURL
		}
		if cfg.OAuthClientID != "" {
			oauthCfg.ClientID = cfg.OAuthClientID
		}
		if cfg.OAuthClientSecret != "" {
			oauthCfg.ClientSecret = cfg.OAuthClientSecret
		}
		if cfg.OAuthSessionSecret != "" {
			oauthCfg.SessionSecret = cfg.OAuthSessionSecret
		}
		if len(cfg.OAuthScopes) > 0 {
			oauthCfg.Scopes = cfg.OAuthScopes
		}
		if len(cfg.OAuthAllowedUsers) > 0 {
			oauthCfg.AllowedUsers = cfg.OAuthAllowedUsers
		}
		if len(cfg.OAuthAllowedDomain) > 0 {
			oauthCfg.AllowedDomains = cfg.OAuthAllowedDomain
		}
		oauthCfg.CookieSecure = cfg.OAuthCookieSecure
		if _, err := oauthMgr.SaveConfig(ctx, oauthCfg); err != nil {
			return nil, fmt.Errorf("apply oauth config: %w", err)
		}
	}

	// Step 13: Assemble 3-way MuxServerTransport + Argos *server.Server.
	// Web UI server is bound immediately below before Start() begins accepting traffic.
	var webSrv *web.Server
	muxTr := web.NewMuxTransport(ln, web.MuxOptions{
		WebHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			webSrv.ServeHTTP(w, r)
		}),
		IsWebPath: func(p string) bool {
			return webSrv.IsWebPath(p)
		},
		WebhookHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			webSrv.WebhookHandler().ServeHTTP(w, r)
		}),
		WebhookPrefix: whRouter.Prefix(),
		SignedMediaHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			webSrv.SignedMediaHandler().ServeHTTP(w, r)
		}),
		SignedMediaPrefix: "/media/signed/",
		ExternalAPIEnabledFn: func() bool {
			return webSrv.ExternalAPIEnabled()
		},
		MCPEnabledFn: func() bool {
			return webSrv.MCPEnabled()
		},
	})
	listenerOwnedByMux = true
	cleanups = append(cleanups, func() { _ = muxTr.Close(context.Background()) })

	staticKeys := make([]connectrpc.StaticAPIKey, 0, len(cfg.APIKeys))
	for i, tok := range cfg.APIKeys {
		staticKeys = append(staticKeys, connectrpc.StaticAPIKey{
			KeyID: fmt.Sprintf("static-%d", i+1),
			Name:  fmt.Sprintf("config-%d", i+1),
			Token: tok,
		})
	}
	rpcOpts := []connectrpc.Option{
		connectrpc.WithAuth(connectrpc.AuthConfig{
			Store:       store,
			StaticKeys:  staticKeys,
			RequireAuth: cfg.RequireAPIAuth,
			Now:         eng.Now,
		}),
		connectrpc.WithBuiltins(builtins),
		connectrpc.WithLocale(cfg.DefaultLocale),
	}

	// Register ConnectRPC & gRPC first, then attach MCP, then add MCP before catch-all HTTP-JSON.
	rpcSrv := server.New(
		server.WithTransports(muxTr),
		server.WithProtocols(
			protocodec.NewConnectProtocol(),
			protocodec.NewGRPCProtocol(),
		),
		server.WithFilters(connectrpc.FilterSpecs(eng, rpcOpts...)...),
		server.WithLogger(logger),
	)
	if err := connectrpc.Register(rpcSrv, eng, rpcOpts...); err != nil {
		return nil, fmt.Errorf("register ConnectRPC services: %w", err)
	}
	if err := bridge.Register(rpcSrv, hub); err != nil {
		return nil, fmt.Errorf("register BridgeService: %w", err)
	}

	mcpBridge, err := mcpbridge.NewBridge(mcpbridge.Options{
		Engine:          eng,
		BuiltinRegistry: builtins,
		Server:          rpcSrv,
		ServerName:      "society-mcp",
		ServerVersion:   Version,
		StartDisabled:   !cfg.EnableMCP,
	})
	if err != nil {
		return nil, fmt.Errorf("init MCP bridge: %w", err)
	}
	// Protocol negotiation order matters: MCP (/mcp) MUST precede catch-all HTTP-JSON.
	rpcSrv.Negotiator().Add(mcpBridge.Protocol())
	rpcSrv.Negotiator().Add(httpjson.NewProtocol(httpjson.WithRegistry(protocodec.NewRegistry())))

	// Step 14: Construct Web SDUI Server wired to Engine, OAuth, MCP, Goja, Builtins, and Storage.
	extAPI := cfg.EnableExternalAPI
	mcpEn := cfg.EnableMCP
	webSrv = web.NewServer(web.Options{
		AppName:            "Society",
		Version:            Version,
		ListenAddr:         actualAddr,
		DefaultLocale:      cfg.DefaultLocale,
		Engine:             eng,
		RootScope:          eng.RootScope().Child("ui:web"),
		Catalog:            cat,
		Registry:           uiReg,
		Store:              store,
		SecretBox:          secretBox,
		Webhooks:           whRouter,
		ScriptRuntime:      gojaRT,
		BuiltinPlugins:     builtins,
		OAuthManager:       oauthMgr,
		MCPBridge:          mcpBridge,
		StorageInfo:        storageSummary,
		ExternalAPIEnabled: &extAPI,
		MCPEnabled:         &mcpEn,
		TrustProxy:         cfg.TrustProxy,
	})
	cleanups = append(cleanups, func() { _ = webSrv.Stop(context.Background()) })

	// Enforce higher-priority CLI flag / code_override toggles over persisted UI settings.
	if src := resolved.Sources["enable_external_api"]; src == SourceFlag || src == SourceCodeOverride {
		webSrv.SetExternalAPIEnabled(cfg.EnableExternalAPI)
	}
	if src := resolved.Sources["enable_mcp"]; src == SourceFlag || src == SourceCodeOverride {
		webSrv.SetMCPEnabled(cfg.EnableMCP)
	}

	// Step 15: Optional Connect WebSocket (RFC 008) bridge server.
	servers := []*server.Server{rpcSrv}
	var wsAddr string
	if cfg.EnableBridgeWS {
		wsOpts, wsTr, wsErr := bridgews.ServerOptions(
			cfg.WSListen,
			nil,
			ws.WithHeaderAllowList("authorization", "x-node-id", "x-bridge-token"),
		)
		if wsErr != nil {
			return nil, fmt.Errorf("listen bridge ws %q: %w", cfg.WSListen, wsErr)
		}
		cleanups = append(cleanups, func() { _ = wsTr.Close(context.Background()) })
		wsOpts = append(wsOpts,
			server.WithFilters(connectrpc.FilterSpecs(eng, rpcOpts...)...),
			server.WithLogger(logger),
		)
		wsSrv := server.New(wsOpts...)
		if err := bridge.Register(wsSrv, hub); err != nil {
			return nil, fmt.Errorf("register ws BridgeService: %w", err)
		}
		if err := bridgews.RegisterTunnel(wsSrv, bridge.NewService(hub).HandleTunnel); err != nil {
			return nil, fmt.Errorf("register ws BridgeService/Tunnel: %w", err)
		}
		servers = append(servers, wsSrv)
		wsAddr = wsTr.Addr()
	}

	// Step 16: Assemble Argos *app.App lifecycle container.
	argosApp := app.New(
		app.WithName("society"),
		app.WithVersion(Version),
		app.WithConfig(resolved.Store),
		app.WithDrainTimings(0, 5*time.Second),
		app.WithServers(servers...),
	)

	return &Runtime{
		resolved:  resolved,
		logger:    logger,
		store:     store,
		secretBox: secretBox,
		sched:     sched,
		webhooks:  whRouter,
		gojaScope: gojaScope,
		gojaRT:    gojaRT,
		eng:       eng,
		builtins:  builtins,
		hub:       hub,
		oauthMgr:  oauthMgr,
		mcpBridge: mcpBridge,
		webSrv:    webSrv,
		muxTr:     muxTr,
		rpcSrv:    rpcSrv,
		wsAddr:    wsAddr,
		argosApp:  argosApp,
		baseURL:   baseURL,
		addr:      actualAddr,
	}, nil
}

// Start starts the CoreScheduler and Argos App servers.
func (r *Runtime) Start(ctx context.Context) error {
	if r == nil {
		return errors.New("runtime is nil")
	}
	if err := r.sched.Start(ctx); err != nil {
		return fmt.Errorf("start scheduler: %w", err)
	}
	if err := r.argosApp.Start(ctx); err != nil {
		_ = r.sched.Stop(context.Background())
		return fmt.Errorf("start argos app: %w", err)
	}
	r.logger.Info("society v2 runtime started",
		"listen", r.addr,
		"base_url", r.baseURL,
		"storage", r.resolved.Config.Storage,
		"external_api", r.webSrv.ExternalAPIEnabled(),
		"mcp", r.webSrv.MCPEnabled(),
		"bridge_ws", r.wsAddr != "",
	)
	return nil
}

// Shutdown performs lossless graceful drain and teardown in reverse dependency order.
func (r *Runtime) Shutdown(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
	}
	var firstErr error
	record := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	r.stopOnce.Do(func() {
		// Signal all long-lived streaming handlers (SubscribeEvents, WatchAuth,
		// Bridge.WatchCommands, and Web SSE streams) to exit cleanly BEFORE
		// argosApp.Shutdown(ctx) drains active HTTP/RPC requests.
		if r.eng != nil {
			r.eng.BeginShutdown()
		}
		if r.hub != nil {
			r.hub.BeginShutdown()
		}
		if r.webSrv != nil {
			r.webSrv.BeginShutdown()
		}

		record(r.argosApp.Shutdown(ctx))
		record(r.hub.Close())
		record(r.webSrv.Stop(ctx))
		r.oauthMgr.Close()
		record(r.eng.Shutdown(ctx))
		r.gojaScope.Close()
		record(r.store.Close())
	})
	return firstErr
}

// Addr returns the bound TCP address (host:port) for the multiplexed HTTP/RPC/Web UI listener.
func (r *Runtime) Addr() string { return r.addr }

// BaseURL returns the resolved base URL (e.g. http://127.0.0.1:<port>).
func (r *Runtime) BaseURL() string { return r.baseURL }

// WSAddr returns the bound Connect WebSocket bridge listen address, if enabled.
func (r *Runtime) WSAddr() string { return r.wsAddr }

// Config returns the resolved Config snapshot.
func (r *Runtime) Config() Config { return r.resolved.Config }

// ResolvedConfig returns the full 5-layer ResolvedConfig with provenance entries.
func (r *Runtime) ResolvedConfig() *ResolvedConfig { return r.resolved }

// Engine returns the core orchestration Engine.
func (r *Runtime) Engine() *engine.Engine { return r.eng }

// Store returns the active persistence Store.
func (r *Runtime) Store() storage.Store { return r.store }

// BridgeHub returns the Remote Bridge Hub.
func (r *Runtime) BridgeHub() *bridge.Hub { return r.hub }

// WebServer returns the embedded TailAdmin SDUI Web Server.
func (r *Runtime) WebServer() *web.Server { return r.webSrv }

// MCPBridge returns the attached Argos MCP Streamable HTTP Bridge.
func (r *Runtime) MCPBridge() *mcpbridge.Bridge { return r.mcpBridge }

// GojaRuntime returns the Goja JavaScript plugin runtime.
func (r *Runtime) GojaRuntime() *gojascript.Runtime { return r.gojaRT }

// Builtins returns the built-in Go automation plugin registry.
func (r *Runtime) Builtins() *builtin.Registry { return r.builtins }

// OAuthManager returns the OAuth 2.0 / OIDC manager.
func (r *Runtime) OAuthManager() *oauth.Manager { return r.oauthMgr }

// App returns the Argos lifecycle container.
func (r *Runtime) App() *app.App { return r.argosApp }

func hasExplicitOAuthConfig(cfg Config, sources map[string]string) bool {
	if cfg.OAuthEnabled || cfg.OAuthClientID != "" || cfg.OAuthProvider != "" {
		return true
	}
	for k, src := range sources {
		if strings.HasPrefix(k, "oauth_") && src != SourceCodeDefault && src != SourcePersisted {
			return true
		}
	}
	return false
}

// oauthStoreAdapter adapts storage.ConfigStore to oauth.ConfigStore.
type oauthStoreAdapter struct {
	store storage.ConfigStore
	now   func() time.Time
}

func (a *oauthStoreAdapter) GetConfig(ctx context.Context, key string) (string, bool, error) {
	if a.store == nil {
		return "", false, nil
	}
	rev, err := a.store.GetConfig(ctx, key)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	return rev.ValueJSON, true, nil
}

func (a *oauthStoreAdapter) SetConfig(ctx context.Context, key, valueJSON string) error {
	if a.store == nil {
		return nil
	}
	now := time.Now()
	if a.now != nil {
		now = a.now()
	}
	_, err := a.store.SetConfig(ctx, key, valueJSON, "cli", now)
	return err
}

// engineHostProxy breaks the construction cycle between gojascript.Runtime and
// engine.Engine while exposing both script.HostAPI and optional Goja host
// extension interfaces (Catalog, Store, GetAccount, ListAccounts).
type engineHostProxy struct {
	eng atomic.Pointer[engine.Engine]
}

var _ script.HostAPI = (*engineHostProxy)(nil)

func (p *engineHostProxy) Bind(e *engine.Engine) { p.eng.Store(e) }

func (p *engineHostProxy) mustEngine() *engine.Engine {
	e := p.eng.Load()
	if e == nil {
		panic("society: engineHostProxy used before engine binding")
	}
	return e
}

func (p *engineHostProxy) EventBus() *event.Bus            { return p.mustEngine().EventBus() }
func (p *engineHostProxy) UIRegistry() *ui.Registry        { return p.mustEngine().UIRegistry() }
func (p *engineHostProxy) Scheduler() scheduler.Scheduler  { return p.mustEngine().Scheduler() }
func (p *engineHostProxy) PluginKV() storage.PluginKVStore { return p.mustEngine().PluginKV() }
func (p *engineHostProxy) Catalog() *i18n.Catalog          { return p.mustEngine().Catalog() }
func (p *engineHostProxy) Store() storage.Store            { return p.mustEngine().Store() }
func (p *engineHostProxy) Now() time.Time                  { return p.mustEngine().Now() }

func (p *engineHostProxy) GetAccount(ctx context.Context, accountID string) (domain.Account, error) {
	return p.mustEngine().GetAccount(ctx, accountID)
}

func (p *engineHostProxy) ListAccounts(ctx context.Context, filter storage.AccountFilter) ([]domain.Account, error) {
	return p.mustEngine().ListAccounts(ctx, filter)
}

func (p *engineHostProxy) SendMessage(ctx context.Context, accountID string, req provider.SendMessageRequest) (domain.Message, error) {
	return p.mustEngine().SendMessage(ctx, accountID, req)
}

func (p *engineHostProxy) PublishContent(ctx context.Context, accountID string, req provider.PublishContentRequest) (domain.Publication, error) {
	return p.mustEngine().PublishContent(ctx, accountID, req)
}

func (p *engineHostProxy) ReplyComment(ctx context.Context, accountID string, req provider.ReplyCommentRequest) (domain.Comment, error) {
	return p.mustEngine().ReplyComment(ctx, accountID, req)
}

func (p *engineHostProxy) RegisterProvider(sc *scope.Scope, factory provider.ProviderFactory) (scope.DisposeFunc, error) {
	return p.mustEngine().RegisterProvider(sc, factory)
}
