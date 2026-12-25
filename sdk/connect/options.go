package connectsdk

import (
	"context"
	"crypto/tls"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	argoserr "github.com/argos-io/argos/core/errors"
	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/transport"
)

const defaultUploadChunkSize = 64 * 1024

type dialConfig struct {
	apiKey          string
	httpClient      *http.Client
	tlsConfig       *tls.Config
	timeout         time.Duration
	headers         map[string]string
	forceH2C        bool
	uploadChunkSize int
}

// Option customizes connectsdk.Dial.
type Option func(*dialConfig)

// WithAPIKey configures Bearer API key authentication sent on every unary and
// streaming ConnectRPC call.
func WithAPIKey(key string) Option {
	return func(c *dialConfig) {
		c.apiKey = strings.TrimSpace(key)
	}
}

// WithHTTPClient supplies a custom *http.Client (for custom RoundTrippers,
// mTLS, or test transports) used to carry Argos ConnectRPC ByteStreams.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *dialConfig) {
		c.httpClient = hc
	}
}

// WithTLSConfig configures TLS when using the default Argos httptransport.
func WithTLSConfig(cfg *tls.Config) Option {
	return func(c *dialConfig) {
		c.tlsConfig = cfg
	}
}

// WithTimeout sets a default per-call timeout applied to unary RPCs when the
// caller's context does not already carry a deadline. Long-lived streaming
// calls (SubscribeEvents, WatchAuth) are not bounded by this timeout.
func WithTimeout(d time.Duration) Option {
	return func(c *dialConfig) {
		if d > 0 {
			c.timeout = d
		}
	}
}

// WithHeaders attaches static headers to every outbound ConnectRPC call.
func WithHeaders(headers map[string]string) Option {
	return func(c *dialConfig) {
		if len(headers) == 0 {
			return
		}
		if c.headers == nil {
			c.headers = make(map[string]string, len(headers))
		}
		maps.Copy(c.headers, headers)
	}
}

// WithForceH2C forces cleartext HTTP/2 (h2c) for streaming requests on HTTP
// endpoints.
func WithForceH2C(force bool) Option {
	return func(c *dialConfig) {
		c.forceH2C = force
	}
}

// WithUploadChunkSize configures the streaming chunk size for UploadBlob.
func WithUploadChunkSize(n int) Option {
	return func(c *dialConfig) {
		if n > 0 {
			c.uploadChunkSize = n
		}
	}
}

// customHTTPClientTransport adapts a user-provided *http.Client to Argos's
// transport.ClientTransport ByteStream contract without touching environment
// variables or third-party RPC libraries.
type customHTTPClientTransport struct {
	hc     *http.Client
	scheme string
}

var _ transport.ClientTransport = (*customHTTPClientTransport)(nil)

func (t *customHTTPClientTransport) IsSingleSession() bool { return false }

func (t *customHTTPClientTransport) OpenPacketStream(context.Context, transport.Target, transport.StreamHead) (transport.PacketStream, error) {
	return nil, argoserr.New(argoserr.CodeUnimplemented, "customHTTPClientTransport is a ByteStream transport")
}

func (t *customHTTPClientTransport) Close(context.Context) error {
	if tr, ok := t.hc.Transport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
	return nil
}

