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

// beginOp admits an operation on accountID, tracking in-flight execution for
// graceful drain and enforcing unbypassable write & cooldown guardrails.
func (e *Engine) beginOp(ctx context.Context, accountID string, writeOp bool) (func(), domain.Account, *accountRuntime, error) {
	return e.admitOp(ctx, accountID, writeOp, false, true)
}

// beginStagingWrite admits a staging write (UploadMedia, SaveDraft) that still
// enforces WriteEnabled=true but is exempt from cooldown reservation/checking.
func (e *Engine) beginStagingWrite(ctx context.Context, accountID string) (func(), domain.Account, *accountRuntime, error) {
	return e.admitOp(ctx, accountID, true, false, false)
}

// Idempotent writes reserve a cooldown slot only on a cache miss.
func (e *Engine) beginKeyedWrite(ctx context.Context, accountID string) (func(), domain.Account, *accountRuntime, error) {
	return e.admitOp(ctx, accountID, true, true, true)
}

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
		// Distinguish not-found from stopped account.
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

func (e *Engine) admitOp(ctx context.Context, accountID string, writeOp, keyed, enforceCooldown bool) (func(), domain.Account, *accountRuntime, error) {
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return nil, domain.Account{}, nil, err
	}
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		release()
		return nil, domain.Account{}, nil, domain.NormalizeError(err)
	}

	health := rt.driver.Health(ctx)
	if health.Status == domain.AccountStatusAuthRequired {
		release()
		return nil, domain.Account{}, nil, domain.WrapError(
			domain.ErrAuthRequired,
			fmt.Sprintf("account %q requires authentication", accountID),
			domain.WithRemediation("Run StartAuth / SubmitAuth to complete account login"),
		)
	}
	if health.Status == domain.AccountStatusStopped || health.Status == domain.AccountStatusLoggedOut || health.Status == domain.AccountStatusError {
		release()
		return nil, domain.Account{}, nil, domain.WrapError(
			domain.ErrAccountNotReady,
			fmt.Sprintf("account %q status is %s: %s", accountID, health.Status, health.Message),
		)
	}

	if writeOp {
		if !acc.WriteEnabled {
			release()
			return nil, domain.Account{}, nil, domain.WrapError(
				domain.ErrWriteDisabled,
				fmt.Sprintf("outbound write operations are disabled for account %q", accountID),
				domain.WithRemediation("Enable write_enabled via SetWriteEnabled before issuing outbound writes"),
				domain.WithDetail("account_id", accountID),
			)
		}
		if enforceCooldown && !keyed {
			unlock, err := e.reserveWrite(ctx, accountID)
			if err != nil {
				release()
				return nil, domain.Account{}, nil, domain.NormalizeError(err)
			}
			return func() { unlock(); release() }, acc, rt, nil
		}
	}
	return release, acc, rt, nil
}

func (e *Engine) reserveWrite(ctx context.Context, id string) (func(), error) {
	acc, err := e.store.GetAccount(ctx, id)
	if err != nil {
		return nil, domain.NormalizeError(err)
	}
	if !acc.WriteEnabled {
		return nil, domain.ErrWriteDisabled
	}
	if acc.Cooldown <= 0 {
		return func() {}, nil
	}
	unlock, err := e.store.TryLockWrite(ctx, id)
	if err != nil {
		return nil, domain.NormalizeError(err)
	}
	// A previous writer may have committed between the snapshot and reservation.
	acc, err = e.store.GetAccount(ctx, id)
	if err != nil {
		unlock()
		return nil, domain.NormalizeError(err)
	}
	if !acc.WriteEnabled {
		unlock()
		return nil, domain.ErrWriteDisabled
	}
	if remaining := acc.CoolingDownUntil.Sub(e.Now()); remaining > 0 {
		unlock()
		return nil, domain.WrapError(domain.ErrCooldownActive, fmt.Sprintf("account %q is in cooldown", id), domain.WithRetryable(true, remaining), domain.WithRemediation("Wait until the cooldown expires"), domain.WithDetail("account_id", id), domain.WithDetail("cooling_down_until", acc.CoolingDownUntil.UTC().Format(time.RFC3339Nano)))
	}
	return unlock, nil
}

