package engine

import (
	"context"
	"fmt"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/seam/provider"
)

func (e *Engine) admitRuntime(ctx context.Context, accountID string) (func(), *accountRuntime, error) {
	if accountID == "" {
		return nil, nil, domain.WrapError(domain.ErrInvalidArgument, "account_id must not be empty")
	}
	if err := event.CheckReentrancy(ctx); err != nil {
		return nil, nil, domain.WrapError(
			domain.ErrMaxReentrancyDepth,
			"plugin reentrancy depth limit exceeded",
			domain.WithRemediation("Break recursive plugin event/write loops; max depth is 4"),
		)
	}

	e.mu.RLock()
	if e.draining || e.closed {
		e.mu.RUnlock()
		return nil, nil, domain.WrapError(
			domain.ErrAccountNotReady,
			"engine is draining or shut down",
			domain.WithRetryable(true, time.Second),
		)
	}
	if transition, busy := e.transitions[accountID]; busy {
		e.mu.RUnlock()
		return nil, nil, domain.WrapError(domain.ErrAccountNotReady, "account is "+transition.phase, domain.WithRetryable(true, time.Second))
	}
	rt := e.runtimes[accountID]
	if rt == nil {
		e.mu.RUnlock()
		if _, err := e.store.GetAccount(ctx, accountID); err != nil {
			return nil, nil, domain.NormalizeError(err)
		}
		return nil, nil, domain.WrapError(
			domain.ErrAccountNotReady,
			fmt.Sprintf("account %q is not running", accountID),
			domain.WithRemediation("Call StartAccount before executing operations on this account"),
		)
	}
	rt.mu.Lock()
	if rt.draining {
		rt.mu.Unlock()
		e.mu.RUnlock()
		return nil, nil, domain.WrapError(
			domain.ErrAccountNotReady,
			fmt.Sprintf("account %q is stopping/draining", accountID),
			domain.WithRetryable(true, time.Second),
		)
	}
	e.inflightWG.Add(1)
	rt.inflight.Add(1)
	rt.mu.Unlock()
	e.mu.RUnlock()

	release := func() {
		rt.inflight.Done()
		e.inflightWG.Done()
	}
	return release, rt, nil
}

func (e *Engine) admitAccountHealth(ctx context.Context, accountID string, rt *accountRuntime, writeOp bool) (domain.Account, error) {
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return domain.Account{}, domain.NormalizeError(err)
	}
	health := rt.driver.Health(ctx)
	if health.Status == domain.AccountStatusAuthRequired || health.SessionTier == domain.SessionTierAuthRequired {
		return domain.Account{}, domain.WrapError(
			domain.ErrAuthRequired,
			fmt.Sprintf("account %q requires authentication", accountID),
			domain.WithRemediation("Run StartAuth / SubmitAuth to complete account login"),
		)
	}
	if health.Status == domain.AccountStatusStopped || health.Status == domain.AccountStatusLoggedOut || health.Status == domain.AccountStatusError {
		return domain.Account{}, domain.WrapError(
			domain.ErrAccountNotReady,
			fmt.Sprintf("account %q status is %s: %s", accountID, health.Status, health.Message),
		)
	}
	if writeOp {
		if !acc.WriteEnabled {
			return domain.Account{}, domain.WrapError(
				domain.ErrWriteDisabled,
				fmt.Sprintf("outbound write operations are disabled for account %q", accountID),
				domain.WithRemediation("Enable write_enabled via SetWriteEnabled before issuing outbound writes"),
				domain.WithDetail("account_id", accountID),
			)
		}
		if health.SessionTier == domain.SessionTierGuestReadOnly {
			return domain.Account{}, domain.WrapError(
				domain.ErrAuthRequired,
				fmt.Sprintf("account %q is in read-only guest/fallback session mode", accountID),
				domain.WithRemediation("Authenticate this account before executing outbound writes"),
			)
		}
	}
	return acc, nil
}

