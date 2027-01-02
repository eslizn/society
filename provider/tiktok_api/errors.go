package tiktokapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
)

type apiErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	LogID   string `json:"log_id"`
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

func mapHTTPError(status int, hdr http.Header, body []byte, now time.Time) error {
	msg := fmt.Sprintf("tiktok API HTTP %d", status)
	var envelope struct {
		Error apiErrorBody `json:"error"`
	}
	if json.Unmarshal(body, &envelope) == nil && (envelope.Error.Code != "" || envelope.Error.Message != "") {
		if known := mapKnownAPIError(envelope.Error); known != nil {
			return known
		}
		msg = fmt.Sprintf("tiktok API error (%s): %s", envelope.Error.Code, envelope.Error.Message)
	} else {
		var oauthErr struct {
			Error     string `json:"error"`
			ErrorDesc string `json:"error_description"`
		}
		if json.Unmarshal(body, &oauthErr) == nil && (oauthErr.Error != "" || oauthErr.ErrorDesc != "") {
			apiErr := apiErrorBody{Code: oauthErr.Error, Message: oauthErr.ErrorDesc}
			if known := mapKnownAPIError(apiErr); known != nil {
				return known
			}
			msg = fmt.Sprintf("tiktok API error (%s): %s", apiErr.Code, apiErr.Message)
		}
	}
	switch status {
	case http.StatusUnauthorized:
		return domain.WrapError(domain.ErrAuthRequired, msg,
			domain.WithRemediation("re-authenticate the TikTok account via OAuth 2.0 PKCE or refresh the access_token"),
			domain.WithDetail("http_status", status))
	case http.StatusForbidden:
		return domain.WrapError(domain.ErrPermissionDenied, msg,
			domain.WithRemediation("verify TikTok app scopes and Content Posting API audit status"),
			domain.WithDetail("http_status", status))
	case http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, msg, domain.WithDetail("http_status", status))
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return domain.WrapError(domain.ErrInvalidArgument, msg, domain.WithDetail("http_status", status))
	case http.StatusRequestEntityTooLarge:
		return domain.WrapError(domain.ErrPayloadTooLarge, msg, domain.WithDetail("http_status", status))
	case http.StatusTooManyRequests:
		return domain.WrapError(domain.ErrRateLimited, msg,
			domain.WithRetryable(true, parseRetryAfter(hdr, now)),
			domain.WithRemediation("respect Retry-After before retrying TikTok API calls"),
			domain.WithDetail("http_status", status))
	default:
		if status >= 500 {
			return domain.WrapError(domain.ErrUpstreamTemporary, msg,
				domain.WithRetryable(true, 0),
				domain.WithDetail("http_status", status))
		}
		return domain.WrapError(domain.ErrUpstreamTemporary, msg,
			domain.WithDetail("http_status", status))
	}
}

func mapKnownAPIError(apiErr apiErrorBody) error {
	if apiErr.Code == "" || strings.EqualFold(apiErr.Code, "ok") {
		return nil
	}
	msg := fmt.Sprintf("tiktok error %s: %s", apiErr.Code, apiErr.Message)
	switch strings.ToLower(apiErr.Code) {
	case "access_token_invalid", "invalid_grant", "invalid_token", "unauthorized", "unauthorized_client":
		return domain.WrapError(domain.ErrAuthRequired, msg)
	case "scope_not_authorized", "unaudited_client_can_only_post_to_private_accounts", "spam_risk_too_many_posts":
		return domain.WrapError(domain.ErrPermissionDenied, msg)
	case "rate_limit_exceeded":
		return domain.WrapError(domain.ErrRateLimited, msg, domain.WithRetryable(true, 0))
	case "invalid_param", "invalid_params":
		return domain.WrapError(domain.ErrInvalidArgument, msg)
	default:
		return nil
	}
}

func mapAPIError(apiErr apiErrorBody) error {
	if apiErr.Code == "" || strings.EqualFold(apiErr.Code, "ok") {
		return nil
	}
	if known := mapKnownAPIError(apiErr); known != nil {
		return known
	}
	msg := fmt.Sprintf("tiktok error %s: %s", apiErr.Code, apiErr.Message)
	return domain.WrapError(domain.ErrUpstreamTemporary, msg, domain.WithRetryable(true, 0))
}

func wrapTransportError(err error) error {
	return providerkit.MapTransportError(err)
}