// Keep the reservation through the post-success commit even if the caller left.
func (e *Engine) recordWriteCooldown(ctx context.Context, id string) {
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.drainTimeout)
	defer cancel()
	_, err := e.store.MutateAccount(commit, id, func(a *domain.Account) error {
		if a.Cooldown > 0 {
			a.UpdatedAt = e.Now()
			a.CoolingDownUntil = a.UpdatedAt.Add(a.Cooldown)
		}
		return nil
	})
	if err != nil {
		e.logger.Error("cannot persist write cooldown", "account_id", id)
	}
}

// requirePort asserts that driver implements segregated optional port P and
// reports capability requiredCap when non-empty.
func requirePort[P any](ctx context.Context, driver provider.AccountDriver, portName string, requiredCap capability.Cap) (P, error) {
	var zero P
	port, ok := provider.As[P](driver)
	if !ok {
		desc := driver.Descriptor()
		return zero, domain.WrapError(
			domain.ErrUnsupportedCapability,
			fmt.Sprintf("provider %q does not implement %s", desc.Type, portName),
			domain.WithRemediation(fmt.Sprintf("Use a provider supporting %s or inspect GetCapabilities before invoking this operation", portName)),
			domain.WithDetail("provider", desc.Type),
			domain.WithDetail("port", portName),
			domain.WithDetail("capability", string(requiredCap)),
		)
	}
	if requiredCap != "" {
		rep := driver.ResolveCapabilities(ctx)
		// If the driver publishes capabilities and explicitly marks requiredCap
		// unavailable (present in StaticCaps but disabled, or absent from non-empty ActiveCaps),
		// surface ErrUnsupportedCapability with any disabled reason.
		if rep.StaticCaps.Len() > 0 && !rep.Has(requiredCap) {
			msg := fmt.Sprintf("capability %q is currently inactive for provider %q", requiredCap, driver.Descriptor().Type)
			if reason, hasReason := rep.Reason(requiredCap); hasReason && !reason.IsZero() {
				msg = fmt.Sprintf("%s: %s", msg, reason.Resolve(nil, "en-US"))
			}
			return zero, domain.WrapError(
				domain.ErrUnsupportedCapability,
				msg,
				domain.WithRemediation("Inspect GetCapabilities for disabled_reasons before calling this operation"),
				domain.WithDetail("capability", string(requiredCap)),
			)
		}
	}
	return port, nil
}

func validateMediaRefs(refs []domain.MediaRef, cover *domain.MediaRef) error {
	for i, ref := range refs {
		if err := ref.Validate(); err != nil {
			return wrapMediaRefError(fmt.Sprintf("media[%d]", i), err)
		}
	}
	if cover != nil {
		if err := cover.Validate(); err != nil {
			return wrapMediaRefError("cover", err)
		}
	}
	return nil
}

func wrapMediaRefError(field string, err error) error {
	if de, ok := domain.AsDomainError(err); ok && de.Sentinel != nil {
		opts := []domain.ErrorOption{domain.WithDetail("field", field)}
		if de.Remediation != "" {
			opts = append(opts, domain.WithRemediation(de.Remediation))
		}
		if de.Retryable || de.RetryAfter > 0 {
			opts = append(opts, domain.WithRetryable(de.Retryable, de.RetryAfter))
		}
		for k, v := range de.Details {
			opts = append(opts, domain.WithDetail(k, v))
		}
		msg := de.Message
		if msg == "" {
			msg = err.Error()
		}
		return domain.WrapError(de.Sentinel, fmt.Sprintf("%s: %s", field, msg), opts...)
	}
	return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("%s: %s", field, err.Error()), domain.WithDetail("field", field))
}

// Normalize external results before crossing the public engine boundary.
func checked[T any](value T, err error) (T, error) { return value, domain.NormalizeError(err) }
func checkedPair[T, U any](a T, b U, err error) (T, U, error) {
	return a, b, domain.NormalizeError(err)
}
