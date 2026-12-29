package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/testing/societytest"
)

type tgMockServer struct {
	mu             sync.Mutex
	calls          []string
	lastBody       map[string]map[string]any
	nextMsgID      int64
	forceStatus    int
	forceEnv       *tgEnvelope
	updates        []tgUpdate
	fileContent    []byte
	captureUploads bool
}

func newTGMockServer() (*tgMockServer, *httptest.Server) {
	m := &tgMockServer{
		lastBody:    make(map[string]map[string]any),
		nextMsgID:   100,
		fileContent: []byte("telegram-binary-payload"),
	}
	srv := httptest.NewServer(http.HandlerFunc(m.handle))
	return m, srv
}

func (m *tgMockServer) handle(w http.ResponseWriter, r *http.Request) {
	// Serve /file/bot<token>/<path>
	if strings.HasPrefix(r.URL.Path, "/file/bot") {
		m.mu.Lock()
		data := append([]byte(nil), m.fileContent...)
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(data)
		return
	}

	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) < 2 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	method := parts[1]

	m.mu.Lock()
	m.calls = append(m.calls, method)
	forceStatus := m.forceStatus
	forceEnv := m.forceEnv
	capture := m.captureUploads
	m.mu.Unlock()

	if forceStatus > 0 && method != "getMe" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(forceStatus)
		if forceEnv != nil {
			_ = json.NewEncoder(w).Encode(forceEnv)
		}
		return
	}

	var bodyMap map[string]any
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(8 << 20); err == nil {
			bodyMap = map[string]any{
				"chat_id": r.FormValue("chat_id"),
			}
			for field, headers := range r.MultipartForm.File {
				bodyMap["file_field"] = field
				if capture && len(headers) > 0 {
					if f, err := headers[0].Open(); err == nil {
						if b, err := io.ReadAll(f); err == nil {
							m.mu.Lock()
							m.fileContent = b
							m.mu.Unlock()
						}
						_ = f.Close()
					}
				}
			}
		}
	} else {
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &bodyMap)
		}
	}

	m.mu.Lock()
	m.lastBody[method] = bodyMap
	m.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	writeOK := func(res any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": res})
	}

	parseChatNum := func(v any, fallback int64) int64 {
		switch x := v.(type) {
		case string:
			if n, err := strconv.ParseInt(x, 10, 64); err == nil {
				return n
			}
		case float64:
			return int64(x)
		}
		return fallback
	}

	switch method {
	case "getMe":
		writeOK(tgUser{ID: 777, IsBot: true, FirstName: "SocietyBot", Username: "society_test_bot"})
	case "sendMessage", "sendPhoto", "sendVideo", "sendAudio", "sendDocument":
		m.mu.Lock()
		m.nextMsgID++
		id := m.nextMsgID
		m.mu.Unlock()
		text, _ := bodyMap["text"].(string)
		caption, _ := bodyMap["caption"].(string)
		cid := parseChatNum(bodyMap["chat_id"], 4242)
		msg := tgMessage{
			MessageID: id,
			From:      &tgUser{ID: 777, IsBot: true, Username: "society_test_bot"},
			Chat:      tgChat{ID: cid, Type: "private", FirstName: "Alice", Username: "alice"},
			Date:      1735000000,
			Text:      text,
			Caption:   caption,
		}
		if replyID, ok := bodyMap["reply_to_message_id"].(float64); ok && replyID > 0 {
			msg.ReplyToMessage = &tgMessage{MessageID: int64(replyID)}
		}
		switch method {
		case "sendPhoto":
			msg.Photo = []tgPhotoSize{{FileID: "tg-photo-file-1", Width: 640, Height: 480, FileSize: 1024}}
		case "sendVideo":
			msg.Video = &tgVideo{FileID: "tg-video-file-1", MimeType: "video/mp4", FileSize: 4096}
		case "sendDocument":
			msg.Document = &tgDocument{FileID: "tg-doc-file-1", FileName: "doc.txt", MimeType: "text/plain", FileSize: 12}
		}
		writeOK(msg)
	case "editMessageText":
		text, _ := bodyMap["text"].(string)
		msgID, _ := bodyMap["message_id"].(float64)
		cid := parseChatNum(bodyMap["chat_id"], 4242)
		writeOK(tgMessage{
			MessageID: int64(msgID),
			Chat:      tgChat{ID: cid, Type: "private", FirstName: "Alice"},
			Date:      1735000000,
			EditDate:  1735000060,
			Text:      text,
		})
	case "deleteMessage", "setChatTitle", "setChatDescription", "pinChatMessage", "unpinChatMessage",
		"banChatMember", "unbanChatMember", "restrictChatMember", "setMessageReaction":
		writeOK(true)
	case "forwardMessage":
		m.mu.Lock()
		m.nextMsgID++
		id := m.nextMsgID
		m.mu.Unlock()
		cid := parseChatNum(bodyMap["chat_id"], 9999)
		writeOK(tgMessage{
			MessageID: id,
			Chat:      tgChat{ID: cid, Type: "supergroup", Title: "Dest Group"},
			Date:      1735000010,
			Text:      "forwarded",
		})
	case "getChat":
		chatID, _ := bodyMap["chat_id"].(string)
		if chatID == "tck-nonexistent-contact-id" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(tgEnvelope{OK: false, ErrorCode: 400, Description: "Bad Request: chat not found"})
			return
		}
		if chatID == "4242" {
			writeOK(tgChat{ID: 4242, Type: "private", FirstName: "Alice", Username: "alice", Bio: "Builder"})
		} else {
			writeOK(tgChat{ID: -1001234, Type: "supergroup", Title: "Core Team", Description: "Announcements here"})
		}
	case "getChatMemberCount":
		writeOK(15)
	case "getChatAdministrators":
		writeOK([]tgChatMember{
			{Status: "creator", User: tgUser{ID: 1, FirstName: "Founder", Username: "founder"}, CustomTitle: "Boss"},
			{Status: "administrator", User: tgUser{ID: 2, FirstName: "Mod", Username: "mod"}},
		})
	case "getFile":
		m.mu.Lock()
		sz := int64(len(m.fileContent))
		m.mu.Unlock()
		writeOK(tgFile{FileID: "tg-doc-file-1", FileSize: sz, FilePath: "documents/doc.txt"})
	case "getUpdates":
		m.mu.Lock()
		upds := m.updates
		m.updates = nil
		m.mu.Unlock()
		writeOK(upds)
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(tgEnvelope{OK: false, ErrorCode: 404, Description: "Not Found: method"})
	}
}

