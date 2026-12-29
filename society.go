package society

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/webhook"
	"github.com/eslizn/society/core/security"
	"github.com/eslizn/society/core/storage/memory"
	"github.com/eslizn/society/sdk"
)

// Client is the top-level Society SDK client embedding *sdk.Client.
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
	store                       storage.Store
	providers                   []provider.ProviderFactory
	secretBox                   *security.SecretBox
	mediaSigner                 *security.MediaSigner
	eventBus                    *event.Bus
	catalog                     *i18n.Catalog
	webhooks                    webhook.Registry
	baseURL                     string
	now                         func() time.Time
	logger                      *slog.Logger
	drainTimeout                time.Duration
	maxUploadBytes              int64
	disableBackgroundSchedulers bool
}

// Option configures a Client constructed by New.
type Option func(*config)

func WithStore(st storage.Store) Option { return func(c *config) { c.store = st } }
func WithProvider(f ...provider.ProviderFactory) Option {
	return func(c *config) { c.providers = append(c.providers, f...) }
}
func WithSecretBox(box *security.SecretBox) Option   { return func(c *config) { c.secretBox = box } }
func WithMediaSigner(s *security.MediaSigner) Option { return func(c *config) { c.mediaSigner = s } }
func WithEventBus(bus *event.Bus) Option             { return func(c *config) { c.eventBus = bus } }
func WithCatalog(cat *i18n.Catalog) Option           { return func(c *config) { c.catalog = cat } }
func WithWebhooks(reg webhook.Registry) Option       { return func(c *config) { c.webhooks = reg } }
func WithBaseURL(baseURL string) Option              { return func(c *config) { c.baseURL = baseURL } }
func WithClock(now func() time.Time) Option          { return func(c *config) { c.now = now } }
func WithLogger(logger *slog.Logger) Option          { return func(c *config) { c.logger = logger } }
func WithDrainTimeout(d time.Duration) Option        { return func(c *config) { c.drainTimeout = d } }
func WithMaxUploadBytes(n int64) Option              { return func(c *config) { c.maxUploadBytes = n } }
func WithDisableBackgroundSchedulers(disable bool) Option {
	return func(c *config) { c.disableBackgroundSchedulers = disable }
}

func NewMemoryStore(opts ...memory.Option) *memory.Store { return memory.New(opts...) }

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
		Store:                       st,
		SecretBox:                   cfg.secretBox,
		MediaSigner:                 cfg.mediaSigner,
		EventBus:                    cfg.eventBus,
		Catalog:                     cfg.catalog,
		Webhooks:                    cfg.webhooks,
		BaseURL:                     cfg.baseURL,
		Now:                         cfg.now,
		Logger:                      cfg.logger,
		DrainTimeout:                cfg.drainTimeout,
		DisableBackgroundSchedulers: cfg.disableBackgroundSchedulers,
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

func NewFromEngine(eng *engine.Engine, opts ...sdk.Option) (*Client, error) {
	if eng == nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "society.NewFromEngine requires a non-nil engine")
	}
	allOpts := make([]sdk.Option, 0, len(opts)+1)
	allOpts = append(allOpts, opts...)
	allOpts = append(allOpts, sdk.WithOwnBackend(false))
	return &Client{Client: sdk.NewLocal(eng, allOpts...), eng: eng, ownsEngine: false}, nil
}

func (c *Client) Engine() *engine.Engine {
	if c == nil {
		return nil
	}
	return c.eng
}

func (c *Client) Webhooks() webhook.Registry {
	if c == nil || c.eng == nil {
		return nil
	}
	return c.eng.Webhooks()
}

func (c *Client) Close(ctx context.Context) error {
	if c == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.closeOnce.Do(func() {
		c.closeDone = make(chan struct{})
		go func() {
			defer close(c.closeDone)
			if c.ownsEngine {
				c.closeErr = c.Client.Close(context.Background())
			} else {
				_ = c.Client.Close(context.Background())
			}
			if c.ownedStore != nil {
				if err := c.ownedStore.Close(); err != nil && c.closeErr == nil {
					c.closeErr = err
				}
			}
		}()
	})
	select {
	case <-c.closeDone:
		return c.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
