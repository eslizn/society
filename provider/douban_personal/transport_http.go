package doubanpersonal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
)

const (
	maxResponseBytes = 8 << 20
	maxQRSessions    = 32
)

// HTTPTransport handles live HTTP communication against Douban's Rexxar mobile JSON API,
// HMAC-SHA1 signed Frodo API, Accounts QR SSO, and PC Web /j/* AJAX endpoints.
type HTTPTransport struct {
	cfg        Config
	client     *http.Client
	customHTTP bool
	now        func() time.Time

	mu      sync.RWMutex
	cookies map[string]string
	dbcl2   string
	ck      string
	bid     string
	uid     string
	handle  string
	name    string

	qrJars   map[string]map[string]string
	qrOrder  []string
	qrMetaMu sync.Mutex
}

// NewHTTPTransport builds a new HTTPTransport for douban.personal_web.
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
		target := req.URL.String()
		if isAntiBotRedirect(target) {
			return antiBotError("")
		}
		if isLoginRedirect(target) {
			return domain.WrapError(domain.ErrAuthRequired, "Douban redirected to login page",
				domain.WithRemediation("sign in via Douban QR login or provide fresh dbcl2/ck cookies"))
		}
		if baseRedirect != nil {
			return baseRedirect(req, via)
		}
		return nil
	}
	if now == nil {
		now = time.Now
	}
	cookies := parseCookieHeader(cfg.Cookie)
	if cfg.BID != "" {
		cookies["bid"] = cfg.BID
	}
	if cfg.DBCL2 != "" {
		cookies["dbcl2"] = cfg.DBCL2
	}
	if cfg.CK != "" {
		cookies["ck"] = cfg.CK
	}
	if cookies["bid"] == "" {
		cookies["bid"] = generateBID()
	}
	uid := cfg.UID
	if uid == "" && cfg.DBCL2 != "" {
		uid = extractUIDFromDBCL2(cfg.DBCL2)
	}
	return &HTTPTransport{
		cfg:     cfg,
		client:  &cloned,
		now:     now,
		cookies: cookies,
		dbcl2:   cfg.DBCL2,
		ck:      cfg.CK,
		bid:     cookies["bid"],
		uid:     uid,
		qrJars:  make(map[string]map[string]string),
	}
}

func (t *HTTPTransport) safeMediaClient() *http.Client {
	if t.customHTTP {
		return t.client
	}
	return nil
}

func (t *HTTPTransport) noRedirectClient() *http.Client {
	cloned := *t.client
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cloned
}

// SessionSnapshot returns a consistent snapshot of the current cookies and user identity.
func (t *HTTPTransport) SessionSnapshot() SessionSnapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	cp := make(map[string]string, len(t.cookies)+3)
	for k, v := range t.cookies {
		cp[k] = v
	}
	if t.bid != "" {
		cp["bid"] = t.bid
	}
	if t.dbcl2 != "" {
		cp["dbcl2"] = t.dbcl2
	}
	if t.ck != "" {
		cp["ck"] = t.ck
	}
	return SessionSnapshot{
		Cookie: formatCookieHeader(cp),
		DBCL2:  t.dbcl2,
		CK:     t.ck,
		BID:    t.bid,
		UID:    t.uid,
		Handle: t.handle,
		Name:   t.name,
	}
}

