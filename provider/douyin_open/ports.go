package douyinopen

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 1. AuthPort (OAuth 2.0)
// -----------------------------------------------------------------------------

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

func (d *Driver) StartAuth(_ context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	method, err := provider.ResolveAuthMethod(d.Descriptor().AuthMethods, req.Method)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if method == domain.AuthMethodTicket {
		ch := domain.AuthChallenge{
			SessionID: fmt.Sprintf("dyopen-ticket-%d", d.Now().UnixNano()),
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Kind:      domain.AuthStepKindTicket,
			Prompt:    "Submit a pre-obtained Douyin Open Platform access_token (and optional refresh_token/open_id)",
			ExpiresAt: d.Now().Add(10 * time.Minute),
		}
		return d.authMgr.StartInteractive(ch), nil
	}
	if d.clientKey == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "douyin.open_api client_key is required for OAuth 2.0")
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
	q.Set("scope", "user_info,video.create,video.data,video.list,video.delete,item.comment,fans.data")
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
		Method:      domain.AuthMethodOAuth,
		Kind:        domain.AuthStepKindOAuthURL,
		Prompt:      "Authorize this app on Douyin Open Platform and submit the code or callback URL",
		OAuthURL:    u.String(),
		ChallengeID: state,
		ExpiresAt:   expiresAt,
	}
	return d.authMgr.StartInteractive(ch), nil
}

func (d *Driver) validateTicket(ctx context.Context, accessToken, openID string) error {
	q := url.Values{
		"count":  {"1"},
		"cursor": {"0"},
	}
	if openID != "" {
		q.Set("open_id", openID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.apiBaseURL+"/api/douyin/v1/video/video_list/?"+q.Encode(), nil)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, "invalid Douyin Open API validation request")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("access-token", accessToken)
	resp, err := d.client.Do(req)
	if err != nil {
		return wrapTransportError("validate ticket", err)
	}
	raw, rerr := providerkit.ReadBounded(resp.Body, 1<<20)
	_ = resp.Body.Close()
	if rerr != nil {
		return rerr
	}
	var env struct {
		Data struct {
			ErrorCode   int    `json:"error_code"`
			Description string `json:"description"`
		} `json:"data"`
		Extra struct {
			ErrorCode   int    `json:"error_code"`
			Description string `json:"description"`
		} `json:"extra"`
	}
	unmarshalErr := json.Unmarshal(raw, &env)
	errCode, desc := env.Extra.ErrorCode, env.Extra.Description
	if errCode == 0 && env.Data.ErrorCode != 0 {
		errCode, desc = env.Data.ErrorCode, env.Data.Description
	}
	if resp.StatusCode >= 400 || errCode != 0 {
		return mapOpenAPIError(resp.StatusCode, errCode, desc, resp.Header, d.Now())
	}
	if len(bytes.TrimSpace(raw)) == 0 || unmarshalErr != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON from Douyin Open API validation endpoint")
	}
	return nil
}

