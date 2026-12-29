package douyinopen

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func normalizeResolveBlobErr(err error) error {
	return domain.NormalizeError(err)
}

// -----------------------------------------------------------------------------
// 1. AuthPort (OAuth 2.0)
// -----------------------------------------------------------------------------

func (d *Driver) StartAuth(_ context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.requireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	sessionID := "dy-oauth-" + randomHex(12)
	state := randomHex(16)
	redirectURI := d.redirectURI
	if r, ok := req.Params["redirect_uri"].(string); ok && strings.TrimSpace(r) != "" {
		redirectURI = strings.TrimSpace(r)
	}
	q := url.Values{
		"client_key":    {d.clientKey},
		"response_type": {"code"},
		"scope":         {"user_info,video.create,video.data,video.delete,item.comment,fans.data"},
		"redirect_uri":  {redirectURI},
		"state":         {state},
	}
	ch := domain.AuthChallenge{
		SessionID:   sessionID,
		AccountID:   d.cfg.AccountID,
		Kind:        domain.AuthStepKindOAuthURL,
		Prompt:      "Authorize this app on Douyin Open Platform",
		OAuthURL:    d.authorizeURL + "?" + q.Encode(),
		ChallengeID: state,
		ExpiresAt:   d.now().Add(10 * time.Minute),
	}
	d.mu.Lock()
	if !d.started || d.stopped {
		d.mu.Unlock()
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "douyin.open_api driver is not started")
	}
	d.authSessions[sessionID] = &dyAuthSession{
		state:     state,
		challenge: ch,
		watchers:  make(map[*dyAuthWatcher]struct{}),
	}
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if err := d.requireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	d.mu.RLock()
	sess, ok := d.authSessions[sub.SessionID]
	var expectedState string
	if ok {
		expectedState = sess.state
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
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return domain.AuthChallenge{}, wrapTransportError("read oauth access_token", err)
	}
	var parsed struct {
		Data struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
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
		return domain.AuthChallenge{}, mapOpenAPIError(resp.StatusCode, errCode, desc, resp.Header, d.now())
	}
	if parsed.Data.AccessToken == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, "OAuth token endpoint returned empty access_token")
	}
	ch := domain.AuthChallenge{
		SessionID:   sub.SessionID,
		AccountID:   d.cfg.AccountID,
		Kind:        domain.AuthStepKindCompleted,
		ChallengeID: defaultStr(sub.ChallengeID, expectedState),
	}
	d.mu.Lock()
	if !d.started || d.stopped {
		d.mu.Unlock()
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "douyin.open_api driver is not started")
	}
	d.accessToken = parsed.Data.AccessToken
	d.refreshToken = parsed.Data.RefreshToken
	if parsed.Data.OpenID != "" {
		d.openID = parsed.Data.OpenID
	}
	sess.challenge = ch
	for w := range sess.watchers {
		select {
		case w.ch <- ch:
		default:
		}
		w.close()
	}
	clear(sess.watchers)
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if err := d.requireStarted(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	sess, ok := d.authSessions[sessionID]
	if !ok {
		d.mu.Unlock()
		return nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("auth session %q not found", sessionID))
	}
	w := &dyAuthWatcher{
		ch:   make(chan domain.AuthChallenge, 4),
		done: make(chan struct{}),
	}
	w.ch <- sess.challenge
	if sess.challenge.Kind == domain.AuthStepKindCompleted || sess.challenge.Kind == domain.AuthStepKindFailed {
		w.close()
		d.mu.Unlock()
		return w.ch, nil
	}
	sess.watchers[w] = struct{}{}
	d.mu.Unlock()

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

