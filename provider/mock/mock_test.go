package mock_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/provider/mock"
	"github.com/eslizn/society/testing/societytest"
)

func TestMockFullPortTCK(t *testing.T) {
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: mock.NewFactory(),
		AccountConfig: provider.AccountConfig{
			AccountID: "mock-full-1",
			Config: map[string]any{
				"api_token":      "secret-demo-token",
				"webhook_secret": "wh-secret-123",
			},
		},
		WebhookSecret:      "wh-secret-123",
		ExpectWebhookEvent: true,
	})
}

func TestMockMinimalCoreOnlyTCK(t *testing.T) {
	// Zero optional ports enabled: CoreSuite must verify every unimplemented
	// optional port returns domain.ErrUnsupportedCapability with Remediation.
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: mock.NewFactory(
			mock.WithProviderType("mock.minimal"),
			mock.WithDisplayName("Mock Minimal Provider"),
			mock.WithPorts(),
		),
		AccountConfig: provider.AccountConfig{
			AccountID: "mock-min-1",
		},
	})
}

func TestMockPartialSubsetPortTCK(t *testing.T) {
	// Messaging + Directory only: exercises both supported suites AND
	// CoreSuite unsupported checks on the remaining 7 optional ports.
	factory := mock.NewFactory(
		mock.WithProviderType("mock.im_only"),
		mock.WithDisplayName("Mock IM Only"),
		mock.WithPorts(mock.PortMessaging, mock.PortDirectory),
	)

	// Explicitly verify provider.As[Port] behavior for the subset.
	drv, err := factory.NewDriver(context.Background(), provider.AccountConfig{AccountID: "sub-1"}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if _, ok := provider.As[provider.MessagingPort](drv); !ok {
		t.Fatalf("expected MessagingPort implemented")
	}
	if _, ok := provider.As[provider.DirectoryPort](drv); !ok {
		t.Fatalf("expected DirectoryPort implemented")
	}
	if _, ok := provider.As[provider.PublishingPort](drv); ok {
		t.Fatalf("expected PublishingPort NOT implemented")
	}
	if _, ok := provider.As[provider.AuthPort](drv); ok {
		t.Fatalf("expected AuthPort NOT implemented")
	}
	if _, ok := provider.As[provider.AnalyticsPort](drv); ok {
		t.Fatalf("expected AnalyticsPort NOT implemented")
	}
	if _, ok := mock.AsDriver(drv); !ok {
		t.Fatalf("expected mock.AsDriver to recover underlying *Driver")
	}

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: factory,
		AccountConfig: provider.AccountConfig{
			AccountID: "mock-im-1",
		},
	})
}

func TestMockDescriptorSecretsAndExtras(t *testing.T) {
	desc := mock.NewFactory().Descriptor()
	secrets := provider.SecretFieldNames(desc.ConfigSchema)
	if !provider.IsSecretField(secrets, "api_token") {
		t.Fatalf("expected api_token marked secret in ConfigSchema, got %+v", secrets)
	}
	if !provider.IsSecretField(secrets, "webhook_secret") {
		t.Fatalf("expected webhook_secret marked secret in ConfigSchema, got %+v", secrets)
	}
	if provider.IsSecretField(secrets, "default_handle") {
		t.Fatalf("default_handle should not be marked secret")
	}
	if len(desc.ExtraSchemas) == 0 {
		t.Fatalf("expected mock.* ExtraSchemas populated")
	}
	for _, es := range desc.ExtraSchemas {
		if err := domain.ValidateExtraKey(es.Key); err != nil {
			t.Fatalf("invalid ExtraSchema key %q: %v", es.Key, err)
		}
	}
}

