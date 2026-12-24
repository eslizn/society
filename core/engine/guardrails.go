package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/seam/provider"
)

// beginOp admits an operation on accountID, tracking in-flight execution for
// graceful drain and enforcing unbypassable write & cooldown guardrails.
func (e *Engine) beginOp(ctx context.Context, accountID string, writeOp bool) (func(), domain.Account, *accountRuntime, error) {
	if accountID == "" {
		return nil, domain.Account{}, nil, domain.WrapError(domain.ErrInvalidArgument, "account_id must not be empty")
	}
	if err := event.CheckReentrancy(ctx); err != nil {
		return nil, domain.Account{}, nil, domain.WrapError(
			domain.ErrMaxReentrancyDepth,
			"plugin reentrancy depth limit exceeded",
			domain.WithRemediation("Break recursive plugin event/write loops; max depth is 4"),
		)
	}

	e.mu.RLock()
	if e.draining || e.closed {
		e.mu.RUnlock()
		return nil, domain.Account{}, nil, domain.WrapError(
			domain.ErrAccountNotReady,
			"engine is draining or shut down",
			domain.WithRetryable(true, time.Second),
		)
	}
	rt := e.runtimes[accountID]
	if rt == nil {
		e.mu.RUnlock()
		// Distinguish not-found from stopped account.
		if _, err := e.store.GetAccount(ctx, accountID); err != nil {
			return nil, domain.Account{}, nil, err
		}
		return nil, domain.Account{}, nil, domain.WrapError(
			domain.ErrAccountNotReady,
			fmt.Sprintf("account %q is not running", accountID),
			domain.WithRemediation("Call StartAccount before executing operations on this account"),
		)
	}
	rt.mu.Lock()
	if rt.draining {
		rt.mu.Unlock()
		e.mu.RUnlock()
		return nil, domain.Account{}, nil, domain.WrapError(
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

	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		release()
		return nil, domain.Account{}, nil, err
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
		now := e.Now()
		if !acc.CoolingDownUntil.IsZero() && acc.CoolingDownUntil.After(now) {
			remaining := acc.CoolingDownUntil.Sub(now)
			release()
			return nil, domain.Account{}, nil, domain.WrapError(
				domain.ErrCooldownActive,
				fmt.Sprintf("account %q is in cooldown (%s remaining)", accountID, remaining.Round(time.Millisecond)),
				domain.WithRetryable(true, remaining),
				domain.WithRemediation("Wait until cooldown expires or adjust cooldown via SetCooldown"),
				domain.WithDetail("account_id", accountID),
				domain.WithDetail("cooling_down_until", acc.CoolingDownUntil.UTC().Format(time.RFC3339Nano)),
			)
		}
	}

	return release, acc, rt, nil
}

// recordWriteCooldown advances CoolingDownUntil after a write succeeds when Cooldown > 0.
func (e *Engine) recordWriteCooldown(ctx context.Context, accountID string) {
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil || acc.Cooldown <= 0 {
		return
	}
	now := e.Now()
	acc.CoolingDownUntil = now.Add(acc.Cooldown)
	acc.UpdatedAt = now
	_ = e.store.UpdateAccount(ctx, acc)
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

func (e *Engine) lockIdempotencyKey(scopedKey string) func() {
	e.idemMu.Lock()
	mu, ok := e.idemLocks[scopedKey]
	if !ok {
		mu = &sync.Mutex{}
		e.idemLocks[scopedKey] = mu
	}
	e.idemMu.Unlock()

	mu.Lock()
	return mu.Unlock
}

// runIdempotent executes fn with 24h idempotency deduplication when key is non-empty.
// Replaying the same key + request fingerprint returns the cached result without
// re-invoking fn; replaying the same key with a different fingerprint returns
// domain.ErrIdempotencyConflict.
func runIdempotent[T any](
	ctx context.Context,
	e *Engine,
	accountID string,
	operation string,
	key string,
	fingerprintPayload any,
	fn func() (T, error),
) (T, error) {
	var zero T
	if key == "" {
		return fn()
	}

	scopedKey := operation + ":" + accountID + ":" + key
	unlock := e.lockIdempotencyKey(scopedKey)
	defer unlock()

	reqHash, err := fingerprintJSON(fingerprintPayload)
	if err != nil {
		return zero, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("hash idempotency request: %v", err))
	}

	now := e.Now()
	if existing, err := e.store.GetIdempotency(ctx, scopedKey, now); err == nil {
		if !existing.IsExpired(now) {
			if existing.RequestHash != reqHash {
				return zero, domain.WrapError(
					domain.ErrIdempotencyConflict,
					fmt.Sprintf("idempotency_key %q was already used with a different request payload", key),
					domain.WithRemediation("Supply a fresh idempotency_key for distinct request parameters"),
					domain.WithDetail("idempotency_key", key),
					domain.WithDetail("operation", operation),
				)
			}
			var cached T
			if err := json.Unmarshal([]byte(existing.ResponseJSON), &cached); err != nil {
				return zero, fmt.Errorf("engine: decode cached idempotency response: %w", err)
			}
			return cached, nil
		}
	} else if !errors.Is(err, domain.ErrNotFound) {
		return zero, err
	}

	res, err := fn()
	if err != nil {
		return zero, err
	}
	rawResp, err := json.Marshal(res)
	if err != nil {
		return res, fmt.Errorf("engine: encode idempotency response: %w", err)
	}
	rec := domain.IdempotencyRecord{
		Key:          scopedKey,
		AccountID:    accountID,
		Operation:    operation,
		RequestHash:  reqHash,
		ResponseJSON: string(rawResp),
		CreatedAt:    now,
		ExpiresAt:    now.Add(domain.DefaultIdempotencyTTL),
	}
	if err := e.store.PutIdempotency(ctx, rec); err != nil && !errors.Is(err, domain.ErrAlreadyExists) {
		return res, err
	}
	return res, nil
}

func fingerprintJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func validateMediaRefs(refs []domain.MediaRef, cover *domain.MediaRef) error {
	for i, ref := range refs {
		if err := ref.Validate(); err != nil {
			return domain.WrapError(
				unwrapSentinel(err),
				fmt.Sprintf("media[%d]: %s", i, err.Error()),
			)
		}
	}
	if cover != nil {
		if err := cover.Validate(); err != nil {
			return domain.WrapError(
				unwrapSentinel(err),
				fmt.Sprintf("cover: %s", err.Error()),
			)
		}
	}
	return nil
}

func unwrapSentinel(err error) error {
	if de, ok := domain.AsDomainError(err); ok && de.Sentinel != nil {
		return de.Sentinel
	}
	return domain.ErrInvalidArgument
}
