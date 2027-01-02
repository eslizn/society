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
		case "connect", "disconnect", "logout", "delete_message", "mark_read", "add_chat_members", "remove_chat_members", "promote_chat_member", "restrict_member", "pin_message", "send_reaction", "delete_comment":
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

func TestTelegramMTProtoAuthAndAdminFixes(t *testing.T) {
	ctx := context.Background()
	var (
		currentSess    string
		connectedLog   []string
		gotPassword    string
		gotPromoteUser string
		gotPromoteFlag bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/") {
		case "connect":
			var body struct {
				SessionData string `json:"session_data"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			currentSess = body.SessionData
			connectedLog = append(connectedLog, body.SessionData)
			_, _ = w.Write([]byte(`{}`))
		case "is_authorized":
			authed := currentSess == "live-sess"
			_ = json.NewEncoder(w).Encode(map[string]any{"authorized": authed, "user": map[string]any{"id": "99", "username": "alice"}})
		case "send_code":
			_ = json.NewEncoder(w).Encode(map[string]any{"phone_code_hash": "hash-2fa"})
		case "sign_in":
			_ = json.NewEncoder(w).Encode(map[string]any{"need_password": true, "password_hint": "hint"})
		case "check_password":
			var body struct {
				Password string `json:"password"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotPassword = body.Password
			currentSess = "live-sess"
			// Intentionally omit session_data to exercise ExportSession fallback.
			_ = json.NewEncoder(w).Encode(map[string]any{"user": map[string]any{"id": "99", "username": "alice"}})
		case "export_session":
			_ = json.NewEncoder(w).Encode(map[string]any{"session_data": "live-sess"})
		case "promote_chat_member":
			var body struct {
				UserID  string `json:"user_id"`
				IsAdmin bool   `json:"is_admin"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotPromoteUser = body.UserID
			gotPromoteFlag = body.IsAdmin
			_, _ = w.Write([]byte(`{}`))
		case "disconnect":
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	drv, err := telegrammtproto.NewFactory(telegrammtproto.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "tg-mt-fixes",
		Config:    map[string]any{"api_id": 12345, "api_hash": "hash", "phone_number": "+15551234567", "bridge_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	auth := drv.(provider.AuthPort)

	// CancelAuth invalidates sessionID from authSessions.
	canceled, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodCode})
	if err != nil {
		t.Fatalf("StartAuth(cancel): %v", err)
	}
	if err := auth.CancelAuth(ctx, canceled.SessionID); err != nil {
		t.Fatalf("CancelAuth: %v", err)
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{SessionID: canceled.SessionID, Code: "12345"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("SubmitAuth after CancelAuth err = %v, want ErrNotFound", err)
	}

	// SMS -> 2FA password submitted with bare Secret (empty Kind) must not be hijacked as a ticket.
	ch, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodCode})
	if err != nil {
		t.Fatalf("StartAuth(2FA): %v", err)
	}
	pwStep, err := auth.SubmitAuth(ctx, domain.AuthSubmission{SessionID: ch.SessionID, Code: "12345"})
	if err != nil || pwStep.Kind != domain.AuthStepKindPassword {
		t.Fatalf("expected password step, got %+v %v", pwStep, err)
	}
	done, err := auth.SubmitAuth(ctx, domain.AuthSubmission{SessionID: ch.SessionID, Secret: "my-2fa-pw"})
	if err != nil || done.Kind != domain.AuthStepKindCompleted || gotPassword != "my-2fa-pw" {
		t.Fatalf("2FA bare Secret submit failed: done=%+v err=%v pw=%q", done, err, gotPassword)
	}
	st, _ := auth.SessionState(ctx)
	if st.Patch["session_data"] != "live-sess" {
		t.Fatalf("expected ExportSession fallback session_data=live-sess, got %+v", st)
	}

	// Invalid ticket preserves live online session by reconnecting prevSess.
	connectedLog = nil
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{Kind: domain.AuthStepKindTicket, Secret: "bad-ticket"}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for bad ticket, got %v", err)
	}
	if len(connectedLog) < 2 || connectedLog[len(connectedLog)-1] != "live-sess" || currentSess != "live-sess" {
		t.Fatalf("expected reconnect to live-sess, log=%v current=%q", connectedLog, currentSess)
	}

	// MutateRoomMembers(SetAdmin).
	res, err := drv.(provider.RoomPort).MutateRoomMembers(ctx, provider.MutateRoomMembersRequest{
		Room:      domain.RoomSubject("-1001"),
		Action:    domain.MemberMutationSetAdmin,
		MemberIDs: []string{"1001"},
	})
	if err != nil || len(res.SucceededIDs) != 1 || gotPromoteUser != "1001" || !gotPromoteFlag {
		t.Fatalf("SetAdmin failed: res=%+v err=%v user=%q flag=%v", res, err, gotPromoteUser, gotPromoteFlag)
	}

	// EntityReadSelf: GetEntity(SubjectSelf) and ListEntities(SubjectSelf).
	selfEnt, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
	if err != nil || selfEnt.Subject.Kind != domain.SubjectSelf || selfEnt.Handle != "@alice" {
		t.Fatalf("GetEntity(SubjectSelf) failed: %+v %v", selfEnt, err)
	}
	selfList, err := drv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSelf})
	if err != nil || len(selfList.Entities) != 1 || selfList.Entities[0].Handle != "@alice" {
		t.Fatalf("ListEntities(SubjectSelf) failed: %+v %v", selfList, err)
	}

	// Canceled 2FA session receiving bare Secret must NOT forward password as session_data to /connect.
	ch2, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodCode})
	if err != nil {
		t.Fatalf("StartAuth(2FA-cancel): %v", err)
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{SessionID: ch2.SessionID, Code: "12345"}); err != nil {
		t.Fatalf("SubmitAuth(code): %v", err)
	}
	if err := auth.CancelAuth(ctx, ch2.SessionID); err != nil {
		t.Fatalf("CancelAuth(2FA): %v", err)
	}
	connectedLog = nil
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{SessionID: ch2.SessionID, Secret: "super-secret-2fa"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for canceled 2FA bare Secret, got %v", err)
	}
	if len(connectedLog) != 0 {
		t.Fatalf("canceled 2FA password leaked to /connect: %v", connectedLog)
	}

	// Failed ticket with canceled ctx still restores prevSess via detached context.
	connectedLog = nil
	canceledCtx, cancelFn := context.WithCancel(ctx)
	cancelFn()
	if _, err := auth.SubmitAuth(canceledCtx, domain.AuthSubmission{Kind: domain.AuthStepKindTicket, Secret: "other-sess"}); err == nil {
		t.Fatal("expected error for canceled ticket SubmitAuth")
	}
	if len(connectedLog) > 0 && currentSess != "live-sess" {
		t.Fatalf("expected detached restorePrev to keep live-sess, got current=%q log=%v", currentSess, connectedLog)
	}
}
