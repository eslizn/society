package wechatoa

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/testing/societytest"
)

type wcMockServer struct {
	mu           sync.Mutex
	tokenFetches atomic.Int32
	lastPayload  map[string]map[string]any
	forceHTTP    int
	forceErrCode int
	forceErrMsg  string
	expireOnce   bool
	captureMedia bool
	mediaBytes   []byte
}

func newWCMockServer() (*wcMockServer, *httptest.Server) {
	m := &wcMockServer{
		lastPayload: make(map[string]map[string]any),
		mediaBytes:  []byte("PNG-RAW-DATA"),
	}
	srv := httptest.NewServer(http.HandlerFunc(m.handle))
	return m, srv
}

func (m *wcMockServer) handle(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/cgi-bin/token" {
		n := m.tokenFetches.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": fmt.Sprintf("wc-token-%d", n),
			"expires_in":   7200,
		})
		return
	}

	m.mu.Lock()
	if m.expireOnce {
		m.expireOnce = false
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 42001, "errmsg": "access_token expired"})
		return
	}
	forceHTTP := m.forceHTTP
	forceErrCode := m.forceErrCode
	forceErrMsg := m.forceErrMsg
	captureMedia := m.captureMedia
	m.mu.Unlock()

	if forceHTTP > 0 || forceErrCode != 0 {
		w.Header().Set("Content-Type", "application/json")
		if forceHTTP > 0 {
			w.WriteHeader(forceHTTP)
		}
		if forceErrCode != 0 {
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": forceErrCode, "errmsg": forceErrMsg})
		}
		return
	}

	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 {
			var body map[string]any
			if json.Unmarshal(raw, &body) == nil {
				m.mu.Lock()
				m.lastPayload[p] = body
				m.mu.Unlock()
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	switch p {
	case "/cgi-bin/message/custom/send",
		"/cgi-bin/user/info/updateremark",
		"/cgi-bin/freepublish/delete",
		"/cgi-bin/comment/reply/add",
		"/cgi-bin/comment/delete",
		"/cgi-bin/comment/markelect",
		"/cgi-bin/comment/unmarkelect":
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	case "/cgi-bin/user/get":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total":       2,
			"count":       2,
			"data":        map[string]any{"openid": []string{"oUser1", "oUser2"}},
			"next_openid": "oUser2",
		})
	case "/cgi-bin/user/info":
		oid := r.URL.Query().Get("openid")
		if oid == "tck-nonexistent-contact-id" {
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 40003, "errmsg": "invalid openid"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subscribe":  1,
			"openid":     oid,
			"nickname":   "WeChat Fan",
			"remark":     "VIP",
			"headimgurl": "https://wx.qlogo.cn/avatar.jpg",
			"tagid_list": []int64{101, 102},
		})
	case "/cgi-bin/draft/add":
		_ = json.NewEncoder(w).Encode(map[string]any{"media_id": "draft-media-001"})
	case "/cgi-bin/freepublish/submit":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"errcode":     0,
			"errmsg":      "ok",
			"publish_id":  "pub-1001",
			"msg_data_id": "msgdata-2002",
		})
	case "/cgi-bin/freepublish/get":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"publish_id":     "pub-1001",
			"publish_status": 0,
			"article_id":     "article-3003",
			"article_detail": map[string]any{
				"count": 1,
				"item": []map[string]any{
					{"idx": 1, "article_url": "https://mp.weixin.qq.com/s/test-article"},
				},
			},
		})
	case "/cgi-bin/comment/list":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"errcode": 0,
			"total":   1,
			"comment": []map[string]any{
				{
					"user_comment_id": 888,
					"openid":          "oUser1",
					"create_time":     1735000000,
					"content":         "Great article!",
					"comment_type":    0,
				},
			},
		})
	case "/cgi-bin/material/add_material":
		if err := r.ParseMultipartForm(8 << 20); err == nil && captureMedia {
			if f, _, err := r.FormFile("media"); err == nil {
				if b, err := io.ReadAll(f); err == nil {
					m.mu.Lock()
					m.mediaBytes = b
					m.mu.Unlock()
				}
				_ = f.Close()
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"media_id": "perm-media-777",
			"url":      "https://mmbiz.qpic.cn/test.png",
		})
	case "/cgi-bin/material/get_material":
		m.mu.Lock()
		data := append([]byte(nil), m.mediaBytes...)
		m.mu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		_, _ = w.Write(data)
	case "/datacube/getusersummary":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"list": []map[string]any{
				{"ref_date": "2026-12-23", "user_source": 0, "new_user": 15, "cancel_user": 3},
			},
		})
	case "/datacube/getarticlesummary":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"list": []map[string]any{
				{
					"ref_date":            "2026-12-23",
					"msgid":               "msgdata-2002",
					"title":               "Society v2 Architecture",
					"int_page_read_user":  120,
					"int_page_read_count": 210,
					"ori_page_read_user":  30,
					"share_user":          18,
					"share_count":         22,
					"add_to_fav_user":     9,
				},
			},
		})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func encryptTestWeChatXML(t *testing.T, aesKey43, appID string, plainXML []byte) string {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(aesKey43 + "=")
	if err != nil {
		t.Fatalf("decode aes key: %v", err)
	}
	var buf bytes.Buffer
	buf.WriteString("1234567890abcdef") // 16-byte random prefix
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(plainXML)))
	buf.Write(lenBuf[:])
	buf.Write(plainXML)
	buf.WriteString(appID)

	// PKCS#7 pad to 32-byte block
	padLen := 32 - (buf.Len() % 32)
	if padLen == 0 {
		padLen = 32
	}
	buf.Write(bytes.Repeat([]byte{byte(padLen)}, padLen))

	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes cipher: %v", err)
	}
	plain := buf.Bytes()
	out := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, key[:aes.BlockSize]).CryptBlocks(out, plain)
	return base64.StdEncoding.EncodeToString(out)
}

