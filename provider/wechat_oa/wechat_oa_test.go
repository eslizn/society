package wechatoa_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	wechatoa "github.com/eslizn/society/provider/wechat_oa"
	"github.com/eslizn/society/testing/societytest"
)

func newMockWeChatOAServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/cgi-bin/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-1", "expires_in": 7200})
		case "/cgi-bin/user/get":
			_ = json.NewEncoder(w).Encode(map[string]any{"total": 1, "count": 1, "data": map[string]any{"openid": []string{"openid-1"}}})
		case "/cgi-bin/user/info":
			_ = json.NewEncoder(w).Encode(map[string]any{"subscribe": 1, "openid": "openid-1", "nickname": "Alice"})
		case "/cgi-bin/draft/add":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_id": "draft-1"})
		case "/cgi-bin/draft/delete", "/cgi-bin/message/custom/send", "/cgi-bin/user/info/updateremark", "/cgi-bin/tags/delete", "/cgi-bin/tags/members/batchtagging":
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "errmsg": "ok"})
		case "/cgi-bin/freepublish/submit":
			_ = json.NewEncoder(w).Encode(map[string]any{"publish_id": "pub-1", "msg_data_id": "msg-1"})
		case "/cgi-bin/freepublish/get":
			_ = json.NewEncoder(w).Encode(map[string]any{"publish_id": "pub-1", "publish_status": 0, "article_id": "art-1"})
		case "/cgi-bin/freepublish/batchget":
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 1, "item_count": 1, "item": []map[string]any{{"article_id": "art-1", "update_time": 1700000000, "content": map[string]any{"news_item": []map[string]any{{"title": "Hello", "content": "<p>hi</p>", "url": "https://mp.weixin.qq.com/s/1"}}}}}})
		case "/cgi-bin/comment/list":
			_ = json.NewEncoder(w).Encode(map[string]any{"total": 1, "comment": []map[string]any{{"user_comment_id": 11, "openid": "openid-1", "content": "hi"}}})
		case "/cgi-bin/tags/get":
			_ = json.NewEncoder(w).Encode(map[string]any{"tags": []map[string]any{{"id": 2, "name": "VIP", "count": 1}}})
		case "/cgi-bin/tags/create":
			_ = json.NewEncoder(w).Encode(map[string]any{"tag": map[string]any{"id": 3, "name": "New"}})
		case "/cgi-bin/material/add_material":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_id": "mat-1", "url": "https://mmbiz.qpic.cn/1"})
		case "/datacube/getusersummary":
			_ = json.NewEncoder(w).Encode(map[string]any{"list": []map[string]any{{"ref_date": "2026-12-01", "new_user": 5, "cancel_user": 1}}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "errmsg": "ok"})
		}
	}))
}

func TestWeChatOATCK(t *testing.T) {
	srv := newMockWeChatOAServer(t)
	defer srv.Close()

	parts := []string{"tok", "123", "abc"}
	slices.Sort(parts)
	sum := sha1.Sum([]byte(strings.Join(parts, "")))
	sig := hex.EncodeToString(sum[:])

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: wechatoa.NewFactory(wechatoa.WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "wc-oa-1",
			Config: map[string]any{
				"app_id":        "wx123",
				"app_secret":    "sec",
				"webhook_token": "tok",
				"api_base_url":  srv.URL,
			},
		},
		TargetSubject: domain.UserSubject("openid-1"),
		ContentSubj:   domain.PublicationSubject("pub-1", ""),
		WebhookRequest: &provider.WebhookRequest{
			Method: http.MethodPost,
			Query:  map[string][]string{"signature": {sig}, "timestamp": {"123"}, "nonce": {"abc"}},
			Body:   []byte(`<xml><ToUserName>gh_1</ToUserName><FromUserName>openid-1</FromUserName><CreateTime>1700000000</CreateTime><MsgType>text</MsgType><Content>hi</Content><MsgId>1</MsgId></xml>`),
		},
	})
}

func signWeChat(parts ...string) string {
	sorted := slices.Clone(parts)
	slices.Sort(sorted)
	sum := sha1.Sum([]byte(strings.Join(sorted, "")))
	return hex.EncodeToString(sum[:])
}

func encryptWeChatXML(t *testing.T, aesKeyB64, appID string, xmlBody []byte) string {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(aesKeyB64 + "=")
	if err != nil || len(key) != 32 {
		t.Fatalf("decode aes key: %v len=%d", err, len(key))
	}
	var raw bytes.Buffer
	raw.WriteString("0123456789abcdef") // 16-byte random prefix
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(xmlBody)))
	raw.Write(lenBuf[:])
	raw.Write(xmlBody)
	raw.WriteString(appID)
	pad := 32 - (raw.Len() % 32)
	for range pad {
		raw.WriteByte(byte(pad))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	dst := make([]byte, raw.Len())
	cipher.NewCBCEncrypter(block, key[:aes.BlockSize]).CryptBlocks(dst, raw.Bytes())
	return base64.StdEncoding.EncodeToString(dst)
}

