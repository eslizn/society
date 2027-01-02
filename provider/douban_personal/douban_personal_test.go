package doubanpersonal

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/security"
	"github.com/eslizn/society/core/storage/memory"
	"github.com/eslizn/society/testing/societytest"
)

const (
	testFrodoKey    = "test-frodo-key"
	testFrodoSecret = "test-frodo-secret"
	testUID         = "1000001"
	testDBCL2       = "1000001:secret_token_xyz"
	testCK          = "ab12"
	testBID         = "abcdefghijk"
)

// minimalPNG is a valid 1x1 transparent PNG payload.
var minimalPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

type doubanMockState struct {
	mu sync.Mutex

	// QR login simulation.
	qrIssueCount    int
	qrStatuses      map[string][]string
	qrPollIdx       map[string]int
	qrImgServeValid bool

	// Fallback & anti-bot toggles.
	forceRexxarGroupTopics404 bool
	forceRexxarMark404        bool
	antiBotPaths              map[string]bool

	// Telemetry / captured requests.
	frodoVerifiedCount atomic.Int32
	antiBotHitCount    atomic.Int32
	lastPath           string
	lastMethod         string
	lastQuery          url.Values
	lastForm           url.Values
	lastJSON           map[string]any
	lastReferer        string
	lastCookie         string
}

