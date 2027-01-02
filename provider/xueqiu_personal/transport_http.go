package xueqiupersonal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

const anonTokenCooldown = 5 * time.Second

// HTTPTransport communicates directly with Xueqiu Web/App endpoints.
// In anonymous mode it lazily fetches xq_a_token from /hq (with mutex + 5s cooldown)
// and retries once on error_code "400016". WAF HTML challenges are surfaced as
// non-retryable ErrAuthRequired and are never bypassed.
type HTTPTransport struct {
	client       *http.Client
	customHTTP   bool
	now          func() time.Time
	apiBaseURL   string
	webBaseURL   string
	stockBaseURL string
	userAgent    string

	mu            sync.Mutex
	cookie        string
	anonToken     string
	lastAnonFetch time.Time
	selfID        string
	cubeNames     map[string]string
	stockNames    map[string]string
}

// NewHTTPTransport creates a live HTTP Xueqiu transport using Proxy: nil when
// client or client.Transport is nil.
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
	selfID := cfg.UserID
	if selfID == "" {
		selfID = extractCookieValue(cfg.Cookie, "u")
	}
	apiBase := strings.TrimRight(defaultStr(cfg.APIBaseURL, defaultAPIBaseURL), "/")
	stockBase := strings.TrimRight(cfg.StockBaseURL, "/")
	if stockBase == "" {
		if strings.EqualFold(apiBase, defaultAPIBaseURL) {
			stockBase = defaultStockBaseURL
		} else {
			stockBase = apiBase
		}
	}
	return &HTTPTransport{
		client:       client,
		now:          now,
		apiBaseURL:   apiBase,
		webBaseURL:   strings.TrimRight(defaultStr(cfg.WebBaseURL, defaultWebBaseURL), "/"),
		stockBaseURL: stockBase,
		userAgent:    defaultStr(cfg.UserAgent, defaultUserAgent),
		cookie:       cfg.Cookie,
		anonToken:    extractCookieValue(cfg.Cookie, "xq_a_token"),
		selfID:       selfID,
	}
}

func (t *HTTPTransport) SetCookie(_ context.Context, cookie string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cookie = strings.TrimSpace(cookie)
	t.anonToken = extractCookieValue(t.cookie, "xq_a_token")
	t.lastAnonFetch = time.Time{}
	t.selfID = extractCookieValue(t.cookie, "u")
	return nil
}

func (t *HTTPTransport) ClearCookie(_ context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cookie = ""
	t.anonToken = ""
	t.lastAnonFetch = time.Time{}
	t.selfID = ""
	return nil
}

func (t *HTTPTransport) HasLoginSession() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return hasLoginCookie(t.cookie)
}

func (t *HTTPTransport) SelfUserID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.selfID
}

func (t *HTTPTransport) safeMediaClient() *http.Client {
	if t.customHTTP {
		return t.client
	}
	return nil
}

func (t *HTTPTransport) effectiveCookie(ctx context.Context, forceAnonRefresh bool) (string, bool, error) {
	t.mu.Lock()
	cookie := t.cookie
	loggedIn := hasLoginCookie(cookie)
	anonTok := t.anonToken
	lastFetch := t.lastAnonFetch
	t.mu.Unlock()

	if loggedIn {
		return cookie, true, nil
	}
	if anonTok != "" && !forceAnonRefresh {
		return mergeCookieHeader(cookie, map[string]string{"xq_a_token": anonTok}), false, nil
	}
	now := t.now().UTC()
	if !lastFetch.IsZero() && now.Sub(lastFetch) < anonTokenCooldown {
		if anonTok != "" {
			return mergeCookieHeader(cookie, map[string]string{"xq_a_token": anonTok}), false, nil
		}
		return cookie, false, domain.WrapError(domain.ErrAuthRequired, "anonymous xq_a_token refresh is cooling down",
			domain.WithRemediation("provide a logged-in Xueqiu browser Cookie or wait before retrying anonymous read"))
	}

	t.mu.Lock()
	t.lastAnonFetch = now
	t.mu.Unlock()

	fetched, err := t.fetchAnonToken(ctx)
	if err != nil {
		return cookie, false, err
	}
	if fetched != "" {
		t.mu.Lock()
		t.anonToken = fetched
		t.cookie = mergeCookieHeader(t.cookie, map[string]string{"xq_a_token": fetched})
		updated := t.cookie
		t.mu.Unlock()
		return updated, false, nil
	}
	return cookie, false, nil
}

func (t *HTTPTransport) fetchAnonToken(ctx context.Context) (string, error) {
	paths := []string{"/hq", "/", "/hq"}
	for _, p := range paths {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.webBaseURL+p, nil)
		if err != nil {
			return "", wrapTransportError("build xueqiu anon bootstrap request", err)
		}
		req.Header.Set("User-Agent", t.userAgent)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		resp, err := t.client.Do(req)
		if err != nil {
			return "", wrapTransportError("fetch xueqiu anonymous token", err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		_ = resp.Body.Close()
		for _, c := range resp.Cookies() {
			if c.Name == "xq_a_token" && strings.TrimSpace(c.Value) != "" {
				return strings.TrimSpace(c.Value), nil
			}
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			return "", mapHTTPError(resp.StatusCode, "", "rate limited during anonymous token bootstrap", resp.Header, t.now().UTC())
		}
		if isWAFHTML(body) {
			return "", domain.WrapError(domain.ErrAuthRequired, "Xueqiu returned WAF challenge during anonymous token bootstrap",
				domain.WithDetail("reason", "waf_challenge"),
				domain.WithRemediation("provide a valid logged-in browser Cookie from a trusted session; Society never bypasses WAF challenges"))
		}
	}
	return "", domain.WrapError(domain.ErrAuthRequired, "failed to obtain anonymous xq_a_token from Xueqiu",
		domain.WithRemediation("provide a valid logged-in Xueqiu browser Cookie (xq_a_token, xq_id_token, u)"))
}

func (t *HTTPTransport) wwwFallbackBaseURL() string {
	if !strings.EqualFold(t.apiBaseURL, defaultAPIBaseURL) {
		return ""
	}
	if strings.EqualFold(t.webBaseURL, defaultWebBaseURL) || strings.EqualFold(t.webBaseURL, "https://www.xueqiu.com") {
		return "https://www.xueqiu.com"
	}
	return ""
}

func (t *HTTPTransport) doJSON(ctx context.Context, method, fullURL string, form url.Values, requireLogin bool, out any) error {
	return t.doJSONWithOpts(ctx, method, fullURL, form, requireLogin, false, "", out)
}

func (t *HTTPTransport) doJSONWithOpts(ctx context.Context, method, fullURL string, form url.Values, requireLogin, allowNoCookie bool, referer string, out any) error {
	if requireLogin && !t.HasLoginSession() {
		return domain.WrapError(domain.ErrAuthRequired, "operation requires a logged-in Xueqiu session",
			domain.WithRemediation("provide a fresh logged-in Xueqiu browser Cookie via SubmitAuth or account config"))
	}
	maxAttempts := 2
	noCookieMode := allowNoCookie && !requireLogin && !t.HasLoginSession()
	if noCookieMode {
		maxAttempts = 1
	}
	ref := strings.TrimSpace(referer)
	if ref == "" {
		ref = t.webBaseURL + "/"
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		var (
			cookie   string
			loggedIn bool
			err      error
		)
		if noCookieMode {
			t.mu.Lock()
			cookie = t.cookie
			if t.anonToken != "" {
				cookie = mergeCookieHeader(cookie, map[string]string{"xq_a_token": t.anonToken})
			}
			t.mu.Unlock()
		} else {
			cookie, loggedIn, err = t.effectiveCookie(ctx, attempt > 0)
			if err != nil {
				return err
			}
		}
		if requireLogin && !loggedIn {
			return domain.WrapError(domain.ErrAuthRequired, "operation requires a logged-in Xueqiu session",
				domain.WithRemediation("provide a fresh logged-in Xueqiu browser Cookie via SubmitAuth or account config"))
		}

		var bodyReader io.Reader
		if form != nil {
			bodyReader = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
		if err != nil {
			return wrapTransportError("build xueqiu request", err)
		}
		req.Header.Set("User-Agent", t.userAgent)
		req.Header.Set("Accept", "application/json, text/plain, */*")
		req.Header.Set("Referer", ref)
		req.Header.Set("Origin", t.webBaseURL)
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
		}
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}

		resp, err := t.client.Do(req)
		if err != nil {
			return wrapTransportError("execute xueqiu request", err)
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return wrapTransportError("read xueqiu response", readErr)
		}

		if isWAFHTML(data) {
			return domain.WrapError(domain.ErrAuthRequired, "Xueqiu returned WAF/HTML verification page",
				domain.WithDetail("reason", "waf_challenge"),
				domain.WithRemediation("provide a valid logged-in browser Cookie from a trusted session; Society never bypasses WAF challenges"))
		}

		errCode, errDesc := extractXueqiuError(data)
		if errCode == "400016" && !loggedIn && !noCookieMode && attempt == 0 {
			continue
		}
		if resp.StatusCode >= 400 || (errCode != "" && errCode != "0") {
			return mapHTTPError(resp.StatusCode, errCode, errDesc, resp.Header, t.now().UTC())
		}
		if out == nil || len(bytes.TrimSpace(data)) == 0 {
			return nil
		}
		if err := json.Unmarshal(data, out); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("failed to decode xueqiu JSON response: %v", err),
				domain.WithRetryable(true, 0))
		}
		return nil
	}
	return domain.WrapError(domain.ErrAuthRequired, "anonymous xueqiu session rejected with error_code 400016",
		domain.WithRemediation("provide a logged-in Xueqiu browser Cookie (xq_a_token, xq_id_token, u)"))
}

func extractXueqiuError(body []byte) (string, string) {
	var env struct {
		ErrorCode        json.RawMessage `json:"error_code"`
		ErrorDescription string          `json:"error_description"`
		Code             json.RawMessage `json:"code"`
		Success          *bool           `json:"success"`
		Message          string          `json:"message"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return "", ""
	}
	code := strings.Trim(strings.TrimSpace(string(env.ErrorCode)), `"`)
	if code == "null" {
		code = ""
	}
	if code == "" && env.Success != nil && !*env.Success {
		c := strings.Trim(strings.TrimSpace(string(env.Code)), `"`)
		if c != "" && c != "null" && c != "0" && c != "200" {
			code = c
		}
	}
	desc := strings.TrimSpace(env.ErrorDescription)
	if desc == "" {
		desc = strings.TrimSpace(env.Message)
	}
	return code, desc
}

type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = 0
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" || strings.EqualFold(s, "null") {
			*f = 0
			return nil
		}
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			*f = flexInt64(v)
			return nil
		}
		fv, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return err
		}
		*f = flexInt64(fv)
		return nil
	}
	if v, err := strconv.ParseInt(string(trimmed), 10, 64); err == nil {
		*f = flexInt64(v)
		return nil
	}
	fv, err := strconv.ParseFloat(string(trimmed), 64)
	if err != nil {
		return err
	}
	*f = flexInt64(fv)
	return nil
}

