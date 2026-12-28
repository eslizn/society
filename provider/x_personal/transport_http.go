package xpersonal

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
)

var (
	userFeaturesJSON = `{"hidden_profile_subscriptions_enabled":true,"rweb_tipjar_consumption_enabled":true,"responsive_web_graphql_exclude_directive_enabled":true,"verified_phone_label_enabled":false,"subscriptions_verification_info_is_identity_verified_enabled":true,"subscriptions_verification_info_verified_since_enabled":true,"highlights_tweets_tab_ui_enabled":true,"responsive_web_twitter_article_notes_tab_enabled":true,"subscriptions_feature_can_gift_premium":true,"creator_subscriptions_tweet_preview_api_enabled":true,"responsive_web_graphql_skip_user_profile_image_extensions_enabled":false,"responsive_web_graphql_timeline_navigation_enabled":true}`
	feedFeaturesJSON = `{"rweb_video_screen_enabled":false,"profile_label_improvements_pcf_label_in_post_enabled":true,"rweb_tipjar_consumption_enabled":true,"verified_phone_label_enabled":false,"creator_subscriptions_tweet_preview_api_enabled":true,"responsive_web_graphql_timeline_navigation_enabled":true,"responsive_web_graphql_skip_user_profile_image_extensions_enabled":false,"premium_content_api_read_enabled":false,"communities_web_enable_tweet_community_results_fetch":true,"c9s_tweet_anatomy_moderator_badge_enabled":true,"responsive_web_grok_analyze_button_fetch_trends_enabled":false,"responsive_web_grok_analyze_post_followups_enabled":false,"responsive_web_jetfuel_frame":false,"responsive_web_grok_share_attachment_enabled":true,"articles_preview_enabled":true,"responsive_web_edit_tweet_api_enabled":true,"graphql_is_translatable_rweb_tweet_is_translatable_enabled":true,"view_counts_everywhere_api_enabled":true,"longform_notetweets_consumption_enabled":true,"responsive_web_twitter_article_tweet_consumption_enabled":true,"tweet_awards_web_tipping_enabled":false,"responsive_web_grok_show_grok_translated_post":false,"responsive_web_grok_analysis_button_from_backend":false}`
	noteFeaturesJSON = `{"longform_notetweets_creation_enabled":true,"longform_notetweets_richtext_consumption_enabled":true,"articles_preview_enabled":true,"tweet_with_visibility_results_prefer_gql_limited_actions_policy_enabled":true,"responsive_web_graphql_timeline_navigation_enabled":true,"responsive_web_edit_tweet_api_enabled":true,"longform_notetweets_consumption_enabled":true,"longform_notetweets_rich_text_read_enabled":true,"longform_notetweets_inline_media_enabled":true,"view_counts_everywhere_api_enabled":true}`
	userFieldToggles = `{"withAuxiliaryUserLabels":false}`
	feedFieldToggles = `{"withArticlePlainText":true}`
)

// HTTPTransport talks to X's authenticated Web GraphQL/REST/DM/Upload APIs when
// a user ticket (auth_token + ct0) is set, and falls back to guest token
// activation for public read operations when unauthenticated.
type HTTPTransport struct {
	client             *http.Client
	now                func() time.Time
	txGen              TransactionIDGenerator
	uploadChunkBytes   int
	apiBaseURL         string
	guestAPIBaseURL    string
	uploadBaseURL      string
	webBaseURL         string
	bearerToken        string
	userAgent          string
	queryIDManifestURL string

	mu            sync.RWMutex
	creds         Credentials
	cookies       map[string]string
	guestToken    string
	tokenExpiry   time.Time
	qids          map[string]string
	manifestTried bool
	userCache     map[string]domain.Contact
	handleToID    map[string]string
}

