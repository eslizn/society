package xweb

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
	"github.com/eslizn/society/core/providerkit"
)

var (
	userFeaturesJSON   = `{"hidden_profile_subscriptions_enabled":true,"profile_label_improvements_pcf_label_in_post_enabled":true,"responsive_web_profile_redirect_enabled":true,"rweb_tipjar_consumption_enabled":false,"responsive_web_graphql_exclude_directive_enabled":true,"verified_phone_label_enabled":false,"subscriptions_verification_info_is_identity_verified_enabled":true,"subscriptions_verification_info_verified_since_enabled":true,"highlights_tweets_tab_ui_enabled":true,"responsive_web_twitter_article_notes_tab_enabled":true,"subscriptions_feature_can_gift_premium":false,"creator_subscriptions_tweet_preview_api_enabled":true,"responsive_web_graphql_skip_user_profile_image_extensions_enabled":false,"responsive_web_graphql_timeline_navigation_enabled":true}`
	viewerFeaturesJSON = `{"subscriptions_upsells_api_enabled":false,"profile_label_improvements_pcf_label_in_post_enabled":true,"responsive_web_profile_redirect_enabled":true,"rweb_tipjar_consumption_enabled":false,"verified_phone_label_enabled":false,"creator_subscriptions_tweet_preview_api_enabled":true,"responsive_web_graphql_timeline_navigation_enabled":true}`
	feedFeaturesJSON   = `{"rweb_video_screen_enabled":false,"rweb_cashtags_enabled":true,"responsive_web_jetfuel_supplementary_frame_enabled":false,"profile_label_improvements_pcf_label_in_post_enabled":true,"responsive_web_profile_redirect_enabled":true,"rweb_tipjar_consumption_enabled":false,"verified_phone_label_enabled":false,"creator_subscriptions_tweet_preview_api_enabled":true,"responsive_web_graphql_timeline_navigation_enabled":true,"responsive_web_graphql_skip_user_profile_image_extensions_enabled":false,"premium_content_api_read_enabled":false,"communities_web_enable_tweet_community_results_fetch":true,"c9s_tweet_anatomy_moderator_badge_enabled":true,"responsive_web_grok_analyze_button_fetch_trends_enabled":false,"responsive_web_grok_analyze_post_followups_enabled":true,"rweb_cashtags_composer_attachment_enabled":true,"responsive_web_jetfuel_frame":true,"rweb_sports_post_context_enabled":true,"x_elections_post_context_enabled":true,"responsive_web_grok_share_attachment_enabled":true,"responsive_web_grok_annotations_enabled":true,"articles_preview_enabled":true,"responsive_web_edit_tweet_api_enabled":true,"rweb_conversational_replies_downvote_enabled":false,"graphql_is_translatable_rweb_tweet_is_translatable_enabled":true,"view_counts_everywhere_api_enabled":true,"longform_notetweets_consumption_enabled":true,"responsive_web_twitter_article_tweet_consumption_enabled":true,"content_disclosure_indicator_enabled":true,"content_disclosure_ai_generated_indicator_enabled":true,"tweet_awards_web_tipping_enabled":false,"responsive_web_grok_show_grok_translated_post":true,"responsive_web_grok_analysis_button_from_backend":true,"post_ctas_fetch_enabled":true,"freedom_of_speech_not_reach_fetch_enabled":true,"standardized_nudges_misinfo":true,"tweet_with_visibility_results_prefer_gql_limited_actions_policy_enabled":true,"longform_notetweets_rich_text_read_enabled":true,"longform_notetweets_inline_media_enabled":false,"responsive_web_nested_quote_preview_enabled":true,"responsive_web_grok_image_annotation_enabled":true,"responsive_web_grok_imagine_annotation_enabled":true,"responsive_web_grok_community_note_auto_translation_is_enabled":true,"responsive_web_enhance_cards_enabled":false}`
	noteFeaturesJSON   = `{"longform_notetweets_creation_enabled":true,"longform_notetweets_richtext_consumption_enabled":true,"articles_preview_enabled":true,"tweet_with_visibility_results_prefer_gql_limited_actions_policy_enabled":true,"responsive_web_graphql_timeline_navigation_enabled":true,"responsive_web_edit_tweet_api_enabled":true,"longform_notetweets_consumption_enabled":true,"longform_notetweets_rich_text_read_enabled":true,"longform_notetweets_inline_media_enabled":true,"view_counts_everywhere_api_enabled":true}`
	userFieldToggles   = `{"withAuxiliaryUserLabels":false}`
	viewerFieldToggles = `{"isDelegate":false,"withPayments":false,"withDmBlocks":false,"withAuxiliaryUserLabels":false}`
	feedFieldToggles   = `{"withArticlePlainText":true}`
)

