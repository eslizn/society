// Package telegramcommon contains shared zero-dependency helpers for
// telegram.bot and telegram.mtproto providers.
package telegramcommon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// Platform is the canonical platform name for Telegram adapters.
const Platform = "telegram"

// ResponseParameters holds Telegram Bot API error metadata.
type ResponseParameters struct {
	MigrateToChatID int64 `json:"migrate_to_chat_id,omitempty"`
	RetryAfter      int   `json:"retry_after,omitempty"`
}

// Envelope wraps Telegram Bot API and JSON bridge responses.
type Envelope struct {
	OK          bool                `json:"ok"`
	Result      json.RawMessage     `json:"result,omitempty"`
	ErrorCode   int                 `json:"error_code,omitempty"`
	Description string              `json:"description,omitempty"`
	Parameters  *ResponseParameters `json:"parameters,omitempty"`
}

// ExtraSchemas lists canonical Telegram Extras shared by bot and MTProto drivers.
func ExtraSchemas() []provider.ExtraSchema {
	return []provider.ExtraSchema{
		{
			Key:         "telegram.parse_mode",
			Scope:       "message",
			Type:        "string",
			Enum:        []any{"HTML", "Markdown", "MarkdownV2"},
			Title:       i18n.Text{Key: "telegram.extra.parse_mode.title", Literal: "Parse Mode"},
			Description: i18n.Text{Key: "telegram.extra.parse_mode.desc", Literal: "Telegram formatting mode for text or captions (HTML, Markdown, MarkdownV2)"},
		},
		{
			Key:         "telegram.reply_markup",
			Scope:       "message",
			Type:        "object",
			Title:       i18n.Text{Key: "telegram.extra.reply_markup.title", Literal: "Reply Markup"},
			Description: i18n.Text{Key: "telegram.extra.reply_markup.desc", Literal: "InlineKeyboardMarkup, ReplyKeyboardMarkup, or ReplyKeyboardRemove JSON object"},
		},
		{
			Key:         "telegram.disable_notification",
			Scope:       "message",
			Type:        "boolean",
			Default:     false,
			Title:       i18n.Text{Key: "telegram.extra.disable_notification.title", Literal: "Disable Notification"},
			Description: i18n.Text{Key: "telegram.extra.disable_notification.desc", Literal: "Send silently without triggering a user notification"},
		},
		{
			Key:         "telegram.chat_id",
			Scope:       "publication",
			Type:        "string",
			Title:       i18n.Text{Key: "telegram.extra.chat_id.title", Literal: "Target Channel / Chat ID"},
			Description: i18n.Text{Key: "telegram.extra.chat_id.desc", Literal: "Target Telegram channel (@channel or numeric ID) for publishing or media upload"},
		},
		{
			Key:         "telegram.chat_id",
			Scope:       "media",
			Type:        "string",
			Title:       i18n.Text{Key: "telegram.extra.media_chat_id.title", Literal: "Upload Target Chat ID"},
			Description: i18n.Text{Key: "telegram.extra.media_chat_id.desc", Literal: "Target Telegram chat or channel (@channel or numeric ID) for media upload"},
		},
	}
}

// MapError translates HTTP statuses and Telegram error envelopes into core/domain sentinels.
func MapError(httpStatus int, headers http.Header, env *Envelope) error {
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
		retryAfter = providerkit.ParseRetryAfter(headers.Get("Retry-After"))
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
		return domain.WrapError(domain.ErrAuthRequired, desc, append(opts, domain.WithRemediation("Verify telegram credentials or re-authenticate the account."))...)
	case code == http.StatusForbidden:
		return domain.WrapError(domain.ErrPermissionDenied, desc, append(opts, domain.WithRemediation("Ensure the account has required chat/admin permissions."))...)
	case code == http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, desc, opts...)
	case code == http.StatusRequestEntityTooLarge:
		return domain.WrapError(domain.ErrPayloadTooLarge, desc, append(opts, domain.WithRemediation("Reduce media size or use a local Bot API server."))...)
	case code == http.StatusTooManyRequests:
		if retryAfter <= 0 {
			retryAfter = time.Second
		}
		return domain.WrapError(domain.ErrRateLimited, desc, append(opts, domain.WithRetryable(true, retryAfter))...)
	case code == http.StatusBadRequest:
		switch {
		case strings.Contains(lower, "not found") || strings.Contains(lower, "user_not_found"):
			return domain.WrapError(domain.ErrNotFound, desc, opts...)
		case strings.Contains(lower, "not enough rights") || strings.Contains(lower, "forbidden") || strings.Contains(lower, "administrator rights"):
			return domain.WrapError(domain.ErrPermissionDenied, desc, opts...)
		case strings.Contains(lower, "too large") || strings.Contains(lower, "file is too big"):
			return domain.WrapError(domain.ErrPayloadTooLarge, desc, opts...)
		default:
			return domain.WrapError(domain.ErrInvalidArgument, desc, opts...)
		}
	default:
		return domain.WrapError(domain.ErrUpstreamTemporary, desc, append(opts, domain.WithRetryable(true, retryAfter))...)
	}
}

// ConfigString returns a trimmed string value from cfg.
func ConfigString(cfg map[string]any, key string) string {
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

// ConfigInt64 extracts an int64 value from cfg.
func ConfigInt64(cfg map[string]any, key string) int64 {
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

// ParseMessageID parses a Telegram numeric message ID.
func ParseMessageID(id string) (int64, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return 0, domain.WrapError(domain.ErrInvalidArgument, "message id must not be empty")
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("telegram message id %q must be an integer", id))
	}
	return n, nil
}
