package web

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/argos-io/argos/core/transport"
	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/ui"
	"github.com/eslizn/society/core/security"
	"github.com/eslizn/society/plugin/builtin"
	mcpbridge "github.com/eslizn/society/plugin/mcp/bridge"
	"github.com/eslizn/society/plugin/storage/memory"
)

// stubProviderFactory implements provider.ProviderFactory for testing accounts,
// ConfigSchema secret preservation, AuthPort, MessagingPort, PublishingPort, and WebhookInboundPort.
type stubProviderFactory struct {
	mu           sync.Mutex
	lastCfg      map[string]provider.AccountConfig
	webhookHits  int
	authSessions map[string]chan domain.AuthChallenge
}

func newStubProviderFactory() *stubProviderFactory {
	return &stubProviderFactory{
		lastCfg:      make(map[string]provider.AccountConfig),
		authSessions: make(map[string]chan domain.AuthChallenge),
	}
}

func (f *stubProviderFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:        "test.stub",
		Platform:    "test",
		DisplayName: "Stub IM Platform",
		Description: "Deterministic test provider with secret config and webhook support",
		Version:     "1.0.0",
		StaticCaps: capability.NewSet(
			capability.AuthQR,
			capability.MessagingSend,
			capability.PublishText,
			capability.WebhookInbound,
		),
		ConfigSchema: json.RawMessage(`{
			"type": "object",
			"required": ["bot_token"],
			"properties": {
				"bot_token": {"type": "string", "secret": true, "title": "Bot Token"},
				"endpoint": {"type": "string", "default": "https://api.test.local", "title": "Endpoint"}
			}
		}`),
	}
}

func (f *stubProviderFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	f.mu.Lock()
	f.lastCfg[cfg.AccountID] = cfg
	f.mu.Unlock()
	return &stubDriver{
		factory: f,
		cfg:     cfg,
		evCh:    make(chan domain.EventEnvelope, 8),
	}, nil
}

func (f *stubProviderFactory) capturedConfig(accountID string) (provider.AccountConfig, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.lastCfg[accountID]
	return c, ok
}

type stubDriver struct {
	factory *stubProviderFactory
	cfg     provider.AccountConfig
	evCh    chan domain.EventEnvelope
}

func (d *stubDriver) Descriptor() provider.ProviderDescriptor { return d.factory.Descriptor() }
func (d *stubDriver) Start(context.Context) error             { return nil }
func (d *stubDriver) Stop(context.Context) error              { return nil }
func (d *stubDriver) Health(context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline}
}
func (d *stubDriver) ResolveCapabilities(context.Context) capability.Report {
	return capability.NewReport(d.Descriptor().StaticCaps.Slice()...)
}
func (d *stubDriver) Events() <-chan domain.EventEnvelope { return d.evCh }

func (d *stubDriver) StartAuth(_ context.Context, _ provider.StartAuthRequest) (domain.AuthChallenge, error) {
	ch := make(chan domain.AuthChallenge, 2)
	d.factory.mu.Lock()
	d.factory.authSessions["sess-1"] = ch
	d.factory.mu.Unlock()
	return domain.AuthChallenge{
		SessionID: "sess-1",
		AccountID: d.cfg.AccountID,
		Kind:      domain.AuthStepKindQRCode,
		Prompt:    "Scan test QR code",
		QRCodeURL: "https://test.local/qr/123",
	}, nil
}

func (d *stubDriver) SubmitAuth(_ context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{
		SessionID: sub.SessionID,
		AccountID: d.cfg.AccountID,
		Kind:      domain.AuthStepKindCompleted,
		Prompt:    "Done",
	}, nil
}

func (d *stubDriver) WatchAuth(_ context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	d.factory.mu.Lock()
	ch := d.factory.authSessions[sessionID]
	d.factory.mu.Unlock()
	if ch == nil {
		ch = make(chan domain.AuthChallenge)
		close(ch)
	}
	return ch, nil
}

func (d *stubDriver) Logout(context.Context) error { return nil }

