package douyinpersonal

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/testing/societytest"
)

func TestDescriptorMetadata(t *testing.T) {
	desc := NewFactory().Descriptor()
	if desc.Type != ProviderType || ProviderType != "douyin.personal_web" {
		t.Fatalf("Type = %q, want %q", desc.Type, "douyin.personal_web")
	}
	if desc.Platform != Platform || Platform != "douyin" {
		t.Fatalf("Platform = %q, want %q", desc.Platform, "douyin")
	}
	if desc.AccessChannel != provider.AccessChannelPrivate {
		t.Fatalf("AccessChannel = %q, want %q", desc.AccessChannel, provider.AccessChannelPrivate)
	}
	if desc.AccountKind != provider.AccountKindPersonal {
		t.Fatalf("AccountKind = %q, want %q", desc.AccountKind, provider.AccountKindPersonal)
	}
	if !desc.StaticCaps.Has(capability.RuntimePrivateWeb) {
		t.Fatalf("expected StaticCaps to include %q", capability.RuntimePrivateWeb)
	}
	if got := StaticCaps().Len(); got != 33 {
		t.Fatalf("StaticCaps().Len() = %d, want 33", got)
	}
}

func TestSM3KnownVectors(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"abc", "66c7f0f462eeedd9d1f2d46bdc10e4e24167c4875cf2f7a2297da02b8f4ba8e0"},
		{strings.Repeat("abcd", 16), "debe9ff92275b8a138604889c18e5a4d6fdb70e5387e5765293dcba39c0c5732"},
	}
	for _, tc := range cases {
		if got := SM3Hex([]byte(tc.input)); got != tc.want {
			t.Errorf("SM3Hex(%q) = %s, want %s", tc.input, got, tc.want)
		}
	}
}

func TestABogusDeterministicAndHostAware(t *testing.T) {
	s1 := NewABogusSigner(WithABogusFixed(true))
	s2 := NewABogusSigner(WithABogusFixed(true))

	a1 := s1.Sign("device_platform=webapp&aid=6383", "", "www.douyin.com")
	a2 := s2.Sign("device_platform=webapp&aid=6383", "", "www.douyin.com")
	if a1 == "" || a1 != a2 {
		t.Fatalf("expected identical non-empty fixed a_bogus: %q vs %q", a1, a2)
	}

	s3 := NewABogusSigner(WithABogusFixed(true))
	loginSig := s3.Sign("device_platform=webapp&aid=6383", "", "login.douyin.com")
	if loginSig == a1 {
		t.Fatalf("expected host-specific a_bogus config to differentiate www vs login")
	}
}

func TestXBogusDeterministic(t *testing.T) {
	stub := md5Hex([]byte(`{"hello":"world"}`))
	xb1, err := GenerateXBogus(stub, 0, 0.25, 0.5, 0.75, "aid=6383", computeXBogusEnvFlags("Chrome", true, true), 4|8)
	if err != nil {
		t.Fatalf("GenerateXBogus: %v", err)
	}
	xb2, err := GenerateXBogus(stub, 0, 0.25, 0.5, 0.75, "aid=6383", computeXBogusEnvFlags("Chrome", true, true), 4|8)
	if err != nil {
		t.Fatalf("GenerateXBogus retry: %v", err)
	}
	if xb1 == "" || xb1 != xb2 {
		t.Fatalf("expected deterministic X-Bogus: %q vs %q", xb1, xb2)
	}
	if _, err := GenerateXBogus("not-hex", 0, 0.1, 0.2, 0.3, "", 9, 12); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument on invalid stub hex, got %v", err)
	}
}

