package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/security"
)

// StartAuth initiates an interactive authentication flow via the driver's AuthPort.
func (e *Engine) StartAuth(ctx context.Context, accountID string, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	defer release()
	port, err := requirePort[provider.AuthPort](ctx, rt.driver, "AuthPort", "")
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	ch, err := port.StartAuth(ctx, req)
	if err != nil {
		return domain.AuthChallenge{}, domain.NormalizeError(err)
	}
	if ch.AccountID == "" {
		ch.AccountID = accountID
	}
	e.emitAuthChallengeEvent(ctx, accountID, ch)
	return ch, nil
}

// SubmitAuth submits user credentials, OTP, or challenge responses via AuthPort.
func (e *Engine) SubmitAuth(ctx context.Context, accountID string, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	defer release()
	port, err := requirePort[provider.AuthPort](ctx, rt.driver, "AuthPort", "")
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	sub.AccountID = accountID
	ch, err := port.SubmitAuth(ctx, sub)
	if err != nil {
		return domain.AuthChallenge{}, domain.NormalizeError(err)
	}
	if ch.AccountID == "" {
		ch.AccountID = accountID
	}
	e.emitAuthChallengeEvent(ctx, accountID, ch)
	e.syncRuntimeAccountStatus(ctx, accountID, rt)
	return ch, nil
}

// WatchAuth streams authentication state transitions from the driver's AuthPort.
func (e *Engine) WatchAuth(ctx context.Context, accountID, sessionID string) (<-chan domain.AuthChallenge, error) {
	if e.IsDraining() {
		return nil, domain.WrapError(domain.ErrAccountNotReady, "engine is shutting down")
	}
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return nil, err
	}
	defer release()
	port, err := requirePort[provider.AuthPort](ctx, rt.driver, "AuthPort", "")
	if err != nil {
		return nil, err
	}
	watchCtx, cancel := context.WithCancel(ctx)
	src, err := port.WatchAuth(watchCtx, sessionID)
	if err != nil {
		cancel()
		return nil, domain.NormalizeError(err)
	}
	out := make(chan domain.AuthChallenge, 8)
	go func() {
		defer close(out)
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case <-e.shutdownCh:
				return
			case ch, ok := <-src:
				if !ok {
					return
				}
				if ch.AccountID == "" {
					ch.AccountID = accountID
				}
				e.emitAuthChallengeEvent(ctx, accountID, ch)
				e.syncRuntimeAccountStatus(ctx, accountID, rt)
				select {
				case out <- ch:
				case <-ctx.Done():
					return
				case <-e.shutdownCh:
					return
				}
			}
		}
	}()
	return out, nil
}

// LogoutAccount logs out the remote platform session via AuthPort and marks
// the account LoggedOut.
func (e *Engine) LogoutAccount(ctx context.Context, accountID string) (domain.Account, error) {
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return domain.Account{}, err
	}
	defer release()
	port, err := requirePort[provider.AuthPort](ctx, rt.driver, "AuthPort", "")
	if err != nil {
		return domain.Account{}, err
	}
	if err := port.Logout(ctx); err != nil {
		return domain.Account{}, domain.NormalizeError(err)
	}
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return domain.Account{}, domain.NormalizeError(err)
	}
	acc.Status = domain.AccountStatusLoggedOut
	acc.UpdatedAt = e.Now()
	acc, err = e.persistStatus(ctx, acc)
	if err != nil {
		return domain.Account{}, domain.NormalizeError(err)
	}
	desc, _ := e.GetProvider(acc.ProviderID)
	presented := e.presentAccount(ctx, acc, desc)
	e.emitAccountStatusEvent(ctx, presented)
	return presented, nil
}

func (e *Engine) syncRuntimeAccountStatus(ctx context.Context, accountID string, rt *accountRuntime) {
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return
	}
	h := rt.driver.Health(ctx)
	if h.Status == domain.AccountStatusUnspecified {
		return
	}
	if acc.Status == h.Status && acc.StatusMessage == h.Message {
		return
	}
	now := e.Now()
	acc.Status = h.Status
	acc.StatusMessage = h.Message
	acc.UpdatedAt = now
	acc.LastSeenAt = now
	acc, err = e.persistStatus(ctx, acc)
	if err != nil {
		return
	}
	desc, _ := e.GetProvider(acc.ProviderID)
	presented := e.presentAccount(ctx, acc, desc)
	e.emitAccountStatusEvent(ctx, presented)
}

func (e *Engine) persistStatus(ctx context.Context, snapshot domain.Account) (domain.Account, error) {
	return checked(e.store.MutateAccount(ctx, snapshot.AccountID, func(current *domain.Account) error {
		current.Status = snapshot.Status
		current.StatusMessage = snapshot.StatusMessage
		current.UpdatedAt = e.Now()
		if snapshot.LastSeenAt.After(current.LastSeenAt) {
			current.LastSeenAt = snapshot.LastSeenAt
		}
		return nil
	}))
}