func (d *stubDriver) SendMessage(_ context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	return domain.Message{
		MessageID:  "msg-1",
		AccountID:  d.cfg.AccountID,
		TargetID:   req.TargetID,
		Kind:       req.Kind,
		Text:       req.Text,
		IsOutgoing: true,
	}, nil
}
func (d *stubDriver) ReplyMessage(context.Context, provider.ReplyMessageRequest) (domain.Message, error) {
	return domain.Message{}, domain.ErrUnsupportedCapability
}
func (d *stubDriver) RecallMessage(context.Context, provider.RecallMessageRequest) error {
	return domain.ErrUnsupportedCapability
}
func (d *stubDriver) EditMessage(context.Context, provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, domain.ErrUnsupportedCapability
}
func (d *stubDriver) ForwardMessage(context.Context, provider.ForwardMessageRequest) ([]domain.Message, error) {
	return nil, domain.ErrUnsupportedCapability
}
func (d *stubDriver) ListMessages(context.Context, provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	return provider.ListMessagesResult{}, nil
}
func (d *stubDriver) MarkRead(context.Context, provider.MarkReadRequest) error { return nil }

func (d *stubDriver) PublishContent(_ context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	return domain.Publication{
		PublicationID: "pub-1",
		AccountID:     d.cfg.AccountID,
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		Title:         req.Title,
		Body:          req.Body,
	}, nil
}
func (d *stubDriver) SaveDraft(context.Context, provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.ErrUnsupportedCapability
}
func (d *stubDriver) SchedulePublish(context.Context, provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.ErrUnsupportedCapability
}
func (d *stubDriver) GetPublishStatus(context.Context, string) (domain.Publication, error) {
	return domain.Publication{}, domain.ErrUnsupportedCapability
}
func (d *stubDriver) DeletePublication(context.Context, provider.DeletePublicationRequest) error {
	return domain.ErrUnsupportedCapability
}

func (d *stubDriver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{Methods: []string{http.MethodPost}}
}
func (d *stubDriver) HandleWebhook(_ context.Context, _ provider.WebhookRequest) (provider.WebhookResponse, error) {
	d.factory.mu.Lock()
	d.factory.webhookHits++
	d.factory.mu.Unlock()
	return provider.WebhookResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        []byte(`{"ok":true}`),
	}, nil
}

// stubScriptRuntime implements script.Runtime for testing /plugins validate/save/toggle/inspect actions.
type stubScriptRuntime struct {
	mu     sync.Mutex
	states map[string]script.PluginRuntimeState
	logs   map[string][]script.LogEntry
}

func newStubScriptRuntime() *stubScriptRuntime {
	return &stubScriptRuntime{
		states: make(map[string]script.PluginRuntimeState),
		logs:   make(map[string][]script.LogEntry),
	}
}

func (r *stubScriptRuntime) Validate(_ context.Context, rec domain.PluginRecord) (script.ValidationResult, error) {
	if strings.Contains(rec.SourceCode, "SYNTAX_ERROR") {
		return script.ValidationResult{
			Valid:       false,
			Diagnostics: []script.Diagnostic{{Severity: "error", Message: "syntax error detected in TestScope"}},
		}, nil
	}
	return script.ValidationResult{Valid: true, Manifest: &script.Manifest{ID: rec.PluginID}}, nil
}

func (r *stubScriptRuntime) Load(_ context.Context, _ *scope.Scope, rec domain.PluginRecord, _ script.HostAPI) (scope.DisposeFunc, error) {
	r.mu.Lock()
	r.states[rec.PluginID] = script.PluginRuntimeState{
		PluginID: rec.PluginID,
		Loaded:   true,
		Running:  true,
		LoadedAt: time.Now(),
	}
	r.logs[rec.PluginID] = append(r.logs[rec.PluginID], script.LogEntry{
		Seq:       int64(len(r.logs[rec.PluginID]) + 1),
		PluginID:  rec.PluginID,
		Level:     "info",
		Message:   "plugin loaded cleanly",
		Timestamp: time.Now(),
	})
	r.mu.Unlock()
	return func() {}, nil
}

func (r *stubScriptRuntime) Unload(_ context.Context, pluginID string) error {
	r.mu.Lock()
	delete(r.states, pluginID)
	r.mu.Unlock()
	return nil
}