type httpTransport struct {
	client             *http.Client
	now                func() time.Time
	txGen              TransactionIDGenerator
	uploadChunkBytes   int
	allowGuestFallback bool
	guestOnly          bool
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
	userCache     map[string]domain.Entity
	handleToID    map[string]string
}

func newHTTPTransport(cfg Config, client *http.Client, now func() time.Time, txGen TransactionIDGenerator, uploadChunkBytes int) *httpTransport {
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	if now == nil {
		now = time.Now
	}
	if uploadChunkBytes <= 0 {
		uploadChunkBytes = defaultUploadChunkBytes
	}
	var norm Credentials
	jar := map[string]string{}
	if !cfg.GuestOnly {
		norm, jar = normalizeCredentials(cfg.credentials())
	}
	return &httpTransport{
		client:             client,
		now:                now,
		txGen:              txGen,
		uploadChunkBytes:   uploadChunkBytes,
		allowGuestFallback: cfg.AllowGuestFallback || cfg.GuestOnly,
		guestOnly:          cfg.GuestOnly,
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
		userCache:          make(map[string]domain.Entity),
		handleToID:         make(map[string]string),
	}
}

func (t *httpTransport) SetCredentials(_ context.Context, creds Credentials) error {
	norm, jar := normalizeCredentials(creds)
	t.mu.Lock()
	t.creds = norm
	t.cookies = jar
	t.guestToken = ""
	t.tokenExpiry = time.Time{}
	t.mu.Unlock()
	return nil
}

func (t *httpTransport) ClearCredentials(_ context.Context) error {
	t.mu.Lock()
	t.creds = Credentials{}
	t.cookies = map[string]string{}
	t.guestToken = ""
	t.tokenExpiry = time.Time{}
	t.mu.Unlock()
	return nil
}

func (t *httpTransport) HasAuthTicket() bool {
	if t.guestOnly {
		return false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.creds.AuthToken != "" && t.creds.CT0 != ""
}

func (t *httpTransport) SelfUserID() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.creds.TWID
}

func (t *httpTransport) CredentialsSnapshot() Credentials {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.creds
}

func (t *httpTransport) mergeSetCookies(hdr http.Header) {
	if hdr == nil {
		return
	}
	parsed := (&http.Response{Header: hdr}).Cookies()
	if len(parsed) == 0 {
		return
	}
	now := t.now().UTC()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cookies == nil {
		t.cookies = make(map[string]string)
	}
	changed := false
	for _, c := range parsed {
		k := strings.TrimSpace(c.Name)
		if k == "" {
			continue
		}
		v := strings.TrimSpace(c.Value)
		expired := c.MaxAge < 0 || (!c.Expires.IsZero() && !c.Expires.After(now))
		if expired || v == "" {
			if _, ok := t.cookies[k]; ok {
				delete(t.cookies, k)
				changed = true
			}
			continue
		}
		if t.cookies[k] != v {
			t.cookies[k] = v
			changed = true
		}
	}
	if changed {
		t.creds.Cookie = buildCookieHeader(t.cookies)
		t.creds.AuthToken = t.cookies["auth_token"]
		t.creds.CT0 = t.cookies["ct0"]
		if t.creds.TWID == "" {
			t.creds.TWID = extractSelfUserID(t.creds.Cookie, "")
		}
	}
}

