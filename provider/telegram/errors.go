package telegram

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
	// Platform is the canonical platform name for Telegram adapters.
	Platform = "telegram"
	// BotProviderType is the canonical <platform>.<runtime> ID for Telegram Bot API.
	BotProviderType = "telegram.bot"
	// MTProtoProviderType is the canonical <platform>.<runtime> ID for Telegram MTProto.
	MTProtoProviderType = "telegram.mtproto"

	// DefaultBotAPIBaseURL is the default Telegram Bot API endpoint.
	DefaultBotAPIBaseURL = "https://api.telegram.org"
)

// newDefaultHTTPClient constructs an HTTP client that does NOT read environment
// variables (Proxy: nil) to comply with Society's zero-env-var guardrail.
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

type tgResponseParameters struct {
	MigrateToChatID int64 `json:"migrate_to_chat_id,omitempty"`
	RetryAfter      int   `json:"retry_after,omitempty"`
}

type tgEnvelope struct {
	OK          bool                  `json:"ok"`
	Result      json.RawMessage       `json:"result,omitempty"`
	ErrorCode   int                   `json:"error_code,omitempty"`
	Description string                `json:"description,omitempty"`
	Parameters  *tgResponseParameters `json:"parameters,omitempty"`
}

// mapTelegramError translates HTTP status codes and Telegram Bot API error
// envelopes strictly into core/domain sentinel errors.
func mapTelegramError(httpStatus int, headers http.Header, env *tgEnvelope) error {
	code := httpStatus
	desc := ""
	var retryAfter time.Duration

	if env != nil {
		if env.ErrorCode != 0 {
			code = env.ErrorCode
		}
		desc = env.Description
		if env.Parameters != nil && env.Parameters.RetryAfter > 0 {
			retryAfter = time.Duration(env.Parameters.RetryAfter) * time.Second
		}
	}
	if retryAfter == 0 && headers != nil {
		retryAfter = parseRetryAfter(headers.Get("Retry-After"))
	}
	if desc == "" {
		desc = fmt.Sprintf("telegram api error (status=%d)", code)
	}

	opts := []domain.ErrorOption{
		domain.WithDetail("platform", Platform),
		domain.WithDetail("http_status", httpStatus),
		domain.WithDetail("telegram_error_code", code),
	}

	lower := strings.ToLower(desc)
	switch {
	case code == http.StatusUnauthorized:
		return domain.WrapError(
			domain.ErrAuthRequired,
			desc,
			append(opts, domain.WithRemediation("Verify telegram bot_token or re-authenticate the account."))...,
		)
	case code == http.StatusForbidden:
		return domain.WrapError(
			domain.ErrPermissionDenied,
			desc,
			append(opts, domain.WithRemediation("Ensure the bot has required chat/admin permissions and has not been blocked."))...,
		)
	case code == http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, desc, opts...)
	case code == http.StatusRequestEntityTooLarge:
		return domain.WrapError(
			domain.ErrPayloadTooLarge,
			desc,
			append(opts, domain.WithRemediation("Reduce media size or use a local Telegram Bot API server."))...,
		)
	case code == http.StatusTooManyRequests:
		if retryAfter <= 0 {
			retryAfter = time.Second
		}
		return domain.WrapError(
			domain.ErrRateLimited,
			desc,
			append(opts,
				domain.WithRetryable(true, retryAfter),
				domain.WithRemediation("Back off and retry after the Telegram FloodWait / Retry-After interval."),
			)...,
		)
	case code == http.StatusBadRequest:
		switch {
		case strings.Contains(lower, "not found") || strings.Contains(lower, "chat not found") || strings.Contains(lower, "user_not_found"):
			return domain.WrapError(domain.ErrNotFound, desc, opts...)
		case strings.Contains(lower, "not enough rights") || strings.Contains(lower, "forbidden") || strings.Contains(lower, "administrator rights"):
			return domain.WrapError(domain.ErrPermissionDenied, desc, opts...)
		case strings.Contains(lower, "too large") || strings.Contains(lower, "file is too big"):
			return domain.WrapError(domain.ErrPayloadTooLarge, desc, opts...)
		default:
			return domain.WrapError(domain.ErrInvalidArgument, desc, opts...)
		}
	case code >= 500 || code == 0:
		return domain.WrapError(
			domain.ErrUpstreamTemporary,
			desc,
			append(opts, domain.WithRetryable(true, retryAfter))...,
		)
	default:
		return domain.WrapError(
			domain.ErrUpstreamTemporary,
			desc,
			append(opts, domain.WithRetryable(true, retryAfter))...,
		)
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
	if t, err := http.ParseTime(val); err == nil {
		if d := time.Until(t); d > 0 {
			return d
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
	switch s := v.(type) {
	case string:
		return strings.TrimSpace(s)
	case fmt.Stringer:
		return strings.TrimSpace(s.String())
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

func configInt64(cfg map[string]any, key string) int64 {
	if len(cfg) == 0 {
		return 0
	}
	v, ok := cfg[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case int:
		return int64(n)
	case int32:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	case string:
		i, _ := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i
	default:
		return 0
	}
}

func configBool(cfg map[string]any, key string) bool {
	if len(cfg) == 0 {
		return false
	}
	v, ok := cfg[key]
	if !ok || v == nil {
		return false
	}
	switch b := v.(type) {
	case bool:
		return b
	case string:
		switch strings.ToLower(strings.TrimSpace(b)) {
		case "true", "1", "yes", "on":
			return true
		}
	case int:
		return b != 0
	case int64:
		return b != 0
	case float64:
		return b != 0
	}
	return false
}

func parseMessageID(id string) (int64, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return 0, domain.WrapError(domain.ErrInvalidArgument, "message_id must not be empty")
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("telegram message_id %q must be an integer", id))
	}
	return n, nil
}

func normalizeResolveBlobErr(err error) error {
	return domain.NormalizeError(err)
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
