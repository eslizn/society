package weibopersonal

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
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
)

// HTTPTransport executes Sina SSO QR login, Weibo PC Web AJAX, and WebIM HTTP calls.
type HTTPTransport struct {
	client        *http.Client
	now           func() time.Time
	apiBaseURL    string
	ssoBaseURL    string
	imBaseURL     string
	uploadBaseURL string
	userAgent     string

	mu        sync.Mutex
	cookie    string
	uid       string
	xsrfToken string
}

// NewHTTPTransport builds an HTTPTransport backed by client (or providerkit.NewHTTPClient if nil).
func NewHTTPTransport(cfg Config, client *http.Client, now func() time.Time) *HTTPTransport {
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	cloned := *client
	baseRedirect := client.CheckRedirect
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return domain.WrapError(domain.ErrUpstreamTemporary, "too many redirects")
		}
		if isVisitorRedirect(req.URL.String()) {
			return domain.WrapError(domain.ErrAuthRequired, "Weibo redirected to visitor/login page",
				domain.WithRemediation("sign in via Weibo QR login or provide a fresh logged-in browser Cookie (SUB, SUBP, XSRF-TOKEN)"))
		}
		if baseRedirect != nil {
			return baseRedirect(req, via)
		}
		return nil
	}
	if now == nil {
		now = time.Now
	}
	xsrf := cfg.XSRFToken
	if xsrf == "" {
		xsrf = extractCookieValue(cfg.Cookie, "XSRF-TOKEN")
	}
	return &HTTPTransport{
		client:        &cloned,
		now:           now,
		apiBaseURL:    strings.TrimRight(defaultStr(cfg.APIBaseURL, defaultAPIBaseURL), "/"),
		ssoBaseURL:    strings.TrimRight(defaultStr(cfg.SSOBaseURL, defaultSSOBaseURL), "/"),
		imBaseURL:     strings.TrimRight(defaultStr(cfg.IMBaseURL, defaultIMBaseURL), "/"),
		uploadBaseURL: strings.TrimRight(defaultStr(cfg.UploadBaseURL, defaultUploadBaseURL), "/"),
		userAgent:     defaultStr(cfg.UserAgent, defaultUserAgent),
		cookie:        strings.TrimSpace(cfg.Cookie),
		uid:           strings.TrimSpace(cfg.UID),
		xsrfToken:     strings.TrimSpace(xsrf),
	}
}

func (t *HTTPTransport) HasLoginSession() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return hasLoginCookie(t.cookie)
}

func (t *HTTPTransport) SelfUID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.uid
}

func (t *HTTPTransport) SessionSnapshot() SessionSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return SessionSnapshot{
		Cookie:    t.cookie,
		UID:       t.uid,
		XSRFToken: t.xsrfToken,
	}
}

func (t *HTTPTransport) SetSession(cookie, uid, xsrf string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cookie = strings.TrimSpace(cookie)
	if trimmedUID := strings.TrimSpace(uid); trimmedUID != "" {
		t.uid = trimmedUID
	}
	if trimmedXSRF := strings.TrimSpace(xsrf); trimmedXSRF != "" {
		t.xsrfToken = trimmedXSRF
	} else {
		t.xsrfToken = extractCookieValue(t.cookie, "XSRF-TOKEN")
	}
}

func (t *HTTPTransport) ClearSession() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cookie = ""
	t.uid = ""
	t.xsrfToken = ""
}

func (t *HTTPTransport) mergeResponseCookies(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	cookies := resp.Cookies()
	if len(cookies) == 0 {
		return false
	}
	updates := make(map[string]string, len(cookies))
	for _, c := range cookies {
		name := strings.TrimSpace(c.Name)
		val := strings.TrimSpace(c.Value)
		if name == "" || c.MaxAge < 0 {
			continue
		}
		if val == "" {
			continue
		}
		updates[name] = val
	}
	if len(updates) == 0 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	merged := mergeCookieHeader(t.cookie, updates)
	changed := merged != t.cookie
	t.cookie = merged
	if xsrf := updates["XSRF-TOKEN"]; xsrf != "" && xsrf != t.xsrfToken {
		t.xsrfToken = xsrf
		changed = true
	}
	return changed
}

func (t *HTTPTransport) doRaw(ctx context.Context, method, fullURL, referer, origin, contentType string, body io.Reader, attachAuth, includeXSRF bool) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, fullURL, body)
	if err != nil {
		return nil, nil, providerkit.MapTransportError(err)
	}
	req.Header.Set("User-Agent", t.userAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if attachAuth {
		t.mu.Lock()
		ck := t.cookie
		xsrf := t.xsrfToken
		t.mu.Unlock()
		if ck != "" {
			req.Header.Set("Cookie", ck)
		}
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		if includeXSRF && xsrf != "" {
			req.Header.Set("X-XSRF-TOKEN", xsrf)
		}
	}
	resp, err := t.client.Do(req)
	if err != nil {
		if _, ok := domain.AsDomainError(err); ok {
			return nil, nil, err
		}
		return nil, nil, providerkit.MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, readErr := providerkit.ReadBounded(resp.Body, maxResponseBytes)
	if readErr != nil {
		return resp, nil, readErr
	}
	return resp, data, nil
}

func (t *HTTPTransport) doAjaxJSON(ctx context.Context, method, path string, query url.Values, form url.Values, includeXSRF bool, out any) error {
	fullURL := t.apiBaseURL + path
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}
	var body io.Reader
	ct := ""
	if form != nil {
		body = strings.NewReader(form.Encode())
		ct = "application/x-www-form-urlencoded; charset=UTF-8"
	}
	resp, data, err := t.doRaw(ctx, method, fullURL, t.apiBaseURL+"/", t.apiBaseURL, ct, body, true, includeXSRF)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errCode, errMsg := extractWeiboAPIError(data)
		return mapWeiboHTTPError(resp.StatusCode, errCode, errMsg, resp.Header, t.now().UTC())
	}
	if isVisitorBody(data) {
		return domain.WrapError(domain.ErrAuthRequired, "Weibo returned visitor challenge page",
			domain.WithRemediation("re-authenticate via Weibo QR login or provide a fresh logged-in browser Cookie (SUB, SUBP, XSRF-TOKEN)"))
	}
	if errCode, errMsg, failed := checkWeiboAPIError(data); failed {
		return mapWeiboHTTPError(resp.StatusCode, errCode, errMsg, resp.Header, t.now().UTC())
	}
	t.mergeResponseCookies(resp)
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode Weibo JSON response",
				domain.WithDetail("path", path))
		}
	}
	return nil
}

