package connectors_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"app/capabilities"
	"app/connectors"
	_ "app/connectors/telegram"
	"app/i18n"
	"app/models"
)

type stubSocialDriver struct{}

func (stubSocialDriver) Meta() connectors.PlatformMeta {
	return connectors.PlatformMeta{
		Key:         "stub_social",
		Label:       "Stub Social",
		Description: "Unit test social connector.",
		Icon:        "globe",
		Tier:        connectors.TierOfficialAPI,
		Category:    "social",
		Integrated:  true,
	}
}

func (stubSocialDriver) ResolveCapabilities(in capabilities.ResolveInput) capabilities.Resolution {
	caps := capabilities.Set{
		capabilities.RuntimeOfficialAPI: true,
		capabilities.PublishText:        true,
		capabilities.PublishImage:       true,
		capabilities.AnalyticsAccount:   true,
	}
	return capabilities.Resolution{
		Caps: caps,
		SummaryChips: []capabilities.SummaryChip{
			{Label: "Official API", Color: "info"},
		},
	}
}

func (stubSocialDriver) Execute(ctx context.Context, req connectors.ExecRequest) (connectors.ExecResult, error) {
	return connectors.ExecResult{Contacted: true, ResultCode: "published"}, nil
}

func TestTelegramDriverRegisteredAndCatalogIncludesPlannedPlatforms(t *testing.T) {
	driver, ok := connectors.Lookup(models.PlatformTelegram)
	if !ok {
		t.Fatal("expected telegram driver to be registered")
	}
	if !driver.Meta().Integrated || driver.Meta().Tier != connectors.TierOfficialAPI {
		t.Fatalf("unexpected telegram meta: %+v", driver.Meta())
	}

	if got := connectors.PlatformLabel(models.PlatformWeChatOA); got != "WeChat Official Account" {
		t.Fatalf("PlatformLabel(wechat_oa) = %q", got)
	}

	planned := connectors.PlannedKeys()
	for _, key := range []string{
		models.PlatformWeChatOA,
		models.PlatformInstagram,
		models.PlatformX,
		models.PlatformDouyin,
		models.PlatformWeChatChannels,
		models.PlatformXiaohongshu,
	} {
		if !slices.Contains(planned, key) {
			t.Errorf("expected planned platform %q in catalog, got %v", key, planned)
		}
	}
}

func TestRegisteringCustomConnectorWiresCapabilityResolutionAndCooldownGuardrail(t *testing.T) {
	connectors.Register(stubSocialDriver{})

	acc := models.Account{
		ID:           99,
		Platform:     "stub_social",
		Kind:         models.AccountTypeBusiness,
		AccountType:  models.AccountTypeBusiness,
		WriteEnabled: true,
		Enabled:      true,
	}
	capCtx := capabilities.ResolveForLocale(i18n.LocaleEN, acc, nil, []models.Account{acc}, nil, 0)
	if !capCtx.Has(capabilities.PublishText) || !capCtx.Has(capabilities.AnalyticsAccount) {
		t.Fatalf("expected custom driver capabilities to resolve, got %+v", capCtx.Caps)
	}
	if capCtx.Has(capabilities.WriteDelete) {
		t.Fatalf("unexpected telegram moderation cap on social account: %+v", capCtx.Caps)
	}

	// Risk-control cooldown strips write/publish capabilities across any platform.
	future := time.Now().Add(15 * time.Minute)
	acc.RiskCooldownUntil = &future
	cooled := capabilities.ResolveForLocale(i18n.LocaleEN, acc, nil, []models.Account{acc}, nil, 0)
	if cooled.Has(capabilities.PublishText) || cooled.Has(capabilities.PublishImage) {
		t.Fatalf("expected publish caps stripped during cooldown, got %+v", cooled.Caps)
	}
	if !cooled.Has(capabilities.AnalyticsAccount) {
		t.Fatalf("expected read-only analytics cap to remain during cooldown, got %+v", cooled.Caps)
	}

	// Unknown/uninstalled platform fails safely with empty capability set.
	uninstalled := models.Account{ID: 100, Platform: models.PlatformXiaohongshu, Kind: models.AccountTypeCreator}
	emptyCtx := capabilities.ResolveForLocale(i18n.LocaleEN, uninstalled, nil, nil, nil, 0)
	if emptyCtx.Has(capabilities.WriteMessage) || emptyCtx.Has(capabilities.PublishText) {
		t.Fatalf("expected no capabilities for uninstalled platform, got %+v", emptyCtx.Caps)
	}
}
