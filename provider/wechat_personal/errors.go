package wechatpersonal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/provider/wechat_personal/internal/client"
	"github.com/eslizn/society/provider/wechat_personal/internal/driver"
	"github.com/eslizn/society/provider/wechat_personal/internal/model"
	"github.com/eslizn/society/provider/wechat_personal/internal/state/msgxml"
)

const (
	maxErrorBodyBytes   = 64 * 1024
	maxStreamLineBytes  = 4 * 1024 * 1024
	defaultHTTPTimeout  = 30 * time.Second
	defaultPollInterval = 150 * time.Millisecond
)

// newDefaultHTTPClient creates an HTTP client that never reads environment proxy
// variables (Proxy: nil) and applies bounded timeouts.
func newDefaultHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: timeout,
		},
	}
}

// newStreamHTTPClient creates a streaming HTTP client for SSE with Proxy: nil
// and no overall Request timeout (controlled by context cancellation).
func newStreamHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return &http.Client{
		Timeout: 0,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         dialer.DialContext,
			ForceAttemptHTTP2:   true,
			MaxIdleConns:        8,
			MaxIdleConnsPerHost: 4,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
		},
	}
}

// APIError captures the structured error envelope returned by agent-wechat:
// {"error": {"code": "...", "message": "...", "retryable": bool, "reason": "...", "upstreamStatus": int, "pin": "...", "expired": bool}}.
type APIError struct {
	StatusCode     int    `json:"-"`
	Code           string `json:"code,omitempty"`
	Message        string `json:"message,omitempty"`
	Retryable      bool   `json:"retryable,omitempty"`
	Reason         string `json:"reason,omitempty"`
	UpstreamStatus int    `json:"upstreamStatus,omitempty"`
	Pin            string `json:"pin,omitempty"`
	Expired        bool   `json:"expired,omitempty"`
	RawBody        string `json:"-"`
	RetryAfter     time.Duration
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	msg := e.Message
	if msg == "" {
		msg = e.Reason
	}
	if e.Code != "" && msg != "" {
		return fmt.Sprintf("agent-wechat HTTP %d (%s): %s", e.StatusCode, e.Code, msg)
	}
	if e.Code != "" {
		return fmt.Sprintf("agent-wechat HTTP %d (%s)", e.StatusCode, e.Code)
	}
	if msg != "" {
		return fmt.Sprintf("agent-wechat HTTP %d: %s", e.StatusCode, msg)
	}
	return fmt.Sprintf("agent-wechat HTTP %d", e.StatusCode)
}

type apiErrorEnvelope struct {
	Error   *APIError `json:"error,omitempty"`
	Code    string    `json:"code,omitempty"`
	Message string    `json:"message,omitempty"`
}

func parseAPIError(statusCode int, headers http.Header, body []byte) *APIError {
	if len(body) > maxErrorBodyBytes {
		body = body[:maxErrorBodyBytes]
	}
	apiErr := &APIError{
		StatusCode: statusCode,
		RawBody:    strings.TrimSpace(string(body)),
	}
	if ra := headers.Get("Retry-After"); ra != "" {
		if secs, err := time.ParseDuration(strings.TrimSpace(ra) + "s"); err == nil && secs > 0 {
			apiErr.RetryAfter = secs
		} else if t, err := http.ParseTime(ra); err == nil {
			if d := time.Until(t); d > 0 {
				apiErr.RetryAfter = d
			}
		}
	}
	var env apiErrorEnvelope
	if len(body) > 0 && json.Unmarshal(body, &env) == nil {
		if env.Error != nil {
			apiErr.Code = env.Error.Code
			apiErr.Message = env.Error.Message
			apiErr.Retryable = env.Error.Retryable
			apiErr.Reason = env.Error.Reason
			apiErr.UpstreamStatus = env.Error.UpstreamStatus
			apiErr.Pin = env.Error.Pin
			apiErr.Expired = env.Error.Expired
		} else {
			apiErr.Code = env.Code
			apiErr.Message = env.Message
		}
	}
	// agent-wechat returns non-JSON 404 on renamed/missing routes.
	if apiErr.Message == "" && apiErr.RawBody != "" && !strings.HasPrefix(apiErr.RawBody, "{") {
		apiErr.Message = apiErr.RawBody
	}
	return apiErr
}

