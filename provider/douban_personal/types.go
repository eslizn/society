package doubanpersonal

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
)

const (
	defaultWebBaseURL      = "https://www.douban.com"
	defaultMobileBaseURL   = "https://m.douban.com"
	defaultAccountsBaseURL = "https://accounts.douban.com"
	defaultFrodoBaseURL    = "https://frodo.douban.com"
	defaultMovieBaseURL    = "https://movie.douban.com"
	defaultBookBaseURL     = "https://book.douban.com"
	defaultMusicBaseURL    = "https://music.douban.com"

	defaultDesktopUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/135.0.0.0 Safari/537.36"
	defaultMobileUA  = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Mobile/15E148 Safari/604.1"
	defaultFrodoUA   = "api-client/1 com.douban.frodo/7.21.0(214) Android/29 product/blueline vendor/Google model/Pixel 3 rom/android network/wifi  platform/mobile nd/1"

	defaultFrodoAPIKey    = "0dad551ec0f84ed02907ff5c42e8ec70"
	defaultFrodoAPISecret = "bf7dddc7c9cfe6f7"

	bidAlphabet     = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-"
	ticketPrefixDB1 = "db1_"
)

// Config holds explicit configuration for douban.personal_web (zero env reads).
type Config struct {
	Cookie                 string
	DBCL2                  string
	CK                     string
	BID                    string
	UID                    string
	AllowAnonymousFallback bool

	UserAgent       string
	MobileUserAgent string
	FrodoUserAgent  string
	FrodoAPIKey     string
	FrodoAPISecret  string

	AuthPollIntervalMS int
	MaxQRRefreshes     *int

	WebBaseURL      string
	MobileBaseURL   string
	AccountsBaseURL string
	FrodoBaseURL    string
	MovieBaseURL    string
	BookBaseURL     string
	MusicBaseURL    string
}

// SessionSnapshot captures the live authenticated or anonymous cookie session.
type SessionSnapshot struct {
	Cookie string
	DBCL2  string
	CK     string
	BID    string
	UID    string
	Handle string
	Name   string
}

// QRSession describes an active Douban mobile QR login challenge.
type QRSession struct {
	Code      string
	LoginURL  string
	ImageURL  string
	PNGBytes  []byte
	ExpiresAt time.Time
}

// QRPollResult describes the result of polling /j/mobile/login/qrlogin_status.
type QRPollResult struct {
	Status  string // "pending" | "scan" | "login" | "expired" | "cancel"
	Session SessionSnapshot
}

func parseConfig(raw map[string]any) Config {
	cfg := Config{
		Cookie:                 configString(raw, "cookie"),
		DBCL2:                  normalizeDBCL2(configString(raw, "dbcl2")),
		CK:                     strings.Trim(strings.TrimSpace(configString(raw, "ck")), `"`),
		BID:                    strings.Trim(strings.TrimSpace(configString(raw, "bid")), `"`),
		UID:                    configString(raw, "uid"),
		AllowAnonymousFallback: configBool(raw, "allow_anonymous_fallback", true),
		UserAgent:              configString(raw, "user_agent"),
		MobileUserAgent:        configString(raw, "mobile_user_agent"),
		FrodoUserAgent:         configString(raw, "frodo_user_agent"),
		FrodoAPIKey:            configString(raw, "frodo_api_key"),
		FrodoAPISecret:         configString(raw, "frodo_api_secret"),
		AuthPollIntervalMS:     configInt(raw, "auth_poll_interval_ms", 2000),
		WebBaseURL:             configString(raw, "web_base_url"),
		MobileBaseURL:          configString(raw, "mobile_base_url"),
		AccountsBaseURL:        configString(raw, "accounts_base_url"),
		FrodoBaseURL:           configString(raw, "frodo_base_url"),
		MovieBaseURL:           configString(raw, "movie_base_url"),
		BookBaseURL:            configString(raw, "book_base_url"),
		MusicBaseURL:           configString(raw, "music_base_url"),
	}
	if raw != nil {
		if _, has := raw["max_qr_refreshes"]; has {
			v := configInt(raw, "max_qr_refreshes", 3)
			cfg.MaxQRRefreshes = &v
		}
	}
	if cfg.Cookie != "" {
		ckMap := parseCookieHeader(cfg.Cookie)
		if cfg.DBCL2 == "" {
			cfg.DBCL2 = normalizeDBCL2(ckMap["dbcl2"])
		}
		if cfg.CK == "" {
			cfg.CK = strings.Trim(ckMap["ck"], `"`)
		}
		if cfg.BID == "" {
			cfg.BID = strings.Trim(ckMap["bid"], `"`)
		}
	}
	if cfg.UID == "" && cfg.DBCL2 != "" {
		cfg.UID = extractUIDFromDBCL2(cfg.DBCL2)
	}
	if cfg.BID == "" {
		cfg.BID = generateBID()
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = defaultDesktopUA
	}
	if cfg.MobileUserAgent == "" {
		cfg.MobileUserAgent = defaultMobileUA
	}
	if cfg.FrodoUserAgent == "" {
		cfg.FrodoUserAgent = defaultFrodoUA
	}
	if cfg.FrodoAPIKey == "" {
		cfg.FrodoAPIKey = defaultFrodoAPIKey
	}
	if cfg.FrodoAPISecret == "" {
		cfg.FrodoAPISecret = defaultFrodoAPISecret
	}

	if cfg.WebBaseURL == "" {
		cfg.WebBaseURL = defaultWebBaseURL
	}
	customWeb := strings.TrimRight(cfg.WebBaseURL, "/") != defaultWebBaseURL
	fallback := func(cur, def string) string {
		if cur != "" {
			return strings.TrimRight(cur, "/")
		}
		if customWeb {
			return strings.TrimRight(cfg.WebBaseURL, "/")
		}
		return def
	}
	cfg.WebBaseURL = strings.TrimRight(cfg.WebBaseURL, "/")
	cfg.MobileBaseURL = fallback(cfg.MobileBaseURL, defaultMobileBaseURL)
	cfg.AccountsBaseURL = fallback(cfg.AccountsBaseURL, defaultAccountsBaseURL)
	cfg.FrodoBaseURL = fallback(cfg.FrodoBaseURL, defaultFrodoBaseURL)
	cfg.MovieBaseURL = fallback(cfg.MovieBaseURL, defaultMovieBaseURL)
	cfg.BookBaseURL = fallback(cfg.BookBaseURL, defaultBookBaseURL)
	cfg.MusicBaseURL = fallback(cfg.MusicBaseURL, defaultMusicBaseURL)
	return cfg
}