func (r *stubScriptRuntime) State(pluginID string) (script.PluginRuntimeState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.states[pluginID]
	return st, ok
}

func (r *stubScriptRuntime) ListStates() []script.PluginRuntimeState {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]script.PluginRuntimeState, 0, len(r.states))
	for _, st := range r.states {
		out = append(out, st)
	}
	return out
}

func (r *stubScriptRuntime) Logs(pluginID, _ string, _ int64, _ int) []script.LogEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]script.LogEntry(nil), r.logs[pluginID]...)
}

func (r *stubScriptRuntime) Close(context.Context) error { return nil }

type testEnv struct {
	now      time.Time
	nowMu    sync.Mutex
	store    *memory.Store
	eng      *engine.Engine
	factory  *stubProviderFactory
	scriptRT *stubScriptRuntime
	builtins *builtin.Registry
	mcp      *mcpbridge.Bridge
	srv      *Server
}

func newTestEnv(t *testing.T, secretBox *security.SecretBox) *testEnv {
	t.Helper()
	env := &testEnv{
		now:      time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
		factory:  newStubProviderFactory(),
		scriptRT: newStubScriptRuntime(),
	}
	nowFn := func() time.Time {
		env.nowMu.Lock()
		defer env.nowMu.Unlock()
		return env.now
	}
	env.store = memory.New(memory.WithClock(nowFn))
	eng, err := engine.New(engine.Options{
		Store:         env.store,
		SecretBox:     secretBox,
		ScriptRuntime: env.scriptRT,
		BaseURL:       "http://127.0.0.1:8080",
		Now:           nowFn,
	})
	if err != nil {
		t.Fatalf("engine.New failed: %v", err)
	}
	env.eng = eng
	if _, err := eng.RegisterProvider(eng.RootScope(), env.factory); err != nil {
		t.Fatalf("RegisterProvider failed: %v", err)
	}
	breg, err := builtin.DefaultRegistry(eng.RootScope(), eng)
	if err != nil {
		t.Fatalf("builtin.DefaultRegistry failed: %v", err)
	}
	env.builtins = breg
	mb, err := mcpbridge.NewBridge(mcpbridge.Options{Engine: eng})
	if err != nil {
		t.Fatalf("mcpbridge.NewBridge failed: %v", err)
	}
	env.mcp = mb
	env.srv = NewServer(Options{
		AppName:        "Society",
		Version:        "2.0.0-test",
		Engine:         eng,
		BuiltinPlugins: breg,
		MCPBridge:      mb,
		StorageInfo:    StorageSummary{Driver: "memory", RedactedDSN: "memory://test"},
	})
	t.Cleanup(func() {
		_ = env.srv.Stop(context.Background())
		_ = eng.Shutdown(context.Background())
	})
	return env
}

