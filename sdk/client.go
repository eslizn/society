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

// WithOwnBackend controls whether Client.Close also closes the underlying Backend.
// Defaults to true.
func WithOwnBackend(own bool) Option {
	return func(c *Client) {
		c.ownBackend = own
	}
}

// SubscribeOption customizes SubscribeEvents streams.
type SubscribeOption func(*engine.SubscribeOptions)

// WithHeartbeatInterval sets the stream heartbeat interval.
func WithHeartbeatInterval(d time.Duration) SubscribeOption {
	return func(o *engine.SubscribeOptions) { o.HeartbeatInterval = d }
}

// WithIncludeBackfill requests historical event backfill even when cursor == 0.
func WithIncludeBackfill(include bool) SubscribeOption {
	return func(o *engine.SubscribeOptions) { o.IncludeBackfill = include }
}

// Client is the unified, pure in-process Society Go SDK entry point.
type Client struct {
	backend        Backend
	ownBackend     bool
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
		backend:      b,
		ownBackend:   true,
		closeTimeout: 15 * time.Second,
		cancels:      make(map[uint64]context.CancelFunc),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

func (c *Client) Backend() Backend            { return c.backend }
func (c *Client) Providers() *ProvidersClient { return &ProvidersClient{b: c.backend} }
func (c *Client) Accounts() *AccountsClient   { return &AccountsClient{b: c.backend} }

// Account verifies accountID exists and returns a live *AccountHandle whose 12
// domain sub-clients evaluate capabilities dynamically on every call.
func (c *Client) Account(ctx context.Context, accountID string) (*AccountHandle, error) {
	if _, err := c.backend.GetAccount(ctx, accountID); err != nil {
		return nil, err
	}
	return &AccountHandle{b: c.backend, accountID: accountID}, nil
}

func (c *Client) UploadBlobStream(ctx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, bool, error) {
	return c.backend.UploadBlobStream(ctx, meta, r)
}
func (c *Client) OpenBlob(ctx context.Context, sha256 string) (domain.ReadSeekCloser, domain.BlobMeta, error) {
	return c.backend.OpenBlob(ctx, sha256)
}
func (c *Client) GetBlobMeta(ctx context.Context, sha256 string) (domain.BlobMeta, error) {
	return c.backend.GetBlobMeta(ctx, sha256)
}
func (c *Client) CreateSignedURL(ctx context.Context, sha256 string, ttl time.Duration) (string, time.Time, error) {
	return c.backend.CreateSignedURL(ctx, sha256, ttl)
}

func (c *Client) SubscribeEvents(ctx context.Context, filter storage.EventFilter, cursor int64, opts ...SubscribeOption) (<-chan engine.EventFrame, error) {
	subOpts := engine.SubscribeOptions{Cursor: cursor, Filter: filter}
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

type MessageHandler func(ctx context.Context, msg domain.Message, env domain.EventEnvelope)

func (c *Client) OnMessage(filter storage.EventFilter, fn MessageHandler) (func(), error) {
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

type PublicationHandler func(ctx context.Context, pub domain.Publication, env domain.EventEnvelope)

func (c *Client) OnPublication(filter storage.EventFilter, fn PublicationHandler) (func(), error) {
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
			case f, ok := <-ch:
				if !ok {
					return
				}
				fn(ctx, f)
			}
		}
	}()
	return cancel, nil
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
	c.subMu.Lock()
	if c.closeDone == nil {
		c.closeDone = make(chan struct{})
		cancels := c.cancels
		c.cancels = nil
		go func() {
			defer close(c.closeDone)
			for _, cancel := range cancels {
				cancel()
			}
			c.subWG.Wait()
			if c.ownBackend {
				closeCtx, cancel := context.WithTimeout(context.Background(), c.closeTimeout)
				defer cancel()
				c.closeErr = c.backend.Close(closeCtx)
			}
		}()
	}
	done := c.closeDone
	c.subMu.Unlock()
	select {
	case <-done:
		return c.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
