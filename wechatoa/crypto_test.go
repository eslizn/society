package wechatoa

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const testEncodingAESKey = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG" // 43 chars

func TestSignatureAndSafeModeCryptoRoundTrip(t *testing.T) {
	token := "my_wechat_token"
	ts := "1734300000"
	nonce := "nonce123"
	appID := "wx1234567890abcdef"

	sig := Sign(token, ts, nonce)
	if !VerifySignature(token, ts, nonce, sig) {
		t.Fatal("expected valid signature to verify")
	}
	if VerifySignature(token, ts, nonce, "deadbeef") {
		t.Fatal("expected invalid signature to fail")
	}

	plainXML, err := BuildPassiveTextReply("oUser123", "gh_official", 1734300001, "Hello WeChat!")
	if err != nil {
		t.Fatal(err)
	}

	encryptedEnvelope, err := BuildEncryptedReply(token, testEncodingAESKey, appID, ts, nonce, plainXML)
	if err != nil {
		t.Fatal(err)
	}

	var parsed struct {
		Encrypt      string `xml:"Encrypt"`
		MsgSignature string `xml:"MsgSignature"`
		TimeStamp    string `xml:"TimeStamp"`
		Nonce        string `xml:"Nonce"`
	}
	if err := xml.Unmarshal(encryptedEnvelope, &parsed); err != nil {
		t.Fatal(err)
	}
	if !VerifyMsgSignature(token, parsed.TimeStamp, parsed.Nonce, parsed.Encrypt, parsed.MsgSignature) {
		t.Fatal("expected encrypted reply msg_signature to verify")
	}

	decrypted, err := DecryptMessage(testEncodingAESKey, parsed.Encrypt, appID)
	if err != nil {
		t.Fatalf("decrypt failed: %v", err)
	}
	if string(decrypted) != string(plainXML) {
		t.Fatalf("decrypted mismatch: got %q want %q", decrypted, plainXML)
	}

	if _, err := DecryptMessage(testEncodingAESKey, parsed.Encrypt, "wx_wrong_appid"); err == nil {
		t.Fatal("expected app_id mismatch error")
	}
}

func TestRenderWeChatHTMLConvertsMarkdownAndEscapesXSS(t *testing.T) {
	md := "# Title <script>alert(1)</script>\n\nHello **world** and [docs](https://example.com).\n\n- Item 1\n- Item 2\n\n> Quoted note"
	out := RenderWeChatHTML(md, []string{"https://mmbiz.qpic.cn/demo.png"})

	if strings.Contains(out, "<script>") {
		t.Fatalf("expected script tag to be escaped, got %s", out)
	}
	for _, want := range []string{"<h1", "<strong>world</strong>", `href="https://example.com"`, "<ul", "<blockquote", `src="https://mmbiz.qpic.cn/demo.png"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected rendered HTML to contain %q, got %s", want, out)
		}
	}
}

func TestAccessTokenSingleflightCoalescesConcurrentRequests(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "tok_singleflight_1",
			"expires_in":   7200,
		})
	}))
	defer srv.Close()

	client := New()
	client.BaseURL = srv.URL

	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := client.AccessToken(context.Background(), "wx_sf", "sec_sf")
			if err != nil {
				errs <- err
				return
			}
			if tok != "tok_singleflight_1" {
				errs <- &APIError{Code: -1, Message: "unexpected token: " + tok}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected singleflight to make 1 token request, got %d", calls.Load())
	}

	client.InvalidateToken("wx_sf")
	if _, err := client.AccessToken(context.Background(), "wx_sf", "sec_sf"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected invalidation to trigger fresh fetch, got %d calls", calls.Load())
	}
}
