package bridge

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/pipeline"
	"github.com/argos-io/argos/core/server"
	protocodec "github.com/argos-io/argos/plugin/codec/proto"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
	connectrpc "github.com/eslizn/society/plugin/rpc/connect"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Service implements societyv1.BridgeServiceServer backed by *Hub.
type Service struct {
	hub *Hub
}

var _ societyv1.BridgeServiceServer = (*Service)(nil)

// NewService constructs a BridgeServiceServer handler backed by hub.
func NewService(hub *Hub) *Service {
	return &Service{hub: hub}
}

// Register mounts BridgeService onto an existing Argos *server.Server.
func Register(srv *server.Server, hub *Hub) error {
	if srv == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "argos server must not be nil")
	}
	if hub == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "bridge hub must not be nil")
	}
	if err := societyv1.RegisterBridgeServiceServer(srv, NewService(hub)); err != nil {
		return fmt.Errorf("bridge: register BridgeService: %w", err)
	}
	return nil
}

// NewServer constructs a standalone Argos *server.Server configured with
// native ConnectRPC (protocodec.NewConnectProtocol()), centralized Society
// domain errmap, and BridgeService mounted.
func NewServer(hub *Hub, opts ...server.Option) (*server.Server, error) {
	if hub == nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "bridge hub must not be nil")
	}
	sOpts := []server.Option{
		server.WithProtocols(protocodec.NewConnectProtocol()),
		server.WithFilters(connectrpc.NewErrorMapper().Filters()...),
	}
	sOpts = append(sOpts, opts...)
	srv := server.New(sOpts...)
	if err := Register(srv, hub); err != nil {
		return nil, err
	}
	return srv, nil
}

// RegisterNode registers a remote bridge worker node and announces its providers.
func (s *Service) RegisterNode(ctx context.Context, req *societyv1.RegisterNodeRequest) (*societyv1.RegisterNodeResponse, error) {
	if req == nil || req.NodeId == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "node_id must not be empty")
	}
	descs := make([]provider.ProviderDescriptor, 0, len(req.Providers))
	for _, p := range req.Providers {
		if p == nil {
			continue
		}
		descs = append(descs, protoToProviderDescriptor(req.NodeId, p))
	}
	info, err := s.hub.RegisterNode(
		ctx,
		req.NodeId,
		req.Name,
		req.Version,
		descs,
		req.Labels,
		structPBToExtras(req.Extras),
	)
	if err != nil {
		return nil, err
	}
	return &societyv1.RegisterNodeResponse{
		Node:                remoteNodeToProto(info),
		HeartbeatIntervalMs: int32(s.hub.HeartbeatInterval().Milliseconds()),
		CommandTimeoutMs:    int32(s.hub.CommandTimeout().Milliseconds()),
	}, nil
}

// Heartbeat refreshes liveness and reports active account statuses from a worker node.
func (s *Service) Heartbeat(ctx context.Context, req *societyv1.HeartbeatRequest) (*societyv1.HeartbeatResponse, error) {
	if req == nil || req.NodeId == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "node_id must not be empty")
	}
	accStatuses := make(map[string]domain.AccountStatus, len(req.AccountStatuses))
	for id, st := range req.AccountStatuses {
		accStatuses[id] = protoToAccountStatus(st)
	}
	serverTime, reReg, err := s.hub.Heartbeat(ctx, req.NodeId, protoToBridgeNodeStatus(req.Status), accStatuses)
	if err != nil {
		return nil, err
	}
	return &societyv1.HeartbeatResponse{
		ServerTime:         timestamppb.New(serverTime),
		ReRegisterRequired: reReg,
	}, nil
}

