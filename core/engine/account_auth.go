package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/security"
)

// StartAuth initiates an interactive authentication flow via the driver's AuthPort.
func (e *Engine) StartAuth(ctx context.Context, accountID string, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.AuthChallenge{}, err
	}
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	defer release()
	port, err := requirePort[provider.AuthPort](rt, "AuthPort")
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

// GetAuth retrieves (and for polled sessions, coalesces one status check of) the
// current authentication challenge via the driver's AuthPort.
func (e *Engine) GetAuth(ctx context.Context, accountID, sessionID string) (domain.AuthChallenge, error) {
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	defer release()
	port, err := requirePort[provider.AuthPort](rt, "AuthPort")
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	ch, err := port.GetAuth(ctx, sessionID)
	if err != nil {
		return domain.AuthChallenge{}, domain.NormalizeError(err)
	}
	if ch.AccountID == "" {
		ch.AccountID = accountID
	}
	if ch.Kind == domain.AuthStepKindCompleted {
		rt.capCache.Store(nil)
		pCtx, pCancel := e.detachedPersistContext(ctx)
		e.persistDriverSession(pCtx, accountID, rt)
		e.syncRuntimeAccountStatus(pCtx, accountID, rt)
		pCancel()
	}
	return ch, nil
}

// CancelAuth cancels an active authentication session and stops any background polling.
func (e *Engine) CancelAuth(ctx context.Context, accountID, sessionID string) error {
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return err
	}
	defer release()
	port, err := requirePort[provider.AuthPort](rt, "AuthPort")
	if err != nil {
		return err
	}
	if err := port.CancelAuth(ctx, sessionID); err != nil {
		return domain.NormalizeError(err)
	}
	return nil
}

// SubmitAuth submits user credentials, OTP, or challenge responses via AuthPort.
func (e *Engine) SubmitAuth(ctx context.Context, accountID string, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if err := sub.Extras.Validate(); err != nil {
		return domain.AuthChallenge{}, err
	}
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	defer release()
	port, err := requirePort[provider.AuthPort](rt, "AuthPort")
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
	rt.capCache.Store(nil)
	pCtx, pCancel := e.detachedPersistContext(ctx)
	if ch.Kind == domain.AuthStepKindCompleted || rt.driver.Health(pCtx).Status == domain.AccountStatusOnline {
		e.persistDriverSession(pCtx, accountID, rt)
	}
	e.emitAuthChallengeEvent(pCtx, accountID, ch)
	e.syncRuntimeAccountStatus(pCtx, accountID, rt)
	pCancel()
	return ch, nil
}

// WatchAuth streams authentication state transitions from the driver's AuthPort.
func (e *Engine) WatchAuth(ctx context.Context, accountID, sessionID string) (<-chan domain.AuthChallenge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.IsDraining() {
		return nil, domain.WrapError(domain.ErrAccountNotReady, "engine is shutting down")
	}
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return nil, err
	}
	defer release()
	port, err := requirePort[provider.AuthPort](rt, "AuthPort")
	if err != nil {
		return nil, err
	}
	watchCtx, cancel := context.WithCancel(ctx)
	src, err := port.WatchAuth(watchCtx, sessionID)
	if err != nil {
		cancel()
		return nil, domain.NormalizeError(err)
	}
	rt.mu.Lock()
	if rt.draining || e.IsDraining() {
		rt.mu.Unlock()
		cancel()
		return nil, domain.WrapError(domain.ErrAccountNotReady, "account is stopping/draining")
	}
	rt.streamsWG.Add(1)
	e.streamWG.Add(1)
	rt.mu.Unlock()

	out := make(chan domain.AuthChallenge, 8)
	go func() {
		defer rt.streamsWG.Done()
		defer e.streamWG.Done()
		defer close(out)
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case <-rt.stopCh:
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
				select {
				case <-rt.stopCh:
					return
				case <-e.shutdownCh:
					return
				default:
				}
				rt.capCache.Store(nil)
				pCtx, pCancel := e.detachedPersistContext(watchCtx)
				if ch.Kind == domain.AuthStepKindCompleted {
					e.persistDriverSession(pCtx, accountID, rt)
				}
				e.emitAuthChallengeEvent(pCtx, accountID, ch)
				e.syncRuntimeAccountStatus(pCtx, accountID, rt)
				pCancel()
				select {
				case out <- ch:
				case <-ctx.Done():
					return
				case <-rt.stopCh:
					return
				case <-e.shutdownCh:
					return
				}
			}
		}
	}()
	return out, nil
}