// NewHTTPTransport builds a live dual-mode X Web HTTPTransport with Proxy: nil
// when client is nil.
func NewHTTPTransport(cfg Config, client *http.Client, now func() time.Time, txGen TransactionIDGenerator, uploadChunkBytes int) *HTTPTransport {
	if client == nil {
		client = newDefaultHTTPClient()
	}
	if now == nil {
		now = time.Now
	}
	if uploadChunkBytes <= 0 {
		uploadChunkBytes = defaultUploadChunkBytes
	}
	norm, jar := normalizeCredentials(cfg.credentials())
	return &HTTPTransport{
		client:             client,
		now:                now,
		txGen:              txGen,
		uploadChunkBytes:   uploadChunkBytes,
		apiBaseURL:         strings.TrimRight(defaultStr(cfg.APIBaseURL, defaultAPIBaseURL), "/"),
		guestAPIBaseURL:    strings.TrimRight(defaultStr(cfg.GuestAPIBaseURL, defaultGuestAPIBaseURL), "/"),
		uploadBaseURL:      strings.TrimRight(defaultStr(cfg.UploadBaseURL, defaultUploadBaseURL), "/"),
		webBaseURL:         strings.TrimRight(defaultStr(cfg.WebBaseURL, defaultWebBaseURL), "/"),
		bearerToken:        defaultStr(cfg.BearerToken, defaultBearerToken),
		userAgent:          defaultStr(cfg.UserAgent, defaultUserAgent),
		queryIDManifestURL: strings.TrimSpace(cfg.QueryIDManifestURL),
		creds:              norm,
		cookies:            jar,
		qids:               mergeQueryIDs(defaultQueryIDs(), cfg.QueryIDs),
		userCache:          make(map[string]domain.Contact),
		handleToID:         make(map[string]string),
	}
}

func (t *HTTPTransport) SetCredentials(_ context.Context, creds Credentials) error {
	norm, jar := normalizeCredentials(creds)
	t.mu.Lock()
	t.creds = norm
	t.cookies = jar
	t.guestToken = ""
	t.tokenExpiry = time.Time{}
	t.mu.Unlock()
	return nil
}

func (t *HTTPTransport) ClearCredentials(_ context.Context) error {
	t.mu.Lock()
	t.creds = Credentials{}
	t.cookies = map[string]string{}
	t.guestToken = ""
	t.tokenExpiry = time.Time{}
	t.mu.Unlock()
	return nil
}

func (t *HTTPTransport) HasAuthTicket() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.creds.AuthToken != "" && t.creds.CT0 != ""
}

func (t *HTTPTransport) SelfUserID() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.creds.TWID
}

func (t *HTTPTransport) mergeSetCookies(hdr http.Header) {
	if hdr == nil {
		return
	}
	scs := hdr.Values("Set-Cookie")
	if len(scs) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cookies == nil {
		t.cookies = make(map[string]string)
	}
	changed := false
	for _, sc := range scs {
		pair, _, _ := strings.Cut(sc, ";")
		k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if ok && strings.TrimSpace(k) != "" {
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if v != "" {
				t.cookies[k] = v
				changed = true
			}
		}
	}
	if changed {
		t.creds.Cookie = buildCookieHeader(t.cookies)
		if v := t.cookies["auth_token"]; v != "" {
			t.creds.AuthToken = v
		}
		if v := t.cookies["ct0"]; v != "" {
			t.creds.CT0 = v
		}
		if t.creds.TWID == "" {
			t.creds.TWID = extractSelfUserID(t.creds.Cookie, "")
		}
	}
}

func (t *HTTPTransport) applyAuthHeaders(ctx context.Context, req *http.Request, method, reqPath string) error {
	t.mu.RLock()
	creds := t.creds
	t.mu.RUnlock()
	if creds.AuthToken == "" || creds.CT0 == "" {
		return domain.WrapError(domain.ErrAuthRequired, "X auth_token and ct0 are required")
	}
	req.Header.Set("authorization", t.bearerToken)
	req.Header.Set("x-csrf-token", creds.CT0)
	req.Header.Set("x-twitter-auth-type", "OAuth2Session")
	req.Header.Set("x-twitter-active-user", "yes")
	req.Header.Set("x-twitter-client-language", "en")
	req.Header.Set("cookie", creds.Cookie)
	req.Header.Set("origin", t.webBaseURL)
	req.Header.Set("referer", t.webBaseURL+"/")
	req.Header.Set("user-agent", t.userAgent)
	if t.txGen != nil {
		txID, err := t.txGen.Generate(ctx, method, reqPath)
		if err != nil {
			return domain.WrapError(domain.ErrPermissionDenied, "failed to generate x-client-transaction-id",
				domain.WithRemediation("verify the injected TransactionIDGenerator implementation"))
		}
		if strings.TrimSpace(txID) != "" {
			req.Header.Set("x-client-transaction-id", strings.TrimSpace(txID))
		}
	}
	return nil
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

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.guestAPIBaseURL+"/1.1/guest/activate.json", bytes.NewReader(nil))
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
		return "", mapHTTPError(resp.StatusCode, "guest token activation failed", resp.Header, now, false)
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
	for name, entry := range ops {
		if strings.TrimSpace(entry.QueryID) != "" {
			t.qids[name] = strings.TrimSpace(entry.QueryID)
		}
	}
	t.mu.Unlock()
}

