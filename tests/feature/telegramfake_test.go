package feature_test

import (
	"encoding/json"
	"fmt"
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
	server               *httptest.Server
	mu                   sync.Mutex
	calls                []telegramCall
	botID                int64
	chatID               int64
	chatUsername         string
	chatProtected        bool
	failAttachments      bool
	failSetWebhook       bool
	failDeleteWebhook    bool
	rateLimitSends       bool
	rateLimitSendMessage bool
	dropSends            bool
}

func newTelegramFake(t *testing.T) *telegramFake {
	t.Helper()

	fake := &telegramFake{botID: 777000111, chatID: -1001234567, chatUsername: "publicchan"}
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
	_ = json.NewDecoder(r.Body).Decode(&body)

	f.mu.Lock()
	f.calls = append(f.calls, telegramCall{Method: method, Body: body})
	botID := f.botID
	chatID := f.chatID
	chatUsername := f.chatUsername
	chatProtected := f.chatProtected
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
			`{"ok":true,"result":{"id":%d,"username":"my_test_bot","first_name":"My Test Bot"}}`, botID))
	case "getChat":
		writeJSON(w, http.StatusOK, fmt.Sprintf(
			`{"ok":true,"result":{"id":%d,"type":"channel","username":%q,"has_protected_content":%t}}`, chatID, chatUsername, chatProtected))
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
	default:
		writeJSON(w, http.StatusOK, `{"ok":true,"result":true}`)
	}
}
