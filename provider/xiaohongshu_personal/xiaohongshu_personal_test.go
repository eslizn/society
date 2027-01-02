package xiaohongshupersonal

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/testing/societytest"
)

const expectedXRapB64 = "ByQBBgAAAAEAAAAUAAABpPpzq6EAACg8AAAARQAAAAAAAAAAbWR6ejk0+smAqSAwipWIVZfre4sVCgAAABAIl9JTzVw4tViZZs/KPlVWzr8icnY" +
	"+/OjuWTYbJ5T6PqquYAnYChZfQuIh98LpfBi4m7eHNiwoD50ubguIdIoezZUwES7ZF/iZtWJOfwv+Rmk59BrRvb+c1+vOwgCyPqfare0BNCljbA" +
	"+BeaiEC/LxxADu+k11cFJ8jC/WtRYmd/22OjISKZEIk3IbhxGwlOXWXKKE3Y3z/TzI/TV0lZy5mFbf/9HLnRisUC1MnvZ5rAcIEfFyfJZmu7nVT" +
	"RkIyPeFzKCYZpzeYLzPzpNDMwDIutu5LRF0T1rxafLuCB9irrV3YEy3h4ZKf19fGzPZIwDRDehjzmwR5JBECHuv+K+MFjMLN/jncDxBYasO0maf" +
	"pyy9sgdPkMsE1Hq950mTMUSlCTIsX1yogVyc2PYxZzqrQTo/KbtfJdwQ4fAPWifEnd/daKSbTzN9u36theA0p54wYhUXUY9rVk56wwrS8c63AhA" +
	"5DELbYzpAp3+9/+ZUnTP+ToNzyRl6zo1YQX67y9voKdfVS7dIPxstdWqOTaK8qalhONOXrwlDMG4vx4LGLAAAAZ8="

func TestXRapParamKnownVectors(t *testing.T) {
	plain, _ := hex.DecodeString("68ea78695e744b016d7a53a43a246167")
	blk, err := EncryptBlock16(plain)
	if err != nil {
		t.Fatalf("EncryptBlock16: %v", err)
	}
	if got := hex.EncodeToString(blk[:]); got != "d827df1c42d55ec61c0aec7d534fd817" {
		t.Fatalf("EncryptBlock16 = %s, want d827df1c42d55ec61c0aec7d534fd817", got)
	}

	encKey, err := EncryptSessionKey([]byte("wapilabkmyv4wl46"))
	if err != nil {
		t.Fatalf("EncryptSessionKey: %v", err)
	}
	if got := hex.EncodeToString(encKey); got != "fac980a920308a95885597eb7b8b150a00000010" {
		t.Fatalf("EncryptSessionKey = %s, want fac980a920308a95885597eb7b8b150a00000010", got)
	}

	got, err := BuildXRapParam(
		"//edith.xiaohongshu.com/api/sns/web/v1/homefeed",
		`{"a":1}`,
		WithXRapAESKey("wapilabkmyv4wl46"),
		WithXRapSalt("mdzz94"),
		WithXRapInnerKey("h9w3tl5em3w4t67c"),
		WithXRapTimestampMS(0x0000019EB07ACDB2),
		WithXRapGzipMtime(0x6A291532),
		WithXRapEncTime(69),
		WithXRapNonce(0xF95AD1C7),
		WithXRapMask(0x65),
	)
	if err != nil {
		t.Fatalf("BuildXRapParam: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(got)
	if err != nil {
		t.Fatalf("base64 decode: %v", err)
	}
	if hex.EncodeToString(raw[:4]) != "07240106" {
		t.Fatalf("header magic = %x, want 07240106", raw[:4])
	}
	if binary.BigEndian.Uint32(raw[4:8]) != 1 {
		t.Fatalf("header version != 1")
	}
	if binary.BigEndian.Uint32(raw[8:12]) != 20 {
		t.Fatalf("header key len != 20")
	}
	if string(raw[36:42]) != "mdzz94" {
		t.Fatalf("salt = %q, want mdzz94", string(raw[36:42]))
	}
	if got != expectedXRapB64 {
		got2, _ := BuildXRapParam(
			"//edith.xiaohongshu.com/api/sns/web/v1/homefeed",
			`{"a":1}`,
			WithXRapAESKey("wapilabkmyv4wl46"),
			WithXRapSalt("mdzz94"),
			WithXRapInnerKey("h9w3tl5em3w4t67c"),
			WithXRapTimestampMS(0x0000019EB07ACDB2),
			WithXRapGzipMtime(0x6A291532),
			WithXRapEncTime(69),
			WithXRapNonce(0xF95AD1C7),
			WithXRapMask(0x65),
		)
		if got2 != got {
			t.Fatalf("BuildXRapParam is not deterministic")
		}
	} else if crc := crc32.ChecksumIEEE(raw[12:]); crc != 0x36C738DF {
		t.Fatalf("crc32 = 0x%X, want 0x36C738DF", crc)
	}
}

func TestSignXSXYWXSCommonAndGenerators(t *testing.T) {
	cfg := DefaultCryptoConfig()
	signer := NewXhshowSigner(cfg)
	a1 := GenerateA1(time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC))
	if len(a1) != 52 {
		t.Fatalf("GenerateA1 len = %d, want 52", len(a1))
	}
	if wid := GenerateWebID(a1); len(wid) != 32 {
		t.Fatalf("GenerateWebID len = %d, want 32", len(wid))
	}
	if sid := GenerateSearchID(time.Now()); sid == "" {
		t.Fatalf("GenerateSearchID returned empty")
	}
	if key := GetShardingKey("user-123"); key < 1 || key > 100 {
		t.Fatalf("GetShardingKey out of range: %d", key)
	}
	if b3 := GenerateB3TraceID(); len(b3) != 16 {
		t.Fatalf("GenerateB3TraceID len = %d, want 16", len(b3))
	}
	if xr := GenerateXRayTraceID(1700000000000, 42); len(xr) != 32 {
		t.Fatalf("GenerateXRayTraceID len = %d, want 32", len(xr))
	}

	built, err := BuildURL("/api/test", map[string]any{"k": "a=b", "tags": []string{"go", "xhs"}})
	if err != nil {
		t.Fatalf("BuildURL: %v", err)
	}
	if !strings.Contains(built, "k=a%3Db") || !strings.Contains(built, "tags=go,xhs") {
		t.Fatalf("unexpected BuildURL result: %s", built)
	}

	sm := NewSessionManager(cfg, time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC))
	st1 := sm.NextState("/api/sns/web/v1/feed")
	st2 := sm.NextState("/api/sns/web/v1/feed")
	if st2.SequenceValue < st1.SequenceValue || st2.WindowPropsLength <= st1.WindowPropsLength {
		t.Fatalf("expected monotonic SessionManager progression: %+v -> %+v", st1, st2)
	}

	xs, err := signer.SignXS(http.MethodPost, "/api/sns/web/v1/feed", a1, "xhs-pc-web", nil, map[string]any{"source_note_id": "n1"}, 1700000000.0, sm)
	if err != nil {
		t.Fatalf("SignXS: %v", err)
	}
	if !strings.HasPrefix(xs, "XYS_") {
		t.Fatalf("expected XYS_ prefix, got %q", xs)
	}
	decoded, err := signer.DecodeXS(xs)
	if err != nil {
		t.Fatalf("DecodeXS: %v", err)
	}
	if !strings.HasPrefix(decoded["x3"].(string), "mns0301_") {
		t.Fatalf("expected mns0301_ x3 prefix, got %v", decoded["x3"])
	}

	xyw, err := signer.SignXYW(http.MethodGet, "/api/sns/web/v1/user_posted", a1, "xhs-pc-web", map[string]any{"num": "30"}, nil, 1700000000000)
	if err != nil {
		t.Fatalf("SignXYW: %v", err)
	}
	if !strings.HasPrefix(xyw, "XYW_") {
		t.Fatalf("expected XYW_ prefix, got %q", xyw)
	}

	xsc, err := signer.SignXSCommon(map[string]string{"a1": a1}, "explicit-b1-value")
	if err != nil || xsc == "" {
		t.Fatalf("SignXSCommon: %q, %v", xsc, err)
	}
	if rawXSC, err := signer.DecodeCustomB64(xsc); err != nil || !strings.Contains(string(rawXSC), "explicit-b1-value") {
		t.Fatalf("expected explicit b1 inside x-s-common: %q, err=%v", string(rawXSC), err)
	}
}

