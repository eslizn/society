package xpersonal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAPIBaseURL       = "https://x.com/i/api"
	defaultGuestAPIBaseURL  = "https://api.x.com"
	defaultUploadBaseURL    = "https://upload.x.com"
	defaultWebBaseURL       = "https://x.com"
	defaultBearerToken      = "Bearer AAAAAAAAAAAAAAAAAAAAANRILgAAAAAAnNwIzUejRCOuH5E6I8xnZz4puTs%3D1Zv7ttfk8LF81IUq16cHjhLTvJu4FA33AGWWjCpTnA"
	defaultUserAgent        = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	guestTokenTTL           = 45 * time.Minute
	maxMediaBytes           = 64 << 20
	defaultUploadChunkBytes = 2 << 20

	// Default GraphQL queryIds (all overridable via config["query_ids"] or opt-in query_id_manifest_url).
	defaultQueryUserByScreenName         = "AMIBMjtxEEATh4z8V9GtRg"
	defaultQueryUserByRestID             = "mxaYWwt52eAb6OAzYHMVzg"
	defaultQueryUserTweets               = "mN2hRhHZqFTDnh7vOo1O7A"
	defaultQueryUserOriginalsTimeline    = "keNl-IeO-93-eEGwf92lug"
	defaultQueryTweetDetail              = "559hs_YZNV4IgA3Z6zIIuw"
	defaultQueryHomeTimeline             = "KmJCeZ__ef1fNos7tKN_fg"
	defaultQueryHomeLatestTimeline       = "IVA5BUbeYPTrpYekQH7jiA"
	defaultQuerySearchTimeline           = "vLHjqbDv7TPFMBkIIO1nOA"
	defaultQueryLikes                    = "ZjyvI1V9gajq5eclHCObzA"
	defaultQueryFollowing                = "eDqlbOS46zda8jDT8dEQ_Q"
	defaultQueryBookmarks                = "fjf5b5Lu82lYMSBRhppK2g"
	defaultQueryBookmarkFoldersSlice     = "i78YDd0Tza-dV4SYs58kRg"
	defaultQueryBookmarkFolderTimeline   = "hNY7X2xE2N7HVF6Qb_mu6w"
	defaultQueryListLatestTweetsTimeline = "UMc_lPEeKz_WiKSY8ZT7yw"
	defaultQueryCreateTweet              = "wR5Z_lEibLvkew3tF9w-Sg"
	defaultQueryCreateNoteTweet          = "_eeuQKX1-VyRP_ROM-GN7g"
	defaultQueryDeleteTweet              = "nxpZCY2K-I6QoFHAHeojFQ"
	defaultQueryCreateScheduledTweet     = "LCVzRQGxOaGnLpe01U2p5g"
	defaultQueryDeleteScheduledTweet     = "CTOVqej0JBXAZukGCqIIQg"
	defaultQueryFavoriteTweet            = "lI07N6Otwv1PhnEgXILM7A"
	defaultQueryUnfavoriteTweet          = "ZYKSe-w7KEslx3JhSIk5LA"
	defaultQueryCreateRetweet            = "mbRO74GrOvSfRcJnlMapnQ"
	defaultQueryDeleteRetweet            = "ZyZigVsNiFO6v1dEks1eWg"
	defaultQueryCreateBookmark           = "aoDbu3RHznuiSkQ9aNM67Q"
	defaultQueryDeleteBookmark           = "Wlmlj2-xzyS1GN3a6cj-mQ"
)

func defaultQueryIDs() map[string]string {
	return map[string]string{
		"UserByScreenName":         defaultQueryUserByScreenName,
		"UserByRestId":             defaultQueryUserByRestID,
		"UserTweets":               defaultQueryUserTweets,
		"UserOriginalsTimeline":    defaultQueryUserOriginalsTimeline,
		"TweetDetail":              defaultQueryTweetDetail,
		"HomeTimeline":             defaultQueryHomeTimeline,
		"HomeLatestTimeline":       defaultQueryHomeLatestTimeline,
		"SearchTimeline":           defaultQuerySearchTimeline,
		"Likes":                    defaultQueryLikes,
		"Following":                defaultQueryFollowing,
		"Bookmarks":                defaultQueryBookmarks,
		"BookmarkFoldersSlice":     defaultQueryBookmarkFoldersSlice,
		"BookmarkFolderTimeline":   defaultQueryBookmarkFolderTimeline,
		"ListLatestTweetsTimeline": defaultQueryListLatestTweetsTimeline,
		"CreateTweet":              defaultQueryCreateTweet,
		"CreateNoteTweet":          defaultQueryCreateNoteTweet,
		"DeleteTweet":              defaultQueryDeleteTweet,
		"CreateScheduledTweet":     defaultQueryCreateScheduledTweet,
		"DeleteScheduledTweet":     defaultQueryDeleteScheduledTweet,
		"FavoriteTweet":            defaultQueryFavoriteTweet,
		"UnfavoriteTweet":          defaultQueryUnfavoriteTweet,
		"CreateRetweet":            defaultQueryCreateRetweet,
		"DeleteRetweet":            defaultQueryDeleteRetweet,
		"CreateBookmark":           defaultQueryCreateBookmark,
		"DeleteBookmark":           defaultQueryDeleteBookmark,
	}
}

// TransactionIDGenerator optionally supplies x-client-transaction-id header values
// for authenticated X Web API requests. Society never ships anti-bot bypass logic;
// callers may inject their own authorized generator if required.
type TransactionIDGenerator interface {
	Generate(ctx context.Context, method, path string) (string, error)
}

// TransactionIDGeneratorFunc adapts a function to TransactionIDGenerator.
type TransactionIDGeneratorFunc func(ctx context.Context, method, path string) (string, error)

