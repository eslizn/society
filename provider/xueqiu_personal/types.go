package xueqiupersonal

import (
	"crypto/sha256"
	"encoding/hex"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAPIBaseURL = "https://xueqiu.com"
	defaultWebBaseURL = "https://xueqiu.com"
	defaultUserAgent  = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	maxMediaBytes     = 32 << 20
)

// Config holds normalized settings for a xueqiu.personal_web driver instance.
type Config struct {
	Cookie                 string
	UserID                 string
	AllowAnonymousFallback bool
	WatchUsers             []string
	WatchSymbols           []string
	PollInterval           time.Duration
	UserAgent              string
	APIBaseURL             string
	WebBaseURL             string
	UseInMemoryTransport   bool
}

func parseConfig(raw map[string]any) Config {
	cookie := configString(raw, "cookie")
	userID := configString(raw, "user_id")
	if userID == "" {
		userID = extractCookieValue(cookie, "u")
	}
	pollSec := configInt(raw, "poll_interval_seconds", 0)
	if pollSec < 0 {
		pollSec = 0
	}
	return Config{
		Cookie:                 cookie,
		UserID:                 userID,
		AllowAnonymousFallback: configBool(raw, "allow_anonymous_fallback", true),
		WatchUsers:             configStringSlice(raw, "watch_users"),
		WatchSymbols:           configStringSlice(raw, "watch_symbols"),
		PollInterval:           time.Duration(pollSec) * time.Second,
		UserAgent:              defaultStr(configString(raw, "user_agent"), defaultUserAgent),
		APIBaseURL:             strings.TrimRight(defaultStr(configString(raw, "api_base_url"), defaultAPIBaseURL), "/"),
		WebBaseURL:             strings.TrimRight(defaultStr(configString(raw, "web_base_url"), defaultWebBaseURL), "/"),
		UseInMemoryTransport:   configBool(raw, "use_in_memory_transport", false),
	}
}

// hasLoginCookie reports whether cookie carries a logged-in Xueqiu browser
// session (non-empty xq_a_token plus xq_is_login=1 or xq_id_token). Anonymous
// visitor cookies often include a numeric u without login flags.
func hasLoginCookie(cookie string) bool {
	if strings.TrimSpace(cookie) == "" {
		return false
	}
	if extractCookieValue(cookie, "xq_a_token") == "" {
		return false
	}
	if extractCookieValue(cookie, "xq_is_login") == "1" {
		return true
	}
	if extractCookieValue(cookie, "xq_id_token") != "" {
		return true
	}
	return false
}

func extractCookieValue(cookieHeader, name string) string {
	if cookieHeader == "" || name == "" {
		return ""
	}
	for _, part := range strings.Split(cookieHeader, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		if strings.TrimSpace(k) == name {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func mergeCookieHeader(base string, updates map[string]string) string {
	if len(updates) == 0 {
		return base
	}
	order := make([]string, 0, len(updates)+4)
	vals := make(map[string]string)
	for _, part := range strings.Split(base, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if _, exists := vals[k]; !exists {
			order = append(order, k)
		}
		vals[k] = strings.TrimSpace(v)
	}
	for k, v := range updates {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if _, exists := vals[k]; !exists {
			order = append(order, k)
		}
		vals[k] = strings.TrimSpace(v)
	}
	parts := make([]string, 0, len(order))
	for _, k := range order {
		if vals[k] != "" {
			parts = append(parts, k+"="+vals[k])
		}
	}
	return strings.Join(parts, "; ")
}

func isValidHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

var (
	htmlBreakRe = regexp.MustCompile(`(?i)<br\s*/?>|</p>|</div>|</li>`)
	htmlTagRe   = regexp.MustCompile(`<[^>]+>`)
)

func stripHTML(raw string) string {
	if raw == "" {
		return ""
	}
	s := htmlBreakRe.ReplaceAllString(raw, "\n")
	s = htmlTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if t := strings.TrimSpace(l); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func parseUint64ID(s string) (uint64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 10, 64)
	return v, err == nil
}

func timeFromMillis(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
