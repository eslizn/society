package douyinpersonal_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	douyinpersonal "github.com/eslizn/society/provider/douyin_personal"
	"github.com/eslizn/society/testing/societytest"
)

type mockDouyinWebRecorder struct {
	mu                sync.Mutex
	uploadAuthHit     bool
	applyHit          bool
	uploadBytesHit    bool
	commitHit         bool
	favoriteHit       bool
	collectVideoHit   bool
	collectFolderID   string
	lastUpdateForm    string
	lastDownloadCook  string
	failNotice        bool
	failMove          bool
	failConversations bool
}

func newMockDouyinWebServer(t *testing.T, rec *mockDouyinWebRecorder) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case strings.Contains(p, "get_qrcode"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"token": "qr-1", "qrcode_index_url": "https://douyin.com/qr/1"}})
		case strings.Contains(p, "check_qrconnect"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"status": "new"}})
		case strings.Contains(p, "/aweme/v1/web/notice/count/"):
			if (rec != nil && rec.failNotice) || strings.Contains(r.Header.Get("Cookie"), "sessionid=bad") {
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 8, "status_msg": "not logged in"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0})
		case strings.Contains(p, "/web/api/media/user/info/"), strings.Contains(p, "profile/other"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "user": map[string]any{"uid": "u1", "sec_uid": "sec-1", "nickname": "DYUser", "signature": "orig bio", "follower_count": 100}})
		case strings.Contains(p, "/aweme/v1/web/commit/user/"):
			raw, _ := io.ReadAll(r.Body)
			if rec != nil {
				rec.mu.Lock()
				rec.lastUpdateForm = string(raw)
				rec.mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "user": map[string]any{"uid": "u1", "sec_uid": "sec-1", "nickname": "DYUser"}})
		case strings.Contains(p, "following/list"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "followings": []map[string]any{{"uid": "u2", "sec_uid": "sec-2", "nickname": "Bob"}}})
		case strings.Contains(p, "follower/list"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "followers": []map[string]any{{"uid": "u3", "sec_uid": "sec-3", "nickname": "Carol"}}})
		case strings.Contains(p, "discover/search"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "user_list": []map[string]any{{"user_info": map[string]any{"uid": "u2", "sec_uid": "sec-2", "nickname": "Bob"}}}})
		case strings.Contains(p, "aweme/detail"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "aweme_detail": map[string]any{"aweme_id": "aw-1", "desc": "hello", "statistics": map[string]any{"digg_count": 5}}})
		case strings.Contains(p, "/aweme/v1/web/aweme/favorite/"):
			if rec != nil {
				rec.mu.Lock()
				rec.favoriteHit = true
				rec.mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "aweme_list": []map[string]any{{"aweme_id": "aw-fav", "desc": "fav"}}, "has_more": 0})
		case strings.Contains(p, "/aweme/v1/web/collects/video/list/"):
			if rec != nil {
				rec.mu.Lock()
				rec.collectVideoHit = true
				rec.collectFolderID = r.URL.Query().Get("collects_id")
				rec.mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "aweme_list": []map[string]any{{"aweme_id": "aw-col", "desc": "folder item"}}, "has_more": 0})
		case strings.Contains(p, "/aweme/v1/web/collects/video/move/"):
			if rec != nil {
				rec.mu.Lock()
				fail := rec.failMove
				rec.mu.Unlock()
				if fail {
					_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 5, "status_msg": "move failed"})
					return
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0})
		case strings.Contains(p, "aweme/post"), strings.Contains(p, "feed"), strings.Contains(p, "search/single"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "aweme_list": []map[string]any{{"aweme_id": "aw-1", "desc": "hello"}}, "has_more": 0})
		case strings.Contains(p, "comment/list"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "comments": []map[string]any{{"cid": "c-1", "text": "nice"}}, "has_more": 0})
		case strings.Contains(p, "comment/publish"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "comment": map[string]any{"cid": "c-2", "text": "reply"}})
		case strings.Contains(p, "collects/list"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "collects_list": []map[string]any{{"collects_id": 98765432101234567, "collects_name": "Default", "total_number": 1}}})
		case strings.Contains(p, "/web/api/media/upload/auth/v5/"):
			if rec != nil {
				rec.mu.Lock()
				rec.uploadAuthHit = true
				rec.mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"auth": map[string]any{"access_key_id": "ak", "secret_access_key": "sk", "session_token": "st", "space_name": "dy-space"}})
		case strings.Contains(p, "/v1/message/get_by_user_init"):
			if rec != nil {
				rec.mu.Lock()
				fail := rec.failConversations
				rec.mu.Unlock()
				if fail {
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 500, "status_msg": "im down"})
					return
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status_code": 0,
				"conversations": []map[string]any{
					{"conversation_id": "conv-1", "conversation_short_id": "cs-1", "peer_uid": "u2", "peer_sec_uid": "sec-2", "name": "Alice", "unread_count": 2, "updated_at": 1700000000},
				},
			})
		case strings.Contains(p, "/v1/message/get_by_conversation"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status_code": 0,
				"messages": []map[string]any{
					{"message_id": "m-1", "conversation_id": "conv-1", "sender": "u2", "content": `{"text":"hi"}`, "create_time": 1700000000},
				},
			})
		case strings.Contains(p, "/v1/message/send"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "message_id": "m-new"})
		case strings.Contains(p, "/v1/conversation/mark_read"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0})
		case r.URL.Query().Get("Action") == "ApplyImageUpload" || r.URL.Query().Get("Action") == "ApplyUploadInner":
			if rec != nil {
				rec.mu.Lock()
				rec.applyHit = true
				rec.mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Result": map[string]any{
					"UploadAddress": map[string]any{
						"SessionKey":  "sess-1",
						"StoreInfos":  []map[string]any{{"StoreUri": "uri-1", "Auth": "auth-1"}},
						"UploadHosts": []string{"http://" + r.Host},
					},
					"InnerUploadAddress": map[string]any{
						"UploadNodes": []map[string]any{{
							"SessionKey": "sess-v1",
							"UploadHost": "http://" + r.Host,
							"StoreInfos": []map[string]any{{"StoreUri": "vid-uri-1", "Auth": "auth-v1"}},
						}},
					},
				},
			})
		case r.URL.Query().Get("Action") == "CommitImageUpload" || r.URL.Query().Get("Action") == "CommitUploadInner":
			if rec != nil {
				rec.mu.Lock()
				rec.commitHit = true
				rec.mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Result": map[string]any{"Results": []map[string]any{{"Uri": "uri-1", "UriStatus": 2000}}}})
		case strings.Contains(p, "/upload/v1/"):
			if rec != nil {
				rec.mu.Lock()
				rec.uploadBytesHit = true
				rec.mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 2000, "data": map[string]any{"uri": "uri-1"}})
		case p == "/media/file.bin":
			if rec != nil {
				rec.mu.Lock()
				rec.lastDownloadCook = r.Header.Get("Cookie")
				rec.mu.Unlock()
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("media-bytes"))
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "aweme_id": "aw-new", "item_id": "aw-new"})
		}
	}))
}

