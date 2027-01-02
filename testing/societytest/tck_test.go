package societytest

import (
	"context"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

type minimalTCKDriver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedEntityPort
}

func (d *minimalTCKDriver) Start(context.Context) error {
	d.MarkStarted(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "ok")
	return nil
}
func (d *minimalTCKDriver) Stop(context.Context) error { d.MarkStopped("stopped"); return nil }
func (d *minimalTCKDriver) ResolveCapabilities(context.Context) capability.Report {
	return d.BaseCapabilities()
}
func (d *minimalTCKDriver) GetEntity(context.Context, provider.GetEntityRequest) (domain.Entity, error) {
	return domain.Entity{Subject: domain.SelfSubject(), Name: "self"}, nil
}
func (d *minimalTCKDriver) ListEntities(_ context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if req.Kind == domain.SubjectSelf {
		return provider.ListEntitiesResult{Entities: []domain.Entity{{Subject: domain.SelfSubject(), Name: "self"}}}, nil
	}
	return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind")
}

type minimalTCKFactory struct{}

func (minimalTCKFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          "tck.minimal",
		Platform:      "tck",
		AccessChannel: provider.AccessChannelMock,
		AccountKind:   provider.AccountKindMock,
		DisplayName:   "Minimal TCK",
		StaticCaps:    capability.NewSet(capability.EntityReadSelf),
	}
}
func (minimalTCKFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	return &minimalTCKDriver{DriverBase: providerkit.NewDriverBase(cfg, host, minimalTCKFactory{}.Descriptor(), 8)}, nil
}

func TestRunProviderTCKMinimal(t *testing.T) {
	RunProviderTCK(t, TCKOptions{Factory: minimalTCKFactory{}})
}
