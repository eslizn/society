// Package society provides the top-level facade for Society v2, a pure,
// zero-third-party-dependency Go SDK that abstracts cross-platform IM and
// social platform capabilities across public/official APIs and private
// protocols behind pluggable providers.
package society

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/webhook"
	"github.com/eslizn/society/core/security"
	"github.com/eslizn/society/core/storage/memory"
	"github.com/eslizn/society/sdk"
)

// Client is the top-level Society v2 SDK client embedding *sdk.Client and
// managing the lifecycle of an owned in-process engine and default memory store.
type Client struct {
	*sdk.Client
	eng        *engine.Engine
	ownedStore storage.Store
	ownsEngine bool
	closeOnce  sync.Once
	closeDone  chan struct{}
	closeErr   error
}

type config struct {
	store          storage.Store
	providers      []provider.ProviderFactory
	secretBox      *security.SecretBox
	mediaSigner    *security.MediaSigner
	eventBus       *event.Bus
	catalog        *i18n.Catalog
	webhooks       webhook.Registry
	baseURL        string
	now            func() time.Time
	logger         *slog.Logger
	drainTimeout   time.Duration
	maxUploadBytes int64
}

// Option configures a Client constructed by New.
type Option func(*config)

// WithStore injects a custom persistence Store and requires WithSecretBox. If omitted, New creates and
// owns an in-memory store via NewMemoryStore().
func WithStore(st storage.Store) Option {
	return func(c *config) {
		c.store = st
	}
}

// WithProvider registers one or more platform ProviderFactories on the client's
// root scope during initialization.
func WithProvider(factories ...provider.ProviderFactory) Option {
	return func(c *config) {
		c.providers = append(c.providers, factories...)
	}
}

// WithSecretBox configures AES-256-GCM encryption at rest for account secrets.
func WithSecretBox(box *security.SecretBox) Option {
	return func(c *config) {
		c.secretBox = box
	}
}

// WithMediaSigner configures HMAC-SHA256 signing for temporary media URLs.
func WithMediaSigner(signer *security.MediaSigner) Option {
	return func(c *config) {
		c.mediaSigner = signer
	}
}

// WithEventBus injects a custom typed event bus.
func WithEventBus(bus *event.Bus) Option {
	return func(c *config) {
		c.eventBus = bus
	}
}

// WithCatalog injects a custom multi-language i18n catalog.
func WithCatalog(cat *i18n.Catalog) Option {
	return func(c *config) {
		c.catalog = cat
	}
}

// WithWebhooks injects a custom dynamic webhook registry.
func WithWebhooks(reg webhook.Registry) Option {
	return func(c *config) {
		c.webhooks = reg
	}
}

// WithBaseURL sets the base URL used when generating signed media URLs and
// inbound webhook callback hints.
func WithBaseURL(baseURL string) Option {
	return func(c *config) {
		c.baseURL = baseURL
	}
}

// WithClock overrides the clock used by the engine and default memory store.
func WithClock(now func() time.Time) Option {
	return func(c *config) {
		c.now = now
	}
}

// WithLogger configures structured logging for the engine.
func WithLogger(logger *slog.Logger) Option {
	return func(c *config) {
		c.logger = logger
	}
}

// WithDrainTimeout bounds graceful shutdown waiting for in-flight operations.
func WithDrainTimeout(d time.Duration) Option {
	return func(c *config) {
		c.drainTimeout = d
	}
}

// WithMaxUploadBytes bounds the maximum media blob upload size accepted by the SDK.
func WithMaxUploadBytes(n int64) Option {
	return func(c *config) {
		c.maxUploadBytes = n
	}
}

// NewMemoryStore constructs the built-in zero-dependency in-memory storage.Store.
func NewMemoryStore(opts ...memory.Option) *memory.Store {
	return memory.New(opts...)
}