func configString(raw map[string]any, key string) string {
	if raw == nil {
		return ""
	}
	v, ok := raw[key]
	if !ok || v == nil {
		return ""
	}
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	default:
		return strings.TrimSpace(fmt.Sprint(tv))
	}
}

func configInt(raw map[string]any, key string, def int) int {
	if raw == nil {
		return def
	}
	v, ok := raw[key]
	if !ok || v == nil {
		return def
	}
	switch tv := v.(type) {
	case int:
		return tv
	case int32:
		return int(tv)
	case int64:
		return int(tv)
	case float64:
		return int(tv)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(tv)); err == nil {
			return n
		}
	}
	return def
}

func configBool(raw map[string]any, key string, def bool) bool {
	if raw == nil {
		return def
	}
	v, ok := raw[key]
	if !ok || v == nil {
		return def
	}
	switch tv := v.(type) {
	case bool:
		return tv
	case string:
		if b, err := strconv.ParseBool(strings.TrimSpace(tv)); err == nil {
			return b
		}
	}
	return def
}

func generateBID() string {
	var buf [11]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "society0001"
	}
	out := make([]byte, len(buf))
	for i, b := range buf {
		out[i] = bidAlphabet[int(b)%len(bidAlphabet)]
	}
	return string(out)
}

func normalizeDBCL2(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'`)
	return strings.TrimSpace(s)
}

func extractUIDFromDBCL2(dbcl2 string) string {
	cleaned := normalizeDBCL2(dbcl2)
	id, _, ok := strings.Cut(cleaned, ":")
	if !ok {
		return ""
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	for i := range len(id) {
		if id[i] < '0' || id[i] > '9' {
			return ""
		}
	}
	return id
}

func parseCookieHeader(raw string) map[string]string {
	out := make(map[string]string)
	for _, part := range strings.Split(raw, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" {
			out[k] = v
		}
	}
	return out
}

