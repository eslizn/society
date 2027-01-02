package douyinopen_test

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	douyinopen "github.com/eslizn/society/provider/douyin_open"
	"github.com/eslizn/society/testing/societytest"
)

func signDouyinSHA1(secret string, body []byte) string {
	buf := append([]byte(secret), body...)
	sum := sha1.Sum(buf)
	return hex.EncodeToString(sum[:])
}

type mockDouyinOpenState struct {
	mu               sync.Mutex
	lastCodeVerifier string
	lastRedirectURI  string
}

func newMockDouyinOpenServer(t *testing.T, st *mockDouyinOpenState) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth/access_token/":
			_ = r.ParseForm()
			if st != nil {
				st.mu.Lock()
				st.lastCodeVerifier = r.FormValue("code_verifier")
				st.lastRedirectURI = r.FormValue("redirect_uri")
				st.mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"access_token": "dy-new-tok", "refresh_token": "dy-new-rt", "open_id": "open-1", "expires_in": 3600}})
		case "/oauth/refresh_token/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"access_token": "dy-refreshed", "refresh_token": "dy-rt-2", "expires_in": 3600}})
		case "/api/douyin/v1/video/video_list/":
			if r.Header.Get("access-token") == "bad-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"error_code": 10008, "description": "invalid token"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"list": []map[string]any{{"item_id": "item-1", "title": "Hello", "create_time": 1700000000}}, "has_more": false}})
		case "/api/douyin/v1/video/video_data/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"list": []map[string]any{{"item_id": "item-1", "title": "Hello", "share_url": "https://douyin.com/video/1"}}}})
		case "/api/douyin/v1/video/upload_video/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"video": map[string]any{"video_id": "vid-up-1"}}})
		case "/api/douyin/v1/video/upload_image/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"image": map[string]any{"image_id": "img-up-1"}}})
		case "/api/douyin/v1/video/create_video/", "/api/douyin/v1/video/create_image_text/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"item_id": "item-new"}})
		case "/api/douyin/v1/video/delete/", "/item/comment/top/":
			_ = json.NewEncoder(w).Encode(map[string]any{"extra": map[string]any{"error_code": 0}})
		case "/item/comment/list/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"list": []map[string]any{{"comment_id": "c-1", "content": "nice", "create_time": 1700000000}}, "has_more": false}})
		case "/item/comment/reply/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"comment_id": "c-2"}})
		case "/data/external/user/item/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"result_list": []map[string]any{{"new_issue": 2, "new_play": 100, "total_issue": 20, "total_fans": 500}}}})
		case "/data/external/item/base/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"result": map[string]any{"total_play": 123, "total_like": 10}}})
		case "/media/asset.bin":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("bytes"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestDouyinOpenTCK(t *testing.T) {
	srv := newMockDouyinOpenServer(t, nil)
	defer srv.Close()

	body := []byte(`{"event":"item_comment_reply","content":{"item_id":"item-1","comment_id":"c-9","text":"hi"}}`)
	hdr := http.Header{}
	hdr.Set("X-Douyin-Signature", signDouyinSHA1("wh-sec", body))
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: douyinopen.NewFactory(douyinopen.WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "dy-open-1",
			Config: map[string]any{
				"client_key":     "ck",
				"client_secret":  "cs",
				"access_token":   "tok-1",
				"refresh_token":  "rt-1",
				"open_id":        "open-1",
				"webhook_secret": "wh-sec",
				"api_base_url":   srv.URL,
			},
		},
		ContentSubj: domain.PublicationSubject("item-1", ""),
		WebhookRequest: &provider.WebhookRequest{
			Method:  http.MethodPost,
			Headers: hdr,
			Body:    body,
		},
	})
}

