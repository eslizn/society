package wechatoa

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// MessagingPort (Customer Service API: /cgi-bin/message/custom/send)
// -----------------------------------------------------------------------------

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	if req.TargetID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id (openid) must not be empty")
	}
	return d.sendCustomMessage(ctx, req.TargetID, req.Kind, req.Text, req.Media, "", req.Extras)
}

func (d *Driver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	if req.TargetID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id (openid) must not be empty")
	}
	return d.sendCustomMessage(ctx, req.TargetID, req.Kind, req.Text, req.Media, req.ReplyToMessageID, req.Extras)
}

func (d *Driver) sendCustomMessage(
	ctx context.Context,
	openID string,
	kind domain.MessageKind,
	text string,
	media []domain.MediaRef,
	replyToID string,
	extras domain.Extras,
) (domain.Message, error) {
	payload := map[string]any{
		"touser": openID,
	}

	mediaID := ""
	if len(media) > 0 {
		mediaID, _ = media[0].Extras.GetString("wechat.media_id")
	}
	if mediaID == "" {
		mediaID, _ = extras.GetString("wechat.media_id")
	}
	if mediaID == "" && len(media) > 0 && (kind == domain.MessageKindImage || kind == domain.MessageKindAudio || kind == domain.MessageKindVideo) {
		uploaded, err := d.UploadMedia(ctx, provider.UploadMediaRequest{Ref: media[0], Purpose: "message"})
		if err != nil {
			return domain.Message{}, err
		}
		mediaID, _ = uploaded.Extras.GetString("wechat.media_id")
	}

	switch kind {
	case domain.MessageKindImage:
		if mediaID == "" {
			return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "wechat image message requires extras[\"wechat.media_id\"]")
		}
		payload["msgtype"] = "image"
		payload["image"] = map[string]string{"media_id": mediaID}
	case domain.MessageKindAudio:
		if mediaID == "" {
			return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "wechat voice message requires extras[\"wechat.media_id\"]")
		}
		payload["msgtype"] = "voice"
		payload["voice"] = map[string]string{"media_id": mediaID}
	case domain.MessageKindVideo:
		if mediaID == "" {
			return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "wechat video message requires extras[\"wechat.media_id\"]")
		}
		thumbID, _ := extras.GetString("wechat.thumb_media_id")
		payload["msgtype"] = "video"
		payload["video"] = map[string]string{
			"media_id":       mediaID,
			"thumb_media_id": thumbID,
			"description":    text,
		}
	default:
		if text == "" {
			return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "text must not be empty")
		}
		payload["msgtype"] = "text"
		payload["text"] = map[string]string{"content": text}
		kind = domain.MessageKindText
	}

	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/message/custom/send", nil, payload, nil); err != nil {
		return domain.Message{}, err
	}

	d.mu.Lock()
	d.seq++
	msgID := fmt.Sprintf("wc-msg-%d", d.seq)
	d.mu.Unlock()

	return domain.Message{
		MessageID:        msgID,
		AccountID:        d.cfg.AccountID,
		Platform:         Platform,
		TargetID:         openID,
		TargetKind:       domain.TargetKindUser,
		SenderID:         d.appID,
		Kind:             kind,
		Text:             text,
		Media:            media,
		ReplyToMessageID: replyToID,
		IsOutgoing:       true,
		Timestamp:        d.now(),
	}, nil
}

func (d *Driver) RecallMessage(ctx context.Context, req provider.RecallMessageRequest) error {
	return domain.WrapError(
		domain.ErrUnsupportedCapability,
		"wechat.oa does not support recalling customer service messages",
		domain.WithRemediation("WeChat Official Account customer service messages cannot be revoked after delivery."),
	)
}

func (d *Driver) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"wechat.oa does not support editing sent customer service messages",
		domain.WithRemediation("Send a follow-up customer service message within the 48h window instead."),
	)
}

func (d *Driver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	return nil, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"wechat.oa does not support native message forwarding",
		domain.WithRemediation("Send the content directly to each destination OpenID via SendMessage."),
	)
}

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	return provider.ListMessagesResult{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"wechat.oa does not expose historical customer messages via API",
		domain.WithRemediation("Read persisted inbound/outbound messages from Society's EventStore."),
	)
}

func (d *Driver) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	return domain.WrapError(
		domain.ErrUnsupportedCapability,
		"wechat.oa does not support mark-read receipts",
		domain.WithRemediation("WeChat Official Account API does not provide read-status endpoints."),
	)
}

// -----------------------------------------------------------------------------
// DirectoryPort (/cgi-bin/user/get, /cgi-bin/user/info, updateremark)
// -----------------------------------------------------------------------------

type wcUserListResp struct {
	Total int32 `json:"total"`
	Count int32 `json:"count"`
	Data  struct {
		OpenID []string `json:"openid"`
	} `json:"data"`
	NextOpenID string `json:"next_openid"`
}

