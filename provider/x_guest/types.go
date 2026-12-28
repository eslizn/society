package xguest

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAPIBaseURL  = "https://api.x.com"
	defaultWebBaseURL  = "https://x.com"
	defaultBearerToken = "Bearer AAAAAAAAAAAAAAAAAAAAANRILgAAAAAAnNwIzUejRCOuH5E6I8xnZz4puTs%3D1Zv7ttfk8LF81IUq16cHjhLTvJu4FA33AGWWjCpTnA"
	defaultUserAgent   = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	guestTokenTTL      = 45 * time.Minute
	maxMediaBytes      = 64 << 20

	// Live-verified GraphQL queryIds as of 2026-12-28.
	defaultQueryUserByScreenName      = "AMIBMjtxEEATh4z8V9GtRg"
	defaultQueryUserByRestID          = "mxaYWwt52eAb6OAzYHMVzg"
	defaultQueryUserTweets            = "mN2hRhHZqFTDnh7vOo1O7A"
	defaultQueryUserOriginalsTimeline = "keNl-IeO-93-eEGwf92lug"
	defaultQueryTweetDetail           = "559hs_YZNV4IgA3Z6zIIuw"
)

// Config holds normalized settings for an x.guest_web driver instance.
type Config struct {
	WatchUsers           []string
	PollInterval         time.Duration
	FeedMode             string // "originals" (default) | "all" | "highlights"
	APIBaseURL           string
	WebBaseURL           string
	BearerToken          string
	UserAgent            string
	QueryIDs             map[string]string
	QueryIDManifestURL   string // Strictly opt-in; empty makes zero third-party CDN calls.
	UseInMemoryTransport bool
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
	return Config{
		WatchUsers:           watch,
		PollInterval:         time.Duration(pollSec) * time.Second,
		FeedMode:             mode,
		APIBaseURL:           strings.TrimRight(defaultStr(configString(raw, "api_base_url"), defaultAPIBaseURL), "/"),
		WebBaseURL:           strings.TrimRight(defaultStr(configString(raw, "web_base_url"), defaultWebBaseURL), "/"),
		BearerToken:          defaultStr(configString(raw, "bearer_token"), defaultBearerToken),
		UserAgent:            defaultStr(configString(raw, "user_agent"), defaultUserAgent),
		QueryIDs:             configStringMap(raw, "query_ids"),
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