func (e *Engine) reserveWrite(ctx context.Context, id string, bucket capability.CooldownBucket) (func(), error) {
	acc, err := e.store.GetAccount(ctx, id)
	if err != nil {
		return nil, domain.NormalizeError(err)
	}
	if !acc.WriteEnabled {
		return nil, domain.ErrWriteDisabled
	}
	if bucket == capability.CooldownBucketNone || acc.EffectiveCooldown(bucket) <= 0 {
		return func() {}, nil
	}
	unlock, err := e.store.TryLockWrite(ctx, id, bucket)
	if err != nil {
		return nil, domain.NormalizeError(err)
	}
	acc, err = e.store.GetAccount(ctx, id)
	if err != nil {
		unlock()
		return nil, domain.NormalizeError(err)
	}
	if !acc.WriteEnabled {
		unlock()
		return nil, domain.ErrWriteDisabled
	}
	if until, ok := acc.CoolingDownUntil[bucket]; ok {
		if remaining := until.Sub(e.Now()); remaining > 0 {
			unlock()
			return nil, domain.WrapError(
				domain.ErrCooldownActive,
				fmt.Sprintf("account %q %s cooldown is active", id, bucket),
				domain.WithRetryable(true, remaining),
				domain.WithRemediation("Wait until the bucket cooldown expires"),
				domain.WithDetail("account_id", id),
				domain.WithDetail("bucket", string(bucket)),
				domain.WithDetail("cooling_down_until", until.UTC().Format(time.RFC3339Nano)),
			)
		}
	}
	return unlock, nil
}

func (e *Engine) recordWriteCooldown(ctx context.Context, id string, bucket capability.CooldownBucket) {
	if bucket == capability.CooldownBucketNone {
		return
	}
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.drainTimeout)
	defer cancel()
	_, err := e.store.MutateAccount(commit, id, func(a *domain.Account) error {
		cd := a.EffectiveCooldown(bucket)
		if cd > 0 {
			if a.CoolingDownUntil == nil {
				a.CoolingDownUntil = make(map[capability.CooldownBucket]time.Time)
			}
			now := e.Now()
			a.CoolingDownUntil[bucket] = now.Add(cd)
			a.UpdatedAt = now
		}
		return nil
	})
	if err != nil {
		e.logger.Error("cooldown commit failed", "account_id", id, "bucket", bucket)
	}
}

func (e *Engine) requireBaseCap(ctx context.Context, acc domain.Account, rt *accountRuntime, cap capability.Cap) error {
	desc := rt.driver.Descriptor()
	rep := e.resolveCapabilitiesForRuntime(ctx, acc, desc, rt)
	// Strip transient cooldown guardrails: callers must reach Step 2 (idempotency)
	// and Step 3 (bucketed reserveWrite returning ErrCooldownActive).
	if !rep.Has(cap) {
		if r, ok := rep.Reason(cap); ok && r.Key == "capability.disabled.cooldown_active" {
			return nil
		}
		msg := fmt.Sprintf("capability %q is not active", cap)
		remediation := ""
		if r, ok := rep.Reason(cap); ok && r.Literal != "" {
			msg = fmt.Sprintf("capability %q is disabled: %s", cap, r.Literal)
			remediation = r.Literal
		}
		if !acc.WriteEnabled && capability.IsWriteCap(cap) {
			return domain.WrapError(domain.ErrWriteDisabled, msg, domain.WithRemediation("Enable write_enabled via SetWriteEnabled"))
		}
		return domain.WrapError(
			domain.ErrUnsupportedCapability,
			msg,
			domain.WithRemediation(remediation),
			domain.WithDetail("capability", string(cap)),
		)
	}
	return nil
}

func (e *Engine) requireCap(ctx context.Context, acc domain.Account, rt *accountRuntime, cap capability.Cap) error {
	return e.requireBaseCap(ctx, acc, rt, cap)
}

func requirePort[T any](rt *accountRuntime, portName string) (T, error) {
	port, ok := provider.As[T](rt.driver)
	if !ok {
		var zero T
		return zero, domain.WrapError(
			domain.ErrUnsupportedCapability,
			fmt.Sprintf("provider %q does not implement %s", rt.providerType, portName),
			domain.WithDetail("port", portName),
			domain.WithDetail("provider", rt.providerType),
		)
	}
	return port, nil
}