func newDoubanMockServer(t *testing.T) (*httptest.Server, *doubanMockState) {
	t.Helper()
	st := &doubanMockState{
		qrStatuses:      make(map[string][]string),
		qrPollIdx:       make(map[string]int),
		qrImgServeValid: true,
		antiBotPaths:    make(map[string]bool),
	}

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path

		st.mu.Lock()
		blockAntiBot := st.antiBotPaths[p]
		rexxarTopics404 := st.forceRexxarGroupTopics404
		rexxarMark404 := st.forceRexxarMark404
		st.mu.Unlock()

		if p == "/sec-challenge" {
			st.antiBotHitCount.Add(1)
			http.Error(w, "should never follow sec.douban.com redirect", http.StatusTeapot)
			return
		}
		if blockAntiBot {
			w.Header().Set("Location", "https://sec.douban.com/c?r=deadbeef")
			w.WriteHeader(http.StatusFound)
			return
		}

		// Record request details for targeted assertions.
		var rawBody []byte
		if r.Body != nil {
			rawBody, _ = io.ReadAll(r.Body)
		}
		st.mu.Lock()
		st.lastPath = p
		st.lastMethod = r.Method
		st.lastQuery = r.URL.Query()
		st.lastReferer = r.Header.Get("Referer")
		st.lastCookie = r.Header.Get("Cookie")
		if strings.Contains(r.Header.Get("Content-Type"), "application/json") && len(rawBody) > 0 {
			var m map[string]any
			if json.Unmarshal(rawBody, &m) == nil {
				st.lastJSON = m
			}
		} else if strings.Contains(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") && len(rawBody) > 0 {
			if vals, err := url.ParseQuery(string(rawBody)); err == nil {
				st.lastForm = vals
			}
		}
		st.mu.Unlock()

		writeJSON := func(code int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(v)
		}

		switch {
		// ---- Accounts QR SSO ----
		case p == "/passport/login":
			http.SetCookie(w, &http.Cookie{Name: "bid", Value: testBID, Path: "/"})
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>login</html>"))

		case p == "/j/mobile/login/qrlogin_code" && r.Method == http.MethodPost:
			st.mu.Lock()
			st.qrIssueCount++
			code := "qr-code-" + string(rune('0'+st.qrIssueCount))
			st.mu.Unlock()
			writeJSON(http.StatusOK, map[string]any{
				"status": "success",
				"payload": map[string]any{
					"code":      code,
					"login_url": srvURL + "/passport/qrlogin?code=" + code,
					"img":       srvURL + "/qr-img/" + code + ".png",
				},
			})

		case strings.HasPrefix(p, "/qr-img/"):
			st.mu.Lock()
			okImg := st.qrImgServeValid
			st.mu.Unlock()
			if !okImg {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(minimalPNG)

		case p == "/j/mobile/login/qrlogin_status":
			code := r.URL.Query().Get("code")
			st.mu.Lock()
			seq := st.qrStatuses[code]
			idx := st.qrPollIdx[code]
			state := "pending"
			if len(seq) > 0 {
				if idx < len(seq) {
					state = seq[idx]
					st.qrPollIdx[code] = idx + 1
				} else {
					state = seq[len(seq)-1]
				}
			}
			st.mu.Unlock()
			if state == "login" {
				w.Header().Add("Set-Cookie", `dbcl2="`+testDBCL2+`"; Path=/`)
			}
			writeJSON(http.StatusOK, map[string]any{
				"status": "success",
				"payload": map[string]any{
					"login_status": state,
				},
			})

		// ---- Web /mine/ CSRF & self hydration ----
		case p == "/mine/":
			if !strings.Contains(r.Header.Get("Cookie"), "dbcl2=") {
				w.Header().Set("Location", "https://accounts.douban.com/passport/login")
				w.WriteHeader(http.StatusFound)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "ck", Value: testCK, Path: "/"})
			w.Header().Set("Location", srvURL+"/people/"+testUID+"/")
			w.WriteHeader(http.StatusFound)

		// ---- Rexxar User & Social Graph ----
		case p == "/rexxar/api/v2/user/"+testUID:
			writeJSON(http.StatusOK, map[string]any{
				"id":              testUID,
				"uid":             "cinephile",
				"name":            "Alice",
				"intro":           "Film buff",
				"loc_name":        "Shanghai",
				"followers_count": 42,
				"following_count": 15,
				"statuses_count":  88,
			})

		case p == "/rexxar/api/v2/user/"+testUID+"/following",
			p == "/rexxar/api/v2/user/"+testUID+"/followers",
			p == "/rexxar/api/v2/search/user_complete":
			writeJSON(http.StatusOK, map[string]any{
				"users": []map[string]any{
					{"id": "2000002", "uid": "bob", "name": "Bob"},
				},
				"total": 1,
			})

		case p == "/rexxar/api/v2/user/"+testUID+"/doulists":
			writeJSON(http.StatusOK, map[string]any{
				"doulists": []map[string]any{
					{"id": "334455", "title": "Favorite Noir", "items_count": 12},
				},
			})

		case p == "/rexxar/api/v2/user/"+testUID+"/interests":
			writeJSON(http.StatusOK, map[string]any{
				"interests": []map[string]any{
					{
						"id":          "777",
						"status":      "done",
						"comment":     "Masterpiece",
						"tags":        []string{"classic"},
						"create_time": "2026-12-30 12:00:00",
						"rating":      map[string]any{"value": 5},
						"subject": map[string]any{
							"id":    "1292052",
							"type":  "movie",
							"title": "The Shawshank Redemption",
						},
					},
				},
				"total": 1,
			})

		// ---- Works (movie/book/etc.) ----
		case p == "/rexxar/api/v2/movie/1292052":
			writeJSON(http.StatusOK, map[string]any{
				"id":            "1292052",
				"type":          "movie",
				"title":         "The Shawshank Redemption",
				"card_subtitle": "1994 / USA / Drama",
				"intro":         "Hope is a good thing.",
				"year":          "1994",
				"imdb":          "tt0111161",
				"directors":     []map[string]any{{"name": "Frank Darabont"}},
				"rating":        map[string]any{"value": 9.7, "count": 3000000},
				"pic":           map[string]any{"large": srvURL + "/img/shawshank.jpg"},
			})

		case p == "/rexxar/api/v2/movie/1292052/mark" && r.Method == http.MethodPost:
			writeJSON(http.StatusOK, map[string]any{"status": "mark"})

		case p == "/rexxar/api/v2/movie/1292052/done" && r.Method == http.MethodPost:
			if rexxarMark404 {
				writeJSON(http.StatusNotFound, map[string]any{"code": 1001, "msg": "not found"})
				return
			}
			writeJSON(http.StatusOK, map[string]any{"status": "done"})

		case p == "/rexxar/api/v2/movie/1292052/unmark" && r.Method == http.MethodPost:
			writeJSON(http.StatusOK, map[string]any{"status": "unmark"})

		case p == "/j/subject/1292052/interest" && r.Method == http.MethodPost:
			writeJSON(http.StatusOK, map[string]any{"r": 0})

		// ---- Subject collections (charts / Top250) ----
		case p == "/rexxar/api/v2/subject_collection/movie_top250/items",
			p == "/rexxar/api/v2/subject_collection/movie_showing/items":
			writeJSON(http.StatusOK, map[string]any{
				"subject_collection_items": []map[string]any{
					{
						"id":            "1292052",
						"type":          "movie",
						"title":         "The Shawshank Redemption",
						"card_subtitle": "1994 / USA",
						"rating":        map[string]any{"value": 9.7, "count": 3000000},
					},
				},
				"total": 1,
			})

		// ---- Groups & Frodo HMAC-SHA1 verification ----
		case p == "/rexxar/api/v2/group/732764":
			writeJSON(http.StatusOK, map[string]any{
				"id":           "732764",
				"name":         "Film Club",
				"desc":         "Movie discussions",
				"member_count": 5000,
			})

		case p == "/rexxar/api/v2/group/732764/topics":
			if rexxarTopics404 {
				writeJSON(http.StatusNotFound, map[string]any{"code": 1001, "msg": "rexxar endpoint missing"})
				return
			}
			writeJSON(http.StatusOK, map[string]any{
				"topics": []map[string]any{
					{"id": "8801", "title": "Best 90s films", "abstract": "Share picks", "comments_count": 10},
				},
				"total": 1,
			})

		case p == "/api/v2/group/732764/topics":
			q := r.URL.Query()
			apiKey := q.Get("apikey")
			tsStr := q.Get("_ts")
			sig := q.Get("_sig")
			var ts int64
			for _, b := range tsStr {
				if b >= '0' && b <= '9' {
					ts = ts*10 + int64(b-'0')
				}
			}
			expected := SignFrodoRequest(r.Method, p, testFrodoSecret, ts)
			if apiKey != testFrodoKey || sig == "" || sig != expected {
				writeJSON(http.StatusUnauthorized, map[string]any{"code": 104, "msg": "bad frodo sig"})
				return
			}
			st.frodoVerifiedCount.Add(1)
			writeJSON(http.StatusOK, map[string]any{
				"topics": []map[string]any{
					{"id": "8802", "title": "Frodo Fallback Topic", "abstract": "Signed ok", "comments_count": 3},
				},
				"total": 1,
			})

		case p == "/api/v2/movie/1292052/rating":
			writeJSON(http.StatusOK, map[string]any{
				"rating":      map[string]any{"value": 9.7, "count": 3000000},
				"wish_count":  1000,
				"doing_count": 200,
				"done_count":  50000,
			})

		// ---- Content, Comments, Reactions ----
		case p == "/rexxar/api/v2/status/home_timeline":
			writeJSON(http.StatusOK, map[string]any{
				"items": []map[string]any{
					{
						"status": map[string]any{
							"id":             "9001",
							"text":           "Watching a classic tonight",
							"create_time":    "2026-12-30 20:00:00",
							"like_count":     5,
							"comments_count": 2,
							"reshares_count": 1,
							"author":         map[string]any{"id": "2000002", "uid": "bob", "name": "Bob"},
						},
					},
				},
				"total": 1,
			})

		case p == "/rexxar/api/v2/status/9001":
			writeJSON(http.StatusOK, map[string]any{
				"status": map[string]any{
					"id":             "9001",
					"text":           "Watching a classic tonight",
					"create_time":    "2026-12-30 20:00:00",
					"like_count":     5,
					"comments_count": 2,
					"reshares_count": 1,
					"author":         map[string]any{"id": "2000002", "uid": "bob", "name": "Bob"},
				},
			})

		case p == "/rexxar/api/v2/status/9001/comments":
			writeJSON(http.StatusOK, map[string]any{
				"comments": []map[string]any{
					{"id": "c1", "text": "Great movie!", "author": map[string]any{"id": "2000002", "name": "Bob"}},
				},
				"total": 1,
			})

		case p == "/j/status/like" && r.Method == http.MethodPost:
			writeJSON(http.StatusOK, map[string]any{"r": 0})

		case p == "/rexxar/api/v2/topic/post" && r.Method == http.MethodPost:
			writeJSON(http.StatusOK, map[string]any{"id": "8899", "url": srvURL + "/group/topic/8899/"})

		case p == "/j/review/create" && r.Method == http.MethodPost:
			writeJSON(http.StatusOK, map[string]any{"id": "5566", "url": srvURL + "/review/5566/"})

		// ---- Doulist ----
		case p == "/j/doulist/334455/additem" && r.Method == http.MethodPost:
			writeJSON(http.StatusOK, map[string]any{"r": 0})

		// ---- Doumail ----
		case p == "/doumail/":
			writeJSON(http.StatusOK, map[string]any{
				"conversations": []map[string]any{
					{"id": "1000001", "name": "Bob"},
				},
			})

		case p == "/j/doumail/loadmore" && r.Method == http.MethodPost:
			writeJSON(http.StatusOK, map[string]any{
				"more": false,
				"messages": []map[string]any{
					{"id": "m1", "sender_id": "2000002", "text": "Hello Doumail", "time": "2026-12-30 21:00:00"},
				},
			})

		case p == "/j/doumail/send" && r.Method == http.MethodPost:
			writeJSON(http.StatusOK, map[string]any{"id": "m2"})

		// ---- Media upload ----
		case p == "/j/upload" && r.Method == http.MethodPost:
			writeJSON(http.StatusOK, map[string]any{"id": "img-1", "url": srvURL + "/img/uploaded.png"})

		default:
			writeJSON(http.StatusNotFound, map[string]any{"code": 1001, "msg": "unhandled mock path: " + p})
		}
	}))
	srvURL = srv.URL
	t.Cleanup(srv.Close)
	return srv, st
}