func (d *Driver) GetAuth(ctx context.Context, sessionID string) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	return d.authMgr.Get(ctx, sessionID)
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
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "access_token is required for Douyin Open API ticket auth")
		}
		gen := d.Generation()
		if err := d.validateTicket(ctx, accessToken, openID); err != nil {
			return domain.AuthChallenge{}, err
		}
		if !d.IsActiveGen(gen) {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "douyin.open_api driver stopped during SubmitAuth")
		}
		d.oauth.CancelPKCE("")
		patch := map[string]any{"access_token": accessToken}
		var clearKeys []string
		if refreshToken != "" {
			patch["refresh_token"] = refreshToken
		} else {
			clearKeys = append(clearKeys, "refresh_token")
		}
		if openID != "" {
			patch["open_id"] = openID
		} else {
			clearKeys = append(clearKeys, "open_id")
		}
		d.mu.Lock()
		clear(d.redirectMap)
		d.openID = openID
		d.mu.Unlock()
		_ = d.oauth.SetTokensAndClear(ctx, providerkit.OAuthTokens{
			AccessToken:  accessToken,
			RefreshToken: refreshToken,
		}, patch, clearKeys)
		d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "online")
		return d.authMgr.CompletePreempting(domain.AuthChallenge{
			SessionID: sub.SessionID,
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Prompt:    "Douyin Open Platform token ticket accepted",
		}), nil
	}

	rawInput := strings.TrimSpace(sub.Fields["callback_url"])
	if rawInput == "" {
		rawInput = strings.TrimSpace(sub.Code)
	}
	if rawInput == "" {
		rawInput = strings.TrimSpace(sub.Fields["code"])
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
	form := url.Values{
		"client_key":    {d.clientKey},
		"client_secret": {d.clientSecret},
		"code":          {code},
		"grant_type":    {"authorization_code"},
		"code_verifier": {verifier},
		"redirect_uri":  {redirectURI},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.apiBaseURL+"/oauth/access_token/", strings.NewReader(form.Encode()))
	if err != nil {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "failed to build OAuth token request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := d.client.Do(req)
	if err != nil {
		return domain.AuthChallenge{}, wrapTransportError("oauth access_token", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := providerkit.ReadBounded(resp.Body, 1<<20)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	var parsed struct {
		Data struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			ExpiresIn    int64  `json:"expires_in"`
			OpenID       string `json:"open_id"`
			ErrorCode    int    `json:"error_code"`
			Description  string `json:"description"`
		} `json:"data"`
		Extra struct {
			ErrorCode   int    `json:"error_code"`
			Description string `json:"description"`
		} `json:"extra"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON from OAuth token endpoint")
	}
	errCode, desc := parsed.Extra.ErrorCode, parsed.Extra.Description
	if errCode == 0 && parsed.Data.ErrorCode != 0 {
		errCode, desc = parsed.Data.ErrorCode, parsed.Data.Description
	}
	if resp.StatusCode >= 400 || errCode != 0 {
		return domain.AuthChallenge{}, mapOpenAPIError(resp.StatusCode, errCode, desc, resp.Header, d.Now())
	}
	if parsed.Data.AccessToken == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, "OAuth token endpoint returned empty access_token")
	}
	var exp time.Time
	if parsed.Data.ExpiresIn > 0 {
		exp = d.Now().Add(time.Duration(parsed.Data.ExpiresIn) * time.Second)
	}
	patch := map[string]any{"access_token": parsed.Data.AccessToken}
	var clearKeys []string
	if parsed.Data.RefreshToken != "" {
		patch["refresh_token"] = parsed.Data.RefreshToken
	} else {
		clearKeys = append(clearKeys, "refresh_token")
	}
	if parsed.Data.OpenID != "" {
		patch["open_id"] = parsed.Data.OpenID
	} else {
		clearKeys = append(clearKeys, "open_id")
	}
	d.mu.Lock()
	d.openID = parsed.Data.OpenID
	d.mu.Unlock()
	_ = d.oauth.SetTokensAndClear(ctx, providerkit.OAuthTokens{
		AccessToken:  parsed.Data.AccessToken,
		RefreshToken: parsed.Data.RefreshToken,
		ExpiresAt:    exp,
	}, patch, clearKeys)
	d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "online")

	ch := domain.AuthChallenge{
		SessionID:   sub.SessionID,
		AccountID:   d.Config().AccountID,
		Method:      domain.AuthMethodOAuth,
		Kind:        domain.AuthStepKindCompleted,
		ChallengeID: defaultStr(sub.ChallengeID, state),
	}
	return d.authMgr.Advance(ch), nil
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
	_ = d.oauth.Clear(ctx, []string{"access_token", "refresh_token", "open_id"})
	d.mu.Lock()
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
// 2. ContentPort
// -----------------------------------------------------------------------------

func (d *Driver) resolvePublishedMediaID(ctx context.Context, ref domain.MediaRef, purpose string) (string, error) {
	if ref.ProviderMediaID != "" {
		return ref.ProviderMediaID, nil
	}
	if len(ref.InlineBytes) > 0 || ref.BlobSHA256 != "" || (ref.RemoteURL != "" && !strings.HasPrefix(ref.RemoteURL, d.apiBaseURL+"/media/")) {
		uploaded, err := d.UploadMedia(ctx, provider.UploadMediaRequest{Ref: ref, Purpose: purpose})
		if err != nil {
			return "", err
		}
		if uploaded.ProviderMediaID != "" {
			return uploaded.ProviderMediaID, nil
		}
		return strings.TrimPrefix(uploaded.RemoteURL, d.apiBaseURL+"/media/"), nil
	}
	return strings.TrimPrefix(defaultStr(ref.RemoteURL, ref.BlobSHA256), d.apiBaseURL+"/media/"), nil
}

func (d *Driver) GetContent(ctx context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	if strings.TrimSpace(req.Subject.ID) == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "publication id is required")
	}
	var resp struct {
		Data struct {
			List []struct {
				ItemID   string `json:"item_id"`
				Title    string `json:"title"`
				ShareURL string `json:"share_url"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := d.doJSON(ctx, http.MethodPost, "/api/douyin/v1/video/video_data/", nil, map[string]any{"item_ids": []string{req.Subject.ID}}, &resp); err != nil {
		return domain.Publication{}, err
	}
	if len(resp.Data.List) == 0 {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("douyin publication %q not found", req.Subject.ID))
	}
	item := resp.Data.List[0]
	return domain.Publication{
		Subject:       domain.PublicationSubject(item.ItemID, ""),
		PublicationID: item.ItemID,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          domain.ContentKindVideo,
		Status:        domain.PublishStatusPublished,
		RemoteID:      item.ItemID,
		RemoteURL:     item.ShareURL,
		Title:         item.Title,
		UpdatedAt:     d.Now(),
	}, nil
}

func (d *Driver) ListContent(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListContentResult{}, err
	}
	q := url.Values{
		"cursor": {defaultStr(req.PageToken, "0")},
		"count":  {strconv.Itoa(int(maxInt32(req.PageSize, 10)))},
	}
	var resp struct {
		Data struct {
			List []struct {
				ItemID     string `json:"item_id"`
				Title      string `json:"title"`
				ShareURL   string `json:"share_url"`
				CreateTime int64  `json:"create_time"`
			} `json:"list"`
			Cursor  int64 `json:"cursor"`
			HasMore bool  `json:"has_more"`
		} `json:"data"`
	}
	if err := d.doJSON(ctx, http.MethodGet, "/api/douyin/v1/video/video_list/", q, nil, &resp); err != nil {
		return provider.ListContentResult{}, err
	}
	items := make([]domain.Publication, 0, len(resp.Data.List))
	for _, it := range resp.Data.List {
		var pubAt time.Time
		if it.CreateTime > 0 {
			pubAt = time.Unix(it.CreateTime, 0).UTC()
		}
		items = append(items, domain.Publication{
			Subject:       domain.PublicationSubject(it.ItemID, ""),
			PublicationID: it.ItemID,
			AccountID:     d.Config().AccountID,
			Platform:      Platform,
			Kind:          domain.ContentKindVideo,
			Status:        domain.PublishStatusPublished,
			RemoteID:      it.ItemID,
			RemoteURL:     it.ShareURL,
			Title:         it.Title,
			PublishedAt:   pubAt,
			UpdatedAt:     pubAt,
		})
	}
	next := ""
	if resp.Data.HasMore {
		next = strconv.FormatInt(resp.Data.Cursor, 10)
	}
	return provider.ListContentResult{Items: items, NextPageToken: next}, nil
}

func isVideoFilename(filename string) bool {
	switch path.Ext(strings.ToLower(strings.TrimSpace(filename))) {
	case ".mp4", ".mov", ".webm", ".mkv", ".avi", ".m4v", ".flv":
		return true
	default:
		return false
	}
}

func isVideoMediaRef(ref domain.MediaRef) bool {
	lower := strings.ToLower(strings.TrimSpace(ref.MimeType))
	if strings.HasPrefix(lower, "video/") {
		return true
	}
	return lower == "" && isVideoFilename(ref.Filename)
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	path := "/api/douyin/v1/video/create_video/"
	payload := map[string]any{"text": req.Body}
	isVideo := req.Kind == domain.ContentKindVideo || req.Kind == domain.ContentKindShortVideo ||
		((req.Kind == domain.ContentKindPost || req.Kind == domain.ContentKindUnspecified) && len(req.Media) == 1 && isVideoMediaRef(req.Media[0]))
	if isVideo {
		if len(req.Media) > 0 {
			id, err := d.resolvePublishedMediaID(ctx, req.Media[0], "video")
			if err != nil {
				return domain.Publication{}, err
			}
			payload["video_id"] = id
		}
	} else {
		path = "/api/douyin/v1/video/create_image_text/"
		imgs := make([]string, 0, len(req.Media))
		for _, m := range req.Media {
			id, err := d.resolvePublishedMediaID(ctx, m, "image")
			if err != nil {
				return domain.Publication{}, err
			}
			imgs = append(imgs, id)
		}
		payload["image_list"] = imgs
		if req.Title != "" {
			payload["title"] = req.Title
		}
	}
	var resp struct {
		Data struct {
			ItemID string `json:"item_id"`
		} `json:"data"`
	}
	if err := d.doJSON(ctx, http.MethodPost, path, nil, payload, &resp); err != nil {
		return domain.Publication{}, err
	}
	now := d.Now()
	return domain.Publication{
		Subject:       domain.PublicationSubject(resp.Data.ItemID, ""),
		PublicationID: resp.Data.ItemID,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		RemoteID:      resp.Data.ItemID,
		Title:         req.Title,
		Body:          req.Body,
		PublishedAt:   now,
		CreatedAt:     now,
		UpdatedAt:     now,
	}, nil
}

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	q := url.Values{
		"item_id": {req.Target.ID},
		"cursor":  {defaultStr(req.PageToken, "0")},
		"count":   {fmt.Sprintf("%d", maxInt32(req.PageSize, 20))},
	}
	var resp struct {
		Data struct {
			List []struct {
				CommentID  string `json:"comment_id"`
				Content    string `json:"content"`
				CreateTime int64  `json:"create_time"`
				DiggCount  int64  `json:"digg_count"`
				ReplyTotal int64  `json:"reply_comment_total"`
				Top        bool   `json:"top"`
			} `json:"list"`
			Cursor  int64 `json:"cursor"`
			HasMore bool  `json:"has_more"`
		} `json:"data"`
	}
	if err := d.doJSON(ctx, http.MethodGet, "/item/comment/list/", q, nil, &resp); err != nil {
		return provider.ListCommentsResult{}, err
	}
	out := make([]domain.Comment, 0, len(resp.Data.List))
	for _, c := range resp.Data.List {
		out = append(out, domain.Comment{
			Subject:    domain.CommentSubject(req.Target.ID, c.CommentID),
			CommentID:  c.CommentID,
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			Target:     req.Target,
			Text:       c.Content,
			LikeCount:  c.DiggCount,
			ReplyCount: c.ReplyTotal,
			Pinned:     c.Top,
			CreatedAt:  time.Unix(c.CreateTime, 0).UTC(),
		})
	}
	next := ""
	if resp.Data.HasMore {
		next = fmt.Sprintf("%d", resp.Data.Cursor)
	}
	return provider.ListCommentsResult{Comments: out, NextPageToken: next}, nil
}