func TestSignVolcRequestHeaders(t *testing.T) {
	now := time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC)
	q := url.Values{"Action": {"ApplyImageUpload"}, "Version": {"2018-08-01"}, "ServiceId": {"svc1"}}

	getHdr := SignVolcRequest("ak", "sk", "tok", http.MethodGet, q, nil, now, VolcImageXService, VolcDefaultRegion)
	if !strings.Contains(getHdr.Get("Authorization"), "Credential=ak/20261228/cn-north-1/imagex/aws4_request") {
		t.Fatalf("unexpected imagex GET Authorization: %s", getHdr.Get("Authorization"))
	}
	if !strings.Contains(getHdr.Get("Authorization"), "SignedHeaders=x-amz-date;x-amz-security-token") {
		t.Fatalf("unexpected GET SignedHeaders: %s", getHdr.Get("Authorization"))
	}
	if getHdr.Get("X-Amz-Content-Sha256") != "" {
		t.Fatalf("GET must not include X-Amz-Content-Sha256")
	}

	postHdr := SignVolcRequest("ak", "sk", "tok", http.MethodPost, url.Values{"Action": {"CommitUploadInner"}}, []byte(`{"SessionKey":"s"}`), now, VolcVODService, VolcDefaultRegion)
	if !strings.Contains(postHdr.Get("Authorization"), "Credential=ak/20261228/cn-north-1/vod/aws4_request") {
		t.Fatalf("unexpected vod POST Authorization: %s", postHdr.Get("Authorization"))
	}
	if !strings.Contains(postHdr.Get("Authorization"), "SignedHeaders=x-amz-content-sha256;x-amz-date;x-amz-security-token") {
		t.Fatalf("unexpected POST SignedHeaders: %s", postHdr.Get("Authorization"))
	}
	if postHdr.Get("X-Amz-Content-Sha256") == "" {
		t.Fatalf("POST must include X-Amz-Content-Sha256")
	}
}

func TestDouyinPersonalWebTCK(t *testing.T) {
	now := time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC)
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewFactory(),
		AccountConfig: provider.AccountConfig{
			AccountID:    "dy-web-tck",
			ProviderType: ProviderType,
			Platform:     Platform,
			Config: map[string]any{
				"use_in_memory_transport": true,
				"sec_uid":                 "MS4wLjABAAAA_self_douyin",
			},
		},
		Now:       func() time.Time { return now },
		ContentID: "7400000000000000001",
		TargetID:  "conv-dy-1",
		ContactID: "MS4wLjABAAAA_creator_alice",
	})
}

