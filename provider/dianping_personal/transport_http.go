package dianpingpersonal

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
	"github.com/eslizn/society/core/providerkit"
)

// HTTPTransport talks to Dianping C-side Web/H5 endpoints with optional
// data_gateway_url fallback. Final redirect URLs and Content-Type are checked
// BEFORE JSON decoding so login/yoda/error redirects map cleanly to domain
// sentinel errors without ever attempting anti-bot or WOFF font bypasses.
type HTTPTransport struct {
	client            *http.Client
	customHTTP        bool
	now               func() time.Time
	webBaseURL        string
	mobileBaseURL     string
	userAgent         string
	cityID            int
	dataGatewayURL    string
	dataGatewayAPIKey string

	mu     sync.RWMutex
	cookie string
	selfID string
}

// NewHTTPTransport creates a live HTTP Dianping transport using Proxy: nil when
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
	cityID := cfg.CityID
	if cityID <= 0 {
		cityID = 2
	}
	return &HTTPTransport{
		client:            client,
		now:               now,
		webBaseURL:        strings.TrimRight(defaultStr(cfg.WebBaseURL, defaultWebBaseURL), "/"),
		mobileBaseURL:     strings.TrimRight(defaultStr(cfg.MobileBaseURL, defaultMobileBaseURL), "/"),
		userAgent:         defaultStr(cfg.UserAgent, defaultUserAgent),
		cityID:            cityID,
		dataGatewayURL:    strings.TrimRight(cfg.DataGatewayURL, "/"),
		dataGatewayAPIKey: cfg.DataGatewayAPIKey,
		cookie:            cfg.Cookie,
		selfID:            cfg.MemberID,
	}
}

func (t *HTTPTransport) SetCookie(_ context.Context, cookie string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cookie = strings.TrimSpace(cookie)
	return nil
}

func (t *HTTPTransport) ClearCookie(_ context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cookie = ""
	return nil
}

func (t *HTTPTransport) SetSelfMemberID(memberID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.selfID = strings.TrimSpace(memberID)
}

func (t *HTTPTransport) HasSession() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return hasSessionCookie(t.cookie)
}

func (t *HTTPTransport) SelfMemberID() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.selfID
}

func (t *HTTPTransport) safeMediaClient() *http.Client {
	if t.customHTTP {
		return t.client
	}
	return nil
}

