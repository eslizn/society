package dianpingpersonal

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
	defaultWebBaseURL    = "https://www.dianping.com"
	defaultMobileBaseURL = "https://m.dianping.com"
	defaultUserAgent     = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1"
	maxMediaBytes        = 32 << 20
)

// Config holds normalized settings for a dianping.personal_web driver instance.
type Config struct {
	Cookie               string
	MemberID             string
	CityID               int
	WatchUsers           []string
	WatchShops           []string
	PollInterval         time.Duration
	UserAgent            string
	WebBaseURL           string
	MobileBaseURL        string
	DataGatewayURL       string
	DataGatewayAPIKey    string
	UseInMemoryTransport bool
}

func parseConfig(raw map[string]any) Config {
	pollSec := configInt(raw, "poll_interval_seconds", 0)
	if pollSec < 0 {
		pollSec = 0
	}
	return Config{
		Cookie:               configString(raw, "cookie"),
		MemberID:             configString(raw, "member_id"),
		CityID:               configInt(raw, "city_id", 2),
		WatchUsers:           configStringSlice(raw, "watch_users"),
		WatchShops:           configStringSlice(raw, "watch_shops"),
		PollInterval:         time.Duration(pollSec) * time.Second,
		UserAgent:            defaultStr(configString(raw, "user_agent"), defaultUserAgent),
		WebBaseURL:           strings.TrimRight(defaultStr(configString(raw, "web_base_url"), defaultWebBaseURL), "/"),
		MobileBaseURL:        strings.TrimRight(defaultStr(configString(raw, "mobile_base_url"), defaultMobileBaseURL), "/"),
		DataGatewayURL:       strings.TrimRight(configString(raw, "data_gateway_url"), "/"),
		DataGatewayAPIKey:    configString(raw, "data_gateway_api_key"),
		UseInMemoryTransport: configBool(raw, "use_in_memory_transport", false),
	}
}

func hasSessionCookie(cookie string) bool {
	c := strings.TrimSpace(cookie)
	return c != "" && (strings.Contains(c, "dper=") || strings.Contains(c, "ll=") || strings.Contains(c, "uamo=") || strings.Contains(c, "ctu="))
}

// containsPUA reports whether s contains any Unicode Private Use Area rune
// (U+E000..U+F8FF), which Dianping uses for custom-font text obfuscation.
// Society flags such text transparently and never attempts font deobfuscation.
func containsPUA(s string) bool {
	for _, r := range s {
		if r >= 0xE000 && r <= 0xF8FF {
			return true
		}
	}
	return false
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
	return strings.TrimSpace(s)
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

func normalizeStar(raw int) float64 {
	if raw <= 0 {
		return 0
	}
	if raw > 5 {
		return float64(raw) / 10.0
	}
	return float64(raw)
}
