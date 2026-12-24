package bridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/argos-io/argos/core/client"
	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/pipeline"
	"github.com/argos-io/argos/core/protocol"
	"github.com/argos-io/argos/core/transport"
	protocodec "github.com/argos-io/argos/plugin/codec/proto"
	httptransport "github.com/argos-io/argos/plugin/transport/http"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
	connectrpc "github.com/eslizn/society/plugin/rpc/connect"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Command represents one BridgeCommand delivered to a remote worker over
// BridgeService.WatchCommands.
type Command struct {
	CommandID      string
	AccountID      string
	ProviderID     string
	Method         string
	PayloadJSON    string
	IdempotencyKey string
	Timeout        time.Duration
	Metadata       map[string]string
}

// CommandHandler executes one dispatched bridge method and returns its JSON result.
type CommandHandler func(ctx context.Context, cmd Command) (resultJSON string, err error)

// WorkerConfig configures a Go Remote Bridge WorkerClient.
type WorkerConfig struct {
	// Endpoint is the host:port or URL of the Society BridgeService endpoint.
	Endpoint string
	NodeID   string
	Name     string
	Version  string
	Labels   map[string]string
	Headers  map[string]string
	Extras   domain.Extras

	// Providers lists the platform descriptors hosted by this worker.
	Providers []provider.ProviderDescriptor

	// HeartbeatInterval overrides the server-advertised heartbeat cadence when > 0.
	HeartbeatInterval time.Duration
	// WatchHeartbeatInterval overrides the WatchCommands stream keepalive interval when > 0.
	WatchHeartbeatInterval time.Duration
	// MaxInflight hints the maximum concurrent command executions on this worker.
	MaxInflight int32

	// Optional transport and protocol overrides (e.g. plugin/bridge/ws Connect WebSocket).
	// When nil, defaults to httptransport.NewClientTransport() + protocodec.NewConnectProtocol().
	Transport transport.ClientTransport
	Protocol  protocol.Protocol

	// OnReady is optionally invoked once WatchCommands receives its initial
	// ready/heartbeat frame from the hub.
	OnReady func()
	// OnControlFrame is optionally invoked whenever a ControlFrame arrives on WatchCommands.
	OnControlFrame func(frame *societyv1.ControlFrame)
}

// WorkerClient connects to a Society hub over Argos ConnectRPC (or optional
// Connect WebSocket), registers hosted platforms, watches dispatched commands,
// executes handlers, reports results, sends periodic heartbeats, and pushes
// inbound domain events.
type WorkerClient struct {
	cfg       WorkerConfig
	argosCli  *client.Client
	bridgeCli *societyv1.BridgeServiceClient

	mu       sync.RWMutex
	handlers map[string]CommandHandler

	heartbeatsRecv atomic.Int64
	readyOnce      sync.Once
	readyCh        chan struct{}
}