func checkDianpingAPICode(body []byte) error {
	var env struct {
		Code    *int   `json:"code"`
		Msg     string `json:"msg"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &env); err != nil || env.Code == nil {
		return nil
	}
	code := *env.Code
	if code == 0 || code == 200 {
		return nil
	}
	msg := strings.TrimSpace(defaultStr(env.Msg, env.Message))
	if msg == "" {
		msg = fmt.Sprintf("dianping API error code %d", code)
	}
	low := strings.ToLower(msg)
	switch {
	case code == http.StatusUnauthorized || code == 10001 || strings.Contains(low, "login") || strings.Contains(msg, "登录"):
		return domain.WrapError(domain.ErrAuthRequired, msg,
			domain.WithRetryable(false, 0),
			domain.WithDetail("api_code", code))
	case code == http.StatusForbidden || strings.Contains(low, "verify") || strings.Contains(low, "captcha"):
		return domain.WrapError(domain.ErrPermissionDenied, msg,
			domain.WithRetryable(false, 0),
			domain.WithDetail("api_code", code))
	case code == http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, msg,
			domain.WithDetail("api_code", code))
	case code == http.StatusTooManyRequests:
		return domain.WrapError(domain.ErrRateLimited, msg,
			domain.WithRetryable(true, 0),
			domain.WithDetail("api_code", code))
	case code == http.StatusBadRequest:
		return domain.WrapError(domain.ErrInvalidArgument, msg,
			domain.WithDetail("api_code", code))
	default:
		return domain.WrapError(domain.ErrUpstreamTemporary, msg,
			domain.WithRetryable(true, 0),
			domain.WithDetail("api_code", code))
	}
}

func (t *HTTPTransport) getJSON(ctx context.Context, fullURL string, gatewayPath string, out any) error {
	if !t.HasSession() && t.dataGatewayURL != "" && gatewayPath != "" {
		return t.doGatewayJSON(ctx, gatewayPath, out)
	}
	err := t.doDirectJSON(ctx, fullURL, out)
	if err == nil {
		return nil
	}
	if t.dataGatewayURL != "" && gatewayPath != "" && (errors.Is(err, domain.ErrPermissionDenied) || errors.Is(err, domain.ErrAuthRequired)) {
		return t.doGatewayJSON(ctx, gatewayPath, out)
	}
	return err
}

func (t *HTTPTransport) doDirectJSON(ctx context.Context, fullURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return wrapTransportError("build dianping request", err)
	}
	t.mu.RLock()
	cookie := t.cookie
	t.mu.RUnlock()
	req.Header.Set("User-Agent", t.userAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", t.mobileBaseURL+"/")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return wrapTransportError("execute dianping request", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return wrapTransportError("read dianping response", readErr)
	}

	finalURL := fullURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	if err := classifyRedirectOrBody(finalURL, resp.StatusCode, resp.Header.Get("Content-Type"), body, resp.Header, t.now().UTC()); err != nil {
		return err
	}
	if err := checkDianpingAPICode(body); err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode Dianping JSON response",
			domain.WithRetryable(true, 0))
	}
	return nil
}

func (t *HTTPTransport) doGatewayJSON(ctx context.Context, gatewayPath string, out any) error {
	fullURL := t.dataGatewayURL + "/" + strings.TrimLeft(gatewayPath, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return wrapTransportError("build dianping gateway request", err)
	}
	req.Header.Set("User-Agent", t.userAgent)
	req.Header.Set("Accept", "application/json")
	if t.dataGatewayAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+t.dataGatewayAPIKey)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return wrapTransportError("execute dianping gateway request", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return wrapTransportError("read dianping gateway response", readErr)
	}
	finalURL := fullURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	if err := classifyRedirectOrBody(finalURL, resp.StatusCode, resp.Header.Get("Content-Type"), body, resp.Header, t.now().UTC()); err != nil {
		return err
	}
	if err := checkDianpingAPICode(body); err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode Dianping gateway JSON response",
			domain.WithRetryable(true, 0))
	}
	return nil
}

func (t *HTTPTransport) doDirectFormJSON(ctx context.Context, fullURL string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, strings.NewReader(form.Encode()))
	if err != nil {
		return wrapTransportError("build dianping form request", err)
	}
	t.mu.RLock()
	cookie := t.cookie
	t.mu.RUnlock()
	req.Header.Set("User-Agent", t.userAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	req.Header.Set("Referer", t.mobileBaseURL+"/")
	req.Header.Set("Origin", t.mobileBaseURL)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return wrapTransportError("execute dianping form request", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return wrapTransportError("read dianping form response", readErr)
	}

	finalURL := fullURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	if err := classifyRedirectOrBody(finalURL, resp.StatusCode, resp.Header.Get("Content-Type"), body, resp.Header, t.now().UTC()); err != nil {
		return err
	}
	if err := checkDianpingAPICode(body); err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode Dianping JSON response",
			domain.WithRetryable(true, 0))
	}
	return nil
}

func (t *HTTPTransport) postFormJSON(ctx context.Context, fullURL string, form url.Values, out any) error {
	return t.doDirectFormJSON(ctx, fullURL, form, out)
}

func (t *HTTPTransport) GetMember(ctx context.Context, memberID string) (domain.Entity, error) {
	id := strings.TrimSpace(memberID)
	if id == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "member_id is required")
	}
	q := url.Values{"memberId": {id}}
	var resp struct {
		Code int `json:"code"`
		Data *struct {
			MemberID     string `json:"memberId"`
			NickName     string `json:"nickName"`
			UserFace     string `json:"userFace"`
			UserDesc     string `json:"userDesc"`
			VIPLevel     int64  `json:"vipLevel"`
			ReviewCount  int64  `json:"reviewCount"`
			CheckinCount int64  `json:"checkinCount"`
			Followers    int64  `json:"fansCount"`
			FollowCount  *int64 `json:"followCount"`
		} `json:"data"`
	}
	gatewayPath := "/dianping/member?" + q.Encode()
	if err := t.getJSON(ctx, t.mobileBaseURL+"/member/ajax/memberInfo?"+q.Encode(), gatewayPath, &resp); err != nil {
		return domain.Entity{}, err
	}
	if resp.Data == nil && t.HasSession() && t.dataGatewayURL != "" {
		if err := t.doGatewayJSON(ctx, gatewayPath, &resp); err != nil {
			return domain.Entity{}, err
		}
	}
	if resp.Data == nil {
		return domain.Entity{}, domain.WrapError(domain.ErrAuthRequired, "Dianping memberInfo returned null data",
			domain.WithRetryable(false, 0),
			domain.WithRemediation("provide a fresh logged-in Dianping Cookie (dper) or configure data_gateway_url"))
	}
	d := resp.Data
	mid := defaultStr(d.MemberID, id)
	extras := domain.Extras{
		"dianping.vip_level":     d.VIPLevel,
		"dianping.review_count":  d.ReviewCount,
		"dianping.checkin_count": d.CheckinCount,
		"dianping.followers":     d.Followers,
	}
	if d.FollowCount != nil {
		extras["dianping.following"] = *d.FollowCount
	}
	return domain.Entity{
		Subject:   domain.UserSubject(mid),
		Platform:  Platform,
		Name:      d.NickName,
		Handle:    mid,
		AvatarURL: d.UserFace,
		Bio:       stripHTML(d.UserDesc),
		Extras:    extras,
	}, nil
}

func (t *HTTPTransport) SearchMembers(ctx context.Context, query string, pageSize int32) ([]domain.Entity, error) {
	q := url.Values{
		"keyword":  {strings.TrimSpace(query)},
		"pageSize": {strconv.Itoa(int(maxInt32(pageSize, 20)))},
	}
	var resp struct {
		Code int `json:"code"`
		Data *struct {
			List []struct {
				MemberID     json.RawMessage `json:"memberId"`
				NickName     string          `json:"nickName"`
				UserFace     string          `json:"userFace"`
				UserDesc     string          `json:"userDesc"`
				VIPLevel     int64           `json:"vipLevel"`
				ReviewCount  int64           `json:"reviewCount"`
				CheckinCount int64           `json:"checkinCount"`
				Followers    int64           `json:"fansCount"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := t.getJSON(ctx, t.mobileBaseURL+"/search/ajax/member?"+q.Encode(), "/dianping/search_members?"+q.Encode(), &resp); err != nil {
		return nil, err
	}
	if resp.Data == nil {
		return []domain.Entity{}, nil
	}
	out := make([]domain.Entity, 0, len(resp.Data.List))
	for _, m := range resp.Data.List {
		id := strings.Trim(strings.TrimSpace(string(m.MemberID)), `"`)
		if id == "" {
			continue
		}
		out = append(out, domain.Entity{
			Subject:   domain.UserSubject(id),
			Platform:  Platform,
			Name:      m.NickName,
			Handle:    id,
			AvatarURL: m.UserFace,
			Bio:       stripHTML(m.UserDesc),
			Extras: domain.Extras{
				"dianping.vip_level":     m.VIPLevel,
				"dianping.review_count":  m.ReviewCount,
				"dianping.checkin_count": m.CheckinCount,
				"dianping.followers":     m.Followers,
			},
		})
	}
	return out, nil
}

func (t *HTTPTransport) SearchShops(ctx context.Context, query string, pageSize int32, pageToken string) ([]domain.Entity, string, error) {
	kw := strings.TrimSpace(query)
	if kw == "" {
		return []domain.Entity{}, "", nil
	}
	page, _ := strconv.Atoi(pageToken)
	if page <= 0 {
		page = 1
	}
	cityID := t.cityID
	if cityID <= 0 {
		cityID = 2
	}
	q := url.Values{
		"keyword": {kw},
		"page":    {strconv.Itoa(page)},
		"cityId":  {strconv.Itoa(cityID)},
	}
	if pageSize > 0 {
		q.Set("pageSize", strconv.Itoa(int(pageSize)))
	}
	type shopItem struct {
		ShopID      json.RawMessage `json:"shopId"`
		ShopName    string          `json:"shopName"`
		Star        int             `json:"shopPower"`
		ReviewCount int64           `json:"reviewCount"`
		AvgPrice    float64         `json:"avgPrice"`
		Address     string          `json:"address"`
	}
	var resp struct {
		Code int `json:"code"`
		Data *struct {
			List    []shopItem `json:"list"`
			HasMore bool       `json:"hasMore"`
		} `json:"data"`
		List []shopItem `json:"list"`
	}
	webURL := fmt.Sprintf("%s/search/keyword/%d/0_%s?%s", t.webBaseURL, cityID, url.PathEscape(kw), q.Encode())
	gatewayPath := "/dianping/search/shops?" + q.Encode()
	if err := t.getJSON(ctx, webURL, gatewayPath, &resp); err != nil {
		return nil, "", err
	}
	raw := resp.List
	hasMore := false
	if resp.Data != nil {
		raw = resp.Data.List
		hasMore = resp.Data.HasMore
	}
	out := make([]domain.Entity, 0, len(raw))
	for _, s := range raw {
		sid := strings.Trim(strings.TrimSpace(string(s.ShopID)), `"`)
		if sid == "" {
			continue
		}
		var priceText string
		if s.AvgPrice > 0 {
			priceText = fmt.Sprintf("%.0f", s.AvgPrice)
		}
		obf := containsPUA(s.ShopName) || containsPUA(s.Address)
		out = append(out, domain.Entity{
			Subject:  domain.ShopSubject(sid),
			Platform: Platform,
			Handle:   sid,
			Name:     defaultStr(s.ShopName, sid),
			Shop: &domain.ShopFacet{
				Rating:      normalizeStar(s.Star),
				ReviewCount: s.ReviewCount,
				PriceText:   priceText,
				Address:     s.Address,
				Obfuscated:  obf,
			},
			Extras: domain.Extras{
				"dianping.shop_id":         sid,
				"dianping.shop_name":       s.ShopName,
				"dianping.text_obfuscated": obf,
			},
		})
	}
	next := ""
	if hasMore && len(out) > 0 {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

func (t *HTTPTransport) GetOwnProfile(ctx context.Context) (domain.Entity, error) {
	uid := t.SelfMemberID()
	if uid == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrAuthRequired, "member_id is required to fetch Dianping profile")
	}
	ent, err := t.GetMember(ctx, uid)
	if err != nil {
		return domain.Entity{}, err
	}
	ent.Subject = domain.SelfSubject()
	ent.UpdatedAt = t.now().UTC()
	return ent, nil
}

func (t *HTTPTransport) UpdateOwnProfile(ctx context.Context, displayName, bio, avatarURL string) (domain.Entity, error) {
	form := url.Values{}
	if displayName != "" {
		form.Set("nickName", displayName)
	}
	if bio != "" {
		form.Set("userDesc", bio)
	}
	if avatarURL != "" {
		form.Set("userFace", avatarURL)
	}
	var resp struct {
		Code int `json:"code"`
		Data *struct {
			MemberID string `json:"memberId"`
			NickName string `json:"nickName"`
			UserDesc string `json:"userDesc"`
			UserFace string `json:"userFace"`
		} `json:"data"`
	}
	if err := t.postFormJSON(ctx, t.mobileBaseURL+"/member/ajax/updateProfile", form, &resp); err != nil {
		return domain.Entity{}, err
	}
	uid := t.SelfMemberID()
	name, desc, face := displayName, bio, avatarURL
	if resp.Data != nil {
		uid = defaultStr(resp.Data.MemberID, uid)
		name = defaultStr(resp.Data.NickName, name)
		desc = defaultStr(resp.Data.UserDesc, desc)
		face = defaultStr(resp.Data.UserFace, face)
	}
	return domain.Entity{
		Subject:   domain.SelfSubject(),
		Platform:  Platform,
		Handle:    uid,
		Name:      name,
		AvatarURL: face,
		Bio:       desc,
		UpdatedAt: t.now().UTC(),
	}, nil
}

type nobleFeedItem struct {
	FeedID    json.RawMessage `json:"feedId"`
	FeedType  int             `json:"feedType"`
	Title     string          `json:"title"`
	Content   string          `json:"content"`
	MainText  string          `json:"mainText"`
	AddTime   int64           `json:"addTime"`
	Star      int             `json:"star"`
	AvgPrice  float64         `json:"avgPrice"`
	ShopID    json.RawMessage `json:"shopId"`
	ShopName  string          `json:"shopName"`
	AuthorID  json.RawMessage `json:"userId"`
	Author    string          `json:"userNickName"`
	AvatarURL string          `json:"userFace"`
	Pics      []string        `json:"pics"`
	URL       string          `json:"url"`
}

func (it nobleFeedItem) toPublication(webBaseURL, fallbackAuthorID string) domain.Publication {
	id := strings.Trim(strings.TrimSpace(string(it.FeedID)), `"`)
	shopID := strings.Trim(strings.TrimSpace(string(it.ShopID)), `"`)
	authorID := defaultStr(strings.Trim(strings.TrimSpace(string(it.AuthorID)), `"`), fallbackAuthorID)
	body := stripHTML(defaultStr(it.Content, it.MainText))
	title := stripHTML(it.Title)

	kind := domain.ContentKindPost
	switch it.FeedType {
	case 1101:
		kind = domain.ContentKindMoment
	case 4208:
		kind = domain.ContentKindArticle
	default:
		kind = domain.ContentKindPost
	}
	var pubTime time.Time
	if it.AddTime > 1e12 {
		pubTime = time.UnixMilli(it.AddTime).UTC()
	} else if it.AddTime > 0 {
		pubTime = time.Unix(it.AddTime, 0).UTC()
	}
	var media []domain.MediaRef
	for _, p := range it.Pics {
		if isValidHTTPURL(p) {
			media = append(media, domain.MediaRef{RemoteURL: p, MimeType: "image/jpeg"})
		}
	}
	remoteURL := it.URL
	if remoteURL == "" && id != "" {
		remoteURL = fmt.Sprintf("%s/review/%s", webBaseURL, id)
	}
	extras := domain.Extras{
		"dianping.feed_type":       int64(it.FeedType),
		"dianping.text_obfuscated": containsPUA(title) || containsPUA(body),
	}
	if shopID != "" {
		extras["dianping.shop_id"] = shopID
	}
	if it.ShopName != "" {
		extras["dianping.shop_name"] = it.ShopName
	}
	if it.Star > 0 {
		extras["dianping.star"] = normalizeStar(it.Star)
	}
	if it.AvgPrice > 0 {
		extras["dianping.avg_price"] = it.AvgPrice
	}
	return domain.Publication{
		Subject:         domain.PublicationSubject(id, ""),
		PublicationID:   id,
		RemoteID:        id,
		RemoteURL:       remoteURL,
		Platform:        Platform,
		Kind:            kind,
		Status:          domain.PublishStatusPublished,
		AuthorID:        authorID,
		AuthorName:      it.Author,
		AuthorHandle:    authorID,
		AuthorAvatarURL: it.AvatarURL,
		Title:           title,
		Body:            body,
		Media:           media,
		PublishedAt:     pubTime,
		CreatedAt:       pubTime,
		UpdatedAt:       pubTime,
		Extras:          extras,
	}
}

func (t *HTTPTransport) ListUserFeeds(ctx context.Context, memberID string, feedKind string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	id := strings.TrimSpace(memberID)
	if id == "" {
		id = t.SelfMemberID()
	}
	if id == "" {
		return nil, "", domain.WrapError(domain.ErrInvalidArgument, "author_id or member_id is required")
	}
	page, _ := strconv.Atoi(pageToken)
	if page <= 0 {
		page = 1
	}
	q := url.Values{
		"memberId": {id},
		"page":     {strconv.Itoa(page)},
	}
	if pageSize > 0 {
		q.Set("pageSize", strconv.Itoa(int(pageSize)))
	}
	var resp struct {
		Code int `json:"code"`
		Data *struct {
			List    []nobleFeedItem `json:"list"`
			Feeds   []nobleFeedItem `json:"feeds"`
			HasMore bool            `json:"hasMore"`
		} `json:"data"`
	}
	gatewayPath := "/dianping/user_feeds?" + q.Encode()
	if err := t.getJSON(ctx, t.mobileBaseURL+"/member/ajax/NobleUserFeeds?"+q.Encode(), gatewayPath, &resp); err != nil {
		return nil, "", err
	}
	if resp.Data == nil && t.HasSession() && t.dataGatewayURL != "" {
		if err := t.doGatewayJSON(ctx, gatewayPath, &resp); err != nil {
			return nil, "", err
		}
	}
	if resp.Data == nil {
		return nil, "", domain.WrapError(domain.ErrAuthRequired, "Dianping NobleUserFeeds returned null data (unauthenticated session)",
			domain.WithRetryable(false, 0),
			domain.WithRemediation("provide a fresh logged-in Dianping Cookie (dper) or configure data_gateway_url"))
	}
	raw := resp.Data.List
	if len(raw) == 0 {
		raw = resp.Data.Feeds
	}
	out := make([]domain.Publication, 0, len(raw))
	for _, it := range raw {
		pub := it.toPublication(t.webBaseURL, id)
		if pub.PublicationID == "" {
			continue
		}
		if feedKind == "checkin" && pub.Kind != domain.ContentKindMoment {
			continue
		}
		if feedKind == "guide" && pub.Kind != domain.ContentKindArticle {
			continue
		}
		if feedKind == "review" && pub.Kind != domain.ContentKindPost {
			continue
		}
		out = append(out, pub)
	}
	next := ""
	if resp.Data.HasMore && len(out) > 0 {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

func (t *HTTPTransport) GetFeedItem(ctx context.Context, itemID string) (domain.Publication, error) {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "item_id is required")
	}
	q := url.Values{"feedId": {id}}
	var resp struct {
		Code int            `json:"code"`
		Data *nobleFeedItem `json:"data"`
	}
	if err := t.getJSON(ctx, t.mobileBaseURL+"/member/ajax/feedDetail?"+q.Encode(), "/dianping/feed?"+q.Encode(), &resp); err != nil {
		return domain.Publication{}, err
	}
	if resp.Data == nil {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("dianping feed item %q not found", id))
	}
	return resp.Data.toPublication(t.webBaseURL, ""), nil
}

