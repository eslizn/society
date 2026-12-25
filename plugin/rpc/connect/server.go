package connectrpc

import (
	"fmt"
	"strconv"

	"github.com/argos-io/argos/core/pipeline"
	"github.com/argos-io/argos/core/server"
	protocodec "github.com/argos-io/argos/plugin/codec/proto"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/i18n"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
	"github.com/eslizn/society/plugin/builtin"
)

const (
	defaultMaxUploadBytes    int64 = 64 << 20 // 64 MiB
	defaultDownloadChunkSize int   = 64 * 1024
	minDownloadChunkSize     int   = 1024
	maxDownloadChunkSize     int   = 1 << 20 // 1 MiB
)

type config struct {
	auth              *AuthConfig
	maxUploadBytes    int64
	downloadChunkSize int
	locale            string
	builtins          *builtin.Registry
	serverOpts        []server.Option
}

// Option customizes ConnectRPC service registration and server construction.
type Option func(*config)

// WithBuiltins attaches the built-in Go plugin registry so PluginService
// unifies built-in Go plugins with persisted Goja script plugins.
func WithBuiltins(reg *builtin.Registry) Option {
	return func(c *config) {
		c.builtins = reg
	}
}

// WithAuth enables API key authentication using cfg. If omitted, the server
// inspects engine.Store() for active API keys and defaults to open mode when
// no keys are configured.
func WithAuth(cfg AuthConfig) Option {
	return func(c *config) {
		cp := cfg
		c.auth = &cp
	}
}

// WithMaxUploadBytes bounds the maximum accepted UploadBlob payload size.
func WithMaxUploadBytes(n int64) Option {
	return func(c *config) {
		if n > 0 {
			c.maxUploadBytes = n
		}
	}
}

// WithDownloadChunkSize sets the default chunk size for DownloadBlob streams.
func WithDownloadChunkSize(n int) Option {
	return func(c *config) {
		if n > 0 {
			c.downloadChunkSize = n
		}
	}
}

// WithLocale sets the default locale used when resolving i18n.Text fields
// (such as capability DisabledReasons and SummaryChips).
func WithLocale(locale string) Option {
	return func(c *config) {
		if locale != "" {
			c.locale = locale
		}
	}
}

// WithServerOptions appends extra Argos server.Options when constructing a
// standalone *server.Server via NewServer.
func WithServerOptions(opts ...server.Option) Option {
	return func(c *config) {
		c.serverOpts = append(c.serverOpts, opts...)
	}
}

