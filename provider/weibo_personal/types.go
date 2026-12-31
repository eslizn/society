package weibopersonal

import (
	"bytes"
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAPIBaseURL    = "https://weibo.com"
	defaultSSOBaseURL    = "https://passport.weibo.com"
	legacySSOBaseURL     = "https://login.sina.com.cn"
	defaultIMBaseURL     = "https://api.weibo.com"
	defaultUploadBaseURL = "https://picupload.weibo.com"
	defaultUserAgent     = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	defaultIMSource      = "209678993"
	maxMediaBytes        = 20 << 20
	maxResponseBytes     = 8 << 20
	groupTargetPrefix    = "group:"
)

// Config holds normalized settings for a weibo.personal_web driver instance.
type Config struct {
	Cookie               string
	UID                  string
	XSRFToken            string
	UserAgent            string
	APIBaseURL           string
	SSOBaseURL           string
	IMBaseURL            string
	UploadBaseURL        string
	AuthPollIntervalMS   int
	MaxQRRefreshes       *int
	DMPollIntervalSec    int
	KeepaliveIntervalSec int
}

func parseConfig(raw map[string]any) Config {
	cookie := configString(raw, "cookie")
	xsrf := configString(raw, "xsrf_token")
	if xsrf == "" {
		xsrf = extractCookieValue(cookie, "XSRF-TOKEN")
	}
	pollMS := configInt(raw, "auth_poll_interval_ms", 2000)
	var maxRefreshes *int
	if _, exists := raw["max_qr_refreshes"]; exists {
		v := configInt(raw, "max_qr_refreshes", 3)
		maxRefreshes = &v
	}
	dmPollSec := configInt(raw, "dm_poll_interval_seconds", 15)
	keepaliveSec := configInt(raw, "keepalive_interval_seconds", 1800)

	return Config{
		Cookie:               cookie,
		UID:                  configString(raw, "uid"),
		XSRFToken:            xsrf,
		UserAgent:            defaultStr(configString(raw, "user_agent"), defaultUserAgent),
		APIBaseURL:           strings.TrimRight(defaultStr(configString(raw, "api_base_url"), defaultAPIBaseURL), "/"),
		SSOBaseURL:           strings.TrimRight(defaultStr(configString(raw, "sso_base_url"), defaultSSOBaseURL), "/"),
		IMBaseURL:            strings.TrimRight(defaultStr(configString(raw, "im_base_url"), defaultIMBaseURL), "/"),
		UploadBaseURL:        strings.TrimRight(defaultStr(configString(raw, "upload_base_url"), defaultUploadBaseURL), "/"),
		AuthPollIntervalMS:   pollMS,
		MaxQRRefreshes:       maxRefreshes,
		DMPollIntervalSec:    dmPollSec,
		KeepaliveIntervalSec: keepaliveSec,
	}
}

func configString(raw map[string]any, key string) string {
	if raw == nil {
		return ""
	}
	v, ok := raw[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func configInt(raw map[string]any, key string, fallback int) int {
	if raw == nil {
		return fallback
	}
	v, ok := raw[key]
	if !ok || v == nil {
		return fallback
	}
	switch n := v.(type) {
	case int:
		return n
	case int32:
		return int(n)
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return i
		}
	}
	return fallback
}

func defaultStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return strings.TrimSpace(s)
}

func hasLoginCookie(cookie string) bool {
	return extractCookieValue(cookie, "SUB") != ""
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
	order := make([]string, 0, len(updates)+8)
	vals := make(map[string]string)
	add := func(k, v string) {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" {
			return
		}
		if _, exists := vals[k]; !exists {
			order = append(order, k)
		}
		vals[k] = v
	}
	for _, part := range strings.Split(base, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok {
			add(k, v)
		}
	}
	for k, v := range updates {
		add(k, v)
	}
	parts := make([]string, 0, len(order))
	for _, k := range order {
		if vals[k] != "" {
			parts = append(parts, k+"="+vals[k])
		}
	}
	return strings.Join(parts, "; ")
}

// parseJSONP extracts the JSON payload from Sina SSO JSONP responses such as:
//
//	window.STK_1 && STK_1({"retcode":20000000,...});
//	STK_1({...});
//
// Plain JSON inputs are returned unchanged.
func parseJSONP(body []byte) []byte {
	s := bytes.TrimSpace(body)
	if len(s) == 0 {
		return s
	}
	if s[0] == '{' || s[0] == '[' {
		return s
	}
	start := bytes.IndexByte(s, '(')
	end := bytes.LastIndexByte(s, ')')
	if start >= 0 && end > start {
		inner := bytes.TrimSpace(s[start+1 : end])
		if len(inner) > 0 {
			return inner
		}
	}
	return s
}