// needsReviewError returns a domain error signaling an ambiguous upstream state
// where WeChat may already have accepted the action. Callers must NEVER auto-retry
// or resend with a new Idempotency-Key.
func needsReviewError(op, id, code, reason string) error {
	msg := fmt.Sprintf("%s %q entered needs_review state", op, id)
	if code != "" {
		msg += " (" + code + ")"
	}
	if reason != "" {
		msg += ": " + reason
	}
	return domain.WrapError(
		domain.ErrUpstreamTemporary,
		msg,
		domain.WithDetail("needs_review", true),
		domain.WithDetail("operation_id", id),
		domain.WithDetail("code", code),
		domain.WithRetryable(false, 0),
		domain.WithRemediation("Do NOT resend this action with a new Idempotency-Key; inspect the upstream operation and conversation state manually first."),
	)
}

func preserveDomainSentinel(err error) (error, bool) {
	if _, ok := domain.AsDomainError(err); ok {
		return err, true
	}
	for _, s := range []error{
		domain.ErrUnsupportedCapability,
		domain.ErrAccountNotReady,
		domain.ErrWriteDisabled,
		domain.ErrCooldownActive,
		domain.ErrAuthRequired,
		domain.ErrIdempotencyConflict,
		domain.ErrCursorExpired,
		domain.ErrPermissionDenied,
		domain.ErrNotFound,
		domain.ErrAlreadyExists,
		domain.ErrInvalidArgument,
		domain.ErrRateLimited,
		domain.ErrPayloadTooLarge,
		domain.ErrMaxReentrancyDepth,
		domain.ErrUpstreamTemporary,
	} {
		if errors.Is(err, s) {
			return domain.WrapError(s, err.Error()), true
		}
	}
	return nil, false
}

