package douyinpersonal

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
)

const maxDYMediaBytes = maxDouyinMediaBytes

type dyCredSnapshot struct {
	cookie                    string
	msToken                   string
	ttwid                     string
	webID                     string
	bdTicketGuardClientData   string
	bdTicketGuardREEPublicKey string
	sessionDTrait             string
}

func (s dyCredSnapshot) cookieHeader() string {
	if s.cookie != "" {
		return s.cookie
	}
	var parts []string
	if s.ttwid != "" {
		parts = append(parts, "ttwid="+s.ttwid)
	}
	if s.msToken != "" {
		parts = append(parts, "msToken="+s.msToken)
	}
	return strings.Join(parts, "; ")
}

// HTTPWebTransport implements WebTransport against Douyin Web, Creator Center,
// Passport, IM, and Volcengine ImageX/VOD HTTP endpoints.
type HTTPWebTransport struct {
	cfg        WebConfig
	client     *http.Client
	customHTTP bool
	signer     RequestSigner
	now        func() time.Time

	mu                        sync.RWMutex
	cookie                    string
	msToken                   string
	ttwid                     string
	webID                     string
	secUID                    string
	bdTicketGuardClientData   string
	bdTicketGuardREEPublicKey string
	sessionDTrait             string
}

// NewHTTPWebTransport creates a live HTTP transport for douyin.personal_web.
func NewHTTPWebTransport(cfg WebConfig, client *http.Client, signer RequestSigner, now func() time.Time) *HTTPWebTransport {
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
	if signer == nil {
		signer = newDefaultWebSigner(cfg.UserAgent, now)
	}
	parsedCookies := parseCookieMap(cfg.Cookie)
	msToken := cfg.MSToken
	if msToken == "" {
		msToken = parsedCookies["msToken"]
	}
	ttwid := cfg.TTWID
	if ttwid == "" {
		ttwid = parsedCookies["ttwid"]
	}
	return &HTTPWebTransport{
		cfg:                       cfg,
		client:                    client,
		signer:                    signer,
		now:                       now,
		cookie:                    cfg.Cookie,
		msToken:                   msToken,
		ttwid:                     ttwid,
		webID:                     cfg.WebID,
		secUID:                    cfg.SecUID,
		bdTicketGuardClientData:   cfg.BDTicketGuardClientData,
		bdTicketGuardREEPublicKey: cfg.BDTicketGuardREEPublicKey,
		sessionDTrait:             cfg.SessionDTrait,
	}
}

func (h *HTTPWebTransport) safeMediaClient() *http.Client {
	if h.customHTTP {
		return h.client
	}
	return nil
}

func (h *HTTPWebTransport) getCredentials() WebCredentials {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return WebCredentials{
		Cookie:                    h.cookie,
		MSToken:                   h.msToken,
		TTWID:                     h.ttwid,
		WebID:                     h.webID,
		SecUID:                    h.secUID,
		BDTicketGuardClientData:   h.bdTicketGuardClientData,
		BDTicketGuardREEPublicKey: h.bdTicketGuardREEPublicKey,
		SessionDTrait:             h.sessionDTrait,
	}
}

func (h *HTTPWebTransport) replaceCredentials(creds WebCredentials) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cookie = creds.Cookie
	h.msToken = creds.MSToken
	h.ttwid = creds.TTWID
	h.webID = creds.WebID
	h.secUID = creds.SecUID
	h.bdTicketGuardClientData = creds.BDTicketGuardClientData
	h.bdTicketGuardREEPublicKey = creds.BDTicketGuardREEPublicKey
	h.sessionDTrait = creds.SessionDTrait
}

func (h *HTTPWebTransport) SetCredentials(_ context.Context, creds WebCredentials) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.TrimSpace(creds.Cookie) != "" {
		h.cookie = strings.TrimSpace(creds.Cookie)
		jar := parseCookieMap(h.cookie)
		if strings.TrimSpace(creds.MSToken) == "" && jar["msToken"] != "" {
			h.msToken = jar["msToken"]
		}
		if strings.TrimSpace(creds.TTWID) == "" && jar["ttwid"] != "" {
			h.ttwid = jar["ttwid"]
		}
		if strings.TrimSpace(creds.SecUID) == "" {
			h.secUID = ""
		}
	}
	if strings.TrimSpace(creds.MSToken) != "" {
		h.msToken = strings.TrimSpace(creds.MSToken)
	}
	if strings.TrimSpace(creds.TTWID) != "" {
		h.ttwid = strings.TrimSpace(creds.TTWID)
	}
	if strings.TrimSpace(creds.WebID) != "" {
		h.webID = strings.TrimSpace(creds.WebID)
	}
	if strings.TrimSpace(creds.SecUID) != "" {
		h.secUID = strings.TrimSpace(creds.SecUID)
	}
	if strings.TrimSpace(creds.BDTicketGuardClientData) != "" {
		h.bdTicketGuardClientData = strings.TrimSpace(creds.BDTicketGuardClientData)
	}
	if strings.TrimSpace(creds.BDTicketGuardREEPublicKey) != "" {
		h.bdTicketGuardREEPublicKey = strings.TrimSpace(creds.BDTicketGuardREEPublicKey)
	}
	if strings.TrimSpace(creds.SessionDTrait) != "" {
		h.sessionDTrait = strings.TrimSpace(creds.SessionDTrait)
	}
	return nil
}

func (h *HTTPWebTransport) selfSecUID() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.secUID
}

func (h *HTTPWebTransport) ensureSelfSecUID(ctx context.Context, explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit), nil
	}
	if cur := h.selfSecUID(); cur != "" {
		return cur, nil
	}
	prof, err := h.GetSelfProfile(ctx)
	if err != nil {
		return "", err
	}
	return prof.SecUID, nil
}

func (h *HTTPWebTransport) snapshotCreds() dyCredSnapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return dyCredSnapshot{
		cookie:                    h.cookie,
		msToken:                   h.msToken,
		ttwid:                     h.ttwid,
		webID:                     h.webID,
		bdTicketGuardClientData:   h.bdTicketGuardClientData,
		bdTicketGuardREEPublicKey: h.bdTicketGuardREEPublicKey,
		sessionDTrait:             h.sessionDTrait,
	}
}

func (h *HTTPWebTransport) cookieHeader() string {
	return h.snapshotCreds().cookieHeader()
}

func (h *HTTPWebTransport) mergeSetCookies(hdr http.Header) {
	if hdr == nil {
		return
	}
	setCookies := hdr.Values("Set-Cookie")
	if len(setCookies) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	jar := parseCookieMap(h.cookie)
	for _, sc := range setCookies {
		pair, _, _ := strings.Cut(sc, ";")
		k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if ok && k != "" {
			jar[k] = v
			if k == "msToken" && v != "" {
				h.msToken = v
			}
			if k == "ttwid" && v != "" {
				h.ttwid = v
			}
		}
	}
	keys := make([]string, 0, len(jar))
	for k := range jar {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+jar[k])
	}
	h.cookie = strings.Join(parts, "; ")
}

func parseCookieMap(raw string) map[string]string {
	out := make(map[string]string)
	for _, part := range strings.Split(raw, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && k != "" {
			out[k] = v
		}
	}
	return out
}

func applyCommonParamsFromSnap(q url.Values, isCreator bool, snap dyCredSnapshot) {
	q.Set("device_platform", "webapp")
	if isCreator {
		q.Set("aid", "2906")
	} else {
		q.Set("aid", "6383")
	}
	q.Set("channel", "channel_pc_web")
	q.Set("cookie_enabled", "true")
	q.Set("browser_language", "zh-CN")
	q.Set("browser_platform", "Win32")
	q.Set("browser_name", "Chrome")
	if snap.webID != "" {
		q.Set("webid", snap.webID)
	}
	if snap.msToken != "" {
		q.Set("msToken", snap.msToken)
	}
}