type flexBool bool

func (f *flexBool) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = false
		return nil
	}
	if bytes.Equal(trimmed, []byte("true")) {
		*f = true
		return nil
	}
	if bytes.Equal(trimmed, []byte("false")) {
		*f = false
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "", "null", "false", "0":
			*f = false
			return nil
		case "true", "1":
			*f = true
			return nil
		default:
			fv, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
			if err != nil {
				return err
			}
			*f = flexBool(fv != 0)
			return nil
		}
	}
	fv, err := strconv.ParseFloat(string(trimmed), 64)
	if err != nil {
		return err
	}
	*f = flexBool(fv != 0)
	return nil
}

func parseStringSliceRaw(raw json.RawMessage) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var direct []string
	if json.Unmarshal(trimmed, &direct) == nil {
		return direct
	}
	var items []json.RawMessage
	if json.Unmarshal(trimmed, &items) == nil {
		out := make([]string, 0, len(items))
		for _, it := range items {
			var s string
			if json.Unmarshal(it, &s) == nil && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
				continue
			}
			var obj struct {
				Symbol string `json:"symbol"`
				Code   string `json:"code"`
			}
			if json.Unmarshal(it, &obj) == nil {
				if v := strings.TrimSpace(defaultStr(obj.Symbol, obj.Code)); v != "" {
					out = append(out, v)
				}
			}
		}
		if len(out) > 0 {
			return out
		}
		return nil
	}
	var single string
	if json.Unmarshal(trimmed, &single) == nil && strings.TrimSpace(single) != "" {
		parts := strings.Split(single, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if t := strings.TrimSpace(p); t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	return nil
}

type xqUser struct {
	ID              json.RawMessage `json:"id"`
	ScreenName      string          `json:"screen_name"`
	ProfileImageURL string          `json:"profile_image_url"`
	PhotoDomain     string          `json:"photo_domain"`
	Description     string          `json:"description"`
	FollowersCount  flexInt64       `json:"followers_count"`
	FriendsCount    flexInt64       `json:"friends_count"`
	Verified        flexBool        `json:"verified"`
	VerifiedDesc    string          `json:"verified_description"`
	StatusCount     flexInt64       `json:"status_count"`
}

func (u xqUser) idString() string {
	return strings.Trim(strings.TrimSpace(string(u.ID)), `"`)
}

func (u xqUser) avatar() string {
	img := strings.TrimSpace(u.ProfileImageURL)
	if img == "" {
		return ""
	}
	first := strings.TrimSpace(strings.Split(img, ",")[0])
	if strings.HasPrefix(first, "http://") || strings.HasPrefix(first, "https://") {
		return first
	}
	if strings.HasPrefix(first, "//") {
		return "https:" + first
	}
	dom := strings.TrimRight(strings.TrimSpace(u.PhotoDomain), "/")
	if dom == "" {
		return first
	}
	if strings.HasPrefix(dom, "//") {
		dom = "https:" + dom
	}
	return dom + "/" + strings.TrimLeft(first, "/")
}

func (u xqUser) toEntity(self bool) domain.Entity {
	id := u.idString()
	subj := domain.UserSubject(id)
	if self {
		subj = domain.SelfSubject()
	}
	return domain.Entity{
		Subject:   subj,
		Platform:  Platform,
		Name:      u.ScreenName,
		Handle:    id,
		AvatarURL: u.avatar(),
		Bio:       stripHTML(u.Description),
		Verified:  bool(u.Verified),
		Extras: domain.Extras{
			"xueqiu.user_id":         id,
			"xueqiu.followers_count": int64(u.FollowersCount),
			"xueqiu.friends_count":   int64(u.FriendsCount),
			"xueqiu.verified":        bool(u.Verified),
		},
	}
}

type xqStatus struct {
	ID            json.RawMessage `json:"id"`
	UserID        json.RawMessage `json:"user_id"`
	Title         string          `json:"title"`
	Text          string          `json:"text"`
	Description   string          `json:"description"`
	Target        string          `json:"target"`
	CreatedAt     flexInt64       `json:"created_at"`
	EditedAt      flexInt64       `json:"edited_at"`
	ReplyCount    flexInt64       `json:"reply_count"`
	RetweetCount  flexInt64       `json:"retweet_count"`
	LikeCount     flexInt64       `json:"like_count"`
	FavCount      flexInt64       `json:"fav_count"`
	IsOriginal    flexBool        `json:"is_original"`
	IsColumn      flexBool        `json:"is_column"`
	Mark          flexInt64       `json:"mark"`
	Pic           string          `json:"pic"`
	User          *xqUser         `json:"user"`
	Retweeted     *xqStatus       `json:"retweeted_status"`
	RewardAmount  json.RawMessage `json:"reward_amount"`
	Source        string          `json:"source"`
	PicSizes      json.RawMessage `json:"pic_sizes"`
	FirstImg      string          `json:"firstImg"`
	StockSymbol   string          `json:"symbol"`
	StockList     json.RawMessage `json:"symbols"`
	LongArticle   flexBool        `json:"is_long_text"`
	Expanded      flexBool        `json:"expanded"`
	ViewCount     flexInt64       `json:"view_count"`
	TimeBefore    string          `json:"timeBefore"`
	StatusType    json.RawMessage `json:"type"`
	Column        json.RawMessage `json:"column"`
	AnswerUserID  json.RawMessage `json:"answer_user_id"`
	AnswerComment json.RawMessage `json:"answer_comment"`
}

func (s xqStatus) idString() string {
	return strings.Trim(strings.TrimSpace(string(s.ID)), `"`)
}

func (s xqStatus) authorID() string {
	if s.User != nil && s.User.idString() != "" {
		return s.User.idString()
	}
	return strings.Trim(strings.TrimSpace(string(s.UserID)), `"`)
}

func (s xqStatus) toPublication(webBaseURL string) domain.Publication {
	id := s.idString()
	authorID := s.authorID()
	body := stripHTML(defaultStr(s.Text, s.Description))
	if body == "" && s.Retweeted != nil {
		body = stripHTML(defaultStr(s.Retweeted.Text, s.Retweeted.Description))
	}
	isLong := bool(s.IsColumn) || bool(s.LongArticle) || s.Title != "" || len([]rune(body)) > 300
	kind := domain.ContentKindPost
	if isLong {
		kind = domain.ContentKindArticle
	}
	remoteURL := ""
	if s.Target != "" {
		if strings.HasPrefix(s.Target, "http") {
			remoteURL = s.Target
		} else {
			remoteURL = webBaseURL + "/" + strings.TrimLeft(s.Target, "/")
		}
	} else if authorID != "" && id != "" {
		remoteURL = fmt.Sprintf("%s/%s/%s", webBaseURL, authorID, id)
	}
	var media []domain.MediaRef
	for _, raw := range strings.Split(s.Pic, ",") {
		if u := strings.TrimSpace(raw); isValidHTTPURL(u) {
			media = append(media, domain.MediaRef{RemoteURL: u, MimeType: "image/jpeg"})
		}
	}
	if len(media) == 0 && isValidHTTPURL(s.FirstImg) {
		media = append(media, domain.MediaRef{RemoteURL: s.FirstImg, MimeType: "image/jpeg"})
	}
	pubTime := timeFromMillis(int64(s.CreatedAt))
	updTime := pubTime
	if int64(s.EditedAt) > 0 {
		updTime = timeFromMillis(int64(s.EditedAt))
	}
	pub := domain.Publication{
		Subject:       domain.PublicationSubject(id, ""),
		PublicationID: id,
		RemoteID:      id,
		RemoteURL:     remoteURL,
		Platform:      Platform,
		Kind:          kind,
		Status:        domain.PublishStatusPublished,
		AuthorID:      authorID,
		Title:         stripHTML(s.Title),
		Body:          body,
		Media:         media,
		Tags:          parseStringSliceRaw(s.StockList),
		PublishedAt:   pubTime,
		CreatedAt:     pubTime,
		UpdatedAt:     updTime,
		Extras: domain.Extras{
			"xueqiu.like_count":      int64(s.LikeCount),
			"xueqiu.reply_count":     int64(s.ReplyCount),
			"xueqiu.retweet_count":   int64(s.RetweetCount),
			"xueqiu.is_original":     bool(s.IsOriginal),
			"xueqiu.is_long_article": isLong,
		},
	}
	if s.StockSymbol != "" {
		pub.Extras["xueqiu.symbol"] = s.StockSymbol
	}
	if s.User != nil {
		pub.AuthorName = s.User.ScreenName
		pub.AuthorHandle = s.User.idString()
		pub.AuthorAvatarURL = s.User.avatar()
	}
	return pub
}

func (t *HTTPTransport) GetUser(ctx context.Context, userID string) (domain.Entity, error) {
	id := strings.TrimSpace(userID)
	if id == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "user_id is required")
	}
	q := url.Values{"user_id": {id}}
	var resp struct {
		User xqUser `json:"user"`
	}
	if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/statuses/original/show.json?"+q.Encode(), nil, false, &resp); err != nil {
		return domain.Entity{}, err
	}
	if resp.User.idString() == "" {
		// Some responses return user fields at root.
		var root xqUser
		q2 := url.Values{"id": {id}}
		if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/users/show.json?"+q2.Encode(), nil, false, &root); err != nil {
			return domain.Entity{}, err
		}
		if root.idString() == "" {
			return domain.Entity{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("xueqiu user %q not found", id))
		}
		return root.toEntity(false), nil
	}
	return resp.User.toEntity(false), nil
}

func (t *HTTPTransport) SearchUsers(ctx context.Context, query string, page, size int32) ([]domain.Entity, string, error) {
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	q := url.Values{
		"q":     {strings.TrimSpace(query)},
		"page":  {strconv.Itoa(int(page))},
		"count": {strconv.Itoa(int(size))},
	}
	var resp struct {
		List    []xqUser  `json:"list"`
		MaxPage flexInt64 `json:"maxPage"`
	}
	if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/query/v1/search/user.json?"+q.Encode(), nil, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]domain.Entity, 0, len(resp.List))
	for _, u := range resp.List {
		if u.idString() != "" {
			out = append(out, u.toEntity(false))
		}
	}
	next := ""
	if len(out) > 0 && int(page) < int(resp.MaxPage) {
		next = strconv.Itoa(int(page + 1))
	}
	return out, next, nil
}

func (t *HTTPTransport) resolveSelfUserID(ctx context.Context) (string, error) {
	if uid := t.SelfUserID(); uid != "" {
		return uid, nil
	}
	var resp struct {
		ID   json.RawMessage `json:"id"`
		User *xqUser         `json:"user"`
	}
	err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/user/show.json", nil, true, &resp)
	if err != nil {
		if errors.Is(err, domain.ErrAuthRequired) || errors.Is(err, domain.ErrRateLimited) {
			return "", err
		}
		return "", domain.WrapError(domain.ErrAuthRequired, "xueqiu cookie is missing user id (u)",
			domain.WithRemediation("include the numeric u=<uid> cookie field from xueqiu.com"))
	}
	id := strings.Trim(strings.TrimSpace(string(resp.ID)), `"`)
	if id == "null" {
		id = ""
	}
	if id == "" && resp.User != nil {
		id = resp.User.idString()
	}
	if id == "" {
		return "", domain.WrapError(domain.ErrAuthRequired, "xueqiu cookie is missing user id (u)",
			domain.WithRemediation("include the numeric u=<uid> cookie field from xueqiu.com"))
	}
	t.mu.Lock()
	t.selfID = id
	t.mu.Unlock()
	return id, nil
}

