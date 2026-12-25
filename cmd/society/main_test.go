package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/argos-io/argos/core/message"
	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/security"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
	"github.com/eslizn/society/plugin/bridge"
	bridgews "github.com/eslizn/society/plugin/bridge/ws"
	gojascript "github.com/eslizn/society/plugin/script/goja"
	cbsstore "github.com/eslizn/society/plugin/storage/cbs"
	"github.com/eslizn/society/plugin/storage/memory"
	"github.com/eslizn/society/plugin/ui/web"
	"github.com/eslizn/society/provider/remote"
	connectsdk "github.com/eslizn/society/sdk/connect"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", desc)
}

func TestEndToEndRuntimeMemoryAndCBS(t *testing.T) {
	for _, mode := range []string{"memory", "cbs"} {
		t.Run(mode, func(t *testing.T) {
			runFullEndToEndSuite(t, mode)
		})
	}
}

func runFullEndToEndSuite(t *testing.T, storageMode string) {
	t.Helper()

	baselineGoroutines := runtime.NumGoroutine()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	overrides := map[string]any{
		"listen":              "127.0.0.1:0",
		"storage":             storageMode,
		"enable_external_api": true,
		"enable_mcp":          true,
		"default_locale":      "en-US",
	}
	if storageMode == "cbs" {
		overrides["dsn"] = filepath.Join(t.TempDir(), "society-e2e.db")
	}

	var logBuf syncBuffer
	rt, err := NewRuntime(ctx, RuntimeOptions{
		Config: ConfigLoadOptions{
			CodeOverrides: overrides,
		},
		LogOutput: &logBuf,
	})
	if err != nil {
		t.Fatalf("NewRuntime(%s): %v", storageMode, err)
	}
	if err := rt.Start(ctx); err != nil {
		_ = rt.Shutdown(context.Background())
		t.Fatalf("Runtime.Start(%s): %v", storageMode, err)
	}

	// Verify explicit plaintext dev warning was logged when no secret_key_file was configured.
	if !strings.Contains(logBuf.String(), "plaintext") {
		t.Fatalf("expected plaintext SecretBox warning in startup logs, got: %s", logBuf.String())
	}

	baseURL := rt.BaseURL()
	httpCli := &http.Client{Timeout: 5 * time.Second}

	// 1. Web UI pages + /healthz over real TCP.
	for _, path := range []string{"/", "/providers", "/accounts", "/activity", "/plugins", "/settings", "/healthz"} {
		resp, err := httpCli.Get(baseURL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200; body=%s", path, resp.StatusCode, string(body))
		}
		if len(strings.TrimSpace(string(body))) == 0 {
			t.Fatalf("GET %s returned empty body", path)
		}
		if path == "/healthz" && strings.TrimSpace(string(body)) != "ok" {
			t.Fatalf("GET /healthz = %q, want ok", string(body))
		}
	}

	// 2. ConnectRPC via connectsdk.Dial over real TCP.
	cli, err := connectsdk.Dial(ctx, baseURL, connectsdk.WithTimeout(5*time.Second))
	if err != nil {
		t.Fatalf("connectsdk.Dial: %v", err)
	}
	defer func() { _ = cli.Close(context.Background()) }()

	// 2a. ListProviders returns all 6 built-in providers.
	provs, err := cli.Providers().List(ctx, engine.ProviderFilter{})
	if err != nil {
		t.Fatalf("ListProviders: %v", err)
	}
	provSet := map[string]bool{}
	for _, p := range provs {
		provSet[p.Type] = true
	}
	for _, want := range []string{"mock.memory", "telegram.bot", "telegram.mtproto", "wechat.oa", "x.api_v2", "tiktok.api"} {
		if !provSet[want] {
			t.Fatalf("expected built-in provider %q in ListProviders, got %v", want, provSet)
		}
	}

	// 2b. CreateAccount (mock.memory) + StartAccount.
	acc, err := cli.Accounts().Create(ctx, engine.CreateAccountRequest{
		AccountID:   "acc-e2e-" + storageMode,
		ProviderID:  "mock.memory",
		DisplayName: "E2E Mock Bot",
		Config: map[string]any{
			"webhook_secret": "wh-secret-123",
		},
		WriteEnabled: true,
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := cli.Accounts().Start(ctx, acc.AccountID); err != nil {
		t.Fatalf("StartAccount: %v", err)
	}

	handle, err := cli.Account(ctx, acc.AccountID)
	if err != nil {
		t.Fatalf("cli.Account: %v", err)
	}

	// 2c. SendMessage via MessagingPort.
	msgCli, ok := handle.Messaging()
	if !ok {
		t.Fatalf("expected mock.memory account to expose MessagingPort")
	}
	sent, err := msgCli.SendMessage(ctx, provider.SendMessageRequest{
		TargetID:       "room-general",
		Kind:           domain.MessageKindText,
		Text:           "hello society v2 e2e",
		IdempotencyKey: "idem-msg-" + storageMode,
	})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if sent.MessageID == "" || sent.Text != "hello society v2 e2e" {
		t.Fatalf("unexpected sent message: %+v", sent)
	}

	// 2d. PublishContent via PublishingPort.
	pubCli, ok := handle.Publishing()
	if !ok {
		t.Fatalf("expected mock.memory account to expose PublishingPort")
	}
	pub, err := pubCli.PublishContent(ctx, provider.PublishContentRequest{
		Kind:           domain.ContentKindArticle,
		Title:          "Society v2 Release",
		Body:           "Hexagonal multi-platform SDK",
		IdempotencyKey: "idem-pub-" + storageMode,
	})
	if err != nil {
		t.Fatalf("PublishContent: %v", err)
	}
	if pub.PublicationID == "" || pub.Status != domain.PublishStatusPublished {
		t.Fatalf("unexpected publication: %+v", pub)
	}

	// 2e. UploadBlob + CreateSignedURL -> HTTP GET /media/signed/{token}.
	blobPayload := []byte("society-v2-signed-media-bytes-" + storageMode)
	blobMeta, _, err := cli.UploadBlob(ctx, domain.BlobMeta{
		Filename: "hello.txt",
		MimeType: "text/plain",
	}, bytes.NewReader(blobPayload))
	if err != nil {
		t.Fatalf("UploadBlob: %v", err)
	}
	signedURL, expiresAt, err := cli.CreateSignedURL(ctx, blobMeta.BlobSHA256, 2*time.Minute)
	if err != nil {
		t.Fatalf("CreateSignedURL: %v", err)
	}
	if !strings.Contains(signedURL, "/media/signed/") || expiresAt.Before(time.Now()) {
		t.Fatalf("unexpected signed URL %q (expires %v)", signedURL, expiresAt)
	}
	mediaResp, err := httpCli.Get(signedURL)
	if err != nil {
		t.Fatalf("GET signed media %q: %v", signedURL, err)
	}
	mediaBytes, _ := io.ReadAll(mediaResp.Body)
	_ = mediaResp.Body.Close()
	if mediaResp.StatusCode != http.StatusOK {
		t.Fatalf("GET signed media status = %d, want 200", mediaResp.StatusCode)
	}
	if mediaResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff, got %q", mediaResp.Header.Get("X-Content-Type-Options"))
	}
	if !bytes.Equal(mediaBytes, blobPayload) {
		t.Fatalf("signed media payload mismatch: got %q, want %q", string(mediaBytes), string(blobPayload))
	}

	// 3. Goja plugin creation & execution via ConnectRPC PluginService.
	gojaScript := `
function apply(ctx) {
  console.info("goja-e2e-loaded");
  ctx.events.on("message.received", function(ev) {
    var count = Number(ctx.kv.get("received") || 0) + 1;
    ctx.kv.set("received", count);
    console.info("goja-handled-" + count + ":" + (ev.payload && ev.payload.text ? ev.payload.text : ""));
  });
}
`
	savedPlug, err := cli.Plugins().Save(ctx, domain.PluginRecord{
		PluginID:    "goja.e2e_counter",
		Name:        "E2E Counter",
		Kind:        domain.PluginKindJS,
		Enabled:     true,
		Permissions: []domain.PluginPermission{domain.PluginPermissionReadEvents, domain.PluginPermissionKVStorage},
		SourceCode:  gojaScript,
	})
	if err != nil {
		t.Fatalf("Plugins.Save(goja): %v", err)
	}
	if !savedPlug.Enabled {
		t.Fatalf("expected Goja plugin to be enabled")
	}

	// 4. SubscribeEvents ServerStream + Dynamic Webhook /webhooks/mock.memory/{accountID}.
	subCtx, subCancel := context.WithCancel(ctx)
	eventCh, err := cli.SubscribeEvents(subCtx, storage.EventFilter{
		AccountIDs: []string{acc.AccountID},
	}, 0)
	if err != nil {
		subCancel()
		t.Fatalf("SubscribeEvents: %v", err)
	}

	// Wait deterministically for the initial REPLAY_COMPLETE control frame so
	// the server has registered the live subscription before triggering the webhook.
	subReady := false
	readyDeadline := time.After(5 * time.Second)
	for !subReady {
		select {
		case frame, open := <-eventCh:
			if !open {
				subCancel()
				t.Fatalf("SubscribeEvents channel closed before initial REPLAY_COMPLETE ready frame")
			}
			if frame.Control != nil && frame.Control.Kind == domain.EventControlKindReplayComplete {
				subReady = true
			}
		case <-readyDeadline:
			subCancel()
			t.Fatalf("timed out waiting for SubscribeEvents REPLAY_COMPLETE ready frame")
		}
	}

	whURL := baseURL + "/webhooks/mock.memory/" + acc.AccountID
	whPayload := `{"target_id":"room-general","sender_id":"u-wh","text":"hello-from-webhook"}`
	whReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, whURL, strings.NewReader(whPayload))
	whReq.Header.Set("Content-Type", "application/json")
	whReq.Header.Set("X-Mock-Signature", "wh-secret-123")
	whResp, err := httpCli.Do(whReq)
	if err != nil {
		subCancel()
		t.Fatalf("POST webhook (active): %v", err)
	}
	_, _ = io.ReadAll(whResp.Body)
	_ = whResp.Body.Close()
	if whResp.StatusCode != http.StatusOK {
		subCancel()
		t.Fatalf("POST webhook (active) status = %d, want 200", whResp.StatusCode)
	}

	// Confirm the webhook-emitted inbound message arrives over ConnectRPC SubscribeEvents ServerStream.
	gotWebhookEvent := false
	evDeadline := time.After(5 * time.Second)
	for !gotWebhookEvent {
		select {
		case frame, open := <-eventCh:
			if !open {
				subCancel()
				t.Fatalf("SubscribeEvents channel closed before receiving webhook event")
			}
			if frame.Event != nil && frame.Event.Message != nil && frame.Event.Message.Text == "hello-from-webhook" {
				gotWebhookEvent = true
			}
		case <-evDeadline:
			subCancel()
			t.Fatalf("timed out waiting for webhook event on SubscribeEvents ServerStream")
		}
	}
	subCancel()
	closeDeadline := time.After(2 * time.Second)
	for {
		select {
		case _, open := <-eventCh:
			if !open {
				goto subClosed
			}
		case <-closeDeadline:
			t.Fatalf("timed out waiting for SubscribeEvents client stream to close after cancel")
		}
	}
subClosed:

	// Confirm Goja plugin processed the webhook event and persisted KV counter = 1.
	waitUntil(t, 5*time.Second, func() bool {
		kvs, err := cli.Plugins().ListKV(ctx, "goja.e2e_counter", "", 10)
		if err != nil {
			return false
		}
		for _, kv := range kvs {
			if kv.Key == "received" && strings.TrimSpace(kv.ValueJSON) == "1" {
				return true
			}
		}
		return false
	}, "Goja plugin KV counter == 1")

	// StopAccount -> dynamic Scope webhook route must immediately return 404 Not Found.
	if _, err := cli.Accounts().Stop(ctx, acc.AccountID); err != nil {
		t.Fatalf("StopAccount: %v", err)
	}
	whReqStopped, _ := http.NewRequestWithContext(ctx, http.MethodPost, whURL, strings.NewReader(whPayload))
	whReqStopped.Header.Set("Content-Type", "application/json")
	whReqStopped.Header.Set("X-Mock-Signature", "wh-secret-123")
	whRespStopped, err := httpCli.Do(whReqStopped)
	if err != nil {
		t.Fatalf("POST webhook (stopped): %v", err)
	}
	_, _ = io.ReadAll(whRespStopped.Body)
	_ = whRespStopped.Body.Close()
	if whRespStopped.StatusCode != http.StatusNotFound {
		t.Fatalf("POST webhook after StopAccount status = %d, want 404", whRespStopped.StatusCode)
	}

	// 5. Remote Bridge WorkerClient registering xhs.rpa -> provider/remote -> SendMessage round-trip!
	worker, err := bridge.NewWorkerClient(bridge.WorkerConfig{
		Endpoint:          rt.Addr(),
		NodeID:            "worker-xhs-" + storageMode,
		Name:              "XHS RPA Worker",
		Version:           "1.0.0",
		HeartbeatInterval: 200 * time.Millisecond,
		Providers: []provider.ProviderDescriptor{
			{
				Type:        "xhs.rpa",
				Platform:    "xhs",
				DisplayName: "Xiaohongshu RPA",
				Description: "Remote Playwright RPA worker",
				Version:     "1.0.0",
				StaticCaps:  capability.NewSet(capability.MessagingSend),
				Remote:      true,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewWorkerClient: %v", err)
	}
	worker.Handle(remote.MethodAccountStart, func(_ context.Context, _ bridge.Command) (string, error) {
		return `{"status":"online"}`, nil
	})
	worker.Handle(remote.MethodAccountStop, func(_ context.Context, _ bridge.Command) (string, error) {
		return `{}`, nil
	})
	worker.Handle(remote.MethodAccountHealth, func(_ context.Context, _ bridge.Command) (string, error) {
		return `{"status":"online","message":"xhs worker ok"}`, nil
	})
	worker.Handle(remote.MethodMessagingSend, func(_ context.Context, cmd bridge.Command) (string, error) {
		var req provider.SendMessageRequest
		if err := json.Unmarshal([]byte(cmd.PayloadJSON), &req); err != nil {
			return "", err
		}
		resp := domain.Message{
			MessageID:  "xhs-msg-42",
			AccountID:  cmd.AccountID,
			TargetID:   req.TargetID,
			Kind:       domain.MessageKindText,
			Text:       "echo:" + req.Text,
			IsOutgoing: true,
			Timestamp:  time.Now().UTC(),
		}
		raw, _ := json.Marshal(resp)
		return string(raw), nil
	})

	workerCtx, workerCancel := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		_ = worker.Run(workerCtx)
	}()

	select {
	case <-worker.Ready():
	case <-time.After(5 * time.Second):
		workerCancel()
		<-workerDone
		t.Fatalf("timed out waiting for xhs.rpa WorkerClient Ready")
	}

	// Verify xhs.rpa is now dynamically registered via provider/remote in Engine.
	waitUntil(t, 5*time.Second, func() bool {
		p, err := cli.Providers().Get(ctx, "xhs.rpa")
		return err == nil && p.Remote && p.NodeID == "worker-xhs-"+storageMode
	}, "xhs.rpa remote provider registered")

	xhsAcc, err := cli.Accounts().Create(ctx, engine.CreateAccountRequest{
		AccountID:    "acc-xhs-" + storageMode,
		ProviderID:   "xhs.rpa",
		DisplayName:  "XHS Official",
		WriteEnabled: true,
	})
	if err != nil {
		workerCancel()
		<-workerDone
		t.Fatalf("CreateAccount(xhs.rpa): %v", err)
	}
	if _, err := cli.Accounts().Start(ctx, xhsAcc.AccountID); err != nil {
		workerCancel()
		<-workerDone
		t.Fatalf("StartAccount(xhs.rpa): %v", err)
	}
	xhsHandle, err := cli.Account(ctx, xhsAcc.AccountID)
	if err != nil {
		workerCancel()
		<-workerDone
		t.Fatalf("Account(xhs.rpa): %v", err)
	}
	xhsMsgCli, ok := xhsHandle.Messaging()
	if !ok {
		workerCancel()
		<-workerDone
		t.Fatalf("expected xhs.rpa account to expose MessagingPort")
	}
	xhsSent, err := xhsMsgCli.SendMessage(ctx, provider.SendMessageRequest{
		TargetID:       "xhs-user-9",
		Kind:           domain.MessageKindText,
		Text:           "hello-xhs",
		IdempotencyKey: "idem-xhs-" + storageMode,
	})
	if err != nil {
		workerCancel()
		<-workerDone
		t.Fatalf("SendMessage(xhs.rpa): %v", err)
	}
	if xhsSent.MessageID != "xhs-msg-42" || xhsSent.Text != "echo:hello-xhs" {
		workerCancel()
		<-workerDone
		t.Fatalf("unexpected xhs.rpa SendMessage result: %+v", xhsSent)
	}

	// Cleanly stop worker before server shutdown.
	workerCancel()
	_ = worker.Close(context.Background())
	<-workerDone

	// 6. Optional MCP Streamable HTTP /mcp tools/list over the same muxed TCP port.
	mcpInitReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"e2e-test","version":"1.0"}}}`))
	mcpInitReq.Header.Set("Content-Type", "application/json")
	mcpInitReq.Header.Set("Accept", "application/json, text/event-stream")
	mcpInitResp, err := httpCli.Do(mcpInitReq)
	if err != nil {
		t.Fatalf("POST /mcp initialize: %v", err)
	}
	mcpInitBody, _ := io.ReadAll(mcpInitResp.Body)
	_ = mcpInitResp.Body.Close()
	if mcpInitResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /mcp initialize status = %d, want 200; body=%s", mcpInitResp.StatusCode, string(mcpInitBody))
	}
	mcpSession := mcpInitResp.Header.Get("Mcp-Session-Id")

	mcpToolsReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`))
	mcpToolsReq.Header.Set("Content-Type", "application/json")
	mcpToolsReq.Header.Set("Accept", "application/json, text/event-stream")
	if mcpSession != "" {
		mcpToolsReq.Header.Set("Mcp-Session-Id", mcpSession)
	}
	mcpToolsResp, err := httpCli.Do(mcpToolsReq)
	if err != nil {
		t.Fatalf("POST /mcp tools/list: %v", err)
	}
	mcpToolsBody, _ := io.ReadAll(mcpToolsResp.Body)
	_ = mcpToolsResp.Body.Close()
	if mcpToolsResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /mcp tools/list status = %d, want 200; body=%s", mcpToolsResp.StatusCode, string(mcpToolsBody))
	}
	if !strings.Contains(string(mcpToolsBody), "list_providers") || !strings.Contains(string(mcpToolsBody), "send_message") {
		t.Fatalf("expected MCP tools/list to include Society tools, got: %s", string(mcpToolsBody))
	}

	// 7. CLI `call` and `status` against the live server.
	var callOut, callErr bytes.Buffer
	if code := runCLI(ctx, []string{"call", "--endpoint", baseURL, "society.v1.ProviderService/ListProviders", "{}"}, &callOut, &callErr); code != 0 {
		t.Fatalf("society call exit = %d, stderr=%s, stdout=%s", code, callErr.String(), callOut.String())
	}
	if !strings.Contains(callOut.String(), "mock.memory") {
		t.Fatalf("society call output missing mock.memory: %s", callOut.String())
	}

	var statusOut, statusErr bytes.Buffer
	if code := runCLI(ctx, []string{"status", "--endpoint", baseURL, "--json"}, &statusOut, &statusErr); code != 0 {
		t.Fatalf("society status exit = %d, stderr=%s, stdout=%s", code, statusErr.String(), statusOut.String())
	}
	var stReport statusReport
	if err := json.Unmarshal(statusOut.Bytes(), &stReport); err != nil {
		t.Fatalf("decode status JSON: %v (raw=%s)", err, statusOut.String())
	}
	if !stReport.OK || !stReport.Online || stReport.ProvidersCount < 5 {
		t.Fatalf("unexpected status report: %+v", stReport)
	}

	// Close client & idle HTTP connections before graceful shutdown.
	_ = cli.Close(context.Background())
	httpCli.CloseIdleConnections()

	// 8. Graceful Shutdown(ctx) with goroutine leak check.
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer drainCancel()
	if err := rt.Shutdown(drainCtx); err != nil {
		t.Fatalf("Runtime.Shutdown(%s): %v", storageMode, err)
	}

	// Wait briefly for detached HTTP/transport goroutines to exit cleanly.
	waitUntil(t, 3*time.Second, func() bool {
		runtime.GC()
		return runtime.NumGoroutine() <= baselineGoroutines+6
	}, "goroutines drained after Runtime.Shutdown")
}