func (h *HTTPWebTransport) applyBrowserHeadersFromSnap(req *http.Request, referer string, isWrite bool, snap dyCredSnapshot) {
	ck := snap.cookieHeader()
	req.Header.Set("User-Agent", h.cfg.UserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if ck != "" {
		req.Header.Set("Cookie", ck)
	}
	if uifid := parseCookieMap(ck)["UIFID"]; uifid != "" {
		req.Header.Set("uifid", uifid)
	}
	if snap.bdTicketGuardREEPublicKey != "" {
		req.Header.Set("bd-ticket-guard-ree-public-key", snap.bdTicketGuardREEPublicKey)
		req.Header.Set("bd-ticket-guard-version", "2")
	}
	if isWrite {
		if snap.bdTicketGuardClientData != "" {
			req.Header.Set("bd-ticket-guard-client-data", snap.bdTicketGuardClientData)
		}
		if snap.sessionDTrait != "" {
			req.Header.Set("x-tt-session-dtrait", snap.sessionDTrait)
		}
	}
}

func (h *HTTPWebTransport) doSigned(ctx context.Context, method, baseURL, path string, query url.Values, bodyBytes []byte, contentType, referer string, isCreator, isWrite bool, out any) error {
	if query == nil {
		query = make(url.Values)
	}
	snap := h.snapshotCreds()
	applyCommonParamsFromSnap(query, isCreator, snap)

	parsedBase, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, "invalid Douyin base URL")
	}
	encodedQuery := query.Encode()
	aBogus, _, err := h.signer.SignQuery(parsedBase.Host, encodedQuery, string(bodyBytes))
	if err != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, "failed to sign Douyin request")
	}
	if aBogus != "" {
		query.Set("a_bogus", aBogus)
	}

	fullURL := strings.TrimRight(baseURL, "/") + path
	if qStr := query.Encode(); qStr != "" {
		fullURL += "?" + qStr
	}

	var bodyReader io.Reader
	if len(bodyBytes) > 0 {
		bodyReader = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, "failed to construct Douyin request")
	}
	h.applyBrowserHeadersFromSnap(req, referer, isWrite, snap)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := h.client.Do(req)
	if err != nil {
		return wrapTransportError(method+" "+path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	h.mergeSetCookies(resp.Header)

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return wrapTransportError("read "+path, err)
	}
	if resp.StatusCode >= 400 {
		var statusEnv struct {
			StatusCode int    `json:"status_code"`
			StatusMsg  string `json:"status_msg"`
			Message    string `json:"message"`
		}
		_ = json.Unmarshal(raw, &statusEnv)
		msg := statusEnv.StatusMsg
		if msg == "" {
			msg = statusEnv.Message
		}
		return mapWebError(resp.StatusCode, statusEnv.StatusCode, msg, resp.Header, h.now())
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return mapWebError(resp.StatusCode, 7, "empty response from Douyin edge", resp.Header, h.now())
	}
	if trimmed[0] != '{' && trimmed[0] != '[' {
		return mapWebError(http.StatusForbidden, 2154, "non-JSON response received (possible verification or risk-control page)", resp.Header, h.now())
	}

	var env struct {
		StatusCode int    `json:"status_code"`
		StatusMsg  string `json:"status_msg"`
		Message    string `json:"message"`
	}
	if err := json.Unmarshal(trimmed, &env); err == nil && env.StatusCode != 0 {
		msg := env.StatusMsg
		if msg == "" {
			msg = env.Message
		}
		return mapWebError(resp.StatusCode, env.StatusCode, msg, resp.Header, h.now())
	}
	if out != nil {
		if err := json.Unmarshal(trimmed, out); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON payload from Douyin")
		}
	}
	return nil
}

func decodeQRCodePNG(raw string) []byte {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return nil
	}
	if idx := strings.Index(s, "base64,"); idx >= 0 {
		s = s[idx+len("base64,"):]
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n" {
		return b
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n" {
		return b
	}
	return nil
}

