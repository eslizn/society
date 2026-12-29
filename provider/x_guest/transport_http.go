package xguest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
)

var (
	userFeaturesJSON = `{"hidden_profile_subscriptions_enabled":true,"rweb_tipjar_consumption_enabled":true,"responsive_web_graphql_exclude_directive_enabled":true,"verified_phone_label_enabled":false,"subscriptions_verification_info_is_identity_verified_enabled":true,"subscriptions_verification_info_verified_since_enabled":true,"highlights_tweets_tab_ui_enabled":true,"responsive_web_twitter_article_notes_tab_enabled":true,"subscriptions_feature_can_gift_premium":true,"creator_subscriptions_tweet_preview_api_enabled":true,"responsive_web_graphql_skip_user_profile_image_extensions_enabled":false,"responsive_web_graphql_timeline_navigation_enabled":true}`
	feedFeaturesJSON = `{"rweb_video_screen_enabled":false,"profile_label_improvements_pcf_label_in_post_enabled":true,"rweb_tipjar_consumption_enabled":true,"verified_phone_label_enabled":false,"creator_subscriptions_tweet_preview_api_enabled":true,"responsive_web_graphql_timeline_navigation_enabled":true,"responsive_web_graphql_skip_user_profile_image_extensions_enabled":false,"premium_content_api_read_enabled":false,"communities_web_enable_tweet_community_results_fetch":true,"c9s_tweet_anatomy_moderator_badge_enabled":true,"responsive_web_grok_analyze_button_fetch_trends_enabled":false,"responsive_web_grok_analyze_post_followups_enabled":false,"responsive_web_jetfuel_frame":false,"responsive_web_grok_share_attachment_enabled":true,"articles_preview_enabled":true,"responsive_web_edit_tweet_api_enabled":true,"graphql_is_translatable_rweb_tweet_is_translatable_enabled":true,"view_counts_everywhere_api_enabled":true,"longform_notetweets_consumption_enabled":true,"responsive_web_twitter_article_tweet_consumption_enabled":true,"tweet_awards_web_tipping_enabled":false,"responsive_web_grok_show_grok_translated_post":false,"responsive_web_grok_analysis_button_from_backend":false}`
	userFieldToggles = `{"withAuxiliaryUserLabels":false}`
	feedFieldToggles = `{"withArticlePlainText":true}`
)

type queryIDs struct {
	UserByScreenName      string
	UserByRestID          string
	UserTweets            string
	UserOriginalsTimeline string
	TweetDetail           string
}

// HTTPTransport communicates directly with X's public guest token activation
// and GraphQL endpoints using zero user accounts, cookies, or API keys.
type HTTPTransport struct {
	client             *http.Client
	now                func() time.Time
	apiBaseURL         string
	webBaseURL         string
	bearerToken        string
	userAgent          string
	queryIDManifestURL string

	mu            sync.RWMutex
	guestToken    string
	tokenExpiry   time.Time
	qids          queryIDs
	manifestTried bool
	userCache     map[string]domain.Contact
	handleToID    map[string]string
}

// NewHTTPTransport builds a live zero-account X Guest GraphQL transport.
func NewHTTPTransport(cfg Config, client *http.Client, now func() time.Time) *HTTPTransport {
	if client == nil {
		client = newDefaultHTTPClient()
	} else if client.Transport == nil {
		cloned := *client
		cloned.Transport = newDefaultHTTPClient().Transport
		client = &cloned
	}
	if now == nil {
		now = time.Now
	}
	qids := queryIDs{
		UserByScreenName:      defaultQueryUserByScreenName,
		UserByRestID:          defaultQueryUserByRestID,
		UserTweets:            defaultQueryUserTweets,
		UserOriginalsTimeline: defaultQueryUserOriginalsTimeline,
		TweetDetail:           defaultQueryTweetDetail,
	}
	if v := cfg.QueryIDs["UserByScreenName"]; v != "" {
		qids.UserByScreenName = v
	}
	if v := cfg.QueryIDs["UserByRestId"]; v != "" {
		qids.UserByRestID = v
	}
	if v := cfg.QueryIDs["UserTweets"]; v != "" {
		qids.UserTweets = v
	}
	if v := cfg.QueryIDs["UserOriginalsTimeline"]; v != "" {
		qids.UserOriginalsTimeline = v
	}
	if v := cfg.QueryIDs["TweetDetail"]; v != "" {
		qids.TweetDetail = v
	}
	return &HTTPTransport{
		client:             client,
		now:                now,
		apiBaseURL:         strings.TrimRight(defaultStr(cfg.APIBaseURL, defaultAPIBaseURL), "/"),
		webBaseURL:         strings.TrimRight(defaultStr(cfg.WebBaseURL, defaultWebBaseURL), "/"),
		bearerToken:        defaultStr(cfg.BearerToken, defaultBearerToken),
		userAgent:          defaultStr(cfg.UserAgent, defaultUserAgent),
		queryIDManifestURL: strings.TrimSpace(cfg.QueryIDManifestURL),
		qids:               qids,
		userCache:          make(map[string]domain.Contact),
		handleToID:         make(map[string]string),
	}
}

