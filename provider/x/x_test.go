package x

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/testing/societytest"
)

type xMockServer struct {
	mu                sync.Mutex
	expectedChallenge string
	tweetSeq          int
	tweetBodies       []map[string]any
	dmEvents          []map[string]any
	appendChunks      map[int][]byte
	uploadCommands    []string
	likesCalled       []string
	retweetsCalled    []string
	forceStatus       int
	forceHeaders      http.Header
	forceBody         string
}

func newXMockServer() (*xMockServer, *httptest.Server) {
	m := &xMockServer{
		appendChunks: make(map[int][]byte),
		dmEvents: []map[string]any{
			{
				"id":                 "dm-evt-99",
				"text":               "hello DM",
				"sender_id":          "u-1000",
				"dm_conversation_id": "conv-1000-2000",
				"created_at":         "2026-12-24T10:00:00Z",
			},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(m.handle))
	return m, srv
}

func (m *xMockServer) handle(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	forceStatus := m.forceStatus
	forceHeaders := m.forceHeaders
	forceBody := m.forceBody
	m.mu.Unlock()

	if forceStatus > 0 && r.URL.Path != "/2/oauth2/token" {
		for k, vs := range forceHeaders {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(forceStatus)
		_, _ = w.Write([]byte(forceBody))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/2/oauth2/token":
		_ = r.ParseForm()
		verifier := r.FormValue("code_verifier")
		if r.FormValue("grant_type") == "authorization_code" {
			sum := sha256.Sum256([]byte(verifier))
			gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
			m.mu.Lock()
			want := m.expectedChallenge
			m.mu.Unlock()
			if want != "" && gotChallenge != want {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"PKCE code_verifier mismatch"}`))
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token_type":    "bearer",
			"expires_in":    7200,
			"access_token":  "x-access-tok-123",
			"refresh_token": "x-refresh-tok-456",
			"scope":         DefaultScopes,
		})

	case r.URL.Path == "/2/oauth2/revoke":
		_, _ = w.Write([]byte(`{"revoked":true}`))

	case r.URL.Path == "/2/users/me":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"id":                "u-1000",
				"name":              "Society Bot",
				"username":          "society_dev",
				"description":       "Building Society v2",
				"profile_image_url": "https://pbs.twimg.com/avatar.png",
				"public_metrics": map[string]any{
					"followers_count": 4200,
					"following_count": 150,
					"tweet_count":     310,
					"listed_count":    25,
					"like_count":      900,
				},
			},
		})

	case strings.HasPrefix(r.URL.Path, "/2/users/by/username/"):
		uname := strings.TrimPrefix(r.URL.Path, "/2/users/by/username/")
		if uname == "tck-nonexistent-contact-id" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"title":"Not Found","detail":"User not found"}`))
			return
		}
		id := "u-2000"
		if uname == "u-1000" {
			id = "u-1000"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"id":       id,
				"name":     "Alice Dev",
				"username": uname,
			},
		})

	case strings.HasPrefix(r.URL.Path, "/2/users/") && !strings.Contains(r.URL.Path, "/likes") && !strings.Contains(r.URL.Path, "/retweets"):
		uid := strings.TrimPrefix(r.URL.Path, "/2/users/")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"id":       uid,
				"name":     "User " + uid,
				"username": "user_" + uid,
			},
		})

	case strings.HasPrefix(r.URL.Path, "/2/dm_conversations/with/") && strings.HasSuffix(r.URL.Path, "/messages"):
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		participant := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/2/dm_conversations/with/"), "/messages")
		text, _ := body["text"].(string)
		m.mu.Lock()
		m.dmEvents = append(m.dmEvents, map[string]any{
			"id":                 "dm-evt-99",
			"text":               text,
			"sender_id":          participant,
			"dm_conversation_id": participant,
			"created_at":         "2026-12-24T10:00:00Z",
		})
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"dm_conversation_id": "conv-1000-2000",
				"dm_event_id":        "dm-evt-99",
			},
		})

	case r.URL.Path == "/2/dm_events":
		m.mu.Lock()
		evs := append([]map[string]any(nil), m.dmEvents...)
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": evs,
		})

	case r.URL.Path == "/2/tweets" && r.Method == http.MethodPost:
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		m.tweetSeq++
		id := fmt.Sprintf("tw-%d", m.tweetSeq)
		m.tweetBodies = append(m.tweetBodies, body)
		m.mu.Unlock()
		text, _ := body["text"].(string)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"id": id, "text": text},
		})

	case strings.HasPrefix(r.URL.Path, "/2/tweets/search/recent"):
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"id":         "tw-reply-1",
					"text":       "Awesome thread!",
					"author_id":  "u-2000",
					"created_at": "2026-12-24T10:05:00Z",
					"public_metrics": map[string]any{
						"like_count":  5,
						"reply_count": 1,
					},
				},
			},
		})

	case strings.HasPrefix(r.URL.Path, "/2/tweets/") && r.Method == http.MethodGet:
		id := strings.TrimPrefix(r.URL.Path, "/2/tweets/")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"id":         id,
				"text":       "Published tweet body",
				"created_at": "2026-12-24T10:00:00Z",
				"public_metrics": map[string]any{
					"retweet_count":    14,
					"reply_count":      7,
					"like_count":       99,
					"quote_count":      3,
					"bookmark_count":   11,
					"impression_count": 5400,
				},
			},
		})

	case strings.HasPrefix(r.URL.Path, "/2/tweets/") && r.Method == http.MethodDelete:
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"deleted": true}})

	case strings.HasPrefix(r.URL.Path, "/2/users/") && strings.Contains(r.URL.Path, "/likes"):
		m.mu.Lock()
		m.likesCalled = append(m.likesCalled, r.Method+" "+r.URL.Path)
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"liked": r.Method == http.MethodPost}})

	case strings.HasPrefix(r.URL.Path, "/2/users/") && strings.Contains(r.URL.Path, "/retweets"):
		m.mu.Lock()
		m.retweetsCalled = append(m.retweetsCalled, r.Method+" "+r.URL.Path)
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"retweeted": r.Method == http.MethodPost}})

	case r.URL.Path == "/1.1/media/upload.json":
		ct := r.Header.Get("Content-Type")
		if strings.HasPrefix(ct, "multipart/form-data") {
			_ = r.ParseMultipartForm(8 << 20)
			cmd := r.FormValue("command")
			var seg int
			_, _ = fmt.Sscanf(r.FormValue("segment_index"), "%d", &seg)
			f, _, err := r.FormFile("media")
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			chunk, _ := io.ReadAll(f)
			_ = f.Close()
			m.mu.Lock()
			m.uploadCommands = append(m.uploadCommands, cmd)
			m.appendChunks[seg] = chunk
			m.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = r.ParseForm()
		cmd := r.FormValue("command")
		m.mu.Lock()
		m.uploadCommands = append(m.uploadCommands, cmd)
		m.mu.Unlock()
		switch cmd {
		case "INIT":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_id_string": "media-987654"})
		case "FINALIZE":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"media_id_string": "media-987654",
				"processing_info": map[string]any{"state": "succeeded"},
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}

	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"title":"Not Found","detail":"route not found"}`))
	}
}

func TestXOAuth2PKCEAndAllPorts(t *testing.T) {
	mockSrv, srv := newXMockServer()
	defer srv.Close()

	// Use 4-byte upload chunks so a 10-byte payload exercises 3 APPEND segments!
	factory := NewFactory(WithHTTPClient(srv.Client()), WithUploadChunkSize(4))
	desc := factory.Descriptor()
	if desc.Type != ProviderType || desc.Platform != Platform {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}
	secrets := provider.SecretFieldNames(desc.ConfigSchema)
	if !secrets["client_secret"] || !secrets["access_token"] || !secrets["refresh_token"] {
		t.Fatalf("expected secret fields in ConfigSchema, got %v", secrets)
	}

	ctx := context.Background()
	drv, err := factory.NewDriver(ctx, provider.AccountConfig{
		AccountID: "x-acct-1",
		Config: map[string]any{
			"client_id":       "client-abc",
			"client_secret":   "secret-xyz",
			"redirect_uri":    "https://app.example.com/callback",
			"api_base_url":    srv.URL,
			"upload_base_url": srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}

	// Starts in auth_required when no access_token is configured.
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer drv.Stop(ctx)
	if drv.Health(ctx).Status != domain.AccountStatusAuthRequired {
		t.Fatalf("expected auth_required, got %v", drv.Health(ctx).Status)
	}
	if rep := drv.ResolveCapabilities(ctx); rep.Has(capability.PublishText) || !rep.Has(capability.AuthOAuth) {
		t.Fatalf("expected publish disabled and auth.oauth active before login")
	}

	// 1. AuthPort (OAuth 2.0 PKCE S256)
	authPort := drv.(provider.AuthPort)
	ch, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: "oauth"})
	if err != nil || ch.Kind != domain.AuthStepKindOAuthURL || ch.OAuthURL == "" {
		t.Fatalf("StartAuth: %+v, err=%v", ch, err)
	}
	parsedURL, err := url.Parse(ch.OAuthURL)
	if err != nil {
		t.Fatalf("invalid OAuthURL: %v", err)
	}
	q := parsedURL.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" {
		t.Fatalf("missing PKCE S256 parameters in OAuthURL: %s", ch.OAuthURL)
	}
	mockSrv.mu.Lock()
	mockSrv.expectedChallenge = q.Get("code_challenge")
	mockSrv.mu.Unlock()

	watchCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	watchCh, err := authPort.WatchAuth(watchCtx, ch.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	if initCh := <-watchCh; initCh.Kind != domain.AuthStepKindOAuthURL {
		t.Fatalf("unexpected initial watch challenge: %+v", initCh)
	}

	doneCh, err := authPort.SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch.SessionID,
		Kind:      domain.AuthStepKindOAuthURL,
		Code:      "auth-code-999",
		Fields:    map[string]string{"state": q.Get("state")},
	})
	if err != nil || doneCh.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("SubmitAuth: %+v, err=%v", doneCh, err)
	}
	if step := <-watchCh; step.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("expected completed on watchCh, got %+v", step)
	}
	if drv.Health(ctx).Status != domain.AccountStatusOnline {
		t.Fatalf("expected online after PKCE login, got %v", drv.Health(ctx).Status)
	}
	sessJSON, err := drv.(*Driver).ExportSession(ctx)
	if err != nil || !strings.Contains(sessJSON, "x-access-tok-123") || !strings.Contains(sessJSON, "x-refresh-tok-456") {
		t.Fatalf("ExportSession: %q, err=%v", sessJSON, err)
	}

	// 2. MediaPort (chunked INIT / APPEND x3 / FINALIZE)
	mediaPort := drv.(provider.MediaPort)
	payload := []byte("0123456789")
	uploaded, err := mediaPort.UploadMedia(ctx, provider.UploadMediaRequest{
		Ref: domain.MediaRef{
			InlineBytes: payload,
			Filename:    "clip.png",
			MimeType:    "image/png",
		},
	})
	if err != nil {
		t.Fatalf("UploadMedia: %v", err)
	}
	mid, _ := uploaded.Extras.GetString("x.media_id")
	if mid != "media-987654" {
		t.Fatalf("expected x.media_id=media-987654, got %q", mid)
	}
	mockSrv.mu.Lock()
	reassembled := bytes.Join([][]byte{mockSrv.appendChunks[0], mockSrv.appendChunks[1], mockSrv.appendChunks[2]}, nil)
	cmds := append([]string(nil), mockSrv.uploadCommands...)
	mockSrv.mu.Unlock()
	if !bytes.Equal(reassembled, payload) {
		t.Fatalf("chunked APPEND reassembly mismatch: got %q, want %q", reassembled, payload)
	}
	if strings.Join(cmds, ",") != "INIT,APPEND,APPEND,APPEND,FINALIZE" {
		t.Fatalf("unexpected chunked upload sequence: %v", cmds)
	}

	// 3. PublishingPort (Single tweet with reply_settings/quote_tweet_id + Thread + Get + Delete)
	pubPort := drv.(provider.PublishingPort)
	single, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Body:  "Launching Society v2!",
		Media: []domain.MediaRef{uploaded},
		Extras: domain.Extras{
			"x.reply_settings": "mentionedUsers",
			"x.quote_tweet_id": "tw-orig-1",
		},
	})
	if err != nil || single.RemoteID != "tw-1" {
		t.Fatalf("PublishContent(single): %+v, err=%v", single, err)
	}
	threadPub, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{
		Kind: domain.ContentKindThread,
		Extras: domain.Extras{
			"x.thread_posts": []string{"Thread 1/3", "Thread 2/3", "Thread 3/3"},
		},
	})
	if err != nil {
		t.Fatalf("PublishContent(thread): %v", err)
	}
	tids, _ := threadPub.Extras.GetStringSlice("x.thread_ids")
	if len(tids) != 3 {
		t.Fatalf("expected 3 thread IDs, got %v", tids)
	}
	mockSrv.mu.Lock()
	// Index 0 = single tweet; indices 1,2,3 = thread tweets.
	if mockSrv.tweetBodies[0]["reply_settings"] != "mentionedUsers" || mockSrv.tweetBodies[0]["quote_tweet_id"] != "tw-orig-1" {
		t.Fatalf("expected reply_settings and quote_tweet_id on single tweet, got %+v", mockSrv.tweetBodies[0])
	}
	reply2, _ := mockSrv.tweetBodies[2]["reply"].(map[string]any)
	reply3, _ := mockSrv.tweetBodies[3]["reply"].(map[string]any)
	if reply2["in_reply_to_tweet_id"] != tids[0] || reply3["in_reply_to_tweet_id"] != tids[1] {
		t.Fatalf("thread reply chain broken: %+v / %+v", reply2, reply3)
	}
	mockSrv.mu.Unlock()

	if status, err := pubPort.GetPublishStatus(ctx, single.PublicationID); err != nil || status.Status != domain.PublishStatusPublished {
		t.Fatalf("GetPublishStatus: %+v, err=%v", status, err)
	}
	if err := pubPort.DeletePublication(ctx, provider.DeletePublicationRequest{PublicationID: single.PublicationID}); err != nil {
		t.Fatalf("DeletePublication: %v", err)
	}

	// 4. MessagingPort (DMs)
	msgPort := drv.(provider.MessagingPort)
	dm, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{
		TargetID: "u-2000",
		Kind:     domain.MessageKindText,
		Text:     "hello DM",
	})
	if err != nil || dm.MessageID != "dm-evt-99" {
		t.Fatalf("SendMessage(DM): %+v, err=%v", dm, err)
	}
	hist, err := msgPort.ListMessages(ctx, provider.ListMessagesRequest{TargetID: "conv-1000-2000"})
	if err != nil || len(hist.Messages) != 1 {
		t.Fatalf("ListMessages(DM): %+v, err=%v", hist, err)
	}
	if _, err := msgPort.EditMessage(ctx, provider.EditMessageRequest{TargetID: "u-2000", MessageID: dm.MessageID, Text: "x"}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability on EditMessage, got %v", err)
	}

	// 5. DirectoryPort
	dirPort := drv.(provider.DirectoryPort)
	meContact, err := dirPort.GetContact(ctx, "me")
	if err != nil || meContact.Handle != "@society_dev" {
		t.Fatalf("GetContact(me): %+v, err=%v", meContact, err)
	}
	alice, err := dirPort.GetContact(ctx, "@alice_dev")
	if err != nil || alice.ContactID != "u-2000" {
		t.Fatalf("GetContact(@alice_dev): %+v, err=%v", alice, err)
	}

	// 6. EngagementPort (Replies, Likes, Retweets)
	engPort := drv.(provider.EngagementPort)
	comments, err := engPort.ListComments(ctx, provider.ListCommentsRequest{ContentID: single.PublicationID})
	if err != nil || len(comments.Comments) != 1 {
		t.Fatalf("ListComments: %+v, err=%v", comments, err)
	}
	repComment, err := engPort.ReplyComment(ctx, provider.ReplyCommentRequest{ContentID: single.PublicationID, Text: "Appreciate it!"})
	if err != nil || repComment.CommentID == "" {
		t.Fatalf("ReplyComment: %+v, err=%v", repComment, err)
	}
	if err := engPort.DeleteComment(ctx, provider.DeleteCommentRequest{ContentID: single.PublicationID, CommentID: repComment.CommentID}); err != nil {
		t.Fatalf("DeleteComment: %v", err)
	}
	if active, err := engPort.SetReaction(ctx, provider.SetReactionRequest{SubjectID: single.PublicationID, Reaction: "like", Active: true}); err != nil || !active {
		t.Fatalf("SetReaction(like): active=%v err=%v", active, err)
	}
	if active, err := engPort.SetReaction(ctx, provider.SetReactionRequest{SubjectID: single.PublicationID, Reaction: "retweet", Active: true}); err != nil || !active {
		t.Fatalf("SetReaction(retweet): active=%v err=%v", active, err)
	}
	if active, err := engPort.SetReaction(ctx, provider.SetReactionRequest{SubjectID: single.PublicationID, Reaction: "like", Active: false}); err != nil || active {
		t.Fatalf("SetReaction(unlike): active=%v err=%v", active, err)
	}

	// 7. AnalyticsPort
	anaPort := drv.(provider.AnalyticsPort)
	accM, err := anaPort.GetAccountMetrics(ctx, provider.GetAccountMetricsRequest{})
	if err != nil || accM.Counters["followers_count"] != 4200 {
		t.Fatalf("GetAccountMetrics: %+v, err=%v", accM, err)
	}
	cntM, err := anaPort.GetContentMetrics(ctx, provider.GetContentMetricsRequest{ContentID: single.PublicationID})
	if err != nil || cntM.Counters["impression_count"] != 5400 || cntM.Counters["like_count"] != 99 {
		t.Fatalf("GetContentMetrics: %+v, err=%v", cntM, err)
	}

	// 8. Error mapping: 401, 403, 404, 429 (Retry-After), 503
	errCases := []struct {
		name      string
		status    int
		headers   http.Header
		body      string
		want      error
		retryable bool
		retryMin  time.Duration
	}{
		{"401", 401, nil, `{"title":"Unauthorized","detail":"Invalid token"}`, domain.ErrAuthRequired, false, 0},
		{"403", 403, nil, `{"title":"Forbidden","detail":"Upgrade plan tier"}`, domain.ErrPermissionDenied, false, 0},
		{"404", 404, nil, `{"title":"Not Found","detail":"Tweet not found"}`, domain.ErrNotFound, false, 0},
		{"429", 429, http.Header{"Retry-After": []string{"45"}}, `{"title":"Too Many Requests"}`, domain.ErrRateLimited, true, 45 * time.Second},
		{"503", 503, nil, `{"title":"Service Unavailable"}`, domain.ErrUpstreamTemporary, true, 0},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			mockSrv.mu.Lock()
			mockSrv.forceStatus = tc.status
			mockSrv.forceHeaders = tc.headers
			mockSrv.forceBody = tc.body
			mockSrv.mu.Unlock()

			_, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindPost, Body: "err"})
			if !errors.Is(err, tc.want) {
				t.Fatalf("status %d: got %v, want %v", tc.status, err, tc.want)
			}
			if domain.IsRetryable(err) != tc.retryable {
				t.Fatalf("status %d: retryable=%v, want %v", tc.status, domain.IsRetryable(err), tc.retryable)
			}
			if tc.retryMin > 0 && domain.RetryAfterOf(err) < tc.retryMin {
				t.Fatalf("status %d: retryAfter=%v, want >= %v", tc.status, domain.RetryAfterOf(err), tc.retryMin)
			}
		})
	}
	mockSrv.mu.Lock()
	mockSrv.forceStatus = 0
	mockSrv.mu.Unlock()

	// Logout
	if err := authPort.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if drv.Health(ctx).Status != domain.AccountStatusLoggedOut {
		t.Fatalf("expected logged_out after Logout, got %v", drv.Health(ctx).Status)
	}
}

func TestXAPIv2TCK(t *testing.T) {
	_, srv := newXMockServer()
	defer srv.Close()

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewFactory(WithHTTPClient(srv.Client()), WithUploadChunkSize(8)),
		AccountConfig: provider.AccountConfig{
			AccountID: "tck-x-api-v2",
			Config: map[string]any{
				"client_id":       "tck-client-id",
				"client_secret":   "tck-client-secret",
				"redirect_uri":    "https://app.example.com/callback",
				"api_base_url":    srv.URL,
				"upload_base_url": srv.URL,
			},
		},
		AuthMethod:     "oauth",
		AuthCode:       "tck-oauth-code",
		TargetID:       "2000",
		SecondTargetID: "2001",
		ContactID:      "u-1000",
		ContentID:      "tw-1",
	})
}

func TestXPlanTierCapabilities(t *testing.T) {
	ctx := context.Background()
	_, srv := newXMockServer()
	defer srv.Close()

	makeDriver := func(tier string) provider.AccountDriver {
		t.Helper()
		f := NewFactory(WithHTTPClient(srv.Client()))
		drv, err := f.NewDriver(ctx, provider.AccountConfig{
			AccountID: "x-tier-" + tier,
			Config: map[string]any{
				"client_id":    "cid",
				"access_token": "tok-valid",
				"api_base_url": srv.URL,
				"plan_tier":    tier,
			},
		}, provider.HostServices{})
		if err != nil {
			t.Fatalf("NewDriver(%s): %v", tier, err)
		}
		if err := drv.Start(ctx); err != nil {
			t.Fatalf("Start(%s): %v", tier, err)
		}
		t.Cleanup(func() { _ = drv.Stop(context.Background()) })
		return drv
	}

	freeRep := makeDriver("free").ResolveCapabilities(ctx)
	for _, disabledCap := range []capability.Cap{
		capability.MessagingSend,
		capability.MessagingHistory,
		capability.EngageCommentsRead,
		capability.AnalyticsAccount,
		capability.AnalyticsContent,
	} {
		if freeRep.Has(disabledCap) {
			t.Fatalf("free tier must disable %s", disabledCap)
		}
		if reason, ok := freeRep.Reason(disabledCap); !ok || !strings.Contains(reason.Literal, "Basic") {
			t.Fatalf("free tier missing Basic-tier DisabledReason for %s: %+v", disabledCap, reason)
		}
	}
	if !freeRep.Has(capability.PublishText) {
		t.Fatalf("free tier should keep PublishText enabled")
	}

	basicRep := makeDriver("basic").ResolveCapabilities(ctx)
	if !basicRep.Has(capability.MessagingSend) || !basicRep.Has(capability.AnalyticsAccount) {
		t.Fatalf("basic tier should keep basic messaging and analytics active")
	}
	if len(basicRep.Notes) == 0 {
		t.Fatalf("basic tier should report plan tier note")
	}

	for _, tier := range []string{"pro", "enterprise"} {
		rep := makeDriver(tier).ResolveCapabilities(ctx)
		if len(rep.ActiveCaps) != len(rep.StaticCaps) {
			t.Fatalf("%s tier expected all static caps active, got %d/%d", tier, len(rep.ActiveCaps), len(rep.StaticCaps))
		}
		if rep.StaticCaps.Has(capability.MessagingReply) {
			t.Fatalf("x.api_v2 must not declare MessagingReply")
		}
	}

	drv := makeDriver("pro")
	if _, err := drv.(provider.MessagingPort).ReplyMessage(ctx, provider.ReplyMessageRequest{
		TargetID: "u1", ReplyToMessageID: "m1", Text: "reply",
	}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability from ReplyMessage, got %v", err)
	}
}