func (h *HTTPWebTransport) isAllowedSSORedirect(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	// Allow exact configured API/Passport origin (including httptest loopback in tests).
	for _, base := range []string{h.cfg.APIBaseURL, h.cfg.PassportBaseURL} {
		if bu, bErr := url.Parse(base); bErr == nil && bu.Host != "" && strings.EqualFold(u.Scheme, bu.Scheme) && strings.EqualFold(host, bu.Hostname()) {
			return true
		}
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	return host == "douyin.com" || strings.HasSuffix(host, ".douyin.com") ||
		host == "iesdouyin.com" || strings.HasSuffix(host, ".iesdouyin.com")
}

func (h *HTTPWebTransport) fetchSSOCookiesSafe(ctx context.Context, redirectURL string) {
	if !h.isAllowedSSORedirect(redirectURL) {
		return
	}
	noRedirect := *h.client
	noRedirect.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, redirectURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", h.cfg.UserAgent)
	req.Header.Set("Cookie", h.cookieHeader())
	resp, err := noRedirect.Do(req)
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	h.mergeSetCookies(resp.Header)
}

func normalizeDouyinQRStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "new":
		return "new"
	case "2", "scanned":
		return "scanned"
	case "3", "confirmed":
		return "confirmed"
	case "4", "5", "expired", "canceled", "cancelled":
		return "expired"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func (h *HTTPWebTransport) GetQRCode(ctx context.Context) (WebQRChallenge, error) {
	q := url.Values{}
	q.Set("next", h.cfg.APIBaseURL)
	q.Set("need_short_url", "true")
	q.Set("need_logo", "false")
	q.Set("is_new_login", "1")
	q.Set("is_from_iesaccountsaas", "1")

	var resp struct {
		Message string `json:"message"`
		Data    struct {
			Token          string `json:"token"`
			QRCodeIndexURL string `json:"qrcode_index_url"`
			QRCode         string `json:"qrcode"`
			ErrorCode      int    `json:"error_code"`
			Description    string `json:"description"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.PassportBaseURL, "/passport/web/get_qrcode/", q, nil, "", h.cfg.APIBaseURL+"/", false, false, &resp); err != nil {
		return WebQRChallenge{}, err
	}
	if resp.Data.ErrorCode != 0 {
		return WebQRChallenge{}, mapWebError(http.StatusOK, resp.Data.ErrorCode, resp.Data.Description, nil, h.now())
	}
	qrURL := strings.TrimSpace(resp.Data.QRCodeIndexURL)
	qrPNG := decodeQRCodePNG(resp.Data.QRCode)
	if qrURL == "" && len(qrPNG) == 0 && (strings.HasPrefix(resp.Data.QRCode, "http://") || strings.HasPrefix(resp.Data.QRCode, "https://")) {
		qrURL = strings.TrimSpace(resp.Data.QRCode)
	}
	return WebQRChallenge{
		Token:     resp.Data.Token,
		QRCodeURL: qrURL,
		QRCodePNG: qrPNG,
		ExpiresAt: h.now().UTC().Add(5 * time.Minute),
	}, nil
}

func (h *HTTPWebTransport) CheckQRCode(ctx context.Context, token string) (WebQRStatus, error) {
	form := url.Values{}
	form.Set("need_logo", "false")
	form.Set("is_frontier", "true")
	form.Set("token", token)
	form.Set("is_new_login", "1")
	form.Set("next", h.cfg.APIBaseURL)
	form.Set("need_short_url", "true")

	q := url.Values{"is_from_iesaccountsaas": {"1"}}
	var resp struct {
		Data struct {
			Status      any    `json:"status"`
			ErrorCode   int    `json:"error_code"`
			Description string `json:"description"`
			SecUID      string `json:"sec_uid"`
			UserID      string `json:"user_id_str"`
			ScreenName  string `json:"screen_name"`
			AvatarURL   string `json:"avatar_url"`
			RedirectURL string `json:"redirect_url"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.PassportBaseURL, "/passport/web/check_qrconnect/", q, []byte(form.Encode()), "application/x-www-form-urlencoded", h.cfg.APIBaseURL+"/", false, true, &resp); err != nil {
		return WebQRStatus{}, err
	}
	status := normalizeDouyinQRStatus(fmt.Sprint(resp.Data.Status))
	if resp.Data.Status == nil {
		status = ""
	}
	if resp.Data.ErrorCode != 0 && status == "" {
		return WebQRStatus{}, mapWebError(http.StatusOK, resp.Data.ErrorCode, resp.Data.Description, nil, h.now())
	}
	if status == "confirmed" {
		if resp.Data.SecUID != "" {
			h.mu.Lock()
			h.secUID = resp.Data.SecUID
			h.mu.Unlock()
		}
		if resp.Data.RedirectURL != "" {
			h.fetchSSOCookiesSafe(ctx, resp.Data.RedirectURL)
		}
	}
	return WebQRStatus{
		Status:     status,
		Cookie:     h.cookieHeader(),
		SecUID:     resp.Data.SecUID,
		UserID:     resp.Data.UserID,
		Nickname:   resp.Data.ScreenName,
		AvatarURL:  resp.Data.AvatarURL,
		StatusDesc: resp.Data.Description,
	}, nil
}

func (h *HTTPWebTransport) CheckSession(ctx context.Context) (bool, error) {
	var resp struct {
		StatusCode int `json:"status_code"`
	}
	err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/aweme/v1/web/notice/count/", url.Values{}, nil, "", h.cfg.APIBaseURL+"/", false, false, &resp)
	if err != nil {
		return false, err
	}
	return resp.StatusCode == 0, nil
}

func (h *HTTPWebTransport) Logout(_ context.Context) error {
	h.mu.Lock()
	h.cookie = ""
	h.msToken = ""
	h.ttwid = ""
	h.webID = ""
	h.secUID = ""
	h.bdTicketGuardClientData = ""
	h.bdTicketGuardREEPublicKey = ""
	h.sessionDTrait = ""
	h.mu.Unlock()
	return nil
}

func (h *HTTPWebTransport) GetSelfProfile(ctx context.Context) (WebUserProfile, error) {
	var resp struct {
		User struct {
			UID         string `json:"uid"`
			SecUID      string `json:"sec_uid"`
			ShortID     string `json:"short_id"`
			Nickname    string `json:"nickname"`
			Signature   string `json:"signature"`
			AvatarThumb struct {
				URLList []string `json:"url_list"`
			} `json:"avatar_thumb"`
			FollowerCount  int64 `json:"follower_count"`
			FollowingCount int64 `json:"following_count"`
			TotalFavorited int64 `json:"total_favorited"`
			AwemeCount     int64 `json:"aweme_count"`
		} `json:"user"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.CreatorBaseURL, "/web/api/media/user/info/", url.Values{}, nil, "", h.cfg.CreatorBaseURL+"/", true, false, &resp); err != nil {
		return WebUserProfile{}, err
	}
	if resp.User.SecUID != "" {
		h.mu.Lock()
		h.secUID = resp.User.SecUID
		h.mu.Unlock()
	}
	return WebUserProfile{
		UID:            resp.User.UID,
		SecUID:         resp.User.SecUID,
		ShortID:        resp.User.ShortID,
		Nickname:       resp.User.Nickname,
		Signature:      resp.User.Signature,
		AvatarURL:      firstString(resp.User.AvatarThumb.URLList),
		FollowerCount:  resp.User.FollowerCount,
		FollowingCount: resp.User.FollowingCount,
		TotalFavorited: resp.User.TotalFavorited,
		AwemeCount:     resp.User.AwemeCount,
	}, nil
}

func (h *HTTPWebTransport) UpdateSelfProfile(ctx context.Context, displayName, bio, avatarURL string) (WebUserProfile, error) {
	var dnPtr, bioPtr *string
	if displayName != "" {
		dnPtr = &displayName
	}
	if bio != "" {
		bioPtr = &bio
	}
	return h.updateSelfProfileFields(ctx, dnPtr, bioPtr, avatarURL)
}

func (h *HTTPWebTransport) updateSelfProfileFields(ctx context.Context, displayName, bio *string, avatarURL string) (WebUserProfile, error) {
	form := url.Values{}
	var dnVal, bioVal string
	if displayName != nil {
		dnVal = *displayName
		form.Set("nickname", dnVal)
	}
	if bio != nil {
		bioVal = *bio
		form.Set("signature", bioVal)
	}
	if avatarURL != "" {
		form.Set("avatar_uri", avatarURL)
	}
	var resp struct {
		User rawDYUser `json:"user"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/aweme/v1/web/commit/user/", url.Values{}, []byte(form.Encode()), "application/x-www-form-urlencoded", h.cfg.APIBaseURL+"/", false, true, &resp); err != nil {
		return WebUserProfile{}, err
	}
	prof := resp.User.toProfile()
	if prof.SecUID == "" {
		prof.SecUID = h.selfSecUID()
	}
	if prof.Nickname == "" && displayName != nil {
		prof.Nickname = dnVal
	}
	if prof.Signature == "" && bio != nil {
		prof.Signature = bioVal
	}
	if prof.AvatarURL == "" {
		prof.AvatarURL = avatarURL
	}
	return prof, nil
}

func (h *HTTPWebTransport) GetUserProfile(ctx context.Context, secUID string) (WebUserProfile, error) {
	q := url.Values{"sec_user_id": {secUID}}
	var resp struct {
		User rawDYUser `json:"user"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/aweme/v1/web/user/profile/other/", q, nil, "", h.cfg.APIBaseURL+"/", false, false, &resp); err != nil {
		return WebUserProfile{}, err
	}
	if resp.User.UID == "" && resp.User.SecUID == "" {
		return WebUserProfile{}, domain.WrapError(domain.ErrNotFound, "douyin user not found")
	}
	return resp.User.toProfile(), nil
}

func (h *HTTPWebTransport) ListConversations(ctx context.Context, pageSize int32, pageToken string) ([]WebConversation, string, error) {
	payload := map[string]any{"count": maxInt32(pageSize, 20), "cursor": pageToken}
	body, _ := json.Marshal(payload)
	var resp struct {
		Conversations []struct {
			ConversationID      string `json:"conversation_id"`
			ConversationShortID string `json:"conversation_short_id"`
			PeerUID             string `json:"peer_uid"`
			PeerSecUID          string `json:"peer_sec_uid"`
			Name                string `json:"name"`
			UnreadCount         int32  `json:"unread_count"`
			UpdatedAt           int64  `json:"updated_at"`
		} `json:"conversations"`
		NextCursor string `json:"next_cursor"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.IMBaseURL, "/v1/message/get_by_user_init", url.Values{}, body, "application/json", h.cfg.APIBaseURL+"/", false, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]WebConversation, 0, len(resp.Conversations))
	for _, c := range resp.Conversations {
		var ts time.Time
		if c.UpdatedAt > 0 {
			ts = time.Unix(c.UpdatedAt, 0).UTC()
		}
		out = append(out, WebConversation{
			ConversationID:      c.ConversationID,
			ConversationShortID: c.ConversationShortID,
			PeerUID:             c.PeerUID,
			PeerSecUID:          c.PeerSecUID,
			Name:                c.Name,
			UnreadCount:         c.UnreadCount,
			UpdatedAt:           ts,
		})
	}
	next := ""
	if len(out) > 0 && resp.NextCursor != "" && resp.NextCursor != "0" && resp.NextCursor != pageToken {
		next = resp.NextCursor
	}
	return out, next, nil
}

func (h *HTTPWebTransport) SearchUsers(ctx context.Context, query string, pageSize int32, pageToken string) ([]WebUserProfile, string, error) {
	q := url.Values{
		"keyword":        {query},
		"search_channel": {"aweme_user_web"},
		"count":          {strconv.Itoa(int(maxInt32(pageSize, 20)))},
		"offset":         {defaultStr(pageToken, "0")},
	}
	var resp struct {
		UserList []struct {
			UserInfo rawDYUser `json:"user_info"`
		} `json:"user_list"`
		HasMore any `json:"has_more"`
		Cursor  int `json:"cursor"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/aweme/v1/web/discover/search/", q, nil, "", h.cfg.APIBaseURL+"/", false, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]WebUserProfile, 0, len(resp.UserList))
	for _, item := range resp.UserList {
		out = append(out, item.UserInfo.toProfile())
	}
	next := ""
	if parseHasMore(resp.HasMore) && resp.Cursor > 0 {
		cand := strconv.Itoa(resp.Cursor)
		if cand != pageToken {
			next = cand
		}
	}
	return out, next, nil
}

func (h *HTTPWebTransport) ListFollowing(ctx context.Context, secUID string, pageSize int32, pageToken string) ([]WebUserProfile, string, error) {
	resolvedSecUID, err := h.ensureSelfSecUID(ctx, secUID)
	if err != nil {
		return nil, "", err
	}
	q := url.Values{
		"sec_user_id": {resolvedSecUID},
		"count":       {strconv.Itoa(int(maxInt32(pageSize, 20)))},
		"max_time":    {defaultStr(pageToken, "0")},
	}
	return h.listUserRelation(ctx, "/aweme/v1/web/user/following/list/", q, "followings", pageToken)
}

func (h *HTTPWebTransport) ListFollowers(ctx context.Context, secUID string, pageSize int32, pageToken string) ([]WebUserProfile, string, error) {
	resolvedSecUID, err := h.ensureSelfSecUID(ctx, secUID)
	if err != nil {
		return nil, "", err
	}
	q := url.Values{
		"sec_user_id": {resolvedSecUID},
		"count":       {strconv.Itoa(int(maxInt32(pageSize, 20)))},
		"max_time":    {defaultStr(pageToken, "0")},
	}
	return h.listUserRelation(ctx, "/aweme/v1/web/user/follower/list/", q, "followers", pageToken)
}

func (h *HTTPWebTransport) listUserRelation(ctx context.Context, path string, q url.Values, field, pageToken string) ([]WebUserProfile, string, error) {
	var resp struct {
		Followings []rawDYUser `json:"followings"`
		Followers  []rawDYUser `json:"followers"`
		HasMore    any         `json:"has_more"`
		MinTime    int64       `json:"min_time"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, path, q, nil, "", h.cfg.APIBaseURL+"/", false, false, &resp); err != nil {
		return nil, "", err
	}
	src := resp.Followings
	if field == "followers" {
		src = resp.Followers
	}
	out := make([]WebUserProfile, 0, len(src))
	for _, u := range src {
		out = append(out, u.toProfile())
	}
	next := ""
	if parseHasMore(resp.HasMore) && resp.MinTime > 0 {
		cand := strconv.FormatInt(resp.MinTime, 10)
		if cand != pageToken {
			next = cand
		}
	}
	return out, next, nil
}

func (h *HTTPWebTransport) ListMessages(ctx context.Context, conversationID string, pageSize int32, pageToken string) ([]WebIMMessage, string, error) {
	payload := map[string]any{
		"conversation_id": conversationID,
		"limit":           maxInt32(pageSize, 20),
		"cursor":          pageToken,
	}
	body, _ := json.Marshal(payload)
	var resp struct {
		Messages []struct {
			MessageID      string `json:"message_id"`
			ConversationID string `json:"conversation_id"`
			Sender         string `json:"sender"`
			Content        string `json:"content"`
			CreateTime     int64  `json:"create_time"`
		} `json:"messages"`
		NextCursor string `json:"next_cursor"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.IMBaseURL, "/v1/message/get_by_conversation", url.Values{}, body, "application/json", h.cfg.APIBaseURL+"/", false, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]WebIMMessage, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		text := m.Content
		kind := "text"
		var parsed struct {
			Text   string `json:"text"`
			ItemID string `json:"itemId"`
		}
		if json.Unmarshal([]byte(m.Content), &parsed) == nil && (parsed.Text != "" || parsed.ItemID != "") {
			text = parsed.Text
			if parsed.ItemID != "" {
				kind = "share_aweme"
			}
		}
		var ts time.Time
		if m.CreateTime > 0 {
			ts = time.Unix(m.CreateTime, 0).UTC()
		}
		out = append(out, WebIMMessage{
			MessageID:      m.MessageID,
			ConversationID: defaultStr(m.ConversationID, conversationID),
			SenderID:       m.Sender,
			Kind:           kind,
			Text:           text,
			ShareAwemeID:   parsed.ItemID,
			Timestamp:      ts,
		})
	}
	next := ""
	if len(out) > 0 && resp.NextCursor != "" && resp.NextCursor != "0" && resp.NextCursor != pageToken {
		next = resp.NextCursor
	}
	return out, next, nil
}

func (h *HTTPWebTransport) SendMessage(ctx context.Context, conversationID, text, replyToID, shareAwemeID string) (WebIMMessage, error) {
	msgType := 7
	contentMap := map[string]any{"text": text}
	kind := "text"
	if shareAwemeID != "" {
		msgType = 8
		contentMap = map[string]any{"itemId": shareAwemeID, "text": text}
		kind = "share_aweme"
	}
	contentBytes, _ := json.Marshal(contentMap)
	payload := map[string]any{
		"conversation_id": conversationID,
		"message_type":    msgType,
		"content":         string(contentBytes),
	}
	if replyToID != "" {
		payload["reply_to_message_id"] = replyToID
	}
	body, _ := json.Marshal(payload)
	var resp struct {
		MessageID string `json:"message_id"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.IMBaseURL, "/v1/message/send", url.Values{}, body, "application/json", h.cfg.APIBaseURL+"/", false, true, &resp); err != nil {
		return WebIMMessage{}, err
	}
	return WebIMMessage{
		MessageID:      defaultStr(resp.MessageID, fmt.Sprintf("msg-%d", h.now().UnixNano())),
		ConversationID: conversationID,
		Kind:           kind,
		Text:           text,
		ShareAwemeID:   shareAwemeID,
		ReplyToID:      replyToID,
		IsOutgoing:     true,
		Timestamp:      h.now().UTC(),
	}, nil
}

func (h *HTTPWebTransport) MarkRead(ctx context.Context, conversationID, upToMessageID string) error {
	payload := map[string]any{
		"conversation_id": conversationID,
		"read_index":      upToMessageID,
	}
	body, _ := json.Marshal(payload)
	return h.doSigned(ctx, http.MethodPost, h.cfg.IMBaseURL, "/v1/conversation/mark_read", url.Values{}, body, "application/json", h.cfg.APIBaseURL+"/", false, true, nil)
}

func (h *HTTPWebTransport) ListFeed(ctx context.Context, authorID, query, sortType, publishTime string, pageSize int32, pageToken string) ([]WebAweme, string, error) {
	countStr := strconv.Itoa(int(maxInt32(pageSize, 20)))
	var path string
	isModuleFeed := false
	refreshIdx := 1
	q := url.Values{}
	switch {
	case query != "":
		path = "/aweme/v1/web/general/search/single/"
		q.Set("keyword", query)
		q.Set("search_channel", "aweme_general")
		q.Set("sort_type", defaultStr(sortType, "0"))
		q.Set("publish_time", defaultStr(publishTime, "0"))
		q.Set("offset", defaultStr(pageToken, "0"))
		q.Set("count", countStr)
	case authorID != "":
		path = "/aweme/v1/web/aweme/post/"
		q.Set("sec_user_id", authorID)
		q.Set("max_cursor", defaultStr(pageToken, "0"))
		q.Set("count", countStr)
	default:
		isModuleFeed = true
		path = "/aweme/v1/web/module/feed/"
		if v, err := strconv.Atoi(strings.TrimSpace(pageToken)); err == nil && v > 0 {
			refreshIdx = v
		}
		q.Set("count", countStr)
		q.Set("refresh_index", strconv.Itoa(refreshIdx))
	}

	var resp struct {
		AwemeList []rawDYAweme `json:"aweme_list"`
		Data      []struct {
			AwemeInfo rawDYAweme `json:"aweme_info"`
		} `json:"data"`
		HasMore   any   `json:"has_more"`
		MaxCursor int64 `json:"max_cursor"`
		Cursor    int64 `json:"cursor"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, path, q, nil, "", h.cfg.APIBaseURL+"/", false, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]WebAweme, 0, len(resp.AwemeList)+len(resp.Data))
	for _, a := range resp.AwemeList {
		out = append(out, a.toAweme(h.cfg.APIBaseURL))
	}
	for _, d := range resp.Data {
		if d.AwemeInfo.AwemeID != "" {
			out = append(out, d.AwemeInfo.toAweme(h.cfg.APIBaseURL))
		}
	}
	next := ""
	if parseHasMore(resp.HasMore) && len(out) > 0 {
		c := resp.MaxCursor
		if c == 0 {
			c = resp.Cursor
		}
		if c > 0 {
			cand := strconv.FormatInt(c, 10)
			if cand != pageToken {
				next = cand
			}
		} else if isModuleFeed {
			next = strconv.Itoa(refreshIdx + 1)
		}
	}
	return out, next, nil
}

func (h *HTTPWebTransport) GetAwemeDetail(ctx context.Context, awemeID string) (WebAweme, error) {
	q := url.Values{"aweme_id": {awemeID}}
	var resp struct {
		AwemeDetail rawDYAweme `json:"aweme_detail"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/aweme/v1/web/aweme/detail/", q, nil, "", h.cfg.APIBaseURL+"/", false, false, &resp); err != nil {
		return WebAweme{}, err
	}
	if resp.AwemeDetail.AwemeID == "" {
		return WebAweme{}, domain.WrapError(domain.ErrNotFound, "douyin aweme not found")
	}
	return resp.AwemeDetail.toAweme(h.cfg.APIBaseURL), nil
}

func (h *HTTPWebTransport) PinAweme(ctx context.Context, awemeID string, pinned bool) (WebAweme, error) {
	op := "0"
	if pinned {
		op = "1"
	}
	form := url.Values{"aweme_id": {awemeID}, "op": {op}}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/aweme/v1/web/aweme/top/", url.Values{}, []byte(form.Encode()), "application/x-www-form-urlencoded", h.cfg.APIBaseURL+"/", false, true, nil); err != nil {
		return WebAweme{}, err
	}
	return WebAweme{AwemeID: awemeID, Pinned: pinned}, nil
}