func TestWeChatOATokenCachingAndLifecycle(t *testing.T) {
	mockSrv, srv := newWCMockServer()
	defer srv.Close()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	factory := NewFactory(WithHTTPClient(srv.Client()))
	desc := factory.Descriptor()
	if desc.Type != ProviderType || desc.Platform != Platform {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}
	secrets := provider.SecretFieldNames(desc.ConfigSchema)
	if !secrets["app_secret"] || !secrets["webhook_token"] || !secrets["encoding_aes_key"] {
		t.Fatalf("expected secret fields in ConfigSchema, got %v", secrets)
	}

	ctx := context.Background()
	drv, err := factory.NewDriver(ctx, provider.AccountConfig{
		AccountID: "wx-oa-1",
		Config: map[string]any{
			"app_id":       "wx1234567890",
			"app_secret":   "sec-abcdef",
			"api_base_url": srv.URL,
		},
	}, provider.HostServices{Now: nowFn})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("idempotent Start: %v", err)
	}
	if mockSrv.tokenFetches.Load() != 1 {
		t.Fatalf("expected 1 initial token fetch, got %d", mockSrv.tokenFetches.Load())
	}

	// Multiple calls within expiry window reuse cached token.
	msgPort := drv.(provider.MessagingPort)
	if _, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{TargetID: "oUser1", Kind: domain.MessageKindText, Text: "hi"}); err != nil {
		t.Fatalf("SendMessage 1: %v", err)
	}
	if _, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{TargetID: "oUser1", Kind: domain.MessageKindText, Text: "hi2"}); err != nil {
		t.Fatalf("SendMessage 2: %v", err)
	}
	if mockSrv.tokenFetches.Load() != 1 {
		t.Fatalf("expected cached token reuse, fetches=%d", mockSrv.tokenFetches.Load())
	}

	// Advance clock past 7200s - 60s safety margin -> triggers automatic refresh.
	advance(2 * time.Hour)
	if _, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{TargetID: "oUser1", Kind: domain.MessageKindText, Text: "after expiry"}); err != nil {
		t.Fatalf("SendMessage after expiry: %v", err)
	}
	if mockSrv.tokenFetches.Load() != 2 {
		t.Fatalf("expected automatic token refresh on expiry, fetches=%d", mockSrv.tokenFetches.Load())
	}

	// Server returning 42001 expired triggers single transparent retry.
	mockSrv.mu.Lock()
	mockSrv.expireOnce = true
	mockSrv.mu.Unlock()
	if _, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{TargetID: "oUser1", Kind: domain.MessageKindText, Text: "retry 42001"}); err != nil {
		t.Fatalf("SendMessage with 42001 retry: %v", err)
	}
	if mockSrv.tokenFetches.Load() != 3 {
		t.Fatalf("expected transparent refresh on 42001, fetches=%d", mockSrv.tokenFetches.Load())
	}

	if err := drv.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := drv.Stop(ctx); err != nil {
		t.Fatalf("idempotent Stop: %v", err)
	}
	if rep := drv.ResolveCapabilities(ctx); rep.ActiveCaps.Len() != 0 {
		t.Fatalf("expected empty ActiveCaps after Stop")
	}
}