func (t *HTTPTransport) doIMJSON(ctx context.Context, method, path string, query url.Values, form url.Values, out any) error {
	fullURL := t.imBaseURL + path
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}
	var body io.Reader
	ct := ""
	if form != nil {
		body = strings.NewReader(form.Encode())
		ct = "application/x-www-form-urlencoded; charset=UTF-8"
	}
	resp, data, err := t.doRaw(ctx, method, fullURL, t.imBaseURL+"/chat", t.imBaseURL, ct, body, true, true)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errCode, errMsg := extractWeiboAPIError(data)
		return mapWeiboHTTPError(resp.StatusCode, errCode, errMsg, resp.Header, t.now().UTC())
	}
	if isVisitorBody(data) {
		return domain.WrapError(domain.ErrAuthRequired, "Weibo WebIM returned visitor challenge page",
			domain.WithRemediation("re-authenticate via Weibo QR login or provide a fresh logged-in browser Cookie (SUB, SUBP, XSRF-TOKEN)"))
	}
	if errCode, errMsg, failed := checkWeiboAPIError(data); failed {
		return mapWeiboHTTPError(resp.StatusCode, errCode, errMsg, resp.Header, t.now().UTC())
	}
	t.mergeResponseCookies(resp)
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode Weibo WebIM JSON response",
				domain.WithDetail("path", path))
		}
	}
	return nil
}

func isVisitorBody(data []byte) bool {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] == '{' || trimmed[0] == '[' {
		return false
	}
	lower := strings.ToLower(string(trimmed))
	return strings.Contains(lower, "sina visitor system") || strings.Contains(lower, "passport.weibo.com/visitor")
}