type wcUserInfoResp struct {
	Subscribe     int32   `json:"subscribe"`
	OpenID        string  `json:"openid"`
	Nickname      string  `json:"nickname"`
	HeadImgURL    string  `json:"headimgurl"`
	Remark        string  `json:"remark"`
	TagIDList     []int64 `json:"tagid_list"`
	SubscribeTime int64   `json:"subscribe_time"`
}

func (d *Driver) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListTargetsResult{}, err
	}
	q := url.Values{}
	if req.PageToken != "" {
		q.Set("next_openid", req.PageToken)
	}
	var resp wcUserListResp
	if err := d.callJSON(ctx, http.MethodGet, "/cgi-bin/user/get", q, nil, &resp); err != nil {
		return provider.ListTargetsResult{}, err
	}

	filter := strings.ToLower(strings.TrimSpace(req.Query))
	targets := make([]domain.Target, 0, len(resp.Data.OpenID))
	for _, oid := range resp.Data.OpenID {
		if req.Kind != "" && req.Kind != domain.TargetKindUser {
			continue
		}
		if filter != "" && !strings.Contains(strings.ToLower(oid), filter) {
			continue
		}
		targets = append(targets, domain.Target{
			TargetID:  oid,
			AccountID: d.cfg.AccountID,
			Platform:  Platform,
			Kind:      domain.TargetKindUser,
			Name:      oid,
		})
	}
	if req.PageSize > 0 && int32(len(targets)) > req.PageSize {
		targets = targets[:req.PageSize]
	}
	return provider.ListTargetsResult{
		Targets:       targets,
		NextPageToken: resp.NextOpenID,
	}, nil
}

func (d *Driver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Contact{}, err
	}
	if contactID == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrInvalidArgument, "contact_id (openid) must not be empty")
	}
	q := url.Values{}
	q.Set("openid", contactID)
	q.Set("lang", "zh_CN")

	var info wcUserInfoResp
	if err := d.callJSON(ctx, http.MethodGet, "/cgi-bin/user/info", q, nil, &info); err != nil {
		return domain.Contact{}, err
	}
	tags := make([]string, 0, len(info.TagIDList))
	for _, id := range info.TagIDList {
		tags = append(tags, strconv.FormatInt(id, 10))
	}
	c := domain.Contact{
		ContactID: info.OpenID,
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		Name:      info.Nickname,
		Alias:     info.Remark,
		AvatarURL: info.HeadImgURL,
		IsFriend:  info.Subscribe == 1,
		Tags:      tags,
		UpdatedAt: d.now(),
	}
	if c.ContactID == "" {
		c.ContactID = contactID
	}
	d.mu.Lock()
	d.subscribers[c.ContactID] = c
	d.mu.Unlock()
	return c, nil
}

func (d *Driver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SearchContactsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	d.mu.RLock()
	hasCached := len(d.subscribers) > 0
	d.mu.RUnlock()

	if !hasCached {
		if _, err := d.SyncDirectory(ctx, provider.SyncDirectoryRequest{IncludeContacts: true}); err != nil {
			return provider.SearchContactsResult{}, err
		}
	}

	d.mu.RLock()
	contacts := make([]domain.Contact, 0, len(d.subscribers))
	for _, c := range d.subscribers {
		if q != "" &&
			!strings.Contains(strings.ToLower(c.ContactID), q) &&
			!strings.Contains(strings.ToLower(c.Name), q) &&
			!strings.Contains(strings.ToLower(c.Alias), q) {
			continue
		}
		contacts = append(contacts, c)
	}
	d.mu.RUnlock()

	slices.SortFunc(contacts, func(a, b domain.Contact) int { return strings.Compare(a.ContactID, b.ContactID) })
	if req.PageSize > 0 && int32(len(contacts)) > req.PageSize {
		contacts = contacts[:req.PageSize]
	}
	return provider.SearchContactsResult{Contacts: contacts}, nil
}

func (d *Driver) SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Contact{}, err
	}
	if contactID == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrInvalidArgument, "contact_id must not be empty")
	}
	payload := map[string]string{
		"openid": contactID,
		"remark": alias,
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/user/info/updateremark", nil, payload, nil); err != nil {
		return domain.Contact{}, err
	}
	d.mu.Lock()
	c := d.subscribers[contactID]
	c.ContactID = contactID
	c.AccountID = d.cfg.AccountID
	c.Platform = Platform
	c.Alias = alias
	c.UpdatedAt = d.now()
	d.subscribers[contactID] = c
	d.mu.Unlock()
	return c, nil
}

func (d *Driver) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	var resp wcUserListResp
	if err := d.callJSON(ctx, http.MethodGet, "/cgi-bin/user/get", nil, nil, &resp); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	now := d.now()
	d.mu.Lock()
	for _, oid := range resp.Data.OpenID {
		if _, exists := d.subscribers[oid]; !exists {
			d.subscribers[oid] = domain.Contact{
				ContactID: oid,
				AccountID: d.cfg.AccountID,
				Platform:  Platform,
				Name:      oid,
				IsFriend:  true,
				UpdatedAt: now,
			}
		}
	}
	d.mu.Unlock()

	count := int32(len(resp.Data.OpenID))
	return provider.SyncDirectoryResult{
		ContactsSynced: count,
		TargetsSynced:  count,
		SyncedAt:       now,
	}, nil
}