// mapAgentWeChatError maps HTTP status codes, APIError codes, and transport errors
// into platform-agnostic core/domain sentinel errors.
func mapAgentWeChatError(err error) error {
	if err == nil {
		return nil
	}
	if preserved, ok := preserveDomainSentinel(err); ok {
		return preserved
	}
	if errors.Is(err, context.Canceled) {
		return domain.WrapError(domain.ErrUpstreamTemporary, "request canceled", domain.WithRetryable(false, 0))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return domain.WrapError(domain.ErrUpstreamTemporary, "request timed out", domain.WithRetryable(true, 0))
	}

	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return domain.WrapError(domain.ErrUpstreamTemporary, err.Error(), domain.WithRetryable(true, 0))
	}

	code := strings.ToLower(strings.TrimSpace(apiErr.Code))
	msg := apiErr.Error()
	opts := []domain.ErrorOption{}
	if apiErr.Code != "" {
		opts = append(opts, domain.WithDetail("code", apiErr.Code))
	}
	if apiErr.StatusCode > 0 {
		opts = append(opts, domain.WithDetail("http_status", apiErr.StatusCode))
	}
	if apiErr.Reason != "" {
		opts = append(opts, domain.WithDetail("reason", apiErr.Reason))
	}
	if apiErr.UpstreamStatus > 0 {
		opts = append(opts, domain.WithDetail("upstream_status", apiErr.UpstreamStatus))
	}

	if code == "needs_review" {
		return needsReviewError("operation", apiErr.Pin, apiErr.Code, apiErr.Reason)
	}
	if apiErr.Expired || code == "event_cursor_expired" || apiErr.StatusCode == http.StatusGone {
		opts = append(opts, domain.WithRemediation("Reset the event stream cursor with newest=true and re-sync state."))
		return domain.WrapError(domain.ErrCursorExpired, msg, opts...)
	}

	switch code {
	case "fold_requires_mute", "recall_window_expired", "group_pin_limit_reached":
		return domain.WrapError(domain.ErrInvalidArgument, msg, opts...)
	case "idempotency_conflict", "idempotency_key_reused":
		return domain.WrapError(domain.ErrIdempotencyConflict, msg, opts...)
	case "unsupported_capability", "capability_unavailable":
		return domain.WrapError(domain.ErrUnsupportedCapability, msg, opts...)
	case "auth_required", "account_logged_out", "session_expired":
		return domain.WrapError(domain.ErrAuthRequired, msg, opts...)
	case "rate_limited", "too_many_requests":
		opts = append(opts, domain.WithRetryable(true, apiErr.RetryAfter))
		return domain.WrapError(domain.ErrRateLimited, msg, opts...)
	case "payload_too_large":
		return domain.WrapError(domain.ErrPayloadTooLarge, msg, opts...)
	}

	switch apiErr.StatusCode {
	case http.StatusUnauthorized:
		return domain.WrapError(domain.ErrAuthRequired, msg, opts...)
	case http.StatusForbidden:
		return domain.WrapError(domain.ErrPermissionDenied, msg, opts...)
	case http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, msg, opts...)
	case http.StatusConflict:
		if strings.Contains(code, "idempot") {
			return domain.WrapError(domain.ErrIdempotencyConflict, msg, opts...)
		}
		if strings.Contains(code, "exist") || strings.Contains(code, "duplicate") {
			return domain.WrapError(domain.ErrAlreadyExists, msg, opts...)
		}
		return domain.WrapError(domain.ErrIdempotencyConflict, msg, opts...)
	case http.StatusRequestEntityTooLarge:
		return domain.WrapError(domain.ErrPayloadTooLarge, msg, opts...)
	case http.StatusTooManyRequests:
		opts = append(opts, domain.WithRetryable(true, apiErr.RetryAfter))
		return domain.WrapError(domain.ErrRateLimited, msg, opts...)
	case http.StatusNotImplemented:
		return domain.WrapError(domain.ErrUnsupportedCapability, msg, opts...)
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return domain.WrapError(domain.ErrInvalidArgument, msg, opts...)
	default:
		if apiErr.StatusCode >= 500 || apiErr.Retryable {
			opts = append(opts, domain.WithRetryable(true, apiErr.RetryAfter))
		}
		return domain.WrapError(domain.ErrUpstreamTemporary, msg, opts...)
	}
}

func validatePathSegment(label, val string) error {
	if strings.TrimSpace(val) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("%s must not be empty", label))
	}
	for i := 0; i < len(val); i++ {
		if val[i] < 0x20 || val[i] == 0x7f {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("%s contains control characters", label))
		}
	}
	if strings.Contains(val, "/") || strings.Contains(val, "\\") {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("%s must not contain path separators", label))
	}
	return nil
}

func readBoundedBody(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = 16 * 1024 * 1024
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, domain.WrapError(domain.ErrPayloadTooLarge, fmt.Sprintf("response body exceeded %d bytes", limit))
	}
	return data, nil
}

// uncertainNativeError returns a non-retryable domain error signaling that a
// native state-mutating RPC failed ambiguously after submission. Callers must
// not automatically retry the action.
func uncertainNativeError(op string, err error) error {
	msg := fmt.Sprintf("native %s outcome is uncertain", op)
	if err != nil {
		msg += ": " + err.Error()
	}
	return domain.WrapError(
		domain.ErrUpstreamTemporary,
		msg,
		domain.WithDetail("needs_review", true),
		domain.WithDetail("operation", op),
		domain.WithRetryable(false, 0),
		domain.WithRemediation("Do NOT automatically retry this mutation; inspect the conversation, room, or contact state manually first."),
	)
}