func (t *HTTPTransport) queryID(opName string) string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.qids[opName]
}

func (t *HTTPTransport) inspectGraphQLErrors(body []byte, opName string, hdr http.Header, now time.Time, authed bool) (hasData, shouldRotate bool, err error) {
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &env) != nil {
		return true, false, nil
	}
	trimmed := bytes.TrimSpace(env.Data)
	hasData = len(trimmed) > 0 && string(trimmed) != "null" && string(trimmed) != "{}"
	if len(env.Errors) == 0 || hasData {
		return hasData, false, nil
	}
	first := env.Errors[0]
	rot, err := classifyGraphQLError(first.Code, first.Message, opName, hdr, now, authed)
	return false, rot, err
}

func (t *HTTPTransport) doGraphQLGET(ctx context.Context, opName, variablesJSON, featuresJSON, togglesJSON string, requireAuth bool) ([]byte, error) {
	t.maybeRefreshManifest(ctx)
	qid := t.queryID(opName)
	q := url.Values{
		"variables": {variablesJSON},
		"features":  {featuresJSON},
	}
	if togglesJSON != "" {
		q.Set("fieldToggles", togglesJSON)
	}
	authed := t.HasAuthTicket()
	if requireAuth && !authed {
		return nil, domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("x %s requires authenticated session credentials", opName),
			domain.WithRemediation("submit auth_token and ct0 via SubmitAuth"))
	}

	if authed {
		path := fmt.Sprintf("/graphql/%s/%s", url.PathEscape(qid), url.PathEscape(opName))
		fullURL := t.apiBaseURL + path + "?" + q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
		if err != nil {
			return nil, wrapTransportError("build graphql GET request", err)
		}
		if err := t.applyAuthHeaders(ctx, req, http.MethodGet, path); err != nil {
			return nil, err
		}
		req.Header.Set("content-type", "application/json")
		resp, err := t.client.Do(req)
		if err != nil {
			return nil, wrapTransportError("execute x "+opName, err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		t.mergeSetCookies(resp.Header)
		if readErr != nil {
			return nil, wrapTransportError("read x "+opName, readErr)
		}
		if resp.StatusCode >= 400 {
			return nil, mapHTTPError(resp.StatusCode, fmt.Sprintf("x %s failed", opName), resp.Header, t.now().UTC(), true)
		}
		if hasData, _, gqlErr := t.inspectGraphQLErrors(body, opName, resp.Header, t.now().UTC(), true); !hasData && gqlErr != nil {
			return nil, gqlErr
		}
		return body, nil
	}

	// Guest path with single token rotation.
	fullURL := fmt.Sprintf("%s/graphql/%s/%s?%s", t.guestAPIBaseURL, url.PathEscape(qid), url.PathEscape(opName), q.Encode())
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := t.ensureGuestToken(ctx, attempt > 0)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
		if err != nil {
			return nil, wrapTransportError("build guest graphql request", err)
		}
		req.Header.Set("authorization", t.bearerToken)
		req.Header.Set("x-guest-token", tok)
		req.Header.Set("x-twitter-active-user", "yes")
		req.Header.Set("x-twitter-client-language", "en")
		req.Header.Set("content-type", "application/json")
		req.Header.Set("user-agent", t.userAgent)

		resp, err := t.client.Do(req)
		if err != nil {
			return nil, wrapTransportError("execute x guest "+opName, err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, wrapTransportError("read x guest "+opName, readErr)
		}
		rateExhausted := strings.TrimSpace(resp.Header.Get("x-rate-limit-remaining")) == "0"
		shouldRotate := attempt == 0 && (resp.StatusCode == http.StatusUnauthorized ||
			resp.StatusCode == http.StatusForbidden ||
			resp.StatusCode == http.StatusTooManyRequests ||
			rateExhausted)
		if shouldRotate {
			lastErr = mapHTTPError(resp.StatusCode, fmt.Sprintf("x guest %s rejected", opName), resp.Header, t.now().UTC(), false)
			if resp.StatusCode == http.StatusOK && rateExhausted {
				t.mu.Lock()
				t.tokenExpiry = time.Time{}
				t.mu.Unlock()
				return body, nil
			}
			continue
		}
		if resp.StatusCode >= 400 {
			return nil, mapHTTPError(resp.StatusCode, fmt.Sprintf("x guest %s failed", opName), resp.Header, t.now().UTC(), false)
		}
		if hasData, rotate, gqlErr := t.inspectGraphQLErrors(body, opName, resp.Header, t.now().UTC(), false); !hasData && gqlErr != nil {
			if attempt == 0 && rotate {
				lastErr = gqlErr
				continue
			}
			return nil, gqlErr
		}
		return body, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, domain.WrapError(domain.ErrAuthRequired, "x guest token rotation exhausted")
}

func (t *HTTPTransport) doGraphQLPOST(ctx context.Context, opName string, variables any, featuresJSON string) ([]byte, error) {
	t.maybeRefreshManifest(ctx)
	if !t.HasAuthTicket() {
		return nil, domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("x %s requires authenticated session credentials", opName),
			domain.WithRemediation("submit auth_token and ct0 via SubmitAuth"))
	}
	qid := t.queryID(opName)
	payloadMap := map[string]any{
		"variables": variables,
		"queryId":   qid,
	}
	if featuresJSON != "" {
		payloadMap["features"] = json.RawMessage(featuresJSON)
	}
	rawBody, err := json.Marshal(payloadMap)
	if err != nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "failed to encode graphql payload")
	}
	path := fmt.Sprintf("/graphql/%s/%s", url.PathEscape(qid), url.PathEscape(opName))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.apiBaseURL+path, bytes.NewReader(rawBody))
	if err != nil {
		return nil, wrapTransportError("build graphql POST request", err)
	}
	if err := t.applyAuthHeaders(ctx, req, http.MethodPost, path); err != nil {
		return nil, err
	}
	req.Header.Set("content-type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, wrapTransportError("execute x "+opName, err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	_ = resp.Body.Close()
	t.mergeSetCookies(resp.Header)
	if readErr != nil {
		return nil, wrapTransportError("read x "+opName, readErr)
	}
	if resp.StatusCode >= 400 {
		if _, _, gqlErr := t.inspectGraphQLErrors(body, opName, resp.Header, t.now().UTC(), true); gqlErr != nil {
			return nil, gqlErr
		}
		return nil, mapHTTPError(resp.StatusCode, fmt.Sprintf("x %s failed", opName), resp.Header, t.now().UTC(), true)
	}
	if hasData, _, gqlErr := t.inspectGraphQLErrors(body, opName, resp.Header, t.now().UTC(), true); !hasData && gqlErr != nil {
		return nil, gqlErr
	}
	return body, nil
}