func (d *Driver) HandleFriendship(ctx context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return provider.HandleFriendshipResult{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"wechat.oa does not support friendship approval workflows",
		domain.WithRemediation("Official Accounts use follower subscriptions rather than bidirectional friendships."),
	)
}

// -----------------------------------------------------------------------------
// PublishingPort (Draft + FreePublish APIs)
// -----------------------------------------------------------------------------

type wcDraftArticle struct {
	Title              string `json:"title"`
	Author             string `json:"author,omitempty"`
	Digest             string `json:"digest,omitempty"`
	Content            string `json:"content"`
	ContentSourceURL   string `json:"content_source_url,omitempty"`
	ThumbMediaID       string `json:"thumb_media_id,omitempty"`
	NeedOpenComment    int    `json:"need_open_comment,omitempty"`
	OnlyFansCanComment int    `json:"only_fans_can_comment,omitempty"`
}

func buildDraftArticle(title, body string, cover *domain.MediaRef, extras domain.Extras) wcDraftArticle {
	thumbID, _ := extras.GetString("wechat.thumb_media_id")
	if thumbID == "" && cover != nil {
		thumbID, _ = cover.Extras.GetString("wechat.media_id")
	}
	author, _ := extras.GetString("wechat.author")
	digest, _ := extras.GetString("wechat.digest")
	sourceURL, _ := extras.GetString("wechat.content_source_url")
	needComment := 0
	if open, ok := extras.GetBool("wechat.need_open_comment"); ok && open {
		needComment = 1
	}
	onlyFans := 0
	if fans, ok := extras.GetBool("wechat.only_fans_can_comment"); ok && fans {
		onlyFans = 1
	}
	return wcDraftArticle{
		Title:              title,
		Author:             author,
		Digest:             digest,
		Content:            body,
		ContentSourceURL:   sourceURL,
		ThumbMediaID:       thumbID,
		NeedOpenComment:    needComment,
		OnlyFansCanComment: onlyFans,
	}
}

func (d *Driver) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	if err := d.requireOnline(); err != nil {
		return domain.ContentDraft{}, err
	}
	if req.Title == "" || req.Body == "" {
		return domain.ContentDraft{}, domain.WrapError(domain.ErrInvalidArgument, "wechat draft requires non-empty title and HTML body")
	}
	article := buildDraftArticle(req.Title, req.Body, req.Cover, req.Extras)
	var resp struct {
		MediaID string `json:"media_id"`
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/draft/add", nil, map[string]any{
		"articles": []wcDraftArticle{article},
	}, &resp); err != nil {
		return domain.ContentDraft{}, err
	}
	now := d.now()
	draft := domain.ContentDraft{
		DraftID:   resp.MediaID,
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		Kind:      domain.ContentKindArticle,
		Title:     req.Title,
		Body:      req.Body,
		Media:     req.Media,
		Cover:     req.Cover,
		Tags:      req.Tags,
		CreatedAt: now,
		UpdatedAt: now,
		Extras:    req.Extras.Merge(domain.Extras{"wechat.draft_media_id": resp.MediaID}),
	}
	d.mu.Lock()
	d.drafts[draft.DraftID] = draft
	d.mu.Unlock()
	return draft, nil
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	draftID := req.DraftID
	if draftID == "" {
		draft, err := d.SaveDraft(ctx, provider.SaveDraftRequest{
			Kind:   req.Kind,
			Title:  req.Title,
			Body:   req.Body,
			Media:  req.Media,
			Cover:  req.Cover,
			Tags:   req.Tags,
			Extras: req.Extras,
		})
		if err != nil {
			return domain.Publication{}, err
		}
		draftID = draft.DraftID
	}

	var submitResp struct {
		PublishID string `json:"publish_id"`
		MsgDataID string `json:"msg_data_id"`
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/freepublish/submit", nil, map[string]string{
		"media_id": draftID,
	}, &submitResp); err != nil {
		return domain.Publication{}, err
	}

	now := d.now()
	pub := domain.Publication{
		PublicationID: submitResp.PublishID,
		DraftID:       draftID,
		AccountID:     d.cfg.AccountID,
		Platform:      Platform,
		Kind:          domain.ContentKindArticle,
		Status:        domain.PublishStatusPublishing,
		RemoteID:      submitResp.MsgDataID,
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		Cover:         req.Cover,
		Tags:          req.Tags,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras: domain.Extras{
			"wechat.publish_id":  submitResp.PublishID,
			"wechat.msg_data_id": submitResp.MsgDataID,
		},
	}
	return pub, nil
}

func (d *Driver) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"wechat.oa does not support native scheduled freepublish via API",
		domain.WithRemediation("SaveDraft now and schedule PublishContent with Society's scheduler seam."),
	)
}