func TestDouyinOpenOAuthAndWebhookVerify(t *testing.T) {
	st := &mockDouyinOpenState{}
	srv := newMockDouyinOpenServer(t, st)
	defer srv.Close()

	drv, err := douyinopen.NewFactory(douyinopen.WithHTTPClient(srv.Client())).NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "dy-open-2",
		Config: map[string]any{
			"client_key":     "ck",
			"client_secret":  "cs",
			"webhook_secret": "wh-sec",
			"api_base_url":   srv.URL,
			"authorize_url":  srv.URL + "/oauth/connect?existing=1",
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
	ch, err := auth.StartAuth(context.Background(), provider.StartAuthRequest{
		Params: map[string]any{"redirect_uri": "https://example.com/custom-cb"},
	})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	parsedAuthURL, err := url.Parse(ch.OAuthURL)
	if err != nil || parsedAuthURL.Query().Get("existing") != "1" || parsedAuthURL.Query().Get("redirect_uri") != "https://example.com/custom-cb" {
		t.Fatalf("expected url.Parse to preserve existing query and set redirect_uri, got %q err=%v", ch.OAuthURL, err)
	}
	done, err := auth.SubmitAuth(context.Background(), domain.AuthSubmission{SessionID: ch.SessionID, Code: "code-1"})
	if err != nil || done.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("SubmitAuth: %+v %v", done, err)
	}
	st.mu.Lock()
	verifier := st.lastCodeVerifier
	redir := st.lastRedirectURI
	st.mu.Unlock()
	if verifier == "" || redir != "https://example.com/custom-cb" {
		t.Fatalf("expected code_verifier and redirect_uri in /oauth/access_token/, got verifier=%q redirect_uri=%q", verifier, redir)
	}

	wh, _ := provider.As[provider.WebhookInboundPort](drv)
	challengeBody := []byte(`{"event":"verify_webhook","content":{"challenge":999}}`)
	chHdr := http.Header{}
	chHdr.Set("X-Douyin-Signature", signDouyinSHA1("wh-sec", challengeBody))
	resp, err := wh.HandleWebhook(context.Background(), provider.WebhookRequest{
		Method:  http.MethodPost,
		Headers: chHdr,
		Body:    challengeBody,
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("verify_webhook: %+v %v", resp, err)
	}
}

func TestDouyinOpenOAuthCallbackURLTicketRollbackLogoutAndSSRF(t *testing.T) {
	ctx := context.Background()
	srv := newMockDouyinOpenServer(t, nil)
	defer srv.Close()

	var cleared []string
	drvTicket, err := douyinopen.NewFactory(douyinopen.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "dy-open-ticket",
		Config:    map[string]any{"api_base_url": srv.URL},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, _ map[string]any, clearKeys []string) error {
			if clearKeys != nil {
				cleared = clearKeys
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
		Fields: map[string]string{"access_token": "dy-tok", "refresh_token": "dy-rt", "open_id": "open-9"},
	})
	if err != nil || done.Kind != domain.AuthStepKindCompleted || done.Method != domain.AuthMethodTicket {
		t.Fatalf("ticket SubmitAuth failed: %+v %v", done, err)
	}
	// Invalid ticket must fail without corrupting existing tokens or open_id.
	if _, err := authTicket.SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Fields: map[string]string{"access_token": "bad-tok", "open_id": "open-bad"},
	}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for bad-tok, got %v", err)
	}
	ss, err := authTicket.SessionState(ctx)
	if err != nil || ss.Patch["access_token"] != "dy-tok" || ss.Patch["open_id"] != "open-9" {
		t.Fatalf("unexpected SessionState after rejected ticket: %+v err=%v", ss, err)
	}
	if !slices.Contains(ss.ClearKeys, "open_id") {
		t.Fatalf("expected open_id in ClearKeys, got %v", ss.ClearKeys)
	}

	// Logout clears open_id from SessionState and persisted clearKeys.
	if err := authTicket.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	ssOut, _ := authTicket.SessionState(ctx)
	if _, exists := ssOut.Patch["open_id"]; exists {
		t.Fatalf("expected open_id cleared on Logout, got %+v", ssOut.Patch)
	}
	if !slices.Contains(cleared, "open_id") {
		t.Fatalf("expected open_id in persisted clearKeys on Logout, got %v", cleared)
	}

	drvOAuth, err := douyinopen.NewFactory(douyinopen.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "dy-open-cb",
		Config:    map[string]any{"client_key": "ck", "client_secret": "cs", "api_base_url": srv.URL},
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
		Fields:    map[string]string{"callback_url": "https://example.com/cb?code=dy-code&state=" + ch.ChallengeID},
	})
	if err != nil || cbDone.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("OAuth callback_url SubmitAuth failed: %+v %v", cbDone, err)
	}

	// Default NewFactory() (no WithHTTPClient) blocks loopback URLs via SSRF guard.
	drvDefault, err := douyinopen.NewFactory().NewDriver(ctx, provider.AccountConfig{
		AccountID: "dy-open-ssrf",
		Config:    map[string]any{"access_token": "tok-1", "api_base_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drvDefault.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drvDefault.Stop(ctx) }()
	if _, _, err := drvDefault.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{RemoteURL: srv.URL + "/media/asset.bin"}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected SSRF ErrPermissionDenied on default factory DownloadMedia, got %v", err)
	}
	if _, err := drvDefault.(provider.MediaPort).UploadMedia(ctx, provider.UploadMediaRequest{Ref: domain.MediaRef{RemoteURL: srv.URL + "/media/asset.bin"}}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected SSRF ErrPermissionDenied on default factory UploadMedia, got %v", err)
	}
}

func TestDouyinOpenReviewRemediation(t *testing.T) {
	ctx := context.Background()
	var (
		mu             sync.Mutex
		mode           string
		lastCreatePath string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		curMode := mode
		mu.Unlock()
		switch r.URL.Path {
		case "/api/douyin/v1/video/video_list/":
			if curMode == "html" {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("<html>gateway error</html>"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"list": []any{}, "has_more": false}})
		case "/api/douyin/v1/video/upload_video/":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"video": map[string]any{"video_id": ""}}})
		case "/api/douyin/v1/video/create_video/", "/api/douyin/v1/video/create_image_text/":
			mu.Lock()
			lastCreatePath = r.URL.Path
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"item_id": "item-v"}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var lastCleared []string
	drv, err := douyinopen.NewFactory(douyinopen.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "dy-open-rem",
		Config:    map[string]any{"api_base_url": srv.URL, "access_token": "tok-old", "refresh_token": "rt-old", "open_id": "open-old"},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, _ map[string]any, clearKeys []string) error {
			lastCleared = slices.Clone(clearKeys)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// HandleWebhook while stopped returns 503 + ErrAccountNotReady.
	whResp, whErr := drv.(provider.WebhookInboundPort).HandleWebhook(ctx, provider.WebhookRequest{Method: http.MethodPost, Body: []byte(`{}`)})
	if whResp.StatusCode != http.StatusServiceUnavailable || !errors.Is(whErr, domain.ErrAccountNotReady) {
		t.Fatalf("expected 503/ErrAccountNotReady while stopped, got resp=%+v err=%v", whResp, whErr)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	// validateTicket with 200 HTML returns ErrUpstreamTemporary.
	mu.Lock()
	mode = "html"
	mu.Unlock()
	if _, err := drv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Fields: map[string]string{"access_token": "tok-html"},
	}); !errors.Is(err, domain.ErrUpstreamTemporary) {
		t.Fatalf("expected ErrUpstreamTemporary on 200 HTML validateTicket, got %v", err)
	}

	// Ticket submit omitting open_id/refresh_token clears both stale fields.
	mu.Lock()
	mode = "ok"
	mu.Unlock()
	if _, err := drv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Fields: map[string]string{"access_token": "tok-new"},
	}); err != nil {
		t.Fatalf("ticket SubmitAuth failed: %v", err)
	}
	if !slices.Contains(lastCleared, "refresh_token") || !slices.Contains(lastCleared, "open_id") {
		t.Fatalf("expected refresh_token and open_id cleared, got %v", lastCleared)
	}
	ss, _ := drv.(provider.AuthPort).SessionState(ctx)
	if _, ok := ss.Patch["open_id"]; ok {
		t.Fatalf("expected open_id cleared from SessionState, got %+v", ss.Patch)
	}

	// UploadMedia returning empty video_id returns ErrUpstreamTemporary.
	if _, err := drv.(provider.MediaPort).UploadMedia(ctx, provider.UploadMediaRequest{
		Ref: domain.MediaRef{InlineBytes: []byte("vid"), MimeType: "video/mp4", Filename: "clip.mp4"},
	}); !errors.Is(err, domain.ErrUpstreamTemporary) {
		t.Fatalf("expected ErrUpstreamTemporary for empty video_id, got %v", err)
	}

	// PublishContent with default ContentKindPost + video/mp4 routes to /create_video/.
	if _, err := drv.(provider.ContentPort).PublishContent(ctx, provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Body:  "video post",
		Media: []domain.MediaRef{{ProviderMediaID: "vid-1", MimeType: "video/mp4"}},
	}); err != nil {
		t.Fatalf("PublishContent failed: %v", err)
	}
	mu.Lock()
	cp := lastCreatePath
	mu.Unlock()
	if cp != "/api/douyin/v1/video/create_video/" {
		t.Fatalf("expected /create_video/ for default kind + video/mp4, got %q", cp)
	}
}