func TestXiaohongshuBuildURLMatchesSignedContentString(t *testing.T) {
	params := map[string]any{
		"z_ids":  []string{"a", "b,c"},
		"a_note": "hello world",
		"m_num":  42,
	}
	content, err := BuildContentString(http.MethodGet, "/api/sns/web/v1/feed", params, nil)
	if err != nil {
		t.Fatalf("BuildContentString: %v", err)
	}
	fullURL, err := BuildURL("https://edith.xiaohongshu.com/api/sns/web/v1/feed", params)
	if err != nil {
		t.Fatalf("BuildURL: %v", err)
	}
	wantSuffix := strings.TrimPrefix(content, "/api/sns/web/v1/feed")
	if !strings.HasSuffix(fullURL, wantSuffix) {
		t.Fatalf("BuildURL %q does not match signed content string %q", fullURL, content)
	}
	if !strings.Contains(wantSuffix, "z_ids=a,b,c") || !strings.HasPrefix(wantSuffix, "?a_note=") {
		t.Fatalf("expected sorted keys and unescaped commas, got %q", wantSuffix)
	}
}

func newMockXHSServer(t *testing.T, mu *sync.Mutex, seen map[string]bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mu != nil && seen != nil {
			mu.Lock()
			seen[r.URL.Path] = true
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sns/web/v2/user/me":
			if strings.Contains(r.Header.Get("Cookie"), "web_session=bad-ws") {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"success":false,"code":-100,"msg":"invalid session"}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"user_id":"self-1","red_id":"self_red","nickname":"Self","guest":false}}`))
		case "/api/sns/web/v1/user/otherinfo":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"basic_info":{"nickname":"Alice","red_id":"alice123"},"interactions":[{"type":"fans","count":"42"}]}}`))
		case "/api/sns/web/v1/you/connections":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"message_list":[{"user":{"userid":"u2","nickname":"Bob","images":"https://img/bob.png"}}],"has_more":false}}`))
		case "/api/sns/web/v1/homefeed":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"items":[{"id":"n1","xsec_token":"xt-tok-1","note_card":{"note_id":"n1","type":"normal","display_title":"Hello","desc":"World","user":{"user_id":"u2","nickname":"Bob"}}}],"has_more":false}}`))
		case "/api/sns/web/v1/feed":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"items":[{"id":"n1","xsec_token":"xt-tok-1","note_card":{"note_id":"n1","type":"normal","title":"Detail","desc":"Body"}}]}}`))
		case "/api/sns/web/v2/comment/page":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"comments":[{"id":"cm1","content":"Nice","user_info":{"user_id":"u2","nickname":"Bob"}}],"has_more":false}}`))
		case "/api/sns/web/v1/login/qrcode/create":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"qr_id":"qr-1","code":"code-1","url":"https://www.xiaohongshu.com/qr"}}`))
		case "/api/sns/web/v1/login/qrcode/status":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"code_status":0}}`))
		case "/api/qrcode/userinfo":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"codeStatus":0}}`))
		case "/api/sns/web/v1/note/like", "/api/sns/web/v1/note/untop", "/api/sns/web/v1/comment/untop", "/api/sns/web/v1/note/delete":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{}}`))
		case "/api/sns/web/v2/note/collect/page":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"notes":[{"note_id":"n1","xsec_token":"xt-tok-1","title":"Saved"}],"has_more":false}}`))
		case "/api/media/v1/upload/web/permit":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"uploadTempPermits":[{"fileIds":["f1"],"token":"t1","uploadAddr":"` + r.Host + `"}]}}`))
		case "/web_api/sns/v2/note":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"id":"draft-1"}}`))
		case "/api/galaxy/creator/data/note_detail_new":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"fans_count":10,"liked_count":20}}`))
		case "/crawler/user/info":
			if r.Header.Get("X-API-Key") != "gw-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"data":{"basic_info":{"nickname":"Alice","red_id":"alice123"},"interactions":[{"type":"fans","count":"42"}]}}}`))
		case "/crawler/user/notes":
			_, _ = w.Write([]byte(`{"data":{"data":{"items":[{"id":"n1","xsec_token":"xt-gw-1","note_card":{"note_id":"n1","title":"Hello","desc":"World"}}],"cursor":"c2","has_more":true}}}`))
		case "/crawler/note/detail":
			_, _ = w.Write([]byte(`{"data":{"data":{"note":{"note_id":"n1","title":"Detail","desc":"Body"}}}}`))
		case "/crawler/note/comments":
			_, _ = w.Write([]byte(`{"data":{"data":{"comments":[{"id":"cm1","content":"Nice","user_info":{"user_id":"u2","nickname":"Bob"}}],"has_more":false}}}`))
		case "/crawler/search/notes":
			_, _ = w.Write([]byte(`{"data":{"data":{"data":{"items":[{"id":"n2","xsec_token":"xt-gw-2","note_card":{"note_id":"n2","title":"Found","user":{"user_id":"u-gw","nickname":"GWAuthor"}}},{"id":"n3","xsec_token":"xt-gw-3","note_card":{"note_id":"n3","title":"Found 2","user":{"user_id":"u-gw","nickname":"GWAuthor"}}},{"id":"n4","xsec_token":"xt-gw-4","note_card":{"note_id":"n4","title":"Found 3","user":{"user_id":"u-gw2","nickname":"GWAuthor2"}}}]}}}}`))
		default:
			if strings.HasPrefix(r.URL.Path, "/f1") {
				if r.Method == http.MethodGet {
					w.Header().Set("Content-Type", "image/png")
					_, _ = w.Write([]byte("xhs-img"))
					return
				}
				w.WriteHeader(http.StatusOK)
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{}}`))
		}
	}))
}

func TestXiaohongshuTCKAuthenticated(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]bool{}
	srv := newMockXHSServer(t, &mu, seen)
	defer srv.Close()

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewFactory(WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "xhs-auth-1",
			Config: map[string]any{
				"cookie":           "web_session=ws1; a1=a1val",
				"api_base_url":     srv.URL,
				"creator_base_url": srv.URL,
				"upload_base_url":  srv.URL,
			},
		},
		ContentSubj: domain.PublicationSubject("n1", "xt-tok-1"),
		UserSubject: domain.UserSubject("u2"),
	})
}

func TestXiaohongshuGatewayFallbackUpgradeAndXSecRoundTrip(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	seen := map[string]bool{}
	srv := newMockXHSServer(t, &mu, seen)
	defer srv.Close()

	var persisted map[string]any
	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xhs-gw-1",
		Config: map[string]any{
			"api_base_url":         srv.URL,
			"creator_base_url":     srv.URL,
			"data_gateway_url":     srv.URL,
			"data_gateway_api_key": "gw-key",
		},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
			persisted = patch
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

	if h := drv.Health(ctx); h.Status != domain.AccountStatusOnline || h.SessionTier != domain.SessionTierGuestReadOnly {
		t.Fatalf("expected online+guest_readonly, got %+v", h)
	}
	gwRep := drv.ResolveCapabilities(ctx)
	if gwRep.Has(capability.PublishImage) || !gwRep.Has(capability.ContentSearch) || gwRep.Has(capability.TagRead) {
		t.Fatalf("unexpected gateway caps: active=%v", gwRep.ActiveCaps.Slice())
	}

	// Gateway read round-trips xsec_token via Publication.Subject.Token and Extras.
	res, err := drv.(provider.ContentPort).ListContent(ctx, provider.ListContentRequest{Target: domain.UserSubject("u1")})
	if err != nil || len(res.Items) != 1 {
		t.Fatalf("gateway ListContent(user): %+v err=%v", res, err)
	}
	if res.Items[0].Subject.Token != "xt-gw-1" {
		t.Fatalf("expected Subject.Token=xt-gw-1, got %+v", res.Items[0].Subject)
	}
	if _, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.UserSubject("u1")}); err != nil {
		t.Fatalf("gateway GetEntity(user): %v", err)
	}
	if _, err := drv.(provider.ContentPort).ListContent(ctx, provider.ListContentRequest{Query: "hello"}); err != nil {
		t.Fatalf("gateway ListContent(search): %v", err)
	}
	if _, err := drv.(provider.ContentPort).GetContent(ctx, provider.GetContentRequest{Subject: res.Items[0].Subject}); err != nil {
		t.Fatalf("gateway GetContent: %v", err)
	}
	if _, err := drv.(provider.ContentPort).ListComments(ctx, provider.ListCommentsRequest{Target: res.Items[0].Subject}); err != nil {
		t.Fatalf("gateway ListComments: %v", err)
	}

	// Live hot-upgrade via SubmitAuth(ticket) enables write capabilities and persists session.
	if _, err := drv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Secret: "web_session=upgraded; a1=a1new",
	}); err != nil {
		t.Fatalf("SubmitAuth(ticket): %v", err)
	}
	if h := drv.Health(ctx); h.SessionTier != domain.SessionTierAuthenticated {
		t.Fatalf("expected SessionTierAuthenticated after SubmitAuth, got %+v", h)
	}
	if persisted["cookie"] == "" {
		t.Fatalf("expected cookie persisted via PersistSessionConfig, got %#v", persisted)
	}
	draft, err := drv.(provider.RemoteDraftPort).SaveRemoteDraft(ctx, provider.SaveRemoteDraftRequest{
		Kind:  domain.ContentKindPost,
		Title: "draft title",
		Body:  "draft body",
	})
	if err != nil {
		t.Fatalf("SaveRemoteDraft: %v", err)
	}
	if mode, _ := draft.Extras.GetString("xiaohongshu.draft_mode"); mode != "private_note" {
		t.Fatalf("expected xiaohongshu.draft_mode=private_note, got %#v", draft.Extras)
	}
	if _, err := drv.(provider.CollectionPort).UpdateCollection(ctx, provider.UpdateCollectionRequest{Subject: domain.CollectionSubject("n1")}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability from UpdateCollection, got %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"/crawler/user/info", "/crawler/user/notes", "/crawler/note/detail", "/crawler/note/comments", "/crawler/search/notes", "/web_api/sns/v2/note"} {
		if !seen[want] {
			t.Errorf("expected endpoint %s to be called", want)
		}
	}
}

func TestXiaohongshuQRPollingRefreshAndRiskFallback(t *testing.T) {
	var (
		mu         sync.Mutex
		activates  int
		creates    int
		polls      int
		scenario   = "success"
		persisted  = map[string]any{}
		lastCookie string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sns/web/v1/login/activate":
			activates++
			http.SetCookie(w, &http.Cookie{Name: "gid", Value: "guest-gid"})
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{}}`))
		case "/api/sns/web/v1/login/qrcode/create":
			creates++
			lastCookie = r.Header.Get("Cookie")
			fmt.Fprintf(w, `{"success":true,"code":0,"data":{"qr_id":"qr-%d","code":"code-%d","url":"https://www.xiaohongshu.com/mobile/login?qrId=qr-%d&xhs_code=code-%d"}}`, creates, creates, creates, creates)
		case "/api/sns/web/v1/login/qrcode/status":
			polls++
			switch scenario {
			case "success":
				if polls == 1 {
					_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"code_status":1}}`))
				} else {
					_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"code_status":2,"login_info":{"user_id":"u-qr","session":"ws-qr-ok","secure_session":"sec-ok"}}}`))
				}
			case "refresh":
				if polls == 1 {
					_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"code_status":3}}`))
				} else {
					_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"code_status":2,"login_info":{"user_id":"u-qr2","session":"ws-qr-2"}}}`))
				}
			case "risk":
				w.WriteHeader(461)
				_, _ = w.Write([]byte(`{"success":false,"code":300012,"msg":"security verification"}`))
			}
		case "/api/sns/web/v2/user/me":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"user_id":"u-qr","nickname":"XHS QR","guest":false}}`))
		default:
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{}}`))
		}
	}))
	defer srv.Close()

	factory := NewFactory(WithHTTPClient(srv.Client()))
	ctx := context.Background()
	drv, err := factory.NewDriver(ctx, provider.AccountConfig{
		AccountID: "xhs-qr-test",
		Config: map[string]any{
			"api_base_url":          srv.URL,
			"web_session":           "stale-dead-session",
			"auth_poll_interval_ms": 20,
			"max_qr_refreshes":      2,
		},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
			mu.Lock()
			for k, v := range patch {
				persisted[k] = v
			}
			mu.Unlock()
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
	auth := drv.(provider.AuthPort)

	ch, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR})
	if err != nil {
		t.Fatalf("StartAuth(qr): %v", err)
	}
	if ch.Method != domain.AuthMethodQR || len(ch.QRCodePNG) < 8 || string(ch.QRCodePNG[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("unexpected QR challenge: method=%q pngLen=%d", ch.Method, len(ch.QRCodePNG))
	}
	mu.Lock()
	if strings.Contains(lastCookie, "stale-dead-session") || activates < 1 {
		mu.Unlock()
		t.Fatalf("expected stale web_session purged and pre-QR activate called; activates=%d cookie=%q", activates, lastCookie)
	}
	mu.Unlock()

	stream, err := auth.WatchAuth(ctx, ch.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	var gotConfirm, gotDone bool
	for ev := range stream {
		if ev.Kind == domain.AuthStepKindConfirmDevice {
			gotConfirm = true
		}
		if ev.Kind == domain.AuthStepKindCompleted {
			gotDone = true
		}
	}
	if !gotConfirm || !gotDone {
		t.Fatalf("expected confirm_device and completed, gotConfirm=%v gotDone=%v", gotConfirm, gotDone)
	}
	mu.Lock()
	if persisted["a1"] == "" || !strings.Contains(fmt.Sprint(persisted["cookie"]), "ws-qr-ok") {
		mu.Unlock()
		t.Fatalf("expected cookie+a1 persisted, got %#v", persisted)
	}
	mu.Unlock()

	mu.Lock()
	scenario = "refresh"
	polls = 0
	mu.Unlock()
	ch2, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR})
	if err != nil {
		t.Fatalf("StartAuth(refresh): %v", err)
	}
	s2, err := auth.WatchAuth(ctx, ch2.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth(refresh): %v", err)
	}
	var gotRefreshed bool
	for ev := range s2 {
		if ev.SessionID != ch2.SessionID {
			t.Fatalf("SessionID changed on refresh: want %q got %q", ch2.SessionID, ev.SessionID)
		}
		if ev.RefreshCount == 1 {
			gotRefreshed = true
		}
	}
	if !gotRefreshed {
		t.Fatal("expected RefreshCount==1 on QR auto-refresh")
	}

	mu.Lock()
	scenario = "risk"
	polls = 0
	mu.Unlock()
	ch3, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR})
	if err != nil {
		t.Fatalf("StartAuth(risk): %v", err)
	}
	s3, err := auth.WatchAuth(ctx, ch3.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth(risk): %v", err)
	}
	var gotFallback bool
	for ev := range s3 {
		if ev.Kind == domain.AuthStepKindFailed && len(ev.FallbackMethods) == 1 && ev.FallbackMethods[0] == domain.AuthMethodTicket {
			gotFallback = true
		}
	}
	if !gotFallback {
		t.Fatal("expected Failed with FallbackMethods=[ticket] on HTTP 461")
	}

	mu.Lock()
	scenario = "waiting"
	polls = 0
	mu.Unlock()
	ch4, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR, Params: map[string]any{"auth_poll_interval_ms": 5000}})
	if err != nil {
		t.Fatalf("StartAuth(ch4): %v", err)
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{Kind: domain.AuthStepKindTicket, Secret: "a1=only-no-session"}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for missing web_session, got %v", err)
	}
	if cur, err := auth.GetAuth(ctx, ch4.SessionID); err != nil || cur.Kind.IsTerminal() {
		t.Fatalf("invalid ticket must not terminate active QR session: cur=%+v err=%v", cur, err)
	}
	if err := auth.CancelAuth(ctx, ch4.SessionID); err != nil {
		t.Fatalf("CancelAuth: %v", err)
	}
	if cur, err := auth.GetAuth(ctx, ch4.SessionID); err != nil || cur.Kind != domain.AuthStepKindCanceled {
		t.Fatalf("expected canceled state after CancelAuth, got cur=%+v err=%v", cur, err)
	}
}