func (t *HTTPTransport) GetOwnProfile(ctx context.Context) (domain.Entity, error) {
	if !t.HasLoginSession() {
		return domain.Entity{}, domain.WrapError(domain.ErrAuthRequired, "xueqiu profile requires login")
	}
	uid, err := t.resolveSelfUserID(ctx)
	if err != nil {
		return domain.Entity{}, err
	}
	ent, err := t.GetUser(ctx, uid)
	if err != nil {
		return domain.Entity{}, err
	}
	ent.Subject = domain.SelfSubject()
	ent.UpdatedAt = t.now().UTC()
	return ent, nil
}

func (t *HTTPTransport) UpdateOwnProfile(ctx context.Context, displayName, bio *string) (domain.Entity, error) {
	form := url.Values{}
	if displayName != nil {
		form.Set("screen_name", *displayName)
	}
	if bio != nil {
		form.Set("description", *bio)
	}
	if len(form) == 0 {
		return t.GetOwnProfile(ctx)
	}
	if err := t.doJSON(ctx, http.MethodPost, t.apiBaseURL+"/account/update_profile.json", form, true, nil); err != nil {
		return domain.Entity{}, err
	}
	prof, err := t.GetOwnProfile(ctx)
	if err != nil {
		uid := t.SelfUserID()
		prof = domain.Entity{Subject: domain.SelfSubject(), Platform: Platform, Handle: uid, UpdatedAt: t.now().UTC()}
	}
	if displayName != nil {
		prof.Name = *displayName
	}
	if bio != nil {
		prof.Bio = *bio
	}
	return prof, nil
}

func decodeHotFeedItem(raw json.RawMessage) (xqStatus, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return xqStatus{}, false
	}
	var wrapper struct {
		OriginalStatus json.RawMessage `json:"original_status"`
		Data           json.RawMessage `json:"data"`
	}
	if json.Unmarshal(trimmed, &wrapper) == nil {
		if orig := bytes.TrimSpace(wrapper.OriginalStatus); len(orig) > 0 && !bytes.Equal(orig, []byte("null")) {
			var st xqStatus
			if json.Unmarshal(orig, &st) == nil && st.idString() != "" {
				return st, true
			}
		}
		if d := bytes.TrimSpace(wrapper.Data); len(d) > 0 && !bytes.Equal(d, []byte("null")) {
			if d[0] == '"' {
				var innerStr string
				if json.Unmarshal(d, &innerStr) == nil && strings.TrimSpace(innerStr) != "" {
					var inner xqStatus
					if json.Unmarshal([]byte(innerStr), &inner) == nil && inner.idString() != "" {
						return inner, true
					}
				}
			} else if d[0] == '{' {
				var inner xqStatus
				if json.Unmarshal(d, &inner) == nil && inner.idString() != "" {
					return inner, true
				}
			}
		}
	}
	var st xqStatus
	if json.Unmarshal(trimmed, &st) == nil && st.idString() != "" {
		return st, true
	}
	return xqStatus{}, false
}

func (t *HTTPTransport) decodeFeedRaw(raw json.RawMessage) ([]domain.Publication, int64) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, 0
	}
	var items []json.RawMessage
	var nextMaxID int64
	if trimmed[0] == '[' {
		if json.Unmarshal(trimmed, &items) != nil {
			return nil, 0
		}
	} else {
		var resp struct {
			Items     []json.RawMessage `json:"items"`
			List      []json.RawMessage `json:"list"`
			Statuses  []json.RawMessage `json:"statuses"`
			NextMaxID flexInt64         `json:"next_max_id"`
		}
		if json.Unmarshal(trimmed, &resp) != nil {
			return nil, 0
		}
		nextMaxID = int64(resp.NextMaxID)
		items = resp.Items
		if len(items) == 0 {
			items = resp.List
		}
		if len(items) == 0 {
			items = resp.Statuses
		}
	}
	out := make([]domain.Publication, 0, len(items))
	for _, itemRaw := range items {
		if st, ok := decodeHotFeedItem(itemRaw); ok {
			out = append(out, st.toPublication(t.webBaseURL))
		}
	}
	return out, nextMaxID
}

func (t *HTTPTransport) ListHotFeed(ctx context.Context, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	if pageSize <= 0 {
		pageSize = 20
	}
	trimmedTok := strings.TrimSpace(pageToken)
	maxID := defaultStr(trimmedTok, "-1")
	q := url.Values{
		"since_id": {"-1"},
		"max_id":   {maxID},
		"size":     {strconv.Itoa(int(pageSize))},
	}
	var raw json.RawMessage
	primaryErr := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/statuses/hot/listV2.json?"+q.Encode(), nil, false, &raw)
	anyOK := primaryErr == nil
	if primaryErr == nil {
		out, nextMax := t.decodeFeedRaw(raw)
		if len(out) > 0 {
			next := ""
			if nextMax > 0 {
				candidate := strconv.FormatInt(nextMax, 10)
				if candidate != trimmedTok {
					next = candidate
				}
			}
			return out, next, nil
		}
	}
	if trimmedTok == "" {
		hq := url.Values{
			"a":     {"1"},
			"count": {strconv.Itoa(int(pageSize))},
			"page":  {"1"},
			"scope": {"day"},
			"type":  {"status"},
			"meigu": {"0"},
		}
		var hraw json.RawMessage
		if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/statuses/hots.json?"+hq.Encode(), nil, false, &hraw); err == nil {
			anyOK = true
			out, nextMax := t.decodeFeedRaw(hraw)
			if len(out) > 0 {
				next := ""
				if nextMax > 0 {
					next = strconv.FormatInt(nextMax, 10)
				}
				return out, next, nil
			}
		}
		pq := url.Values{
			"since_id": {"-1"},
			"max_id":   {"-1"},
			"count":    {strconv.Itoa(int(pageSize))},
			"category": {"-1"},
		}
		var praw json.RawMessage
		if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/v4/statuses/public_timeline_by_category.json?"+pq.Encode(), nil, false, &praw); err == nil {
			anyOK = true
			out, nextMax := t.decodeFeedRaw(praw)
			if len(out) > 0 {
				next := ""
				if nextMax > 0 {
					next = strconv.FormatInt(nextMax, 10)
				}
				return out, next, nil
			}
		}
	}
	if anyOK {
		return nil, "", nil
	}
	return nil, "", primaryErr
}

func (t *HTTPTransport) ListHomeTimeline(ctx context.Context, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	if pageSize <= 0 {
		pageSize = 20
	}
	trimmedTok := strings.TrimSpace(pageToken)
	q := url.Values{
		"source": {"user"},
		"count":  {strconv.Itoa(int(pageSize))},
	}
	if trimmedTok != "" {
		q.Set("max_id", trimmedTok)
	}
	fetch := func(base, referer string) ([]domain.Publication, string, error) {
		var resp struct {
			HomeTimeline []xqStatus `json:"home_timeline"`
			Statuses     []xqStatus `json:"statuses"`
			List         []xqStatus `json:"list"`
			NextMaxID    flexInt64  `json:"next_max_id"`
		}
		if err := t.doJSONWithOpts(ctx, http.MethodGet, base+"/v4/statuses/home_timeline.json?"+q.Encode(), nil, true, false, referer, &resp); err != nil {
			return nil, "", err
		}
		raw := resp.HomeTimeline
		if len(raw) == 0 {
			raw = resp.Statuses
		}
		if len(raw) == 0 {
			raw = resp.List
		}
		out := make([]domain.Publication, 0, len(raw))
		for _, st := range raw {
			if st.idString() != "" {
				out = append(out, st.toPublication(t.webBaseURL))
			}
		}
		next := ""
		if len(out) > 0 && int64(resp.NextMaxID) > 0 {
			candidate := strconv.FormatInt(int64(resp.NextMaxID), 10)
			if candidate != trimmedTok {
				next = candidate
			}
		}
		return out, next, nil
	}
	out, next, primaryErr := fetch(t.apiBaseURL, "")
	if primaryErr == nil && len(out) > 0 {
		return out, next, nil
	}
	anyOK := primaryErr == nil
	if trimmedTok == "" {
		if wwwBase := t.wwwFallbackBaseURL(); wwwBase != "" {
			wOut, wNext, wErr := fetch(wwwBase, "https://xueqiu.com/")
			if wErr == nil {
				anyOK = true
				if len(wOut) > 0 {
					return wOut, wNext, nil
				}
			}
		}
	}
	if anyOK {
		return nil, "", nil
	}
	return nil, "", primaryErr
}