func (t *HTTPTransport) doREST(ctx context.Context, baseURL, method, path string, query url.Values, form url.Values, jsonBody any) ([]byte, error) {
	if !t.HasAuthTicket() {
		return nil, domain.WrapError(domain.ErrAuthRequired, "operation requires authenticated X session credentials",
			domain.WithRemediation("submit auth_token and ct0 via SubmitAuth"))
	}
	fullURL := strings.TrimRight(baseURL, "/") + path
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}
	var bodyReader io.Reader
	contentType := ""
	switch {
	case jsonBody != nil:
		b, err := json.Marshal(jsonBody)
		if err != nil {
			return nil, domain.WrapError(domain.ErrInvalidArgument, "failed to encode REST JSON payload")
		}
		bodyReader = bytes.NewReader(b)
		contentType = "application/json"
	case form != nil:
		bodyReader = strings.NewReader(form.Encode())
		contentType = "application/x-www-form-urlencoded"
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return nil, wrapTransportError("build REST request", err)
	}
	if err := t.applyAuthHeaders(ctx, req, method, path); err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("content-type", contentType)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, wrapTransportError("execute x REST "+path, err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	_ = resp.Body.Close()
	t.mergeSetCookies(resp.Header)
	if readErr != nil {
		return nil, wrapTransportError("read x REST "+path, readErr)
	}
	if resp.StatusCode >= 400 {
		if _, _, gqlErr := t.inspectGraphQLErrors(body, path, resp.Header, t.now().UTC(), true); gqlErr != nil {
			return nil, gqlErr
		}
		return nil, mapHTTPError(resp.StatusCode, fmt.Sprintf("x REST %s failed", path), resp.Header, t.now().UTC(), true)
	}
	return body, nil
}
