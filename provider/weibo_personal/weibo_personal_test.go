package weibopersonal_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	weibopersonal "github.com/eslizn/society/provider/weibo_personal"
	"github.com/eslizn/society/testing/societytest"
)

var tinyPNGBytes = []byte{
	0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
	0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4,
	0x89, 0x00, 0x00, 0x00, 0x0A, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9C, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D, 0xB4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44, 0xAE,
	0x42, 0x60, 0x82,
}

func newMockWeiboServer(t *testing.T) *httptest.Server {
	t.Helper()
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch p {
		case "/sso/qrcode/image":
			cb := r.URL.Query().Get("callback")
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = fmt.Fprintf(w, `window.%s && %s({"retcode":20000000,"msg":"succ","data":{"qrid":"qr-1","image":"%s/qr.png?data=https%%3A%%2F%%2Fpassport.weibo.cn%%2Fsignin%%2Fqrcode%%2Fscan%%3Fqr%%3Dqr-1"}});`, cb, cb, srvURL)
		case "/qr.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tinyPNGBytes)
		case "/sso/qrcode/check":
			cb := r.URL.Query().Get("callback")
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = fmt.Fprintf(w, `window.%s && %s({"retcode":50114001,"msg":"waiting","data":null});`, cb, cb)
		case "/ajax/profile/info":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": 1,
				"data": map[string]any{
					"user": map[string]any{
						"idstr":           "10001",
						"screen_name":     "WeiboSelf",
						"followers_count": 120,
						"friends_count":   45,
						"statuses_count":  88,
					},
				},
			})
		case "/ajax/side/search":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": 1,
				"data": map[string]any{
					"users":    []map[string]any{{"idstr": "20002", "screen_name": "Alice"}},
					"statuses": []map[string]any{{"idstr": "5001", "text_raw": "hello search", "user": map[string]any{"idstr": "20002", "screen_name": "Alice"}}},
				},
			})
		case "/ajax/friendships/friends":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"users": []map[string]any{
					{"idstr": "20002", "screen_name": "Alice", "following": true, "follow_me": true},
				},
				"next_cursor": 0,
			})
		case "/ajax/feed/friendstimeline":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": 1,
				"statuses": []map[string]any{
					{"idstr": "5001", "mblogid": "AbCd1", "text_raw": "feed post", "user": map[string]any{"idstr": "20002", "screen_name": "Alice"}},
				},
			})
		case "/ajax/statuses/mymblog":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": 1,
				"data": map[string]any{
					"list": []map[string]any{
						{"idstr": "5002", "mblogid": "AbCd2", "text_raw": "user post", "user": map[string]any{"idstr": "10001", "screen_name": "WeiboSelf"}},
					},
				},
			})
		case "/ajax/statuses/show":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": 1, "idstr": "5001", "mblogid": "AbCd1", "text_raw": "show post",
				"attitudes_count": 3, "comments_count": 2, "reposts_count": 1,
				"user": map[string]any{"idstr": "20002", "screen_name": "Alice"},
			})
		case "/ajax/statuses/buildComments":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": 1,
				"data": []map[string]any{
					{"idstr": "7001", "text_raw": "nice post", "user": map[string]any{"idstr": "20002", "screen_name": "Alice"}},
				},
			})
		case "/ajax/statuses/setLike", "/ajax/statuses/cancelLike", "/ajax/statuses/destroy",
			"/ajax/comments/destroy", "/ajax/favorites/create", "/ajax/favorites/destory",
			"/ajax/friendships/create", "/ajax/friendships/destory":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": 1})
		case "/ajax/favorites/all_fav":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":   1,
				"data": []map[string]any{{"idstr": "5001", "text_raw": "fav post"}},
			})
		case "/webim/2/direct_messages/contacts.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"contacts": []map[string]any{
					{
						"user":         map[string]any{"idstr": "20002", "screen_name": "Alice", "type": 1},
						"message":      map[string]any{"idstr": "9001", "text": "hi"},
						"unread_count": 0,
					},
					{
						"user":         map[string]any{"idstr": "80008", "name": "Dev Group", "type": 2},
						"message":      map[string]any{"idstr": "9101", "content": "group hi"},
						"unread_count": 0,
					},
				},
			})
		case "/webim/2/direct_messages/conversation.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"direct_messages": []map[string]any{
					{"idstr": "9001", "sender_id": "20002", "text": "hi", "sender": map[string]any{"idstr": "20002", "screen_name": "Alice"}},
				},
			})
		case "/webim/groupchat/query_messages.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messages": []map[string]any{
					{"idstr": "9101", "from_uid": "20002", "content": "group hi", "from_user": map[string]any{"idstr": "20002", "screen_name": "Alice"}},
				},
			})
		case "/webim/uploadx.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"fid": "fid-123", "url": srvURL + "/img/fid-123.png"})
		case "/interface/upload.php":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"pic": map[string]any{"pid": "pid-999"}})
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": 1})
		}
	}))
	srvURL = srv.URL
	return srv
}