// LogoutAccount logs out via AuthPort, clears session config keys reported by
// AuthPort.SessionState, invalidates cached capabilities, and persists status.
func (e *Engine) LogoutAccount(ctx context.Context, accountID string) (domain.Account, error) {
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return domain.Account{}, err
	}
	defer release()
	port, err := requirePort[provider.AuthPort](rt, "AuthPort")
	if err != nil {
		return domain.Account{}, err
	}
	var clearKeys []string
	if st, stErr := port.SessionState(ctx); stErr == nil {
		clearKeys = st.ClearKeys
	}
	if err := port.Logout(ctx); err != nil {
		return domain.Account{}, domain.NormalizeError(err)
	}
	rt.capCache.Store(nil)
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return domain.Account{}, domain.NormalizeError(err)
	}
	h := rt.driver.Health(ctx)
	status := domain.AccountStatusLoggedOut
	if h.Status != domain.AccountStatusUnspecified {
		status = h.Status
	}
	acc.Status = status
	acc.SessionTier = h.SessionTier
	acc.StatusMessage = h.Message
	acc.UpdatedAt = e.Now()
	acc, err = e.persistStatusAndClearConfig(ctx, acc, clearKeys)
	if err != nil {
		return domain.Account{}, domain.NormalizeError(err)
	}
	desc, _ := e.GetProvider(acc.ProviderID)
	presented := e.presentAccount(ctx, acc, desc)
	if presented.Capabilities != nil {
		rt.mu.Lock()
		rt.lastActiveCaps = presented.Capabilities.ActiveCaps.Strings()
		rt.mu.Unlock()
	}
	e.emitAccountStatusEvent(ctx, presented)
	return presented, nil
}

func (e *Engine) persistSessionPatch(ctx context.Context, accountID string, schema json.RawMessage, patch map[string]any, clearKeys []string) error {
	if len(patch) == 0 && len(clearKeys) == 0 {
		return nil
	}
	_, err := e.store.MutateAccount(ctx, accountID, func(current *domain.Account) error {
		cloned := maps.Clone(current.Config)
		enc, encErr := e.encryptConfig(accountID, schema, cloned, patch, clearKeys)
		if encErr != nil {
			return encErr
		}
		current.Config = enc
		current.UpdatedAt = e.Now()
		return nil
	})
	return domain.NormalizeError(err)
}

func (e *Engine) persistDriverSession(ctx context.Context, accountID string, rt *accountRuntime) {
	port, ok := provider.As[provider.AuthPort](rt.driver)
	if !ok {
		return
	}
	st, err := port.SessionState(ctx)
	if err != nil || len(st.Patch) == 0 {
		return
	}
	_ = e.persistSessionPatch(ctx, accountID, rt.driver.Descriptor().ConfigSchema, st.Patch, nil)
}

func (e *Engine) syncRuntimeAccountStatus(ctx context.Context, accountID string, rt *accountRuntime) {
	select {
	case <-rt.stopCh:
		return
	case <-e.shutdownCh:
		return
	default:
	}
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return
	}
	h := rt.driver.Health(ctx)
	if h.Status == domain.AccountStatusUnspecified {
		return
	}
	desc, _ := e.GetProvider(acc.ProviderID)
	nextAcc := acc
	nextAcc.Status = h.Status
	nextAcc.SessionTier = h.SessionTier
	nextAcc.StatusMessage = h.Message
	rt.capCache.Store(nil)
	rep := e.resolveCapabilitiesForRuntime(ctx, nextAcc, desc, rt)
	nextCaps := rep.ActiveCaps.Strings()

	rt.mu.Lock()
	capsChanged := !slices.Equal(rt.lastActiveCaps, nextCaps)
	if capsChanged {
		rt.lastActiveCaps = nextCaps
	}
	rt.mu.Unlock()

	if acc.Status == h.Status && acc.SessionTier == h.SessionTier && acc.StatusMessage == h.Message && !capsChanged {
		return
	}
	now := e.Now()
	acc.Status = h.Status
	acc.SessionTier = h.SessionTier
	acc.StatusMessage = h.Message
	acc.UpdatedAt = now
	acc.LastSeenAt = now
	acc, err = e.persistStatus(ctx, acc)
	if err != nil {
		return
	}
	presented := e.presentAccount(ctx, acc, desc)
	e.emitAccountStatusEvent(ctx, presented)
}