func (h *HTTPWebTransport) SetFollow(ctx context.Context, targetSecUID string, follow bool) (WebUserProfile, error) {
	typ := "0"
	if follow {
		typ = "1"
	}
	form := url.Values{
		"sec_user_id": {targetSecUID},
		"type":        {typ},
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/aweme/v1/web/commit/follow/user/", url.Values{}, []byte(form.Encode()), "application/x-www-form-urlencoded", h.cfg.APIBaseURL+"/", false, true, nil); err != nil {
		return WebUserProfile{}, err
	}
	return WebUserProfile{SecUID: targetSecUID, IsFollowing: follow}, nil
}

func (h *HTTPWebTransport) ListComments(ctx context.Context, awemeID, parentCommentID string, pageSize int32, pageToken string) ([]WebComment, string, error) {
	path := "/aweme/v1/web/comment/list/"
	q := url.Values{
		"aweme_id": {awemeID},
		"cursor":   {defaultStr(pageToken, "0")},
		"count":    {strconv.Itoa(int(maxInt32(pageSize, 20)))},
	}
	if parentCommentID != "" {
		path = "/aweme/v1/web/comment/list/reply/"
		q.Set("item_id", awemeID)
		q.Set("comment_id", parentCommentID)
	}
	var resp struct {
		Comments []struct {
			CID        string    `json:"cid"`
			AwemeID    string    `json:"aweme_id"`
			ReplyID    string    `json:"reply_id"`
			Text       string    `json:"text"`
			DiggCount  int64     `json:"digg_count"`
			ReplyTotal int64     `json:"reply_comment_total"`
			CreateTime int64     `json:"create_time"`
			User       rawDYUser `json:"user"`
		} `json:"comments"`
		HasMore any   `json:"has_more"`
		Cursor  int64 `json:"cursor"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, path, q, nil, "", h.cfg.APIBaseURL+"/", false, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]WebComment, 0, len(resp.Comments))
	for _, c := range resp.Comments {
		var ts time.Time
		if c.CreateTime > 0 {
			ts = time.Unix(c.CreateTime, 0).UTC()
		}
		out = append(out, WebComment{
			CommentID:       c.CID,
			AwemeID:         defaultStr(c.AwemeID, awemeID),
			ParentCommentID: defaultStr(c.ReplyID, parentCommentID),
			AuthorID:        c.User.UID,
			AuthorName:      c.User.Nickname,
			AuthorAvatarURL: firstString(c.User.AvatarThumb.URLList),
			Text:            c.Text,
			DiggCount:       c.DiggCount,
			ReplyCount:      c.ReplyTotal,
			CreatedAt:       ts,
		})
	}
	next := ""
	if parseHasMore(resp.HasMore) && resp.Cursor > 0 {
		cand := strconv.FormatInt(resp.Cursor, 10)
		if cand != pageToken {
			next = cand
		}
	}
	return out, next, nil
}

func (h *HTTPWebTransport) PublishComment(ctx context.Context, awemeID, parentCommentID, text string) (WebComment, error) {
	form := url.Values{
		"aweme_id": {awemeID},
		"text":     {text},
	}
	if parentCommentID != "" {
		form.Set("reply_id", parentCommentID)
	}
	var resp struct {
		Comment struct {
			CID        string `json:"cid"`
			Text       string `json:"text"`
			CreateTime int64  `json:"create_time"`
		} `json:"comment"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/aweme/v1/web/comment/publish", url.Values{}, []byte(form.Encode()), "application/x-www-form-urlencoded", h.cfg.APIBaseURL+"/", false, true, &resp); err != nil {
		return WebComment{}, err
	}
	ts := h.now().UTC()
	if resp.Comment.CreateTime > 0 {
		ts = time.Unix(resp.Comment.CreateTime, 0).UTC()
	}
	return WebComment{
		CommentID:       defaultStr(resp.Comment.CID, fmt.Sprintf("cmt-%d", ts.UnixNano())),
		AwemeID:         awemeID,
		ParentCommentID: parentCommentID,
		Text:            defaultStr(resp.Comment.Text, text),
		CreatedAt:       ts,
	}, nil
}