func (t *HTTPTransport) ensureGuestToken(ctx context.Context, forceRotate bool) (string, error) {
	now := t.now().UTC()
	t.mu.RLock()
	tok := t.guestToken
	exp := t.tokenExpiry
	t.mu.RUnlock()
	if tok != "" && !forceRotate && now.Before(exp) {
		return tok, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.apiBaseURL+"/1.1/guest/activate.json", bytes.NewReader(nil))
	if err != nil {
		return "", wrapTransportError("build guest activate request", err)
	}
	req.Header.Set("authorization", t.bearerToken)
	req.Header.Set("user-agent", t.userAgent)
	req.Header.Set("content-length", "0")

	resp, err := t.client.Do(req)
	if err != nil {
		return "", wrapTransportError("activate x guest token", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	_ = resp.Body.Close()
	if readErr != nil {
		return "", wrapTransportError("read guest activate response", readErr)
	}
	if resp.StatusCode >= 400 {
		return "", mapHTTPError(resp.StatusCode, "guest token activation failed", resp.Header, now)
	}
	var parsed struct {
		GuestToken string `json:"guest_token"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || strings.TrimSpace(parsed.GuestToken) == "" {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "guest activate returned invalid payload", domain.WithRetryable(true, 0))
	}
	t.mu.Lock()
	t.guestToken = strings.TrimSpace(parsed.GuestToken)
	t.tokenExpiry = now.Add(guestTokenTTL)
	tok = t.guestToken
	t.mu.Unlock()
	return tok, nil
}

// maybeRefreshManifest loads updated queryIds strictly when query_id_manifest_url
// is explicitly configured (zero third-party CDN traffic by default).
func (t *HTTPTransport) maybeRefreshManifest(ctx context.Context) {
	if t.queryIDManifestURL == "" {
		return
	}
	t.mu.Lock()
	if t.manifestTried {
		t.mu.Unlock()
		return
	}
	t.manifestTried = true
	t.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.queryIDManifestURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("user-agent", t.userAgent)
	resp, err := t.client.Do(req)
	if err != nil {
		return
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var ops map[string]struct {
		QueryID string `json:"queryId"`
	}
	if err := json.Unmarshal(body, &ops); err != nil {
		return
	}
	t.mu.Lock()
	if v := ops["UserByScreenName"].QueryID; v != "" {
		t.qids.UserByScreenName = v
	}
	if v := ops["UserByRestId"].QueryID; v != "" {
		t.qids.UserByRestID = v
	}
	if v := ops["UserTweets"].QueryID; v != "" {
		t.qids.UserTweets = v
	}
	if v := ops["UserOriginalsTimeline"].QueryID; v != "" {
		t.qids.UserOriginalsTimeline = v
	}
	if v := ops["TweetDetail"].QueryID; v != "" {
		t.qids.TweetDetail = v
	}
	t.mu.Unlock()
}

func (t *HTTPTransport) queryIDsSnapshot() queryIDs {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.qids
}

func (t *HTTPTransport) doGraphQL(ctx context.Context, queryID, opName, variablesJSON, featuresJSON, togglesJSON string) ([]byte, error) {
	t.maybeRefreshManifest(ctx)
	q := url.Values{
		"variables":    {variablesJSON},
		"features":     {featuresJSON},
		"fieldToggles": {togglesJSON},
	}
	fullURL := fmt.Sprintf("%s/graphql/%s/%s?%s", t.apiBaseURL, url.PathEscape(queryID), url.PathEscape(opName), q.Encode())

	// Rotate guest token at most once on 401/403/429 or x-rate-limit-remaining: 0.
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := t.ensureGuestToken(ctx, attempt > 0)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
		if err != nil {
			return nil, wrapTransportError("build graphql request", err)
		}
		req.Header.Set("authorization", t.bearerToken)
		req.Header.Set("x-guest-token", tok)
		req.Header.Set("x-twitter-active-user", "yes")
		req.Header.Set("x-twitter-client-language", "en")
		req.Header.Set("content-type", "application/json")
		req.Header.Set("user-agent", t.userAgent)

		resp, err := t.client.Do(req)
		if err != nil {
			return nil, wrapTransportError("execute x guest graphql", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, wrapTransportError("read x guest graphql response", readErr)
		}

		rateExhausted := strings.TrimSpace(resp.Header.Get("x-rate-limit-remaining")) == "0"
		if resp.StatusCode >= 400 {
			mapped := mapHTTPError(resp.StatusCode, fmt.Sprintf("x guest %s failed", opName), resp.Header, t.now().UTC())
			if attempt == 0 && (resp.StatusCode == http.StatusUnauthorized ||
				resp.StatusCode == http.StatusForbidden ||
				resp.StatusCode == http.StatusTooManyRequests) {
				lastErr = mapped
				continue
			}
			return nil, mapped
		}
		if hasData, rotate, gqlErr := inspectGraphQLErrors(body, opName, resp.Header, t.now().UTC()); !hasData && gqlErr != nil {
			if attempt == 0 && (rotate || rateExhausted) {
				lastErr = gqlErr
				continue
			}
			return nil, gqlErr
		}
		if rateExhausted {
			t.mu.Lock()
			t.tokenExpiry = time.Time{}
			t.mu.Unlock()
		}
		return body, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, domain.WrapError(domain.ErrAuthRequired, "x guest token rotation exhausted")
}

func inspectGraphQLErrors(body []byte, opName string, hdr http.Header, now time.Time) (hasData bool, shouldRotate bool, err error) {
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &env) != nil {
		return false, false, domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("x guest %s returned invalid JSON", opName),
			domain.WithRetryable(true, 0))
	}
	trimmed := bytes.TrimSpace(env.Data)
	hasData = len(trimmed) > 0 && string(trimmed) != "null" && string(trimmed) != "{}"
	if len(env.Errors) == 0 || hasData {
		return hasData, false, nil
	}
	first := env.Errors[0]
	msg := strings.TrimSpace(first.Message)
	low := strings.ToLower(msg)
	switch {
	case first.Code == 88 || strings.Contains(low, "rate limit"):
		return false, true, mapHTTPError(http.StatusTooManyRequests, fmt.Sprintf("x guest %s rate limited", opName), hdr, now)
	case first.Code == 32 || first.Code == 64 || first.Code == 215 || first.Code == 239 ||
		strings.Contains(low, "bad guest token") || strings.Contains(low, "authenticate") || strings.Contains(low, "token"):
		return false, true, domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("x guest %s token rejected: %s", opName, msg))
	case first.Code == 34 || first.Code == 144:
		return false, false, domain.WrapError(domain.ErrNotFound, msg)
	default:
		return false, false, domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("x guest %s graphql error: %s", opName, msg), domain.WithRetryable(true, 0))
	}
}

type gqlUser struct {
	RestID string `json:"rest_id"`
	Core   *struct {
		Name       string `json:"name"`
		ScreenName string `json:"screen_name"`
	} `json:"core"`
	Avatar *struct {
		ImageURL string `json:"image_url"`
	} `json:"avatar"`
	ProfileBio *struct {
		Description string `json:"description"`
	} `json:"profile_bio"`
	Legacy *struct {
		Name            string `json:"name"`
		ScreenName      string `json:"screen_name"`
		Description     string `json:"description"`
		ProfileImageURL string `json:"profile_image_url_https"`
		FollowersCount  int64  `json:"followers_count"`
		Verified        bool   `json:"verified"`
	} `json:"legacy"`
	IsBlueVerified bool `json:"is_blue_verified"`
}

func (u gqlUser) toContact(now time.Time) domain.Contact {
	name := ""
	handle := ""
	avatar := ""
	bio := ""
	followers := int64(0)
	verified := u.IsBlueVerified
	// Prefer 2026 core/avatar/profile_bio fields with legacy.* fallback.
	if u.Core != nil {
		name = u.Core.Name
		handle = u.Core.ScreenName
	}
	if u.Avatar != nil {
		avatar = u.Avatar.ImageURL
	}
	if u.ProfileBio != nil {
		bio = u.ProfileBio.Description
	}
	if u.Legacy != nil {
		if name == "" {
			name = u.Legacy.Name
		}
		if handle == "" {
			handle = u.Legacy.ScreenName
		}
		if avatar == "" {
			avatar = u.Legacy.ProfileImageURL
		}
		if bio == "" {
			bio = u.Legacy.Description
		}
		followers = u.Legacy.FollowersCount
		if u.Legacy.Verified {
			verified = true
		}
	}
	return domain.Contact{
		ContactID: u.RestID,
		Platform:  Platform,
		Name:      name,
		Handle:    handle,
		AvatarURL: avatar,
		Bio:       bio,
		UpdatedAt: now,
		Extras: domain.Extras{
			"x.rest_id":         u.RestID,
			"x.followers_count": followers,
			"x.verified":        verified,
		},
	}
}

func (t *HTTPTransport) GetUserByScreenName(ctx context.Context, handle string) (domain.Contact, error) {
	clean := normalizeHandle(handle)
	if clean == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrInvalidArgument, "screen_name is required")
	}
	vars, _ := json.Marshal(map[string]any{"screen_name": clean})
	qids := t.queryIDsSnapshot()
	body, err := t.doGraphQL(ctx, qids.UserByScreenName, "UserByScreenName", string(vars), userFeaturesJSON, userFieldToggles)
	if err != nil {
		return domain.Contact{}, err
	}
	var resp struct {
		Data struct {
			User struct {
				Result *gqlUser `json:"result"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.Contact{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode UserByScreenName", domain.WithRetryable(true, 0))
	}
	u := resp.Data.User.Result
	if u == nil || u.RestID == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x user @%s not found", clean))
	}
	c := u.toContact(t.now().UTC())
	t.mu.Lock()
	t.userCache[strings.ToLower(c.Handle)] = c
	t.userCache[c.ContactID] = c
	t.handleToID[strings.ToLower(c.Handle)] = c.ContactID
	t.mu.Unlock()
	return c, nil
}

func (t *HTTPTransport) ListCachedUsers(_ context.Context, query string, pageSize int32) ([]domain.Contact, error) {
	t.mu.RLock()
	seen := make(map[string]struct{})
	var out []domain.Contact
	q := strings.ToLower(strings.TrimSpace(query))
	for _, c := range t.userCache {
		if _, ok := seen[c.ContactID]; ok {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(c.Name+" "+c.Handle+" "+c.ContactID), q) {
			continue
		}
		seen[c.ContactID] = struct{}{}
		out = append(out, c)
	}
	t.mu.RUnlock()
	slices.SortFunc(out, func(a, b domain.Contact) int {
		return strings.Compare(a.Handle, b.Handle)
	})
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, nil
}

func (t *HTTPTransport) resolveRestID(ctx context.Context, userRef string) (string, error) {
	ref := normalizeHandle(userRef)
	if ref == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "user handle or rest_id is required")
	}
	if _, isNum := parseUint64ID(ref); isNum {
		return ref, nil
	}
	t.mu.RLock()
	id, ok := t.handleToID[strings.ToLower(ref)]
	t.mu.RUnlock()
	if ok && id != "" {
		return id, nil
	}
	c, err := t.GetUserByScreenName(ctx, ref)
	if err != nil {
		return "", err
	}
	return c.ContactID, nil
}

