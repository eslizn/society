package xapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	xapi "github.com/eslizn/society/provider/x_api"
	"github.com/eslizn/society/testing/societytest"
)

func newMockXAPIServer(t *testing.T, uploadCmds *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case p == "/2/oauth2/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "x-tok-2", "refresh_token": "x-rt-2", "expires_in": 7200})
		case p == "/2/oauth2/revoke":
			_ = json.NewEncoder(w).Encode(map[string]any{"revoked": true})
		case p == "/2/users/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "100", "name": "Alice", "username": "alice", "public_metrics": map[string]any{"followers_count": 10, "tweet_count": 5}}})
		case strings.HasPrefix(p, "/2/users/100/following"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "200", "name": "Bob", "username": "bob"}}})
		case strings.HasPrefix(p, "/2/users/100/blocking"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"blocking": true}})
		case strings.HasPrefix(p, "/2/users/100/likes"), strings.HasPrefix(p, "/2/users/100/retweets"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"liked": true}})
		case strings.HasPrefix(p, "/2/users/100/bookmarks"):
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "tw-1", "text": "saved"}}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"bookmarked": true}})
			}
		case p == "/2/users/100/tweets" || p == "/2/tweets/search/recent":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "tw-1", "text": "hello", "author_id": "100", "created_at": "2026-12-01T00:00:00Z"}}})
		case p == "/2/tweets" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "tw-new"}})
		case strings.HasPrefix(p, "/2/tweets/"):
			if r.Method == http.MethodDelete {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"deleted": true}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "tw-1", "text": "hello", "public_metrics": map[string]any{"like_count": 7}}})
			}
		case p == "/2/dm_events":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "dm-1", "text": "yo", "sender_id": "200", "dm_conversation_id": "conv-1", "created_at": "2026-12-01T00:00:00Z"}}})
		case strings.HasPrefix(p, "/2/dm_conversations/with/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"dm_conversation_id": "conv-1", "dm_event_id": "dm-2"}})
		case p == "/1.1/media/upload.json":
			if uploadCmds != nil {
				uploadCmds.Add(1)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"media_id_string": "media-1"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestXAPITCK(t *testing.T) {
	var cmds atomic.Int32
	srv := newMockXAPIServer(t, &cmds)
	defer srv.Close()

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: xapi.NewFactory(xapi.WithHTTPClient(srv.Client()), xapi.WithUploadChunkSize(8)),
		AccountConfig: provider.AccountConfig{
			AccountID: "x-api-1",
			Config: map[string]any{
				"client_id":       "cid",
				"access_token":    "tok-1",
				"refresh_token":   "rt-1",
				"api_base_url":    srv.URL,
				"upload_base_url": srv.URL,
				"plan_tier":       "pro",
			},
		},
		TargetSubject: domain.ConversationSubject("conv-1"),
		ContentSubj:   domain.PublicationSubject("tw-1", ""),
	})
	if cmds.Load() < 3 {
		t.Fatalf("expected chunked INIT/APPEND/FINALIZE upload requests, got %d", cmds.Load())
	}
}

func TestXAPIPlanTierFreeAndThread(t *testing.T) {
	srv := newMockXAPIServer(t, nil)
	defer srv.Close()

	drv, err := xapi.NewFactory(xapi.WithHTTPClient(srv.Client())).NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "x-api-free",
		Config: map[string]any{
			"client_id":    "cid",
			"access_token": "tok-1",
			"api_base_url": srv.URL,
			"plan_tier":    "free",
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(context.Background()) }()

	rep := drv.ResolveCapabilities(context.Background())
	if rep.Has(capability.MessagingSend) || rep.Has(capability.ContentSearch) {
		t.Fatalf("free tier must disable MessagingSend and ContentSearch, active=%v", rep.ActiveCaps.Slice())
	}
	if !rep.Has(capability.PublishText) {
		t.Fatal("free tier must keep PublishText active")
	}
	content, _ := provider.As[provider.ContentPort](drv)
	pub, err := content.PublishContent(context.Background(), provider.PublishContentRequest{
		Kind: domain.ContentKindThread,
		Body: "first\n---\nsecond",
	})
	if err != nil || pub.PublicationID == "" {
		t.Fatalf("PublishContent thread failed: %+v %v", pub, err)
	}
}
