package engine

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/webhook"
)

// StartAccount decrypts account secrets, instantiates its AccountDriver inside a
// child Scope, mounts any WebhookInboundPort, starts the driver, pumps events,
// and activates persisted WatchScheduler and DraftScheduleRunner loops.
func (e *Engine) StartAccount(ctx context.Context, accountID string) (domain.Account, error) {
	unlock, err := e.enterTransition(ctx, accountID, "starting")
	if err != nil {
		return domain.Account{}, err
	}
	defer unlock()

	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return domain.Account{}, domain.NormalizeError(err)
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
	var rtRef *accountRuntime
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
		OpenMedia: func(mCtx context.Context, ref domain.MediaRef) (domain.ReadSeekCloser, domain.BlobMeta, error) {
			return e.openMediaRef(mCtx, desc.MediaPolicy, ref)
		},
		StoreBlobStream: func(bCtx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, error) {
			if meta.AccountID == "" {
				meta.AccountID = acc.AccountID
			}
			stored, _, err := e.UploadBlobStream(bCtx, meta, r)
			return stored, err
		},
		CreateSignURL: func(sCtx context.Context, sha256 string, ttl time.Duration) (string, time.Time, error) {
			return e.CreateSignedMediaURL(sCtx, sha256, ttl)
		},
		PersistSessionConfig: func(pCtx context.Context, patch map[string]any, clearKeys []string) error {
			return e.persistSessionPatch(pCtx, acc.AccountID, desc.ConfigSchema, patch, clearKeys)
		},
		NotifyCapabilitiesChanged: func() {
			if rtRef != nil {
				rtRef.capCache.Store(nil)
			}
		},
		NotifyStateChanged: func() {
			rt := rtRef
			if rt == nil {
				return
			}
			rt.capCache.Store(nil)
			rt.mu.Lock()
			if rt.draining || e.IsDraining() {
				rt.mu.Unlock()
				return
			}
			rt.streamsWG.Add(1)
			e.streamWG.Add(1)
			rt.mu.Unlock()
			go func() {
				defer rt.streamsWG.Done()
				defer e.streamWG.Done()
				sCtx, cancel := e.detachedPersistContext(context.Background())
				defer cancel()
				if rt.driver.Health(sCtx).Status == domain.AccountStatusOnline {
					e.persistDriverSession(sCtx, acc.AccountID, rt)
				}
				e.syncRuntimeAccountStatus(sCtx, acc.AccountID, rt)
			}()
		},
	}

	drvCfg := provider.AccountConfig{
		AccountID:       acc.AccountID,
		ProviderType:    desc.Type,
		Platform:        acc.Platform,
		DisplayName:     acc.DisplayName,
		Handle:          acc.Handle,
		WriteEnabled:    acc.WriteEnabled,
		Cooldown:        acc.Cooldown,
		BucketCooldowns: maps.Clone(acc.BucketCooldowns),
		Labels:          maps.Clone(acc.Labels),
		Config:          decryptedCfg,
		Extras:          acc.Extras.Clone(),
	}

	drv, err := factory.NewDriver(ctx, drvCfg, host)
	if err != nil {
		accScope.Close()
		return domain.Account{}, domain.NormalizeError(err)
	}

	if err := drv.Start(ctx); err != nil {
		accScope.Close()
		return domain.Account{}, domain.NormalizeError(err)
	}

	pumpCtx, cancelPump := context.WithCancel(context.Background())
	schedCtx, cancelSched := context.WithCancel(context.Background())
	rt := &accountRuntime{
		accountID:    acc.AccountID,
		providerType: desc.Type,
		scope:        accScope,
		driver:       drv,
		cancelPump:   cancelPump,
		pumpDone:     make(chan struct{}),
		cancelSched:  cancelSched,
		schedDone:    make(chan struct{}),
		stopCh:       make(chan struct{}),
	}
	rtRef = rt

	e.mu.Lock()
	if e.draining || e.closed {
		e.mu.Unlock()
		close(rt.stopCh)
		cancelSched()
		close(rt.schedDone)
		cancelPump()
		stopCtx, stopCancel := context.WithTimeout(context.WithoutCancel(ctx), e.drainTimeout)
		_ = drv.Stop(stopCtx)
		stopCancel()
		accScope.Close()
		return domain.Account{}, domain.WrapError(domain.ErrAccountNotReady, "engine is shutting down")
	}
	e.runtimes[acc.AccountID] = rt
	e.mu.Unlock()

	rollbackRuntime := func() {
		e.mu.Lock()
		delete(e.runtimes, accountID)
		e.mu.Unlock()
		close(rt.stopCh)
		rt.streamsWG.Wait()
		cancelSched()
		<-rt.schedDone
		cancelPump()
		stopCtx, stopCancel := context.WithTimeout(context.WithoutCancel(ctx), e.drainTimeout)
		_ = drv.Stop(stopCtx)
		stopCancel()
		<-rt.pumpDone
		accScope.Close()
	}

	go e.pumpDriverEvents(pumpCtx, acc.AccountID, acc.Platform, rt)
	if !e.disableBackgroundSchedulers {
		go e.runAccountSchedulers(schedCtx, acc.AccountID, rt)
	} else {
		close(rt.schedDone)
	}

	if whPort, ok := provider.As[provider.WebhookInboundPort](drv); ok {
		mountPath := e.webhooks.Prefix() + "/" + desc.Type + "/" + acc.AccountID
		adapted := webhook.AdaptProvider(whPort, mountPath)
		guarded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rel, _, admitErr := e.admitRuntime(r.Context(), acc.AccountID)
			if admitErr != nil {
				http.Error(w, "service unavailable", http.StatusServiceUnavailable)
				return
			}
			defer rel()
			adapted.ServeHTTP(w, r)
		})
		if _, err := e.webhooks.Register(accScope, desc.Type, acc.AccountID, guarded); err != nil {
			rollbackRuntime()
			return domain.Account{}, domain.NormalizeError(err)
		}
	}

	health := drv.Health(ctx)
	status := health.Status
	if status == domain.AccountStatusUnspecified {
		status = domain.AccountStatusOnline
	}
	now := e.Now()
	acc.Status = status
	acc.SessionTier = health.SessionTier
	acc.StatusMessage = health.Message
	acc.UpdatedAt = now
	acc.LastSeenAt = now
	acc, err = e.persistStatus(ctx, acc)
	if err != nil {
		rollbackRuntime()
		return domain.Account{}, err
	}

	rt.capCache.Store(nil)
	presented := e.presentAccount(ctx, acc, desc)
	if presented.Capabilities != nil {
		rt.mu.Lock()
		rt.lastActiveCaps = presented.Capabilities.ActiveCaps.Strings()
		rt.mu.Unlock()
	}
	unlock()
	e.emitAccountStatusEvent(ctx, presented)
	return presented, nil
}

