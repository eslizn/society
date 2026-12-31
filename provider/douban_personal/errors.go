package doubanpersonal

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
)

func isAntiBotRedirect(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		lower := strings.ToLower(rawURL)
		return strings.Contains(lower, "sec.douban.com") || strings.Contains(lower, "misc.douban.com")
	}
	host := strings.ToLower(u.Hostname())
	return host == "sec.douban.com" || strings.HasSuffix(host, ".sec.douban.com") ||
		host == "misc.douban.com" || strings.HasSuffix(host, ".misc.douban.com")
}

func isLoginRedirect(rawURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	return strings.Contains(lower, "accounts.douban.com/passport/login") ||
		strings.Contains(lower, "/accounts/login")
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

func antiBotError(detail string) error {
	msg := "Douban anti-bot challenge detected (sec.douban.com); automatic PoW/CAPTCHA bypass is disabled"
	if strings.TrimSpace(detail) != "" {
		msg = detail
	}
	return domain.WrapError(domain.ErrRateLimited, msg,
		domain.WithRetryable(true, 30*time.Second),
		domain.WithRemediation("slow down requests, complete verification in a browser if prompted, and refresh dbcl2/ck cookies"))
}

// mapDoubanError maps HTTP statuses, Frodo numeric codes, and Web AJAX errors
// strictly to core/domain sentinel errors.
func mapDoubanError(httpStatus int, code int, msg string, hdr http.Header, now time.Time) error {
	text := strings.TrimSpace(msg)
	if text == "" {
		if code != 0 {
			text = fmt.Sprintf("douban HTTP %d (code=%d)", httpStatus, code)
		} else {
			text = fmt.Sprintf("douban HTTP %d", httpStatus)
		}
	} else if code != 0 {
		text = fmt.Sprintf("douban HTTP %d (code=%d): %s", httpStatus, code, text)
	}

	lower := strings.ToLower(text)
	switch code {
	case 1062:
		return domain.WrapError(domain.ErrRateLimited, text,
			domain.WithRetryable(true, parseRetryAfter(hdr, now)),
			domain.WithRemediation("Douban rate limit reached (code 1062); wait before retrying"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("code", code))
	case 103, 104, 106, 1212:
		return domain.WrapError(domain.ErrAuthRequired, text,
			domain.WithRemediation("re-authenticate via Douban QR login or submit fresh dbcl2/ck cookies; captcha challenges are never solved automatically"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("code", code))
	case 1007:
		return domain.WrapError(domain.ErrPermissionDenied, text,
			domain.WithRemediation("verify account permissions (for example group membership before posting)"),
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("code", code))
	case 1001, 1211:
		return domain.WrapError(domain.ErrNotFound, text,
			domain.WithDetail("http_status", httpStatus),
			domain.WithDetail("code", code))
	}

	if strings.Contains(lower, "captcha") || strings.Contains(lower, "验证码") {
		return domain.WrapError(domain.ErrAuthRequired, text,
			domain.WithRemediation("Douban requested a captcha challenge; complete it in a browser and refresh dbcl2/ck cookies"),
			domain.WithDetail("http_status", httpStatus))
	}
	if strings.Contains(lower, "sec.douban.com") || strings.Contains(lower, "anti-bot") {
		return antiBotError(text)
	}
	if strings.Contains(lower, "not a member") || strings.Contains(lower, "未加入") || strings.Contains(lower, "permission") {
		return domain.WrapError(domain.ErrPermissionDenied, text,
			domain.WithRemediation("join the group or verify account write permissions on Douban"),
			domain.WithDetail("http_status", httpStatus))
	}

	switch httpStatus {
	case http.StatusUnauthorized:
		return domain.WrapError(domain.ErrAuthRequired, text,
			domain.WithRemediation("sign in via Douban QR login or provide a valid dbcl2/ck ticket"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusForbidden, 418:
		if strings.Contains(lower, "group") || strings.Contains(lower, "member") || strings.Contains(lower, "小组") {
			return domain.WrapError(domain.ErrPermissionDenied, text,
				domain.WithRemediation("join the group or verify account permissions on Douban"),
				domain.WithDetail("http_status", httpStatus))
		}
		return domain.WrapError(domain.ErrRateLimited, text,
			domain.WithRetryable(true, parseRetryAfter(hdr, now)),
			domain.WithRemediation("Douban blocked or throttled this request (HTTP "+strconv.Itoa(httpStatus)+"); wait or refresh browser cookies"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusTooManyRequests:
		return domain.WrapError(domain.ErrRateLimited, text,
			domain.WithRetryable(true, parseRetryAfter(hdr, now)),
			domain.WithRemediation("respect Retry-After before retrying Douban requests"),
			domain.WithDetail("http_status", httpStatus))
	case http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, text,
			domain.WithDetail("http_status", httpStatus))
	case http.StatusBadRequest:
		return domain.WrapError(domain.ErrInvalidArgument, text,
			domain.WithDetail("http_status", httpStatus))
	default:
		if httpStatus >= 500 {
			return domain.WrapError(domain.ErrUpstreamTemporary, text,
				domain.WithRetryable(true, 2*time.Second),
				domain.WithDetail("http_status", httpStatus))
		}
		return domain.WrapError(domain.ErrUpstreamTemporary, text,
			domain.WithDetail("http_status", httpStatus))
	}
}
