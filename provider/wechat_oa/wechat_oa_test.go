package wechatoa_test

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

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
