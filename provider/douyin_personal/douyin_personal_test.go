package douyinpersonal_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	douyinpersonal "github.com/eslizn/society/provider/douyin_personal"
	"github.com/eslizn/society/testing/societytest"
)

func newMockDouyinWebServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case strings.Contains(p, "get_qrcode"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"token": "qr-1", "qrcode_index_url": "https://douyin.com/qr/1"}})
		case strings.Contains(p, "check_qrconnect"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"status": "new"}})
		case strings.Contains(p, "self"), strings.Contains(p, "profile/other"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "user": map[string]any{"uid": "u1", "sec_uid": "sec-1", "nickname": "DYUser", "follower_count": 100}})
		case strings.Contains(p, "following/list"), strings.Contains(p, "follower/list"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "followings": []map[string]any{{"uid": "u2", "sec_uid": "sec-2", "nickname": "Bob"}}})
		case strings.Contains(p, "search/user"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "user_list": []map[string]any{{"user_info": map[string]any{"uid": "u2", "sec_uid": "sec-2", "nickname": "Bob"}}}})
		case strings.Contains(p, "aweme/detail"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "aweme_detail": map[string]any{"aweme_id": "aw-1", "desc": "hello", "statistics": map[string]any{"digg_count": 5}}})
		case strings.Contains(p, "aweme/post"), strings.Contains(p, "feed"), strings.Contains(p, "search/item"), strings.Contains(p, "listcollection"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "aweme_list": []map[string]any{{"aweme_id": "aw-1", "desc": "hello"}}, "has_more": 0})
		case strings.Contains(p, "comment/list"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "comments": []map[string]any{{"cid": "c-1", "text": "nice"}}, "has_more": 0})
		case strings.Contains(p, "comment/publish"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "comment": map[string]any{"cid": "c-2", "text": "reply"}})
		case strings.Contains(p, "collects/list"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "collects_list": []map[string]any{{"collects_id": 1, "collects_name": "Default", "total_number": 1}}})
		case strings.Contains(p, "upload/auth"):
			_ = json.NewEncoder(w).Encode(map[string]any{"sts_token": map[string]any{"access_key_id": "ak", "secret_access_key": "sk", "session_token": "st"}, "image_config": map[string]any{"service_id": "svc"}})
		case strings.Contains(p, "web/api/im"), strings.Contains(p, "conversation"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "data": map[string]any{}})
		case r.URL.Query().Get("Action") == "ApplyImageUpload":
			_ = json.NewEncoder(w).Encode(map[string]any{"Result": map[string]any{"UploadAddress": map[string]any{"StoreInfos": []map[string]any{{"StoreUri": "uri-1", "Auth": "auth-1"}}, "UploadHosts": []string{strings.TrimPrefix(r.Host, "http://")}}}})
		case r.URL.Query().Get("Action") == "CommitImageUpload":
			_ = json.NewEncoder(w).Encode(map[string]any{"Result": map[string]any{"Results": []map[string]any{{"Uri": "uri-1", "UriStatus": 2000}}}})
		case strings.Contains(p, "/upload/v1/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 2000, "data": map[string]any{"uri": "uri-1"}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "aweme_id": "aw-new", "item_id": "aw-new"})
		}
	}))
}

func TestDouyinPersonalTCKAndSigners(t *testing.T) {
	srv := newMockDouyinWebServer(t)
	defer srv.Close()

	// Sanity-check pure-Go SM3 + a_bogus + X-Bogus signers remain functional.
	sum := douyinpersonal.SM3Hex([]byte("abc"))
	if len(sum) != 64 {
		t.Fatalf("expected 64-char SM3 hex, got %q", sum)
	}
	abSigner := douyinpersonal.NewABogusSigner()
	if ab := abSigner.Sign("aid=6383", "", "www.douyin.com"); ab == "" {
		t.Fatal("expected non-empty a_bogus signature")
	}
	xbSigner := douyinpersonal.NewXBogusSigner("Chrome", true, true)
	if xb, err := xbSigner.Sign("d41d8cd98f00b204e9800998ecf8427e", "aid=6383"); err != nil || xb == "" {
		t.Fatalf("expected non-empty X-Bogus signature, got %q err=%v", xb, err)
	}

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: douyinpersonal.NewFactory(douyinpersonal.WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "dy-web-1",
			Config: map[string]any{
				"cookie":            "sessionid=ok; ttwid=t1",
				"sec_uid":           "sec-1",
				"api_base_url":      srv.URL,
				"creator_base_url":  srv.URL,
				"passport_base_url": srv.URL,
				"im_base_url":       srv.URL,
				"imagex_base_url":   srv.URL,
				"vod_base_url":      srv.URL,
			},
		},
		TargetSubject: domain.ConversationSubject("conv-1"),
		ContentSubj:   domain.PublicationSubject("aw-1", ""),
	})
}

