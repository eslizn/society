package wechatoa

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
)

const (
	// ProviderType is the canonical <platform>.<runtime> identifier for WeChat Official Accounts.
	ProviderType = "wechat.oa"
	// Platform is the canonical platform name for wechat.oa.
	Platform = "wechat"
	// DefaultAPIBaseURL is the default WeChat Official Account API endpoint.
	DefaultAPIBaseURL = "https://api.weixin.qq.com"
)

// newDefaultHTTPClient constructs an HTTP client that does not read proxy env vars.
func newDefaultHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			Proxy:                 nil,
			MaxIdleConns:          32,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
	}
}

type wcErrorBody struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

func isTokenExpiredCode(code int) bool {
	return code == 40001 || code == 40014 || code == 42001
}

// mapWeChatError maps HTTP status codes and WeChat OA errcode payloads strictly
// into core/domain sentinel errors.
func mapWeChatError(httpStatus int, headers http.Header, errCode int, errMsg string) error {
	var retryAfter time.Duration
	if headers != nil {
		retryAfter = parseRetryAfter(headers.Get("Retry-After"))
	}
	msg := errMsg
	if msg == "" {
		msg = fmt.Sprintf("wechat oa api error (http=%d, errcode=%d)", httpStatus, errCode)
	}

	opts := []domain.ErrorOption{
		domain.WithDetail("platform", Platform),
		domain.WithDetail("http_status", httpStatus),
		domain.WithDetail("wechat_errcode", errCode),
	}

	// Check WeChat application errcode first when present.
	if errCode != 0 {
		switch errCode {
		case 40001, 40013, 40014, 40125, 41001, 42001:
			return domain.WrapError(
				domain.ErrAuthRequired,
				msg,
				append(opts, domain.WithRemediation("Verify app_id and app_secret or refresh access_token."))...,
			)
		case 45009, 45011, 45047:
			if retryAfter <= 0 {
				retryAfter = 60 * time.Second
			}
			return domain.WrapError(
				domain.ErrRateLimited,
				msg,
				append(opts,
					domain.WithRetryable(true, retryAfter),
					domain.WithRemediation("WeChat OA API quota/frequency limit reached; retry after cooldown."),
				)...,
			)
		case 45015:
			return domain.WrapError(
				domain.ErrPermissionDenied,
				msg,
				append(opts, domain.WithRemediation("Customer service messages can only be sent within 48 hours of the user's last interaction."))...,
			)
		case 48001, 48004, 50005:
			return domain.WrapError(
				domain.ErrPermissionDenied,
				msg,
				append(opts, domain.WithRemediation("Verify that the WeChat Official Account is verified and authorized for this API."))...,
			)
		case 40003, 40007, 40037, 40059, 46004, 53600:
			return domain.WrapError(domain.ErrNotFound, msg, opts...)
		case 40006, 45001, 45002:
			return domain.WrapError(domain.ErrPayloadTooLarge, msg, opts...)
		case -1:
			if retryAfter <= 0 {
				retryAfter = 5 * time.Second
			}
			return domain.WrapError(
				domain.ErrUpstreamTemporary,
				msg,
				append(opts, domain.WithRetryable(true, retryAfter))...,
			)
		default:
			if errCode >= 40000 && errCode < 50000 {
				return domain.WrapError(domain.ErrInvalidArgument, msg, opts...)
			}
			return domain.WrapError(
				domain.ErrUpstreamTemporary,
				msg,
				append(opts, domain.WithRetryable(true, retryAfter))...,
			)
		}
	}

	// Fallback to HTTP status mapping.
	switch {
	case httpStatus == http.StatusUnauthorized:
		return domain.WrapError(domain.ErrAuthRequired, msg, opts...)
	case httpStatus == http.StatusForbidden:
		return domain.WrapError(domain.ErrPermissionDenied, msg, opts...)
	case httpStatus == http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, msg, opts...)
	case httpStatus == http.StatusRequestEntityTooLarge:
		return domain.WrapError(domain.ErrPayloadTooLarge, msg, opts...)
	case httpStatus == http.StatusTooManyRequests:
		if retryAfter <= 0 {
			retryAfter = 30 * time.Second
		}
		return domain.WrapError(domain.ErrRateLimited, msg, append(opts, domain.WithRetryable(true, retryAfter))...)
	case httpStatus == http.StatusBadRequest:
		return domain.WrapError(domain.ErrInvalidArgument, msg, opts...)
	default:
		return domain.WrapError(domain.ErrUpstreamTemporary, msg, append(opts, domain.WithRetryable(true, retryAfter))...)
	}
}

func parseRetryAfter(val string) time.Duration {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0
	}
	if secs, err := strconv.Atoi(val); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return 0
}

func configString(cfg map[string]any, key string) string {
	if len(cfg) == 0 {
		return ""
	}
	v, ok := cfg[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func wrapTransportError(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("%s canceled: %v", op, err), domain.WithRetryable(false, 0))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("%s timed out: %v", op, err), domain.WithRetryable(true, 0))
	}
	return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("%s: %v", op, err), domain.WithRetryable(true, 0))
}