// NewWorkerClient constructs a WorkerClient connected to cfg.Endpoint.
func NewWorkerClient(cfg WorkerConfig) (*WorkerClient, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "worker endpoint must not be empty")
	}
	if strings.TrimSpace(cfg.NodeID) == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "worker node_id must not be empty")
	}

	tr := cfg.Transport
	if tr == nil {
		tr = httptransport.NewClientTransport()
	}
	proto := cfg.Protocol
	if proto == nil {
		proto = protocodec.NewConnectProtocol()
	}

	target := strings.TrimPrefix(strings.TrimPrefix(cfg.Endpoint, "http://"), "https://")
	target = strings.TrimPrefix(strings.TrimPrefix(target, "ws://"), "wss://")
	target = strings.TrimRight(target, "/")

	opts := []client.Option{
		client.WithTarget(target),
		client.WithTransport(tr),
		client.WithProtocol(proto),
	}
	if len(cfg.Headers) > 0 {
		hdrs := maps.Clone(cfg.Headers)
		opts = append(opts, client.WithLogicalInterceptors(pipeline.FuncInterceptor{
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

	cli := client.New(opts...)
	w := &WorkerClient{
		cfg:       cfg,
		argosCli:  cli,
		bridgeCli: societyv1.NewBridgeServiceClient(cli),
		handlers:  make(map[string]CommandHandler),
		readyCh:   make(chan struct{}),
	}
	// Provide sensible default no-op handlers for account lifecycle hooks so
	// minimal workers only need to register their feature handlers.
	w.handlers["account.start"] = func(_ context.Context, _ Command) (string, error) { return `{}`, nil }
	w.handlers["account.stop"] = func(_ context.Context, _ Command) (string, error) { return `{}`, nil }
	return w, nil
}

// Handle registers a handler for dispatched bridge method (e.g. "messaging.send").
func (w *WorkerClient) Handle(method string, fn CommandHandler) {
	w.mu.Lock()
	if fn == nil {
		delete(w.handlers, method)
	} else {
		w.handlers[method] = fn
	}
	w.mu.Unlock()
}

// Ready returns a channel closed as soon as the worker's WatchCommands stream
// has received its initial readiness control frame from the hub.
func (w *WorkerClient) Ready() <-chan struct{} {
	return w.readyCh
}

// HeartbeatsReceived returns the number of heartbeat ControlFrames observed on WatchCommands.
func (w *WorkerClient) HeartbeatsReceived() int64 {
	return w.heartbeatsRecv.Load()
}

// BridgeClient exposes the underlying generated BridgeServiceClient for advanced calls.
func (w *WorkerClient) BridgeClient() *societyv1.BridgeServiceClient {
	return w.bridgeCli
}

// Register announces this worker node and its hosted providers to the hub.
func (w *WorkerClient) Register(ctx context.Context) (*societyv1.RegisterNodeResponse, error) {
	provs := make([]*societyv1.ProviderInfo, 0, len(w.cfg.Providers))
	for _, d := range w.cfg.Providers {
		d.NodeID = w.cfg.NodeID
		d.Remote = true
		provs = append(provs, providerDescriptorToProto(d))
	}
	return w.bridgeCli.RegisterNode(ctx, &societyv1.RegisterNodeRequest{
		NodeId:    w.cfg.NodeID,
		Name:      w.cfg.Name,
		Version:   w.cfg.Version,
		Providers: provs,
		Labels:    maps.Clone(w.cfg.Labels),
		Extras:    extrasToStructPB(w.cfg.Extras),
	})
}

// SendHeartbeat sends a unary Heartbeat refresh to the hub.
func (w *WorkerClient) SendHeartbeat(
	ctx context.Context,
	status domain.BridgeNodeStatus,
	accountStatuses map[string]domain.AccountStatus,
) (*societyv1.HeartbeatResponse, error) {
	if status == domain.BridgeNodeStatusUnspecified {
		status = domain.BridgeNodeStatusOnline
	}
	pbStatuses := make(map[string]societyv1.AccountStatus, len(accountStatuses))
	activeIDs := make([]string, 0, len(accountStatuses))
	for id, st := range accountStatuses {
		pbStatuses[id] = accountStatusToProto(st)
		if st == domain.AccountStatusOnline {
			activeIDs = append(activeIDs, id)
		}
	}
	slices.Sort(activeIDs)
	return w.bridgeCli.Heartbeat(ctx, &societyv1.HeartbeatRequest{
		NodeId:           w.cfg.NodeID,
		Status:           bridgeNodeStatusToProto(status),
		ActiveAccountIds: activeIDs,
		AccountStatuses:  pbStatuses,
	})
}

// PushEvents uploads a batch of normalized domain events to the hub.
func (w *WorkerClient) PushEvents(ctx context.Context, events ...domain.EventEnvelope) (*societyv1.PushEventsResponse, error) {
	pbEvents := make([]*societyv1.EventEnvelope, 0, len(events))
	for _, ev := range events {
		pbEvents = append(pbEvents, eventEnvelopeToProto(ev))
	}
	return w.bridgeCli.PushEvents(ctx, &societyv1.PushEventsRequest{
		NodeId: w.cfg.NodeID,
		Events: pbEvents,
	})
}

// ReportResult submits the execution result of a dispatched command to the hub.
func (w *WorkerClient) ReportResult(ctx context.Context, req *societyv1.ReportResultRequest) (*societyv1.ReportResultResponse, error) {
	if req.NodeId == "" {
		req.NodeId = w.cfg.NodeID
	}
	return w.bridgeCli.ReportResult(ctx, req)
}

// Run registers the worker, starts periodic unary heartbeats, opens the
// WatchCommands ServerStream, dispatches incoming commands to registered
// handlers, and reports results until ctx is canceled or the stream closes.
func (w *WorkerClient) Run(ctx context.Context) error {
	regResp, err := w.Register(ctx)
	if err != nil {
		return fmt.Errorf("worker register: %w", err)
	}

	hbInterval := w.cfg.HeartbeatInterval
	if hbInterval <= 0 && regResp != nil && regResp.HeartbeatIntervalMs > 0 {
		hbInterval = time.Duration(regResp.HeartbeatIntervalMs) * time.Millisecond
	}
	watchHbMs := int32(0)
	if w.cfg.WatchHeartbeatInterval > 0 {
		watchHbMs = int32(w.cfg.WatchHeartbeatInterval.Milliseconds())
	} else if hbInterval > 0 {
		watchHbMs = int32(hbInterval.Milliseconds())
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	if hbInterval > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(hbInterval)
			defer ticker.Stop()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-ticker.C:
					hbCtx, hbCancel := context.WithTimeout(runCtx, max(2*time.Second, hbInterval))
					resp, hbErr := w.SendHeartbeat(hbCtx, domain.BridgeNodeStatusOnline, nil)
					hbCancel()
					if hbErr == nil && resp != nil && resp.ReRegisterRequired {
						_, _ = w.Register(runCtx)
					}
				}
			}
		}()
	}

	stream, err := w.bridgeCli.WatchCommands(runCtx)
	if err != nil {
		cancel()
		wg.Wait()
		return fmt.Errorf("worker open WatchCommands: %w", err)
	}
	stopWatch := context.AfterFunc(runCtx, func() {
		_ = client.CloseStream(stream)
	})
	defer stopWatch()
	defer func() { _ = client.CloseStream(stream) }()
	if err := stream.Send(&message.Envelope{
		Body: &societyv1.WatchCommandsRequest{
			NodeId:              w.cfg.NodeID,
			MaxInflight:         w.cfg.MaxInflight,
			HeartbeatIntervalMs: watchHbMs,
		},
	}); err != nil {
		cancel()
		wg.Wait()
		return fmt.Errorf("worker send WatchCommandsRequest: %w", err)
	}
	_ = stream.CloseSend()

	var cmdWG sync.WaitGroup
	var streamErr error
	for {
		env, rErr := stream.Recv()
		if rErr != nil {
			if rErr != io.EOF && runCtx.Err() == nil {
				streamErr = rErr
			}
			break
		}
		resp, ok := env.Body.(*societyv1.WatchCommandsResponse)
		if !ok || resp == nil {
			continue
		}
		switch f := resp.Frame.(type) {
		case *societyv1.WatchCommandsResponse_Control:
			if f.Control != nil {
				if f.Control.Kind == societyv1.EventControlKind_EVENT_CONTROL_KIND_HEARTBEAT {
					w.heartbeatsRecv.Add(1)
					w.signalReady()
				}
				if w.cfg.OnControlFrame != nil {
					w.cfg.OnControlFrame(f.Control)
				}
			}
		case *societyv1.WatchCommandsResponse_Command:
			if f.Command == nil {
				continue
			}
			w.signalReady()
			pbCmd := f.Command
			cmdWG.Add(1)
			go func() {
				defer cmdWG.Done()
				w.executeCommand(runCtx, pbCmd)
			}()
		}
	}

	cancel()
	cmdWG.Wait()
	wg.Wait()
	return streamErr
}