// SetSession installs an authenticated session snapshot.
func (t *HTTPTransport) SetSession(snap SessionSnapshot) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if snap.Cookie != "" {
		t.cookies = parseCookieHeader(snap.Cookie)
	} else {
		t.cookies = make(map[string]string)
	}
	if db := normalizeDBCL2(snap.DBCL2); db != "" {
		t.dbcl2 = db
		t.cookies["dbcl2"] = db
	} else {
		t.dbcl2 = ""
		delete(t.cookies, "dbcl2")
	}
	if ck := strings.Trim(strings.TrimSpace(snap.CK), `"`); ck != "" {
		t.ck = ck
		t.cookies["ck"] = ck
	} else {
		t.ck = ""
		delete(t.cookies, "ck")
	}
	if bid := strings.Trim(strings.TrimSpace(snap.BID), `"`); bid != "" {
		t.bid = bid
		t.cookies["bid"] = bid
	}
	if t.bid == "" {
		t.bid = generateBID()
	}
	t.cookies["bid"] = t.bid
	if snap.UID != "" {
		t.uid = strings.TrimSpace(snap.UID)
	} else if t.dbcl2 != "" {
		t.uid = extractUIDFromDBCL2(t.dbcl2)
	} else {
		t.uid = ""
	}
	t.handle = strings.TrimSpace(snap.Handle)
	t.name = strings.TrimSpace(snap.Name)
}

// ClearSession removes authenticated cookies while keeping a fresh anonymous bid.
func (t *HTTPTransport) ClearSession() {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.cookies, "dbcl2")
	delete(t.cookies, "ck")
	t.dbcl2 = ""
	t.ck = ""
	t.uid = ""
	t.handle = ""
	t.name = ""
	if t.bid == "" {
		t.bid = generateBID()
		t.cookies["bid"] = t.bid
	}
}

func (t *HTTPTransport) mergeResponseCookies(resp *http.Response) {
	if resp == nil {
		return
	}
	cookies := resp.Cookies()
	if len(cookies) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range cookies {
		name := strings.TrimSpace(c.Name)
		val := strings.TrimSpace(c.Value)
		if name == "" || val == "" || c.MaxAge < 0 {
			continue
		}
		if name == "dbcl2" {
			val = normalizeDBCL2(val)
			t.dbcl2 = val
			if t.uid == "" {
				t.uid = extractUIDFromDBCL2(val)
			}
		} else if name == "ck" {
			val = strings.Trim(val, `"`)
			t.ck = val
		} else if name == "bid" {
			val = strings.Trim(val, `"`)
			t.bid = val
		}
		t.cookies[name] = val
	}
}

func (t *HTTPTransport) cookieHeader(includeAuth bool) string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	cp := make(map[string]string, len(t.cookies)+3)
	for k, v := range t.cookies {
		if !includeAuth && (k == "dbcl2" || k == "ck") {
			continue
		}
		cp[k] = v
	}
	if t.bid != "" {
		cp["bid"] = t.bid
	}
	if includeAuth && t.dbcl2 != "" {
		cp["dbcl2"] = t.dbcl2
	}
	if includeAuth && t.ck != "" {
		cp["ck"] = t.ck
	}
	return formatCookieHeader(cp)
}

func (t *HTTPTransport) currentCK() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.ck
}

func (t *HTTPTransport) currentUID() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.uid != "" {
		return t.uid
	}
	return t.handle
}

func (t *HTTPTransport) saveQRJar(code string, jar map[string]string) {
	t.qrMetaMu.Lock()
	defer t.qrMetaMu.Unlock()
	if _, exists := t.qrJars[code]; !exists {
		t.qrOrder = append(t.qrOrder, code)
		for len(t.qrOrder) > maxQRSessions {
			evict := t.qrOrder[0]
			t.qrOrder = t.qrOrder[1:]
			delete(t.qrJars, evict)
		}
	}
	cp := make(map[string]string, len(jar))
	for k, v := range jar {
		cp[k] = v
	}
	t.qrJars[code] = cp
}

func (t *HTTPTransport) loadQRJar(code string) map[string]string {
	t.qrMetaMu.Lock()
	defer t.qrMetaMu.Unlock()
	jar := t.qrJars[code]
	cp := make(map[string]string, len(jar))
	for k, v := range jar {
		cp[k] = v
	}
	return cp
}

