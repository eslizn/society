package sdk

import (
	"context"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/security"
	"github.com/eslizn/society/core/storage/memory"
)

type stubDriver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedMessagingPort
}

func (d *stubDriver) Start(context.Context) error {
	d.MarkStarted(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "ok")
	return nil
}
func (d *stubDriver) Stop(context.Context) error { d.MarkStopped("stopped"); return nil }
func (d *stubDriver) ResolveCapabilities(context.Context) capability.Report {
	return d.BaseCapabilities()
}
func (d *stubDriver) SendMessage(_ context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	return domain.Message{Subject: domain.MessageSubject(req.Target.ID, "m1"), MessageID: "m1", Target: req.Target, Kind: req.Kind, Text: req.Text}, nil
}

type stubFactory struct{}

func (stubFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type: "stub.mem", Platform: "stub", AccessChannel: provider.AccessChannelMock, AccountKind: provider.AccountKindMock,
		DisplayName: "Stub", StaticCaps: capability.NewSet(capability.MessagingSend),
	}
}
func (stubFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	return &stubDriver{DriverBase: providerkit.NewDriverBase(cfg, host, stubFactory{}.Descriptor(), 8)}, nil
}

func TestSDKSingleValueLiveHandle(t *testing.T) {
	ctx := context.Background()
	box, _ := security.NewEphemeralSecretBox()
	eng, err := engine.New(engine.Options{Store: memory.New(), SecretBox: box, DisableBackgroundSchedulers: true})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = eng.RegisterProvider(eng.RootScope(), stubFactory{})
	cli := NewLocal(eng)
	defer func() { _ = cli.Close(ctx) }()

	if _, err := cli.Accounts().Create(ctx, engine.CreateAccountRequest{AccountID: "a1", ProviderID: "stub.mem", WriteEnabled: true}); err != nil {
		t.Fatal(err)
	}
	// Acquire AccountHandle BEFORE Start — single-value accessors must work live once started!
	acc, err := cli.Account(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := acc.Can(ctx, capability.MessagingSend); ok {
		t.Fatal("expected MessagingSend inactive before Start")
	}
	if err := acc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, _ := acc.Can(ctx, capability.MessagingSend); !ok {
		t.Fatal("expected MessagingSend active live after Start")
	}
	msg, err := acc.Messaging().SendText(ctx, domain.ConversationSubject("room1"), "hi")
	if err != nil || msg.Text != "hi" {
		t.Fatalf("SendText unexpected: %+v err=%v", msg, err)
	}
}
