package tiktokapi_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	tiktokapi "github.com/eslizn/society/provider/tiktok_api"
	"github.com/eslizn/society/testing/societytest"
)

func signTikTok(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	return "t=" + ts + ",s=" + hex.EncodeToString(mac.Sum(nil))
}

func newMockTikTokServer(t *testing.T, uploadHits *atomic.Int32) (*httptest.Server, string) {
	t.Helper()
	var baseURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/oauth/token/":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tt-new-tok", "refresh_token": "tt-new-rt", "expires_in": 3600, "open_id": "open-1"})
		case "/v2/oauth/revoke/":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/v2/user/info/":
			if r.Header.Get("Authorization") == "Bearer bad-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "access_token_invalid", "message": "bad token"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"user": map[string]any{"open_id": "open-1", "display_name": "Creator", "follower_count": 42, "video_count": 3}}})
		case "/v2/video/list/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"videos": []map[string]any{{"id": "vid-1", "title": "Clip", "create_time": 1700000000}}, "cursor": 0, "has_more": false}})
		case "/v2/video/query/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"videos": []map[string]any{{"id": "vid-1", "view_count": 100, "like_count": 10}}}})
		case "/v2/post/publish/video/init/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"publish_id": "pub-1", "upload_url": baseURL + "/upload/pub-1"}})
		case "/v2/post/publish/inbox/video/init/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"publish_id": "inbox-1", "upload_url": baseURL + "/upload/inbox-1"}})
		case "/v2/post/publish/status/fetch/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"status": "PUBLISH_COMPLETE"}})
		case "/upload/pub-1", "/upload/inbox-1":
			if uploadHits != nil {
				uploadHits.Add(1)
			}
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	baseURL = srv.URL
	return srv, baseURL
}

func TestTikTokAPITCK(t *testing.T) {
	var hits atomic.Int32
	srv, baseURL := newMockTikTokServer(t, &hits)
	defer srv.Close()

	body := []byte(`{"event":"post.publish.complete","content":"ok"}`)
	hdr := http.Header{}
	hdr.Set("TikTok-Signature", signTikTok("wh-sec", "1700000000", body))

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: tiktokapi.NewFactory(tiktokapi.WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "tt-1",
			Config: map[string]any{
				"client_key":     "ck",
				"client_secret":  "cs",
				"access_token":   "tok-1",
				"refresh_token":  "rt-1",
				"webhook_secret": "wh-sec",
				"api_base_url":   baseURL,
			},
		},
		ContentSubj:           domain.PublicationSubject("vid-1", ""),
		SkipDeleteRemoteDraft: true,
		WebhookRequest: &provider.WebhookRequest{
			Method:  http.MethodPost,
			Headers: hdr,
			Body:    body,
		},
	})
}

func TestTikTokAPIPKCEAndUnauditedGuardrail(t *testing.T) {
	var hits atomic.Int32
	srv, baseURL := newMockTikTokServer(t, &hits)
	defer srv.Close()

	f := tiktokapi.NewFactory(tiktokapi.WithHTTPClient(srv.Client()))
	drv, err := f.NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "tt-2",
		Config: map[string]any{
			"client_key":    "ck",
			"client_secret": "cs",
			"redirect_uri":  "https://example.com/cb",
			"api_base_url":  baseURL,
			"audited":       false,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(context.Background()) }()

	auth, _ := provider.As[provider.AuthPort](drv)
	ch, err := auth.StartAuth(context.Background(), provider.StartAuthRequest{})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	u, err := url.Parse(ch.OAuthURL)
	if err != nil || u.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("expected PKCE S256 authorize URL, got %q (%v)", ch.OAuthURL, err)
	}
	done, err := auth.SubmitAuth(context.Background(), domain.AuthSubmission{
		SessionID: ch.SessionID,
		Code:      "auth-code",
		Fields:    map[string]string{"state": ch.ChallengeID},
	})
	if err != nil || done.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("SubmitAuth failed: %+v %v", done, err)
	}

	content, _ := provider.As[provider.ContentPort](drv)
	if _, err := content.PublishContent(context.Background(), provider.PublishContentRequest{
		Kind:   domain.ContentKindVideo,
		Title:  "public blocked",
		Media:  []domain.MediaRef{{InlineBytes: []byte("mp4"), MimeType: "video/mp4"}},
		Extras: domain.Extras{"tiktok.privacy_level": "PUBLIC_TO_EVERYONE"},
	}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for unaudited public post, got %v", err)
	}
	if _, err := content.PublishContent(context.Background(), provider.PublishContentRequest{
		Kind:   domain.ContentKindVideo,
		Title:  "self ok",
		Media:  []domain.MediaRef{{InlineBytes: []byte("mp4"), MimeType: "video/mp4"}},
		Extras: domain.Extras{"tiktok.privacy_level": "SELF_ONLY"},
	}); err != nil {
		t.Fatalf("SELF_ONLY PublishContent failed: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 coupled PUT upload, got %d", hits.Load())
	}
}

func TestTikTokAPIOAuthCallbackURLAndTicketAuth(t *testing.T) {
	ctx := context.Background()
	srv, baseURL := newMockTikTokServer(t, nil)
	defer srv.Close()

	drvTicket, err := tiktokapi.NewFactory(tiktokapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "tt-ticket",
		Config:    map[string]any{"api_base_url": baseURL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drvTicket.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drvTicket.Stop(ctx) }()

	authTicket, _ := provider.As[provider.AuthPort](drvTicket)
	if _, err := authTicket.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodOAuth}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument without client_key, got %v", err)
	}
	done, err := authTicket.SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Fields: map[string]string{"access_token": "tok-good", "refresh_token": "rt-good", "open_id": "open-1"},
	})
	if err != nil || done.Kind != domain.AuthStepKindCompleted || done.Method != domain.AuthMethodTicket {
		t.Fatalf("ticket SubmitAuth failed: %+v %v", done, err)
	}
	if _, err := authTicket.SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Fields: map[string]string{"access_token": "bad-tok"},
	}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for bad-tok, got %v", err)
	}
	ss, err := authTicket.SessionState(ctx)
	if err != nil || ss.Patch["access_token"] != "tok-good" {
		t.Fatalf("expected rollback to tok-good after failed ticket auth, got %+v err=%v", ss, err)
	}

	drvOAuth, err := tiktokapi.NewFactory(tiktokapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "tt-cb",
		Config:    map[string]any{"client_key": "ck", "client_secret": "cs", "redirect_uri": "https://example.com/cb", "api_base_url": baseURL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drvOAuth.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drvOAuth.Stop(ctx) }()

	authOAuth, _ := provider.As[provider.AuthPort](drvOAuth)
	ch, err := authOAuth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodOAuth})
	if err != nil {
		t.Fatalf("StartAuth oauth: %v", err)
	}
	cbDone, err := authOAuth.SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch.SessionID,
		Fields:    map[string]string{"callback_url": "https://example.com/cb?code=tt-code&state=" + ch.ChallengeID},
	})
	if err != nil || cbDone.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("OAuth callback_url SubmitAuth failed: %+v %v", cbDone, err)
	}
}