func TestAllSixCorePagesRenderBilingualAndPlaintextBanner(t *testing.T) {
	t.Parallel()

	// Default SecretBox is plaintext-dev -> banner must appear.
	env := newTestEnv(t, security.NewPlaintextBox())

	pages := []struct {
		path      string
		wantZh    string
		wantEn    string
		wantTitle string
	}{
		{"/", "在线账号", "Online Accounts", "Society"},
		{"/providers", "已注册平台 Provider", "Registered Platform Providers", "test.stub"},
		{"/accounts", "账号管理", "Accounts", "Accounts"},
		{"/activity", "实时动态", "Live Activity", "/ui/stream/events"},
		{"/plugins", "内置 Go 管理插件", "Built-in Go Plugins", "builtin.risk_guard"},
		{"/settings", "API 与 Bridge 密钥管理", "API &amp; Bridge Keys", "SecretBox"},
	}

	for _, tc := range pages {
		for _, lang := range []string{"zh-CN", "en-US"} {
			req := httptest.NewRequest(http.MethodGet, tc.path+"?lang="+lang, nil)
			rec := httptest.NewRecorder()
			env.srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s (%s) status = %d, want 200", tc.path, lang, rec.Code)
			}
			body := rec.Body.String()
			if !strings.Contains(body, "<!doctype html>") || !strings.Contains(body, "/assets/tailadmin.min.css") || !strings.Contains(body, "/assets/vendor.min.js") {
				t.Fatalf("GET %s (%s) missing TailAdmin shell markup", tc.path, lang)
			}
			if !strings.Contains(body, `id="secretbox-plaintext-banner"`) {
				t.Fatalf("GET %s (%s) missing SecretBox plaintext warning banner", tc.path, lang)
			}
			if lang == "zh-CN" && !strings.Contains(body, tc.wantZh) {
				t.Fatalf("GET %s (zh-CN) missing expected Chinese text %q", tc.path, tc.wantZh)
			}
			if lang == "en-US" && !strings.Contains(body, tc.wantEn) {
				t.Fatalf("GET %s (en-US) missing expected English text %q", tc.path, tc.wantEn)
			}
		}
	}

	// Verify embedded static assets & /healthz.
	for _, asset := range []string{"/assets/tailadmin.min.css", "/assets/vendor.min.js", "/healthz"} {
		rec := httptest.NewRecorder()
		env.srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, asset, nil))
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("GET %s failed: code=%d len=%d", asset, rec.Code, rec.Body.Len())
		}
	}

	// With AES-256-GCM SecretBox configured, plaintext warning banner MUST NOT appear.
	protectedBox, err := security.NewSecretBox(make([]byte, 32))
	if err != nil {
		t.Fatalf("NewSecretBox failed: %v", err)
	}
	envProtected := newTestEnv(t, protectedBox)
	rec := httptest.NewRecorder()
	envProtected.srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Contains(rec.Body.String(), `id="secretbox-plaintext-banner"`) {
		t.Fatalf("protected SecretBox must not render plaintext warning banner")
	}
}