func checkWeiboAPIError(data []byte) (string, string, bool) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", "", false
	}
	var env struct {
		OK        *int   `json:"ok"`
		ErrorCode any    `json:"error_code"`
		Errno     any    `json:"errno"`
		Error     string `json:"error"`
		Msg       string `json:"msg"`
		Message   string `json:"message"`
		Code      any    `json:"code"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return "", "", false
	}
	code := firstNonEmpty(flexID(env.ErrorCode), flexID(env.Errno))
	msg := firstNonEmpty(env.Error, env.Msg, env.Message)
	if env.OK != nil && *env.OK == 0 {
		return code, defaultStr(msg, "weibo API returned ok=0"), true
	}
	if env.OK != nil && *env.OK == -100 {
		return "-100", defaultStr(msg, "weibo login required"), true
	}
	if code != "" && code != "0" && code != "100000" && code != "20000000" {
		if env.OK == nil || *env.OK != 1 {
			return code, msg, true
		}
	}
	if cs := flexID(env.Code); cs != "" && cs != "0" && cs != "100000" && cs != "200" && cs != "20000000" {
		if env.OK == nil {
			return cs, msg, true
		}
	}
	return "", "", false
}

func extractWeiboAPIError(data []byte) (string, string) {
	code, msg, ok := checkWeiboAPIError(data)
	if ok {
		return code, msg
	}
	return "", ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

// -----------------------------------------------------------------------------
// Auth: Sina SSO QR Code Login & Rolling Session Keepalive
// -----------------------------------------------------------------------------

func (t *HTTPTransport) GetQRCode(ctx context.Context) (QRSession, error) {
	cb := "STK_" + strconv.FormatInt(t.now().UnixMilli(), 10)
	q := url.Values{}
	q.Set("entry", "miniblog")
	q.Set("size", "180")
	q.Set("callback", cb)
	fullURL := t.ssoBaseURL + "/sso/qrcode/image?" + q.Encode()

	resp, data, err := t.doRaw(ctx, http.MethodGet, fullURL, t.apiBaseURL+"/", "", "", nil, false, false)
	if err != nil {
		return QRSession{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QRSession{}, mapWeiboHTTPError(resp.StatusCode, "", "failed to fetch Weibo QR code", resp.Header, t.now().UTC())
	}
	var parsed struct {
		RetCode int64  `json:"retcode"`
		Msg     string `json:"msg"`
		Data    struct {
			QRID  string `json:"qrid"`
			Image string `json:"image"`
		} `json:"data"`
	}
	if err := json.Unmarshal(parseJSONP(data), &parsed); err != nil {
		return QRSession{}, domain.WrapError(domain.ErrUpstreamTemporary, "invalid Weibo SSO QR image response")
	}
	if parsed.RetCode != 20000000 || strings.TrimSpace(parsed.Data.QRID) == "" {
		return QRSession{}, mapWeiboHTTPError(resp.StatusCode, strconv.FormatInt(parsed.RetCode, 10), parsed.Msg, resp.Header, t.now().UTC())
	}
	imgURL := strings.TrimSpace(parsed.Data.Image)
	if strings.HasPrefix(imgURL, "//") {
		imgURL = "https:" + imgURL
	}
	scanURL := extractQRScanURL(imgURL)
	if scanURL == "" {
		scanURL = imgURL
	}

	var pngBytes []byte
	if isValidHTTPURL(imgURL) {
		if _, imgData, dlErr := t.doRaw(ctx, http.MethodGet, imgURL, t.apiBaseURL+"/", "", "", nil, false, false); dlErr == nil && isPNGBytes(imgData) {
			pngBytes = imgData
		}
	}
	if !isPNGBytes(pngBytes) {
		if encoded, encErr := providerkit.EncodeQRPNG(scanURL, 256); encErr == nil {
			pngBytes = encoded
		}
	}
	return QRSession{
		QRID:      strings.TrimSpace(parsed.Data.QRID),
		ImageURL:  imgURL,
		ScanURL:   scanURL,
		PNGBytes:  pngBytes,
		ExpiresAt: t.now().UTC().Add(3 * time.Minute),
	}, nil
}

func (t *HTTPTransport) CheckQRCode(ctx context.Context, qrid string) (QRCheckResult, error) {
	qrid = strings.TrimSpace(qrid)
	if qrid == "" {
		return QRCheckResult{}, domain.WrapError(domain.ErrInvalidArgument, "qrid is required")
	}
	cb := "STK_" + strconv.FormatInt(t.now().UnixMilli(), 10)
	q := url.Values{}
	q.Set("entry", "sso")
	q.Set("qrid", qrid)
	q.Set("callback", cb)
	fullURL := t.ssoBaseURL + "/sso/qrcode/check?" + q.Encode()

	resp, data, err := t.doRaw(ctx, http.MethodGet, fullURL, t.apiBaseURL+"/", "", "", nil, false, false)
	if err != nil {
		return QRCheckResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QRCheckResult{}, mapWeiboHTTPError(resp.StatusCode, "", "failed to poll Weibo QR status", resp.Header, t.now().UTC())
	}
	var parsed struct {
		RetCode int64  `json:"retcode"`
		Msg     string `json:"msg"`
		Data    struct {
			Alt string `json:"alt"`
		} `json:"data"`
	}
	if err := json.Unmarshal(parseJSONP(data), &parsed); err != nil {
		return QRCheckResult{}, domain.WrapError(domain.ErrUpstreamTemporary, "invalid Weibo SSO QR check response")
	}
	switch parsed.RetCode {
	case 50114001:
		return QRCheckResult{Status: "pending", StatusDesc: parsed.Msg}, nil
	case 50114002:
		return QRCheckResult{Status: "scanned", StatusDesc: parsed.Msg}, nil
	case 50114004, 50114015:
		return QRCheckResult{Status: "expired", StatusDesc: parsed.Msg}, nil
	case 20000000:
		alt := strings.TrimSpace(parsed.Data.Alt)
		if alt == "" {
			return QRCheckResult{}, domain.WrapError(domain.ErrAuthRequired, "Weibo QR confirmed without alt ticket")
		}
		return t.exchangeSSOAlt(ctx, alt)
	default:
		return QRCheckResult{}, mapWeiboHTTPError(resp.StatusCode, strconv.FormatInt(parsed.RetCode, 10), parsed.Msg, resp.Header, t.now().UTC())
	}
}

func (t *HTTPTransport) exchangeSSOAlt(ctx context.Context, alt string) (QRCheckResult, error) {
	cb := "STK_" + strconv.FormatInt(t.now().UnixMilli(), 10)
	q := url.Values{}
	q.Set("entry", "miniblog")
	q.Set("returntype", "TEXT")
	q.Set("crossdomain", "1")
	q.Set("cdult", "3")
	q.Set("domain", "weibo.com")
	q.Set("alt", alt)
	q.Set("savestate", "30")
	q.Set("callback", cb)
	fullURL := t.ssoBaseURL + "/sso/login.php?" + q.Encode()

	resp, data, err := t.doRaw(ctx, http.MethodGet, fullURL, t.apiBaseURL+"/", "", "", nil, false, false)
	if err != nil {
		return QRCheckResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QRCheckResult{}, mapWeiboHTTPError(resp.StatusCode, "", "Weibo SSO login exchange failed", resp.Header, t.now().UTC())
	}

	cookieMap := make(map[string]string)
	collect := func(r *http.Response) {
		if r == nil {
			return
		}
		for _, c := range r.Cookies() {
			if c.MaxAge >= 0 && strings.TrimSpace(c.Name) != "" && strings.TrimSpace(c.Value) != "" {
				cookieMap[strings.TrimSpace(c.Name)] = strings.TrimSpace(c.Value)
			}
		}
	}
	collect(resp)

	var loginResp struct {
		RetCode            any      `json:"retcode"`
		Reason             string   `json:"reason"`
		UID                any      `json:"uid"`
		Nick               string   `json:"nick"`
		CrossDomainURLList []string `json:"crossDomainUrlList"`
	}
	if err := json.Unmarshal(parseJSONP(data), &loginResp); err != nil {
		return QRCheckResult{}, domain.WrapError(domain.ErrUpstreamTemporary, "invalid Weibo SSO login response")
	}
	if rc := flexID(loginResp.RetCode); rc != "" && rc != "0" && rc != "20000000" {
		return QRCheckResult{}, mapWeiboHTTPError(resp.StatusCode, rc, loginResp.Reason, resp.Header, t.now().UTC())
	}

	for _, cdURL := range loginResp.CrossDomainURLList {
		u := strings.TrimSpace(cdURL)
		if u == "" || !isValidHTTPURL(u) {
			continue
		}
		if r, _, cerr := t.doRaw(ctx, http.MethodGet, u, t.apiBaseURL+"/", "", "", nil, false, false); cerr == nil {
			collect(r)
		}
	}

	merged := mergeCookieHeader("", cookieMap)
	uid := flexID(loginResp.UID)
	xsrf := cookieMap["XSRF-TOKEN"]
	t.SetSession(merged, uid, xsrf)

	// Touch home page once to capture/refresh XSRF-TOKEN cookie if SSO didn't return it directly.
	if xsrf == "" {
		if homeResp, homeBody, herr := t.doRaw(ctx, http.MethodGet, t.apiBaseURL+"/", t.apiBaseURL+"/", "", "", nil, true, false); herr == nil && homeResp.StatusCode >= 200 && homeResp.StatusCode < 300 && !isVisitorBody(homeBody) {
			t.mergeResponseCookies(homeResp)
		}
	}
	snap := t.SessionSnapshot()
	if !hasLoginCookie(snap.Cookie) {
		return QRCheckResult{}, domain.WrapError(domain.ErrAuthRequired, "Weibo SSO exchange completed without SUB session cookie",
			domain.WithRemediation("retry QR login or import a logged-in browser Cookie header (SUB, SUBP, XSRF-TOKEN)"))
	}
	return QRCheckResult{
		Status:     "confirmed",
		StatusDesc: "Weibo QR login completed",
		UID:        snap.UID,
		Nick:       strings.TrimSpace(loginResp.Nick),
		Cookie:     snap.Cookie,
		XSRFToken:  snap.XSRFToken,
	}, nil
}

func (t *HTTPTransport) CheckSession(ctx context.Context) (WebUser, bool, error) {
	if !t.HasLoginSession() {
		return WebUser{}, false, domain.WrapError(domain.ErrAuthRequired, "weibo session cookie (SUB) is missing")
	}
	uid := t.SelfUID()
	q := url.Values{}
	if uid != "" {
		q.Set("uid", uid)
	}
	var resp struct {
		OK   int `json:"ok"`
		Data struct {
			User weiboUserDTO `json:"user"`
		} `json:"data"`
	}
	err := t.doAjaxJSON(ctx, http.MethodGet, "/ajax/profile/info", q, nil, false, &resp)
	if err != nil {
		return WebUser{}, false, err
	}
	u := resp.Data.User.toWebUser()
	if u.UID == "" {
		if uid != "" {
			u.UID = uid
		}
	} else if t.SelfUID() == "" {
		t.mu.Lock()
		t.uid = u.UID
		t.mu.Unlock()
	}
	if u.UID == "" && u.ScreenName == "" {
		return WebUser{}, false, domain.WrapError(domain.ErrAuthRequired, "weibo profile info returned empty user")
	}
	return u, true, nil
}

func (t *HTTPTransport) Keepalive(ctx context.Context) (SessionSnapshot, bool, error) {
	if !t.HasLoginSession() {
		return SessionSnapshot{}, false, domain.WrapError(domain.ErrAuthRequired, "weibo session cookie (SUB) is missing")
	}
	before := t.SessionSnapshot()
	q := url.Values{}
	if before.UID != "" {
		q.Set("uid", before.UID)
	}
	resp, data, err := t.doRaw(ctx, http.MethodGet, t.apiBaseURL+"/ajax/profile/info?"+q.Encode(), t.apiBaseURL+"/", t.apiBaseURL, "", nil, true, false)
	if err != nil {
		return before, false, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errCode, errMsg := extractWeiboAPIError(data)
		return before, false, mapWeiboHTTPError(resp.StatusCode, errCode, errMsg, resp.Header, t.now().UTC())
	}
	if isVisitorBody(data) {
		return before, false, domain.WrapError(domain.ErrAuthRequired, "Weibo keepalive hit visitor challenge")
	}
	if errCode, errMsg, failed := checkWeiboAPIError(data); failed {
		return before, false, mapWeiboHTTPError(resp.StatusCode, errCode, errMsg, resp.Header, t.now().UTC())
	}
	changed := t.mergeResponseCookies(resp)
	after := t.SessionSnapshot()
	return after, changed || after != before, nil
}

// -----------------------------------------------------------------------------
// DTOs & Converters
// -----------------------------------------------------------------------------

type weiboUserDTO struct {
	ID              any    `json:"id"`
	IDStr           string `json:"idstr"`
	ScreenName      string `json:"screen_name"`
	ProfileImageURL string `json:"profile_image_url"`
	AvatarLarge     string `json:"avatar_large"`
	AvatarHD        string `json:"avatar_hd"`
	Description     string `json:"description"`
	Verified        bool   `json:"verified"`
	FollowersCount  int64  `json:"followers_count"`
	FriendsCount    int64  `json:"friends_count"`
	StatusesCount   int64  `json:"statuses_count"`
	Following       bool   `json:"following"`
	FollowMe        bool   `json:"follow_me"`
	Type            int    `json:"type"`
}

func (u weiboUserDTO) toWebUser() WebUser {
	id := firstNonEmpty(u.IDStr, flexID(u.ID))
	avatar := firstNonEmpty(u.AvatarHD, u.AvatarLarge, u.ProfileImageURL)
	return WebUser{
		UID:            id,
		ScreenName:     strings.TrimSpace(u.ScreenName),
		AvatarURL:      avatar,
		Bio:            strings.TrimSpace(u.Description),
		Verified:       u.Verified,
		FollowersCount: u.FollowersCount,
		FriendsCount:   u.FriendsCount,
		StatusesCount:  u.StatusesCount,
		Following:      u.Following,
		FollowMe:       u.FollowMe,
	}
}

type weiboStatusDTO struct {
	ID            any      `json:"id"`
	IDStr         string   `json:"idstr"`
	MID           any      `json:"mid"`
	MblogID       string   `json:"mblogid"`
	CreatedAt     string   `json:"created_at"`
	TextRaw       string   `json:"text_raw"`
	Text          string   `json:"text"`
	IsLongText    bool     `json:"isLongText"`
	RepostsCount  int64    `json:"reposts_count"`
	CommentsCount int64    `json:"comments_count"`
	AttitudesCnt  int64    `json:"attitudes_count"`
	Liked         bool     `json:"liked"`
	Favorited     bool     `json:"favorited"`
	PicIDs        []string `json:"pic_ids"`
	PicInfos      map[string]struct {
		Largest struct {
			URL string `json:"url"`
		} `json:"largest"`
		Large struct {
			URL string `json:"url"`
		} `json:"large"`
		Original struct {
			URL string `json:"url"`
		} `json:"original"`
		Bmiddle struct {
			URL string `json:"url"`
		} `json:"bmiddle"`
	} `json:"pic_infos"`
	User weiboUserDTO `json:"user"`
}

func (s weiboStatusDTO) toWebPost(apiBase string) WebPost {
	id := firstNonEmpty(s.IDStr, flexID(s.ID), flexID(s.MID))
	mid := firstNonEmpty(flexID(s.MID), id)
	text := strings.TrimSpace(s.TextRaw)
	if text == "" {
		text = stripHTML(s.Text)
	}
	u := s.User.toWebUser()
	var pics []string
	for _, pid := range s.PicIDs {
		if info, ok := s.PicInfos[pid]; ok {
			if pu := firstNonEmpty(info.Largest.URL, info.Original.URL, info.Large.URL, info.Bmiddle.URL); pu != "" {
				pics = append(pics, pu)
				continue
			}
		}
		if pid != "" {
			pics = append(pics, "https://wx1.sinaimg.cn/large/"+pid+".jpg")
		}
	}
	remoteURL := ""
	if u.UID != "" && s.MblogID != "" {
		remoteURL = fmt.Sprintf("%s/%s/%s", apiBase, u.UID, s.MblogID)
	} else if id != "" {
		remoteURL = fmt.Sprintf("%s/detail/%s", apiBase, id)
	}
	return WebPost{
		ID:            id,
		MID:           mid,
		MblogID:       strings.TrimSpace(s.MblogID),
		AuthorID:      u.UID,
		AuthorName:    u.ScreenName,
		Text:          text,
		IsLongText:    s.IsLongText,
		CreatedAt:     parseWeiboTime(s.CreatedAt),
		RepostsCount:  s.RepostsCount,
		CommentsCount: s.CommentsCount,
		LikesCount:    s.AttitudesCnt,
		Liked:         s.Liked,
		Favorited:     s.Favorited,
		PicURLs:       pics,
		RemoteURL:     remoteURL,
	}
}

// -----------------------------------------------------------------------------
// Entity & Relation
// -----------------------------------------------------------------------------

func (t *HTTPTransport) GetUserProfile(ctx context.Context, uid string) (WebUser, error) {
	q := url.Values{}
	if strings.TrimSpace(uid) != "" {
		q.Set("uid", strings.TrimSpace(uid))
	}
	var resp struct {
		Data struct {
			User weiboUserDTO `json:"user"`
		} `json:"data"`
	}
	if err := t.doAjaxJSON(ctx, http.MethodGet, "/ajax/profile/info", q, nil, false, &resp); err != nil {
		return WebUser{}, err
	}
	u := resp.Data.User.toWebUser()
	if u.UID == "" {
		u.UID = strings.TrimSpace(uid)
	}
	if u.UID == "" && u.ScreenName == "" {
		return WebUser{}, domain.WrapError(domain.ErrNotFound, "weibo user profile not found")
	}
	return u, nil
}

func (t *HTTPTransport) SearchUsers(ctx context.Context, query string) ([]WebUser, error) {
	q := url.Values{}
	q.Set("q", strings.TrimSpace(query))
	var resp struct {
		Data struct {
			Users []weiboUserDTO `json:"users"`
			User  []weiboUserDTO `json:"user"`
		} `json:"data"`
	}
	if err := t.doAjaxJSON(ctx, http.MethodGet, "/ajax/side/search", q, nil, false, &resp); err != nil {
		return nil, err
	}
	raw := resp.Data.Users
	if len(raw) == 0 {
		raw = resp.Data.User
	}
	out := make([]WebUser, 0, len(raw))
	for _, dto := range raw {
		if u := dto.toWebUser(); u.UID != "" {
			out = append(out, u)
		}
	}
	return out, nil
}

func (t *HTTPTransport) ListFriends(ctx context.Context, uid, kind string, page int) ([]WebUser, string, error) {
	if page <= 0 {
		page = 1
	}
	if strings.TrimSpace(uid) == "" {
		uid = t.SelfUID()
	}
	q := url.Values{}
	if uid != "" {
		q.Set("uid", uid)
	}
	q.Set("page", strconv.Itoa(page))
	if kind == "follower" {
		q.Set("relate", "fans")
	}
	var resp struct {
		Users      []weiboUserDTO `json:"users"`
		NextCursor int64          `json:"next_cursor"`
		TotalNum   int64          `json:"total_number"`
	}
	if err := t.doAjaxJSON(ctx, http.MethodGet, "/ajax/friendships/friends", q, nil, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]WebUser, 0, len(resp.Users))
	for _, dto := range resp.Users {
		if u := dto.toWebUser(); u.UID != "" {
			out = append(out, u)
		}
	}
	next := ""
	if resp.NextCursor > 0 && len(out) > 0 {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

func (t *HTTPTransport) FollowUser(ctx context.Context, uid string, follow bool) error {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "user id is required")
	}
	form := url.Values{}
	if follow {
		form.Set("friend_uid", uid)
		return t.doAjaxJSON(ctx, http.MethodPost, "/ajax/friendships/create", nil, form, true, nil)
	}
	form.Set("uid", uid)
	return t.doAjaxJSON(ctx, http.MethodPost, "/ajax/friendships/destory", nil, form, true, nil)
}

// -----------------------------------------------------------------------------
// Content & Comments
// -----------------------------------------------------------------------------

func (t *HTTPTransport) GetPost(ctx context.Context, id string) (WebPost, error) {
	q := url.Values{}
	q.Set("id", strings.TrimSpace(id))
	q.Set("locale", "zh-CN")
	var dto weiboStatusDTO
	if err := t.doAjaxJSON(ctx, http.MethodGet, "/ajax/statuses/show", q, nil, false, &dto); err != nil {
		return WebPost{}, err
	}
	p := dto.toWebPost(t.apiBaseURL)
	if p.ID == "" {
		return WebPost{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("weibo post %q not found", id))
	}
	return p, nil
}

func (t *HTTPTransport) GetLongText(ctx context.Context, mblogID string) (string, error) {
	q := url.Values{}
	q.Set("id", strings.TrimSpace(mblogID))
	var resp struct {
		Data struct {
			LongTextContent string `json:"longTextContent"`
		} `json:"data"`
	}
	if err := t.doAjaxJSON(ctx, http.MethodGet, "/ajax/statuses/longtext", q, nil, false, &resp); err != nil {
		return "", err
	}
	return strings.TrimSpace(resp.Data.LongTextContent), nil
}

func (t *HTTPTransport) ListUserPosts(ctx context.Context, uid string, page int) ([]WebPost, string, error) {
	if page <= 0 {
		page = 1
	}
	if strings.TrimSpace(uid) == "" {
		uid = t.SelfUID()
	}
	q := url.Values{}
	if uid != "" {
		q.Set("uid", uid)
	}
	q.Set("page", strconv.Itoa(page))
	q.Set("feature", "0")
	var resp struct {
		Data struct {
			List  []weiboStatusDTO `json:"list"`
			Since string           `json:"since_id"`
			Total int64            `json:"total"`
		} `json:"data"`
	}
	if err := t.doAjaxJSON(ctx, http.MethodGet, "/ajax/statuses/mymblog", q, nil, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]WebPost, 0, len(resp.Data.List))
	for _, dto := range resp.Data.List {
		out = append(out, dto.toWebPost(t.apiBaseURL))
	}
	next := ""
	if resp.Data.Since != "" && len(out) > 0 {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

func (t *HTTPTransport) ListHomeTimeline(ctx context.Context, maxID string) ([]WebPost, string, error) {
	q := url.Values{}
	q.Set("is_all", "1")
	q.Set("refresh", "2")
	q.Set("extparam", "discover|new_feed")
	if strings.TrimSpace(maxID) != "" {
		q.Set("max_id", strings.TrimSpace(maxID))
	}
	var resp struct {
		Statuses []weiboStatusDTO `json:"statuses"`
		MaxID    any              `json:"max_id"`
	}
	if err := t.doAjaxJSON(ctx, http.MethodGet, "/ajax/feed/friendstimeline", q, nil, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]WebPost, 0, len(resp.Statuses))
	for _, dto := range resp.Statuses {
		out = append(out, dto.toWebPost(t.apiBaseURL))
	}
	next := flexID(resp.MaxID)
	if next == "0" {
		next = ""
	}
	return out, next, nil
}

func (t *HTTPTransport) ListHotBand(ctx context.Context) ([]WebPost, error) {
	var resp struct {
		Data struct {
			Realtime []struct {
				Word   string `json:"word"`
				Note   string `json:"note"`
				RawHot int64  `json:"raw_hot"`
				Mid    any    `json:"mid"`
			} `json:"realtime"`
		} `json:"data"`
	}
	if err := t.doAjaxJSON(ctx, http.MethodGet, "/ajax/statuses/hot_band", nil, nil, false, &resp); err != nil {
		return nil, err
	}
	out := make([]WebPost, 0, len(resp.Data.Realtime))
	for i, item := range resp.Data.Realtime {
		word := firstNonEmpty(item.Word, item.Note)
		if word == "" {
			continue
		}
		id := firstNonEmpty(flexID(item.Mid), "hot-"+strconv.Itoa(i+1))
		out = append(out, WebPost{
			ID:        id,
			Text:      word,
			RemoteURL: t.apiBaseURL + "/s?q=" + url.QueryEscape(word),
		})
	}
	return out, nil
}

func (t *HTTPTransport) SearchPosts(ctx context.Context, query string, page int) ([]WebPost, string, error) {
	if page <= 0 {
		page = 1
	}
	q := url.Values{}
	q.Set("q", strings.TrimSpace(query))
	q.Set("page", strconv.Itoa(page))
	var resp struct {
		Data struct {
			Statuses []weiboStatusDTO `json:"statuses"`
			List     []weiboStatusDTO `json:"list"`
		} `json:"data"`
	}
	if err := t.doAjaxJSON(ctx, http.MethodGet, "/ajax/side/search", q, nil, false, &resp); err != nil {
		return nil, "", err
	}
	raw := resp.Data.Statuses
	if len(raw) == 0 {
		raw = resp.Data.List
	}
	out := make([]WebPost, 0, len(raw))
	for _, dto := range raw {
		out = append(out, dto.toWebPost(t.apiBaseURL))
	}
	return out, "", nil
}

func (t *HTTPTransport) PublishPost(ctx context.Context, text string, picIDs []string, visible int) (WebPost, error) {
	form := url.Values{}
	form.Set("content", text)
	form.Set("visible", strconv.Itoa(visible))
	if len(picIDs) > 0 {
		form.Set("pic_id", strings.Join(picIDs, ","))
	}
	var resp struct {
		Data weiboStatusDTO `json:"data"`
	}
	if err := t.doAjaxJSON(ctx, http.MethodPost, "/ajax/statuses/update", nil, form, true, &resp); err != nil {
		return WebPost{}, err
	}
	p := resp.Data.toWebPost(t.apiBaseURL)
	if p.Text == "" {
		p.Text = text
	}
	if p.ID == "" {
		p.ID = "wb-" + strconv.FormatInt(t.now().UnixNano(), 10)
	}
	return p, nil
}

func (t *HTTPTransport) DeletePost(ctx context.Context, id string) error {
	form := url.Values{}
	form.Set("id", strings.TrimSpace(id))
	return t.doAjaxJSON(ctx, http.MethodPost, "/ajax/statuses/destroy", nil, form, true, nil)
}

func (t *HTTPTransport) ListComments(ctx context.Context, postID, maxID string, count int) ([]WebComment, string, error) {
	if count <= 0 {
		count = 20
	}
	q := url.Values{}
	q.Set("id", strings.TrimSpace(postID))
	q.Set("is_reload", "1")
	q.Set("is_show_bulletin", "2")
	q.Set("count", strconv.Itoa(count))
	if strings.TrimSpace(maxID) != "" {
		q.Set("max_id", strings.TrimSpace(maxID))
	}
	var resp struct {
		Data []struct {
			ID          any          `json:"id"`
			IDStr       string       `json:"idstr"`
			RootID      any          `json:"rootid"`
			TextRaw     string       `json:"text_raw"`
			Text        string       `json:"text"`
			CreatedAt   string       `json:"created_at"`
			LikeCounts  int64        `json:"like_counts"`
			TotalNumber int64        `json:"total_number"`
			User        weiboUserDTO `json:"user"`
		} `json:"data"`
		MaxID any `json:"max_id"`
	}
	if err := t.doAjaxJSON(ctx, http.MethodGet, "/ajax/statuses/buildComments", q, nil, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]WebComment, 0, len(resp.Data))
	for _, c := range resp.Data {
		u := c.User.toWebUser()
		txt := strings.TrimSpace(c.TextRaw)
		if txt == "" {
			txt = stripHTML(c.Text)
		}
		cid := firstNonEmpty(c.IDStr, flexID(c.ID))
		parent := flexID(c.RootID)
		if parent == cid || parent == "0" {
			parent = ""
		}
		out = append(out, WebComment{
			ID:              cid,
			PostID:          postID,
			ParentCommentID: parent,
			AuthorID:        u.UID,
			AuthorName:      u.ScreenName,
			AuthorAvatarURL: u.AvatarURL,
			Text:            txt,
			LikeCount:       c.LikeCounts,
			ReplyCount:      c.TotalNumber,
			CreatedAt:       parseWeiboTime(c.CreatedAt),
		})
	}
	next := flexID(resp.MaxID)
	if next == "0" {
		next = ""
	}
	return out, next, nil
}

func (t *HTTPTransport) PostComment(ctx context.Context, postID, parentCID, text string) (WebComment, error) {
	form := url.Values{}
	form.Set("id", strings.TrimSpace(postID))
	form.Set("comment", text)
	if strings.TrimSpace(parentCID) != "" {
		form.Set("cid", strings.TrimSpace(parentCID))
	}
	var resp struct {
		Data struct {
			ID        any          `json:"id"`
			IDStr     string       `json:"idstr"`
			TextRaw   string       `json:"text_raw"`
			Text      string       `json:"text"`
			CreatedAt string       `json:"created_at"`
			User      weiboUserDTO `json:"user"`
		} `json:"data"`
	}
	if err := t.doAjaxJSON(ctx, http.MethodPost, "/ajax/comments/create", nil, form, true, &resp); err != nil {
		return WebComment{}, err
	}
	u := resp.Data.User.toWebUser()
	cid := firstNonEmpty(resp.Data.IDStr, flexID(resp.Data.ID))
	if cid == "" {
		cid = "cmt-" + strconv.FormatInt(t.now().UnixNano(), 10)
	}
	body := firstNonEmpty(resp.Data.TextRaw, stripHTML(resp.Data.Text), text)
	return WebComment{
		ID:              cid,
		PostID:          postID,
		ParentCommentID: parentCID,
		AuthorID:        u.UID,
		AuthorName:      u.ScreenName,
		AuthorAvatarURL: u.AvatarURL,
		Text:            body,
		CreatedAt:       parseWeiboTime(resp.Data.CreatedAt),
	}, nil
}

func (t *HTTPTransport) DeleteComment(ctx context.Context, cid string) error {
	form := url.Values{}
	form.Set("cid", strings.TrimSpace(cid))
	return t.doAjaxJSON(ctx, http.MethodPost, "/ajax/comments/destroy", nil, form, true, nil)
}

// -----------------------------------------------------------------------------
// Interaction & Collections
// -----------------------------------------------------------------------------

func (t *HTTPTransport) SetLike(ctx context.Context, postID string, active bool) error {
	form := url.Values{}
	form.Set("id", strings.TrimSpace(postID))
	path := "/ajax/statuses/setLike"
	if !active {
		path = "/ajax/statuses/cancelLike"
	}
	return t.doAjaxJSON(ctx, http.MethodPost, path, nil, form, true, nil)
}

func (t *HTTPTransport) ListCollections(ctx context.Context, page int) ([]WebCollection, string, error) {
	if page <= 0 {
		page = 1
	}
	q := url.Values{}
	q.Set("page", strconv.Itoa(page))
	var resp struct {
		Data []weiboStatusDTO `json:"data"`
	}
	if err := t.doAjaxJSON(ctx, http.MethodGet, "/ajax/favorites/all_fav", q, nil, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]WebCollection, 0, len(resp.Data))
	for _, dto := range resp.Data {
		p := dto.toWebPost(t.apiBaseURL)
		out = append(out, WebCollection{
			PostID:    p.ID,
			Post:      p,
			CreatedAt: p.CreatedAt,
		})
	}
	return out, "", nil
}

func (t *HTTPTransport) SetFavorite(ctx context.Context, postID string, active bool) error {
	form := url.Values{}
	form.Set("id", strings.TrimSpace(postID))
	path := "/ajax/favorites/create"
	if !active {
		path = "/ajax/favorites/destory"
	}
	return t.doAjaxJSON(ctx, http.MethodPost, path, nil, form, true, nil)
}

// -----------------------------------------------------------------------------
// Media Upload & Download
// -----------------------------------------------------------------------------

func (t *HTTPTransport) UploadImage(ctx context.Context, filename, mimeType string, data []byte, purpose string) (UploadedMedia, error) {
	if int64(len(data)) > maxMediaBytes {
		return UploadedMedia{}, domain.WrapError(domain.ErrPayloadTooLarge, "weibo media exceeds 20 MiB limit")
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	if filename == "" {
		filename = "upload.jpg"
	}

	if purpose == "message" {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("source", defaultIMSource)
		hdr := make(textproto.MIMEHeader)
		hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, strings.ReplaceAll(filename, `"`, "_")))
		hdr.Set("Content-Type", mimeType)
		part, err := mw.CreatePart(hdr)
		if err != nil {
			return UploadedMedia{}, providerkit.MapTransportError(err)
		}
		if _, err := part.Write(data); err != nil {
			return UploadedMedia{}, providerkit.MapTransportError(err)
		}
		_ = mw.Close()

		fullURL := t.imBaseURL + "/webim/uploadx.json"
		resp, body, err := t.doRaw(ctx, http.MethodPost, fullURL, t.imBaseURL+"/chat", t.imBaseURL, mw.FormDataContentType(), &buf, true, true)
		if err != nil {
			return UploadedMedia{}, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			errCode, errMsg := extractWeiboAPIError(body)
			return UploadedMedia{}, mapWeiboHTTPError(resp.StatusCode, errCode, errMsg, resp.Header, t.now().UTC())
		}
		var parsed struct {
			FID any    `json:"fid"`
			URL string `json:"url"`
			Pic struct {
				PID string `json:"pid"`
				FID any    `json:"fid"`
			} `json:"pic"`
			Data struct {
				FID any    `json:"fid"`
				PID string `json:"pid"`
				URL string `json:"url"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return UploadedMedia{}, domain.WrapError(domain.ErrUpstreamTemporary, "invalid Weibo WebIM upload response")
		}
		id := firstNonEmpty(flexID(parsed.FID), flexID(parsed.Data.FID), flexID(parsed.Pic.FID), parsed.Data.PID, parsed.Pic.PID)
		if id == "" {
			return UploadedMedia{}, domain.WrapError(domain.ErrUpstreamTemporary, "Weibo WebIM upload returned empty media id")
		}
		return UploadedMedia{
			ID:        id,
			RemoteURL: firstNonEmpty(parsed.URL, parsed.Data.URL),
			MimeType:  mimeType,
			SizeBytes: int64(len(data)),
		}, nil
	}

	md5Sum := md5.Sum(data)
	cs := crc32.ChecksumIEEE(data)
	q := url.Values{}
	q.Set("file_source", "1")
	q.Set("cs", strconv.FormatUint(uint64(cs), 10))
	q.Set("ent", "miniblog")
	q.Set("appid", "339644097")
	if uid := t.SelfUID(); uid != "" {
		q.Set("uid", uid)
	}
	q.Set("raw_md5", hex.EncodeToString(md5Sum[:]))
	q.Set("ori", "1")
	q.Set("mpos", "1")
	q.Set("pri", "0")
	q.Set("request_id", strconv.FormatInt(t.now().UnixMilli(), 10))
	q.Set("file_size", strconv.Itoa(len(data)))

	fullURL := t.uploadBaseURL + "/interface/upload.php?" + q.Encode()
	resp, body, err := t.doRaw(ctx, http.MethodPost, fullURL, t.apiBaseURL+"/", t.apiBaseURL, mimeType, bytes.NewReader(data), true, false)
	if err != nil {
		return UploadedMedia{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errCode, errMsg := extractWeiboAPIError(body)
		return UploadedMedia{}, mapWeiboHTTPError(resp.StatusCode, errCode, errMsg, resp.Header, t.now().UTC())
	}
	var parsed struct {
		Pic struct {
			PID string `json:"pid"`
		} `json:"pic"`
		Data struct {
			Pics struct {
				Pic1 struct {
					PID string `json:"pid"`
				} `json:"pic_1"`
			} `json:"pics"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return UploadedMedia{}, domain.WrapError(domain.ErrUpstreamTemporary, "invalid Weibo image upload response")
	}
	pid := firstNonEmpty(parsed.Pic.PID, parsed.Data.Pics.Pic1.PID)
	if pid == "" {
		return UploadedMedia{}, domain.WrapError(domain.ErrUpstreamTemporary, "Weibo image upload returned empty pid")
	}
	return UploadedMedia{
		ID:        pid,
		RemoteURL: "https://wx1.sinaimg.cn/large/" + pid + ".jpg",
		MimeType:  mimeType,
		SizeBytes: int64(len(data)),
	}, nil
}

func (t *HTTPTransport) DownloadMedia(ctx context.Context, remoteURL string) (io.ReadCloser, domain.BlobMeta, error) {
	if !isValidHTTPURL(remoteURL) {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "valid remote_url is required")
	}
	attachAuth := isWeiboHost(remoteURL)
	referer := ""
	if attachAuth {
		referer = t.apiBaseURL + "/"
	}
	resp, data, err := t.doRaw(ctx, http.MethodGet, remoteURL, referer, "", "", nil, attachAuth, false)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, domain.BlobMeta{}, mapWeiboHTTPError(resp.StatusCode, "", "failed to download Weibo media", resp.Header, t.now().UTC())
	}
	if int64(len(data)) > maxMediaBytes {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrPayloadTooLarge, "weibo media exceeds 20 MiB limit")
	}
	return io.NopCloser(bytes.NewReader(data)), domain.BlobMeta{
		MimeType:  resp.Header.Get("Content-Type"),
		SizeBytes: int64(len(data)),
	}, nil
}