func (t *HTTPTransport) ListUserTimeline(ctx context.Context, userID string, feedKind string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	id := strings.TrimSpace(userID)
	if id == "" {
		return nil, "", domain.WrapError(domain.ErrInvalidArgument, "author_id is required")
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	page, _ := strconv.Atoi(pageToken)
	if page <= 0 {
		page = 1
	}
	q := url.Values{
		"user_id": {id},
		"page":    {strconv.Itoa(page)},
		"count":   {strconv.Itoa(int(pageSize))},
	}
	endpoint := "/v4/statuses/user_timeline.json"
	switch strings.ToLower(strings.TrimSpace(feedKind)) {
	case "column", "article":
		endpoint = "/statuses/original/timeline.json"
	case "originals", "original":
		q.Set("type", "0")
	case "qa", "answer":
		q.Set("type", "4")
	case "hot", "highlights":
		q.Set("type", "9")
	case "trade", "trades":
		q.Set("type", "11")
		q.Set("source", "买卖")
	}
	referer := t.webBaseURL + "/u/" + url.PathEscape(id)
	fetch := func(fullURL string) ([]domain.Publication, string, error) {
		var resp struct {
			Statuses []xqStatus `json:"statuses"`
			List     []xqStatus `json:"list"`
			MaxPage  flexInt64  `json:"maxPage"`
		}
		if err := t.doJSONWithOpts(ctx, http.MethodGet, fullURL, nil, false, false, referer, &resp); err != nil {
			return nil, "", err
		}
		items := resp.Statuses
		if len(items) == 0 {
			items = resp.List
		}
		out := make([]domain.Publication, 0, len(items))
		for _, st := range items {
			if st.idString() != "" {
				out = append(out, st.toPublication(t.webBaseURL))
			}
		}
		next := ""
		if len(out) > 0 && page < int(resp.MaxPage) {
			next = strconv.Itoa(page + 1)
		}
		return out, next, nil
	}
	out, next, primaryErr := fetch(t.apiBaseURL + endpoint + "?" + q.Encode())
	if primaryErr == nil && len(out) > 0 {
		return out, next, nil
	}
	anyOK := primaryErr == nil
	if endpoint == "/v4/statuses/user_timeline.json" {
		if wwwBase := t.wwwFallbackBaseURL(); wwwBase != "" {
			if wOut, wNext, wErr := fetch(wwwBase + endpoint + "?" + q.Encode()); wErr == nil {
				anyOK = true
				if len(wOut) > 0 {
					return wOut, wNext, nil
				}
			}
		}
		oq := url.Values{
			"user_id": {id},
			"page":    {strconv.Itoa(page)},
			"count":   {strconv.Itoa(int(pageSize))},
		}
		if oOut, oNext, oErr := fetch(t.apiBaseURL + "/statuses/original/timeline.json?" + oq.Encode()); oErr == nil {
			anyOK = true
			if len(oOut) > 0 {
				return oOut, oNext, nil
			}
		}
	} else {
		uq := url.Values{
			"user_id": {id},
			"page":    {strconv.Itoa(page)},
			"count":   {strconv.Itoa(int(pageSize))},
			"type":    {"2"},
		}
		if uOut, uNext, uErr := fetch(t.apiBaseURL + "/v4/statuses/user_timeline.json?" + uq.Encode()); uErr == nil {
			anyOK = true
			if len(uOut) > 0 {
				return uOut, uNext, nil
			}
		}
	}
	if anyOK {
		return nil, "", nil
	}
	return nil, "", primaryErr
}

func (t *HTTPTransport) ListStockTimeline(ctx context.Context, symbol string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	if sym == "" {
		return nil, "", domain.WrapError(domain.ErrInvalidArgument, "xueqiu.symbol is required")
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	trimmedTok := strings.TrimSpace(pageToken)
	q := url.Values{
		"symbol_id": {sym},
		"count":     {strconv.Itoa(int(pageSize))},
		"source":    {"all"},
	}
	if trimmedTok != "" {
		q.Set("max_id", trimmedTok)
	}
	referer := t.webBaseURL + "/S/" + url.PathEscape(sym)
	var resp struct {
		List      []xqStatus `json:"list"`
		NextMaxID flexInt64  `json:"next_max_id"`
		MaxPage   flexInt64  `json:"maxPage"`
	}
	primaryErr := t.doJSONWithOpts(ctx, http.MethodGet, t.apiBaseURL+"/statuses/stock_timeline.json?"+q.Encode(), nil, false, false, referer, &resp)
	anyOK := primaryErr == nil
	items := resp.List
	next := ""
	if primaryErr == nil && len(items) > 0 && int64(resp.NextMaxID) > 0 {
		candidate := strconv.FormatInt(int64(resp.NextMaxID), 10)
		if candidate != trimmedTok {
			next = candidate
		}
	}
	if primaryErr != nil || len(items) == 0 {
		page, _ := strconv.Atoi(trimmedTok)
		if page <= 0 {
			page = 1
		}
		sq := url.Values{
			"symbol":  {sym},
			"count":   {strconv.Itoa(int(pageSize))},
			"page":    {strconv.Itoa(page)},
			"source":  {"all"},
			"sort":    {"time"},
			"comment": {"0"},
			"hl":      {"0"},
		}
		var sResp struct {
			List      []xqStatus `json:"list"`
			NextMaxID flexInt64  `json:"next_max_id"`
			MaxPage   flexInt64  `json:"maxPage"`
		}
		if sErr := t.doJSONWithOpts(ctx, http.MethodGet, t.apiBaseURL+"/query/v1/symbol/search/status.json?"+sq.Encode(), nil, false, false, referer, &sResp); sErr == nil {
			anyOK = true
			if len(sResp.List) > 0 {
				items = sResp.List
				if page < int(sResp.MaxPage) {
					next = strconv.Itoa(page + 1)
				} else if int64(sResp.NextMaxID) > 0 {
					candidate := strconv.FormatInt(int64(sResp.NextMaxID), 10)
					if candidate != trimmedTok {
						next = candidate
					}
				}
			}
		}
		if len(items) == 0 {
			sq.Set("u", "11111")
			var pubResp struct {
				List      []xqStatus `json:"list"`
				NextMaxID flexInt64  `json:"next_max_id"`
				MaxPage   flexInt64  `json:"maxPage"`
			}
			if pErr := t.doJSONWithOpts(ctx, http.MethodGet, t.apiBaseURL+"/query/v1/symbol/search/status?"+sq.Encode(), nil, false, true, referer, &pubResp); pErr == nil {
				anyOK = true
				if len(pubResp.List) > 0 {
					items = pubResp.List
					if page < int(pubResp.MaxPage) {
						next = strconv.Itoa(page + 1)
					} else if int64(pubResp.NextMaxID) > 0 {
						candidate := strconv.FormatInt(int64(pubResp.NextMaxID), 10)
						if candidate != trimmedTok {
							next = candidate
						}
					}
				}
			}
		}
	}
	if !anyOK {
		return nil, "", primaryErr
	}
	stockName := t.cachedStockName(sym)
	if stockName == "" && len(items) > 0 {
		for _, st := range items {
			if found := extractStockNameFromCashtag(st.Title+" "+st.Text, sym); found != "" {
				stockName = found
				t.cacheStockName(sym, stockName)
				break
			}
		}
	}
	if stockName == "" && len(items) > 0 {
		if ent, gerr := t.GetStock(ctx, sym); gerr == nil {
			if n := strings.TrimSpace(ent.Name); n != "" && !strings.EqualFold(n, sym) {
				stockName = n
			}
		}
	}
	out := make([]domain.Publication, 0, len(items))
	for _, st := range items {
		if st.idString() != "" {
			pub := st.toPublication(t.webBaseURL)
			pub.Extras["xueqiu.symbol"] = sym
			if stockName != "" {
				pub.Extras["xueqiu.symbol_name"] = stockName
			}
			out = append(out, pub)
		}
	}
	if len(out) == 0 {
		next = ""
	}
	return out, next, nil
}

func (t *HTTPTransport) SearchPosts(ctx context.Context, query string, symbol string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	if pageSize <= 0 {
		pageSize = 20
	}
	page, _ := strconv.Atoi(pageToken)
	if page <= 0 {
		page = 1
	}
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	q := url.Values{
		"q":     {strings.TrimSpace(query)},
		"page":  {strconv.Itoa(page)},
		"count": {strconv.Itoa(int(pageSize))},
		"sort":  {"time"},
	}
	endpoint := "/query/v1/search/status.json"
	referer := ""
	if sym != "" {
		endpoint = "/query/v1/symbol/search/status.json"
		q.Set("symbol", sym)
		referer = t.webBaseURL + "/S/" + url.PathEscape(sym)
	}
	var resp struct {
		List    []xqStatus `json:"list"`
		MaxPage flexInt64  `json:"maxPage"`
	}
	primaryErr := t.doJSONWithOpts(ctx, http.MethodGet, t.apiBaseURL+endpoint+"?"+q.Encode(), nil, false, false, referer, &resp)
	anyOK := primaryErr == nil
	if sym != "" && (primaryErr != nil || len(resp.List) == 0) {
		pq := url.Values{
			"u":       {"11111"},
			"q":       {strings.TrimSpace(query)},
			"symbol":  {sym},
			"page":    {strconv.Itoa(page)},
			"count":   {strconv.Itoa(int(pageSize))},
			"sort":    {"time"},
			"source":  {"all"},
			"comment": {"0"},
			"hl":      {"0"},
		}
		var pubResp struct {
			List    []xqStatus `json:"list"`
			MaxPage flexInt64  `json:"maxPage"`
		}
		if pErr := t.doJSONWithOpts(ctx, http.MethodGet, t.apiBaseURL+"/query/v1/symbol/search/status?"+pq.Encode(), nil, false, true, referer, &pubResp); pErr == nil {
			anyOK = true
			if len(pubResp.List) > 0 {
				resp.List = pubResp.List
				resp.MaxPage = pubResp.MaxPage
			}
		}
	}
	if !anyOK {
		return nil, "", primaryErr
	}
	out := make([]domain.Publication, 0, len(resp.List))
	for _, st := range resp.List {
		if st.idString() != "" {
			out = append(out, st.toPublication(t.webBaseURL))
		}
	}
	next := ""
	if len(out) > 0 && page < int(resp.MaxPage) {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

func (t *HTTPTransport) GetPost(ctx context.Context, postID string) (domain.Publication, error) {
	id := strings.TrimSpace(postID)
	if id == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "item_id is required")
	}
	q := url.Values{"id": {id}}
	var st xqStatus
	if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/statuses/show.json?"+q.Encode(), nil, false, &st); err != nil {
		return domain.Publication{}, err
	}
	if st.idString() == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("xueqiu post %q not found", id))
	}
	pub := st.toPublication(t.webBaseURL)
	pub.Extras["xueqiu.fav_count"] = int64(st.FavCount)
	pub.Extras["xueqiu.view_count"] = int64(st.ViewCount)
	return pub, nil
}

func (t *HTTPTransport) PinPost(ctx context.Context, postID string, pinned bool) (domain.Publication, error) {
	id := strings.TrimSpace(postID)
	if id == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "item_id is required")
	}
	isTop := "0"
	if pinned {
		isTop = "1"
	}
	if err := t.doJSON(ctx, http.MethodPost, t.apiBaseURL+"/statuses/top.json", url.Values{"id": {id}, "is_top": {isTop}}, true, nil); err != nil {
		return domain.Publication{}, err
	}
	pub, err := t.GetPost(ctx, id)
	if err != nil {
		pub = domain.Publication{
			Subject:       domain.PublicationSubject(id, ""),
			PublicationID: id,
			RemoteID:      id,
			Platform:      Platform,
			Status:        domain.PublishStatusPublished,
		}
	}
	pub.Pinned = pinned
	if pub.Extras == nil {
		pub.Extras = domain.Extras{}
	}
	pub.Extras["xueqiu.pinned"] = pinned
	return pub, nil
}

func (t *HTTPTransport) ReadArticle(ctx context.Context, postID string) (domain.ArticleContent, error) {
	pub, err := t.GetPost(ctx, postID)
	if err != nil {
		return domain.ArticleContent{}, err
	}
	title := pub.Title
	if title == "" {
		title = "雪球长文 " + pub.PublicationID
	}
	return domain.ArticleContent{
		Subject:     domain.PublicationSubject(pub.PublicationID, ""),
		Title:       title,
		Author:      pub.AuthorName,
		SourceName:  "雪球",
		URL:         pub.RemoteURL,
		Markdown:    "# " + title + "\n\n" + pub.Body,
		PublishedAt: pub.PublishedAt,
		Media:       pub.Media,
		Extras:      pub.Extras,
	}, nil
}

func (t *HTTPTransport) GetAccountMetrics(ctx context.Context) (domain.MetricSnapshot, error) {
	prof, err := t.GetOwnProfile(ctx)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	counters := map[string]float64{}
	if v, ok := prof.Extras["xueqiu.followers_count"].(int64); ok {
		counters["followers"] = float64(v)
	}
	if v, ok := prof.Extras["xueqiu.friends_count"].(int64); ok {
		counters["following"] = float64(v)
	}
	return domain.MetricSnapshot{
		Subject:    domain.SelfSubject(),
		Platform:   Platform,
		CapturedAt: t.now().UTC(),
		Counters:   counters,
	}, nil
}