func (d *Driver) Logout(_ context.Context) error {
	if err := d.requireStarted(); err != nil {
		return err
	}
	d.mu.Lock()
	d.accessToken = ""
	d.refreshToken = ""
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
	if d.openID != "" {
		patch["open_id"] = d.openID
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

// -----------------------------------------------------------------------------
// 5. PublishingPort
// -----------------------------------------------------------------------------

func (d *Driver) resolvePublishedMediaID(ctx context.Context, ref domain.MediaRef, purpose string) (string, error) {
	if len(ref.InlineBytes) > 0 || (ref.BlobSHA256 != "" && d.host.ResolveBlob != nil) ||
		(ref.RemoteURL != "" && !strings.HasPrefix(ref.RemoteURL, d.apiBaseURL+"/media/")) {
		uploaded, err := d.UploadMedia(ctx, provider.UploadMediaRequest{Ref: ref, Purpose: purpose})
		if err != nil {
			return "", err
		}
		return strings.TrimPrefix(uploaded.RemoteURL, d.apiBaseURL+"/media/"), nil
	}
	return strings.TrimPrefix(defaultStr(ref.RemoteURL, ref.BlobSHA256), d.apiBaseURL+"/media/"), nil
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	path := "/api/douyin/v1/video/create_video/"
	payload := map[string]any{"text": req.Body}
	if req.Kind == domain.ContentKindVideo || req.Kind == domain.ContentKindShortVideo {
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
	return domain.Publication{
		PublicationID: resp.Data.ItemID,
		AccountID:     d.cfg.AccountID,
		Platform:      Platform,
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		RemoteID:      resp.Data.ItemID,
		Title:         req.Title,
		Body:          req.Body,
		PublishedAt:   d.now(),
		CreatedAt:     d.now(),
		UpdatedAt:     d.now(),
	}, nil
}

func (d *Driver) SaveDraft(_ context.Context, _ provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.open_api does not support SaveDraft")
}

func (d *Driver) SchedulePublish(_ context.Context, _ provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.open_api does not support SchedulePublish")
}

func (d *Driver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	if strings.TrimSpace(publicationID) == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "publication_id is required")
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
	if err := d.doJSON(ctx, http.MethodPost, "/api/douyin/v1/video/video_data/", nil, map[string]any{"item_ids": []string{publicationID}}, &resp); err != nil {
		return domain.Publication{}, err
	}
	if len(resp.Data.List) == 0 {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("douyin publication %q not found", publicationID))
	}
	title := resp.Data.List[0].Title
	shareURL := resp.Data.List[0].ShareURL
	return domain.Publication{
		PublicationID: publicationID,
		AccountID:     d.cfg.AccountID,
		Platform:      Platform,
		Kind:          domain.ContentKindVideo,
		Status:        domain.PublishStatusPublished,
		RemoteID:      publicationID,
		RemoteURL:     shareURL,
		Title:         title,
		UpdatedAt:     d.now(),
	}, nil
}

func (d *Driver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	id := defaultStr(req.RemoteID, req.PublicationID)
	if strings.TrimSpace(id) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "publication_id or remote_id is required")
	}
	return d.doJSON(ctx, http.MethodPost, "/api/douyin/v1/video/delete/", nil, map[string]any{"item_id": id}, nil)
}

// -----------------------------------------------------------------------------
// 6. EngagementPort
// -----------------------------------------------------------------------------

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	q := url.Values{
		"item_id": {req.ContentID},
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
			CommentID:  c.CommentID,
			AccountID:  d.cfg.AccountID,
			Platform:   Platform,
			ContentID:  req.ContentID,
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

func (d *Driver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Comment{}, err
	}
	payload := map[string]any{
		"item_id": req.ContentID,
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
		CommentID:       resp.Data.CommentID,
		AccountID:       d.cfg.AccountID,
		Platform:        Platform,
		ContentID:       req.ContentID,
		ParentCommentID: req.ParentCommentID,
		Text:            req.Text,
		CreatedAt:       d.now(),
	}, nil
}

func (d *Driver) DeleteComment(_ context.Context, _ provider.DeleteCommentRequest) error {
	return domain.WrapError(domain.ErrUnsupportedCapability, "douyin.open_api does not support DeleteComment")
}

func (d *Driver) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Comment{}, err
	}
	payload := map[string]any{
		"item_id":    req.ContentID,
		"comment_id": req.CommentID,
		"top":        req.Pinned,
	}
	if err := d.doJSON(ctx, http.MethodPost, "/item/comment/top/", nil, payload, nil); err != nil {
		return domain.Comment{}, err
	}
	return domain.Comment{
		CommentID: req.CommentID,
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		ContentID: req.ContentID,
		Pinned:    req.Pinned,
	}, nil
}

func (d *Driver) SetReaction(_ context.Context, _ provider.SetReactionRequest) (bool, error) {
	return false, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.open_api does not support SetReaction")
}