func TestWeChatOAAllPortsAndWebhooks(t *testing.T) {
	mockSrv, srv := newWCMockServer()
	defer srv.Close()

	aesKeyRaw := bytes.Repeat([]byte{0x42}, 32)
	aesKey43 := strings.TrimRight(base64.StdEncoding.EncodeToString(aesKeyRaw), "=")

	factory := NewFactory(WithHTTPClient(srv.Client()))
	ctx := context.Background()
	drv, err := factory.NewDriver(ctx, provider.AccountConfig{
		AccountID: "wx-oa-ports",
		Config: map[string]any{
			"app_id":           "wx999999",
			"app_secret":       "sec-999999",
			"webhook_token":    "my-wx-token",
			"encoding_aes_key": aesKey43,
			"api_base_url":     srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer drv.Stop(ctx)

	if !drv.ResolveCapabilities(ctx).Has(capability.PublishArticleHTML) {
		t.Fatalf("expected publish.article_html active")
	}

	// 1. DirectoryPort
	dirPort := drv.(provider.DirectoryPort)
	targets, err := dirPort.ListTargets(ctx, provider.ListTargetsRequest{})
	if err != nil || len(targets.Targets) != 2 {
		t.Fatalf("ListTargets: %+v, err=%v", targets, err)
	}
	contact, err := dirPort.GetContact(ctx, "oUser1")
	if err != nil || contact.Name != "WeChat Fan" || contact.Alias != "VIP" {
		t.Fatalf("GetContact: %+v, err=%v", contact, err)
	}
	aliased, err := dirPort.SetContactAlias(ctx, "oUser1", "Partner")
	if err != nil || aliased.Alias != "Partner" {
		t.Fatalf("SetContactAlias: %+v, err=%v", aliased, err)
	}
	syncRes, err := dirPort.SyncDirectory(ctx, provider.SyncDirectoryRequest{IncludeContacts: true})
	if err != nil || syncRes.ContactsSynced != 2 {
		t.Fatalf("SyncDirectory: %+v, err=%v", syncRes, err)
	}

	// 2. MediaPort
	mediaPort := drv.(provider.MediaPort)
	uploaded, err := mediaPort.UploadMedia(ctx, provider.UploadMediaRequest{
		Ref: domain.MediaRef{
			InlineBytes: []byte("fake-png-bytes"),
			Filename:    "cover.png",
			MimeType:    "image/png",
		},
	})
	if err != nil {
		t.Fatalf("UploadMedia: %v", err)
	}
	mid, _ := uploaded.Extras.GetString("wechat.media_id")
	if mid != "perm-media-777" {
		t.Fatalf("expected wechat.media_id=perm-media-777, got %q", mid)
	}
	rc, meta, err := mediaPort.DownloadMedia(ctx, uploaded)
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}
	data, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(data) != "PNG-RAW-DATA" || meta.MimeType != "image/png" {
		t.Fatalf("DownloadMedia mismatch: %q %+v", string(data), meta)
	}

	// 3. PublishingPort (Draft + FreePublish + Status + Delete)
	pubPort := drv.(provider.PublishingPort)
	draft, err := pubPort.SaveDraft(ctx, provider.SaveDraftRequest{
		Kind:  domain.ContentKindArticle,
		Title: "Society v2 Deep Dive",
		Body:  "<h1>Hello WeChat</h1><p>Content</p>",
		Extras: domain.Extras{
			"wechat.thumb_media_id": mid,
			"wechat.author":         "Society Team",
			"wechat.digest":         "Architecture overview",
		},
	})
	if err != nil || draft.DraftID != "draft-media-001" {
		t.Fatalf("SaveDraft: %+v, err=%v", draft, err)
	}
	mockSrv.mu.Lock()
	articles, _ := mockSrv.lastPayload["/cgi-bin/draft/add"]["articles"].([]any)
	mockSrv.mu.Unlock()
	if len(articles) != 1 {
		t.Fatalf("expected 1 article in draft payload, got %+v", articles)
	}

	pub, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{
		DraftID: draft.DraftID,
		Kind:    domain.ContentKindArticle,
		Title:   "Society v2 Deep Dive",
	})
	if err != nil || pub.PublicationID != "pub-1001" || pub.RemoteID != "msgdata-2002" {
		t.Fatalf("PublishContent: %+v, err=%v", pub, err)
	}
	st, err := pubPort.GetPublishStatus(ctx, pub.PublicationID)
	if err != nil || st.Status != domain.PublishStatusPublished || st.RemoteURL != "https://mp.weixin.qq.com/s/test-article" {
		t.Fatalf("GetPublishStatus: %+v, err=%v", st, err)
	}
	if err := pubPort.DeletePublication(ctx, provider.DeletePublicationRequest{RemoteID: st.RemoteID}); err != nil {
		t.Fatalf("DeletePublication: %v", err)
	}

	// 4. EngagementPort (List, Reply, Pin/MarkElect, Delete)
	engPort := drv.(provider.EngagementPort)
	comments, err := engPort.ListComments(ctx, provider.ListCommentsRequest{ContentID: "msgdata-2002"})
	if err != nil || len(comments.Comments) != 1 || comments.Comments[0].CommentID != "888" {
		t.Fatalf("ListComments: %+v, err=%v", comments, err)
	}
	if _, err := engPort.ReplyComment(ctx, provider.ReplyCommentRequest{ContentID: "msgdata-2002", ParentCommentID: "888", Text: "Thanks!"}); err != nil {
		t.Fatalf("ReplyComment: %v", err)
	}
	if pinned, err := engPort.PinComment(ctx, provider.PinCommentRequest{ContentID: "msgdata-2002", CommentID: "888", Pinned: true}); err != nil || !pinned.Pinned {
		t.Fatalf("PinComment: %+v, err=%v", pinned, err)
	}
	if err := engPort.DeleteComment(ctx, provider.DeleteCommentRequest{ContentID: "msgdata-2002", CommentID: "888"}); err != nil {
		t.Fatalf("DeleteComment: %v", err)
	}

	// 5. AnalyticsPort
	anaPort := drv.(provider.AnalyticsPort)
	accMetrics, err := anaPort.GetAccountMetrics(ctx, provider.GetAccountMetricsRequest{})
	if err != nil || accMetrics.Counters["net_user"] != 12 {
		t.Fatalf("GetAccountMetrics: %+v, err=%v", accMetrics, err)
	}
	cntMetrics, err := anaPort.GetContentMetrics(ctx, provider.GetContentMetricsRequest{ContentID: "msgdata-2002"})
	if err != nil || cntMetrics.Counters["int_page_read_user"] != 120 || cntMetrics.Counters["share_count"] != 22 {
		t.Fatalf("GetContentMetrics: %+v, err=%v", cntMetrics, err)
	}

	// 6. WebhookInboundPort: GET echostr handshake + SHA-1 check + POST XML + AES XML
	whPort := drv.(provider.WebhookInboundPort)
	ts, nonce := "1735000000", "987654"
	sig := computeWeChatSignature("my-wx-token", ts, nonce)

	// Invalid signature -> ErrPermissionDenied
	if _, err := whPort.HandleWebhook(ctx, provider.WebhookRequest{
		Method: http.MethodGet,
		Query: map[string][]string{
			"signature": {"bad-sig"},
			"timestamp": {ts},
			"nonce":     {nonce},
			"echostr":   {"echo123"},
		},
	}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for bad webhook signature, got %v", err)
	}

	// Valid GET handshake returns echostr
	hsResp, err := whPort.HandleWebhook(ctx, provider.WebhookRequest{
		Method: http.MethodGet,
		Query: map[string][]string{
			"signature": {sig},
			"timestamp": {ts},
			"nonce":     {nonce},
			"echostr":   {"echo123"},
		},
	})
	if err != nil || hsResp.StatusCode != http.StatusOK || string(hsResp.Body) != "echo123" {
		t.Fatalf("GET handshake failed: %+v, err=%v", hsResp, err)
	}

	// Valid POST plaintext XML message
	xmlMsg := `<xml><ToUserName><![CDATA[gh_test]]></ToUserName><FromUserName><![CDATA[oUser1]]></FromUserName><CreateTime>1735000050</CreateTime><MsgType><![CDATA[text]]></MsgType><Content><![CDATA[hello oa]]></Content><MsgId>123456789</MsgId></xml>`
	postResp, err := whPort.HandleWebhook(ctx, provider.WebhookRequest{
		Method: http.MethodPost,
		Query: map[string][]string{
			"signature": {sig},
			"timestamp": {ts},
			"nonce":     {nonce},
		},
		Body: []byte(xmlMsg),
	})
	if err != nil || string(postResp.Body) != "success" {
		t.Fatalf("POST XML webhook failed: %+v, err=%v", postResp, err)
	}
	select {
	case ev := <-drv.Events():
		if ev.Topic != "event.inbound.message" || ev.Message == nil || ev.Message.Text != "hello oa" || ev.Message.SenderID != "oUser1" {
			t.Fatalf("unexpected XML message event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for XML event")
	}

	// Valid POST AES-encrypted XML event
	innerXML := []byte(`<xml><ToUserName><![CDATA[gh_test]]></ToUserName><FromUserName><![CDATA[oUser2]]></FromUserName><CreateTime>1735000099</CreateTime><MsgType><![CDATA[event]]></MsgType><Event><![CDATA[subscribe]]></Event></xml>`)
	encB64 := encryptTestWeChatXML(t, aesKey43, "wx999999", innerXML)
	msgSig := computeWeChatSignature("my-wx-token", ts, nonce, encB64)
	encBody := fmt.Sprintf(`<xml><ToUserName><![CDATA[gh_test]]></ToUserName><Encrypt><![CDATA[%s]]></Encrypt></xml>`, encB64)
	if _, err := whPort.HandleWebhook(ctx, provider.WebhookRequest{
		Method: http.MethodPost,
		Query: map[string][]string{
			"msg_signature": {msgSig},
			"timestamp":     {ts},
			"nonce":         {nonce},
		},
		Body: []byte(encBody),
	}); err != nil {
		t.Fatalf("POST encrypted XML webhook failed: %v", err)
	}
	select {
	case ev := <-drv.Events():
		if ev.Topic != "event.system" || ev.TargetID != "oUser2" {
			t.Fatalf("unexpected encrypted event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for encrypted XML event")
	}

	// 7. Error mapping checks
	msgPort := drv.(provider.MessagingPort)
	errCases := []struct {
		name      string
		httpCode  int
		errCode   int
		errMsg    string
		want      error
		retryable bool
	}{
		{"48h-window", 200, 45015, "response out of time limit", domain.ErrPermissionDenied, false},
		{"rate-limit", 200, 45009, "api freq out of limit", domain.ErrRateLimited, true},
		{"not-found", 200, 40007, "invalid media_id", domain.ErrNotFound, false},
		{"system-busy", 200, -1, "system busy", domain.ErrUpstreamTemporary, true},
		{"http-503", 503, 0, "service unavailable", domain.ErrUpstreamTemporary, true},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			mockSrv.mu.Lock()
			mockSrv.forceHTTP = tc.httpCode
			mockSrv.forceErrCode = tc.errCode
			mockSrv.forceErrMsg = tc.errMsg
			mockSrv.mu.Unlock()

			_, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{TargetID: "oUser1", Kind: domain.MessageKindText, Text: "err test"})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if domain.IsRetryable(err) != tc.retryable {
				t.Fatalf("retryable=%v, want %v", domain.IsRetryable(err), tc.retryable)
			}
		})
	}
}