func (h *HTTPWebTransport) DeleteComment(ctx context.Context, awemeID, commentID string) error {
	form := url.Values{"cid": {commentID}, "aweme_id": {awemeID}}
	return h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/aweme/v1/web/comment/delete/", url.Values{}, []byte(form.Encode()), "application/x-www-form-urlencoded", h.cfg.APIBaseURL+"/", false, true, nil)
}

func (h *HTTPWebTransport) PinComment(ctx context.Context, awemeID, commentID string, pinned bool) (WebComment, error) {
	op := "0"
	if pinned {
		op = "1"
	}
	form := url.Values{"aweme_id": {awemeID}, "cid": {commentID}, "op": {op}}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/aweme/v1/web/comment/top/", url.Values{}, []byte(form.Encode()), "application/x-www-form-urlencoded", h.cfg.APIBaseURL+"/", false, true, nil); err != nil {
		return WebComment{}, err
	}
	return WebComment{CommentID: commentID, AwemeID: awemeID, Pinned: pinned}, nil
}

func (h *HTTPWebTransport) SetAwemeDigg(ctx context.Context, awemeID string, like bool) (bool, error) {
	diggType := "0"
	if like {
		diggType = "1"
	}
	form := url.Values{"aweme_id": {awemeID}, "type": {diggType}}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/aweme/v1/web/commit/item/digg/", url.Values{}, []byte(form.Encode()), "application/x-www-form-urlencoded", h.cfg.APIBaseURL+"/", false, true, nil); err != nil {
		return false, err
	}
	return like, nil
}