// Generate invokes f.
func (f TransactionIDGeneratorFunc) Generate(ctx context.Context, method, path string) (string, error) {
	return f(ctx, method, path)
}

// Credentials holds user session ticket fields for x.personal_web.
type Credentials struct {
	Cookie    string
	AuthToken string
	CT0       string
	TWID      string
}

// Config holds normalized settings for an x.personal_web driver instance.
type Config struct {
	Cookie               string
	AuthToken            string
	CT0                  string
	TWID                 string
	AllowGuestFallback   bool
	WatchUsers           []string
	PollInterval         time.Duration
	FeedMode             string // "originals" (default) | "all" | "highlights"
	APIBaseURL           string
	GuestAPIBaseURL      string
	UploadBaseURL        string
	WebBaseURL           string
	BearerToken          string
	UserAgent            string
	QueryIDs             map[string]string
	QueryIDManifestURL   string // Strictly opt-in; empty makes zero third-party CDN calls.
	UseInMemoryTransport bool
}

func (c Config) credentials() Credentials {
	return Credentials{
		Cookie:    c.Cookie,
		AuthToken: c.AuthToken,
		CT0:       c.CT0,
		TWID:      c.TWID,
	}
}

func parseConfig(raw map[string]any) Config {
	mode := strings.ToLower(defaultStr(configString(raw, "feed_mode"), "originals"))
	if mode != "all" && mode != "highlights" {
		mode = "originals"
	}
	pollSec := configInt(raw, "poll_interval_seconds", 0)
	if pollSec < 0 {
		pollSec = 0
	}
	watch := make([]string, 0)
	for _, u := range configStringSlice(raw, "watch_users") {
		if h := normalizeHandle(u); h != "" {
			watch = append(watch, h)
		}
	}
	cookie := configString(raw, "cookie")
	authToken := configString(raw, "auth_token")
	ct0 := configString(raw, "ct0")
	twid := defaultStr(configString(raw, "twid"), configString(raw, "user_id"))
	qids := configStringMap(raw, "query_ids")

	return Config{
		Cookie:               cookie,
		AuthToken:            authToken,
		CT0:                  ct0,
		TWID:                 twid,
		AllowGuestFallback:   configBool(raw, "allow_guest_fallback", true),
		WatchUsers:           watch,
		PollInterval:         time.Duration(pollSec) * time.Second,
		FeedMode:             mode,
		APIBaseURL:           strings.TrimRight(defaultStr(configString(raw, "api_base_url"), defaultAPIBaseURL), "/"),
		GuestAPIBaseURL:      strings.TrimRight(defaultStr(configString(raw, "guest_api_base_url"), defaultGuestAPIBaseURL), "/"),
		UploadBaseURL:        strings.TrimRight(defaultStr(configString(raw, "upload_base_url"), defaultUploadBaseURL), "/"),
		WebBaseURL:           strings.TrimRight(defaultStr(configString(raw, "web_base_url"), defaultWebBaseURL), "/"),
		BearerToken:          defaultStr(configString(raw, "bearer_token"), defaultBearerToken),
		UserAgent:            defaultStr(configString(raw, "user_agent"), defaultUserAgent),
		QueryIDs:             qids,
		QueryIDManifestURL:   configString(raw, "query_id_manifest_url"),
		UseInMemoryTransport: configBool(raw, "use_in_memory_transport", false),
	}
}

func normalizeHandle(raw string) string {
	h := strings.TrimSpace(raw)
	h = strings.TrimPrefix(h, "@")
	return strings.TrimSpace(h)
}

func isValidHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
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

func parseCookieMap(raw string) map[string]string {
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

func normalizeCredentials(creds Credentials) (Credentials, map[string]string) {
	jar := parseCookieMap(creds.Cookie)
	if v := strings.TrimSpace(creds.AuthToken); v != "" {
		jar["auth_token"] = v
	}
	if v := strings.TrimSpace(creds.CT0); v != "" {
		jar["ct0"] = v
	}
	if v := strings.TrimSpace(creds.TWID); v != "" {
		if _, isNum := parseUint64ID(v); isNum {
			jar["twid"] = "u%3D" + v
		} else {
			jar["twid"] = v
		}
	}
	norm := Credentials{
		Cookie:    buildCookieHeader(jar),
		AuthToken: jar["auth_token"],
		CT0:       jar["ct0"],
		TWID:      extractSelfUserID(buildCookieHeader(jar), creds.TWID),
	}
	return norm, jar
}

func buildCookieHeader(jar map[string]string) string {
	if len(jar) == 0 {
		return ""
	}
	keys := make([]string, 0, len(jar))
	for k, v := range jar {
		if k != "" && v != "" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+jar[k])
	}
	return strings.Join(parts, "; ")
}

func hasAuthTicket(creds Credentials) bool {
	norm, _ := normalizeCredentials(creds)
	return norm.AuthToken != "" && norm.CT0 != ""
}

func extractSelfUserID(cookie, twid string) string {
	candidates := []string{strings.TrimSpace(twid)}
	if jar := parseCookieMap(cookie); jar["twid"] != "" {
		candidates = append(candidates, jar["twid"])
	}
	for _, raw := range candidates {
		if raw == "" {
			continue
		}
		if decoded, err := url.QueryUnescape(raw); err == nil {
			raw = decoded
		}
		raw = strings.Trim(raw, `"`)
		raw = strings.TrimPrefix(raw, "u=")
		raw = strings.TrimSpace(raw)
		if _, ok := parseUint64ID(raw); ok {
			return raw
		}
	}
	return ""
}

func mergeQueryIDs(base, override map[string]string) map[string]string {
	out := maps.Clone(base)
	if out == nil {
		out = make(map[string]string)
	}
	for k, v := range override {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}
