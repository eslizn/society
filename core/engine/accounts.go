package engine

import (
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/storage"
)

// CreateAccountRequest configures a newly registered account.
type CreateAccountRequest struct {
	IdempotencyKey  string                                      `json:"idempotency_key,omitempty"`
	AccountID       string                                      `json:"account_id,omitempty"`
	ProviderID      string                                      `json:"provider_id"`
	DisplayName     string                                      `json:"display_name,omitempty"`
	Handle          string                                      `json:"handle,omitempty"`
	WriteEnabled    bool                                        `json:"write_enabled"`
	Cooldown        time.Duration                               `json:"cooldown,omitempty"`
	BucketCooldowns map[capability.CooldownBucket]time.Duration `json:"bucket_cooldowns,omitempty"`
	Labels          map[string]string                           `json:"labels,omitempty"`
	Config          map[string]any                              `json:"config,omitempty"`
	Extras          domain.Extras                               `json:"extras,omitempty"`
}

// UpdateAccountRequest mutates display metadata, labels, or config of an existing account.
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
	if e.IsDraining() {
		return domain.Account{}, domain.ErrAccountNotReady
	}
	if req.Cooldown < 0 {
		return domain.Account{}, domain.WrapError(domain.ErrInvalidArgument, "cooldown must not be negative")
	}
	for b, d := range req.BucketCooldowns {
		if !b.Valid() || d < 0 {
			return domain.Account{}, domain.WrapError(domain.ErrInvalidArgument, "invalid bucket cooldown")
		}
	}
	if req.ProviderID == "" {
		return domain.Account{}, domain.WrapError(domain.ErrInvalidArgument, "provider_id must not be empty")
	}
	desc, err := e.GetProvider(req.ProviderID)
	if err != nil {
		return domain.Account{}, err
	}
	req.Extras = injectExtraDefaults(req.Extras, desc.ExtraSchemas, "account")
	if err := validateExtrasForScope(req.Extras, desc.ExtraSchemas, "account"); err != nil {
		return domain.Account{}, err
	}

	return runIdempotent(ctx, e, "global", "CreateAccount", capability.CooldownBucketNone, req.IdempotencyKey, req, func() (domain.Account, error) {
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
			AccountID:       accID,
			ProviderID:      desc.Type,
			Platform:        desc.Platform,
			DisplayName:     req.DisplayName,
			Handle:          req.Handle,
			Status:          domain.AccountStatusStopped,
			WriteEnabled:    req.WriteEnabled,
			Cooldown:        req.Cooldown,
			BucketCooldowns: maps.Clone(req.BucketCooldowns),
			Labels:          maps.Clone(req.Labels),
			Config:          encCfg,
			CreatedAt:       now,
			UpdatedAt:       now,
			Extras:          req.Extras.Clone(),
		}
		if err := e.store.CreateAccount(ctx, acc); err != nil {
			return domain.Account{}, domain.NormalizeError(err)
		}
		return e.presentAccount(ctx, acc, desc), nil
	})
}

// GetAccount fetches an account merged with live runtime status and masked secrets.
func (e *Engine) GetAccount(ctx context.Context, accountID string) (domain.Account, error) {
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return domain.Account{}, domain.NormalizeError(err)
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
		return nil, domain.NormalizeError(err)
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
	if e.IsDraining() {
		return domain.Account{}, domain.ErrAccountNotReady
	}
	if req.AccountID == "" {
		return domain.Account{}, domain.WrapError(domain.ErrInvalidArgument, "account_id must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Account{}, err
	}
	acc, err := e.store.GetAccount(ctx, req.AccountID)
	if err != nil {
		return domain.Account{}, domain.NormalizeError(err)
	}
	desc, err := e.GetProvider(acc.ProviderID)
	if err != nil {
		return domain.Account{}, err
	}
	if err := validateExtrasForScope(req.Extras, desc.ExtraSchemas, "account"); err != nil {
		return domain.Account{}, err
	}

	acc, err = e.store.MutateAccount(ctx, req.AccountID, func(acc *domain.Account) error {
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
				return err
			}
			acc.Config = encCfg
		}
		if len(req.Extras) > 0 {
			acc.Extras = acc.Extras.Merge(req.Extras)
		}
		acc.UpdatedAt = e.Now()
		return nil
	})
	if err != nil {
		return domain.Account{}, domain.NormalizeError(err)
	}
	return e.presentAccount(ctx, acc, desc), nil
}

// DeleteAccount stops (when force is true) and removes an account from storage.
func (e *Engine) DeleteAccount(ctx context.Context, accountID string, force bool) error {
	unlock, err := e.enterTransition(ctx, accountID, "deleting")
	if err != nil {
		return err
	}
	defer unlock()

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
		if _, err := e.stopAccountLocked(ctx, accountID); err != nil {
			return err
		}
	}
	return domain.NormalizeError(e.store.DeleteAccount(ctx, accountID))
}