func resolveConfig(eng *engine.Engine, opts ...Option) config {
	cfg := config{
		maxUploadBytes:    defaultMaxUploadBytes,
		downloadChunkSize: defaultDownloadChunkSize,
		locale:            i18n.DefaultLocale,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.auth == nil && eng != nil {
		cfg.auth = &AuthConfig{
			Store: eng.Store(),
			Now:   eng.Now,
		}
	} else if cfg.auth != nil && eng != nil {
		if cfg.auth.Store == nil {
			cfg.auth.Store = eng.Store()
		}
		if cfg.auth.Now == nil {
			cfg.auth.Now = eng.Now
		}
	}
	return cfg
}

// Interceptors returns the canonical Society ConnectRPC interceptor stack:
// API key authentication (outer) followed by domain errmap translation (inner).
func Interceptors(eng *engine.Engine, opts ...Option) []pipeline.Interceptor {
	cfg := resolveConfig(eng, opts...)
	mapper := NewErrorMapper()
	var out []pipeline.Interceptor
	if cfg.auth != nil {
		out = append(out, NewAuthInterceptor(*cfg.auth))
	}
	out = append(out, mapper.Interceptor())
	return out
}

// FilterSpecs returns Argos FilterSpecs for API key authentication and domain
// error mapping so callers assembling an Argos server via FilterChain can attach
// them declaratively.
func FilterSpecs(eng *engine.Engine, opts ...Option) []pipeline.FilterSpec {
	cfg := resolveConfig(eng, opts...)
	var out []pipeline.FilterSpec
	if cfg.auth != nil {
		out = append(out, AuthFilterSpec(*cfg.auth))
	}
	out = append(out, NewErrorMapper().Filters()...)
	return out
}

// Register binds all 8 non-bridge Society v1 services onto an existing Argos
// *server.Server:
//   - ProviderService
//   - AccountService
//   - MessagingService
//   - PublishingService
//   - EngagementService
//   - MediaService
//   - EventService
//   - PluginService
func Register(srv *server.Server, eng *engine.Engine, opts ...Option) error {
	if srv == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "argos server must not be nil")
	}
	if eng == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "engine must not be nil")
	}
	cfg := resolveConfig(eng, opts...)
	h := &handlers{
		eng:               eng,
		builtins:          cfg.builtins,
		maxUploadBytes:    cfg.maxUploadBytes,
		downloadChunkSize: cfg.downloadChunkSize,
		locale:            cfg.locale,
	}

	if err := societyv1.RegisterProviderServiceServer(srv, h); err != nil {
		return fmt.Errorf("connectrpc: register ProviderService: %w", err)
	}
	if err := societyv1.RegisterAccountServiceServer(srv, h); err != nil {
		return fmt.Errorf("connectrpc: register AccountService: %w", err)
	}
	if err := societyv1.RegisterMessagingServiceServer(srv, h); err != nil {
		return fmt.Errorf("connectrpc: register MessagingService: %w", err)
	}
	if err := societyv1.RegisterPublishingServiceServer(srv, h); err != nil {
		return fmt.Errorf("connectrpc: register PublishingService: %w", err)
	}
	if err := societyv1.RegisterEngagementServiceServer(srv, h); err != nil {
		return fmt.Errorf("connectrpc: register EngagementService: %w", err)
	}
	if err := societyv1.RegisterMediaServiceServer(srv, h); err != nil {
		return fmt.Errorf("connectrpc: register MediaService: %w", err)
	}
	if err := societyv1.RegisterEventServiceServer(srv, h); err != nil {
		return fmt.Errorf("connectrpc: register EventService: %w", err)
	}
	if err := societyv1.RegisterPluginServiceServer(srv, h); err != nil {
		return fmt.Errorf("connectrpc: register PluginService: %w", err)
	}
	return nil
}

// NewServer creates a ready-to-serve Argos *server.Server preconfigured with
// Argos native ConnectRPC (protocodec.NewConnectProtocol()), API key auth,
// centralized domain errmap, and all 8 Society v1 services.
func NewServer(eng *engine.Engine, opts ...Option) (*server.Server, error) {
	if eng == nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "engine must not be nil")
	}
	cfg := resolveConfig(eng, opts...)
	sOpts := []server.Option{
		server.WithProtocols(protocodec.NewConnectProtocol()),
		server.WithFilters(FilterSpecs(eng, opts...)...),
	}
	sOpts = append(sOpts, cfg.serverOpts...)
	srv := server.New(sOpts...)
	if err := Register(srv, eng, opts...); err != nil {
		return nil, err
	}
	return srv, nil
}

type handlers struct {
	eng               *engine.Engine
	builtins          *builtin.Registry
	maxUploadBytes    int64
	downloadChunkSize int
	locale            string
}

func paginateSlice[T any](items []T, pageSize int32, pageToken string) ([]T, string, error) {
	offset := 0
	if pageToken != "" {
		v, err := strconv.Atoi(pageToken)
		if err != nil || v < 0 {
			return nil, "", domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid page_token %q", pageToken))
		}
		offset = v
	}
	if offset >= len(items) {
		return nil, "", nil
	}
	end := len(items)
	nextToken := ""
	if pageSize > 0 && offset+int(pageSize) < end {
		end = offset + int(pageSize)
		nextToken = strconv.Itoa(end)
	}
	return items[offset:end], nextToken, nil
}