func (h *HTTPWebTransport) SetCommentDigg(ctx context.Context, awemeID, commentID string, like bool) (bool, error) {
	diggType := "0"
	if like {
		diggType = "1"
	}
	form := url.Values{"aweme_id": {awemeID}, "cid": {commentID}, "digg_type": {diggType}}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/aweme/v1/web/comment/digg", url.Values{}, []byte(form.Encode()), "application/x-www-form-urlencoded", h.cfg.APIBaseURL+"/", false, true, nil); err != nil {
		return false, err
	}
	return like, nil
}

func (h *HTTPWebTransport) fetchUploadSTS(ctx context.Context) (WebUploadSTS, error) {
	var resp struct {
		Auth struct {
			AccessKeyID     string `json:"access_key_id"`
			SecretAccessKey string `json:"secret_access_key"`
			SessionToken    string `json:"session_token"`
			SpaceName       string `json:"space_name"`
		} `json:"auth"`
		AccessKeyID     string `json:"access_key_id"`
		SecretAccessKey string `json:"secret_access_key"`
		SessionToken    string `json:"session_token"`
		SpaceName       string `json:"space_name"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.CreatorBaseURL, "/web/api/media/upload/auth/v5/", url.Values{}, nil, "", h.cfg.CreatorBaseURL+"/", true, false, &resp); err != nil {
		return WebUploadSTS{}, err
	}
	sts := WebUploadSTS{
		AccessKeyID:     defaultStr(resp.Auth.AccessKeyID, resp.AccessKeyID),
		SecretAccessKey: defaultStr(resp.Auth.SecretAccessKey, resp.SecretAccessKey),
		SessionToken:    defaultStr(resp.Auth.SessionToken, resp.SessionToken),
		SpaceName:       defaultStr(resp.Auth.SpaceName, resp.SpaceName),
	}
	if sts.AccessKeyID == "" || sts.SecretAccessKey == "" {
		return WebUploadSTS{}, domain.WrapError(domain.ErrUpstreamTemporary, "Douyin upload STS credentials missing")
	}
	return sts, nil
}

func isVideoFilename(filename string) bool {
	switch path.Ext(strings.ToLower(strings.TrimSpace(filename))) {
	case ".mp4", ".mov", ".webm", ".mkv", ".avi", ".m4v", ".flv":
		return true
	default:
		return false
	}
}

func (h *HTTPWebTransport) UploadMedia(ctx context.Context, filename, mimeType string, data []byte, purpose string) (WebMediaObject, error) {
	sts, err := h.fetchUploadSTS(ctx)
	if err != nil {
		return WebMediaObject{}, err
	}
	lowerMime := strings.ToLower(strings.TrimSpace(mimeType))
	isVideo := strings.HasPrefix(lowerMime, "video/") || (!strings.HasPrefix(lowerMime, "image/") && (purpose == "video" || purpose == string(domain.ContentKindShortVideo) || (lowerMime == "" && isVideoFilename(filename))))
	service := VolcImageXService
	gatewayBase := h.cfg.ImageXBaseURL
	applyAction := "ApplyImageUpload"
	commitAction := "CommitImageUpload"
	if isVideo {
		service = VolcVODService
		gatewayBase = h.cfg.VODBaseURL
		applyAction = "ApplyUploadInner"
		commitAction = "CommitUploadInner"
	}

	applyQ := url.Values{
		"Action":    {applyAction},
		"Version":   {"2018-08-01"},
		"ServiceId": {defaultStr(sts.SpaceName, "douyin")},
	}
	if isVideo {
		applyQ.Set("SpaceName", defaultStr(sts.SpaceName, "douyin"))
		applyQ.Set("FileType", "video")
		applyQ.Set("FileSize", strconv.Itoa(len(data)))
	}
	applyHdr := SignVolcRequest(sts.AccessKeyID, sts.SecretAccessKey, sts.SessionToken, http.MethodGet, applyQ, nil, h.now(), service, VolcDefaultRegion)
	var applyResp struct {
		Result struct {
			UploadAddress struct {
				SessionKey  string   `json:"SessionKey"`
				UploadHosts []string `json:"UploadHosts"`
				StoreInfos  []struct {
					StoreURI string `json:"StoreUri"`
					Auth     string `json:"Auth"`
				} `json:"StoreInfos"`
			} `json:"UploadAddress"`
			InnerUploadAddress struct {
				UploadNodes []struct {
					SessionKey string `json:"SessionKey"`
					UploadHost string `json:"UploadHost"`
					StoreInfos []struct {
						StoreURI string `json:"StoreUri"`
						Auth     string `json:"Auth"`
					} `json:"StoreInfos"`
				} `json:"UploadNodes"`
			} `json:"InnerUploadAddress"`
		} `json:"Result"`
	}
	if err := h.doVolc(ctx, http.MethodGet, gatewayBase, applyQ, applyHdr, nil, &applyResp); err != nil {
		return WebMediaObject{}, err
	}

	var uploadHost, storeURI, ticket, sessionKey string
	if isVideo && len(applyResp.Result.InnerUploadAddress.UploadNodes) > 0 {
		n := applyResp.Result.InnerUploadAddress.UploadNodes[0]
		uploadHost = n.UploadHost
		sessionKey = n.SessionKey
		if len(n.StoreInfos) > 0 {
			storeURI = n.StoreInfos[0].StoreURI
			ticket = n.StoreInfos[0].Auth
		}
	} else {
		uploadHost = firstString(applyResp.Result.UploadAddress.UploadHosts)
		sessionKey = applyResp.Result.UploadAddress.SessionKey
		if len(applyResp.Result.UploadAddress.StoreInfos) > 0 {
			storeURI = applyResp.Result.UploadAddress.StoreInfos[0].StoreURI
			ticket = applyResp.Result.UploadAddress.StoreInfos[0].Auth
		}
	}
	if uploadHost == "" || storeURI == "" {
		return WebMediaObject{}, domain.WrapError(domain.ErrUpstreamTemporary, "Douyin upload address missing host or store URI")
	}

	uploadURL := uploadHost
	if !strings.HasPrefix(uploadURL, "http://") && !strings.HasPrefix(uploadURL, "https://") {
		uploadURL = "https://" + uploadURL
	}
	uploadURL = strings.TrimRight(uploadURL, "/") + "/upload/v1/" + strings.TrimLeft(storeURI, "/")
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, bytes.NewReader(data))
	if err != nil {
		return WebMediaObject{}, domain.WrapError(domain.ErrInvalidArgument, "failed to create Douyin upload request")
	}
	upReq.Header.Set("Authorization", ticket)
	upReq.Header.Set("Content-CRC32", fmt.Sprintf("%08x", crc32.ChecksumIEEE(data)))
	if mimeType != "" {
		upReq.Header.Set("Content-Type", mimeType)
	}
	upResp, err := h.client.Do(upReq)
	if err != nil {
		return WebMediaObject{}, wrapTransportError("upload media bytes", err)
	}
	upRaw, readErr := io.ReadAll(io.LimitReader(upResp.Body, 1<<20))
	_ = upResp.Body.Close()
	if readErr != nil {
		return WebMediaObject{}, wrapTransportError("read media upload response", readErr)
	}
	if upResp.StatusCode >= 400 {
		return WebMediaObject{}, mapWebError(upResp.StatusCode, 0, "media upload failed", upResp.Header, h.now())
	}
	if len(bytes.TrimSpace(upRaw)) > 0 {
		var upEnv struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(upRaw, &upEnv) == nil && upEnv.Code != 0 && upEnv.Code != 2000 {
			return WebMediaObject{}, mapWebError(http.StatusBadGateway, upEnv.Code, defaultStr(upEnv.Message, "media upload rejected"), upResp.Header, h.now())
		}
	}

	commitQ := url.Values{
		"Action":    {commitAction},
		"Version":   {"2018-08-01"},
		"ServiceId": {defaultStr(sts.SpaceName, "douyin")},
	}
	if isVideo {
		commitQ.Set("SpaceName", defaultStr(sts.SpaceName, "douyin"))
	}
	commitBody, _ := json.Marshal(map[string]any{"SessionKey": sessionKey})
	commitHdr := SignVolcRequest(sts.AccessKeyID, sts.SecretAccessKey, sts.SessionToken, http.MethodPost, commitQ, commitBody, h.now(), service, VolcDefaultRegion)
	commitHdr.Set("Content-Type", "application/json")
	if err := h.doVolc(ctx, http.MethodPost, gatewayBase, commitQ, commitHdr, commitBody, nil); err != nil {
		return WebMediaObject{}, err
	}
	mediaBase := uploadHost
	if !strings.HasPrefix(mediaBase, "http://") && !strings.HasPrefix(mediaBase, "https://") {
		mediaBase = "https://" + mediaBase
	}
	return WebMediaObject{
		URI:      storeURI,
		URL:      strings.TrimRight(mediaBase, "/") + "/" + strings.TrimLeft(storeURI, "/"),
		Filename: filename,
		MimeType: mimeType,
	}, nil
}

func (h *HTTPWebTransport) doVolc(ctx context.Context, method, baseURL string, query url.Values, hdr http.Header, body []byte, out any) error {
	fullURL := strings.TrimRight(baseURL, "/") + "/?" + query.Encode()
	var r io.Reader
	if len(body) > 0 {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, r)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, "invalid Volcengine upload request")
	}
	for k, vs := range hdr {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return wrapTransportError("volcengine "+method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return wrapTransportError("volcengine read", err)
	}
	if resp.StatusCode >= 400 {
		return mapWebError(resp.StatusCode, 0, "Volcengine upload gateway error", resp.Header, h.now())
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 {
		var metaEnv struct {
			ResponseMetadata struct {
				Error struct {
					Code    string `json:"Code"`
					Message string `json:"Message"`
				} `json:"Error"`
			} `json:"ResponseMetadata"`
		}
		if json.Unmarshal(trimmed, &metaEnv) == nil && metaEnv.ResponseMetadata.Error.Code != "" {
			return mapWebError(http.StatusBadGateway, 0, "Volcengine "+metaEnv.ResponseMetadata.Error.Code+": "+metaEnv.ResponseMetadata.Error.Message, resp.Header, h.now())
		}
		if out != nil {
			if err := json.Unmarshal(trimmed, out); err != nil {
				return domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON from Volcengine gateway")
			}
		}
	}
	return nil
}

func (h *HTTPWebTransport) DownloadMedia(ctx context.Context, uriOrURL string) (WebMediaObject, error) {
	rawURL := strings.TrimSpace(uriOrURL)
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		return WebMediaObject{}, domain.WrapError(domain.ErrInvalidArgument, "download target must be an http/https URL")
	}
	headers := http.Header{}
	if h.cfg.UserAgent != "" {
		headers.Set("User-Agent", h.cfg.UserAgent)
	}
	if h.cfg.APIBaseURL != "" {
		headers.Set("Referer", h.cfg.APIBaseURL+"/")
	}
	data, meta, _, err := providerkit.FetchSafeURLWithHeaders(ctx, h.safeMediaClient(), rawURL, maxDYMediaBytes, headers)
	if err != nil {
		return WebMediaObject{}, err
	}
	return WebMediaObject{
		URI:      rawURL,
		URL:      rawURL,
		MimeType: meta.MimeType,
		Data:     data,
	}, nil
}

func (h *HTTPWebTransport) createAwemeInternal(ctx context.Context, kind, title, desc string, mediaURIs, tags []string, visibility int, scheduledAt time.Time, isDraft bool) (WebAweme, error) {
	item := map[string]any{
		"text":            desc,
		"visibility_type": visibility,
	}
	if title != "" {
		item["item_title"] = title
	}
	if isDraft {
		item["draft"] = 1
	}
	if kind == "video" && len(mediaURIs) > 0 {
		item["video_id"] = mediaURIs[0]
	} else if len(mediaURIs) > 0 {
		images := make([]map[string]any, 0, len(mediaURIs))
		for _, u := range mediaURIs {
			images = append(images, map[string]any{"uri": u})
		}
		item["images"] = images
	}
	if len(tags) > 0 {
		item["hashtags"] = tags
	}
	if !scheduledAt.IsZero() {
		item["timing"] = scheduledAt.Unix()
	}
	body, _ := json.Marshal(item)
	var resp struct {
		AwemeID string `json:"aweme_id"`
		ItemID  string `json:"item_id"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.CreatorBaseURL, "/web/api/media/aweme/create_v2/", url.Values{}, body, "application/json", h.cfg.CreatorBaseURL+"/", true, true, &resp); err != nil {
		return WebAweme{}, err
	}
	id := defaultStr(resp.AwemeID, resp.ItemID)
	status := "published"
	if isDraft {
		status = "draft"
	} else if !scheduledAt.IsZero() {
		status = "scheduled"
	}
	return WebAweme{
		AwemeID:     id,
		Kind:        kind,
		Title:       title,
		Desc:        desc,
		ShareURL:    h.cfg.APIBaseURL + "/video/" + id,
		MediaURLs:   mediaURIs,
		Tags:        tags,
		CreatedAt:   h.now().UTC(),
		ScheduledAt: scheduledAt,
		Status:      status,
	}, nil
}