func TestDouyinPersonalHTTPWireContractAndErrors(t *testing.T) {
	var mu sync.Mutex
	var seenABogus []string
	var seenVolcAuth []string
	forceErr := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if ab := r.URL.Query().Get("a_bogus"); ab != "" {
			seenABogus = append(seenABogus, r.URL.Path+":"+ab)
		}
		if va := r.Header.Get("Authorization"); strings.HasPrefix(va, "AWS4-HMAC-SHA256") {
			seenVolcAuth = append(seenVolcAuth, r.URL.Query().Get("Action"))
		}
		fe := forceErr
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch fe {
		case 8:
			_, _ = w.Write([]byte(`{"status_code":8,"status_msg":"not logged in"}`))
			return
		case 2154:
			_, _ = w.Write([]byte(`{"status_code":2154,"status_msg":"captcha required"}`))
			return
		case 429:
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"status_code":7,"status_msg":"rate limited"}`))
			return
		case 404:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status_msg":"missing"}`))
			return
		case 500:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"status_msg":"boom"}`))
			return
		}

		switch r.URL.Path {
		case "/aweme/v1/web/notice/count/":
			_, _ = w.Write([]byte(`{"status_code":0,"notice_count":[]}`))
		case "/web/api/media/user/info/":
			_, _ = w.Write([]byte(`{"status_code":0,"user":{"uid":"u1","sec_uid":"sec1","nickname":"Test Creator","follower_count":100,"following_count":10,"total_favorited":500,"aweme_count":3}}`))
		case "/aweme/v1/web/module/feed/":
			_, _ = w.Write([]byte(`{"status_code":0,"aweme_list":[{"aweme_id":"aw1","desc":"hello video","author":{"uid":"u2","sec_uid":"sec2","nickname":"Alice"},"statistics":{"digg_count":12,"comment_count":2}}],"has_more":0}`))
		case "/aweme/v1/web/general/search/single/":
			_, _ = w.Write([]byte(`{"status_code":0,"data":[{"aweme_info":{"aweme_id":"aw2","desc":"search hit","author":{"uid":"u3","nickname":"Bob"}}}],"has_more":0}`))
		case "/web/api/media/upload/auth/v5/":
			_, _ = w.Write([]byte(`{"status_code":0,"auth":{"access_key_id":"ak","secret_access_key":"sk","session_token":"st","space_name":"dy-space"}}`))
		case "/":
			action := r.URL.Query().Get("Action")
			if action == "ApplyImageUpload" {
				_, _ = w.Write([]byte(`{"Result":{"UploadAddress":{"SessionKey":"sess1","UploadHosts":["` + r.Host + `"],"StoreInfos":[{"StoreUri":"tos/img1","Auth":"ticket"}]}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"Result":{}}`))
		case "/upload/v1/tos/img1":
			_, _ = w.Write([]byte(`{"code":2000}`))
		case "/web/api/media/aweme/create_v2/":
			_, _ = w.Write([]byte(`{"status_code":0,"aweme_id":"aw-new-1"}`))
		default:
			_, _ = w.Write([]byte(`{"status_code":0}`))
		}
	}))
	defer srv.Close()

	cfg := WebConfig{
		Cookie:          "sessionid=abc; UIFID=u123",
		UserAgent:       abogusDefaultChromeUA,
		APIBaseURL:      srv.URL,
		CreatorBaseURL:  srv.URL,
		PassportBaseURL: srv.URL,
		IMBaseURL:       srv.URL,
		ImageXBaseURL:   srv.URL,
		VODBaseURL:      srv.URL,
	}
	tr := NewHTTPWebTransport(cfg, srv.Client(), &defaultWebSigner{
		ab: NewABogusSigner(WithABogusFixed(true)),
		xb: NewXBogusSigner("Chrome", true, true),
	}, time.Now)
	ctx := context.Background()

	if ok, err := tr.CheckSession(ctx); err != nil || !ok {
		t.Fatalf("CheckSession = %v, %v", ok, err)
	}
	if prof, err := tr.GetSelfProfile(ctx); err != nil || prof.Nickname != "Test Creator" {
		t.Fatalf("GetSelfProfile = %+v, %v", prof, err)
	}
	if feed, _, err := tr.ListFeed(ctx, "", "", "", "", 10, ""); err != nil || len(feed) != 1 || feed[0].AwemeID != "aw1" {
		t.Fatalf("ListFeed recommend = %+v, %v", feed, err)
	}
	if search, _, err := tr.ListFeed(ctx, "", "golang", "0", "0", 10, ""); err != nil || len(search) != 1 || search[0].AwemeID != "aw2" {
		t.Fatalf("ListFeed search = %+v, %v", search, err)
	}
	if aw, err := tr.CreateAweme(ctx, "video", "T", "D", []string{"vid1"}, []string{"go"}, 0, time.Time{}); err != nil || aw.AwemeID != "aw-new-1" {
		t.Fatalf("CreateAweme = %+v, %v", aw, err)
	}

	sts, err := tr.fetchUploadSTS(ctx)
	if err != nil || sts.SpaceName != "dy-space" {
		t.Fatalf("fetchUploadSTS = %+v, %v", sts, err)
	}
	applyQ := url.Values{"Action": {"ApplyImageUpload"}, "Version": {"2018-08-01"}, "ServiceId": {sts.SpaceName}}
	applyHdr := SignVolcRequest(sts.AccessKeyID, sts.SecretAccessKey, sts.SessionToken, http.MethodGet, applyQ, nil, time.Now(), VolcImageXService, VolcDefaultRegion)
	if err := tr.doVolc(ctx, http.MethodGet, srv.URL, applyQ, applyHdr, nil, nil); err != nil {
		t.Fatalf("doVolc ApplyImageUpload: %v", err)
	}

	mu.Lock()
	abCount := len(seenABogus)
	volcCount := len(seenVolcAuth)
	mu.Unlock()
	if abCount < 5 {
		t.Fatalf("expected >= 5 signed a_bogus calls, got %d", abCount)
	}
	if volcCount < 1 {
		t.Fatalf("expected >= 1 Volcengine SigV4 calls, got %d", volcCount)
	}

	errCases := []struct {
		code int
		want error
	}{
		{8, domain.ErrAuthRequired},
		{2154, domain.ErrPermissionDenied},
		{429, domain.ErrRateLimited},
		{404, domain.ErrNotFound},
		{500, domain.ErrUpstreamTemporary},
	}
	for _, tc := range errCases {
		mu.Lock()
		forceErr = tc.code
		mu.Unlock()
		_, err := tr.GetSelfProfile(ctx)
		if !errors.Is(err, tc.want) {
			t.Errorf("code=%d err=%v, want %v", tc.code, err, tc.want)
		}
	}
}

func TestDouyinPersonalLifecycleAndNoGoroutineLeak(t *testing.T) {
	before := runtime.NumGoroutine()
	drv, err := NewFactory().NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "dy-leak",
		Config:    map[string]any{"use_in_memory_transport": true},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := drv.(provider.AuthPort).WatchAuth(ctx, "s1")
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	<-ch
	cancel()
	for range ch {
	}
	if err := drv.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+1 {
		t.Fatalf("goroutine leak detected: before=%d after=%d", before, after)
	}
}

func TestDouyinCookieHotAuthAndPoller(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	mem := NewMemoryWebTransport(func() time.Time { return now })
	ctx := context.Background()
	_ = mem.Logout(ctx)

	drv, err := NewFactory(WithTransport(mem)).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "dy-hot-auth",
		ProviderType: ProviderType,
		Platform:     Platform,
		WriteEnabled: true,
		Config: map[string]any{
			"watch_users":           []string{"MS4wLjABAAAA_creator_alice"},
			"poll_interval_seconds": 1,
		},
	}, provider.HostServices{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	d := drv.(*Driver)
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Stop(ctx) }()

	rep := d.ResolveCapabilities(ctx)
	if rep.ActiveCaps.Len() != 3 || !rep.ActiveCaps.Has(capability.AuthQR) || !rep.ActiveCaps.Has(capability.AuthCode) {
		t.Fatalf("expected 3 active auth caps when unauthed, got %d (%v)", rep.ActiveCaps.Len(), rep.ActiveCaps.Strings())
	}

	ch, err := d.StartAuth(ctx, provider.StartAuthRequest{Method: "cookie"})
	if err != nil || ch.Kind != domain.AuthStepKindCookie {
		t.Fatalf("StartAuth(cookie) = %+v, %v", ch, err)
	}
	done, err := d.SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch.SessionID,
		Kind:      domain.AuthStepKindCookie,
		Secret:    "sessionid=hot-dy-cookie",
		Fields:    map[string]string{"ms_token": "ms-123", "sec_uid": "MS4wLjABAAAA_self_douyin"},
	})
	if err != nil || done.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("SubmitAuth = %+v, %v", done, err)
	}
	if got := d.ResolveCapabilities(ctx).ActiveCaps.Len(); got != 33 {
		t.Fatalf("expected 33 active caps after cookie login, got %d", got)
	}

	time.Sleep(50 * time.Millisecond)
	select {
	case ev := <-d.Events():
		t.Fatalf("unexpected baseline event: %+v", ev)
	default:
	}

	id := mem.SeedAweme(WebAweme{
		AwemeID:      "7400000000000009999",
		AuthorID:     "dy-user-1",
		AuthorSecUID: "MS4wLjABAAAA_creator_alice",
		AuthorName:   "Alice Creator",
		Desc:         "new douyin drop",
		CreatedAt:    now.Add(time.Minute),
	})
	d.poller.pollOnce(ctx)
	select {
	case ev := <-d.Events():
		if ev.Topic != domain.EventTopicInboundPublication || ev.Publication == nil || ev.Publication.PublicationID != id {
			t.Fatalf("unexpected polled event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for Douyin polled publication")
	}

	if err := d.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	d.mu.RLock()
	stopped := d.pollCancel == nil
	d.mu.RUnlock()
	if !stopped {
		t.Fatal("expected Logout to stop poller")
	}
	if got := d.ResolveCapabilities(ctx).ActiveCaps.Len(); got != 3 {
		t.Fatalf("expected 3 active caps after Logout, got %d", got)
	}
}

func TestDouyinNewEndpointsWire(t *testing.T) {
	var mu sync.Mutex
	seenPaths := make(map[string]bool)
	var seenDraftFlag bool
	var seenCookie string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenPaths[r.URL.Path] = true
		seenCookie = r.Header.Get("Cookie")
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/web/api/media/aweme/create_v2/":
			buf := new(strings.Builder)
			tmp := make([]byte, 4096)
			n, _ := r.Body.Read(tmp)
			buf.Write(tmp[:n])
			if strings.Contains(buf.String(), `"draft":1`) {
				mu.Lock()
				seenDraftFlag = true
				mu.Unlock()
			}
			_, _ = w.Write([]byte(`{"status_code":0,"aweme_id":"draft-1"}`))
		case "/aweme/v1/web/aweme/top/":
			_ = r.ParseForm()
			if r.FormValue("aweme_id") != "aw1" || r.FormValue("op") != "1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"status_code":0}`))
		case "/aweme/v1/web/comment/top/":
			_ = r.ParseForm()
			if r.FormValue("aweme_id") != "aw1" || r.FormValue("cid") != "c1" || r.FormValue("op") != "1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"status_code":0}`))
		case "/aweme/v1/web/commit/user/":
			_ = r.ParseForm()
			if r.FormValue("nickname") != "NewNick" || r.FormValue("signature") != "NewBio" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"status_code":0,"user":{"uid":"u1","sec_uid":"s1","nickname":"NewNick","signature":"NewBio"}}`))
		default:
			_, _ = w.Write([]byte(`{"status_code":0}`))
		}
	}))
	defer srv.Close()

	cfg := WebConfig{
		UserAgent:       abogusDefaultChromeUA,
		APIBaseURL:      srv.URL,
		CreatorBaseURL:  srv.URL,
		PassportBaseURL: srv.URL,
		IMBaseURL:       srv.URL,
		ImageXBaseURL:   srv.URL,
		VODBaseURL:      srv.URL,
	}
	tr := NewHTTPWebTransport(cfg, srv.Client(), &defaultWebSigner{
		ab: NewABogusSigner(WithABogusFixed(true)),
		xb: NewXBogusSigner("Chrome", true, true),
	}, time.Now)
	ctx := context.Background()

	if err := tr.SetCredentials(ctx, WebCredentials{Cookie: "sessionid=wire", MSToken: "ms-wire", SecUID: "s1"}); err != nil {
		t.Fatal(err)
	}
	draft, err := tr.SaveDraft(ctx, "video", "T", "D", []string{"vid1"}, []string{"go"}, 0)
	if err != nil || draft.AwemeID != "draft-1" || draft.Status != "draft" {
		t.Fatalf("SaveDraft = %+v, %v", draft, err)
	}
	if aw, err := tr.PinAweme(ctx, "aw1", true); err != nil || !aw.Pinned {
		t.Fatalf("PinAweme = %+v, %v", aw, err)
	}
	if cmt, err := tr.PinComment(ctx, "aw1", "c1", true); err != nil || !cmt.Pinned {
		t.Fatalf("PinComment = %+v, %v", cmt, err)
	}
	prof, err := tr.UpdateSelfProfile(ctx, "NewNick", "NewBio", "")
	if err != nil || prof.Nickname != "NewNick" {
		t.Fatalf("UpdateSelfProfile = %+v, %v", prof, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !seenDraftFlag || seenCookie != "sessionid=wire" {
		t.Fatalf("expected draft=1 and hot-injected cookie, draft=%v cookie=%q", seenDraftFlag, seenCookie)
	}
	for _, p := range []string{"/web/api/media/aweme/create_v2/", "/aweme/v1/web/aweme/top/", "/aweme/v1/web/comment/top/", "/aweme/v1/web/commit/user/"} {
		if !seenPaths[p] {
			t.Errorf("expected path %s to be called", p)
		}
	}
}

func TestDouyinPersonalListFeedWatch(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryWebTransport(time.Now)
	drv, err := NewFactory(WithTransport(mem)).NewDriver(ctx, provider.AccountConfig{
		AccountID: "dy-watch",
		Config: map[string]any{
			"cookie":      "sessionid=ok",
			"watch_users": []string{"MS4wLjABAAAA_creator_alice"},
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()
	res, err := drv.(provider.FeedPort).ListFeed(ctx, provider.ListFeedRequest{FeedKind: "watch"})
	if err != nil || len(res.Items) == 0 {
		t.Fatalf("expected FeedKind=watch to aggregate watch_users, got %+v err=%v", res, err)
	}
}
