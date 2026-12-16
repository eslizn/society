package mtproto

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/tg"
	"go.laravel.com/model"

	"app/models"
)

const (
	reconcileInterval = 5 * time.Second
	taskPollInterval  = 500 * time.Millisecond
)

var ErrRuntimeAlreadyLocked = errors.New("another telegram:mtproto instance already holds the runtime lock")

// AcquireLock claims a non-blocking advisory flock so only one telegram:mtproto
// process can manage Personal sessions for a single SQLite database at a time.
func AcquireLock(lockPath string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o750); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, ErrRuntimeAlreadyLocked
	}

	release := func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}

	return release, nil
}

// RuntimeHooks decouples the MTProto supervisor from actions/services so the
// package graph remains acyclic and testable.
type RuntimeHooks struct {
	OnEvent        func(ctx context.Context, account *models.Account, evt IncomingEvent) error
	ProcessOneTask func(ctx context.Context, accountID int64, fetcher MediaFetcher, writer PersonalWriter) (processed bool, wait time.Duration, err error)
	Log            func(format string, args ...any)
}

type accountWorker struct {
	cancel  context.CancelFunc
	done    chan struct{}
	syncReq chan struct{}
}

// Runner supervises persistent gotd/td sessions for all enabled Personal
// accounts in SQLite, reconciling membership every 5 seconds.
type Runner struct {
	apiID   int
	apiHash string
	hooks   RuntimeHooks

	mu      sync.Mutex
	workers map[int64]*accountWorker
}

func NewRunner(apiID int, apiHash string, hooks RuntimeHooks) *Runner {
	return &Runner{
		apiID:   apiID,
		apiHash: apiHash,
		hooks:   hooks,
		workers: map[int64]*accountWorker{},
	}
}

func (r *Runner) logf(format string, args ...any) {
	if r.hooks.Log != nil {
		r.hooks.Log(format, args...)
	}
}

// Run blocks until ctx is cancelled, reconciling active Personal accounts
// every 5 seconds and shutting down all client connections cleanly on exit.
func (r *Runner) Run(ctx context.Context) error {
	if r.apiID <= 0 || r.apiHash == "" {
		r.logf("TELEGRAM_API_ID / TELEGRAM_API_HASH not configured; telegram:mtproto idling.")
		<-ctx.Done()
		return nil
	}

	r.reconcile(ctx)

	ticker := time.NewTicker(reconcileInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			r.stopAll()
			return nil
		case <-ticker.C:
			r.reconcile(ctx)
		}
	}
}

func (r *Runner) reconcile(ctx context.Context) {
	accounts, err := model.Query[models.Account]().
		WhereEq("kind", models.AccountKindPersonal).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		r.logf("mtproto reconcile query failed: %v", err)
		return
	}

	activeIDs := map[int64]bool{}
	for i := range accounts {
		acc := accounts[i]
		shouldRun := acc.Enabled &&
			acc.SessionValue() != "" &&
			acc.Status != models.AccountStatusRevoked &&
			acc.Status != models.AccountStatusAuthRequired

		if !shouldRun {
			continue
		}
		activeIDs[acc.ID] = true

		r.mu.Lock()
		worker, running := r.workers[acc.ID]
		if !running {
			wCtx, cancel := context.WithCancel(ctx)
			worker = &accountWorker{
				cancel:  cancel,
				done:    make(chan struct{}),
				syncReq: make(chan struct{}, 1),
			}
			r.workers[acc.ID] = worker
			r.mu.Unlock()
			go r.runAccountLoop(wCtx, acc.ID, worker)
			continue
		}
		r.mu.Unlock()

		// Trigger an on-demand dialog sync if requested from the web console.
		if acc.Meta().SyncRequestedAt != "" {
			select {
			case worker.syncReq <- struct{}{}:
			default:
			}
		}
	}

	// Stop workers for disabled, deleted, or revoked Personal accounts.
	r.mu.Lock()
	var toStop []*accountWorker
	for id, worker := range r.workers {
		if !activeIDs[id] {
			toStop = append(toStop, worker)
			delete(r.workers, id)
		}
	}
	r.mu.Unlock()

	for _, worker := range toStop {
		worker.cancel()
		<-worker.done
	}
}

func (r *Runner) stopAll() {
	r.mu.Lock()
	workers := make([]*accountWorker, 0, len(r.workers))
	for id, worker := range r.workers {
		workers = append(workers, worker)
		delete(r.workers, id)
	}
	r.mu.Unlock()

	for _, worker := range workers {
		worker.cancel()
	}
	for _, worker := range workers {
		<-worker.done
	}
}