func collectJarCookies(jar map[string]string, resp *http.Response) {
	if resp == nil {
		return
	}
	for _, c := range resp.Cookies() {
		name := strings.TrimSpace(c.Name)
		val := strings.TrimSpace(c.Value)
		if name == "" || val == "" || c.MaxAge < 0 {
			continue
		}
		if name == "dbcl2" {
			val = normalizeDBCL2(val)
		} else if name == "ck" || name == "bid" {
			val = strings.Trim(val, `"`)
		}
		jar[name] = val
	}
}

// GetQRCode initializes a Douban mobile QR login session via accounts.douban.com.
func (t *HTTPTransport) GetQRCode(ctx context.Context) (QRSession, error) {
	jar := make(map[string]string)
	if bid := t.SessionSnapshot().BID; bid != "" {
		jar["bid"] = bid
	}

	loginPage := t.cfg.AccountsBaseURL + "/passport/login"
	if initReq, err := http.NewRequestWithContext(ctx, http.MethodGet, loginPage, nil); err == nil {
		initReq.Header.Set("User-Agent", t.cfg.UserAgent)
		initReq.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
		if ck := formatCookieHeader(jar); ck != "" {
			initReq.Header.Set("Cookie", ck)
		}
		if resp, doErr := t.noRedirectClient().Do(initReq); doErr == nil {
			collectJarCookies(jar, resp)
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 256<<10))
			_ = resp.Body.Close()
		}
	}

	qrURL := t.cfg.AccountsBaseURL + "/j/mobile/login/qrlogin_code"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, qrURL, nil)
	if err != nil {
		return QRSession{}, providerkit.MapTransportError(err)
	}
	req.Header.Set("User-Agent", t.cfg.UserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Origin", t.cfg.AccountsBaseURL)
	req.Header.Set("Referer", loginPage)
	if ck := formatCookieHeader(jar); ck != "" {
		req.Header.Set("Cookie", ck)
	}
	resp, err := t.noRedirectClient().Do(req)
	if err != nil {
		return QRSession{}, providerkit.MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	collectJarCookies(jar, resp)
	body, err := providerkit.ReadBounded(resp.Body, maxResponseBytes)
	if err != nil {
		return QRSession{}, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		loc := resp.Header.Get("Location")
		if isAntiBotRedirect(loc) {
			return QRSession{}, antiBotError("")
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QRSession{}, mapDoubanError(resp.StatusCode, 0, "failed to create Douban QR login code", resp.Header, t.now().UTC())
	}

	var parsed struct {
		Status      string `json:"status"`
		Description string `json:"description"`
		Payload     struct {
			Code     string `json:"code"`
			LoginURL string `json:"login_url"`
			Img      string `json:"img"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return QRSession{}, domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON from Douban qrlogin_code")
	}
	if parsed.Status != "success" || strings.TrimSpace(parsed.Payload.Code) == "" {
		return QRSession{}, mapDoubanError(resp.StatusCode, 0, defaultStr(parsed.Description, "Douban qrlogin_code failed"), resp.Header, t.now().UTC())
	}

	code := strings.TrimSpace(parsed.Payload.Code)
	loginURL := strings.TrimSpace(parsed.Payload.LoginURL)
	if loginURL == "" {
		loginURL = t.cfg.AccountsBaseURL + "/passport/qrlogin?code=" + url.QueryEscape(code)
	}
	imgURL := strings.TrimSpace(parsed.Payload.Img)
	if strings.HasPrefix(imgURL, "//") {
		imgURL = "https:" + imgURL
	}
	t.saveQRJar(code, jar)

	var pngBytes []byte
	if imgURL != "" && (strings.HasPrefix(imgURL, "http://") || strings.HasPrefix(imgURL, "https://")) {
		if imgReq, rErr := http.NewRequestWithContext(ctx, http.MethodGet, imgURL, nil); rErr == nil {
			imgReq.Header.Set("User-Agent", t.cfg.UserAgent)
			imgReq.Header.Set("Referer", loginPage)
			if imgResp, dErr := t.client.Do(imgReq); dErr == nil {
				if data, bErr := providerkit.ReadBounded(imgResp.Body, 2<<20); bErr == nil && isPNGBytes(data) {
					pngBytes = data
				}
				_ = imgResp.Body.Close()
			}
		}
	}
	if !isPNGBytes(pngBytes) {
		if enc, encErr := providerkit.EncodeQRPNG(loginURL, 256); encErr == nil {
			pngBytes = enc
		}
	}
	return QRSession{
		Code:      code,
		LoginURL:  loginURL,
		ImageURL:  imgURL,
		PNGBytes:  pngBytes,
		ExpiresAt: t.now().UTC().Add(2 * time.Minute),
	}, nil
}

// CheckQRCode polls /j/mobile/login/qrlogin_status for code.
func (t *HTTPTransport) CheckQRCode(ctx context.Context, code string) (QRPollResult, error) {
	jar := t.loadQRJar(code)
	q := url.Values{}
	q.Set("code", code)
	if ck := jar["ck"]; ck != "" {
		q.Set("ck", ck)
	}
	statusURL := t.cfg.AccountsBaseURL + "/j/mobile/login/qrlogin_status?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
	if err != nil {
		return QRPollResult{}, providerkit.MapTransportError(err)
	}
	req.Header.Set("User-Agent", t.cfg.UserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", t.cfg.AccountsBaseURL+"/passport/login")
	if ck := formatCookieHeader(jar); ck != "" {
		req.Header.Set("Cookie", ck)
	}
	resp, err := t.noRedirectClient().Do(req)
	if err != nil {
		return QRPollResult{}, providerkit.MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	collectJarCookies(jar, resp)
	t.saveQRJar(code, jar)

	body, err := providerkit.ReadBounded(resp.Body, maxResponseBytes)
	if err != nil {
		return QRPollResult{}, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 && isAntiBotRedirect(resp.Header.Get("Location")) {
		return QRPollResult{}, antiBotError("")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QRPollResult{}, mapDoubanError(resp.StatusCode, 0, "Douban QR status request failed", resp.Header, t.now().UTC())
	}

	var parsed struct {
		Status      string `json:"status"`
		Description string `json:"description"`
		Payload     struct {
			LoginStatus string `json:"login_status"`
			DBCL2       string `json:"dbcl2"`
			CK          string `json:"ck"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return QRPollResult{}, domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON from Douban qrlogin_status")
	}
	if parsed.Status != "success" {
		return QRPollResult{}, mapDoubanError(resp.StatusCode, 0, defaultStr(parsed.Description, "Douban qrlogin_status failed"), resp.Header, t.now().UTC())
	}

	state := strings.ToLower(strings.TrimSpace(parsed.Payload.LoginStatus))
	switch state {
	case "", "pending":
		return QRPollResult{Status: "pending"}, nil
	case "scan":
		return QRPollResult{Status: "scan"}, nil
	case "expired", "invalid":
		return QRPollResult{Status: "expired"}, nil
	case "cancel":
		return QRPollResult{Status: "cancel"}, nil
	case "login":
		dbcl2 := normalizeDBCL2(defaultStr(jar["dbcl2"], parsed.Payload.DBCL2))
		if dbcl2 == "" {
			return QRPollResult{}, domain.WrapError(domain.ErrAuthRequired, "Douban QR login succeeded but dbcl2 cookie was not returned")
		}
		jar["dbcl2"] = dbcl2
		ck := strings.Trim(defaultStr(jar["ck"], parsed.Payload.CK), `"`)
		if ck != "" {
			jar["ck"] = ck
		}
		snap := SessionSnapshot{
			Cookie: formatCookieHeader(jar),
			DBCL2:  dbcl2,
			CK:     ck,
			BID:    jar["bid"],
			UID:    extractUIDFromDBCL2(dbcl2),
		}
		t.SetSession(snap)
		// Best-effort CSRF token and profile hydration.
		_ = t.ensureCKAndSelf(ctx)
		return QRPollResult{Status: "login", Session: t.SessionSnapshot()}, nil
	default:
		return QRPollResult{Status: "pending"}, nil
	}
}

var reMinePeople = regexp.MustCompile(`/people/([^/?#]+)`)

// ensureCKAndSelf fetches /mine/ without following redirects to capture the ck CSRF token
// and profile handle/UID, then hydrates user profile details via Rexxar when available.
func (t *HTTPTransport) ensureCKAndSelf(ctx context.Context) error {
	mineURL := t.cfg.WebBaseURL + "/mine/"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mineURL, nil)
	if err != nil {
		return providerkit.MapTransportError(err)
	}
	req.Header.Set("User-Agent", t.cfg.UserAgent)
	req.Header.Set("Referer", t.cfg.WebBaseURL+"/")
	req.Header.Set("Cookie", t.cookieHeader(true))
	resp, err := t.noRedirectClient().Do(req)
	if err != nil {
		return providerkit.MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512<<10))
	t.mergeResponseCookies(resp)

	loc := resp.Header.Get("Location")
	if isAntiBotRedirect(loc) {
		return antiBotError("")
	}
	if isLoginRedirect(loc) {
		return domain.WrapError(domain.ErrAuthRequired, "Douban session expired (/mine/ redirected to login)",
			domain.WithRemediation("sign in again via Douban QR login or refresh dbcl2/ck cookies"))
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return mapDoubanError(resp.StatusCode, 0, "Douban session unauthorized", resp.Header, t.now().UTC())
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == 418 || resp.StatusCode == http.StatusTooManyRequests {
		return mapDoubanError(resp.StatusCode, 0, "Douban /mine/ blocked or rate limited", resp.Header, t.now().UTC())
	}
	if resp.StatusCode >= 400 {
		return mapDoubanError(resp.StatusCode, 0, "Douban /mine/ session check failed", resp.Header, t.now().UTC())
	}
	if m := reMinePeople.FindStringSubmatch(loc); len(m) == 2 {
		slug := strings.TrimSpace(m[1])
		t.mu.Lock()
		t.handle = slug
		if reDigitsOnly.MatchString(slug) {
			t.uid = slug
		}
		t.mu.Unlock()
	}

	targetID := t.currentUID()
	if targetID != "" {
		var userResp struct {
			ID   any    `json:"id"`
			UID  string `json:"uid"`
			Name string `json:"name"`
		}
		if err := t.doRexxarJSON(ctx, http.MethodGet, "/user/"+url.PathEscape(targetID), "mine/", nil, nil, nil, true, &userResp); err == nil {
			t.mu.Lock()
			if id := flexString(userResp.ID); id != "" {
				t.uid = id
			}
			if userResp.UID != "" {
				t.handle = userResp.UID
			}
			if userResp.Name != "" {
				t.name = userResp.Name
			}
			t.mu.Unlock()
		}
	}
	return nil
}

// CheckSession verifies that the current dbcl2 session is still valid.
func (t *HTTPTransport) CheckSession(ctx context.Context) (bool, error) {
	if err := t.ensureCKAndSelf(ctx); err != nil {
		return false, err
	}
	snap := t.SessionSnapshot()
	return snap.DBCL2 != "", nil
}

func (t *HTTPTransport) doRexxarJSON(ctx context.Context, method, path, refererPath string, query url.Values, form url.Values, jsonBody any, requireAuth bool, out any) error {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	fullURL := t.cfg.MobileBaseURL + "/rexxar/api/v2" + path
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}

	var body io.Reader
	ct := ""
	if jsonBody != nil {
		raw, err := json.Marshal(jsonBody)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, "failed to encode Douban JSON request")
		}
		body = bytes.NewReader(raw)
		ct = "application/json; charset=UTF-8"
	} else if form != nil {
		if requireAuth {
			if ck := t.currentCK(); ck != "" && form.Get("ck") == "" {
				form.Set("ck", ck)
			}
		}
		body = strings.NewReader(form.Encode())
		ct = "application/x-www-form-urlencoded; charset=UTF-8"
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, body)
	if err != nil {
		return providerkit.MapTransportError(err)
	}
	req.Header.Set("User-Agent", t.cfg.MobileUserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	ref := t.cfg.MobileBaseURL + "/" + strings.TrimLeft(refererPath, "/")
	req.Header.Set("Referer", ref)
	if method != http.MethodGet {
		req.Header.Set("Origin", t.cfg.MobileBaseURL)
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		if ck := t.currentCK(); ck != "" {
			req.Header.Set("X-CSRF-TOKEN", ck)
		}
	}
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	req.Header.Set("Cookie", t.cookieHeader(requireAuth || t.SessionSnapshot().DBCL2 != ""))

	resp, err := t.client.Do(req)
	if err != nil {
		if _, ok := domain.AsDomainError(err); ok {
			return err
		}
		return providerkit.MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	t.mergeResponseCookies(resp)

	data, err := providerkit.ReadBounded(resp.Body, maxResponseBytes)
	if err != nil {
		return err
	}
	return t.decodeJSONOrError(resp, data, out)
}

func (t *HTTPTransport) doFrodoJSON(ctx context.Context, method, path string, query url.Values, out any) error {
	signedURL := BuildFrodoURL(t.cfg.FrodoBaseURL, method, path, query, t.cfg.FrodoAPIKey, t.cfg.FrodoAPISecret, t.now().Unix())
	req, err := http.NewRequestWithContext(ctx, method, signedURL, nil)
	if err != nil {
		return providerkit.MapTransportError(err)
	}
	req.Header.Set("User-Agent", t.cfg.FrodoUserAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	if ck := t.cookieHeader(t.SessionSnapshot().DBCL2 != ""); ck != "" {
		req.Header.Set("Cookie", ck)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		if _, ok := domain.AsDomainError(err); ok {
			return err
		}
		return providerkit.MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	t.mergeResponseCookies(resp)

	data, err := providerkit.ReadBounded(resp.Body, maxResponseBytes)
	if err != nil {
		return err
	}
	return t.decodeJSONOrError(resp, data, out)
}

func (t *HTTPTransport) doWebForm(ctx context.Context, baseURL, path, referer string, form url.Values, out any) ([]byte, error) {
	if form == nil {
		form = url.Values{}
	}
	if ck := t.currentCK(); ck != "" && form.Get("ck") == "" {
		form.Set("ck", ck)
	}
	baseURL = strings.TrimRight(defaultStr(baseURL, t.cfg.WebBaseURL), "/")
	fullURL := baseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, providerkit.MapTransportError(err)
	}
	req.Header.Set("User-Agent", t.cfg.UserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	req.Header.Set("Origin", baseURL)
	req.Header.Set("Referer", defaultStr(referer, baseURL+"/"))
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	if ck := t.currentCK(); ck != "" {
		req.Header.Set("X-CSRF-TOKEN", ck)
	}
	req.Header.Set("Cookie", t.cookieHeader(true))

	resp, err := t.client.Do(req)
	if err != nil {
		if _, ok := domain.AsDomainError(err); ok {
			return nil, err
		}
		return nil, providerkit.MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	t.mergeResponseCookies(resp)

	data, err := providerkit.ReadBounded(resp.Body, maxResponseBytes)
	if err != nil {
		return nil, err
	}
	if err := t.decodeJSONOrError(resp, data, out); err != nil {
		return data, err
	}
	return data, nil
}

func (t *HTTPTransport) doWebGet(ctx context.Context, fullURL, referer string, includeAuth bool) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, nil, providerkit.MapTransportError(err)
	}
	req.Header.Set("User-Agent", t.cfg.UserAgent)
	req.Header.Set("Accept", "application/json, text/html, */*")
	req.Header.Set("Referer", defaultStr(referer, t.cfg.WebBaseURL+"/"))
	if ck := t.cookieHeader(includeAuth); ck != "" {
		req.Header.Set("Cookie", ck)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		if _, ok := domain.AsDomainError(err); ok {
			return nil, nil, err
		}
		return nil, nil, providerkit.MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	t.mergeResponseCookies(resp)

	data, err := providerkit.ReadBounded(resp.Body, maxResponseBytes)
	if err != nil {
		return resp, nil, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		if isAntiBotRedirect(resp.Header.Get("Location")) {
			return resp, data, antiBotError("")
		}
	}
	if resp.StatusCode >= 400 {
		code, msg := extractDoubanAPIError(data)
		return resp, data, mapDoubanError(resp.StatusCode, code, msg, resp.Header, t.now().UTC())
	}
	return resp, data, nil
}

func (t *HTTPTransport) uploadWebImage(ctx context.Context, filename, mimeType string, payload []byte) (string, string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if ck := t.currentCK(); ck != "" {
		_ = mw.WriteField("ck", ck)
	}
	if filename == "" {
		filename = "image.jpg"
	}
	part, err := mw.CreateFormFile("image", filename)
	if err != nil {
		return "", "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to create multipart form")
	}
	if _, err := part.Write(payload); err != nil {
		return "", "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to write image bytes")
	}
	if err := mw.Close(); err != nil {
		return "", "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to finalize multipart form")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.cfg.WebBaseURL+"/j/upload", &buf)
	if err != nil {
		return "", "", providerkit.MapTransportError(err)
	}
	req.Header.Set("User-Agent", t.cfg.UserAgent)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", t.cfg.WebBaseURL)
	req.Header.Set("Referer", t.cfg.WebBaseURL+"/")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Cookie", t.cookieHeader(true))
	if mimeType != "" {
		req.Header.Set("X-Media-Mime", mimeType)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		if _, ok := domain.AsDomainError(err); ok {
			return "", "", err
		}
		return "", "", providerkit.MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	t.mergeResponseCookies(resp)

	data, err := providerkit.ReadBounded(resp.Body, maxResponseBytes)
	if err != nil {
		return "", "", err
	}
	var out struct {
		ID   any    `json:"id"`
		URL  string `json:"url"`
		Src  string `json:"src"`
		Pic  string `json:"pic"`
		R    int    `json:"r"`
		Err  string `json:"err"`
		Msg  string `json:"msg"`
		Code int    `json:"code"`
	}
	if err := t.decodeJSONOrError(resp, data, &out); err != nil {
		return "", "", err
	}
	imgURL := defaultStr(out.URL, defaultStr(out.Src, out.Pic))
	id := defaultStr(flexString(out.ID), imgURL)
	if id == "" && imgURL == "" {
		return "", "", domain.WrapError(domain.ErrUpstreamTemporary, "Douban upload response missing media URL")
	}
	return id, imgURL, nil
}

func (t *HTTPTransport) decodeJSONOrError(resp *http.Response, data []byte, out any) error {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		loc := resp.Header.Get("Location")
		if isAntiBotRedirect(loc) {
			return antiBotError("")
		}
		if isLoginRedirect(loc) {
			return domain.WrapError(domain.ErrAuthRequired, "Douban redirected to login page")
		}
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '<' {
		lower := strings.ToLower(string(trimmed))
		if strings.Contains(lower, "sec.douban.com") || strings.Contains(lower, "captcha") {
			return antiBotError("")
		}
	}
	if resp.StatusCode >= 400 {
		code, msg := extractDoubanAPIError(trimmed)
		return mapDoubanError(resp.StatusCode, code, msg, resp.Header, t.now().UTC())
	}
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if code, msg, failed := checkDoubanJSONError(trimmed); failed {
			return mapDoubanError(resp.StatusCode, code, msg, resp.Header, t.now().UTC())
		}
		if out != nil {
			if err := json.Unmarshal(trimmed, out); err != nil {
				return domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON payload from Douban")
			}
		}
	}
	return nil
}