func (d *Driver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	if publicationID == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "publication_id must not be empty")
	}
	var resp struct {
		PublishID     string `json:"publish_id"`
		PublishStatus int    `json:"publish_status"` // 0=success, 1=publishing, 2..6=failed
		ArticleID     string `json:"article_id"`
		ArticleDetail struct {
			Count int `json:"count"`
			Item  []struct {
				Idx        int    `json:"idx"`
				ArticleURL string `json:"article_url"`
			} `json:"item"`
		} `json:"article_detail"`
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/freepublish/get", nil, map[string]string{
		"publish_id": publicationID,
	}, &resp); err != nil {
		return domain.Publication{}, err
	}

	status := domain.PublishStatusPublishing
	var publishedAt time.Time
	switch resp.PublishStatus {
	case 0:
		status = domain.PublishStatusPublished
		publishedAt = d.now()
	case 1:
		status = domain.PublishStatusPublishing
	default:
		status = domain.PublishStatusFailed
	}

	remoteURL := ""
	if len(resp.ArticleDetail.Item) > 0 {
		remoteURL = resp.ArticleDetail.Item[0].ArticleURL
	}
	pubID := resp.PublishID
	if pubID == "" {
		pubID = publicationID
	}
	return domain.Publication{
		PublicationID: pubID,
		AccountID:     d.cfg.AccountID,
		Platform:      Platform,
		Kind:          domain.ContentKindArticle,
		Status:        status,
		RemoteID:      resp.ArticleID,
		RemoteURL:     remoteURL,
		PublishedAt:   publishedAt,
		UpdatedAt:     d.now(),
		Extras: domain.Extras{
			"wechat.article_id":     resp.ArticleID,
			"wechat.publish_status": resp.PublishStatus,
		},
	}, nil
}

func (d *Driver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	articleID := req.RemoteID
	if articleID == "" {
		articleID = req.PublicationID
	}
	if articleID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "article_id (remote_id or publication_id) must not be empty")
	}
	idx, _ := req.Extras.GetInt64("wechat.article_index")
	return d.callJSON(ctx, http.MethodPost, "/cgi-bin/freepublish/delete", nil, map[string]any{
		"article_id": articleID,
		"index":      idx,
	}, nil)
}

// -----------------------------------------------------------------------------
// EngagementPort (Comment list / reply / delete / markelect)
// -----------------------------------------------------------------------------

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	if req.ContentID == "" {
		return provider.ListCommentsResult{}, domain.WrapError(domain.ErrInvalidArgument, "content_id (msg_data_id) must not be empty")
	}
	begin := int64(0)
	if req.PageToken != "" {
		begin, _ = strconv.ParseInt(req.PageToken, 10, 64)
	}
	count := int64(req.PageSize)
	if count <= 0 || count > 50 {
		count = 20
	}
	var resp struct {
		Total   int64 `json:"total"`
		Comment []struct {
			UserCommentID int64  `json:"user_comment_id"`
			OpenID        string `json:"openid"`
			CreateTime    int64  `json:"create_time"`
			Content       string `json:"content"`
			CommentType   int    `json:"comment_type"` // 1=featured/pinned
		} `json:"comment"`
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/comment/list", nil, map[string]any{
		"msg_data_id": req.ContentID,
		"index":       0,
		"begin":       begin,
		"count":       count,
		"type":        0,
	}, &resp); err != nil {
		return provider.ListCommentsResult{}, err
	}

	out := make([]domain.Comment, 0, len(resp.Comment))
	for _, c := range resp.Comment {
		out = append(out, domain.Comment{
			CommentID: strconv.FormatInt(c.UserCommentID, 10),
			AccountID: d.cfg.AccountID,
			Platform:  Platform,
			ContentID: req.ContentID,
			AuthorID:  c.OpenID,
			Text:      c.Content,
			Pinned:    c.CommentType == 1,
			CreatedAt: time.Unix(c.CreateTime, 0).UTC(),
		})
	}
	nextToken := ""
	if begin+int64(len(out)) < resp.Total {
		nextToken = strconv.FormatInt(begin+int64(len(out)), 10)
	}
	return provider.ListCommentsResult{Comments: out, NextPageToken: nextToken}, nil
}

func (d *Driver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Comment{}, err
	}
	if req.ContentID == "" || req.Text == "" {
		return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, "content_id and text must not be empty")
	}
	var commentID int64
	if req.ParentCommentID != "" {
		parsed, err := strconv.ParseInt(req.ParentCommentID, 10, 64)
		if err != nil {
			return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid user_comment_id %q", req.ParentCommentID))
		}
		commentID = parsed
	}
	idx, _ := req.Extras.GetInt64("wechat.article_index")
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/comment/reply/add", nil, map[string]any{
		"msg_data_id":     req.ContentID,
		"index":           idx,
		"user_comment_id": commentID,
		"content":         req.Text,
	}, nil); err != nil {
		return domain.Comment{}, err
	}

	d.mu.Lock()
	d.seq++
	replyID := strconv.FormatUint(d.seq, 10)
	d.mu.Unlock()
	return domain.Comment{
		CommentID:       replyID,
		AccountID:       d.cfg.AccountID,
		Platform:        Platform,
		ContentID:       req.ContentID,
		ParentCommentID: req.ParentCommentID,
		AuthorID:        d.appID,
		Text:            req.Text,
		CreatedAt:       d.now(),
	}, nil
}