func TestWeiboPersonalTCK(t *testing.T) {
	srv := newMockWeiboServer(t)
	defer srv.Close()

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: weibopersonal.NewFactory(weibopersonal.WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "wb-tck-1",
			Config: map[string]any{
				"cookie":                     "SUB=sub_tok; SUBP=subp_tok; XSRF-TOKEN=xsrf_1",
				"uid":                        "10001",
				"api_base_url":               srv.URL,
				"sso_base_url":               srv.URL,
				"im_base_url":                srv.URL,
				"upload_base_url":            srv.URL,
				"dm_poll_interval_seconds":   0,
				"keepalive_interval_seconds": 0,
			},
		},
		TargetSubject: domain.ConversationSubject("20002"),
		ContentSubj:   domain.PublicationSubject("5001", ""),
	})
}

func TestWeiboQRLoginLifecycleAndSSOCookies(t *testing.T) {
	var (
		mu       sync.Mutex
		creates  int
		polls    int
		cdHit    bool
		srvURL   string
		persists []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cb := r.URL.Query().Get("callback")
		switch r.URL.Path {
		case "/sso/qrcode/image":
			mu.Lock()
			creates++
			c := creates
			mu.Unlock()
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = fmt.Fprintf(w, `window.%s && %s({"retcode":20000000,"msg":"succ","data":{"qrid":"qr-%d","image":"%s/qr-%d.png?data=https%%3A%%2F%%2Fpassport.weibo.cn%%2Fscan%%3Fqr%%3Dqr-%d"}});`, cb, cb, c, srvURL, c, c)
		case "/qr-1.png", "/qr-2.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tinyPNGBytes)
		case "/sso/qrcode/check":
			mu.Lock()
			polls++
			p := polls
			mu.Unlock()
			w.Header().Set("Content-Type", "text/javascript")
			switch p {
			case 1:
				_, _ = fmt.Fprintf(w, `window.%s && %s({"retcode":50114002,"msg":"scanned"});`, cb, cb)
			case 2:
				_, _ = fmt.Fprintf(w, `window.%s && %s({"retcode":50114004,"msg":"expired"});`, cb, cb)
			default:
				_, _ = fmt.Fprintf(w, `window.%s && %s({"retcode":20000000,"msg":"succ","data":{"alt":"ALT_TOKEN_OK"}});`, cb, cb)
			}
		case "/sso/login.php":
			if r.URL.Query().Get("alt") != "ALT_TOKEN_OK" {
				http.Error(w, "bad alt", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = fmt.Fprintf(w, `%s({"retcode":"0","uid":"777888","nick":"TestNick","crossDomainUrlList":["%s/crossdomain"]});`, cb, srvURL)
		case "/crossdomain":
			mu.Lock()
			cdHit = true
			mu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: "SUB", Value: "sub_from_qr"})
			http.SetCookie(w, &http.Cookie{Name: "SUBP", Value: "subp_from_qr"})
			w.WriteHeader(http.StatusOK)
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "XSRF-TOKEN", Value: "xsrf_from_home"})
			_, _ = w.Write([]byte("<html>ok</html>"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	fac := weibopersonal.NewFactory(weibopersonal.WithHTTPClient(srv.Client()))
	drv, err := fac.NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "wb-qr-test",
		Config: map[string]any{
			"api_base_url":               srv.URL,
			"sso_base_url":               srv.URL,
			"im_base_url":                srv.URL,
			"dm_poll_interval_seconds":   0,
			"keepalive_interval_seconds": 0,
		},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
			mu.Lock()
			persists = append(persists, patch)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(context.Background()) }()

	auth := drv.(provider.AuthPort)
	ch, err := auth.StartAuth(context.Background(), provider.StartAuthRequest{
		Method: domain.AuthMethodQR,
		Params: map[string]any{"auth_poll_interval_ms": 25, "max_qr_refreshes": 2},
	})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	if len(ch.QRCodePNG) < 8 || string(ch.QRCodePNG[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("expected valid PNG QR code bytes")
	}

	stream, err := auth.WatchAuth(context.Background(), ch.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	var gotScanned, gotRefresh, gotCompleted bool
	timeout := time.After(4 * time.Second)
loop:
	for {
		select {
		case ev, ok := <-stream:
			if !ok {
				break loop
			}
			switch ev.Kind {
			case domain.AuthStepKindConfirmDevice:
				gotScanned = true
			case domain.AuthStepKindQRCode:
				if ev.ChallengeID == "qr-2" {
					gotRefresh = true
				}
			case domain.AuthStepKindCompleted:
				gotCompleted = true
				break loop
			}
		case <-timeout:
			t.Fatal("timed out waiting for QR auth completion")
		}
	}
	if !gotScanned || !gotRefresh || !gotCompleted {
		t.Fatalf("QR lifecycle flags mismatch: scanned=%v refresh=%v completed=%v", gotScanned, gotRefresh, gotCompleted)
	}
	mu.Lock()
	defer mu.Unlock()
	if !cdHit || creates < 2 || len(persists) == 0 {
		t.Fatalf("expected crossdomain hit, QR refresh, and persisted session: cd=%v creates=%d persists=%d", cdHit, creates, len(persists))
	}
	last := persists[len(persists)-1]
	if last["uid"] != "777888" || last["xsrf_token"] != "xsrf_from_home" || !strings.Contains(fmt.Sprint(last["cookie"]), "SUB=sub_from_qr") {
		t.Fatalf("unexpected persisted session patch: %+v", last)
	}
}

func TestWeiboInboundDMGroupPollingAndOutboundRouting(t *testing.T) {
	var (
		mu             sync.Mutex
		phase          atomic.Int32
		clearUnreadHit atomic.Bool
		sentPaths      []string
		sentTargets    []string
		keepaliveHit   atomic.Int32
		persists       []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "clear_unread") {
			clearUnreadHit.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/ajax/profile/info":
			if keepaliveHit.Add(1) >= 2 {
				http.SetCookie(w, &http.Cookie{Name: "XSRF-TOKEN", Value: "xsrf_rotated"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":   1,
				"data": map[string]any{"user": map[string]any{"idstr": "10001", "screen_name": "SelfBot"}},
			})
		case "/webim/2/direct_messages/contacts.json":
			if phase.Load() == 0 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"contacts": []map[string]any{
						{"user": map[string]any{"idstr": "20002", "screen_name": "Alice", "type": 1}, "message": map[string]any{"idstr": "100", "text": "old dm"}},
						{"user": map[string]any{"idstr": "80008", "name": "Tech Room", "type": 2}, "message": map[string]any{"idstr": "200", "content": "old group"}},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"contacts": []map[string]any{
					{"user": map[string]any{"idstr": "20002", "screen_name": "Alice", "type": 1}, "message": map[string]any{"idstr": "102", "text": "new dm"}, "unread_count": 1},
					{"user": map[string]any{"idstr": "80008", "name": "Tech Room", "type": 2}, "message": map[string]any{"idstr": "201", "content": "new group"}, "unread_count": 1},
				},
			})
		case "/webim/2/direct_messages/conversation.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"direct_messages": []map[string]any{
					{"idstr": "100", "sender_id": "20002", "text": "old dm"},
					{"idstr": "101", "sender_id": "10001", "text": "self echo"},
					{"idstr": "102", "sender_id": "20002", "text": "new dm", "sender": map[string]any{"idstr": "20002", "screen_name": "Alice"}},
				},
			})
		case "/webim/groupchat/query_messages.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messages": []map[string]any{
					{"idstr": "200", "from_uid": "20002", "content": "old group"},
					{"idstr": "201", "from_uid": "30003", "content": "new group", "from_user": map[string]any{"idstr": "30003", "screen_name": "Bob"}},
				},
			})
		case "/webim/2/direct_messages/new.json":
			_ = r.ParseForm()
			mu.Lock()
			sentPaths = append(sentPaths, r.URL.Path)
			sentTargets = append(sentTargets, r.Form.Get("uid"))
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"idstr": "901", "text": r.Form.Get("text")})
		case "/webim/groupchat/send_message.json":
			_ = r.ParseForm()
			mu.Lock()
			sentPaths = append(sentPaths, r.URL.Path)
			sentTargets = append(sentTargets, r.Form.Get("id"))
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"idstr": "902", "content": r.Form.Get("content")})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": 1})
		}
	}))
	defer srv.Close()

	fac := weibopersonal.NewFactory(weibopersonal.WithHTTPClient(srv.Client()))
	drv, err := fac.NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "wb-im-1",
		Config: map[string]any{
			"cookie":                     "SUB=sub_tok; XSRF-TOKEN=xsrf_init",
			"uid":                        "10001",
			"api_base_url":               srv.URL,
			"sso_base_url":               srv.URL,
			"im_base_url":                srv.URL,
			"dm_poll_interval_seconds":   1,
			"keepalive_interval_seconds": 1,
		},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
			mu.Lock()
			persists = append(persists, patch)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(context.Background()) }()

	// Baseline poll already ran on start; advance phase to emit new DM + group message.
	time.Sleep(150 * time.Millisecond)
	phase.Store(1)

	var gotDM, gotGroup *domain.Message
	deadline := time.After(4 * time.Second)
	for gotDM == nil || gotGroup == nil {
		select {
		case env := <-drv.Events():
			if env.Topic != domain.EventTopicInboundMessage || env.Message == nil {
				continue
			}
			if env.Message.MessageID == "100" || env.Message.MessageID == "101" || env.Message.MessageID == "200" {
				t.Fatalf("unexpected baseline/self message emitted: %+v", env.Message)
			}
			if env.Message.Target.Kind == domain.SubjectConversation {
				m := *env.Message
				gotDM = &m
			} else if env.Message.Target.Kind == domain.SubjectRoom {
				m := *env.Message
				gotGroup = &m
			}
		case <-deadline:
			t.Fatalf("timed out waiting for inbound IM events: dm=%v group=%v", gotDM != nil, gotGroup != nil)
		}
	}
	if gotDM.Target.ID != "20002" || gotDM.SenderName != "Alice" || gotDM.Text != "new dm" {
		t.Fatalf("unexpected DM event: %+v", gotDM)
	}
	if gotGroup.Target.ID != "group:80008" || gotGroup.SenderName != "Bob" || gotGroup.Text != "new group" {
		t.Fatalf("unexpected group event: %+v", gotGroup)
	}
	if gotGroup.Extras["weibo.group_name"] != "Tech Room" {
		t.Fatalf("expected weibo.group_name Tech Room, got %+v", gotGroup.Extras)
	}
	if _, hasOld := gotGroup.Extras["room_name"]; hasOld {
		t.Fatalf("unexpected unnamespaced room_name in extras: %+v", gotGroup.Extras)
	}
	if err := gotGroup.Extras.Validate(); err != nil {
		t.Fatalf("group message Extras.Validate() failed: %v", err)
	}
	if clearUnreadHit.Load() {
		t.Fatal("inbound polling must not call clear_unread")
	}

	// Outbound routing: 1-on-1 DM, ConversationSubject("group:..."), and RoomSubject("group:...").
	mp := drv.(provider.MessagingPort)
	if _, err := mp.SendMessage(context.Background(), provider.SendMessageRequest{
		Target: domain.ConversationSubject("20002"), Text: "reply dm",
	}); err != nil {
		t.Fatalf("SendMessage DM: %v", err)
	}
	if _, err := mp.SendMessage(context.Background(), provider.SendMessageRequest{
		Target: domain.ConversationSubject("group:80008"), Text: "reply group conv",
	}); err != nil {
		t.Fatalf("SendMessage group conv: %v", err)
	}
	if _, err := mp.SendMessage(context.Background(), provider.SendMessageRequest{
		Target: domain.RoomSubject("group:80008"), Text: "reply group room",
	}); err != nil {
		t.Fatalf("SendMessage group room: %v", err)
	}

	// Verify keepalive persisted rotated XSRF-TOKEN.
	waitKA := time.Now().Add(2 * time.Second)
	var rotated bool
	for time.Now().Before(waitKA) {
		mu.Lock()
		for _, p := range persists {
			if p["xsrf_token"] == "xsrf_rotated" {
				rotated = true
			}
		}
		mu.Unlock()
		if rotated {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !rotated {
		t.Fatal("expected keepalive to persist rotated xsrf_token")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(sentPaths) != 3 ||
		sentPaths[0] != "/webim/2/direct_messages/new.json" || sentTargets[0] != "20002" ||
		sentPaths[1] != "/webim/groupchat/send_message.json" || sentTargets[1] != "80008" ||
		sentPaths[2] != "/webim/groupchat/send_message.json" || sentTargets[2] != "80008" {
		t.Fatalf("unexpected outbound routing: paths=%v targets=%v", sentPaths, sentTargets)
	}
}

func TestWeiboVisitorRedirectMapsToErrAuthRequired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ajax/profile/info" {
			http.Redirect(w, r, "/passport.weibo.com/visitor/visitor", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	fac := weibopersonal.NewFactory(weibopersonal.WithHTTPClient(srv.Client()))
	drv, err := fac.NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "wb-vis-1",
		Config: map[string]any{
			"cookie":                     "SUB=stale",
			"api_base_url":               srv.URL,
			"sso_base_url":               srv.URL,
			"im_base_url":                srv.URL,
			"dm_poll_interval_seconds":   0,
			"keepalive_interval_seconds": 0,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(context.Background()) }()

	if _, err := drv.(provider.EntityPort).GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired on visitor redirect, got %v", err)
	}
}

func TestWeiboPassportV2QRRedirectHopCookiesAndExpiry50114003(t *testing.T) {
	var (
		mu             sync.Mutex
		signinHit      bool
		gotCSRF        string
		checkStep      int
		qrCreateCount  int
		persistedPatch map[string]any
		srvURL         string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sso/signin":
			mu.Lock()
			signinHit = true
			mu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: "csrf-token", Value: "wb-csrf-1"})
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("signin ok"))
		case "/sso/v2/qrcode/image":
			mu.Lock()
			gotCSRF = r.Header.Get("X-CSRF-TOKEN")
			qrCreateCount++
			n := qrCreateCount
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"retcode": 20000000,
				"msg":     "succ",
				"data": map[string]any{
					"qrid":  fmt.Sprintf("v2-qr-%d", n),
					"image": fmt.Sprintf("%s/qr.png?data=https%%3A%%2F%%2Fpassport.weibo.cn%%2Fsignin%%2Fqrcode%%2Fscan%%3Fqr%%3Dv2-qr-%d", srvURL, n),
				},
			})
		case "/qr.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tinyPNGBytes)
		case "/sso/v2/qrcode/check":
			mu.Lock()
			checkStep++
			step := checkStep
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			switch step {
			case 1:
				_ = json.NewEncoder(w).Encode(map[string]any{"retcode": 50114003, "msg": "二维码已失效"})
			case 2:
				_ = json.NewEncoder(w).Encode(map[string]any{"retcode": 50114002, "msg": "scanned"})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"retcode": 20000000,
					"msg":     "succ",
					"data":    map[string]any{"url": srvURL + "/wbsso/login?ticket=ST-1"},
				})
			}
		case "/wbsso/login":
			// Primary SUB lives on the 302 hop with Domain=.weibo.com.
			http.SetCookie(w, &http.Cookie{Name: "SUB", Value: "sub-from-302", Domain: ".weibo.com"})
			http.SetCookie(w, &http.Cookie{Name: "SUBP", Value: "subp-from-302", Domain: ".weibo.com"})
			http.Redirect(w, r, srvURL+"/js-hop", http.StatusFound)
		case "/js-hop":
			// Lower-priority domain cookie must not clobber .weibo.com SUB.
			http.SetCookie(w, &http.Cookie{Name: "SUB", Value: "sub-from-krcom", Domain: ".krcom.cn"})
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintf(w, `<script>location.replace("%s/landing");</script>`, srvURL)
		case "/landing":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("landed"))
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "XSRF-TOKEN", Value: "xsrf-v2-ok", Domain: ".weibo.com"})
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("home"))
		case "/ajax/profile/info":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": 1,
				"data": map[string]any{
					"user": map[string]any{"idstr": "778899", "screen_name": "V2User"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	fac := weibopersonal.NewFactory(weibopersonal.WithHTTPClient(srv.Client()))
	drv, err := fac.NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "wb-v2-qr",
		Config: map[string]any{
			"api_base_url":               srv.URL,
			"sso_base_url":               srv.URL,
			"im_base_url":                srv.URL,
			"auth_poll_interval_ms":      20,
			"max_qr_refreshes":           2,
			"dm_poll_interval_seconds":   0,
			"keepalive_interval_seconds": 0,
		},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
			mu.Lock()
			persistedPatch = patch
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(context.Background()) }()

	auth := drv.(provider.AuthPort)
	ch, err := auth.StartAuth(context.Background(), provider.StartAuthRequest{Method: domain.AuthMethodQR})
	if err != nil {
		t.Fatalf("StartAuth(qr): %v", err)
	}
	stream, err := auth.WatchAuth(context.Background(), ch.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	var gotRefresh, gotConfirm, gotDone bool
	for ev := range stream {
		if ev.SessionID != ch.SessionID {
			t.Fatalf("expected stable SessionID %q, got %q", ch.SessionID, ev.SessionID)
		}
		if ev.RefreshCount == 1 {
			gotRefresh = true
		}
		if ev.Kind == domain.AuthStepKindConfirmDevice {
			gotConfirm = true
		}
		if ev.Kind == domain.AuthStepKindCompleted {
			gotDone = true
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !signinHit || gotCSRF != "wb-csrf-1" {
		t.Fatalf("expected /sso/signin CSRF warmup, signinHit=%v gotCSRF=%q", signinHit, gotCSRF)
	}
	if !gotRefresh || !gotConfirm || !gotDone {
		t.Fatalf("unexpected QR transitions: refresh=%v confirm=%v done=%v", gotRefresh, gotConfirm, gotDone)
	}
	cookieStr := fmt.Sprint(persistedPatch["cookie"])
	if !strings.Contains(cookieStr, "SUB=sub-from-302") || strings.Contains(cookieStr, "sub-from-krcom") {
		t.Fatalf("expected .weibo.com 302 SUB preserved over .krcom.cn, got %q", cookieStr)
	}
	if persistedPatch["xsrf_token"] != "xsrf-v2-ok" || persistedPatch["uid"] != "778899" {
		t.Fatalf("expected hydrated uid and xsrf_token, got %#v", persistedPatch)
	}
}

func TestWeiboWave2Fixes(t *testing.T) {
	ctx := context.Background()
	var (
		gotVisible string
		rejectAuth bool
	)
	largePayload := make([]byte, 9<<20) // 9 MiB (> 8 MiB doRaw cap)
	largePayload[0] = 0x89
	largePayload[len(largePayload)-1] = 0x42

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ajax/profile/info":
			if rejectAuth || strings.Contains(r.Header.Get("Cookie"), "bad_sub") {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": 0, "error_code": -100, "msg": "login required"})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": 1,
				"data": map[string]any{
					"user": map[string]any{
						"idstr":           "10001",
						"screen_name":     "WeiboSelf",
						"followers_count": 120,
						"friends_count":   45,
						"statuses_count":  88,
					},
				},
			})
		case "/webim/2/direct_messages/contacts.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"contacts": []map[string]any{
					{"user": map[string]any{"idstr": "20002", "screen_name": "Alice", "type": 1}, "unread_count": 3},
					{"user": map[string]any{"idstr": "80008", "name": "Dev Group", "type": 2}, "unread_count": 1},
				},
			})
		case "/ajax/statuses/show":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": 1, "idstr": "5001", "text_raw": "saved body",
			})
		case "/ajax/friendships/friends":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"users": []map[string]any{{"idstr": "20002", "screen_name": "Alice", "following": true, "follow_me": true}},
			})
		case "/interface/upload.php":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"pic": map[string]any{"pid": "pid-999"}})
		case "/large.bin":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(largePayload)
		case "/ajax/statuses/update":
			_ = r.ParseForm()
			gotVisible = r.Form.Get("visible")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": 1, "data": map[string]any{"idstr": "6001", "text_raw": "hi"}})
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": 1})
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	fac := weibopersonal.NewFactory(weibopersonal.WithHTTPClient(srv.Client()))
	drv, err := fac.NewDriver(ctx, provider.AccountConfig{
		AccountID: "wb-w2",
		Config: map[string]any{
			"cookie":                     "SUB=good_sub; XSRF-TOKEN=xsrf_1",
			"uid":                        "10001",
			"api_base_url":               srvURL,
			"sso_base_url":               srvURL,
			"im_base_url":                srvURL,
			"upload_base_url":            srvURL,
			"dm_poll_interval_seconds":   0,
			"keepalive_interval_seconds": 0,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	// 1. Single-state UploadMedia -> ResolveMediaRef clears ProviderMediaID.
	upRef, err := drv.(provider.MediaPort).UploadMedia(ctx, provider.UploadMediaRequest{
		Ref:  domain.MediaRef{InlineBytes: tinyPNGBytes, MimeType: "image/png", Filename: "a.png"},
		Meta: domain.BlobMeta{MimeType: "image/png", Filename: "a.png"},
	})
	if err != nil {
		t.Fatalf("UploadMedia failed: %v", err)
	}
	if err := upRef.Validate(); err != nil {
		t.Fatalf("UploadMedia ref must be single-state valid: %+v err=%v", upRef, err)
	}
	if upRef.ProviderMediaID != "pid-999" || upRef.RemoteURL != "" {
		t.Fatalf("expected ProviderMediaID only from UploadMedia, got %+v", upRef)
	}
	resolved, err := drv.(provider.MediaPort).ResolveMediaRef(ctx, upRef)
	if err != nil || resolved.ProviderMediaID != "" || !strings.Contains(resolved.RemoteURL, "pid-999") {
		t.Fatalf("ResolveMediaRef failed to promote single-state URL: %+v err=%v", resolved, err)
	}
	if err := resolved.Validate(); err != nil {
		t.Fatalf("resolved MediaRef invalid: %v", err)
	}

	// 2. DownloadMedia > 8 MiB works via FetchSafeURL (20 MiB cap).
	rc, meta, err := drv.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{RemoteURL: srvURL + "/large.bin"})
	if err != nil {
		t.Fatalf("DownloadMedia 9 MiB failed: %v", err)
	}
	var gotBytes int64
	buf := make([]byte, 64<<10)
	for {
		n, rerr := rc.Read(buf)
		gotBytes += int64(n)
		if rerr != nil {
			break
		}
	}
	_ = rc.Close()
	if gotBytes != int64(len(largePayload)) || meta.SizeBytes != int64(len(largePayload)) {
		t.Fatalf("expected %d bytes, got %d (meta=%+v)", len(largePayload), gotBytes, meta)
	}

	// 3. GetEntity(Conversation|Room) & ErrNotFound & ListEntities(SubjectSelf).
	conv, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.ConversationSubject("20002")})
	if err != nil || conv.Conversation == nil || conv.Conversation.UnreadCount != 3 {
		t.Fatalf("GetEntity(Conversation) = %+v err=%v", conv, err)
	}
	room, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.RoomSubject("group:80008")})
	if err != nil || room.Room == nil || room.Name != "Dev Group" {
		t.Fatalf("GetEntity(Room) = %+v err=%v", room, err)
	}
	if _, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.ConversationSubject("missing")}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing conversation, got %v", err)
	}
	selfList, err := drv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSelf})
	if err != nil || len(selfList.Entities) != 1 || selfList.Entities[0].Subject.Kind != domain.SubjectSelf {
		t.Fatalf("ListEntities(SubjectSelf) = %+v err=%v", selfList, err)
	}

	// 4. GetCollection via GetPost.
	col, err := drv.(provider.CollectionPort).GetCollection(ctx, domain.CollectionSubject("5001"))
	if err != nil || col.ItemID != "5001" || col.Text != "saved body" {
		t.Fatalf("GetCollection = %+v err=%v", col, err)
	}

	// 5. GetMetrics(SubjectUser).
	um, err := drv.(provider.InsightPort).GetMetrics(ctx, provider.GetMetricsRequest{Subject: domain.UserSubject("20002")})
	if err != nil || um.Counters["followers"] != 120 {
		t.Fatalf("GetMetrics(SubjectUser) = %+v err=%v", um, err)
	}

	// 6. RelationPort fixes: FriendRequest empty, AccountID/Platform set, Accept rejected, non-User rejected.
	fr, err := drv.(provider.RelationPort).ListRelations(ctx, provider.ListRelationsRequest{Kind: domain.RelationKindFriendRequest})
	if err != nil || len(fr.Edges) != 0 {
		t.Fatalf("expected empty FriendRequest edges, got %+v err=%v", fr, err)
	}
	fl, err := drv.(provider.RelationPort).ListRelations(ctx, provider.ListRelationsRequest{Kind: domain.RelationKindFollowing})
	if err != nil || len(fl.Edges) != 1 || fl.Edges[0].AccountID != "wb-w2" || fl.Edges[0].Platform != "weibo" {
		t.Fatalf("expected AccountID/Platform populated on RelationEdge, got %+v err=%v", fl, err)
	}
	if _, err := drv.(provider.RelationPort).ActRelation(ctx, provider.ActRelationRequest{Target: domain.UserSubject("20002"), Action: domain.RelationActionAccept}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected RelationActionAccept unsupported, got %v", err)
	}
	if _, err := drv.(provider.RelationPort).ActRelation(ctx, provider.ActRelationRequest{Target: domain.RoomSubject("group:80008"), Action: domain.RelationActionFollow}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected non-user target rejected in ActRelation, got %v", err)
	}

	// 7. PublishContent float64(1) weibo.visibility.
	if _, err := drv.(provider.ContentPort).PublishContent(ctx, provider.PublishContentRequest{
		Kind:   domain.ContentKindPost,
		Body:   "private post",
		Extras: domain.Extras{"weibo.visibility": float64(1)},
	}); err != nil || gotVisible != "1" {
		t.Fatalf("expected visible=1 from float64(1), got %q err=%v", gotVisible, err)
	}

	// 8. Invalid SubmitAuth rollback preserves session and doesn't preempt authMgr.
	ch, err := drv.(provider.AuthPort).StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodTicket})
	if err != nil {
		t.Fatal(err)
	}
	rejectAuth = true
	if _, err := drv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch.SessionID,
		Kind:      domain.AuthStepKindTicket,
		Secret:    "SUB=bad_sub",
	}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired on invalid SubmitAuth, got %v", err)
	}
	if h := drv.Health(ctx); h.SessionTier != domain.SessionTierAuthenticated {
		t.Fatalf("expected authenticated tier preserved after rollback, got %+v", h)
	}
	if gotCh, err := drv.(provider.AuthPort).GetAuth(ctx, ch.SessionID); err != nil || gotCh.Kind != domain.AuthStepKindTicket {
		t.Fatalf("expected authMgr challenge preserved, got %+v err=%v", gotCh, err)
	}
}