func TestThreeWayMuxRoutingWebhooksSignedMediaAndProtocolGating(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t, nil)
	ctx := context.Background()

	// Create & start an account with WebhookInboundPort so /webhooks/test.stub/acc-wh mounts.
	if _, err := env.eng.CreateAccount(ctx, engine.CreateAccountRequest{
		AccountID:    "acc-wh",
		ProviderID:   "test.stub",
		WriteEnabled: true,
		Config:       map[string]any{"bot_token": "secret-1"},
	}); err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}
	if _, err := env.eng.StartAccount(ctx, "acc-wh"); err != nil {
		t.Fatalf("StartAccount failed: %v", err)
	}

	// Upload a blob and mint an HMAC-signed media URL.
	blobBytes := []byte("hello-signed-media-payload")
	meta, _, err := env.eng.UploadBlob(ctx, domain.BlobMeta{MimeType: "text/plain", Filename: "note.txt"}, blobBytes)
	if err != nil {
		t.Fatalf("UploadBlob failed: %v", err)
	}
	signedURL, _, err := env.eng.CreateSignedMediaURL(ctx, meta.BlobSHA256, 5*time.Minute)
	if err != nil {
		t.Fatalf("CreateSignedMediaURL failed: %v", err)
	}
	parsedSigned, err := url.Parse(signedURL)
	if err != nil {
		t.Fatalf("parse signed URL failed: %v", err)
	}

	// Track Plane 3 Argos streams.
	var argosPaths []string
	var argosMu sync.Mutex
	mux := NewMuxTransport(nil, env.srv.MuxOptions())
	handler := mux.Handler(func(_ context.Context, bs transport.ByteStream) {
		argosMu.Lock()
		argosPaths = append(argosPaths, bs.Head().Path)
		argosMu.Unlock()
		_ = bs.WriteHead(context.Background(), transport.StreamHead{
			Headers: map[string][]string{"content-type": {"application/json"}},
		})
		_, _ = bs.Writer().Write([]byte(`{"argos":true}`))
	})

	// Plane 1: Web UI root -> 200 HTML.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Society") {
		t.Fatalf("Plane 1 Web UI failed: code=%d", rec.Code)
	}

	// Plane 2A: Dynamic Webhook active -> 200; stop account (Scope close) -> 404!
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhooks/test.stub/acc-wh", strings.NewReader(`{}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("active webhook expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := env.eng.StopAccount(ctx, "acc-wh"); err != nil {
		t.Fatalf("StopAccount failed: %v", err)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhooks/test.stub/acc-wh", strings.NewReader(`{}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("stopped account webhook expected 404, got %d", rec.Code)
	}

	// Plane 2B: Valid signed media -> 200 with exact bytes & nosniff header; tampered -> 403; expired -> 403.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, parsedSigned.Path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("valid signed media expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != string(blobBytes) {
		t.Fatalf("signed media body = %q, want %q", rec.Body.String(), string(blobBytes))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff, got %q", rec.Header().Get("X-Content-Type-Options"))
	}
	if rec.Header().Get("Content-Type") != "text/plain" {
		t.Fatalf("expected Content-Type text/plain, got %q", rec.Header().Get("Content-Type"))
	}

	// Tampered token -> 403.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, parsedSigned.Path+"tampered", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tampered media token expected 403, got %d", rec.Code)
	}

	// Advance clock past TTL -> expired token -> 403.
	env.nowMu.Lock()
	env.now = env.now.Add(10 * time.Minute)
	env.nowMu.Unlock()
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, parsedSigned.Path, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expired media token expected 403, got %d", rec.Code)
	}

	// Plane 3: ConnectRPC enabled by default -> 200; MCP disabled by default -> 403.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/society.v1.AccountService/ListAccounts", strings.NewReader(`{}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"argos":true`) {
		t.Fatalf("ConnectRPC pass-through failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Live toggle MCP off -> 403, then on -> 200 (verifying sync with mcpBridge).
	env.srv.SetMCPEnabled(false)
	if env.mcp.Enabled() {
		t.Fatalf("expected mcpBridge to sync enabled=false")
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disabled MCP expected 403, got %d", rec.Code)
	}

	env.srv.SetMCPEnabled(true)
	env.srv.SetExternalAPIEnabled(false)
	if !env.mcp.Enabled() {
		t.Fatalf("expected mcpBridge to sync enabled=true")
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("enabled MCP expected 200, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/society.v1.AccountService/ListAccounts", strings.NewReader(`{}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disabled External API expected 403, got %d", rec.Code)
	}
}

func TestHTMXActionsSecretMaskingGuardrailsPluginsAndDynamicScope(t *testing.T) {
	t.Parallel()

	protectedBox, err := security.NewSecretBox(make([]byte, 32))
	if err != nil {
		t.Fatalf("NewSecretBox failed: %v", err)
	}
	env := newTestEnv(t, protectedBox)
	ctx := context.Background()

	postAction := func(path string, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Current-URL", "http://example.com/accounts")
		rec := httptest.NewRecorder()
		env.srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. Create account with secret bot_token via HTMX action.
	rec := postAction("/ui/actions/accounts/create", url.Values{
		"provider_id":   {"test.stub"},
		"account_id":    {"tg-1"},
		"display_name":  {"Alpha Bot"},
		"cfg.bot_token": {"TOP_SECRET_TOKEN_999"},
		"cfg.endpoint":  {"https://custom.local"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create account failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Open Edit modal -> MUST mask bot_token as password with "***" placeholder and ZERO plaintext!
	rec = postAction("/ui/actions/accounts/edit-modal", url.Values{"account_id": {"tg-1"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("edit-modal failed: code=%d", rec.Code)
	}
	editHTML := rec.Body.String()
	if strings.Contains(editHTML, "TOP_SECRET_TOKEN_999") {
		t.Fatalf("edit modal leaked plaintext secret!")
	}
	if !strings.Contains(editHTML, `'password'`) || !strings.Contains(editHTML, `placeholder="***"`) || !strings.Contains(editHTML, `name="cfg.bot_token"`) {
		t.Fatalf("edit modal missing password input or *** placeholder: %s", editHTML)
	}

	// 3. Submit update with blank cfg.bot_token -> preserves previous secret!
	rec = postAction("/ui/actions/accounts/update", url.Values{
		"account_id":    {"tg-1"},
		"display_name":  {"Alpha Bot Renamed"},
		"cfg.bot_token": {""},
		"cfg.endpoint":  {"https://updated.local"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update account failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Start account and inspect decrypted config received by ProviderFactory -> secret preserved!
	if rec := postAction("/ui/actions/accounts/start", url.Values{"account_id": {"tg-1"}}); rec.Code != http.StatusOK {
		t.Fatalf("start account failed: %d", rec.Code)
	}
	captured, ok := env.factory.capturedConfig("tg-1")
	if !ok {
		t.Fatalf("expected stub provider to receive account config on start")
	}
	if captured.Config["bot_token"] != "TOP_SECRET_TOKEN_999" {
		t.Fatalf("blank secret update did not preserve secret: got %v", captured.Config["bot_token"])
	}
	if captured.Config["endpoint"] != "https://updated.local" {
		t.Fatalf("non-secret endpoint not updated: got %v", captured.Config["endpoint"])
	}

	// 4. Toggle read-only (WriteEnabled false -> true -> false) & cooldown set/clear.
	if rec := postAction("/ui/actions/accounts/toggle-readonly", url.Values{"account_id": {"tg-1"}}); rec.Code != http.StatusOK {
		t.Fatalf("toggle-readonly failed: %d", rec.Code)
	}
	acc, _ := env.eng.GetAccount(ctx, "tg-1")
	if !acc.WriteEnabled {
		t.Fatalf("expected write_enabled=true after toggle")
	}
	if rec := postAction("/ui/actions/accounts/set-cooldown", url.Values{"account_id": {"tg-1"}, "seconds": {"120"}}); rec.Code != http.StatusOK {
		t.Fatalf("set-cooldown failed: %d", rec.Code)
	}
	rec = postAction("/ui/actions/accounts/capabilities", url.Values{"account_id": {"tg-1"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "messaging.send") {
		t.Fatalf("capabilities drawer failed: code=%d", rec.Code)
	}
	if rec := postAction("/ui/actions/accounts/clear-cooldown", url.Values{"account_id": {"tg-1"}}); rec.Code != http.StatusOK {
		t.Fatalf("clear-cooldown failed: %d", rec.Code)
	}

	// 5. Auth modal renders QRAuthCard cleanly.
	rec = postAction("/ui/actions/accounts/auth-modal", url.Values{"account_id": {"tg-1"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "https://test.local/qr/123") {
		t.Fatalf("auth-modal failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 6. Plugin validate (bad & good), save, toggle, inspect (logs + KV), and delete.
	rec = postAction("/ui/actions/plugins/goja-validate", url.Values{
		"plugin_id":   {"bad-plug"},
		"permissions": {"read_events"},
		"source_code": {"SYNTAX_ERROR"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("HX-Trigger"), "Validation failed") {
		t.Fatalf("expected validation failure toast, got code=%d hdr=%s", rec.Code, rec.Header().Get("HX-Trigger"))
	}

	rec = postAction("/ui/actions/plugins/goja-save", url.Values{
		"plugin_id":   {"welcome-bot"},
		"name":        {"Welcome Bot"},
		"permissions": {"read_events, kv_storage"},
		"enabled":     {"true"},
		"source_code": {"export default function setup(ctx) {}"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("goja-save failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := postAction("/ui/actions/plugins/goja-kv-set", url.Values{"plugin_id": {"welcome-bot"}, "key": {"k1"}, "value_json": {`"v1"`}}); rec.Code != http.StatusOK {
		t.Fatalf("goja-kv-set failed: %d", rec.Code)
	}
	rec = postAction("/ui/actions/plugins/goja-inspect", url.Values{"plugin_id": {"welcome-bot"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "plugin loaded cleanly") || !strings.Contains(rec.Body.String(), "k1") {
		t.Fatalf("goja-inspect missing logs or KV: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := postAction("/ui/actions/plugins/goja-toggle", url.Values{"plugin_id": {"welcome-bot"}}); rec.Code != http.StatusOK {
		t.Fatalf("goja-toggle failed: %d", rec.Code)
	}
	if rec := postAction("/ui/actions/plugins/builtin-toggle", url.Values{"plugin_id": {builtin.RiskGuardID}}); rec.Code != http.StatusOK {
		t.Fatalf("builtin-toggle failed: %d", rec.Code)
	}
	rec = postAction("/ui/actions/plugins/builtin-config-modal", url.Values{"plugin_id": {builtin.ComplianceFilterID}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "builtin-config-form") {
		t.Fatalf("builtin-config-modal failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = postAction("/ui/actions/plugins/builtin-config-save", url.Values{
		"plugin_id":            {builtin.ComplianceFilterID},
		"cfg.blocked_keywords": {`["badword"]`},
		"cfg.suffix":           {" [checked]"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("HX-Trigger"), "Saved config") {
		t.Fatalf("builtin-config-save failed: code=%d hdr=%s body=%s", rec.Code, rec.Header().Get("HX-Trigger"), rec.Body.String())
	}
	if st, ok := env.builtins.State(builtin.ComplianceFilterID); !ok || st.Config["suffix"] != " [checked]" {
		t.Fatalf("expected saved compliance_filter config, got %+v ok=%v", st, ok)
	}

	// 7. Dynamic /p/* plugin page mount and LIFO unmount via Scope.
	plugScope, err := env.srv.Registry().MountDeclarativePlugin(env.srv.RootScope(), env.srv.Catalog(), ui.DeclarativePluginManifest{
		ID: "demo-ext",
		Pages: []ui.DeclarativePage{{
			ID:    "demo",
			Path:  "/p/demo-ext",
			Title: ui.S("Demo Ext Page"),
			Node:  ui.Card(ui.S("Hello From Dynamic Plugin")),
		}},
	})
	if err != nil {
		t.Fatalf("MountDeclarativePlugin failed: %v", err)
	}
	rec = httptest.NewRecorder()
	env.srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/p/demo-ext", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Hello From Dynamic Plugin") {
		t.Fatalf("dynamic /p/demo-ext expected 200, got %d", rec.Code)
	}
	plugScope.Close()
	rec = httptest.NewRecorder()
	env.srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/p/demo-ext", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unmounted /p/demo-ext expected 404, got %d", rec.Code)
	}

	// 8. Settings API key creation returns raw token once and stores only hash.
	rec = postAction("/ui/actions/settings/apikey-create", url.Values{"name": {"ci-client"}, "scopes": {"rpc,bridge"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "soc_") {
		t.Fatalf("apikey-create failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	keys, _ := env.store.ListAPIKeys(ctx)
	if len(keys) != 1 || strings.HasPrefix(keys[0].KeyHash, "soc_") {
		t.Fatalf("expected hashed API key stored, got %+v", keys)
	}
}

func TestEventsSSELiveStreaming(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t, nil)
	ts := httptest.NewServer(env.srv)
	defer ts.Close()

	reqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, ts.URL+"/ui/stream/events", nil)
	if err != nil {
		t.Fatalf("NewRequest failed: %v", err)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", resp.StatusCode)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected Content-Type: %q", resp.Header.Get("Content-Type"))
	}

	reader := bufio.NewReader(resp.Body)
	// Read initial ": connected" comment so we know subscription is active before ingesting!
	line, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(line, "connected") {
		t.Fatalf("expected SSE connected comment, got %q err=%v", line, err)
	}

	// Ingest a live event into the engine.
	if _, err := env.eng.IngestEvent(context.Background(), domain.EventEnvelope{
		AccountID: "acc-sse",
		Platform:  "telegram",
		Topic:     engine.TopicInboundMessage.Name(),
		Message: &domain.Message{
			MessageID: "m-sse-1",
			AccountID: "acc-sse",
			TargetID:  "room-1",
			SenderID:  "alice",
			Kind:      domain.MessageKindText,
			Text:      "live-sse-ping",
		},
	}); err != nil {
		t.Fatalf("IngestEvent failed: %v", err)
	}

	// Read lines until we observe the data frame containing "live-sse-ping".
	found := false
	for range 10 {
		l, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			t.Fatalf("reading SSE stream failed: %v", err)
		}
		if strings.HasPrefix(l, "data:") && strings.Contains(l, "live-sse-ping") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("did not receive expected SSE live event payload")
	}
}

func TestRendererSocietyComponentsAndXSSProtection(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t, nil)
	r := env.srv.renderer

	// Every canonical AST Kind (72 Harness + 5 Society v2 = 77) renders without panic.
	for _, k := range ui.AllKinds() {
		_ = r.RenderNode("en-US", ui.Node{Kind: k, Title: ui.S("sample"), Label: ui.S("lbl")})
	}

	// XSS payloads inside Society extension components MUST be HTML-escaped.
	xss := `<script>alert("xss")</script>`
	nodes := []ui.Node{
		ui.CapabilityMatrix(ui.S(xss), []ui.CapabilityMatrixItem{{Key: "k", Label: ui.S(xss), StaticEnabled: true, ActiveEnabled: false, DisabledReason: ui.S(xss)}}),
		ui.QRAuthCard(ui.S(xss), ui.S(xss), ui.QRAuthSpec{QRCodeData: xss, Status: "pending"}),
		ui.ActivityFeed(ui.S(xss), []ui.ActivityFeedItem{{ID: "1", Title: ui.S(xss), Summary: ui.S(xss), Platform: xss}}),
		ui.PermissionBadges(ui.S(xss), []ui.PermissionBadgeItem{{Permission: xss, Label: ui.S(xss), Granted: true, Sensitive: true}}),
		ui.PublishPreview(ui.S(xss), ui.PublishPreviewSpec{Platform: xss, AccountName: xss, Title: xss, Body: xss, Tags: []string{xss}, ExtrasSummary: map[string]string{xss: xss}}),
	}
	for _, n := range nodes {
		out := r.RenderNode("en-US", n)
		if strings.Contains(out, "<script>alert") {
			t.Fatalf("component %s rendered unescaped script tag: %s", n.Kind, out)
		}
		if !strings.Contains(out, "&lt;script&gt;") {
			t.Fatalf("component %s did not HTML-escape payload: %s", n.Kind, out)
		}
	}
}

func TestExtraSchemaFormHelpersAndPublishPreview(t *testing.T) {
	t.Parallel()

	schemas := []provider.ExtraSchema{
		{Key: "demo.privacy", Scope: "publication", Type: "string", Enum: []any{"public", "private"}, Default: "public", Title: ui.S("Privacy")},
		{Key: "demo.duet", Scope: "publication", Type: "boolean", Default: true, Title: ui.S("Allow Duet")},
		{Key: "demo.limit", Scope: "publication", Type: "integer", Default: 10},
		{Key: "demo.tags", Scope: "publication", Type: "array"},
		{Key: "demo.meta", Scope: "publication", Type: "object"},
		{Key: "demo.msg_only", Scope: "message", Type: "string"},
	}

	fields := buildExtraSchemaFields(schemas, "publication")
	if len(fields) != 5 {
		t.Fatalf("expected 5 publication fields, got %d", len(fields))
	}
	if fields[0].Kind != ui.KindSelect || fields[0].FieldName != "extra.demo.privacy" {
		t.Fatalf("expected select field for enum extra, got %+v", fields[0])
	}
	if fields[1].Kind != ui.KindToggle || !fields[1].Checked {
		t.Fatalf("expected checked toggle for bool extra, got %+v", fields[1])
	}
	if fields[2].Kind != ui.KindInput || fields[2].InputType != "number" {
		t.Fatalf("expected number input for integer extra, got %+v", fields[2])
	}
	if fields[3].Kind != ui.KindTextarea || fields[4].Kind != ui.KindTextarea {
		t.Fatalf("expected textarea for array/object extras")
	}

	extras := extractExtrasFromForm(map[string]string{
		"extra.demo.privacy":  "private",
		"extra.demo.duet":     "true",
		"extra.demo.limit":    "42",
		"extra.demo.tags":     "go, society, sdui",
		"extra.demo.meta":     `{"k":"v"}`,
		"extra.demo.future_k": "fwd",
	}, schemas, "publication")

	if extras["demo.privacy"] != "private" || extras["demo.duet"] != true || extras["demo.limit"] != int64(42) || extras["demo.future_k"] != "fwd" {
		t.Fatalf("unexpected extracted extras: %+v", extras)
	}
	tags, ok := extras["demo.tags"].([]string)
	if !ok || len(tags) != 3 || tags[1] != "society" {
		t.Fatalf("unexpected parsed array extra: %#v", extras["demo.tags"])
	}
	if meta, ok := extras["demo.meta"].(map[string]any); !ok || meta["k"] != "v" {
		t.Fatalf("unexpected parsed object extra: %#v", extras["demo.meta"])
	}
}