func (t *HTTPTransport) ReadArticle(ctx context.Context, itemID string) (domain.ArticleContent, error) {
	pub, err := t.GetFeedItem(ctx, itemID)
	if err != nil {
		return domain.ArticleContent{}, err
	}
	title := defaultStr(pub.Title, "Dianping Feed "+pub.PublicationID)
	md := "# " + title + "\n\n" + pub.Body
	return domain.ArticleContent{
		Subject:     domain.PublicationSubject(pub.PublicationID, ""),
		Title:       title,
		Author:      pub.AuthorName,
		SourceName:  "大众点评",
		URL:         pub.RemoteURL,
		Markdown:    md,
		PublishedAt: pub.PublishedAt,
		Media:       pub.Media,
		Extras:      pub.Extras,
	}, nil
}

func (t *HTTPTransport) FollowMember(ctx context.Context, targetID, kind string, follow bool) error {
	id := strings.TrimSpace(targetID)
	if id == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "target_id is required")
	}
	path := "/member/ajax/unfollow"
	if follow {
		path = "/member/ajax/follow"
	}
	form := url.Values{
		"targetId": {id},
		"kind":     {defaultStr(kind, "user")},
	}
	return t.postFormJSON(ctx, t.mobileBaseURL+path, form, nil)
}

