package xiaohongshupersonal

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
)

const defaultHTTPTimeout = 30 * time.Second

// newDefaultHTTPClient creates an HTTP client that never reads environment proxy
// variables (Proxy: nil) and enforces bounded timeouts.
func newDefaultHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return &http.Client{
		Timeout: defaultHTTPTimeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: defaultHTTPTimeout,
		},
	}
}

func parseRetryAfter(hdr http.Header, now time.Time) time.Duration {
	if hdr == nil {
		return 0
	}
	raw := strings.TrimSpace(hdr.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// mapAPIError maps Xiaohongshu HTTP statuses and JSON business codes strictly to
// core/domain sentinel errors without attempting verification bypasses.
func mapAPIError(httpStatus int, code int, msg string, hdr http.Header, now time.Time) error {
	text := strings.TrimSpace(msg)
	if text == "" {
		if code != 0 {
			text = fmt.Sprintf("xiaohongshu HTTP %d (code=%d)", httpStatus, code)
		} else {
			text = fmt.Sprintf("xiaohongshu HTTP %d", httpStatus)
		}
	} else if code != 0 {
		text = fmt.Sprintf("xiaohongshu HTTP %d (code=%d): %s", httpStatus, code, text)
	}

	// Specific Xiaohongshu security/risk/auth business codes.
	switch code {
	case 300011, 300015:
		return domain.WrapError(domain.ErrAuthRequired, text,
			domain.WithRemediation("invalid or missing b1 device fingerprint / session state; refresh cookies and b1 from a real browser session"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("code", code))
	case 300012:
		return domain.WrapError(domain.ErrRateLimited, text,
			domain.WithRetryable(true, parseRetryAfter(hdr, now)),
			domain.WithRemediation("Xiaohongshu triggered a security limit (300012); slow down requests or configure data_gateway_url fallback"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("code", code))
	case -100, -101, 10001:
		return domain.WrapError(domain.ErrAuthRequired, text,
			domain.WithRemediation("re-authenticate the Xiaohongshu account or update web_session/cookie"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("code", code))
	}

	switch httpStatus {
	case 461:
		return domain.WrapError(domain.ErrRateLimited, text,
			domain.WithRetryable(true, parseRetryAfter(hdr, now)),
			domain.WithRemediation("Xiaohongshu returned HTTP 461 security verification; pause calls and retry after cooldown or complete verification in a browser"),
			domain.WithDetail("http_status", httpStatus))
	case 471:
		return domain.WrapError(domain.ErrAuthRequired, text,
			domain.WithRemediation("Xiaohongshu returned HTTP 471 captcha challenge; interactive verification or fresh cookie import is required"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusNotAcceptable: // 406
		return domain.WrapError(domain.ErrPermissionDenied, text,
			domain.WithRemediation("signature format rejected (HTTP 406); try sign_format=xyw or refresh session cookies/b1"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusUnauthorized:
		return domain.WrapError(domain.ErrAuthRequired, text,
			domain.WithRemediation("re-authenticate the Xiaohongshu account or update web_session/cookie"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusForbidden:
		return domain.WrapError(domain.ErrPermissionDenied, text,
			domain.WithRemediation("verify Xiaohongshu account permissions and signature headers"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, text,
			domain.WithDetail("http_status", httpStatus))
	case http.StatusTooManyRequests:
		return domain.WrapError(domain.ErrRateLimited, text,
			domain.WithRetryable(true, parseRetryAfter(hdr, now)),
			domain.WithRemediation("respect Retry-After before retrying Xiaohongshu requests"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusRequestEntityTooLarge:
		return domain.WrapError(domain.ErrPayloadTooLarge, text,
			domain.WithDetail("http_status", httpStatus))
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return domain.WrapError(domain.ErrInvalidArgument, text,
			domain.WithDetail("http_status", httpStatus))
	default:
		if httpStatus >= 500 || httpStatus == 0 {
			return domain.WrapError(domain.ErrUpstreamTemporary, text,
				domain.WithRetryable(true, 0),
				domain.WithDetail("http_status", httpStatus))
		}
		return domain.WrapError(domain.ErrUpstreamTemporary, text,
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("code", code))
	}
}

func wrapTransportError(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("%s canceled: %v", op, err),
			domain.WithRetryable(false, 0))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("%s timed out: %v", op, err),
			domain.WithRetryable(true, 0))
	}
	return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("%s failed", op),
		domain.WithRetryable(true, 0),
		domain.WithRemediation("verify network connectivity and retry"))
}

func configString(cfg map[string]any, key string) string {
	if len(cfg) == 0 {
		return ""
	}
	v, ok := cfg[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func configBool(cfg map[string]any, key string, def bool) bool {
	if len(cfg) == 0 {
		return def
	}
	v, ok := cfg[key]
	if !ok || v == nil {
		return def
	}
	switch b := v.(type) {
	case bool:
		return b
	case string:
		switch strings.ToLower(strings.TrimSpace(b)) {
		case "true", "1", "yes", "on":
			return true
		case "false", "0", "no", "off":
			return false
		}
	}
	return def
}

func configInt(cfg map[string]any, key string, def int) int {
	if len(cfg) == 0 {
		return def
	}
	v, ok := cfg[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case int:
		return n
	case int32:
		return int(n)
	case int64:
		return int(n)
	case float64:
		return int(n)
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return parsed
		}
	}
	return def
}

func configStringSlice(cfg map[string]any, key string) []string {
	if len(cfg) == 0 {
		return nil
	}
	v, ok := cfg[key]
	if !ok || v == nil {
		return nil
	}
	var out []string
	switch items := v.(type) {
	case []string:
		for _, s := range items {
			if t := strings.TrimSpace(s); t != "" {
				out = append(out, t)
			}
		}
	case []any:
		for _, item := range items {
			if s, ok := item.(string); ok {
				if t := strings.TrimSpace(s); t != "" {
					out = append(out, t)
				}
			}
		}
	case string:
		for _, s := range strings.Split(items, ",") {
			if t := strings.TrimSpace(s); t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

func parseUint64ID(s string) (uint64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 10, 64)
	return v, err == nil
}

func isHex24(s string) bool {
	if len(s) != 24 {
		return false
	}
	for i := 0; i < 24; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func parseXHSObjectIDTime(id string) (time.Time, bool) {
	if !isHex24(id) {
		return time.Time{}, false
	}
	sec, err := strconv.ParseUint(id[:8], 16, 64)
	if err != nil || sec == 0 {
		return time.Time{}, false
	}
	return time.Unix(int64(sec), 0).UTC(), true
}