func (e *Engine) persistStatus(ctx context.Context, snapshot domain.Account) (domain.Account, error) {
	return e.persistStatusAndClearConfig(ctx, snapshot, nil)
}

func (e *Engine) persistStatusAndClearConfig(ctx context.Context, snapshot domain.Account, clearKeys []string) (domain.Account, error) {
	return checked(e.store.MutateAccount(ctx, snapshot.AccountID, func(current *domain.Account) error {
		current.Status = snapshot.Status
		if snapshot.SessionTier != domain.SessionTierUnspecified || snapshot.Status == domain.AccountStatusStopped {
			current.SessionTier = snapshot.SessionTier
		}
		current.StatusMessage = snapshot.StatusMessage
		current.UpdatedAt = e.Now()
		if snapshot.LastSeenAt.After(current.LastSeenAt) {
			current.LastSeenAt = snapshot.LastSeenAt
		}
		if len(clearKeys) > 0 && len(current.Config) > 0 {
			cloned := maps.Clone(current.Config)
			for _, k := range clearKeys {
				delete(cloned, k)
			}
			current.Config = cloned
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
		if h.SessionTier != domain.SessionTierUnspecified {
			out.SessionTier = h.SessionTier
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
	return e.encryptConfigMap(accountID, schemaSecrets, prev, incoming, clearSecrets)
}

func (e *Engine) encryptConfigMap(
	accountID string,
	schemaSecrets map[string]bool,
	prev map[string]any,
	incoming map[string]any,
	clearSecrets []string,
) (map[string]any, error) {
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
		switch typed := v.(type) {
		case map[string]any:
			prevSub, _ := prev[k].(map[string]any)
			encSub, err := e.encryptConfigMap(accountID, schemaSecrets, prevSub, typed, nil)
			if err != nil {
				return nil, err
			}
			out[k] = encSub
			continue
		case []any:
			encSlice, err := e.encryptConfigSlice(accountID, schemaSecrets, provider.IsSecretField(schemaSecrets, k), typed)
			if err != nil {
				return nil, err
			}
			out[k] = encSlice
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

func (e *Engine) encryptConfigSlice(accountID string, schemaSecrets map[string]bool, secretKey bool, items []any) ([]any, error) {
	out := make([]any, len(items))
	for i, item := range items {
		switch typed := item.(type) {
		case map[string]any:
			encSub, err := e.encryptConfigMap(accountID, schemaSecrets, nil, typed, nil)
			if err != nil {
				return nil, err
			}
			out[i] = encSub
		case []any:
			encSub, err := e.encryptConfigSlice(accountID, schemaSecrets, secretKey, typed)
			if err != nil {
				return nil, err
			}
			out[i] = encSub
		case string:
			if secretKey && !security.IsMaskedOrEmpty(typed) {
				enc, err := e.secretBox.EncryptWithContext("account-secret", accountID, typed)
				if err != nil {
					return nil, domain.WrapError(domain.ErrAccountNotReady, "cannot encrypt account credential")
				}
				out[i] = enc
			} else {
				out[i] = typed
			}
		default:
			out[i] = item
		}
	}
	return out, nil
}

func (e *Engine) decryptConfig(accountID string, rawSchema json.RawMessage, stored map[string]any) (map[string]any, error) {
	if len(stored) == 0 {
		return nil, nil
	}
	schemaSecrets := provider.SecretFieldNames(rawSchema)
	return e.decryptConfigMap(accountID, schemaSecrets, stored)
}

func (e *Engine) decryptConfigMap(accountID string, schemaSecrets map[string]bool, stored map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(stored))
	for k, v := range stored {
		switch typed := v.(type) {
		case map[string]any:
			decSub, err := e.decryptConfigMap(accountID, schemaSecrets, typed)
			if err != nil {
				return nil, err
			}
			out[k] = decSub
			continue
		case []any:
			decSlice, err := e.decryptConfigSlice(accountID, schemaSecrets, provider.IsSecretField(schemaSecrets, k), typed)
			if err != nil {
				return nil, err
			}
			out[k] = decSlice
			continue
		}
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

func (e *Engine) decryptConfigSlice(accountID string, schemaSecrets map[string]bool, secretKey bool, items []any) ([]any, error) {
	out := make([]any, len(items))
	for i, item := range items {
		switch typed := item.(type) {
		case map[string]any:
			decSub, err := e.decryptConfigMap(accountID, schemaSecrets, typed)
			if err != nil {
				return nil, err
			}
			out[i] = decSub
		case []any:
			decSub, err := e.decryptConfigSlice(accountID, schemaSecrets, secretKey, typed)
			if err != nil {
				return nil, err
			}
			out[i] = decSub
		case string:
			if secretKey && typed != "" {
				dec, err := e.secretBox.DecryptWithContext("account-secret", accountID, typed)
				if err != nil {
					if errors.Is(err, security.ErrInvalidCiphertext) && !e.secretBox.IsPlaintext() {
						return nil, domain.WrapError(domain.ErrPermissionDenied, "failed to decrypt secret field")
					}
					return nil, domain.WrapError(domain.ErrAccountNotReady, "cannot decrypt account credential")
				}
				out[i] = dec
			} else {
				out[i] = typed
			}
		default:
			out[i] = item
		}
	}
	return out, nil
}

func maskConfig(rawSchema json.RawMessage, stored map[string]any) map[string]any {
	if len(stored) == 0 {
		return nil
	}
	schemaSecrets := provider.SecretFieldNames(rawSchema)
	return maskConfigMap(schemaSecrets, stored)
}

func maskConfigMap(schemaSecrets map[string]bool, stored map[string]any) map[string]any {
	out := make(map[string]any, len(stored))
	for k, v := range stored {
		switch typed := v.(type) {
		case map[string]any:
			out[k] = maskConfigMap(schemaSecrets, typed)
			continue
		case []any:
			out[k] = maskConfigSlice(schemaSecrets, provider.IsSecretField(schemaSecrets, k), typed)
			continue
		}
		if !provider.IsSecretField(schemaSecrets, k) {
			out[k] = v
			continue
		}
		strVal, _ := v.(string)
		out[k] = security.MaskValue(strVal)
	}
	return out
}

func maskConfigSlice(schemaSecrets map[string]bool, secretKey bool, items []any) []any {
	out := make([]any, len(items))
	for i, item := range items {
		switch typed := item.(type) {
		case map[string]any:
			out[i] = maskConfigMap(schemaSecrets, typed)
		case []any:
			out[i] = maskConfigSlice(schemaSecrets, secretKey, typed)
		case string:
			if secretKey {
				out[i] = security.MaskValue(typed)
			} else {
				out[i] = typed
			}
		default:
			out[i] = item
		}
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

func (e *Engine) detachedPersistContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

func (e *Engine) emitAuthChallengeEvent(ctx context.Context, accountID string, ch domain.AuthChallenge) {
	// Persist lifecycle metadata only. The direct auth API retains sensitive
	// challenge fields, including QR/OAuth URLs, PNG bytes, and session credentials.
	raw, err := json.Marshal(domain.AuthChallenge{
		AccountID:       accountID,
		SessionID:       ch.SessionID,
		Method:          ch.Method,
		Kind:            ch.Kind,
		Prompt:          ch.Prompt,
		RefreshCount:    ch.RefreshCount,
		ExpiresAt:       ch.ExpiresAt,
		ErrorMessage:    ch.ErrorMessage,
		FallbackMethods: ch.FallbackMethods,
	})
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