func (t *HTTPTransport) ReplyReview(ctx context.Context, contentID, parentCommentID, text string) (domain.Comment, error) {
	cid := strings.TrimSpace(contentID)
	if cid == "" || strings.TrimSpace(text) == "" {
		return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, "content_id and text are required")
	}
	form := url.Values{
		"contentId": {cid},
		"content":   {text},
	}
	if strings.TrimSpace(parentCommentID) != "" {
		form.Set("replyCommentId", strings.TrimSpace(parentCommentID))
	}
	var resp struct {
		Code int `json:"code"`
		Data *struct {
			CommentID json.RawMessage `json:"commentId"`
			AddTime   int64           `json:"addTime"`
		} `json:"data"`
	}
	if err := t.postFormJSON(ctx, t.mobileBaseURL+"/review/ajax/addComment", form, &resp); err != nil {
		return domain.Comment{}, err
	}
	commentID := fmt.Sprintf("dp-cmt-%d", t.now().UTC().UnixNano())
	ts := t.now().UTC()
	if resp.Data != nil {
		if rawID := strings.Trim(strings.TrimSpace(string(resp.Data.CommentID)), `"`); rawID != "" {
			commentID = rawID
		}
		if resp.Data.AddTime > 1e12 {
			ts = time.UnixMilli(resp.Data.AddTime).UTC()
		} else if resp.Data.AddTime > 0 {
			ts = time.Unix(resp.Data.AddTime, 0).UTC()
		}
	}
	return domain.Comment{
		Subject:         domain.CommentSubject(cid, commentID),
		CommentID:       commentID,
		Platform:        Platform,
		Target:          domain.PublicationSubject(cid, ""),
		ParentCommentID: strings.TrimSpace(parentCommentID),
		AuthorID:        t.SelfMemberID(),
		Text:            text,
		CreatedAt:       ts,
		Extras:          domain.Extras{"dianping.text_obfuscated": containsPUA(text)},
	}, nil
}

