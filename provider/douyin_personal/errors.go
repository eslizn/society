package douyinpersonal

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

// newDefaultHTTPClient creates an HTTP client that never reads environment proxy
// variables (Proxy: nil) and applies bounded timeouts.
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

// mapWebError converts Douyin Web HTTP statuses and status_code payloads into
// platform-neutral core/domain sentinel errors.
func mapWebError(httpStatus int, statusCode int, statusMsg string, hdr http.Header, now time.Time) error {
	msg := strings.TrimSpace(statusMsg)
	if msg == "" {
		if statusCode != 0 {
			msg = fmt.Sprintf("douyin web HTTP %d (status_code=%d)", httpStatus, statusCode)
		} else {
			msg = fmt.Sprintf("douyin web HTTP %d", httpStatus)
		}
	} else if statusCode != 0 {
		msg = fmt.Sprintf("douyin web HTTP %d (status_code=%d): %s", httpStatus, statusCode, msg)
	}

	// Specific Douyin Web status codes take precedence even under HTTP 200.
	switch statusCode {
	case 8, 2190008, 10008:
		return domain.WrapError(domain.ErrAuthRequired, msg,
			domain.WithRemediation("re-authenticate the Douyin account via QR login or provide a fresh Cookie/msToken"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("status_code", statusCode))
	case 2154, 2053, 10000:
		return domain.WrapError(domain.ErrPermissionDenied, msg,
			domain.WithRemediation("Douyin triggered verification or risk control; complete verification in a real browser and refresh session credentials"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("status_code", statusCode))
	case 7, 2190004:
		return domain.WrapError(domain.ErrRateLimited, msg,
			domain.WithRetryable(true, parseRetryAfter(hdr, now)),
			domain.WithRemediation("back off and retry after the rate-limit window"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("status_code", statusCode))
	case 5:
		return domain.WrapError(domain.ErrInvalidArgument, msg,
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("status_code", statusCode))
	}

	switch httpStatus {
	case http.StatusUnauthorized:
		return domain.WrapError(domain.ErrAuthRequired, msg,
			domain.WithRemediation("re-authenticate the Douyin account via QR login or provide a fresh Cookie"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusForbidden:
		return domain.WrapError(domain.ErrPermissionDenied, msg,
			domain.WithRemediation("Douyin rejected the request (possible risk control or expired bd-ticket-guard/dtrait headers); refresh session credentials"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, msg,
			domain.WithDetail("http_status", httpStatus))
	case http.StatusRequestEntityTooLarge:
		return domain.WrapError(domain.ErrPayloadTooLarge, msg,
			domain.WithDetail("http_status", httpStatus))
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return domain.WrapError(domain.ErrInvalidArgument, msg,
			domain.WithDetail("http_status", httpStatus))
	case http.StatusTooManyRequests:
		return domain.WrapError(domain.ErrRateLimited, msg,
			domain.WithRetryable(true, parseRetryAfter(hdr, now)),
			domain.WithRemediation("respect Retry-After before retrying Douyin requests"),
			domain.WithDetail("http_status", httpStatus))
	default:
		if httpStatus >= 500 || httpStatus == 0 {
			return domain.WrapError(domain.ErrUpstreamTemporary, msg,
				domain.WithRetryable(true, 0),
				domain.WithDetail("http_status", httpStatus))
		}
		if statusCode != 0 {
			return domain.WrapError(domain.ErrUpstreamTemporary, msg,
				domain.WithDetail("http_status", httpStatus),
				domain.WithDetail("status_code", statusCode))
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