func TestDouyinPersonalTCKAndSigners(t *testing.T) {
	rec := &mockDouyinWebRecorder{}
	srv := newMockDouyinWebServer(t, rec)
	defer srv.Close()

	// Sanity-check pure-Go SM3 + a_bogus + X-Bogus signers remain functional.
	sum := douyinpersonal.SM3Hex([]byte("abc"))
	if len(sum) != 64 {
		t.Fatalf("expected 64-char SM3 hex, got %q", sum)
	}
	abSigner := douyinpersonal.NewABogusSigner()
	if ab := abSigner.Sign("aid=6383", "", "www.douyin.com"); ab == "" {
		t.Fatal("expected non-empty a_bogus signature")
	}
	xbSigner := douyinpersonal.NewXBogusSigner("Chrome", true, true)
	if xb, err := xbSigner.Sign("d41d8cd98f00b204e9800998ecf8427e", "aid=6383"); err != nil || xb == "" {
		t.Fatalf("expected non-empty X-Bogus signature, got %q err=%v", xb, err)
	}

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: douyinpersonal.NewFactory(douyinpersonal.WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "dy-web-1",
			Config: map[string]any{
				"cookie":            "sessionid=ok; ttwid=t1",
				"sec_uid":           "sec-1",
				"api_base_url":      srv.URL,
				"creator_base_url":  srv.URL,
				"passport_base_url": srv.URL,
				"im_base_url":       srv.URL,
				"imagex_base_url":   srv.URL,
				"vod_base_url":      srv.URL,
			},
		},
		TargetSubject: domain.ConversationSubject("conv-1"),
		ContentSubj:   domain.PublicationSubject("aw-1", ""),
	})

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if !rec.uploadAuthHit || !rec.applyHit || !rec.uploadBytesHit || !rec.commitHit {
		t.Fatalf("expected Volcengine upload chain hit: auth=%v apply=%v upload=%v commit=%v",
			rec.uploadAuthHit, rec.applyHit, rec.uploadBytesHit, rec.commitHit)
	}
}

