package xiaohongshupersonal

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
)

const (
	maxXHSMediaBytes  = maxXiaohongshuMediaBytes
	maxCachedXSecToks = 1024
)

var dsValuePattern = regexp.MustCompile(`function\s+getdss\s*\(\s*\)\s*\{\s*return\s+['"](\d+)['"]`)

// HTTPTransport implements Transport against Xiaohongshu Web, Creator Center,
// and an optional rnote.dev-compatible data gateway (inspired by mom-index).
type HTTPTransport struct {
	cfg        Config
	client     *http.Client
	customHTTP bool
	signer     RequestSigner
	session    *SessionManager
	now        func() time.Time

	mu             sync.RWMutex
	cookies        map[string]string
	b1             string
	webSSK         string
	dslPair        string
	deviceTag      string
	visitorSession string
	sskKeyPair     *SSKKeyPair
	webSecTigaFn   WebSecTigaFunc
	selfID         string
	selfProfile    UserProfile
	xsecTokens     map[string]string
	xsecOrder      []string
}

type transportStateSnapshot struct {
	cookies        map[string]string
	b1             string
	webSSK         string
	dslPair        string
	deviceTag      string
	visitorSession string
	sskKeyPair     *SSKKeyPair
	selfID         string
	selfProfile    UserProfile
}

func (h *HTTPTransport) safeMediaClient() *http.Client {
	if h.customHTTP {
		return h.client
	}
	return nil
}

func (h *HTTPTransport) snapshotState() transportStateSnapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	cp := make(map[string]string, len(h.cookies))
	for k, v := range h.cookies {
		cp[k] = v
	}
	return transportStateSnapshot{
		cookies:        cp,
		b1:             h.b1,
		webSSK:         h.webSSK,
		dslPair:        h.dslPair,
		deviceTag:      h.deviceTag,
		visitorSession: h.visitorSession,
		sskKeyPair:     h.sskKeyPair,
		selfID:         h.selfID,
		selfProfile:    h.selfProfile,
	}
}

func (h *HTTPTransport) restoreState(s transportStateSnapshot) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cookies = s.cookies
	h.b1 = s.b1
	h.webSSK = s.webSSK
	h.dslPair = s.dslPair
	h.deviceTag = s.deviceTag
	h.visitorSession = s.visitorSession
	h.sskKeyPair = s.sskKeyPair
	h.selfID = s.selfID
	h.selfProfile = s.selfProfile
}

// NewHTTPTransport creates a live signed HTTP transport for xiaohongshu.personal_web.
func NewHTTPTransport(cfg Config, client *http.Client, signer RequestSigner, now func() time.Time) *HTTPTransport {
	if client == nil {
		client = newDefaultHTTPClient()
	} else if client.Transport == nil {
		cloned := *client
		cloned.Transport = newDefaultHTTPClient().Transport
		client = &cloned
	}
	cryptoCfg := DefaultCryptoConfig()
	if cfg.SDKVersion != "" {
		cryptoCfg.SDKVersion = cfg.SDKVersion
	}
	if cfg.WebBuild != "" {
		cryptoCfg.WebBuild = cfg.WebBuild
	}
	if signer == nil {
		signer = NewXhshowSigner(cryptoCfg)
	}
	if now == nil {
		now = time.Now
	}
	cookies := parseCookieHeader(cfg.Cookie)
	if cfg.A1 != "" {
		cookies["a1"] = cfg.A1
	}
	if cfg.WebSession != "" {
		cookies["web_session"] = cfg.WebSession
	}
	if cfg.B1 != "" {
		cookies["b1"] = cfg.B1
	}
	if cookies["a1"] == "" {
		cookies["a1"] = GenerateA1(now())
	}
	if cookies["webId"] == "" {
		cookies["webId"] = GenerateWebID(cookies["a1"])
	}
	initUID := defaultStr(strings.TrimSpace(cfg.UserID), strings.TrimSpace(cookies["x-user-id-creator.xiaohongshu.com"]))
	return &HTTPTransport{
		cfg:          cfg,
		client:       client,
		signer:       signer,
		session:      NewSessionManager(cryptoCfg, now()),
		now:          now,
		cookies:      cookies,
		b1:           cfg.B1,
		webSSK:       cfg.WebSSK,
		webSecTigaFn: EvalWebSecTigaGoja,
		selfID:       initUID,
		selfProfile:  UserProfile{UserID: initUID},
		xsecTokens:   make(map[string]string),
	}
}

// SetWebSecTigaFunc overrides the dynamic scripting evaluator used during QR login.
func (h *HTTPTransport) SetWebSecTigaFunc(fn WebSecTigaFunc) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if fn == nil {
		h.webSecTigaFn = EvalWebSecTigaGoja
		return
	}
	h.webSecTigaFn = fn
}

func (h *HTTPTransport) selfUserID() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.selfID
}

func (h *HTTPTransport) lastSelfProfile() UserProfile {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.selfProfile
}

func (h *HTTPTransport) recordSelfProfile(prof UserProfile) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if uid := strings.TrimSpace(prof.UserID); uid != "" {
		h.selfID = uid
		h.selfProfile.UserID = uid
	} else if h.selfID != "" && h.selfProfile.UserID == "" {
		h.selfProfile.UserID = h.selfID
	}
	if red := strings.TrimSpace(prof.RedID); red != "" {
		h.selfProfile.RedID = red
	}
	if nick := strings.TrimSpace(prof.Nickname); nick != "" {
		h.selfProfile.Nickname = nick
	}
	if desc := strings.TrimSpace(prof.Desc); desc != "" {
		h.selfProfile.Desc = desc
	}
	if av := strings.TrimSpace(prof.AvatarURL); av != "" {
		h.selfProfile.AvatarURL = av
	}
	if prof.FollowerCount > 0 {
		h.selfProfile.FollowerCount = prof.FollowerCount
	}
	if prof.FollowingCount > 0 {
		h.selfProfile.FollowingCount = prof.FollowingCount
	}
	if prof.LikedCount > 0 {
		h.selfProfile.LikedCount = prof.LikedCount
	}
	if prof.CollectedCount > 0 {
		h.selfProfile.CollectedCount = prof.CollectedCount
	}
}

func (h *HTTPTransport) cacheNoteToken(note Note) {
	if note.NoteID == "" || note.XSecToken == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.xsecTokens == nil {
		h.xsecTokens = make(map[string]string)
	}
	if _, exists := h.xsecTokens[note.NoteID]; !exists {
		h.xsecOrder = append(h.xsecOrder, note.NoteID)
		for len(h.xsecOrder) > maxCachedXSecToks {
			evict := h.xsecOrder[0]
			h.xsecOrder = h.xsecOrder[1:]
			delete(h.xsecTokens, evict)
		}
	}
	h.xsecTokens[note.NoteID] = note.XSecToken
}

func (h *HTTPTransport) lookupXSecToken(noteID string) string {
	if noteID == "" {
		return ""
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.xsecTokens[noteID]
}

func (h *HTTPTransport) SetCredentials(_ context.Context, creds Credentials) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.TrimSpace(creds.Cookie) != "" {
		for k, v := range parseCookieHeader(creds.Cookie) {
			h.cookies[k] = v
		}
		h.selfID = ""
		h.selfProfile = UserProfile{}
		h.visitorSession = ""
	}
	if strings.TrimSpace(creds.A1) != "" {
		h.cookies["a1"] = strings.TrimSpace(creds.A1)
	}
	if strings.TrimSpace(creds.WebSession) != "" {
		h.cookies["web_session"] = strings.TrimSpace(creds.WebSession)
		h.selfID = ""
		h.selfProfile = UserProfile{}
		h.visitorSession = ""
	}
	if strings.TrimSpace(creds.B1) != "" {
		b1 := strings.TrimSpace(creds.B1)
		h.cookies["b1"] = b1
		h.b1 = b1
	}
	if strings.TrimSpace(creds.WebSSK) != "" {
		h.webSSK = strings.TrimSpace(creds.WebSSK)
	}
	if uid := strings.TrimSpace(creds.UserID); uid != "" {
		h.selfID = uid
		h.selfProfile.UserID = uid
	} else if h.selfID == "" {
		if cuid := strings.TrimSpace(h.cookies["x-user-id-creator.xiaohongshu.com"]); cuid != "" {
			h.selfID = cuid
			h.selfProfile.UserID = cuid
		}
	}
	if h.cookies["a1"] == "" {
		h.cookies["a1"] = GenerateA1(h.now())
	}
	if h.cookies["webId"] == "" {
		h.cookies["webId"] = GenerateWebID(h.cookies["a1"])
	}
	return nil
}

// ExportCredentials returns a snapshot of the current cookies, web_session, a1, b1, webSsk, and user_id.
// An anonymous visitor web_session minted during login/activate is never exported as authenticated.
func (h *HTTPTransport) ExportCredentials() Credentials {
	snap := h.snapshotCookies()
	h.mu.RLock()
	b1 := h.b1
	webSSK := h.webSSK
	visitor := h.visitorSession
	selfID := h.selfID
	h.mu.RUnlock()
	if b1 == "" {
		b1 = snap["b1"]
	}
	ws := snap["web_session"]
	if visitor != "" && ws == visitor {
		ws = ""
	}
	return Credentials{
		Cookie:     h.cookieString(snap),
		WebSession: ws,
		A1:         snap["a1"],
		B1:         b1,
		WebSSK:     webSSK,
		UserID:     selfID,
	}
}

func parseCookieHeader(raw string) map[string]string {
	out := make(map[string]string)
	for _, part := range strings.Split(raw, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && k != "" {
			out[k] = v
		}
	}
	return out
}

func (h *HTTPTransport) snapshotCookies() map[string]string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	cp := make(map[string]string, len(h.cookies))
	for k, v := range h.cookies {
		cp[k] = v
	}
	return cp
}

func (h *HTTPTransport) cookieString(cookies map[string]string) string {
	keys := make([]string, 0, len(cookies))
	for k := range cookies {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+cookies[k])
	}
	return strings.Join(parts, "; ")
}

func (h *HTTPTransport) mergeSetCookies(hdr http.Header) {
	if hdr == nil || len(hdr.Values("Set-Cookie")) == 0 {
		return
	}
	parsed := (&http.Response{Header: hdr}).Cookies()
	if len(parsed) == 0 {
		return
	}
	now := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, sc := range parsed {
		name := strings.TrimSpace(sc.Name)
		if name == "" {
			continue
		}
		if sc.MaxAge < 0 || (!sc.Expires.IsZero() && !now.Before(sc.Expires)) || (sc.MaxAge == 0 && strings.TrimSpace(sc.Value) == "") {
			continue
		}
		if name == "web_session" && strings.TrimSpace(sc.Value) == "" && h.cookies["web_session"] != "" {
			continue
		}
		h.cookies[name] = sc.Value
	}
}

