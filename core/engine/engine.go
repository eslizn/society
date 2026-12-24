package engine

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/scheduler"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/ui"
	"github.com/eslizn/society/core/seam/webhook"
	"github.com/eslizn/society/core/security"
)

const (
	defaultDrainTimeout      = 15 * time.Second
	defaultHeartbeatInterval = 15 * time.Second
)

// Options configures a new Engine instance. Zero environment variables are read.
type Options struct {
	Store                    storage.Store
	SecretBox                *security.SecretBox
	MediaSigner              *security.MediaSigner
	EventBus                 *event.Bus
	Catalog                  *i18n.Catalog
	UIRegistry               *ui.Registry
	Scheduler                scheduler.Scheduler
	Webhooks                 webhook.Registry
	ScriptRuntime            script.Runtime
	BaseURL                  string
	Now                      func() time.Time
	Logger                   *slog.Logger
	DrainTimeout             time.Duration
	DefaultHeartbeatInterval time.Duration
}

// ProviderFilter restricts Engine.ListProviders results.
type ProviderFilter struct {
	Platform   string
	NodeID     string
	RemoteOnly bool
}

type accountRuntime struct {
	accountID    string
	providerType string
	scope        *scope.Scope
	driver       provider.AccountDriver
	cancelPump   context.CancelFunc
	pumpDone     chan struct{}

	mu       sync.Mutex
	draining bool
	inflight sync.WaitGroup
}

type eventSubscriber struct {
	id     uint64
	filter storage.EventFilter
	ch     chan domain.EventEnvelope
}

// Engine is the core Society v2 orchestration runtime.
type Engine struct {
	rootScope                *scope.Scope
	store                    storage.Store
	secretBox                *security.SecretBox
	mediaSigner              *security.MediaSigner
	eventBus                 *event.Bus
	catalog                  *i18n.Catalog
	uiRegistry               *ui.Registry
	scheduler                scheduler.Scheduler
	webhooks                 webhook.Registry
	scriptRuntime            script.Runtime
	baseURL                  string
	now                      func() time.Time
	logger                   *slog.Logger
	drainTimeout             time.Duration
	defaultHeartbeatInterval time.Duration

	mu        sync.RWMutex
	draining  bool
	closed    bool
	providers map[string]provider.ProviderFactory
	runtimes  map[string]*accountRuntime

	inflightWG sync.WaitGroup

	idemMu    sync.Mutex
	idemLocks map[string]*sync.Mutex

	subMu       sync.RWMutex
	nextSubID   uint64
	subscribers map[uint64]*eventSubscriber
	subClosed   bool

	shutdownOnce sync.Once
	shutdownCh   chan struct{}

	seqID atomic.Uint64
}

// New constructs an Engine wired with explicit dependencies and safe defaults.
func New(opts Options) (*Engine, error) {
	if opts.Store == nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "engine requires a non-nil storage.Store")
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	secretBox := opts.SecretBox
	if secretBox == nil {
		secretBox = security.NewPlaintextBox()
	}

	mediaSigner := opts.MediaSigner
	if mediaSigner == nil {
		if !secretBox.IsPlaintext() {
			s, err := security.NewMediaSignerFromBox(secretBox)
			if err != nil {
				return nil, fmt.Errorf("engine: derive media signer: %w", err)
			}
			mediaSigner = s
		} else {
			ephemeral := make([]byte, 32)
			if _, err := io.ReadFull(rand.Reader, ephemeral); err != nil {
				return nil, fmt.Errorf("engine: generate ephemeral media signer key: %w", err)
			}
			s, err := security.NewMediaSigner(ephemeral)
			if err != nil {
				return nil, fmt.Errorf("engine: init media signer: %w", err)
			}
			mediaSigner = s
		}
	}

	bus := opts.EventBus
	if bus == nil {
		bus = event.NewBus()
	}
	cat := opts.Catalog
	if cat == nil {
		cat = i18n.NewCatalog(i18n.DefaultLocale)
	}
	uiReg := opts.UIRegistry
	if uiReg == nil {
		uiReg = ui.NewRegistry()
	}
	sched := opts.Scheduler
	if sched == nil {
		sched = scheduler.NewCoreScheduler(scheduler.WithClock(nowFn))
	}
	wh := opts.Webhooks
	if wh == nil {
		wh = webhook.NewRouter("/webhooks")
	}
	drainTimeout := opts.DrainTimeout
	if drainTimeout <= 0 {
		drainTimeout = defaultDrainTimeout
	}
	hbInterval := opts.DefaultHeartbeatInterval
	if hbInterval <= 0 {
		hbInterval = defaultHeartbeatInterval
	}

	root := scope.NewRoot("society.engine")
	scope.Provide(root, event.BusKey, bus)
	scope.Provide(root, i18n.CatalogKey, cat)

	return &Engine{
		rootScope:                root,
		store:                    opts.Store,
		secretBox:                secretBox,
		mediaSigner:              mediaSigner,
		eventBus:                 bus,
		catalog:                  cat,
		uiRegistry:               uiReg,
		scheduler:                sched,
		webhooks:                 wh,
		scriptRuntime:            opts.ScriptRuntime,
		baseURL:                  strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/"),
		now:                      nowFn,
		logger:                   logger,
		drainTimeout:             drainTimeout,
		defaultHeartbeatInterval: hbInterval,
		providers:                make(map[string]provider.ProviderFactory),
		runtimes:                 make(map[string]*accountRuntime),
		idemLocks:                make(map[string]*sync.Mutex),
		subscribers:              make(map[uint64]*eventSubscriber),
		shutdownCh:               make(chan struct{}),
	}, nil
}