func (t *HTTPTransport) DeleteReviewComment(ctx context.Context, contentID, commentID string) error {
	cid := strings.TrimSpace(commentID)
	if cid == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "comment_id is required")
	}
	form := url.Values{
		"contentId": {strings.TrimSpace(contentID)},
		"commentId": {cid},
	}
	return t.postFormJSON(ctx, t.mobileBaseURL+"/review/ajax/deleteComment", form, nil)
}

func (t *HTTPTransport) SetReaction(ctx context.Context, contentID, commentID, _ string, active bool) (bool, error) {
	action := "0"
	if active {
		action = "1"
	}
	form := url.Values{
		"contentId": {strings.TrimSpace(contentID)},
		"action":    {action},
	}
	if strings.TrimSpace(commentID) != "" {
		form.Set("commentId", strings.TrimSpace(commentID))
	}
	if err := t.postFormJSON(ctx, t.mobileBaseURL+"/review/ajax/flower", form, nil); err != nil {
		return false, err
	}
	return active, nil
}

func (t *HTTPTransport) ListShopReviews(ctx context.Context, shopID string, pageSize int32, pageToken string) ([]domain.Comment, string, error) {
	id := strings.TrimSpace(shopID)
	if id == "" {
		return nil, "", domain.WrapError(domain.ErrInvalidArgument, "content_id (shop_id) is required")
	}
	page, _ := strconv.Atoi(pageToken)
	if page <= 0 {
		page = 1
	}
	q := url.Values{
		"shopId": {id},
		"page":   {strconv.Itoa(page)},
	}
	if pageSize > 0 {
		q.Set("pageSize", strconv.Itoa(int(pageSize)))
	}
	var resp struct {
		Reviews []struct {
			ReviewID   json.RawMessage `json:"reviewId"`
			AuthorID   json.RawMessage `json:"userId"`
			AuthorName string          `json:"userNickName"`
			AvatarURL  string          `json:"userFace"`
			Text       string          `json:"reviewBody"`
			Star       int             `json:"star"`
			AvgPrice   float64         `json:"avgPrice"`
			LikeCount  int64           `json:"flowerTotal"`
			AddTime    int64           `json:"addTime"`
		} `json:"reviews"`
		HasMore bool `json:"hasMore"`
	}
	if err := t.getJSON(ctx, t.webBaseURL+"/ajax/json/shopDynamic/allReview?"+q.Encode(), "/dianping/shop_reviews?"+q.Encode(), &resp); err != nil {
		return nil, "", err
	}
	out := make([]domain.Comment, 0, len(resp.Reviews))
	for _, r := range resp.Reviews {
		rid := strings.Trim(strings.TrimSpace(string(r.ReviewID)), `"`)
		text := stripHTML(r.Text)
		var ts time.Time
		if r.AddTime > 1e12 {
			ts = time.UnixMilli(r.AddTime).UTC()
		} else if r.AddTime > 0 {
			ts = time.Unix(r.AddTime, 0).UTC()
		}
		extras := domain.Extras{
			"dianping.text_obfuscated": containsPUA(text),
		}
		if r.Star > 0 {
			extras["dianping.star"] = normalizeStar(r.Star)
		}
		if r.AvgPrice > 0 {
			extras["dianping.avg_price"] = r.AvgPrice
		}
		out = append(out, domain.Comment{
			Subject:         domain.CommentSubject(id, rid),
			CommentID:       rid,
			Platform:        Platform,
			Target:          domain.ShopSubject(id),
			AuthorID:        strings.Trim(strings.TrimSpace(string(r.AuthorID)), `"`),
			AuthorName:      r.AuthorName,
			AuthorAvatarURL: r.AvatarURL,
			Text:            text,
			LikeCount:       r.LikeCount,
			CreatedAt:       ts,
			Extras:          extras,
		})
	}
	next := ""
	if resp.HasMore && len(out) > 0 {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

func (t *HTTPTransport) ListCollections(ctx context.Context, pageSize int32, pageToken string) ([]domain.CollectionItem, string, error) {
	page, _ := strconv.Atoi(pageToken)
	if page <= 0 {
		page = 1
	}
	q := url.Values{
		"page": {strconv.Itoa(page)},
	}
	if mid := strings.TrimSpace(t.SelfMemberID()); mid != "" {
		q.Set("memberId", mid)
	}
	if pageSize > 0 {
		q.Set("pageSize", strconv.Itoa(int(pageSize)))
	}
	var resp struct {
		Data *struct {
			List []struct {
				ShopID   json.RawMessage `json:"shopId"`
				ShopName string          `json:"shopName"`
				Address  string          `json:"address"`
				AvgPrice float64         `json:"avgPrice"`
				Star     int             `json:"star"`
			} `json:"list"`
			HasMore bool `json:"hasMore"`
		} `json:"data"`
	}
	gatewayPath := "/dianping/collections?" + q.Encode()
	if err := t.getJSON(ctx, t.mobileBaseURL+"/member/ajax/favorShops?"+q.Encode(), gatewayPath, &resp); err != nil {
		return nil, "", err
	}
	if resp.Data == nil && t.HasSession() && t.dataGatewayURL != "" {
		if err := t.doGatewayJSON(ctx, gatewayPath, &resp); err != nil {
			return nil, "", err
		}
	}
	if resp.Data == nil {
		return nil, "", domain.WrapError(domain.ErrAuthRequired, "Dianping collections returned null data",
			domain.WithRetryable(false, 0))
	}
	out := make([]domain.CollectionItem, 0, len(resp.Data.List))
	for _, s := range resp.Data.List {
		sid := strings.Trim(strings.TrimSpace(string(s.ShopID)), `"`)
		src := domain.ShopSubject(sid)
		out = append(out, domain.CollectionItem{
			Subject:  domain.CollectionSubject(sid),
			ItemID:   sid,
			Platform: Platform,
			Kind:     "shop",
			Title:    s.ShopName,
			Text:     s.Address,
			Source:   &src,
			URL:      fmt.Sprintf("%s/shop/%s", t.webBaseURL, sid),
		})
	}
	next := ""
	if resp.Data.HasMore && len(out) > 0 {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

func (t *HTTPTransport) GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error) {
	items, _, err := t.ListCollections(ctx, 50, "1")
	if err != nil {
		return domain.CollectionItem{}, err
	}
	for _, it := range items {
		if it.ItemID == strings.TrimSpace(itemID) {
			return it, nil
		}
	}
	return domain.CollectionItem{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("dianping collection %q not found", itemID))
}

func (t *HTTPTransport) SaveCollection(ctx context.Context, item domain.CollectionItem) (domain.CollectionItem, error) {
	shopID := strings.TrimSpace(item.ItemID)
	if shopID == "" && item.Source != nil {
		shopID = strings.TrimSpace(item.Source.ID)
	}
	if shopID == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "shop_id is required to save a Dianping collection")
	}
	form := url.Values{"shopId": {shopID}}
	if item.Title != "" {
		form.Set("title", item.Title)
	}
	if item.Text != "" {
		form.Set("note", item.Text)
	}
	if len(item.Tags) > 0 {
		form.Set("tags", strings.Join(item.Tags, ","))
	}
	var resp struct {
		Code int `json:"code"`
		Data *struct {
			ShopID   json.RawMessage `json:"shopId"`
			ShopName string          `json:"shopName"`
			Address  string          `json:"address"`
		} `json:"data"`
	}
	if err := t.postFormJSON(ctx, t.mobileBaseURL+"/member/ajax/addFavorShop", form, &resp); err != nil {
		return domain.CollectionItem{}, err
	}
	id := shopID
	title := item.Title
	text := item.Text
	if resp.Data != nil {
		id = defaultStr(strings.Trim(strings.TrimSpace(string(resp.Data.ShopID)), `"`), id)
		title = defaultStr(resp.Data.ShopName, title)
		text = defaultStr(resp.Data.Address, text)
	}
	now := t.now().UTC()
	src := domain.ShopSubject(id)
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(id),
		ItemID:    id,
		Platform:  Platform,
		Kind:      defaultStr(item.Kind, "shop"),
		Title:     title,
		Text:      text,
		Source:    &src,
		Tags:      item.Tags,
		URL:       fmt.Sprintf("%s/shop/%s", t.webBaseURL, id),
		CreatedAt: now,
		UpdatedAt: now,
	}, nil
}

