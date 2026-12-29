package x

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
)

const (
	// ProviderType is the canonical <platform>.<runtime> identifier for X API v2.
	ProviderType = "x.api_v2"
	// Platform is the canonical platform name for X.
	Platform = "x"

	// DefaultAPIBaseURL is the default X API v2 base URL.
	DefaultAPIBaseURL = "https://api.x.com"
	// DefaultUploadBaseURL is the default X chunked media upload endpoint base URL.
	DefaultUploadBaseURL = "https://upload.twitter.com"
	// DefaultAuthorizeURL is the default X OAuth 2.0 PKCE authorize URL.
	DefaultAuthorizeURL = "https://x.com/i/oauth2/authorize"
	// DefaultScopes is the default OAuth 2.0 scope list for Society v2.
	DefaultScopes = "tweet.read tweet.write users.read dm.read dm.write like.write offline.access"
	// DefaultUploadChunkBytes is the default 1 MiB chunk size for media APPEND segments.
	DefaultUploadChunkBytes = 1 << 20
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

type xErrorPayload struct {
	Title            string `json:"title,omitempty"`
	Detail           string `json:"detail,omitempty"`
	Error            string `json:"error,omitempty"`
	ErrorDescription string `json:"error_description,omitempty"`
	Errors           []struct {
		Message string `json:"message,omitempty"`
	} `json:"errors,omitempty"`
}

func extractXErrorMessage(raw []byte, httpStatus int) string {
	var ep xErrorPayload
	if len(raw) > 0 && json.Unmarshal(raw, &ep) == nil {
		if ep.Detail != "" {
			return ep.Detail
		}
		if ep.ErrorDescription != "" {
			return ep.ErrorDescription
		}
		if len(ep.Errors) > 0 && ep.Errors[0].Message != "" {
			return ep.Errors[0].Message
		}
		if ep.Title != "" {
			return ep.Title
		}
		if ep.Error != "" {
			return ep.Error
		}
	}
	return fmt.Sprintf("x api error (status=%d)", httpStatus)
}

// mapXError translates X API v2 / OAuth2 HTTP errors strictly into core/domain
// sentinel errors, preserving Retry-After / x-rate-limit-reset metadata.
func mapXError(httpStatus int, headers http.Header, raw []byte, now time.Time) error {
	msg := extractXErrorMessage(raw, httpStatus)
	retryAfter := parseXRetryAfter(headers, now)

	opts := []domain.ErrorOption{
		domain.WithDetail("platform", Platform),
		domain.WithDetail("http_status", httpStatus),
	}

	switch {
	case httpStatus == http.StatusUnauthorized:
		return domain.WrapError(
			domain.ErrAuthRequired,
			msg,
			append(opts, domain.WithRemediation("Re-authorize via OAuth 2.0 PKCE or refresh the X access_token."))...,
		)
	case httpStatus == http.StatusForbidden:
		return domain.WrapError(
			domain.ErrPermissionDenied,
			msg,
			append(opts, domain.WithRemediation("Verify X API plan tier (Free/Basic/Pro) and OAuth2 scopes granted to this account."))...,
		)
	case httpStatus == http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, msg, opts...)
	case httpStatus == http.StatusConflict:
		return domain.WrapError(domain.ErrAlreadyExists, msg, opts...)
	case httpStatus == http.StatusRequestEntityTooLarge:
		return domain.WrapError(domain.ErrPayloadTooLarge, msg, opts...)
	case httpStatus == http.StatusTooManyRequests:
		if retryAfter <= 0 {
			retryAfter = 15 * time.Second
		}
		return domain.WrapError(
			domain.ErrRateLimited,
			msg,
			append(opts,
				domain.WithRetryable(true, retryAfter),
				domain.WithRemediation("Respect X API rate-limit window and retry after RetryAfter."),
			)...,
		)
	case httpStatus == http.StatusBadRequest || httpStatus == http.StatusUnprocessableEntity:
		return domain.WrapError(domain.ErrInvalidArgument, msg, opts...)
	default:
		return domain.WrapError(
			domain.ErrUpstreamTemporary,
			msg,
			append(opts, domain.WithRetryable(true, retryAfter))...,
		)
	}
}

func parseXRetryAfter(headers http.Header, now time.Time) time.Duration {
	if headers == nil {
		return 0
	}
	if ra := strings.TrimSpace(headers.Get("Retry-After")); ra != "" {
		if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}
	if reset := strings.TrimSpace(headers.Get("x-rate-limit-reset")); reset != "" {
		if ts, err := strconv.ParseInt(reset, 10, 64); err == nil {
			if d := time.Unix(ts, 0).Sub(now); d > 0 {
				return d
			}
		}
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

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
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