// -----------------------------------------------------------------------------
// 7. MediaPort
// -----------------------------------------------------------------------------

const maxOpenAPIMediaBytes = 32 << 20

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	data := req.Ref.InlineBytes
	mimeType := req.Ref.MimeType
	filename := req.Ref.Filename
	if len(data) == 0 && req.Ref.BlobSHA256 != "" {
		if d.host.ResolveBlob == nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "host ResolveBlob unavailable")
		}
		resolved, meta, err := d.host.ResolveBlob(ctx, req.Ref.BlobSHA256)
		if err != nil {
			return domain.MediaRef{}, normalizeResolveBlobErr(err)
		}
		data = resolved
		if mimeType == "" {
			mimeType = meta.MimeType
		}
		if filename == "" {
			filename = meta.Filename
		}
	}
	if len(data) == 0 && req.Ref.RemoteURL != "" {
		fetchReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.Ref.RemoteURL, nil)
		if err != nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "invalid media remote_url")
		}
		fetchResp, err := d.client.Do(fetchReq)
		if err != nil {
			return domain.MediaRef{}, wrapTransportError("fetch remote media", err)
		}
		if fetchResp.StatusCode >= 400 {
			_ = fetchResp.Body.Close()
			return domain.MediaRef{}, mapOpenAPIError(fetchResp.StatusCode, 0, "fetch remote media failed", fetchResp.Header, d.now())
		}
		fetched, rerr := io.ReadAll(io.LimitReader(fetchResp.Body, maxOpenAPIMediaBytes+1))
		_ = fetchResp.Body.Close()
		if rerr != nil {
			return domain.MediaRef{}, wrapTransportError("read remote media", rerr)
		}
		if int64(len(fetched)) > maxOpenAPIMediaBytes {
			return domain.MediaRef{}, domain.WrapError(domain.ErrPayloadTooLarge, "remote media exceeds 32 MiB limit")
		}
		data = fetched
		if mimeType == "" {
			mimeType = fetchResp.Header.Get("Content-Type")
		}
	}
	if len(data) == 0 {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "inline_bytes, resolvable blob_sha256, or remote_url is required for UploadMedia")
	}
	if int64(len(data)) > maxOpenAPIMediaBytes {
		return domain.MediaRef{}, domain.WrapError(domain.ErrPayloadTooLarge, "media payload exceeds 32 MiB limit")
	}
	isVideo := strings.HasPrefix(strings.ToLower(mimeType), "video/") || strings.EqualFold(req.Purpose, "video")
	path := "/api/douyin/v1/video/upload_image/"
	fieldName := "image"
	if isVideo {
		path = "/api/douyin/v1/video/upload_video/"
		fieldName = "video"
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
		d.mu.RLock()
		tok := d.accessToken
		openID := d.openID
		hasRefresh := d.refreshToken != ""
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
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		_ = resp.Body.Close()
		if rerr != nil {
			return domain.MediaRef{}, wrapTransportError("read upload response", rerr)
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
		_ = json.Unmarshal(raw, &parsed)
		errCode, desc := parsed.Extra.ErrorCode, parsed.Extra.Description
		if errCode == 0 && parsed.Data.ErrorCode != 0 {
			errCode, desc = parsed.Data.ErrorCode, parsed.Data.Description
		}
		if resp.StatusCode >= 400 || errCode != 0 {
			if attempt == 0 && hasRefresh && (errCode == 10008 || errCode == 2190008) {
				if refreshed, rerr := d.refreshAccessToken(ctx, tok); rerr == nil && refreshed {
					continue
				}
			}
			return domain.MediaRef{}, mapOpenAPIError(resp.StatusCode, errCode, desc, resp.Header, d.now())
		}
		mediaID := defaultStr(parsed.Data.Video.VideoID, parsed.Data.Image.ImageID)
		return domain.MediaRef{
			RemoteURL: d.apiBaseURL + "/media/" + mediaID,
			MimeType:  mimeType,
			Filename:  filename,
			SizeBytes: int64(len(data)),
		}, nil
	}
	return domain.MediaRef{}, domain.WrapError(domain.ErrAuthRequired, "douyin.open_api upload OAuth token refresh retry exhausted")
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireOnline(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if len(ref.InlineBytes) > 0 {
		sum := sha256.Sum256(ref.InlineBytes)
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			MimeType:   ref.MimeType,
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
		}, nil
	}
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
	if ref.RemoteURL == "" {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "remote_url, inline_bytes, or resolvable blob_sha256 is required")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.RemoteURL, nil)
	if err != nil {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "invalid download URL")
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, domain.BlobMeta{}, wrapTransportError("download media", err)
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, domain.BlobMeta{}, mapOpenAPIError(resp.StatusCode, 0, "download failed", resp.Header, d.now())
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxOpenAPIMediaBytes+1))
	_ = resp.Body.Close()
	if err != nil {
		return nil, domain.BlobMeta{}, wrapTransportError("read download", err)
	}
	if int64(len(data)) > maxOpenAPIMediaBytes {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrPayloadTooLarge, "downloaded media exceeds 32 MiB limit")
	}
	return io.NopCloser(bytes.NewReader(data)), domain.BlobMeta{
		MimeType:  defaultStr(resp.Header.Get("Content-Type"), ref.MimeType),
		Filename:  ref.Filename,
		SizeBytes: int64(len(data)),
	}, nil
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref, nil
}