func TestDoctorCLIAndGuardrails(t *testing.T) {
	ctx := context.Background()

	// 1. Real repository doctor check (`doctor --root ../.. --json`) MUST pass with ok: true!
	var out, errBuf bytes.Buffer
	code := runCLI(ctx, []string{"doctor", "--root", "../..", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("society doctor --root ../.. --json exited %d (want 0)\nstdout:\n%s\nstderr:\n%s", code, out.String(), errBuf.String())
	}
	var report DoctorReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode doctor JSON: %v\nraw: %s", err, out.String())
	}
	if !report.OK {
		t.Fatalf("expected doctor ok=true, got report: %+v", report)
	}
	checkMap := make(map[string]DoctorCheck, len(report.Checks))
	for _, c := range report.Checks {
		checkMap[c.Name] = c
	}
	for _, required := range []string{"go_version", "module_dependencies", "zero_env_ast", "cbs_page1_ddl", "config", "secret_key_file", "storage", "providers", "goja_runtime"} {
		c, exists := checkMap[required]
		if !exists {
			t.Fatalf("missing doctor check %q", required)
		}
		if c.Status == doctorStatusFail {
			t.Fatalf("doctor check %q failed: %s", required, c.Message)
		}
	}
	if cbsDetails, ok := checkMap["cbs_page1_ddl"].Details.(map[string]any); !ok || cbsDetails["table_count"] != float64(6) || cbsDetails["object_count"] != float64(9) {
		t.Fatalf("expected cbs_page1_ddl table_count=6 object_count=9, got %#v", checkMap["cbs_page1_ddl"].Details)
	}

	// 2. Negative test: forbidden os.Getenv + google.golang.org/grpc MUST return exit code 5 and ok=false!
	badRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(badRoot, "go.mod"), []byte("module example.com/bad\n\ngo 1.27\n\nrequire google.golang.org/grpc v1.65.0\n"), 0o600); err != nil {
		t.Fatalf("write bad go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(badRoot, "bad.go"), []byte("package bad\nimport \"os\"\nfunc f() string { return os.Getenv(\"FOO\") }\n"), 0o600); err != nil {
		t.Fatalf("write bad.go: %v", err)
	}
	out.Reset()
	errBuf.Reset()
	badCode := runCLI(ctx, []string{"doctor", "--root", badRoot, "--json"}, &out, &errBuf)
	if badCode != ExitCodeDoctorFailed {
		t.Fatalf("doctor on violating repo exited %d, want %d\nstdout:\n%s", badCode, ExitCodeDoctorFailed, out.String())
	}
	var badReport DoctorReport
	if err := json.Unmarshal(out.Bytes(), &badReport); err != nil {
		t.Fatalf("decode bad doctor JSON: %v", err)
	}
	if badReport.OK {
		t.Fatalf("expected bad doctor ok=false")
	}

	// 3. Secret key file check with 0600 passes cleanly.
	keyPath := filepath.Join(t.TempDir(), "master.key")
	if err := os.WriteFile(keyPath, []byte("0123456789abcdef0123456789abcdef\n"), 0o600); err != nil {
		t.Fatalf("write key file: %v", err)
	}
	if _, err := security.LoadSecretBoxFromFile(keyPath); err != nil {
		t.Fatalf("LoadSecretBoxFromFile sanity: %v", err)
	}
	out.Reset()
	errBuf.Reset()
	if c := runCLI(ctx, []string{"doctor", "--root", "../..", "--secret-key-file", keyPath, "--json"}, &out, &errBuf); c != 0 {
		t.Fatalf("doctor with 0600 secret key exited %d: %s", c, out.String())
	}
	var keyReport DoctorReport
	_ = json.Unmarshal(out.Bytes(), &keyReport)
	for _, ch := range keyReport.Checks {
		if ch.Name == "secret_key_file" && ch.Status != doctorStatusPass {
			t.Fatalf("expected secret_key_file check pass for 0600 key, got %+v", ch)
		}
	}
}

