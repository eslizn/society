package weibopersonal

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
)

func mapWeiboHTTPError(httpStatus int, errCode string, errMsg string, hdr http.Header, now time.Time) error {
	msg := strings.TrimSpace(errMsg)
	if msg == "" {
		if errCode != "" {
			msg = fmt.Sprintf("weibo HTTP %d (code=%s)", httpStatus, errCode)
		} else {
			msg = fmt.Sprintf("weibo HTTP %d", httpStatus)
		}
	} else if errCode != "" {
		msg = fmt.Sprintf("weibo error %s: %s", errCode, msg)
	}

	retryAfter := time.Duration(0)
	if hdr != nil {
		retryAfter = providerkit.ParseRetryAfter(hdr.Get("Retry-After"))
	}
	if httpStatus == http.StatusTooManyRequests {
		if retryAfter == 0 {
			retryAfter = 5 * time.Second
		}
		return domain.WrapError(domain.ErrRateLimited, msg,
			domain.WithRetryable(true, retryAfter),
			domain.WithRemediation("rate limited by Weibo; back off request frequency"),
			domain.WithDetail("http_status", httpStatus))
	}

	switch errCode {
	case "50114004", "50114015":
		return domain.WrapError(domain.ErrAuthRequired, msg,
			domain.WithRemediation("Weibo QR code expired; start a new QR login session"),
			domain.WithDetail("error_code", errCode))
	case "-100", "21327", "21332", "21315", "21314", "10006", "100001":
		return domain.WrapError(domain.ErrAuthRequired, msg,
			domain.WithRemediation("re-authenticate via Weibo QR login or provide a fresh logged-in browser Cookie (SUB, SUBP, XSRF-TOKEN)"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("error_code", errCode))
	case "20019", "20016", "10023", "10022":
		if retryAfter == 0 {
			retryAfter = 5 * time.Second
		}
		return domain.WrapError(domain.ErrRateLimited, msg,
			domain.WithRetryable(true, retryAfter),
			domain.WithRemediation("Weibo rate limit or anti-spam cooldown triggered; pause before retrying"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("error_code", errCode))
	case "20101", "20112", "20120", "20704":
		return domain.WrapError(domain.ErrNotFound, msg,
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("error_code", errCode))
	case "100002", "20003":
		return domain.WrapError(domain.ErrPermissionDenied, msg,
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("error_code", errCode))
	}

	lower := strings.ToLower(msg)
	if strings.Contains(lower, "登录") || strings.Contains(lower, "login") || strings.Contains(lower, "visitor") || strings.Contains(lower, "cookie") {
		return domain.WrapError(domain.ErrAuthRequired, msg,
			domain.WithRemediation("re-authenticate via Weibo QR login or provide a fresh logged-in browser Cookie (SUB, SUBP, XSRF-TOKEN)"),
			domain.WithDetail("http_status", httpStatus))
	}
	if strings.Contains(lower, "频繁") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many") {
		if retryAfter == 0 {
			retryAfter = 5 * time.Second
		}
		return domain.WrapError(domain.ErrRateLimited, msg,
			domain.WithRetryable(true, retryAfter),
			domain.WithDetail("http_status", httpStatus))
	}

	_ = now
	switch {
	case httpStatus == http.StatusUnauthorized || httpStatus == http.StatusForbidden:
		return domain.WrapError(domain.ErrAuthRequired, msg,
			domain.WithRemediation("re-authenticate via Weibo QR login or provide a fresh logged-in browser Cookie (SUB, SUBP, XSRF-TOKEN)"),
			domain.WithDetail("http_status", httpStatus))
	case httpStatus == http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, msg, domain.WithDetail("http_status", httpStatus))
	case httpStatus == http.StatusRequestEntityTooLarge:
		return domain.WrapError(domain.ErrPayloadTooLarge, msg, domain.WithDetail("http_status", httpStatus))
	case httpStatus == http.StatusBadRequest || httpStatus == http.StatusUnprocessableEntity:
		return domain.WrapError(domain.ErrInvalidArgument, msg, domain.WithDetail("http_status", httpStatus))
	case httpStatus >= 500:
		if retryAfter == 0 {
			retryAfter = time.Second
		}
		return domain.WrapError(domain.ErrUpstreamTemporary, msg,
			domain.WithRetryable(true, retryAfter),
			domain.WithDetail("http_status", httpStatus))
	default:
		return domain.WrapError(domain.ErrUpstreamTemporary, msg,
			domain.WithDetail("http_status", httpStatus))
	}
}

func isVisitorRedirect(rawURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	return strings.Contains(lower, "passport.weibo.com/visitor") ||
		strings.Contains(lower, "login.sina.com.cn/visitor") ||
		strings.Contains(lower, "weibo.com/login")
}