// RootScope returns the engine's top-level Cordis-style Scope.
func (e *Engine) RootScope() *scope.Scope { return e.rootScope }

// EventBus returns the engine's typed event bus.
func (e *Engine) EventBus() *event.Bus { return e.eventBus }

// Catalog returns the engine's lock-free i18n catalog.
func (e *Engine) Catalog() *i18n.Catalog { return e.catalog }

// UIRegistry returns the engine's Harness-compatible SDUI registry.
func (e *Engine) UIRegistry() *ui.Registry { return e.uiRegistry }

// Store returns the underlying persistence Store.
func (e *Engine) Store() storage.Store { return e.store }

// PluginKV returns the isolated plugin KV store (implements script.HostAPI).
func (e *Engine) PluginKV() storage.PluginKVStore { return e.store }

// SecretBox returns the active SecretBox.
func (e *Engine) SecretBox() *security.SecretBox { return e.secretBox }

// MediaSigner returns the active HMAC MediaSigner.
func (e *Engine) MediaSigner() *security.MediaSigner { return e.mediaSigner }

// Scheduler returns the engine's Scope-bound scheduler.
func (e *Engine) Scheduler() scheduler.Scheduler { return e.scheduler }

// Webhooks returns the engine's dynamic Scope-bound webhook registry.
func (e *Engine) Webhooks() webhook.Registry { return e.webhooks }

// ScriptRuntime returns the configured optional script runtime (may be nil).
func (e *Engine) ScriptRuntime() script.Runtime { return e.scriptRuntime }

// Now returns the current time from the engine's injected clock.
func (e *Engine) Now() time.Time { return e.now() }

// IsDraining reports whether Shutdown has initiated graceful drain.
func (e *Engine) IsDraining() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.draining || e.closed
}

// Ensure *Engine satisfies script.HostAPI at compile time.
var _ script.HostAPI = (*Engine)(nil)

// RegisterProvider registers a ProviderFactory (static Go, Remote Bridge, or Goja)
// bound to sc (or RootScope if sc is nil). Disposing sc unregisters the factory.
func (e *Engine) RegisterProvider(sc *scope.Scope, factory provider.ProviderFactory) (scope.DisposeFunc, error) {
	if factory == nil {
		return func() {}, domain.WrapError(domain.ErrInvalidArgument, "provider factory must not be nil")
	}
	desc := factory.Descriptor()
	if err := provider.ValidateProviderType(desc.Type); err != nil {
		return func() {}, err
	}
	if sc == nil {
		sc = e.rootScope
	}
	if sc.Closed() {
		return func() {}, nil
	}

	e.mu.Lock()
	if e.closed || e.draining {
		e.mu.Unlock()
		return func() {}, domain.WrapError(domain.ErrAccountNotReady, "engine is shutting down")
	}
	if _, exists := e.providers[desc.Type]; exists {
		e.mu.Unlock()
		return func() {}, domain.WrapError(
			domain.ErrAlreadyExists,
			fmt.Sprintf("provider %q is already registered", desc.Type),
		)
	}
	e.providers[desc.Type] = factory
	e.mu.Unlock()

	var once sync.Once
	dispose := func() {
		once.Do(func() {
			e.mu.Lock()
			if cur, ok := e.providers[desc.Type]; ok && cur == factory {
				delete(e.providers, desc.Type)
			}
			e.mu.Unlock()
		})
	}
	return sc.Effect(dispose), nil
}

