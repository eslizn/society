package telegrammtproto_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	telegrammtproto "github.com/eslizn/society/provider/telegram_mtproto"
	"github.com/eslizn/society/testing/societytest"
)

func newFakeMTProtoBridge(t *testing.T, authorized bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		method := strings.TrimPrefix(r.URL.Path, "/")
		switch method {
		case "connect", "disconnect", "logout", "delete_message", "mark_read", "add_chat_members", "remove_chat_members", "restrict_member", "pin_message", "send_reaction", "delete_comment":
			_, _ = w.Write([]byte(`{}`))
		case "is_authorized":
			_ = json.NewEncoder(w).Encode(map[string]any{"authorized": authorized, "user": map[string]any{"id": "99", "username": "alice"}})
		case "send_code":
			_ = json.NewEncoder(w).Encode(map[string]any{"phone_code_hash": "hash-1"})
		case "sign_in":
			authorized = true
			_ = json.NewEncoder(w).Encode(map[string]any{"user": map[string]any{"id": "99", "username": "alice"}, "session_data": "sess-xyz"})
		case "get_contacts":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "1001", "first_name": "Bob", "username": "bob"}})
		case "get_dialogs":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"chat_id": "-1001", "kind": "room", "title": "Devs"}})
		case "get_chat":
			_ = json.NewEncoder(w).Encode(map[string]any{"chat_id": "-1001", "title": "Devs", "member_count": 3})
		case "get_chat_members":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"member_id": "1001", "name": "Bob", "role": "member"}})
		case "get_history":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"message_id": "1", "chat_id": "-1001", "text": "hello"}})
		case "send_message", "edit_message", "forward_message", "reply_comment":
			_ = json.NewEncoder(w).Encode(map[string]any{"message_id": "2", "chat_id": "-1001", "text": "ok"})
		case "get_comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"message_id": "3", "chat_id": "-1001", "text": "nice"}})
		case "upload_media":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_id": "mt-m1", "mime_type": "text/plain", "size_bytes": 17})
		case "download_media":
			_ = json.NewEncoder(w).Encode(map[string]any{"meta": map[string]any{"media_id": "mt-m1", "mime_type": "text/plain"}, "data_base64": base64.StdEncoding.EncodeToString([]byte("hello"))})
		case "get_account_metrics":
			_ = json.NewEncoder(w).Encode(map[string]float64{"dialogs": 1, "contacts": 1})
		case "get_content_metrics":
			_ = json.NewEncoder(w).Encode(map[string]float64{"views": 10})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestTelegramMTProtoRequiresBridgeURL(t *testing.T) {
	f := telegrammtproto.NewFactory()
	if _, err := f.NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "mt-no-url",
		Config:    map[string]any{"api_id": 1, "api_hash": "h"},
	}, provider.HostServices{}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument without bridge_url, got %v", err)
	}
}

func TestTelegramMTProtoTCK(t *testing.T) {
	srv := newFakeMTProtoBridge(t, true)
	defer srv.Close()

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: telegrammtproto.NewFactory(telegrammtproto.WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "tg-mt-1",
			Config: map[string]any{
				"api_id":             12345,
				"api_hash":           "hash",
				"phone_number":       "+15551234567",
				"bridge_url":         srv.URL,
				"default_channel_id": "-1001",
			},
		},
		TargetSubject: domain.RoomSubject("-1001"),
		RoomSubject:   domain.RoomSubject("-1001"),
		ContentSubj:   domain.PublicationSubject("-1001:2", ""),
	})
}

func TestTelegramMTProtoTicketSessionAuth(t *testing.T) {
	ctx := context.Background()
	var authorized bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/") {
		case "connect":
			var body struct {
				SessionData string `json:"session_data"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			authorized = body.SessionData == "valid-sess"
			_, _ = w.Write([]byte(`{}`))
		case "is_authorized":
			_ = json.NewEncoder(w).Encode(map[string]any{"authorized": authorized, "user": map[string]any{"id": "99", "username": "alice"}})
		case "disconnect":
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	drv, err := telegrammtproto.NewFactory(telegrammtproto.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "tg-mt-ticket",
		Config:    map[string]any{"api_id": 12345, "api_hash": "hash", "bridge_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	auth, _ := provider.As[provider.AuthPort](drv)
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Fields: map[string]string{"session_data": "bad-sess"},
	}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for unauthorized session_data, got %v", err)
	}
	done, err := auth.SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Fields: map[string]string{"session_data": "valid-sess"},
	})
	if err != nil || done.Kind != domain.AuthStepKindCompleted || done.Method != domain.AuthMethodTicket {
		t.Fatalf("ticket SubmitAuth failed: %+v %v", done, err)
	}
	if h := drv.Health(ctx); h.SessionTier != domain.SessionTierAuthenticated {
		t.Fatalf("expected authenticated tier after ticket auth, got %+v", h)
	}
}