func (h *HTTPTransport) pickSignFormat(uri string) string {
	fmtCfg := strings.ToLower(strings.TrimSpace(h.cfg.SignFormat))
	if fmtCfg == "xys" || fmtCfg == "xyw" {
		return fmtCfg
	}
	// Auto mode matches Cloxl/xhshow guidance: data-fetching endpoints use XYW_.
	switch uri {
	case "/api/sns/web/v1/user_posted", "/api/sns/web/v1/user/otherinfo":
		return "xyw"
	default:
		return "xys"
	}
}

func needsXRap(uri string) bool {
	switch uri {
	case "/api/sns/web/v1/feed", "/api/sns/web/v1/homefeed", "/api/sns/web/v1/search/notes", "/web_api/sns/v2/note":
		return true
	default:
		return false
	}
}

type signedRequestOptions struct {
	mnsProfile   string
	tier         string
	signFormat   string
	omitB1       bool
	omitTrace    bool
	skipSSK      bool
	extraHeaders map[string]string
}

func (h *HTTPTransport) doSigned(ctx context.Context, method, baseURL, uri string, params map[string]any, payload any, out any) error {
	return h.doSignedWithOptions(ctx, method, baseURL, uri, params, payload, out, signedRequestOptions{})
}

func (h *HTTPTransport) doSignedWithOptions(ctx context.Context, method, baseURL, uri string, params map[string]any, payload any, out any, opts signedRequestOptions) error {
	cookies := h.snapshotCookies()
	h.mu.RLock()
	selfID := h.selfID
	b1 := h.b1
	webSSK := h.webSSK
	dslPair := h.dslPair
	deviceTag := h.deviceTag
	h.mu.RUnlock()
	if opts.skipSSK {
		webSSK = ""
	}

	var host string
	if parsedBase, pErr := url.Parse(baseURL); pErr == nil {
		host = parsedBase.Host
	}

	signFmt := strings.TrimSpace(opts.signFormat)
	if signFmt == "" {
		signFmt = h.pickSignFormat(uri)
	}

	sigHdr, err := h.signer.SignHeaders(SignHeadersRequest{
		Method:     method,
		Host:       host,
		URI:        uri,
		Cookies:    cookies,
		Params:     params,
		Payload:    payload,
		Timestamp:  h.now(),
		Session:    h.session,
		SignFormat: signFmt,
		UserID:     selfID,
		XRap:       needsXRap(uri),
		ExplicitB1: b1,
		Tier:       opts.tier,
		MNSProfile: opts.mnsProfile,
		DeviceTag:  deviceTag,
		WebSSK:     webSSK,
		DSLPair:    dslPair,
		OmitB1:     opts.omitB1,
		OmitTrace:  opts.omitTrace,
	})
	if err != nil {
		return err
	}

	fullURL := strings.TrimRight(baseURL, "/") + uri
	if method == http.MethodGet && len(params) > 0 {
		fullURL, err = BuildURL(fullURL, params)
		if err != nil {
			return err
		}
	}

	var bodyReader io.Reader
	if method == http.MethodPost {
		raw, err := marshalCompactNoEscape(defaultObj(payload))
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, "failed to encode Xiaohongshu request body")
		}
		bodyReader = strings.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, "invalid Xiaohongshu request")
	}
	origin := strings.TrimRight(h.cfg.WebBaseURL, "/")
	if origin == "" {
		origin = defaultWebBaseURL
	}
	req.Header.Set("User-Agent", h.cfg.UserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", origin+"/")
	req.Header.Set("Cookie", h.cookieString(cookies))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json;charset=UTF-8")
	}
	for k, vs := range sigHdr {
		for _, v := range vs {
			req.Header.Set(k, v)
		}
	}
	for k, v := range opts.extraHeaders {
		req.Header.Set(k, v)
	}

	resp, err := h.client.Do(req)
	if err != nil {
		return wrapTransportError(method+" "+uri, err)
	}
	defer func() { _ = resp.Body.Close() }()
	h.mergeSetCookies(resp.Header)

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return wrapTransportError("read "+uri, err)
	}

	var env struct {
		Success bool   `json:"success"`
		Code    int    `json:"code"`
		Msg     string `json:"msg"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &env)
	msg := defaultStr(env.Msg, env.Message)
	if resp.StatusCode >= 400 || (len(bytes.TrimSpace(raw)) > 0 && env.Code != 0) {
		return mapAPIError(resp.StatusCode, env.Code, msg, resp.Header, h.now())
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON payload from Xiaohongshu")
		}
	}
	return nil
}

func (h *HTTPTransport) doPlainGet(ctx context.Context, fullURL string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", h.cfg.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	cookies := h.snapshotCookies()
	if len(cookies) > 0 {
		req.Header.Set("Cookie", h.cookieString(cookies))
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()
	h.mergeSetCookies(resp.Header)
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
}

func (h *HTTPTransport) doPlainPost(ctx context.Context, baseURL, uri string, payload any) {
	body, err := marshalCompactNoEscape(defaultObj(payload))
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+uri, strings.NewReader(body))
	if err != nil {
		return
	}
	origin := strings.TrimRight(h.cfg.WebBaseURL, "/")
	if origin == "" {
		origin = defaultWebBaseURL
	}
	req.Header.Set("User-Agent", h.cfg.UserAgent)
	req.Header.Set("Content-Type", "application/json;charset=UTF-8")
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", origin+"/")
	cookies := h.snapshotCookies()
	if len(cookies) > 0 {
		req.Header.Set("Cookie", h.cookieString(cookies))
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()
	h.mergeSetCookies(resp.Header)
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 256<<10))
}

func randomUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "00000000-0000-4000-8000-000000000000"
	}
	b[6] = (b[6] & 0x0F) | 0x40
	b[8] = (b[8] & 0x3F) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func (h *HTTPTransport) extractScriptingBody(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		Data   string `json:"data"`
		Script string `json:"script"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		return strings.TrimSpace(defaultStr(obj.Data, obj.Script))
	}
	return ""
}

func (h *HTTPTransport) bootstrapColdLogin(ctx context.Context) (*SSKKeyPair, error) {
	webBuild := h.cfg.WebBuild
	if webBuild == "" {
		webBuild = DefaultCryptoConfig().WebBuild
	}
	kp, err := GenerateSSKKeyPair()
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	for _, k := range []string{"web_session", "secure_session", "id_token", "websectiga", "sec_poison_id", "gid"} {
		delete(h.cookies, k)
	}
	if h.cookies["a1"] == "" {
		h.cookies["a1"] = GenerateA1(h.now())
	}
	if h.cookies["webId"] == "" {
		h.cookies["webId"] = GenerateWebID(h.cookies["a1"])
	}
	h.cookies["webBuild"] = webBuild
	h.cookies["xsecappid"] = "xhs-pc-web"
	h.cookies["loadts"] = strconv.FormatInt(h.now().UnixMilli(), 10)
	h.selfID = ""
	h.selfProfile = UserProfile{}
	h.visitorSession = ""
	h.webSSK = ""
	h.dslPair = ""
	h.sskKeyPair = kp
	secFn := h.webSecTigaFn
	h.mu.Unlock()

	webBase := strings.TrimRight(h.cfg.WebBaseURL, "/")
	secBase := strings.TrimRight(h.cfg.SecBaseURL, "/")
	pageURL := webBase + "/explore"

	// 1. Warm up web pages to collect abRequestId / initial cookies.
	h.doPlainGet(ctx, webBase+"/")
	h.doPlainGet(ctx, pageURL)

	// 2. Best-effort security beacon.
	h.doPlainPost(ctx, secBase, "/api/p/pj", map[string]any{})

	// 3. Initial security config (MNS 0201, omit b1).
	_ = h.doSignedWithOptions(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/redcaptcha/v2/getconfig", nil, map[string]any{}, nil, signedRequestOptions{
		mnsProfile: "security_initial",
		omitB1:     true,
		skipSSK:    true,
	})

	// 4. Fetch _dsl challenge via scripting API (fallback GET /api/sec/v1/ds).
	var dsResp struct {
		Data json.RawMessage `json:"data"`
	}
	if err := h.doSignedWithOptions(ctx, http.MethodPost, secBase, "/api/sec/v1/scripting", nil, map[string]any{
		"callFrom": "web",
		"callback": "",
		"type":     "ds",
		"appId":    "xhs-pc-web",
	}, &dsResp, signedRequestOptions{
		mnsProfile: "security_initial",
		omitB1:     true,
		skipSSK:    true,
	}); err == nil {
		scriptText := h.extractScriptingBody(dsResp.Data)
		if m := dsValuePattern.FindStringSubmatch(scriptText); len(m) == 2 {
			h.mu.Lock()
			h.dslPair = fmt.Sprintf("%d;%s", h.now().UnixMilli(), m[1])
			h.mu.Unlock()
		}
	}
	h.mu.RLock()
	hasDSL := h.dslPair != ""
	h.mu.RUnlock()
	if !hasDSL {
		var dsFallback struct {
			Data struct {
				DS    string `json:"ds"`
				DSL   string `json:"_dsl"`
				DSLLT string `json:"dsllt"`
			} `json:"data"`
		}
		if err := h.doSignedWithOptions(ctx, http.MethodGet, secBase, "/api/sec/v1/ds", map[string]any{"appId": "xhs-pc-web"}, nil, &dsFallback, signedRequestOptions{
			mnsProfile: "security_initial",
			omitB1:     true,
			skipSSK:    true,
		}); err == nil {
			dsl := defaultStr(dsFallback.Data.DSL, dsFallback.Data.DS)
			if dsl != "" {
				dsllt := defaultStr(dsFallback.Data.DSLLT, strconv.FormatInt(h.now().UnixMilli(), 10))
				h.mu.Lock()
				h.dslPair = dsllt + ";" + dsl
				h.mu.Unlock()
			}
		}
	}

	// 5. Security bootstrap source (MNS 0201, omit trace).
	_ = h.doSignedWithOptions(ctx, http.MethodPost, secBase, "/api/sec/v1/sbtsource", nil, map[string]any{"type": "xhs-pc-web"}, nil, signedRequestOptions{
		mnsProfile: "security_initial",
		omitB1:     true,
		omitTrace:  true,
		skipSSK:    true,
	})

	// 6. Dynamic websectiga scripting challenge evaluated in sandboxed goja VM (MNS 0101).
	var wtResp struct {
		Data json.RawMessage `json:"data"`
	}
	if err := h.doSignedWithOptions(ctx, http.MethodPost, secBase, "/api/sec/v1/scripting", nil, map[string]any{
		"callFrom": "web",
		"callback": "seccallback",
	}, &wtResp, signedRequestOptions{
		mnsProfile: "security_callback",
		omitB1:     true,
		skipSSK:    true,
	}); err == nil {
		scriptText := h.extractScriptingBody(wtResp.Data)
		if scriptText != "" && secFn != nil {
			token, evalErr := secFn(ctx, scriptText, pageURL, h.cfg.UserAgent)
			if evalErr == nil && strings.TrimSpace(token) != "" {
				h.mu.Lock()
				h.cookies["websectiga"] = strings.TrimSpace(token)
				if h.cookies["sec_poison_id"] == "" {
					h.cookies["sec_poison_id"] = randomUUIDv4()
				}
				h.mu.Unlock()
			}
		}
	}

	// 7. Activate visitor session & perform ephemeral X25519 webSsk handshake (MNS 0101).
	var activateResp struct {
		Data struct {
			Session         string `json:"session"`
			SSK             string `json:"ssk"`
			EncSSK          string `json:"enc_ssk"`
			WebSSK          string `json:"web_ssk"`
			ServerPublicKey string `json:"server_public_key"`
		} `json:"data"`
	}
	if err := h.doSignedWithOptions(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/login/activate", nil, map[string]any{
		"client_public_key_base64": kp.PublicB64,
	}, &activateResp, signedRequestOptions{
		mnsProfile: "activate",
		omitB1:     true,
		skipSSK:    true,
	}); err == nil {
		encSSK := defaultStr(activateResp.Data.SSK, defaultStr(activateResp.Data.EncSSK, activateResp.Data.WebSSK))
		var decryptedSSK string
		if encSSK != "" {
			if ssk, decErr := kp.DecryptSSK(encSSK, activateResp.Data.ServerPublicKey); decErr == nil {
				decryptedSSK = ssk
			}
		}
		h.mu.Lock()
		if activateResp.Data.Session != "" {
			h.cookies["web_session"] = activateResp.Data.Session
		}
		if ws := h.cookies["web_session"]; ws != "" {
			h.visitorSession = ws
		}
		if decryptedSSK != "" {
			h.webSSK = decryptedSSK
		}
		h.mu.Unlock()
	}

	// 8. Register DES-ECB webprofile fingerprint to obtain gid (MNS 0301, with b1, omit trace).
	h.mu.RLock()
	b1Val := h.b1
	h.mu.RUnlock()
	if wpBody, wpErr := BuildWebProfilePayload(WebProfileRequest{
		Cookies:   h.snapshotCookies(),
		UserAgent: h.cfg.UserAgent,
		PageURL:   pageURL,
		WebBuild:  webBuild,
		Timestamp: h.now(),
		B1:        b1Val,
	}); wpErr == nil {
		var wpResp struct {
			Data struct {
				GID string `json:"gid"`
			} `json:"data"`
		}
		if err := h.doSignedWithOptions(ctx, http.MethodPost, secBase, "/api/sec/v1/shield/webprofile", nil, wpBody, &wpResp, signedRequestOptions{
			mnsProfile: "webprofile",
			omitTrace:  true,
		}); err == nil && strings.TrimSpace(wpResp.Data.GID) != "" {
			h.mu.Lock()
			h.cookies["gid"] = strings.TrimSpace(wpResp.Data.GID)
			h.mu.Unlock()
		}
	}

	return kp, nil
}

