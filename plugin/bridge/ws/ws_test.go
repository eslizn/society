package bridgews_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"testing"
	"time"

	"github.com/argos-io/argos/core/client"
	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/pipeline"
	"github.com/argos-io/argos/core/server"
	protocodec "github.com/argos-io/argos/plugin/codec/proto"
	httptransport "github.com/argos-io/argos/plugin/transport/http"
	"github.com/argos-io/argos/plugin/transport/ws"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
	bridgews "github.com/eslizn/society/plugin/bridge/ws"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestConnectWebSocketRFC008FullDuplexAlongsideHTTPBridge(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Mount BOTH default HTTP ConnectRPC and optional RFC 008 Connect WebSocket
	// on the exact same Argos *server.Server!
	httpTr, err := httptransport.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("httptransport.Listen: %v", err)
	}
	wsOpts, wsTr, err := bridgews.ServerOptions(
		"127.0.0.1:0",
		nil,
		ws.WithHeaderAllowList("x-bridge-token", "x-node-id"),
	)
	if err != nil {
		_ = httpTr.Close(context.Background())
		t.Fatalf("bridgews.ServerOptions: %v", err)
	}

	sOpts := []server.Option{
		server.WithTransports(httpTr),
		server.WithProtocols(protocodec.NewConnectProtocol()),
	}
	sOpts = append(sOpts, wsOpts...)
	srv := server.New(sOpts...)

	// 1. Standard HTTP ConnectRPC BridgeService (Unary + ServerStream).
	mockBridge := &societyv1.MockBridgeServiceServer{
		RegisterNodeFunc: func(_ context.Context, req *societyv1.RegisterNodeRequest) (*societyv1.RegisterNodeResponse, error) {
			return &societyv1.RegisterNodeResponse{
				Node: &societyv1.RemoteNodeInfo{
					NodeId: req.NodeId,
					Name:   req.Name,
					Status: societyv1.BridgeNodeStatus_BRIDGE_NODE_STATUS_ONLINE,
				},
				HeartbeatIntervalMs: 5000,
				CommandTimeoutMs:    15000,
			}, nil
		},
	}
	if err := societyv1.RegisterBridgeServiceServer(srv, mockBridge); err != nil {
		t.Fatalf("RegisterBridgeServiceServer: %v", err)
	}

	// 2. Standard ClientStream MediaService.UploadBlob (exercised over RFC 008 WS!).
	mockMedia := &societyv1.MockMediaServiceServer{
		UploadBlobFunc: func(_ context.Context, stream pipeline.Stream) error {
			var buf bytes.Buffer
			for {
				env, err := stream.Recv()
				if err == io.EOF {
					break
				}
				if err != nil {
					return err
				}
				req := env.Body.(*societyv1.UploadBlobRequest)
				if ch := req.GetChunk(); len(ch) > 0 {
					buf.Write(ch)
				}
			}
			sum := sha256.Sum256(buf.Bytes())
			return stream.Send(&message.Envelope{
				Body: &societyv1.UploadBlobResponse{
					Meta: &societyv1.BlobMeta{
						BlobSha256: hex.EncodeToString(sum[:]),
						SizeBytes:  int64(buf.Len()),
					},
				},
			})
		},
	}
	if err := societyv1.RegisterMediaServiceServer(srv, mockMedia); err != nil {
		t.Fatalf("RegisterMediaServiceServer: %v", err)
	}

	// 3. Optional full-duplex RFC 008 Connect WebSocket BidiStream Tunnel.
	if err := bridgews.RegisterTunnel(srv, func(_ context.Context, stream pipeline.Stream) error {
		nodeID := stream.Meta().Get("x-node-id")
		// Server pushes a ControlFrame{HEARTBEAT} + BridgeCommand, then awaits ReportResultRequest from worker.
		if err := stream.Send(&message.Envelope{
			Body: &societyv1.WatchCommandsResponse{
				Frame: &societyv1.WatchCommandsResponse_Control{
					Control: &societyv1.ControlFrame{
						Kind:      societyv1.EventControlKind_EVENT_CONTROL_KIND_HEARTBEAT,
						Message:   "ws-tunnel-ready:" + nodeID,
						Timestamp: timestamppb.Now(),
					},
				},
			},
		}); err != nil {
			return err
		}
		if err := stream.Send(&message.Envelope{
			Body: &societyv1.WatchCommandsResponse{
				Frame: &societyv1.WatchCommandsResponse_Command{
					Command: &societyv1.BridgeCommand{
						CommandId:   "ws-cmd-1",
						AccountId:   "acc-ws-1",
						Method:      "messaging.send",
						PayloadJson: `{"text":"hello over rfc008 ws"}`,
					},
				},
			},
		}); err != nil {
			return err
		}

		// Receive worker's ReportResultRequest over the same full-duplex WS stream!
		env, err := stream.Recv()
		if err != nil {
			return err
		}
		res := env.Body.(*societyv1.ReportResultRequest)
		if !res.Ok || res.CommandId != "ws-cmd-1" {
			return nil
		}
		// Acknowledge result with a final control frame.
		return stream.Send(&message.Envelope{
			Body: &societyv1.WatchCommandsResponse{
				Frame: &societyv1.WatchCommandsResponse_Control{
					Control: &societyv1.ControlFrame{
						Kind:      societyv1.EventControlKind_EVENT_CONTROL_KIND_REPLAY_COMPLETE,
						Message:   "ack:" + res.CommandId + ":" + res.PayloadJson,
						Timestamp: timestamppb.Now(),
					},
				},
			},
		})
	}); err != nil {
		t.Fatalf("RegisterTunnel: %v", err)
	}

	srvCtx, srvCancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(srvCtx)
	}()
	defer func() {
		drainCtx, drainCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer drainCancel()
		_ = srv.Drain(drainCtx)
		srvCancel()
		<-done
	}()

	// Verify both binary Protobuf (connectrpc.1+proto) and JSON (connectrpc.1+json) over RFC 008 WS.
	for _, codecName := range []string{"proto", "json"} {
		t.Run("ws_"+codecName, func(t *testing.T) {
			cli, err := bridgews.Dial(
				wsTr.Addr(),
				bridgews.WithCodec(codecName),
				bridgews.WithHeaders(map[string]string{"x-bridge-token": "tok-1"}),
			)
			if err != nil {
				t.Fatalf("bridgews.Dial(%s): %v", codecName, err)
			}
			defer cli.Close(context.Background())

			// A. Full-duplex BidiStream Tunnel round-trip.
			st, err := cli.OpenTunnel(ctx, message.Metadata{
				"x-node-id": []string{"ws-node-" + codecName},
			})
			if err != nil {
				t.Fatalf("OpenTunnel(%s): %v", codecName, err)
			}

			env1, err := st.Recv()
			if err != nil {
				t.Fatalf("Tunnel(%s) recv 1: %v", codecName, err)
			}
			ctrl1 := env1.Body.(*societyv1.WatchCommandsResponse).GetControl()
			if ctrl1 == nil || ctrl1.Kind != societyv1.EventControlKind_EVENT_CONTROL_KIND_HEARTBEAT || ctrl1.Message != "ws-tunnel-ready:ws-node-"+codecName {
				t.Fatalf("unexpected control frame 1: %+v", ctrl1)
			}

			env2, err := st.Recv()
			if err != nil {
				t.Fatalf("Tunnel(%s) recv 2: %v", codecName, err)
			}
			cmd := env2.Body.(*societyv1.WatchCommandsResponse).GetCommand()
			if cmd == nil || cmd.CommandId != "ws-cmd-1" || cmd.Method != "messaging.send" {
				t.Fatalf("unexpected command frame: %+v", cmd)
			}

			if err := st.Send(&message.Envelope{
				Body: &societyv1.ReportResultRequest{
					NodeId:      "ws-node-" + codecName,
					CommandId:   cmd.CommandId,
					Ok:          true,
					PayloadJson: `{"message_id":"m-ws-1"}`,
				},
			}); err != nil {
				t.Fatalf("Tunnel(%s) send result: %v", codecName, err)
			}
			_ = st.CloseSend()

			env3, err := st.Recv()
			if err != nil {
				t.Fatalf("Tunnel(%s) recv ack: %v", codecName, err)
			}
			ack := env3.Body.(*societyv1.WatchCommandsResponse).GetControl()
			if ack == nil || ack.Message != `ack:ws-cmd-1:{"message_id":"m-ws-1"}` {
				t.Fatalf("unexpected ack control frame: %+v", ack)
			}

			// B. ClientStream UploadBlob over Connect WebSocket.
			mediaCli := societyv1.NewMediaServiceClient(cli.ArgosClient())
			upSt, err := mediaCli.UploadBlob(ctx)
			if err != nil {
				t.Fatalf("UploadBlob(%s) open: %v", codecName, err)
			}
			_ = upSt.Send(&message.Envelope{Body: &societyv1.UploadBlobRequest{
				Payload: &societyv1.UploadBlobRequest_Chunk{Chunk: []byte("hello-")},
			}})
			_ = upSt.Send(&message.Envelope{Body: &societyv1.UploadBlobRequest{
				Payload: &societyv1.UploadBlobRequest_Chunk{Chunk: []byte("ws-blob")},
			}})
			_ = upSt.CloseSend()
			upRespEnv, err := upSt.Recv()
			if err != nil {
				t.Fatalf("UploadBlob(%s) recv: %v", codecName, err)
			}
			upResp := upRespEnv.Body.(*societyv1.UploadBlobResponse)
			wantSum := sha256.Sum256([]byte("hello-ws-blob"))
			if upResp.Meta.BlobSha256 != hex.EncodeToString(wantSum[:]) || upResp.Meta.SizeBytes != 13 {
				t.Fatalf("UploadBlob(%s) mismatch: %+v", codecName, upResp)
			}
		})
	}

	// Verify standard HTTP ConnectRPC BridgeService works simultaneously on the same *server.Server!
	httpCli := client.New(
		client.WithTarget(httpTr.Addr()),
		client.WithTransport(httptransport.NewClientTransport()),
		client.WithProtocol(protocodec.NewConnectProtocol()),
	)
	defer httpCli.Close(context.Background())

	httpBC := societyv1.NewBridgeServiceClient(httpCli)
	httpReg, err := httpBC.RegisterNode(ctx, &societyv1.RegisterNodeRequest{NodeId: "http-node-1", Name: "HTTP Worker"})
	if err != nil || httpReg.Node.NodeId != "http-node-1" {
		t.Fatalf("co-mounted HTTP RegisterNode failed: resp=%+v err=%v", httpReg, err)
	}
}

func TestConnectWebSocketValidationErrors(t *testing.T) {
	t.Parallel()
	if _, err := bridgews.Listen(""); err == nil {
		t.Fatalf("expected error on empty Listen addr")
	}
	if _, err := bridgews.Dial(""); err == nil {
		t.Fatalf("expected error on empty Dial endpoint")
	}
	if err := bridgews.RegisterTunnel(nil, nil); err == nil {
		t.Fatalf("expected error on nil server in RegisterTunnel")
	}
}
