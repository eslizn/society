package douyinopen_test

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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

func newMockDouyinOpenServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth/access_token/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"access_token": "dy-new-tok", "refresh_token": "dy-new-rt", "open_id": "open-1", "expires_in": 3600}})
		case "/oauth/refresh_token/":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"access_token": "dy-refreshed", "refresh_token": "dy-rt-2", "expires_in": 3600}})
		case "/api/douyin/v1/video/video_list/":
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
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestDouyinOpenTCK(t *testing.T) {
	srv := newMockDouyinOpenServer(t)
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
	srv := newMockDouyinOpenServer(t)
	defer srv.Close()

	drv, err := douyinopen.NewFactory(douyinopen.WithHTTPClient(srv.Client())).NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "dy-open-2",
		Config: map[string]any{
			"client_key":     "ck",
			"client_secret":  "cs",
			"webhook_secret": "wh-sec",
			"api_base_url":   srv.URL,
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
	done, err := auth.SubmitAuth(context.Background(), domain.AuthSubmission{SessionID: ch.SessionID, Code: "code-1"})
	if err != nil || done.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("SubmitAuth: %+v %v", done, err)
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

func TestDouyinOpenOAuthCallbackURLAndTicketAuth(t *testing.T) {
	ctx := context.Background()
	srv := newMockDouyinOpenServer(t)
	defer srv.Close()

	drvTicket, err := douyinopen.NewFactory(douyinopen.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "dy-open-ticket",
		Config:    map[string]any{"api_base_url": srv.URL},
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
		Fields: map[string]string{"access_token": "dy-tok", "refresh_token": "dy-rt", "open_id": "open-9"},
	})
	if err != nil || done.Kind != domain.AuthStepKindCompleted || done.Method != domain.AuthMethodTicket {
		t.Fatalf("ticket SubmitAuth failed: %+v %v", done, err)
	}
	ss, err := authTicket.SessionState(ctx)
	if err != nil || ss.Patch["access_token"] != "dy-tok" || ss.Patch["open_id"] != "open-9" {
		t.Fatalf("unexpected SessionState after ticket auth: %+v err=%v", ss, err)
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
}
