package tiktok

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// AuthPort (OAuth 2.0 PKCE S256 + refresh + revoke)
// -----------------------------------------------------------------------------

func (d *Driver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.AuthChallenge{}, wrapTransportError("context", ctx.Err())
	}
	if err := d.requireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	verifier := randomURLToken(32)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := randomURLToken(16)
	sessionID := "tt-auth-" + randomURLToken(8)

	d.mu.Lock()
	if !d.started || d.eventsClosed {
		d.mu.Unlock()
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "tiktok.api driver is not started")
	}
	redirectURI := d.redirectURI
	if r, ok := req.Params["redirect_uri"].(string); ok && strings.TrimSpace(r) != "" {
		redirectURI = strings.TrimSpace(r)
	}
	u, err := url.Parse(d.authorizeURL)
	if err != nil {
		d.mu.Unlock()
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid authorize_url: %v", err))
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

	ch := domain.AuthChallenge{
		SessionID:   sessionID,
		AccountID:   d.cfg.AccountID,
		ChallengeID: state,
		Kind:        domain.AuthStepKindOAuthURL,
		OAuthURL:    u.String(),
		Prompt:      "Authorize this account in TikTok OAuth 2.0 and submit the returned code",
		ExpiresAt:   d.now().Add(10 * time.Minute),
	}
	d.authSessions[sessionID] = &authSession{
		state:        state,
		codeVerifier: verifier,
		redirectURI:  redirectURI,
		challenge:    ch,
		watchers:     make(map[*authWatcher]struct{}),
	}
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := d.requireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	d.mu.RLock()
	gen := d.lifeGen
	sess, ok := d.authSessions[sub.SessionID]
	var expectedState, redirectURI, codeVerifier string
	if ok {
		expectedState = sess.state
		redirectURI = sess.redirectURI
		codeVerifier = sess.codeVerifier
	}
	d.mu.RUnlock()
	if !ok {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("auth session %q not found", sub.SessionID))
	}
	if st := strings.TrimSpace(sub.Fields["state"]); st != "" && st != expectedState {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrPermissionDenied, "OAuth 2.0 state mismatch")
	}
	code := strings.TrimSpace(sub.Code)
	if code == "" {
		code = strings.TrimSpace(sub.Secret)
	}
	if code == "" {
		code = strings.TrimSpace(sub.Fields["code"])
	}
	if code == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "OAuth authorization code is required")
	}

	form := url.Values{
		"client_key":    {d.clientKey},
		"client_secret": {d.clientSecret},
		"code":          {code},
		"grant_type":    {"authorization_code"},
		"redirect_uri":  {redirectURI},
		"code_verifier": {codeVerifier},
	}
	tok, err := d.postOAuthForm(ctx, "/v2/oauth/token/", form)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if tok.AccessToken == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, "OAuth token endpoint returned empty access_token")
	}

	d.mu.Lock()
	if !d.started || d.lifeGen != gen {
		d.mu.Unlock()
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "tiktok.api driver stopped during SubmitAuth")
	}
	d.accessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		d.refreshToken = tok.RefreshToken
	}
	if tok.ExpiresIn > 0 {
		d.tokenExpiry = d.now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	}
	d.mu.Unlock()

	me, err := d.fetchUserInfo(ctx)
	if err != nil {
		return domain.AuthChallenge{}, err
	}

	d.mu.Lock()
	if !d.started || d.lifeGen != gen {
		d.mu.Unlock()
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "tiktok.api driver stopped during SubmitAuth")
	}
	d.me = &me
	d.status = domain.AccountStatusOnline
	d.statusMsg = fmt.Sprintf("online as %s", me.DisplayName)
	done := domain.AuthChallenge{
		SessionID:   sub.SessionID,
		AccountID:   d.cfg.AccountID,
		ChallengeID: expectedState,
		Kind:        domain.AuthStepKindCompleted,
		Prompt:      fmt.Sprintf("Authenticated as %s", me.DisplayName),
	}
	sess.challenge = done
	for w := range sess.watchers {
		select {
		case w.ch <- done:
		default:
		}
		w.close()
	}
	clear(sess.watchers)
	d.mu.Unlock()

	return done, nil
}