func TestTelegramBotDescriptorAndLifecycle(t *testing.T) {
	_, srv := newTGMockServer()
	defer srv.Close()

	factory := NewBotFactory(WithBotHTTPClient(srv.Client()))
	desc := factory.Descriptor()
	if desc.Type != BotProviderType || desc.Platform != Platform {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}
	secrets := provider.SecretFieldNames(desc.ConfigSchema)
	if !secrets["bot_token"] || !secrets["webhook_secret"] {
		t.Fatalf("expected bot_token and webhook_secret to be secret, got %v", secrets)
	}
	for _, es := range desc.ExtraSchemas {
		if err := domain.ValidateExtraKey(es.Key); err != nil {
			t.Fatalf("invalid extra schema key %q: %v", es.Key, err)
		}
	}

	ctx := context.Background()
	drv, err := factory.NewDriver(ctx, provider.AccountConfig{
		AccountID: "tg-bot-1",
		Config: map[string]any{
			"bot_token":          "123456:TESTTOKEN",
			"api_base_url":       srv.URL,
			"webhook_secret":     "super-secret",
			"default_channel_id": "@mychannel",
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}

	if drv.Health(ctx).Status != domain.AccountStatusStopped {
		t.Fatalf("expected stopped before Start")
	}
	if rep := drv.ResolveCapabilities(ctx); rep.ActiveCaps.Len() != 0 {
		t.Fatalf("expected empty ActiveCaps when stopped")
	}

	// Idempotent Start
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("second Start: %v", err)
	}
	if drv.Health(ctx).Status != domain.AccountStatusOnline {
		t.Fatalf("expected online after Start, got %v", drv.Health(ctx))
	}
	rep := drv.ResolveCapabilities(ctx)
	if !rep.Has(capability.MessagingSend) || !rep.Has(capability.WebhookInbound) {
		t.Fatalf("expected active messaging and webhook caps")
	}

	// Idempotent Stop
	if err := drv.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := drv.Stop(ctx); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	if drv.Health(ctx).Status != domain.AccountStatusStopped {
		t.Fatalf("expected stopped after Stop")
	}
}

func TestTelegramBotAllPorts(t *testing.T) {
	mockSrv, srv := newTGMockServer()
	defer srv.Close()

	factory := NewBotFactory(WithBotHTTPClient(srv.Client()))
	ctx := context.Background()
	drv, err := factory.NewDriver(ctx, provider.AccountConfig{
		AccountID: "tg-bot-ports",
		Config: map[string]any{
			"bot_token":          "123456:TESTTOKEN",
			"api_base_url":       srv.URL,
			"webhook_secret":     "wh-secret",
			"default_channel_id": "-100999",
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer drv.Stop(ctx)

	// 1. MessagingPort
	msgPort := drv.(provider.MessagingPort)
	sent, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{
		TargetID: "4242",
		Kind:     domain.MessageKindText,
		Text:     "<b>Hello</b>",
		Extras: domain.Extras{
			"telegram.parse_mode": "HTML",
			"telegram.reply_markup": map[string]any{
				"inline_keyboard": [][]map[string]any{{{"text": "Open", "url": "https://example.com"}}},
			},
		},
	})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if sent.MessageID == "" || sent.Text != "<b>Hello</b>" {
		t.Fatalf("unexpected sent msg: %+v", sent)
	}
	mockSrv.mu.Lock()
	if mockSrv.lastBody["sendMessage"]["parse_mode"] != "HTML" || mockSrv.lastBody["sendMessage"]["reply_markup"] == nil {
		t.Fatalf("expected parse_mode and reply_markup forwarded, got %+v", mockSrv.lastBody["sendMessage"])
	}
	mockSrv.mu.Unlock()

	reply, err := msgPort.ReplyMessage(ctx, provider.ReplyMessageRequest{
		TargetID:         "4242",
		ReplyToMessageID: sent.MessageID,
		Kind:             domain.MessageKindText,
		Text:             "Replying!",
	})
	if err != nil || reply.ReplyToMessageID != sent.MessageID {
		t.Fatalf("ReplyMessage failed: %+v, err=%v", reply, err)
	}

	edited, err := msgPort.EditMessage(ctx, provider.EditMessageRequest{
		TargetID:  "4242",
		MessageID: sent.MessageID,
		Text:      "Updated text",
	})
	if err != nil || !edited.IsEdited || edited.Text != "Updated text" {
		t.Fatalf("EditMessage failed: %+v, err=%v", edited, err)
	}

	fwds, err := msgPort.ForwardMessage(ctx, provider.ForwardMessageRequest{
		SourceTargetID:       "4242",
		MessageID:            sent.MessageID,
		DestinationTargetIDs: []string{"9999"},
	})
	if err != nil || len(fwds) != 1 {
		t.Fatalf("ForwardMessage failed: %+v, err=%v", fwds, err)
	}

	if err := msgPort.RecallMessage(ctx, provider.RecallMessageRequest{TargetID: "4242", MessageID: sent.MessageID}); err != nil {
		t.Fatalf("RecallMessage: %v", err)
	}

	// Unsupported capability check with remediation
	if _, err := msgPort.ListMessages(ctx, provider.ListMessagesRequest{TargetID: "4242"}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability, got %v", err)
	} else if de, ok := domain.AsDomainError(err); !ok || de.Remediation == "" {
		t.Fatalf("expected remediation on unsupported error, got %+v", de)
	}

	// 2. DirectoryPort
	dirPort := drv.(provider.DirectoryPort)
	contact, err := dirPort.GetContact(ctx, "4242")
	if err != nil || contact.Handle != "@alice" {
		t.Fatalf("GetContact: %+v, err=%v", contact, err)
	}
	targets, err := dirPort.ListTargets(ctx, provider.ListTargetsRequest{})
	if err != nil || len(targets.Targets) == 0 {
		t.Fatalf("ListTargets: %+v, err=%v", targets, err)
	}

	// 3. RoomModerationPort
	roomPort := drv.(provider.RoomModerationPort)
	room, err := roomPort.GetRoom(ctx, "-1001234")
	if err != nil || room.Topic != "Core Team" || room.MemberCount != 15 {
		t.Fatalf("GetRoom: %+v, err=%v", room, err)
	}
	members, err := roomPort.ListRoomMembers(ctx, provider.ListRoomMembersRequest{RoomID: "-1001234"})
	if err != nil || len(members.Members) != 2 {
		t.Fatalf("ListRoomMembers: %+v, err=%v", members, err)
	}
	if _, err := roomPort.SetRoomTopic(ctx, "-1001234", "New Title"); err != nil {
		t.Fatalf("SetRoomTopic: %v", err)
	}
	if pinned, err := roomPort.PinMessage(ctx, provider.PinMessageRequest{TargetID: "-1001234", MessageID: sent.MessageID, Pinned: true}); err != nil || !pinned {
		t.Fatalf("PinMessage: pinned=%v err=%v", pinned, err)
	}
	if res, err := roomPort.RestrictMember(ctx, provider.RestrictMemberRequest{
		RoomID:      "-1001234",
		MemberID:    "555",
		Restriction: domain.MemberRestrictionKindMute,
		Duration:    5 * time.Minute,
	}); err != nil || !res.Applied || res.ExpiresAt.IsZero() {
		t.Fatalf("RestrictMember(mute): %+v, err=%v", res, err)
	}
	if res, err := roomPort.RestrictMember(ctx, provider.RestrictMemberRequest{
		RoomID:      "-1001234",
		MemberID:    "555",
		Restriction: domain.MemberRestrictionKindBan,
	}); err != nil || !res.Applied {
		t.Fatalf("RestrictMember(ban): %+v, err=%v", res, err)
	}

	// 4. PublishingPort (text + photo + video + delete)
	pubPort := drv.(provider.PublishingPort)
	pub, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Title: "Release v2",
		Body:  "Live now!",
	})
	if err != nil || pub.Status != domain.PublishStatusPublished {
		t.Fatalf("PublishContent: %+v, err=%v", pub, err)
	}
	if got, err := pubPort.GetPublishStatus(ctx, pub.PublicationID); err != nil || got.RemoteID != pub.RemoteID {
		t.Fatalf("GetPublishStatus: %+v, err=%v", got, err)
	}
	if _, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{
		Kind:  domain.ContentKindVideo,
		Body:  "Watch demo",
		Media: []domain.MediaRef{{RemoteURL: "https://cdn.example.com/demo.mp4", MimeType: "video/mp4"}},
	}); err != nil {
		t.Fatalf("PublishContent(video): %v", err)
	}
	if err := pubPort.DeletePublication(ctx, provider.DeletePublicationRequest{PublicationID: pub.PublicationID}); err != nil {
		t.Fatalf("DeletePublication: %v", err)
	}

	// 5. EngagementPort
	engPort := drv.(provider.EngagementPort)
	if active, err := engPort.SetReaction(ctx, provider.SetReactionRequest{
		TargetID:  "4242",
		SubjectID: sent.MessageID,
		Reaction:  "👍",
		Active:    true,
	}); err != nil || !active {
		t.Fatalf("SetReaction: active=%v err=%v", active, err)
	}

	// 6. MediaPort (multipart upload + getFile download + resolve)
	mediaPort := drv.(provider.MediaPort)
	uploaded, err := mediaPort.UploadMedia(ctx, provider.UploadMediaRequest{
		Ref: domain.MediaRef{
			InlineBytes: []byte("hello world!"),
			Filename:    "doc.txt",
			MimeType:    "text/plain",
		},
	})
	if err != nil {
		t.Fatalf("UploadMedia: %v", err)
	}
	fid, ok := uploaded.Extras.GetString("telegram.file_id")
	if !ok || fid != "tg-doc-file-1" {
		t.Fatalf("expected telegram.file_id=tg-doc-file-1, got %+v", uploaded.Extras)
	}
	resolved, err := mediaPort.ResolveMediaRef(ctx, uploaded)
	if err != nil {
		t.Fatalf("ResolveMediaRef: %v", err)
	}
	if resolved.RemoteURL != "" || strings.Contains(resolved.RemoteURL, "TESTTOKEN") {
		t.Fatalf("expected ResolveMediaRef to omit token-bearing RemoteURL, got %q", resolved.RemoteURL)
	}
	if fp, _ := resolved.Extras.GetString("telegram.file_path"); fp != "documents/doc.txt" || resolved.Filename != "doc.txt" {
		t.Fatalf("expected file_path/filename populated, got %+v", resolved)
	}
	rc, meta, err := mediaPort.DownloadMedia(ctx, uploaded)
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}
	gotBytes, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(gotBytes) != "telegram-binary-payload" || meta.Filename != "doc.txt" {
		t.Fatalf("DownloadMedia mismatch: data=%q meta=%+v", string(gotBytes), meta)
	}

	// 7. WebhookInboundPort
	whPort := drv.(provider.WebhookInboundPort)
	if whPort.WebhookSpec().VerifyHeader != "X-Telegram-Bot-Api-Secret-Token" {
		t.Fatalf("unexpected verify header: %+v", whPort.WebhookSpec())
	}
	// Wrong secret rejected with ErrPermissionDenied
	if _, err := whPort.HandleWebhook(ctx, provider.WebhookRequest{
		Method:  http.MethodPost,
		Headers: http.Header{"X-Telegram-Bot-Api-Secret-Token": []string{"wrong"}},
		Body:    []byte(`{"update_id":1}`),
	}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for invalid webhook secret, got %v", err)
	}
	// Valid update emits EventEnvelope
	updateJSON := `{"update_id":501,"message":{"message_id":88,"from":{"id":4242,"first_name":"Alice","username":"alice"},"chat":{"id":4242,"type":"private","first_name":"Alice"},"date":1735000100,"text":"ping from webhook"}}`
	resp, err := whPort.HandleWebhook(ctx, provider.WebhookRequest{
		Method:  http.MethodPost,
		Headers: http.Header{"X-Telegram-Bot-Api-Secret-Token": []string{"wh-secret"}},
		Body:    []byte(updateJSON),
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("HandleWebhook valid: resp=%+v err=%v", resp, err)
	}
	select {
	case ev := <-drv.Events():
		if ev.Topic != "event.inbound.message" || ev.Message == nil || ev.Message.Text != "ping from webhook" {
			t.Fatalf("unexpected webhook event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for webhook event")
	}
}

func TestTelegramBotLongPollingAndErrorMapping(t *testing.T) {
	mockSrv, srv := newTGMockServer()
	defer srv.Close()

	mockSrv.updates = []tgUpdate{
		{
			UpdateID: 77,
			Message: &tgMessage{
				MessageID: 301,
				From:      &tgUser{ID: 55, FirstName: "Poller"},
				Chat:      tgChat{ID: 55, Type: "private", FirstName: "Poller"},
				Date:      1735000200,
				Text:      "polled update",
			},
		},
	}

	factory := NewBotFactory(WithBotHTTPClient(srv.Client()))
	ctx := context.Background()
	drv, err := factory.NewDriver(ctx, provider.AccountConfig{
		AccountID: "tg-bot-poll",
		Config: map[string]any{
			"bot_token":        "123456:POLLTOKEN",
			"api_base_url":     srv.URL,
			"poll_interval_ms": 20,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	select {
	case ev := <-drv.Events():
		if ev.Topic != "event.inbound.message" || ev.Message == nil || ev.Message.Text != "polled update" {
			t.Fatalf("unexpected polled event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for polled event")
	}

	// Test HTTP error mapping: 401, 403, 404, 429 (with retry_after), 502
	msgPort := drv.(provider.MessagingPort)
	cases := []struct {
		name      string
		status    int
		env       *tgEnvelope
		wantErr   error
		retryable bool
		retryMin  time.Duration
	}{
		{"401", 401, &tgEnvelope{OK: false, ErrorCode: 401, Description: "Unauthorized"}, domain.ErrAuthRequired, false, 0},
		{"403", 403, &tgEnvelope{OK: false, ErrorCode: 403, Description: "Forbidden: bot was blocked"}, domain.ErrPermissionDenied, false, 0},
		{"404", 404, &tgEnvelope{OK: false, ErrorCode: 404, Description: "Not Found"}, domain.ErrNotFound, false, 0},
		{"429", 429, &tgEnvelope{OK: false, ErrorCode: 429, Description: "Too Many Requests", Parameters: &tgResponseParameters{RetryAfter: 12}}, domain.ErrRateLimited, true, 12 * time.Second},
		{"502", 502, &tgEnvelope{OK: false, ErrorCode: 502, Description: "Bad Gateway"}, domain.ErrUpstreamTemporary, true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mockSrv.mu.Lock()
			mockSrv.forceStatus = tc.status
			mockSrv.forceEnv = tc.env
			mockSrv.mu.Unlock()

			_, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{
				TargetID: "55",
				Kind:     domain.MessageKindText,
				Text:     "hi",
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("status %d: got err %v, want %v", tc.status, err, tc.wantErr)
			}
			if domain.IsRetryable(err) != tc.retryable {
				t.Fatalf("status %d: retryable=%v, want %v", tc.status, domain.IsRetryable(err), tc.retryable)
			}
			if tc.retryMin > 0 && domain.RetryAfterOf(err) < tc.retryMin {
				t.Fatalf("status %d: retryAfter=%v, want >= %v", tc.status, domain.RetryAfterOf(err), tc.retryMin)
			}
		})
	}

	if err := drv.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestTelegramMTProtoFullAuth2FAAndPorts(t *testing.T) {
	tr := NewInMemoryMTProtoTransport(
		WithExpectedCode("654321"),
		WithTwoFactorPassword("cloud-pass-2fa", "my pet"),
	)
	factory := NewMTProtoFactory(WithMTProtoTransportFactory(func(cfg provider.AccountConfig) MTProtoTransport {
		return tr
	}))

	desc := factory.Descriptor()
	if desc.Type != MTProtoProviderType {
		t.Fatalf("unexpected type %q", desc.Type)
	}
	secrets := provider.SecretFieldNames(desc.ConfigSchema)
	if !secrets["api_hash"] || !secrets["session_data"] {
		t.Fatalf("expected api_hash and session_data to be secret, got %v", secrets)
	}

	ctx := context.Background()
	drv, err := factory.NewDriver(ctx, provider.AccountConfig{
		AccountID: "tg-mt-1",
		Config: map[string]any{
			"api_id":             12345,
			"api_hash":           "abcdef0123456789",
			"phone_number":       "+15551234567",
			"default_channel_id": "-100300",
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer drv.Stop(ctx)

	// Starts in auth_required when no session_data is provided.
	if drv.Health(ctx).Status != domain.AccountStatusAuthRequired {
		t.Fatalf("expected auth_required, got %v", drv.Health(ctx).Status)
	}
	rep := drv.ResolveCapabilities(ctx)
	if rep.Has(capability.MessagingSend) || !rep.Has(capability.AuthCode) {
		t.Fatalf("expected messaging disabled and auth.code active while unauthenticated")
	}

	authPort := drv.(provider.AuthPort)
	ch1, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: "code"})
	if err != nil || ch1.Kind != domain.AuthStepKindSMSCode {
		t.Fatalf("StartAuth: %+v, err=%v", ch1, err)
	}

	watchCtx, cancelWatch := context.WithTimeout(ctx, 2*time.Second)
	defer cancelWatch()
	watchCh, err := authPort.WatchAuth(watchCtx, ch1.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	initial := <-watchCh
	if initial.Kind != domain.AuthStepKindSMSCode {
		t.Fatalf("expected initial SMSCode frame, got %+v", initial)
	}

	// Wrong code returns ErrAuthRequired
	if _, err := authPort.SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch1.SessionID,
		Kind:      domain.AuthStepKindSMSCode,
		Code:      "000000",
	}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for wrong code, got %v", err)
	}

	// Correct code transitions to 2FA Password challenge
	ch2, err := authPort.SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch1.SessionID,
		Kind:      domain.AuthStepKindSMSCode,
		Code:      "654321",
	})
	if err != nil || ch2.Kind != domain.AuthStepKindPassword {
		t.Fatalf("SubmitAuth(code) -> expected 2FA password step, got %+v err=%v", ch2, err)
	}
	if step := <-watchCh; step.Kind != domain.AuthStepKindPassword {
		t.Fatalf("WatchAuth expected password step, got %+v", step)
	}

	// Correct 2FA password completes auth
	ch3, err := authPort.SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch1.SessionID,
		Kind:      domain.AuthStepKindPassword,
		Secret:    "cloud-pass-2fa",
	})
	if err != nil || ch3.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("SubmitAuth(password): %+v, err=%v", ch3, err)
	}
	if step := <-watchCh; step.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("WatchAuth expected completed step, got %+v", step)
	}
	if drv.Health(ctx).Status != domain.AccountStatusOnline {
		t.Fatalf("expected online after 2FA, got %v", drv.Health(ctx).Status)
	}

	// ExportSession & verify Messaging / Directory / RoomMod / Publishing / Engagement
	mtDrv := drv.(*MTProtoDriver)
	exportedSession, err := mtDrv.ExportSession(ctx)
	if err != nil || exportedSession == "" {
		t.Fatalf("ExportSession: %q, err=%v", exportedSession, err)
	}

	msgPort := drv.(provider.MessagingPort)
	sent, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{TargetID: "1001", Kind: domain.MessageKindText, Text: "Hello MTProto"})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if hist, err := msgPort.ListMessages(ctx, provider.ListMessagesRequest{TargetID: "1001", PageSize: 10}); err != nil || len(hist.Messages) != 1 {
		t.Fatalf("ListMessages: %+v, err=%v", hist, err)
	}
	if err := msgPort.MarkRead(ctx, provider.MarkReadRequest{TargetID: "1001", UpToMessageID: sent.MessageID}); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}

	dirPort := drv.(provider.DirectoryPort)
	if syncRes, err := dirPort.SyncDirectory(ctx, provider.SyncDirectoryRequest{IncludeContacts: true, IncludeRooms: true}); err != nil || syncRes.ContactsSynced < 2 {
		t.Fatalf("SyncDirectory: %+v, err=%v", syncRes, err)
	}

	roomPort := drv.(provider.RoomModerationPort)
	if _, err := roomPort.AddRoomMembers(ctx, provider.AddRoomMembersRequest{RoomID: "-100200", MemberIDs: []string{"1003"}}); err != nil {
		t.Fatalf("AddRoomMembers: %v", err)
	}
	if _, err := roomPort.SetRoomTopic(ctx, "-100200", "MTProto Squad"); err != nil {
		t.Fatalf("SetRoomTopic: %v", err)
	}

	pubPort := drv.(provider.PublishingPort)
	pub, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindPost, Title: "Update", Body: "Channel broadcast"})
	if err != nil {
		t.Fatalf("PublishContent: %v", err)
	}
	engPort := drv.(provider.EngagementPort)
	if _, err := engPort.ReplyComment(ctx, provider.ReplyCommentRequest{ContentID: pub.PublicationID, Text: "Nice!"}); err != nil {
		t.Fatalf("ReplyComment: %v", err)
	}
	if list, err := engPort.ListComments(ctx, provider.ListCommentsRequest{ContentID: pub.PublicationID}); err != nil || len(list.Comments) != 1 {
		t.Fatalf("ListComments: %+v, err=%v", list, err)
	}

	// FloodWait -> ErrRateLimited with RetryAfter
	tr.SetFloodWait(15 * time.Second)
	if _, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{TargetID: "1001", Text: "flood"}); !errors.Is(err, domain.ErrRateLimited) || domain.RetryAfterOf(err) != 15*time.Second {
		t.Fatalf("expected ErrRateLimited(15s), got %v", err)
	}
	tr.SetFloodWait(0)

	// Re-login directly with exportedSession
	drv2, err := NewMTProtoFactory().NewDriver(ctx, provider.AccountConfig{
		AccountID: "tg-mt-resumed",
		Config: map[string]any{
			"api_id":                  12345,
			"api_hash":                "abcdef0123456789",
			"session_data":            exportedSession,
			"use_in_memory_transport": true,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver(resumed): %v", err)
	}
	if err := drv2.Start(ctx); err != nil {
		t.Fatalf("Start(resumed): %v", err)
	}
	if drv2.Health(ctx).Status != domain.AccountStatusOnline {
		t.Fatalf("expected resumed driver to start directly online, got %v", drv2.Health(ctx).Status)
	}
	_ = drv2.Stop(ctx)

	// Logout
	if err := authPort.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if drv.Health(ctx).Status != domain.AccountStatusLoggedOut {
		t.Fatalf("expected logged_out after Logout, got %v", drv.Health(ctx).Status)
	}
}

func TestTelegramMTProtoJSONBridgeOverHTTPTest(t *testing.T) {
	var hitCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/connect", "/disconnect":
			_, _ = w.Write([]byte(`{}`))
		case "/is_authorized":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"authorized": true,
				"user":       MTProtoUser{ID: "700", Username: "bridge_user"},
			})
		case "/send_message":
			_ = json.NewEncoder(w).Encode(MTProtoMessage{
				MessageID:  "901",
				ChatID:     "1001",
				Text:       "via json bridge",
				IsOutgoing: true,
			})
		default:
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(tgEnvelope{
				OK:          false,
				ErrorCode:   429,
				Description: "FLOOD_WAIT_5",
				Parameters:  &tgResponseParameters{RetryAfter: 5},
			})
		}
	}))
	defer srv.Close()

	factory := NewMTProtoFactory(WithMTProtoHTTPClient(srv.Client()))
	ctx := context.Background()
	drv, err := factory.NewDriver(ctx, provider.AccountConfig{
		AccountID: "tg-mt-bridge",
		Config: map[string]any{
			"api_id":     99999,
			"api_hash":   "hash-bridge",
			"bridge_url": srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer drv.Stop(ctx)

	msgPort := drv.(provider.MessagingPort)
	msg, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{TargetID: "1001", Text: "via json bridge"})
	if err != nil || msg.MessageID != "901" {
		t.Fatalf("SendMessage via JSON bridge: %+v, err=%v", msg, err)
	}
	if _, err := drv.(provider.DirectoryPort).ListTargets(ctx, provider.ListTargetsRequest{}); !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited from bridge 429, got %v", err)
	}
	if hitCount.Load() < 3 {
		t.Fatalf("expected bridge HTTP calls, got %d", hitCount.Load())
	}
}