func TestDouyinQRPollingPNGAndSSORedirect(t *testing.T) {
	const tinyPNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	var (
		mu      sync.Mutex
		creates int
		polls   int
		ssoHit  bool
		srvURL  string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		p := r.URL.Path
		switch {
		case strings.Contains(p, "get_qrcode"):
			creates++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"token":            "dy-tok-" + string(rune('0'+creates)),
					"qrcode":           tinyPNG,
					"qrcode_index_url": "",
				},
			})
		case strings.Contains(p, "check_qrconnect"):
			polls++
			w.Header().Set("Content-Type", "application/json")
			switch polls {
			case 1:
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"status": "scanned"}})
			case 2:
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"status": "expired"}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"status":       "confirmed",
						"sec_uid":      "sec-qr-ok",
						"redirect_url": srvURL + "/sso/callback?ok=1",
					},
				})
			}
		case p == "/sso/callback":
			ssoHit = true
			http.SetCookie(w, &http.Cookie{Name: "sessionid", Value: "dy-sso-cookie"})
			w.WriteHeader(http.StatusOK)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0})
		}
	}))
	defer srv.Close()
	mu.Lock()
	srvURL = srv.URL
	mu.Unlock()

	var persisted map[string]any
	drv, err := douyinpersonal.NewFactory(douyinpersonal.WithHTTPClient(srv.Client())).NewDriver(
		t.Context(),
		provider.AccountConfig{
			AccountID: "dy-qr-1",
			Config: map[string]any{
				"api_base_url":          srv.URL,
				"passport_base_url":     srv.URL,
				"auth_poll_interval_ms": 20,
				"max_qr_refreshes":      2,
			},
		},
		provider.HostServices{
			PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
				mu.Lock()
				persisted = patch
				mu.Unlock()
				return nil
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(t.Context()) }()
	auth := drv.(provider.AuthPort)
	ch, err := auth.StartAuth(t.Context(), provider.StartAuthRequest{Method: domain.AuthMethodQR})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	if ch.QRCodeURL != "" {
		t.Fatalf("expected Base64 qrcode NOT stuffed into QRCodeURL, got %q", ch.QRCodeURL)
	}
	if len(ch.QRCodePNG) < 8 || string(ch.QRCodePNG[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("expected decoded Base64 PNG in QRCodePNG, got len=%d", len(ch.QRCodePNG))
	}
	stream, err := auth.WatchAuth(t.Context(), ch.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	var gotConfirm, gotRefresh, gotDone bool
	for ev := range stream {
		if ev.SessionID != ch.SessionID {
			t.Fatalf("SessionID drifted: want %q got %q", ch.SessionID, ev.SessionID)
		}
		if ev.Kind == domain.AuthStepKindConfirmDevice {
			gotConfirm = true
		}
		if ev.RefreshCount == 1 {
			gotRefresh = true
		}
		if ev.Kind == domain.AuthStepKindCompleted {
			gotDone = true
		}
	}
	mu.Lock()
	hit := ssoHit
	cookieStr, _ := persisted["cookie"].(string)
	mu.Unlock()
	if !gotConfirm || !gotRefresh || !gotDone || !hit {
		t.Fatalf("confirm=%v refresh=%v done=%v ssoHit=%v", gotConfirm, gotRefresh, gotDone, hit)
	}
	if !strings.Contains(cookieStr, "dy-sso-cookie") {
		t.Fatalf("expected SSO cookie persisted, got %q", cookieStr)
	}
}

func TestDouyinWave2ContractAndSecurity(t *testing.T) {
	ctx := t.Context()
	rec := &mockDouyinWebRecorder{}
	srv := newMockDouyinWebServer(t, rec)
	defer srv.Close()

	// ExtraSchemas scopes check.
	desc := douyinpersonal.NewFactory().Descriptor()
	hasScope := func(key, scope string) bool {
		for _, s := range desc.ExtraSchemas {
			if s.Key == key && s.Scope == scope {
				return true
			}
		}
		return false
	}
	for _, k := range []string{"douyin.search_sort", "douyin.publish_time", "douyin.feed_source"} {
		if !hasScope(k, "publication") {
			t.Errorf("expected %s in publication scope", k)
		}
	}
	if !hasScope("douyin.visibility", "draft") {
		t.Errorf("expected douyin.visibility in draft scope")
	}

	var clearedKeys []string
	var persistedPatch map[string]any
	drv, err := douyinpersonal.NewFactory(douyinpersonal.WithHTTPClient(srv.Client())).NewDriver(
		ctx,
		provider.AccountConfig{
			AccountID: "dy-wave2",
			Config: map[string]any{
				"cookie":            "sessionid=ok; ttwid=t1",
				"sec_uid":           "sec-1",
				"api_base_url":      srv.URL,
				"creator_base_url":  srv.URL,
				"passport_base_url": srv.URL,
				"im_base_url":       srv.URL,
				"imagex_base_url":   srv.URL,
				"vod_base_url":      srv.URL,
			},
		},
		provider.HostServices{
			PersistSessionConfig: func(_ context.Context, patch map[string]any, clearKeys []string) error {
				if patch != nil {
					persistedPatch = patch
				}
				if clearKeys != nil {
					clearedKeys = clearKeys
				}
				return nil
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	// Ticket validation persists all 8 keys; invalid ticket rolls back without preempting active QR challenge.
	auth := drv.(provider.AuthPort)
	validFields := map[string]string{
		"cookie":                         "sessionid=good; ttwid=t2",
		"sec_uid":                        "sec-good",
		"ms_token":                       "ms-good",
		"ttwid":                          "t2",
		"web_id":                         "web-good",
		"bd_ticket_guard_client_data":    "guard-cd",
		"bd_ticket_guard_ree_public_key": "guard-pk",
		"session_dtrait":                 "dtrait-1",
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{Kind: domain.AuthStepKindTicket, Fields: validFields}); err != nil {
		t.Fatalf("valid ticket SubmitAuth failed: %v", err)
	}
	ss, err := auth.SessionState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{"cookie", "sec_uid", "ms_token", "ttwid", "web_id", "bd_ticket_guard_client_data", "bd_ticket_guard_ree_public_key", "session_dtrait"}
	for _, k := range wantKeys {
		if ss.Patch[k] == "" || persistedPatch[k] == "" {
			t.Errorf("expected key %q in SessionState.Patch and persisted patch", k)
		}
		if !slices.Contains(ss.ClearKeys, k) {
			t.Errorf("expected key %q in SessionState.ClearKeys", k)
		}
	}

	qrCh, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR, Params: map[string]any{"auth_poll_interval_ms": 5000}})
	if err != nil {
		t.Fatalf("StartAuth QR failed: %v", err)
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{Kind: domain.AuthStepKindTicket, Secret: "sessionid=bad"}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for bad ticket, got %v", err)
	}
	if cur, err := auth.GetAuth(ctx, qrCh.SessionID); err != nil || cur.Kind.IsTerminal() {
		t.Fatalf("failed ticket must not preempt active QR challenge: cur=%+v err=%v", cur, err)
	}
	ssAfter, _ := auth.SessionState(ctx)
	if ssAfter.Patch["cookie"] != "sessionid=good; ttwid=t2" || ssAfter.Patch["sec_uid"] != "sec-good" {
		t.Fatalf("expected rollback to previous credentials, got %#v", ssAfter.Patch)
	}
	_ = auth.CancelAuth(ctx, qrCh.SessionID)

	// GetEntity(Conversation) & ListEntities(SubjectSelf).
	entPort := drv.(provider.EntityPort)
	conv, err := entPort.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.ConversationSubject("conv-1")})
	if err != nil || conv.Conversation == nil || conv.Name != "Alice" {
		t.Fatalf("GetEntity(conv-1) unexpected: %+v err=%v", conv, err)
	}
	convFallback, err := entPort.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.ConversationSubject("conv-other")})
	if err != nil || convFallback.Conversation == nil || convFallback.Subject.ID != "conv-other" {
		t.Fatalf("GetEntity(conv-other) unexpected: %+v err=%v", convFallback, err)
	}
	selfList, err := entPort.ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSelf})
	if err != nil || len(selfList.Entities) != 1 || selfList.Entities[0].Subject.Kind != domain.SubjectSelf {
		t.Fatalf("ListEntities(SubjectSelf) unexpected: %+v err=%v", selfList, err)
	}

	// UpdateEntity accepts ProviderMediaID / Extras["douyin.media_uri"] and distinguishes Bio="" vs Bio=nil.
	emptyBio := ""
	if _, err := entPort.UpdateEntity(ctx, provider.UpdateEntityRequest{
		Subject: domain.SelfSubject(),
		Bio:     &emptyBio,
		Avatar:  &domain.MediaRef{ProviderMediaID: "tos-avatar-1"},
	}); err != nil {
		t.Fatalf("UpdateEntity(emptyBio) failed: %v", err)
	}
	rec.mu.Lock()
	form1 := rec.lastUpdateForm
	rec.mu.Unlock()
	if !strings.Contains(form1, "signature=") || !strings.Contains(form1, "avatar_uri=tos-avatar-1") {
		t.Fatalf("expected signature= and avatar_uri=tos-avatar-1, got %q", form1)
	}
	if _, err := entPort.UpdateEntity(ctx, provider.UpdateEntityRequest{
		Subject: domain.SelfSubject(),
		Avatar:  &domain.MediaRef{Extras: domain.Extras{"douyin.media_uri": "tos-avatar-2"}},
	}); err != nil {
		t.Fatalf("UpdateEntity(nilBio) failed: %v", err)
	}
	rec.mu.Lock()
	form2 := rec.lastUpdateForm
	rec.mu.Unlock()
	if strings.Contains(form2, "signature=") || !strings.Contains(form2, "avatar_uri=tos-avatar-2") {
		t.Fatalf("expected signature omitted and avatar_uri=tos-avatar-2, got %q", form2)
	}

	// CollectionPort & TaxonomyPort: numeric collects_id, GetCollection, ListFavorites with/without folderID, MoveCollectAweme error.
	tags, err := drv.(provider.TaxonomyPort).ListTags(ctx, domain.TagScopeCollection)
	if err != nil || len(tags) != 1 || tags[0].TagID != "98765432101234567" {
		t.Fatalf("expected exact numeric collects_id TagID, got %+v err=%v", tags, err)
	}
	colPort := drv.(provider.CollectionPort)
	colItem, err := colPort.GetCollection(ctx, domain.CollectionSubject("aw-1"))
	if err != nil || colItem.ItemID != "aw-1" {
		t.Fatalf("GetCollection failed: %+v err=%v", colItem, err)
	}
	if _, err := colPort.ListCollections(ctx, provider.ListCollectionsRequest{}); err != nil {
		t.Fatalf("ListCollections(no folder) failed: %v", err)
	}
	if _, err := colPort.ListCollections(ctx, provider.ListCollectionsRequest{Tag: "98765432101234567"}); err != nil {
		t.Fatalf("ListCollections(folder) failed: %v", err)
	}
	rec.mu.Lock()
	if !rec.favoriteHit || !rec.collectVideoHit || rec.collectFolderID != "98765432101234567" {
		rec.mu.Unlock()
		t.Fatalf("unexpected collection hits: fav=%v colVideo=%v folder=%q", rec.favoriteHit, rec.collectVideoHit, rec.collectFolderID)
	}
	rec.failMove = true
	rec.mu.Unlock()
	src := domain.PublicationSubject("aw-1", "")
	if _, err := colPort.SaveCollection(ctx, provider.SaveCollectionRequest{
		Source: &src,
		Extras: domain.Extras{"douyin.collect_folder_id": "98765432101234567"},
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected MoveCollectAweme error propagated, got %v", err)
	}

	// SyncEntities propagates errors.
	rec.mu.Lock()
	rec.failConversations = true
	rec.mu.Unlock()
	if _, err := entPort.SyncEntities(ctx, provider.SyncEntitiesRequest{}); err == nil {
		t.Fatal("expected SyncEntities to propagate ListConversations error")
	}

	// Cookie-free DownloadMedia with custom client.
	rc, _, err := drv.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{RemoteURL: srv.URL + "/media/file.bin"})
	if err != nil {
		t.Fatalf("DownloadMedia failed: %v", err)
	}
	_ = rc.Close()
	rec.mu.Lock()
	dlCookie := rec.lastDownloadCook
	rec.mu.Unlock()
	if dlCookie != "" {
		t.Fatalf("expected zero Douyin cookies sent on DownloadMedia, got %q", dlCookie)
	}

	// Logout clears all 8 keys.
	if err := auth.Logout(ctx); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}
	for _, k := range wantKeys {
		if !slices.Contains(clearedKeys, k) {
			t.Errorf("expected key %q cleared on Logout, got %v", k, clearedKeys)
		}
	}

	// Default factory (without WithHTTPClient) blocks loopback URLs (SSRF guard).
	drvDefault, err := douyinpersonal.NewFactory().NewDriver(ctx, provider.AccountConfig{
		AccountID: "dy-ssrf",
		Config:    map[string]any{"cookie": "sessionid=ok", "api_base_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	// Note: Start checks session via default client against httptest, which is allowed;
	// DownloadMedia uses NewSafeHTTPClient which blocks 127.0.0.1 loopback.
	if err := drvDefault.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drvDefault.Stop(ctx) }()
	if _, _, err := drvDefault.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{RemoteURL: srv.URL + "/media/file.bin"}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected SSRF ErrPermissionDenied on default factory DownloadMedia, got %v", err)
	}
}