// GetProvider returns the ProviderDescriptor for providerType.
func (e *Engine) GetProvider(providerType string) (provider.ProviderDescriptor, error) {
	e.mu.RLock()
	f, ok := e.providers[providerType]
	e.mu.RUnlock()
	if !ok {
		return provider.ProviderDescriptor{}, domain.WrapError(
			domain.ErrNotFound,
			fmt.Sprintf("provider %q not registered", providerType),
		)
	}
	return f.Descriptor(), nil
}

// ListProviders returns all registered ProviderDescriptors matching filter, sorted by Type.
func (e *Engine) ListProviders(filter ProviderFilter) []provider.ProviderDescriptor {
	e.mu.RLock()
	out := make([]provider.ProviderDescriptor, 0, len(e.providers))
	for _, f := range e.providers {
		d := f.Descriptor()
		if filter.Platform != "" && d.Platform != filter.Platform {
			continue
		}
		if filter.NodeID != "" && d.NodeID != filter.NodeID {
			continue
		}
		if filter.RemoteOnly && !d.Remote {
			continue
		}
		out = append(out, d)
	}
	e.mu.RUnlock()
	slices.SortFunc(out, func(a, b provider.ProviderDescriptor) int {
		return strings.Compare(a.Type, b.Type)
	})
	return out
}

func (e *Engine) nextID(prefix string) string {
	n := e.seqID.Add(1)
	return fmt.Sprintf("%s-%d-%d", prefix, e.Now().UnixNano(), n)
}

// BeginShutdown marks the engine as draining and immediately closes all
// long-lived event/auth subscriber streams without blocking on in-flight unary
// operations. Composition roots call this before draining network servers so
// active streaming handlers (SubscribeEvents, WatchAuth, SSE) exit promptly.
func (e *Engine) BeginShutdown() {
	e.mu.Lock()
	if !e.closed {
		e.draining = true
	}
	e.mu.Unlock()
	e.closeAllSubscribers()
}

// Shutdown performs graceful engine drain:
//  1. Marks engine draining so no new operations or writes are admitted.
//  2. Closes all long-lived event/auth streams so streaming callers exit cleanly.
//  3. Waits for all in-flight operations to finish (bounded by ctx / DrainTimeout).
//  4. Stops every running account driver and drains its event pump.
//  5. Stops the script runtime and scheduler.
//  6. Closes RootScope in strict LIFO reverse order.
func (e *Engine) Shutdown(ctx context.Context) error {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), e.drainTimeout)
		defer cancel()
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.draining = true
	accountIDs := make([]string, 0, len(e.runtimes))
	for id := range e.runtimes {
		accountIDs = append(accountIDs, id)
	}
	e.mu.Unlock()

	// Signal long-lived streams to close immediately while in-flight unary work drains.
	e.closeAllSubscribers()

	var firstErr error
	recordErr := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	// Wait for all admitted in-flight operations to drain.
	drainDone := make(chan struct{})
	go func() {
		e.inflightWG.Wait()
		close(drainDone)
	}()
	select {
	case <-drainDone:
	case <-ctx.Done():
		recordErr(ctx.Err())
	}

	// Stop all active accounts cleanly.
	slices.Sort(accountIDs)
	for _, id := range accountIDs {
		if _, err := e.stopAccountInternal(ctx, id); err != nil {
			recordErr(err)
		}
	}

	// Close live event subscriber channels.
	e.closeAllSubscribers()

	if e.scriptRuntime != nil {
		recordErr(e.scriptRuntime.Close(ctx))
	}
	if e.scheduler != nil {
		recordErr(e.scheduler.Stop(ctx))
	}

	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()

	// LIFO unwind of all registered providers, hooks, webhooks, cron jobs, and UI slots.
	e.rootScope.Close()
	return firstErr
}
