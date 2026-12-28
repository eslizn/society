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
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 1. AuthPort (OAuth 2.0)
// -----------------------------------------------------------------------------

func (d *Driver) StartAuth(_ context.Context, _ provider.StartAuthRequest) (domain.AuthChallenge, error) {
	sessionID := fmt.Sprintf("dy-oauth-%d", d.now().UnixNano())
	q := url.Values{
		"client_key":    {d.clientKey},
		"response_type": {"code"},
		"scope":         {"user_info,video.create,video.data,video.delete,item.comment,fans.data"},
		"redirect_uri":  {d.redirectURI},
		"state":         {sessionID},
	}
	ch := domain.AuthChallenge{
		SessionID:   sessionID,
		AccountID:   d.cfg.AccountID,
		Kind:        domain.AuthStepKindOAuthURL,
		Prompt:      "Authorize this app on Douyin Open Platform",
		OAuthURL:    d.authorizeURL + "?" + q.Encode(),
		ChallengeID: sessionID,
		ExpiresAt:   d.now().Add(10 * time.Minute),
	}
	d.mu.Lock()
	d.activeAuth = ch
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if strings.TrimSpace(sub.Code) == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "OAuth authorization code is required")
	}
	form := url.Values{
		"client_key":    {d.clientKey},
		"client_secret": {d.clientSecret},
		"code":          {sub.Code},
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
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var parsed struct {
		Data struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			OpenID       string `json:"open_id"`
			ErrorCode    int    `json:"error_code"`
			Description  string `json:"description"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON from OAuth token endpoint")
	}
	if resp.StatusCode >= 400 || parsed.Data.ErrorCode != 0 {
		return domain.AuthChallenge{}, mapOpenAPIError(resp.StatusCode, parsed.Data.ErrorCode, parsed.Data.Description, resp.Header, d.now())
	}
	d.mu.Lock()
	d.accessToken = parsed.Data.AccessToken
	d.refreshToken = parsed.Data.RefreshToken
	if parsed.Data.OpenID != "" {
		d.openID = parsed.Data.OpenID
	}
	d.mu.Unlock()
	ch := domain.AuthChallenge{
		SessionID:   sub.SessionID,
		AccountID:   d.cfg.AccountID,
		Kind:        domain.AuthStepKindCompleted,
		ChallengeID: sub.ChallengeID,
	}
	d.mu.Lock()
	d.activeAuth = ch
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	ch := make(chan domain.AuthChallenge, 2)
	d.mu.RLock()
	initial := d.activeAuth
	d.mu.RUnlock()
	if initial.SessionID == "" {
		initial = domain.AuthChallenge{SessionID: sessionID, AccountID: d.cfg.AccountID, Kind: domain.AuthStepKindOAuthURL}
	}
	ch <- initial
	go func() {
		defer close(ch)
		<-ctx.Done()
	}()
	return ch, nil
}

func (d *Driver) Logout(_ context.Context) error {
	d.mu.Lock()
	d.accessToken = ""
	d.refreshToken = ""
	d.mu.Unlock()
	return nil
}

// -----------------------------------------------------------------------------
// 5. PublishingPort
// -----------------------------------------------------------------------------

func (d *Driver) resolvePublishedMediaID(ctx context.Context, ref domain.MediaRef, purpose string) (string, error) {
	if len(ref.InlineBytes) > 0 || (ref.BlobSHA256 != "" && d.host.ResolveBlob != nil) {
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
	if req.Kind == domain.ContentKindVideo {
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
	title, shareURL := "", ""
	if len(resp.Data.List) > 0 {
		title = resp.Data.List[0].Title
		shareURL = resp.Data.List[0].ShareURL
	}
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

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	data := req.Ref.InlineBytes
	mimeType := req.Ref.MimeType
	filename := req.Ref.Filename
	if len(data) == 0 && req.Ref.BlobSHA256 != "" && d.host.ResolveBlob != nil {
		resolved, meta, err := d.host.ResolveBlob(ctx, req.Ref.BlobSHA256)
		if err != nil {
			return domain.MediaRef{}, err
		}
		data = resolved
		if mimeType == "" {
			mimeType = meta.MimeType
		}
		if filename == "" {
			filename = meta.Filename
		}
	}
	if len(data) == 0 {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "inline_bytes or resolvable blob_sha256 is required for UploadMedia")
	}
	isVideo := strings.HasPrefix(strings.ToLower(mimeType), "video/")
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

	d.mu.RLock()
	tok := d.accessToken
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
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, &buf)
	if err != nil {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "invalid upload request")
	}
	httpReq.Header.Set("Content-Type", mw.FormDataContentType())
	httpReq.Header.Set("access-token", tok)
	resp, err := d.client.Do(httpReq)
	if err != nil {
		return domain.MediaRef{}, wrapTransportError("upload media", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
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
	}
	_ = json.Unmarshal(raw, &parsed)
	if resp.StatusCode >= 400 || parsed.Data.ErrorCode != 0 {
		return domain.MediaRef{}, mapOpenAPIError(resp.StatusCode, parsed.Data.ErrorCode, parsed.Data.Description, resp.Header, d.now())
	}
	mediaID := defaultStr(parsed.Data.Video.VideoID, parsed.Data.Image.ImageID)
	return domain.MediaRef{
		RemoteURL: d.apiBaseURL + "/media/" + mediaID,
		MimeType:  mimeType,
		Filename:  filename,
		SizeBytes: int64(len(data)),
	}, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireOnline(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if ref.RemoteURL == "" {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "remote_url is required")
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
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	_ = resp.Body.Close()
	if err != nil {
		return nil, domain.BlobMeta{}, wrapTransportError("read download", err)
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
	return domain.MetricSnapshot{
		SubjectID:  defaultStr(d.openID, d.cfg.AccountID),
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
	if d.webhookSec != "" {
		got := strings.ToLower(strings.TrimSpace(req.Headers.Get("X-Douyin-Signature")))
		sum := sha1.Sum(append([]byte(d.webhookSec), req.Body...))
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
	d.eventSeq++
	seq := d.eventSeq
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
	select {
	case d.events <- env:
	default:
	}

	return provider.WebhookResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        []byte(`{"code":0}`),
	}, nil
}