func (h *HTTPWebTransport) CreateAweme(ctx context.Context, kind, title, desc string, mediaURIs, tags []string, visibility int, scheduledAt time.Time) (WebAweme, error) {
	return h.createAwemeInternal(ctx, kind, title, desc, mediaURIs, tags, visibility, scheduledAt, false)
}

func (h *HTTPWebTransport) SaveDraft(ctx context.Context, kind, title, desc string, mediaURIs, tags []string, visibility int) (WebAweme, error) {
	return h.createAwemeInternal(ctx, kind, title, desc, mediaURIs, tags, visibility, time.Time{}, true)
}

func (h *HTTPWebTransport) DeleteAweme(ctx context.Context, awemeID string) error {
	body, _ := json.Marshal(map[string]any{"aweme_id": awemeID})
	return h.doSigned(ctx, http.MethodPost, h.cfg.CreatorBaseURL, "/web/api/media/aweme/delete/", url.Values{}, body, "application/json", h.cfg.CreatorBaseURL+"/", true, true, nil)
}

func parseRawFolderID(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" || s == "0" || s == `""` {
		return ""
	}
	if strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`) {
		var str string
		if json.Unmarshal(raw, &str) == nil {
			return strings.TrimSpace(str)
		}
	}
	if n, err := strconv.ParseUint(s, 10, 64); err == nil {
		if n == 0 {
			return ""
		}
		return strconv.FormatUint(n, 10)
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n == 0 {
			return ""
		}
		return strconv.FormatInt(n, 10)
	}
	return s
}

func (h *HTTPWebTransport) ListCollectionFolders(ctx context.Context) ([]WebCollectionFolder, error) {
	var resp struct {
		CollectsList []struct {
			CollectsIDStr string          `json:"collects_id_str"`
			CollectsID    json.RawMessage `json:"collects_id"`
			CollectsName  string          `json:"collects_name"`
			TotalNumber   int64           `json:"total_number"`
		} `json:"collects_list"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/aweme/v1/web/collects/list/", url.Values{}, nil, "", h.cfg.APIBaseURL+"/", false, false, &resp); err != nil {
		return nil, err
	}
	out := make([]WebCollectionFolder, 0, len(resp.CollectsList))
	for _, f := range resp.CollectsList {
		out = append(out, WebCollectionFolder{
			FolderID:  defaultStr(f.CollectsIDStr, parseRawFolderID(f.CollectsID)),
			Name:      f.CollectsName,
			ItemCount: f.TotalNumber,
		})
	}
	return out, nil
}

