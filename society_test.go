package society_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/eslizn/society"
	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/security"
)

type stubFactory struct {
	typ string
}

func (f stubFactory) Descriptor() provider.ProviderDescriptor {
	typ := f.typ
	if typ == "" {
		typ = "stub.memory"
	}
	return provider.ProviderDescriptor{
		Type:          typ,
		Platform:      "stub",
		AccessChannel: provider.AccessChannelMock,
		AccountKind:   provider.AccountKindMock,
		DisplayName:   "Stub Memory",
		StaticCaps:    capability.NewSet(capability.MessagingSend, capability.MessagingHistory),
	}
}

func (f stubFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	return &stubDriver{
		desc:      f.Descriptor(),
		accountID: cfg.AccountID,
		now:       host.Now,
		events:    make(chan domain.EventEnvelope, 8),
	}, nil
}

type stubDriver struct {
	desc      provider.ProviderDescriptor
	accountID string
	now       func() time.Time
	events    chan domain.EventEnvelope
	mu        sync.Mutex
	seq       int
}

func (d *stubDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *stubDriver) Start(context.Context) error             { return nil }
func (d *stubDriver) Stop(context.Context) error              { return nil }
func (d *stubDriver) Health(context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline}
}
func (d *stubDriver) ResolveCapabilities(context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}
func (d *stubDriver) Events() <-chan domain.EventEnvelope { return d.events }

func (d *stubDriver) SendMessage(_ context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	return domain.Message{
		MessageID:  fmt.Sprintf("stub-msg-%d", d.seq),
		AccountID:  d.accountID,
		TargetID:   req.TargetID,
		Kind:       req.Kind,
		Text:       req.Text,
		IsOutgoing: true,
		Timestamp:  d.now(),
	}, nil
}

func (d *stubDriver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	return d.SendMessage(ctx, provider.SendMessageRequest{TargetID: req.TargetID, Kind: req.Kind, Text: req.Text})
}
func (d *stubDriver) RecallMessage(context.Context, provider.RecallMessageRequest) error { return nil }
func (d *stubDriver) EditMessage(context.Context, provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, nil
}
func (d *stubDriver) ForwardMessage(context.Context, provider.ForwardMessageRequest) ([]domain.Message, error) {
	return nil, nil
}
func (d *stubDriver) ListMessages(context.Context, provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	return provider.ListMessagesResult{}, nil
}
func (d *stubDriver) MarkRead(context.Context, provider.MarkReadRequest) error { return nil }

func TestNewZeroConfigLifecycleAndMessaging(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cli, err := society.New(society.WithProvider(stubFactory{}))
	if err != nil {
		t.Fatalf("society.New: %v", err)
	}
	if cli.Webhooks() == nil {
		t.Fatal("expected non-nil Webhooks registry")
	}

	// Create read-only account first to verify write guardrail.
	if _, err := cli.Accounts().Create(ctx, engine.CreateAccountRequest{
		AccountID:    "acc-1",
		ProviderID:   "stub.memory",
		DisplayName:  "Facade Test",
		WriteEnabled: false,
	}); err != nil {
		t.Fatalf("Accounts().Create: %v", err)
	}

	h, err := cli.Account(ctx, "acc-1")
	if err != nil {
		t.Fatalf("Account: %v", err)
	}
	if err := h.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	msgCli, ok := h.Messaging()
	if !ok {
		t.Fatal("expected Messaging() true")
	}
	if _, err := msgCli.SendText(ctx, "room-1", "blocked"); !errors.Is(err, domain.ErrWriteDisabled) {
		t.Fatalf("expected ErrWriteDisabled, got %v", err)
	}
	if err := h.SetWriteEnabled(ctx, true, "enable for send"); err != nil {
		t.Fatalf("SetWriteEnabled: %v", err)
	}

	gotCh := make(chan domain.Message, 1)
	stop, err := cli.OnMessage(storage.EventFilter{AccountIDs: []string{"acc-1"}}, func(_ context.Context, msg domain.Message, _ domain.EventEnvelope) {
		gotCh <- msg
	})
	if err != nil {
		t.Fatalf("OnMessage: %v", err)
	}
	defer stop()

	sent, err := msgCli.SendText(ctx, "room-1", "hello facade", "idem-1")
	if err != nil || sent.Text != "hello facade" {
		t.Fatalf("SendText: %+v err=%v", sent, err)
	}

	if _, err := cli.Engine().IngestEvent(ctx, domain.EventEnvelope{
		AccountID: "acc-1",
		Platform:  "stub",
		Message: &domain.Message{
			MessageID: "in-1",
			AccountID: "acc-1",
			TargetID:  "room-1",
			Kind:      domain.MessageKindText,
			Text:      "ping",
		},
	}); err != nil {
		t.Fatalf("IngestEvent: %v", err)
	}

	select {
	case m := <-gotCh:
		if m.Text != "ping" {
			t.Fatalf("unexpected inbound message: %+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnMessage")
	}

	if err := cli.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !cli.Engine().IsDraining() {
		t.Fatal("expected owned engine to be shut down after Close")
	}
}

func TestNewProviderRegistrationFailureCleansUp(t *testing.T) {
	t.Parallel()
	_, err := society.New(society.WithProvider(stubFactory{typ: "stub.dup"}, stubFactory{typ: "stub.dup"}))
	if !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("expected ErrAlreadyExists for duplicate provider, got %v", err)
	}
}