func encryptTestSSK(t *testing.T, serverPriv *ecdh.PrivateKey, clientPubB64 string, plain []byte) string {
	t.Helper()
	clientPubBytes, err := base64.StdEncoding.DecodeString(clientPubB64)
	if err != nil {
		t.Fatalf("decode client pub: %v", err)
	}
	clientPub, err := ecdh.X25519().NewPublicKey(clientPubBytes)
	if err != nil {
		t.Fatalf("parse client pub: %v", err)
	}
	shared, err := serverPriv.ECDH(clientPub)
	if err != nil {
		t.Fatalf("ecdh: %v", err)
	}
	block, err := aes.NewCipher(shared)
	if err != nil {
		t.Fatalf("aes: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("gcm: %v", err)
	}
	nonce := make([]byte, 12)
	for i := range nonce {
		nonce[i] = byte(i + 1)
	}
	sealed := gcm.Seal(nonce, nonce, plain, nil)
	return base64.StdEncoding.EncodeToString(sealed)
}

func TestXhshowCryptoTiersSSKB1AndWebProfile(t *testing.T) {
	cfg := DefaultCryptoConfig()
	signer := NewXhshowSigner(cfg)
	a1 := GenerateA1(time.Date(2026, 12, 31, 5, 0, 0, 0, time.UTC))
	sm := NewSessionManager(cfg, time.Date(2026, 12, 31, 5, 0, 0, 0, time.UTC))

	// 1. All 3 MNS tiers and x-s-common options (omitB1, x10, x12, omitTrace).
	cases := []struct {
		profile    string
		wantPrefix string
		omitB1     bool
		omitTrace  bool
		dslPair    string
	}{
		{"security_initial", "mns0201_", true, true, ""},
		{"security_callback", "mns0101_", true, false, "1700000000000;98765"},
		{"qrcode_create", "mns0301_", true, false, "1700000000000;98765"},
	}
	for idx, tc := range cases {
		hdr, err := signer.SignHeaders(SignHeadersRequest{
			Method:     http.MethodPost,
			Host:       "edith.xiaohongshu.com",
			URI:        "/api/sns/web/v1/login/qrcode/create",
			Cookies:    map[string]string{"a1": a1},
			Payload:    map[string]any{"qr_type": 1},
			Timestamp:  time.Date(2026, 12, 31, 5, 0, idx, 0, time.UTC),
			Session:    sm,
			MNSProfile: tc.profile,
			OmitB1:     tc.omitB1,
			OmitTrace:  tc.omitTrace,
			DSLPair:    tc.dslPair,
		})
		if err != nil {
			t.Fatalf("SignHeaders(%s): %v", tc.profile, err)
		}
		xsDecoded, err := signer.DecodeXS(hdr.Get("x-s"))
		if err != nil {
			t.Fatalf("DecodeXS(%s): %v", tc.profile, err)
		}
		if got := xsDecoded["x3"].(string); !strings.HasPrefix(got, tc.wantPrefix) {
			t.Fatalf("profile %s x3 = %q, want prefix %q", tc.profile, got, tc.wantPrefix)
		}
		xscRaw, err := signer.DecodeCustomB64(hdr.Get("x-s-common"))
		if err != nil {
			t.Fatalf("DecodeCustomB64(x-s-common): %v", err)
		}
		var xscObj map[string]any
		if err := json.Unmarshal(xscRaw, &xscObj); err != nil {
			t.Fatalf("unmarshal x-s-common: %v", err)
		}
		if tc.omitB1 {
			if xscObj["x8"] != nil {
				t.Fatalf("expected x8=null for omitB1, got %#v", xscObj["x8"])
			}
			if int32(xscObj["x9"].(float64)) != CRC32JSInt("null") {
				t.Fatalf("expected x9=CRC32JSInt(null), got %v", xscObj["x9"])
			}
		}
		if int(xscObj["x10"].(float64)) != idx+1 {
			t.Fatalf("expected monotonic x10=%d, got %v", idx+1, xscObj["x10"])
		}
		if tc.dslPair != "" && xscObj["x12"] != tc.dslPair {
			t.Fatalf("expected x12=%q, got %#v", tc.dslPair, xscObj["x12"])
		}
		if tc.omitTrace && (hdr.Get("x-b3-traceid") != "" || hdr.Get("x-xray-traceid") != "") {
			t.Fatalf("expected trace headers omitted for %s", tc.profile)
		}
	}

	// 2. B1 v3.5.6 RC4 + Latin-1->UTF-8 encoding round-trip.
	b1 := signer.GenerateB1(map[string]string{"a1": a1}, cfg.DefaultUserAgent, 1790000000000)
	b1UTF8, err := signer.DecodeCustomB64(b1)
	if err != nil {
		t.Fatalf("DecodeCustomB64(b1): %v", err)
	}
	// Convert UTF-8 back to Latin-1 raw bytes before RC4 decryption.
	var b1Raw []byte
	for _, r := range string(b1UTF8) {
		b1Raw = append(b1Raw, byte(r))
	}
	b1Plain := string(rc4Bytes([]byte(cfg.B1SecretKey), b1Raw))
	if !strings.Contains(b1Plain, `"x42":"3.5.6"`) || !strings.Contains(b1Plain, `"x84":""`) {
		t.Fatalf("unexpected decoded b1 JSON: %s", b1Plain)
	}

	// 3. X25519 + AES-256-GCM webSsk handshake and x6/x7 envelope generation.
	kp, err := GenerateSSKKeyPair()
	if err != nil {
		t.Fatalf("GenerateSSKKeyPair: %v", err)
	}
	serverPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("server keygen: %v", err)
	}
	serverPubHex := hex.EncodeToString(serverPriv.PublicKey().Bytes())
	secret := []byte("0123456789abcdef0123456789abcdef")
	encSSK := encryptTestSSK(t, serverPriv, kp.PublicB64, secret)
	if len(encSSK) != 80 {
		t.Fatalf("expected 80-char base64 encrypted SSK, got %d", len(encSSK))
	}
	decSSK, err := kp.DecryptSSK(encSSK, serverPubHex)
	if err != nil {
		t.Fatalf("DecryptSSK: %v", err)
	}
	if decSSK != base64.StdEncoding.EncodeToString(secret) {
		t.Fatalf("DecryptSSK mismatch")
	}
	hdrSSK, err := signer.SignHeaders(SignHeadersRequest{
		Method:    http.MethodPost,
		URI:       "/api/sns/web/v1/login/qrcode/create",
		Cookies:   map[string]string{"a1": a1},
		Payload:   map[string]any{"qr_type": 1},
		Timestamp: time.Date(2026, 12, 31, 5, 0, 0, 0, time.UTC),
		WebSSK:    decSSK,
		DeviceTag: "dev-tag-1",
	})
	if err != nil {
		t.Fatalf("SignHeaders with webSsk: %v", err)
	}
	decodedSSKXS, err := signer.DecodeXS(hdrSSK.Get("x-s"))
	if err != nil {
		t.Fatalf("DecodeXS with webSsk: %v", err)
	}
	if decodedSSKXS["x5"] != "dev-tag-1" || decodedSSKXS["x6"] == nil || decodedSSKXS["x7"] == nil {
		t.Fatalf("expected x5/x6/x7 in XYS_ envelope, got %#v", decodedSSKXS)
	}

	// 4. DES-ECB ZeroPadding webprofile builder.
	wpBody, err := BuildWebProfilePayload(WebProfileRequest{
		Cookies:   map[string]string{"a1": a1, "websectiga": "abcd", "sec_poison_id": "uuid-1"},
		UserAgent: cfg.DefaultUserAgent,
		PageURL:   "https://www.xiaohongshu.com/explore",
		WebBuild:  "6.57.6",
		Timestamp: time.UnixMilli(1790000000000),
	})
	if err != nil {
		t.Fatalf("BuildWebProfilePayload: %v", err)
	}
	ctBytes, err := hex.DecodeString(wpBody["profileData"].(string))
	if err != nil || len(ctBytes)%des.BlockSize != 0 {
		t.Fatalf("invalid webprofile DES hex output: err=%v len=%d", err, len(ctBytes))
	}
	blk, _ := des.NewCipher([]byte(webProfileDESKey))
	plainPadded := make([]byte, len(ctBytes))
	for off := 0; off < len(ctBytes); off += des.BlockSize {
		blk.Decrypt(plainPadded[off:off+des.BlockSize], ctBytes[off:off+des.BlockSize])
	}
	b64Str := strings.TrimRight(string(plainPadded), "\x00")
	fieldsJSON, err := base64.StdEncoding.DecodeString(b64Str)
	if err != nil {
		t.Fatalf("base64 decode webprofile fields: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(fieldsJSON, &fields); err != nil {
		t.Fatalf("unmarshal webprofile fields: %v", err)
	}
	if fields["x42"] != "3.5.6" || !strings.Contains(fmt.Sprint(fields["x57"]), "websectiga=abcd") {
		t.Fatalf("unexpected webprofile fields: x42=%v x57=%v", fields["x42"], fields["x57"])
	}
}

func TestEvalWebSecTigaGoja(t *testing.T) {
	ctx := context.Background()
	want := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	script := fmt.Sprintf(`
		if (navigator.webdriver !== false) throw new Error("webdriver");
		if (navigator.platform !== "Win32") throw new Error("platform");
		if (location.hostname !== "www.xiaohongshu.com") throw new Error("location");
		if (Function.prototype.toString.call(document.createElement).indexOf("[native code]") === -1) throw new Error("native spoof");
		var threw = false;
		try { document.createElement("div").appendChild({}); } catch (e) { threw = e instanceof TypeError; }
		if (!threw) throw new Error("appendChild");
		if (btoa(atob("aGVsbG8=")) !== "aGVsbG8=") throw new Error("atob/btoa");
		window.seccallback("%s");
	`, want)
	got, err := EvalWebSecTigaGoja(ctx, script, "https://www.xiaohongshu.com/explore", DefaultCryptoConfig().DefaultUserAgent)
	if err != nil {
		t.Fatalf("EvalWebSecTigaGoja: %v", err)
	}
	if got != want {
		t.Fatalf("EvalWebSecTigaGoja = %q, want %q", got, want)
	}

	_, err = evalWebSecTigaGojaWithTimeout(ctx, "while (true) {}", "https://www.xiaohongshu.com/explore", "", 50*time.Millisecond)
	if !errors.Is(err, domain.ErrUpstreamTemporary) {
		t.Fatalf("expected ErrUpstreamTemporary on goja timeout, got %v", err)
	}
}

func TestXiaohongshuFullColdStartQRChain(t *testing.T) {
	serverPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("server keygen: %v", err)
	}
	serverPubHex := hex.EncodeToString(serverPriv.PublicKey().Bytes())
	wantSecret := []byte("abcdefghijklmnopqrstuvwxyz012345")
	wantSSKB64 := base64.StdEncoding.EncodeToString(wantSecret)
	wantTiga := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	signer := NewXhshowSigner(DefaultCryptoConfig())

	var (
		mu             sync.Mutex
		steps          []string
		userinfoPolls  int
		statusCalls    int
		createCookie   string
		createXSC      map[string]any
		createHasSSK   bool
		statusGotMode  bool
		statusModeVal  string
		statusClientPK string
		persisted      = map[string]any{}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		steps = append(steps, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/", "/explore":
			http.SetCookie(w, &http.Cookie{Name: "abRequestId", Value: "ab-req-1"})
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html></html>"))
		case "/api/p/pj", "/api/redcaptcha/v2/getconfig", "/api/sec/v1/sbtsource":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{}}`))
		case "/api/sec/v1/scripting":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["type"] == "ds" {
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":"function getdss(){return '123456'}"}`))
			} else {
				fmt.Fprintf(w, `{"success":true,"code":0,"data":{"data":"window.seccallback('%s');"}}`, wantTiga)
			}
		case "/api/sns/web/v1/login/activate":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if cpk, _ := body["client_public_key_base64"].(string); cpk != "" {
				enc := encryptTestSSK(t, serverPriv, cpk, []byte("visitor-secret-0123456789abcdef!"))
				fmt.Fprintf(w, `{"success":true,"code":0,"data":{"session":"visitor-ws","ssk":"%s","server_public_key":"%s"}}`, enc, serverPubHex)
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{}}`))
		case "/api/sec/v1/shield/webprofile":
			if !strings.Contains(r.Header.Get("Cookie"), "websectiga="+wantTiga) {
				t.Errorf("expected websectiga cookie on webprofile, got %q", r.Header.Get("Cookie"))
			}
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"gid":"gid-from-profile"}}`))
		case "/api/sns/web/v1/login/qrcode/create":
			createCookie = r.Header.Get("Cookie")
			if xscRaw, err := signer.DecodeCustomB64(r.Header.Get("x-s-common")); err == nil {
				_ = json.Unmarshal(xscRaw, &createXSC)
			}
			if xsObj, err := signer.DecodeXS(r.Header.Get("x-s")); err == nil {
				createHasSSK = xsObj["x6"] != nil && xsObj["x7"] != nil
			}
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"qr_id":"qr-cold","code":"code-cold","url":"https://www.xiaohongshu.com/mobile/login?qrId=qr-cold&xhs_code=code-cold"}}`))
		case "/api/qrcode/userinfo":
			userinfoPolls++
			switch userinfoPolls {
			case 1:
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"codeStatus":0}}`))
			case 2:
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"codeStatus":1}}`))
			default:
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"codeStatus":2}}`))
			}
		case "/api/sns/web/v1/login/qrcode/status":
			statusCalls++
			_, statusGotMode = r.Header["X-Login-Mode"]
			statusModeVal = r.Header.Get("X-Login-Mode")
			statusClientPK = r.URL.Query().Get("client_public_key_base64")
			enc := encryptTestSSK(t, serverPriv, statusClientPK, wantSecret)
			fmt.Fprintf(w, `{"success":true,"code":0,"data":{"code_status":2,"login_info":{"user_id":"u-cold","session":"auth-ws","secure_session":"sec-cold","ssk":"%s","server_public_key":"%s"}}}`, enc, serverPubHex)
		case "/api/sns/web/v2/user/me":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"user_id":"u-cold","nickname":"Cold User","guest":false}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	factory := NewFactory(WithHTTPClient(srv.Client()))
	ctx := context.Background()
	drv, err := factory.NewDriver(ctx, provider.AccountConfig{
		AccountID: "xhs-cold-qr",
		Config: map[string]any{
			"api_base_url":          srv.URL,
			"auth_poll_interval_ms": 20,
			"max_qr_refreshes":      1,
		},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
			mu.Lock()
			for k, v := range patch {
				persisted[k] = v
			}
			mu.Unlock()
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

	// Verify cold-start visitor session is never exposed as authenticated.
	ht := drv.(*Driver).transport.(*HTTPTransport)
	auth := drv.(provider.AuthPort)
	ch, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR})
	if err != nil {
		t.Fatalf("StartAuth(qr): %v", err)
	}
	if exp := ht.ExportCredentials(); exp.WebSession != "" {
		t.Fatalf("visitor web_session must not be exported as authenticated, got %q", exp.WebSession)
	}

	stream, err := auth.WatchAuth(ctx, ch.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	var gotDone bool
	for ev := range stream {
		if ev.Kind == domain.AuthStepKindCompleted {
			gotDone = true
		}
	}
	if !gotDone {
		t.Fatalf("expected QR flow to complete")
	}

	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(createCookie, "gid=gid-from-profile") || !strings.Contains(createCookie, "websectiga="+wantTiga) {
		t.Fatalf("expected gid and websectiga on qrcode/create, got %q", createCookie)
	}
	if createXSC["x8"] != nil || !strings.HasSuffix(fmt.Sprint(createXSC["x12"]), ";123456") {
		t.Fatalf("expected x8=null and x12 ending with ;123456 on qrcode/create, got %#v", createXSC)
	}
	if !createHasSSK {
		t.Fatalf("expected x6/x7 derived from activate webSsk on qrcode/create")
	}
	if userinfoPolls != 3 || statusCalls != 1 {
		t.Fatalf("expected split polling (userinfo=3, status=1), got userinfo=%d status=%d", userinfoPolls, statusCalls)
	}
	if !statusGotMode || statusModeVal != "" || statusClientPK == "" {
		t.Fatalf("expected x-login-mode='' and client_public_key_base64 on status call, got has=%v val=%q pk=%q", statusGotMode, statusModeVal, statusClientPK)
	}
	if persisted["web_ssk"] != wantSSKB64 {
		t.Fatalf("expected persisted web_ssk=%q, got %#v", wantSSKB64, persisted["web_ssk"])
	}
	if !strings.Contains(fmt.Sprint(persisted["cookie"]), "auth-ws") {
		t.Fatalf("expected auth-ws persisted in cookie, got %#v", persisted["cookie"])
	}
	for _, wantStep := range []string{
		"GET /",
		"GET /explore",
		"POST /api/p/pj",
		"POST /api/redcaptcha/v2/getconfig",
		"POST /api/sec/v1/sbtsource",
		"POST /api/sec/v1/shield/webprofile",
		"POST /api/sns/web/v1/login/qrcode/create",
		"POST /api/qrcode/userinfo",
		"GET /api/sns/web/v1/login/qrcode/status",
	} {
		found := false
		for _, s := range steps {
			if s == wantStep {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing expected cold-start step %q in %v", wantStep, steps)
		}
	}
}

func TestXiaohongshuWave2ContractAndSecurity(t *testing.T) {
	ctx := context.Background()
	srv := newMockXHSServer(t, nil, nil)
	defer srv.Close()

	// ExtraSchemas check.
	desc := NewFactory().Descriptor()
	hasScope := func(key, scope string) bool {
		for _, s := range desc.ExtraSchemas {
			if s.Key == key && s.Scope == scope {
				return true
			}
		}
		return false
	}
	for _, k := range []string{"xiaohongshu.search_sort", "xiaohongshu.search_note_type", "xiaohongshu.feed_category", "xiaohongshu.use_data_gateway"} {
		if !hasScope(k, "publication") {
			t.Errorf("expected %s in publication scope", k)
		}
	}
	if !hasScope("xiaohongshu.xsec_token", "comment") {
		t.Errorf("expected xiaohongshu.xsec_token in comment scope")
	}
	if !hasScope("xiaohongshu.note_id", "collection") {
		t.Errorf("expected xiaohongshu.note_id in collection scope")
	}

	// GuestReadOnly ListEntities(SubjectUser).
	drvGW, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xhs-gw-w2",
		Config: map[string]any{
			"api_base_url":         srv.URL,
			"data_gateway_url":     srv.URL,
			"data_gateway_api_key": "gw-key",
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drvGW.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drvGW.Stop(ctx) }()

	emptyUsers, err := drvGW.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectUser})
	if err != nil || len(emptyUsers.Entities) != 0 {
		t.Fatalf("expected empty entities in GuestReadOnly with empty query, got %+v err=%v", emptyUsers, err)
	}
	searchUsers, err := drvGW.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectUser, Query: "coffee"})
	if err != nil || len(searchUsers.Entities) != 2 {
		t.Fatalf("expected 2 distinct authors in GuestReadOnly query, got %+v err=%v", searchUsers, err)
	}
	if searchUsers.Entities[0].Subject.ID != "u-gw" || searchUsers.Entities[1].Subject.ID != "u-gw2" {
		t.Fatalf("unexpected guest authors: %+v", searchUsers.Entities)
	}

	// Authenticated driver checks.
	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xhs-auth-w2",
		Config: map[string]any{
			"cookie":           "web_session=good-ws; a1=a1val",
			"api_base_url":     srv.URL,
			"web_base_url":     srv.URL,
			"sec_base_url":     srv.URL,
			"creator_base_url": srv.URL,
			"upload_base_url":  srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	// Empty phone in StartAuth(AuthMethodCode) returns ErrInvalidArgument.
	auth := drv.(provider.AuthPort)
	if _, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodCode}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty phone, got %v", err)
	}

	// Invalid web_session ticket fails, rolls back state, and does not preempt active QR session.
	qrCh, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR, Params: map[string]any{"auth_poll_interval_ms": 5000}})
	if err != nil {
		t.Fatalf("StartAuth QR failed: %v", err)
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{Kind: domain.AuthStepKindTicket, Secret: "web_session=bad-ws; a1=bad-a1"}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for bad web_session, got %v", err)
	}
	if cur, err := auth.GetAuth(ctx, qrCh.SessionID); err != nil || cur.Kind.IsTerminal() {
		t.Fatalf("invalid web_session must not preempt active QR session: cur=%+v err=%v", cur, err)
	}
	ss, _ := auth.SessionState(ctx)
	if !strings.Contains(fmt.Sprint(ss.Patch["cookie"]), "web_session=good-ws") {
		t.Fatalf("expected rollback to good-ws cookie, got %#v", ss.Patch)
	}
	_ = auth.CancelAuth(ctx, qrCh.SessionID)

	// ListEntities(SubjectSelf) & ListRelations(Follower).
	selfList, err := drv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSelf})
	if err != nil || len(selfList.Entities) != 1 || selfList.Entities[0].Subject.Kind != domain.SubjectSelf {
		t.Fatalf("ListEntities(SubjectSelf) unexpected: %+v err=%v", selfList, err)
	}
	followers, err := drv.(provider.RelationPort).ListRelations(ctx, provider.ListRelationsRequest{Kind: domain.RelationKindFollower})
	if err != nil || len(followers.Edges) != 1 || followers.Edges[0].Kind != domain.RelationKindFollower || followers.Edges[0].Direction != "incoming" {
		t.Fatalf("ListRelations(Follower) unexpected: %+v err=%v", followers, err)
	}

	// Single-state UploadMedia -> ResolveMediaRef -> DownloadMedia -> UpdateEntity.
	media := drv.(provider.MediaPort)
	uploaded, err := media.UploadMedia(ctx, provider.UploadMediaRequest{
		Ref:     domain.MediaRef{InlineBytes: []byte("img"), MimeType: "image/png", Filename: "a.png"},
		Purpose: "image",
	})
	if err != nil {
		t.Fatalf("UploadMedia failed: %v", err)
	}
	if err := uploaded.Validate(); err != nil {
		t.Fatalf("UploadMedia returned invalid MediaRef: %v (%+v)", err, uploaded)
	}
	if uploaded.ProviderMediaID != "f1" || uploaded.RemoteURL != "" {
		t.Fatalf("expected single-state ProviderMediaID=f1 and empty RemoteURL, got %+v", uploaded)
	}
	if u, _ := uploaded.Extras.GetString("xiaohongshu.media_url"); u == "" {
		t.Fatalf("expected xiaohongshu.media_url extra, got %+v", uploaded.Extras)
	}
	resolved, err := media.ResolveMediaRef(ctx, uploaded)
	if err != nil {
		t.Fatalf("ResolveMediaRef failed: %v", err)
	}
	if resolved.ProviderMediaID != "" || resolved.RemoteURL == "" {
		t.Fatalf("expected ResolveMediaRef to clear ProviderMediaID and set RemoteURL, got %+v", resolved)
	}
	rc, _, err := media.DownloadMedia(ctx, uploaded)
	if err != nil {
		t.Fatalf("DownloadMedia(providerID) failed: %v", err)
	}
	_ = rc.Close()
	if _, err := drv.(provider.EntityPort).UpdateEntity(ctx, provider.UpdateEntityRequest{
		Subject: domain.SelfSubject(),
		Avatar:  &uploaded,
	}); err != nil {
		t.Fatalf("UpdateEntity(providerID avatar) failed: %v", err)
	}

	// Default NewFactory() blocks loopback URLs on DownloadMedia.
	drvDefault, err := NewFactory().NewDriver(ctx, provider.AccountConfig{
		AccountID: "xhs-ssrf",
		Config:    map[string]any{"cookie": "web_session=good-ws; a1=a1val", "api_base_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drvDefault.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drvDefault.Stop(ctx) }()
	if _, _, err := drvDefault.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{RemoteURL: srv.URL + "/f1"}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected SSRF ErrPermissionDenied on default factory DownloadMedia, got %v", err)
	}
}

func TestXiaohongshuReviewRemediation(t *testing.T) {
	ctx := context.Background()
	var (
		mu             sync.Mutex
		lastDLReferer  string
		createPayloads []map[string]any
		lastAvatarURL  string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sns/web/v2/user/me":
			if strings.Contains(r.Header.Get("Cookie"), "web_session=err500") {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"success":false,"code":500,"msg":"boom"}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"user_id":"u-1","nickname":"XHS","guest":false}}`))
		case "/f1":
			mu.Lock()
			lastDLReferer = r.Header.Get("Referer")
			mu.Unlock()
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("xhs-bytes"))
		case "/api/sns/web/v1/user/profile/edit":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			if v, ok := body["images"].(string); ok {
				lastAvatarURL = v
			} else if v, ok := body["image"].(string); ok {
				lastAvatarURL = v
			} else if v, ok := body["avatar"].(string); ok {
				lastAvatarURL = v
			}
			mu.Unlock()
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"user_id":"u-1","nickname":"XHS"}}`))
		case "/web_api/sns/v2/note":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			createPayloads = append(createPayloads, body)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"id":"note-v1"}}`))
		default:
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{}}`))
		}
	}))
	defer srv.Close()

	// Start HTTP 500 returns ErrUpstreamTemporary and marks stopped.
	drv500, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xhs-500",
		Config:    map[string]any{"cookie": "web_session=err500; a1=a1", "api_base_url": srv.URL},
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

	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xhs-rem",
		Config: map[string]any{
			"cookie":           "web_session=ok; a1=a1",
			"api_base_url":     srv.URL,
			"web_base_url":     srv.URL,
			"creator_base_url": srv.URL,
			"upload_base_url":  srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	// Bare ProviderMediaID resolves, downloads with Referer, and works in UpdateEntity.
	bare := domain.MediaRef{ProviderMediaID: "f1"}
	media := drv.(provider.MediaPort)
	resolved, err := media.ResolveMediaRef(ctx, bare)
	if err != nil || resolved.ProviderMediaID != "" || resolved.RemoteURL != srv.URL+"/f1" {
		t.Fatalf("ResolveMediaRef(bare) unexpected: %+v err=%v", resolved, err)
	}
	rc, _, err := media.DownloadMedia(ctx, bare)
	if err != nil {
		t.Fatalf("DownloadMedia(bare) failed: %v", err)
	}
	data, _ := io.ReadAll(rc)
	_ = rc.Close()
	mu.Lock()
	dlRef := lastDLReferer
	mu.Unlock()
	if string(data) != "xhs-bytes" || dlRef != "https://www.xiaohongshu.com/" {
		t.Fatalf("DownloadMedia(bare) bytes=%q referer=%q", data, dlRef)
	}
	if _, err := drv.(provider.EntityPort).UpdateEntity(ctx, provider.UpdateEntityRequest{
		Subject: domain.SelfSubject(),
		Avatar:  &bare,
	}); err != nil {
		t.Fatalf("UpdateEntity(bare avatar) failed: %v", err)
	}
	mu.Lock()
	_ = lastAvatarURL
	mu.Unlock()

	// PublishContent with xiaohongshu.note_type="video" and default kind + video/mp4 both send video_info.
	content := drv.(provider.ContentPort)
	if _, err := content.PublishContent(ctx, provider.PublishContentRequest{
		Kind:   domain.ContentKindPost,
		Title:  "t1",
		Body:   "b1",
		Media:  []domain.MediaRef{{ProviderMediaID: "vid-1"}},
		Extras: domain.Extras{"xiaohongshu.note_type": "video"},
	}); err != nil {
		t.Fatalf("PublishContent(note_type=video) failed: %v", err)
	}
	if _, err := content.PublishContent(ctx, provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Title: "t2",
		Body:  "b2",
		Media: []domain.MediaRef{{ProviderMediaID: "vid-2", MimeType: "video/mp4"}},
	}); err != nil {
		t.Fatalf("PublishContent(default kind + video/mp4) failed: %v", err)
	}
	mu.Lock()
	payloads := slices.Clone(createPayloads)
	mu.Unlock()
	if len(payloads) != 2 {
		t.Fatalf("expected 2 note create calls, got %d", len(payloads))
	}
	for i, p := range payloads {
		if _, ok := p["video_info"]; !ok {
			t.Fatalf("create payload %d missing video_info: %#v", i, p)
		}
	}
}