// New constructs a ready-to-use Society v2 SDK Client with explicit options and
// zero environment variable reads.
func New(opts ...Option) (*Client, error) {
	var cfg config
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	st := cfg.store
	var ownedStore storage.Store
	if st == nil {
		if cfg.secretBox == nil {
			box, err := security.NewEphemeralSecretBox()
			if err != nil {
				return nil, domain.WrapError(domain.ErrAccountNotReady, "cannot initialize ephemeral account encryption")
			}
			cfg.secretBox = box
		}
		var memOpts []memory.Option
		if cfg.now != nil {
			memOpts = append(memOpts, memory.WithClock(cfg.now))
		}
		ms := NewMemoryStore(memOpts...)
		st = ms
		ownedStore = ms
	}

	eng, err := engine.New(engine.Options{
		Store:        st,
		SecretBox:    cfg.secretBox,
		MediaSigner:  cfg.mediaSigner,
		EventBus:     cfg.eventBus,
		Catalog:      cfg.catalog,
		Webhooks:     cfg.webhooks,
		BaseURL:      cfg.baseURL,
		Now:          cfg.now,
		Logger:       cfg.logger,
		DrainTimeout: cfg.drainTimeout,
	})
	if err != nil {
		if ownedStore != nil {
			_ = ownedStore.Close()
		}
		return nil, err
	}

	for _, factory := range cfg.providers {
		if factory == nil {
			continue
		}
		if _, err := eng.RegisterProvider(eng.RootScope(), factory); err != nil {
			_ = eng.Shutdown(context.Background())
			if ownedStore != nil {
				_ = ownedStore.Close()
			}
			return nil, err
		}
	}

	var sdkOpts []sdk.Option
	if cfg.maxUploadBytes > 0 {
		sdkOpts = append(sdkOpts, sdk.WithMaxUploadBytes(cfg.maxUploadBytes))
	}

	return &Client{
		Client:     sdk.NewLocal(eng, sdkOpts...),
		eng:        eng,
		ownedStore: ownedStore,
		ownsEngine: true,
	}, nil
}

// NewFromEngine wraps a caller-owned *engine.Engine without taking ownership of
// its shutdown lifecycle. Calling Close on the returned Client stops event
// subscriptions created via this Client but leaves eng running.
func NewFromEngine(eng *engine.Engine, opts ...sdk.Option) (*Client, error) {
	if eng == nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "society.NewFromEngine requires a non-nil engine")
	}
	return &Client{
		Client:     sdk.NewLocal(eng, opts...),
		eng:        eng,
		ownsEngine: false,
	}, nil
}

// Engine returns the underlying *engine.Engine.
func (c *Client) Engine() *engine.Engine {
	if c == nil {
		return nil
	}
	return c.eng
}

// Webhooks returns the engine's dynamic Scope-bound webhook registry, which
// implements http.Handler for mounting inbound platform callbacks.
func (c *Client) Webhooks() webhook.Registry {
	if c == nil || c.eng == nil {
		return nil
	}
	return c.eng.Webhooks()
}

// RegisterProvider registers factory on the client engine's root scope.
func (c *Client) RegisterProvider(factory provider.ProviderFactory) (scope.DisposeFunc, error) {
	if c == nil || c.eng == nil {
		return func() {}, domain.WrapError(domain.ErrInvalidArgument, "society client is not initialized")
	}
	return c.eng.RegisterProvider(c.eng.RootScope(), factory)
}

// CloseAsync starts owned engine cleanup independently of slow callbacks.
func (c *Client) CloseAsync() <-chan struct{} {
	c.closeOnce.Do(func() {
		c.closeDone = make(chan struct{})
		var listeners, drivers <-chan struct{}
		if c.Client != nil {
			listeners = c.Client.CloseAsync()
		}
		if c.ownsEngine && c.eng != nil {
			drivers = c.eng.ShutdownAsync()
		}
		go func() {
			defer close(c.closeDone)
			if drivers != nil {
				<-drivers
				c.closeErr = c.eng.Shutdown(context.Background())
			}
			if c.ownedStore != nil {
				c.closeErr = errors.Join(c.closeErr, c.ownedStore.Close())
			}
			if listeners != nil {
				<-listeners
				c.closeErr = errors.Join(c.closeErr, c.Client.Close(context.Background()))
			}
		}()
	})
	return c.closeDone
}

// Close waits for shared cleanup up to the earlier of ctx and DrainTimeout.
// A subsequent call may wait again. Caller-owned engines are never stopped.
func (c *Client) Close(ctx context.Context) error {
	if c == nil {
		return nil
	}
	done := c.CloseAsync()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.eng != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.eng.DrainTimeout())
		defer cancel()
	}
	select {
	case <-done:
		return c.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
