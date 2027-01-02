package tiktokapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 1. AuthPort (OAuth 2.0 PKCE S256)
// -----------------------------------------------------------------------------

type oauthTokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	OpenID       string `json:"open_id"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func (d *Driver) postOAuthForm(ctx context.Context, path string, form url.Values) (oauthTokenResp, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.apiBaseURL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return oauthTokenResp{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return oauthTokenResp{}, wrapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := providerkit.ReadBounded(resp.Body, 1<<20)
	if err != nil {
		return oauthTokenResp{}, err
	}
	var out oauthTokenResp
	if len(bytes.TrimSpace(raw)) > 0 {
		if json.Unmarshal(raw, &out) == nil && out.Error != "" {
			return oauthTokenResp{}, mapAPIError(apiErrorBody{Code: out.Error, Message: out.ErrorDesc})
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return oauthTokenResp{}, mapHTTPError(resp.StatusCode, resp.Header, raw, d.Now())
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			return oauthTokenResp{}, domain.WrapError(domain.ErrUpstreamTemporary, err.Error(), domain.WithRetryable(true, 0))
		}
		if out.Error != "" {
			return oauthTokenResp{}, mapAPIError(apiErrorBody{Code: out.Error, Message: out.ErrorDesc})
		}
	}
	return out, nil
}

func (d *Driver) storeRedirectURI(state, uri string, expiresAt time.Time) {
	now := d.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, e := range d.redirectMap {
		if !now.Before(e.expiresAt) {
			delete(d.redirectMap, k)
		}
	}
	for len(d.redirectMap) >= maxPendingRedirects {
		var oldestKey string
		var oldestExp time.Time
		for k, e := range d.redirectMap {
			if oldestKey == "" || e.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = e.expiresAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(d.redirectMap, oldestKey)
	}
	d.redirectMap[state] = redirectEntry{uri: uri, expiresAt: expiresAt}
}

func (d *Driver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.AuthChallenge{}, wrapTransportError(ctx.Err())
	}
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	method, err := provider.ResolveAuthMethod(d.Descriptor().AuthMethods, req.Method)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if method == domain.AuthMethodTicket {
		ch := domain.AuthChallenge{
			SessionID: d.nextID("tt-ticket"),
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Kind:      domain.AuthStepKindTicket,
			Prompt:    "Submit a pre-obtained TikTok OAuth 2.0 access_token (and optional refresh_token/open_id)",
			ExpiresAt: d.Now().Add(10 * time.Minute),
		}
		return d.authMgr.StartInteractive(ch), nil
	}
	if d.clientKey == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "tiktok.api client_key is required for OAuth 2.0 PKCE")
	}
	u, err := url.Parse(d.authorizeURL)
	if err != nil {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid authorize_url: %v", err))
	}
	state, challenge, _, err := d.oauth.BeginPKCE(10 * time.Minute)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	redirectURI := d.redirectURI
	if r, ok := req.Params["redirect_uri"].(string); ok && strings.TrimSpace(r) != "" {
		redirectURI = strings.TrimSpace(r)
	}
	q := u.Query()
	q.Set("client_key", d.clientKey)
	q.Set("response_type", "code")
	q.Set("scope", DefaultScopes)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()

	expiresAt := d.Now().Add(10 * time.Minute)
	d.storeRedirectURI(state, redirectURI, expiresAt)

	ch := domain.AuthChallenge{
		SessionID:   state,
		AccountID:   d.Config().AccountID,
		ChallengeID: state,
		Method:      domain.AuthMethodOAuth,
		Kind:        domain.AuthStepKindOAuthURL,
		OAuthURL:    u.String(),
		Prompt:      "Authorize this account in TikTok OAuth 2.0 and submit the returned code or callback URL",
		ExpiresAt:   expiresAt,
	}
	return d.authMgr.StartInteractive(ch), nil
}

func (d *Driver) GetAuth(ctx context.Context, sessionID string) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	return d.authMgr.Get(ctx, sessionID)
}

func (d *Driver) fetchUserInfoWithToken(ctx context.Context, accessToken string) (ttUserInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	path := "/v2/user/info/?fields=open_id,display_name,avatar_url,follower_count,following_count,likes_count,video_count"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.apiBaseURL+path, nil)
	if err != nil {
		return ttUserInfo{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return ttUserInfo{}, wrapTransportError(err)
	}
	respBytes, readErr := providerkit.ReadBounded(resp.Body, 4<<20)
	_ = resp.Body.Close()
	if readErr != nil {
		return ttUserInfo{}, readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ttUserInfo{}, mapHTTPError(resp.StatusCode, resp.Header, respBytes, d.Now())
	}
	var out struct {
		Error apiErrorBody `json:"error"`
		Data  struct {
			User ttUserInfo `json:"user"`
		} `json:"data"`
	}
	if len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, &out); err != nil {
			return ttUserInfo{}, domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("invalid tiktok JSON response: %v", err), domain.WithRetryable(true, 0))
		}
		if apiErr := mapAPIError(out.Error); apiErr != nil {
			return ttUserInfo{}, apiErr
		}
	}
	return out.Data.User, nil
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	if sub.Kind == domain.AuthStepKindTicket || (sub.Fields != nil && strings.TrimSpace(sub.Fields["access_token"]) != "") || (strings.TrimSpace(sub.Secret) != "" && sub.SessionID == "") {
		accessToken := strings.TrimSpace(sub.Secret)
		refreshToken := ""
		openID := ""
		if sub.Fields != nil {
			if t := strings.TrimSpace(sub.Fields["access_token"]); t != "" {
				accessToken = t
			}
			refreshToken = strings.TrimSpace(sub.Fields["refresh_token"])
			openID = strings.TrimSpace(sub.Fields["open_id"])
		}
		if accessToken == "" {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "access_token is required for TikTok ticket auth")
		}
		gen := d.Generation()
		me, err := d.fetchUserInfoWithToken(ctx, accessToken)
		if err != nil {
			return domain.AuthChallenge{}, err
		}
		if !d.IsActiveGen(gen) {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "tiktok.api driver stopped during SubmitAuth")
		}
		d.oauth.CancelPKCE("")
		cand := providerkit.OAuthTokens{AccessToken: accessToken, RefreshToken: refreshToken}
		patch := map[string]any{"access_token": accessToken}
		var clearKeys []string
		if refreshToken != "" {
			patch["refresh_token"] = refreshToken
		} else {
			clearKeys = append(clearKeys, "refresh_token")
		}
		if me.OpenID != "" {
			openID = me.OpenID
		}
		if openID != "" {
			patch["open_id"] = openID
		} else {
			clearKeys = append(clearKeys, "open_id")
		}
		_ = d.oauth.SetTokensAndClear(ctx, cand, patch, clearKeys)
		d.mu.Lock()
		clear(d.redirectMap)
		d.me = &me
		d.openID = openID
		d.mu.Unlock()
		d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, fmt.Sprintf("online as %s", me.DisplayName))
		return d.authMgr.CompletePreempting(domain.AuthChallenge{
			SessionID: sub.SessionID,
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Prompt:    fmt.Sprintf("Authenticated as %s", me.DisplayName),
		}), nil
	}

	rawInput := strings.TrimSpace(sub.Fields["callback_url"])
	if rawInput == "" {
		rawInput = strings.TrimSpace(sub.Code)
	}
	if rawInput == "" {
		rawInput = strings.TrimSpace(sub.Fields["code"])
	}
	if rawInput == "" {
		rawInput = strings.TrimSpace(sub.Secret)
	}
	code, state, err := providerkit.ParseOAuthCallbackInput(rawInput, sub.Fields["state"], sub.SessionID)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	verifier, err := d.oauth.ConsumePKCE(state)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	d.mu.Lock()
	entry := d.redirectMap[state]
	delete(d.redirectMap, state)
	d.mu.Unlock()
	redirectURI := entry.uri
	if redirectURI == "" {
		redirectURI = d.redirectURI
	}
	gen := d.Generation()
	form := url.Values{
		"client_key":    {d.clientKey},
		"client_secret": {d.clientSecret},
		"code":          {code},
		"grant_type":    {"authorization_code"},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	}
	tok, err := d.postOAuthForm(ctx, "/v2/oauth/token/", form)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if tok.AccessToken == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, "OAuth token endpoint returned empty access_token")
	}
	me, err := d.fetchUserInfoWithToken(ctx, tok.AccessToken)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if !d.IsActiveGen(gen) {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "tiktok.api driver stopped during SubmitAuth")
	}
	var exp time.Time
	if tok.ExpiresIn > 0 {
		exp = d.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	}
	patch := map[string]any{"access_token": tok.AccessToken}
	var clearKeys []string
	if tok.RefreshToken != "" {
		patch["refresh_token"] = tok.RefreshToken
	} else {
		clearKeys = append(clearKeys, "refresh_token")
	}
	openID := me.OpenID
	if openID == "" {
		openID = tok.OpenID
	}
	if openID != "" {
		patch["open_id"] = openID
	} else {
		clearKeys = append(clearKeys, "open_id")
	}
	_ = d.oauth.SetTokensAndClear(ctx, providerkit.OAuthTokens{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		ExpiresAt:    exp,
	}, patch, clearKeys)
	d.mu.Lock()
	d.me = &me
	d.openID = openID
	d.mu.Unlock()
	d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, fmt.Sprintf("online as %s", me.DisplayName))

	done := domain.AuthChallenge{
		SessionID:   sub.SessionID,
		AccountID:   d.Config().AccountID,
		ChallengeID: state,
		Method:      domain.AuthMethodOAuth,
		Kind:        domain.AuthStepKindCompleted,
		Prompt:      fmt.Sprintf("Authenticated as %s", me.DisplayName),
	}
	return d.authMgr.Advance(done), nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := d.RequireStarted(); err != nil {
		return nil, err
	}
	return d.authMgr.Watch(ctx, sessionID)
}

func (d *Driver) CancelAuth(_ context.Context, sessionID string) error {
	if err := d.RequireStarted(); err != nil {
		return err
	}
	d.oauth.CancelPKCE(sessionID)
	d.mu.Lock()
	delete(d.redirectMap, sessionID)
	d.mu.Unlock()
	return d.authMgr.Cancel(sessionID)
}

func (d *Driver) Logout(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := d.RequireStarted(); err != nil {
		return err
	}
	d.authMgr.Reset()
	d.oauth.CancelPKCE("")
	tok := d.oauth.Tokens().AccessToken
	if tok != "" {
		form := url.Values{
			"client_key":    {d.clientKey},
			"client_secret": {d.clientSecret},
			"token":         {tok},
		}
		_, _ = d.postOAuthForm(ctx, "/v2/oauth/revoke/", form)
	}
	_ = d.oauth.Clear(ctx, []string{"access_token", "refresh_token", "open_id"})
	d.mu.Lock()
	d.me = nil
	d.openID = ""
	clear(d.redirectMap)
	d.mu.Unlock()
	d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "logged out")
	return nil
}

func (d *Driver) SessionState(_ context.Context) (provider.SessionState, error) {
	tok := d.oauth.Tokens()
	patch := make(map[string]any)
	if tok.AccessToken != "" {
		patch["access_token"] = tok.AccessToken
	}
	if tok.RefreshToken != "" {
		patch["refresh_token"] = tok.RefreshToken
	}
	d.mu.RLock()
	if d.openID != "" {
		patch["open_id"] = d.openID
	}
	d.mu.RUnlock()
	return provider.SessionState{
		Patch:     patch,
		ClearKeys: []string{"access_token", "refresh_token", "open_id"},
	}, nil
}

// -----------------------------------------------------------------------------
// 2. EntityPort (EntityReadSelf)
// -----------------------------------------------------------------------------

func (d *Driver) GetEntity(ctx context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind != domain.SubjectSelf {
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "tiktok.api only supports reading self profile")
	}
	info, err := d.fetchUserInfo(ctx)
	if err != nil {
		return domain.Entity{}, err
	}
	d.mu.Lock()
	d.me = &info
	if info.OpenID != "" {
		d.openID = info.OpenID
	}
	d.mu.Unlock()
	return domain.Entity{
		Subject:   domain.SelfSubject(),
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Name:      info.DisplayName,
		AvatarURL: info.AvatarURL,
		UpdatedAt: d.Now(),
		Extras: domain.Extras{
			"tiktok.open_id":         info.OpenID,
			"tiktok.follower_count":  info.FollowerCount,
			"tiktok.following_count": info.FollowingCnt,
			"tiktok.likes_count":     info.LikesCount,
			"tiktok.video_count":     info.VideoCount,
		},
	}, nil
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	if req.Kind != domain.SubjectSelf && req.Kind != domain.SubjectUnspecified {
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "tiktok.api only supports listing self profile")
	}
	ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
	if err != nil {
		return provider.ListEntitiesResult{}, err
	}
	return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
}

// -----------------------------------------------------------------------------
// 3. ContentPort & 4. RemoteDraftPort
// -----------------------------------------------------------------------------

func (d *Driver) resolveVideoUpload(ctx context.Context, media []domain.MediaRef) (map[string]any, []byte, string, error) {
	if len(media) == 0 {
		return map[string]any{"source": "FILE_UPLOAD"}, nil, "", nil
	}
	ref := media[0]
	if err := ref.Validate(); err != nil {
		return nil, nil, "", err
	}
	switch ref.State() {
	case domain.MediaRefStateInline:
		data := bytes.Clone(ref.InlineBytes)
		if int64(len(data)) > maxTikTokUploadBytes {
			return nil, nil, "", domain.WrapError(domain.ErrPayloadTooLarge, "media payload exceeds 64 MiB limit")
		}
		return map[string]any{
			"source":            "FILE_UPLOAD",
			"video_size":        len(data),
			"chunk_size":        len(data),
			"total_chunk_count": 1,
		}, data, ref.MimeType, nil
	case domain.MediaRefStateBlob:
		if d.Host().OpenMedia == nil {
			return nil, nil, "", domain.WrapError(domain.ErrInvalidArgument, "host OpenMedia unavailable")
		}
		rc, meta, err := d.Host().OpenMedia(ctx, ref)
		if err != nil {
			return nil, nil, "", domain.NormalizeError(err)
		}
		defer func() { _ = rc.Close() }()
		data, err := providerkit.ReadBounded(rc, maxTikTokUploadBytes)
		if err != nil {
			return nil, nil, "", err
		}
		mime := ref.MimeType
		if mime == "" {
			mime = meta.MimeType
		}
		return map[string]any{
			"source":            "FILE_UPLOAD",
			"video_size":        len(data),
			"chunk_size":        len(data),
			"total_chunk_count": 1,
		}, data, mime, nil
	case domain.MediaRefStateRemoteURL:
		return map[string]any{
			"source":    "PULL_FROM_URL",
			"video_url": ref.RemoteURL,
		}, nil, "", nil
	default:
		return map[string]any{"source": "FILE_UPLOAD"}, nil, "", nil
	}
}

func (d *Driver) putVideoBytes(ctx context.Context, uploadURL string, data []byte, mimeType string) error {
	if uploadURL == "" || len(data) == 0 {
		return nil
	}
	if mimeType == "" {
		mimeType = "video/mp4"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, bytes.NewReader(data))
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, err.Error())
	}
	req.Header.Set("Content-Type", mimeType)
	req.Header.Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(data)-1, len(data)))
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return wrapTransportError(err)
	}
	raw, _ := providerkit.ReadBounded(resp.Body, 1<<20)
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapHTTPError(resp.StatusCode, resp.Header, raw, d.Now())
	}
	return nil
}

func (d *Driver) GetContent(ctx context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	id := strings.TrimSpace(req.Subject.ID)
	if id == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "publication id must not be empty")
	}
	var resp struct {
		Data struct {
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := d.doJSON(ctx, http.MethodPost, "/v2/post/publish/status/fetch/", map[string]any{
		"publish_id": id,
	}, &resp); err != nil {
		return domain.Publication{}, err
	}
	st := domain.PublishStatusPublishing
	switch strings.ToUpper(resp.Data.Status) {
	case "PUBLISH_COMPLETE":
		st = domain.PublishStatusPublished
	case "FAILED":
		st = domain.PublishStatusFailed
	case "SEND_TO_USER_INBOX":
		st = domain.PublishStatusDraft
	}
	return domain.Publication{
		Subject:       domain.PublicationSubject(id, ""),
		PublicationID: id,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          domain.ContentKindVideo,
		Status:        st,
		RemoteID:      id,
		UpdatedAt:     d.Now(),
	}, nil
}

func (d *Driver) ListContent(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListContentResult{}, err
	}
	maxCount := int64(req.PageSize)
	if maxCount <= 0 || maxCount > 20 {
		maxCount = 20
	}
	body := map[string]any{"max_count": maxCount}
	pageToken := strings.TrimSpace(req.PageToken)
	if pageToken != "" {
		cursorInt, err := strconv.ParseInt(pageToken, 10, 64)
		if err != nil || cursorInt < 0 {
			return provider.ListContentResult{}, domain.WrapError(domain.ErrInvalidArgument, "invalid cursor page_token")
		}
		body["cursor"] = cursorInt
	}
	var resp struct {
		Data struct {
			Videos []struct {
				ID          string `json:"id"`
				Title       string `json:"title"`
				Description string `json:"video_description"`
				ShareURL    string `json:"share_url"`
				CreateTime  int64  `json:"create_time"`
			} `json:"videos"`
			Cursor  int64 `json:"cursor"`
			HasMore bool  `json:"has_more"`
		} `json:"data"`
	}
	if err := d.doJSON(ctx, http.MethodPost, "/v2/video/list/?fields=id,title,video_description,share_url,create_time", body, &resp); err != nil {
		return provider.ListContentResult{}, err
	}
	items := make([]domain.Publication, 0, len(resp.Data.Videos))
	for _, v := range resp.Data.Videos {
		var pubTime time.Time
		if v.CreateTime > 0 {
			pubTime = time.Unix(v.CreateTime, 0).UTC()
		}
		items = append(items, domain.Publication{
			Subject:       domain.PublicationSubject(v.ID, ""),
			PublicationID: v.ID,
			AccountID:     d.Config().AccountID,
			Platform:      Platform,
			Kind:          domain.ContentKindVideo,
			Status:        domain.PublishStatusPublished,
			RemoteID:      v.ID,
			RemoteURL:     v.ShareURL,
			Title:         v.Title,
			Body:          v.Description,
			PublishedAt:   pubTime,
			UpdatedAt:     pubTime,
		})
	}
	next := ""
	if resp.Data.HasMore && len(items) > 0 && resp.Data.Cursor > 0 {
		cand := strconv.FormatInt(resp.Data.Cursor, 10)
		if cand != pageToken {
			next = cand
		}
	}
	return provider.ListContentResult{Items: items, NextPageToken: next}, nil
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	privacy, _ := req.Extras.GetString("tiktok.privacy_level")
	if privacy == "" {
		privacy = "PUBLIC_TO_EVERYONE"
	}
	d.mu.RLock()
	audited := d.audited
	d.mu.RUnlock()
	if !audited && privacy != "SELF_ONLY" {
		return domain.Publication{}, domain.WrapError(
			domain.ErrPermissionDenied,
			"unaudited TikTok app can only publish directly with tiktok.privacy_level=SELF_ONLY",
			domain.WithRemediation("set extras['tiktok.privacy_level']='SELF_ONLY' or use SaveRemoteDraft"),
		)
	}
	disableDuet, _ := req.Extras.GetBool("tiktok.disable_duet")
	disableComment, _ := req.Extras.GetBool("tiktok.disable_comment")
	disableStitch, _ := req.Extras.GetBool("tiktok.disable_stitch")
	brandToggle, _ := req.Extras.GetBool("tiktok.brand_content_toggle")

	title := req.Title
	if title == "" {
		title = req.Body
	}
	sourceInfo, videoBytes, mimeType, err := d.resolveVideoUpload(ctx, req.Media)
	if err != nil {
		return domain.Publication{}, err
	}
	payload := map[string]any{
		"post_info": map[string]any{
			"title":                title,
			"privacy_level":        privacy,
			"disable_duet":         disableDuet,
			"disable_comment":      disableComment,
			"disable_stitch":       disableStitch,
			"brand_content_toggle": brandToggle,
		},
		"source_info": sourceInfo,
	}
	var resp struct {
		Data struct {
			PublishID string `json:"publish_id"`
			UploadURL string `json:"upload_url,omitempty"`
		} `json:"data"`
	}
	if err := d.doJSON(ctx, http.MethodPost, "/v2/post/publish/video/init/", payload, &resp); err != nil {
		return domain.Publication{}, err
	}
	if err := d.putVideoBytes(ctx, resp.Data.UploadURL, videoBytes, mimeType); err != nil {
		return domain.Publication{}, err
	}
	now := d.Now()
	return domain.Publication{
		Subject:       domain.PublicationSubject(resp.Data.PublishID, ""),
		PublicationID: resp.Data.PublishID,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          domain.ContentKindVideo,
		Title:         req.Title,
		Body:          req.Body,
		Status:        domain.PublishStatusPublished,
		RemoteID:      resp.Data.PublishID,
		PublishedAt:   now,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        domain.Extras{"tiktok.privacy_level": privacy},
	}, nil
}

func (d *Driver) SaveRemoteDraft(ctx context.Context, req provider.SaveRemoteDraftRequest) (domain.ContentDraft, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.ContentDraft{}, err
	}
	sourceInfo, videoBytes, mimeType, err := d.resolveVideoUpload(ctx, req.Media)
	if err != nil {
		return domain.ContentDraft{}, err
	}
	var resp struct {
		Data struct {
			PublishID string `json:"publish_id"`
			UploadURL string `json:"upload_url,omitempty"`
		} `json:"data"`
	}
	if err := d.doJSON(ctx, http.MethodPost, "/v2/post/publish/inbox/video/init/", map[string]any{"source_info": sourceInfo}, &resp); err != nil {
		return domain.ContentDraft{}, err
	}
	if err := d.putVideoBytes(ctx, resp.Data.UploadURL, videoBytes, mimeType); err != nil {
		return domain.ContentDraft{}, err
	}
	draftID := req.DraftID
	if draftID == "" {
		draftID = resp.Data.PublishID
	}
	now := d.Now()
	return domain.ContentDraft{
		Subject:       domain.DraftSubject(draftID),
		DraftID:       draftID,
		RemoteDraftID: resp.Data.PublishID,
		Mode:          domain.DraftModeRemote,
		State:         domain.DraftStateDraft,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          domain.ContentKindVideo,
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		Cover:         req.Cover,
		Tags:          req.Tags,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        domain.Extras{"tiktok.publish_id": resp.Data.PublishID},
	}, nil
}

// -----------------------------------------------------------------------------
// 5. InsightPort
// -----------------------------------------------------------------------------

func (d *Driver) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		info, err := d.fetchUserInfo(ctx)
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		return domain.MetricSnapshot{
			Subject:    domain.SelfSubject(),
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			CapturedAt: d.Now(),
			Counters: map[string]float64{
				"follower_count":  info.FollowerCount,
				"following_count": info.FollowingCnt,
				"likes_count":     info.LikesCount,
				"video_count":     info.VideoCount,
			},
		}, nil
	case domain.SubjectPublication:
		if strings.TrimSpace(req.Subject.ID) == "" {
			return domain.MetricSnapshot{}, domain.WrapError(domain.ErrInvalidArgument, "publication id must not be empty")
		}
		var resp struct {
			Data struct {
				Videos []struct {
					ID           string  `json:"id"`
					ViewCount    float64 `json:"view_count"`
					LikeCount    float64 `json:"like_count"`
					CommentCount float64 `json:"comment_count"`
					ShareCount   float64 `json:"share_count"`
				} `json:"videos"`
			} `json:"data"`
		}
		if err := d.doJSON(ctx, http.MethodPost, "/v2/video/query/?fields=id,view_count,like_count,comment_count,share_count", map[string]any{
			"filters": map[string]any{"video_ids": []string{req.Subject.ID}},
		}, &resp); err != nil {
			return domain.MetricSnapshot{}, err
		}
		if len(resp.Data.Videos) == 0 {
			return domain.MetricSnapshot{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("tiktok video %q not found", req.Subject.ID))
		}
		v := resp.Data.Videos[0]
		return domain.MetricSnapshot{
			Subject:    domain.PublicationSubject(v.ID, ""),
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			CapturedAt: d.Now(),
			Counters: map[string]float64{
				"view_count":    v.ViewCount,
				"like_count":    v.LikeCount,
				"comment_count": v.CommentCount,
				"share_count":   v.ShareCount,
			},
		}, nil
	default:
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported metrics subject: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 6. WebhookInboundPort (TikTok-Signature HMAC-SHA256)
// -----------------------------------------------------------------------------

func (d *Driver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{
		Methods:      []string{http.MethodPost},
		VerifyHeader: "TikTok-Signature",
		MaxBodyBytes: 4 << 20,
	}
}

func (d *Driver) HandleWebhook(_ context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	if err := d.RequireStarted(); err != nil {
		return provider.WebhookResponse{StatusCode: http.StatusServiceUnavailable}, err
	}
	if !strings.EqualFold(req.Method, http.MethodPost) {
		return provider.WebhookResponse{StatusCode: http.StatusMethodNotAllowed},
			domain.WrapError(domain.ErrInvalidArgument, "unsupported TikTok webhook method "+req.Method)
	}
	if d.webhookSecret != "" {
		sigHeader := ""
		if req.Headers != nil {
			sigHeader = req.Headers.Get("TikTok-Signature")
		}
		if !verifyTikTokSignature(d.webhookSecret, sigHeader, req.Body) {
			return provider.WebhookResponse{
				StatusCode:  http.StatusUnauthorized,
				ContentType: "application/json",
				Body:        []byte(`{"error":"invalid TikTok-Signature"}`),
			}, domain.WrapError(domain.ErrPermissionDenied, "invalid TikTok-Signature")
		}
	}
	var evt struct {
		Event   string `json:"event"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(req.Body, &evt); err != nil {
		return provider.WebhookResponse{
			StatusCode:  http.StatusBadRequest,
			ContentType: "application/json",
			Body:        []byte(`{"error":"invalid JSON payload"}`),
		}, domain.WrapError(domain.ErrInvalidArgument, "invalid TikTok webhook JSON")
	}
	topic := domain.EventTopicSystem
	if strings.Contains(strings.ToLower(evt.Event), "post.publish") {
		topic = domain.EventTopicPublication
	}
	d.Emit(domain.EventEnvelope{
		EventID:     d.nextID("tt-evt"),
		Topic:       topic,
		PayloadJSON: string(req.Body),
		Extras:      domain.Extras{"tiktok.webhook_event": evt.Event},
	})
	return provider.WebhookResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        []byte(`{"ok":true}`),
	}, nil
}

func verifyTikTokSignature(secret, header string, body []byte) bool {
	if secret == "" || strings.TrimSpace(header) == "" {
		return false
	}
	var ts, sigHex string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts = v
		case "s":
			sigHex = v
		}
	}
	if ts == "" || sigHex == "" {
		return false
	}
	got, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}