func (d *Driver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	if req.ContentID == "" || req.CommentID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "content_id and comment_id must not be empty")
	}
	commentID, err := strconv.ParseInt(req.CommentID, 10, 64)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid user_comment_id %q", req.CommentID))
	}
	idx, _ := req.Extras.GetInt64("wechat.article_index")
	apiPath := "/cgi-bin/comment/delete"
	if replyOnly, ok := req.Extras.GetBool("wechat.delete_reply_only"); ok && replyOnly {
		apiPath = "/cgi-bin/comment/reply/delete"
	}
	return d.callJSON(ctx, http.MethodPost, apiPath, nil, map[string]any{
		"msg_data_id":     req.ContentID,
		"index":           idx,
		"user_comment_id": commentID,
	}, nil)
}

func (d *Driver) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Comment{}, err
	}
	if req.ContentID == "" || req.CommentID == "" {
		return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, "content_id and comment_id must not be empty")
	}
	commentID, err := strconv.ParseInt(req.CommentID, 10, 64)
	if err != nil {
		return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid user_comment_id %q", req.CommentID))
	}
	idx, _ := req.Extras.GetInt64("wechat.article_index")
	apiPath := "/cgi-bin/comment/markelect"
	if !req.Pinned {
		apiPath = "/cgi-bin/comment/unmarkelect"
	}
	if err := d.callJSON(ctx, http.MethodPost, apiPath, nil, map[string]any{
		"msg_data_id":     req.ContentID,
		"index":           idx,
		"user_comment_id": commentID,
	}, nil); err != nil {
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

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	return false, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"wechat.oa does not support emoji reactions via API",
		domain.WithRemediation("Use PinComment to feature reader comments on WeChat articles."),
	)
}

// -----------------------------------------------------------------------------
// MediaPort (/cgi-bin/material/add_material & /cgi-bin/material/get_material)
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := req.Ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}

	var data []byte
	filename := req.Ref.Filename
	mimeType := req.Ref.MimeType
	switch req.Ref.State() {
	case domain.MediaRefStateInline:
		data = req.Ref.InlineBytes
	case domain.MediaRefStateBlob:
		if d.host.ResolveBlob == nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "host ResolveBlob unavailable")
		}
		var meta domain.BlobMeta
		var err error
		data, meta, err = d.host.ResolveBlob(ctx, req.Ref.BlobSHA256)
		if err != nil {
			return domain.MediaRef{}, domain.NormalizeError(err)
		}
		if filename == "" {
			filename = meta.Filename
		}
		if mimeType == "" {
			mimeType = meta.MimeType
		}
	case domain.MediaRefStateRemoteURL:
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.Ref.RemoteURL, nil)
		if err != nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid remote_url: %v", err))
		}
		resp, err := d.httpClient.Do(httpReq)
		if err != nil {
			return domain.MediaRef{}, wrapTransportError("fetch remote media", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return domain.MediaRef{}, mapWeChatError(resp.StatusCode, resp.Header, 0, "")
		}
		const maxRemoteBytes = 20 << 20
		data, err = io.ReadAll(io.LimitReader(resp.Body, maxRemoteBytes+1))
		if err != nil {
			return domain.MediaRef{}, wrapTransportError("read remote media", err)
		}
		if len(data) > maxRemoteBytes {
			return domain.MediaRef{}, domain.WrapError(domain.ErrPayloadTooLarge, "remote media exceeds 20 MiB WeChat OA upload limit")
		}
	}

	matType := "image"
	if req.Purpose == "thumb" {
		matType = "thumb"
	} else if strings.HasPrefix(mimeType, "video/") {
		matType = "video"
	} else if strings.HasPrefix(mimeType, "audio/") {
		matType = "voice"
	}

	q := url.Values{}
	q.Set("type", matType)
	fields := map[string]string{}
	if matType == "video" {
		descJSON, _ := json.Marshal(map[string]string{"title": filename, "introduction": filename})
		fields["description"] = string(descJSON)
	}

	var resp struct {
		MediaID string `json:"media_id"`
		URL     string `json:"url"`
	}
	if err := d.callMultipart(ctx, "/cgi-bin/material/add_material", q, fields, "media", filename, data, &resp); err != nil {
		return domain.MediaRef{}, err
	}

	sum := sha256.Sum256(data)
	extras := req.Ref.Extras.Merge(domain.Extras{"wechat.media_id": resp.MediaID})
	if resp.URL != "" {
		extras = extras.Merge(domain.Extras{"wechat.media_url": resp.URL})
	}
	return domain.MediaRef{
		BlobSHA256: hex.EncodeToString(sum[:]),
		MimeType:   mimeType,
		Filename:   filename,
		SizeBytes:  int64(len(data)),
		Extras:     extras,
	}, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireOnline(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	mediaID, _ := ref.Extras.GetString("wechat.media_id")
	if mediaID == "" {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "DownloadMedia requires extras[\"wechat.media_id\"]")
	}

	bodyBytes, _ := json.Marshal(map[string]string{"media_id": mediaID})
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := d.getAccessToken(ctx, attempt > 0)
		if err != nil {
			return nil, domain.BlobMeta{}, err
		}
		fullURL := fmt.Sprintf("%s/cgi-bin/material/get_material?access_token=%s", d.apiBaseURL, url.QueryEscape(tok))
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build get_material request: %v", err))
		}
		httpReq.Header.Set("Content-Type", "application/json")

		resp, err := d.httpClient.Do(httpReq)
		if err != nil {
			return nil, domain.BlobMeta{}, wrapTransportError("get_material", err)
		}
		if resp.StatusCode >= 400 {
			resp.Body.Close()
			return nil, domain.BlobMeta{}, mapWeChatError(resp.StatusCode, resp.Header, 0, "")
		}

		// WeChat returns JSON with errcode != 0 on error even with HTTP 200.
		ct := resp.Header.Get("Content-Type")
		if strings.Contains(strings.ToLower(ct), "application/json") || strings.Contains(strings.ToLower(ct), "text/plain") {
			raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			resp.Body.Close()
			if err != nil {
				return nil, domain.BlobMeta{}, wrapTransportError("read get_material", err)
			}
			var errBody wcErrorBody
			if json.Unmarshal(raw, &errBody) == nil && errBody.ErrCode != 0 {
				if isTokenExpiredCode(errBody.ErrCode) && attempt == 0 {
					d.invalidateToken()
					continue
				}
				return nil, domain.BlobMeta{}, mapWeChatError(resp.StatusCode, resp.Header, errBody.ErrCode, errBody.ErrMsg)
			}
			return io.NopCloser(bytes.NewReader(raw)), domain.BlobMeta{
				AccountID: d.cfg.AccountID,
				MimeType:  ct,
				Filename:  ref.Filename,
				SizeBytes: int64(len(raw)),
			}, nil
		}

		return resp.Body, domain.BlobMeta{
			AccountID: d.cfg.AccountID,
			MimeType:  ct,
			Filename:  ref.Filename,
			SizeBytes: resp.ContentLength,
		}, nil
	}
	return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrAuthRequired, "wechat access_token refresh exhausted")
}

