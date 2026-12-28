package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/webhook"
	"github.com/eslizn/society/core/security"
)

// CreateAccountRequest configures a newly registered account.
type CreateAccountRequest struct {
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	AccountID      string            `json:"account_id,omitempty"`
	ProviderID     string            `json:"provider_id"`
	DisplayName    string            `json:"display_name,omitempty"`
	Handle         string            `json:"handle,omitempty"`
	WriteEnabled   bool              `json:"write_enabled"`
	Cooldown       time.Duration     `json:"cooldown,omitempty"`
	Labels         map[string]string `json:"labels,omitempty"`
	Config         map[string]any    `json:"config,omitempty"`
	Extras         domain.Extras     `json:"extras,omitempty"`
}

// UpdateAccountRequest mutates display metadata, labels, or config of an existing account.
// Submitting "" or "***" for any secret field preserves the previously stored ciphertext;
// specify ClearSecretFields to explicitly erase a secret field.
type UpdateAccountRequest struct {
	AccountID         string            `json:"account_id"`
	DisplayName       *string           `json:"display_name,omitempty"`
	Handle            *string           `json:"handle,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	ReplaceLabels     bool              `json:"replace_labels,omitempty"`
	Config            map[string]any    `json:"config,omitempty"`
	ClearSecretFields []string          `json:"clear_secret_fields,omitempty"`
	Extras            domain.Extras     `json:"extras,omitempty"`
}

// CreateAccount validates provider registration, encrypts secret config fields
// via SecretBox, persists the account with optional 24h idempotency, and
// returns the account with secret fields masked as "***".
func (e *Engine) CreateAccount(ctx context.Context, req CreateAccountRequest) (domain.Account, error) {
	if req.ProviderID == "" {
		return domain.Account{}, domain.WrapError(domain.ErrInvalidArgument, "provider_id must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Account{}, err
	}

	desc, err := e.GetProvider(req.ProviderID)
	if err != nil {
		return domain.Account{}, err
	}

	return runIdempotent(ctx, e, "global", "CreateAccount", req.IdempotencyKey, req, func() (domain.Account, error) {
		accID := req.AccountID
		if accID == "" {
			accID = e.nextID("acc")
		}

		encCfg, err := e.encryptConfig(accID, desc.ConfigSchema, nil, req.Config, nil)
		if err != nil {
			return domain.Account{}, err
		}

		now := e.Now()
		acc := domain.Account{
			AccountID:    accID,
			ProviderID:   desc.Type,
			Platform:     desc.Platform,
			DisplayName:  req.DisplayName,
			Handle:       req.Handle,
			Status:       domain.AccountStatusStopped,
			WriteEnabled: req.WriteEnabled,
			Cooldown:     req.Cooldown,
			Labels:       maps.Clone(req.Labels),
			Config:       encCfg,
			CreatedAt:    now,
			UpdatedAt:    now,
			Extras:       req.Extras.Clone(),
		}
		if err := e.store.CreateAccount(ctx, acc); err != nil {
			return domain.Account{}, err
		}
		return e.presentAccount(ctx, acc, desc), nil
	})
}

// GetAccount fetches an account merged with live runtime status and masked secrets.
func (e *Engine) GetAccount(ctx context.Context, accountID string) (domain.Account, error) {
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return domain.Account{}, err
	}
	desc, _ := e.GetProvider(acc.ProviderID)
	return e.presentAccount(ctx, acc, desc), nil
}

// ListAccounts returns accounts matching filter with live status and masked secrets.
func (e *Engine) ListAccounts(ctx context.Context, filter storage.AccountFilter) ([]domain.Account, error) {
	list, err := e.store.ListAccounts(ctx, storage.AccountFilter{
		Platform:   filter.Platform,
		ProviderID: filter.ProviderID,
	})
	if err != nil {
		return nil, err
	}
	out := make([]domain.Account, 0, len(list))
	for _, acc := range list {
		desc, _ := e.GetProvider(acc.ProviderID)
		p := e.presentAccount(ctx, acc, desc)
		if filter.Status != "" && p.Status != filter.Status {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// UpdateAccount updates mutable metadata and config, preserving previously stored
// encrypted secrets when incoming secret fields are empty or "***".
func (e *Engine) UpdateAccount(ctx context.Context, req UpdateAccountRequest) (domain.Account, error) {
	if req.AccountID == "" {
		return domain.Account{}, domain.WrapError(domain.ErrInvalidArgument, "account_id must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Account{}, err
	}
	acc, err := e.store.GetAccount(ctx, req.AccountID)
	if err != nil {
		return domain.Account{}, err
	}
	desc, _ := e.GetProvider(acc.ProviderID)

	if req.DisplayName != nil {
		acc.DisplayName = *req.DisplayName
	}
	if req.Handle != nil {
		acc.Handle = *req.Handle
	}
	if req.ReplaceLabels {
		acc.Labels = maps.Clone(req.Labels)
	} else if len(req.Labels) > 0 {
		if acc.Labels == nil {
			acc.Labels = make(map[string]string, len(req.Labels))
		}
		maps.Copy(acc.Labels, req.Labels)
	}
	if len(req.Config) > 0 || len(req.ClearSecretFields) > 0 {
		encCfg, err := e.encryptConfig(acc.AccountID, desc.ConfigSchema, acc.Config, req.Config, req.ClearSecretFields)
		if err != nil {
			return domain.Account{}, err
		}
		acc.Config = encCfg
	}
	if len(req.Extras) > 0 {
		acc.Extras = acc.Extras.Merge(req.Extras)
	}
	acc.UpdatedAt = e.Now()
	if err := e.store.UpdateAccount(ctx, acc); err != nil {
		return domain.Account{}, err
	}
	return e.presentAccount(ctx, acc, desc), nil
}

// DeleteAccount stops (when force is true) and removes an account from storage.
func (e *Engine) DeleteAccount(ctx context.Context, accountID string, force bool) error {
	e.mu.RLock()
	_, running := e.runtimes[accountID]
	e.mu.RUnlock()
	if running {
		if !force {
			return domain.WrapError(
				domain.ErrAccountNotReady,
				fmt.Sprintf("account %q is currently running; stop it or pass force=true", accountID),
			)
		}
		if _, err := e.StopAccount(ctx, accountID); err != nil {
			return err
		}
	}
	return e.store.DeleteAccount(ctx, accountID)
}

// StartAccount decrypts account secrets, instantiates its AccountDriver inside a
// child Scope, mounts any WebhookInboundPort under /webhooks/{provider}/{account},
// starts the driver, and begins pumping inbound events.
func (e *Engine) StartAccount(ctx context.Context, accountID string) (domain.Account, error) {
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return domain.Account{}, err
	}

	e.mu.Lock()
	if e.draining || e.closed {
		e.mu.Unlock()
		return domain.Account{}, domain.WrapError(domain.ErrAccountNotReady, "engine is shutting down")
	}
	if _, already := e.runtimes[accountID]; already {
		e.mu.Unlock()
		desc, _ := e.GetProvider(acc.ProviderID)
		return e.presentAccount(ctx, acc, desc), nil
	}
	factory, ok := e.providers[acc.ProviderID]
	e.mu.Unlock()
	if !ok {
		return domain.Account{}, domain.WrapError(
			domain.ErrNotFound,
			fmt.Sprintf("provider %q for account %q is not registered", acc.ProviderID, accountID),
		)
	}

	desc := factory.Descriptor()
	decryptedCfg, err := e.decryptConfig(acc.AccountID, desc.ConfigSchema, acc.Config)
	if err != nil {
		return domain.Account{}, err
	}

	accScope := e.rootScope.Child("account:" + acc.AccountID)
	host := provider.HostServices{
		Scope:       accScope,
		Logger:      e.logger.With("account_id", acc.AccountID, "provider", desc.Type),
		Now:         e.now,
		WebhookBase: e.baseURL + e.webhooks.Prefix() + "/" + desc.Type + "/" + acc.AccountID,
		EmitEvent: func(evCtx context.Context, ev domain.EventEnvelope) error {
			if ev.AccountID == "" {
				ev.AccountID = acc.AccountID
			}
			if ev.Platform == "" {
				ev.Platform = acc.Platform
			}
			_, err := e.IngestEvent(evCtx, ev)
			return err
		},
		ResolveBlob: func(bCtx context.Context, sha256 string) ([]byte, domain.BlobMeta, error) {
			rc, meta, err := e.DownloadBlob(bCtx, sha256)
			if err != nil {
				return nil, domain.BlobMeta{}, err
			}
			defer rc.Close()
			data, err := readAllLimit(rc, 64<<20)
			return data, meta, err
		},
		StoreBlob: func(bCtx context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, error) {
			if meta.AccountID == "" {
				meta.AccountID = acc.AccountID
			}
			stored, _, err := e.UploadBlob(bCtx, meta, data)
			return stored, err
		},
		CreateSignURL: func(sCtx context.Context, sha256 string, ttl time.Duration) (string, time.Time, error) {
			return e.CreateSignedMediaURL(sCtx, sha256, ttl)
		},
	}

	drvCfg := provider.AccountConfig{
		AccountID:    acc.AccountID,
		ProviderType: desc.Type,
		Platform:     acc.Platform,
		DisplayName:  acc.DisplayName,
		Handle:       acc.Handle,
		WriteEnabled: acc.WriteEnabled,
		Cooldown:     acc.Cooldown,
		Labels:       maps.Clone(acc.Labels),
		Config:       decryptedCfg,
		Extras:       acc.Extras.Clone(),
	}

	drv, err := factory.NewDriver(ctx, drvCfg, host)
	if err != nil {
		accScope.Close()
		return domain.Account{}, err
	}

	// Mount WebhookInboundPort dynamically bound to accScope.
	if whPort, ok := provider.As[provider.WebhookInboundPort](drv); ok {
		mountPath := e.webhooks.Prefix() + "/" + desc.Type + "/" + acc.AccountID
		if _, err := e.webhooks.Register(accScope, desc.Type, acc.AccountID, webhook.AdaptProvider(whPort, mountPath)); err != nil {
			accScope.Close()
			return domain.Account{}, err
		}
	}

	if err := drv.Start(ctx); err != nil {
		accScope.Close()
		return domain.Account{}, err
	}

	pumpCtx, cancelPump := context.WithCancel(context.Background())
	rt := &accountRuntime{
		accountID:    acc.AccountID,
		providerType: desc.Type,
		scope:        accScope,
		driver:       drv,
		cancelPump:   cancelPump,
		pumpDone:     make(chan struct{}),
	}

	e.mu.Lock()
	if e.draining || e.closed {
		e.mu.Unlock()
		cancelPump()
		_ = drv.Stop(ctx)
		accScope.Close()
		return domain.Account{}, domain.WrapError(domain.ErrAccountNotReady, "engine is shutting down")
	}
	e.runtimes[acc.AccountID] = rt
	e.mu.Unlock()

	go e.pumpDriverEvents(pumpCtx, acc.AccountID, acc.Platform, rt)

	health := drv.Health(ctx)
	status := health.Status
	if status == domain.AccountStatusUnspecified {
		status = domain.AccountStatusOnline
	}
	now := e.Now()
	acc.Status = status
	acc.StatusMessage = health.Message
	acc.UpdatedAt = now
	acc.LastSeenAt = now
	_ = e.store.UpdateAccount(ctx, acc)

	presented := e.presentAccount(ctx, acc, desc)
	e.emitAccountStatusEvent(ctx, presented)
	return presented, nil
}

// StopAccount gracefully drains in-flight operations on accountID, stops its
// AccountDriver, closes its Scope (unmounting webhooks/effects in LIFO order),
// and persists Stopped status.
func (e *Engine) StopAccount(ctx context.Context, accountID string) (domain.Account, error) {
	return e.stopAccountInternal(ctx, accountID)
}

func (e *Engine) stopAccountInternal(ctx context.Context, accountID string) (domain.Account, error) {
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return domain.Account{}, err
	}
	desc, _ := e.GetProvider(acc.ProviderID)

	e.mu.RLock()
	rt := e.runtimes[accountID]
	e.mu.RUnlock()
	if rt == nil {
		if acc.Status != domain.AccountStatusStopped {
			acc.Status = domain.AccountStatusStopped
			acc.UpdatedAt = e.Now()
			_ = e.store.UpdateAccount(ctx, acc)
		}
		return e.presentAccount(ctx, acc, desc), nil
	}

	rt.mu.Lock()
	rt.draining = true
	rt.mu.Unlock()

	// Wait for in-flight operations on this account to finish before stopping driver.
	done := make(chan struct{})
	go func() {
		rt.inflight.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}

	e.mu.Lock()
	delete(e.runtimes, accountID)
	e.mu.Unlock()

	rt.cancelPump()
	stopErr := rt.driver.Stop(ctx)
	<-rt.pumpDone
	rt.scope.Close()

	acc.Status = domain.AccountStatusStopped
	acc.StatusMessage = ""
	acc.UpdatedAt = e.Now()
	_ = e.store.UpdateAccount(ctx, acc)

	presented := e.presentAccount(ctx, acc, desc)
	e.emitAccountStatusEvent(ctx, presented)
	return presented, stopErr
}

// SetWriteEnabled toggles the account-level outbound write guardrail.
func (e *Engine) SetWriteEnabled(ctx context.Context, accountID string, enabled bool, reason string) (domain.Account, error) {
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return domain.Account{}, err
	}
	acc.WriteEnabled = enabled
	acc.StatusMessage = reason
	acc.UpdatedAt = e.Now()
	if err := e.store.UpdateAccount(ctx, acc); err != nil {
		return domain.Account{}, err
	}
	desc, _ := e.GetProvider(acc.ProviderID)
	presented := e.presentAccount(ctx, acc, desc)
	e.emitAccountStatusEvent(ctx, presented)
	return presented, nil
}

// SetCooldown sets the minimum inter-write cooldown interval for accountID.
func (e *Engine) SetCooldown(ctx context.Context, accountID string, cooldown time.Duration) (domain.Account, error) {
	if cooldown < 0 {
		return domain.Account{}, domain.WrapError(domain.ErrInvalidArgument, "cooldown must not be negative")
	}
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return domain.Account{}, err
	}
	acc.Cooldown = cooldown
	if cooldown == 0 {
		acc.CoolingDownUntil = time.Time{}
	}
	acc.UpdatedAt = e.Now()
	if err := e.store.UpdateAccount(ctx, acc); err != nil {
		return domain.Account{}, err
	}
	desc, _ := e.GetProvider(acc.ProviderID)
	return e.presentAccount(ctx, acc, desc), nil
}

// GetCapabilities resolves static + runtime capabilities for accountID and
// applies engine write_enabled and cooldown guardrails via capability.ApplyGuardrails.
func (e *Engine) GetCapabilities(ctx context.Context, accountID string) (capability.Report, error) {
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return capability.Report{}, err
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

// StartAuth initiates an interactive authentication flow via the driver's AuthPort.
func (e *Engine) StartAuth(ctx context.Context, accountID string, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	rt, err := e.runningRuntime(ctx, accountID)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	port, err := requirePort[provider.AuthPort](ctx, rt.driver, "AuthPort", "")
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	ch, err := port.StartAuth(ctx, req)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if ch.AccountID == "" {
		ch.AccountID = accountID
	}
	e.emitAuthChallengeEvent(ctx, accountID, ch)
	return ch, nil
}

// SubmitAuth submits user credentials, OTP, or challenge responses via AuthPort.
func (e *Engine) SubmitAuth(ctx context.Context, accountID string, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	rt, err := e.runningRuntime(ctx, accountID)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	port, err := requirePort[provider.AuthPort](ctx, rt.driver, "AuthPort", "")
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	sub.AccountID = accountID
	ch, err := port.SubmitAuth(ctx, sub)
	if err != nil {
		return domain.AuthChallenge{}, err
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
	rt, err := e.runningRuntime(ctx, accountID)
	if err != nil {
		return nil, err
	}
	port, err := requirePort[provider.AuthPort](ctx, rt.driver, "AuthPort", "")
	if err != nil {
		return nil, err
	}
	src, err := port.WatchAuth(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	out := make(chan domain.AuthChallenge, 8)
	go func() {
		defer close(out)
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
	rt, err := e.runningRuntime(ctx, accountID)
	if err != nil {
		return domain.Account{}, err
	}
	port, err := requirePort[provider.AuthPort](ctx, rt.driver, "AuthPort", "")
	if err != nil {
		return domain.Account{}, err
	}
	if err := port.Logout(ctx); err != nil {
		return domain.Account{}, err
	}
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return domain.Account{}, err
	}
	acc.Status = domain.AccountStatusLoggedOut
	acc.UpdatedAt = e.Now()
	_ = e.store.UpdateAccount(ctx, acc)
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
	_ = e.store.UpdateAccount(ctx, acc)
	desc, _ := e.GetProvider(acc.ProviderID)
	presented := e.presentAccount(ctx, acc, desc)
	e.emitAccountStatusEvent(ctx, presented)
}

func (e *Engine) runningRuntime(ctx context.Context, accountID string) (*accountRuntime, error) {
	e.mu.RLock()
	rt := e.runtimes[accountID]
	e.mu.RUnlock()
	if rt != nil {
		return rt, nil
	}
	if _, err := e.store.GetAccount(ctx, accountID); err != nil {
		return nil, err
	}
	return nil, domain.WrapError(
		domain.ErrAccountNotReady,
		fmt.Sprintf("account %q is not running", accountID),
		domain.WithRemediation("Call StartAccount before invoking auth operations"),
	)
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
			return nil, fmt.Errorf("engine: encrypt secret field %q: %w", k, err)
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
			return nil, fmt.Errorf("engine: decrypt secret field %q: %w", k, err)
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
	raw, _ := json.Marshal(ch)
	ev := domain.EventEnvelope{
		Topic:       TopicAuthChallenge.Name(),
		AccountID:   accountID,
		PayloadJSON: string(raw),
	}
	_, _ = e.IngestEvent(ctx, ev)
}
