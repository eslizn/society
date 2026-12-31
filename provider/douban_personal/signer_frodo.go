package doubanpersonal

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
)

// SignFrodoRequest computes the Douban Frodo HMAC-SHA1 request signature:
// base64(HMAC-SHA1(secret, UPPER(method) + "&" + url.QueryEscape(path) + "&" + unix_ts)).
func SignFrodoRequest(method, path, secret string, tsUnix int64) string {
	normMethod := strings.ToUpper(strings.TrimSpace(method))
	if normMethod == "" {
		normMethod = "GET"
	}
	raw := normMethod + "&" + url.QueryEscape(path) + "&" + strconv.FormatInt(tsUnix, 10)
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write([]byte(raw))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// BuildFrodoURL constructs a signed Frodo API URL with os_rom, apikey, _ts, and _sig.
func BuildFrodoURL(baseURL, method, path string, query url.Values, apiKey, secret string, tsUnix int64) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	q := url.Values{}
	for k, vs := range query {
		for _, v := range vs {
			q.Add(k, v)
		}
	}
	if q.Get("os_rom") == "" {
		q.Set("os_rom", "android")
	}
	q.Set("apikey", apiKey)
	q.Set("_ts", strconv.FormatInt(tsUnix, 10))
	q.Set("_sig", SignFrodoRequest(method, path, secret, tsUnix))
	return strings.TrimRight(baseURL, "/") + path + "?" + q.Encode()
}
