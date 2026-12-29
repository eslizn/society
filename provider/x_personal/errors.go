package xpersonal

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

func parseRateLimitReset(hdr http.Header, now time.Time) time.Duration {
	if hdr == nil {
		return 0
	}
	if reset := strings.TrimSpace(hdr.Get("x-rate-limit-reset")); reset != "" {
		if epoch, err := strconv.ParseInt(reset, 10, 64); err == nil {
			target := time.Unix(epoch, 0).UTC()
			if target.After(now) {
				return target.Sub(now)
			}
		}
	}
	if raw := strings.TrimSpace(hdr.Get("Retry-After")); raw != "" {
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
		if t, err := http.ParseTime(raw); err == nil && t.After(now) {
			return t.Sub(now)
		}
	}
	return 0
}

func mapHTTPError(status int, msg string, hdr http.Header, now time.Time, authed bool) error {
	clean := strings.TrimSpace(msg)
	if clean == "" {
		clean = fmt.Sprintf("x personal HTTP %d", status)
	}
	switch status {
	case http.StatusTooManyRequests:
		return domain.WrapError(domain.ErrRateLimited, clean,
			domain.WithRetryable(true, parseRateLimitReset(hdr, now)),
			domain.WithRemediation("respect RetryAfter/x-rate-limit-reset or reduce request frequency"),
			domain.WithDetail("http_status", status))
	case http.StatusUnauthorized:
		rem := "guest token rejected; driver rotates once automatically before failing"
		if authed {
			rem = "refresh X session cookie (auth_token and ct0) and resubmit via SubmitAuth"
		}
		return domain.WrapError(domain.ErrAuthRequired, clean,
			domain.WithRetryable(!authed, 0),
			domain.WithRemediation(rem),
			domain.WithDetail("http_status", status))
	case http.StatusForbidden:
		if authed {
			return domain.WrapError(domain.ErrAuthRequired, clean,
				domain.WithRemediation("session cookie or ct0 CSRF token was rejected; provide fresh browser credentials or attach a TransactionIDGenerator"),
				domain.WithDetail("http_status", status))
		}
		return domain.WrapError(domain.ErrAuthRequired, clean,
			domain.WithRemediation("provide authenticated X session credentials (auth_token and ct0) or check target visibility"),
			domain.WithDetail("http_status", status))
	case http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, clean,
			domain.WithDetail("http_status", status))
	case http.StatusBadRequest:
		return domain.WrapError(domain.ErrInvalidArgument, clean,
			domain.WithDetail("http_status", status))
	default:
		if status >= 500 || status == 0 {
			return domain.WrapError(domain.ErrUpstreamTemporary, clean,
				domain.WithRetryable(true, 0),
				domain.WithDetail("http_status", status))
		}
		return domain.WrapError(domain.ErrUpstreamTemporary, clean,
			domain.WithDetail("http_status", status))
	}
}

func classifyGraphQLError(code int, msg, opName string, hdr http.Header, now time.Time, authed bool) (shouldRotate bool, err error) {
	clean := strings.TrimSpace(msg)
	if clean == "" {
		clean = fmt.Sprintf("x %s graphql error %d", opName, code)
	}
	low := strings.ToLower(clean)
	switch {
	case code == 88 || strings.Contains(low, "rate limit"):
		return !authed, mapHTTPError(http.StatusTooManyRequests, fmt.Sprintf("x %s rate limited", opName), hdr, now, authed)
	case code == 226 || strings.Contains(low, "looks like it might be automated"):
		return false, domain.WrapError(domain.ErrPermissionDenied, fmt.Sprintf("x %s blocked by automated-action policy: %s", opName, clean),
			domain.WithRemediation("use a fresh browser session and verify whether a TransactionIDGenerator is required; Society never bypasses anti-bot gates"),
			domain.WithDetail("graphql_code", code))
	case code == 187 || strings.Contains(low, "duplicate"):
		return false, domain.WrapError(domain.ErrAlreadyExists, fmt.Sprintf("x %s duplicate content: %s", opName, clean),
			domain.WithDetail("graphql_code", code))
	case code == 32 || code == 64 || code == 215 || code == 239 || code == 353 ||
		strings.Contains(low, "bad guest token") || strings.Contains(low, "authenticate") ||
		strings.Contains(low, "csrf") || strings.Contains(low, "invalid token"):
		return !authed, domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("x %s authentication rejected: %s", opName, clean),
			domain.WithRemediation("submit fresh auth_token and ct0 cookies via SubmitAuth"),
			domain.WithDetail("graphql_code", code))
	case code == 34 || code == 63 || code == 144:
		return false, domain.WrapError(domain.ErrNotFound, clean,
			domain.WithDetail("graphql_code", code))
	default:
		return false, domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("x %s graphql error: %s", opName, clean),
			domain.WithRetryable(true, 0),
			domain.WithDetail("graphql_code", code))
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

func configStringMap(cfg map[string]any, key string) map[string]string {
	if len(cfg) == 0 {
		return nil
	}
	v, ok := cfg[key]
	if !ok || v == nil {
		return nil
	}
	out := make(map[string]string)
	switch m := v.(type) {
	case map[string]string:
		for k, val := range m {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(val) != "" {
				out[strings.TrimSpace(k)] = strings.TrimSpace(val)
			}
		}
	case map[string]any:
		for k, val := range m {
			if s, ok := val.(string); ok && strings.TrimSpace(k) != "" && strings.TrimSpace(s) != "" {
				out[strings.TrimSpace(k)] = strings.TrimSpace(s)
			}
		}
	}
	if len(out) == 0 {
		return nil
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

func extraString(extras domain.Extras, key string) string {
	if len(extras) == 0 {
		return ""
	}
	if s, ok := extras[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func extraStringSlice(extras domain.Extras, key string) []string {
	if len(extras) == 0 {
		return nil
	}
	return configStringSlice(map[string]any(extras), key)
}