func (t *HTTPTransport) GetContentMetrics(ctx context.Context, postID string) (domain.MetricSnapshot, error) {
	pub, err := t.GetPost(ctx, postID)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	counters := map[string]float64{}
	for src, dst := range map[string]string{
		"xueqiu.like_count":    "likes",
		"xueqiu.reply_count":   "replies",
		"xueqiu.retweet_count": "retweets",
		"xueqiu.fav_count":     "favorites",
		"xueqiu.view_count":    "views",
	} {
		switch v := pub.Extras[src].(type) {
		case int64:
			counters[dst] = float64(v)
		case flexInt64:
			counters[dst] = float64(v)
		}
	}
	return domain.MetricSnapshot{
		Subject:    domain.PublicationSubject(pub.PublicationID, ""),
		Platform:   Platform,
		CapturedAt: t.now().UTC(),
		Counters:   counters,
	}, nil
}

func (t *HTTPTransport) ListSubscriptions(ctx context.Context, query string) ([]domain.RelationEdge, error) {
	uid, err := t.resolveSelfUserID(ctx)
	if err != nil {
		return nil, err
	}
	q := url.Values{
		"uid":   {uid},
		"gid":   {"0"},
		"page":  {"1"},
		"count": {"50"},
	}
	var resp struct {
		Users []xqUser `json:"users"`
		List  []xqUser `json:"list"`
	}
	if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/friendships/groups/members.json?"+q.Encode(), nil, true, &resp); err != nil {
		return nil, err
	}
	items := resp.Users
	if len(items) == 0 {
		items = resp.List
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	out := make([]domain.RelationEdge, 0, len(items))
	for _, u := range items {
		id := u.idString()
		if id == "" {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(u.ScreenName+" "+id), needle) {
			continue
		}
		ent := u.toEntity(false)
		out = append(out, domain.RelationEdge{
			EdgeID:    id,
			Platform:  Platform,
			Target:    domain.UserSubject(id),
			Kind:      domain.RelationKindFollowing,
			Direction: "outgoing",
			State:     "active",
			Entity:    &ent,
			UpdatedAt: t.now().UTC(),
		})
	}
	return out, nil
}

func (t *HTTPTransport) ListFollowers(ctx context.Context, query string) ([]domain.RelationEdge, error) {
	uid, err := t.resolveSelfUserID(ctx)
	if err != nil {
		return nil, err
	}
	q := url.Values{
		"uid":   {uid},
		"page":  {"1"},
		"count": {"50"},
	}
	var resp struct {
		Followers []xqUser `json:"followers"`
		Users     []xqUser `json:"users"`
		List      []xqUser `json:"list"`
	}
	if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/friendships/followers.json?"+q.Encode(), nil, true, &resp); err != nil {
		return nil, err
	}
	items := resp.Followers
	if len(items) == 0 {
		items = resp.Users
	}
	if len(items) == 0 {
		items = resp.List
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	out := make([]domain.RelationEdge, 0, len(items))
	for _, u := range items {
		id := u.idString()
		if id == "" {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(u.ScreenName+" "+id), needle) {
			continue
		}
		ent := u.toEntity(false)
		out = append(out, domain.RelationEdge{
			EdgeID:    id,
			Platform:  Platform,
			Target:    domain.UserSubject(id),
			Kind:      domain.RelationKindFollower,
			Direction: "incoming",
			State:     "active",
			Entity:    &ent,
			UpdatedAt: t.now().UTC(),
		})
	}
	return out, nil
}

func (t *HTTPTransport) FollowUser(ctx context.Context, userID string) (domain.RelationEdge, error) {
	id := strings.TrimSpace(userID)
	if id == "" {
		return domain.RelationEdge{}, domain.WrapError(domain.ErrInvalidArgument, "user_id is required")
	}
	if err := t.doJSON(ctx, http.MethodPost, t.apiBaseURL+"/friendships/create/"+url.PathEscape(id)+".json", url.Values{}, true, nil); err != nil {
		return domain.RelationEdge{}, err
	}
	return domain.RelationEdge{
		EdgeID:    id,
		Platform:  Platform,
		Target:    domain.UserSubject(id),
		Kind:      domain.RelationKindFollowing,
		Direction: "outgoing",
		State:     "active",
		UpdatedAt: t.now().UTC(),
	}, nil
}

func (t *HTTPTransport) UnfollowUser(ctx context.Context, userID string) error {
	id := strings.TrimSpace(userID)
	if id == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "user_id is required")
	}
	return t.doJSON(ctx, http.MethodPost, t.apiBaseURL+"/friendships/destroy/"+url.PathEscape(id)+".json", url.Values{}, true, nil)
}

func (t *HTTPTransport) PublishPost(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	form := url.Values{"status": {req.Body}}
	if req.Title != "" {
		form.Set("title", req.Title)
	}
	if req.Kind == domain.ContentKindArticle {
		form.Set("type", "1")
	}
	if len(req.Media) > 0 {
		var pics []string
		for _, m := range req.Media {
			if m.RemoteURL != "" {
				pics = append(pics, m.RemoteURL)
			}
		}
		if len(pics) > 0 {
			form.Set("pic", strings.Join(pics, ","))
		}
	}
	var st xqStatus
	if err := t.doJSON(ctx, http.MethodPost, t.apiBaseURL+"/statuses/update.json", form, true, &st); err != nil {
		return domain.Publication{}, err
	}
	if st.idString() == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrUpstreamTemporary, "xueqiu update returned empty post id")
	}
	return st.toPublication(t.webBaseURL), nil
}

func (t *HTTPTransport) GetPostStatus(ctx context.Context, postID string) (domain.Publication, error) {
	return t.GetPost(ctx, postID)
}

func (t *HTTPTransport) DeletePost(ctx context.Context, postID string) error {
	id := strings.TrimSpace(postID)
	if id == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "publication_id is required")
	}
	return t.doJSON(ctx, http.MethodPost, t.apiBaseURL+"/statuses/destroy/"+url.PathEscape(id)+".json", url.Values{}, true, nil)
}

func (t *HTTPTransport) ListComments(ctx context.Context, postID string, pageSize int32, pageToken string) ([]domain.Comment, string, error) {
	id := strings.TrimSpace(postID)
	if id == "" {
		return nil, "", domain.WrapError(domain.ErrInvalidArgument, "content_id is required")
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	page, _ := strconv.Atoi(pageToken)
	if page <= 0 {
		page = 1
	}
	q := url.Values{
		"id":    {id},
		"count": {strconv.Itoa(int(pageSize))},
		"page":  {strconv.Itoa(page)},
		"asc":   {"false"},
	}
	var resp struct {
		Comments []struct {
			ID        json.RawMessage `json:"id"`
			Text      string          `json:"text"`
			CreatedAt flexInt64       `json:"created_at"`
			LikeCount flexInt64       `json:"like_count"`
			User      *xqUser         `json:"user"`
		} `json:"comments"`
		MaxPage flexInt64 `json:"maxPage"`
	}
	if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/statuses/comments.json?"+q.Encode(), nil, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]domain.Comment, 0, len(resp.Comments))
	for _, c := range resp.Comments {
		cid := strings.Trim(strings.TrimSpace(string(c.ID)), `"`)
		item := domain.Comment{
			Subject:   domain.CommentSubject(id, cid),
			CommentID: cid,
			Platform:  Platform,
			Target:    domain.PublicationSubject(id, ""),
			Text:      stripHTML(c.Text),
			LikeCount: int64(c.LikeCount),
			CreatedAt: timeFromMillis(int64(c.CreatedAt)),
		}
		if c.User != nil {
			item.AuthorID = c.User.idString()
			item.AuthorName = c.User.ScreenName
			item.AuthorAvatarURL = c.User.avatar()
		}
		out = append(out, item)
	}
	next := ""
	if len(out) > 0 && page < int(resp.MaxPage) {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

func (t *HTTPTransport) ReplyComment(ctx context.Context, postID, parentCommentID, text string) (domain.Comment, error) {
	form := url.Values{
		"id":      {strings.TrimSpace(postID)},
		"comment": {text},
	}
	if parentCommentID != "" {
		form.Set("cid", parentCommentID)
	}
	var resp struct {
		ID        json.RawMessage `json:"id"`
		Text      string          `json:"text"`
		CreatedAt flexInt64       `json:"created_at"`
		User      *xqUser         `json:"user"`
	}
	if err := t.doJSON(ctx, http.MethodPost, t.apiBaseURL+"/statuses/reply.json", form, true, &resp); err != nil {
		return domain.Comment{}, err
	}
	cid := strings.Trim(strings.TrimSpace(string(resp.ID)), `"`)
	out := domain.Comment{
		Subject:         domain.CommentSubject(postID, cid),
		CommentID:       cid,
		Platform:        Platform,
		Target:          domain.PublicationSubject(postID, ""),
		ParentCommentID: parentCommentID,
		Text:            defaultStr(stripHTML(resp.Text), text),
		CreatedAt:       timeFromMillis(int64(resp.CreatedAt)),
	}
	if resp.User != nil {
		out.AuthorID = resp.User.idString()
		out.AuthorName = resp.User.ScreenName
		out.AuthorAvatarURL = resp.User.avatar()
	}
	return out, nil
}

func (t *HTTPTransport) DeleteComment(ctx context.Context, commentID string) error {
	id := strings.TrimSpace(commentID)
	if id == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "comment_id is required")
	}
	return t.doJSON(ctx, http.MethodPost, t.apiBaseURL+"/comments/destroy/"+url.PathEscape(id)+".json", url.Values{}, true, nil)
}

func (t *HTTPTransport) SetLike(ctx context.Context, postID string, active bool) (bool, error) {
	id := strings.TrimSpace(postID)
	if id == "" {
		return false, domain.WrapError(domain.ErrInvalidArgument, "subject_id is required")
	}
	endpoint := "/statuses/like.json"
	if !active {
		endpoint = "/statuses/unlike.json"
	}
	if err := t.doJSON(ctx, http.MethodPost, t.apiBaseURL+endpoint, url.Values{"id": {id}}, true, nil); err != nil {
		return false, err
	}
	return active, nil
}

func (t *HTTPTransport) ListFavorites(ctx context.Context, pageSize int32, pageToken string) ([]domain.CollectionItem, string, error) {
	if pageSize <= 0 {
		pageSize = 20
	}
	page, _ := strconv.Atoi(pageToken)
	if page <= 0 {
		page = 1
	}
	q := url.Values{
		"page": {strconv.Itoa(page)},
		"size": {strconv.Itoa(int(pageSize))},
	}
	var resp struct {
		List    []xqStatus `json:"list"`
		MaxPage flexInt64  `json:"maxPage"`
	}
	if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/favorites.json?"+q.Encode(), nil, true, &resp); err != nil {
		return nil, "", err
	}
	out := make([]domain.CollectionItem, 0, len(resp.List))
	for _, st := range resp.List {
		pub := st.toPublication(t.webBaseURL)
		src := domain.PublicationSubject(pub.PublicationID, "")
		out = append(out, domain.CollectionItem{
			Subject:   domain.CollectionSubject(pub.PublicationID),
			ItemID:    pub.PublicationID,
			Platform:  Platform,
			Kind:      "post",
			Title:     pub.Title,
			Text:      pub.Body,
			Source:    &src,
			URL:       pub.RemoteURL,
			Media:     pub.Media,
			CreatedAt: pub.PublishedAt,
			UpdatedAt: pub.UpdatedAt,
		})
	}
	next := ""
	if len(out) > 0 && page < int(resp.MaxPage) {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

func (t *HTTPTransport) GetFavorite(ctx context.Context, itemID string) (domain.CollectionItem, error) {
	pub, err := t.GetPost(ctx, itemID)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	src := domain.PublicationSubject(pub.PublicationID, "")
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(pub.PublicationID),
		ItemID:    pub.PublicationID,
		Platform:  Platform,
		Kind:      "post",
		Title:     pub.Title,
		Text:      pub.Body,
		Source:    &src,
		URL:       pub.RemoteURL,
		Media:     pub.Media,
		CreatedAt: pub.PublishedAt,
		UpdatedAt: pub.UpdatedAt,
	}, nil
}

func (t *HTTPTransport) AddFavorite(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	var id string
	if req.Source != nil {
		id = strings.TrimSpace(req.Source.ID)
	}
	if id == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "source.id (Xueqiu post ID) is required to bookmark")
	}
	if err := t.doJSON(ctx, http.MethodPost, t.apiBaseURL+"/favorites/create.json", url.Values{"id": {id}}, true, nil); err != nil {
		return domain.CollectionItem{}, err
	}
	src := domain.PublicationSubject(id, "")
	now := t.now().UTC()
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(id),
		ItemID:    id,
		Platform:  Platform,
		Kind:      defaultStr(req.Kind, "post"),
		Title:     req.Title,
		Text:      req.Text,
		Source:    &src,
		CreatedAt: now,
		UpdatedAt: now,
	}, nil
}