func (t *HTTPTransport) UpdateCollection(ctx context.Context, itemID string, text *string, addTags, removeTags []string) (domain.CollectionItem, error) {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "item_id is required")
	}
	form := url.Values{"shopId": {id}}
	if text != nil {
		form.Set("note", *text)
	}
	if len(addTags) > 0 {
		form.Set("addTags", strings.Join(addTags, ","))
	}
	if len(removeTags) > 0 {
		form.Set("removeTags", strings.Join(removeTags, ","))
	}
	if err := t.postFormJSON(ctx, t.mobileBaseURL+"/member/ajax/updateFavorShop", form, nil); err != nil {
		return domain.CollectionItem{}, err
	}
	src := domain.ShopSubject(id)
	it := domain.CollectionItem{
		Subject:   domain.CollectionSubject(id),
		ItemID:    id,
		Platform:  Platform,
		Kind:      "shop",
		Source:    &src,
		Tags:      addTags,
		URL:       fmt.Sprintf("%s/shop/%s", t.webBaseURL, id),
		UpdatedAt: t.now().UTC(),
	}
	if text != nil {
		it.Text = *text
	}
	return it, nil
}

func (t *HTTPTransport) DeleteCollection(ctx context.Context, itemID string) error {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "item_id is required")
	}
	form := url.Values{"shopId": {id}}
	return t.postFormJSON(ctx, t.mobileBaseURL+"/member/ajax/delFavorShop", form, nil)
}

