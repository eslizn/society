package dianpingpersonal

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
)

const (
	defaultHTTPTimeout = 30 * time.Second
	maxErrorBodyBytes  = 64 * 1024
)

// newDefaultHTTPClient builds an *http.Client with Proxy: nil so no environment
// proxy variables are ever consulted.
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

func classifyRedirectOrBody(finalURL string, status int, contentType string, body []byte, hdr http.Header, now time.Time) error {
	urlTarget := ""
	if u, err := url.Parse(finalURL); err == nil {
		urlTarget = strings.ToLower(u.Host + u.Path)
	} else {
		beforeQuery, _, _ := strings.Cut(finalURL, "?")
		urlTarget = strings.ToLower(beforeQuery)
	}
	prefix := strings.ToLower(strings.TrimSpace(string(body[:min(len(body), 1024)])))

	if strings.Contains(urlTarget, "verify.meituan.com") || strings.Contains(urlTarget, "/yoda") || strings.Contains(urlTarget, "hippo") ||
		(strings.HasPrefix(prefix, "<") && (strings.Contains(prefix, "verify.meituan.com") || strings.Contains(prefix, "yoda"))) {
		return domain.WrapError(domain.ErrPermissionDenied, "Dianping redirected to verification challenge",
			domain.WithRetryable(false, 0),
			domain.WithRemediation("configure a fresh logged-in cookie or an authorized data_gateway_url fallback; Society never bypasses yoda/CAPTCHA challenges"),
			domain.WithDetail("final_url", finalURL))
	}
	if strings.Contains(urlTarget, "mlogin") || strings.Contains(urlTarget, "pclogin") || strings.Contains(urlTarget, "account.dianping.com") {
		return domain.WrapError(domain.ErrAuthRequired, "Dianping redirected to login page",
			domain.WithRetryable(false, 0),
			domain.WithRemediation("provide a fresh logged-in Dianping Cookie (dper, ll, uamo, ctu)"),
			domain.WithDetail("final_url", finalURL))
	}
	if strings.Contains(urlTarget, "/error/error_page") || status == http.StatusNotFound {
		return domain.WrapError(domain.ErrNotFound, "Dianping resource not found",
			domain.WithDetail("http_status", status),
			domain.WithDetail("final_url", finalURL))
	}
	if status == http.StatusTooManyRequests {
		return domain.WrapError(domain.ErrRateLimited, "rate limited by Dianping",
			domain.WithRetryable(true, parseRetryAfter(hdr, now)),
			domain.WithRemediation("reduce polling frequency and respect Retry-After backoff"),
			domain.WithDetail("http_status", status))
	}
	if status == http.StatusUnauthorized {
		return domain.WrapError(domain.ErrAuthRequired, "Dianping authentication required",
			domain.WithRetryable(false, 0),
			domain.WithRemediation("provide a fresh logged-in Dianping Cookie via SubmitAuth or account config"),
			domain.WithDetail("http_status", status))
	}
	if status == http.StatusForbidden {
		return domain.WrapError(domain.ErrPermissionDenied, "Dianping denied access",
			domain.WithRetryable(false, 0),
			domain.WithRemediation("verify account session or configure optional data_gateway_url fallback"),
			domain.WithDetail("http_status", status))
	}
	if status >= 500 {
		return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("dianping HTTP %d", status),
			domain.WithRetryable(true, 0),
			domain.WithDetail("http_status", status))
	}
	if status >= 400 {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("dianping HTTP %d", status),
			domain.WithDetail("http_status", status))
	}
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "text/html") || strings.HasPrefix(prefix, "<html") || strings.HasPrefix(prefix, "<!doctype") {
		if strings.Contains(prefix, "login") || strings.Contains(prefix, "登录") {
			return domain.WrapError(domain.ErrAuthRequired, "Dianping returned HTML login page instead of JSON",
				domain.WithRetryable(false, 0),
				domain.WithRemediation("provide a fresh logged-in Dianping Cookie (dper)"))
		}
		return domain.WrapError(domain.ErrPermissionDenied, "Dianping returned unexpected HTML response",
			domain.WithRetryable(false, 0),
			domain.WithRemediation("check session cookie or configure optional data_gateway_url fallback"))
	}
	return nil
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

func defaultStr(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}

func maxInt32(v, fallback int32) int32 {
	if v <= 0 {
		return fallback
	}
	return v
}
