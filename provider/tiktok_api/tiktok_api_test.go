package tiktokapi_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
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
			if r.Header.Get("Authorization") == "Bearer err500-tok" {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "internal_error", "message": "boom"}})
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

	var (
		cleared []string
		mu      sync.Mutex
	)
	drvTicket, err := tiktokapi.NewFactory(tiktokapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "tt-ticket",
		Config:    map[string]any{"api_base_url": baseURL},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, _ map[string]any, clearKeys []string) error {
			if clearKeys != nil {
				mu.Lock()
				cleared = clearKeys
				mu.Unlock()
			}
			return nil
		},
	})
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
	if err != nil || ss.Patch["access_token"] != "tok-good" || ss.Patch["open_id"] != "open-1" {
		t.Fatalf("expected rollback to tok-good after failed ticket auth, got %+v err=%v", ss, err)
	}
	if !slices.Contains(ss.ClearKeys, "open_id") {
		t.Fatalf("expected open_id in SessionState.ClearKeys, got %v", ss.ClearKeys)
	}
	if err := authTicket.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	ssOut, _ := authTicket.SessionState(ctx)
	if _, exists := ssOut.Patch["open_id"]; exists {
		t.Fatalf("expected open_id cleared on Logout, got %+v", ssOut.Patch)
	}
	mu.Lock()
	gotCleared := slices.Clone(cleared)
	mu.Unlock()
	if !slices.Contains(gotCleared, "open_id") {
		t.Fatalf("expected open_id in persisted clearKeys on Logout, got %v", gotCleared)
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

func TestTikTokAPIWave2PaginationEntitiesStartAndWebhook(t *testing.T) {
	ctx := context.Background()
	var (
		mu         sync.Mutex
		rawCursors []string
		pageCalls  int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/user/info/":
			if r.Header.Get("Authorization") == "Bearer bad-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "access_token_invalid", "message": "expired"}})
				return
			}
			if r.Header.Get("Authorization") == "Bearer err500-tok" {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "internal_error", "message": "boom"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"user": map[string]any{"open_id": "open-w2", "display_name": "W2"}}})
		case "/v2/video/list/":
			var body map[string]json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			pageCalls++
			call := pageCalls
			if raw, ok := body["cursor"]; ok {
				rawCursors = append(rawCursors, string(bytes.TrimSpace(raw)))
			}
			mu.Unlock()
			switch call {
			case 1:
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"videos": []map[string]any{{"id": "v1"}}, "cursor": 12345, "has_more": true}})
			case 2:
				// Return same cursor to verify non-advancing guard clears NextPageToken.
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"videos": []map[string]any{{"id": "v2"}}, "cursor": 12345, "has_more": true}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"videos": []map[string]any{}, "cursor": 0, "has_more": false}})
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Start with ErrAuthRequired transitions to AuthRequired and returns nil.
	drvAuthReq, err := tiktokapi.NewFactory(tiktokapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "tt-authreq",
		Config:    map[string]any{"access_token": "bad-tok", "api_base_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drvAuthReq.Start(ctx); err != nil {
		t.Fatalf("expected nil on Start with ErrAuthRequired, got %v", err)
	}
	if h := drvAuthReq.Health(ctx); h.Status != domain.AccountStatusAuthRequired || h.SessionTier != domain.SessionTierAuthRequired {
		t.Fatalf("expected AuthRequired health, got %+v", h)
	}
	_ = drvAuthReq.Stop(ctx)

	// Start with 500 stops driver and returns error.
	drvErr, err := tiktokapi.NewFactory(tiktokapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "tt-err",
		Config:    map[string]any{"access_token": "err500-tok", "api_base_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drvErr.Start(ctx); !errors.Is(err, domain.ErrUpstreamTemporary) {
		t.Fatalf("expected ErrUpstreamTemporary on Start 500, got %v", err)
	}
	if h := drvErr.Health(ctx); h.Status != domain.AccountStatusStopped {
		t.Fatalf("expected stopped status after fatal Start error, got %+v", h)
	}

	// Valid driver: ListEntities(SubjectSelf), int64 cursor pagination, invalid cursor, HandleWebhook before Start & malformed JSON.
	drv, err := tiktokapi.NewFactory(tiktokapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "tt-w2",
		Config:    map[string]any{"access_token": "ok-tok", "webhook_secret": "wh-sec", "api_base_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	wh := drv.(provider.WebhookInboundPort)
	if _, err := wh.HandleWebhook(ctx, provider.WebhookRequest{Method: http.MethodPost, Body: []byte(`{}`)}); !errors.Is(err, domain.ErrAccountNotReady) {
		t.Fatalf("expected ErrAccountNotReady before Start, got %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	selfRes, err := drv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSelf})
	if err != nil || len(selfRes.Entities) != 1 || selfRes.Entities[0].Subject.Kind != domain.SubjectSelf {
		t.Fatalf("ListEntities(SubjectSelf) unexpected: %+v err=%v", selfRes, err)
	}

	content := drv.(provider.ContentPort)
	p1, err := content.ListContent(ctx, provider.ListContentRequest{})
	if err != nil || p1.NextPageToken != "12345" {
		t.Fatalf("page 1 unexpected: %+v err=%v", p1, err)
	}
	p2, err := content.ListContent(ctx, provider.ListContentRequest{PageToken: p1.NextPageToken})
	if err != nil || p2.NextPageToken != "" {
		t.Fatalf("expected non-advancing cursor cleared on page 2, got %+v err=%v", p2, err)
	}
	mu.Lock()
	cursors := slices.Clone(rawCursors)
	mu.Unlock()
	if len(cursors) != 1 || cursors[0] != "12345" {
		t.Fatalf("expected JSON integer cursor 12345 on page 2, got %v", cursors)
	}
	if _, err := content.ListContent(ctx, provider.ListContentRequest{PageToken: "not-an-int"}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for invalid cursor token, got %v", err)
	}

	badBody := []byte(`{not-json`)
	badHdr := http.Header{}
	badHdr.Set("TikTok-Signature", signTikTok("wh-sec", "1700000000", badBody))
	whResp, err := wh.HandleWebhook(ctx, provider.WebhookRequest{Method: http.MethodPost, Headers: badHdr, Body: badBody})
	if !errors.Is(err, domain.ErrInvalidArgument) || whResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected ErrInvalidArgument/400 for malformed webhook JSON, got resp=%+v err=%v", whResp, err)
	}
}

func TestTikTokAPIReviewRemediation(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/user/info/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"user": map[string]any{"open_id": "", "display_name": "TT"}}})
		case "/v2/oauth/token/":
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant", "error_description": "expired"})
		case "/v2/video/list/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"videos": []map[string]any{{"id": "v1"}}, "cursor": 0, "has_more": true}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var cleared []string
	drv, err := tiktokapi.NewFactory(tiktokapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "tt-rem",
		Config: map[string]any{
			"client_key":    "ck",
			"client_secret": "cs",
			"access_token":  "tok-old",
			"refresh_token": "rt-old",
			"open_id":       "open-old",
			"api_base_url":  srv.URL,
			"authorize_url": srv.URL + "/auth",
		},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, _ map[string]any, clearKeys []string) error {
			cleared = slices.Clone(clearKeys)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	// HTTP 400 RFC 6749 invalid_grant maps to ErrAuthRequired.
	auth := drv.(provider.AuthPort)
	ch, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodOAuth})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{SessionID: ch.SessionID, Code: "bad-code"}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for HTTP 400 invalid_grant, got %v", err)
	}

	// CancelAuth cleans up PKCE state so reusing it fails.
	ch2, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodOAuth})
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.CancelAuth(ctx, ch2.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{SessionID: ch2.SessionID, Code: "code-after-cancel"}); err == nil {
		t.Fatal("expected SubmitAuth after CancelAuth to fail")
	}

	// Ticket submit omitting refresh_token and open_id clears stale values.
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Fields: map[string]string{"access_token": "tok-new"},
	}); err != nil {
		t.Fatalf("ticket SubmitAuth failed: %v", err)
	}
	if !slices.Contains(cleared, "refresh_token") || !slices.Contains(cleared, "open_id") {
		t.Fatalf("expected refresh_token and open_id in clearKeys, got %v", cleared)
	}
	ss, _ := auth.SessionState(ctx)
	if _, ok := ss.Patch["open_id"]; ok {
		t.Fatalf("expected open_id cleared from SessionState, got %+v", ss.Patch)
	}

	// Negative cursor rejected; has_more=true cursor=0 emits empty NextPageToken.
	content := drv.(provider.ContentPort)
	if _, err := content.ListContent(ctx, provider.ListContentRequest{PageToken: "-1"}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for negative cursor, got %v", err)
	}
	res, err := content.ListContent(ctx, provider.ListContentRequest{})
	if err != nil || res.NextPageToken != "" {
		t.Fatalf("expected empty NextPageToken when cursor=0, got %+v err=%v", res, err)
	}
}