// -----------------------------------------------------------------------------
// WebIM: 1-on-1 Direct Messages & Group Chats
// -----------------------------------------------------------------------------

func (t *HTTPTransport) ListConversations(ctx context.Context, count int) ([]WebConversation, error) {
	if count <= 0 {
		count = 30
	}
	q := url.Values{}
	q.Set("special_source", "3")
	q.Set("add_virtual_user", "3")
	q.Set("is_include_group", "1")
	q.Set("count", strconv.Itoa(count))
	q.Set("source", defaultIMSource)

	var resp struct {
		Contacts []struct {
			User struct {
				ID              any    `json:"id"`
				IDStr           string `json:"idstr"`
				ScreenName      string `json:"screen_name"`
				Name            string `json:"name"`
				ProfileImageURL string `json:"profile_image_url"`
				AvatarLarge     string `json:"avatar_large"`
				Type            int    `json:"type"`
			} `json:"user"`
			Message struct {
				ID        any    `json:"id"`
				IDStr     string `json:"idstr"`
				Text      string `json:"text"`
				Content   string `json:"content"`
				CreatedAt string `json:"created_at"`
				Time      any    `json:"time"`
			} `json:"message"`
			UnreadCount int64 `json:"unread_count"`
			IsGroup     bool  `json:"is_group"`
		} `json:"contacts"`
	}
	if err := t.doIMJSON(ctx, http.MethodGet, "/webim/2/direct_messages/contacts.json", q, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]WebConversation, 0, len(resp.Contacts))
	for _, c := range resp.Contacts {
		id := firstNonEmpty(c.User.IDStr, flexID(c.User.ID))
		if id == "" {
			continue
		}
		isGroup := c.IsGroup || c.User.Type == 2
		lastID := firstNonEmpty(c.Message.IDStr, flexID(c.Message.ID))
		lastTime := parseWeiboTime(firstNonEmpty(c.Message.CreatedAt, flexID(c.Message.Time)))
		out = append(out, WebConversation{
			ID:            id,
			IsGroup:       isGroup,
			Name:          firstNonEmpty(c.User.ScreenName, c.User.Name, id),
			AvatarURL:     firstNonEmpty(c.User.AvatarLarge, c.User.ProfileImageURL),
			UnreadCount:   c.UnreadCount,
			LastMessageID: lastID,
			LastText:      firstNonEmpty(c.Message.Text, c.Message.Content),
			LastTime:      lastTime,
		})
	}
	return out, nil
}