func (d *Driver) PostComment(ctx context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Comment{}, err
	}
	payload := map[string]any{
		"item_id": req.Target.ID,
		"content": req.Text,
	}
	if req.ParentCommentID != "" {
		payload["comment_id"] = req.ParentCommentID
	}
	var resp struct {
		Data struct {
			CommentID string `json:"comment_id"`
		} `json:"data"`
	}
	if err := d.doJSON(ctx, http.MethodPost, "/item/comment/reply/", nil, payload, &resp); err != nil {
		return domain.Comment{}, err
	}
	return domain.Comment{
		Subject:         domain.CommentSubject(req.Target.ID, resp.Data.CommentID),
		CommentID:       resp.Data.CommentID,
		AccountID:       d.Config().AccountID,
		Platform:        Platform,
		Target:          req.Target,
		ParentCommentID: req.ParentCommentID,
		Text:            req.Text,
		CreatedAt:       d.Now(),
	}, nil
}

// -----------------------------------------------------------------------------
// 3. InteractionPort (PinComment, DeletePublication)
// -----------------------------------------------------------------------------

func (d *Driver) SetPinned(ctx context.Context, req provider.SetPinnedRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	if req.Subject.Kind != domain.SubjectComment {
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.open_api only supports pinning comments")
	}
	payload := map[string]any{
		"item_id":    req.Subject.ContainerID,
		"comment_id": req.Subject.ID,
		"top":        req.Pinned,
	}
	if err := d.doJSON(ctx, http.MethodPost, "/item/comment/top/", nil, payload, nil); err != nil {
		return false, err
	}
	return req.Pinned, nil
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	if req.Subject.Kind != domain.SubjectPublication {
		return domain.WrapError(domain.ErrUnsupportedCapability, "douyin.open_api only supports deleting publications")
	}
	return d.doJSON(ctx, http.MethodPost, "/api/douyin/v1/video/delete/", nil, map[string]any{"item_id": req.Subject.ID}, nil)
}