func (h *HTTPWebTransport) ListFavorites(ctx context.Context, folderID string, pageSize int32, pageToken string) ([]WebAweme, string, error) {
	path := "/aweme/v1/web/aweme/favorite/"
	var q url.Values
	if fid := strings.TrimSpace(folderID); fid != "" {
		path = "/aweme/v1/web/collects/video/list/"
		q = url.Values{
			"collects_id": {fid},
			"cursor":      {defaultStr(pageToken, "0")},
			"count":       {strconv.Itoa(int(maxInt32(pageSize, 18)))},
		}
	} else {
		secUID, err := h.ensureSelfSecUID(ctx, "")
		if err != nil {
			return nil, "", err
		}
		q = url.Values{
			"sec_user_id": {secUID},
			"max_cursor":  {defaultStr(pageToken, "0")},
			"count":       {strconv.Itoa(int(maxInt32(pageSize, 18)))},
		}
	}
	var resp struct {
		AwemeList []rawDYAweme `json:"aweme_list"`
		HasMore   any          `json:"has_more"`
		MaxCursor int64        `json:"max_cursor"`
		Cursor    int64        `json:"cursor"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, path, q, nil, "", h.cfg.APIBaseURL+"/", false, false, &resp); err != nil {
		return nil, "", err
	}
	out := make([]WebAweme, 0, len(resp.AwemeList))
	for _, a := range resp.AwemeList {
		aw := a.toAweme(h.cfg.APIBaseURL)
		aw.Collected = true
		out = append(out, aw)
	}
	next := ""
	if parseHasMore(resp.HasMore) {
		c := resp.MaxCursor
		if c == 0 {
			c = resp.Cursor
		}
		if c > 0 {
			cand := strconv.FormatInt(c, 10)
			if cand != pageToken {
				next = cand
			}
		}
	}
	return out, next, nil
}

func (h *HTTPWebTransport) SetCollectAweme(ctx context.Context, awemeID string, collect bool) (WebAweme, error) {
	action := "0"
	if collect {
		action = "1"
	}
	form := url.Values{"aweme_id": {awemeID}, "action": {action}}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/aweme/v1/web/aweme/collect/", url.Values{}, []byte(form.Encode()), "application/x-www-form-urlencoded", h.cfg.APIBaseURL+"/", false, true, nil); err != nil {
		return WebAweme{}, err
	}
	return WebAweme{AwemeID: awemeID, Collected: collect}, nil
}

func (h *HTTPWebTransport) MoveCollectAweme(ctx context.Context, awemeID, folderID, folderName string, remove bool) (WebAweme, error) {
	op := "add"
	if remove {
		op = "remove"
	}
	form := url.Values{
		"item_ids":      {awemeID},
		"collects_id":   {folderID},
		"collects_name": {folderName},
		"action":        {op},
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/aweme/v1/web/collects/video/move/", url.Values{}, []byte(form.Encode()), "application/x-www-form-urlencoded", h.cfg.APIBaseURL+"/", false, true, nil); err != nil {
		return WebAweme{}, err
	}
	return WebAweme{AwemeID: awemeID, Collected: !remove}, nil
}

type rawDYUser struct {
	UID         string `json:"uid"`
	SecUID      string `json:"sec_uid"`
	ShortID     string `json:"short_id"`
	Nickname    string `json:"nickname"`
	Signature   string `json:"signature"`
	AvatarThumb struct {
		URLList []string `json:"url_list"`
	} `json:"avatar_thumb"`
	FollowerCount  int64 `json:"follower_count"`
	FollowingCount int64 `json:"following_count"`
	TotalFavorited int64 `json:"total_favorited"`
	AwemeCount     int64 `json:"aweme_count"`
	FollowStatus   int   `json:"follow_status"`
}

func (u rawDYUser) toProfile() WebUserProfile {
	return WebUserProfile{
		UID:            u.UID,
		SecUID:         u.SecUID,
		ShortID:        u.ShortID,
		Nickname:       u.Nickname,
		Signature:      u.Signature,
		AvatarURL:      firstString(u.AvatarThumb.URLList),
		FollowerCount:  u.FollowerCount,
		FollowingCount: u.FollowingCount,
		TotalFavorited: u.TotalFavorited,
		AwemeCount:     u.AwemeCount,
		IsFollowing:    u.FollowStatus > 0,
	}
}

type rawDYAweme struct {
	AwemeID    string    `json:"aweme_id"`
	Desc       string    `json:"desc"`
	CreateTime int64     `json:"create_time"`
	IsTop      int       `json:"is_top"`
	Author     rawDYUser `json:"author"`
	Statistics struct {
		DiggCount    int64 `json:"digg_count"`
		CommentCount int64 `json:"comment_count"`
		ShareCount   int64 `json:"share_count"`
		CollectCount int64 `json:"collect_count"`
		PlayCount    int64 `json:"play_count"`
	} `json:"statistics"`
	Video struct {
		Cover struct {
			URLList []string `json:"url_list"`
		} `json:"cover"`
		PlayAddr struct {
			URLList []string `json:"url_list"`
		} `json:"play_addr"`
	} `json:"video"`
	Images []struct {
		URLList []string `json:"url_list"`
	} `json:"images"`
}

func (a rawDYAweme) toAweme(baseURL string) WebAweme {
	kind := "video"
	mediaURLs := make([]string, 0)
	if len(a.Images) > 0 {
		kind = "gallery"
		for _, img := range a.Images {
			if u := firstString(img.URLList); u != "" {
				mediaURLs = append(mediaURLs, u)
			}
		}
	} else if u := firstString(a.Video.PlayAddr.URLList); u != "" {
		mediaURLs = append(mediaURLs, u)
	}
	ts := time.Time{}
	if a.CreateTime > 0 {
		ts = time.Unix(a.CreateTime, 0).UTC()
	}
	return WebAweme{
		AwemeID:      a.AwemeID,
		AuthorID:     a.Author.UID,
		AuthorSecUID: a.Author.SecUID,
		AuthorName:   a.Author.Nickname,
		Kind:         kind,
		Title:        a.Desc,
		Desc:         a.Desc,
		ShareURL:     strings.TrimRight(baseURL, "/") + "/video/" + a.AwemeID,
		CoverURL:     firstString(a.Video.Cover.URLList),
		MediaURLs:    mediaURLs,
		DiggCount:    a.Statistics.DiggCount,
		CommentCount: a.Statistics.CommentCount,
		ShareCount:   a.Statistics.ShareCount,
		CollectCount: a.Statistics.CollectCount,
		PlayCount:    a.Statistics.PlayCount,
		Pinned:       a.IsTop == 1,
		CreatedAt:    ts,
		Status:       "published",
	}
}

func parseHasMore(v any) bool {
	switch tv := v.(type) {
	case bool:
		return tv
	case float64:
		return tv > 0
	case int:
		return tv > 0
	case int64:
		return tv > 0
	case string:
		s := strings.ToLower(strings.TrimSpace(tv))
		return s == "1" || s == "true"
	default:
		return false
	}
}

func firstString(ss []string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func defaultStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func maxInt32(v, fallback int32) int32 {
	if v <= 0 {
		return fallback
	}
	return v
}
