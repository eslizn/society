package society_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/eslizn/society"
	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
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
		Type:        typ,
		Platform:    "stub",
		DisplayName: "Stub Memory",
		StaticCaps:  capability.NewSet(capability.MessagingSend, capability.MessagingHistory),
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

	eng, err := engine.New(engine.Options{Store: st})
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
