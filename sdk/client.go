package sdk

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/storage"
)

// Option customizes a *Client constructed via NewLocal or NewFromBackend.
type Option func(*Client)

// WithMaxUploadBytes bounds the maximum blob upload size for local uploads.
func WithMaxUploadBytes(n int64) Option {
	return func(c *Client) {
		if n > 0 {
			c.maxUploadBytes = n
		}
	}
}

// SubscribeOption customizes SubscribeEvents streams.
type SubscribeOption func(*engine.SubscribeOptions)

// WithHeartbeatInterval sets the stream heartbeat interval.
func WithHeartbeatInterval(d time.Duration) SubscribeOption {
	return func(o *engine.SubscribeOptions) {
		o.HeartbeatInterval = d
	}
}

// WithIncludeBackfill requests historical event backfill even when cursor == 0.
func WithIncludeBackfill(include bool) SubscribeOption {
	return func(o *engine.SubscribeOptions) {
		o.IncludeBackfill = include
	}
}

// Client is the unified, pure in-process Society v2 Go SDK entry point.
type Client struct {
	backend        Backend
	maxUploadBytes int64

	closeDone    chan struct{}
	closeErr     error
	closeTimeout time.Duration
	subMu        sync.Mutex
	cancels      map[uint64]context.CancelFunc
	nextID       uint64
	subWG        sync.WaitGroup
}

// NewFromBackend wraps any Backend implementation in a unified *Client.
func NewFromBackend(b Backend, opts ...Option) *Client {
	c := &Client{
		backend: b, closeTimeout: 15 * time.Second,
		cancels: make(map[uint64]context.CancelFunc),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// Backend returns the underlying Backend.
func (c *Client) Backend() Backend {
	return c.backend
}

// Providers returns the fluent client for inspecting registered providers.
func (c *Client) Providers() *ProvidersClient {
	return &ProvidersClient{b: c.backend}
}

// Accounts returns the fluent client for account CRUD, lifecycle, guardrails,
// and capability inspection.
func (c *Client) Accounts() *AccountsClient {
	return &AccountsClient{b: c.backend}
}

// Account fetches live account metadata and active capabilities for accountID
// and returns a capability-aware *AccountHandle.
func (c *Client) Account(ctx context.Context, accountID string) (*AccountHandle, error) {
	acc, err := c.backend.GetAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return &AccountHandle{
		b:   c.backend,
		acc: acc.Clone(),
	}, nil
}

// UploadBlob uploads a content-addressed media blob to the hub BlobStore.
func (c *Client) UploadBlob(ctx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, bool, error) {
	return c.backend.UploadBlob(ctx, meta, r)
}

// DownloadBlob retrieves a stored media blob stream and metadata by SHA-256 digest.
func (c *Client) DownloadBlob(ctx context.Context, sha256 string) (io.ReadCloser, domain.BlobMeta, error) {
	return c.backend.DownloadBlob(ctx, sha256)
}

// GetBlobMeta retrieves metadata for a stored media blob without transferring bytes.
func (c *Client) GetBlobMeta(ctx context.Context, sha256 string) (domain.BlobMeta, error) {
	return c.backend.GetBlobMeta(ctx, sha256)
}

// CreateSignedURL mints an HMAC-signed temporary HTTP download URL for a blob.
func (c *Client) CreateSignedURL(ctx context.Context, sha256 string, ttl time.Duration) (string, time.Time, error) {
	return c.backend.CreateSignedURL(ctx, sha256, ttl)
}

// SubscribeEvents opens a cursor-resumable stream of EventEnvelopes and
// ControlFrames (HEARTBEAT, CURSOR_EXPIRED, REPLAY_COMPLETE).
func (c *Client) SubscribeEvents(ctx context.Context, filter storage.EventFilter, cursor int64, opts ...SubscribeOption) (<-chan engine.EventFrame, error) {
	subOpts := engine.SubscribeOptions{
		Cursor: cursor,
		Filter: filter,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&subOpts)
		}
	}
	out := make(chan engine.EventFrame)
	_, err := c.listen(ctx, subOpts, func(ctx context.Context, f engine.EventFrame) {
		select {
		case out <- f:
		case <-ctx.Done():
		}
	}, func() { close(out) })
	if err != nil {
		return nil, err
	}
	return out, nil
}

// MessageHandler processes inbound or outbound chat messages delivered via OnMessage.
type MessageHandler func(ctx context.Context, msg domain.Message, env domain.EventEnvelope)

