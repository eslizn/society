package bridgews

import (
	"context"
	"maps"
	"strings"

	"github.com/argos-io/argos/core/client"
	"github.com/argos-io/argos/core/contract"
	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/pipeline"
	"github.com/argos-io/argos/core/server"
	protocodec "github.com/argos-io/argos/plugin/codec/proto"
	"github.com/argos-io/argos/plugin/transport/ws"
	"github.com/eslizn/society/core/domain"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
)

const (
	// TunnelService is the service name for the optional full-duplex Connect WebSocket bridge tunnel.
	TunnelService = "society.v1.BridgeService"
	// TunnelMethod is the bidi-stream method name for the optional Connect WebSocket bridge tunnel.
	TunnelMethod = "Tunnel"
)

// DefaultSubprotocols lists the Connect WebSocket (RFC 008) subprotocols
// advertised by default (binary Protobuf preferred, ProtoJSON supported).
var DefaultSubprotocols = []string{
	ws.SubprotocolProto,
	ws.SubprotocolJSON,
}

// NewConnectProtocol constructs an Argos RFC 008 Connect WebSocket protocol
// pre-wired with protocodec.NewRegistry() so both connectrpc.1+proto and
// connectrpc.1+json serialize Society v1 Protobuf messages natively.
func NewConnectProtocol(opts ...ws.ConnectOption) *ws.ConnectProtocol {
	all := make([]ws.ConnectOption, 0, len(opts)+1)
	all = append(all, ws.WithConnectRegistry(protocodec.NewRegistry()))
	all = append(all, opts...)
	return ws.NewConnectProtocol(all...)
}

// Listen starts a WebSocket RFC 6455 ServerTransport configured for Connect
// WebSocket (RFC 008) subprotocols. Caller opts override defaults.
func Listen(addr string, opts ...ws.ServerOption) (*ws.ServerTransport, error) {
	if strings.TrimSpace(addr) == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "websocket listen address must not be empty")
	}
	all := make([]ws.ServerOption, 0, len(opts)+1)
	all = append(all, ws.WithSubprotocols(DefaultSubprotocols...))
	all = append(all, opts...)
	return ws.Listen(addr, all...)
}

// ServerOptions opens a WebSocket listener at addr and returns ready-to-mount
// Argos server.Options (WithTransports + WithProtocols) alongside the created
// *ws.ServerTransport so operators can mount optional full-duplex RFC 008 WS
// alongside the default HTTP ConnectRPC ServerStream+Unary Bridge on the same
// *server.Server.
func ServerOptions(addr string, serverOpts []ws.ServerOption, protoOpts ...ws.ConnectOption) ([]server.Option, *ws.ServerTransport, error) {
	tr, err := Listen(addr, serverOpts...)
	if err != nil {
		return nil, nil, err
	}
	opts := []server.Option{
		server.WithTransports(tr),
		server.WithProtocols(NewConnectProtocol(protoOpts...)),
	}
	return opts, tr, nil
}

// TunnelOperationSpec returns the Argos BidiStream OperationSpec for optional
// full-duplex Connect WebSocket (RFC 008) command/result streaming carrying
// societyv1.BridgeCommand and societyv1.ReportResultRequest protobuf messages.
func TunnelOperationSpec() *contract.OperationSpec {
	return &contract.OperationSpec{
		Operation: &contract.Operation{
			Service:     TunnelService,
			Name:        TunnelMethod,
			Description: "Optional full-duplex Connect WebSocket (RFC 008) bidirectional bridge tunnel.",
			Pattern:     contract.PatternBidiStream,
		},
		NewRequest:  func() any { return new(societyv1.ReportResultRequest) },
		NewResponse: func() any { return new(societyv1.WatchCommandsResponse) },
	}
}

// RegisterTunnel mounts the optional full-duplex RFC 008 BidiStream tunnel
// handler onto srv alongside the default HTTP BridgeService.
func RegisterTunnel(srv *server.Server, handler pipeline.StreamHandler) error {
	if srv == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "argos server must not be nil")
	}
	if handler == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "tunnel stream handler must not be nil")
	}
	return srv.RegisterStream(TunnelOperationSpec(), handler)
}

type dialConfig struct {
	codecName  string
	headers    map[string]string
	clientOpts []ws.ClientOption
	protoOpts  []ws.ConnectOption
	contracts  contract.OperationLookup
}

// DialOption customizes a Connect WebSocket client created via Dial.
type DialOption func(*dialConfig)

// WithCodec selects the outbound Connect WebSocket serializer ("proto" or "json").
func WithCodec(name string) DialOption {
	return func(c *dialConfig) {
		c.codecName = strings.ToLower(strings.TrimSpace(name))
	}
}

// WithHeaders attaches static headers (e.g. Authorization) to every Connect
// WebSocket stream opened by Client.
func WithHeaders(headers map[string]string) DialOption {
	return func(c *dialConfig) {
		if len(headers) > 0 {
			c.headers = maps.Clone(headers)
		}
	}
}

