package feature_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.laravel.com/laraveltest"

	"app/services"
	"app/telegram"
)

type telegramCall struct {
	Method string
	Body   map[string]any
}

type telegramFake struct {
	server                  *httptest.Server
	mu                      sync.Mutex
	calls                   []telegramCall
	botID                   int64
	botUsername             string
	canReadAllGroupMessages bool
	chatID                  int64
	chatType                string
	chatTitle               string
	chatUsername            string
	chatProtected           bool
	memberStatus            string
	memberCanPost           bool
	memberCanDelete         bool
	memberCanRestrict       bool
	memberCanPin            bool
	memberCanSend           bool
	memberCanSendMedia      bool
	memberStatusByUser      map[int64]string
	failAttachments         bool
	failSetWebhook          bool
	failDeleteWebhook       bool
	rateLimitSends          bool
	rateLimitSendMessage    bool
	dropSends               bool
}

func newTelegramFake(t *testing.T) *telegramFake {
	t.Helper()

	fake := &telegramFake{
		botID:              777000111,
		botUsername:        "my_test_bot",
		chatID:             -1001234567,
		chatType:           "channel",
		chatTitle:          "Public Channel",
		chatUsername:       "publicchan",
		memberStatus:       "administrator",
		memberCanPost:      true,
		memberCanSend:      true,
		memberCanSendMedia: true,
		memberStatusByUser: map[int64]string{},
	}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.handle))
	t.Cleanup(fake.server.Close)

	return fake
}

func (f *telegramFake) install(client *laraveltest.Client) {
	services.From(client.Context()).Telegram = &telegram.Client{
		BaseURL: f.server.URL,
		HTTP:    f.server.Client(),
	}
}

func (f *telegramFake) callsFor(method string) []telegramCall {
	f.mu.Lock()
	defer f.mu.Unlock()

	calls := []telegramCall{}
	for _, call := range f.calls {
		if call.Method == method {
			calls = append(calls, call)
		}
	}

	return calls
}

func writeJSON(w http.ResponseWriter, status int, payload string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprint(w, payload)
}

func (f *telegramFake) handle(w http.ResponseWriter, r *http.Request) {
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]

	body := map[string]any{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(8 << 20); err == nil && r.MultipartForm != nil {
			for k, vals := range r.MultipartForm.Value {
				if len(vals) > 0 {
					body[k] = vals[0]
				}
			}
			for field, files := range r.MultipartForm.File {
				if len(files) > 0 {
					body["file_field"] = field
					body["filename"] = files[0].Filename
					if fh, err := files[0].Open(); err == nil {
						var buf strings.Builder
						_, _ = io.Copy(&buf, fh)
						_ = fh.Close()
						body["file_content"] = buf.String()
					}
				}
			}
		}
	} else {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}

	f.mu.Lock()
	f.calls = append(f.calls, telegramCall{Method: method, Body: body})
	botID := f.botID
	botUsername := f.botUsername
	canReadAll := f.canReadAllGroupMessages
	chatID := f.chatID
	chatType := f.chatType
	chatTitle := f.chatTitle
	chatUsername := f.chatUsername
	chatProtected := f.chatProtected
	memberStatus := f.memberStatus
	canPost := f.memberCanPost
	canDelete := f.memberCanDelete
	canRestrict := f.memberCanRestrict
	canPin := f.memberCanPin
	canSend := f.memberCanSend
	canSendMedia := f.memberCanSendMedia
	statusByUser := map[int64]string{}
	for k, v := range f.memberStatusByUser {
		statusByUser[k] = v
	}
	failAttachments := f.failAttachments
	failSetWebhook := f.failSetWebhook
	failDeleteWebhook := f.failDeleteWebhook
	rateLimitSends := f.rateLimitSends
	rateLimitSendMessage := f.rateLimitSendMessage
	dropSends := f.dropSends
	f.mu.Unlock()

	switch method {
	case "getMe":
		writeJSON(w, http.StatusOK, fmt.Sprintf(
			`{"ok":true,"result":{"id":%d,"username":%q,"first_name":"My Test Bot","can_read_all_group_messages":%t}}`,
			botID, botUsername, canReadAll))
	case "getChat":
		writeJSON(w, http.StatusOK, fmt.Sprintf(
			`{"ok":true,"result":{"id":%d,"type":%q,"title":%q,"username":%q,"has_protected_content":%t}}`,
			chatID, chatType, chatTitle, chatUsername, chatProtected))
	case "getChatMember":
		status := memberStatus
		if rawUID, ok := body["user_id"].(float64); ok {
			if override, exists := statusByUser[int64(rawUID)]; exists {
				status = override
			}
		}
		writeJSON(w, http.StatusOK, fmt.Sprintf(
			`{"ok":true,"result":{"status":%q,"can_post_messages":%t,"can_delete_messages":%t,"can_restrict_members":%t,"can_pin_messages":%t,"can_send_messages":%t,"can_send_documents":%t}}`,
			status, canPost, canDelete, canRestrict, canPin, canSend, canSendMedia))
	case "setWebhook":
		if failSetWebhook {
			writeJSON(w, http.StatusBadRequest,
				`{"ok":false,"error_code":400,"description":"Bad Request: bad webhook"}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"ok":true,"result":true}`)
	case "deleteWebhook":
		if failDeleteWebhook {
			writeJSON(w, http.StatusInternalServerError,
				`{"ok":false,"error_code":500,"description":"Internal Server Error"}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"ok":true,"result":true}`)
	case "sendDocument", "sendPhoto", "sendVideo", "sendAudio":
		if dropSends {
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				conn.Close()
			}
			return
		}
		if rateLimitSends {
			writeJSON(w, http.StatusTooManyRequests,
				`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 30","parameters":{"retry_after":30}}`)
			return
		}
		if failAttachments {
			writeJSON(w, http.StatusBadRequest,
				`{"ok":false,"error_code":400,"description":"Bad Request: wrong file identifier"}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"ok":true,"result":{"message_id":99}}`)
	case "sendMessage":
		if rateLimitSendMessage {
			writeJSON(w, http.StatusTooManyRequests,
				`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 30","parameters":{"retry_after":30}}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"ok":true,"result":{"message_id":100}}`)
	case "copyMessage":
		writeJSON(w, http.StatusOK, `{"ok":true,"result":{"message_id":201}}`)
	case "forwardMessage":
		writeJSON(w, http.StatusOK, `{"ok":true,"result":{"message_id":202}}`)
	case "deleteMessage":
		writeJSON(w, http.StatusOK, `{"ok":true,"result":true}`)
	default:
		writeJSON(w, http.StatusOK, `{"ok":true,"result":true}`)
	}
}
