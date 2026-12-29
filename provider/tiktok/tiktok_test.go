package tiktok

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/testing/societytest"
)

type mockTikTokServer struct {
	mu           sync.Mutex
	forceStatus  int
	forceHeaders http.Header
	forceBody    string
	pubSeq       int
}

func newMockTikTokServer() (*mockTikTokServer, *httptest.Server) {
	ms := &mockTikTokServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ms.mu.Lock()
		fs, fh, fb := ms.forceStatus, ms.forceHeaders, ms.forceBody
		ms.mu.Unlock()
		if fs != 0 {
			for k, vals := range fh {
				for _, v := range vals {
					w.Header().Add(k, v)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(fs)
			_, _ = w.Write([]byte(fb))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v2/oauth/token/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "tt-access-1",
				"refresh_token": "tt-refresh-1",
				"expires_in":    86400,
				"open_id":       "open-123",
			})
		case r.URL.Path == "/v2/oauth/revoke/":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case r.URL.Path == "/v2/user/info/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "ok", "message": ""},
				"data": map[string]any{
					"user": map[string]any{
						"open_id":         "open-123",
						"display_name":    "Creator Demo",
						"avatar_url":      "https://example.com/a.png",
						"follower_count":  1200,
						"following_count": 42,
						"likes_count":     9800,
						"video_count":     15,
					},
				},
			})
		case r.URL.Path == "/v2/post/publish/video/init/":
			ms.mu.Lock()
			ms.pubSeq++
			id := fmt.Sprintf("v_pub_%d", ms.pubSeq)
			ms.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "ok", "message": ""},
				"data": map[string]any{
					"publish_id": id,
					"upload_url": "https://upload.tiktokapis.com/" + id,
				},
			})
		case r.URL.Path == "/v2/post/publish/inbox/video/init/":
			ms.mu.Lock()
			ms.pubSeq++
			id := fmt.Sprintf("v_inbox_%d", ms.pubSeq)
			ms.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "ok", "message": ""},
				"data":  map[string]any{"publish_id": id},
			})
		case r.URL.Path == "/v2/post/publish/status/fetch/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "ok", "message": ""},
				"data":  map[string]any{"status": "PUBLISH_COMPLETE"},
			})
		case r.URL.Path == "/v2/video/query/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "ok", "message": ""},
				"data": map[string]any{
					"videos": []map[string]any{{
						"id":            "vid-1",
						"view_count":    5000,
						"like_count":    300,
						"comment_count": 20,
						"share_count":   10,
					}},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "not_found", "message": r.URL.Path}})
		}
	}))
	return ms, srv
}

func signTikTokBody(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	return "t=" + ts + ",s=" + hex.EncodeToString(mac.Sum(nil))
}