func (h *HTTPTransport) CreateQRCode(ctx context.Context) (QRChallenge, error) {
	if _, err := h.bootstrapColdLogin(ctx); err != nil {
		return QRChallenge{}, err
	}

	var resp struct {
		Data struct {
			QRID string `json:"qr_id"`
			Code string `json:"code"`
			URL  string `json:"url"`
		} `json:"data"`
	}
	if err := h.doSignedWithOptions(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/login/qrcode/create", nil, map[string]any{"qr_type": 1}, &resp, signedRequestOptions{
		mnsProfile: "qrcode_create",
		omitB1:     true,
	}); err != nil {
		return QRChallenge{}, err
	}
	return QRChallenge{
		QRID:      resp.Data.QRID,
		Code:      resp.Data.Code,
		URL:       resp.Data.URL,
		ExpiresAt: h.now().UTC().Add(5 * time.Minute),
	}, nil
}

func (h *HTTPTransport) CheckQRCode(ctx context.Context, qrID, code string) (QRStatus, error) {
	// Split polling: poll /api/qrcode/userinfo first; only hit /qrcode/status once
	// when codeStatus == 2 (confirmed) so we don't trip QR status rate limits.
	var pollResp struct {
		Data struct {
			CodeStatusSnake *int   `json:"code_status"`
			CodeStatusCamel *int   `json:"codeStatus"`
			UserID          string `json:"user_id"`
			UserIDCamel     string `json:"userId"`
			Nickname        string `json:"nickname"`
		} `json:"data"`
	}
	pollErr := h.doSignedWithOptions(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/qrcode/userinfo", nil, map[string]any{
		"qrId": qrID,
		"code": code,
	}, &pollResp, signedRequestOptions{
		mnsProfile: "qrcode_poll",
	})
	if pollErr != nil && !errors.Is(pollErr, domain.ErrNotFound) {
		return QRStatus{}, pollErr
	}
	if pollErr == nil {
		statusPtr := pollResp.Data.CodeStatusCamel
		if statusPtr == nil {
			statusPtr = pollResp.Data.CodeStatusSnake
		}
		if statusPtr != nil && *statusPtr != 2 {
			return h.buildQRStatus(*statusPtr, "", "", "", "", ""), nil
		}
	}

	h.mu.RLock()
	kp := h.sskKeyPair
	h.mu.RUnlock()

	params := map[string]any{"qr_id": qrID, "code": code}
	if kp != nil && kp.PublicB64 != "" {
		params["client_public_key_base64"] = kp.PublicB64
	}
	var resp struct {
		Data struct {
			CodeStatus      int    `json:"code_status"`
			UserID          string `json:"user_id"`
			UserIDCamel     string `json:"userId"`
			Session         string `json:"session"`
			SSK             string `json:"ssk"`
			EncSSK          string `json:"enc_ssk"`
			WebSSK          string `json:"web_ssk"`
			ServerPublicKey string `json:"server_public_key"`
			Nickname        string `json:"nickname"`
			LoginInfo       struct {
				UserID          string `json:"user_id"`
				UserIDCamel     string `json:"userId"`
				Session         string `json:"session"`
				SecureSession   string `json:"secure_session"`
				SSK             string `json:"ssk"`
				EncSSK          string `json:"enc_ssk"`
				WebSSK          string `json:"web_ssk"`
				ServerPublicKey string `json:"server_public_key"`
				Nickname        string `json:"nickname"`
			} `json:"login_info"`
		} `json:"data"`
	}
	if err := h.doSignedWithOptions(ctx, http.MethodGet, h.cfg.APIBaseURL, "/api/sns/web/v1/login/qrcode/status", params, nil, &resp, signedRequestOptions{
		mnsProfile:   "qrcode_poll",
		extraHeaders: map[string]string{"x-login-mode": ""},
	}); err != nil {
		return QRStatus{}, err
	}

	pollUID := defaultStr(strings.TrimSpace(pollResp.Data.UserID), strings.TrimSpace(pollResp.Data.UserIDCamel))
	userID := defaultStr(
		strings.TrimSpace(resp.Data.LoginInfo.UserID),
		defaultStr(
			strings.TrimSpace(resp.Data.LoginInfo.UserIDCamel),
			defaultStr(
				strings.TrimSpace(resp.Data.UserID),
				defaultStr(strings.TrimSpace(resp.Data.UserIDCamel), pollUID),
			),
		),
	)
	nickname := defaultStr(
		strings.TrimSpace(resp.Data.LoginInfo.Nickname),
		defaultStr(strings.TrimSpace(resp.Data.Nickname), strings.TrimSpace(pollResp.Data.Nickname)),
	)
	authSession := defaultStr(strings.TrimSpace(resp.Data.LoginInfo.Session), strings.TrimSpace(resp.Data.Session))
	decryptedSSK := ""
	if resp.Data.CodeStatus == 2 {
		encSSK := defaultStr(
			resp.Data.LoginInfo.SSK,
			defaultStr(
				resp.Data.LoginInfo.EncSSK,
				defaultStr(
					resp.Data.LoginInfo.WebSSK,
					defaultStr(resp.Data.SSK, defaultStr(resp.Data.EncSSK, resp.Data.WebSSK)),
				),
			),
		)
		serverPub := defaultStr(resp.Data.LoginInfo.ServerPublicKey, resp.Data.ServerPublicKey)
		if encSSK != "" && kp != nil {
			if ssk, decErr := kp.DecryptSSK(encSSK, serverPub); decErr == nil {
				decryptedSSK = ssk
			}
		}
		h.mu.Lock()
		if authSession != "" {
			h.cookies["web_session"] = authSession
		}
		if resp.Data.LoginInfo.SecureSession != "" {
			h.cookies["secure_session"] = resp.Data.LoginInfo.SecureSession
		}
		h.visitorSession = ""
		// Always replace visitor web_ssk; clear it if qrcode/status did not issue a new authenticated SSK.
		h.webSSK = decryptedSSK
		if userID != "" {
			h.selfID = userID
		}
		h.mu.Unlock()
		h.recordSelfProfile(UserProfile{UserID: userID, Nickname: nickname})

		if prof, err := h.GetSelfInfo(ctx); err == nil {
			if prof.UserID != "" {
				userID = prof.UserID
			}
			if prof.Nickname != "" {
				nickname = prof.Nickname
			}
			h.recordSelfProfile(prof)
		}
		if nickname == "" && userID != "" {
			if uProf, err := h.GetUserInfo(ctx, userID); err == nil {
				if uProf.Nickname != "" {
					nickname = uProf.Nickname
				}
				h.recordSelfProfile(uProf)
			}
		}
	}
	return h.buildQRStatus(resp.Data.CodeStatus, authSession, resp.Data.LoginInfo.SecureSession, decryptedSSK, userID, nickname), nil
}