// mapNativeError maps internal/driver, internal/client, internal/model, and
// internal/state/msgxml errors into platform-agnostic core/domain sentinel errors.
func mapNativeError(err error) error {
	if err == nil {
		return nil
	}
	if preserved, ok := preserveDomainSentinel(err); ok {
		return preserved
	}
	if errors.Is(err, context.Canceled) {
		return domain.WrapError(domain.ErrUpstreamTemporary, "native request canceled", domain.WithRetryable(false, 0))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return domain.WrapError(domain.ErrUpstreamTemporary, "native request timed out", domain.WithRetryable(true, 0))
	}

	var driverRej *driver.ServiceRejected
	if errors.As(err, &driverRej) {
		return mapNativeServiceCode(driverRej.Service, driverRej.Code, driverRej.Error())
	}
	var clientRej *client.ServiceRejected
	if errors.As(err, &clientRej) {
		return mapNativeServiceCode(clientRej.Service, clientRej.Code, clientRej.Error())
	}
	var lanErr *client.LANError
	if errors.As(err, &lanErr) {
		return domain.WrapError(
			domain.ErrAuthRequired,
			lanErr.Error(),
			domain.WithDetail("lan_reason", lanErr.Reason),
		)
	}

	switch {
	case errors.Is(err, driver.ErrSessionStopped),
		errors.Is(err, client.ErrAccountStopped),
		errors.Is(err, client.ErrLoginExpired),
		errors.Is(err, client.ErrLoginTerminal),
		errors.Is(err, client.ErrLoginNotApproved):
		return domain.WrapError(domain.ErrAuthRequired, err.Error())
	case errors.Is(err, client.ErrLANChallengeUnsupported):
		return domain.WrapError(
			domain.ErrUnsupportedCapability,
			err.Error(),
			domain.WithRemediation("Set enable_lan_login=true in account config to allow the temporary local LAN risk-check listener."),
		)
	case errors.Is(err, driver.ErrFriendSearchRequired),
		errors.Is(err, client.ErrFriendTicketMissing):
		return domain.WrapError(domain.ErrInvalidArgument, err.Error())
	case errors.Is(err, driver.ErrContactUnavailable),
		errors.Is(err, client.ErrContactUnavailable),
		errors.Is(err, model.ErrNotCached),
		errors.Is(err, model.ErrImageQualityUnavailable):
		return domain.WrapError(domain.ErrNotFound, err.Error())
	case errors.Is(err, driver.ErrMediaUpload),
		errors.Is(err, client.ErrMediaUpload):
		return domain.WrapError(
			domain.ErrUpstreamTemporary,
			err.Error(),
			domain.WithRetryable(true, 0),
			domain.WithDetail("media_upload_failed", true),
		)
	case errors.Is(err, model.ErrResourceLimit),
		errors.Is(err, msgxml.ErrResourceLimit):
		return domain.WrapError(domain.ErrPayloadTooLarge, err.Error())
	case errors.Is(err, client.ErrInvalidQuery),
		errors.Is(err, model.ErrInvalidQuery),
		errors.Is(err, model.ErrInvalidMetadata),
		errors.Is(err, msgxml.ErrInvalidMetadata):
		return domain.WrapError(domain.ErrInvalidArgument, err.Error())
	case errors.Is(err, model.ErrUnavailable),
		errors.Is(err, model.ErrUnsupportedImage),
		errors.Is(err, model.ErrUnsupportedFile),
		errors.Is(err, model.ErrUnsupportedMedia),
		errors.Is(err, msgxml.ErrUnsupported):
		return domain.WrapError(domain.ErrUnsupportedCapability, err.Error())
	default:
		return domain.WrapError(domain.ErrUpstreamTemporary, err.Error(), domain.WithRetryable(true, 0))
	}
}

func mapNativeServiceCode(service string, code int32, msg string) error {
	opts := []domain.ErrorOption{
		domain.WithDetail("service", service),
		domain.WithDetail("service_code", code),
	}
	switch code {
	case -13, -100, -2023, -301:
		return domain.WrapError(domain.ErrAuthRequired, msg, opts...)
	case -24, -34, -44:
		opts = append(opts, domain.WithRetryable(true, 5*time.Second))
		return domain.WrapError(domain.ErrRateLimited, msg, opts...)
	case -22, -46, -120, -124:
		return domain.WrapError(domain.ErrPermissionDenied, msg, opts...)
	default:
		opts = append(opts, domain.WithRetryable(false, 0))
		return domain.WrapError(domain.ErrUpstreamTemporary, msg, opts...)
	}
}
