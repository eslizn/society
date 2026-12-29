package douyinopen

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

// mapOpenAPIError converts Douyin Open Platform HTTP statuses and error_code
// payloads into platform-neutral core/domain sentinel errors.
func mapOpenAPIError(httpStatus int, errCode int, desc string, hdr http.Header, now time.Time) error {
	msg := strings.TrimSpace(desc)
	if msg == "" {
		if errCode != 0 {
			msg = fmt.Sprintf("douyin open API HTTP %d (error_code=%d)", httpStatus, errCode)
		} else {
			msg = fmt.Sprintf("douyin open API HTTP %d", httpStatus)
		}
	} else if errCode != 0 {
		msg = fmt.Sprintf("douyin open API error %d: %s", errCode, msg)
	}

	switch errCode {
	case 10008, 2190008, 10010, 2190002:
		return domain.WrapError(domain.ErrAuthRequired, msg,
			domain.WithRemediation("re-authorize via Douyin OAuth 2.0 or refresh the access_token"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("error_code", errCode))
	case 2190004:
		return domain.WrapError(domain.ErrRateLimited, msg,
			domain.WithRetryable(true, parseRetryAfter(hdr, now)),
			domain.WithRemediation("reduce call rate and retry after cooling down"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("error_code", errCode))
	case 2100004, 10004, 2190001:
		return domain.WrapError(domain.ErrPermissionDenied, msg,
			domain.WithRemediation("verify Douyin Open Platform application scopes"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("error_code", errCode))
	case 2100005, 10002, 2190005:
		return domain.WrapError(domain.ErrInvalidArgument, msg,
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("error_code", errCode))
	}

	switch httpStatus {
	case http.StatusUnauthorized:
		return domain.WrapError(domain.ErrAuthRequired, msg,
			domain.WithRemediation("re-authorize via Douyin OAuth 2.0 or refresh the access_token"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusForbidden:
		return domain.WrapError(domain.ErrPermissionDenied, msg,
			domain.WithRemediation("verify Douyin Open Platform application scopes and permissions"),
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
			domain.WithRemediation("respect Retry-After before retrying Douyin Open API requests"),
			domain.WithDetail("http_status", httpStatus))
	default:
		if errCode != 0 {
			return domain.WrapError(domain.ErrUpstreamTemporary, msg,
				domain.WithDetail("http_status", httpStatus),
				domain.WithDetail("error_code", errCode))
		}
		return domain.WrapError(domain.ErrUpstreamTemporary, msg,
			domain.WithRetryable(true, 0),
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