func (e *Engine) presentAccount(ctx context.Context, acc domain.Account, desc provider.ProviderDescriptor) domain.Account {
	out := acc
	e.mu.RLock()
	rt := e.runtimes[acc.AccountID]
	e.mu.RUnlock()
	if rt != nil {
		h := rt.driver.Health(ctx)
		if h.Status != domain.AccountStatusUnspecified {
			out.Status = h.Status
		}
		if h.Message != "" {
			out.StatusMessage = h.Message
		}
	}
	rep := e.resolveCapabilities(ctx, out, desc)
	out.Capabilities = &rep
	out.Config = maskConfig(desc.ConfigSchema, acc.Config)
	return out
}

func (e *Engine) encryptConfig(
	accountID string,
	rawSchema json.RawMessage,
	prev map[string]any,
	incoming map[string]any,
	clearSecrets []string,
) (map[string]any, error) {
	schemaSecrets := provider.SecretFieldNames(rawSchema)
	out := make(map[string]any, len(prev)+len(incoming))
	maps.Copy(out, prev)

	clearSet := make(map[string]bool, len(clearSecrets))
	for _, k := range clearSecrets {
		clearSet[k] = true
		delete(out, k)
	}

	for k, v := range incoming {
		if clearSet[k] {
			continue
		}
		if !provider.IsSecretField(schemaSecrets, k) {
			out[k] = v
			continue
		}
		strVal, ok := v.(string)
		if !ok {
			if v == nil {
				continue
			}
			strVal = fmt.Sprint(v)
		}
		// Blank or "***" preserves the previously stored encrypted secret.
		if security.IsMaskedOrEmpty(strVal) {
			if prevVal, hadPrev := prev[k]; hadPrev {
				out[k] = prevVal
			}
			continue
		}
		enc, err := e.secretBox.EncryptWithContext("account-secret", accountID, strVal)
		if err != nil {
			return nil, domain.WrapError(domain.ErrAccountNotReady, "cannot encrypt account credential")
		}
		out[k] = enc
	}
	return out, nil
}

func (e *Engine) decryptConfig(accountID string, rawSchema json.RawMessage, stored map[string]any) (map[string]any, error) {
	if len(stored) == 0 {
		return nil, nil
	}
	schemaSecrets := provider.SecretFieldNames(rawSchema)
	out := make(map[string]any, len(stored))
	for k, v := range stored {
		if !provider.IsSecretField(schemaSecrets, k) {
			out[k] = v
			continue
		}
		strVal, ok := v.(string)
		if !ok || strVal == "" {
			out[k] = v
			continue
		}
		dec, err := e.secretBox.DecryptWithContext("account-secret", accountID, strVal)
		if err != nil {
			if errors.Is(err, security.ErrInvalidCiphertext) && !e.secretBox.IsPlaintext() {
				return nil, domain.WrapError(domain.ErrPermissionDenied, fmt.Sprintf("failed to decrypt secret field %q", k))
			}
			return nil, domain.WrapError(domain.ErrAccountNotReady, "cannot decrypt account credential")
		}
		out[k] = dec
	}
	return out, nil
}

func maskConfig(rawSchema json.RawMessage, stored map[string]any) map[string]any {
	if len(stored) == 0 {
		return nil
	}
	schemaSecrets := provider.SecretFieldNames(rawSchema)
	out := make(map[string]any, len(stored))
	for k, v := range stored {
		if !provider.IsSecretField(schemaSecrets, k) {
			out[k] = v
			continue
		}
		strVal, _ := v.(string)
		out[k] = security.MaskValue(strVal)
	}
	return out
}

func (e *Engine) emitAccountStatusEvent(ctx context.Context, acc domain.Account) {
	ev := domain.EventEnvelope{
		Topic:     TopicAccountStatus.Name(),
		AccountID: acc.AccountID,
		Platform:  acc.Platform,
		Account:   &acc,
	}
	_, _ = e.IngestEvent(ctx, ev)
}

func (e *Engine) emitAuthChallengeEvent(ctx context.Context, accountID string, ch domain.AuthChallenge) {
	// Persist lifecycle metadata only. The direct auth API retains sensitive
	// challenge fields, including provider session credentials.
	raw, err := json.Marshal(domain.AuthChallenge{AccountID: accountID, SessionID: ch.SessionID, Kind: ch.Kind, ExpiresAt: ch.ExpiresAt})
	if err != nil {
		return
	}
	ev := domain.EventEnvelope{
		Topic:       TopicAuthChallenge.Name(),
		AccountID:   accountID,
		PayloadJSON: string(raw),
	}
	_, _ = e.IngestEvent(ctx, ev)
}