func (t *httpTransport) applyAuthHeaders(ctx context.Context, req *http.Request, method, reqPath string) error {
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

func (t *httpTransport) ensureGuestToken(ctx context.Context, forceRotate bool) (string, error) {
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
		return "", wrapTransportError(err)
	}
	req.Header.Set("authorization", t.bearerToken)
	req.Header.Set("user-agent", t.userAgent)
	req.Header.Set("content-length", "0")
	resp, err := t.client.Do(req)
	if err != nil {
		return "", wrapTransportError(err)
	}
	body, readErr := providerkit.ReadBounded(resp.Body, maxErrorBodyBytes)
	_ = resp.Body.Close()
	if readErr != nil {
		return "", readErr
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

func (t *httpTransport) maybeRefreshManifest(ctx context.Context) {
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

func (t *httpTransport) queryID(opName string) string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.qids[opName]
}

func (t *httpTransport) inspectGraphQLErrors(body []byte, opName string, hdr http.Header, now time.Time, authed bool) (hasData, shouldRotate bool, err error) {
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &env) != nil {
		return false, false, domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("x %s returned invalid JSON", opName), domain.WithRetryable(true, 0))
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

func (t *httpTransport) doGraphQLGET(ctx context.Context, opName, variablesJSON, featuresJSON, togglesJSON string, requireAuth bool) ([]byte, error) {
	t.maybeRefreshManifest(ctx)
	qid := strings.TrimSpace(t.queryID(opName))
	if qid == "" {
		return nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x %s queryId is not configured", opName))
	}
	q := url.Values{"variables": {variablesJSON}, "features": {featuresJSON}}
	if togglesJSON != "" {
		q.Set("fieldToggles", togglesJSON)
	}
	authed := t.HasAuthTicket()
	if !authed && (requireAuth || !t.allowGuestFallback) {
		return nil, domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("x %s requires authenticated session credentials", opName),
			domain.WithRemediation("submit auth_token and ct0 via SubmitAuth"))
	}
	if authed {
		path := fmt.Sprintf("/graphql/%s/%s", url.PathEscape(qid), url.PathEscape(opName))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.apiBaseURL+path+"?"+q.Encode(), nil)
		if err != nil {
			return nil, wrapTransportError(err)
		}
		if err := t.applyAuthHeaders(ctx, req, http.MethodGet, path); err != nil {
			return nil, err
		}
		req.Header.Set("content-type", "application/json")
		resp, err := t.client.Do(req)
		if err != nil {
			return nil, wrapTransportError(err)
		}
		body, readErr := providerkit.ReadBounded(resp.Body, 4<<20)
		_ = resp.Body.Close()
		t.mergeSetCookies(resp.Header)
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode >= 400 {
			var check map[string]any
			if json.Unmarshal(body, &check) == nil {
				if _, _, gqlErr := t.inspectGraphQLErrors(body, opName, resp.Header, t.now().UTC(), true); gqlErr != nil {
					return nil, gqlErr
				}
			}
			return nil, mapHTTPError(resp.StatusCode, fmt.Sprintf("x %s failed", opName), resp.Header, t.now().UTC(), true)
		}
		if hasData, _, gqlErr := t.inspectGraphQLErrors(body, opName, resp.Header, t.now().UTC(), true); !hasData && gqlErr != nil {
			return nil, gqlErr
		}
		return body, nil
	}

	fullURL := fmt.Sprintf("%s/graphql/%s/%s?%s", t.guestAPIBaseURL, url.PathEscape(qid), url.PathEscape(opName), q.Encode())
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := t.ensureGuestToken(ctx, attempt > 0)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
		if err != nil {
			return nil, wrapTransportError(err)
		}
		req.Header.Set("authorization", t.bearerToken)
		req.Header.Set("x-guest-token", tok)
		req.Header.Set("x-twitter-active-user", "yes")
		req.Header.Set("x-twitter-client-language", "en")
		req.Header.Set("content-type", "application/json")
		req.Header.Set("user-agent", t.userAgent)
		resp, err := t.client.Do(req)
		if err != nil {
			return nil, wrapTransportError(err)
		}
		body, readErr := providerkit.ReadBounded(resp.Body, 4<<20)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		rateExhausted := strings.TrimSpace(resp.Header.Get("x-rate-limit-remaining")) == "0"
		if resp.StatusCode >= 400 {
			mapped := mapHTTPError(resp.StatusCode, fmt.Sprintf("x guest %s failed", opName), resp.Header, t.now().UTC(), false)
			if attempt == 0 && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests) {
				lastErr = mapped
				continue
			}
			return nil, mapped
		}
		if hasData, rotate, gqlErr := t.inspectGraphQLErrors(body, opName, resp.Header, t.now().UTC(), false); !hasData && gqlErr != nil {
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

func (t *httpTransport) doGraphQLPOST(ctx context.Context, opName string, variables any, featuresJSON string) ([]byte, error) {
	t.maybeRefreshManifest(ctx)
	if !t.HasAuthTicket() {
		return nil, domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("x %s requires authenticated session credentials", opName),
			domain.WithRemediation("submit auth_token and ct0 via SubmitAuth"))
	}
	qid := t.queryID(opName)
	payloadMap := map[string]any{"variables": variables, "queryId": qid}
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
		return nil, wrapTransportError(err)
	}
	if err := t.applyAuthHeaders(ctx, req, http.MethodPost, path); err != nil {
		return nil, err
	}
	req.Header.Set("content-type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, wrapTransportError(err)
	}
	body, readErr := providerkit.ReadBounded(resp.Body, 4<<20)
	_ = resp.Body.Close()
	t.mergeSetCookies(resp.Header)
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode >= 400 {
		var check map[string]any
		if json.Unmarshal(body, &check) == nil {
			if _, _, gqlErr := t.inspectGraphQLErrors(body, opName, resp.Header, t.now().UTC(), true); gqlErr != nil {
				return nil, gqlErr
			}
		}
		return nil, mapHTTPError(resp.StatusCode, fmt.Sprintf("x %s failed", opName), resp.Header, t.now().UTC(), true)
	}
	if hasData, _, gqlErr := t.inspectGraphQLErrors(body, opName, resp.Header, t.now().UTC(), true); !hasData && gqlErr != nil {
		return nil, gqlErr
	}
	return body, nil
}

