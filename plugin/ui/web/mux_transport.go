package web

import (
	"context"
	"crypto/tls"
	stderrors "errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/argos-io/argos/core/errors"
	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/security"
	"github.com/argos-io/argos/core/transport"
)

// MuxOptions configures the 3-way MuxServerTransport sharing one TCP listener
// across (1) the embedded Web SDUI console, (2) dynamic webhooks & HMAC-signed
// media downloads (bypassing internal API auth), and (3) Argos protocols
// (ConnectRPC / gRPC / HTTP-JSON / MCP).
type MuxOptions struct {
	TLSConfig            *tls.Config
	WebHandler           http.Handler
	IsWebPath            func(path string) bool
	WebhookHandler       http.Handler
	WebhookPrefix        string // defaults to "/webhooks"
	SignedMediaHandler   http.Handler
	SignedMediaPrefix    string // defaults to "/media/signed/"
	ExternalAPIEnabledFn func() bool
	MCPEnabledFn         func() bool
}

// MuxServerTransport shares one TCP listener (H1/H2/h2c) across 3 clean planes:
//  1. Web UI (/ , /providers, /accounts, /activity, /plugins, /settings, /p/*, /ui/*, /assets/*, /healthz, /favicon.ico, /auth/*)
//  2. Dynamic Webhooks (/webhooks/{provider}/{account}) & Signed Media (/media/signed/{token})
//  3. Argos Protocols (/society.v1.*/*, /mcp, etc.)
type MuxServerTransport struct {
	listener           net.Listener
	tlsConfig          *tls.Config
	enableH1           bool
	enableH2           bool
	enableH2C          bool
	web                http.Handler
	isWebPath          func(path string) bool
	webhookHandler     http.Handler
	webhookPrefix      string
	signedMediaHandler http.Handler
	signedMediaPrefix  string

	mu                   sync.Mutex
	externalAPIEnabledFn func() bool
	mcpEnabledFn         func() bool
	srv                  *http.Server
	cancelBase           context.CancelFunc
	acceptingStopped     bool
	closed               bool
}

// SetExternalAPIEnabledFunc configures a live predicate controlling whether Argos RPC/API endpoints accept requests.
func (m *MuxServerTransport) SetExternalAPIEnabledFunc(fn func() bool) {
	m.mu.Lock()
	m.externalAPIEnabledFn = fn
	m.mu.Unlock()
}

// SetMCPEnabledFunc configures a live predicate controlling whether /mcp accepts requests.
func (m *MuxServerTransport) SetMCPEnabledFunc(fn func() bool) {
	m.mu.Lock()
	m.mcpEnabledFn = fn
	m.mu.Unlock()
}

// ListenMux binds a single TCP listener shared by Web UI, dynamic webhooks/media, and Argos protocols.
func ListenMux(addr string, opts MuxOptions) (*MuxServerTransport, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, errors.Wrap(errors.CodeUnavailable, "failed to listen mux HTTP address", err)
	}
	return NewMuxTransport(ln, opts), nil
}

// NewMuxTransport wraps an existing net.Listener as a 3-way MuxServerTransport.
func NewMuxTransport(ln net.Listener, opts MuxOptions) *MuxServerTransport {
	whPrefix := strings.TrimRight(strings.TrimSpace(opts.WebhookPrefix), "/")
	if whPrefix == "" {
		whPrefix = "/webhooks"
	}
	smPrefix := strings.TrimSpace(opts.SignedMediaPrefix)
	if smPrefix == "" {
		smPrefix = "/media/signed/"
	}
	if !strings.HasSuffix(smPrefix, "/") {
		smPrefix += "/"
	}
	return &MuxServerTransport{
		listener:             ln,
		tlsConfig:            opts.TLSConfig,
		enableH1:             true,
		enableH2:             true,
		enableH2C:            true,
		web:                  opts.WebHandler,
		isWebPath:            opts.IsWebPath,
		webhookHandler:       opts.WebhookHandler,
		webhookPrefix:        whPrefix,
		signedMediaHandler:   opts.SignedMediaHandler,
		signedMediaPrefix:    smPrefix,
		externalAPIEnabledFn: opts.ExternalAPIEnabledFn,
		mcpEnabledFn:         opts.MCPEnabledFn,
	}
}

// Addr returns the bound listen address.
func (m *MuxServerTransport) Addr() string {
	m.mu.Lock()
	ln := m.listener
	m.mu.Unlock()
	if ln == nil {
		return ""
	}
	return ln.Addr().String()
}