func TestNewFromEngineDoesNotOwnShutdown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	if _, err := society.NewFromEngine(nil); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for nil engine, got %v", err)
	}

	st := society.NewMemoryStore()
	defer func() { _ = st.Close() }()

	eng, err := engine.New(engine.Options{SecretBox: security.NewPlaintextBox(), Store: st})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer func() { _ = eng.Shutdown(ctx) }()

	cli, err := society.NewFromEngine(eng)
	if err != nil {
		t.Fatalf("NewFromEngine: %v", err)
	}
	if _, err := cli.RegisterProvider(stubFactory{}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	if err := cli.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if eng.IsDraining() {
		t.Fatal("NewFromEngine.Close must not shut down caller-owned engine")
	}
}

func TestSecretBoxPolicy(t *testing.T) {
	ctx := context.Background()
	c, err := society.New(society.WithProvider(stubFactory{}))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	a, err := c.Accounts().Create(ctx, engine.CreateAccountRequest{ProviderID: "stub.memory", Config: map[string]any{"api_token": "fixture"}})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := c.Engine().Store().GetAccount(ctx, a.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Config["api_token"] != "***" || !security.IsEncrypted(stored.Config["api_token"].(string)) {
		t.Fatal("expected masked API and encrypted storage")
	}
	st := society.NewMemoryStore()
	defer st.Close()
	if _, err := society.New(society.WithStore(st)); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("missing box: %v", err)
	}
}

func TestCloseTimeoutContinuesAndRejectsListeners(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, err := society.New(society.WithDrainTimeout(time.Second))
		if err != nil {
			t.Fatal(err)
		}
		entered, resume := make(chan struct{}), make(chan struct{})
		_, err = c.OnMessage(storage.EventFilter{}, func(context.Context, domain.Message, domain.EventEnvelope) { close(entered); <-resume })
		if err != nil {
			t.Fatal(err)
		}
		if _, err = c.Engine().IngestEvent(context.Background(), domain.EventEnvelope{Message: &domain.Message{}}); err != nil {
			t.Fatal(err)
		}
		<-entered
		if err = c.Close(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("blocked callback: %v", err)
		}
		if _, err = c.OnPublication(storage.EventFilter{}, func(context.Context, domain.Publication, domain.EventEnvelope) {}); !errors.Is(err, domain.ErrAccountNotReady) {
			t.Fatal(err)
		}
		if _, err = c.SubscribeEvents(context.Background(), storage.EventFilter{}, 0); !errors.Is(err, domain.ErrAccountNotReady) {
			t.Fatal(err)
		}
		close(resume)
		if err = c.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestListenerCanCancelItself(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, err := society.New()
		if err != nil {
			t.Fatal(err)
		}
		ready, done := make(chan struct{}), make(chan struct{})
		var stop func()
		stop, err = c.OnMessage(storage.EventFilter{}, func(ctx context.Context, _ domain.Message, _ domain.EventEnvelope) {
			<-ready
			stop()
			<-ctx.Done()
			close(done)
		})
		if err != nil {
			t.Fatal(err)
		}
		close(ready)
		if _, err = c.Engine().IngestEvent(context.Background(), domain.EventEnvelope{Message: &domain.Message{}}); err != nil {
			t.Fatal(err)
		}
		<-done
		if err = c.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("PRIVATE READER") }

func TestSnapshotIsolationAndConcurrentRefresh(t *testing.T) {
	ctx := context.Background()
	c, err := society.New(society.WithProvider(stubFactory{}))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	if _, _, err := c.UploadBlob(ctx, domain.BlobMeta{}, failingReader{}); !errors.Is(err, domain.ErrUpstreamTemporary) || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatal(err)
	}
	values := []string{"initial"}
	_, err = c.Accounts().Create(ctx, engine.CreateAccountRequest{AccountID: "a", ProviderID: "stub.memory", Config: map[string]any{"nested": map[string]any{"values": values}}})
	if err != nil {
		t.Fatal(err)
	}
	values[0] = "changed"
	h, err := c.Account(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	get := func() []string { return h.Info().Config["nested"].(map[string]any)["values"].([]string) }
	if get()[0] != "initial" {
		t.Fatal("storage shares caller-owned data")
	}
	get()[0] = "changed"
	if get()[0] != "initial" {
		t.Fatal("handle shares caller-owned data")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 50 {
				if err := h.Refresh(ctx); err != nil {
					t.Error(err)
					return
				}
				h.Messaging()
				h.Capabilities()
				get()[0] = "local"
			}
		})
	}
	wg.Wait()
}
