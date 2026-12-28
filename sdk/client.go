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

	subMu   sync.Mutex
	cancels map[uint64]context.CancelFunc
	nextID  uint64
	subWG   sync.WaitGroup
}

// NewFromBackend wraps any Backend implementation in a unified *Client.
func NewFromBackend(b Backend, opts ...Option) *Client {
	c := &Client{
		backend: b,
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
		acc: acc,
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
	return c.backend.SubscribeEvents(ctx, subOpts)
}

// MessageHandler processes inbound or outbound chat messages delivered via OnMessage.
type MessageHandler func(ctx context.Context, msg domain.Message, env domain.EventEnvelope)

// OnMessage registers a Wechaty-style live message listener matching filter.
// If filter.Topics is empty, it automatically subscribes to TopicInboundMessage.
// Returns a stop function that cleanly cancels the subscription and waits for
// the listener goroutine to exit. All active listeners are also stopped by Close.
func (c *Client) OnMessage(filter storage.EventFilter, fn MessageHandler) (stop func(), err error) {
	if fn == nil {
		return func() {}, domain.WrapError(domain.ErrInvalidArgument, "message handler must not be nil")
	}
	if len(filter.Topics) == 0 {
		filter.Topics = []string{engine.TopicInboundMessage.Name()}
	}

	subCtx, cancel := context.WithCancel(context.Background())
	ch, err := c.backend.SubscribeEvents(subCtx, engine.SubscribeOptions{
		Filter: filter,
	})
	if err != nil {
		cancel()
		return func() {}, err
	}

	c.subMu.Lock()
	c.nextID++
	id := c.nextID
	c.cancels[id] = cancel
	c.subMu.Unlock()

	done := make(chan struct{})
	c.subWG.Add(1)
	go func() {
		defer c.subWG.Done()
		defer close(done)
		defer func() {
			c.subMu.Lock()
			delete(c.cancels, id)
			c.subMu.Unlock()
		}()
		for {
			select {
			case <-subCtx.Done():
				return
			case frame, ok := <-ch:
				if !ok {
					return
				}
				if frame.Event != nil && frame.Event.Message != nil {
					fn(subCtx, *frame.Event.Message, *frame.Event)
				}
			}
		}
	}()

	var once sync.Once
	stopFn := func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
	return stopFn, nil
}

// PublicationHandler processes inbound subscribed publications delivered via OnPublication.
type PublicationHandler func(ctx context.Context, pub domain.Publication, env domain.EventEnvelope)

// OnPublication registers a live listener for subscribed inbound publications
// matching filter. If filter.Topics is empty, it automatically subscribes to
// engine.TopicInboundPublication (distinct from outbound PublishContent events
// on engine.TopicPublication). Returns a stop function that cleanly cancels
// the subscription and waits for the listener goroutine to exit.
func (c *Client) OnPublication(filter storage.EventFilter, fn PublicationHandler) (stop func(), err error) {
	if fn == nil {
		return func() {}, domain.WrapError(domain.ErrInvalidArgument, "publication handler must not be nil")
	}
	if len(filter.Topics) == 0 {
		filter.Topics = []string{engine.TopicInboundPublication.Name()}
	}

	subCtx, cancel := context.WithCancel(context.Background())
	ch, err := c.backend.SubscribeEvents(subCtx, engine.SubscribeOptions{
		Filter: filter,
	})
	if err != nil {
		cancel()
		return func() {}, err
	}

	c.subMu.Lock()
	c.nextID++
	id := c.nextID
	c.cancels[id] = cancel
	c.subMu.Unlock()

	done := make(chan struct{})
	c.subWG.Add(1)
	go func() {
		defer c.subWG.Done()
		defer close(done)
		defer func() {
			c.subMu.Lock()
			delete(c.cancels, id)
			c.subMu.Unlock()
		}()
		for {
			select {
			case <-subCtx.Done():
				return
			case frame, ok := <-ch:
				if !ok {
					return
				}
				if frame.Event != nil && frame.Event.Publication != nil {
					fn(subCtx, *frame.Event.Publication, *frame.Event)
				}
			}
		}
	}()

	var once sync.Once
	stopFn := func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
	return stopFn, nil
}

// Close cancels all active OnMessage and OnPublication listeners, waits for
// them to drain, and closes the underlying Backend.
func (c *Client) Close(ctx context.Context) error {
	c.subMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(c.cancels))
	for _, fn := range c.cancels {
		cancels = append(cancels, fn)
	}
	c.cancels = make(map[uint64]context.CancelFunc)
	c.subMu.Unlock()

	for _, fn := range cancels {
		fn()
	}
	c.subWG.Wait()

	if c.backend != nil {
		return c.backend.Close(ctx)
	}
	return nil
}
