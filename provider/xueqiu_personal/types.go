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
	defaultAPIBaseURL   = "https://api.xueqiu.com"
	defaultWebBaseURL   = "https://xueqiu.com"
	defaultStockBaseURL = "https://stock.xueqiu.com"
	defaultUserAgent    = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	maxMediaBytes       = 20 << 20
)

// Config holds normalized settings for a xueqiu.personal_web driver instance.
type Config struct {
	Cookie                 string
	UserID                 string
	AllowAnonymousFallback bool
	UserAgent              string
	APIBaseURL             string
	WebBaseURL             string
	StockBaseURL           string
}

func parseConfig(raw map[string]any) Config {
	cookie := configString(raw, "cookie")
	userID := configString(raw, "user_id")
	if userID == "" {
		userID = extractCookieValue(cookie, "u")
	}
	apiBase := strings.TrimRight(defaultStr(configString(raw, "api_base_url"), defaultAPIBaseURL), "/")
	if lower := strings.ToLower(apiBase); lower == "https://xueqiu.com" || lower == "http://xueqiu.com" {
		apiBase = defaultAPIBaseURL
	}
	stockBase := strings.TrimRight(configString(raw, "stock_base_url"), "/")
	if stockBase == "" {
		if strings.EqualFold(apiBase, defaultAPIBaseURL) {
			stockBase = defaultStockBaseURL
		} else {
			stockBase = apiBase
		}
	}
	return Config{
		Cookie:                 cookie,
		UserID:                 userID,
		AllowAnonymousFallback: configBool(raw, "allow_anonymous_fallback", true),
		UserAgent:              defaultStr(configString(raw, "user_agent"), defaultUserAgent),
		APIBaseURL:             apiBase,
		WebBaseURL:             strings.TrimRight(defaultStr(configString(raw, "web_base_url"), defaultWebBaseURL), "/"),
		StockBaseURL:           stockBase,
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
	htmlBreakRe        = regexp.MustCompile(`(?i)<br\s*/?>|</p>|</div>|</li>`)
	htmlTagRe          = regexp.MustCompile(`<[^>]+>`)
	cubeSymbolRe       = regexp.MustCompile(`^(ZH|SP)[0-9]{4,}$`)
	stockPrefixedRe    = regexp.MustCompile(`^(SH|SZ|BJ|HK)[0-9]{5,6}$`)
	stockDigitsRe      = regexp.MustCompile(`^[0-9]{5,6}$`)
	stockDigitsOnlyRe  = regexp.MustCompile(`^[0-9]+$`)
	stockASCIITickerRe = regexp.MustCompile(`^[A-Za-z]{1,6}$`)
	xqCashtagRe        = regexp.MustCompile(`\$([^$()\r\n]{1,32})\(([A-Za-z0-9._-]{1,16})\)\$`)
)

func isCubeSymbol(sym string) bool {
	return cubeSymbolRe.MatchString(strings.ToUpper(strings.TrimSpace(sym)))
}

func normalizeStockQuery(q string) string {
	u := strings.ToUpper(strings.TrimSpace(q))
	if u == "" || isCubeSymbol(u) {
		return ""
	}
	if stockPrefixedRe.MatchString(u) {
		return u
	}
	if stockDigitsRe.MatchString(u) {
		switch len(u) {
		case 6:
			switch u[0] {
			case '6', '9', '5':
				return "SH" + u
			case '0', '3', '1', '2':
				return "SZ" + u
			case '4', '8':
				return "BJ" + u
			}
		case 5:
			return "HK" + u
		}
		return ""
	}
	if stockASCIITickerRe.MatchString(u) {
		return u
	}
	return ""
}

func isStockLikeQuery(q string) bool {
	u := strings.ToUpper(strings.TrimSpace(q))
	if u == "" || isCubeSymbol(u) || strings.HasPrefix(u, "ZH") || strings.HasPrefix(u, "SP") {
		return false
	}
	return normalizeStockQuery(u) != "" || stockDigitsOnlyRe.MatchString(u)
}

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
