package societytest_test

import (
	"context"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/testing/societytest"
)

type stubFactory struct{}

func (stubFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          "stub.minimal",
		Platform:      "stub",
		AccessChannel: provider.AccessChannelMock,
		AccountKind:   provider.AccountKindMock,
		DisplayName:   "Minimal Stub Provider",
		StaticCaps:    capability.NewSet(capability.RuntimeOfficialAPI),
	}
}

func (f stubFactory) NewDriver(_ context.Context, _ provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	return &stubMinimalDriver{desc: f.Descriptor(), status: domain.AccountStatusStopped}, nil
}

type stubMinimalDriver struct {
	desc   provider.ProviderDescriptor
	status domain.AccountStatus
}

func (d *stubMinimalDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *stubMinimalDriver) Start(context.Context) error {
	d.status = domain.AccountStatusOnline
	return nil
}
func (d *stubMinimalDriver) Stop(context.Context) error {
	d.status = domain.AccountStatusStopped
	return nil
}
func (d *stubMinimalDriver) Health(context.Context) provider.HealthReport {
	return provider.HealthReport{Status: d.status}
}
func (d *stubMinimalDriver) ResolveCapabilities(context.Context) capability.Report {
	rep := capability.Report{
		StaticCaps:      d.desc.StaticCaps.Clone(),
		ActiveCaps:      capability.NewSet(),
		DisabledReasons: make(map[capability.Cap]i18n.Text),
	}
	if d.status == domain.AccountStatusOnline {
		rep.ActiveCaps = d.desc.StaticCaps.Clone()
	} else {
		for _, c := range rep.StaticCaps.Slice() {
			rep.Disable(c, i18n.Text{Key: "stopped", Literal: "stopped"})
		}
	}
	return rep
}
func (d *stubMinimalDriver) Events() <-chan domain.EventEnvelope { return nil }

func TestRunProviderTCKMinimalCoreOnlyStub(t *testing.T) {
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: stubFactory{},
	})
}
