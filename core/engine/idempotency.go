package engine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
)

func fingerprintJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// IdempotencyRef identifies a write. Account creation uses account ID "global".
type IdempotencyRef struct {
	AccountID string
	Operation string
	Key       string
}

// IdempotencyStatus omits private request and response payloads.
type IdempotencyStatus struct {
	State                domain.IdempotencyState
	AttemptID            string
	CreatedAt, ExpiresAt time.Time
}

func (ref IdempotencyRef) scoped() string {
	// Keep existing keys for ordinary IDs; delimit account IDs unambiguously.
	return ref.Operation + ":" + strings.NewReplacer("%", "%25", ":", "%3A").Replace(ref.AccountID) + ":" + ref.Key
}

func (e *Engine) idempotencyRecord(ctx context.Context, ref IdempotencyRef) (domain.IdempotencyRecord, error) {
	if ref.AccountID == "" || ref.Operation == "" || ref.Key == "" || strings.Contains(ref.Operation, ":") {
		return domain.IdempotencyRecord{}, domain.ErrInvalidArgument
	}
	return checked(e.store.GetIdempotency(ctx, ref.scoped(), e.Now()))
}

// GetIdempotencyStatus exposes a reconciliation token, not the cached response.
func (e *Engine) GetIdempotencyStatus(ctx context.Context, ref IdempotencyRef) (IdempotencyStatus, error) {
	r, err := e.idempotencyRecord(ctx, ref)
	if err != nil {
		return IdempotencyStatus{}, err
	}
	return IdempotencyStatus{State: effectiveState(r, e.Now()), AttemptID: r.AttemptID, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt}, nil
}

func effectiveState(r domain.IdempotencyRecord, now time.Time) domain.IdempotencyState {
	if r.State == "" && r.ResponseJSON != "" {
		return domain.IdempotencySucceeded
	}
	// Abandoned attempts become reviewable, never automatically retryable.
	if r.State == domain.IdempotencyPending && !now.Before(r.CreatedAt.Add(domain.DefaultIdempotencyTTL)) {
		return domain.IdempotencyUnknown
	}
	return r.State
}

// ResolveIdempotency records a verified outcome after the original worker has
// stopped. Succeeded blocks duplicates without fabricating a provider response.
// Failed permits another attempt with the same request fingerprint.
func (e *Engine) ResolveIdempotency(ctx context.Context, ref IdempotencyRef, attemptID string, outcome domain.IdempotencyState) error {
	if attemptID == "" || (outcome != domain.IdempotencyFailed && outcome != domain.IdempotencySucceeded) {
		return domain.ErrInvalidArgument
	}
	r, err := e.idempotencyRecord(ctx, ref)
	if err != nil {
		return err
	}
	now := e.Now()
	if r.AttemptID != attemptID || effectiveState(r, now) != domain.IdempotencyUnknown {
		return domain.ErrIdempotencyConflict
	}
	next := r
	next.State = outcome
	next.ExpiresAt = now.Add(domain.DefaultIdempotencyTTL)
	ok, err := e.store.CompareAndSwapIdempotency(ctx, r, next, now)
	if err != nil {
		return domain.NormalizeError(err)
	}
	if !ok {
		return domain.ErrIdempotencyConflict
	}
	return nil
}

func (e *Engine) pruneIdempotency(ctx context.Context, now time.Time) {
	due := e.nextIdemPrune.Load()
	if due != 0 && now.Unix() < due {
		return
	}
	if e.nextIdemPrune.CompareAndSwap(due, now.Add(time.Hour).Unix()) {
		if _, err := e.store.PruneExpiredIdempotency(ctx, now); err != nil {
			e.logger.Warn("idempotency pruning failed")
		}
	}
}

func blockedAttempt(r domain.IdempotencyRecord, state domain.IdempotencyState) error {
	return domain.WrapError(domain.ErrIdempotencyConflict, "idempotent operation is "+string(state),
		domain.WithDetail("state", state), domain.WithDetail("attempt_id", r.AttemptID),
		domain.WithRetryable(state == domain.IdempotencyPending, 0),
		domain.WithRemediation("Check the attempt status; reconcile unknown outcomes before retrying"))
}

type preDispatchError struct{ err error }