func (t *HTTPTransport) ListCollectionTags(ctx context.Context) ([]domain.Tag, error) {
	var resp struct {
		Code int `json:"code"`
		Data *struct {
			List []struct {
				TagID string `json:"tagId"`
				Name  string `json:"name"`
				Count int64  `json:"count"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := t.getJSON(ctx, t.mobileBaseURL+"/member/ajax/favorTags", "/dianping/collection_tags", &resp); err != nil {
		return nil, err
	}
	if resp.Data == nil {
		return []domain.Tag{}, nil
	}
	out := make([]domain.Tag, 0, len(resp.Data.List))
	for _, tag := range resp.Data.List {
		name := defaultStr(tag.Name, tag.TagID)
		if name == "" {
			continue
		}
		out = append(out, domain.Tag{
			Scope: domain.TagScopeCollection,
			TagID: defaultStr(tag.TagID, name),
			Name:  name,
			Count: tag.Count,
		})
	}
	return out, nil
}

func (t *HTTPTransport) GetAccountMetrics(ctx context.Context) (domain.MetricSnapshot, error) {
	uid := t.SelfMemberID()
	if uid == "" {
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrAuthRequired, "member_id is required for Dianping account metrics")
	}
	ent, err := t.GetMember(ctx, uid)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	counters := make(map[string]float64)
	for _, key := range []string{"vip_level", "review_count", "checkin_count", "followers"} {
		if v, ok := ent.Extras["dianping."+key].(int64); ok {
			counters[key] = float64(v)
		}
	}
	return domain.MetricSnapshot{
		Subject:    domain.SelfSubject(),
		Platform:   Platform,
		CapturedAt: t.now().UTC(),
		Counters:   counters,
	}, nil
}

func (t *HTTPTransport) GetShopMetrics(ctx context.Context, shopID string) (domain.MetricSnapshot, error) {
	id := strings.TrimSpace(shopID)
	if id == "" {
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrInvalidArgument, "content_id (shop_id) is required")
	}
	q := url.Values{"shopId": {id}}
	var resp struct {
		ShopName    string  `json:"shopName"`
		Star        int     `json:"shopPower"`
		ReviewCount float64 `json:"reviewCount"`
		AvgPrice    float64 `json:"avgPrice"`
		Taste       float64 `json:"tasteScore"`
		Environment float64 `json:"envScore"`
		Service     float64 `json:"serviceScore"`
	}
	if err := t.getJSON(ctx, t.webBaseURL+"/ajax/json/shopDynamic/reviewAndStar?"+q.Encode(), "/dianping/shop_metrics?"+q.Encode(), &resp); err != nil {
		return domain.MetricSnapshot{}, err
	}
	counters := map[string]float64{
		"star":         normalizeStar(resp.Star),
		"review_count": resp.ReviewCount,
		"avg_price":    resp.AvgPrice,
		"taste_score":  resp.Taste,
		"env_score":    resp.Environment,
		"svc_score":    resp.Service,
	}
	extras := domain.Extras{
		"dianping.text_obfuscated": containsPUA(resp.ShopName),
	}
	if resp.ShopName != "" {
		extras["dianping.shop_name"] = resp.ShopName
	}
	return domain.MetricSnapshot{
		Subject:    domain.ShopSubject(id),
		Platform:   Platform,
		CapturedAt: t.now().UTC(),
		Counters:   counters,
		Extras:     extras,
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
	data, meta, finalURL, err := providerkit.FetchSafeURLWithHeaders(ctx, t.safeMediaClient(), ref.RemoteURL, maxMediaBytes, headers)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if err := classifyRedirectOrBody(finalURL, http.StatusOK, meta.MimeType, data[:min(len(data), 1024)], nil, t.now().UTC()); err != nil {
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
