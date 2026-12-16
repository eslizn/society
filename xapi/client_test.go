package xapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPKCEAndBuildAuthURL(t *testing.T) {
	c := New()
	c.ClientID = "x-client-123"
	c.OAuthURL = "https://x.com/i/oauth2/authorize"

	challenge := PKCEChallenge("test-verifier-string")
	if challenge == "" || strings.ContainsAny(challenge, "+/=") {
		t.Fatalf("expected URL-safe unpadded PKCE challenge, got %q", challenge)
	}

	authURL, err := c.BuildAuthURL("https://app.example.com/oauth/x/callback", "st-1", challenge, ScopesForTier("pro"))
	if err != nil {
		t.Fatalf("BuildAuthURL: %v", err)
	}
	for _, want := range []string{
		"client_id=x-client-123",
		"code_challenge=" + challenge,
		"code_challenge_method=S256",
		"state=st-1",
		"dm.write",
	} {
		if !strings.Contains(authURL, want) {
			t.Fatalf("authURL %q missing %q", authURL, want)
		}
	}
}

func TestSplitThreadBoundsAndNumbering(t *testing.T) {
	short := "Hello X world"
	if got := SplitThread(short, 280); len(got) != 1 || got[0] != short {
		t.Fatalf("short text unexpectedly split: %+v", got)
	}

	long := strings.Repeat("Shipping multi-platform social publishing. ", 15)
	chunks := SplitThread(long, 140)
	if len(chunks) < 3 {
		t.Fatalf("expected at least 3 chunks, got %d", len(chunks))
	}
	for i, chunk := range chunks {
		if n := len([]rune(chunk)); n > 140 {
			t.Fatalf("chunk %d exceeded limit (%d > 140): %q", i, n, chunk)
		}
	}
	if !strings.HasSuffix(chunks[0], "(1/"+string(rune('0'+len(chunks)))+")") && !strings.Contains(chunks[0], "(1/") {
		t.Fatalf("expected numbering suffix on first chunk, got %q", chunks[0])
	}
}

func TestClientTokenTweetMentionsAndMetrics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/2/oauth2/token":
			_ = json.NewEncoder(w).Encode(TokenResponse{
				TokenType:    "bearer",
				ExpiresIn:    7200,
				AccessToken:  "atk-1",
				RefreshToken: "rtk-1",
				Scope:        "tweet.read tweet.write users.read offline.access",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/2/users/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": User{
					ID:       "9001",
					Name:     "Acme X",
					Username: "acmex",
					Verified: true,
					PublicMetrics: UserPublicMetrics{
						FollowersCount: 1250,
						FollowingCount: 88,
						TweetCount:     42,
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/1.1/media/upload.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_id_string": "media-777"})
		case r.Method == http.MethodPost && r.URL.Path == "/2/tweets":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": TweetResult{ID: "tw-101", Text: "hello"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/2/users/9001/mentions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []Tweet{
					{ID: "m-501", AuthorID: "u-2", Text: "@acmex pricing please"},
				},
				"includes": map[string]any{
					"users": []User{{ID: "u-2", Username: "bob", Name: "Bob"}},
				},
				"meta": map[string]any{"newest_id": "m-501"},
			})
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	c.UploadURL = srv.URL
	c.ClientID = "cid"
	c.ClientSecret = "csec"

	ctx := context.Background()
	tok, err := c.ExchangeCode(ctx, "code-1", "https://app.test/oauth/x/callback", "ver-1")
	if err != nil || tok.AccessToken != "atk-1" {
		t.Fatalf("ExchangeCode failed: %v, %+v", err, tok)
	}
	user, err := c.GetMe(ctx, tok.AccessToken)
	if err != nil || user.Username != "acmex" || user.PublicMetrics.FollowersCount != 1250 {
		t.Fatalf("GetMe failed: %v, %+v", err, user)
	}
	mediaID, err := c.UploadMedia(ctx, tok.AccessToken, "pic.png", []byte("pngdata"))
	if err != nil || mediaID != "media-777" {
		t.Fatalf("UploadMedia failed: %v, %q", err, mediaID)
	}
	tw, err := c.CreateTweet(ctx, tok.AccessToken, "hello", []string{mediaID}, "")
	if err != nil || tw.ID != "tw-101" {
		t.Fatalf("CreateTweet failed: %v, %+v", err, tw)
	}
	mentions, cursor, err := c.ListMentions(ctx, tok.AccessToken, user.ID, "")
	if err != nil || len(mentions) != 1 || mentions[0].AuthorUsername != "bob" || cursor != "m-501" {
		t.Fatalf("ListMentions failed: %v, %+v, cursor=%q", err, mentions, cursor)
	}
}
