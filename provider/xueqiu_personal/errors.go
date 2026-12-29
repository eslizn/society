package xueqiupersonal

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

func mapHTTPError(httpStatus int, errCode string, errDesc string, hdr http.Header, now time.Time) error {
	msg := strings.TrimSpace(errDesc)
	if msg == "" {
		if errCode != "" {
			msg = fmt.Sprintf("xueqiu HTTP %d (error_code=%s)", httpStatus, errCode)
		} else {
			msg = fmt.Sprintf("xueqiu HTTP %d", httpStatus)
		}
	} else if errCode != "" {
		msg = fmt.Sprintf("xueqiu error %s: %s", errCode, msg)
	}

	if httpStatus == http.StatusTooManyRequests {
		return domain.WrapError(domain.ErrRateLimited, msg,
			domain.WithRetryable(true, parseRetryAfter(hdr, now)),
			domain.WithRemediation("rate limited by Xueqiu; back off request frequency rather than switching cookies"),
			domain.WithDetail("http_status", httpStatus))
	}

	switch errCode {
	case "20210":
		return domain.WrapError(domain.ErrNotFound, msg,
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("error_code", errCode))
	case "400016", "400017", "10002", "10022":
		return domain.WrapError(domain.ErrAuthRequired, msg,
			domain.WithRemediation("provide a fresh logged-in Xueqiu browser Cookie (xq_a_token, xq_id_token, u)"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("error_code", errCode))
	case "400003", "400004":
		return domain.WrapError(domain.ErrPermissionDenied, msg,
			domain.WithRemediation("verify account access permissions on Xueqiu"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("error_code", errCode))
	}

	switch httpStatus {
	case http.StatusUnauthorized:
		return domain.WrapError(domain.ErrAuthRequired, msg,
			domain.WithRemediation("provide a fresh logged-in Xueqiu browser Cookie via SubmitAuth or account config"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusForbidden:
		return domain.WrapError(domain.ErrPermissionDenied, msg,
			domain.WithRemediation("Xueqiu denied the request; verify account login state and avoid high-frequency calls"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, msg,
			domain.WithDetail("http_status", httpStatus))
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return domain.WrapError(domain.ErrInvalidArgument, msg,
			domain.WithDetail("http_status", httpStatus))
	default:
		if httpStatus >= 500 || httpStatus == 0 {
			return domain.WrapError(domain.ErrUpstreamTemporary, msg,
				domain.WithRetryable(true, 0),
				domain.WithDetail("http_status", httpStatus))
		}
		return domain.WrapError(domain.ErrUpstreamTemporary, msg,
			domain.WithDetail("http_status", httpStatus))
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

func isWAFHTML(body []byte) bool {
	trimmed := strings.TrimSpace(string(body[:min(len(body), 512)]))
	if !strings.HasPrefix(trimmed, "<") {
		return false
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(lower, "aliyun_waf") || strings.Contains(lower, "<html") || strings.Contains(lower, "<!doctype") || strings.Contains(lower, "<script") || strings.Contains(lower, "<meta")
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