func (e preDispatchError) Error() string { return e.err.Error() }
func (e preDispatchError) Unwrap() error { return e.err }

func runIdempotent[T any](ctx context.Context, e *Engine, accountID, operation, key string, payload any, fn func() (T, error)) (T, error) {
	var zero T
	execute := func() (T, error) {
		if operation != "CreateAccount" {
			release, err := e.reserveWrite(ctx, accountID)
			if err != nil {
				return zero, preDispatchError{err: domain.NormalizeError(err)}
			}
			defer release()
		}
		return fn()
	}
	if key == "" {
		return checked(execute())
	}
	hash, err := fingerprintJSON(payload)
	if err != nil {
		return zero, domain.ErrInvalidArgument
	}
	ref := IdempotencyRef{accountID, operation, key}
	e.pruneIdempotency(ctx, e.Now())
	pending := domain.IdempotencyRecord{Key: ref.scoped(), AccountID: accountID, Operation: operation, RequestHash: hash, AttemptID: rand.Text(), State: domain.IdempotencyPending}
	for {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		now := e.Now()
		prior, err := e.store.GetIdempotency(ctx, pending.Key, now)
		if errors.Is(err, domain.ErrNotFound) {
			prior = domain.IdempotencyRecord{}
		} else if err != nil {
			return zero, domain.NormalizeError(err)
		} else {
			if prior.RequestHash != hash {
				return zero, domain.WrapError(domain.ErrIdempotencyConflict, "key already used for a different payload", domain.WithRemediation("Use a new key for a different request"))
			}
			state := effectiveState(prior, now)
			switch state {
			case domain.IdempotencySucceeded:
				if prior.ResponseJSON == "" {
					return zero, blockedAttempt(prior, state)
				}
				var cached T
				if json.Unmarshal([]byte(prior.ResponseJSON), &cached) != nil {
					return zero, domain.WrapError(domain.ErrIdempotencyConflict, "stored result cannot be decoded")
				}
				return cached, nil
			case domain.IdempotencyFailed:
			// Only a definitive rejection permits automatic re-execution.
			default:
				return zero, blockedAttempt(prior, state)
			}
		}
		pending.CreatedAt = now
		won, err := e.store.CompareAndSwapIdempotency(ctx, prior, pending, now)
		if err != nil {
			return zero, domain.NormalizeError(err)
		}
		if won {
			break
		}
	}
	result, callErr := execute()
	next := pending
	next.State = domain.IdempotencyUnknown
	if callErr == nil {
		if raw, err := json.Marshal(result); err == nil {
			next.State = domain.IdempotencySucceeded
			next.ResponseJSON = string(raw)
		}
	} else if definiteRejection(callErr) {
		next.State = domain.IdempotencyFailed
	}
	now := e.Now()
	if next.State != domain.IdempotencyUnknown {
		next.ExpiresAt = now.Add(domain.DefaultIdempotencyTTL)
	}
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.drainTimeout)
	defer cancel()
	ok, err := e.store.CompareAndSwapIdempotency(commit, pending, next, now)
	if err != nil || !ok {
		// A lost acknowledgement may mean the first commit succeeded. Never
		// overwrite a terminal decision, even when marking the attempt uncertain.
		unknown := pending
		unknown.State = domain.IdempotencyUnknown
		_, _ = e.store.CompareAndSwapIdempotency(commit, pending, unknown, now)
		return result, blockedAttempt(pending, domain.IdempotencyUnknown)
	}
	if next.State == domain.IdempotencyUnknown {
		return result, blockedAttempt(pending, next.State)
	}
	return result, domain.NormalizeError(callErr)
}

func definiteRejection(err error) bool {
	var pre preDispatchError
	if errors.As(err, &pre) {
		return true
	}
	for _, s := range []error{domain.ErrWriteDisabled, domain.ErrCooldownActive, domain.ErrInvalidArgument, domain.ErrPermissionDenied, domain.ErrUnsupportedCapability, domain.ErrAuthRequired, domain.ErrAccountNotReady, domain.ErrPayloadTooLarge, domain.ErrRateLimited, domain.ErrNotFound, domain.ErrAlreadyExists, domain.ErrMaxReentrancyDepth} {
		if errors.Is(err, s) {
			return true
		}
	}
	return false
}