func (t *HTTPTransport) ListDirectMessages(ctx context.Context, targetID string, isGroup bool, maxID string, count int) ([]WebDirectMessage, string, error) {
	cleanID := stripGroupPrefix(targetID)
	if cleanID == "" {
		return nil, "", domain.WrapError(domain.ErrInvalidArgument, "conversation target id is required")
	}
	if count <= 0 {
		count = 20
	}
	selfUID := t.SelfUID()
	q := url.Values{}
	q.Set("count", strconv.Itoa(count))
	q.Set("source", defaultIMSource)

	if isGroup {
		q.Set("id", cleanID)
		q.Set("convert_emoji", "1")
		q.Set("is_pc", "1")
		if strings.TrimSpace(maxID) != "" {
			q.Set("max_mid", strings.TrimSpace(maxID))
		}
		var resp struct {
			Messages []struct {
				ID          any          `json:"id"`
				IDStr       string       `json:"idstr"`
				MID         any          `json:"mid"`
				FromUID     any          `json:"from_uid"`
				FromUser    weiboUserDTO `json:"from_user"`
				Content     string       `json:"content"`
				Text        string       `json:"text"`
				Time        any          `json:"time"`
				CreatedAt   string       `json:"created_at"`
				Attachments []struct {
					URL string `json:"url"`
				} `json:"attachments"`
			} `json:"messages"`
			NextCursor any `json:"next_cursor"`
		}
		if err := t.doIMJSON(ctx, http.MethodGet, "/webim/groupchat/query_messages.json", q, nil, &resp); err != nil {
			return nil, "", err
		}
		out := make([]WebDirectMessage, 0, len(resp.Messages))
		for _, m := range resp.Messages {
			msgID := firstNonEmpty(m.IDStr, flexID(m.ID), flexID(m.MID))
			sender := m.FromUser.toWebUser()
			senderID := firstNonEmpty(flexID(m.FromUID), sender.UID)
			var mediaURLs []string
			for _, a := range m.Attachments {
				if u := strings.TrimSpace(a.URL); u != "" {
					mediaURLs = append(mediaURLs, u)
				}
			}
			out = append(out, WebDirectMessage{
				ID:             msgID,
				ConversationID: formatGroupTargetID(cleanID),
				IsGroup:        true,
				SenderID:       senderID,
				SenderName:     sender.ScreenName,
				Text:           firstNonEmpty(m.Content, m.Text),
				MediaURLs:      mediaURLs,
				IsOutgoing:     selfUID != "" && senderID == selfUID,
				CreatedAt:      parseWeiboTime(firstNonEmpty(m.CreatedAt, flexID(m.Time))),
			})
		}
		next := flexID(resp.NextCursor)
		if next == "0" {
			next = ""
		}
		return out, next, nil
	}

	q.Set("uid", cleanID)
	if strings.TrimSpace(maxID) != "" {
		q.Set("max_id", strings.TrimSpace(maxID))
	}
	var resp struct {
		DirectMessages []struct {
			ID         any          `json:"id"`
			IDStr      string       `json:"idstr"`
			SenderID   any          `json:"sender_id"`
			Sender     weiboUserDTO `json:"sender"`
			Text       string       `json:"text"`
			CreatedAt  string       `json:"created_at"`
			MediaFiles []struct {
				URL string `json:"url"`
			} `json:"media_files"`
		} `json:"direct_messages"`
		NextCursor any `json:"next_cursor"`
	}
	if err := t.doIMJSON(ctx, http.MethodGet, "/webim/2/direct_messages/conversation.json", q, nil, &resp); err != nil {
		return nil, "", err
	}
	out := make([]WebDirectMessage, 0, len(resp.DirectMessages))
	for _, m := range resp.DirectMessages {
		msgID := firstNonEmpty(m.IDStr, flexID(m.ID))
		sender := m.Sender.toWebUser()
		senderID := firstNonEmpty(flexID(m.SenderID), sender.UID)
		var mediaURLs []string
		for _, mf := range m.MediaFiles {
			if u := strings.TrimSpace(mf.URL); u != "" {
				mediaURLs = append(mediaURLs, u)
			}
		}
		out = append(out, WebDirectMessage{
			ID:             msgID,
			ConversationID: cleanID,
			IsGroup:        false,
			SenderID:       senderID,
			SenderName:     sender.ScreenName,
			Text:           strings.TrimSpace(m.Text),
			MediaURLs:      mediaURLs,
			IsOutgoing:     selfUID != "" && senderID == selfUID,
			CreatedAt:      parseWeiboTime(m.CreatedAt),
		})
	}
	next := flexID(resp.NextCursor)
	if next == "0" {
		next = ""
	}
	return out, next, nil
}