func TestTelegramBotTCK(t *testing.T) {
	mockSrv, srv := newTGMockServer()
	defer srv.Close()
	mockSrv.captureUploads = true

	secret := "tck-tg-webhook-secret"
	whBody := []byte(`{"update_id":9001,"message":{"message_id":77,"from":{"id":4242,"first_name":"Alice","username":"alice"},"chat":{"id":4242,"type":"private","first_name":"Alice"},"date":1735000100,"text":"hello tck webhook"}}`)

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewBotFactory(WithBotHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "tck-tg-bot",
			Config: map[string]any{
				"bot_token":          "123456:TCKTOKEN",
				"api_base_url":       srv.URL,
				"webhook_secret":     secret,
				"default_channel_id": "-1001234",
			},
		},
		TargetID:       "4242",
		SecondTargetID: "9999",
		ContactID:      "4242",
		RoomID:         "-1001234",
		WebhookSecret:  secret,
		WebhookRequest: &provider.WebhookRequest{
			Method:  http.MethodPost,
			Headers: http.Header{"X-Telegram-Bot-Api-Secret-Token": []string{secret}},
			Body:    whBody,
		},
		ExpectWebhookEvent: true,
	})
}

func TestTelegramMTProtoTCK(t *testing.T) {
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewMTProtoFactory(WithMTProtoTransportFactory(func(cfg provider.AccountConfig) MTProtoTransport {
			return NewInMemoryMTProtoTransport(WithExpectedCode("123456"))
		})),
		AccountConfig: provider.AccountConfig{
			AccountID: "tck-tg-mtproto",
			Config: map[string]any{
				"api_id":             12345,
				"api_hash":           "tck-api-hash",
				"phone_number":       "+15551234567",
				"default_channel_id": "-100300",
			},
		},
		AuthMethod:     "code",
		AuthCode:       "123456",
		TargetID:       "1001",
		SecondTargetID: "-100200",
		ContactID:      "1001",
		RoomID:         "-100200",
	})
}

