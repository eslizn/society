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

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/webhook"
	"github.com/eslizn/society/core/security"
)

const (
	defaultDrainTimeout      = 15 * time.Second
	defaultHeartbeatInterval = 15 * time.Second
)

// Options configures a new Engine instance. Zero environment variables are read.
type Options struct {
	Store                       storage.Store
	SecretBox                   *security.SecretBox
	MediaSigner                 *security.MediaSigner
	EventBus                    *event.Bus
	Catalog                     *i18n.Catalog
	Webhooks                    webhook.Registry
	BaseURL                     string
	Now                         func() time.Time
	Logger                      *slog.Logger
	DrainTimeout                time.Duration
	DefaultHeartbeatInterval    time.Duration
	DisableBackgroundSchedulers bool
}

// ProviderFilter restricts Engine.ListProviders results.
type ProviderFilter struct {
	Platform      string
	AccessChannel provider.AccessChannel
	AccountKind   provider.AccountKind
}

type accountRuntime struct {
	accountID    string
	providerType string
	scope        *scope.Scope
	driver       provider.AccountDriver
	cancelPump   context.CancelFunc
	pumpDone     chan struct{}
	cancelSched  context.CancelFunc
	schedDone    chan struct{}
	stopCh       chan struct{}
	streamsWG    sync.WaitGroup
	capCache     atomic.Pointer[capability.Report]

	mu             sync.Mutex
	draining       bool
	inflight       sync.WaitGroup
	lastActiveCaps []string
}

type accountTransition struct {
	phase string
	done  chan struct{}
}