func TestWeChatOATCK(t *testing.T) {
	mockSrv, srv := newWCMockServer()
	defer srv.Close()
	mockSrv.captureMedia = true

	token := "tck-wx-token"
	ts, nonce := "1735000000", "555666"
	sig := computeWeChatSignature(token, ts, nonce)
	xmlBody := []byte(`<xml><ToUserName><![CDATA[gh_tck]]></ToUserName><FromUserName><![CDATA[oUser1]]></FromUserName><CreateTime>1735000050</CreateTime><MsgType><![CDATA[text]]></MsgType><Content><![CDATA[hello tck]]></Content><MsgId>99999</MsgId></xml>`)

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewFactory(WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "tck-wechat-oa",
			Config: map[string]any{
				"app_id":        "wx-tck-app",
				"app_secret":    "wx-tck-secret",
				"webhook_token": token,
				"api_base_url":  srv.URL,
			},
		},
		TargetID:       "oUser1",
		SecondTargetID: "oUser2",
		ContactID:      "oUser1",
		ContentID:      "msgdata-2002",
		WebhookRequest: &provider.WebhookRequest{
			Method: http.MethodPost,
			Query: map[string][]string{
				"signature": {sig},
				"timestamp": {ts},
				"nonce":     {nonce},
			},
			Body: xmlBody,
		},
		ExpectWebhookEvent: true,
	})
}