func testAccountConfig(srvURL string, extra map[string]any) provider.AccountConfig {
	cfg := map[string]any{
		"web_base_url":             srvURL,
		"mobile_base_url":          srvURL,
		"accounts_base_url":        srvURL,
		"frodo_base_url":           srvURL,
		"movie_base_url":           srvURL,
		"book_base_url":            srvURL,
		"music_base_url":           srvURL,
		"frodo_api_key":            testFrodoKey,
		"frodo_api_secret":         testFrodoSecret,
		"auth_poll_interval_ms":    10,
		"max_qr_refreshes":         2,
		"allow_anonymous_fallback": true,
	}
	for k, v := range extra {
		cfg[k] = v
	}
	return provider.AccountConfig{
		AccountID:    "douban-acc-1",
		ProviderType: ProviderType,
		Platform:     Platform,
		WriteEnabled: true,
		Config:       cfg,
	}
}

func TestDoubanTCKAuthenticated(t *testing.T) {
	srv, _ := newDoubanMockServer(t)
	fac := NewFactory(WithHTTPClient(srv.Client()))

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: fac,
		AccountConfig: testAccountConfig(srv.URL, map[string]any{
			"dbcl2": testDBCL2,
			"ck":    testCK,
			"bid":   testBID,
			"uid":   testUID,
		}),
		TargetSubject: domain.ConversationSubject(testUID),
		RoomSubject:   domain.RoomSubject("732764"),
		UserSubject:   domain.UserSubject(testUID),
		WorkSubject:   domain.WorkSubject("movie:1292052"),
		ContentSubj:   domain.PublicationSubject("status:9001", ""),
		AuthMethod:    domain.AuthMethodQR,
	})
}

