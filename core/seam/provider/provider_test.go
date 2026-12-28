package provider

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
)

type stubDriver struct {
	desc ProviderDescriptor
}

func (d *stubDriver) Descriptor() ProviderDescriptor { return d.desc }
func (d *stubDriver) Start(context.Context) error    { return nil }
func (d *stubDriver) Stop(context.Context) error     { return nil }
func (d *stubDriver) Health(context.Context) HealthReport {
	return HealthReport{Status: domain.AccountStatusOnline}
}
func (d *stubDriver) ResolveCapabilities(context.Context) capability.Report {
	return capability.NewReport(capability.MessagingSend)
}
func (d *stubDriver) Events() <-chan domain.EventEnvelope { return nil }

func (d *stubDriver) SendMessage(ctx context.Context, req SendMessageRequest) (domain.Message, error) {
	return domain.Message{MessageID: "m1", Text: req.Text}, nil
}
func (d *stubDriver) ReplyMessage(context.Context, ReplyMessageRequest) (domain.Message, error) {
	return domain.Message{}, nil
}
func (d *stubDriver) RecallMessage(context.Context, RecallMessageRequest) error { return nil }
func (d *stubDriver) EditMessage(context.Context, EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, nil
}
func (d *stubDriver) ForwardMessage(context.Context, ForwardMessageRequest) ([]domain.Message, error) {
	return nil, nil
}
func (d *stubDriver) ListMessages(context.Context, ListMessagesRequest) (ListMessagesResult, error) {
	return ListMessagesResult{}, nil
}
func (d *stubDriver) MarkRead(context.Context, MarkReadRequest) error { return nil }

type wrapDriver struct {
	inner AccountDriver
}

func (w *wrapDriver) Descriptor() ProviderDescriptor          { return w.inner.Descriptor() }
func (w *wrapDriver) Start(ctx context.Context) error         { return w.inner.Start(ctx) }
func (w *wrapDriver) Stop(ctx context.Context) error          { return w.inner.Stop(ctx) }
func (w *wrapDriver) Health(ctx context.Context) HealthReport { return w.inner.Health(ctx) }
func (w *wrapDriver) ResolveCapabilities(ctx context.Context) capability.Report {
	return w.inner.ResolveCapabilities(ctx)
}
func (w *wrapDriver) Events() <-chan domain.EventEnvelope { return w.inner.Events() }
func (w *wrapDriver) UnwrapDriver() AccountDriver         { return w.inner }

func TestValidateProviderType(t *testing.T) {
	for _, valid := range []string{
		"mock.memory",
		"telegram.bot",
		"wechat_oa.api",
		"x.api_v2",
		"x.guest_web",
		"douyin.open_api",
		"douyin.personal_web",
		"xiaohongshu.personal_web",
		"xueqiu.personal_web",
		"dianping.personal_web",
		"custom.webhook",
	} {
		if err := ValidateProviderType(valid); err != nil {
			t.Errorf("expected %q valid, got %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "mock", "mock.", ".memory", "Mock.memory", "mock.mem ory", "123.bot"} {
		if err := ValidateProviderType(invalid); !errors.Is(err, domain.ErrInvalidArgument) {
			t.Errorf("expected ErrInvalidArgument for %q, got %v", invalid, err)
		}
	}
}

func TestAccessChannelAndAccountKindValid(t *testing.T) {
	for _, ch := range []AccessChannel{AccessChannelOfficial, AccessChannelPrivate, AccessChannelMock} {
		if !ch.Valid() {
			t.Errorf("expected AccessChannel %q valid", ch)
		}
	}
	for _, bad := range []AccessChannel{"", "unofficial", "OFFICIAL"} {
		if bad.Valid() {
			t.Errorf("expected AccessChannel %q invalid", bad)
		}
	}
	for _, kind := range []AccountKind{
		AccountKindPersonal,
		AccountKindCreator,
		AccountKindOfficialAccount,
		AccountKindBot,
		AccountKindEnterprise,
		AccountKindMerchant,
		AccountKindOpenAuthorized,
		AccountKindGuest,
		AccountKindMock,
	} {
		if !kind.Valid() {
			t.Errorf("expected AccountKind %q valid", kind)
		}
	}
	for _, bad := range []AccountKind{"", "user", "BOT"} {
		if bad.Valid() {
			t.Errorf("expected AccountKind %q invalid", bad)
		}
	}
}

func TestAsPortAssertionAndUnwrap(t *testing.T) {
	base := &stubDriver{}
	wrapped := &wrapDriver{inner: base}

	if _, ok := As[MessagingPort](base); !ok {
		t.Fatalf("expected MessagingPort on base driver")
	}
	if _, ok := As[MessagingPort](wrapped); !ok {
		t.Fatalf("expected MessagingPort through UnwrapDriver")
	}
	if _, ok := As[PublishingPort](wrapped); ok {
		t.Fatalf("expected PublishingPort false on stub driver")
	}
	if _, ok := As[MessagingPort](nil); ok {
		t.Fatalf("expected false for nil driver")
	}
}

func TestSecretFieldNames(t *testing.T) {
	raw := json.RawMessage(`{
		"type": "object",
		"properties": {
			"bot_token": {"type": "string", "secret": true},
			"webhook_url": {"type": "string"},
			"client_key": {"type": "string", "writeOnly": true},
			"api_secret": {"type": "string"},
			"public_key": {"type": "string"}
		}
	}`)
	secrets := SecretFieldNames(raw)
	if !IsSecretField(secrets, "bot_token") || !IsSecretField(secrets, "client_key") || !IsSecretField(secrets, "api_secret") || !IsSecretField(secrets, "password") || !IsSecretField(secrets, "access_token") {
		t.Fatalf("expected secret fields detected, got %+v", secrets)
	}
	if IsSecretField(secrets, "webhook_url") || IsSecretField(secrets, "public_key") || IsSecretField(secrets, "idempotency_key") {
		t.Fatalf("expected non-secret fields not marked secret")
	}
}
