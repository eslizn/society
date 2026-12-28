package engine

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/security"
)

func TestCooldownExpiryWithSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newMemStore()
		eng, err := New(Options{SecretBox: security.NewPlaintextBox(),
			Store: store,
			Now:   time.Now,
		})
		if err != nil {
			t.Fatalf("engine.New: %v", err)
		}
		defer func() { _ = eng.Shutdown(context.Background()) }()

		factory := &testFactory{
			desc: provider.ProviderDescriptor{
				Type:       "mock.synctest",
				Platform:   "mock",
				StaticCaps: capability.NewSet(capability.MessagingSend),
			},
		}
		if _, err := eng.RegisterProvider(nil, factory); err != nil {
			t.Fatalf("RegisterProvider: %v", err)
		}
		if _, err := eng.CreateAccount(context.Background(), CreateAccountRequest{
			AccountID:    "acc-cool",
			ProviderID:   "mock.synctest",
			WriteEnabled: true,
		}); err != nil {
			t.Fatalf("CreateAccount: %v", err)
		}
		if _, err := eng.StartAccount(context.Background(), "acc-cool"); err != nil {
			t.Fatalf("StartAccount: %v", err)
		}

		// Set a 30s inter-write cooldown interval using virtual clock.
		if _, err := eng.SetCooldown(context.Background(), "acc-cool", 30*time.Second); err != nil {
			t.Fatalf("SetCooldown: %v", err)
		}
		// First write succeeds and activates CoolingDownUntil = now + 30s.
		if _, err := eng.SendMessage(context.Background(), "acc-cool", provider.SendMessageRequest{
			TargetID: "r1", Kind: domain.MessageKindText, Text: "first",
		}); err != nil {
			t.Fatalf("expected first SendMessage to succeed, got %v", err)
		}
		// Immediate second write must hit ErrCooldownActive.
		if _, err := eng.SendMessage(context.Background(), "acc-cool", provider.SendMessageRequest{
			TargetID: "r1", Kind: domain.MessageKindText, Text: "blocked",
		}); !errors.Is(err, domain.ErrCooldownActive) {
			t.Fatalf("expected ErrCooldownActive, got %v", err)
		}

		// Advance virtual time past 30s instantaneously.
		time.Sleep(31 * time.Second)
		synctest.Wait()

		if _, err := eng.SendMessage(context.Background(), "acc-cool", provider.SendMessageRequest{
			TargetID: "r1", Kind: domain.MessageKindText, Text: "allowed",
		}); err != nil {
			t.Fatalf("expected SendMessage to succeed after cooldown expiry, got %v", err)
		}
	})
}

func TestGracefulDrainWithSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newMemStore()
		eng, err := New(Options{SecretBox: security.NewPlaintextBox(),
			Store: store,
			Now:   time.Now,
		})
		if err != nil {
			t.Fatalf("engine.New: %v", err)
		}

		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		factory := &testFactory{
			desc: provider.ProviderDescriptor{
				Type:       "mock.drain",
				Platform:   "mock",
				StaticCaps: capability.NewSet(capability.MessagingSend),
			},
			onCreate: func(cfg provider.AccountConfig) *testDriver {
				return &testDriver{
					desc: provider.ProviderDescriptor{
						Type:       "mock.drain",
						Platform:   "mock",
						StaticCaps: capability.NewSet(capability.MessagingSend),
					},
					events:      make(chan domain.EventEnvelope, 8),
					sendEntered: entered,
					sendBlockCh: release,
				}
			},
		}
		if _, err := eng.RegisterProvider(nil, factory); err != nil {
			t.Fatalf("RegisterProvider: %v", err)
		}
		if _, err := eng.CreateAccount(context.Background(), CreateAccountRequest{
			AccountID:    "acc-drain-st",
			ProviderID:   "mock.drain",
			WriteEnabled: true,
		}); err != nil {
			t.Fatalf("CreateAccount: %v", err)
		}
		if _, err := eng.StartAccount(context.Background(), "acc-drain-st"); err != nil {
			t.Fatalf("StartAccount: %v", err)
		}

		sendErrCh := make(chan error, 1)
		go func() {
			_, sErr := eng.SendMessage(context.Background(), "acc-drain-st", provider.SendMessageRequest{
				TargetID: "t1", Kind: domain.MessageKindText, Text: "in-flight",
			})
			sendErrCh <- sErr
		}()
		<-entered

		shutdownErrCh := make(chan error, 1)
		go func() {
			shutdownErrCh <- eng.Shutdown(context.Background())
		}()
		synctest.Wait()

		if !eng.IsDraining() {
			t.Fatalf("expected engine to be draining while in-flight op is blocked")
		}
		if _, err := eng.SendMessage(context.Background(), "acc-drain-st", provider.SendMessageRequest{
			TargetID: "t1", Kind: domain.MessageKindText, Text: "rejected",
		}); !errors.Is(err, domain.ErrAccountNotReady) {
			t.Fatalf("expected ErrAccountNotReady during drain, got %v", err)
		}
		select {
		case err := <-shutdownErrCh:
			t.Fatalf("Shutdown finished prematurely before in-flight op exited: %v", err)
		default:
		}

		close(release)
		synctest.Wait()

		if err := <-sendErrCh; err != nil {
			t.Fatalf("in-flight op failed: %v", err)
		}
		if err := <-shutdownErrCh; err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
	})
}

func TestCanceledShutdownStillStopsDriver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		e, _, f := newTestEngine(t, &now)
		ctx := context.Background()
		if _, err := e.CreateAccount(ctx, CreateAccountRequest{AccountID: "a", ProviderID: f.desc.Type}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.StartAccount(ctx, "a"); err != nil {
			t.Fatal(err)
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if err := e.Shutdown(canceled); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := e.Shutdown(ctx); err != nil {
			t.Fatal(err)
		}
		if !f.lastDriver.stopped.Load() || !e.RootScope().Closed() {
			t.Fatal("cleanup skipped")
		}
	})
}
