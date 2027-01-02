package xapi_test

import (
	"context"
	"encoding/json"
	"errors"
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
			_ = r.ParseForm()
			if r.Form.Get("code") == "fail-me" {
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "oauth-me-fail", "refresh_token": "rt-bad", "expires_in": 7200})
				return
			}
			if r.Form.Get("grant_type") == "refresh_token" && r.Form.Get("refresh_token") == "rt-keep" {
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-refreshed", "expires_in": 7200})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "x-tok-2", "refresh_token": "x-rt-2", "expires_in": 7200})
		case p == "/2/oauth2/revoke":
			_ = json.NewEncoder(w).Encode(map[string]any{"revoked": true})
		case p == "/2/users/me":
			authHdr := r.Header.Get("Authorization")
			if authHdr == "Bearer bad-tok" || authHdr == "Bearer oauth-me-fail" || authHdr == "Bearer expired-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"title": "Unauthorized", "detail": "bad token"})
				return
			}
			if authHdr == "Bearer err500-tok" {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"title": "Server Error"})
				return
			}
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
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "tw-1", "text": "hello", "created_at": "2026-12-01T00:00:00Z", "public_metrics": map[string]any{"like_count": 7}}})
			}
		case p == "/2/dm_events":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
				{"id": "dm-out", "text": "hi back", "sender_id": "100", "dm_conversation_id": "opaque99", "created_at": "2026-12-01T01:00:00Z"},
				{"id": "dm-in", "text": "yo", "sender_id": "200", "dm_conversation_id": "opaque99", "created_at": "2026-12-01T00:00:00Z"},
				{"id": "dm-other", "text": "other", "sender_id": "300", "dm_conversation_id": "opaque77", "created_at": "2026-12-01T00:30:00Z"},
			}})
		case strings.HasPrefix(p, "/2/dm_conversations/with/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"dm_conversation_id": "100-200", "dm_event_id": "dm-2"}})
		case strings.HasPrefix(p, "/2/dm_conversations/") && strings.HasSuffix(p, "/messages"):
			convID := strings.TrimSuffix(strings.TrimPrefix(p, "/2/dm_conversations/"), "/messages")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"dm_conversation_id": convID, "dm_event_id": "dm-3"}})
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

func TestXAPIOAuthCallbackURLAndTicketAuth(t *testing.T) {
	ctx := context.Background()
	srv := newMockXAPIServer(t, nil)
	defer srv.Close()

	// Without client_id: OAuth start fails, one-shot ticket auth succeeds and rolls back on failure.
	drvTicket, err := xapi.NewFactory(xapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "x-api-ticket",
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
		t.Fatalf("expected ErrInvalidArgument without client_id, got %v", err)
	}
	done, err := authTicket.SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Fields: map[string]string{"access_token": "tok-good", "refresh_token": "rt-good"},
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

	// With client_id: OAuth callback_url parses code and state.
	drvOAuth, err := xapi.NewFactory(xapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "x-api-cb",
		Config:    map[string]any{"client_id": "cid", "api_base_url": srv.URL},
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
		Fields:    map[string]string{"callback_url": "https://localhost/oauth/callback/x?code=abc123&state=" + ch.ChallengeID},
	})
	if err != nil || cbDone.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("OAuth callback_url SubmitAuth failed: %+v %v", cbDone, err)
	}
}

func TestXAPIOAuthFetchMeFailureDoesNotPersist(t *testing.T) {
	ctx := context.Background()
	srv := newMockXAPIServer(t, nil)
	defer srv.Close()

	var persistCalled bool
	drv, err := xapi.NewFactory(xapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "x-api-oauth-fail",
		Config:    map[string]any{"client_id": "cid", "api_base_url": srv.URL},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, _ map[string]any, _ []string) error {
			persistCalled = true
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	auth, _ := provider.As[provider.AuthPort](drv)
	ch, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodOAuth})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch.SessionID,
		Fields:    map[string]string{"callback_url": "https://localhost/oauth/callback/x?code=fail-me&state=" + ch.ChallengeID},
	}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired when /2/users/me fails, got %v", err)
	}
	if persistCalled {
		t.Fatal("PersistSessionConfig must not be called when fetchMeWithToken fails")
	}
	ss, err := auth.SessionState(ctx)
	if err != nil {
		t.Fatalf("SessionState: %v", err)
	}
	if _, hasTok := ss.Patch["access_token"]; hasTok {
		t.Fatalf("expected no access_token persisted after failed OAuth fetchMe, got %+v", ss.Patch)
	}
	if h := drv.Health(ctx); h.Status != domain.AccountStatusAuthRequired {
		t.Fatalf("expected AccountStatusAuthRequired, got %+v", h)
	}
}