func TestConfigExplain5LayerPrecedenceAndSecretMasking(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// Layer 2: YAML config file.
	yamlPath := filepath.Join(tmp, "society.yaml")
	yamlContent := `
listen: "127.0.0.1:9001"
storage: "cbs"
default_locale: "en-US"
api_keys:
  - "super-secret-api-key-1"
oauth_client_secret: "super-secret-oauth-client"
oauth_session_secret: "super-secret-oauth-session"
enable_mcp: false
`
	if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write yaml: %v", err)
	}

	// Layer 3: Persisted CBS config (overrides YAML for default_locale and listen, overridden by CLI flag for listen).
	cbsPath := filepath.Join(tmp, "persisted.db")
	cs, err := cbsstore.Open(ctx, cbsPath)
	if err != nil {
		t.Fatalf("open cbs: %v", err)
	}
	now := time.Now().UTC()
	if _, err := cs.SetConfig(ctx, "default_locale", `"ja-JP"`, "test", now); err != nil {
		_ = cs.Close()
		t.Fatalf("SetConfig default_locale: %v", err)
	}
	if _, err := cs.SetConfig(ctx, "listen", `"127.0.0.1:9002"`, "test", now); err != nil {
		_ = cs.Close()
		t.Fatalf("SetConfig listen: %v", err)
	}
	if _, err := cs.SetConfig(ctx, "enable_mcp", `true`, "test", now); err != nil {
		_ = cs.Close()
		t.Fatalf("SetConfig enable_mcp: %v", err)
	}
	_ = cs.Close()

	// Run CLI `config explain --json` exercising Layers 1..4!
	var out, errBuf bytes.Buffer
	code := runCLI(ctx, []string{
		"config", "explain",
		"--config", yamlPath,
		"--dsn", cbsPath,
		"--set", "listen=127.0.0.1:9003",
		"--json",
	}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("config explain exit = %d, stderr=%s, stdout=%s", code, errBuf.String(), out.String())
	}

	rawOut := out.String()
	// Secrets MUST NEVER appear in explain output.
	for _, secret := range []string{"super-secret-api-key-1", "super-secret-oauth-client", "super-secret-oauth-session"} {
		if strings.Contains(rawOut, secret) {
			t.Fatalf("config explain leaked raw secret %q in output:\n%s", secret, rawOut)
		}
	}

	var parsed struct {
		Version string               `json:"version"`
		Entries []ConfigExplainEntry `json:"entries"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal config explain JSON: %v\nraw: %s", err, rawOut)
	}
	byPath := make(map[string]ConfigExplainEntry, len(parsed.Entries))
	for _, e := range parsed.Entries {
		byPath[e.Path] = e
	}

	// Verify exact 4-layer CLI precedence:
	// - ws_listen: code_default
	if byPath["ws_listen"].Source != SourceCodeDefault {
		t.Fatalf("ws_listen source = %q, want %q", byPath["ws_listen"].Source, SourceCodeDefault)
	}
	// - storage: file (YAML)
	if byPath["storage"].Value != "cbs" || byPath["storage"].Source != SourceFile {
		t.Fatalf("storage = %+v, want cbs from file", byPath["storage"])
	}
	// - default_locale: persisted (CBS beats YAML)
	if byPath["default_locale"].Value != "ja-JP" || byPath["default_locale"].Source != SourcePersisted {
		t.Fatalf("default_locale = %+v, want ja-JP from persisted", byPath["default_locale"])
	}
	// - enable_mcp: persisted (CBS true beats YAML false)
	if byPath["enable_mcp"].Value != true || byPath["enable_mcp"].Source != SourcePersisted {
		t.Fatalf("enable_mcp = %+v, want true from persisted", byPath["enable_mcp"])
	}
	// - listen: flag (--set beats CBS persisted & YAML)
	if byPath["listen"].Value != "127.0.0.1:9003" || byPath["listen"].Source != SourceFlag {
		t.Fatalf("listen = %+v, want 127.0.0.1:9003 from flag", byPath["listen"])
	}
	// - sensitive values masked as ***
	if byPath["oauth_client_secret"].Value != security.MaskSecret {
		t.Fatalf("oauth_client_secret = %#v, want ***", byPath["oauth_client_secret"].Value)
	}
	if keys, ok := byPath["api_keys"].Value.([]any); !ok || len(keys) != 1 || keys[0] != security.MaskSecret {
		t.Fatalf("api_keys = %#v, want [***]", byPath["api_keys"].Value)
	}

	// Verify Layer 5 (`code_override`) beats Layer 4 (`flag`).
	res5, err := LoadConfig(ctx, ConfigLoadOptions{
		ConfigFile:       yamlPath,
		ProbeCBSIfExists: true,
		FlagValues:       map[string]any{"dsn": cbsPath, "listen": "127.0.0.1:9003"},
		CodeOverrides:    map[string]any{"listen": "127.0.0.1:9004"},
	})
	if err != nil {
		t.Fatalf("LoadConfig 5-layer: %v", err)
	}
	if res5.Config.Listen != "127.0.0.1:9004" || res5.Sources["listen"] != SourceCodeOverride {
		t.Fatalf("Layer 5 code_override mismatch: listen=%q source=%q", res5.Config.Listen, res5.Sources["listen"])
	}

	// Verify `config schema` outputs valid JSON Schema.
	out.Reset()
	errBuf.Reset()
	if code := runCLI(ctx, []string{"config", "schema", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("config schema exit = %d, stderr=%s", code, errBuf.String())
	}
	if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"listen"`) {
		t.Fatalf("invalid config schema JSON: %s", out.String())
	}
}

