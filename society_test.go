package society

import (
	"context"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

type testDriver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedMessagingPort
}

func (d *testDriver) Start(context.Context) error {
	d.MarkStarted(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "ok")
	return nil
}
func (d *testDriver) Stop(context.Context) error { d.MarkStopped("stopped"); return nil }
func (d *testDriver) ResolveCapabilities(context.Context) capability.Report {
	return d.BaseCapabilities()
}
func (d *testDriver) SendMessage(_ context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	return domain.Message{Subject: domain.MessageSubject(req.Target.ID, "m1"), MessageID: "m1", Target: req.Target, Kind: req.Kind, Text: req.Text}, nil
}

type testFactory struct{}

func (testFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type: "facade.test", Platform: "facade", AccessChannel: provider.AccessChannelMock, AccountKind: provider.AccountKindMock,
		DisplayName: "Facade Test", StaticCaps: capability.NewSet(capability.MessagingSend),
	}
}
func (testFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	return &testDriver{DriverBase: providerkit.NewDriverBase(cfg, host, testFactory{}.Descriptor(), 8)}, nil
}

func TestSocietyFacadeEndToEnd(t *testing.T) {
	ctx := context.Background()
	cli, err := New(WithProvider(testFactory{}), WithDisableBackgroundSchedulers(true))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Close(ctx) }()

	if _, err := cli.Accounts().Create(ctx, engine.CreateAccountRequest{AccountID: "a1", ProviderID: "facade.test", WriteEnabled: true}); err != nil {
		t.Fatal(err)
	}
	acc, err := cli.Account(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if err := acc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	msg, err := acc.Messaging().SendText(ctx, domain.ConversationSubject("c1"), "hello")
	if err != nil || msg.Text != "hello" {
		t.Fatalf("unexpected msg=%+v err=%v", msg, err)
	}

	// NewFromEngine must leave the caller-owned engine running on Close.
	borrowed, err := NewFromEngine(cli.Engine())
	if err != nil {
		t.Fatal(err)
	}
	if err := borrowed.Close(ctx); err != nil {
		t.Fatalf("borrowed.Close: %v", err)
	}
	if cli.Engine().IsDraining() {
		t.Fatal("NewFromEngine.Close must not shut down the caller-owned engine")
	}
}
