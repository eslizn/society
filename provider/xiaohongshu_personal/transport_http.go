package xiaohongshupersonal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
)

// HTTPTransport implements Transport against Xiaohongshu Web, Creator Center,
// and an optional rnote.dev-compatible data gateway (inspired by mom-index).
type HTTPTransport struct {
	cfg     Config
	client  *http.Client
	signer  RequestSigner
	session *SessionManager
	now     func() time.Time

	mu      sync.RWMutex
	cookies map[string]string
	b1      string
	selfID  string
}

// NewHTTPTransport creates a live signed HTTP transport for xiaohongshu.personal_web.
func NewHTTPTransport(cfg Config, client *http.Client, signer RequestSigner, now func() time.Time) *HTTPTransport {
	if client == nil {
		client = newDefaultHTTPClient()
	}
	cryptoCfg := DefaultCryptoConfig()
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
	return &HTTPTransport{
		cfg:     cfg,
		client:  client,
		signer:  signer,
		session: NewSessionManager(cryptoCfg, now()),
		now:     now,
		cookies: cookies,
		b1:      cfg.B1,
	}
}

func (h *HTTPTransport) SetCredentials(_ context.Context, creds Credentials) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.TrimSpace(creds.Cookie) != "" {
		for k, v := range parseCookieHeader(creds.Cookie) {
			h.cookies[k] = v
		}
	}
	if strings.TrimSpace(creds.A1) != "" {
		h.cookies["a1"] = strings.TrimSpace(creds.A1)
	}
	if strings.TrimSpace(creds.WebSession) != "" {
		h.cookies["web_session"] = strings.TrimSpace(creds.WebSession)
	}
	if strings.TrimSpace(creds.B1) != "" {
		b1 := strings.TrimSpace(creds.B1)
		h.cookies["b1"] = b1
		h.b1 = b1
	}
	if h.cookies["a1"] == "" {
		h.cookies["a1"] = GenerateA1(h.now())
	}
	if h.cookies["webId"] == "" {
		h.cookies["webId"] = GenerateWebID(h.cookies["a1"])
	}
	return nil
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
	parts := make([]string, 0, len(cookies))
	for k, v := range cookies {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "; ")
}