// -----------------------------------------------------------------------------
// 4. MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MediaRef{}, err
	}
	var (
		data     []byte
		mimeType string
		filename string
		err      error
	)
	if req.Reader != nil {
		data, err = providerkit.ReadBounded(req.Reader, maxOpenAPIMediaBytes)
		mimeType = req.Meta.MimeType
		filename = req.Meta.Filename
	} else {
		mimeType = req.Ref.MimeType
		filename = req.Ref.Filename
		switch req.Ref.State() {
		case domain.MediaRefStateInline:
			data = req.Ref.InlineBytes
		case domain.MediaRefStateBlob:
			if d.Host().OpenMedia == nil {
				return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "host OpenMedia unavailable")
			}
			rc, meta, oErr := d.Host().OpenMedia(ctx, req.Ref)
			if oErr != nil {
				return domain.MediaRef{}, domain.NormalizeError(oErr)
			}
			defer func() { _ = rc.Close() }()
			data, err = providerkit.ReadBounded(rc, maxOpenAPIMediaBytes)
			if mimeType == "" {
				mimeType = meta.MimeType
			}
			if filename == "" {
				filename = meta.Filename
			}
		case domain.MediaRefStateRemoteURL:
			var meta domain.BlobMeta
			data, meta, err = providerkit.FetchSafeURL(ctx, d.safeMediaClient(), req.Ref.RemoteURL, maxOpenAPIMediaBytes)
			if mimeType == "" {
				mimeType = meta.MimeType
			}
		}
	}
	if err != nil {
		return domain.MediaRef{}, err
	}
	if len(data) == 0 {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "media payload must not be empty")
	}
	if int64(len(data)) > maxOpenAPIMediaBytes {
		return domain.MediaRef{}, domain.WrapError(domain.ErrPayloadTooLarge, "media payload exceeds 32 MiB limit")
	}
	lowerMime := strings.ToLower(strings.TrimSpace(mimeType))
	isVideo := strings.HasPrefix(lowerMime, "video/") || (!strings.HasPrefix(lowerMime, "image/") && (strings.EqualFold(req.Purpose, "video") || (lowerMime == "" && isVideoFilename(filename))))
	path, fieldName := "/api/douyin/v1/video/upload_image/", "image"
	if isVideo {
		path, fieldName = "/api/douyin/v1/video/upload_video/", "video"
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile(fieldName, defaultStr(filename, "upload.bin"))
	if err != nil {
		return domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to create multipart upload")
	}
	if _, err := part.Write(data); err != nil {
		return domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to write upload payload")
	}
	_ = mw.Close()
	payloadBytes := buf.Bytes()
	contentType := mw.FormDataContentType()

	for attempt := 0; attempt < 2; attempt++ {
		tok, err := d.oauth.AccessToken(ctx)
		if err != nil {
			return domain.MediaRef{}, err
		}
		d.mu.RLock()
		openID := d.openID
		d.mu.RUnlock()
		q := url.Values{}
		if openID != "" {
			q.Set("open_id", openID)
		}
		fullURL := d.apiBaseURL + path
		if enc := q.Encode(); enc != "" {
			fullURL += "?" + enc
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(payloadBytes))
		if err != nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "invalid upload request")
		}
		httpReq.Header.Set("Content-Type", contentType)
		httpReq.Header.Set("access-token", tok)
		resp, err := d.client.Do(httpReq)
		if err != nil {
			return domain.MediaRef{}, wrapTransportError("upload media", err)
		}
		raw, rerr := providerkit.ReadBounded(resp.Body, 2<<20)
		_ = resp.Body.Close()
		if rerr != nil {
			return domain.MediaRef{}, rerr
		}
		var parsed struct {
			Data struct {
				Video struct {
					VideoID string `json:"video_id"`
				} `json:"video"`
				Image struct {
					ImageID string `json:"image_id"`
				} `json:"image"`
				ErrorCode   int    `json:"error_code"`
				Description string `json:"description"`
			} `json:"data"`
			Extra struct {
				ErrorCode   int    `json:"error_code"`
				Description string `json:"description"`
			} `json:"extra"`
		}
		unmarshalErr := json.Unmarshal(raw, &parsed)
		errCode, desc := parsed.Extra.ErrorCode, parsed.Extra.Description
		if errCode == 0 && parsed.Data.ErrorCode != 0 {
			errCode, desc = parsed.Data.ErrorCode, parsed.Data.Description
		}
		if resp.StatusCode >= 400 || errCode != 0 {
			cur := d.oauth.Tokens()
			if attempt == 0 && cur.RefreshToken != "" && (errCode == 10008 || errCode == 2190008) {
				if newTok, rerr := d.refreshOAuthTokens(ctx, cur.RefreshToken); rerr == nil {
					_ = d.oauth.SetTokens(ctx, newTok, map[string]any{
						"access_token":  newTok.AccessToken,
						"refresh_token": newTok.RefreshToken,
					})
					continue
				}
			}
			return domain.MediaRef{}, mapOpenAPIError(resp.StatusCode, errCode, desc, resp.Header, d.Now())
		}
		if len(bytes.TrimSpace(raw)) == 0 || unmarshalErr != nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON from Douyin Open API upload endpoint")
		}
		mediaID := defaultStr(parsed.Data.Video.VideoID, parsed.Data.Image.ImageID)
		if mediaID == "" {
			return domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "Douyin Open API upload returned empty media ID")
		}
		return domain.MediaRef{
			ProviderMediaID: mediaID,
			MimeType:        mimeType,
			Filename:        filename,
			SizeBytes:       int64(len(data)),
			Extras:          domain.Extras{"douyin.media_id": mediaID},
		}, nil
	}
	return domain.MediaRef{}, domain.WrapError(domain.ErrAuthRequired, "douyin.open_api upload OAuth token refresh retry exhausted")
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if ref.State() == domain.MediaRefStateInline || ref.State() == domain.MediaRefStateBlob {
		rc, meta, err := d.Host().OpenMedia(ctx, ref)
		if err != nil {
			return nil, domain.BlobMeta{}, domain.NormalizeError(err)
		}
		return rc, meta, nil
	}
	if ref.RemoteURL == "" {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "remote_url, inline_bytes, or resolvable blob_sha256 is required")
	}
	data, meta, err := providerkit.FetchSafeURL(ctx, d.safeMediaClient(), ref.RemoteURL, maxOpenAPIMediaBytes)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	meta.Filename = ref.Filename
	if meta.MimeType == "" {
		meta.MimeType = ref.MimeType
	}
	return io.NopCloser(bytes.NewReader(data)), meta, nil
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref.Clone(), nil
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
		q := url.Values{"date_type": {"7"}}
		var resp struct {
			Data struct {
				ResultList []struct {
					NewIssue   float64 `json:"new_issue"`
					NewPlay    float64 `json:"new_play"`
					TotalIssue float64 `json:"total_issue"`
					TotalFans  float64 `json:"total_fans"`
				} `json:"result_list"`
			} `json:"data"`
		}
		if err := d.doJSON(ctx, http.MethodGet, "/data/external/user/item/", q, nil, &resp); err != nil {
			return domain.MetricSnapshot{}, err
		}
		counters := map[string]float64{"total_issue": 0, "new_play": 0}
		if len(resp.Data.ResultList) > 0 {
			last := resp.Data.ResultList[len(resp.Data.ResultList)-1]
			counters["new_issue"] = last.NewIssue
			counters["new_play"] = last.NewPlay
			counters["total_issue"] = last.TotalIssue
			counters["total_fans"] = last.TotalFans
		}
		return domain.MetricSnapshot{
			Subject:    domain.SelfSubject(),
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			CapturedAt: d.Now(),
			Counters:   counters,
		}, nil
	case domain.SubjectPublication:
		if strings.TrimSpace(req.Subject.ID) == "" {
			return domain.MetricSnapshot{}, domain.WrapError(domain.ErrInvalidArgument, "publication id is required")
		}
		var resp struct {
			Data struct {
				Result struct {
					TotalPlay    float64 `json:"total_play"`
					TotalLike    float64 `json:"total_like"`
					TotalComment float64 `json:"total_comment"`
					TotalShare   float64 `json:"total_share"`
				} `json:"result"`
			} `json:"data"`
		}
		if err := d.doJSON(ctx, http.MethodGet, "/data/external/item/base/", url.Values{"item_id": {req.Subject.ID}}, nil, &resp); err != nil {
			return domain.MetricSnapshot{}, err
		}
		return domain.MetricSnapshot{
			Subject:    req.Subject,
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			CapturedAt: d.Now(),
			Counters: map[string]float64{
				"plays":    resp.Data.Result.TotalPlay,
				"likes":    resp.Data.Result.TotalLike,
				"comments": resp.Data.Result.TotalComment,
				"shares":   resp.Data.Result.TotalShare,
			},
		}, nil
	default:
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported metrics subject: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 6. WebhookInboundPort (X-Douyin-Signature SHA-1)
// -----------------------------------------------------------------------------