func (t *HTTPTransport) SendDirectMessage(ctx context.Context, targetID string, isGroup bool, text, mediaFID string) (WebDirectMessage, error) {
	cleanID := stripGroupPrefix(targetID)
	if cleanID == "" {
		return WebDirectMessage{}, domain.WrapError(domain.ErrInvalidArgument, "message target id is required")
	}
	form := url.Values{}
	form.Set("source", defaultIMSource)
	if isGroup {
		form.Set("id", cleanID)
		form.Set("content", text)
		if strings.TrimSpace(mediaFID) != "" {
			form.Set("fids", strings.TrimSpace(mediaFID))
		}
		var resp struct {
			ID        any    `json:"id"`
			IDStr     string `json:"idstr"`
			MID       any    `json:"mid"`
			Content   string `json:"content"`
			Text      string `json:"text"`
			Time      any    `json:"time"`
			CreatedAt string `json:"created_at"`
			Data      struct {
				ID    any    `json:"id"`
				IDStr string `json:"idstr"`
				MID   any    `json:"mid"`
			} `json:"data"`
		}
		if err := t.doIMJSON(ctx, http.MethodPost, "/webim/groupchat/send_message.json", nil, form, &resp); err != nil {
			return WebDirectMessage{}, err
		}
		msgID := firstNonEmpty(resp.IDStr, flexID(resp.ID), flexID(resp.MID), resp.Data.IDStr, flexID(resp.Data.ID), flexID(resp.Data.MID))
		if msgID == "" {
			msgID = "wb-gm-" + strconv.FormatInt(t.now().UnixNano(), 10)
		}
		ts := parseWeiboTime(firstNonEmpty(resp.CreatedAt, flexID(resp.Time)))
		if ts.IsZero() {
			ts = t.now().UTC()
		}
		return WebDirectMessage{
			ID:             msgID,
			ConversationID: formatGroupTargetID(cleanID),
			IsGroup:        true,
			SenderID:       t.SelfUID(),
			Text:           firstNonEmpty(resp.Content, resp.Text, text),
			IsOutgoing:     true,
			CreatedAt:      ts,
		}, nil
	}

	form.Set("uid", cleanID)
	form.Set("text", text)
	if strings.TrimSpace(mediaFID) != "" {
		form.Set("fids", strings.TrimSpace(mediaFID))
	}
	var resp struct {
		ID        any    `json:"id"`
		IDStr     string `json:"idstr"`
		Text      string `json:"text"`
		CreatedAt string `json:"created_at"`
	}
	if err := t.doIMJSON(ctx, http.MethodPost, "/webim/2/direct_messages/new.json", nil, form, &resp); err != nil {
		return WebDirectMessage{}, err
	}
	msgID := firstNonEmpty(resp.IDStr, flexID(resp.ID))
	if msgID == "" {
		msgID = "wb-dm-" + strconv.FormatInt(t.now().UnixNano(), 10)
	}
	ts := parseWeiboTime(resp.CreatedAt)
	if ts.IsZero() {
		ts = t.now().UTC()
	}
	return WebDirectMessage{
		ID:             msgID,
		ConversationID: cleanID,
		IsGroup:        false,
		SenderID:       t.SelfUID(),
		Text:           firstNonEmpty(resp.Text, text),
		IsOutgoing:     true,
		CreatedAt:      ts,
	}, nil
}

func (t *HTTPTransport) MarkRead(ctx context.Context, targetID string, isGroup bool) error {
	cleanID := stripGroupPrefix(targetID)
	if cleanID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "conversation target id is required")
	}
	form := url.Values{}
	form.Set("source", defaultIMSource)
	if isGroup {
		form.Set("id", cleanID)
		return t.doIMJSON(ctx, http.MethodPost, "/webim/groupchat/clear_unread.json", nil, form, nil)
	}
	form.Set("uid", cleanID)
	return t.doIMJSON(ctx, http.MethodPost, "/webim/2/direct_messages/clear_unread.json", nil, form, nil)
}

func isAuthRequiredErr(err error) bool {
	return err != nil && errors.Is(err, domain.ErrAuthRequired)
}