// OnMessage registers a Wechaty-style live message listener matching filter.
// If filter.Topics is empty, it automatically subscribes to TopicInboundMessage.
// The returned stop function cancels without waiting, including inside fn.
func (c *Client) OnMessage(filter storage.EventFilter, fn MessageHandler) (stop func(), err error) {
	if fn == nil {
		return func() {}, domain.WrapError(domain.ErrInvalidArgument, "message handler must not be nil")
	}
	if len(filter.Topics) == 0 {
		filter.Topics = []string{engine.TopicInboundMessage.Name()}
	}

	return c.listen(context.Background(), engine.SubscribeOptions{Filter: filter}, func(ctx context.Context, f engine.EventFrame) {
		if f.Event != nil && f.Event.Message != nil {
			fn(ctx, *f.Event.Message, *f.Event)
		}
	}, nil)
}

// PublicationHandler processes inbound subscribed publications delivered via OnPublication.
type PublicationHandler func(ctx context.Context, pub domain.Publication, env domain.EventEnvelope)

// OnPublication registers a live listener for subscribed inbound publications
// matching filter. If filter.Topics is empty, it automatically subscribes to
// engine.TopicInboundPublication (distinct from outbound PublishContent events
// on engine.TopicPublication). The returned stop function cancels without waiting.
func (c *Client) OnPublication(filter storage.EventFilter, fn PublicationHandler) (stop func(), err error) {
	if fn == nil {
		return func() {}, domain.WrapError(domain.ErrInvalidArgument, "publication handler must not be nil")
	}
	if len(filter.Topics) == 0 {
		filter.Topics = []string{engine.TopicInboundPublication.Name()}
	}

	return c.listen(context.Background(), engine.SubscribeOptions{Filter: filter}, func(ctx context.Context, f engine.EventFrame) {
		if f.Event != nil && f.Event.Publication != nil {
			fn(ctx, *f.Event.Publication, *f.Event)
		}
	}, nil)
}

// Reserve the registration before calling the backend. Close cannot start
// waiting between registration and WaitGroup.Add, or miss a pending listener.
func (c *Client) listen(parent context.Context, opts engine.SubscribeOptions, fn func(context.Context, engine.EventFrame), finished func()) (func(), error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	c.subMu.Lock()
	if c.closeDone != nil {
		c.subMu.Unlock()
		cancel()
		return func() {}, domain.ErrAccountNotReady
	}
	c.nextID++
	id := c.nextID
	c.cancels[id] = cancel
	c.subWG.Add(1)
	c.subMu.Unlock()
	release := func() {
		cancel()
		c.subMu.Lock()
		delete(c.cancels, id)
		c.subMu.Unlock()
		if finished != nil {
			finished()
		}
		c.subWG.Done()
	}
	ch, err := c.backend.SubscribeEvents(ctx, opts)
	if err != nil {
		release()
		return func() {}, err
	}
	go func() {
		defer release()
		for {
			select {
			case <-ctx.Done():
				return
			case frame, ok := <-ch:
				if !ok || ctx.Err() != nil {
					return
				}
				fn(ctx, frame)
			}
		}
	}()
	return cancel, nil
}

// CloseAsync cancels subscriptions immediately and returns a shared completion signal.
func (c *Client) CloseAsync() <-chan struct{} {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	if c.closeDone == nil {
		c.closeDone = make(chan struct{})
		for _, cancel := range c.cancels {
			cancel()
		}
		go func() {
			defer close(c.closeDone)
			c.subWG.Wait()
			if c.backend != nil {
				ctx, cancel := context.WithTimeout(context.Background(), c.closeTimeout)
				defer cancel()
				c.closeErr = c.backend.Close(ctx)
			}
		}()
	}
	return c.closeDone
}

// Close waits for callbacks and the backend. A timeout does not abandon cleanup.
func (c *Client) Close(ctx context.Context) error {
	done := c.CloseAsync()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, c.closeTimeout)
	defer cancel()
	select {
	case <-done:
		return c.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// GetIdempotencyStatus returns metadata for a keyed operation.
func (c *Client) GetIdempotencyStatus(ctx context.Context, ref engine.IdempotencyRef) (engine.IdempotencyStatus, error) {
	b, ok := c.backend.(IdempotencyBackend)
	if !ok {
		return engine.IdempotencyStatus{}, domain.ErrUnsupportedCapability
	}
	return b.GetIdempotencyStatus(ctx, ref)
}

// ResolveIdempotency records an independently verified success or failure.
// Before permitting a retry, ensure the original worker has stopped.
func (c *Client) ResolveIdempotency(ctx context.Context, ref engine.IdempotencyRef, attemptID string, outcome domain.IdempotencyState) error {
	b, ok := c.backend.(IdempotencyBackend)
	if !ok {
		return domain.ErrUnsupportedCapability
	}
	return b.ResolveIdempotency(ctx, ref, attemptID, outcome)
}