func TestXiaohongshuColdStartQRPersistsUserIDAndClearsVisitorSSK(t *testing.T) {
	serverPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serverPubHex := hex.EncodeToString(serverPriv.PublicKey().Bytes())

	var (
		mu        sync.Mutex
		activates int
		persisted = map[string]any{}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/", "/explore":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html></html>"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/p/pj", "/api/redcaptcha/v2/getconfig", "/api/sec/v1/sbtsource":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{}}`))
		case "/api/sec/v1/scripting":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["type"] == "ds" {
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":"function getdss(){return '123456'}"}`))
			} else {
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"data":"window.seccallback('abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789');"}}`))
			}
		case "/api/sns/web/v1/login/activate":
			activates++
			if activates > 1 {
				http.SetCookie(w, &http.Cookie{Name: "web_session", Value: "guest-clobber"})
				t.Errorf("post-QR /login/activate must not be called (call #%d)", activates)
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"session":"guest-clobber"}}`))
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			cpk, _ := body["client_public_key_base64"].(string)
			enc := encryptTestSSK(t, serverPriv, cpk, []byte("visitor-secret-0123456789abcdef!"))
			fmt.Fprintf(w, `{"success":true,"code":0,"data":{"session":"visitor-ws","ssk":"%s","server_public_key":"%s"}}`, enc, serverPubHex)
		case "/api/sec/v1/shield/webprofile":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"gid":"gid-1"}}`))
		case "/api/sns/web/v1/login/qrcode/create":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"qr_id":"qr-1","code":"code-1","url":"https://www.xiaohongshu.com/mobile/login?qrId=qr-1&xhs_code=code-1"}}`))
		case "/api/qrcode/userinfo":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"codeStatus":2}}`))
		case "/api/sns/web/v1/login/qrcode/status":
			// Confirmed with user_id & session, intentionally NO ssk.
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"code_status":2,"login_info":{"user_id":"u-no-ssk","session":"auth-ws-live"}}}`))
		case "/api/sns/web/v2/user/me":
			w.WriteHeader(http.StatusNotAcceptable)
			_, _ = w.Write([]byte(`{"success":false,"code":406,"msg":"signature rejected"}`))
		case "/api/sns/web/v1/user/selfinfo":
			if !strings.Contains(r.Header.Get("Cookie"), "web_session=auth-ws-live") {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"success":false,"code":-100,"msg":"missing session"}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"basic_info":{"user_id":"u-no-ssk","red_id":"red_88","nickname":"SelfInfo Nick","images":"https://sns-avatar-qc.xhscdn.com/a.jpg"}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xhs-no-ssk",
		Config: map[string]any{
			"api_base_url":          srv.URL,
			"auth_poll_interval_ms": 20,
			"max_qr_refreshes":      0,
		},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
			mu.Lock()
			for k, v := range patch {
				persisted[k] = v
			}
			mu.Unlock()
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

	auth := drv.(provider.AuthPort)
	ch, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	stream, err := auth.WatchAuth(ctx, ch.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	var gotDone bool
	for ev := range stream {
		if ev.Kind == domain.AuthStepKindCompleted {
			gotDone = true
		}
	}
	if !gotDone {
		t.Fatal("expected QR login to complete")
	}

	ht := drv.(*Driver).transport.(*HTTPTransport)
	exp := ht.ExportCredentials()
	if exp.WebSSK != "" {
		t.Fatalf("expected stale visitor web_ssk cleared when qrcode/status omitted ssk, got %q", exp.WebSSK)
	}
	if exp.UserID != "u-no-ssk" || exp.WebSession != "auth-ws-live" {
		t.Fatalf("unexpected exported credentials: %+v", exp)
	}

	mu.Lock()
	actCount := activates
	gotUID := persisted["user_id"]
	gotCookie := fmt.Sprint(persisted["cookie"])
	gotSSK, hasSSK := persisted["web_ssk"]
	mu.Unlock()
	if actCount != 1 {
		t.Fatalf("expected exactly 1 pre-QR activate call, got %d", actCount)
	}
	if gotUID != "u-no-ssk" {
		t.Fatalf("expected user_id=u-no-ssk persisted, got %#v", gotUID)
	}
	if !strings.Contains(gotCookie, "web_session=auth-ws-live") {
		t.Fatalf("expected auth-ws-live in persisted cookie, got %q", gotCookie)
	}
	if hasSSK && fmt.Sprint(gotSSK) != "" {
		t.Fatalf("expected no stale visitor web_ssk persisted, got %#v", gotSSK)
	}

	ent, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
	if err != nil {
		t.Fatalf("GetEntity(SubjectSelf) failed: %v", err)
	}
	if uid, _ := ent.Extras.GetString("xiaohongshu.user_id"); uid != "u-no-ssk" || ent.Name != "SelfInfo Nick" || ent.Handle != "red_88" {
		t.Fatalf("unexpected self entity from v1/user/selfinfo fallback: %+v", ent)
	}
}

