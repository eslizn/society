package telegrambot_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
		case strings.HasSuffix(r.URL.Path, "/getUserProfilePhotos"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"total_count": 1,
					"photos": [][]map[string]any{
						{{"file_id": "bot-av-1", "width": 160, "height": 160}},
					},
				},
			})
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

func TestTelegramBotAvatarSelfChatAndDownload(t *testing.T) {
	const secretToken = "super-secret-avatar-tok"
	var emptyPhotos atomic.Bool
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 13, 'I', 'H', 'D', 'R'}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/file/bot"+secretToken+"/"):
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":     true,
				"result": map[string]any{"id": 42, "is_bot": true, "username": "avatar_bot", "first_name": "Avatar Bot"},
			})
		case strings.HasSuffix(r.URL.Path, "/getUserProfilePhotos"):
			w.Header().Set("Content-Type", "application/json")
			if emptyPhotos.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":     true,
					"result": map[string]any{"total_count": 0, "photos": [][]map[string]any{}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"total_count": 1,
					"photos": [][]map[string]any{
						{
							{"file_id": "bot-small-fid", "width": 160, "height": 160},
							{"file_id": "bot-large-fid", "width": 640, "height": 640},
						},
					},
				},
			})
		case strings.HasSuffix(r.URL.Path, "/getChat"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"id":    -1001,
					"type":  "supergroup",
					"title": "Avatar Room",
					"photo": map[string]any{
						"small_file_id": "room-small-fid",
						"big_file_id":   "room-big-fid",
					},
				},
			})
		case strings.HasSuffix(r.URL.Path, "/getChatMemberCount"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": 3})
		case strings.HasSuffix(r.URL.Path, "/getFile"):
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			fid, _ := req["file_id"].(string)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":     true,
				"result": map[string]any{"file_id": fid, "file_path": "profile_photos/" + fid + ".png", "file_size": len(pngBytes)},
			})
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		}
	}))
	defer srv.Close()

	startDriver := func(id string) provider.AccountDriver {
		t.Helper()
		f := telegrambot.NewFactory(telegrambot.WithHTTPClient(srv.Client()))
		drv, err := f.NewDriver(context.Background(), provider.AccountConfig{
			AccountID: id,
			Config:    map[string]any{"bot_token": secretToken, "api_base_url": srv.URL},
		}, provider.HostServices{})
		if err != nil {
			t.Fatalf("NewDriver: %v", err)
		}
		if err := drv.Start(context.Background()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		t.Cleanup(func() { _ = drv.Stop(context.Background()) })
		return drv
	}

	drv := startDriver("tg-av-1")
	entPort := drv.(provider.EntityPort)
	mediaPort := drv.(provider.MediaPort)

	selfEnt, err := entPort.GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()})
	if err != nil {
		t.Fatalf("GetEntity(self): %v", err)
	}
	if selfEnt.AvatarURL != "telegram://avatar/42" {
		t.Fatalf("self AvatarURL = %q, want telegram://avatar/42", selfEnt.AvatarURL)
	}
	if strings.Contains(selfEnt.AvatarURL, secretToken) {
		t.Fatalf("bot token leaked in self AvatarURL: %q", selfEnt.AvatarURL)
	}
	if fid, _ := selfEnt.Extras.GetString("telegram.avatar_file_id"); fid != "bot-small-fid" {
		t.Fatalf("self telegram.avatar_file_id = %q, want bot-small-fid", fid)
	}

	roomEnt, err := entPort.GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.RoomSubject("-1001")})
	if err != nil {
		t.Fatalf("GetEntity(room): %v", err)
	}
	if roomEnt.AvatarURL != "telegram://avatar/-1001" {
		t.Fatalf("room AvatarURL = %q, want telegram://avatar/-1001", roomEnt.AvatarURL)
	}
	if fid, _ := roomEnt.Extras.GetString("telegram.avatar_file_id"); fid != "room-small-fid" {
		t.Fatalf("room telegram.avatar_file_id = %q, want room-small-fid", fid)
	}

	for _, target := range []string{"42", "-1001"} {
		rc, meta, err := mediaPort.DownloadMedia(context.Background(), domain.MediaRef{ProviderMediaID: "tg_avatar_" + target})
		if err != nil {
			t.Fatalf("DownloadMedia(tg_avatar_%s): %v", target, err)
		}
		got, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(got) != string(pngBytes) {
			t.Fatalf("avatar %s payload mismatch: got %d bytes", target, len(got))
		}
		if meta.MimeType != "image/png" {
			t.Fatalf("avatar %s MimeType = %q, want image/png", target, meta.MimeType)
		}
	}

	// Bot with no profile photo returns empty AvatarURL and ErrNotFound on DownloadMedia.
	emptyPhotos.Store(true)
	drv2 := startDriver("tg-av-empty")
	selfEmpty, err := drv2.(provider.EntityPort).GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()})
	if err != nil {
		t.Fatalf("GetEntity(self empty): %v", err)
	}
	if selfEmpty.AvatarURL != "" {
		t.Fatalf("empty self AvatarURL = %q, want empty", selfEmpty.AvatarURL)
	}
	if _, _, err := drv2.(provider.MediaPort).DownloadMedia(context.Background(), domain.MediaRef{ProviderMediaID: "tg_avatar_42"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("DownloadMedia empty avatar err = %v, want ErrNotFound", err)
	}
}
