package instagram

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebhookSignatureAndParsing(t *testing.T) {
	body := []byte(`{"object":"instagram","entry":[{"id":"ig-1","time":1700000000,"changes":[{"field":"comments","value":{"id":"c-10","text":"price please","media":{"id":"m-1"},"from":{"id":"u-9","username":"alice"}}}],"messaging":[{"sender":{"id":"u-8"},"timestamp":1700000001,"message":{"mid":"mid-1","text":"hi there"}}]}]}`)
	mac := hmac.New(sha256.New, []byte("secret-key"))
	_, _ = mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	if !VerifyWebhookSignature("secret-key", sig, body) {
		t.Fatal("expected valid HMAC signature")
	}
	if VerifyWebhookSignature("secret-key", "sha256=deadbeef", body) {
		t.Fatal("expected invalid HMAC signature to fail")
	}

	events, err := ParseWebhookPayload(body)
	if err != nil {
		t.Fatalf("ParseWebhookPayload: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d: %+v", len(events), events)
	}
	if events[0].Kind != "comment" || events[0].EventID != "c-10" || events[0].Sender != "@alice" {
		t.Fatalf("unexpected comment event: %+v", events[0])
	}
	if events[1].Kind != "direct_message" || events[1].EventID != "mid-1" || events[1].Text != "hi there" {
		t.Fatalf("unexpected DM event: %+v", events[1])
	}
}

func TestDiscoverBusinessAccountAndContainerFlow(t *testing.T) {
	hasLinked := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/me/accounts":
			if !hasLinked {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{{"id": "pg-1", "name": "My Page"}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{
						"id":   "pg-1",
						"name": "Acme Page",
						"instagram_business_account": map[string]any{
							"id":              "17841400123",
							"username":        "acme_ig",
							"name":            "Acme Studio",
							"followers_count": 4200,
							"media_count":     19,
						},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/17841400123/media":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "cont-1"})
		case r.Method == http.MethodGet && r.URL.Path == "/cont-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "cont-1", "status_code": "FINISHED"})
		case r.Method == http.MethodPost && r.URL.Path == "/17841400123/media_publish":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "ig-post-99"})
		case r.Method == http.MethodGet && r.URL.Path == "/ig-post-99":
			_ = json.NewEncoder(w).Encode(map[string]any{"permalink": "https://www.instagram.com/p/ABC123/"})
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := New()
	c.GraphBaseURL = srv.URL
	c.AppID = "app-1"
	c.AppSecret = "sec-1"

	ctx := context.Background()
	if _, err := c.DiscoverBusinessAccount(ctx, "tok"); !errors.Is(err, ErrNoBusinessAccount) {
		t.Fatalf("expected ErrNoBusinessAccount, got %v", err)
	}

	hasLinked = true
	acc, err := c.DiscoverBusinessAccount(ctx, "tok")
	if err != nil || acc.ID != "17841400123" || acc.PageName != "Acme Page" {
		t.Fatalf("DiscoverBusinessAccount failed: %v, %+v", err, acc)
	}

	cid, err := c.CreateImageContainer(ctx, "tok", acc.ID, "https://cdn.test/a.jpg", "hello", false)
	if err != nil || cid != "cont-1" {
		t.Fatalf("CreateImageContainer failed: %v, %q", err, cid)
	}
	st, err := c.GetContainerStatus(ctx, "tok", cid)
	if err != nil || st.StatusCode != "FINISHED" {
		t.Fatalf("GetContainerStatus failed: %v, %+v", err, st)
	}
	postID, err := c.PublishContainer(ctx, "tok", acc.ID, cid)
	if err != nil || postID != "ig-post-99" {
		t.Fatalf("PublishContainer failed: %v, %q", err, postID)
	}
	link, err := c.GetMediaPermalink(ctx, "tok", postID)
	if err != nil || !strings.Contains(link, "instagram.com/p/ABC123") {
		t.Fatalf("GetMediaPermalink failed: %v, %q", err, link)
	}
}