func (d *Driver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	out := ref.Clone()
	if u, ok := out.Extras.GetString("wechat.media_url"); ok && u != "" && out.RemoteURL == "" {
		out.BlobSHA256 = ""
		out.InlineBytes = nil
		out.RemoteURL = u
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// AnalyticsPort (/datacube/getusersummary & /datacube/getarticlesummary)
// -----------------------------------------------------------------------------

func (d *Driver) dateRange(start, end time.Time) (string, string) {
	now := d.now().UTC()
	if end.IsZero() {
		end = now.AddDate(0, 0, -1)
	}
	if start.IsZero() {
		start = end
	}
	return start.UTC().Format("2006-01-02"), end.UTC().Format("2006-01-02")
}

func (d *Driver) GetAccountMetrics(ctx context.Context, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	beginDate, endDate := d.dateRange(req.StartTime, req.EndTime)
	var resp struct {
		List []struct {
			RefDate    string  `json:"ref_date"`
			UserSource int     `json:"user_source"`
			NewUser    float64 `json:"new_user"`
			CancelUser float64 `json:"cancel_user"`
		} `json:"list"`
	}
	if err := d.callJSON(ctx, http.MethodPost, "/datacube/getusersummary", nil, map[string]string{
		"begin_date": beginDate,
		"end_date":   endDate,
	}, &resp); err != nil {
		return domain.MetricSnapshot{}, err
	}

	var totalNew, totalCancel float64
	newPoints := make([]domain.MetricPoint, 0, len(resp.List))
	for _, item := range resp.List {
		totalNew += item.NewUser
		totalCancel += item.CancelUser
		ts, _ := time.Parse("2006-01-02", item.RefDate)
		newPoints = append(newPoints, domain.MetricPoint{
			Timestamp: ts.UTC(),
			Value:     item.NewUser,
			Labels:    map[string]string{"user_source": strconv.Itoa(item.UserSource)},
		})
	}
	return domain.MetricSnapshot{
		SubjectID:  d.appID,
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		CapturedAt: d.now(),
		Counters: map[string]float64{
			"new_user":    totalNew,
			"cancel_user": totalCancel,
			"net_user":    totalNew - totalCancel,
		},
		Series: []domain.MetricSeries{
			{Name: "new_user", Unit: "users", Points: newPoints},
		},
	}, nil
}

func (d *Driver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	beginDate, endDate := d.dateRange(req.StartTime, req.EndTime)
	var resp struct {
		List []struct {
			RefDate         string  `json:"ref_date"`
			MsgID           string  `json:"msgid"`
			Title           string  `json:"title"`
			IntPageReadUser float64 `json:"int_page_read_user"`
			IntPageReadCnt  float64 `json:"int_page_read_count"`
			OriPageReadUser float64 `json:"ori_page_read_user"`
			ShareUser       float64 `json:"share_user"`
			ShareCount      float64 `json:"share_count"`
			AddToFavUser    float64 `json:"add_to_fav_user"`
		} `json:"list"`
	}
	if err := d.callJSON(ctx, http.MethodPost, "/datacube/getarticlesummary", nil, map[string]string{
		"begin_date": beginDate,
		"end_date":   endDate,
	}, &resp); err != nil {
		return domain.MetricSnapshot{}, err
	}

	counters := map[string]float64{
		"int_page_read_user":  0,
		"int_page_read_count": 0,
		"ori_page_read_user":  0,
		"share_user":          0,
		"share_count":         0,
		"add_to_fav_user":     0,
	}
	for _, item := range resp.List {
		if req.ContentID != "" && item.MsgID != "" && item.MsgID != req.ContentID {
			continue
		}
		counters["int_page_read_user"] += item.IntPageReadUser
		counters["int_page_read_count"] += item.IntPageReadCnt
		counters["ori_page_read_user"] += item.OriPageReadUser
		counters["share_user"] += item.ShareUser
		counters["share_count"] += item.ShareCount
		counters["add_to_fav_user"] += item.AddToFavUser
	}
	return domain.MetricSnapshot{
		SubjectID:  req.ContentID,
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		CapturedAt: d.now(),
		Counters:   counters,
	}, nil
}

// -----------------------------------------------------------------------------
// WebhookInboundPort (SHA-1 verify + echostr handshake + XML + optional AES)
// -----------------------------------------------------------------------------

type wcXMLMessage struct {
	XMLName      xml.Name `xml:"xml"`
	ToUserName   string   `xml:"ToUserName"`
	FromUserName string   `xml:"FromUserName"`
	CreateTime   int64    `xml:"CreateTime"`
	MsgType      string   `xml:"MsgType"`
	Content      string   `xml:"Content"`
	MsgID        string   `xml:"MsgId"`
	PicURL       string   `xml:"PicUrl"`
	MediaID      string   `xml:"MediaId"`
	Event        string   `xml:"Event"`
	EventKey     string   `xml:"EventKey"`
	Encrypt      string   `xml:"Encrypt"`
}

func (d *Driver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{
		Methods:      []string{http.MethodGet, http.MethodPost},
		MaxBodyBytes: 4 << 20,
	}
}

func queryFirst(q map[string][]string, key string) string {
	if vals := q[key]; len(vals) > 0 {
		return vals[0]
	}
	return ""
}

// computeWeChatSignature computes the canonical WeChat SHA-1 signature over sorted values.
func computeWeChatSignature(parts ...string) string {
	sorted := slices.Clone(parts)
	slices.Sort(sorted)
	h := sha1.Sum([]byte(strings.Join(sorted, "")))
	return hex.EncodeToString(h[:])
}

func (d *Driver) verifyWebhookSignature(q map[string][]string, encrypt string) error {
	if d.webhookToken == "" {
		return nil
	}
	timestamp := queryFirst(q, "timestamp")
	nonce := queryFirst(q, "nonce")
	if encrypt != "" {
		msgSig := queryFirst(q, "msg_signature")
		if msgSig == "" {
			return domain.WrapError(domain.ErrPermissionDenied, "missing WeChat msg_signature for encrypted webhook")
		}
		expected := computeWeChatSignature(d.webhookToken, timestamp, nonce, encrypt)
		if subtle.ConstantTimeCompare([]byte(expected), []byte(msgSig)) != 1 {
			return domain.WrapError(domain.ErrPermissionDenied, "invalid WeChat msg_signature")
		}
		return nil
	}
	sig := queryFirst(q, "signature")
	expected := computeWeChatSignature(d.webhookToken, timestamp, nonce)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(sig)) != 1 {
		return domain.WrapError(
			domain.ErrPermissionDenied,
			"invalid WeChat webhook SHA-1 signature",
			domain.WithRemediation("Verify webhook_token matches the token configured in WeChat MP console."),
		)
	}
	return nil
}

func (d *Driver) decryptWeChatXML(encryptedB64 string) ([]byte, error) {
	if d.encodingAESKey == "" {
		return nil, domain.WrapError(domain.ErrAuthRequired, "encrypted WeChat webhook received but encoding_aes_key is not configured")
	}
	aesKey, err := base64.StdEncoding.DecodeString(d.encodingAESKey + "=")
	if err != nil || len(aesKey) != 32 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "invalid WeChat encoding_aes_key (expected 43 base64 characters)")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(encryptedB64)
	if err != nil || len(ciphertext) < aes.BlockSize || len(ciphertext)%aes.BlockSize != 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "invalid WeChat encrypted payload")
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("init AES cipher: %v", err))
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, aesKey[:aes.BlockSize]).CryptBlocks(plain, ciphertext)

	// Remove PKCS#7 padding (WeChat uses 32-byte block padding).
	pad := int(plain[len(plain)-1])
	if pad < 1 || pad > 32 || pad > len(plain) {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "invalid PKCS#7 padding in WeChat encrypted payload")
	}
	plain = plain[:len(plain)-pad]
	// Format: 16 random bytes || 4-byte big-endian msgLen || msg || appID
	if len(plain) < 20 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "decrypted WeChat payload too short")
	}
	msgLen := binary.BigEndian.Uint32(plain[16:20])
	if uint64(msgLen) > uint64(len(plain)-20) {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "invalid message length in decrypted WeChat payload")
	}
	end := 20 + int(msgLen)
	trailingAppID := string(plain[end:])
	if d.appID != "" && trailingAppID != "" && trailingAppID != d.appID {
		return nil, domain.WrapError(domain.ErrPermissionDenied, "WeChat encrypted webhook app_id mismatch")
	}
	return plain[20:end], nil
}