func TestTelegramMTProtoExplicitFallbackGuard(t *testing.T) {
	ctx := context.Background()
	host := provider.HostServices{}
	baseCfg := provider.AccountConfig{
		AccountID: "mt-guard",
		Config: map[string]any{
			"api_id":   12345,
			"api_hash": "hash",
		},
	}

	// Default factory MUST reject missing bridge_url instead of silently simulating.
	f := NewMTProtoFactory()
	if _, err := f.NewDriver(ctx, baseCfg, host); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected domain.ErrInvalidArgument without bridge_url or opt-in, got %v", err)
	}

	// Explicit config.use_in_memory_transport=true MUST succeed.
	simCfg := baseCfg
	simCfg.Config = map[string]any{
		"api_id":                  12345,
		"api_hash":                "hash",
		"use_in_memory_transport": true,
	}
	if _, err := f.NewDriver(ctx, simCfg, host); err != nil {
		t.Fatalf("expected opt-in use_in_memory_transport=true to succeed, got %v", err)
	}

	// Explicit factory option WithAllowInMemoryFallback(true) MUST also succeed.
	fSim := NewMTProtoFactory(WithAllowInMemoryFallback(true))
	if _, err := fSim.NewDriver(ctx, baseCfg, host); err != nil {
		t.Fatalf("expected WithAllowInMemoryFallback(true) to succeed, got %v", err)
	}
}