func checkDoubanJSONError(trimmed []byte) (int, string, bool) {
	var env struct {
		Code             int    `json:"code"`
		R                *int   `json:"r"`
		Msg              string `json:"msg"`
		Message          string `json:"message"`
		LocalizedMessage string `json:"localized_message"`
		Error            string `json:"error"`
		Err              string `json:"err"`
		CaptchaID        string `json:"captcha_id"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return 0, "", false
	}
	msg := defaultStr(env.LocalizedMessage, defaultStr(env.Msg, defaultStr(env.Message, defaultStr(env.Error, env.Err))))
	if env.CaptchaID != "" {
		return 1212, defaultStr(msg, "captcha required"), true
	}
	if env.Code != 0 {
		return env.Code, msg, true
	}
	if env.R != nil && *env.R == 1 {
		return 0, defaultStr(msg, "Douban rejected request (r=1)"), true
	}
	if env.Error != "" && env.R == nil {
		return 0, env.Error, true
	}
	return 0, "", false
}

func extractDoubanAPIError(data []byte) (int, string) {
	code, msg, ok := checkDoubanJSONError(data)
	if ok {
		return code, msg
	}
	return 0, ""
}

func (t *HTTPTransport) workBaseURL(cat string) string {
	switch normalizeWorkCategory(cat) {
	case "book":
		return t.cfg.BookBaseURL
	case "music":
		return t.cfg.MusicBaseURL
	default:
		return t.cfg.MovieBaseURL
	}
}

func isPNGBytes(data []byte) bool {
	return len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n"
}

func shouldFallbackFrodo(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, domain.ErrNotFound) ||
		errors.Is(err, domain.ErrRateLimited) ||
		errors.Is(err, domain.ErrUpstreamTemporary)
}

var (
	reDoumailItem     = regexp.MustCompile(`(?s)<li[^>]*>.*?data-id="(\d+)".*?data-sname="([^"]*)".*?</li>`)
	reDoumailChat     = regexp.MustCompile(`(?s)<div[^>]*class="[^"]*\bchat\b[^"]*"[^>]*data="(\d+)"[^>]*>(.*?)</div>\s*</div>`)
	reDoumailTime     = regexp.MustCompile(`class="time"[^>]*>([^<]+)<`)
	reDoumailContent  = regexp.MustCompile(`(?s)<p[^>]*>(.*?)</p>`)
	reHTMLTags        = regexp.MustCompile(`<[^>]+>`)
	reHTMLBreak       = regexp.MustCompile(`(?i)<br\s*/?>`)
	reHTMLCloseBlock  = regexp.MustCompile(`(?i)</(?:p|div|li|blockquote|h[1-6])>`)
	reHTMLImg         = regexp.MustCompile(`(?is)<img[^>]+src=["']([^"']+)["'][^>]*>`)
	reBlacklistPeople = regexp.MustCompile(`/people/([^/"']+)/`)
)

func htmlToMarkdown(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	s := reHTMLImg.ReplaceAllString(raw, "![]($1)\n")
	s = reHTMLBreak.ReplaceAllString(s, "\n")
	s = reHTMLCloseBlock.ReplaceAllString(s, "\n\n")
	s = reHTMLTags.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	lines := strings.Split(s, "\n")
	var out []string
	for _, line := range lines {
		out = append(out, strings.TrimSpace(line))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func buildDraftJSBlocks(text string) string {
	lines := strings.Split(text, "\n")
	blocks := make([]map[string]any, 0, len(lines))
	for i, line := range lines {
		blocks = append(blocks, map[string]any{
			"key":               fmt.Sprintf("a%x", i),
			"text":              line,
			"type":              "unstyled",
			"depth":             0,
			"inlineStyleRanges": []any{},
			"entityRanges":      []any{},
			"data":              map[string]any{},
		})
	}
	raw, _ := json.Marshal(map[string]any{
		"blocks":    blocks,
		"entityMap": map[string]any{},
	})
	return string(raw)
}