func (d *Driver) HandleWebhook(ctx context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	switch req.Method {
	case http.MethodGet:
		if err := d.verifyWebhookSignature(req.Query, ""); err != nil {
			return provider.WebhookResponse{}, err
		}
		echostr := queryFirst(req.Query, "echostr")
		return provider.WebhookResponse{
			StatusCode:  http.StatusOK,
			ContentType: "text/plain; charset=utf-8",
			Body:        []byte(echostr),
		}, nil

	case http.MethodPost:
		var msg wcXMLMessage
		if err := xml.Unmarshal(req.Body, &msg); err != nil {
			return provider.WebhookResponse{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid WeChat webhook XML: %v", err))
		}
		if err := d.verifyWebhookSignature(req.Query, msg.Encrypt); err != nil {
			return provider.WebhookResponse{}, err
		}
		if msg.Encrypt != "" {
			decrypted, err := d.decryptWeChatXML(msg.Encrypt)
			if err != nil {
				return provider.WebhookResponse{}, err
			}
			var inner wcXMLMessage
			if err := xml.Unmarshal(decrypted, &inner); err != nil {
				return provider.WebhookResponse{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid decrypted WeChat XML: %v", err))
			}
			msg = inner
		}

		d.emitWebhookXML(msg)
		return provider.WebhookResponse{
			StatusCode:  http.StatusOK,
			ContentType: "text/plain; charset=utf-8",
			Body:        []byte("success"),
		}, nil

	default:
		return provider.WebhookResponse{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported webhook method %q", req.Method))
	}
}

func (d *Driver) emitWebhookXML(x wcXMLMessage) {
	ts := d.now()
	if x.CreateTime > 0 {
		ts = time.Unix(x.CreateTime, 0).UTC()
	}
	extras := domain.Extras{
		"wechat.to_user":  x.ToUserName,
		"wechat.msg_type": x.MsgType,
	}

	if strings.EqualFold(x.MsgType, "event") {
		extras["wechat.event"] = x.Event
		if x.EventKey != "" {
			extras["wechat.event_key"] = x.EventKey
		}
		payload, _ := json.Marshal(x)
		topic := "event.system"
		if strings.EqualFold(x.Event, "PUBLISHJOBFINISH") {
			topic = "event.publication"
		}
		d.emitEvent(domain.EventEnvelope{
			Topic:       topic,
			TargetID:    x.FromUserName,
			Timestamp:   ts,
			PayloadJSON: string(payload),
			Extras:      extras,
		})
		return
	}

	kind := domain.MessageKindText
	var media []domain.MediaRef
	switch strings.ToLower(x.MsgType) {
	case "image":
		kind = domain.MessageKindImage
		media = append(media, domain.MediaRef{
			RemoteURL: x.PicURL,
			MimeType:  "image/jpeg",
			Extras:    domain.Extras{"wechat.media_id": x.MediaID},
		})
	case "voice":
		kind = domain.MessageKindAudio
		media = append(media, domain.MediaRef{
			MimeType: "audio/amr",
			Extras:   domain.Extras{"wechat.media_id": x.MediaID},
		})
	case "video", "shortvideo":
		kind = domain.MessageKindVideo
		media = append(media, domain.MediaRef{
			MimeType: "video/mp4",
			Extras:   domain.Extras{"wechat.media_id": x.MediaID},
		})
	case "location":
		kind = domain.MessageKindLocation
	case "link":
		kind = domain.MessageKindLink
	}

	msgID := x.MsgID
	if msgID == "" {
		msgID = fmt.Sprintf("wc-in-%d", x.CreateTime)
	}
	m := domain.Message{
		MessageID:  msgID,
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		TargetID:   x.FromUserName,
		TargetKind: domain.TargetKindUser,
		SenderID:   x.FromUserName,
		Kind:       kind,
		Text:       x.Content,
		Media:      media,
		IsOutgoing: false,
		Timestamp:  ts,
		Extras:     extras,
	}
	d.emitEvent(domain.EventEnvelope{
		Topic:     "event.inbound.message",
		TargetID:  x.FromUserName,
		Timestamp: ts,
		Message:   &m,
		Extras:    extras,
	})
}
