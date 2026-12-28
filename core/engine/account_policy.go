package engine

import (
	"context"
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

// SetCooldown sets the minimum inter-write cooldown interval for accountID.
func (e *Engine) SetCooldown(ctx context.Context, accountID string, cooldown time.Duration) (domain.Account, error) {
	if e.IsDraining() {
		return domain.Account{}, domain.ErrAccountNotReady
	}
	if cooldown < 0 {
		return domain.Account{}, domain.WrapError(domain.ErrInvalidArgument, "cooldown must not be negative")
	}
	acc, err := e.store.MutateAccount(ctx, accountID, func(acc *domain.Account) error {
		acc.Cooldown = cooldown
		if cooldown == 0 {
			acc.CoolingDownUntil = time.Time{}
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

// GetCapabilities resolves static + runtime capabilities for accountID and
// applies engine write_enabled and cooldown guardrails via capability.ApplyGuardrails.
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

	var base capability.Report
	if rt != nil {
		base = rt.driver.ResolveCapabilities(ctx)
		if base.StaticCaps.Len() == 0 && desc.StaticCaps.Len() > 0 {
			base.StaticCaps = desc.StaticCaps.Clone()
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