func (e *Engine) enterTransition(ctx context.Context, id, phase string) (func(), error) {
	for {
		e.mu.Lock()
		if prior, ok := e.transitions[id]; ok {
			e.mu.Unlock()
			select {
			case <-prior.done:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if e.transitions == nil {
			e.transitions = make(map[string]accountTransition)
		}
		t := accountTransition{phase, make(chan struct{})}
		e.transitions[id] = t
		e.mu.Unlock()
		return sync.OnceFunc(func() {
			e.mu.Lock()
			delete(e.transitions, id)
			close(t.done)
			e.mu.Unlock()
		}), nil
	}
}

type eventSubscriber struct {
	id     uint64
	filter storage.EventFilter
	wake   chan struct{}
	cancel context.CancelFunc
}

// Engine is the core Society orchestration runtime.
type Engine struct {
	rootScope                   *scope.Scope
	store                       storage.Store
	secretBox                   *security.SecretBox
	mediaSigner                 *security.MediaSigner
	eventBus                    *event.Bus
	catalog                     *i18n.Catalog
	webhooks                    webhook.Registry
	baseURL                     string
	now                         func() time.Time
	logger                      *slog.Logger
	drainTimeout                time.Duration
	defaultHeartbeatInterval    time.Duration
	disableBackgroundSchedulers bool

	mu          sync.RWMutex
	draining    bool
	closed      bool
	providers   map[string]provider.ProviderFactory
	runtimes    map[string]*accountRuntime
	transitions map[string]accountTransition

	inflightWG     sync.WaitGroup
	nextIdemPrune  atomic.Int64
	nextCachePrune atomic.Int64

	subMu       sync.RWMutex
	nextSubID   uint64
	subscribers map[uint64]*eventSubscriber
	subClosed   bool
	streamWG    sync.WaitGroup

	cleanupOnce  sync.Once
	cleanupDone  chan struct{}
	cleanupErr   error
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
		return nil, domain.WrapError(domain.ErrInvalidArgument, "an explicit SecretBox is required for an injected store")
	}
	for _, warning := range secretBox.Warnings() {
		if opts.Logger == nil {
			slog.Warn(warning)
		} else {
			logger.Warn(warning)
		}
	}

	mediaSigner := opts.MediaSigner
	if mediaSigner == nil {
		if !secretBox.IsPlaintext() {
			s, err := security.NewMediaSignerFromBox(secretBox)
			if err != nil {
				return nil, domain.WrapError(domain.ErrAccountNotReady, "cannot derive media signer")
			}
			mediaSigner = s
		} else {
			ephemeral := make([]byte, 32)
			if _, err := io.ReadFull(rand.Reader, ephemeral); err != nil {
				return nil, domain.WrapError(domain.ErrAccountNotReady, "cannot generate ephemeral media signer key")
			}
			s, err := security.NewMediaSigner(ephemeral)
			if err != nil {
				return nil, domain.WrapError(domain.ErrAccountNotReady, "cannot init media signer")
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
		rootScope:                   root,
		store:                       opts.Store,
		secretBox:                   secretBox,
		mediaSigner:                 mediaSigner,
		eventBus:                    bus,
		catalog:                     cat,
		webhooks:                    wh,
		baseURL:                     strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/"),
		now:                         nowFn,
		logger:                      logger,
		drainTimeout:                drainTimeout,
		defaultHeartbeatInterval:    hbInterval,
		disableBackgroundSchedulers: opts.DisableBackgroundSchedulers,
		providers:                   make(map[string]provider.ProviderFactory),
		runtimes:                    make(map[string]*accountRuntime),
		subscribers:                 make(map[uint64]*eventSubscriber),
		cleanupDone:                 make(chan struct{}),
		shutdownCh:                  make(chan struct{}),
	}, nil
}

// RootScope returns the engine's top-level Cordis-style Scope.
func (e *Engine) RootScope() *scope.Scope { return e.rootScope }

// EventBus returns the engine's typed event bus.
func (e *Engine) EventBus() *event.Bus { return e.eventBus }

// Catalog returns the engine's lock-free i18n catalog.
func (e *Engine) Catalog() *i18n.Catalog { return e.catalog }

// Store returns the underlying persistence Store.
func (e *Engine) Store() storage.Store { return e.store }

// SecretBox returns the active SecretBox.
func (e *Engine) SecretBox() *security.SecretBox { return e.secretBox }

// MediaSigner returns the active HMAC MediaSigner.
func (e *Engine) MediaSigner() *security.MediaSigner { return e.mediaSigner }

// Webhooks returns the engine's dynamic Scope-bound webhook registry.
func (e *Engine) Webhooks() webhook.Registry { return e.webhooks }

// Now returns the current time from the engine's injected clock.
func (e *Engine) Now() time.Time { return e.now() }

// IsDraining reports whether Shutdown has initiated graceful drain.
func (e *Engine) IsDraining() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.draining || e.closed
}

// RegisterProvider registers a ProviderFactory bound to sc (or RootScope if nil).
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
		if filter.AccessChannel != "" && d.AccessChannel != filter.AccessChannel {
			continue
		}
		if filter.AccountKind != "" && d.AccountKind != filter.AccountKind {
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

// BeginShutdown marks the engine as draining and closes all live subscriber streams.
func (e *Engine) BeginShutdown() {
	e.mu.Lock()
	if !e.closed {
		e.draining = true
	}
	e.mu.Unlock()
	e.closeAllSubscribers()
}

// DrainTimeout is the maximum time a caller waits for shutdown.
func (e *Engine) DrainTimeout() time.Duration { return e.drainTimeout }

// ShutdownAsync starts one cleanup independent of every caller's deadline.
func (e *Engine) ShutdownAsync() <-chan struct{} {
	e.cleanupOnce.Do(func() {
		e.BeginShutdown()
		go e.cleanup()
	})
	return e.cleanupDone
}

// Shutdown bounds each wait, not the lifetime of the shared cleanup worker.
func (e *Engine) Shutdown(ctx context.Context) error {
	done := e.ShutdownAsync()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, e.drainTimeout)
	defer cancel()
	select {
	case <-done:
		return e.cleanupErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *Engine) cleanup() {
	defer close(e.cleanupDone)
	e.mu.RLock()
	ids := make([]string, 0, len(e.runtimes))
	for id := range e.runtimes {
		ids = append(ids, id)
	}
	var transitions []<-chan struct{}
	for _, tr := range e.transitions {
		transitions = append(transitions, tr.done)
	}
	e.mu.RUnlock()
	for _, done := range transitions {
		<-done
	}
	e.inflightWG.Wait()
	e.streamWG.Wait()
	slices.Sort(ids)
	for _, id := range ids {
		ctx, cancel := context.WithTimeout(context.Background(), e.drainTimeout)
		_, err := e.stopAccountInternal(ctx, id)
		cancel()
		if err != nil && e.cleanupErr == nil {
			e.cleanupErr = err
		}
	}
	e.rootScope.Close()
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
}