func TestDouyinQRPollingPNGAndSSORedirect(t *testing.T) {
	const tinyPNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	var (
		mu      sync.Mutex
		creates int
		polls   int
		ssoHit  bool
		srvURL  string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		p := r.URL.Path
		switch {
		case strings.Contains(p, "get_qrcode"):
			creates++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"token":            "dy-tok-" + string(rune('0'+creates)),
					"qrcode":           tinyPNG,
					"qrcode_index_url": "",
				},
			})
		case strings.Contains(p, "check_qrconnect"):
			polls++
			w.Header().Set("Content-Type", "application/json")
			switch polls {
			case 1:
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"status": "scanned"}})
			case 2:
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"status": "expired"}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"status":       "confirmed",
						"sec_uid":      "sec-qr-ok",
						"redirect_url": srvURL + "/sso/callback?ok=1",
					},
				})
			}
		case p == "/sso/callback":
			ssoHit = true
			http.SetCookie(w, &http.Cookie{Name: "sessionid", Value: "dy-sso-cookie"})
			w.WriteHeader(http.StatusOK)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0})
		}
	}))
	defer srv.Close()
	mu.Lock()
	srvURL = srv.URL
	mu.Unlock()

	var persisted map[string]any
	drv, err := douyinpersonal.NewFactory(douyinpersonal.WithHTTPClient(srv.Client())).NewDriver(
		t.Context(),
		provider.AccountConfig{
			AccountID: "dy-qr-1",
			Config: map[string]any{
				"api_base_url":          srv.URL,
				"passport_base_url":     srv.URL,
				"auth_poll_interval_ms": 20,
				"max_qr_refreshes":      2,
			},
		},
		provider.HostServices{
			PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
				mu.Lock()
				persisted = patch
				mu.Unlock()
				return nil
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(t.Context()) }()
	auth := drv.(provider.AuthPort)
	ch, err := auth.StartAuth(t.Context(), provider.StartAuthRequest{Method: domain.AuthMethodQR})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	if ch.QRCodeURL != "" {
		t.Fatalf("expected Base64 qrcode NOT stuffed into QRCodeURL, got %q", ch.QRCodeURL)
	}
	if len(ch.QRCodePNG) < 8 || string(ch.QRCodePNG[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("expected decoded Base64 PNG in QRCodePNG, got len=%d", len(ch.QRCodePNG))
	}
	stream, err := auth.WatchAuth(t.Context(), ch.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	var gotConfirm, gotRefresh, gotDone bool
	for ev := range stream {
		if ev.SessionID != ch.SessionID {
			t.Fatalf("SessionID drifted: want %q got %q", ch.SessionID, ev.SessionID)
		}
		if ev.Kind == domain.AuthStepKindConfirmDevice {
			gotConfirm = true
		}
		if ev.RefreshCount == 1 {
			gotRefresh = true
		}
		if ev.Kind == domain.AuthStepKindCompleted {
			gotDone = true
		}
	}
	mu.Lock()
	hit := ssoHit
	cookieStr, _ := persisted["cookie"].(string)
	mu.Unlock()
	if !gotConfirm || !gotRefresh || !gotDone || !hit {
		t.Fatalf("confirm=%v refresh=%v done=%v ssoHit=%v", gotConfirm, gotRefresh, gotDone, hit)
	}
	if !strings.Contains(cookieStr, "dy-sso-cookie") {
		t.Fatalf("expected SSO cookie persisted, got %q", cookieStr)
	}
}