// StopAccount gracefully drains in-flight operations, pauses schedulers, stops
// the driver, closes the account Scope, and persists Stopped status.
func (e *Engine) StopAccount(ctx context.Context, accountID string) (domain.Account, error) {
	return e.stopAccountInternal(ctx, accountID)
}

func (e *Engine) stopAccountInternal(ctx context.Context, accountID string) (domain.Account, error) {
	unlock, err := e.enterTransition(ctx, accountID, "stopping")
	if err != nil {
		return domain.Account{}, err
	}
	defer unlock()
	acc, err := e.stopAccountLocked(ctx, accountID)
	unlock()
	if err == nil {
		e.emitAccountStatusEvent(ctx, acc)
	}
	return acc, err
}

func (e *Engine) stopAccountLocked(ctx context.Context, accountID string) (domain.Account, error) {
	e.mu.RLock()
	rt := e.runtimes[accountID]
	e.mu.RUnlock()
	if rt == nil {
		acc, err := e.store.GetAccount(ctx, accountID)
		if err != nil {
			return domain.Account{}, domain.NormalizeError(err)
		}
		desc, _ := e.GetProvider(acc.ProviderID)
		if acc.Status != domain.AccountStatusStopped {
			acc.Status = domain.AccountStatusStopped
			acc.UpdatedAt = e.Now()
			acc, err = e.persistStatus(ctx, acc)
			if err != nil {
				return domain.Account{}, domain.NormalizeError(err)
			}
		}
		return e.presentAccount(ctx, acc, desc), nil
	}

	rt.mu.Lock()
	rt.draining = true
	rt.mu.Unlock()

	done := make(chan struct{})
	go func() { rt.inflight.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		rt.mu.Lock()
		rt.draining = false
		rt.mu.Unlock()
		return domain.Account{}, ctx.Err()
	}
	e.mu.Lock()
	delete(e.runtimes, accountID)
	e.mu.Unlock()

	rt.cancelSched()
	<-rt.schedDone
	close(rt.stopCh)
	rt.streamsWG.Wait()
	rt.cancelPump()
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.drainTimeout)
	defer cancel()
	stopErr := rt.driver.Stop(cleanup)
	<-rt.pumpDone
	rt.scope.Close()

	acc, err := e.persistStatus(cleanup, domain.Account{AccountID: accountID, Status: domain.AccountStatusStopped})
	desc, _ := e.GetProvider(acc.ProviderID)
	if err != nil {
		return domain.Account{}, domain.NormalizeError(err)
	}

	presented := e.presentAccount(ctx, acc, desc)
	return presented, domain.NormalizeError(stopErr)
}