func (r *Runner) runAccountLoop(ctx context.Context, accountID int64, worker *accountWorker) {
	defer close(worker.done)

	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			r.markStatus(context.Background(), accountID, models.AccountStatusDisconnected, nil, false)
			return
		}

		err := r.connectOnce(ctx, accountID, worker.syncReq)
		if ctx.Err() != nil {
			r.markStatus(context.Background(), accountID, models.AccountStatusDisconnected, nil, false)
			return
		}

		// Stop retrying if the session was revoked on Telegram.
		acc, findErr := model.Find[models.Account](ctx, accountID)
		if findErr != nil || !acc.Enabled || acc.Status == models.AccountStatusRevoked {
			return
		}

		if err != nil {
			msg := sanitizeLoginError(err)
			r.markStatus(ctx, accountID, models.AccountStatusDisconnected, &msg, false)
			r.logf("mtproto account %d disconnected: %s", accountID, msg)
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (r *Runner) connectOnce(ctx context.Context, accountID int64, syncReq <-chan struct{}) error {
	r.markStatus(ctx, accountID, models.AccountStatusConnecting, nil, false)

	dispatcher := tg.NewUpdateDispatcher()
	gaps := updates.New(updates.Config{
		Handler: dispatcher,
	})

	dispatcher.OnNewMessage(func(uCtx context.Context, e tg.Entities, u *tg.UpdateNewMessage) error {
		return r.handleRawMessage(uCtx, accountID, u.Message, e)
	})
	dispatcher.OnNewChannelMessage(func(uCtx context.Context, e tg.Entities, u *tg.UpdateNewChannelMessage) error {
		return r.handleRawMessage(uCtx, accountID, u.Message, e)
	})

	client := gotd.NewClient(r.apiID, r.apiHash, gotd.Options{
		SessionStorage: NewDBSessionStorage(accountID),
		UpdateHandler:  gaps,
		OnAuthLost: func(cbCtx context.Context, err error) error {
			msg := "Telegram session was revoked; sign in again to reconnect."
			r.markStatus(context.WithoutCancel(cbCtx), accountID, models.AccountStatusRevoked, &msg, true)
			return err
		},
		Device: gotd.DeviceConfig{
			DeviceModel:   "Telegram Console",
			SystemVersion: "Linux",
			AppVersion:    "2.0",
		},
	})

	return client.Run(ctx, func(runCtx context.Context) error {
		self, err := client.Self(runCtx)
		if err != nil {
			return fmt.Errorf("fetch self: %w", err)
		}

		acc, err := model.Find[models.Account](runCtx, accountID)
		if err != nil {
			return err
		}

		if _, err := SyncAccountDialogs(runCtx, client.API(), &acc); err != nil {
			r.logf("mtproto account %d initial dialog sync failed: %v", accountID, err)
		}
		r.markStatus(runCtx, accountID, models.AccountStatusConnected, nil, false)

		fetcher := NewGotdMediaFetcher(client.API())
		writer := NewGotdPersonalWriter(client.API())

		subCtx, subCancel := context.WithCancel(runCtx)
		defer subCancel()

		// Background loop for on-demand dialog sync and MTProto task delivery.
		go r.runDeliveryAndSyncLoop(subCtx, accountID, client.API(), fetcher, writer, syncReq)

		return gaps.Run(runCtx, client.API(), self.ID, updates.AuthOptions{
			IsBot:  false,
			Forget: false,
		})
	})
}

func (r *Runner) runDeliveryAndSyncLoop(
	ctx context.Context,
	accountID int64,
	api *tg.Client,
	fetcher MediaFetcher,
	writer PersonalWriter,
	syncReq <-chan struct{},
) {
	for {
		delay := taskPollInterval
		if r.hooks.ProcessOneTask != nil {
			processed, wait, err := r.hooks.ProcessOneTask(ctx, accountID, fetcher, writer)
			if err != nil {
				r.logf("mtproto account %d delivery error: %v", accountID, err)
			}
			if processed {
				delay = 100 * time.Millisecond
			} else if wait > 0 && wait < delay {
				delay = wait
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-syncReq:
			if acc, err := model.Find[models.Account](ctx, accountID); err == nil {
				if _, err := SyncAccountDialogs(ctx, api, &acc); err != nil {
					r.logf("mtproto account %d manual dialog sync failed: %v", accountID, err)
				}
			}
		case <-time.After(delay):
		}
	}
}

func (r *Runner) handleRawMessage(ctx context.Context, accountID int64, raw tg.MessageClass, entities tg.Entities) error {
	if r.hooks.OnEvent == nil {
		return nil
	}

	acc, err := model.Find[models.Account](ctx, accountID)
	if err != nil || !acc.Enabled {
		return nil
	}

	switch typed := raw.(type) {
	case *tg.Message:
		if evt, ok := EventFromMessage(&acc, typed, entities); ok {
			return r.hooks.OnEvent(ctx, &acc, evt)
		}
	case *tg.MessageService:
		if evt, ok := EventFromServiceMessage(&acc, typed, entities); ok {
			return r.hooks.OnEvent(ctx, &acc, evt)
		}
	}

	return nil
}

func (r *Runner) markStatus(ctx context.Context, accountID int64, status string, statusErr *string, disable bool) {
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	acc, err := model.Find[models.Account](pctx, accountID)
	if err != nil {
		return
	}
	acc.Status = status
	acc.StatusError = statusErr
	if disable {
		acc.Enabled = false
	}
	_ = model.Save(pctx, &acc)
}