// WatchCommands streams dispatched BridgeCommand frames and periodic
// ControlFrame{HEARTBEAT} keepalives from hub to remote worker.
func (s *Service) WatchCommands(ctx context.Context, stream pipeline.Stream) error {
	env, err := stream.Recv()
	if err != nil {
		if err == io.EOF {
			return domain.WrapError(domain.ErrInvalidArgument, "missing WatchCommandsRequest")
		}
		return err
	}
	req, ok := env.Body.(*societyv1.WatchCommandsRequest)
	if !ok || req == nil || req.NodeId == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "WatchCommandsRequest requires non-empty node_id")
	}

	st, detach, err := s.hub.attachStream(ctx, req.NodeId)
	if err != nil {
		return err
	}
	defer detach()

	// Send initial heartbeat control frame immediately so stream headers flush
	// and the worker observes an established command channel deterministically.
	if err := stream.Send(&message.Envelope{
		Body: &societyv1.WatchCommandsResponse{
			Frame: &societyv1.WatchCommandsResponse_Control{
				Control: &societyv1.ControlFrame{
					Kind:      societyv1.EventControlKind_EVENT_CONTROL_KIND_HEARTBEAT,
					Message:   "watch_commands_ready",
					Timestamp: timestamppb.New(s.hub.now()),
				},
			},
		},
	}); err != nil {
		return err
	}

	hbInterval := s.hub.HeartbeatInterval()
	if req.HeartbeatIntervalMs > 0 {
		hbInterval = time.Duration(req.HeartbeatIntervalMs) * time.Millisecond
	}
	var hbCh <-chan time.Time
	if hbInterval > 0 {
		ticker := time.NewTicker(hbInterval)
		defer ticker.Stop()
		hbCh = ticker.C
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.hub.shutdownCh:
			return nil
		case <-st.replace:
			return nil
		case cmd, ok := <-st.cmdCh:
			if !ok {
				return nil
			}
			if err := stream.Send(&message.Envelope{
				Body: &societyv1.WatchCommandsResponse{
					Frame: &societyv1.WatchCommandsResponse_Command{
						Command: cmd,
					},
				},
			}); err != nil {
				return nil
			}
		case <-hbCh:
			if err := stream.Send(&message.Envelope{
				Body: &societyv1.WatchCommandsResponse{
					Frame: &societyv1.WatchCommandsResponse_Control{
						Control: &societyv1.ControlFrame{
							Kind:      societyv1.EventControlKind_EVENT_CONTROL_KIND_HEARTBEAT,
							Message:   "heartbeat",
							Timestamp: timestamppb.New(s.hub.now()),
						},
					},
				},
			}); err != nil {
				return nil
			}
		}
	}
}

// ReportResult receives the outcome of a dispatched command, deduplicated by command_id.
func (s *Service) ReportResult(_ context.Context, req *societyv1.ReportResultRequest) (*societyv1.ReportResultResponse, error) {
	if req == nil || req.CommandId == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "command_id must not be empty")
	}
	accepted, dup, err := s.hub.ReportResult(
		req.NodeId,
		req.CommandId,
		req.Ok,
		req.PayloadJson,
		req.ErrorCode,
		req.ErrorMessage,
		req.Retryable,
	)
	if err != nil {
		return nil, err
	}
	return &societyv1.ReportResultResponse{
		Accepted:  accepted,
		Duplicate: dup,
	}, nil
}

// PushEvents ingests a batch of normalized platform events observed by a remote worker.
func (s *Service) PushEvents(ctx context.Context, req *societyv1.PushEventsRequest) (*societyv1.PushEventsResponse, error) {
	if req == nil || req.NodeId == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "node_id must not be empty")
	}
	events := make([]domain.EventEnvelope, 0, len(req.Events))
	for _, ev := range req.Events {
		if ev == nil {
			continue
		}
		events = append(events, protoToEventEnvelope(ev))
	}
	accepted, latestCursor, dupIDs, err := s.hub.PushEvents(ctx, req.NodeId, events)
	if err != nil {
		return nil, err
	}
	return &societyv1.PushEventsResponse{
		AcceptedCount:     accepted,
		LatestCursor:      latestCursor,
		DuplicateEventIds: dupIDs,
	}, nil
}