func TestCLIHelpAndZeroConfigServe(t *testing.T) {
	ctx := context.Background()

	// All subcommands support --help and -h returning exit code 0.
	helpCases := [][]string{
		{"--help"},
		{"-h"},
		{"serve", "--help"},
		{"serve", "-h"},
		{"status", "--help"},
		{"config", "--help"},
		{"config", "schema", "--help"},
		{"config", "explain", "--help"},
		{"doctor", "--help"},
		{"call", "--help"},
	}
	for _, tc := range helpCases {
		var out, errBuf bytes.Buffer
		if code := runCLI(ctx, tc, &out, &errBuf); code != 0 {
			t.Fatalf("runCLI(%v) exit = %d, want 0; stderr=%s", tc, code, errBuf.String())
		}
		if strings.TrimSpace(out.String()) == "" {
			t.Fatalf("runCLI(%v) produced empty help output", tc)
		}
	}

	// Zero-config serve (no --config, default memory store) boots cleanly and stops on cancel.
	serveCtx, serveCancel := context.WithCancel(ctx)
	var out, errBuf syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- runCLI(serveCtx, []string{"serve", "--listen", "127.0.0.1:0", "--json"}, &out, &errBuf)
	}()

	waitUntil(t, 5*time.Second, func() bool {
		return strings.Contains(out.String(), `"event": "started"`)
	}, "serve started JSON event")

	serveCancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serve exit = %d, want 0; stderr=%s", code, errBuf.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for serve graceful shutdown")
	}
}