func (h *HTTPTransport) mergeSetCookies(hdr http.Header) {
	if hdr == nil {
		return
	}
	scs := hdr.Values("Set-Cookie")
	if len(scs) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, sc := range scs {
		pair, _, _ := strings.Cut(sc, ";")
		k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if ok && k != "" {
			h.cookies[k] = v
		}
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

func (h *HTTPTransport) doSigned(ctx context.Context, method, baseURL, uri string, params map[string]any, payload any, out any) error {
	cookies := h.snapshotCookies()
	h.mu.RLock()
	selfID := h.selfID
	b1 := h.b1
	h.mu.RUnlock()

	sigHdr, err := h.signer.SignHeaders(SignHeadersRequest{
		Method:     method,
		URI:        uri,
		Cookies:    cookies,
		Params:     params,
		Payload:    payload,
		Timestamp:  h.now(),
		Session:    h.session,
		SignFormat: h.pickSignFormat(uri),
		UserID:     selfID,
		XRap:       needsXRap(uri),
		ExplicitB1: b1,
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
	req.Header.Set("User-Agent", h.cfg.UserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Origin", "https://www.xiaohongshu.com")
	req.Header.Set("Referer", "https://www.xiaohongshu.com/")
	req.Header.Set("Cookie", h.cookieString(cookies))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json;charset=UTF-8")
	}
	for k, vs := range sigHdr {
		for _, v := range vs {
			req.Header.Set(k, v)
		}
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

func (h *HTTPTransport) CreateQRCode(ctx context.Context) (QRChallenge, error) {
	var resp struct {
		Data struct {
			QRID string `json:"qr_id"`
			Code string `json:"code"`
			URL  string `json:"url"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/login/qrcode/create", nil, map[string]any{"qr_type": 1}, &resp); err != nil {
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
	params := map[string]any{"qr_id": qrID, "code": code}
	var resp struct {
		Data struct {
			CodeStatus int `json:"code_status"`
			LoginInfo  struct {
				UserID  string `json:"user_id"`
				Session string `json:"session"`
			} `json:"login_info"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/api/sns/web/v1/login/qrcode/status", params, nil, &resp); err != nil {
		return QRStatus{}, err
	}
	if resp.Data.CodeStatus == 2 {
		if resp.Data.LoginInfo.Session != "" {
			h.mu.Lock()
			h.cookies["web_session"] = resp.Data.LoginInfo.Session
			h.mu.Unlock()
		}
		// Trigger post-login activation endpoint best-effort.
		_ = h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/login/activate", nil, map[string]any{}, nil)
	}
	return QRStatus{
		CodeStatus: resp.Data.CodeStatus,
		WebSession: resp.Data.LoginInfo.Session,
		UserID:     resp.Data.LoginInfo.UserID,
		Cookie:     h.cookieString(h.snapshotCookies()),
	}, nil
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
	var loginResp struct {
		Data struct {
			UserID  string `json:"user_id"`
			Session string `json:"session"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/login/code", nil, map[string]any{"phone": phone, "mobile_token": checkResp.Data.MobileToken, "zone": "86"}, &loginResp); err != nil {
		return UserProfile{}, err
	}
	if loginResp.Data.Session != "" {
		h.mu.Lock()
		h.cookies["web_session"] = loginResp.Data.Session
		h.selfID = loginResp.Data.UserID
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
	delete(h.cookies, "web_session")
	h.mu.Unlock()
	return nil
}

func (h *HTTPTransport) GetSelfInfo(ctx context.Context) (UserProfile, error) {
	var resp struct {
		Data struct {
			UserID   string `json:"user_id"`
			RedID    string `json:"red_id"`
			Nickname string `json:"nickname"`
			Desc     string `json:"desc"`
			Images   string `json:"images"`
			Guest    bool   `json:"guest"`
		} `json:"data"`
	}
	if err := h.doSigned(ctx, http.MethodGet, h.cfg.APIBaseURL, "/api/sns/web/v2/user/me", nil, nil, &resp); err != nil {
		return UserProfile{}, err
	}
	if resp.Data.Guest {
		return UserProfile{}, mapAPIError(http.StatusUnauthorized, -100, "guest session requires login", nil, h.now())
	}
	if resp.Data.UserID != "" {
		h.mu.Lock()
		h.selfID = resp.Data.UserID
		h.mu.Unlock()
	}
	return UserProfile{
		UserID:    resp.Data.UserID,
		RedID:     resp.Data.RedID,
		Nickname:  resp.Data.Nickname,
		Desc:      resp.Data.Desc,
		AvatarURL: resp.Data.Images,
	}, nil
}

func (h *HTTPTransport) UpdateSelfProfile(ctx context.Context, displayName, bio, avatarURL string) (UserProfile, error) {
	payload := map[string]any{}
	if displayName != "" {
		payload["nickname"] = displayName
	}
	if bio != "" {
		payload["desc"] = bio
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
	return UserProfile{
		UserID:    uid,
		RedID:     resp.Data.RedID,
		Nickname:  defaultStr(resp.Data.Nickname, displayName),
		Desc:      defaultStr(resp.Data.Desc, bio),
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
	if resp.Data.HasMore {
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
	if resp.Data.HasMore {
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
		out = append(out, item.toNote())
	}
	return out, resp.Data.CursorScore, nil
}

func (h *HTTPTransport) ListUserPosted(ctx context.Context, userID string, pageSize int32, pageToken string) ([]Note, string, error) {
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
		return nil, "", err
	}
	out := make([]Note, 0, len(resp.Data.Notes))
	for _, n := range resp.Data.Notes {
		out = append(out, n.toNote(h.now()))
	}
	next := ""
	if resp.Data.HasMore {
		next = resp.Data.Cursor
	}
	return out, next, nil
}

func (h *HTTPTransport) SearchNotes(ctx context.Context, query, sort, noteType string, useGateway bool, pageSize int32, pageToken string) ([]Note, string, error) {
	if useGateway && h.cfg.DataGatewayURL != "" && h.cfg.DataGatewayAPIKey != "" {
		return h.searchViaGateway(ctx, query, sort, pageSize)
	}
	page := defaultInt(pageToken, 1)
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
		if (errors.Is(err, domain.ErrRateLimited) || errors.Is(err, domain.ErrAuthRequired)) &&
			h.cfg.DataGatewayURL != "" && h.cfg.DataGatewayAPIKey != "" {
			return h.searchViaGateway(ctx, query, sort, pageSize)
		}
		return nil, "", err
	}
	out := make([]Note, 0, len(resp.Data.Items))
	for _, item := range resp.Data.Items {
		out = append(out, item.toNote())
	}
	next := ""
	if resp.Data.HasMore {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

// searchViaGateway implements the rnote.dev-compatible API contract used by
// mihang123/mom-index/collectors/xhs_collector.py.
func (h *HTTPTransport) searchViaGateway(ctx context.Context, query, sort string, pageSize int32) ([]Note, string, error) {
	q := url.Values{
		"keyword": {query},
		"count":   {strconv.Itoa(int(maxInt32(pageSize, 20)))},
		"sort":    {defaultStr(sort, "general")},
	}
	endpoint := strings.TrimRight(h.cfg.DataGatewayURL, "/") + "/crawler/search/notes?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", domain.WrapError(domain.ErrInvalidArgument, "invalid data_gateway_url")
	}
	req.Header.Set("X-API-Key", h.cfg.DataGatewayAPIKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", h.cfg.UserAgent)

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, "", wrapTransportError("data gateway search", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, "", wrapTransportError("read data gateway", err)
	}
	if resp.StatusCode >= 400 {
		return nil, "", mapAPIError(resp.StatusCode, 0, "data gateway search error", resp.Header, h.now())
	}
	// Matches mom-index response path: data.data.data.items[].note (or note_card).
	var parsed struct {
		Data struct {
			Data struct {
				Items []struct {
					ID       string      `json:"id"`
					Note     *rawXHSNote `json:"note"`
					NoteCard *rawXHSNote `json:"note_card"`
				} `json:"items"`
			} `json:"data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, "", domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON from data gateway")
	}
	out := make([]Note, 0, len(parsed.Data.Data.Items))
	for _, it := range parsed.Data.Data.Items {
		n := it.Note
		if n == nil {
			n = it.NoteCard
		}
		if n != nil {
			out = append(out, n.toNote(h.now()))
		}
	}
	return out, "", nil
}

func (h *HTTPTransport) GetNoteDetail(ctx context.Context, noteID, xsecToken, xsecSource string) (Note, error) {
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
		return Note{}, err
	}
	if len(resp.Data.Items) == 0 {
		return Note{}, domain.WrapError(domain.ErrNotFound, "xiaohongshu note not found")
	}
	return resp.Data.Items[0].toNote(), nil
}

func (h *HTTPTransport) PinNote(ctx context.Context, noteID string, pinned bool) (Note, error) {
	payload := map[string]any{"note_id": noteID, "pinned": pinned}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/note/top", nil, payload, nil); err != nil {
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

func (h *HTTPTransport) UploadMedia(ctx context.Context, filename, mimeType string, data []byte, purpose string) (MediaObject, error) {
	fileType := "image"
	if strings.HasPrefix(strings.ToLower(mimeType), "video/") || purpose == "video" {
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
	if !strings.HasPrefix(fileIDOrURL, "http://") && !strings.HasPrefix(fileIDOrURL, "https://") {
		return MediaObject{}, domain.WrapError(domain.ErrInvalidArgument, "download target must be an http/https URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileIDOrURL, nil)
	if err != nil {
		return MediaObject{}, domain.WrapError(domain.ErrInvalidArgument, "invalid download URL")
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return MediaObject{}, wrapTransportError("download media", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		return MediaObject{}, mapAPIError(resp.StatusCode, 0, "media download failed", resp.Header, h.now())
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return MediaObject{}, wrapTransportError("read media", err)
	}
	return MediaObject{
		URL:      fileIDOrURL,
		MimeType: resp.Header.Get("Content-Type"),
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
		return nil, "", err
	}
	out := make([]Comment, 0, len(resp.Data.Comments))
	for _, c := range resp.Data.Comments {
		ts := h.now().UTC()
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
	if resp.Data.HasMore {
		next = resp.Data.Cursor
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
	payload := map[string]any{
		"note_id":    noteID,
		"comment_id": commentID,
		"pinned":     pinned,
	}
	if err := h.doSigned(ctx, http.MethodPost, h.cfg.APIBaseURL, "/api/sns/web/v1/comment/top", nil, payload, nil); err != nil {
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
		note := n.toNote(h.now())
		note.Collected = true
		out = append(out, note)
	}
	next := ""
	if resp.Data.HasMore {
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
	n := it.NoteCard.toNote(time.Now())
	if n.NoteID == "" {
		n.NoteID = it.ID
	}
	n.XSecToken = defaultStr(n.XSecToken, it.XSecToken)
	return n
}

type rawXHSNote struct {
	ID           string `json:"id"`
	NoteID       string `json:"note_id"`
	Type         string `json:"type"`
	Title        string `json:"title"`
	DisplayTitle string `json:"display_title"`
	Desc         string `json:"desc"`
	User         struct {
		UserID   string `json:"user_id"`
		Nickname string `json:"nickname"`
	} `json:"user"`
	InteractInfo struct {
		LikedCount     any `json:"liked_count"`
		CollectedCount any `json:"collected_count"`
		CommentCount   any `json:"comment_count"`
		ShareCount     any `json:"share_count"`
	} `json:"interact_info"`
	Cover struct {
		URLDefault string `json:"url_default"`
		URL        string `json:"url"`
	} `json:"cover"`
	TagList []struct {
		Name string `json:"name"`
	} `json:"tag_list"`
	Time int64 `json:"time"`
}

func (rn rawXHSNote) toNote(fallbackNow time.Time) Note {
	id := defaultStr(rn.NoteID, rn.ID)
	title := defaultStr(rn.Title, rn.DisplayTitle)
	tags := make([]string, 0, len(rn.TagList))
	for _, t := range rn.TagList {
		if t.Name != "" {
			tags = append(tags, t.Name)
		}
	}
	ts := fallbackNow.UTC()
	if rn.Time > 0 {
		ts = time.UnixMilli(rn.Time).UTC()
	}
	return Note{
		NoteID:       id,
		AuthorID:     rn.User.UserID,
		AuthorName:   rn.User.Nickname,
		Kind:         defaultStr(rn.Type, "normal"),
		Title:        title,
		Desc:         rn.Desc,
		ShareURL:     "https://www.xiaohongshu.com/explore/" + id,
		CoverURL:     defaultStr(rn.Cover.URLDefault, rn.Cover.URL),
		Tags:         tags,
		LikedCount:   parseAnyCount(rn.InteractInfo.LikedCount),
		CollectCount: parseAnyCount(rn.InteractInfo.CollectedCount),
		CommentCount: parseAnyCount(rn.InteractInfo.CommentCount),
		ShareCount:   parseAnyCount(rn.InteractInfo.ShareCount),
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