func (t *HTTPTransport) ListUserTweets(ctx context.Context, userRef string, feedMode string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	restID, err := t.resolveRestID(ctx, userRef)
	if err != nil {
		return nil, "", err
	}
	count := int(maxInt32(pageSize, 20))
	varsMap := map[string]any{
		"userId":                                 restID,
		"count":                                  count,
		"includePromotedContent":                 false,
		"withQuickPromoteEligibilityTweetFields": false,
		"withVoice":                              true,
		"withV2Timeline":                         true,
	}
	if strings.TrimSpace(pageToken) != "" {
		varsMap["cursor"] = strings.TrimSpace(pageToken)
	}
	vars, _ := json.Marshal(varsMap)
	qids := t.queryIDsSnapshot()
	mode := strings.ToLower(strings.TrimSpace(feedMode))
	if mode == "highlights" {
		body, err := t.doGraphQL(ctx, qids.UserOriginalsTimeline, "UserOriginalsTimeline", string(vars), feedFeaturesJSON, feedFieldToggles)
		if err != nil {
			return nil, "", err
		}
		rawItems := t.parseTimelineResponse(body)
		items := filterAuthorTweets(filterRetweets(rawItems), restID)
		return items, guardCursor(extractBottomCursor(body), pageToken, len(rawItems)), nil
	}

	body, err := t.doGraphQL(ctx, qids.UserTweets, "UserTweets", string(vars), feedFeaturesJSON, feedFieldToggles)
	if err != nil {
		// On first-page rate limit in default "originals" mode, fall back to curated UserOriginalsTimeline.
		if mode != "all" && errors.Is(err, domain.ErrRateLimited) && strings.TrimSpace(pageToken) == "" {
			fbBody, fbErr := t.doGraphQL(ctx, qids.UserOriginalsTimeline, "UserOriginalsTimeline", string(vars), feedFeaturesJSON, feedFieldToggles)
			if fbErr == nil {
				rawItems := t.parseTimelineResponse(fbBody)
				items := filterAuthorTweets(filterRetweets(rawItems), restID)
				return items, guardCursor(extractBottomCursor(fbBody), pageToken, len(rawItems)), nil
			}
		}
		return nil, "", err
	}
	rawItems := t.parseTimelineResponse(body)
	items := filterAuthorTweets(rawItems, restID)
	if mode != "all" {
		items = filterRetweets(items)
	}
	return items, guardCursor(extractBottomCursor(body), pageToken, len(rawItems)), nil
}