func TestWeiboReviewRemediation(t *testing.T) {
	ctx := context.Background()
	var gotReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ajax/profile/info":
			if strings.Contains(r.Header.Get("Cookie"), "SUB=err500") {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"ok":0,"msg":"server down"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":1,"data":{"user":{"idstr":"10001","screen_name":"Self"}}}`))
		case "/media.png":
			gotReferer = r.Header.Get("Referer")
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("wb-bytes"))
		case "/interface/upload.php":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"pic":{"pid":"pid-fn"}}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":1}`))
		}
	}))
	defer srv.Close()

	fac := weibopersonal.NewFactory(weibopersonal.WithHTTPClient(srv.Client()))
	drv500, err := fac.NewDriver(ctx, provider.AccountConfig{
		AccountID: "wb-500",
		Config: map[string]any{
			"cookie":                     "SUB=err500",
			"api_base_url":               srv.URL,
			"dm_poll_interval_seconds":   0,
			"keepalive_interval_seconds": 0,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv500.Start(ctx); !errors.Is(err, domain.ErrUpstreamTemporary) {
		t.Fatalf("expected ErrUpstreamTemporary on Start 500, got %v", err)
	}
	if h := drv500.Health(ctx); h.Status != domain.AccountStatusStopped {
		t.Fatalf("expected stopped status after Start 500, got %+v", h)
	}

	drv, err := fac.NewDriver(ctx, provider.AccountConfig{
		AccountID: "wb-rem",
		Config: map[string]any{
			"cookie":                     "SUB=ok; XSRF-TOKEN=x1",
			"uid":                        "10001",
			"api_base_url":               srv.URL,
			"upload_base_url":            srv.URL,
			"dm_poll_interval_seconds":   0,
			"keepalive_interval_seconds": 0,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	media := drv.(provider.MediaPort)
	rc, _, err := media.DownloadMedia(ctx, domain.MediaRef{RemoteURL: srv.URL + "/media.png"})
	if err != nil {
		t.Fatalf("DownloadMedia failed: %v", err)
	}
	_ = rc.Close()
	if gotReferer != srv.URL+"/" {
		t.Fatalf("expected Referer %q on DownloadMedia, got %q", srv.URL+"/", gotReferer)
	}

	// Oversized InlineBytes rejected with ErrPayloadTooLarge.
	oversized := make([]byte, (20<<20)+1)
	if _, err := media.UploadMedia(ctx, provider.UploadMediaRequest{
		Ref: domain.MediaRef{InlineBytes: oversized, Filename: "big.png", MimeType: "image/png"},
	}); !errors.Is(err, domain.ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge for oversized InlineBytes, got %v", err)
	}

	// Fallback filename from req.Ref when req.Meta.Filename is empty.
	up, err := media.UploadMedia(ctx, provider.UploadMediaRequest{
		Ref: domain.MediaRef{InlineBytes: tinyPNGBytes, Filename: "from-ref.png", MimeType: "image/png"},
	})
	if err != nil {
		t.Fatalf("UploadMedia failed: %v", err)
	}
	if up.Filename != "from-ref.png" {
		t.Fatalf("expected Filename=from-ref.png, got %q", up.Filename)
	}
}