func TestDouyinReviewRemediation(t *testing.T) {
	ctx := t.Context()
	var (
		mu             sync.Mutex
		lastFeedPath   string
		lastFeedQuery  string
		lastApplyAct   string
		lastCreateBody map[string]any
		lastDLReferer  string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case strings.Contains(p, "/aweme/v1/web/notice/count/"):
			if strings.Contains(r.Header.Get("Cookie"), "sessionid=err500") {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 500, "status_msg": "server error"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0})
		case strings.Contains(p, "/web/api/media/user/info/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "user": map[string]any{"uid": "u1", "sec_uid": "sec-self", "nickname": "Self"}})
		case strings.Contains(p, "/aweme/v1/web/aweme/post/"), strings.Contains(p, "/aweme/v1/web/module/feed/"), strings.Contains(p, "/aweme/v1/web/general/search/single/"):
			mu.Lock()
			lastFeedPath = p
			lastFeedQuery = r.URL.RawQuery
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "aweme_list": []map[string]any{{"aweme_id": "aw-1", "desc": "ok"}}, "has_more": 0})
		case strings.Contains(p, "/web/api/media/upload/auth/v5/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"auth": map[string]any{"access_key_id": "ak", "secret_access_key": "sk", "session_token": "st", "space_name": "dy-space"}})
		case r.URL.Query().Get("Action") == "ApplyImageUpload" || r.URL.Query().Get("Action") == "ApplyUploadInner":
			mu.Lock()
			lastApplyAct = r.URL.Query().Get("Action")
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Result": map[string]any{
					"UploadAddress": map[string]any{
						"SessionKey":  "sess-1",
						"StoreInfos":  []map[string]any{{"StoreUri": "media/img-1.png", "Auth": "auth-1"}},
						"UploadHosts": []string{"http://" + r.Host},
					},
					"InnerUploadAddress": map[string]any{
						"UploadNodes": []map[string]any{{
							"SessionKey": "sess-v1",
							"UploadHost": "http://" + r.Host,
							"StoreInfos": []map[string]any{{"StoreUri": "media/vid-1.mp4", "Auth": "auth-v1"}},
						}},
					},
				},
			})
		case r.URL.Query().Get("Action") == "CommitImageUpload" || r.URL.Query().Get("Action") == "CommitUploadInner":
			_ = json.NewEncoder(w).Encode(map[string]any{"Result": map[string]any{}})
		case strings.Contains(p, "/upload/v1/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 2000})
		case p == "/media/img-1.png":
			mu.Lock()
			lastDLReferer = r.Header.Get("Referer")
			mu.Unlock()
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("png-data"))
		case strings.Contains(p, "/web/api/media/aweme/create_v2/"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastCreateBody = body
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0, "aweme_id": "aw-v"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 0})
		}
	}))
	defer srv.Close()

	// Start HTTP 500 returns ErrUpstreamTemporary and marks stopped.
	drv500, err := douyinpersonal.NewFactory(douyinpersonal.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "dy-500",
		Config:    map[string]any{"cookie": "sessionid=err500", "api_base_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv500.Start(ctx); !errors.Is(err, domain.ErrUpstreamTemporary) {
		t.Fatalf("expected ErrUpstreamTemporary on Start 500, got %v", err)
	}
	if h := drv500.Health(ctx); h.Status != domain.AccountStatusStopped {
		t.Fatalf("expected stopped status on Start 500, got %+v", h)
	}

	drv, err := douyinpersonal.NewFactory(douyinpersonal.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "dy-rem",
		Config: map[string]any{
			"cookie":           "sessionid=ok",
			"api_base_url":     srv.URL,
			"creator_base_url": srv.URL,
			"imagex_base_url":  srv.URL,
			"vod_base_url":     srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	// Empty upload rejected.
	media := drv.(provider.MediaPort)
	if _, err := media.UploadMedia(ctx, provider.UploadMediaRequest{
		Ref: domain.MediaRef{Filename: "empty.png", MimeType: "image/png"},
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty upload, got %v", err)
	}

	// image/png with purpose="video" still uses ApplyImageUpload.
	uploaded, err := media.UploadMedia(ctx, provider.UploadMediaRequest{
		Ref:     domain.MediaRef{InlineBytes: []byte("png-data"), Filename: "a.png", MimeType: "image/png"},
		Purpose: "video",
	})
	if err != nil {
		t.Fatalf("UploadMedia image failed: %v", err)
	}
	mu.Lock()
	applyAct := lastApplyAct
	mu.Unlock()
	if applyAct != "ApplyImageUpload" {
		t.Fatalf("expected ApplyImageUpload for image/png even with purpose=video, got %q", applyAct)
	}
	if u, _ := uploaded.Extras.GetString("douyin.media_url"); u != srv.URL+"/media/img-1.png" {
		t.Fatalf("expected douyin.media_url %q, got %q", srv.URL+"/media/img-1.png", u)
	}
	resolved, err := media.ResolveMediaRef(ctx, uploaded)
	if err != nil || resolved.ProviderMediaID != "" || resolved.RemoteURL != srv.URL+"/media/img-1.png" {
		t.Fatalf("ResolveMediaRef round-trip unexpected: %+v err=%v", resolved, err)
	}
	rc, _, err := media.DownloadMedia(ctx, uploaded)
	if err != nil {
		t.Fatalf("DownloadMedia(uploaded) failed: %v", err)
	}
	gotBytes, _ := io.ReadAll(rc)
	_ = rc.Close()
	mu.Lock()
	ref := lastDLReferer
	mu.Unlock()
	if string(gotBytes) != "png-data" || ref != srv.URL+"/" {
		t.Fatalf("DownloadMedia bytes=%q referer=%q, want png-data and %q", gotBytes, ref, srv.URL+"/")
	}

	// douyin.feed_source and SubjectSelf routing.
	content := drv.(provider.ContentPort)
	if _, err := content.ListContent(ctx, provider.ListContentRequest{
		Target: domain.SelfSubject(),
	}); err != nil {
		t.Fatalf("ListContent(SubjectSelf) failed: %v", err)
	}
	mu.Lock()
	fp, fq := lastFeedPath, lastFeedQuery
	mu.Unlock()
	if !strings.Contains(fp, "/aweme/v1/web/aweme/post/") || !strings.Contains(fq, "sec_user_id=sec-self") {
		t.Fatalf("expected SubjectSelf to query sec-self posts, got path=%q query=%q", fp, fq)
	}
	if _, err := content.ListContent(ctx, provider.ListContentRequest{
		Query:  "ignored",
		Target: domain.UserSubject("sec-other"),
		Extras: domain.Extras{"douyin.feed_source": "recommend"},
	}); err != nil {
		t.Fatalf("ListContent(recommend) failed: %v", err)
	}
	mu.Lock()
	fp = lastFeedPath
	mu.Unlock()
	if !strings.Contains(fp, "/aweme/v1/web/module/feed/") {
		t.Fatalf("expected feed_source=recommend to hit module/feed, got %q", fp)
	}
	if _, err := content.ListContent(ctx, provider.ListContentRequest{
		Extras: domain.Extras{"douyin.feed_source": "user_post"},
	}); err != nil {
		t.Fatalf("ListContent(user_post self) failed: %v", err)
	}
	mu.Lock()
	fp, fq = lastFeedPath, lastFeedQuery
	mu.Unlock()
	if !strings.Contains(fp, "/aweme/v1/web/aweme/post/") || !strings.Contains(fq, "sec_user_id=sec-self") {
		t.Fatalf("expected feed_source=user_post with empty target to fetch self posts, got path=%q query=%q", fp, fq)
	}

	// PublishContent with default ContentKindPost + single video/mp4 routes video_id.
	if _, err := content.PublishContent(ctx, provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Body:  "clip",
		Media: []domain.MediaRef{{ProviderMediaID: "vid-1", MimeType: "video/mp4"}},
	}); err != nil {
		t.Fatalf("PublishContent(default kind + video/mp4) failed: %v", err)
	}
	mu.Lock()
	cb := lastCreateBody
	mu.Unlock()
	if cb["video_id"] != "vid-1" {
		t.Fatalf("expected video_id=vid-1 for default kind + video/mp4, got %#v", cb)
	}
}
