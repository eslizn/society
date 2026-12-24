package bridge_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/argos-io/argos/core/server"
	httptransport "github.com/argos-io/argos/plugin/transport/http"
	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
	"github.com/eslizn/society/plugin/bridge"
	"github.com/eslizn/society/plugin/storage/memory"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{now: t} }
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func startBridgeServer(t *testing.T, hub *bridge.Hub) (string, func()) {
	t.Helper()
	tr, err := httptransport.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("httptransport.Listen: %v", err)
	}
	srv, err := bridge.NewServer(hub, server.WithTransports(tr))
	if err != nil {
		_ = tr.Close(context.Background())
		t.Fatalf("bridge.NewServer: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ctx)
	}()

	cleanup := func() {
		drainCtx, drainCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer drainCancel()
		_ = srv.Drain(drainCtx)
		cancel()
		<-done
	}
	return tr.Addr(), cleanup
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", desc)
}

func TestBridgeEndToEndConnectRPCXhsRPAWorker(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	store := memory.New()
	eng, err := engine.New(engine.Options{
		Store:                    store,
		DefaultHeartbeatInterval: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Shutdown(context.Background())

	hub, err := bridge.NewHub(
		eng,
		bridge.WithHeartbeatInterval(40*time.Millisecond),
		bridge.WithLeaseTTL(5*time.Second),
		bridge.WithCommandTimeout(5*time.Second),
	)
	if err != nil {
		t.Fatalf("bridge.NewHub: %v", err)
	}
	defer hub.Close()

	addr, stopSrv := startBridgeServer(t, hub)
	defer stopSrv()

	xhsSchema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"cookie": {"type": "string", "secret": true}
		}
	}`)

	worker, err := bridge.NewWorkerClient(bridge.WorkerConfig{
		Endpoint:               addr,
		NodeID:                 "worker-xhs-1",
		Name:                   "Xiaohongshu Playwright Worker",
		Version:                "1.0.0",
		Labels:                 map[string]string{"region": "hk"},
		HeartbeatInterval:      50 * time.Millisecond,
		WatchHeartbeatInterval: 30 * time.Millisecond,
		Providers: []provider.ProviderDescriptor{
			{
				Type:         "xhs.rpa",
				Platform:     "xhs",
				DisplayName:  "Xiaohongshu RPA",
				Description:  "Browser RPA bridge for Xiaohongshu",
				Version:      "1.0.0",
				StaticCaps:   capability.NewSet(capability.MessagingSend, capability.PublishText, capability.PublishImage),
				ConfigSchema: xhsSchema,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewWorkerClient: %v", err)
	}
	defer worker.Close(context.Background())

	var (
		cmdMu          sync.Mutex
		lastSendCmdID  string
		receivedMethod []string
	)

	worker.Handle("messaging.send", func(_ context.Context, cmd bridge.Command) (string, error) {
		cmdMu.Lock()
		lastSendCmdID = cmd.CommandID
		receivedMethod = append(receivedMethod, cmd.Method)
		cmdMu.Unlock()

		var req provider.SendMessageRequest
		if err := json.Unmarshal([]byte(cmd.PayloadJSON), &req); err != nil {
			return "", domain.WrapError(domain.ErrInvalidArgument, err.Error())
		}
		raw, _ := json.Marshal(domain.Message{
			MessageID:  "xhs-msg-101",
			AccountID:  cmd.AccountID,
			Platform:   "xhs",
			TargetID:   req.TargetID,
			TargetKind: req.TargetKind,
			Kind:       req.Kind,
			Text:       "rpa:" + req.Text,
			IsOutgoing: true,
		})
		return string(raw), nil
	})

	worker.Handle("publishing.publish", func(_ context.Context, cmd bridge.Command) (string, error) {
		cmdMu.Lock()
		receivedMethod = append(receivedMethod, cmd.Method)
		cmdMu.Unlock()

		var req provider.PublishContentRequest
		if err := json.Unmarshal([]byte(cmd.PayloadJSON), &req); err != nil {
			return "", domain.WrapError(domain.ErrInvalidArgument, err.Error())
		}
		raw, _ := json.Marshal(domain.Publication{
			PublicationID: "xhs-note-77",
			AccountID:     cmd.AccountID,
			Platform:      "xhs",
			Kind:          req.Kind,
			Status:        domain.PublishStatusPublished,
			RemoteID:      "note_67890",
			RemoteURL:     "https://www.xiaohongshu.com/explore/note_67890",
			Title:         req.Title,
			Body:          req.Body,
		})
		return string(raw), nil
	})

	// 1. Start WorkerClient over real ConnectRPC.
	workerCtx, workerCancel := context.WithCancel(ctx)
	workerDone := make(chan error, 1)
	go func() {
		workerDone <- worker.Run(workerCtx)
	}()

	select {
	case <-worker.Ready():
	case err := <-workerDone:
		t.Fatalf("worker exited prematurely before ready: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for worker WatchCommands ready")
	}

	// Verify provider registered dynamically in Engine and node persisted in Store.
	desc, err := eng.GetProvider("xhs.rpa")
	if err != nil {
		t.Fatalf("engine.GetProvider(xhs.rpa): %v", err)
	}
	if !desc.Remote || desc.NodeID != "worker-xhs-1" || !desc.StaticCaps.Has(capability.PublishText) {
		t.Fatalf("unexpected registered remote descriptor: %+v", desc)
	}
	nodeInfo, err := store.GetRemoteNode(ctx, "worker-xhs-1")
	if err != nil || nodeInfo.Status != domain.BridgeNodeStatusOnline {
		t.Fatalf("store.GetRemoteNode: info=%+v err=%v", nodeInfo, err)
	}

	// 2. Create and start account on the dynamically registered xhs.rpa provider.
	acc, err := eng.CreateAccount(ctx, engine.CreateAccountRequest{
		AccountID:    "acc-xhs-1",
		ProviderID:   "xhs.rpa",
		DisplayName:  "Brand XHS",
		WriteEnabled: true,
		Config:       map[string]any{"cookie": "s=secret-cookie"},
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if acc.Config["cookie"] != "***" {
		t.Fatalf("expected secret cookie masked as ***, got %+v", acc.Config)
	}
	acc, err = eng.StartAccount(ctx, acc.AccountID)
	if err != nil {
		t.Fatalf("StartAccount: %v", err)
	}
	if acc.Status != domain.AccountStatusOnline {
		t.Fatalf("account status after Start = %q, want online", acc.Status)
	}

	// 3. Dispatch SendMessage and PublishContent through Engine -> Hub -> ConnectRPC WatchCommands -> Worker -> ReportResult.
	msg, err := eng.SendMessage(ctx, acc.AccountID, provider.SendMessageRequest{
		TargetID:   "xhs-user-42",
		TargetKind: domain.TargetKindUser,
		Kind:       domain.MessageKindText,
		Text:       "hello xhs",
	})
	if err != nil {
		t.Fatalf("engine.SendMessage over bridge: %v", err)
	}
	if msg.MessageID != "xhs-msg-101" || msg.Text != "rpa:hello xhs" {
		t.Fatalf("unexpected SendMessage result: %+v", msg)
	}

	pub, err := eng.PublishContent(ctx, acc.AccountID, provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Title: "Autumn Coffee Guide",
		Body:  "Fresh pour-over notes",
	})
	if err != nil {
		t.Fatalf("engine.PublishContent over bridge: %v", err)
	}
	if pub.PublicationID != "xhs-note-77" || pub.Status != domain.PublishStatusPublished || pub.RemoteID != "note_67890" {
		t.Fatalf("unexpected PublishContent result: %+v", pub)
	}

	// 4. Verify idempotent ReportResult deduplication by command_id.
	cmdMu.Lock()
	dupCmdID := lastSendCmdID
	cmdMu.Unlock()
	dupResp, err := worker.ReportResult(ctx, &societyv1.ReportResultRequest{
		NodeId:      "worker-xhs-1",
		CommandId:   dupCmdID,
		Ok:          true,
		PayloadJson: `{"message_id":"ignored-retry"}`,
	})
	if err != nil {
		t.Fatalf("duplicate ReportResult: %v", err)
	}
	if !dupResp.Accepted || !dupResp.Duplicate {
		t.Fatalf("expected duplicate=true on command_id replay, got %+v", dupResp)
	}

	// 5. Subscribe to Engine events, then push an inbound event from WorkerClient.
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	evStream, err := eng.SubscribeEvents(subCtx, engine.SubscribeOptions{
		Filter: storage.EventFilter{
			AccountIDs: []string{acc.AccountID},
			Topics:     []string{engine.TopicInboundMessage.Name()},
		},
	})
	if err != nil {
		t.Fatalf("SubscribeEvents: %v", err)
	}
	select {
	case readyFrame := <-evStream:
		if readyFrame.Control == nil || readyFrame.Control.Kind != domain.EventControlKindReplayComplete {
			t.Fatalf("expected initial REPLAY_COMPLETE ready frame, got %+v", readyFrame)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for SubscribeEvents REPLAY_COMPLETE ready frame")
	}

	inEv := domain.EventEnvelope{
		EventID:   "xhs-ev-999",
		Topic:     engine.TopicInboundMessage.Name(),
		AccountID: acc.AccountID,
		Platform:  "xhs",
		TargetID:  "xhs-user-42",
		Message: &domain.Message{
			MessageID:  "xhs-in-1",
			AccountID:  acc.AccountID,
			Platform:   "xhs",
			TargetID:   "xhs-user-42",
			TargetKind: domain.TargetKindUser,
			SenderID:   "xhs-user-42",
			Kind:       domain.MessageKindText,
			Text:       "Hi from Xiaohongshu!",
		},
	}
	pushResp, err := worker.PushEvents(ctx, inEv, inEv) // push same event_id twice to test dedup
	if err != nil {
		t.Fatalf("worker.PushEvents: %v", err)
	}
	if pushResp.AcceptedCount != 1 || pushResp.LatestCursor <= 0 || len(pushResp.DuplicateEventIds) != 1 || pushResp.DuplicateEventIds[0] != "xhs-ev-999" {
		t.Fatalf("unexpected PushEvents response: %+v", pushResp)
	}

	// Verify event delivered to Engine subscriber exactly once (no double-ingestion).
	select {
	case frame := <-evStream:
		if frame.Event == nil || frame.Event.EventID != "xhs-ev-999" || frame.Event.Message == nil || frame.Event.Message.Text != "Hi from Xiaohongshu!" {
			t.Fatalf("unexpected subscribed event frame: %+v", frame)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for inbound event in engine")
	}

	// Verify at least 1 heartbeat control frame was observed on WatchCommands.
	waitUntil(t, 2*time.Second, func() bool { return worker.HeartbeatsReceived() >= 2 }, "at least 2 heartbeat frames")

	// 6. Disconnect worker -> node goes offline & CapabilityReport degrades!
	workerCancel()
	select {
	case <-workerDone:
	case <-time.After(3 * time.Second):
		t.Fatalf("worker.Run did not exit after cancel")
	}

	waitUntil(t, 3*time.Second, func() bool { return !hub.IsNodeOnline("worker-xhs-1") }, "hub marks worker offline after WatchCommands disconnect")

	offlineNode, err := store.GetRemoteNode(ctx, "worker-xhs-1")
	if err != nil || offlineNode.Status != domain.BridgeNodeStatusOffline {
		t.Fatalf("expected offline node in store, got %+v err=%v", offlineNode, err)
	}

	rep, err := eng.GetCapabilities(ctx, acc.AccountID)
	if err != nil {
		t.Fatalf("engine.GetCapabilities after disconnect: %v", err)
	}
	if rep.ActiveCaps.Len() != 0 {
		t.Fatalf("expected all ActiveCaps disabled after worker disconnect, got %v", rep.ActiveCaps.Strings())
	}
	reason, ok := rep.Reason(capability.PublishText)
	if !ok || !strings.Contains(reason.Resolve(nil, "en-US"), domain.ErrRemoteNodeOffline.Error()) {
		t.Fatalf("expected ErrRemoteNodeOffline disabled reason for publish.text, got %+v", reason)
	}
	foundOfflineChip := false
	for _, chip := range rep.SummaryChips {
		if chip.Key == "remote.node_offline" && !chip.Enabled && chip.Tone == "warning" {
			foundOfflineChip = true
		}
	}
	if !foundOfflineChip {
		t.Fatalf("expected remote.node_offline warning chip after disconnect, got %+v", rep.SummaryChips)
	}

	degradedAcc, err := eng.GetAccount(ctx, acc.AccountID)
	if err != nil {
		t.Fatalf("engine.GetAccount after disconnect: %v", err)
	}
	if degradedAcc.Status != domain.AccountStatusDegraded {
		t.Fatalf("expected account status degraded when worker offline, got %q", degradedAcc.Status)
	}
}

func TestBridgeHubHeartbeatLeaseAndScopeUnregister(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))

	store := memory.New()
	eng, err := engine.New(engine.Options{
		Store: store,
		Now:   clk.Now,
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Shutdown(context.Background())

	hub, err := bridge.NewHub(
		eng,
		bridge.WithClock(clk.Now),
		bridge.WithHeartbeatInterval(10*time.Second),
		bridge.WithLeaseTTL(30*time.Second),
	)
	if err != nil {
		t.Fatalf("bridge.NewHub: %v", err)
	}

	// Unknown node Heartbeat triggers re_register_required=true.
	_, reReg, err := hub.Heartbeat(ctx, "ghost-node", domain.BridgeNodeStatusOnline, nil)
	if err != nil || !reReg {
		t.Fatalf("unknown node Heartbeat: reReg=%v err=%v, want reReg=true", reReg, err)
	}

	_, err = hub.RegisterNode(ctx, "node-wc", "WeChat Worker", "1.0", []provider.ProviderDescriptor{
		{
			Type:       "wechat.personal",
			StaticCaps: capability.NewSet(capability.MessagingSend),
		},
	}, nil, nil)
	if err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}
	if !hub.IsNodeOnline("node-wc") {
		t.Fatalf("expected node-wc online immediately after RegisterNode")
	}

	// Advance 20s and refresh heartbeat -> still online.
	clk.Advance(20 * time.Second)
	_, reReg, err = hub.Heartbeat(ctx, "node-wc", domain.BridgeNodeStatusOnline, map[string]domain.AccountStatus{
		"acc-1": domain.AccountStatusOnline,
	})
	if err != nil || reReg {
		t.Fatalf("known node Heartbeat: reReg=%v err=%v", reReg, err)
	}
	if !hub.IsNodeOnline("node-wc") {
		t.Fatalf("expected node-wc still online after heartbeat")
	}

	// Advance 31s past LeaseTTL -> offline & CheckLiveness marks store offline.
	clk.Advance(31 * time.Second)
	if hub.IsNodeOnline("node-wc") {
		t.Fatalf("expected node-wc offline after LeaseTTL expired")
	}
	expired := hub.CheckLiveness(ctx)
	if len(expired) != 1 || expired[0] != "node-wc" {
		t.Fatalf("CheckLiveness = %v, want [node-wc]", expired)
	}
	stored, err := store.GetRemoteNode(ctx, "node-wc")
	if err != nil || stored.Status != domain.BridgeNodeStatusOffline {
		t.Fatalf("expected store status offline after CheckLiveness, got %+v err=%v", stored, err)
	}

	// Closing Hub unwinds child Scope and unregisters wechat.personal from Engine.
	if err := hub.Close(); err != nil {
		t.Fatalf("hub.Close: %v", err)
	}
	if _, err := eng.GetProvider("wechat.personal"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected wechat.personal unregistered after hub.Close, got err=%v", err)
	}
}

func TestBridgeWorkerErrorPropagationAndCustomFactoryBuilder(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	store := memory.New()
	eng, err := engine.New(engine.Options{Store: store})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Shutdown(context.Background())

	var builderCalled bool
	var builderMu sync.Mutex
	hub, err := bridge.NewHub(
		eng,
		bridge.WithHeartbeatInterval(50*time.Millisecond),
		bridge.WithFactoryBuilder(func(desc provider.ProviderDescriptor, disp bridge.Dispatcher) (provider.ProviderFactory, error) {
			builderMu.Lock()
			builderCalled = true
			builderMu.Unlock()
			// Exercise default proxy behavior by using a tiny stub factory only to prove injection works.
			return &customTestFactory{desc: desc, disp: disp}, nil
		}),
	)
	if err != nil {
		t.Fatalf("bridge.NewHub: %v", err)
	}
	defer hub.Close()

	addr, stopSrv := startBridgeServer(t, hub)
	defer stopSrv()

	worker, err := bridge.NewWorkerClient(bridge.WorkerConfig{
		Endpoint: addr,
		NodeID:   "node-err",
		Providers: []provider.ProviderDescriptor{
			{Type: "tiktok.rpa", StaticCaps: capability.NewSet(capability.PublishVideo)},
		},
	})
	if err != nil {
		t.Fatalf("NewWorkerClient: %v", err)
	}
	defer worker.Close(context.Background())

	worker.Handle("publishing.publish", func(_ context.Context, _ bridge.Command) (string, error) {
		return "", domain.WrapError(domain.ErrRateLimited, "tiktok rate limit hit", domain.WithRetryable(true, 10*time.Second))
	})

	wCtx, wCancel := context.WithCancel(ctx)
	wDone := make(chan error, 1)
	go func() { wDone <- worker.Run(wCtx) }()
	defer func() {
		wCancel()
		<-wDone
	}()

	select {
	case <-worker.Ready():
	case <-time.After(3 * time.Second):
		t.Fatalf("worker did not become ready")
	}

	builderMu.Lock()
	called := builderCalled
	builderMu.Unlock()
	if !called {
		t.Fatalf("expected custom FactoryBuilder to be invoked on RegisterNode")
	}

	_, err = hub.Dispatch(ctx, "node-err", "acc-tt", "publishing.publish", `{}`, 3*time.Second)
	if !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited propagated from worker, got %v", err)
	}
	if !domain.IsRetryable(err) {
		t.Fatalf("expected propagated ErrRateLimited to be retryable")
	}
}

type customTestFactory struct {
	desc provider.ProviderDescriptor
	disp bridge.Dispatcher
}

func (f *customTestFactory) Descriptor() provider.ProviderDescriptor { return f.desc }
func (f *customTestFactory) NewDriver(_ context.Context, _ provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	return nil, domain.ErrUnsupportedCapability
}
