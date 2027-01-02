package xweb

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

	defaultQueryViewer                   = "TpQxQtWMTMnIAMPlMGMqNw"
	defaultQueryUserByScreenName         = "AMIBMjtxEEATh4z8V9GtRg"
	defaultQueryUserByRestID             = "mxaYWwt52eAb6OAzYHMVzg"
	defaultQueryUserTweets               = "mN2hRhHZqFTDnh7vOo1O7A"
	defaultQueryUserOriginalsTimeline    = "keNl-IeO-93-eEGwf92lug"
	defaultQueryTweetDetail              = "lAupyVZsL-_LtGuRfwzAaQ"
	defaultQueryHomeTimeline             = "gAjp1FPX2H4BOg7InW6LUA"
	defaultQueryHomeLatestTimeline       = "wMAJeFu5zFKGqVJYUtf1KA"
	defaultQuerySearchTimeline           = "sWZ1gDRWJeyq091NSuyu8A"
	defaultQueryLikes                    = "T3d9dQSqYsXq277yhUgNJQ"
	defaultQueryFollowing                = "28TzLNUpOoduwH1w8n3vlw"
	defaultQueryFollowers                = "Xe3y9_ndZ9-RtWz8zd_wpg"
	defaultQueryBookmarks                = "-o3LMml9J5Q8INq3-2dxlw"
	defaultQueryBookmarkFoldersSlice     = "i78YDd0Tza-dV4SYs58kRg"
	defaultQueryBookmarkFolderTimeline   = "IBPR7BliC4dF-i_sAv8c8A"
	defaultQueryListLatestTweetsTimeline = "7yT614JXCjkdG42WhigQ6A"
	defaultQueryCreateTweet              = "XDnXQiTvqHPuGYj-cyt0dQ"
	defaultQueryCreateNoteTweet          = "-4w2t0NQA1bRTDQm7ANSiQ"
	defaultQueryDeleteTweet              = "nxpZCY2K-I6QoFHAHeojFQ"
	defaultQueryCreateScheduledTweet     = "LCVzRQGxOaGnOnYH01NQXg"
	defaultQueryDeleteScheduledTweet     = "CTOVqej0JBXAZSwkp1US0g"
	defaultQueryFavoriteTweet            = "lI07N6Otwv1PhnEgXILM7A"
	defaultQueryUnfavoriteTweet          = "ZYKSe-w7KEslx3JhSIk5LA"
	defaultQueryCreateRetweet            = "mbRO74GrOvSfRcJnlMapnQ"
	defaultQueryDeleteRetweet            = "ZyZigVsNiFO6v1dEks1eWg"
	defaultQueryCreateBookmark           = "aoDbu3RHznuiSkQ9aNM67Q"
	defaultQueryDeleteBookmark           = "Wlmlj2-xzyS1GN3a6cj-mQ"
)

func defaultQueryIDs() map[string]string {
	return map[string]string{
		"Viewer":                   defaultQueryViewer,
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
		"Followers":                defaultQueryFollowers,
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

// Credentials holds user session ticket fields for x.web.
type Credentials struct {
	Cookie    string
	AuthToken string
	CT0       string
	TWID      string
}

// Config holds normalized settings for an x.web driver instance.
type Config struct {
	Cookie             string
	AuthToken          string
	CT0                string
	TWID               string
	GuestOnly          bool
	AllowGuestFallback bool
	FeedMode           string // "originals" | "all" | "highlights"
	APIBaseURL         string
	GuestAPIBaseURL    string
	UploadBaseURL      string
	WebBaseURL         string
	BearerToken        string
	UserAgent          string
	QueryIDs           map[string]string
	QueryIDManifestURL string // Strictly opt-in; empty makes zero third-party calls.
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
	guestOnly := configBool(raw, "guest_only", false)
	return Config{
		Cookie:             configString(raw, "cookie"),
		AuthToken:          configString(raw, "auth_token"),
		CT0:                configString(raw, "ct0"),
		TWID:               defaultStr(configString(raw, "twid"), configString(raw, "user_id")),
		GuestOnly:          guestOnly,
		AllowGuestFallback: configBool(raw, "allow_guest_fallback", true),
		FeedMode:           mode,
		APIBaseURL:         strings.TrimRight(defaultStr(configString(raw, "api_base_url"), defaultAPIBaseURL), "/"),
		GuestAPIBaseURL:    strings.TrimRight(defaultStr(configString(raw, "guest_api_base_url"), defaultGuestAPIBaseURL), "/"),
		UploadBaseURL:      strings.TrimRight(defaultStr(configString(raw, "upload_base_url"), defaultUploadBaseURL), "/"),
		WebBaseURL:         strings.TrimRight(defaultStr(configString(raw, "web_base_url"), defaultWebBaseURL), "/"),
		BearerToken:        defaultStr(configString(raw, "bearer_token"), defaultBearerToken),
		UserAgent:          defaultStr(configString(raw, "user_agent"), defaultUserAgent),
		QueryIDs:           configStringMap(raw, "query_ids"),
		QueryIDManifestURL: configString(raw, "query_id_manifest_url"),
	}
}

func normalizeHandle(raw string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
}

func isValidHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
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

func stripCookieHeaderPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	for len(s) >= 7 && strings.EqualFold(s[:7], "cookie:") {
		s = strings.TrimSpace(s[7:])
	}
	return s
}

func parseCookieMap(raw string) map[string]string {
	out := make(map[string]string)
	for _, part := range strings.Split(stripCookieHeaderPrefix(raw), ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch strings.ToLower(k) {
		case "auth_token":
			k = "auth_token"
		case "ct0":
			k = "ct0"
		case "twid":
			k = "twid"
		}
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
	cookie := buildCookieHeader(jar)
	return Credentials{
		Cookie:    cookie,
		AuthToken: jar["auth_token"],
		CT0:       jar["ct0"],
		TWID:      extractSelfUserID(cookie, creds.TWID),
	}, jar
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
		raw = strings.TrimSpace(strings.TrimPrefix(strings.Trim(raw, `"`), "u="))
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