func (h *HTTPTransport) buildQRStatus(codeStatus int, loginSession, secureSession, webSSK, userID, nickname string) QRStatus {
	snap := h.snapshotCookies()
	h.mu.RLock()
	b1 := h.b1
	curSSK := h.webSSK
	visitor := h.visitorSession
	h.mu.RUnlock()
	if b1 == "" {
		b1 = snap["b1"]
	}
	if webSSK == "" && codeStatus == 2 {
		webSSK = curSSK
	}
	ws := defaultStr(loginSession, snap["web_session"])
	if codeStatus != 2 && visitor != "" && ws == visitor {
		ws = ""
	}
	return QRStatus{
		CodeStatus:    codeStatus,
		WebSession:    ws,
		SecureSession: defaultStr(secureSession, snap["secure_session"]),
		A1:            snap["a1"],
		B1:            b1,
		WebSSK:        webSSK,
		UserID:        userID,
		Nickname:      nickname,
		Cookie:        h.cookieString(snap),
	}
}

func (h *HTTPTransport) SendSMSCode(ctx context.Context, phone string) error {
	params := map[string]any{"phone": phone, "zone": "86", "type": "login"}
	return h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/api/sns/web/v2/login/send_code", params, nil, nil)
}

func (h *HTTPTransport) LoginSMSCode(ctx context.Context, phone, code string) (UserProfile, error) {
	var checkResp struct {
		Data struct {
			MobileToken string `json:"mobile_token"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/api/sns/web/v1/login/check_code", map[string]any{"phone": phone, "code": code, "zone": "86"}, nil, &checkResp); err != nil {
		return UserProfile{}, err
	}
	h.mu.Lock()
	kp := h.sskKeyPair
	if kp == nil {
		if gen, err := GenerateSSKKeyPair(); err == nil {
			kp = gen
			h.sskKeyPair = gen
		}
	}
	h.mu.Unlock()

	body := map[string]any{
		"phone":        phone,
		"mobile_token": checkResp.Data.MobileToken,
		"zone":         "86",
	}
	if kp != nil && kp.PublicB64 != "" {
		body["client_public_key_base64"] = kp.PublicB64
	}
	var loginResp struct {
		Data struct {
			UserID          string `json:"user_id"`
			Session         string `json:"session"`
			SSK             string `json:"ssk"`
			EncSSK          string `json:"enc_ssk"`
			ServerPublicKey string `json:"server_public_key"`
		} `json:"data"`
	}
	err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v2/login/code", nil, body, &loginResp)
	if errors.Is(err, domain.ErrNotFound) {
		err = h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/login/code", nil, body, &loginResp)
	}
	if err != nil {
		return UserProfile{}, err
	}
	encSSK := defaultStr(loginResp.Data.SSK, loginResp.Data.EncSSK)
	var decryptedSSK string
	if encSSK != "" && kp != nil {
		if ssk, decErr := kp.DecryptSSK(encSSK, loginResp.Data.ServerPublicKey); decErr == nil {
			decryptedSSK = ssk
		}
	}
	if loginResp.Data.Session != "" || decryptedSSK != "" {
		h.mu.Lock()
		if loginResp.Data.Session != "" {
			h.cookies["web_session"] = loginResp.Data.Session
			h.visitorSession = ""
		}
		if decryptedSSK != "" {
			h.webSSK = decryptedSSK
		}
		if loginResp.Data.UserID != "" {
			h.selfID = loginResp.Data.UserID
		}
		h.mu.Unlock()
	}
	return UserProfile{UserID: loginResp.Data.UserID}, nil
}

func (h *HTTPTransport) CheckSession(ctx context.Context) (bool, error) {
	prof, err := h.GetSelfInfo(ctx)
	if err != nil {
		return false, err
	}
	return prof.UserID != "", nil
}

func (h *HTTPTransport) Logout(_ context.Context) error {
	h.mu.Lock()
	for _, k := range []string{
		"web_session",
		"websectiga",
		"sec_poison_id",
		"gid",
		"customerClientId",
		"x-user-id-creator.xiaohongshu.com",
		"access-token-creator.xiaohongshu.com",
		"galaxy_creator_session_id",
	} {
		delete(h.cookies, k)
	}
	h.selfID = ""
	h.selfProfile = UserProfile{}
	h.visitorSession = ""
	h.webSSK = ""
	h.dslPair = ""
	h.sskKeyPair = nil
	h.mu.Unlock()
	return nil
}

func (h *HTTPTransport) fetchSelfProfileEndpoint(ctx context.Context, uri string, opts signedRequestOptions) (UserProfile, bool, error) {
	var resp struct {
		Data struct {
			UserID    string `json:"user_id"`
			RedID     string `json:"red_id"`
			Nickname  string `json:"nickname"`
			Desc      string `json:"desc"`
			Images    string `json:"images"`
			ImageB    string `json:"imageb"`
			Guest     bool   `json:"guest"`
			BasicInfo struct {
				UserID   string `json:"user_id"`
				RedID    string `json:"red_id"`
				Nickname string `json:"nickname"`
				Desc     string `json:"desc"`
				Images   string `json:"images"`
				ImageB   string `json:"imageb"`
			} `json:"basic_info"`
		} `json:"data"`
	}
	if err := h.doSignedWithOptions(ctx, http.MethodGet, h.cfg.APIBaseURL, uri, nil, nil, &resp, opts); err != nil {
		return UserProfile{}, false, err
	}
	if resp.Data.Guest {
		return UserProfile{}, true, nil
	}
	prof := UserProfile{
		UserID:    defaultStr(strings.TrimSpace(resp.Data.UserID), strings.TrimSpace(resp.Data.BasicInfo.UserID)),
		RedID:     defaultStr(strings.TrimSpace(resp.Data.RedID), strings.TrimSpace(resp.Data.BasicInfo.RedID)),
		Nickname:  defaultStr(strings.TrimSpace(resp.Data.Nickname), strings.TrimSpace(resp.Data.BasicInfo.Nickname)),
		Desc:      defaultStr(strings.TrimSpace(resp.Data.Desc), strings.TrimSpace(resp.Data.BasicInfo.Desc)),
		AvatarURL: defaultStr(strings.TrimSpace(resp.Data.Images), defaultStr(strings.TrimSpace(resp.Data.ImageB), defaultStr(strings.TrimSpace(resp.Data.BasicInfo.Images), strings.TrimSpace(resp.Data.BasicInfo.ImageB)))),
	}
	return prof, false, nil
}

func (h *HTTPTransport) GetSelfInfo(ctx context.Context) (UserProfile, error) {
	h.mu.RLock()
	hasSSK := strings.TrimSpace(h.webSSK) != ""
	knownID := strings.TrimSpace(h.selfID)
	h.mu.RUnlock()

	prof, guest, primaryErr := h.fetchSelfProfileEndpoint(ctx, "/api/sns/web/v2/user/me", signedRequestOptions{
		mnsProfile: "steadyContent",
	})
	if primaryErr == nil && !guest && (strings.TrimSpace(prof.UserID) != "" || strings.TrimSpace(prof.Nickname) != "") {
		h.recordSelfProfile(prof)
		return prof, nil
	}

	if (guest || primaryErr != nil) && hasSSK {
		retryProf, retryGuest, retryErr := h.fetchSelfProfileEndpoint(ctx, "/api/sns/web/v2/user/me", signedRequestOptions{
			mnsProfile: "steadyContent",
			skipSSK:    true,
		})
		if retryErr == nil && !retryGuest && (strings.TrimSpace(retryProf.UserID) != "" || strings.TrimSpace(retryProf.Nickname) != "") {
			h.mu.Lock()
			h.webSSK = ""
			h.mu.Unlock()
			h.recordSelfProfile(retryProf)
			return retryProf, nil
		}
		if retryGuest {
			guest = true
		}
	}

	if guest {
		return UserProfile{}, mapAPIError(http.StatusUnauthorized, -100, "guest session requires login", nil, h.now())
	}

	if !errors.Is(primaryErr, domain.ErrAuthRequired) {
		for _, opts := range []signedRequestOptions{
			{mnsProfile: "steadyContent", skipSSK: true},
			{signFormat: "xyw", skipSSK: true},
		} {
			fbProf, fbGuest, fbErr := h.fetchSelfProfileEndpoint(ctx, "/api/sns/web/v1/user/selfinfo", opts)
			if fbErr == nil && !fbGuest && (strings.TrimSpace(fbProf.UserID) != "" || strings.TrimSpace(fbProf.Nickname) != "") {
				h.recordSelfProfile(fbProf)
				return fbProf, nil
			}
			if errors.Is(fbErr, domain.ErrAuthRequired) {
				primaryErr = fbErr
				break
			}
		}
	}

	if !errors.Is(primaryErr, domain.ErrAuthRequired) && knownID != "" && h.hasSessionCookie() {
		if uProf, uErr := h.GetUserInfo(ctx, knownID); uErr == nil &&
			(strings.TrimSpace(uProf.Nickname) != "" || strings.TrimSpace(uProf.RedID) != "") {
			uProf.UserID = defaultStr(strings.TrimSpace(uProf.UserID), knownID)
			h.recordSelfProfile(uProf)
			return uProf, nil
		}
	}

	if primaryErr != nil {
		return UserProfile{}, primaryErr
	}
	if knownID != "" {
		return UserProfile{UserID: knownID}, nil
	}
	return UserProfile{}, nil
}

func (h *HTTPTransport) UpdateSelfProfile(ctx context.Context, displayName, bio, avatarURL string) (UserProfile, error) {
	var dnPtr, bioPtr *string
	if displayName != "" {
		dnPtr = &displayName
	}
	if bio != "" {
		bioPtr = &bio
	}
	return h.updateSelfProfileFields(ctx, dnPtr, bioPtr, avatarURL)
}

func (h *HTTPTransport) updateSelfProfileFields(ctx context.Context, displayName, bio *string, avatarURL string) (UserProfile, error) {
	payload := map[string]any{}
	var dnVal, bioVal string
	if displayName != nil {
		dnVal = *displayName
		payload["nickname"] = dnVal
	}
	if bio != nil {
		bioVal = *bio
		payload["desc"] = bioVal
	}
	if avatarURL != "" {
		payload["images"] = avatarURL
	}
	var resp struct {
		Data struct {
			UserID   string `json:"user_id"`
			RedID    string `json:"red_id"`
			Nickname string `json:"nickname"`
			Desc     string `json:"desc"`
			Images   string `json:"images"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/user/update", nil, payload, &resp); err != nil {
		return UserProfile{}, err
	}
	h.mu.RLock()
	uid := defaultStr(resp.Data.UserID, h.selfID)
	h.mu.RUnlock()
	desc := resp.Data.Desc
	if bio != nil && desc == "" {
		desc = bioVal
	}
	return UserProfile{
		UserID:    uid,
		RedID:     resp.Data.RedID,
		Nickname:  defaultStr(resp.Data.Nickname, dnVal),
		Desc:      desc,
		AvatarURL: defaultStr(resp.Data.Images, avatarURL),
	}, nil
}

func (h *HTTPTransport) GetAccountStats(ctx context.Context) (AccountStats, error) {
	var resp struct {
		Data struct {
			Followers  int64 `json:"fans_count"`
			Following  int64 `json:"follow_count"`
			TotalLikes int64 `json:"like_count"`
			TotalCol   int64 `json:"collect_count"`
			TotalViews int64 `json:"view_count"`
			NoteCount  int64 `json:"note_count"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.CreatorBaseURL, "/api/galaxy/creator/data/note_detail_new", nil, nil, &resp); err != nil {
		return AccountStats{}, err
	}
	return AccountStats{
		FollowerCount:  resp.Data.Followers,
		FollowingCount: resp.Data.Following,
		TotalLikes:     resp.Data.TotalLikes,
		TotalCollects:  resp.Data.TotalCol,
		TotalViews:     resp.Data.TotalViews,
		NoteCount:      resp.Data.NoteCount,
	}, nil
}

func (h *HTTPTransport) GetUserInfo(ctx context.Context, userID string) (UserProfile, error) {
	if !h.hasSessionCookie() && h.cfg.DataGatewayURL != "" {
		return h.getUserInfoViaGateway(ctx, userID)
	}
	var resp struct {
		Data struct {
			BasicInfo struct {
				Nickname string `json:"nickname"`
				RedID    string `json:"red_id"`
				Desc     string `json:"desc"`
				Images   string `json:"images"`
			} `json:"basic_info"`
			Interactions []struct {
				Type  string `json:"type"`
				Count string `json:"count"`
			} `json:"interactions"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/api/sns/web/v1/user/otherinfo", map[string]any{"target_user_id": userID}, nil, &resp); err != nil {
		if h.shouldFallbackGateway(err) {
			return h.getUserInfoViaGateway(ctx, userID)
		}
		if !errors.Is(err, domain.ErrNotFound) && strings.TrimSpace(h.cfg.WebBaseURL) != "" && strings.TrimSpace(userID) != "" {
			if htmlProf, htmlErr := h.getUserInfoFromProfileHTML(ctx, userID); htmlErr == nil &&
				(strings.TrimSpace(htmlProf.Nickname) != "" || strings.TrimSpace(htmlProf.RedID) != "") {
				return htmlProf, nil
			}
		}
		return UserProfile{}, err
	}
	prof := UserProfile{
		UserID:    userID,
		RedID:     resp.Data.BasicInfo.RedID,
		Nickname:  resp.Data.BasicInfo.Nickname,
		Desc:      resp.Data.BasicInfo.Desc,
		AvatarURL: resp.Data.BasicInfo.Images,
	}
	for _, inter := range resp.Data.Interactions {
		v := parseCount(inter.Count)
		switch inter.Type {
		case "fans":
			prof.FollowerCount = v
		case "follows":
			prof.FollowingCount = v
		case "interaction":
			prof.LikedCount = v
		}
	}
	return prof, nil
}

var (
	initialStateMarker         = "window.__INITIAL_STATE__="
	initialStateColonUndefined = regexp.MustCompile(`:\s*undefined\b`)
	initialStateCommaUndefined = regexp.MustCompile(`,\s*undefined\b`)
)

func (h *HTTPTransport) getUserInfoFromProfileHTML(ctx context.Context, userID string) (UserProfile, error) {
	webBase := strings.TrimRight(h.cfg.WebBaseURL, "/")
	if webBase == "" {
		return UserProfile{}, domain.WrapError(domain.ErrInvalidArgument, "missing web_base_url")
	}
	pageURL := webBase + "/user/profile/" + url.PathEscape(strings.TrimSpace(userID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return UserProfile{}, domain.WrapError(domain.ErrInvalidArgument, "invalid profile page URL")
	}
	req.Header.Set("User-Agent", h.cfg.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Referer", webBase+"/")
	cookies := h.snapshotCookies()
	if len(cookies) > 0 {
		req.Header.Set("Cookie", h.cookieString(cookies))
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return UserProfile{}, wrapTransportError("GET /user/profile", err)
	}
	defer func() { _ = resp.Body.Close() }()
	h.mergeSetCookies(resp.Header)
	if resp.StatusCode >= 400 {
		return UserProfile{}, mapAPIError(resp.StatusCode, 0, "profile page request failed", resp.Header, h.now())
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return UserProfile{}, wrapTransportError("read /user/profile", err)
	}
	htmlStr := string(bodyBytes)
	idx := strings.Index(htmlStr, initialStateMarker)
	if idx < 0 {
		return UserProfile{}, domain.WrapError(domain.ErrUpstreamTemporary, "missing __INITIAL_STATE__ in profile HTML")
	}
	rest := htmlStr[idx+len(initialStateMarker):]
	endIdx := strings.Index(rest, "</script>")
	if endIdx < 0 {
		return UserProfile{}, domain.WrapError(domain.ErrUpstreamTemporary, "unterminated __INITIAL_STATE__ script")
	}
	rawJSON := strings.TrimSpace(rest[:endIdx])
	rawJSON = strings.TrimSuffix(rawJSON, ";")
	rawJSON = initialStateColonUndefined.ReplaceAllString(rawJSON, ":null")
	rawJSON = initialStateCommaUndefined.ReplaceAllString(rawJSON, ",null")

	type rawBasicInfo struct {
		Nickname string `json:"nickname"`
		RedID    string `json:"redId"`
		RedIDSn  string `json:"red_id"`
		Desc     string `json:"desc"`
		Images   string `json:"images"`
		ImageB   string `json:"imageb"`
	}
	var state struct {
		User struct {
			UserPageData struct {
				BasicInfo      rawBasicInfo `json:"basicInfo"`
				BasicInfoSnake rawBasicInfo `json:"basic_info"`
				Interactions   []struct {
					Type  string `json:"type"`
					Count any    `json:"count"`
				} `json:"interactions"`
			} `json:"userPageData"`
		} `json:"user"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &state); err != nil {
		return UserProfile{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode __INITIAL_STATE__")
	}
	bi := state.User.UserPageData.BasicInfo
	biSnake := state.User.UserPageData.BasicInfoSnake
	prof := UserProfile{
		UserID:    strings.TrimSpace(userID),
		RedID:     defaultStr(strings.TrimSpace(bi.RedID), defaultStr(strings.TrimSpace(bi.RedIDSn), defaultStr(strings.TrimSpace(biSnake.RedID), strings.TrimSpace(biSnake.RedIDSn)))),
		Nickname:  defaultStr(strings.TrimSpace(bi.Nickname), strings.TrimSpace(biSnake.Nickname)),
		Desc:      defaultStr(strings.TrimSpace(bi.Desc), strings.TrimSpace(biSnake.Desc)),
		AvatarURL: defaultStr(strings.TrimSpace(bi.Images), defaultStr(strings.TrimSpace(bi.ImageB), defaultStr(strings.TrimSpace(biSnake.Images), strings.TrimSpace(biSnake.ImageB)))),
	}
	for _, inter := range state.User.UserPageData.Interactions {
		v := parseAnyCount(inter.Count)
		switch inter.Type {
		case "fans":
			prof.FollowerCount = v
		case "follows":
			prof.FollowingCount = v
		case "interaction":
			prof.LikedCount = v
		}
	}
	return prof, nil
}

func (h *HTTPTransport) getUserInfoViaGateway(ctx context.Context, userID string) (UserProfile, error) {
	q := url.Values{"user_id": {userID}}
	var raw map[string]any
	if err := h.doGatewayGET(ctx, "/crawler/user/info", q, &raw); err != nil {
		return UserProfile{}, err
	}
	body := unwrapGatewayData(raw)
	prof := UserProfile{UserID: userID}
	if bi, ok := body["basic_info"].(map[string]any); ok {
		prof.Nickname = firstStrMap(bi, "nickname", "name")
		prof.RedID = firstStrMap(bi, "red_id", "redId")
		prof.Desc = firstStrMap(bi, "desc", "bio")
		prof.AvatarURL = firstStrMap(bi, "images", "image", "avatar")
	} else {
		prof.Nickname = firstStrMap(body, "nickname", "name")
		prof.RedID = firstStrMap(body, "red_id", "redId")
		prof.Desc = firstStrMap(body, "desc", "bio")
		prof.AvatarURL = firstStrMap(body, "images", "image", "avatar")
	}
	if inters, ok := body["interactions"].([]any); ok {
		for _, item := range inters {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			v := parseCount(fmt.Sprint(m["count"]))
			switch fmt.Sprint(m["type"]) {
			case "fans":
				prof.FollowerCount = v
			case "follows":
				prof.FollowingCount = v
			case "interaction":
				prof.LikedCount = v
			}
		}
	}
	return prof, nil
}

func (h *HTTPTransport) SearchUsers(ctx context.Context, query string, pageSize int32, pageToken string) ([]UserProfile, string, error) {
	page := defaultInt(pageToken, 1)
	payload := map[string]any{
		"search_user_request": map[string]any{
			"keyword":    query,
			"search_id":  GenerateSearchID(h.now()),
			"page":       page,
			"page_size":  int(maxInt32(pageSize, 15)),
			"biz_type":   "web_search_user",
			"request_id": GenerateSearchRequestID(h.now()),
		},
	}
	var resp struct {
		Data struct {
			Users []struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				SubTitle string `json:"sub_title"`
				Image    string `json:"image"`
			} `json:"users"`
			HasMore bool `json:"has_more"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/search/usersearch", nil, payload, &resp); err != nil {
		return nil, "", err
	}
	out := make([]UserProfile, 0, len(resp.Data.Users))
	for _, u := range resp.Data.Users {
		out = append(out, UserProfile{UserID: u.ID, Nickname: u.Name, Desc: u.SubTitle, AvatarURL: u.Image})
	}
	next := ""
	if resp.Data.HasMore && len(out) > 0 {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

func (h *HTTPTransport) ListConnections(ctx context.Context, pageSize int32, pageToken string) ([]UserProfile, string, error) {
	params := map[string]any{"num": int(maxInt32(pageSize, 20)), "cursor": pageToken}
	var resp struct {
		Data struct {
			MessageList []struct {
				User struct {
					UserID   string `json:"userid"`
					Nickname string `json:"nickname"`
					Images   string `json:"images"`
				} `json:"user"`
			} `json:"message_list"`
			Cursor  string `json:"cursor"`
			HasMore bool   `json:"has_more"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/api/sns/web/v1/you/connections", params, nil, &resp); err != nil {
		return nil, "", err
	}
	out := make([]UserProfile, 0, len(resp.Data.MessageList))
	for _, m := range resp.Data.MessageList {
		if m.User.UserID != "" {
			out = append(out, UserProfile{UserID: m.User.UserID, Nickname: m.User.Nickname, AvatarURL: m.User.Images, IsFollowing: true})
		}
	}
	next := ""
	if resp.Data.HasMore && resp.Data.Cursor != "" && resp.Data.Cursor != pageToken {
		next = resp.Data.Cursor
	}
	return out, next, nil
}

func (h *HTTPTransport) ListHomeFeed(ctx context.Context, category string, pageSize int32, pageToken string) ([]Note, string, error) {
	payload := map[string]any{
		"cursor_score": defaultStr(pageToken, ""),
		"num":          int(maxInt32(pageSize, 20)),
		"refresh_type": 1,
		"note_index":   0,
		"category":     defaultStr(category, "homefeed_recommend"),
	}
	var resp struct {
		Data struct {
			Items       []rawXHSItem `json:"items"`
			CursorScore string       `json:"cursor_score"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/homefeed", nil, payload, &resp); err != nil {
		return nil, "", err
	}
	out := make([]Note, 0, len(resp.Data.Items))
	for _, item := range resp.Data.Items {
		note := item.toNote()
		h.cacheNoteToken(note)
		out = append(out, note)
	}
	next := ""
	if len(out) > 0 && resp.Data.CursorScore != "" && resp.Data.CursorScore != pageToken {
		next = resp.Data.CursorScore
	}
	return out, next, nil
}

func (h *HTTPTransport) ListUserPosted(ctx context.Context, userID string, pageSize int32, pageToken string) ([]Note, string, error) {
	if !h.hasSessionCookie() && h.cfg.DataGatewayURL != "" {
		return h.listUserPostedViaGateway(ctx, userID, pageSize, pageToken)
	}
	params := map[string]any{
		"num":     int(maxInt32(pageSize, 30)),
		"cursor":  pageToken,
		"user_id": userID,
	}
	var resp struct {
		Data struct {
			Notes   []rawXHSNote `json:"notes"`
			Cursor  string       `json:"cursor"`
			HasMore bool         `json:"has_more"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/api/sns/web/v1/user_posted", params, nil, &resp); err != nil {
		if h.shouldFallbackGateway(err) {
			return h.listUserPostedViaGateway(ctx, userID, pageSize, pageToken)
		}
		return nil, "", err
	}
	out := make([]Note, 0, len(resp.Data.Notes))
	for _, n := range resp.Data.Notes {
		note := n.toNote()
		h.cacheNoteToken(note)
		out = append(out, note)
	}
	next := ""
	if resp.Data.HasMore && resp.Data.Cursor != "" && resp.Data.Cursor != pageToken {
		next = resp.Data.Cursor
	}
	return out, next, nil
}

func (h *HTTPTransport) listUserPostedViaGateway(ctx context.Context, userID string, pageSize int32, pageToken string) ([]Note, string, error) {
	q := url.Values{
		"user_id": {userID},
		"count":   {strconv.Itoa(int(maxInt32(pageSize, 20)))},
	}
	if pageToken != "" {
		q.Set("cursor", pageToken)
	}
	var raw map[string]any
	if err := h.doGatewayGET(ctx, "/crawler/user/notes", q, &raw); err != nil {
		return nil, "", err
	}
	body := unwrapGatewayData(raw)
	notes, cursor, hasMore := decodeGatewayNotes(body)
	for _, n := range notes {
		h.cacheNoteToken(n)
	}
	next := ""
	if hasMore && cursor != "" && cursor != pageToken && len(notes) > 0 {
		next = cursor
	}
	return notes, next, nil
}

func (h *HTTPTransport) hasSessionCookie() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ws := h.cookies["web_session"]
	return ws != "" && ws != h.visitorSession
}

func (h *HTTPTransport) shouldFallbackGateway(err error) bool {
	return h.cfg.DataGatewayURL != "" &&
		(errors.Is(err, domain.ErrRateLimited) || errors.Is(err, domain.ErrAuthRequired) || errors.Is(err, domain.ErrPermissionDenied))
}

func (h *HTTPTransport) doGatewayGET(ctx context.Context, path string, q url.Values, out any) error {
	endpoint := strings.TrimRight(h.cfg.DataGatewayURL, "/") + path
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, "invalid data_gateway_url")
	}
	if h.cfg.DataGatewayAPIKey != "" {
		req.Header.Set("X-API-Key", h.cfg.DataGatewayAPIKey)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", h.cfg.UserAgent)

	resp, err := h.client.Do(req)
	if err != nil {
		return wrapTransportError("data gateway "+path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return wrapTransportError("read data gateway "+path, err)
	}
	if resp.StatusCode >= 400 {
		return mapAPIError(resp.StatusCode, 0, "data gateway error", resp.Header, h.now())
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON from data gateway")
		}
	}
	return nil
}

func unwrapGatewayData(raw map[string]any) map[string]any {
	cur := raw
	for range 3 {
		sub, ok := cur["data"].(map[string]any)
		if !ok {
			break
		}
		cur = sub
	}
	return cur
}

func firstStrMap(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func decodeGatewayNotes(body map[string]any) ([]Note, string, bool) {
	var rawList []any
	if items, ok := body["items"].([]any); ok {
		rawList = items
	} else if notes, ok := body["notes"].([]any); ok {
		rawList = notes
	}
	var out []Note
	for _, elem := range rawList {
		b, err := json.Marshal(elem)
		if err != nil {
			continue
		}
		var wrap struct {
			ID        string      `json:"id"`
			XSecToken string      `json:"xsec_token"`
			Note      *rawXHSNote `json:"note"`
			NoteCard  *rawXHSNote `json:"note_card"`
		}
		if err := json.Unmarshal(b, &wrap); err == nil && (wrap.Note != nil || wrap.NoteCard != nil) {
			n := wrap.Note
			if n == nil {
				n = wrap.NoteCard
			}
			note := n.toNote()
			if note.NoteID == "" {
				note.NoteID = wrap.ID
			}
			note.XSecToken = defaultStr(note.XSecToken, wrap.XSecToken)
			out = append(out, note)
			continue
		}
		var direct rawXHSNote
		if err := json.Unmarshal(b, &direct); err == nil && (direct.NoteID != "" || direct.ID != "") {
			out = append(out, direct.toNote())
		}
	}
	cursor := firstStrMap(body, "cursor")
	hasMore, _ := body["has_more"].(bool)
	return out, cursor, hasMore
}

func (h *HTTPTransport) SearchNotes(ctx context.Context, query, sort, noteType string, useGateway bool, pageSize int32, pageToken string) ([]Note, string, error) {
	page := defaultInt(pageToken, 1)
	if (useGateway || !h.hasSessionCookie()) && h.cfg.DataGatewayURL != "" {
		return h.searchViaGateway(ctx, query, sort, pageSize, page)
	}
	nt := 0
	switch noteType {
	case "video":
		nt = 1
	case "normal", "image":
		nt = 2
	}
	payload := map[string]any{
		"keyword":   query,
		"page":      page,
		"page_size": int(maxInt32(pageSize, 20)),
		"search_id": GenerateSearchID(h.now()),
		"sort":      defaultStr(sort, "general"),
		"note_type": nt,
	}
	var resp struct {
		Data struct {
			Items   []rawXHSItem `json:"items"`
			HasMore bool         `json:"has_more"`
		} `json:"data"`
	}
	err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/search/notes", nil, payload, &resp)
	if err != nil {
		// Fallback to rnote.dev-compatible data gateway (mom-index pattern) on risk control / auth failure.
		if h.shouldFallbackGateway(err) {
			return h.searchViaGateway(ctx, query, sort, pageSize, page)
		}
		return nil, "", err
	}
	out := make([]Note, 0, len(resp.Data.Items))
	for _, item := range resp.Data.Items {
		note := item.toNote()
		h.cacheNoteToken(note)
		out = append(out, note)
	}
	next := ""
	if resp.Data.HasMore && len(out) > 0 {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

// searchViaGateway implements the rnote.dev-compatible API contract used by
// mihang123/mom-index/collectors/xhs_collector.py.
func (h *HTTPTransport) searchViaGateway(ctx context.Context, query, sort string, pageSize int32, page int) ([]Note, string, error) {
	q := url.Values{
		"keyword": {query},
		"count":   {strconv.Itoa(int(maxInt32(pageSize, 20)))},
		"sort":    {defaultStr(sort, "general")},
	}
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	var raw map[string]any
	if err := h.doGatewayGET(ctx, "/crawler/search/notes", q, &raw); err != nil {
		return nil, "", err
	}
	notes, _, _ := decodeGatewayNotes(unwrapGatewayData(raw))
	for _, n := range notes {
		h.cacheNoteToken(n)
	}
	return notes, "", nil
}

func (h *HTTPTransport) GetNoteDetail(ctx context.Context, noteID, xsecToken, xsecSource string) (Note, error) {
	if !h.hasSessionCookie() && h.cfg.DataGatewayURL != "" {
		return h.getNoteDetailViaGateway(ctx, noteID)
	}
	if xsecToken == "" {
		xsecToken = h.lookupXSecToken(noteID)
	}
	payload := map[string]any{
		"source_note_id": noteID,
		"image_formats":  []string{"jpg", "webp", "avif"},
		"extra":          map[string]any{"need_body_topic": "1"},
		"xsec_source":    defaultStr(xsecSource, "pc_feed"),
		"xsec_token":     xsecToken,
	}
	var resp struct {
		Data struct {
			Items []rawXHSItem `json:"items"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/feed", nil, payload, &resp); err != nil {
		if h.shouldFallbackGateway(err) {
			return h.getNoteDetailViaGateway(ctx, noteID)
		}
		return Note{}, err
	}
	if len(resp.Data.Items) == 0 {
		return Note{}, domain.WrapError(domain.ErrNotFound, "xiaohongshu note not found")
	}
	note := resp.Data.Items[0].toNote()
	h.cacheNoteToken(note)
	return note, nil
}

func (h *HTTPTransport) getNoteDetailViaGateway(ctx context.Context, noteID string) (Note, error) {
	q := url.Values{"note_id": {noteID}}
	var raw map[string]any
	if err := h.doGatewayGET(ctx, "/crawler/note/detail", q, &raw); err != nil {
		return Note{}, err
	}
	body := unwrapGatewayData(raw)
	if notes, _, _ := decodeGatewayNotes(body); len(notes) > 0 {
		note := notes[0]
		if note.NoteID == "" {
			note.NoteID = noteID
		}
		h.cacheNoteToken(note)
		return note, nil
	}
	b, err := json.Marshal(body)
	if err == nil {
		var wrap struct {
			ID        string      `json:"id"`
			XSecToken string      `json:"xsec_token"`
			Note      *rawXHSNote `json:"note"`
			NoteCard  *rawXHSNote `json:"note_card"`
		}
		if json.Unmarshal(b, &wrap) == nil && (wrap.Note != nil || wrap.NoteCard != nil) {
			n := wrap.Note
			if n == nil {
				n = wrap.NoteCard
			}
			note := n.toNote()
			note.NoteID = defaultStr(note.NoteID, defaultStr(wrap.ID, noteID))
			note.XSecToken = defaultStr(note.XSecToken, wrap.XSecToken)
			h.cacheNoteToken(note)
			return note, nil
		}
		var direct rawXHSNote
		if json.Unmarshal(b, &direct) == nil && (direct.NoteID != "" || direct.ID != "" || direct.Title != "" || direct.Desc != "") {
			note := direct.toNote()
			note.NoteID = defaultStr(note.NoteID, noteID)
			h.cacheNoteToken(note)
			return note, nil
		}
	}
	return Note{}, domain.WrapError(domain.ErrNotFound, "xiaohongshu note not found in data gateway response")
}

func (h *HTTPTransport) PinNote(ctx context.Context, noteID string, pinned bool) (Note, error) {
	uri := "/api/sns/web/v1/note/untop"
	if pinned {
		uri = "/api/sns/web/v1/note/top"
	}
	payload := map[string]any{"note_id": noteID, "pinned": pinned}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, uri, nil, payload, nil); err != nil {
		return Note{}, err
	}
	return Note{NoteID: noteID, Pinned: pinned}, nil
}

func (h *HTTPTransport) SetFollow(ctx context.Context, userID string, follow bool) (UserProfile, error) {
	uri := "/api/sns/web/v1/user/unfollow"
	if follow {
		uri = "/api/sns/web/v1/user/follow"
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, uri, nil, map[string]any{"target_user_id": userID}, nil); err != nil {
		return UserProfile{}, err
	}
	return UserProfile{UserID: userID, IsFollowing: follow}, nil
}

func isVideoFilename(filename string) bool {
	switch path.Ext(strings.ToLower(strings.TrimSpace(filename))) {
	case ".mp4", ".mov", ".webm", ".mkv", ".avi", ".m4v", ".flv":
		return true
	default:
		return false
	}
}

func (h *HTTPTransport) UploadMedia(ctx context.Context, filename, mimeType string, data []byte, purpose string) (MediaObject, error) {
	fileType := "image"
	lowerMime := strings.ToLower(strings.TrimSpace(mimeType))
	if strings.HasPrefix(lowerMime, "video/") || (!strings.HasPrefix(lowerMime, "image/") && (purpose == "video" || purpose == string(domain.ContentKindShortVideo) || (lowerMime == "" && isVideoFilename(filename)))) {
		fileType = "video"
	}
	var permit struct {
		Data struct {
			UploadTempPermits []struct {
				FileIDs []string `json:"fileIds"`
				Token   string   `json:"token"`
			} `json:"uploadTempPermits"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.CreatorBaseURL, "/api/media/v1/upload/web/permit", map[string]any{
		"biz_name":   "spectrum",
		"scene":      fileType,
		"file_count": 1,
		"version":    1,
		"source":     "web",
	}, nil, &permit); err != nil {
		return MediaObject{}, err
	}
	var fileID, token string
	if len(permit.Data.UploadTempPermits) > 0 {
		p := permit.Data.UploadTempPermits[0]
		if len(p.FileIDs) > 0 {
			fileID = p.FileIDs[0]
		}
		token = p.Token
	}
	if fileID == "" {
		return MediaObject{}, domain.WrapError(domain.ErrUpstreamTemporary, "upload permit missing file_id")
	}
	putURL := strings.TrimRight(h.cfg.UploadBaseURL, "/") + "/" + fileID
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, putURL, bytes.NewReader(data))
	if err != nil {
		return MediaObject{}, domain.WrapError(domain.ErrInvalidArgument, "invalid upload URL")
	}
	req.Header.Set("X-Cos-Security-Token", token)
	if mimeType != "" {
		req.Header.Set("Content-Type", mimeType)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return MediaObject{}, wrapTransportError("upload media", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return MediaObject{}, mapAPIError(resp.StatusCode, 0, "media upload failed", resp.Header, h.now())
	}
	return MediaObject{
		FileID:   fileID,
		Token:    token,
		URL:      putURL,
		Filename: filename,
		MimeType: mimeType,
	}, nil
}

func (h *HTTPTransport) DownloadMedia(ctx context.Context, fileIDOrURL string) (MediaObject, error) {
	target := strings.TrimSpace(fileIDOrURL)
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		return MediaObject{}, domain.WrapError(domain.ErrInvalidArgument, "download target must be an http/https URL")
	}
	headers := http.Header{}
	if h.cfg.UserAgent != "" {
		headers.Set("User-Agent", h.cfg.UserAgent)
	}
	headers.Set("Referer", "https://www.xiaohongshu.com/")
	data, meta, _, err := providerkit.FetchSafeURLWithHeaders(ctx, h.safeMediaClient(), target, maxXHSMediaBytes, headers)
	if err != nil {
		return MediaObject{}, err
	}
	return MediaObject{
		URL:      target,
		MimeType: meta.MimeType,
		Data:     data,
	}, nil
}

func (h *HTTPTransport) CreateNote(ctx context.Context, kind, title, desc string, mediaIDs, tags []string, isPrivate bool, scheduledAt time.Time) (Note, error) {
	imgs := make([]map[string]any, 0, len(mediaIDs))
	for _, id := range mediaIDs {
		imgs = append(imgs, map[string]any{"file_id": id})
	}
	hashTags := make([]map[string]any, 0, len(tags))
	for _, t := range tags {
		hashTags = append(hashTags, map[string]any{"name": t, "type": "topic"})
	}
	common := map[string]any{
		"type":       defaultStr(kind, "normal"),
		"title":      title,
		"desc":       desc,
		"is_private": isPrivate,
		"hash_tag":   hashTags,
	}
	if !scheduledAt.IsZero() {
		common["post_time"] = scheduledAt.UnixMilli()
	}
	payload := map[string]any{"common": common}
	if kind == "video" && len(mediaIDs) > 0 {
		payload["video_info"] = map[string]any{"file_id": mediaIDs[0]}
	} else {
		payload["image_info"] = map[string]any{"images": imgs}
	}
	var resp struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.CreatorBaseURL, "/web_api/sns/v2/note", nil, payload, &resp); err != nil {
		return Note{}, err
	}
	status := "published"
	if isPrivate {
		status = "draft"
	} else if !scheduledAt.IsZero() {
		status = "scheduled"
	}
	return Note{
		NoteID:      resp.Data.ID,
		Kind:        defaultStr(kind, "normal"),
		Title:       title,
		Desc:        desc,
		ShareURL:    "https://www.xiaohongshu.com/explore/" + resp.Data.ID,
		MediaURLs:   mediaIDs,
		Tags:        tags,
		CreatedAt:   h.now().UTC(),
		ScheduledAt: scheduledAt,
		Status:      status,
	}, nil
}

func (h *HTTPTransport) DeleteNote(ctx context.Context, noteID string) error {
	return h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/note/delete", nil, map[string]any{"note_id": noteID}, nil)
}

func (h *HTTPTransport) ListComments(ctx context.Context, noteID, parentCommentID, xsecToken string, pageSize int32, pageToken string) ([]Comment, string, error) {
	if !h.hasSessionCookie() && h.cfg.DataGatewayURL != "" {
		return h.listCommentsViaGateway(ctx, noteID, parentCommentID, pageToken)
	}
	if xsecToken == "" {
		xsecToken = h.lookupXSecToken(noteID)
	}
	uri := "/api/sns/web/v2/comment/page"
	params := map[string]any{
		"note_id":    noteID,
		"cursor":     pageToken,
		"num":        int(maxInt32(pageSize, 20)),
		"xsec_token": xsecToken,
	}
	if parentCommentID != "" {
		uri = "/api/sns/web/v2/comment/sub/page"
		params["root_comment_id"] = parentCommentID
	}
	var resp struct {
		Data struct {
			Comments []struct {
				ID         string `json:"id"`
				Content    string `json:"content"`
				LikeCount  string `json:"like_count"`
				SubCount   string `json:"sub_comment_count"`
				CreateTime int64  `json:"create_time"`
				UserInfo   struct {
					UserID   string `json:"user_id"`
					Nickname string `json:"nickname"`
					Image    string `json:"image"`
				} `json:"user_info"`
			} `json:"comments"`
			Cursor  string `json:"cursor"`
			HasMore bool   `json:"has_more"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, uri, params, nil, &resp); err != nil {
		if h.shouldFallbackGateway(err) {
			return h.listCommentsViaGateway(ctx, noteID, parentCommentID, pageToken)
		}
		return nil, "", err
	}
	out := make([]Comment, 0, len(resp.Data.Comments))
	for _, c := range resp.Data.Comments {
		var ts time.Time
		if c.CreateTime > 0 {
			ts = time.UnixMilli(c.CreateTime).UTC()
		}
		out = append(out, Comment{
			CommentID:       c.ID,
			NoteID:          noteID,
			ParentCommentID: parentCommentID,
			AuthorID:        c.UserInfo.UserID,
			AuthorName:      c.UserInfo.Nickname,
			AuthorAvatarURL: c.UserInfo.Image,
			Content:         c.Content,
			LikeCount:       parseCount(c.LikeCount),
			SubCount:        parseCount(c.SubCount),
			CreatedAt:       ts,
		})
	}
	next := ""
	if resp.Data.HasMore && resp.Data.Cursor != "" && resp.Data.Cursor != pageToken {
		next = resp.Data.Cursor
	}
	return out, next, nil
}

func (h *HTTPTransport) listCommentsViaGateway(ctx context.Context, noteID, parentCommentID, pageToken string) ([]Comment, string, error) {
	q := url.Values{"note_id": {noteID}}
	if pageToken != "" {
		q.Set("cursor", pageToken)
	}
	if parentCommentID != "" {
		q.Set("root_comment_id", parentCommentID)
	}
	var raw map[string]any
	if err := h.doGatewayGET(ctx, "/crawler/note/comments", q, &raw); err != nil {
		return nil, "", err
	}
	body := unwrapGatewayData(raw)
	var parsed struct {
		Comments []struct {
			ID         string `json:"id"`
			Content    string `json:"content"`
			LikeCount  string `json:"like_count"`
			SubCount   string `json:"sub_comment_count"`
			CreateTime int64  `json:"create_time"`
			UserInfo   struct {
				UserID   string `json:"user_id"`
				Nickname string `json:"nickname"`
				Image    string `json:"image"`
			} `json:"user_info"`
		} `json:"comments"`
		Cursor  string `json:"cursor"`
		HasMore bool   `json:"has_more"`
	}
	if b, err := json.Marshal(body); err == nil {
		_ = json.Unmarshal(b, &parsed)
	}
	out := make([]Comment, 0, len(parsed.Comments))
	for _, c := range parsed.Comments {
		var ts time.Time
		if c.CreateTime > 0 {
			ts = time.UnixMilli(c.CreateTime).UTC()
		}
		out = append(out, Comment{
			CommentID:       c.ID,
			NoteID:          noteID,
			ParentCommentID: parentCommentID,
			AuthorID:        c.UserInfo.UserID,
			AuthorName:      c.UserInfo.Nickname,
			AuthorAvatarURL: c.UserInfo.Image,
			Content:         c.Content,
			LikeCount:       parseCount(c.LikeCount),
			SubCount:        parseCount(c.SubCount),
			CreatedAt:       ts,
		})
	}
	next := ""
	if parsed.HasMore && parsed.Cursor != "" && parsed.Cursor != pageToken && len(out) > 0 {
		next = parsed.Cursor
	}
	return out, next, nil
}

func (h *HTTPTransport) PostComment(ctx context.Context, noteID, parentCommentID, content string) (Comment, error) {
	payload := map[string]any{
		"note_id":  noteID,
		"content":  content,
		"at_users": []any{},
	}
	if parentCommentID != "" {
		payload["target_comment_id"] = parentCommentID
	}
	var resp struct {
		Data struct {
			Comment struct {
				ID string `json:"id"`
			} `json:"comment"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/comment/post", nil, payload, &resp); err != nil {
		return Comment{}, err
	}
	return Comment{
		CommentID:       defaultStr(resp.Data.Comment.ID, fmt.Sprintf("cmt-%d", h.now().UnixNano())),
		NoteID:          noteID,
		ParentCommentID: parentCommentID,
		Content:         content,
		CreatedAt:       h.now().UTC(),
	}, nil
}

func (h *HTTPTransport) DeleteComment(ctx context.Context, noteID, commentID string) error {
	return h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/comment/delete", nil, map[string]any{
		"note_id":    noteID,
		"comment_id": commentID,
	}, nil)
}

func (h *HTTPTransport) PinComment(ctx context.Context, noteID, commentID string, pinned bool) (Comment, error) {
	uri := "/api/sns/web/v1/comment/untop"
	if pinned {
		uri = "/api/sns/web/v1/comment/top"
	}
	payload := map[string]any{
		"note_id":    noteID,
		"comment_id": commentID,
		"pinned":     pinned,
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, uri, nil, payload, nil); err != nil {
		return Comment{}, err
	}
	return Comment{NoteID: noteID, CommentID: commentID, Pinned: pinned}, nil
}

func (h *HTTPTransport) SetNoteLike(ctx context.Context, noteID string, like bool) (bool, error) {
	uri := "/api/sns/web/v1/note/dislike"
	if like {
		uri = "/api/sns/web/v1/note/like"
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, uri, nil, map[string]any{"note_oid": noteID}, nil); err != nil {
		return false, err
	}
	return like, nil
}

func (h *HTTPTransport) SetCommentLike(ctx context.Context, noteID, commentID string, like bool) (bool, error) {
	uri := "/api/sns/web/v1/comment/dislike"
	if like {
		uri = "/api/sns/web/v1/comment/like"
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, uri, nil, map[string]any{"note_id": noteID, "comment_id": commentID}, nil); err != nil {
		return false, err
	}
	return like, nil
}

func (h *HTTPTransport) ListCollectedNotes(ctx context.Context, userID string, pageSize int32, pageToken string) ([]Note, string, error) {
	h.mu.RLock()
	uid := defaultStr(userID, h.selfID)
	h.mu.RUnlock()
	if uid == "" {
		prof, err := h.GetSelfInfo(ctx)
		if err != nil {
			return nil, "", err
		}
		uid = prof.UserID
	}
	params := map[string]any{
		"user_id": uid,
		"num":     int(maxInt32(pageSize, 30)),
		"cursor":  pageToken,
	}
	var resp struct {
		Data struct {
			Notes   []rawXHSNote `json:"notes"`
			Cursor  string       `json:"cursor"`
			HasMore bool         `json:"has_more"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/api/sns/web/v2/note/collect/page", params, nil, &resp); err != nil {
		return nil, "", err
	}
	out := make([]Note, 0, len(resp.Data.Notes))
	for _, n := range resp.Data.Notes {
		note := n.toNote()
		note.Collected = true
		h.cacheNoteToken(note)
		out = append(out, note)
	}
	next := ""
	if resp.Data.HasMore && resp.Data.Cursor != "" && resp.Data.Cursor != pageToken {
		next = resp.Data.Cursor
	}
	return out, next, nil
}

func (h *HTTPTransport) SetCollectNote(ctx context.Context, noteID string, collect bool) (Note, error) {
	uri := "/api/sns/web/v1/note/uncollect"
	payload := map[string]any{"note_ids": noteID}
	if collect {
		uri = "/api/sns/web/v1/note/collect"
		payload = map[string]any{"note_id": noteID}
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, uri, nil, payload, nil); err != nil {
		return Note{}, err
	}
	return Note{NoteID: noteID, Collected: collect}, nil
}

func (h *HTTPTransport) ListBoards(_ context.Context) ([]string, error) {
	return []string{"collected"}, nil
}

type rawXHSItem struct {
	ID        string     `json:"id"`
	XSecToken string     `json:"xsec_token"`
	NoteCard  rawXHSNote `json:"note_card"`
}

func (it rawXHSItem) toNote() Note {
	n := it.NoteCard.toNote()
	if n.NoteID == "" {
		n.NoteID = it.ID
		if n.ShareURL == "https://www.xiaohongshu.com/explore/" && it.ID != "" {
			n.ShareURL = "https://www.xiaohongshu.com/explore/" + it.ID
		}
		if n.CreatedAt.IsZero() {
			if oidTS, ok := parseXHSObjectIDTime(it.ID); ok {
				n.CreatedAt = oidTS
			}
		}
	}
	n.XSecToken = defaultStr(n.XSecToken, it.XSecToken)
	return n
}

type rawXHSNote struct {
	ID           string `json:"id"`
	NoteID       string `json:"note_id"`
	XSecToken    string `json:"xsec_token"`
	Type         string `json:"type"`
	Title        string `json:"title"`
	DisplayTitle string `json:"display_title"`
	Desc         string `json:"desc"`
	User         struct {
		UserID   string `json:"user_id"`
		Nickname string `json:"nickname"`
	} `json:"user"`
	InteractInfo struct {
		LikedCount     any  `json:"liked_count"`
		CollectedCount any  `json:"collected_count"`
		CommentCount   any  `json:"comment_count"`
		ShareCount     any  `json:"share_count"`
		Liked          bool `json:"liked"`
		Collected      bool `json:"collected"`
	} `json:"interact_info"`
	Cover struct {
		URLDefault string `json:"url_default"`
		URL        string `json:"url"`
	} `json:"cover"`
	ImageList []struct {
		URLDefault string `json:"url_default"`
		URL        string `json:"url"`
	} `json:"image_list"`
	Video struct {
		Media struct {
			Stream struct {
				H264 []struct {
					MasterURL string `json:"master_url"`
				} `json:"h264"`
			} `json:"stream"`
		} `json:"media"`
	} `json:"video"`
	TagList []struct {
		Name string `json:"name"`
	} `json:"tag_list"`
	Top  bool  `json:"top"`
	Time int64 `json:"time"`
}

func (rn rawXHSNote) toNote() Note {
	id := defaultStr(rn.NoteID, rn.ID)
	title := defaultStr(rn.Title, rn.DisplayTitle)
	tags := make([]string, 0, len(rn.TagList))
	for _, t := range rn.TagList {
		if t.Name != "" {
			tags = append(tags, t.Name)
		}
	}
	var mediaURLs []string
	for _, img := range rn.ImageList {
		if u := defaultStr(img.URLDefault, img.URL); u != "" {
			mediaURLs = append(mediaURLs, u)
		}
	}
	if len(rn.Video.Media.Stream.H264) > 0 && rn.Video.Media.Stream.H264[0].MasterURL != "" {
		mediaURLs = append(mediaURLs, rn.Video.Media.Stream.H264[0].MasterURL)
	}
	var ts time.Time
	if rn.Time > 0 {
		ts = time.UnixMilli(rn.Time).UTC()
	} else if oidTS, ok := parseXHSObjectIDTime(id); ok {
		ts = oidTS
	}
	return Note{
		NoteID:       id,
		XSecToken:    rn.XSecToken,
		AuthorID:     rn.User.UserID,
		AuthorName:   rn.User.Nickname,
		Kind:         defaultStr(rn.Type, "normal"),
		Title:        title,
		Desc:         rn.Desc,
		ShareURL:     "https://www.xiaohongshu.com/explore/" + id,
		CoverURL:     defaultStr(rn.Cover.URLDefault, rn.Cover.URL),
		MediaURLs:    mediaURLs,
		Tags:         tags,
		LikedCount:   parseAnyCount(rn.InteractInfo.LikedCount),
		CollectCount: parseAnyCount(rn.InteractInfo.CollectedCount),
		CommentCount: parseAnyCount(rn.InteractInfo.CommentCount),
		ShareCount:   parseAnyCount(rn.InteractInfo.ShareCount),
		Liked:        rn.InteractInfo.Liked,
		Collected:    rn.InteractInfo.Collected,
		Pinned:       rn.Top,
		CreatedAt:    ts,
		Status:       "published",
	}
}

func parseAnyCount(v any) int64 {
	switch tv := v.(type) {
	case float64:
		return int64(tv)
	case int64:
		return tv
	case int:
		return int64(tv)
	case string:
		return parseCount(tv)
	default:
		return 0
	}
}

func parseCount(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if strings.HasSuffix(s, "万") {
		if f, err := strconv.ParseFloat(strings.TrimSuffix(s, "万"), 64); err == nil {
			return int64(f * 10000)
		}
	}
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v
	}
	return 0
}

func defaultStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func defaultObj(v any) any {
	if v == nil {
		return map[string]any{}
	}
	return v
}

func defaultInt(s string, fallback int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && v > 0 {
		return v
	}
	return fallback
}

func maxInt32(v, fallback int32) int32 {
	if v <= 0 {
		return fallback
	}
	return v
}
