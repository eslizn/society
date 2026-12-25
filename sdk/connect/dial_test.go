package connectsdk_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	argoserr "github.com/argos-io/argos/core/errors"
	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/pipeline"
	"github.com/argos-io/argos/core/server"
	protocodec "github.com/argos-io/argos/plugin/codec/proto"
	httptransport "github.com/argos-io/argos/plugin/transport/http"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
	connectsdk "github.com/eslizn/society/sdk/connect"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func startMockConnectServer(t *testing.T, register func(*server.Server) error, filters ...pipeline.FilterSpec) string {
	t.Helper()
	tr, err := httptransport.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("httptransport.Listen: %v", err)
	}
	opts := []server.Option{
		server.WithTransports(tr),
		server.WithProtocols(protocodec.NewConnectProtocol()),
	}
	if len(filters) > 0 {
		opts = append(opts, server.WithFilters(filters...))
	}
	srv := server.New(opts...)
	if err := register(srv); err != nil {
		_ = tr.Close(context.Background())
		t.Fatalf("register mock services: %v", err)
	}
	srvCtx, srvCancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(srvCtx)
	}()
	t.Cleanup(func() {
		drainCtx, drainCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer drainCancel()
		_ = srv.Drain(drainCtx)
		srvCancel()
		<-done
	})
	return "http://" + tr.Addr()
}