func (t *httpTransport) doREST(ctx context.Context, baseURL, method, path string, query url.Values, form url.Values, jsonBody any) ([]byte, error) {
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
		return nil, wrapTransportError(err)
	}
	if err := t.applyAuthHeaders(ctx, req, method, path); err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("content-type", contentType)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, wrapTransportError(err)
	}
	body, readErr := providerkit.ReadBounded(resp.Body, 4<<20)
	_ = resp.Body.Close()
	t.mergeSetCookies(resp.Header)
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode >= 400 {
		var check map[string]any
		if json.Unmarshal(body, &check) == nil {
			if _, _, gqlErr := t.inspectGraphQLErrors(body, path, resp.Header, t.now().UTC(), true); gqlErr != nil {
				return nil, gqlErr
			}
		}
		return nil, mapHTTPError(resp.StatusCode, fmt.Sprintf("x REST %s failed", path), resp.Header, t.now().UTC(), true)
	}
	if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 && trimmed[0] == '<' {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("x REST %s returned unexpected HTML response", path), domain.WithRetryable(true, 0))
	}
	return body, nil
}

func (t *httpTransport) doWebPageGET(ctx context.Context, path string) ([]byte, error) {
	if !t.HasAuthTicket() {
		return nil, domain.WrapError(domain.ErrAuthRequired, "operation requires authenticated X session credentials",
			domain.WithRemediation("submit auth_token and ct0 via SubmitAuth"))
	}
	startRaw := strings.TrimRight(t.webBaseURL, "/") + path
	curURL, err := url.Parse(startRaw)
	if err != nil {
		return nil, wrapTransportError(err)
	}
	clientCopy := *t.client
	clientCopy.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	for hop := 0; hop < 3; hop++ {
		creds := t.CredentialsSnapshot()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, curURL.String(), nil)
		if err != nil {
			return nil, wrapTransportError(err)
		}
		// Browser navigation headers only: X rejects navigation URLs carrying Authorization: Bearer with HTTP 401.
		req.Header.Set("cookie", creds.Cookie)
		req.Header.Set("user-agent", t.userAgent)
		req.Header.Set("accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		resp, err := clientCopy.Do(req)
		if err != nil {
			return nil, wrapTransportError(err)
		}
		t.mergeSetCookies(resp.Header)
		if resp.StatusCode == http.StatusMovedPermanently ||
			resp.StatusCode == http.StatusFound ||
			resp.StatusCode == http.StatusSeeOther ||
			resp.StatusCode == http.StatusTemporaryRedirect ||
			resp.StatusCode == http.StatusPermanentRedirect {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
			_ = resp.Body.Close()
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			if loc == "" {
				return nil, mapHTTPError(resp.StatusCode, fmt.Sprintf("x web %s redirected without location", path), resp.Header, t.now().UTC(), true)
			}
			locURL, perr := url.Parse(loc)
			if perr != nil {
				return nil, mapHTTPError(resp.StatusCode, fmt.Sprintf("x web %s redirected to invalid location", path), resp.Header, t.now().UTC(), true)
			}
			nextURL := curURL.ResolveReference(locURL)
			lowPath := strings.ToLower(nextURL.Path)
			if strings.Contains(lowPath, "/login") || strings.Contains(lowPath, "/i/flow/login") {
				return nil, domain.WrapError(domain.ErrAuthRequired, "X web session redirected to login",
					domain.WithRemediation("submit fresh auth_token and ct0 cookies via SubmitAuth"))
			}
			if hop < 2 && strings.EqualFold(nextURL.Scheme, curURL.Scheme) && strings.EqualFold(nextURL.Host, curURL.Host) {
				curURL = nextURL
				continue
			}
			return nil, mapHTTPError(resp.StatusCode, fmt.Sprintf("x web %s redirected", path), resp.Header, t.now().UTC(), true)
		}
		body, readErr := providerkit.ReadBounded(resp.Body, 2<<20)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode >= 400 {
			return nil, mapHTTPError(resp.StatusCode, fmt.Sprintf("x web %s failed", path), resp.Header, t.now().UTC(), true)
		}
		return body, nil
	}
	return nil, domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("x web %s exceeded redirect limit", path))
}
