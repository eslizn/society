package douyinopen

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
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

func TestDescriptorMetadata(t *testing.T) {
	desc := NewFactory().Descriptor()
	if desc.Type != ProviderType || ProviderType != "douyin.open_api" {
		t.Fatalf("Type = %q, want %q", desc.Type, "douyin.open_api")
	}
	if desc.Platform != Platform || Platform != "douyin" {
		t.Fatalf("Platform = %q, want %q", desc.Platform, "douyin")
	}
	if desc.AccessChannel != provider.AccessChannelOfficial {
		t.Fatalf("AccessChannel = %q, want %q", desc.AccessChannel, provider.AccessChannelOfficial)
	}
	if desc.AccountKind != provider.AccountKindOpenAuthorized {
		t.Fatalf("AccountKind = %q, want %q", desc.AccountKind, provider.AccountKindOpenAuthorized)
	}
	if !desc.StaticCaps.Has(capability.RuntimeOfficialAPI) {
		t.Fatalf("expected StaticCaps to include %q", capability.RuntimeOfficialAPI)
	}
	if got := StaticCaps().Len(); got != 14 {
		t.Fatalf("StaticCaps().Len() = %d, want 14", got)
	}
}

func TestMapOpenAPIError(t *testing.T) {
	now := time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC)
	hdr := http.Header{"Retry-After": {"7"}}
	cases := []struct {
		name   string
		status int
		code   int
		want   error
	}{
		{"expired_token", http.StatusOK, 10008, domain.ErrAuthRequired},
		{"rate_code", http.StatusOK, 2190004, domain.ErrRateLimited},
		{"scope_denied", http.StatusOK, 2100004, domain.ErrPermissionDenied},
		{"bad_arg_code", http.StatusOK, 2100005, domain.ErrInvalidArgument},
		{"http_401", http.StatusUnauthorized, 0, domain.ErrAuthRequired},
		{"http_403", http.StatusForbidden, 0, domain.ErrPermissionDenied},
		{"http_404", http.StatusNotFound, 0, domain.ErrNotFound},
		{"http_413", http.StatusRequestEntityTooLarge, 0, domain.ErrPayloadTooLarge},
		{"http_400", http.StatusBadRequest, 0, domain.ErrInvalidArgument},
		{"http_429", http.StatusTooManyRequests, 0, domain.ErrRateLimited},
		{"http_500", http.StatusInternalServerError, 0, domain.ErrUpstreamTemporary},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := mapOpenAPIError(tc.status, tc.code, "", hdr, now)
			if !errors.Is(err, tc.want) {
				t.Fatalf("mapOpenAPIError(%d, %d) = %v, want %v", tc.status, tc.code, err, tc.want)
			}
		})
	}
}

func TestDouyinOpenAPITCK(t *testing.T) {
	const webhookSecret = "dy-wh-secret"
	mediaStore := make(map[string][]byte)
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/oauth/access_token/":
			_, _ = w.Write([]byte(`{"data":{"access_token":"act.tck","refresh_token":"rft.tck","open_id":"oid-1","error_code":0}}`))
		case r.URL.Path == "/api/douyin/v1/video/upload_image/" || r.URL.Path == "/api/douyin/v1/video/upload_video/":
			_ = r.ParseMultipartForm(4 << 20)
			for _, fhs := range r.MultipartForm.File {
				f, _ := fhs[0].Open()
				buf := make([]byte, fhs[0].Size)
				_, _ = f.Read(buf)
				_ = f.Close()
				mu.Lock()
				mediaStore["img-1"] = buf
				mu.Unlock()
			}
			_, _ = w.Write([]byte(`{"data":{"image":{"image_id":"img-1"},"video":{"video_id":"img-1"},"error_code":0}}`))
		case strings.HasPrefix(r.URL.Path, "/media/"):
			mu.Lock()
			data := mediaStore["img-1"]
			mu.Unlock()
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write(data)
		case r.URL.Path == "/api/douyin/v1/video/create_image_text/" || r.URL.Path == "/api/douyin/v1/video/create_video/":
			_, _ = w.Write([]byte(`{"data":{"item_id":"item-1","error_code":0}}`))
		case r.URL.Path == "/api/douyin/v1/video/video_data/":
			_, _ = w.Write([]byte(`{"data":{"list":[{"item_id":"item-1","title":"t","share_url":"https://www.douyin.com/video/item-1"}],"error_code":0}}`))
		case r.URL.Path == "/api/douyin/v1/video/delete/":
			_, _ = w.Write([]byte(`{"data":{"error_code":0}}`))
		case r.URL.Path == "/item/comment/list/":
			_, _ = w.Write([]byte(`{"data":{"list":[{"comment_id":"c1","content":"nice","create_time":1700000000}],"has_more":false,"error_code":0}}`))
		case r.URL.Path == "/item/comment/reply/":
			_, _ = w.Write([]byte(`{"data":{"comment_id":"c1","error_code":0}}`))
		case r.URL.Path == "/item/comment/top/":
			_, _ = w.Write([]byte(`{"data":{"error_code":0}}`))
		case r.URL.Path == "/data/external/user/item/":
			_, _ = w.Write([]byte(`{"data":{"result_list":[{"new_issue":1,"new_play":100,"total_issue":10,"total_fans":500}],"error_code":0}}`))
		case r.URL.Path == "/data/external/item/base/":
			_, _ = w.Write([]byte(`{"data":{"result":{"total_play":120,"total_like":30,"total_comment":5,"total_share":2},"error_code":0}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{"error_code":0}}`))
		}
	}))
	defer srv.Close()

	whBody, _ := json.Marshal(map[string]any{
		"event": "receive_comment",
		"content": map[string]any{
			"item_id":    "item-1",
			"comment_id": "c-wh-1",
			"text":       "webhook comment",
		},
	})
	sum := sha1.Sum(append([]byte(webhookSecret), whBody...))
	whHeaders := make(http.Header)
	whHeaders.Set("Content-Type", "application/json")
	whHeaders.Set("X-Douyin-Signature", hex.EncodeToString(sum[:]))

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewFactory(WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID:    "dy-api-tck",
			ProviderType: ProviderType,
			Platform:     Platform,
			Config: map[string]any{
				"client_key":     "ck",
				"client_secret":  "cs",
				"access_token":   "act.initial",
				"open_id":        "oid-1",
				"redirect_uri":   "https://example.invalid/callback",
				"webhook_secret": webhookSecret,
				"api_base_url":   srv.URL,
				"authorize_url":  srv.URL + "/oauth",
			},
		},
		ContentID:          "item-1",
		ExpectWebhookEvent: true,
		WebhookRequest: &provider.WebhookRequest{
			Method:  http.MethodPost,
			Path:    "/webhooks/douyin.open_api/dy-api-tck",
			Headers: whHeaders,
			Body:    whBody,
		},
	})

	// Also verify auth_required capability gating on OpenAPI driver.
	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "dy-unauth",
		Config:    map[string]any{"client_key": "ck"},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	_ = drv.Start(context.Background())
	rep := drv.ResolveCapabilities(context.Background())
	if rep.Has(capability.PublishVideo) || !rep.Has(capability.AuthOAuth) {
		t.Fatalf("expected unauthed OpenAPI caps to keep AuthOAuth and disable PublishVideo: %v", rep.ActiveCaps.Slice())
	}
	_ = drv.Stop(context.Background())
}