// WithClientOptions appends low-level argos ws.ClientOptions (TLS, limits, http.Client).
func WithClientOptions(opts ...ws.ClientOption) DialOption {
	return func(c *dialConfig) {
		c.clientOpts = append(c.clientOpts, opts...)
	}
}

// WithConnectOptions appends argos ws.ConnectOptions to the client protocol.
func WithConnectOptions(opts ...ws.ConnectOption) DialOption {
	return func(c *dialConfig) {
		c.protoOpts = append(c.protoOpts, opts...)
	}
}

// WithContracts sets an optional contract.OperationLookup for custom stream specs.
func WithContracts(lookup contract.OperationLookup) DialOption {
	return func(c *dialConfig) {
		c.contracts = lookup
	}
}

// Client wraps an Argos client configured for Connect WebSocket (RFC 008)
// client-streaming and full-duplex bidirectional streaming.
type Client struct {
	transport *ws.ClientTransport
	protocol  *ws.ConnectProtocol
	argosCli  *client.Client
}

// Dial creates a Connect WebSocket (RFC 008) client targeting endpoint
// (e.g. "127.0.0.1:8081" or "ws://127.0.0.1:8081").
func Dial(endpoint string, opts ...DialOption) (*Client, error) {
	if strings.TrimSpace(endpoint) == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "websocket endpoint must not be empty")
	}
	cfg := dialConfig{
		codecName: "proto",
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	target := strings.TrimPrefix(strings.TrimPrefix(endpoint, "ws://"), "wss://")
	target = strings.TrimPrefix(strings.TrimPrefix(target, "http://"), "https://")
	target = strings.TrimRight(target, "/")

	protoOpts := make([]ws.ConnectOption, 0, len(cfg.protoOpts)+1)
	if cfg.codecName != "" {
		protoOpts = append(protoOpts, ws.WithConnectCodecName(cfg.codecName))
	}
	protoOpts = append(protoOpts, cfg.protoOpts...)

	ct := ws.NewClientTransport(cfg.clientOpts...)
	proto := NewConnectProtocol(protoOpts...)

	reg := cfg.contracts
	if reg == nil {
		r := contract.NewRegistry()
		_ = r.Register(TunnelOperationSpec())
		reg = r
	}

	cOpts := []client.Option{
		client.WithTarget(target),
		client.WithTransport(ct),
		client.WithProtocol(proto),
		client.WithContracts(reg),
	}
	if len(cfg.headers) > 0 {
		hdrs := maps.Clone(cfg.headers)
		cOpts = append(cOpts, client.WithLogicalInterceptors(pipeline.FuncInterceptor{
			Unary: func(next pipeline.Handler) pipeline.Handler {
				return func(ctx context.Context, req *message.Envelope) (*message.Envelope, error) {
					req.Meta = message.EnsureMetadata(req.Meta)
					for k, v := range hdrs {
						req.Meta.Set(k, v)
					}
					return next(ctx, req)
				}
			},
			Stream: func(next pipeline.StreamHandler) pipeline.StreamHandler {
				return func(ctx context.Context, s pipeline.Stream) error {
					for k, v := range hdrs {
						s.Meta().Set(k, v)
					}
					return next(ctx, s)
				}
			},
		}))
	}

	cli := client.New(cOpts...)
	return &Client{
		transport: ct,
		protocol:  proto,
		argosCli:  cli,
	}, nil
}

// OpenTunnel opens a full-duplex Connect WebSocket (RFC 008) BidiStream to
// society.v1.BridgeService/Tunnel.
func (c *Client) OpenTunnel(ctx context.Context, meta message.Metadata, opts ...client.CallOption) (pipeline.Stream, error) {
	allOpts := append([]client.CallOption(nil), opts...)
	allOpts = append(allOpts, client.WithStreamSpec(TunnelOperationSpec()))
	return c.argosCli.OpenStream(ctx, TunnelService, TunnelMethod, meta, allOpts...)
}

// OpenStream opens any RFC 008 ClientStream or BidiStream procedure over Connect WebSocket.
func (c *Client) OpenStream(ctx context.Context, service, method string, meta message.Metadata, opts ...client.CallOption) (pipeline.Stream, error) {
	return c.argosCli.OpenStream(ctx, service, method, meta, opts...)
}

// Transport returns the underlying ws.ClientTransport.
func (c *Client) Transport() *ws.ClientTransport { return c.transport }

// Protocol returns the configured Connect WebSocket protocol.
func (c *Client) Protocol() *ws.ConnectProtocol { return c.protocol }

// ArgosClient returns the underlying Argos *client.Client.
func (c *Client) ArgosClient() *client.Client { return c.argosCli }

// Close shuts down the underlying Argos client and WebSocket transport.
func (c *Client) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var firstErr error
	if c.argosCli != nil {
		firstErr = c.argosCli.Close(ctx)
	}
	if c.transport != nil {
		if err := c.transport.Close(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