func (d *Driver) refreshIfStale(ctx context.Context, staleToken string) error {
	d.tokenMu.Lock()
	defer d.tokenMu.Unlock()

	d.mu.RLock()
	curToken := d.accessToken
	rt := d.refreshToken
	d.mu.RUnlock()
	if rt == "" {
		return domain.WrapError(domain.ErrAuthRequired, "no refresh_token available for TikTok account")
	}
	if curToken != "" && curToken != staleToken {
		return nil
	}
	return d.refreshTokenLocked(ctx, rt)
}

// RefreshToken exchanges the stored refresh_token for a new access_token.
func (d *Driver) RefreshToken(ctx context.Context) error {
	d.tokenMu.Lock()
	defer d.tokenMu.Unlock()

	d.mu.RLock()
	rt := d.refreshToken
	d.mu.RUnlock()
	if rt == "" {
		return domain.WrapError(domain.ErrAuthRequired, "no refresh_token available for TikTok account")
	}
	return d.refreshTokenLocked(ctx, rt)
}

func (d *Driver) refreshTokenLocked(ctx context.Context, rt string) error {
	form := url.Values{
		"client_key":    {d.clientKey},
		"client_secret": {d.clientSecret},
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
	}
	tok, err := d.postOAuthForm(ctx, "/v2/oauth/token/", form)
	if err != nil {
		return err
	}
	if tok.AccessToken == "" {
		return domain.WrapError(domain.ErrAuthRequired, "TikTok refresh_token returned empty access_token")
	}
	d.mu.Lock()
	d.accessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		d.refreshToken = tok.RefreshToken
	}
	if tok.ExpiresIn > 0 {
		d.tokenExpiry = d.now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	}
	d.mu.Unlock()
	return nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if err := d.requireStarted(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	sess, ok := d.authSessions[sessionID]
	if !ok {
		return nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("auth session %q not found", sessionID))
	}
	w := &authWatcher{
		ch:   make(chan domain.AuthChallenge, 4),
		done: make(chan struct{}),
	}
	w.ch <- sess.challenge
	if sess.challenge.Kind == domain.AuthStepKindCompleted || sess.challenge.Kind == domain.AuthStepKindFailed {
		w.close()
		return w.ch, nil
	}
	sess.watchers[w] = struct{}{}
	if ctx != nil {
		go func() {
			select {
			case <-ctx.Done():
				d.mu.Lock()
				delete(sess.watchers, w)
				d.mu.Unlock()
				w.close()
			case <-w.done:
			}
		}()
	}
	return w.ch, nil
}

func (d *Driver) Logout(ctx context.Context) error {
	if err := d.requireStarted(); err != nil {
		return err
	}
	d.mu.RLock()
	tok := d.accessToken
	d.mu.RUnlock()

	if tok != "" {
		form := url.Values{
			"client_key":    {d.clientKey},
			"client_secret": {d.clientSecret},
			"token":         {tok},
		}
		_, _ = d.postOAuthForm(ctx, "/v2/oauth/revoke/", form)
	}

	d.mu.Lock()
	d.accessToken = ""
	d.refreshToken = ""
	d.tokenExpiry = time.Time{}
	d.me = nil
	if d.started {
		d.status = domain.AccountStatusLoggedOut
		d.statusMsg = "logged out"
	}
	d.mu.Unlock()
	return nil
}

// GetSessionConfigPatch returns non-empty OAuth tokens and open_id for encrypted persistence.
func (d *Driver) GetSessionConfigPatch(_ context.Context) (map[string]any, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	patch := make(map[string]any)
	if d.accessToken != "" {
		patch["access_token"] = d.accessToken
	}
	if d.refreshToken != "" {
		patch["refresh_token"] = d.refreshToken
	}
	if d.me != nil && d.me.OpenID != "" {
		patch["open_id"] = d.me.OpenID
	}
	if len(patch) == 0 {
		return nil, nil
	}
	return patch, nil
}

// ClearSessionConfigKeys returns OAuth token config keys to strip on Logout.
func (d *Driver) ClearSessionConfigKeys() []string {
	return []string{"access_token", "refresh_token"}
}

type oauthTokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	OpenID       string `json:"open_id"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func (d *Driver) postOAuthForm(ctx context.Context, path string, form url.Values) (oauthTokenResp, error) {
	d.mu.RLock()
	baseURL := d.apiBaseURL
	d.mu.RUnlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return oauthTokenResp{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return oauthTokenResp{}, wrapTransportError("tiktok transport", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return oauthTokenResp{}, wrapTransportError("tiktok transport", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return oauthTokenResp{}, mapHTTPError(resp.StatusCode, resp.Header, raw, d.now())
	}
	var out oauthTokenResp
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			return oauthTokenResp{}, domain.WrapError(domain.ErrUpstreamTemporary, err.Error())
		}
		if out.Error != "" {
			return oauthTokenResp{}, mapAPIError(apiErrorBody{Code: out.Error, Message: out.ErrorDesc})
		}
	}
	return out, nil
}

const (
	tiktokStagedURLPrefix = "https://open.tiktokapis.com/v2/media/"
	maxTikTokCachedItems  = 32
	maxTikTokMediaBytes   = 64 << 20
)

func normalizeResolveBlobErr(err error) error {
	return domain.NormalizeError(err)
}

func (d *Driver) resolveVideoUpload(ctx context.Context, media []domain.MediaRef) (map[string]any, []byte, string, error) {
	if len(media) == 0 {
		return map[string]any{"source": "FILE_UPLOAD"}, nil, "", nil
	}
	ref := media[0]
	d.mu.RLock()
	for _, sm := range d.mediaCache {
		if (ref.RemoteURL != "" && sm.url == ref.RemoteURL) || (ref.BlobSHA256 != "" && sm.meta.BlobSHA256 == ref.BlobSHA256) {
			data := bytes.Clone(sm.data)
			mime := sm.meta.MimeType
			d.mu.RUnlock()
			return map[string]any{
				"source":            "FILE_UPLOAD",
				"video_size":        len(data),
				"chunk_size":        len(data),
				"total_chunk_count": 1,
			}, data, mime, nil
		}
	}
	d.mu.RUnlock()

	switch ref.State() {
	case domain.MediaRefStateInline:
		data := bytes.Clone(ref.InlineBytes)
		return map[string]any{
			"source":            "FILE_UPLOAD",
			"video_size":        len(data),
			"chunk_size":        len(data),
			"total_chunk_count": 1,
		}, data, ref.MimeType, nil
	case domain.MediaRefStateBlob:
		if d.host.ResolveBlob == nil {
			return nil, nil, "", domain.WrapError(domain.ErrInvalidArgument, "blob resolver unavailable")
		}
		data, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
		if err != nil {
			return nil, nil, "", normalizeResolveBlobErr(err)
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
		if strings.HasPrefix(ref.RemoteURL, tiktokStagedURLPrefix) {
			return nil, nil, "", domain.WrapError(domain.ErrNotFound, "staged tiktok media handle expired from cache")
		}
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
		return wrapTransportError("tiktok transport", err)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapHTTPError(resp.StatusCode, resp.Header, raw, d.now())
	}
	return nil
}

// -----------------------------------------------------------------------------
// PublishingPort
// -----------------------------------------------------------------------------

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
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
			domain.WithRemediation("set extras['tiktok.privacy_level']='SELF_ONLY' or use SaveDraft"),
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
	return domain.Publication{
		PublicationID: resp.Data.PublishID,
		AccountID:     d.cfg.AccountID,
		Platform:      Platform,
		Kind:          req.Kind,
		Title:         req.Title,
		Body:          req.Body,
		Status:        domain.PublishStatusPublished,
		PublishedAt:   d.now(),
		Extras: domain.Extras{
			"tiktok.privacy_level": privacy,
		},
	}, nil
}

func (d *Driver) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	if err := d.requireOnline(); err != nil {
		return domain.ContentDraft{}, err
	}
	sourceInfo, videoBytes, mimeType, err := d.resolveVideoUpload(ctx, req.Media)
	if err != nil {
		return domain.ContentDraft{}, err
	}
	payload := map[string]any{
		"source_info": sourceInfo,
	}
	var resp struct {
		Data struct {
			PublishID string `json:"publish_id"`
			UploadURL string `json:"upload_url,omitempty"`
		} `json:"data"`
	}
	if err := d.doJSON(ctx, http.MethodPost, "/v2/post/publish/inbox/video/init/", payload, &resp); err != nil {
		return domain.ContentDraft{}, err
	}
	if err := d.putVideoBytes(ctx, resp.Data.UploadURL, videoBytes, mimeType); err != nil {
		return domain.ContentDraft{}, err
	}
	draftID := req.DraftID
	if draftID == "" {
		draftID = resp.Data.PublishID
	}
	return domain.ContentDraft{
		DraftID:   draftID,
		AccountID: d.cfg.AccountID,
		Kind:      req.Kind,
		Title:     req.Title,
		Body:      req.Body,
		UpdatedAt: d.now(),
		Extras: domain.Extras{
			"tiktok.publish_id": resp.Data.PublishID,
		},
	}, nil
}

func (d *Driver) SchedulePublish(context.Context, provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"TikTok Content Posting API v2 does not support native scheduled publishing",
	)
}

func (d *Driver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	if strings.TrimSpace(publicationID) == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "publication_id must not be empty")
	}
	var resp struct {
		Data struct {
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := d.doJSON(ctx, http.MethodPost, "/v2/post/publish/status/fetch/", map[string]any{
		"publish_id": publicationID,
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
		PublicationID: publicationID,
		AccountID:     d.cfg.AccountID,
		Platform:      Platform,
		Status:        st,
	}, nil
}

func (d *Driver) DeletePublication(context.Context, provider.DeletePublicationRequest) error {
	return domain.WrapError(
		domain.ErrUnsupportedCapability,
		"TikTok Content Posting API v2 does not support deleting published videos via API",
	)
}

// -----------------------------------------------------------------------------
// MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := req.Ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	var data []byte
	mime := req.Ref.MimeType
	filename := req.Ref.Filename
	switch req.Ref.State() {
	case domain.MediaRefStateInline:
		data = bytes.Clone(req.Ref.InlineBytes)
	case domain.MediaRefStateBlob:
		if d.host.ResolveBlob == nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "blob resolver unavailable")
		}
		raw, meta, err := d.host.ResolveBlob(ctx, req.Ref.BlobSHA256)
		if err != nil {
			return domain.MediaRef{}, normalizeResolveBlobErr(err)
		}
		data = raw
		if mime == "" {
			mime = meta.MimeType
		}
		if filename == "" {
			filename = meta.Filename
		}
	case domain.MediaRefStateRemoteURL:
		return req.Ref, nil
	}
	if int64(len(data)) > maxTikTokMediaBytes {
		return domain.MediaRef{}, domain.WrapError(domain.ErrPayloadTooLarge, "media payload exceeds 64 MiB limit")
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	if mime == "" {
		mime = "video/mp4"
	}
	meta := domain.BlobMeta{
		BlobSHA256: digest,
		MimeType:   mime,
		SizeBytes:  int64(len(data)),
		Filename:   filename,
		CreatedAt:  d.now(),
	}
	if d.host.StoreBlob != nil {
		_, _ = d.host.StoreBlob(ctx, meta, data)
	}
	urlStr := fmt.Sprintf("%s%s", tiktokStagedURLPrefix, digest[:12])
	d.mu.Lock()
	if _, exists := d.mediaCache[digest]; !exists {
		for len(d.mediaOrder) >= maxTikTokCachedItems {
			evict := d.mediaOrder[0]
			d.mediaOrder = d.mediaOrder[1:]
			delete(d.mediaCache, evict)
		}
		d.mediaOrder = append(d.mediaOrder, digest)
	}
	d.mediaCache[digest] = storedMedia{data: data, meta: meta, url: urlStr}
	d.mu.Unlock()
	return domain.MediaRef{
		RemoteURL: urlStr,
		MimeType:  mime,
		SizeBytes: int64(len(data)),
		Filename:  filename,
	}, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireOnline(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if err := ref.Validate(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if ref.State() == domain.MediaRefStateInline {
		sum := sha256.Sum256(ref.InlineBytes)
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			MimeType:   ref.MimeType,
			SizeBytes:  int64(len(ref.InlineBytes)),
			Filename:   ref.Filename,
		}, nil
	}
	d.mu.RLock()
	for _, sm := range d.mediaCache {
		if (ref.RemoteURL != "" && sm.url == ref.RemoteURL) || (ref.BlobSHA256 != "" && sm.meta.BlobSHA256 == ref.BlobSHA256) {
			d.mu.RUnlock()
			return io.NopCloser(bytes.NewReader(sm.data)), sm.meta, nil
		}
	}
	d.mu.RUnlock()
	if ref.BlobSHA256 != "" && d.host.ResolveBlob != nil {
		data, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
		if err != nil {
			return nil, domain.BlobMeta{}, normalizeResolveBlobErr(err)
		}
		if meta.SizeBytes == 0 {
			meta.SizeBytes = int64(len(data))
		}
		return io.NopCloser(bytes.NewReader(data)), meta, nil
	}
	if ref.RemoteURL != "" && !strings.HasPrefix(ref.RemoteURL, tiktokStagedURLPrefix) {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.RemoteURL, nil)
		if err != nil {
			return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
		}
		resp, err := d.httpClient.Do(httpReq)
		if err != nil {
			return nil, domain.BlobMeta{}, wrapTransportError("tiktok transport", err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			return nil, domain.BlobMeta{}, mapHTTPError(resp.StatusCode, resp.Header, raw, d.now())
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTikTokMediaBytes+1))
		_ = resp.Body.Close()
		if err != nil {
			return nil, domain.BlobMeta{}, wrapTransportError("tiktok transport", err)
		}
		if int64(len(raw)) > maxTikTokMediaBytes {
			return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrPayloadTooLarge, "downloaded media exceeds 64 MiB limit")
		}
		mime := resp.Header.Get("Content-Type")
		if mime == "" {
			mime = ref.MimeType
		}
		return io.NopCloser(bytes.NewReader(raw)), domain.BlobMeta{
			MimeType:  mime,
			Filename:  ref.Filename,
			SizeBytes: int64(len(raw)),
		}, nil
	}
	return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, "tiktok media not found in cache")
}

func (d *Driver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref, nil
}

// -----------------------------------------------------------------------------
// AnalyticsPort
// -----------------------------------------------------------------------------

func (d *Driver) GetAccountMetrics(ctx context.Context, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	info, err := d.fetchUserInfo(ctx)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	return domain.MetricSnapshot{
		SubjectID:  info.OpenID,
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		CapturedAt: d.now(),
		Counters: map[string]float64{
			"follower_count":  info.FollowerCount,
			"following_count": info.FollowingCnt,
			"likes_count":     info.LikesCount,
			"video_count":     info.VideoCount,
		},
	}, nil
}

func (d *Driver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	if strings.TrimSpace(req.ContentID) == "" {
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrInvalidArgument, "content_id must not be empty")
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
	path := "/v2/video/query/?fields=id,view_count,like_count,comment_count,share_count"
	body := map[string]any{
		"filters": map[string]any{
			"video_ids": []string{req.ContentID},
		},
	}
	if err := d.doJSON(ctx, http.MethodPost, path, body, &resp); err != nil {
		return domain.MetricSnapshot{}, err
	}
	if len(resp.Data.Videos) == 0 {
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("tiktok video %q not found", req.ContentID))
	}
	v := resp.Data.Videos[0]
	return domain.MetricSnapshot{
		SubjectID:  v.ID,
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		CapturedAt: d.now(),
		Counters: map[string]float64{
			"view_count":    v.ViewCount,
			"like_count":    v.LikeCount,
			"comment_count": v.CommentCount,
			"share_count":   v.ShareCount,
		},
	}, nil
}

// -----------------------------------------------------------------------------
// WebhookInboundPort (TikTok-Signature HMAC-SHA256 verification)
// -----------------------------------------------------------------------------

func (d *Driver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{
		Methods:      []string{http.MethodPost},
		VerifyHeader: "TikTok-Signature",
		MaxBodyBytes: 4 << 20,
	}
}

func (d *Driver) HandleWebhook(ctx context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	if !strings.EqualFold(req.Method, http.MethodPost) {
		return provider.WebhookResponse{StatusCode: http.StatusMethodNotAllowed},
			domain.WrapError(domain.ErrInvalidArgument, "unsupported TikTok webhook method "+req.Method)
	}
	d.mu.RLock()
	secret := d.webhookSecret
	d.mu.RUnlock()

	if secret != "" {
		sigHeader := ""
		if req.Headers != nil {
			sigHeader = req.Headers.Get("TikTok-Signature")
		}
		if !verifyTikTokSignature(secret, sigHeader, req.Body) {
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
	_ = json.Unmarshal(req.Body, &evt)
	topic := "tiktok.webhook"
	if evt.Event != "" {
		topic = "tiktok." + strings.ToLower(strings.TrimSpace(evt.Event))
	}
	d.emitEvent(domain.EventEnvelope{
		Topic:       topic,
		PayloadJSON: string(req.Body),
	})

	return provider.WebhookResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        []byte(`{"ok":true}`),
	}, nil
}

// verifyTikTokSignature verifies "t=<timestamp>,s=<hex_hmac_sha256>" over "<timestamp>.<body>".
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

func randomURLToken(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return base64.RawURLEncoding.EncodeToString(buf)
}