func extractQRScanURL(imageURL string) string {
	trimmed := strings.TrimSpace(imageURL)
	if trimmed == "" {
		return ""
	}
	if u, err := url.Parse(trimmed); err == nil {
		if data := strings.TrimSpace(u.Query().Get("data")); data != "" {
			return data
		}
	}
	return trimmed
}

func isValidHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func isPNGBytes(data []byte) bool {
	return len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n"
}

func isGroupTargetID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), groupTargetPrefix)
}

func stripGroupPrefix(id string) string {
	s := strings.TrimSpace(id)
	return strings.TrimPrefix(s, groupTargetPrefix)
}

func formatGroupTargetID(gid string) string {
	clean := stripGroupPrefix(gid)
	if clean == "" {
		return ""
	}
	return groupTargetPrefix + clean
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

func parseWeiboTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	layouts := []string{
		time.RubyDate,
		"Mon Jan 02 15:04:05 -0700 2006",
		"Mon Jan 2 15:04:05 -0700 2006",
		time.RFC3339,
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		if n > 1e12 {
			return time.UnixMilli(n).UTC()
		}
		return time.Unix(n, 0).UTC()
	}
	return time.Time{}
}

func flexID(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return strings.TrimSpace(x.String())
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	default:
		return ""
	}
}

func isWeiboHost(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "weibo.com" || strings.HasSuffix(h, ".weibo.com") ||
		h == "weibo.cn" || strings.HasSuffix(h, ".weibo.cn") ||
		h == "sinaimg.cn" || strings.HasSuffix(h, ".sinaimg.cn")
}

// QRSession describes a newly created Weibo Passport V2 or Sina SSO QR login challenge.
type QRSession struct {
	QRID      string
	ImageURL  string
	ScanURL   string
	PNGBytes  []byte
	ExpiresAt time.Time
	Mode      string // "v2" | "v1"
	SSOBase   string
}

// QRCheckResult captures the polled state of a Sina SSO QR login session.
type QRCheckResult struct {
	Status     string // "pending" | "scanned" | "confirmed" | "expired"
	StatusDesc string
	UID        string
	Nick       string
	Cookie     string
	XSRFToken  string
}

// SessionSnapshot holds the live cookie/session identity values.
type SessionSnapshot struct {
	Cookie    string
	UID       string
	XSRFToken string
}

// WebUser represents a Weibo user profile.
type WebUser struct {
	UID            string
	ScreenName     string
	AvatarURL      string
	Bio            string
	Verified       bool
	FollowersCount int64
	FriendsCount   int64
	StatusesCount  int64
	Following      bool
	FollowMe       bool
}

// WebPost represents a Weibo status/post.
type WebPost struct {
	ID            string
	MID           string
	MblogID       string
	AuthorID      string
	AuthorName    string
	Text          string
	IsLongText    bool
	CreatedAt     time.Time
	RepostsCount  int64
	CommentsCount int64
	LikesCount    int64
	Liked         bool
	Favorited     bool
	PicURLs       []string
	RemoteURL     string
}

// WebComment represents a comment on a Weibo status.
type WebComment struct {
	ID              string
	PostID          string
	ParentCommentID string
	AuthorID        string
	AuthorName      string
	AuthorAvatarURL string
	Text            string
	LikeCount       int64
	ReplyCount      int64
	CreatedAt       time.Time
}

// WebConversation represents a 1-on-1 DM peer or group chat in WebIM contacts.
type WebConversation struct {
	ID            string
	IsGroup       bool
	Name          string
	AvatarURL     string
	UnreadCount   int64
	LastMessageID string
	LastText      string
	LastTime      time.Time
}

// WebDirectMessage represents a single WebIM 1-on-1 or group chat message.
type WebDirectMessage struct {
	ID             string
	ConversationID string
	IsGroup        bool
	SenderID       string
	SenderName     string
	Text           string
	MediaURLs      []string
	IsOutgoing     bool
	CreatedAt      time.Time
}

// WebCollection represents a bookmarked Weibo status.
type WebCollection struct {
	PostID    string
	Post      WebPost
	CreatedAt time.Time
}

// UploadedMedia holds metadata returned from Weibo image uploads.
type UploadedMedia struct {
	ID        string
	RemoteURL string
	MimeType  string
	SizeBytes int64
}