func filterRetweets(items []domain.Publication) []domain.Publication {
	out := make([]domain.Publication, 0, len(items))
	for _, it := range items {
		if isRT, ok := it.Extras["x.is_retweet"].(bool); ok && isRT {
			continue
		}
		out = append(out, it)
	}
	return out
}

func filterAuthorTweets(items []domain.Publication, authorRestID string) []domain.Publication {
	if authorRestID == "" {
		return items
	}
	out := make([]domain.Publication, 0, len(items))
	for _, it := range items {
		if it.AuthorID == "" || it.AuthorID == authorRestID {
			out = append(out, it)
		}
	}
	return out
}

func guardCursor(next, prev string, count int) string {
	next = strings.TrimSpace(next)
	if count == 0 || next == "" || next == strings.TrimSpace(prev) {
		return ""
	}
	return next
}

func (t *HTTPTransport) GetUserByRestID(ctx context.Context, restID string) (domain.Contact, error) {
	id := strings.TrimSpace(restID)
	if id == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrInvalidArgument, "rest_id is required")
	}
	vars, _ := json.Marshal(map[string]any{"userId": id})
	qids := t.queryIDsSnapshot()
	body, err := t.doGraphQL(ctx, qids.UserByRestID, "UserByRestId", string(vars), userFeaturesJSON, userFieldToggles)
	if err != nil {
		return domain.Contact{}, err
	}
	var resp struct {
		Data struct {
			User struct {
				Result *gqlUser `json:"result"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.Contact{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode UserByRestId", domain.WithRetryable(true, 0))
	}
	u := resp.Data.User.Result
	if u == nil || u.RestID == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x user %q not found", id))
	}
	c := u.toContact(t.now().UTC())
	t.mu.Lock()
	t.userCache[strings.ToLower(c.Handle)] = c
	t.userCache[c.ContactID] = c
	t.handleToID[strings.ToLower(c.Handle)] = c.ContactID
	t.mu.Unlock()
	return c, nil
}

func (t *HTTPTransport) fetchTweetDetailRaw(ctx context.Context, tweetID, cursor string) ([]byte, error) {
	id := strings.TrimSpace(tweetID)
	if id == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "tweet_id is required")
	}
	varsMap := map[string]any{
		"focalTweetId":                           id,
		"with_rux_injections":                    false,
		"includePromotedContent":                 false,
		"withCommunity":                          true,
		"withQuickPromoteEligibilityTweetFields": false,
		"withBirdwatchNotes":                     true,
		"withVoice":                              true,
	}
	if tok := strings.TrimSpace(cursor); tok != "" {
		varsMap["cursor"] = tok
	}
	vars, _ := json.Marshal(varsMap)
	qids := t.queryIDsSnapshot()
	return t.doGraphQL(ctx, qids.TweetDetail, "TweetDetail", string(vars), feedFeaturesJSON, feedFieldToggles)
}

func (t *HTTPTransport) GetTweetDetail(ctx context.Context, tweetID string) (domain.Publication, error) {
	id := strings.TrimSpace(tweetID)
	body, err := t.fetchTweetDetailRaw(ctx, id, "")
	if err != nil {
		return domain.Publication{}, err
	}
	items := t.parseTimelineResponse(body)
	for _, it := range items {
		if it.PublicationID == id {
			return it, nil
		}
	}
	return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x tweet %q not found", id))
}

func (t *HTTPTransport) ListReplies(ctx context.Context, tweetID string, pageSize int32, pageToken string) ([]domain.Comment, string, error) {
	id := strings.TrimSpace(tweetID)
	body, err := t.fetchTweetDetailRaw(ctx, id, pageToken)
	if err != nil {
		return nil, "", err
	}
	items := t.parseTimelineResponse(body)
	startIdx := 0
	if strings.TrimSpace(pageToken) == "" {
		for i, p := range items {
			if p.PublicationID == id {
				startIdx = i + 1
				break
			}
		}
	}
	var out []domain.Comment
	for _, p := range items[startIdx:] {
		if p.PublicationID == id {
			continue
		}
		var likes, replies int64
		if v, ok := p.Extras["x.favorite_count"].(int64); ok {
			likes = v
		}
		if v, ok := p.Extras["x.reply_count"].(int64); ok {
			replies = v
		}
		out = append(out, domain.Comment{
			CommentID:       p.PublicationID,
			Platform:        Platform,
			ContentID:       id,
			AuthorID:        p.AuthorID,
			AuthorName:      p.AuthorName,
			AuthorAvatarURL: p.AuthorAvatarURL,
			Text:            p.Body,
			LikeCount:       likes,
			ReplyCount:      replies,
			CreatedAt:       p.PublishedAt,
		})
	}
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, guardCursor(extractBottomCursor(body), pageToken, len(out)), nil
}

func (t *HTTPTransport) ReadArticle(ctx context.Context, tweetID string) (domain.ArticleContent, error) {
	id := strings.TrimSpace(tweetID)
	body, err := t.fetchTweetDetailRaw(ctx, id, "")
	if err != nil {
		return domain.ArticleContent{}, err
	}
	if title, md := extractArticleFromRaw(body, id); md != "" {
		return domain.ArticleContent{
			Title:    title,
			Markdown: md,
			URL:      fmt.Sprintf("%s/i/status/%s", t.webBaseURL, id),
		}, nil
	}
	items := t.parseTimelineResponse(body)
	for _, it := range items {
		if it.PublicationID == id {
			return domain.ArticleContent{
				Title:    defaultStr(it.Title, "@"+it.AuthorHandle),
				Author:   it.AuthorName,
				URL:      it.RemoteURL,
				Markdown: it.Body,
			}, nil
		}
	}
	return domain.ArticleContent{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x tweet or article %q not found", id))
}

func extractArticleFromRaw(raw []byte, targetID string) (title, markdown string) {
	var root any
	if json.Unmarshal(raw, &root) != nil {
		return "", ""
	}
	targetID = strings.TrimSpace(targetID)
	var walk func(v any)
	walk = func(v any) {
		if markdown != "" {
			return
		}
		switch node := v.(type) {
		case map[string]any:
			m := node
			if typ, _ := m["__typename"].(string); typ == "TweetWithVisibilityResults" {
				if inner, ok := m["tweet"].(map[string]any); ok {
					m = inner
				}
			}
			restID := stringField(m, "rest_id")
			if art, ok := m["article"].(map[string]any); ok && (targetID == "" || restID == "" || restID == targetID) {
				if ar, ok := art["article_results"].(map[string]any); ok {
					if r, ok := ar["result"].(map[string]any); ok {
						title = stringField(r, "title")
						if pt := stringField(r, "plain_text"); pt != "" {
							markdown = pt
							return
						}
						if prev := stringField(r, "preview_text"); prev != "" {
							markdown = prev
							return
						}
					}
				}
			}
			for k, child := range node {
				if k == "article" && targetID != "" && restID != "" && restID != targetID {
					continue
				}
				walk(child)
			}
		case []any:
			for _, item := range node {
				walk(item)
			}
		}
	}
	walk(root)
	return title, markdown
}

func (t *HTTPTransport) GetTweetMetrics(ctx context.Context, tweetID string) (domain.MetricSnapshot, error) {
	pub, err := t.GetTweetDetail(ctx, tweetID)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	counters := map[string]float64{}
	for src, dst := range map[string]string{
		"x.favorite_count": "likes",
		"x.retweet_count":  "retweets",
		"x.reply_count":    "replies",
		"x.view_count":     "views",
	} {
		if v, ok := pub.Extras[src].(int64); ok {
			counters[dst] = float64(v)
		}
	}
	return domain.MetricSnapshot{
		SubjectID:  pub.PublicationID,
		Platform:   Platform,
		CapturedAt: t.now().UTC(),
		Counters:   counters,
	}, nil
}

func (t *HTTPTransport) parseTimelineResponse(raw []byte) []domain.Publication {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil
	}
	var out []domain.Publication
	seen := make(map[string]struct{})
	var walk func(v any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			if tr, ok := node["tweet_results"].(map[string]any); ok {
				if pub, ok := t.parseTweetResult(tr["result"]); ok {
					if _, dup := seen[pub.PublicationID]; !dup {
						seen[pub.PublicationID] = struct{}{}
						out = append(out, pub)
					}
					return
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, item := range node {
				walk(item)
			}
		}
	}
	walk(root)
	return out
}

func (t *HTTPTransport) parseTweetResult(res any) (domain.Publication, bool) {
	m, ok := res.(map[string]any)
	if !ok {
		return domain.Publication{}, false
	}
	// Unwrap TweetWithVisibilityResults wrapper.
	if typ, _ := m["__typename"].(string); typ == "TweetWithVisibilityResults" {
		if inner, ok := m["tweet"].(map[string]any); ok {
			m = inner
		}
	}
	restID, _ := m["rest_id"].(string)
	if restID == "" {
		return domain.Publication{}, false
	}
	legacy, _ := m["legacy"].(map[string]any)
	text := stringField(legacy, "full_text")
	if nt, ok := m["note_tweet"].(map[string]any); ok {
		if ntr, ok := nt["note_tweet_results"].(map[string]any); ok {
			if r, ok := ntr["result"].(map[string]any); ok {
				if longText := stringField(r, "text"); longText != "" {
					text = longText
				}
			}
		}
	}
	var pubTime time.Time
	if created := stringField(legacy, "created_at"); created != "" {
		if parsed, err := time.Parse(time.RubyDate, created); err == nil {
			pubTime = parsed.UTC()
		}
	}
	authorID, authorName, authorHandle, authorAvatar := "", "", "", ""
	if core, ok := m["core"].(map[string]any); ok {
		if ur, ok := core["user_results"].(map[string]any); ok {
			if uRaw, ok := ur["result"].(map[string]any); ok {
				b, _ := json.Marshal(uRaw)
				var u gqlUser
				if json.Unmarshal(b, &u) == nil {
					c := u.toContact(t.now().UTC())
					authorID = c.ContactID
					authorName = c.Name
					authorHandle = c.Handle
					authorAvatar = c.AvatarURL
				}
			}
		}
	}
	var media []domain.MediaRef
	if ext, ok := legacy["extended_entities"].(map[string]any); ok {
		if list, ok := ext["media"].([]any); ok {
			for _, rawItem := range list {
				item, ok := rawItem.(map[string]any)
				if !ok {
					continue
				}
				mediaType := stringField(item, "type")
				if mediaType == "video" || mediaType == "animated_gif" {
					if best := pickBestVideoMP4(item); best != "" {
						media = append(media, domain.MediaRef{RemoteURL: best, MimeType: "video/mp4"})
						continue
					}
				}
				if img := stringField(item, "media_url_https"); isValidHTTPURL(img) {
					media = append(media, domain.MediaRef{RemoteURL: img, MimeType: "image/jpeg"})
				}
			}
		}
	}
	var viewCount int64
	if views, ok := m["views"].(map[string]any); ok {
		if vc, err := strconv.ParseInt(stringField(views, "count"), 10, 64); err == nil {
			viewCount = vc
		}
	}
	_, isRetweet := legacy["retweeted_status_result"]
	remoteURL := ""
	if authorHandle != "" {
		remoteURL = fmt.Sprintf("%s/%s/status/%s", t.webBaseURL, authorHandle, restID)
	}
	return domain.Publication{
		PublicationID:   restID,
		RemoteID:        restID,
		RemoteURL:       remoteURL,
		Platform:        Platform,
		Kind:            domain.ContentKindPost,
		Status:          domain.PublishStatusPublished,
		AuthorID:        authorID,
		AuthorName:      authorName,
		AuthorHandle:    authorHandle,
		AuthorAvatarURL: authorAvatar,
		Body:            text,
		Media:           media,
		PublishedAt:     pubTime,
		CreatedAt:       pubTime,
		UpdatedAt:       pubTime,
		Extras: domain.Extras{
			"x.rest_id":        restID,
			"x.favorite_count": int64Field(legacy, "favorite_count"),
			"x.retweet_count":  int64Field(legacy, "retweet_count"),
			"x.reply_count":    int64Field(legacy, "reply_count"),
			"x.view_count":     viewCount,
			"x.is_retweet":     isRetweet,
		},
	}, true
}

func pickBestVideoMP4(item map[string]any) string {
	vi, ok := item["video_info"].(map[string]any)
	if !ok {
		return ""
	}
	variants, ok := vi["variants"].([]any)
	if !ok {
		return ""
	}
	bestURL := ""
	bestBitrate := int64(-1)
	for _, rawV := range variants {
		v, ok := rawV.(map[string]any)
		if !ok {
			continue
		}
		if stringField(v, "content_type") != "video/mp4" {
			continue
		}
		u := stringField(v, "url")
		br := int64Field(v, "bitrate")
		if isValidHTTPURL(u) && br >= bestBitrate {
			bestBitrate = br
			bestURL = u
		}
	}
	return bestURL
}

func extractBottomCursor(raw []byte) string {
	var root any
	if json.Unmarshal(raw, &root) != nil {
		return ""
	}
	var cursor string
	var walk func(v any)
	walk = func(v any) {
		if cursor != "" {
			return
		}
		switch node := v.(type) {
		case map[string]any:
			if ct, _ := node["cursorType"].(string); ct == "Bottom" {
				if val, _ := node["value"].(string); val != "" {
					cursor = val
					return
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, item := range node {
				walk(item)
			}
		}
	}
	walk(root)
	return cursor
}

func stringField(m map[string]any, key string) string {
	if len(m) == 0 {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func int64Field(m map[string]any, key string) int64 {
	if len(m) == 0 {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	default:
		return 0
	}
}

func (t *HTTPTransport) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if len(ref.InlineBytes) > 0 {
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: sha256Hex(ref.InlineBytes),
			MimeType:   defaultStr(ref.MimeType, "application/octet-stream"),
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
			CreatedAt:  t.now().UTC(),
		}, nil
	}
	if !isValidHTTPURL(ref.RemoteURL) {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "valid remote_url or inline_bytes is required")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.RemoteURL, nil)
	if err != nil {
		return nil, domain.BlobMeta{}, wrapTransportError("build media download request", err)
	}
	req.Header.Set("user-agent", t.userAgent)
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, domain.BlobMeta{}, wrapTransportError("download x media", err)
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, domain.BlobMeta{}, mapHTTPError(resp.StatusCode, "x media download failed", resp.Header, t.now().UTC())
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMediaBytes+1))
	_ = resp.Body.Close()
	if err != nil {
		return nil, domain.BlobMeta{}, wrapTransportError("read x media", err)
	}
	if len(data) > maxMediaBytes {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrPayloadTooLarge, "x media exceeds 64 MiB limit")
	}
	mime := defaultStr(resp.Header.Get("Content-Type"), defaultStr(ref.MimeType, "application/octet-stream"))
	return io.NopCloser(bytes.NewReader(data)), domain.BlobMeta{
		BlobSHA256: sha256Hex(data),
		MimeType:   mime,
		Filename:   ref.Filename,
		SizeBytes:  int64(len(data)),
		CreatedAt:  t.now().UTC(),
	}, nil
}

func (t *HTTPTransport) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
	}
	if ref.RemoteURL != "" && !isValidHTTPURL(ref.RemoteURL) {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "invalid remote_url scheme")
	}
	return ref, nil
}