func formatCookieHeader(cookies map[string]string) string {
	keys := make([]string, 0, len(cookies))
	for k, v := range cookies {
		if k != "" && v != "" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		v := cookies[k]
		if k == "dbcl2" {
			v = `"` + normalizeDBCL2(v) + `"`
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "; ")
}

// parseTicketInput parses a raw Cookie header, explicit fields, or a compact
// db1_<base64url> JSON ticket ({"d":dbcl2,"c":ck,"b":bid}) into a SessionSnapshot.
func parseTicketInput(secret string, fields map[string]string) (SessionSnapshot, error) {
	var snap SessionSnapshot
	trimmed := strings.TrimSpace(secret)
	if strings.HasPrefix(trimmed, ticketPrefixDB1) {
		rawB64 := strings.TrimPrefix(trimmed, ticketPrefixDB1)
		decoded, err := base64.RawURLEncoding.DecodeString(rawB64)
		if err != nil {
			// Also accept padded base64url tickets.
			decoded, err = base64.URLEncoding.DecodeString(rawB64)
			if err != nil {
				return SessionSnapshot{}, domain.WrapError(domain.ErrInvalidArgument, "invalid db1_ ticket base64 payload")
			}
		}
		var payload struct {
			D string `json:"d"`
			C string `json:"c"`
			B string `json:"b"`
		}
		if err := json.Unmarshal(decoded, &payload); err != nil {
			return SessionSnapshot{}, domain.WrapError(domain.ErrInvalidArgument, "invalid db1_ ticket JSON payload")
		}
		snap.DBCL2 = normalizeDBCL2(payload.D)
		snap.CK = strings.Trim(strings.TrimSpace(payload.C), `"`)
		snap.BID = strings.Trim(strings.TrimSpace(payload.B), `"`)
	} else if trimmed != "" {
		ckMap := parseCookieHeader(trimmed)
		if db := normalizeDBCL2(ckMap["dbcl2"]); db != "" {
			snap.Cookie = trimmed
			snap.DBCL2 = db
			snap.CK = strings.Trim(ckMap["ck"], `"`)
			snap.BID = strings.Trim(ckMap["bid"], `"`)
		} else if strings.Contains(trimmed, ":") && !strings.Contains(trimmed, ";") && !strings.Contains(trimmed, "=") {
			// Allow submitting bare dbcl2 value in secret field.
			snap.DBCL2 = normalizeDBCL2(trimmed)
		}
	}
	if fields != nil {
		if rawCookie := strings.TrimSpace(fields["cookie"]); rawCookie != "" {
			ckMap := parseCookieHeader(rawCookie)
			if snap.Cookie == "" {
				snap.Cookie = rawCookie
			}
			if snap.DBCL2 == "" {
				snap.DBCL2 = normalizeDBCL2(ckMap["dbcl2"])
			}
			if snap.CK == "" {
				snap.CK = strings.Trim(ckMap["ck"], `"`)
			}
			if snap.BID == "" {
				snap.BID = strings.Trim(ckMap["bid"], `"`)
			}
		}
		if v := normalizeDBCL2(fields["dbcl2"]); v != "" {
			snap.DBCL2 = v
		}
		if v := strings.Trim(strings.TrimSpace(fields["ck"]), `"`); v != "" {
			snap.CK = v
		}
		if v := strings.Trim(strings.TrimSpace(fields["bid"]), `"`); v != "" {
			snap.BID = v
		}
		if v := strings.TrimSpace(fields["uid"]); v != "" {
			snap.UID = v
		}
	}
	if snap.DBCL2 == "" || !strings.Contains(snap.DBCL2, ":") {
		return SessionSnapshot{}, domain.WrapError(domain.ErrInvalidArgument,
			"Douban ticket requires a valid dbcl2 cookie (<user_id>:<token>) or db1_ encoded ticket")
	}
	if snap.UID == "" {
		snap.UID = extractUIDFromDBCL2(snap.DBCL2)
	}
	cookies := parseCookieHeader(snap.Cookie)
	cookies["dbcl2"] = snap.DBCL2
	if snap.CK != "" {
		cookies["ck"] = snap.CK
	}
	if snap.BID != "" {
		cookies["bid"] = snap.BID
	}
	snap.Cookie = formatCookieHeader(cookies)
	return snap, nil
}

var (
	reSubjectURL = regexp.MustCompile(`https?://(?:(movie|book|music|www|m)\.)?douban\.com/(?:(movie|book|music|game|tv)/)?subject/(\d+)`)
	reGameURL    = regexp.MustCompile(`https?://(?:www|m)\.douban\.com/game/(\d+)`)
	rePubURL     = regexp.MustCompile(`https?://(?:www|m)\.douban\.com/(?:people/[^/]+/)?(status|note|review|topic|group/topic)/(\d+)`)
	reGroupURL   = regexp.MustCompile(`https?://(?:www|m)\.douban\.com/group/([^/?#]+)`)
	reDoulistURL = regexp.MustCompile(`https?://(?:www|m)\.douban\.com/doulist/(\d+)`)
	reDigitsOnly = regexp.MustCompile(`^\d+$`)
)

func normalizeWorkCategory(cat string) string {
	switch strings.ToLower(strings.TrimSpace(cat)) {
	case "movie", "film":
		return "movie"
	case "tv", "drama":
		return "tv"
	case "book":
		return "book"
	case "music", "album":
		return "music"
	case "game":
		return "game"
	default:
		return "movie"
	}
}

// parseWorkRef extracts (category, itemID) from inputs like "movie:1292052",
// "book:2567698", Douban subject URLs, or bare numeric IDs.
func parseWorkRef(raw, defaultCat string) (string, string) {
	s := strings.TrimSpace(raw)
	if defaultCat == "" {
		defaultCat = "movie"
	}
	if s == "" {
		return normalizeWorkCategory(defaultCat), ""
	}
	if m := reSubjectURL.FindStringSubmatch(s); len(m) == 4 {
		cat := m[2]
		if cat == "" {
			cat = m[1]
		}
		if cat == "" || cat == "www" || cat == "m" {
			cat = defaultCat
		}
		return normalizeWorkCategory(cat), m[3]
	}
	if m := reGameURL.FindStringSubmatch(s); len(m) == 2 {
		return "game", m[1]
	}
	if prefix, id, ok := strings.Cut(s, ":"); ok && id != "" {
		p := strings.ToLower(strings.TrimSpace(prefix))
		switch p {
		case "movie", "tv", "book", "music", "game":
			return p, strings.TrimSpace(id)
		}
	}
	return normalizeWorkCategory(defaultCat), s
}

// parsePubRef parses publication references such as "status:123", "group-topic:456",
// "topic:456", "note:789", "review:321", Douban URLs, or bare numeric IDs (default "status").
func parsePubRef(raw string) (string, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "status", ""
	}
	if m := rePubURL.FindStringSubmatch(s); len(m) == 3 {
		kind := m[1]
		if kind == "group/topic" {
			kind = "group-topic"
		}
		return kind, m[2]
	}
	if prefix, id, ok := strings.Cut(s, ":"); ok && id != "" {
		switch strings.ToLower(strings.TrimSpace(prefix)) {
		case "status":
			return "status", strings.TrimSpace(id)
		case "group-topic", "group_topic":
			return "group-topic", strings.TrimSpace(id)
		case "topic":
			return "topic", strings.TrimSpace(id)
		case "note":
			return "note", strings.TrimSpace(id)
		case "review":
			return "review", strings.TrimSpace(id)
		}
	}
	return "status", s
}