func (t *HTTPTransport) DeleteFavorite(ctx context.Context, itemID string) error {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "item_id is required")
	}
	return t.doJSON(ctx, http.MethodPost, t.apiBaseURL+"/favorites/destroy/"+url.PathEscape(id)+".json", url.Values{}, true, nil)
}

func sanitizeUploadFilename(name string) string {
	s := strings.TrimSpace(name)
	if idx := strings.LastIndexAny(s, `/\`); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.NewReplacer("\r", "", "\n", "", `"`, "").Replace(s)
	s = strings.TrimSpace(s)
	if s == "" {
		return "photo.jpg"
	}
	return s
}

func (t *HTTPTransport) UploadPhoto(ctx context.Context, filename, mimeType string, data []byte) (domain.MediaRef, error) {
	cookie, loggedIn, err := t.effectiveCookie(ctx, false)
	if err != nil || !loggedIn {
		return domain.MediaRef{}, domain.WrapError(domain.ErrAuthRequired, "uploading photos requires a logged-in Xueqiu session")
	}
	cleanName := sanitizeUploadFilename(filename)
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, cleanName))
	hdr.Set("Content-Type", defaultStr(mimeType, "image/jpeg"))
	part, err := w.CreatePart(hdr)
	if err != nil {
		return domain.MediaRef{}, wrapTransportError("create multipart photo field", err)
	}
	if _, err := part.Write(data); err != nil {
		return domain.MediaRef{}, wrapTransportError("write multipart photo bytes", err)
	}
	if err := w.Close(); err != nil {
		return domain.MediaRef{}, wrapTransportError("close multipart writer", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.apiBaseURL+"/photo/upload.json", &buf)
	if err != nil {
		return domain.MediaRef{}, wrapTransportError("build photo upload request", err)
	}
	req.Header.Set("User-Agent", t.userAgent)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Referer", t.webBaseURL+"/")
	req.Header.Set("Origin", t.webBaseURL)
	req.Header.Set("Cookie", cookie)

	resp, err := t.client.Do(req)
	if err != nil {
		return domain.MediaRef{}, wrapTransportError("upload xueqiu photo", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	_ = resp.Body.Close()
	if readErr != nil {
		return domain.MediaRef{}, wrapTransportError("read xueqiu photo upload response", readErr)
	}
	if isWAFHTML(body) {
		return domain.MediaRef{}, domain.WrapError(domain.ErrAuthRequired, "Xueqiu returned WAF/HTML verification page",
			domain.WithDetail("reason", "waf_challenge"),
			domain.WithRemediation("provide a valid logged-in browser Cookie from a trusted session; Society never bypasses WAF challenges"))
	}
	code, desc := extractXueqiuError(body)
	if resp.StatusCode >= 400 || (code != "" && code != "0") {
		return domain.MediaRef{}, mapHTTPError(resp.StatusCode, code, desc, resp.Header, t.now().UTC())
	}
	var parsed struct {
		URL      string `json:"url"`
		Filename string `json:"filename"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode photo upload response", domain.WithRetryable(true, 0))
	}
	remoteURL := parsed.URL
	if remoteURL == "" && parsed.Filename != "" {
		remoteURL = "https://xqimg.imedao.com/" + strings.TrimLeft(parsed.Filename, "/")
	}
	if remoteURL == "" {
		return domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "photo upload response missing url")
	}
	return domain.MediaRef{
		RemoteURL: remoteURL,
		MimeType:  defaultStr(mimeType, "image/jpeg"),
		Filename:  filename,
		SizeBytes: int64(len(data)),
	}, nil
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
	headers := http.Header{}
	if t.userAgent != "" {
		headers.Set("User-Agent", t.userAgent)
	}
	if t.webBaseURL != "" {
		headers.Set("Referer", t.webBaseURL+"/")
	}
	data, meta, _, err := providerkit.FetchSafeURLWithHeaders(ctx, t.safeMediaClient(), ref.RemoteURL, maxMediaBytes, headers)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	mime := defaultStr(meta.MimeType, defaultStr(ref.MimeType, "application/octet-stream"))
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

func (t *HTTPTransport) cacheCubeName(sym, name string) {
	key := strings.ToUpper(strings.TrimSpace(sym))
	val := strings.TrimSpace(name)
	if key == "" || val == "" || strings.EqualFold(key, val) {
		return
	}
	t.mu.Lock()
	if t.cubeNames == nil {
		t.cubeNames = make(map[string]string)
	}
	t.cubeNames[key] = val
	t.mu.Unlock()
}

func (t *HTTPTransport) cachedCubeName(sym string) string {
	key := strings.ToUpper(strings.TrimSpace(sym))
	if key == "" {
		return ""
	}
	t.mu.Lock()
	name := t.cubeNames[key]
	t.mu.Unlock()
	return name
}

func (t *HTTPTransport) cacheStockName(sym, name string) {
	key := strings.ToUpper(strings.TrimSpace(sym))
	val := strings.TrimSpace(name)
	if key == "" || val == "" || strings.EqualFold(key, val) {
		return
	}
	t.mu.Lock()
	if t.stockNames == nil {
		t.stockNames = make(map[string]string)
	}
	t.stockNames[key] = val
	t.mu.Unlock()
}

func (t *HTTPTransport) cachedStockName(sym string) string {
	key := strings.ToUpper(strings.TrimSpace(sym))
	if key == "" {
		return ""
	}
	t.mu.Lock()
	name := t.stockNames[key]
	t.mu.Unlock()
	return name
}

func extractStockNameFromCashtag(text, sym string) string {
	target := strings.ToUpper(strings.TrimSpace(sym))
	if target == "" || text == "" {
		return ""
	}
	plain := stripHTML(text)
	for _, m := range xqCashtagRe.FindAllStringSubmatch(plain, -1) {
		if len(m) < 3 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(m[2]), target) {
			name := strings.TrimSpace(m[1])
			if name != "" && !strings.EqualFold(name, target) {
				return name
			}
		}
	}
	return ""
}

func parseFlexFloat(raw json.RawMessage) float64 {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0
	}
	s = strings.Trim(s, `"`)
	if s == "" {
		return 0
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f
}

type xqStockQuote struct {
	Symbol     string          `json:"symbol"`
	Code       string          `json:"code"`
	Name       string          `json:"name"`
	StockName  string          `json:"stockName"`
	StockName2 string          `json:"stock_name"`
	Exchange   string          `json:"exchange"`
	Currency   string          `json:"currency"`
	Current    json.RawMessage `json:"current"`
	Price      json.RawMessage `json:"price"`
	Percent    json.RawMessage `json:"percent"`
	Percentage json.RawMessage `json:"percentage"`
}

func (s xqStockQuote) sym() string {
	return strings.ToUpper(strings.TrimSpace(defaultStr(s.Symbol, s.Code)))
}

func (s xqStockQuote) displayName() string {
	return strings.TrimSpace(defaultStr(s.Name, defaultStr(s.StockName, s.StockName2)))
}

func (s xqStockQuote) price() float64 {
	if v := parseFlexFloat(s.Current); v > 0 {
		return v
	}
	return parseFlexFloat(s.Price)
}

func (s xqStockQuote) pct() float64 {
	if len(bytes.TrimSpace(s.Percent)) > 0 && string(bytes.TrimSpace(s.Percent)) != "null" {
		return parseFlexFloat(s.Percent)
	}
	return parseFlexFloat(s.Percentage)
}

func (s xqStockQuote) toEntity(fallbackSym string, now time.Time) domain.Entity {
	sym := s.sym()
	if sym == "" {
		sym = strings.ToUpper(strings.TrimSpace(fallbackSym))
	}
	rawName := s.displayName()
	name := defaultStr(rawName, sym)
	facet := inferSymbolFacet(sym)
	if ex := strings.TrimSpace(s.Exchange); ex != "" {
		facet.Exchange = ex
	}
	if cur := strings.TrimSpace(s.Currency); cur != "" {
		facet.Currency = cur
	}
	facet.Price = s.price()
	facet.Pct = s.pct()
	extras := domain.Extras{
		"xueqiu.symbol": sym,
	}
	if rawName != "" && !strings.EqualFold(rawName, sym) {
		extras["xueqiu.symbol_name"] = rawName
	}
	return domain.Entity{
		Subject:   domain.SymbolSubject(sym),
		Platform:  Platform,
		Handle:    sym,
		Name:      name,
		Symbol:    facet,
		UpdatedAt: now,
		Extras:    extras,
	}
}

func decodeStockQuote(raw json.RawMessage, sym string) (xqStockQuote, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return xqStockQuote{}, false
	}
	var asSlice []xqStockQuote
	if json.Unmarshal(trimmed, &asSlice) == nil && len(asSlice) > 0 {
		if asSlice[0].sym() != "" || asSlice[0].displayName() != "" || asSlice[0].price() > 0 {
			return asSlice[0], true
		}
	}
	var asMap map[string]json.RawMessage
	if json.Unmarshal(trimmed, &asMap) == nil {
		for k, v := range asMap {
			if strings.EqualFold(k, sym) {
				if q, ok := decodeStockQuote(v, sym); ok {
					return q, true
				}
			}
		}
		for _, k := range []string{"quote", "data", "items"} {
			if v, ok := asMap[k]; ok {
				if q, ok := decodeStockQuote(v, sym); ok {
					return q, true
				}
			}
		}
	}
	var sq xqStockQuote
	if json.Unmarshal(trimmed, &sq) == nil && (sq.sym() != "" || sq.displayName() != "" || sq.price() > 0) {
		return sq, true
	}
	return xqStockQuote{}, false
}

type xqCube struct {
	Symbol             string          `json:"symbol"`
	Code               string          `json:"code"`
	Name               string          `json:"name"`
	StockName          string          `json:"stockName"`
	Description        string          `json:"description"`
	Market             string          `json:"market"`
	NetValue           float64         `json:"net_value"`
	DailyGain          float64         `json:"daily_gain"`
	MonthlyGain        float64         `json:"monthly_gain"`
	TotalGain          float64         `json:"total_gain"`
	AnnualizedGainRate float64         `json:"annualized_gain_rate"`
	AnnualizedGain     float64         `json:"annualized_gain"`
	FollowerCount      flexInt64       `json:"follower_count"`
	OwnerID            json.RawMessage `json:"owner_id"`
	Owner              *xqUser         `json:"owner"`
}

func (c xqCube) sym() string {
	return strings.ToUpper(strings.TrimSpace(defaultStr(c.Symbol, c.Code)))
}

func (c xqCube) displayName() string {
	return strings.TrimSpace(defaultStr(c.Name, c.StockName))
}

func cubeCurrency(market string) string {
	switch strings.ToLower(strings.TrimSpace(market)) {
	case "hk":
		return "HKD"
	case "us":
		return "USD"
	default:
		return "CNY"
	}
}

func (c xqCube) toEntity(fallbackSym string, now time.Time) domain.Entity {
	sym := c.sym()
	if sym == "" {
		sym = strings.ToUpper(strings.TrimSpace(fallbackSym))
	}
	rawName := c.displayName()
	name := defaultStr(rawName, sym)
	extras := domain.Extras{
		"xueqiu.is_cube":        true,
		"xueqiu.symbol":         sym,
		"xueqiu.total_gain":     c.TotalGain,
		"xueqiu.follower_count": int64(c.FollowerCount),
	}
	if rawName != "" && !strings.EqualFold(rawName, sym) {
		extras["xueqiu.cube_name"] = rawName
		extras["xueqiu.symbol_name"] = rawName
	}
	if m := strings.TrimSpace(c.Market); m != "" {
		extras["xueqiu.market"] = m
	}
	return domain.Entity{
		Subject:  domain.SymbolSubject(sym),
		Platform: Platform,
		Handle:   sym,
		Name:     name,
		Bio:      stripHTML(c.Description),
		Symbol: &domain.SymbolFacet{
			Market:   "CUBE",
			Exchange: "XUEQIU_CUBE",
			Currency: cubeCurrency(c.Market),
			Price:    c.NetValue,
			Pct:      c.DailyGain,
		},
		UpdatedAt: now,
		Extras:    extras,
	}
}

func decodeCubeQuote(raw json.RawMessage, sym string) (xqCube, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return xqCube{}, false
	}
	var asSlice []xqCube
	if json.Unmarshal(raw, &asSlice) == nil && len(asSlice) > 0 {
		if asSlice[0].sym() != "" || asSlice[0].displayName() != "" || asSlice[0].NetValue != 0 {
			return asSlice[0], true
		}
	}
	var asMap map[string]json.RawMessage
	if json.Unmarshal(raw, &asMap) == nil {
		for k, v := range asMap {
			if strings.EqualFold(k, sym) {
				if c, ok := decodeCubeQuote(v, sym); ok {
					return c, true
				}
			}
		}
		for _, k := range []string{"data", "quote"} {
			if v, ok := asMap[k]; ok {
				if c, ok := decodeCubeQuote(v, sym); ok {
					return c, true
				}
			}
		}
	}
	var c xqCube
	if json.Unmarshal(raw, &c) == nil && (c.sym() != "" || c.displayName() != "" || c.NetValue != 0) {
		return c, true
	}
	return xqCube{}, false
}

func (t *HTTPTransport) GetCube(ctx context.Context, symbol string) (domain.Entity, error) {
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	if !isCubeSymbol(sym) {
		return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "valid Xueqiu cube symbol (ZH/SP + digits) is required")
	}
	q := url.Values{"code": {sym}}
	var raw json.RawMessage
	if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/cubes/quote.json?"+q.Encode(), nil, false, &raw); err != nil {
		return domain.Entity{}, err
	}
	cube, ok := decodeCubeQuote(raw, sym)
	if !ok {
		return domain.Entity{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("xueqiu cube %q not found", sym))
	}
	if name := cube.displayName(); name != "" {
		t.cacheCubeName(sym, name)
	}
	return cube.toEntity(sym, t.now().UTC()), nil
}