// HandleTunnel implements the optional full-duplex RFC 008 Connect WebSocket
// BidiStream (society.v1.BridgeService/Tunnel) directly backed by *Hub.
// Outbound commands, heartbeats, and result acknowledgments are serialized on a
// dedicated writer goroutine while the caller loop processes inbound
// ReportResultRequest frames.
func (s *Service) HandleTunnel(ctx context.Context, stream pipeline.Stream) error {
	nodeID := strings.TrimSpace(stream.Meta().Get("x-node-id"))
	if nodeID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "Tunnel requires non-empty x-node-id metadata header")
	}

	st, detach, err := s.hub.attachStream(ctx, nodeID)
	if err != nil {
		return err
	}
	defer detach()

	ackCh := make(chan *societyv1.ControlFrame, 64)
	recvDone := make(chan struct{})
	var writerWG sync.WaitGroup
	writerWG.Add(1)

	hbInterval := s.hub.HeartbeatInterval()
	go func() {
		defer writerWG.Done()
		sendControl := func(ctrl *societyv1.ControlFrame) error {
			return stream.Send(&message.Envelope{
				Body: &societyv1.WatchCommandsResponse{
					Frame: &societyv1.WatchCommandsResponse_Control{Control: ctrl},
				},
			})
		}

		// Immediately emit initial ready frame so the client observes an active tunnel.
		if err := sendControl(&societyv1.ControlFrame{
			Kind:      societyv1.EventControlKind_EVENT_CONTROL_KIND_HEARTBEAT,
			Message:   "ws_tunnel_ready",
			Timestamp: timestamppb.New(s.hub.now()),
		}); err != nil {
			return
		}

		var hbCh <-chan time.Time
		if hbInterval > 0 {
			ticker := time.NewTicker(hbInterval)
			defer ticker.Stop()
			hbCh = ticker.C
		}

		for {
			select {
			case <-ctx.Done():
				return
			case <-s.hub.shutdownCh:
				return
			case <-st.replace:
				return
			case <-recvDone:
				return
			case cmd, ok := <-st.cmdCh:
				if !ok {
					return
				}
				if err := stream.Send(&message.Envelope{
					Body: &societyv1.WatchCommandsResponse{
						Frame: &societyv1.WatchCommandsResponse_Command{Command: cmd},
					},
				}); err != nil {
					return
				}
			case ack := <-ackCh:
				if err := sendControl(ack); err != nil {
					return
				}
			case <-hbCh:
				if err := sendControl(&societyv1.ControlFrame{
					Kind:      societyv1.EventControlKind_EVENT_CONTROL_KIND_HEARTBEAT,
					Message:   "heartbeat",
					Timestamp: timestamppb.New(s.hub.now()),
				}); err != nil {
					return
				}
			}
		}
	}()

	for {
		env, recvErr := stream.Recv()
		if recvErr != nil {
			break
		}
		res, ok := env.Body.(*societyv1.ReportResultRequest)
		if !ok || res == nil || res.CommandId == "" {
			continue
		}
		effectiveNode := res.NodeId
		if effectiveNode == "" {
			effectiveNode = nodeID
		}
		_, dup, _ := s.hub.ReportResult(
			effectiveNode,
			res.CommandId,
			res.Ok,
			res.PayloadJson,
			res.ErrorCode,
			res.ErrorMessage,
			res.Retryable,
		)
		msg := "ack:" + res.CommandId
		if dup {
			msg += ":dup"
		}
		select {
		case ackCh <- &societyv1.ControlFrame{
			Kind:      societyv1.EventControlKind_EVENT_CONTROL_KIND_REPLAY_COMPLETE,
			Message:   msg,
			Timestamp: timestamppb.New(s.hub.now()),
		}:
		default:
		}
	}

	close(recvDone)
	writerWG.Wait()
	return nil
}