func (t *customHTTPClientTransport) OpenByteStream(ctx context.Context, target transport.Target, head transport.StreamHead) (transport.ByteStream, error) {
	scheme := t.scheme
	if scheme == "" {
		scheme = "http"
	}
	if head.Scheme == "https" {
		scheme = "https"
	}
	path := head.Path
	if path == "" {
		path = "/"
	} else if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := &url.URL{
		Scheme: scheme,
		Host:   target.Address,
		Path:   path,
	}
	if len(head.Query) > 0 {
		u.RawQuery = url.Values(head.Query).Encode()
	}
	method := strings.ToUpper(head.Method)
	if method == "" {
		method = http.MethodPost
	}
	noBody := method == http.MethodGet || method == http.MethodHead || head.Attrs["http.no_body"] == "true"

	var (
		pr      *io.PipeReader
		pw      *io.PipeWriter
		reqBody io.Reader
	)
	if !noBody {
		pr, pw = io.Pipe()
		reqBody = pr
	}

	reqCtx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(reqCtx, method, u.String(), reqBody)
	if err != nil {
		cancel()
		if pw != nil {
			_ = pw.Close()
		}
		return nil, argoserr.Wrap(argoserr.CodeInvalidArgument, "construct HTTP request", err)
	}
	for k, vals := range head.Headers {
		lk := strings.ToLower(k)
		if lk == "host" || lk == ":authority" {
			if len(vals) > 0 && vals[0] != "" {
				req.Host = vals[0]
			}
			continue
		}
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}

	bs := &customHTTPByteStream{
		ctx:       ctx,
		cancel:    cancel,
		pw:        pw,
		pr:        pr,
		respReady: make(chan struct{}),
	}
	bs.reader.bs = bs

	go func() {
		resp, doErr := t.hc.Do(req)
		if doErr != nil && pr != nil {
			_ = pr.CloseWithError(argoserr.Wrap(argoserr.CodeUnavailable, "HTTP request failed", doErr))
		}
		bs.mu.Lock()
		bs.resp = resp
		bs.doErr = doErr
		if resp != nil {
			hdrs := make(message.Metadata, len(resp.Header))
			for k, vals := range resp.Header {
				hdrs[strings.ToLower(k)] = append([]string(nil), vals...)
			}
			bs.respHead = transport.StreamHead{
				Scheme:  scheme,
				Method:  method,
				Path:    path,
				Headers: hdrs,
				Attrs: map[string]string{
					"http.status": strconv.Itoa(resp.StatusCode),
					"proto":       resp.Proto,
				},
			}
		}
		bs.mu.Unlock()
		close(bs.respReady)
	}()

	return bs, nil
}

type customHTTPByteStream struct {
	ctx       context.Context
	cancel    context.CancelFunc
	pw        *io.PipeWriter
	pr        *io.PipeReader
	respReady chan struct{}
	reader    lazyCustomRespReader

	mu       sync.Mutex
	resp     *http.Response
	doErr    error
	respHead transport.StreamHead
	closed   bool
}

type lazyCustomRespReader struct {
	bs *customHTTPByteStream
}

func (r *lazyCustomRespReader) Read(p []byte) (int, error) {
	<-r.bs.respReady
	r.bs.mu.Lock()
	resp := r.bs.resp
	doErr := r.bs.doErr
	r.bs.mu.Unlock()
	if doErr != nil {
		return 0, argoserr.Wrap(argoserr.CodeUnavailable, "HTTP request failed", doErr)
	}
	if resp == nil || resp.Body == nil {
		return 0, io.EOF
	}
	return resp.Body.Read(p)
}

func (s *customHTTPByteStream) Context() context.Context                              { return s.ctx }
func (s *customHTTPByteStream) WriteHead(context.Context, transport.StreamHead) error { return nil }
func (s *customHTTPByteStream) Reader() io.Reader                                     { return &s.reader }
func (s *customHTTPByteStream) Flush() error                                          { return nil }
func (s *customHTTPByteStream) WriteTrailers(message.Metadata) error                  { return nil }

func (s *customHTTPByteStream) Writer() io.Writer {
	if s.pw == nil {
		return io.Discard
	}
	return s.pw
}

func (s *customHTTPByteStream) Head() transport.StreamHead {
	<-s.respReady
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.respHead.Clone()
}

func (s *customHTTPByteStream) Trailers() message.Metadata {
	<-s.respReady
	s.mu.Lock()
	resp := s.resp
	s.mu.Unlock()
	if resp == nil || len(resp.Trailer) == 0 {
		return nil
	}
	out := make(message.Metadata, len(resp.Trailer))
	for k, vals := range resp.Trailer {
		out[strings.ToLower(k)] = append([]string(nil), vals...)
	}
	return out
}

func (s *customHTTPByteStream) CloseWrite() error {
	if s.pw != nil {
		return s.pw.Close()
	}
	return nil
}

func (s *customHTTPByteStream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	if s.pw != nil {
		_ = s.pw.CloseWithError(argoserr.New(argoserr.CodeCanceled, "stream closed"))
	}
	select {
	case <-s.respReady:
	default:
		s.cancel()
		<-s.respReady
	}
	s.mu.Lock()
	resp := s.resp
	s.mu.Unlock()
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	s.cancel()
	return nil
}
