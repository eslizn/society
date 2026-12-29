package engine

import (
	"context"
	"maps"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

// SetWriteEnabled toggles the account-level outbound write guardrail.
func (e *Engine) SetWriteEnabled(ctx context.Context, accountID string, enabled bool, reason string) (domain.Account, error) {
	if e.IsDraining() {
		return domain.Account{}, domain.ErrAccountNotReady
	}
	acc, err := e.store.MutateAccount(ctx, accountID, func(acc *domain.Account) error {
		acc.WriteEnabled = enabled
		acc.StatusMessage = reason
		acc.UpdatedAt = e.Now()
		return nil
	})
	if err != nil {
		return domain.Account{}, domain.NormalizeError(err)
	}
	desc, _ := e.GetProvider(acc.ProviderID)
	presented := e.presentAccount(ctx, acc, desc)
	e.emitAccountStatusEvent(ctx, presented)
	return presented, nil
}

// SetCooldown sets the default inter-write cooldown and optional per-bucket overrides.
func (e *Engine) SetCooldown(ctx context.Context, accountID string, defaultCooldown time.Duration, bucketOverrides map[capability.CooldownBucket]time.Duration) (domain.Account, error) {
	if e.IsDraining() {
		return domain.Account{}, domain.ErrAccountNotReady
	}
	if defaultCooldown < 0 {
		return domain.Account{}, domain.WrapError(domain.ErrInvalidArgument, "cooldown must not be negative")
	}
	for b, d := range bucketOverrides {
		if !b.Valid() || d < 0 {
			return domain.Account{}, domain.WrapError(domain.ErrInvalidArgument, "invalid bucket cooldown override")
		}
	}
	acc, err := e.store.MutateAccount(ctx, accountID, func(acc *domain.Account) error {
		acc.Cooldown = defaultCooldown
		if bucketOverrides != nil {
			acc.BucketCooldowns = maps.Clone(bucketOverrides)
		}
		if defaultCooldown == 0 && len(acc.BucketCooldowns) == 0 {
			acc.CoolingDownUntil = nil
		}
		for _, b := range []capability.CooldownBucket{capability.CooldownBucketInteractive, capability.CooldownBucketPublic} {
			if acc.EffectiveCooldown(b) == 0 && len(acc.CoolingDownUntil) > 0 {
				delete(acc.CoolingDownUntil, b)
			}
		}
		acc.UpdatedAt = e.Now()
		return nil
	})
	if err != nil {
		return domain.Account{}, domain.NormalizeError(err)
	}
	desc, _ := e.GetProvider(acc.ProviderID)
	return e.presentAccount(ctx, acc, desc), nil
}

// GetCapabilities resolves static + cached runtime capabilities, engine-derived
// local capabilities, and write/bucketed cooldown guardrails.
func (e *Engine) GetCapabilities(ctx context.Context, accountID string) (capability.Report, error) {
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return capability.Report{}, domain.NormalizeError(err)
	}
	desc, _ := e.GetProvider(acc.ProviderID)
	return e.resolveCapabilities(ctx, acc, desc), nil
}

func (e *Engine) resolveCapabilities(ctx context.Context, acc domain.Account, desc provider.ProviderDescriptor) capability.Report {
	e.mu.RLock()
	rt := e.runtimes[acc.AccountID]
	e.mu.RUnlock()
	return e.resolveCapabilitiesForRuntime(ctx, acc, desc, rt)
}

func (e *Engine) resolveCapabilitiesForRuntime(ctx context.Context, acc domain.Account, desc provider.ProviderDescriptor, rt *accountRuntime) capability.Report {
	var base capability.Report
	if rt != nil {
		if cached := rt.capCache.Load(); cached != nil {
			base = cached.Clone()
		} else {
			base = rt.driver.ResolveCapabilities(ctx)
			if base.StaticCaps.Len() == 0 && desc.StaticCaps.Len() > 0 {
				base.StaticCaps = desc.StaticCaps.Clone()
			}
			// Derive Engine-managed local capabilities whenever ContentPort is active.
			if _, hasContent := provider.As[provider.ContentPort](rt.driver); hasContent {
				base.StaticCaps.Add(capability.DraftLocal, capability.ScheduleLocal, capability.WatchLocal)
				if base.Has(capability.ContentRead) {
					base.ActiveCaps.Add(capability.WatchLocal)
				}
				if base.HasAny(capability.PublishText, capability.PublishImage, capability.PublishGallery, capability.PublishVideo, capability.PublishArticleHTML, capability.PublishReviewShop) {
					base.ActiveCaps.Add(capability.DraftLocal, capability.ScheduleLocal)
				}
			}
			cp := base.Clone()
			rt.capCache.Store(&cp)
		}
	} else {
		base = capability.Report{
			StaticCaps:      desc.StaticCaps.Clone(),
			ActiveCaps:      capability.NewSet(),
			DisabledReasons: make(map[capability.Cap]i18n.Text),
		}
		for _, c := range desc.StaticCaps.Slice() {
			base.Disable(c, i18n.Text{
				Key:     "capability.disabled.account_stopped",
				Literal: "Account is stopped",
			})
		}
	}
	return capability.ApplyGuardrails(base, acc.WriteEnabled, acc.CoolingDownUntil, e.Now())
}