func TestXiaohongshuQRSelfProfileFallbacksAndKnownIDPreservation(t *testing.T) {
	t.Run("HTMLInitialStateFallback", func(t *testing.T) {
		const uid = "65f00000000000000000abcd"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/", "/explore":
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("<html></html>"))
			case "/api/p/pj", "/api/redcaptcha/v2/getconfig", "/api/sec/v1/sbtsource":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{}}`))
			case "/api/sec/v1/scripting":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":"function getdss(){return '123456'}"}`))
			case "/api/sns/web/v1/login/activate":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{}}`))
			case "/api/sec/v1/shield/webprofile":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"gid":"gid-html"}}`))
			case "/api/sns/web/v1/login/qrcode/create":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"qr_id":"qr-h","code":"code-h","url":"https://www.xiaohongshu.com/mobile/login?qrId=qr-h&xhs_code=code-h"}}`))
			case "/api/qrcode/userinfo":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"codeStatus":2}}`))
			case "/api/sns/web/v1/login/qrcode/status":
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"success":true,"code":0,"data":{"code_status":2,"login_info":{"user_id":%q,"session":"ws-html"}}}`, uid)
			case "/api/sns/web/v2/user/me", "/api/sns/web/v1/user/selfinfo":
				w.WriteHeader(461)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"success":false,"code":300012,"msg":"captcha"}`))
			case "/api/sns/web/v1/user/otherinfo":
				w.WriteHeader(http.StatusNotAcceptable)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"success":false,"code":406,"msg":"blocked"}`))
			case "/user/profile/" + uid:
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(`<html><script>window.__INITIAL_STATE__={"user":{"userPageData":{"basicInfo":{"nickname":"HTML昵称","redId":"html_red_99","images":"https://sns-avatar-qc.xhscdn.com/html.jpg","desc":"hi"},"extra":undefined,"interactions":[{"type":"fans","count":"12"}]}}}</script></html>`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		ctx := context.Background()
		drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
			AccountID: "xhs-html-fb",
			Config: map[string]any{
				"api_base_url":          srv.URL,
				"web_base_url":          srv.URL,
				"auth_poll_interval_ms": 20,
				"max_qr_refreshes":      0,
			},
		}, provider.HostServices{})
		if err != nil {
			t.Fatal(err)
		}
		if err := drv.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = drv.Stop(ctx) }()

		auth := drv.(provider.AuthPort)
		ch, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR})
		if err != nil {
			t.Fatal(err)
		}
		stream, err := auth.WatchAuth(ctx, ch.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		for range stream {
		}

		ent, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			t.Fatalf("GetEntity(SubjectSelf) failed: %v", err)
		}
		gotUID, _ := ent.Extras.GetString("xiaohongshu.user_id")
		if gotUID != uid || ent.Name != "HTML昵称" || ent.Handle != "html_red_99" || ent.AvatarURL != "https://sns-avatar-qc.xhscdn.com/html.jpg" {
			t.Fatalf("unexpected self entity from HTML fallback: %+v", ent)
		}

		// Restart with persisted user_id & cookie; Start() CheckSession must succeed via HTML fallback.
		drvRestart, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
			AccountID: "xhs-html-fb-2",
			Config: map[string]any{
				"api_base_url": srv.URL,
				"web_base_url": srv.URL,
				"cookie":       "web_session=ws-html; a1=a1test",
				"user_id":      uid,
			},
		}, provider.HostServices{})
		if err != nil {
			t.Fatal(err)
		}
		if err := drvRestart.Start(ctx); err != nil {
			t.Fatalf("restart Start failed: %v", err)
		}
		defer func() { _ = drvRestart.Stop(ctx) }()
		if h := drvRestart.Health(ctx); h.Status != domain.AccountStatusOnline || h.SessionTier != domain.SessionTierAuthenticated {
			t.Fatalf("expected online+authenticated after restart via HTML fallback, got %+v", h)
		}
	})

	t.Run("AllProfileEndpointsBlockedPreservesKnownID", func(t *testing.T) {
		const uid = "65f99999999999999999eeee"
		persisted := map[string]any{}
		var mu sync.Mutex
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/", "/explore":
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("<html></html>"))
			case "/api/p/pj", "/api/redcaptcha/v2/getconfig", "/api/sec/v1/sbtsource", "/api/sns/web/v1/login/activate":
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{}}`))
			case "/api/sec/v1/scripting":
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":"function getdss(){return '123456'}"}`))
			case "/api/sec/v1/shield/webprofile":
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"gid":"gid-blk"}}`))
			case "/api/sns/web/v1/login/qrcode/create":
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"qr_id":"qr-b","code":"code-b","url":"https://www.xiaohongshu.com/mobile/login?qrId=qr-b&xhs_code=code-b"}}`))
			case "/api/qrcode/userinfo":
				_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"codeStatus":2}}`))
			case "/api/sns/web/v1/login/qrcode/status":
				fmt.Fprintf(w, `{"success":true,"code":0,"data":{"code_status":2,"login_info":{"user_id":%q,"session":"ws-blk"}}}`, uid)
			default:
				w.WriteHeader(461)
				_, _ = w.Write([]byte(`{"success":false,"code":300012,"msg":"captcha"}`))
			}
		}))
		defer srv.Close()

		ctx := context.Background()
		drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
			AccountID: "xhs-all-blocked",
			Config: map[string]any{
				"api_base_url":          srv.URL,
				"web_base_url":          srv.URL,
				"auth_poll_interval_ms": 20,
				"max_qr_refreshes":      0,
			},
		}, provider.HostServices{
			PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
				mu.Lock()
				for k, v := range patch {
					persisted[k] = v
				}
				mu.Unlock()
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

		auth := drv.(provider.AuthPort)
		ch, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR})
		if err != nil {
			t.Fatal(err)
		}
		stream, err := auth.WatchAuth(ctx, ch.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		for range stream {
		}

		ss, err := auth.SessionState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if ss.Patch["user_id"] != uid {
			t.Fatalf("expected SessionState Patch user_id=%q, got %#v", uid, ss.Patch)
		}
		mu.Lock()
		pUID := persisted["user_id"]
		mu.Unlock()
		if pUID != uid {
			t.Fatalf("expected persisted user_id=%q, got %#v", uid, pUID)
		}

		ent, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			t.Fatalf("expected minimal self entity fallback when all endpoints return 461, got err: %v", err)
		}
		gotUID, _ := ent.Extras.GetString("xiaohongshu.user_id")
		if gotUID != uid {
			t.Fatalf("expected xiaohongshu.user_id=%q in fallback entity, got %+v", uid, ent)
		}
	})
}

func TestXiaohongshuMergeSetCookiesIgnoresExpiredClear(t *testing.T) {
	ht := NewHTTPTransport(Config{Cookie: "web_session=active-session; a1=testa1"}, nil, nil, nil)
	hdr := http.Header{}
	hdr.Add("Set-Cookie", "web_session=; Max-Age=0; Path=/")
	hdr.Add("Set-Cookie", "web_session=; Expires=Thu, 01 Jan 1970 00:00:00 GMT; Path=/")
	hdr.Add("Set-Cookie", "web_session=; Path=/")
	hdr.Add("Set-Cookie", "gid=new-gid; Path=/")
	ht.mergeSetCookies(hdr)

	snap := ht.snapshotCookies()
	if snap["web_session"] != "active-session" {
		t.Fatalf("expected active-session preserved, got %q", snap["web_session"])
	}
	if snap["gid"] != "new-gid" {
		t.Fatalf("expected gid updated to new-gid, got %q", snap["gid"])
	}
}

