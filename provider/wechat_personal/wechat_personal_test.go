package wechatpersonal_test

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/eslizn/society/core/security"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/storage/memory"
	wechatpersonal "github.com/eslizn/society/provider/wechat_personal"
	"github.com/eslizn/society/testing/societytest"
)

func TestWeChatPersonalTCK(t *testing.T) {
	f := wechatpersonal.NewFactory(wechatpersonal.WithAllowInMemoryFallback(true))
	desc := f.Descriptor()
	if desc.Type != wechatpersonal.ProviderType || desc.Platform != wechatpersonal.Platform {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}
	if !desc.StaticCaps.Has(capability.RuntimeNativeProtocol) {
		t.Fatalf("StaticCaps missing runtime.native_protocol")
	}
	if desc.StaticCaps.Has(capability.AnalyticsAccount) || desc.StaticCaps.Has(capability.WebhookInbound) {
		t.Fatalf("StaticCaps must not claim analytics or webhook.inbound")
	}
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory:        f,
		TargetID:       "wxid_alice",
		SecondTargetID: "wxid_bob",
		ContactID:      "wxid_alice",
		RoomID:         "123456@chatroom",
		ContentID:      "mom-1",
	})
}

func TestFactoryTransportModeSelection(t *testing.T) {
	ctx := context.Background()
	f := wechatpersonal.NewFactory()

	// Default with no daemon_url and no memory flag selects pure-Go native transport.
	nativeDrv, err := f.NewDriver(ctx, provider.AccountConfig{
		AccountID:    "wx-native-default",
		ProviderType: wechatpersonal.ProviderType,
		Platform:     wechatpersonal.Platform,
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("expected default native mode to succeed, got %v", err)
	}
	if nativeDrv == nil {
		t.Fatal("expected non-nil native driver")
	}

	// Explicit transport_mode=daemon without daemon_url must fail with ErrInvalidArgument.
	if _, err := f.NewDriver(ctx, provider.AccountConfig{
		AccountID:    "wx-daemon-missing",
		ProviderType: wechatpersonal.ProviderType,
		Platform:     wechatpersonal.Platform,
		Config:       map[string]any{"transport_mode": "daemon"},
	}, provider.HostServices{}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for daemon mode without daemon_url, got %v", err)
	}

	// daemon_url without transport_mode selects HTTPTransport.
	if drv, err := f.NewDriver(ctx, provider.AccountConfig{
		AccountID:    "wx-daemon-url",
		ProviderType: wechatpersonal.ProviderType,
		Platform:     wechatpersonal.Platform,
		Config:       map[string]any{"daemon_url": "http://127.0.0.1:9999"},
	}, provider.HostServices{}); err != nil || drv == nil {
		t.Fatalf("expected daemon_url mode to succeed, got drv=%v err=%v", drv, err)
	}

	// use_in_memory_transport=true selects InMemoryTransport.
	if drv, err := f.NewDriver(ctx, provider.AccountConfig{
		AccountID:    "wx-sim-1",
		ProviderType: wechatpersonal.ProviderType,
		Platform:     wechatpersonal.Platform,
		Config:       map[string]any{"use_in_memory_transport": true},
	}, provider.HostServices{}); err != nil || drv == nil {
		t.Fatalf("expected explicit use_in_memory_transport=true to succeed, got drv=%v err=%v", drv, err)
	}

	// transport_mode=memory selects InMemoryTransport.
	if drv, err := f.NewDriver(ctx, provider.AccountConfig{
		AccountID:    "wx-sim-2",
		ProviderType: wechatpersonal.ProviderType,
		Platform:     wechatpersonal.Platform,
		Config:       map[string]any{"transport_mode": "memory"},
	}, provider.HostServices{}); err != nil || drv == nil {
		t.Fatalf("expected transport_mode=memory to succeed, got drv=%v err=%v", drv, err)
	}

	// Invalid transport_mode fails with ErrInvalidArgument.
	if _, err := f.NewDriver(ctx, provider.AccountConfig{
		AccountID:    "wx-invalid-mode",
		ProviderType: wechatpersonal.ProviderType,
		Platform:     wechatpersonal.Platform,
		Config:       map[string]any{"transport_mode": "bogus"},
	}, provider.HostServices{}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for invalid transport_mode, got %v", err)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		headers  http.Header
		wantSent error
		check    func(t *testing.T, err error)
	}{
		{
			name:     "410 cursor expired",
			status:   http.StatusGone,
			body:     `{"error":{"code":"event_cursor_expired","expired":true,"message":"cursor too old"}}`,
			wantSent: domain.ErrCursorExpired,
		},
		{
			name:     "401 auth required",
			status:   http.StatusUnauthorized,
			body:     `{"error":{"code":"unauthorized","message":"bad token"}}`,
			wantSent: domain.ErrAuthRequired,
		},
		{
			name:     "403 forbidden",
			status:   http.StatusForbidden,
			body:     `{"error":{"code":"forbidden"}}`,
			wantSent: domain.ErrPermissionDenied,
		},
		{
			name:     "404 non-JSON route fallback",
			status:   http.StatusNotFound,
			body:     `route not found`,
			wantSent: domain.ErrNotFound,
		},
		{
			name:     "409 idempotency conflict",
			status:   http.StatusConflict,
			body:     `{"error":{"code":"idempotency_conflict"}}`,
			wantSent: domain.ErrIdempotencyConflict,
		},
		{
			name:     "409 duplicate already exists",
			status:   http.StatusConflict,
			body:     `{"error":{"code":"duplicate_entry"}}`,
			wantSent: domain.ErrAlreadyExists,
		},
		{
			name:     "413 payload too large",
			status:   http.StatusRequestEntityTooLarge,
			body:     `{"error":{"code":"payload_too_large"}}`,
			wantSent: domain.ErrPayloadTooLarge,
		},
		{
			name:     "429 rate limited with Retry-After",
			status:   http.StatusTooManyRequests,
			body:     `{"error":{"code":"rate_limited"}}`,
			headers:  http.Header{"Retry-After": []string{"3"}},
			wantSent: domain.ErrRateLimited,
			check: func(t *testing.T, err error) {
				if got := domain.RetryAfterOf(err); got != 3*time.Second {
					t.Fatalf("RetryAfter = %v, want 3s", got)
				}
			},
		},
		{
			name:     "501 unsupported",
			status:   http.StatusNotImplemented,
			body:     `{"error":{"code":"unsupported"}}`,
			wantSent: domain.ErrUnsupportedCapability,
		},
		{
			name:     "fold_requires_mute",
			status:   http.StatusBadRequest,
			body:     `{"error":{"code":"fold_requires_mute"}}`,
			wantSent: domain.ErrInvalidArgument,
		},
		{
			name:     "recall_window_expired",
			status:   http.StatusBadRequest,
			body:     `{"error":{"code":"recall_window_expired"}}`,
			wantSent: domain.ErrInvalidArgument,
		},
		{
			name:     "group_pin_limit_reached",
			status:   http.StatusBadRequest,
			body:     `{"error":{"code":"group_pin_limit_reached"}}`,
			wantSent: domain.ErrInvalidArgument,
		},
		{
			name:     "502 upstream temporary",
			status:   http.StatusBadGateway,
			body:     `{"error":{"code":"upstream_error","retryable":true}}`,
			wantSent: domain.ErrUpstreamTemporary,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for k, vs := range tc.headers {
					for _, v := range vs {
						w.Header().Add(k, v)
					}
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			tr, err := wechatpersonal.NewHTTPTransport(wechatpersonal.HTTPTransportConfig{
				BaseURL:   srv.URL,
				AccountID: "wx-err",
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = tr.GetAccount(context.Background())
			if !errors.Is(err, tc.wantSent) {
				t.Fatalf("got err=%v, want sentinel %v", err, tc.wantSent)
			}
			if tc.check != nil {
				tc.check(t, err)
			}
		})
	}
}

func TestHTTPTransportWireContract(t *testing.T) {
	var (
		mu                  sync.Mutex
		seenAuth            bool
		seenIdemSend        string
		seenUploadFile      bool
		sendPolls           atomic.Int32
		needsReviewHit      atomic.Int32
		seenSSECursor       string
		seenNewest          bool
		sseCount            atomic.Int32
		lastSendKind        string
		lastPatUserID       string
		seenRegionNested    bool
		seenStatusEveryone  bool
		seenTranslateTo     string
		seenJoinReqRequired bool
	)
	qrBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x01, 0x02}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer test-secret" {
			mu.Lock()
			seenAuth = true
			mu.Unlock()
		}
		writeJSON := func(code int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(v)
		}

		p := r.URL.Path
		switch {
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1":
			writeJSON(200, map[string]any{"id": "acct1", "username": "wxid_me", "status": "online", "loggedIn": true})
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/capabilities":
			writeJSON(200, map[string]any{"accountId": "acct1", "features": []string{"messaging", "moments"}})
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/events/stream":
			n := sseCount.Add(1)
			if r.URL.Query().Get("newest") == "true" {
				mu.Lock()
				seenNewest = true
				mu.Unlock()
			}
			if n == 1 {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(200)
				_, _ = io.WriteString(w, "id: cur-42\nevent: message.committed\ndata: {\"id\":\"m-sse-1\",\"threadId\":\"wxid_a\",\"kind\":\"text\",\"text\":\"hi sse\"}\n\n")
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				return
			}
			if n == 2 {
				mu.Lock()
				seenSSECursor = r.Header.Get("Last-Event-ID")
				mu.Unlock()
				w.WriteHeader(http.StatusGone)
				_, _ = io.WriteString(w, `{"error":{"code":"event_cursor_expired","expired":true}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(200)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
		case r.Method == http.MethodPost && p == "/v1/accounts/acct1/auth/login":
			writeJSON(202, map[string]any{"id": "op-qr-1", "kind": "login", "state": "awaiting_qr", "qrUrl": "/v1/accounts/acct1/account-operations/op-qr-1/qr"})
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/account-operations/op-qr-1/qr":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(qrBytes)
		case r.Method == http.MethodPost && p == "/v1/accounts/acct1/uploads":
			if err := r.ParseMultipartForm(1 << 20); err == nil {
				if _, _, err := r.FormFile("file"); err == nil {
					mu.Lock()
					seenUploadFile = true
					mu.Unlock()
				}
			}
			writeJSON(201, map[string]any{"id": "src-1", "mimeType": "image/png", "filename": "a.png", "sizeBytes": 4})
		case r.Method == http.MethodPost && p == "/v1/accounts/acct1/sends":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			seenIdemSend = r.Header.Get("Idempotency-Key")
			if k, ok := body["kind"].(string); ok {
				lastSendKind = k
			}
			if u, ok := body["userId"].(string); ok {
				lastPatUserID = u
			}
			mu.Unlock()
			if body["text"] == "trigger-review" {
				needsReviewHit.Add(1)
				writeJSON(202, map[string]any{"id": "send-rev-1", "state": "needs_review", "errorCode": "ambiguous_delivery"})
				return
			}
			writeJSON(202, map[string]any{"id": "send-1", "state": "queued"})
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/sends/send-1":
			if sendPolls.Add(1) == 1 {
				writeJSON(200, map[string]any{"id": "send-1", "state": "submitting"})
				return
			}
			writeJSON(200, map[string]any{"id": "send-1", "state": "accepted", "localMessageId": "msg-ok-1", "serverId": "9001"})
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/messages/msg-ok-1":
			writeJSON(200, map[string]any{"id": "msg-ok-1", "threadId": "wxid_a", "type": 1, "direction": "outgoing", "body": "pat delivered"})
		case r.Method == http.MethodPost && p == "/v1/accounts/acct1/messages/msg-ok-1/translation":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			if to, ok := req["to"].(string); ok {
				seenTranslateTo = to
			}
			mu.Unlock()
			writeJSON(200, map[string]any{"provider": "wechat", "to": "en", "text": "hello"})
		case r.Method == http.MethodPut && p == "/v1/accounts/acct1/groups/g1@chatroom/join-approval":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			if b, ok := req["required"].(bool); ok && b {
				seenJoinReqRequired = true
			}
			mu.Unlock()
			writeJSON(200, map[string]any{"id": "g1@chatroom", "roomId": "g1@chatroom", "name": "Dev", "joinApproval": true})
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/groups/g1@chatroom/qr-code":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(qrBytes)
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/favorite-tags":
			writeJSON(200, map[string]any{"tags": []map[string]any{{"id": 1, "name": "work", "itemCount": 2}}})
		case r.Method == http.MethodPut && p == "/v1/accounts/acct1/favorites/1001/note":
			writeJSON(200, map[string]any{"id": 1001, "outcome": "conflict_copy", "conflictCopyId": 2002})
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/favorites/1001":
			writeJSON(200, map[string]any{"id": 1001, "type": "note", "description": "merged", "tags": []map[string]any{{"id": 1, "name": "work"}}, "createdAt": 1700000000, "updatedAt": 1700000001})
		case r.Method == http.MethodPut && p == "/v1/accounts/acct1/threads/wxid_a/typing":
			writeJSON(200, map[string]any{"threadId": "wxid_a", "active": true, "mode": "typing", "delivered": false, "status": "ticket_unavailable"})
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/profile":
			writeJSON(200, map[string]any{"accountId": "acct1", "username": "wxid_me", "nickname": "Me", "region": map[string]any{"country": "CN", "province": "GD", "city": "SZ"}})
		case r.Method == http.MethodPatch && p == "/v1/accounts/acct1/profile":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			if reg, ok := req["region"].(map[string]any); ok && reg["city"] == "Beijing" && reg["country"] == "CN" {
				mu.Lock()
				seenRegionNested = true
				mu.Unlock()
			}
			writeJSON(200, map[string]any{"accountId": "acct1", "username": "wxid_me", "nickname": "Me", "region": map[string]any{"country": "CN", "province": "GD", "city": "Beijing"}})
		case r.Method == http.MethodPut && p == "/v1/accounts/acct1/profile/status":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			if vis, ok := req["visibility"].(map[string]any); ok && vis["kind"] == "everyone" {
				mu.Lock()
				seenStatusEveryone = true
				mu.Unlock()
			}
			writeJSON(200, map[string]any{"statusId": "st-1", "iconId": "1011", "text": "coding", "visibility": map[string]any{"kind": "everyone"}})
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/profile/status":
			writeJSON(200, map[string]any{"accountId": "acct1", "status": map[string]any{"statusId": "st-1", "iconId": "1011", "text": "coding", "visibility": map[string]any{"kind": "everyone"}}})
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/profile/qr-code":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(qrBytes)
		case r.Method == http.MethodPost && p == "/v1/accounts/acct1/moments":
			writeJSON(202, map[string]any{"id": "job-m1", "kind": "moment_post", "state": "succeeded", "result": map[string]any{"momentId": "mom-99", "remoteOutcome": "published"}})
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/moments/mom-99":
			writeJSON(200, map[string]any{"id": "mom-99", "text": "hello moments"})
		case r.Method == http.MethodGet && p == "/v1/accounts/acct1/transfers":
			writeJSON(200, map[string]any{"items": []map[string]any{{"direction": "received", "expiresAt": "2026-12-28T00:00:00Z", "message": map[string]any{"id": "msg-xf-1", "threadId": "wxid_a", "senderId": "wxid_bob", "type": 49, "appMessageType": 2000, "body": "Lunch ¥50.00"}}}})
		case r.Method == http.MethodPost && p == "/v1/accounts/acct1/messages/msg-rp/red-packet/open":
			writeJSON(200, map[string]any{"messageId": "msg-rp", "outcome": "done", "sent": true, "redPacketStatus": "opened", "detail": map[string]any{"amountCents": 888}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	f := wechatpersonal.NewFactory(wechatpersonal.WithPollInterval(10 * time.Millisecond))
	drv, err := f.NewDriver(context.Background(), provider.AccountConfig{
		AccountID:    "acct1",
		ProviderType: wechatpersonal.ProviderType,
		Platform:     wechatpersonal.Platform,
		Config: map[string]any{
			"daemon_url": srv.URL,
			"api_token":  "test-secret",
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer drv.Stop(ctx)

	// Verify SSE delivery + cursor recovery
	select {
	case ev := <-drv.Events():
		if ev.Topic != "event.inbound.message" || ev.Message == nil || ev.Message.MessageID != "m-sse-1" {
			t.Fatalf("unexpected SSE event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE event")
	}

	// Auth QR PNG fetch
	authPort, _ := provider.As[provider.AuthPort](drv)
	chal, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: "qr"})
	if err != nil || string(chal.QRCodePNG) != string(qrBytes) {
		t.Fatalf("StartAuth QR mismatch: err=%v len=%d", err, len(chal.QRCodePNG))
	}

	// Multipart upload
	mediaPort, _ := provider.As[provider.MediaPort](drv)
	ref, err := mediaPort.UploadMedia(ctx, provider.UploadMediaRequest{
		Ref: domain.MediaRef{InlineBytes: []byte{1, 2, 3, 4}, Filename: "a.png", MimeType: "image/png"},
	})
	if err != nil || ref.Extras["wechat.media_id"] != "src-1" || ref.RemoteURL != srv.URL+"/v1/accounts/acct1/media/src-1/content" {
		t.Fatalf("UploadMedia = %+v, %v", ref, err)
	}

	// 202 async send polling (state=accepted + localMessageId) + auto Idempotency-Key + pat userId
	msgPort, _ := provider.As[provider.MessagingPort](drv)
	sent, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{
		TargetID: "wxid_a",
		Kind:     domain.MessageKindText,
		Text:     "pat test",
		Extras:   domain.Extras{"wechat.pat_target": "wxid_bob"},
	})
	if err != nil || sent.MessageID != "msg-ok-1" || !sent.IsOutgoing || sent.Text != "pat delivered" {
		t.Fatalf("SendMessage = %+v, %v", sent, err)
	}

	// needs_review MUST return ErrUpstreamTemporary with detail and NEVER retry
	_, err = msgPort.SendMessage(ctx, provider.SendMessageRequest{
		TargetID: "wxid_a",
		Kind:     domain.MessageKindText,
		Text:     "trigger-review",
	})
	if !errors.Is(err, domain.ErrUpstreamTemporary) {
		t.Fatalf("expected ErrUpstreamTemporary for needs_review, got %v", err)
	}
	if de, ok := domain.AsDomainError(err); !ok || de.Details["needs_review"] != true || de.Retryable {
		t.Fatalf("unexpected needs_review DomainError: %+v", de)
	}
	if needsReviewHit.Load() != 1 {
		t.Fatalf("needs_review must never auto-retry, hit count = %d", needsReviewHit.Load())
	}

	// Translation sends {"to":"en"}
	convPort, _ := provider.As[provider.ConversationPort](drv)
	tr, err := convPort.TranslateMessage(ctx, provider.TranslateMessageRequest{MessageID: "msg-ok-1", TargetLanguage: "en"})
	if err != nil || tr.TargetLanguage != "en" || tr.Text != "hello" {
		t.Fatalf("TranslateMessage = %+v, %v", tr, err)
	}

	// Group settings: join-approval {"required":true} + invite QR PNG
	joinReq := true
	rm, err := convPort.UpdateRoomSettings(ctx, provider.UpdateRoomSettingsRequest{
		RoomID: "g1@chatroom", JoinApproval: &joinReq, FetchInviteQR: true,
	})
	if err != nil || rm.Extras["wechat.invite_qr_png_b64"] == "" {
		t.Fatalf("UpdateRoomSettings = %+v, %v", rm, err)
	}

	// Typing best-effort delivered=false is not an error
	profPort, _ := provider.As[provider.ProfilePort](drv)
	typing, err := profPort.SetTyping(ctx, provider.SetTypingRequest{TargetID: "wxid_a", Active: true, Mode: domain.TypingModeTyping})
	if err != nil || typing.Delivered {
		t.Fatalf("SetTyping delivered=false failed: %+v, %v", typing, err)
	}

	// Profile QR code + nested region patch + OwnTextStatusView
	prof, err := profPort.GetOwnProfile(ctx, provider.GetOwnProfileRequest{IncludeQRCode: true})
	if err != nil || string(prof.QRCodePNG) != string(qrBytes) {
		t.Fatalf("GetOwnProfile QR mismatch: err=%v len=%d", err, len(prof.QRCodePNG))
	}
	city := "Beijing"
	updatedProf, err := profPort.UpdateOwnProfile(ctx, provider.UpdateOwnProfileRequest{City: &city})
	if err != nil || updatedProf.City != "Beijing" || updatedProf.Country != "CN" {
		t.Fatalf("UpdateOwnProfile = %+v, %v", updatedProf, err)
	}
	stSet, err := profPort.SetTextStatus(ctx, provider.SetTextStatusRequest{IconID: "1011", Text: "coding", Visibility: "all"})
	if err != nil || !stSet.Active || stSet.Visibility != "everyone" {
		t.Fatalf("SetTextStatus = %+v, %v", stSet, err)
	}
	stGot, err := profPort.GetTextStatus(ctx)
	if err != nil || !stGot.Active || stGot.StatusID != "st-1" {
		t.Fatalf("GetTextStatus = %+v, %v", stGot, err)
	}

	// Moments 202 MomentPostJob
	pubPort, _ := provider.As[provider.PublishingPort](drv)
	pub, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindMoment, Body: "hello moments"})
	if err != nil || pub.PublicationID != "mom-99" {
		t.Fatalf("PublishContent = %+v, %v", pub, err)
	}

	// Favorites tags wrapper + conflict_copy preservation
	colPort, _ := provider.As[provider.CollectionPort](drv)
	tags, err := colPort.ListCollectionTags(ctx)
	if err != nil || len(tags) != 1 || tags[0].Name != "work" || tags[0].Count != 2 {
		t.Fatalf("ListCollectionTags = %+v, %v", tags, err)
	}
	note := "conflict edit"
	item, err := colPort.UpdateCollection(ctx, provider.UpdateCollectionRequest{ItemID: "1001", Text: &note})
	if err != nil {
		t.Fatalf("UpdateCollection: %v", err)
	}
	if item.Extras["wechat.note_outcome"] != "conflict_copy" || item.Extras["wechat.conflict_copy_id"] != int64(2002) {
		t.Fatalf("conflict_copy metadata lost: %+v", item.Extras)
	}
	if item.Kind != "note" || item.Text != "merged" || len(item.Tags) != 1 || item.Tags[0] != "work" {
		t.Fatalf("unexpected decoded Favorite: %+v", item)
	}

	// Payment list unwraps NativeTransfer.message; confirm enforcement & RedPacketOpenResult detail.amountCents
	payPort, _ := provider.As[provider.PaymentPort](drv)
	pays, err := payPort.ListPayments(ctx, provider.ListPaymentsRequest{})
	if err != nil || len(pays.Items) != 1 || pays.Items[0].MessageID != "msg-xf-1" || pays.Items[0].Memo != "Lunch ¥50.00" {
		t.Fatalf("ListPayments = %+v, %v", pays, err)
	}
	if _, err := payPort.HandlePayment(ctx, provider.HandlePaymentRequest{MessageID: "msg-rp", Action: domain.PaymentActionOpenRedPacket, Confirm: false}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected Confirm=false to return ErrInvalidArgument, got %v", err)
	}
	payRes, err := payPort.HandlePayment(ctx, provider.HandlePaymentRequest{MessageID: "msg-rp", Action: domain.PaymentActionOpenRedPacket, Confirm: true})
	if err != nil || payRes.Outcome != "done" || payRes.Status != "opened" || payRes.Payment == nil || payRes.Payment.AmountText != "8.88" {
		t.Fatalf("HandlePayment open_red_packet = %+v, %v", payRes, err)
	}

	// Wait briefly to confirm reconnect passed Last-Event-ID
	deadline := time.Now().Add(2 * time.Second)
	for sseCount.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if !seenAuth {
		t.Error("expected Authorization Bearer header")
	}
	if seenIdemSend == "" {
		t.Error("expected auto-generated Idempotency-Key on POST /sends")
	}
	if !seenUploadFile {
		t.Error("expected multipart upload field 'file'")
	}
	if !seenNewest {
		t.Error("expected ?newest=true on initial SSE connect")
	}
	if seenSSECursor != "cur-42" {
		t.Errorf("expected Last-Event-ID=cur-42 on reconnect, got %q", seenSSECursor)
	}
	if lastSendKind != "pat" || lastPatUserID != "wxid_bob" {
		t.Errorf("expected pat intent with userId wxid_bob, got kind=%q userId=%q", lastSendKind, lastPatUserID)
	}
	if !seenRegionNested {
		t.Error("expected PATCH /profile to send nested region preserving country")
	}
	if !seenStatusEveryone {
		t.Error("expected PUT /profile/status to normalize visibility to kind=everyone")
	}
	if seenTranslateTo != "en" {
		t.Errorf("expected translation request field to=en, got %q", seenTranslateTo)
	}
	if !seenJoinReqRequired {
		t.Error("expected join-approval PUT to send required=true")
	}
}

func TestLifecycleAndNoGoroutineLeak(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()
	var mem *wechatpersonal.InMemoryTransport
	f := wechatpersonal.NewFactory(wechatpersonal.WithTransportFactory(func(cfg provider.AccountConfig) wechatpersonal.Transport {
		mem = wechatpersonal.NewInMemoryTransport(cfg.AccountID, nil)
		return mem
	}))
	drv, err := f.NewDriver(context.Background(), provider.AccountConfig{
		AccountID:    "wx-life-1",
		ProviderType: wechatpersonal.ProviderType,
		Platform:     wechatpersonal.Platform,
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if drv.Health(ctx).Status != domain.AccountStatusOnline {
		t.Fatalf("expected online, got %v", drv.Health(ctx).Status)
	}

	// Wait briefly for pump subscription then emit event.
	time.Sleep(25 * time.Millisecond)
	mem.EmitStreamEvent(wechatpersonal.StreamEvent{
		Kind:     "message.committed",
		ThreadID: "wxid_alice",
		Data:     json.RawMessage(`{"id":"m-ev-1","threadId":"wxid_alice","kind":"text","text":"ping"}`),
	})
	select {
	case ev := <-drv.Events():
		if ev.Topic != "event.inbound.message" || ev.Message == nil || ev.Message.Text != "ping" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for emitted stream event")
	}

	if err := drv.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := drv.Stop(ctx); err != nil {
		t.Fatalf("second Stop should be idempotent: %v", err)
	}

	// Give runtime a brief window to reap exited goroutines.
	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > baseGoroutines+1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > baseGoroutines+1 {
		t.Fatalf("goroutine leak detected: base=%d after=%d", baseGoroutines, got)
	}
}

func TestHTTPTransportPathValidation(t *testing.T) {
	tr, err := wechatpersonal.NewHTTPTransport(wechatpersonal.HTTPTransportConfig{
		BaseURL:   "http://127.0.0.1:9999",
		AccountID: "wx-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.GetMessage(context.Background(), "bad/id"); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for slash in path segment, got %v", err)
	}
	if _, err := tr.GetContact(context.Background(), "bad\nid"); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for control char in path segment, got %v", err)
	}
	if _, err := wechatpersonal.NewHTTPTransport(wechatpersonal.HTTPTransportConfig{
		BaseURL:   "http://127.0.0.1:9999",
		AccountID: "../evil",
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bad account_id, got %v", err)
	}
}

func TestEngineSingleSSEDeliveryAndDownloadBlobMeta(t *testing.T) {
	ctx := context.Background()
	var mem *wechatpersonal.InMemoryTransport
	f := wechatpersonal.NewFactory(wechatpersonal.WithTransportFactory(func(cfg provider.AccountConfig) wechatpersonal.Transport {
		mem = wechatpersonal.NewInMemoryTransport(cfg.AccountID, nil)
		return mem
	}))
	eng, err := engine.New(engine.Options{SecretBox: security.NewPlaintextBox(), Store: memory.New()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Shutdown(ctx)
	if _, err := eng.RegisterProvider(eng.RootScope(), f); err != nil {
		t.Fatal(err)
	}

	got := make(chan string, 4)
	event.On(eng.EventBus(), eng.RootScope(), engine.TopicInboundMessage, func(_ context.Context, ev domain.EventEnvelope) error {
		if ev.Message != nil {
			got <- ev.Message.MessageID
		}
		return nil
	})

	if _, err := eng.CreateAccount(ctx, engine.CreateAccountRequest{
		AccountID:    "wx-single-1",
		ProviderID:   wechatpersonal.ProviderType,
		WriteEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StartAccount(ctx, "wx-single-1"); err != nil {
		t.Fatal(err)
	}

	time.Sleep(25 * time.Millisecond)
	mem.EmitStreamEvent(wechatpersonal.StreamEvent{
		Kind:     "message.committed",
		ThreadID: "wxid_alice",
		Data:     json.RawMessage(`{"id":"m-once-1","threadId":"wxid_alice","kind":"text","text":"once"}`),
	})

	select {
	case id := <-got:
		if id != "m-once-1" {
			t.Fatalf("got message id %q, want m-once-1", id)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for inbound message")
	}
	select {
	case dup := <-got:
		t.Fatalf("duplicate inbound message delivered: %q", dup)
	case <-time.After(100 * time.Millisecond):
	}

	up, err := eng.UploadMedia(ctx, "wx-single-1", provider.UploadMediaRequest{
		Ref: domain.MediaRef{InlineBytes: []byte("abc"), Filename: "a.bin", MimeType: "application/octet-stream"},
	})
	if err != nil {
		t.Fatal(err)
	}
	rc, meta, err := eng.DownloadMedia(ctx, "wx-single-1", up)
	if err != nil {
		t.Fatal(err)
	}
	_ = rc.Close()
	if meta.BlobSHA256 != "" && len(meta.BlobSHA256) != 64 {
		t.Fatalf("invalid BlobSHA256 %q returned by DownloadMedia", meta.BlobSHA256)
	}
	if meta.Extras["wechat.media_id"] == "" {
		t.Fatalf("expected wechat.media_id extra on BlobMeta, got %+v", meta.Extras)
	}
}