func (d *Driver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{
		Methods:      []string{http.MethodPost},
		VerifyHeader: "X-Douyin-Signature",
		MaxBodyBytes: 4 << 20,
	}
}

func (d *Driver) HandleWebhook(_ context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	if err := d.RequireStarted(); err != nil {
		return provider.WebhookResponse{StatusCode: http.StatusServiceUnavailable}, err
	}
	if !strings.EqualFold(req.Method, http.MethodPost) {
		return provider.WebhookResponse{StatusCode: http.StatusMethodNotAllowed},
			domain.WrapError(domain.ErrInvalidArgument, "unsupported Douyin webhook method "+req.Method)
	}
	if d.webhookSec != "" {
		got := ""
		if req.Headers != nil {
			got = strings.ToLower(strings.TrimSpace(req.Headers.Get("X-Douyin-Signature")))
		}
		buf := make([]byte, 0, len(d.webhookSec)+len(req.Body))
		buf = append(buf, d.webhookSec...)
		buf = append(buf, req.Body...)
		sum := sha1.Sum(buf)
		want := hex.EncodeToString(sum[:])
		if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			return provider.WebhookResponse{StatusCode: http.StatusUnauthorized},
				domain.WrapError(domain.ErrPermissionDenied, "invalid X-Douyin-Signature")
		}
	}
	var payload struct {
		Event   string `json:"event"`
		Content struct {
			Challenge int64  `json:"challenge"`
			ItemID    string `json:"item_id"`
			CommentID string `json:"comment_id"`
			Text      string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(req.Body, &payload); err != nil {
		return provider.WebhookResponse{StatusCode: http.StatusBadRequest},
			domain.WrapError(domain.ErrInvalidArgument, "invalid Douyin webhook JSON")
	}
	if payload.Event == "verify_webhook" {
		body, _ := json.Marshal(map[string]any{"challenge": payload.Content.Challenge})
		return provider.WebhookResponse{StatusCode: http.StatusOK, ContentType: "application/json", Body: body}, nil
	}
	seq, eventID := d.nextEventID()
	env := domain.EventEnvelope{
		Cursor:      int64(seq),
		EventID:     eventID,
		Topic:       domain.EventTopicSystem,
		PayloadJSON: string(req.Body),
		Extras:      domain.Extras{"douyin.webhook_event": defaultStr(payload.Event, "event")},
	}
	if payload.Content.CommentID != "" {
		env.Topic = domain.EventTopicEngagement
		env.Comment = &domain.Comment{
			Subject:   domain.CommentSubject(payload.Content.ItemID, payload.Content.CommentID),
			CommentID: payload.Content.CommentID,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Target:    domain.PublicationSubject(payload.Content.ItemID, ""),
			Text:      payload.Content.Text,
			CreatedAt: d.Now(),
		}
	}
	d.Emit(env)
	return provider.WebhookResponse{StatusCode: http.StatusOK, ContentType: "application/json", Body: []byte(`{"code":0}`)}, nil
}