func TestXAPIStartAuthRequiredAndErrorStopped(t *testing.T) {
	ctx := context.Background()
	srv := newMockXAPIServer(t, nil)
	defer srv.Close()

	drvAuthReq, err := xapi.NewFactory(xapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "x-api-start-authreq",
		Config:    map[string]any{"access_token": "bad-tok", "api_base_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drvAuthReq.Start(ctx); err != nil {
		t.Fatalf("expected nil error on ErrAuthRequired Start, got %v", err)
	}
	if h := drvAuthReq.Health(ctx); h.Status != domain.AccountStatusAuthRequired || h.SessionTier != domain.SessionTierAuthRequired {
		t.Fatalf("expected AuthRequired state, got %+v", h)
	}
	_ = drvAuthReq.Stop(ctx)

	drvErr, err := xapi.NewFactory(xapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "x-api-start-500",
		Config:    map[string]any{"access_token": "err500-tok", "api_base_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drvErr.Start(ctx); err == nil {
		t.Fatal("expected error on 500 Start")
	}
	if h := drvErr.Health(ctx); h.Status != domain.AccountStatusStopped {
		t.Fatalf("expected AccountStatusStopped (not Error) on failed Start, got %+v", h)
	}
}

func TestXAPIWave2PortsAndSSRF(t *testing.T) {
	ctx := context.Background()
	var seenDMPaths []string
	var seenListContentQuery string
	var postedTweetBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case p == "/2/users/me":
			if r.Header.Get("Authorization") == "Bearer expired-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"title": "Unauthorized"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "100", "name": "Alice", "username": "alice"}})
		case p == "/2/oauth2/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-refreshed", "expires_in": 3600})
		case p == "/2/dm_events":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
				{"id": "dm-out", "text": "reply", "sender_id": "100", "dm_conversation_id": "opaque99", "created_at": "2026-12-01T01:00:00Z"},
				{"id": "dm-in", "text": "hello", "sender_id": "200", "dm_conversation_id": "opaque99", "created_at": "2026-12-01T00:00:00Z"},
				{"id": "dm-other", "text": "skip", "sender_id": "300", "dm_conversation_id": "opaque77", "created_at": "2026-12-01T00:30:00Z"},
			}})
		case strings.HasPrefix(p, "/2/dm_conversations/"):
			seenDMPaths = append(seenDMPaths, p)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"dm_conversation_id": "opaque99", "dm_event_id": "dm-sent"}})
		case p == "/2/tweets/tw-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "tw-1", "text": "bookmarked", "created_at": "2026-12-01T00:00:00Z"}})
		case p == "/2/tweets/search/recent", p == "/2/users/100/tweets":
			seenListContentQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "tw-1", "text": "hi", "author_id": "100", "created_at": "2026-12-01T00:00:00Z"}}})
		case p == "/2/tweets" && r.Method == http.MethodPost:
			_ = json.NewDecoder(r.Body).Decode(&postedTweetBody)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "tw-reply"}})
		case p == "/1.1/media/upload.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_id_string": "m-99"})
		case p == "/img.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("pngdata"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	drv, err := xapi.NewFactory(xapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "x-api-w2",
		Config: map[string]any{
			"client_id":       "cid",
			"access_token":    "expired-tok",
			"refresh_token":   "rt-keep",
			"api_base_url":    srv.URL,
			"upload_base_url": srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	// Start triggers 401 refresh where token endpoint omits refresh_token; rt-keep must be preserved.
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	auth, _ := provider.As[provider.AuthPort](drv)
	ss, _ := auth.SessionState(ctx)
	if ss.Patch["access_token"] != "tok-refreshed" || ss.Patch["refresh_token"] != "rt-keep" {
		t.Fatalf("expected refresh_token rt-keep preserved, got %+v", ss.Patch)
	}

	// ListEntities(SubjectSelf)
	ep, _ := provider.As[provider.EntityPort](drv)
	selfList, err := ep.ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSelf})
	if err != nil || len(selfList.Entities) != 1 || selfList.Entities[0].Subject.Kind != domain.SubjectSelf {
		t.Fatalf("ListEntities(SubjectSelf) failed: %+v %v", selfList, err)
	}

	// ListMessages by participant ID includes outgoing self message in same conversation and populates d.convos.
	mp, _ := provider.As[provider.MessagingPort](drv)
	msgs, err := mp.ListMessages(ctx, provider.ListMessagesRequest{Target: domain.ConversationSubject("200")})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(msgs.Messages) != 2 || msgs.Messages[0].MessageID != "dm-out" || !msgs.Messages[0].IsOutgoing || msgs.Messages[1].MessageID != "dm-in" {
		t.Fatalf("expected outgoing+incoming messages for participant 200, got %+v", msgs.Messages)
	}
	convo, err := ep.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.ConversationSubject("opaque99")})
	if err != nil || convo.Subject.ID != "opaque99" {
		t.Fatalf("expected d.convos populated from ListMessages, got %+v %v", convo, err)
	}
	// SendMessage routing: known convo ID, hyphenated ID, conv-* -> /2/dm_conversations/{id}/messages; participant -> /with/{id}/messages.
	for _, tgt := range []string{"opaque99", "100-200", "conv-5", "200"} {
		if _, err := mp.SendMessage(ctx, provider.SendMessageRequest{Target: domain.ConversationSubject(tgt), Text: "hi"}); err != nil {
			t.Fatalf("SendMessage(%s): %v", tgt, err)
		}
	}
	wantPaths := []string{
		"/2/dm_conversations/opaque99/messages",
		"/2/dm_conversations/100-200/messages",
		"/2/dm_conversations/conv-5/messages",
		"/2/dm_conversations/with/200/messages",
	}
	if len(seenDMPaths) != len(wantPaths) {
		t.Fatalf("DM paths mismatch: got %v, want %v", seenDMPaths, wantPaths)
	}
	for i := range wantPaths {
		if seenDMPaths[i] != wantPaths[i] {
			t.Fatalf("DM path[%d]: got %q, want %q", i, seenDMPaths[i], wantPaths[i])
		}
	}

	// GetCollection
	cp, _ := provider.As[provider.CollectionPort](drv)
	col, err := cp.GetCollection(ctx, domain.CollectionSubject("tw-1"))
	if err != nil || col.ItemID != "tw-1" || col.Text != "bookmarked" {
		t.Fatalf("GetCollection failed: %+v %v", col, err)
	}

	// ListContent search uses next_token, user timeline uses pagination_token.
	content, _ := provider.As[provider.ContentPort](drv)
	if _, err := content.ListContent(ctx, provider.ListContentRequest{Query: "golang", PageToken: "tokA"}); err != nil {
		t.Fatalf("ListContent search: %v", err)
	}
	if !strings.Contains(seenListContentQuery, "next_token=tokA") || strings.Contains(seenListContentQuery, "pagination_token") {
		t.Fatalf("expected next_token on search/recent, got %q", seenListContentQuery)
	}
	if _, err := content.ListContent(ctx, provider.ListContentRequest{Target: domain.UserSubject("100"), PageToken: "tokB"}); err != nil {
		t.Fatalf("ListContent timeline: %v", err)
	}
	if !strings.Contains(seenListContentQuery, "pagination_token=tokB") || strings.Contains(seenListContentQuery, "next_token") {
		t.Fatalf("expected pagination_token on user timeline, got %q", seenListContentQuery)
	}

	// PostComment allows media-only replies and forwards media_ids.
	cmt, err := content.PostComment(ctx, provider.PostCommentRequest{
		Target: domain.PublicationSubject("tw-1", ""),
		Media:  []domain.MediaRef{{InlineBytes: []byte("img"), MimeType: "image/png", Filename: "a.png"}},
	})
	if err != nil || len(cmt.Media) != 1 || cmt.Media[0].ProviderMediaID != "m-99" {
		t.Fatalf("PostComment media-only failed: %+v %v", cmt, err)
	}
	if _, ok := postedTweetBody["media"]; !ok {
		t.Fatalf("expected media field on reply POST payload, got %+v", postedTweetBody)
	}

	// SSRF block on default NewFactory() (no WithHTTPClient).
	drvDefault, err := xapi.NewFactory().NewDriver(ctx, provider.AccountConfig{
		AccountID: "x-api-ssrf",
		Config:    map[string]any{"access_token": "tok-good", "api_base_url": srv.URL, "upload_base_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver default: %v", err)
	}
	if err := drvDefault.Start(ctx); err != nil {
		t.Fatalf("Start default: %v", err)
	}
	defer func() { _ = drvDefault.Stop(ctx) }()
	mediaDefault, _ := provider.As[provider.MediaPort](drvDefault)
	if _, _, err := mediaDefault.DownloadMedia(ctx, domain.MediaRef{RemoteURL: srv.URL + "/img.png"}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied (SSRF block) on DownloadMedia with default NewFactory, got %v", err)
	}
	if _, err := mediaDefault.UploadMedia(ctx, provider.UploadMediaRequest{Ref: domain.MediaRef{RemoteURL: srv.URL + "/img.png"}}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied (SSRF block) on UploadMedia with default NewFactory, got %v", err)
	}
}