func (w *WorkerClient) signalReady() {
	w.readyOnce.Do(func() {
		close(w.readyCh)
		if w.cfg.OnReady != nil {
			w.cfg.OnReady()
		}
	})
}

func (w *WorkerClient) executeCommand(ctx context.Context, pbCmd *societyv1.BridgeCommand) {
	cmd := Command{
		CommandID:      pbCmd.CommandId,
		AccountID:      pbCmd.AccountId,
		ProviderID:     pbCmd.ProviderId,
		Method:         pbCmd.Method,
		PayloadJSON:    pbCmd.PayloadJson,
		IdempotencyKey: pbCmd.IdempotencyKey,
		Timeout:        time.Duration(pbCmd.TimeoutMs) * time.Millisecond,
		Metadata:       maps.Clone(pbCmd.Metadata),
	}

	execCtx := ctx
	var execCancel context.CancelFunc
	if cmd.Timeout > 0 {
		execCtx, execCancel = context.WithTimeout(ctx, cmd.Timeout)
	} else {
		execCtx, execCancel = context.WithTimeout(ctx, defaultCommandTimeout)
	}
	defer execCancel()

	w.mu.RLock()
	handler := w.handlers[cmd.Method]
	w.mu.RUnlock()

	req := &societyv1.ReportResultRequest{
		NodeId:      w.cfg.NodeID,
		CommandId:   cmd.CommandID,
		CompletedAt: timestamppb.New(time.Now()),
	}

	if handler == nil {
		req.Ok = false
		req.ErrorCode = "ErrUnsupportedCapability"
		req.ErrorMessage = fmt.Sprintf("worker %q has no handler registered for method %q", w.cfg.NodeID, cmd.Method)
		req.Retryable = false
	} else {
		resJSON, err := handler(execCtx, cmd)
		if err != nil {
			req.Ok = false
			req.ErrorCode = classifyDomainErrorCode(err)
			req.ErrorMessage = err.Error()
			req.Retryable = domain.IsRetryable(err)
		} else {
			req.Ok = true
			req.PayloadJson = resJSON
		}
	}

	repCtx, repCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer repCancel()
	_, _ = w.ReportResult(repCtx, req)
}

func classifyDomainErrorCode(err error) string {
	if name := connectrpc.SentinelName(err); name != "" {
		return name
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "ErrUpstreamTemporary"
	}
	return "ErrUpstreamTemporary"
}

// Close shuts down the underlying Argos client transport cleanly.
func (w *WorkerClient) Close(ctx context.Context) error {
	if w.argosCli == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return w.argosCli.Close(ctx)
}