func TestTikTokAPIFlowsWebhookAndErrors(t *testing.T) {
	ctx := context.Background()
	ms, srv := newMockTikTokServer()
	defer srv.Close()

	f := NewFactory(WithHTTPClient(srv.Client()))
	drv, err := f.NewDriver(ctx, provider.AccountConfig{
		AccountID: "tt-1",
		Config: map[string]any{
			"client_key":     "ck-1",
			"client_secret":  "cs-1",
			"redirect_uri":   "https://app.example.com/tt/cb",
			"api_base_url":   srv.URL,
			"webhook_secret": "wh-secret-42",
			"audited":        false,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(context.Background()) }()

	// AuthPort PKCE flow.
	authPort := drv.(provider.AuthPort)
	ch, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: "oauth"})
	if err != nil || !strings.Contains(ch.OAuthURL, "code_challenge_method=S256") {
		t.Fatalf("StartAuth: ch=%+v err=%v", ch, err)
	}
	done, err := authPort.SubmitAuth(ctx, domain.AuthSubmission{SessionID: ch.SessionID, Code: "code-ok"})
	if err != nil || done.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("SubmitAuth: done=%+v err=%v", done, err)
	}

	// Unaudited app note + SELF_ONLY enforcement.
	rep := drv.ResolveCapabilities(ctx)
	if len(rep.Notes) == 0 || !rep.Has(capability.PublishVideo) {
		t.Fatalf("expected unaudited note and PublishVideo active, got %+v", rep)
	}
	pubPort := drv.(provider.PublishingPort)
	if _, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{
		Kind:   domain.ContentKindShortVideo,
		Title:  "public blocked",
		Extras: domain.Extras{"tiktok.privacy_level": "PUBLIC_TO_EVERYONE"},
	}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for unaudited public post, got %v", err)
	}

	pub, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{
		Kind:   domain.ContentKindShortVideo,
		Title:  "self only ok",
		Extras: domain.Extras{"tiktok.privacy_level": "SELF_ONLY", "tiktok.disable_duet": true},
	})
	if err != nil || !strings.HasPrefix(pub.PublicationID, "v_pub_") {
		t.Fatalf("PublishContent: pub=%+v err=%v", pub, err)
	}

	if draft, err := pubPort.SaveDraft(ctx, provider.SaveDraftRequest{Kind: domain.ContentKindShortVideo, Title: "d"}); err != nil || draft.DraftID == "" {
		t.Fatalf("SaveDraft: draft=%+v err=%v", draft, err)
	}
	if st, err := pubPort.GetPublishStatus(ctx, pub.PublicationID); err != nil || st.Status != domain.PublishStatusPublished {
		t.Fatalf("GetPublishStatus: st=%+v err=%v", st, err)
	}
	if _, err := pubPort.SchedulePublish(ctx, provider.SchedulePublishRequest{}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability for SchedulePublish, got %v", err)
	}
	if err := pubPort.DeletePublication(ctx, provider.DeletePublicationRequest{PublicationID: pub.PublicationID}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability for DeletePublication, got %v", err)
	}

	// Token refresh.
	if err := drv.(*Driver).RefreshToken(ctx); err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}

	// MediaPort upload & download.
	mediaPort := drv.(provider.MediaPort)
	uploaded, err := mediaPort.UploadMedia(ctx, provider.UploadMediaRequest{
		Ref: domain.MediaRef{InlineBytes: []byte("fake-mp4-bytes"), MimeType: "video/mp4", Filename: "clip.mp4"},
	})
	if err != nil || uploaded.State() != domain.MediaRefStateRemoteURL {
		t.Fatalf("UploadMedia: ref=%+v err=%v", uploaded, err)
	}
	rc, meta, err := mediaPort.DownloadMedia(ctx, uploaded)
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}
	gotBytes, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(gotBytes, []byte("fake-mp4-bytes")) || meta.MimeType != "video/mp4" {
		t.Fatalf("DownloadMedia mismatch: %q %+v", string(gotBytes), meta)
	}

	// AnalyticsPort.
	ana := drv.(provider.AnalyticsPort)
	am, err := ana.GetAccountMetrics(ctx, provider.GetAccountMetricsRequest{})
	if err != nil || am.Counters["follower_count"] != 1200 {
		t.Fatalf("GetAccountMetrics: %+v err=%v", am, err)
	}
	cm, err := ana.GetContentMetrics(ctx, provider.GetContentMetricsRequest{ContentID: "vid-1"})
	if err != nil || cm.Counters["view_count"] != 5000 {
		t.Fatalf("GetContentMetrics: %+v err=%v", cm, err)
	}

	// WebhookInboundPort signature verification.
	wh := drv.(provider.WebhookInboundPort)
	body := []byte(`{"event":"video.publish.complete","content":"ok"}`)
	badHdr := http.Header{}
	badHdr.Set("TikTok-Signature", "t=1700000000,s=deadbeef")
	badResp, err := wh.HandleWebhook(ctx, provider.WebhookRequest{
		Method:  http.MethodPost,
		Headers: badHdr,
		Body:    body,
	})
	if !errors.Is(err, domain.ErrPermissionDenied) || badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 and ErrPermissionDenied on invalid signature, got %+v err=%v", badResp, err)
	}
	goodHdr := http.Header{}
	goodHdr.Set("TikTok-Signature", signTikTokBody("wh-secret-42", "1700000000", body))
	goodResp, err := wh.HandleWebhook(ctx, provider.WebhookRequest{
		Method:  http.MethodPost,
		Headers: goodHdr,
		Body:    body,
	})
	if err != nil || goodResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid signature, got %+v err=%v", goodResp, err)
	}

	// Error mapping checks.
	for _, tc := range []struct {
		status    int
		headers   http.Header
		want      error
		retryable bool
		retryMin  time.Duration
	}{
		{401, nil, domain.ErrAuthRequired, false, 0},
		{403, nil, domain.ErrPermissionDenied, false, 0},
		{404, nil, domain.ErrNotFound, false, 0},
		{429, http.Header{"Retry-After": []string{"15"}}, domain.ErrRateLimited, true, 15 * time.Second},
		{503, nil, domain.ErrUpstreamTemporary, true, 0},
	} {
		ms.mu.Lock()
		ms.forceStatus, ms.forceHeaders, ms.forceBody = tc.status, tc.headers, `{"error":{"code":"err","message":"msg"}}`
		ms.mu.Unlock()
		_, err := pubPort.GetPublishStatus(ctx, "p1")
		if !errors.Is(err, tc.want) || domain.IsRetryable(err) != tc.retryable {
			t.Fatalf("status %d: got %v (retryable=%v), want %v (retryable=%v)", tc.status, err, domain.IsRetryable(err), tc.want, tc.retryable)
		}
		if tc.retryMin > 0 && domain.RetryAfterOf(err) < tc.retryMin {
			t.Fatalf("status %d: retryAfter=%v want>=%v", tc.status, domain.RetryAfterOf(err), tc.retryMin)
		}
	}
}

func TestTikTokAPITCK(t *testing.T) {
	_, srv := newMockTikTokServer()
	defer srv.Close()

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewFactory(WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "tck-tiktok-api",
			Config: map[string]any{
				"client_key":    "tck-ck",
				"client_secret": "tck-cs",
				"redirect_uri":  "https://app.example.com/tt/cb",
				"api_base_url":  srv.URL,
				"audited":       true,
			},
		},
		AuthMethod: "oauth",
		AuthCode:   "tck-code",
		ContentID:  "vid-1",
	})
}
