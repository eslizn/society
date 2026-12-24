package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

const defaultCommandTimeout = 30 * time.Second

// Option customizes a RemoteFactory and the RemoteDrivers it constructs.
type Option func(*factoryConfig)

type factoryConfig struct {
	defaultTimeout time.Duration
	webhookSpec    *provider.WebhookSpec
}

// WithDefaultTimeout overrides the default per-command dispatch timeout (30s).
func WithDefaultTimeout(d time.Duration) Option {
	return func(c *factoryConfig) {
		if d > 0 {
			c.defaultTimeout = d
		}
	}
}

// WithWebhookSpec overrides the WebhookSpec reported by constructed RemoteDrivers.
func WithWebhookSpec(spec provider.WebhookSpec) Option {
	return func(c *factoryConfig) {
		cp := spec
		cp.Methods = slices.Clone(spec.Methods)
		c.webhookSpec = &cp
	}
}

// RemoteFactory implements provider.ProviderFactory for a platform dynamically
// registered by a remote bridge worker (e.g. wechat.personal, xhs.rpa,
// wechat.channels, tiktok.rpa).
type RemoteFactory struct {
	desc           provider.ProviderDescriptor
	dispatcher     Dispatcher
	defaultTimeout time.Duration
	webhookSpec    provider.WebhookSpec
}

var _ provider.ProviderFactory = (*RemoteFactory)(nil)

// NewFactory constructs a RemoteFactory projecting desc onto dispatcher.
// It validates desc.Type (<platform>.<runtime>), enforces Remote=true,
// requires a non-empty NodeID and non-nil Dispatcher, and ensures
// capability.RuntimeRemoteBridge is included in StaticCaps.
func NewFactory(desc provider.ProviderDescriptor, dispatcher Dispatcher, opts ...Option) (*RemoteFactory, error) {
	if dispatcher == nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "remote provider requires a non-nil Dispatcher")
	}
	if err := provider.ValidateProviderType(desc.Type); err != nil {
		return nil, err
	}
	if strings.TrimSpace(desc.NodeID) == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "remote provider descriptor requires a non-empty node_id")
	}

	platform, _, _ := strings.Cut(desc.Type, ".")
	if desc.Platform == "" {
		desc.Platform = platform
	} else if desc.Platform != platform {
		return nil, domain.WrapError(
			domain.ErrInvalidArgument,
			fmt.Sprintf("provider type %q does not match platform %q", desc.Type, desc.Platform),
		)
	}
	if desc.DisplayName == "" {
		desc.DisplayName = desc.Type
	}
	desc.Remote = true

	staticCaps := desc.StaticCaps.Clone()
	if staticCaps == nil {
		staticCaps = capability.NewSet()
	}
	staticCaps.Add(capability.RuntimeRemoteBridge)
	desc.StaticCaps = staticCaps

	if len(desc.ConfigSchema) > 0 {
		desc.ConfigSchema = slices.Clone(desc.ConfigSchema)
	}
	if len(desc.ExtraSchemas) > 0 {
		desc.ExtraSchemas = slices.Clone(desc.ExtraSchemas)
	}
	if len(desc.Extras) > 0 {
		desc.Extras = desc.Extras.Clone()
	}

	cfg := factoryConfig{
		defaultTimeout: defaultCommandTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	whSpec := defaultWebhookSpec(desc)
	if cfg.webhookSpec != nil {
		whSpec = *cfg.webhookSpec
	}

	return &RemoteFactory{
		desc:           desc,
		dispatcher:     dispatcher,
		defaultTimeout: cfg.defaultTimeout,
		webhookSpec:    whSpec,
	}, nil
}

// Descriptor returns a defensive copy of the remote provider's static metadata.
func (f *RemoteFactory) Descriptor() provider.ProviderDescriptor {
	out := f.desc
	out.StaticCaps = f.desc.StaticCaps.Clone()
	if len(f.desc.ConfigSchema) > 0 {
		out.ConfigSchema = slices.Clone(f.desc.ConfigSchema)
	}
	if len(f.desc.ExtraSchemas) > 0 {
		out.ExtraSchemas = slices.Clone(f.desc.ExtraSchemas)
	}
	if len(f.desc.Extras) > 0 {
		out.Extras = f.desc.Extras.Clone()
	}
	return out
}

// NewDriver constructs a RemoteDriver bound to the remote worker node.
func (f *RemoteFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if cfg.AccountID == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "account_id must not be empty")
	}
	return newRemoteDriver(f.Descriptor(), f.dispatcher, f.defaultTimeout, f.webhookSpec, cfg, host), nil
}

func defaultWebhookSpec(desc provider.ProviderDescriptor) provider.WebhookSpec {
	spec := provider.WebhookSpec{
		Methods:      []string{"POST"},
		MaxBodyBytes: 4 << 20,
	}
	if len(desc.Extras) == 0 {
		return spec
	}
	raw, ok := desc.Extras["remote.webhook_spec"]
	if !ok || raw == nil {
		return spec
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return spec
	}
	var parsed provider.WebhookSpec
	if err := json.Unmarshal(encoded, &parsed); err == nil {
		if len(parsed.Methods) > 0 {
			spec.Methods = parsed.Methods
		}
		if parsed.VerifyHeader != "" {
			spec.VerifyHeader = parsed.VerifyHeader
		}
		if parsed.MaxBodyBytes > 0 {
			spec.MaxBodyBytes = parsed.MaxBodyBytes
		}
		spec.AcceptSubpath = parsed.AcceptSubpath
	}
	return spec
}
