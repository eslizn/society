package mock

import (
	"context"
	"encoding/json"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

const (
	// ProviderType is the canonical provider identifier for mock.memory.
	ProviderType = "mock.memory"
	// Platform is the canonical platform name for mock.memory.
	Platform = "mock"
)

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "webhook_secret": {"type": "string", "title": "Webhook Secret", "secret": true},
    "display_label": {"type": "string", "title": "Display Label"}
  }
}`)

// Factory constructs mock.memory drivers.
type Factory struct{}

// NewFactory returns a ProviderFactory for mock.memory implementing all 13 domain ports.
func NewFactory() provider.ProviderFactory { return &Factory{} }

// Descriptor describes mock.memory static metadata and full capabilities.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	all := capability.AllCaps()
	caps := capability.NewSet()
	for _, c := range all {
		switch c {
		case capability.RuntimeOfficialAPI, capability.RuntimeBotAPI, capability.RuntimeMTProto,
			capability.RuntimeNativeProtocol, capability.RuntimePrivateWeb,
			capability.DraftLocal, capability.ScheduleLocal, capability.WatchLocal:
			continue
		default:
			caps.Add(c)
		}
	}
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelMock,
		AccountKind:   provider.AccountKindMock,
		DisplayName:   "Mock In-Memory Reference",
		Description:   "Full 13-port in-memory reference provider for Society.",
		Version:       "0.2.0",
		StaticCaps:    caps,
		AuthMethods: []provider.AuthMethodSpec{
			{Method: domain.AuthMethodQR, Default: true},
			{Method: domain.AuthMethodCode},
			{Method: domain.AuthMethodOAuth},
			{Method: domain.AuthMethodTicket},
		},
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:    true,
			ReusableMediaTTL: time.Hour,
			MaxUploadBytes:   32 << 20,
		},
		ConfigSchema: configSchema,
	}
}

// NewDriver creates a new in-memory mock Driver.
func (f *Factory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	return newDriver(cfg, host, f.Descriptor()), nil
}
