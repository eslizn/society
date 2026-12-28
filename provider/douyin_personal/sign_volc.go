package douyinpersonal

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	// VolcImageXService is the Volcengine ImageX SigV4 service name.
	VolcImageXService = "imagex"
	// VolcVODService is the Volcengine VOD SigV4 service name.
	VolcVODService = "vod"
	// VolcDefaultRegion is the default Volcengine region for Douyin Creator uploads.
	VolcDefaultRegion = "cn-north-1"

	volcAlgorithm = "AWS4-HMAC-SHA256"
)

// SignVolcRequest generates AWS4-HMAC-SHA256 headers for Volcengine ImageX/VOD
// gateways matching DouYin_Spider/utils/imagex_sign.py.
func SignVolcRequest(
	accessKey, secretKey, sessionToken string,
	method string,
	query url.Values,
	body []byte,
	now time.Time,
	service, region string,
) http.Header {
	method = strings.ToUpper(strings.TrimSpace(method))
	if service == "" {
		service = VolcImageXService
	}
	if region == "" {
		region = VolcDefaultRegion
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	payloadHash := sha256Hex(body)

	signedMap := map[string]string{
		"x-amz-date":           amzDate,
		"x-amz-security-token": sessionToken,
	}
	if method == http.MethodPost {
		signedMap["x-amz-content-sha256"] = payloadHash
	}

	keys := make([]string, 0, len(signedMap))
	for k := range signedMap {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	signedHeaders := strings.Join(keys, ";")
	var canonicalHeaders strings.Builder
	for _, k := range keys {
		canonicalHeaders.WriteString(k)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(signedMap[k])
		canonicalHeaders.WriteByte('\n')
	}

	canonicalRequest := strings.Join([]string{
		method,
		"/",
		canonicalRFC3986Query(query),
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	credentialScope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, region, service)
	stringToSign := strings.Join([]string{
		volcAlgorithm,
		amzDate,
		credentialScope,
		sha256Hex([]byte(canonicalRequest)),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	authHeader := fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		volcAlgorithm, accessKey, credentialScope, signedHeaders, signature)

	hdr := make(http.Header)
	hdr.Set("Authorization", authHeader)
	hdr.Set("X-Amz-Date", amzDate)
	hdr.Set("X-Amz-Security-Token", sessionToken)
	if method == http.MethodPost {
		hdr.Set("X-Amz-Content-Sha256", payloadHash)
	}
	return hdr
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, msg string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(msg))
	return h.Sum(nil)
}

func canonicalRFC3986Query(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	type pair struct{ k, v string }
	pairs := make([]pair, 0, len(values))
	for k, vs := range values {
		ek := rfc3986Encode(k)
		for _, v := range vs {
			pairs = append(pairs, pair{k: ek, v: rfc3986Encode(v)})
		}
	}
	slices.SortFunc(pairs, func(a, b pair) int {
		if a.k != b.k {
			return strings.Compare(a.k, b.k)
		}
		return strings.Compare(a.v, b.v)
	})
	parts := make([]string, len(pairs))
	for i, p := range pairs {
		parts[i] = p.k + "=" + p.v
	}
	return strings.Join(parts, "&")
}

// rfc3986Encode matches Python's urllib.parse.quote(s, safe="-_.~").
func rfc3986Encode(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := range len(s) {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
