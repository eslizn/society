package telegrambot_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	telegrambot "github.com/eslizn/society/provider/telegram_bot"
	"github.com/eslizn/society/testing/societytest"
)

func newMockBotServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/file/bot"):
			_, _ = w.Write([]byte("downloaded-bytes"))
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"id": 42, "is_bot": true, "username": "society_bot"}})
		case strings.HasSuffix(r.URL.Path, "/getChat"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"id": -1001, "type": "supergroup", "title": "Society Room"}})
		case strings.HasSuffix(r.URL.Path, "/getChatMemberCount"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": 5})
		case strings.HasSuffix(r.URL.Path, "/getChatAdministrators"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": []map[string]any{{"status": "creator", "user": map[string]any{"id": 1, "first_name": "Alice"}}}})
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 101, "chat": map[string]any{"id": -1001, "type": "supergroup"}, "text": "ok"}})
		case strings.HasSuffix(r.URL.Path, "/sendDocument"), strings.HasSuffix(r.URL.Path, "/sendPhoto"), strings.HasSuffix(r.URL.Path, "/sendVideo"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 102, "chat": map[string]any{"id": -1001, "type": "channel"}, "document": map[string]any{"file_id": "fid-1", "file_name": "tck.txt"}}})
		case strings.HasSuffix(r.URL.Path, "/getFile"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"file_id": "fid-1", "file_path": "docs/tck.txt", "file_size": 16}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		}
	}))
}

func TestTelegramBotTCK(t *testing.T) {
	srv := newMockBotServer(t)
	defer srv.Close()

	body := []byte(`{"update_id":1,"message":{"message_id":9,"chat":{"id":10,"type":"private","first_name":"Bob"},"from":{"id":10,"first_name":"Bob"},"text":"hi"}}`)
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: telegrambot.NewFactory(telegrambot.WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "tg-bot-1",
			Config: map[string]any{
				"bot_token":          "tok123",
				"api_base_url":       srv.URL,
				"webhook_secret":     "sec123",
				"default_channel_id": "-1001",
			},
		},
		TargetSubject: domain.RoomSubject("-1001"),
		RoomSubject:   domain.RoomSubject("-1001"),
		WebhookRequest: &provider.WebhookRequest{
			Method:  http.MethodPost,
			Headers: http.Header{"X-Telegram-Bot-Api-Secret-Token": {"sec123"}},
			Body:    body,
		},
	})
}

func TestTelegramBotResolveAndDownloadNoTokenLeak(t *testing.T) {
	srv := newMockBotServer(t)
	defer srv.Close()
	f := telegrambot.NewFactory(telegrambot.WithHTTPClient(srv.Client()))
	drv, err := f.NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "tg-bot-2",
		Config:    map[string]any{"bot_token": "super-secret-tok", "api_base_url": srv.URL, "default_channel_id": "-1001"},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(context.Background()) }()

	media := drv.(provider.MediaPort)
	resolved, err := media.ResolveMediaRef(context.Background(), domain.MediaRef{ProviderMediaID: "fid-1"})
	if err != nil {
		t.Fatalf("ResolveMediaRef: %v", err)
	}
	if strings.Contains(resolved.RemoteURL, "super-secret-tok") {
		t.Fatalf("bot token leaked in RemoteURL: %q", resolved.RemoteURL)
	}
	rc, _, err := media.DownloadMedia(context.Background(), resolved)
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}
	defer func() { _ = rc.Close() }()
	got, _ := io.ReadAll(rc)
	if string(got) != "downloaded-bytes" {
		t.Fatalf("unexpected download payload: %q", got)
	}
}