func (t *HTTPTransport) ListCubeRebalancings(ctx context.Context, symbol string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	if !isCubeSymbol(sym) {
		return nil, "", domain.WrapError(domain.ErrInvalidArgument, "valid Xueqiu cube symbol (ZH/SP + digits) is required")
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	page, _ := strconv.Atoi(pageToken)
	if page <= 0 {
		page = 1
	}
	q := url.Values{
		"cube_symbol": {sym},
		"count":       {strconv.Itoa(int(pageSize))},
		"page":        {strconv.Itoa(page)},
	}
	var resp struct {
		List []struct {
			ID                   json.RawMessage `json:"id"`
			Status               string          `json:"status"`
			CashValue            *float64        `json:"cash_value"`
			Cash                 *float64        `json:"cash"`
			Comment              string          `json:"comment"`
			UpdatedAt            flexInt64       `json:"updated_at"`
			CreatedAt            flexInt64       `json:"created_at"`
			RebalancingHistories []struct {
				StockSymbol        string   `json:"stock_symbol"`
				StockName          string   `json:"stock_name"`
				PrevWeightAdjusted *float64 `json:"prev_weight_adjusted"`
				PrevWeight         *float64 `json:"prev_weight"`
				TargetWeight       *float64 `json:"target_weight"`
				Weight             *float64 `json:"weight"`
				Price              float64  `json:"price"`
			} `json:"rebalancing_histories"`
		} `json:"list"`
		MaxPage flexInt64 `json:"maxPage"`
	}
	if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/cubes/rebalancing/history.json?"+q.Encode(), nil, false, &resp); err != nil {
		return nil, "", err
	}
	cubeName := t.cachedCubeName(sym)
	if cubeName == "" {
		if ent, gerr := t.GetCube(ctx, sym); gerr == nil {
			if n := strings.TrimSpace(ent.Name); n != "" && !strings.EqualFold(n, sym) {
				cubeName = n
			}
		}
	}
	authorName := sym
	title := "[调仓] " + sym
	if cubeName != "" {
		authorName = cubeName
		title = fmt.Sprintf("[调仓] %s(%s)", cubeName, sym)
	}
	remoteURL := fmt.Sprintf("%s/P/%s", t.webBaseURL, sym)

	out := make([]domain.Publication, 0, len(resp.List))
	for _, rec := range resp.List {
		if !strings.EqualFold(strings.TrimSpace(rec.Status), "success") {
			continue
		}
		rbID := strings.Trim(strings.TrimSpace(string(rec.ID)), `"`)
		if rbID == "" || rbID == "null" {
			continue
		}
		var lines []string
		itemsSlice := make([]any, 0, len(rec.RebalancingHistories))
		for _, h := range rec.RebalancingHistories {
			var prevW, newW float64
			if h.PrevWeightAdjusted != nil {
				prevW = *h.PrevWeightAdjusted
			} else if h.PrevWeight != nil {
				prevW = *h.PrevWeight
			}
			if h.TargetWeight != nil {
				newW = *h.TargetWeight
			} else if h.Weight != nil {
				newW = *h.Weight
			}
			arrow := "→"
			if newW > prevW {
				arrow = "↑"
			} else if newW < prevW {
				arrow = "↓"
			}
			stockSym := strings.ToUpper(strings.TrimSpace(h.StockSymbol))
			stockName := defaultStr(strings.TrimSpace(h.StockName), stockSym)
			line := fmt.Sprintf("- %s(%s): %.2f%% %s %.2f%%", stockName, stockSym, prevW, arrow, newW)
			if h.Price > 0 {
				line += fmt.Sprintf("（参考价 %.2f）", h.Price)
			}
			lines = append(lines, line)
			itemsSlice = append(itemsSlice, map[string]any{
				"stock_symbol":  stockSym,
				"stock_name":    stockName,
				"prev_weight":   prevW,
				"target_weight": newW,
				"price":         h.Price,
			})
		}
		extras := domain.Extras{
			"xueqiu.symbol":             sym,
			"xueqiu.cube_symbol":        sym,
			"xueqiu.rebalancing_id":     rbID,
			"xueqiu.rebalancing_status": "success",
			"xueqiu.rebalancing_items":  itemsSlice,
		}
		if cubeName != "" {
			extras["xueqiu.cube_name"] = cubeName
			extras["xueqiu.symbol_name"] = cubeName
		}
		cashPtr := rec.CashValue
		if cashPtr == nil {
			cashPtr = rec.Cash
		}
		if cashPtr != nil {
			extras["xueqiu.cash_value"] = *cashPtr
			lines = append(lines, fmt.Sprintf("现金仓位: %.2f%%", *cashPtr))
		}
		if cmt := strings.TrimSpace(rec.Comment); cmt != "" {
			lines = append(lines, "备注: "+cmt)
		}
		ts := timeFromMillis(int64(rec.UpdatedAt))
		if ts.IsZero() {
			ts = timeFromMillis(int64(rec.CreatedAt))
		}
		out = append(out, domain.Publication{
			Subject:       domain.PublicationSubject(rbID, ""),
			PublicationID: rbID,
			RemoteID:      rbID,
			Platform:      Platform,
			Kind:          domain.ContentKindPost,
			Status:        domain.PublishStatusPublished,
			AuthorID:      sym,
			AuthorHandle:  sym,
			AuthorName:    authorName,
			Title:         title,
			Body:          strings.Join(lines, "\n"),
			Tags:          []string{"xueqiu", "cube", "rebalancing", sym},
			RemoteURL:     remoteURL,
			PublishedAt:   ts,
			UpdatedAt:     ts,
			Extras:        extras,
		})
	}
	next := ""
	if len(resp.List) > 0 && page < int(resp.MaxPage) {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

func (t *HTTPTransport) SearchCubes(ctx context.Context, query string, page, size int32) ([]domain.Entity, string, error) {
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	q := url.Values{
		"q":     {strings.TrimSpace(query)},
		"page":  {strconv.Itoa(int(page))},
		"count": {strconv.Itoa(int(size))},
	}
	var resp struct {
		List    []xqCube  `json:"list"`
		Cubes   []xqCube  `json:"cubes"`
		MaxPage flexInt64 `json:"maxPage"`
	}
	if err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/cubes/search.json?"+q.Encode(), nil, false, &resp); err != nil {
		return nil, "", err
	}
	items := resp.List
	if len(items) == 0 {
		items = resp.Cubes
	}
	now := t.now().UTC()
	out := make([]domain.Entity, 0, len(items))
	for _, c := range items {
		sym := c.sym()
		if sym == "" {
			continue
		}
		if name := c.displayName(); name != "" {
			t.cacheCubeName(sym, name)
		}
		out = append(out, c.toEntity(sym, now))
	}
	next := ""
	if len(out) > 0 && int(page) < int(resp.MaxPage) {
		next = strconv.Itoa(int(page + 1))
	}
	return out, next, nil
}

func (t *HTTPTransport) GetStock(ctx context.Context, symbol string) (domain.Entity, error) {
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	if sym == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "stock symbol is required")
	}
	if isCubeSymbol(sym) {
		return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "cube symbol must be resolved via GetCube")
	}
	now := t.now().UTC()
	qV5 := url.Values{"symbol": {sym}}
	var rawV5 json.RawMessage
	v5Err := t.doJSON(ctx, http.MethodGet, t.stockBaseURL+"/v5/stock/quote.json?"+qV5.Encode(), nil, false, &rawV5)
	if v5Err == nil {
		if sq, ok := decodeStockQuote(rawV5, sym); ok {
			ent := sq.toEntity(sym, now)
			if name := sq.displayName(); name != "" {
				t.cacheStockName(sym, name)
			}
			return ent, nil
		}
	} else if errors.Is(v5Err, domain.ErrAuthRequired) || errors.Is(v5Err, domain.ErrRateLimited) {
		return domain.Entity{}, v5Err
	}

	qV4 := url.Values{"code": {sym}}
	var rawV4 json.RawMessage
	v4Err := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/v4/stock/quote.json?"+qV4.Encode(), nil, false, &rawV4)
	if v4Err == nil {
		if sq, ok := decodeStockQuote(rawV4, sym); ok {
			ent := sq.toEntity(sym, now)
			if name := sq.displayName(); name != "" {
				t.cacheStockName(sym, name)
			}
			return ent, nil
		}
	} else if errors.Is(v4Err, domain.ErrAuthRequired) || errors.Is(v4Err, domain.ErrRateLimited) {
		return domain.Entity{}, v4Err
	}

	if ents, _, serr := t.SearchStocks(ctx, sym, 1, 5); serr == nil {
		for _, ent := range ents {
			if strings.EqualFold(ent.Subject.ID, sym) {
				if ent.Name != "" && !strings.EqualFold(ent.Name, sym) {
					t.cacheStockName(sym, ent.Name)
				}
				return ent, nil
			}
		}
	} else if errors.Is(serr, domain.ErrAuthRequired) || errors.Is(serr, domain.ErrRateLimited) {
		return domain.Entity{}, serr
	}

	if v5Err != nil {
		return domain.Entity{}, v5Err
	}
	if v4Err != nil {
		return domain.Entity{}, v4Err
	}
	return domain.Entity{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("xueqiu stock %q not found", sym))
}