func TestMockAuthFlowsQRCodeOAuthAndCapabilities(t *testing.T) {
	ctx := context.Background()
	factory := mock.NewFactory(mock.WithRequireAuth(true))
	drv, err := factory.NewDriver(ctx, provider.AccountConfig{AccountID: "auth-1"}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if h := drv.Health(ctx); h.Status != domain.AccountStatusAuthRequired {
		t.Fatalf("Health = %q, want auth_required", h.Status)
	}
	rep := drv.ResolveCapabilities(ctx)
	if !rep.Has(capability.AuthQR) || rep.Has(capability.MessagingSend) {
		t.Fatalf("expected AuthQR active and MessagingSend inactive during auth_required: %+v", rep)
	}

	authPort, _ := provider.As[provider.AuthPort](drv)
	msgPort, _ := provider.As[provider.MessagingPort](drv)

	// Messaging while unauthenticated must return ErrAuthRequired.
	if _, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{TargetID: "target-alice", Text: "hi"}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("SendMessage while auth_required = %v, want ErrAuthRequired", err)
	}

	// Test OAuth + SMS + QR flows.
	oauthCh, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: "oauth"})
	if err != nil || oauthCh.Kind != domain.AuthStepKindOAuthURL || oauthCh.OAuthURL == "" {
		t.Fatalf("StartAuth(oauth) = %+v, %v", oauthCh, err)
	}
	smsCh, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: "code"})
	if err != nil || smsCh.Kind != domain.AuthStepKindSMSCode {
		t.Fatalf("StartAuth(code) = %+v, %v", smsCh, err)
	}
	failed, err := authPort.SubmitAuth(ctx, domain.AuthSubmission{SessionID: smsCh.SessionID, Code: "fail"})
	if err != nil || failed.Kind != domain.AuthStepKindFailed {
		t.Fatalf("SubmitAuth(fail) = %+v, %v", failed, err)
	}

	qrCh, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: "qr"})
	if err != nil || qrCh.Kind != domain.AuthStepKindQRCode || len(qrCh.QRCodePNG) == 0 {
		t.Fatalf("StartAuth(qr) = %+v, %v", qrCh, err)
	}
	watchCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	watchCh, err := authPort.WatchAuth(watchCtx, qrCh.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	first := <-watchCh
	if first.Kind != domain.AuthStepKindQRCode {
		t.Fatalf("first watch frame = %+v", first)
	}

	doneCh, err := authPort.SubmitAuth(ctx, domain.AuthSubmission{SessionID: qrCh.SessionID, Code: "ok"})
	if err != nil || doneCh.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("SubmitAuth(ok) = %+v, %v", doneCh, err)
	}
	second := <-watchCh
	if second.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("second watch frame = %+v", second)
	}

	if h := drv.Health(ctx); h.Status != domain.AccountStatusOnline {
		t.Fatalf("Health after auth = %q, want online", h.Status)
	}
	if _, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{TargetID: "target-alice", Text: "now online"}); err != nil {
		t.Fatalf("SendMessage after auth: %v", err)
	}
}

func TestMockWebhookVerificationAndSimulators(t *testing.T) {
	ctx := context.Background()
	factory := mock.NewFactory()
	drv, err := factory.NewDriver(ctx, provider.AccountConfig{
		AccountID: "sim-1",
		Config:    map[string]any{"webhook_secret": "top-secret"},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	defer func() { _ = drv.Stop(ctx) }()
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	wh, _ := provider.As[provider.WebhookInboundPort](drv)

	// Wrong signature must fail with ErrPermissionDenied & 401.
	badResp, err := wh.HandleWebhook(ctx, provider.WebhookRequest{
		Method:  http.MethodPost,
		Headers: http.Header{"X-Mock-Signature": {"wrong"}},
		Body:    []byte(`{"text":"nope"}`),
	})
	if !errors.Is(err, domain.ErrPermissionDenied) || badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad signature = resp:%+v err:%v, want 401/ErrPermissionDenied", badResp, err)
	}

	// GET challenge verification.
	getResp, err := wh.HandleWebhook(ctx, provider.WebhookRequest{
		Method:  http.MethodGet,
		Headers: http.Header{"X-Mock-Signature": {"top-secret"}},
		Query:   map[string][]string{"challenge": {"ping-42"}},
	})
	if err != nil || getResp.StatusCode != http.StatusOK || string(getResp.Body) != "ping-42" {
		t.Fatalf("GET challenge = resp:%+v err:%v", getResp, err)
	}

	// Valid POST emits event.inbound.message.
	postBody, _ := json.Marshal(map[string]any{
		"target_id": "target-alice",
		"sender_id": "u-ext",
		"text":      "webhook msg",
		"trace_id":  "tr-9",
	})
	postResp, err := wh.HandleWebhook(ctx, provider.WebhookRequest{
		Method:  http.MethodPost,
		Headers: http.Header{"X-Mock-Signature": {"top-secret"}},
		Body:    postBody,
	})
	if err != nil || postResp.StatusCode != http.StatusOK {
		t.Fatalf("POST webhook = resp:%+v err:%v", postResp, err)
	}
	ev1 := <-drv.Events()
	if ev1.Message == nil || ev1.Message.Text != "webhook msg" || ev1.Extras["mock.trace_id"] != "tr-9" {
		t.Fatalf("unexpected webhook event: %+v", ev1)
	}

	// Helper simulators.
	d, ok := mock.AsDriver(drv)
	if !ok {
		t.Fatalf("AsDriver failed")
	}
	if _, err := d.SimulateInboundMessage(ctx, "target-bob", "contact-bob", "Bob", "hey there"); err != nil {
		t.Fatalf("SimulateInboundMessage: %v", err)
	}
	ev2 := <-drv.Events()
	if ev2.Message == nil || ev2.Message.Text != "hey there" || ev2.Message.IsOutgoing {
		t.Fatalf("unexpected simulated message event: %+v", ev2)
	}

	if _, err := d.SimulateComment(ctx, "pub-1", "contact-alice", "Alice", "great post!"); err != nil {
		t.Fatalf("SimulateComment: %v", err)
	}
	ev3 := <-drv.Events()
	if ev3.Comment == nil || ev3.Comment.Text != "great post!" || ev3.Topic != "event.engagement" {
		t.Fatalf("unexpected simulated comment event: %+v", ev3)
	}
}