func TestRuntimeShutdownDrainsActiveLongLivedStreams(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var logBuf syncBuffer
	rt, err := NewRuntime(ctx, RuntimeOptions{
		Config: ConfigLoadOptions{
			CodeOverrides: map[string]any{
				"listen":              "127.0.0.1:0",
				"storage":             "memory",
				"enable_external_api": true,
				"default_locale":      "en-US",
			},
		},
		LogOutput: &logBuf,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	if err := rt.Start(ctx); err != nil {
		_ = rt.Shutdown(context.Background())
		t.Fatalf("Runtime.Start: %v", err)
	}

	// 1. Open active ConnectRPC SubscribeEvents stream and wait for REPLAY_COMPLETE.
	cli, err := connectsdk.Dial(ctx, rt.BaseURL(), connectsdk.WithTimeout(5*time.Second))
	if err != nil {
		t.Fatalf("connectsdk.Dial: %v", err)
	}
	defer func() { _ = cli.Close(context.Background()) }()

	eventCh, err := cli.SubscribeEvents(ctx, storage.EventFilter{}, 0)
	if err != nil {
		t.Fatalf("SubscribeEvents: %v", err)
	}
	select {
	case frame, ok := <-eventCh:
		if !ok || frame.Control == nil || frame.Control.Kind != domain.EventControlKindReplayComplete {
			t.Fatalf("expected REPLAY_COMPLETE ready frame, got ok=%v frame=%+v", ok, frame)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for SubscribeEvents REPLAY_COMPLETE")
	}

	// 2. Open active Remote Bridge WorkerClient (WatchCommands) and wait for Ready.
	worker, err := bridge.NewWorkerClient(bridge.WorkerConfig{
		Endpoint: rt.Addr(),
		NodeID:   "worker-drain-test",
		Name:     "Drain Test Worker",
		Version:  "1.0.0",
		Providers: []provider.ProviderDescriptor{{
			Type:        "xhs.rpa",
			Platform:    "xhs",
			DisplayName: "XHS RPA",
			StaticCaps:  capability.NewSet(capability.MessagingSend),
			Remote:      true,
		}},
	})
	if err != nil {
		t.Fatalf("NewWorkerClient: %v", err)
	}
	defer func() { _ = worker.Close(context.Background()) }()

	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		_ = worker.Run(ctx)
	}()
	select {
	case <-worker.Ready():
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for WorkerClient Ready")
	}

	// 3. Open active Web UI SSE stream (/ui/stream/events) and read initial comment.
	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rt.BaseURL()+"/ui/stream/events", nil)
	if err != nil {
		t.Fatalf("NewRequest SSE: %v", err)
	}
	sseCli := &http.Client{}
	sseResp, err := sseCli.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /ui/stream/events: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	sseReader := bufio.NewReader(sseResp.Body)
	if line, err := sseReader.ReadString('\n'); err != nil || !strings.Contains(line, "connected") {
		t.Fatalf("expected SSE connected line, got %q err=%v", line, err)
	}

	// Trigger Runtime.Shutdown while all 3 long-lived streams are still actively connected!
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer drainCancel()
	if err := rt.Shutdown(drainCtx); err != nil {
		t.Fatalf("Runtime.Shutdown with active streams failed: %v", err)
	}

	// Verify all 3 client streams terminate promptly once server drains.
	select {
	case _, open := <-eventCh:
		if open {
			// Drain any buffered control frame until closure.
			for range eventCh {
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("SubscribeEvents stream did not close after Runtime.Shutdown")
	}
	select {
	case <-workerDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("WorkerClient.Run did not exit after Runtime.Shutdown")
	}
	sseCli.CloseIdleConnections()
}

func TestRuntimeBridgeWebSocketTunnelEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	rt, err := NewRuntime(ctx, RuntimeOptions{
		Config: ConfigLoadOptions{
			CodeOverrides: map[string]any{
				"listen":           "127.0.0.1:0",
				"storage":          "memory",
				"enable_bridge_ws": true,
				"ws_listen":        "127.0.0.1:0",
			},
		},
		LogOutput: io.Discard,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("Runtime.Start: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	if rt.WSAddr() == "" {
		t.Fatal("expected WSAddr to be bound when enable_bridge_ws=true")
	}

	// Register node over Hub so remote provider xhs.rpa is projected.
	nodeID := "ws-node-e2e"
	if _, err := rt.BridgeHub().RegisterNode(ctx, nodeID, "WS Worker", "1.0.0", []provider.ProviderDescriptor{{
		Type:        "xhs.rpa",
		Platform:    "xhs",
		DisplayName: "XHS RPA WS",
		StaticCaps:  capability.NewSet(capability.MessagingSend),
		Remote:      true,
	}}, nil, nil); err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}

	// Open full-duplex RFC 008 Connect WebSocket Tunnel.
	wsCli, err := bridgews.Dial(rt.WSAddr(), bridgews.WithCodec("proto"))
	if err != nil {
		t.Fatalf("bridgews.Dial: %v", err)
	}
	defer func() { _ = wsCli.Close(context.Background()) }()

	st, err := wsCli.OpenTunnel(ctx, message.Metadata{
		"x-node-id": []string{nodeID},
	})
	if err != nil {
		t.Fatalf("OpenTunnel: %v", err)
	}

	// Read initial ws_tunnel_ready heartbeat control frame.
	envReady, err := st.Recv()
	if err != nil {
		t.Fatalf("recv ready frame: %v", err)
	}
	ctrl := envReady.Body.(*societyv1.WatchCommandsResponse).GetControl()
	if ctrl == nil || ctrl.Message != "ws_tunnel_ready" {
		t.Fatalf("expected ws_tunnel_ready control frame, got %+v", envReady.Body)
	}

	// Start tunnel responder BEFORE StartAccount so account.start commands over WS are handled.
	tunnelDone := make(chan struct{})
	go func() {
		defer close(tunnelDone)
		for {
			env, rerr := st.Recv()
			if rerr != nil {
				return
			}
			cmd := env.Body.(*societyv1.WatchCommandsResponse).GetCommand()
			if cmd == nil {
				continue
			}
			payload := `{}`
			if cmd.Method == "messaging.send" {
				payload = `{"message_id":"ws-msg-99","account_id":"acc-ws-e2e","target_id":"u-1","text":"echo-ws"}`
			}
			if serr := st.Send(&message.Envelope{
				Body: &societyv1.ReportResultRequest{
					NodeId:      nodeID,
					CommandId:   cmd.CommandId,
					Ok:          true,
					PayloadJson: payload,
				},
			}); serr != nil {
				return
			}
		}
	}()
	defer func() {
		cancel()
		_ = wsCli.Close(context.Background())
		<-tunnelDone
	}()

	// Create and start account on the remote WS provider.
	acc, err := rt.Engine().CreateAccount(ctx, engine.CreateAccountRequest{
		AccountID:    "acc-ws-e2e",
		ProviderID:   "xhs.rpa",
		DisplayName:  "WS E2E Account",
		WriteEnabled: true,
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := rt.Engine().StartAccount(ctx, acc.AccountID); err != nil {
		t.Fatalf("StartAccount via WS tunnel: %v", err)
	}

	msg, err := rt.Engine().SendMessage(ctx, acc.AccountID, provider.SendMessageRequest{
		TargetID: "u-1",
		Kind:     domain.MessageKindText,
		Text:     "hello ws tunnel",
	})
	if err != nil {
		t.Fatalf("SendMessage via WS tunnel: %v", err)
	}
	if msg.MessageID != "ws-msg-99" || msg.Text != "echo-ws" {
		t.Fatalf("unexpected WS tunnel SendMessage result: %+v", msg)
	}
}

func TestWebGojaTemplatesValidateAndLoad(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	defer func() { _ = st.Close() }()
	sc := scope.NewRoot("tpl-test")
	defer sc.Close()

	rt := gojascript.New(gojascript.Options{
		RootScope:   sc,
		Store:       st,
		KVStore:     st,
		EvalTimeout: 3 * time.Second,
	})
	defer func() { _ = rt.Close(context.Background()) }()

	eng, err := engine.New(engine.Options{
		Store:         st,
		ScriptRuntime: rt,
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer func() { _ = eng.Shutdown(context.Background()) }()

	templates := web.GojaTemplates()
	if len(templates) < 4 {
		t.Fatalf("expected >=4 starter templates, got %d", len(templates))
	}
	for id, tpl := range templates {
		rec := domain.PluginRecord{
			PluginID:     "tpl-" + id,
			Name:         tpl.Name,
			Kind:         domain.PluginKindJS,
			Enabled:      true,
			Permissions:  tpl.Permissions,
			AllowedHosts: tpl.AllowedHosts,
			SourceCode:   tpl.Source,
		}
		res, err := rt.Validate(ctx, rec)
		if err != nil || !res.Valid {
			t.Fatalf("template %q failed Validate: err=%v valid=%v diagnostics=%+v", id, err, res.Valid, res.Diagnostics)
		}
		if _, err := rt.Load(ctx, eng.RootScope(), rec, eng); err != nil {
			t.Fatalf("template %q failed Load: %v", id, err)
		}
		if err := rt.Unload(ctx, rec.PluginID); err != nil {
			t.Fatalf("template %q failed Unload: %v", id, err)
		}
	}
}

func TestDoctorPersistedAccountsRemoteNodesAndPlugins(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "doctor.db")
	cs, err := cbsstore.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("cbsstore.Open: %v", err)
	}

	// 1. Account missing required bot_token (plus a secret placeholder to verify zero leak).
	if err := cs.CreateAccount(ctx, domain.Account{
		AccountID:  "tg-missing-tok",
		ProviderID: "telegram.bot",
		Platform:   "telegram",
		Config: map[string]any{
			"webhook_secret": "ULTRA_SECRET_DO_NOT_LEAK",
		},
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	// 2. Offline remote bridge node.
	if err := cs.UpsertRemoteNode(ctx, domain.RemoteNodeInfo{
		NodeID:      "node-offline-1",
		Name:        "Offline Worker",
		Status:      domain.BridgeNodeStatusOffline,
		ProviderIDs: []string{"xhs.rpa"},
	}); err != nil {
		t.Fatalf("UpsertRemoteNode: %v", err)
	}
	// 3. Enabled invalid JS plugin -> doctor OK must be false.
	badPlug := domain.PluginRecord{
		PluginID:   "bad-js-plug",
		Name:       "Bad Plugin",
		Kind:       domain.PluginKindJS,
		Enabled:    true,
		SourceCode: "function apply( { SYNTAX ERROR",
	}
	if err := cs.SavePlugin(ctx, badPlug); err != nil {
		t.Fatalf("SavePlugin: %v", err)
	}
	_ = cs.Close()

	findCheck := func(rep DoctorReport, name string) DoctorCheck {
		t.Helper()
		for _, c := range rep.Checks {
			if c.Name == name {
				return c
			}
		}
		t.Fatalf("missing doctor check %q in report %+v", name, rep.Checks)
		return DoctorCheck{}
	}

	rep := RunDoctor(ctx, DoctorOptions{
		Root: "../..",
		ConfigOpts: ConfigLoadOptions{
			FlagValues: map[string]any{
				"storage": "cbs",
				"dsn":     dbPath,
			},
		},
	})
	if rep.OK {
		t.Fatalf("expected doctor OK=false when enabled JS plugin is invalid, got %+v", rep)
	}
	rawJSON, _ := json.Marshal(rep)
	if strings.Contains(string(rawJSON), "ULTRA_SECRET_DO_NOT_LEAK") {
		t.Fatalf("doctor report leaked account config value!")
	}
	if c := findCheck(rep, "accounts_credentials"); c.Status != doctorStatusWarn {
		t.Fatalf("expected accounts_credentials warn, got %+v", c)
	}
	if c := findCheck(rep, "remote_nodes"); c.Status != doctorStatusWarn {
		t.Fatalf("expected remote_nodes warn, got %+v", c)
	}
	if c := findCheck(rep, "persisted_plugins"); c.Status != doctorStatusFail {
		t.Fatalf("expected persisted_plugins fail, got %+v", c)
	}

	// Disable the invalid JS plugin -> persisted_plugins downgrades to warn and OK becomes true.
	cs2, err := cbsstore.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen cbs: %v", err)
	}
	badPlug.Enabled = false
	if err := cs2.SavePlugin(ctx, badPlug); err != nil {
		t.Fatalf("SavePlugin(disabled): %v", err)
	}
	_ = cs2.Close()

	rep2 := RunDoctor(ctx, DoctorOptions{
		Root: "../..",
		ConfigOpts: ConfigLoadOptions{
			FlagValues: map[string]any{
				"storage": "cbs",
				"dsn":     dbPath,
			},
		},
	})
	if !rep2.OK {
		t.Fatalf("expected doctor OK=true when invalid JS plugin is disabled, got %+v", rep2)
	}
	if c := findCheck(rep2, "persisted_plugins"); c.Status != doctorStatusWarn {
		t.Fatalf("expected persisted_plugins warn when disabled, got %+v", c)
	}
}
