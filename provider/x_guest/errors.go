package xguest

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

func mapHTTPError(status int, msg string, hdr http.Header, now time.Time) error {
	clean := strings.TrimSpace(msg)
	if clean == "" {
		clean = fmt.Sprintf("x guest HTTP %d", status)
	}
	switch status {
	case http.StatusTooManyRequests:
		return domain.WrapError(domain.ErrRateLimited, clean,
			domain.WithRetryable(true, parseRateLimitReset(hdr, now)),
			domain.WithRemediation("guest endpoint rate limited; respect RetryAfter/x-rate-limit-reset or reduce poll frequency"),
			domain.WithDetail("http_status", status))
	case http.StatusUnauthorized:
		return domain.WrapError(domain.ErrAuthRequired, clean,
			domain.WithRetryable(true, 0),
			domain.WithRemediation("guest token rejected; driver rotates once automatically before failing"),
			domain.WithDetail("http_status", status))
	case http.StatusForbidden:
		return domain.WrapError(domain.ErrPermissionDenied, clean,
			domain.WithRemediation("target may be protected, suspended, or blocked for guest access"),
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