func TestWeChatOAEncryptedWebhookRequiresMsgSignature(t *testing.T) {
	_, srv := newWCMockServer()
	defer srv.Close()

	ctx := context.Background()
	token := "my-wx-token"
	aesKey43 := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "wx-enc-sig",
		Config: map[string]any{
			"app_id":           "wx999999",
			"app_secret":       "wx-secret",
			"webhook_token":    token,
			"encoding_aes_key": aesKey43,
			"api_base_url":     srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	ts, nonce := "1735000000", "112233"
	innerXML := []byte(`<xml><ToUserName><![CDATA[gh_test]]></ToUserName><FromUserName><![CDATA[oUser2]]></FromUserName><CreateTime>1735000099</CreateTime><MsgType><![CDATA[text]]></MsgType><Content><![CDATA[hi]]></Content></xml>`)
	encB64 := encryptTestWeChatXML(t, aesKey43, "wx999999", innerXML)
	encBody := fmt.Sprintf(`<xml><ToUserName><![CDATA[gh_test]]></ToUserName><Encrypt><![CDATA[%s]]></Encrypt></xml>`, encB64)
	plainSig := computeWeChatSignature(token, ts, nonce)

	whPort := drv.(provider.WebhookInboundPort)
	if _, err := whPort.HandleWebhook(ctx, provider.WebhookRequest{
		Method: http.MethodPost,
		Query: map[string][]string{
			"signature": {plainSig},
			"timestamp": {ts},
			"nonce":     {nonce},
		},
		Body: []byte(encBody),
	}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied when msg_signature is missing on encrypted XML, got %v", err)
	}
}