func TestDoubanAnonymousFallbackQRAndTicketUpgrade(t *testing.T) {
	srv, st := newDoubanMockServer(t)
	fac := NewFactory(WithHTTPClient(srv.Client()))

	var (
		persistMu    sync.Mutex
		savedPatches []map[string]any
	)
	sc := scope.NewRoot("douban-test")
	defer sc.Close()
	host := provider.HostServices{
		Scope: sc,
		Now:   func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) },
		PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
			persistMu.Lock()
			defer persistMu.Unlock()
			cp := make(map[string]any, len(patch))
			for k, v := range patch {
				cp[k] = v
			}
			savedPatches = append(savedPatches, cp)
			return nil
		},
		NotifyCapabilitiesChanged: func() {},
		EmitEvent:                 func(context.Context, domain.EventEnvelope) error { return nil },
	}

	ctx := context.Background()
	drv, err := fac.NewDriver(ctx, testAccountConfig(srv.URL, nil), host)
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	// 1. Anonymous read-only fallback exposes 13 active caps.
	if got := drv.Health(ctx).SessionTier; got != domain.SessionTierGuestReadOnly {
		t.Fatalf("expected guest_read_only tier, got %q", got)
	}
	rep := drv.ResolveCapabilities(ctx)
	if rep.ActiveCaps.Len() != 13 {
		t.Fatalf("expected 13 anonymous active caps, got %d: %v", rep.ActiveCaps.Len(), rep.ActiveCaps.Slice())
	}

	entPort, _ := provider.As[provider.EntityPort](drv)
	work, err := entPort.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.WorkSubject("movie:1292052")})
	if err != nil {
		t.Fatalf("GetEntity(work): %v", err)
	}
	if work.Work == nil || work.Work.Category != "movie" || work.Work.Rating != 9.7 || work.Work.RatingCount != 3000000 {
		t.Fatalf("unexpected WorkFacet: %+v", work.Work)
	}

	contentPort, _ := provider.As[provider.ContentPort](drv)
	top, err := contentPort.ListContent(ctx, provider.ListContentRequest{FeedKind: "top250", PageSize: 5})
	if err != nil || len(top.Items) != 1 {
		t.Fatalf("ListContent(top250): items=%d err=%v", len(top.Items), err)
	}

	// 2. Frodo HMAC-SHA1 fallback when Rexxar returns 404.
	st.mu.Lock()
	st.forceRexxarGroupTopics404 = true
	st.mu.Unlock()
	topics, err := contentPort.ListContent(ctx, provider.ListContentRequest{Target: domain.RoomSubject("732764"), PageSize: 5})
	if err != nil || len(topics.Items) != 1 || topics.Items[0].Title != "Frodo Fallback Topic" {
		t.Fatalf("Frodo fallback ListContent failed: items=%+v err=%v", topics.Items, err)
	}
	if st.frodoVerifiedCount.Load() != 1 {
		t.Fatalf("expected Frodo HMAC-SHA1 verification hit == 1, got %d", st.frodoVerifiedCount.Load())
	}

	// 3. QR expiry triggers auto-refresh, then scan -> login completes and upgrades to 38 caps.
	st.mu.Lock()
	st.qrStatuses["qr-code-1"] = []string{"expired"}
	st.qrStatuses["qr-code-2"] = []string{"pending", "scan", "login"}
	st.mu.Unlock()

	authPort, _ := provider.As[provider.AuthPort](drv)
	ch, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR})
	if err != nil {
		t.Fatalf("StartAuth(qr): %v", err)
	}
	if len(ch.QRCodePNG) < 8 || string(ch.QRCodePNG[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("expected valid QR PNG bytes, got len=%d", len(ch.QRCodePNG))
	}
	wCtx, wCancel := context.WithTimeout(ctx, 3*time.Second)
	defer wCancel()
	wCh, err := authPort.WatchAuth(wCtx, ch.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	var sawConfirm, sawCompleted bool
	var maxRefresh int
	for evt := range wCh {
		if evt.RefreshCount > maxRefresh {
			maxRefresh = evt.RefreshCount
		}
		if evt.Kind == domain.AuthStepKindConfirmDevice {
			sawConfirm = true
		}
		if evt.Kind == domain.AuthStepKindCompleted {
			sawCompleted = true
			break
		}
	}
	if maxRefresh != 1 || !sawConfirm || !sawCompleted {
		t.Fatalf("QR lifecycle mismatch: maxRefresh=%d sawConfirm=%v sawCompleted=%v", maxRefresh, sawConfirm, sawCompleted)
	}
	if got := drv.ResolveCapabilities(ctx).ActiveCaps.Len(); got != 38 {
		t.Fatalf("expected 38 authenticated active caps after QR login, got %d", got)
	}
	persistMu.Lock()
	if len(savedPatches) == 0 || savedPatches[len(savedPatches)-1]["dbcl2"] != testDBCL2 || savedPatches[len(savedPatches)-1]["ck"] != testCK {
		t.Fatalf("expected persisted dbcl2/ck session patch, got %+v", savedPatches)
	}
	persistMu.Unlock()

	// 4. Logout reverts to anonymous read-only; invalid ticket fails while preserving active QR session;
	// valid db1_ compact ticket upgrades back to 38 caps.
	if err := authPort.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if got := drv.Health(ctx).SessionTier; got != domain.SessionTierGuestReadOnly {
		t.Fatalf("expected guest_read_only after logout, got %q", got)
	}

	st.mu.Lock()
	st.qrStatuses["qr-code-3"] = []string{"pending"}
	st.mu.Unlock()
	qr2, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR})
	if err != nil {
		t.Fatalf("StartAuth(qr 2): %v", err)
	}
	if _, err := authPort.SubmitAuth(ctx, domain.AuthSubmission{SessionID: qr2.SessionID, Secret: "db1_not-valid-json"}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bad db1_ ticket, got %v", err)
	}
	if active, err := authPort.GetAuth(ctx, qr2.SessionID); err != nil || active.Kind.IsTerminal() {
		t.Fatalf("expected active QR session preserved after bad ticket, got ch=%+v err=%v", active, err)
	}

	ticketJSON, _ := json.Marshal(map[string]string{"d": testDBCL2, "c": testCK, "b": testBID})
	compactTicket := "db1_" + base64.RawURLEncoding.EncodeToString(ticketJSON)
	res, err := authPort.SubmitAuth(ctx, domain.AuthSubmission{SessionID: qr2.SessionID, Secret: compactTicket})
	if err != nil || res.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("SubmitAuth(db1_) failed: res=%+v err=%v", res, err)
	}
	if got := drv.ResolveCapabilities(ctx).ActiveCaps.Len(); got != 38 {
		t.Fatalf("expected 38 active caps after db1_ ticket login, got %d", got)
	}
}

