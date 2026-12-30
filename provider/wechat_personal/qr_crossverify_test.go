package wechatpersonal

import (
	"bytes"
	"strings"
	"testing"

	"github.com/eslizn/society/core/providerkit"
	qrdecode "github.com/tuotoo/qrcode"
)

func TestProviderkitEncodeQRPNGCrossVerify(t *testing.T) {
	cases := []struct {
		name    string
		payload string
	}{
		{"v1_short", "https://t.co/a"},
		{"v3_xhs", "https://www.xiaohongshu.com/mobile/login?qrId=abc123456&xhs_code=xyz789"},
		{"v5_long_url", "https://www.xiaohongshu.com/mobile/login?qrId=9f8e7d6c5b4a3210&xhs_code=QWERTYUIOPASDFGHJKLZXCVBNM&channel=web&ts=1798618735"},
		{"v7_golay", strings.Repeat("A", 130)},
		{"v8_multiblock", strings.Repeat("https://example.com/q?x=", 8)},
		{"v12_large", strings.Repeat("0123456789abcdef", 20)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pngBytes, err := providerkit.EncodeQRPNG(tc.payload, 320)
			if err != nil {
				t.Fatalf("EncodeQRPNG(%d bytes): %v", len(tc.payload), err)
			}
			qrm, err := qrdecode.Decode(bytes.NewReader(pngBytes))
			if err != nil {
				t.Fatalf("tuotoo/qrcode.Decode failed for %s (%d bytes): %v", tc.name, len(tc.payload), err)
			}
			if qrm.Content != tc.payload {
				t.Fatalf("decoded mismatch for %s:\n want: %q\n  got: %q", tc.name, tc.payload, qrm.Content)
			}
		})
	}
}