func TestXAPIReviewRemediation(t *testing.T) {
	ctx := context.Background()
	var (
		dmPaths []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/2/users/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "100", "name": "Me", "username": "me"}})
		case "/2/users/100/following":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "200", "name": "Bob", "username": "bob"}}})
		case "/2/dm_conversations/99999/messages":
			dmPaths = append(dmPaths, r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"dm_conversation_id": "99999", "dm_event_id": "ev-grp"}})
		case "/2/dm_conversations/with/777/messages":
			dmPaths = append(dmPaths, r.URL.Path)
			// Omit dm_conversation_id to verify d.convos is not poisoned with user ID 777.
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"dm_event_id": "ev-u"}})
		case "/2/dm_events":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": "ev-out", "text": "hello outgoing", "sender_id": "100", "dm_conversation_id": "100-555", "created_at": "2026-12-30T00:00:00Z"},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var clearedKeys []string
	drv, err := xapi.NewFactory(xapi.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "x-api-rem",
		Config: map[string]any{
			"access_token":  "tok-old",
			"refresh_token": "rt-old",
			"api_base_url":  srv.URL,
		},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, _ map[string]any, ck []string) error {
			clearedKeys = append([]string(nil), ck...)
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

	// SubmitAuth ticket omitting refresh_token clears stale refresh_token.
	if _, err := drv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Fields: map[string]string{"access_token": "tok-new"},
	}); err != nil {
		t.Fatalf("ticket SubmitAuth failed: %v", err)
	}
	foundRT := false
	for _, k := range clearedKeys {
		if k == "refresh_token" {
			foundRT = true
		}
	}
	if !foundRT {
		t.Fatalf("expected refresh_token cleared, got %v", clearedKeys)
	}

	// ListRelations defaults empty Kind to RelationKindFollowing.
	rel, err := drv.(provider.RelationPort).ListRelations(ctx, provider.ListRelationsRequest{})
	if err != nil || len(rel.Edges) != 1 || rel.Edges[0].Kind != domain.RelationKindFollowing {
		t.Fatalf("expected defaulted RelationKindFollowing, got %+v err=%v", rel, err)
	}

	// SubjectRoom numeric group DM routes to /2/dm_conversations/99999/messages.
	msgPort := drv.(provider.MessagingPort)
	if _, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{
		Target: domain.RoomSubject("99999"),
		Text:   "hi group",
	}); err != nil {
		t.Fatalf("SendMessage(room) failed: %v", err)
	}
	// SubjectUser omitting dm_conversation_id does not poison d.convos with user ID 777.
	if _, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{
		Target: domain.UserSubject("777"),
		Text:   "hi user",
	}); err != nil {
		t.Fatalf("SendMessage(user) failed: %v", err)
	}
	if _, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{
		Subject: domain.ConversationSubject("777"),
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected d.convos not poisoned with user ID 777, got err=%v", err)
	}
	if len(dmPaths) != 2 || dmPaths[0] != "/2/dm_conversations/99999/messages" || dmPaths[1] != "/2/dm_conversations/with/777/messages" {
		t.Fatalf("unexpected DM paths: %v", dmPaths)
	}

	// Outgoing-only DM page matches user target via meID-targetID.
	msgs, err := msgPort.ListMessages(ctx, provider.ListMessagesRequest{Target: domain.UserSubject("555")})
	if err != nil || len(msgs.Messages) != 1 || msgs.Messages[0].MessageID != "ev-out" {
		t.Fatalf("expected outgoing-only 1-on-1 DM matched, got %+v err=%v", msgs, err)
	}
}