func TestDoubanWorksMarksDoulistsGroupsNotesAndAntiBotBoundary(t *testing.T) {
	srv, st := newDoubanMockServer(t)
	fac := NewFactory(WithHTTPClient(srv.Client()))

	box, err := security.NewEphemeralSecretBox()
	if err != nil {
		t.Fatalf("NewEphemeralSecretBox: %v", err)
	}
	eng, err := engine.New(engine.Options{
		Store:     memory.New(),
		SecretBox: box,
		Now:       func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer func() { _ = eng.Shutdown(context.Background()) }()

	if _, err := eng.RegisterProvider(eng.RootScope(), fac); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	accCfg := testAccountConfig(srv.URL, map[string]any{
		"dbcl2": testDBCL2,
		"ck":    testCK,
		"bid":   testBID,
		"uid":   testUID,
	})
	if _, err := eng.CreateAccount(context.Background(), engine.CreateAccountRequest{
		AccountID:    accCfg.AccountID,
		ProviderID:   ProviderType,
		WriteEnabled: true,
		Config:       accCfg.Config,
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := eng.StartAccount(context.Background(), accCfg.AccountID); err != nil {
		t.Fatalf("StartAccount: %v", err)
	}

	ctx := context.Background()
	id := accCfg.AccountID

	// 1. Work marks: wish -> /mark, collect + 404 fallback -> /j/subject/{id}/interest, delete -> /unmark.
	srcWork := domain.WorkSubject("movie:1292052")
	if _, err := eng.SaveCollection(ctx, id, provider.SaveCollectionRequest{
		Source: &srcWork,
		Text:   "Plan to watch",
		Extras: domain.Extras{"douban.mark_status": "wish"},
	}); err != nil {
		t.Fatalf("SaveCollection(wish): %v", err)
	}
	st.mu.Lock()
	if st.lastPath != "/rexxar/api/v2/movie/1292052/mark" {
		st.mu.Unlock()
		t.Fatalf("expected /mark endpoint, got %q", st.lastPath)
	}
	st.forceRexxarMark404 = true
	st.mu.Unlock()

	if _, err := eng.SaveCollection(ctx, id, provider.SaveCollectionRequest{
		Source: &srcWork,
		Text:   "Five stars",
		Tags:   []string{"classic", "drama"},
		Extras: domain.Extras{"douban.mark_status": "collect", "douban.rating": int64(5)},
	}); err != nil {
		t.Fatalf("SaveCollection(collect fallback): %v", err)
	}
	st.mu.Lock()
	if st.lastPath != "/j/subject/1292052/interest" || st.lastForm.Get("rating") != "5" || st.lastForm.Get("interest") != "collect" {
		gotPath, gotForm := st.lastPath, st.lastForm
		st.mu.Unlock()
		t.Fatalf("unexpected web interest fallback: path=%q form=%v", gotPath, gotForm)
	}
	st.mu.Unlock()

	if err := eng.DeleteSubject(ctx, id, provider.DeleteSubjectRequest{Subject: domain.CollectionSubject("movie:1292052")}); err != nil {
		t.Fatalf("DeleteSubject(unmark): %v", err)
	}
	st.mu.Lock()
	if st.lastPath != "/rexxar/api/v2/movie/1292052/unmark" {
		got := st.lastPath
		st.mu.Unlock()
		t.Fatalf("expected /unmark endpoint, got %q", got)
	}
	st.mu.Unlock()

	// 2. Doulist taxonomy & additem.
	tags, err := eng.ListTags(ctx, id, domain.TagScopeCollection)
	if err != nil || len(tags) != 1 || tags[0].TagID != "334455" {
		t.Fatalf("ListTags: tags=%+v err=%v", tags, err)
	}
	if _, err := eng.SaveCollection(ctx, id, provider.SaveCollectionRequest{
		Source: &srcWork,
		Text:   "Add to noir list",
		Extras: domain.Extras{"douban.doulist_id": "334455"},
	}); err != nil {
		t.Fatalf("SaveCollection(doulist): %v", err)
	}
	st.mu.Lock()
	if st.lastPath != "/j/doulist/334455/additem" {
		got := st.lastPath
		st.mu.Unlock()
		t.Fatalf("expected /j/doulist/334455/additem, got %q", got)
	}
	st.mu.Unlock()

	// 3. Group topic publication sends Draft.js blocks JSON.
	if _, err := eng.PublishContent(ctx, id, provider.PublishContentRequest{
		Destination: domain.RoomSubject("732764"),
		Kind:        domain.ContentKindPost,
		Title:       "Group Topic",
		Body:        "Line 1\nLine 2",
	}); err != nil {
		t.Fatalf("PublishContent(group topic): %v", err)
	}
	st.mu.Lock()
	if st.lastPath != "/rexxar/api/v2/topic/post" || st.lastJSON["subtype"] != "group" || st.lastJSON["group_id"] != "732764" {
		gotPath, gotJSON := st.lastPath, st.lastJSON
		st.mu.Unlock()
		t.Fatalf("unexpected group topic payload: path=%q json=%+v", gotPath, gotJSON)
	}
	contentStr, _ := st.lastJSON["content"].(string)
	st.mu.Unlock()
	var draftJS struct {
		Blocks    []map[string]any `json:"blocks"`
		EntityMap map[string]any   `json:"entityMap"`
	}
	if err := json.Unmarshal([]byte(contentStr), &draftJS); err != nil || len(draftJS.Blocks) != 2 {
		t.Fatalf("expected Draft.js 2-block JSON, got %q (err=%v)", contentStr, err)
	}

	// 4. Work review routed by core/engine publishCap -> PublishArticleHTML -> /j/review/create.
	pub, err := eng.PublishContent(ctx, id, provider.PublishContentRequest{
		Destination: srcWork,
		Kind:        domain.ContentKindReview,
		Title:       "On Hope",
		Body:        "Long form review body",
		Extras:      domain.Extras{"douban.rating": int64(5)},
	})
	if err != nil || pub.Kind != domain.ContentKindReview {
		t.Fatalf("PublishContent(work review): pub=%+v err=%v", pub, err)
	}
	st.mu.Lock()
	if st.lastPath != "/j/review/create" || st.lastForm.Get("subject_id") != "1292052" {
		gotPath, gotForm := st.lastPath, st.lastForm
		st.mu.Unlock()
		t.Fatalf("unexpected work review request: path=%q form=%v", gotPath, gotForm)
	}
	st.mu.Unlock()

	// 5. Doumail history & send.
	msgs, err := eng.ListMessages(ctx, id, provider.ListMessagesRequest{Target: domain.ConversationSubject(testUID)})
	if err != nil || len(msgs.Messages) != 1 || msgs.Messages[0].Text != "Hello Doumail" {
		t.Fatalf("ListMessages: %+v err=%v", msgs, err)
	}
	sent, err := eng.SendMessage(ctx, id, provider.SendMessageRequest{
		Target: domain.ConversationSubject(testUID),
		Kind:   domain.MessageKindText,
		Text:   "Hi back",
	})
	if err != nil || sent.MessageID != "m2" {
		t.Fatalf("SendMessage: %+v err=%v", sent, err)
	}

	// 6. Anti-bot sec.douban.com/c 302 redirect returns ErrRateLimited without following or solving PoW.
	st.mu.Lock()
	st.antiBotPaths["/j/doumail/send"] = true
	st.mu.Unlock()
	if _, err := eng.SendMessage(ctx, id, provider.SendMessageRequest{
		Target: domain.ConversationSubject(testUID),
		Kind:   domain.MessageKindText,
		Text:   "Blocked attempt",
	}); !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on sec.douban.com redirect, got %v", err)
	}
	if st.antiBotHitCount.Load() != 0 {
		t.Fatalf("driver must never follow sec.douban.com redirects, hits=%d", st.antiBotHitCount.Load())
	}
}

func TestDoubanWave2Fixes(t *testing.T) {
	ctx := context.Background()
	var (
		hitHomeTL  bool
		lastPath   string
		lastCookie string
		lastImgs   []any
		rejectMine bool
		mineStatus int
	)
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.Path
		lastCookie = r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/mine/":
			if rejectMine || strings.Contains(r.Header.Get("Cookie"), "expired_tok") {
				if mineStatus != 0 {
					w.WriteHeader(mineStatus)
					_, _ = w.Write([]byte(`{"msg":"bad session"}`))
					return
				}
				w.Header().Set("Location", "https://accounts.douban.com/passport/login")
				w.WriteHeader(http.StatusFound)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "ck", Value: testCK, Path: "/"})
			w.Header().Set("Location", srvURL+"/people/"+testUID+"/")
			w.WriteHeader(http.StatusFound)
		case "/rexxar/api/v2/user/" + testUID:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": testUID, "uid": "alice", "name": "Alice",
				"followers_count": 42, "following_count": 15, "statuses_count": 88,
			})
		case "/rexxar/api/v2/status/home_timeline":
			hitHomeTL = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{"status": map[string]any{"id": "9001", "text": "home item"}}},
			})
		case "/rexxar/api/v2/subject_collection/movie_showing/items":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"subject_collection_items": []map[string]any{{"id": "1", "title": "Anon Chart"}},
			})
		case "/j/upload":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "img-42", "url": srvURL + "/img/42.png"})
		case "/rexxar/api/v2/topic/post":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if arr, ok := body["images"].([]any); ok {
				lastImgs = arr
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "7001"})
		case "/rexxar/api/v2/review/55/create_comment":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "c-55"})
		case "/j/review/55/useful", "/j/review/55/delete":
			_ = json.NewEncoder(w).Encode(map[string]any{"r": 0})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"r": 0})
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	fac := NewFactory(WithHTTPClient(srv.Client()))

	// 1. Expired initial dbcl2 cleared on Start() when degrading to guest_readonly.
	drvExp, err := fac.NewDriver(ctx, testAccountConfig(srvURL, map[string]any{
		"dbcl2": "1000001:expired_tok",
		"ck":    "stale_ck",
	}), provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drvExp.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drvExp.Stop(ctx) }()
	if drvExp.Health(ctx).SessionTier != domain.SessionTierGuestReadOnly {
		t.Fatalf("expected guest_readonly on expired initial dbcl2, got %+v", drvExp.Health(ctx))
	}
	if snap := drvExp.(*Driver).transport.SessionSnapshot(); snap.DBCL2 != "" || snap.CK != "" {
		t.Fatalf("expected expired dbcl2/ck cleared on Start(), got %+v", snap)
	}
	// Guest empty room listing returns empty without auth error.
	if rooms, err := drvExp.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectRoom}); err != nil || len(rooms.Entities) != 0 {
		t.Fatalf("expected empty room list in guest mode, got %+v err=%v", rooms, err)
	}

	// 2. /mine/-rejected SubmitAuth (500 status & redirect) rolls back without touching authMgr.
	ch, err := drvExp.(provider.AuthPort).StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodTicket})
	if err != nil {
		t.Fatal(err)
	}
	rejectMine = true
	mineStatus = http.StatusInternalServerError
	if _, err := drvExp.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch.SessionID,
		Secret:    testDBCL2,
	}); !errors.Is(err, domain.ErrUpstreamTemporary) {
		t.Fatalf("expected ErrUpstreamTemporary when /mine/ returns 500, got %v", err)
	}
	if snap := drvExp.(*Driver).transport.SessionSnapshot(); snap.DBCL2 != "" {
		t.Fatalf("expected rollback to clear candidate dbcl2, got %+v", snap)
	}
	if gotCh, err := drvExp.(provider.AuthPort).GetAuth(ctx, ch.SessionID); err != nil || gotCh.Kind != domain.AuthStepKindTicket {
		t.Fatalf("expected authMgr session untouched on failed SubmitAuth, got %+v err=%v", gotCh, err)
	}

	// 3. Authenticated flow through Engine: WatchScheduler FeedKind="posts", single-state UploadMedia -> Engine.PublishContent, GetMetrics(SubjectUser), review ops, and work_id extra.
	rejectMine = false
	mineStatus = 0
	box, err := security.NewEphemeralSecretBox()
	if err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(engine.Options{Store: memory.New(), SecretBox: box})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = eng.Shutdown(ctx) }()
	if _, err := eng.RegisterProvider(eng.RootScope(), fac); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateAccount(ctx, engine.CreateAccountRequest{
		AccountID:    "db-w2-eng",
		ProviderID:   ProviderType,
		WriteEnabled: true,
		Config:       testAccountConfig(srvURL, map[string]any{"dbcl2": testDBCL2, "ck": testCK, "uid": testUID}).Config,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StartAccount(ctx, "db-w2-eng"); err != nil {
		t.Fatal(err)
	}

	// WatchScheduler FeedKind="posts" routes to home timeline.
	if _, err := eng.ListContent(ctx, "db-w2-eng", provider.ListContentRequest{FeedKind: "posts"}); err != nil || !hitHomeTL {
		t.Fatalf("expected FeedKind=posts to hit home_timeline, hit=%v err=%v", hitHomeTL, err)
	}
	_ = lastCookie

	// Single-state UploadMedia -> Engine.PublishContent uses douban.media_url.
	upRef, err := eng.UploadMedia(ctx, "db-w2-eng", provider.UploadMediaRequest{
		Ref:  domain.MediaRef{InlineBytes: minimalPNG, MimeType: "image/png", Filename: "x.png"},
		Meta: domain.BlobMeta{MimeType: "image/png", Filename: "x.png"},
	})
	if err != nil {
		t.Fatalf("UploadMedia failed: %v", err)
	}
	if err := upRef.Validate(); err != nil || upRef.ProviderMediaID != "img-42" || upRef.RemoteURL != "" {
		t.Fatalf("expected single-state ProviderMediaID ref, got %+v err=%v", upRef, err)
	}
	if _, err := eng.PublishContent(ctx, "db-w2-eng", provider.PublishContentRequest{
		Kind:  domain.ContentKindImageGallery,
		Body:  "with img",
		Media: []domain.MediaRef{upRef},
	}); err != nil {
		t.Fatalf("PublishContent failed: %v", err)
	}
	if len(lastImgs) != 1 || lastImgs[0] != srvURL+"/img/42.png" {
		t.Fatalf("expected uploaded image URL in topic/post payload, got %#v", lastImgs)
	}

	// GetMetrics(SubjectUser).
	um, err := eng.GetMetrics(ctx, "db-w2-eng", provider.GetMetricsRequest{Subject: domain.UserSubject(testUID)})
	if err != nil || um.Counters["followers"] != 42 || um.Counters["following"] != 15 || um.Counters["statuses"] != 88 {
		t.Fatalf("GetMetrics(SubjectUser) = %+v err=%v", um, err)
	}

	// Review comment/react/delete paths.
	revSubj := domain.PublicationSubject("review:55", "")
	if _, err := eng.PostComment(ctx, "db-w2-eng", provider.PostCommentRequest{Target: revSubj, Text: "nice"}); err != nil || lastPath != "/rexxar/api/v2/review/55/create_comment" {
		t.Fatalf("review PostComment path=%q err=%v", lastPath, err)
	}
	if _, err := eng.SetReaction(ctx, "db-w2-eng", provider.SetReactionRequest{Subject: revSubj, Active: true}); err != nil || lastPath != "/j/review/55/useful" {
		t.Fatalf("review SetReaction path=%q err=%v", lastPath, err)
	}
	if err := eng.DeleteSubject(ctx, "db-w2-eng", provider.DeleteSubjectRequest{Subject: revSubj}); err != nil || lastPath != "/j/review/55/delete" {
		t.Fatalf("review DeleteSubject path=%q err=%v", lastPath, err)
	}

	// Empty SaveCollection returns ErrInvalidArgument; douban.work_id works when Source is nil.
	if _, err := eng.SaveCollection(ctx, "db-w2-eng", provider.SaveCollectionRequest{}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty SaveCollection, got %v", err)
	}
	if _, err := eng.SaveCollection(ctx, "db-w2-eng", provider.SaveCollectionRequest{
		Extras: domain.Extras{"douban.work_id": "1292052", "douban.work_category": "movie", "douban.mark_status": "wish"},
	}); err != nil {
		t.Fatalf("SaveCollection via douban.work_id failed: %v", err)
	}
}

func TestDoubanReviewRemediation(t *testing.T) {
	ctx := context.Background()
	var gotReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mine/":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"msg":"transient 500"}`))
		case "/img.png":
			gotReferer = r.Header.Get("Referer")
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("db-img"))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"r":0}`))
		}
	}))
	defer srv.Close()

	fac := NewFactory(WithHTTPClient(srv.Client()))
	// Start HTTP 500 returns ErrUpstreamTemporary WITHOUT clearing dbcl2 even when anonymous fallback is enabled.
	drv500, err := fac.NewDriver(ctx, testAccountConfig(srv.URL, map[string]any{
		"dbcl2":                    testDBCL2,
		"ck":                       testCK,
		"allow_anonymous_fallback": true,
	}), provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv500.Start(ctx); !errors.Is(err, domain.ErrUpstreamTemporary) {
		t.Fatalf("expected ErrUpstreamTemporary on Start 500, got %v", err)
	}
	if h := drv500.Health(ctx); h.Status != domain.AccountStatusStopped {
		t.Fatalf("expected stopped status after Start 500, got %+v", h)
	}
	if snap := drv500.(*Driver).transport.SessionSnapshot(); snap.DBCL2 != testDBCL2 {
		t.Fatalf("expected dbcl2 preserved after transient Start 500, got %+v", snap)
	}

	// Anonymous DownloadMedia sends Referer header.
	drvAnon, err := fac.NewDriver(ctx, testAccountConfig(srv.URL, map[string]any{
		"allow_anonymous_fallback": true,
	}), provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drvAnon.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drvAnon.Stop(ctx) }()
	rc, _, err := drvAnon.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{RemoteURL: srv.URL + "/img.png"})
	if err != nil {
		t.Fatalf("DownloadMedia failed: %v", err)
	}
	_, _ = io.ReadAll(rc)
	_ = rc.Close()
	if gotReferer != srv.URL+"/" {
		t.Fatalf("expected Referer %q on DownloadMedia, got %q", srv.URL+"/", gotReferer)
	}
}
