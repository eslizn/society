package xiaohongshupersonal

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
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
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"user_id":"self-1","red_id":"self_red","nickname":"Self","guest":false}}`))
		case "/api/sns/web/v1/user/otherinfo":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"basic_info":{"nickname":"Alice","red_id":"alice123"},"interactions":[{"type":"fans","count":"42"}]}}`))
		case "/api/sns/web/v1/you/connections":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"connections":[{"user_id":"u2","nickname":"Bob","red_id":"bob1"}],"has_more":false}}`))
		case "/api/sns/web/v1/homefeed":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"items":[{"id":"n1","xsec_token":"xt-tok-1","note_card":{"note_id":"n1","type":"normal","display_title":"Hello","desc":"World","user":{"user_id":"u2","nickname":"Bob"}}}],"has_more":false}}`))
		case "/api/sns/web/v1/feed":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"items":[{"id":"n1","xsec_token":"xt-tok-1","note_card":{"note_id":"n1","type":"normal","title":"Detail","desc":"Body"}}]}}`))
		case "/api/sns/web/v2/comment/page":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"comments":[{"id":"cm1","content":"Nice","user_info":{"user_id":"u2","nickname":"Bob"}}],"has_more":false}}`))
		case "/api/sns/web/v1/login/qrcode/create":
			_, _ = w.Write([]byte(`{"success":true,"code":0,"data":{"qr_id":"qr-1","code":"code-1","url":"https://www.xiaohongshu.com/qr"}}`))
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
			_, _ = w.Write([]byte(`{"data":{"data":{"data":{"items":[{"id":"n2","xsec_token":"xt-gw-2","note_card":{"note_id":"n2","title":"Found"}}]}}}}`))
		default:
			if strings.HasPrefix(r.URL.Path, "/f1") {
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

	// Live hot-upgrade via SubmitAuth(cookie) enables write capabilities and persists session.
	if _, err := drv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindCookie,
		Secret: "web_session=upgraded; a1=a1new",
	}); err != nil {
		t.Fatalf("SubmitAuth(cookie): %v", err)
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