func parseGroupID(raw string) string {
	s := strings.TrimSpace(raw)
	if m := reGroupURL.FindStringSubmatch(s); len(m) == 2 && m[1] != "topic" {
		return m[1]
	}
	return strings.Trim(s, "/")
}

func parseDoulistID(raw string) string {
	s := strings.TrimSpace(raw)
	if m := reDoulistURL.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	return strings.TrimPrefix(strings.TrimSpace(s), "doulist:")
}

func mapMarkStatusToRexxar(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "wish", "mark":
		return "mark"
	case "do", "doing":
		return "doing"
	case "collect", "done", "":
		return "done"
	default:
		return "done"
	}
}

func mapMarkStatusToWeb(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "wish", "mark":
		return "wish"
	case "do", "doing":
		return "do"
	case "collect", "done", "":
		return "collect"
	default:
		return "collect"
	}
}

func flexString(v any) string {
	if v == nil {
		return ""
	}
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case float64:
		return strconv.FormatInt(int64(tv), 10)
	case int64:
		return strconv.FormatInt(tv, 10)
	case int:
		return strconv.Itoa(tv)
	case json.Number:
		return tv.String()
	default:
		return strings.TrimSpace(fmt.Sprint(tv))
	}
}

func flexInt64(v any) int64 {
	if v == nil {
		return 0
	}
	switch tv := v.(type) {
	case float64:
		return int64(tv)
	case int64:
		return tv
	case int:
		return int64(tv)
	case json.Number:
		if n, err := tv.Int64(); err == nil {
			return n
		}
		if f, err := tv.Float64(); err == nil {
			return int64(f)
		}
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(tv), 10, 64); err == nil {
			return n
		}
	}
	return 0
}

func flexFloat64(v any) float64 {
	if v == nil {
		return 0
	}
	switch tv := v.(type) {
	case float64:
		return tv
	case int64:
		return float64(tv)
	case int:
		return float64(tv)
	case json.Number:
		if f, err := tv.Float64(); err == nil {
			return f
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(tv), 64); err == nil {
			return f
		}
	}
	return 0
}

func defaultStr(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

func parseDoubanTime(raw string, fallback time.Time) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback
	}
	layouts := []string{
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, s, time.FixedZone("CST", 8*3600)); err == nil {
			return t.UTC()
		}
	}
	return fallback
}