func (t *HTTPTransport) SearchStocks(ctx context.Context, query string, _ int32, size int32) ([]domain.Entity, string, error) {
	trimmedQ := strings.TrimSpace(query)
	if trimmedQ == "" {
		return nil, "", nil
	}
	if size <= 0 {
		size = 20
	}
	q := url.Values{
		"code": {trimmedQ},
		"size": {strconv.Itoa(int(size))},
	}
	var searchResp struct {
		Stocks []xqStockQuote `json:"stocks"`
		Data   []xqStockQuote `json:"data"`
		List   []xqStockQuote `json:"list"`
	}
	primaryErr := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/stock/search.json?"+q.Encode(), nil, false, &searchResp)
	items := searchResp.Stocks
	if len(items) == 0 {
		items = searchResp.Data
	}
	if len(items) == 0 {
		items = searchResp.List
	}
	if (primaryErr != nil && !errors.Is(primaryErr, domain.ErrAuthRequired) && !errors.Is(primaryErr, domain.ErrRateLimited)) || (primaryErr == nil && len(items) == 0) {
		sugQ := url.Values{
			"q":     {trimmedQ},
			"count": {strconv.Itoa(int(size))},
		}
		var sugResp struct {
			Data []struct {
				Code   string `json:"code"`
				Symbol string `json:"symbol"`
				Name   string `json:"name"`
				Query  string `json:"query"`
			} `json:"data"`
		}
		sugErr := t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/query/v1/suggest_stock.json?"+sugQ.Encode(), nil, false, &sugResp)
		if sugErr == nil && len(sugResp.Data) > 0 {
			primaryErr = nil
			for _, it := range sugResp.Data {
				items = append(items, xqStockQuote{
					Code:   it.Code,
					Symbol: it.Symbol,
					Name:   defaultStr(it.Name, it.Query),
				})
			}
		} else if primaryErr == nil && (errors.Is(sugErr, domain.ErrAuthRequired) || errors.Is(sugErr, domain.ErrRateLimited)) {
			primaryErr = sugErr
		}
	}
	if len(items) == 0 && primaryErr != nil {
		return nil, "", primaryErr
	}

	now := t.now().UTC()
	out := make([]domain.Entity, 0, len(items))
	for _, sq := range items {
		sym := sq.sym()
		if sym == "" {
			continue
		}
		rawName := sq.displayName()
		if isCubeSymbol(sym) {
			if rawName != "" {
				t.cacheCubeName(sym, rawName)
			}
			ent := sq.toEntity(sym, now)
			ent.Extras["xueqiu.is_cube"] = true
			if rawName != "" && !strings.EqualFold(rawName, sym) {
				ent.Extras["xueqiu.cube_name"] = rawName
			}
			out = append(out, ent)
			continue
		}
		if rawName != "" {
			t.cacheStockName(sym, rawName)
		}
		out = append(out, sq.toEntity(sym, now))
	}
	return out, "", nil
}

func (t *HTTPTransport) ListFollowedSymbols(ctx context.Context, query string) ([]domain.Entity, error) {
	if !t.HasLoginSession() {
		return nil, domain.WrapError(domain.ErrAuthRequired, "xueqiu followed symbols require login")
	}
	uid, err := t.resolveSelfUserID(ctx)
	if err != nil {
		return nil, err
	}
	now := t.now().UTC()
	seen := make(map[string]int)
	var cubes, stocks []domain.Entity
	addEntity := func(ent domain.Entity, isCube bool) {
		key := strings.ToUpper(strings.TrimSpace(ent.Subject.ID))
		if key == "" {
			return
		}
		if idx, exists := seen[key]; exists {
			if isCube && idx < len(cubes) && cubes[idx].Extras["xueqiu.is_cube"] != true {
				cubes[idx] = ent
			}
			return
		}
		if isCube {
			seen[key] = len(cubes)
			cubes = append(cubes, ent)
		} else {
			seen[key] = len(cubes) + len(stocks) + 1000000
			stocks = append(stocks, ent)
		}
	}

	var cubeErr, stockErr error
	var cubeResp struct {
		List  []xqCube `json:"list"`
		Cubes []xqCube `json:"cubes"`
	}
	cubeQ := url.Values{"uid": {uid}, "count": {"50"}}
	cubeErr = t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/cubes/list/v2.json?"+cubeQ.Encode(), nil, true, &cubeResp)
	if errors.Is(cubeErr, domain.ErrNotFound) {
		cubeErr = t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/cubes/list.json?"+cubeQ.Encode(), nil, true, &cubeResp)
	}
	if cubeErr == nil {
		items := cubeResp.List
		if len(items) == 0 {
			items = cubeResp.Cubes
		}
		for _, c := range items {
			sym := c.sym()
			if sym == "" {
				continue
			}
			if name := c.displayName(); name != "" {
				t.cacheCubeName(sym, name)
			}
			addEntity(c.toEntity(sym, now), true)
		}
	}

	var stockResp struct {
		Stocks []struct {
			Code      string `json:"code"`
			Symbol    string `json:"symbol"`
			StockName string `json:"stockName"`
			Name      string `json:"name"`
		} `json:"stocks"`
	}
	stockQ := url.Values{"size": {"200"}, "pid": {"-1"}, "tuid": {uid}}
	stockErr = t.doJSON(ctx, http.MethodGet, t.apiBaseURL+"/stock/portfolio/stocks.json?"+stockQ.Encode(), nil, true, &stockResp)
	if stockErr == nil {
		for _, s := range stockResp.Stocks {
			sym := strings.ToUpper(strings.TrimSpace(defaultStr(s.Code, s.Symbol)))
			if sym == "" {
				continue
			}
			name := defaultStr(strings.TrimSpace(defaultStr(s.StockName, s.Name)), sym)
			if isCubeSymbol(sym) {
				extras := domain.Extras{
					"xueqiu.is_cube": true,
					"xueqiu.symbol":  sym,
				}
				if name != sym {
					t.cacheCubeName(sym, name)
					extras["xueqiu.cube_name"] = name
					extras["xueqiu.symbol_name"] = name
				}
				addEntity(domain.Entity{
					Subject:   domain.SymbolSubject(sym),
					Platform:  Platform,
					Handle:    sym,
					Name:      name,
					Symbol:    inferSymbolFacet(sym),
					UpdatedAt: now,
					Extras:    extras,
				}, true)
			} else {
				extras := domain.Extras{
					"xueqiu.symbol": sym,
				}
				if name != sym {
					t.cacheStockName(sym, name)
					extras["xueqiu.symbol_name"] = name
				}
				addEntity(domain.Entity{
					Subject:   domain.SymbolSubject(sym),
					Platform:  Platform,
					Handle:    sym,
					Name:      name,
					Symbol:    inferSymbolFacet(sym),
					UpdatedAt: now,
					Extras:    extras,
				}, false)
			}
		}
	}

	if cubeErr != nil && stockErr != nil {
		if errors.Is(cubeErr, domain.ErrAuthRequired) || errors.Is(cubeErr, domain.ErrRateLimited) {
			return nil, cubeErr
		}
		if errors.Is(stockErr, domain.ErrAuthRequired) || errors.Is(stockErr, domain.ErrRateLimited) {
			return nil, stockErr
		}
		if !errors.Is(cubeErr, domain.ErrNotFound) {
			return nil, cubeErr
		}
		return nil, stockErr
	}

	merged := make([]domain.Entity, 0, len(cubes)+len(stocks))
	needle := strings.ToLower(strings.TrimSpace(query))
	for _, ent := range append(cubes, stocks...) {
		if needle != "" && !strings.Contains(strings.ToLower(ent.Subject.ID+" "+ent.Name), needle) {
			continue
		}
		merged = append(merged, ent)
	}
	return merged, nil
}