func TestConnectSDKIsolatedUnaryStreamingAndAuth(t *testing.T) {
	t.Parallel()

	authFilter := pipeline.FilterSpec{
		Name:     "test-auth",
		Priority: pipeline.PriorityAuthN,
		Stages:   []pipeline.Stage{pipeline.StageServer},
		Interceptor: pipeline.FuncInterceptor{
			Unary: func(next pipeline.Handler) pipeline.Handler {
				return func(ctx context.Context, req *message.Envelope) (*message.Envelope, error) {
					if req.Meta.Get("authorization") != "Bearer test-token" {
						return nil, argoserr.New(argoserr.CodePermissionDenied, "invalid api key")
					}
					if req.Meta.Get("x-custom") != "ok" {
						return nil, argoserr.New(argoserr.CodeInvalidArgument, "missing custom header")
					}
					return next(ctx, req)
				}
			},
			Stream: func(next pipeline.StreamHandler) pipeline.StreamHandler {
				return func(ctx context.Context, st pipeline.Stream) error {
					if st.Meta().Get("authorization") != "Bearer test-token" {
						return argoserr.New(argoserr.CodePermissionDenied, "invalid stream api key")
					}
					return next(ctx, st)
				}
			},
		},
	}

	blobMap := map[string][]byte{}
	endpoint := startMockConnectServer(t, func(srv *server.Server) error {
		if err := societyv1.RegisterProviderServiceServer(srv, &societyv1.MockProviderServiceServer{
			ListProvidersFunc: func(_ context.Context, _ *societyv1.ListProvidersRequest) (*societyv1.ListProvidersResponse, error) {
				return &societyv1.ListProvidersResponse{
					Providers: []*societyv1.ProviderInfo{
						{
							ProviderId:  "mock.memory",
							Platform:    "mock",
							DisplayName: "Mock Memory",
						},
					},
				}, nil
			},
		}); err != nil {
			return err
		}
		if err := societyv1.RegisterAccountServiceServer(srv, &societyv1.MockAccountServiceServer{
			GetAccountFunc: func(_ context.Context, req *societyv1.GetAccountRequest) (*societyv1.GetAccountResponse, error) {
				if req.AccountId == "missing" {
					return nil, argoserr.New(argoserr.CodeNotFound, "account missing")
				}
				return &societyv1.GetAccountResponse{
					Account: &societyv1.Account{
						AccountId:  req.AccountId,
						ProviderId: "mock.memory",
						Platform:   "mock",
					},
				}, nil
			},
			WatchAuthFunc: func(_ context.Context, st pipeline.Stream) error {
				if _, err := st.Recv(); err != nil {
					return err
				}
				return st.Send(&message.Envelope{
					Body: &societyv1.WatchAuthResponse{
						Step: &societyv1.AuthStep{
							SessionId: "sess-1",
							AccountId: "acc-1",
							Kind:      societyv1.AuthStepKind_AUTH_STEP_KIND_QR_CODE,
							Prompt:    "scan me",
						},
					},
				})
			},
		}); err != nil {
			return err
		}
		if err := societyv1.RegisterMessagingServiceServer(srv, &societyv1.MockMessagingServiceServer{
			SendMessageFunc: func(_ context.Context, req *societyv1.SendMessageRequest) (*societyv1.SendMessageResponse, error) {
				return &societyv1.SendMessageResponse{
					Message: &societyv1.Message{
						MessageId: "msg-1",
						AccountId: req.AccountId,
						TargetId:  req.TargetId,
						Text:      req.Text,
					},
				}, nil
			},
		}); err != nil {
			return err
		}
		if err := societyv1.RegisterMediaServiceServer(srv, &societyv1.MockMediaServiceServer{
			UploadBlobFunc: func(_ context.Context, st pipeline.Stream) error {
				var buf bytes.Buffer
				var mime, name string
				for {
					env, err := st.Recv()
					if err == io.EOF {
						break
					}
					if err != nil {
						return err
					}
					req := env.Body.(*societyv1.UploadBlobRequest)
					if hdr := req.GetHeader(); hdr != nil {
						mime = hdr.MimeType
						name = hdr.Filename
					}
					if ch := req.GetChunk(); len(ch) > 0 {
						buf.Write(ch)
					}
				}
				sum := sha256.Sum256(buf.Bytes())
				digest := hex.EncodeToString(sum[:])
				blobMap[digest] = buf.Bytes()
				return st.Send(&message.Envelope{
					Body: &societyv1.UploadBlobResponse{
						Meta: &societyv1.BlobMeta{
							BlobSha256: digest,
							MimeType:   mime,
							Filename:   name,
							SizeBytes:  int64(buf.Len()),
						},
						Deduplicated: false,
					},
				})
			},
			DownloadBlobFunc: func(_ context.Context, st pipeline.Stream) error {
				env, err := st.Recv()
				if err != nil {
					return err
				}
				digest := env.Body.(*societyv1.DownloadBlobRequest).BlobSha256
				data, ok := blobMap[digest]
				if !ok {
					return argoserr.New(argoserr.CodeNotFound, "blob not found")
				}
				if err := st.Send(&message.Envelope{
					Body: &societyv1.DownloadBlobResponse{
						Payload: &societyv1.DownloadBlobResponse_Meta{
							Meta: &societyv1.BlobMeta{BlobSha256: digest, SizeBytes: int64(len(data))},
						},
					},
				}); err != nil {
					return err
				}
				return st.Send(&message.Envelope{
					Body: &societyv1.DownloadBlobResponse{
						Payload: &societyv1.DownloadBlobResponse_Chunk{Chunk: data},
					},
				})
			},
		}); err != nil {
			return err
		}
		return societyv1.RegisterEventServiceServer(srv, &societyv1.MockEventServiceServer{
			SubscribeEventsFunc: func(_ context.Context, st pipeline.Stream) error {
				if _, err := st.Recv(); err != nil {
					return err
				}
				return st.Send(&message.Envelope{
					Body: &societyv1.SubscribeEventsResponse{
						Frame: &societyv1.SubscribeEventsResponse_Event{
							Event: &societyv1.EventEnvelope{
								Cursor:    1,
								EventId:   "ev-1",
								Topic:     "event.message.inbound",
								Timestamp: timestamppb.Now(),
							},
						},
					},
				})
			},
		})
	}, authFilter)

	ctx := context.Background()

	// Auth failure maps to domain.ErrPermissionDenied.
	badCli, err := connectsdk.Dial(ctx, endpoint, connectsdk.WithAPIKey("wrong"))
	if err != nil {
		t.Fatalf("Dial bad: %v", err)
	}
	if _, err := badCli.Providers().List(ctx, engine.ProviderFilter{}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
	_ = badCli.Close(ctx)

	cli, err := connectsdk.Dial(
		ctx,
		endpoint,
		connectsdk.WithAPIKey("test-token"),
		connectsdk.WithHeaders(map[string]string{"x-custom": "ok"}),
		connectsdk.WithTimeout(5*time.Second),
		connectsdk.WithUploadChunkSize(4),
	)
	if err != nil {
		t.Fatalf("connectsdk.Dial: %v", err)
	}
	defer cli.Close(ctx)

	customHC := &http.Client{Transport: &http.Transport{Proxy: nil}}
	hcCli, err := connectsdk.Dial(
		ctx,
		endpoint,
		connectsdk.WithAPIKey("test-token"),
		connectsdk.WithHeaders(map[string]string{"x-custom": "ok"}),
		connectsdk.WithHTTPClient(customHC),
	)
	if err != nil {
		t.Fatalf("connectsdk.Dial custom http.Client: %v", err)
	}
	if _, err := hcCli.Providers().List(ctx, engine.ProviderFilter{}); err != nil {
		t.Fatalf("Providers.List via custom http.Client: %v", err)
	}
	_ = hcCli.Close(ctx)

	provs, err := cli.Providers().List(ctx, engine.ProviderFilter{})
	if err != nil || len(provs) != 1 || provs[0].Type != "mock.memory" {
		t.Fatalf("Providers.List: %+v err=%v", provs, err)
	}

	if _, err := cli.Accounts().Get(ctx, "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	msg, err := cli.Backend().SendMessage(ctx, "acc-1", provider.SendMessageRequest{
		TargetID: "room-1",
		Kind:     domain.MessageKindText,
		Text:     "hello isolated",
	})
	if err != nil || msg.MessageID != "msg-1" || msg.Text != "hello isolated" {
		t.Fatalf("SendMessage: %+v err=%v", msg, err)
	}

	// Server stream: WatchAuth.
	authCh, err := cli.Backend().WatchAuth(ctx, "acc-1", "sess-1")
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	ch, ok := <-authCh
	if !ok || ch.SessionID != "sess-1" {
		t.Fatalf("unexpected WatchAuth frame: %+v ok=%v", ch, ok)
	}

	// Client stream + Server stream: UploadBlob / DownloadBlob.
	payload := []byte("chunked-blob-payload")
	meta, dedup, err := cli.UploadBlob(ctx, domain.BlobMeta{MimeType: "text/plain", Filename: "a.txt"}, bytes.NewReader(payload))
	if err != nil || dedup || meta.SizeBytes != int64(len(payload)) {
		t.Fatalf("UploadBlob: %+v dedup=%v err=%v", meta, dedup, err)
	}
	rc, dlMeta, err := cli.DownloadBlob(ctx, meta.BlobSHA256)
	if err != nil {
		t.Fatalf("DownloadBlob: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, payload) || dlMeta.BlobSHA256 != meta.BlobSHA256 {
		t.Fatalf("DownloadBlob mismatch: got=%q meta=%+v", got, dlMeta)
	}

	// Server stream: SubscribeEvents.
	evCh, err := cli.SubscribeEvents(ctx, storage.EventFilter{}, 0)
	if err != nil {
		t.Fatalf("SubscribeEvents: %v", err)
	}
	frame, ok := <-evCh
	if !ok || frame.Event == nil || frame.Event.EventID != "ev-1" {
		t.Fatalf("unexpected SubscribeEvents frame: %+v ok=%v", frame, ok)
	}
}