// -----------------------------------------------------------------------------
// 8. AnalyticsPort
// -----------------------------------------------------------------------------

func (d *Driver) GetAccountMetrics(ctx context.Context, _ provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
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
	d.mu.RLock()
	openID := d.openID
	d.mu.RUnlock()
	return domain.MetricSnapshot{
		SubjectID:  defaultStr(openID, d.cfg.AccountID),
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		CapturedAt: d.now(),
		Counters:   counters,
	}, nil
}

func (d *Driver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	if strings.TrimSpace(req.ContentID) == "" {
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrInvalidArgument, "content_id is required")
	}
	q := url.Values{"item_id": {req.ContentID}}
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
	if err := d.doJSON(ctx, http.MethodGet, "/data/external/item/base/", q, nil, &resp); err != nil {
		return domain.MetricSnapshot{}, err
	}
	return domain.MetricSnapshot{
		SubjectID:  req.ContentID,
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		CapturedAt: d.now(),
		Counters: map[string]float64{
			"plays":    resp.Data.Result.TotalPlay,
			"likes":    resp.Data.Result.TotalLike,
			"comments": resp.Data.Result.TotalComment,
			"shares":   resp.Data.Result.TotalShare,
		},
	}, nil
}

// -----------------------------------------------------------------------------
// 9. WebhookInboundPort
// -----------------------------------------------------------------------------

func (d *Driver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{
		Methods:      []string{http.MethodPost},
		VerifyHeader: "X-Douyin-Signature",
		MaxBodyBytes: 4 * 1024 * 1024,
	}
}

func (d *Driver) HandleWebhook(_ context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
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
		return provider.WebhookResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        body,
		}, nil
	}

	d.mu.Lock()
	if d.eventsClosed || d.events == nil {
		d.mu.Unlock()
		return provider.WebhookResponse{StatusCode: http.StatusServiceUnavailable},
			domain.WrapError(domain.ErrAccountNotReady, "douyin.open_api driver is stopped")
	}
	d.eventSeq++
	seq := d.eventSeq
	evCh := d.events
	d.mu.Unlock()

	env := domain.EventEnvelope{
		Cursor:      seq,
		EventID:     fmt.Sprintf("dy-wh-%d", seq),
		Topic:       "douyin.webhook." + defaultStr(payload.Event, "event"),
		AccountID:   d.cfg.AccountID,
		Platform:    Platform,
		Timestamp:   d.now(),
		PayloadJSON: string(req.Body),
	}
	if payload.Content.CommentID != "" {
		env.Comment = &domain.Comment{
			CommentID: payload.Content.CommentID,
			AccountID: d.cfg.AccountID,
			Platform:  Platform,
			ContentID: payload.Content.ItemID,
			Text:      payload.Content.Text,
			CreatedAt: d.now(),
		}
	}
	d.mu.RLock()
	if !d.eventsClosed && d.events == evCh {
		select {
		case d.events <- env:
		default:
		}
	}
	d.mu.RUnlock()

	return provider.WebhookResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        []byte(`{"code":0}`),
	}, nil
}