// Handler builds the 3-way http.Handler delegating non-Web/non-Webhook/non-Media
// streams to onStream (Argos Negotiator). Useful for both Serve and unit tests.
func (m *MuxServerTransport) Handler(onStream func(ctx context.Context, bs transport.ByteStream)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path

		// Plane 2A: Dynamic Scope-bound Webhooks (/webhooks/{provider}/{account}) — bypasses Web OAuth & API auth.
		if m.webhookHandler != nil && (path == m.webhookPrefix || strings.HasPrefix(path, m.webhookPrefix+"/")) {
			m.webhookHandler.ServeHTTP(w, r)
			return
		}

		// Plane 2B: HMAC-signed temporary media downloads (/media/signed/{token}) — bypasses Web OAuth & API auth.
		if m.signedMediaHandler != nil && strings.HasPrefix(path, m.signedMediaPrefix) {
			m.signedMediaHandler.ServeHTTP(w, r)
			return
		}

		// Plane 1: Embedded Web SDUI console & static assets & OAuth web routes.
		if m.web != nil && m.isWebPath != nil && m.isWebPath(path) {
			m.web.ServeHTTP(w, r)
			return
		}

		// Plane 3: Argos Protocols (ConnectRPC / gRPC / HTTP-JSON / MCP).
		m.mu.Lock()
		apiFn := m.externalAPIEnabledFn
		mcpFn := m.mcpEnabledFn
		m.mu.Unlock()

		isMCP := path == "/mcp" || strings.HasPrefix(path, "/mcp/")
		if isMCP {
			if mcpFn != nil && !mcpFn() {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":-32000,"message":"MCP server is disabled"}}`))
				return
			}
		} else if apiFn != nil && !apiFn() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"permission_denied","message":"external API is disabled"}`))
			return
		}

		if onStream == nil {
			http.NotFound(w, r)
			return
		}

		rc := http.NewResponseController(w)
		_ = rc.EnableFullDuplex()
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		} else if r.ProtoMajor == 2 {
			scheme = "h2c"
		}
		headers := fromHTTPHeader(r.Header)
		if r.Host != "" && headers.Get("host") == "" {
			headers.Set("host", r.Host)
		}
		inHead := transport.StreamHead{
			Scheme:  scheme,
			Method:  r.Method,
			Path:    r.URL.Path,
			Query:   r.URL.Query(),
			Headers: headers,
			Attrs: map[string]string{
				"remote_addr": r.RemoteAddr,
				"local_addr":  m.Addr(),
				"proto":       r.Proto,
			},
		}
		reqCtx := r.Context()
		if r.TLS != nil && len(r.TLS.VerifiedChains) > 0 && len(r.TLS.VerifiedChains[0]) > 0 {
			reqCtx = security.WithPeerCert(reqCtx, r.TLS.VerifiedChains[0][0])
		}
		bs := &muxByteStream{
			ctx:    reqCtx,
			w:      w,
			r:      r,
			rc:     rc,
			body:   eofTrackingReader{r: r.Body},
			inHead: inHead,
			inTrl:  fromHTTPHeader(r.Trailer),
		}
		onStream(reqCtx, bs)
		_ = bs.Close()
	})
}

// Serve runs the multiplexed net/http server until ctx cancellation or Close.
func (m *MuxServerTransport) Serve(ctx context.Context, onStream func(ctx context.Context, bs transport.ByteStream)) error {
	m.mu.Lock()
	ln := m.listener
	tlsCfg := m.tlsConfig
	m.mu.Unlock()
	if ln == nil {
		return errors.New(errors.CodeFailedPrecondition, "mux ServerTransport listener is nil")
	}

	var p http.Protocols
	p.SetHTTP1(m.enableH1)
	p.SetHTTP2(m.enableH2)
	if tlsCfg == nil {
		p.SetUnencryptedHTTP2(m.enableH2C)
	}

	baseCtx, cancelBase := context.WithCancel(context.WithoutCancel(ctx))
	srv := &http.Server{
		Handler:           m.Handler(onStream),
		Protocols:         &p,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
	}

	m.mu.Lock()
	if m.closed || m.acceptingStopped {
		m.mu.Unlock()
		cancelBase()
		return nil
	}
	m.srv = srv
	m.cancelBase = cancelBase
	m.mu.Unlock()

	stopWatch := context.AfterFunc(ctx, m.forceStop)
	defer stopWatch()

	err := srv.Serve(ln)
	m.mu.Lock()
	stopped := m.closed || m.acceptingStopped
	m.mu.Unlock()
	if stopped || stderrors.Is(err, http.ErrServerClosed) || stderrors.Is(err, net.ErrClosed) || ctx.Err() != nil {
		return nil
	}
	return errors.Wrap(errors.CodeUnavailable, "mux HTTP server terminated", err)
}

func (m *MuxServerTransport) ServePackets(context.Context, func(context.Context, transport.PacketStream)) error {
	return errors.New(errors.CodeUnimplemented, "MuxServerTransport is a ByteStream transport")
}

func (m *MuxServerTransport) StopAccept(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.acceptingStopped = true
	if m.listener != nil {
		if err := m.listener.Close(); err != nil && !stderrors.Is(err, net.ErrClosed) {
			return errors.Wrap(errors.CodeInternal, "failed to stop mux listener", err)
		}
	}
	return nil
}

func (m *MuxServerTransport) Close(ctx context.Context) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	srv := m.srv
	cancelBase := m.cancelBase
	ln := m.listener
	m.mu.Unlock()

	if srv == nil {
		if ln != nil {
			_ = ln.Close()
		}
		return nil
	}
	if err := srv.Shutdown(ctx); err != nil && !stderrors.Is(err, net.ErrClosed) {
		m.forceStop()
		return errors.From(err)
	}
	if cancelBase != nil {
		cancelBase()
	}
	return nil
}

func (m *MuxServerTransport) forceStop() {
	m.mu.Lock()
	m.closed = true
	srv := m.srv
	cancelBase := m.cancelBase
	ln := m.listener
	m.mu.Unlock()
	if cancelBase != nil {
		cancelBase()
	}
	if srv != nil {
		_ = srv.Close()
		return
	}
	if ln != nil {
		_ = ln.Close()
	}
}

func fromHTTPHeader(h http.Header) message.Metadata {
	if len(h) == 0 {
		return nil
	}
	out := make(message.Metadata, len(h))
	for k, vals := range h {
		lk := strings.ToLower(k)
		cp := make([]string, len(vals))
		copy(cp, vals)
		out[lk] = cp
	}
	return out
}

type eofTrackingReader struct {
	r      io.Reader
	sawEOF atomic.Bool
}

func (e *eofTrackingReader) Read(p []byte) (int, error) {
	if e.r == nil {
		e.sawEOF.Store(true)
		return 0, io.EOF
	}
	n, err := e.r.Read(p)
	if stderrors.Is(err, io.EOF) {
		e.sawEOF.Store(true)
	}
	return n, err
}

type muxByteStream struct {
	ctx         context.Context
	w           http.ResponseWriter
	r           *http.Request
	rc          *http.ResponseController
	body        eofTrackingReader
	inHead      transport.StreamHead
	inTrl       message.Metadata
	mu          sync.Mutex
	headWritten bool
}

func (s *muxByteStream) Context() context.Context   { return s.ctx }
func (s *muxByteStream) Head() transport.StreamHead { return s.inHead.Clone() }
func (s *muxByteStream) Reader() io.Reader          { return &s.body }
func (s *muxByteStream) Writer() io.Writer          { return s }

func (s *muxByteStream) WriteHead(_ context.Context, head transport.StreamHead) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.headWritten {
		return nil
	}
	s.headWritten = true
	hdr := s.w.Header()
	for k, vals := range head.Headers {
		for _, v := range vals {
			hdr.Add(k, v)
		}
	}
	status := http.StatusOK
	rawStatus := head.Attrs["http.status"]
	if rawStatus == "" {
		rawStatus = head.Attrs["status"]
	}
	if rawStatus != "" {
		code := 0
		for i := 0; i < len(rawStatus); i++ {
			c := rawStatus[i]
			if c < '0' || c > '9' {
				code = 0
				break
			}
			code = code*10 + int(c-'0')
		}
		if code >= 100 && code <= 599 {
			status = code
		}
	}
	s.w.WriteHeader(status)
	return nil
}

func (s *muxByteStream) Write(p []byte) (int, error) {
	_ = s.WriteHead(s.ctx, transport.StreamHead{})
	return s.w.Write(p)
}

func (s *muxByteStream) Flush() error { return s.rc.Flush() }

func (s *muxByteStream) Trailers() message.Metadata {
	if s.body.sawEOF.Load() && len(s.r.Trailer) > 0 {
		return fromHTTPHeader(s.r.Trailer)
	}
	return s.inTrl.Clone()
}

func (s *muxByteStream) WriteTrailers(trailers message.Metadata) error {
	s.mu.Lock()
	hdr := s.w.Header()
	for k, vals := range trailers {
		key := http.TrailerPrefix + k
		hdr[key] = append(hdr[key], vals...)
	}
	if !s.headWritten {
		s.headWritten = true
		s.w.WriteHeader(http.StatusOK)
	}
	s.mu.Unlock()
	return s.rc.Flush()
}

func (s *muxByteStream) CloseWrite() error { return s.Flush() }

// Close unblocks any unread request body reader when EOF has not been observed.
func (s *muxByteStream) Close() error {
	if !s.body.sawEOF.Load() && s.rc != nil {
		_ = s.rc.SetReadDeadline(time.Now())
	}
	return nil
}