func TestWeChatOAFixes(t *testing.T) {
	ctx := context.Background()
	var gotCommentIdx int64
	var gotBeginDate, gotEndDate string
	var downURL string
	const aesKeyB64 = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-1", "expires_in": 7200})
		case "/cgi-bin/comment/list":
			var req struct {
				Index int64 `json:"index"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotCommentIdx = req.Index
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"total": 0, "comment": []any{}})
		case "/cgi-bin/material/get_material":
			var req struct {
				MediaID string `json:"media_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			if req.MediaID == "temp-1" || req.MediaID == "temp-video" {
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 40007, "errmsg": "invalid media_id"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"down_url": downURL})
		case "/cgi-bin/media/get":
			if r.URL.Query().Get("media_id") == "temp-video" {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"video_url": downURL})
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("temp-media-bytes"))
		case "/media/video.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("down-url-bytes"))
		case "/datacube/getarticlesummary":
			var req struct {
				BeginDate string `json:"begin_date"`
				EndDate   string `json:"end_date"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotBeginDate = req.BeginDate
			gotEndDate = req.EndDate
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"list": []any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	downURL = srv.URL + "/media/video.mp4"

	// 1. Default factory (no WithHTTPClient) blocks loopback SSRF in UploadMedia and down_url DownloadMedia.
	defaultDrv, err := wechatoa.NewFactory().NewDriver(ctx, provider.AccountConfig{
		AccountID: "wc-ssrf",
		Config:    map[string]any{"app_id": "wx123", "app_secret": "sec", "api_base_url": srv.URL},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver(default): %v", err)
	}
	if err := defaultDrv.Start(ctx); err != nil {
		t.Fatalf("Start(default): %v", err)
	}
	defer func() { _ = defaultDrv.Stop(ctx) }()

	if _, err := defaultDrv.(provider.MediaPort).UploadMedia(ctx, provider.UploadMediaRequest{
		Ref: domain.MediaRef{RemoteURL: downURL, Filename: "v.mp4", MimeType: "video/mp4"},
	}); err == nil {
		t.Fatalf("expected default factory UploadMedia(loopback) to be blocked")
	}
	if _, _, err := defaultDrv.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{ProviderMediaID: "perm-video"}); err == nil {
		t.Fatalf("expected default factory DownloadMedia(down_url loopback) to be blocked")
	}

	// 2. Start failure without credentials keeps Stopped state (0 active caps).
	badDrv, _ := wechatoa.NewFactory(wechatoa.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "wc-bad",
		Config:    map[string]any{"api_base_url": srv.URL},
	}, provider.HostServices{})
	if err := badDrv.Start(ctx); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for missing creds, got %v", err)
	}
	if badDrv.Health(ctx).Status != domain.AccountStatusStopped || badDrv.ResolveCapabilities(ctx).ActiveCaps.Len() != 0 {
		t.Fatalf("failed Start must stay Stopped with 0 active caps: health=%+v caps=%d", badDrv.Health(ctx), badDrv.ResolveCapabilities(ctx).ActiveCaps.Len())
	}

	// 3. Functional checks with explicit custom HTTP client.
	drv, err := wechatoa.NewFactory(wechatoa.WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "wc-ok",
		Config: map[string]any{
			"app_id":           "wx123",
			"app_secret":       "sec",
			"webhook_token":    "tok",
			"encoding_aes_key": aesKeyB64,
			"api_base_url":     srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	// ListComments passes wechat.article_index.
	if _, err := drv.(provider.ContentPort).ListComments(ctx, provider.ListCommentsRequest{
		Target: domain.PublicationSubject("msg-1", ""),
		Extras: domain.Extras{"wechat.article_index": int64(2)},
	}); err != nil {
		t.Fatalf("ListComments: %v", err)
	}
	if gotCommentIdx != 2 {
		t.Fatalf("ListComments index = %d, want 2", gotCommentIdx)
	}

	// DownloadMedia falls back to /cgi-bin/media/get for temporary media IDs.
	rc, meta, err := drv.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{ProviderMediaID: "temp-1"})
	if err != nil {
		t.Fatalf("DownloadMedia(temp-1): %v", err)
	}
	body, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(body) != "temp-media-bytes" || meta.MimeType != "image/jpeg" {
		t.Fatalf("unexpected temp media response: body=%q meta=%+v", body, meta)
	}

	// DownloadMedia follows down_url when get_material returns JSON down_url.
	rc, meta, err = drv.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{ProviderMediaID: "perm-video"})
	if err != nil {
		t.Fatalf("DownloadMedia(perm-video): %v", err)
	}
	body, _ = io.ReadAll(rc)
	_ = rc.Close()
	if string(body) != "down-url-bytes" || meta.MimeType != "video/mp4" {
		t.Fatalf("unexpected down_url response: body=%q meta=%+v", body, meta)
	}

	// UploadMedia with BlobSHA256 and nil OpenMedia returns ErrAccountNotReady (no panic).
	if _, err := drv.(provider.MediaPort).UploadMedia(ctx, provider.UploadMediaRequest{
		Ref: domain.MediaRef{BlobSHA256: strings.Repeat("a", 64), Filename: "b.png", MimeType: "image/png"},
	}); !errors.Is(err, domain.ErrAccountNotReady) {
		t.Fatalf("expected ErrAccountNotReady for nil OpenMedia, got %v", err)
	}

	// ListComments accepts json.Number for wechat.article_index.
	if _, err := drv.(provider.ContentPort).ListComments(ctx, provider.ListCommentsRequest{
		Target: domain.PublicationSubject("msg-1", ""),
		Extras: domain.Extras{"wechat.article_index": json.Number("3")},
	}); err != nil {
		t.Fatalf("ListComments(json.Number): %v", err)
	}
	if gotCommentIdx != 3 {
		t.Fatalf("ListComments json.Number index = %d, want 3", gotCommentIdx)
	}

	// DownloadMedia follows video_url returned by temporary /cgi-bin/media/get.
	rc, meta, err = drv.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{ProviderMediaID: "temp-video"})
	if err != nil {
		t.Fatalf("DownloadMedia(temp-video): %v", err)
	}
	body, _ = io.ReadAll(rc)
	_ = rc.Close()
	if string(body) != "down-url-bytes" || meta.MimeType != "video/mp4" {
		t.Fatalf("unexpected temp video_url response: body=%q meta=%+v", body, meta)
	}

	// GetMetrics(SubjectPublication) sends begin_date == end_date.
	if _, err := drv.(provider.InsightPort).GetMetrics(ctx, provider.GetMetricsRequest{
		Subject: domain.PublicationSubject("art-1", ""),
		Since:   time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Until:   time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("GetMetrics: %v", err)
	}
	if gotBeginDate != "2026-12-10" || gotEndDate != "2026-12-10" {
		t.Fatalf("getarticlesummary range = %s..%s, want 2026-12-10..2026-12-10", gotBeginDate, gotEndDate)
	}

	// GetMetrics with only Since set uses Since for both begin_date and end_date.
	if _, err := drv.(provider.InsightPort).GetMetrics(ctx, provider.GetMetricsRequest{
		Subject: domain.PublicationSubject("art-1", ""),
		Since:   time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("GetMetrics(Since-only): %v", err)
	}
	if gotBeginDate != "2026-12-05" || gotEndDate != "2026-12-05" {
		t.Fatalf("Since-only range = %s..%s, want 2026-12-05..2026-12-05", gotBeginDate, gotEndDate)
	}

	// GetEntity rejects SubjectConversation.
	if _, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.ConversationSubject("openid-1")}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("GetEntity(conversation) err = %v, want ErrUnsupportedCapability", err)
	}

	// Webhook signature rejection and Safe Mode AES decryption.
	wh := drv.(provider.WebhookInboundPort)
	if _, err := wh.HandleWebhook(ctx, provider.WebhookRequest{
		Method: http.MethodPost,
		Query:  map[string][]string{"signature": {"bad"}, "timestamp": {"123"}, "nonce": {"abc"}},
		Body:   []byte(`<xml><MsgType>text</MsgType><Content>hi</Content></xml>`),
	}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("bad signature err = %v, want ErrPermissionDenied", err)
	}
	inner := []byte(`<xml><ToUserName>gh_1</ToUserName><FromUserName>openid-9</FromUserName><CreateTime>1700000001</CreateTime><MsgType>text</MsgType><Content>secret-msg</Content><MsgId>99</MsgId></xml>`)
	enc := encryptWeChatXML(t, aesKeyB64, "wx123", inner)
	msgSig := signWeChat("tok", "123", "abc", enc)
	if _, err := wh.HandleWebhook(ctx, provider.WebhookRequest{
		Method: http.MethodPost,
		Query:  map[string][]string{"msg_signature": {"bad"}, "timestamp": {"123"}, "nonce": {"abc"}},
		Body:   []byte(`<xml><Encrypt>` + enc + `</Encrypt></xml>`),
	}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("bad msg_signature err = %v, want ErrPermissionDenied", err)
	}
	if _, err := wh.HandleWebhook(ctx, provider.WebhookRequest{
		Method: http.MethodPost,
		Query:  map[string][]string{"msg_signature": {msgSig}, "timestamp": {"123"}, "nonce": {"abc"}},
		Body:   []byte(`<xml><Encrypt>` + enc + `</Encrypt></xml>`),
	}); err != nil {
		t.Fatalf("encrypted HandleWebhook: %v", err)
	}
	select {
	case ev := <-drv.Events():
		if ev.Message == nil || ev.Message.Text != "secret-msg" {
			t.Fatalf("unexpected decrypted webhook event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for decrypted webhook event")
	}
}
