package wechatoa

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 1. EntityPort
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
	Subscribe  int32   `json:"subscribe"`
	OpenID     string  `json:"openid"`
	Nickname   string  `json:"nickname"`
	HeadImgURL string  `json:"headimgurl"`
	Remark     string  `json:"remark"`
	TagIDList  []int64 `json:"tagid_list"`
}

func (d *Driver) GetEntity(ctx context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind != domain.SubjectUser {
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Subject.Kind))
	}
	if req.Subject.ID == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "openid must not be empty")
	}
	q := url.Values{"openid": {req.Subject.ID}, "lang": {"zh_CN"}}
	var info wcUserInfoResp
	if err := d.callJSON(ctx, http.MethodGet, "/cgi-bin/user/info", q, nil, &info); err != nil {
		return domain.Entity{}, err
	}
	tags := make([]string, len(info.TagIDList))
	for i, id := range info.TagIDList {
		tags[i] = strconv.FormatInt(id, 10)
	}
	id := info.OpenID
	if id == "" {
		id = req.Subject.ID
	}
	ent := domain.Entity{
		Subject:   domain.UserSubject(id),
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Name:      info.Nickname,
		Alias:     info.Remark,
		AvatarURL: info.HeadImgURL,
		Tags:      tags,
		Relation:  &domain.RelationFacet{IsFollower: info.Subscribe == 1},
		UpdatedAt: d.Now(),
	}
	d.mu.Lock()
	d.subscribers[id] = ent
	d.mu.Unlock()
	return ent, nil
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	if req.Kind != domain.SubjectUser && req.Kind != domain.SubjectUnspecified {
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Kind))
	}
	q := url.Values{}
	if req.PageToken != "" {
		q.Set("next_openid", req.PageToken)
	}
	var resp wcUserListResp
	if err := d.callJSON(ctx, http.MethodGet, "/cgi-bin/user/get", q, nil, &resp); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	filter := strings.ToLower(strings.TrimSpace(req.Query))
	entities := make([]domain.Entity, 0, len(resp.Data.OpenID))
	for _, oid := range resp.Data.OpenID {
		if filter != "" && !strings.Contains(strings.ToLower(oid), filter) {
			continue
		}
		entities = append(entities, domain.Entity{
			Subject:   domain.UserSubject(oid),
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Name:      oid,
			Relation:  &domain.RelationFacet{IsFollower: true},
		})
	}
	if req.PageSize > 0 && int32(len(entities)) > req.PageSize {
		entities = entities[:req.PageSize]
	}
	return provider.ListEntitiesResult{Entities: entities, NextPageToken: resp.NextOpenID}, nil
}

func (d *Driver) UpdateEntity(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind != domain.SubjectUser || req.Alias == nil {
		return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "UpdateEntity requires a user subject and alias")
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/user/info/updateremark", nil, map[string]string{
		"openid": req.Subject.ID,
		"remark": *req.Alias,
	}, nil); err != nil {
		return domain.Entity{}, err
	}
	d.mu.Lock()
	ent := d.subscribers[req.Subject.ID]
	ent.Subject = domain.UserSubject(req.Subject.ID)
	ent.AccountID = d.Config().AccountID
	ent.Platform = Platform
	ent.Alias = *req.Alias
	ent.UpdatedAt = d.Now()
	d.subscribers[req.Subject.ID] = ent
	d.mu.Unlock()
	return ent, nil
}

func (d *Driver) SyncEntities(ctx context.Context, _ provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	var resp wcUserListResp
	if err := d.callJSON(ctx, http.MethodGet, "/cgi-bin/user/get", nil, nil, &resp); err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	now := d.Now()
	d.mu.Lock()
	for _, oid := range resp.Data.OpenID {
		if _, exists := d.subscribers[oid]; !exists {
			d.subscribers[oid] = domain.Entity{
				Subject:   domain.UserSubject(oid),
				AccountID: d.Config().AccountID,
				Platform:  Platform,
				Name:      oid,
				Relation:  &domain.RelationFacet{IsFollower: true},
				UpdatedAt: now,
			}
		}
	}
	d.mu.Unlock()
	return provider.SyncEntitiesResult{
		Counts:   map[domain.SubjectKind]int32{domain.SubjectUser: int32(len(resp.Data.OpenID))},
		SyncedAt: now,
	}, nil
}

// -----------------------------------------------------------------------------
// 2. MessagingPort (Customer Service API)
// -----------------------------------------------------------------------------

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	if req.Target.ID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target id (openid) must not be empty")
	}
	payload := map[string]any{"touser": req.Target.ID}
	mediaID := ""
	if len(req.Media) > 0 {
		mediaID = req.Media[0].ProviderMediaID
		if mediaID == "" {
			mediaID, _ = req.Media[0].Extras.GetString("wechat.media_id")
		}
	}
	if mediaID == "" {
		mediaID, _ = req.Extras.GetString("wechat.media_id")
	}
	if mediaID == "" && len(req.Media) > 0 && (req.Kind == domain.MessageKindImage || req.Kind == domain.MessageKindAudio || req.Kind == domain.MessageKindVideo) {
		uploaded, err := d.UploadMedia(ctx, provider.UploadMediaRequest{Ref: req.Media[0], Purpose: "message"})
		if err != nil {
			return domain.Message{}, err
		}
		mediaID = uploaded.ProviderMediaID
	}

	kind := req.Kind
	switch kind {
	case domain.MessageKindImage:
		if mediaID == "" {
			return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "wechat image message requires media_id")
		}
		payload["msgtype"] = "image"
		payload["image"] = map[string]string{"media_id": mediaID}
	case domain.MessageKindAudio:
		if mediaID == "" {
			return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "wechat voice message requires media_id")
		}
		payload["msgtype"] = "voice"
		payload["voice"] = map[string]string{"media_id": mediaID}
	case domain.MessageKindVideo:
		if mediaID == "" {
			return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "wechat video message requires media_id")
		}
		thumbID, _ := req.Extras.GetString("wechat.thumb_media_id")
		payload["msgtype"] = "video"
		payload["video"] = map[string]string{"media_id": mediaID, "thumb_media_id": thumbID, "description": req.Text}
	default:
		if req.Text == "" {
			return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "text must not be empty")
		}
		payload["msgtype"] = "text"
		payload["text"] = map[string]string{"content": req.Text}
		kind = domain.MessageKindText
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/message/custom/send", nil, payload, nil); err != nil {
		return domain.Message{}, err
	}
	msgID := d.nextID("wc-msg")
	return domain.Message{
		Subject:          domain.MessageSubject(req.Target.ID, msgID),
		MessageID:        msgID,
		AccountID:        d.Config().AccountID,
		Platform:         Platform,
		Target:           req.Target,
		SenderID:         d.appID,
		Kind:             kind,
		Text:             req.Text,
		Media:            req.Media,
		ReplyToMessageID: req.ReplyToMessageID,
		IsOutgoing:       true,
		Timestamp:        d.Now(),
	}, nil
}

// -----------------------------------------------------------------------------
// 3. ContentPort & 4. RemoteDraftPort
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
		thumbID = cover.ProviderMediaID
		if thumbID == "" {
			thumbID, _ = cover.Extras.GetString("wechat.media_id")
		}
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

func (d *Driver) SaveRemoteDraft(ctx context.Context, req provider.SaveRemoteDraftRequest) (domain.ContentDraft, error) {
	if err := d.requireOnline(); err != nil {
		return domain.ContentDraft{}, err
	}
	if req.Title == "" || req.Body == "" {
		return domain.ContentDraft{}, domain.WrapError(domain.ErrInvalidArgument, "wechat draft requires non-empty title and HTML body")
	}
	var resp struct {
		MediaID string `json:"media_id"`
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/draft/add", nil, map[string]any{
		"articles": []wcDraftArticle{buildDraftArticle(req.Title, req.Body, req.Cover, req.Extras)},
	}, &resp); err != nil {
		return domain.ContentDraft{}, err
	}
	now := d.Now()
	draft := domain.ContentDraft{
		Subject:       domain.DraftSubject(resp.MediaID),
		DraftID:       resp.MediaID,
		RemoteDraftID: resp.MediaID,
		Mode:          domain.DraftModeRemote,
		State:         domain.DraftStateDraft,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          domain.ContentKindArticle,
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		Cover:         req.Cover,
		Tags:          req.Tags,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        req.Extras.Merge(domain.Extras{"wechat.draft_media_id": resp.MediaID}),
	}
	d.mu.Lock()
	d.drafts[draft.DraftID] = draft
	d.mu.Unlock()
	return draft, nil
}

func (d *Driver) DeleteRemoteDraft(ctx context.Context, req provider.DeleteRemoteDraftRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	if req.RemoteDraftID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "remote_draft_id is required")
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/draft/delete", nil, map[string]string{
		"media_id": req.RemoteDraftID,
	}, nil); err != nil {
		return err
	}
	d.mu.Lock()
	delete(d.drafts, req.RemoteDraftID)
	d.mu.Unlock()
	return nil
}

func (d *Driver) GetContent(ctx context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	if req.Subject.ID == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "publish_id must not be empty")
	}
	var resp struct {
		PublishID     string `json:"publish_id"`
		PublishStatus int    `json:"publish_status"`
		ArticleID     string `json:"article_id"`
		ArticleDetail struct {
			Item []struct {
				ArticleURL string `json:"article_url"`
			} `json:"item"`
		} `json:"article_detail"`
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/freepublish/get", nil, map[string]string{"publish_id": req.Subject.ID}, &resp); err != nil {
		return domain.Publication{}, err
	}
	status := domain.PublishStatusPublishing
	var publishedAt time.Time
	switch resp.PublishStatus {
	case 0:
		status = domain.PublishStatusPublished
		publishedAt = d.Now()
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
		pubID = req.Subject.ID
	}
	return domain.Publication{
		Subject:       domain.PublicationSubject(pubID, ""),
		PublicationID: pubID,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          domain.ContentKindArticle,
		Status:        status,
		RemoteID:      resp.ArticleID,
		RemoteURL:     remoteURL,
		PublishedAt:   publishedAt,
		UpdatedAt:     d.Now(),
		Extras:        domain.Extras{"wechat.article_id": resp.ArticleID, "wechat.publish_status": resp.PublishStatus},
	}, nil
}

func (d *Driver) ListContent(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListContentResult{}, err
	}
	offset := int64(0)
	if req.PageToken != "" {
		offset, _ = strconv.ParseInt(req.PageToken, 10, 64)
	}
	count := int64(req.PageSize)
	if count <= 0 || count > 20 {
		count = 20
	}
	var resp struct {
		TotalCount int64 `json:"total_count"`
		ItemCount  int64 `json:"item_count"`
		Item       []struct {
			ArticleID  string `json:"article_id"`
			UpdateTime int64  `json:"update_time"`
			Content    struct {
				NewsItem []struct {
					Title      string `json:"title"`
					Author     string `json:"author"`
					Digest     string `json:"digest"`
					Content    string `json:"content"`
					URL        string `json:"url"`
					ThumbURL   string `json:"thumb_url"`
					IsDeleted  bool   `json:"is_deleted"`
					SourceURL  string `json:"content_source_url"`
					ThumbMedia string `json:"thumb_media_id"`
				} `json:"news_item"`
			} `json:"content"`
		} `json:"item"`
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/freepublish/batchget", nil, map[string]any{
		"offset": offset, "count": count, "no_content": 0,
	}, &resp); err != nil {
		return provider.ListContentResult{}, err
	}
	out := make([]domain.Publication, 0, len(resp.Item))
	for _, it := range resp.Item {
		title, body, remoteURL, author, digest := "", "", "", "", ""
		var pubTime time.Time
		if it.UpdateTime > 0 {
			pubTime = time.Unix(it.UpdateTime, 0).UTC()
		}
		if len(it.Content.NewsItem) > 0 {
			n := it.Content.NewsItem[0]
			if n.IsDeleted {
				continue
			}
			title = n.Title
			body = n.Content
			remoteURL = n.URL
			author = n.Author
			digest = n.Digest
		}
		out = append(out, domain.Publication{
			Subject:       domain.PublicationSubject(it.ArticleID, ""),
			PublicationID: it.ArticleID,
			AccountID:     d.Config().AccountID,
			Platform:      Platform,
			Kind:          domain.ContentKindArticle,
			Status:        domain.PublishStatusPublished,
			RemoteID:      it.ArticleID,
			RemoteURL:     remoteURL,
			Title:         title,
			Body:          body,
			PublishedAt:   pubTime,
			UpdatedAt:     pubTime,
			Extras:        domain.Extras{"wechat.article_id": it.ArticleID, "wechat.author": author, "wechat.digest": digest},
		})
	}
	next := ""
	if offset+resp.ItemCount < resp.TotalCount && resp.ItemCount > 0 {
		next = strconv.FormatInt(offset+resp.ItemCount, 10)
	}
	return provider.ListContentResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	draftID := req.DraftID
	if draftID == "" {
		draft, err := d.SaveRemoteDraft(ctx, provider.SaveRemoteDraftRequest{
			Kind: req.Kind, Title: req.Title, Body: req.Body, Media: req.Media, Cover: req.Cover, Tags: req.Tags, Extras: req.Extras,
		})
		if err != nil {
			return domain.Publication{}, err
		}
		draftID = draft.RemoteDraftID
	}
	var submitResp struct {
		PublishID string `json:"publish_id"`
		MsgDataID string `json:"msg_data_id"`
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/freepublish/submit", nil, map[string]string{"media_id": draftID}, &submitResp); err != nil {
		return domain.Publication{}, err
	}
	now := d.Now()
	return domain.Publication{
		Subject:       domain.PublicationSubject(submitResp.PublishID, ""),
		PublicationID: submitResp.PublishID,
		DraftID:       draftID,
		AccountID:     d.Config().AccountID,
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
		Extras:        domain.Extras{"wechat.publish_id": submitResp.PublishID, "wechat.msg_data_id": submitResp.MsgDataID},
	}, nil
}

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	if req.Target.ID == "" {
		return provider.ListCommentsResult{}, domain.WrapError(domain.ErrInvalidArgument, "target id (msg_data_id) must not be empty")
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
			CommentType   int    `json:"comment_type"`
		} `json:"comment"`
	}
	idx, _ := req.Extras.GetInt64("wechat.article_index")
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/comment/list", nil, map[string]any{
		"msg_data_id": req.Target.ID, "index": idx, "begin": begin, "count": count, "type": 0,
	}, &resp); err != nil {
		return provider.ListCommentsResult{}, err
	}
	out := make([]domain.Comment, len(resp.Comment))
	for i, c := range resp.Comment {
		cid := strconv.FormatInt(c.UserCommentID, 10)
		out[i] = domain.Comment{
			Subject:   domain.CommentSubject(req.Target.ID, cid),
			CommentID: cid,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Target:    req.Target,
			AuthorID:  c.OpenID,
			Text:      c.Content,
			Pinned:    c.CommentType == 1,
			CreatedAt: time.Unix(c.CreateTime, 0).UTC(),
		}
	}
	next := ""
	if begin+int64(len(out)) < resp.Total {
		next = strconv.FormatInt(begin+int64(len(out)), 10)
	}
	return provider.ListCommentsResult{Comments: out, NextPageToken: next}, nil
}

func (d *Driver) PostComment(ctx context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Comment{}, err
	}
	if req.Target.ID == "" || req.Text == "" {
		return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, "target id and text must not be empty")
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
		"msg_data_id": req.Target.ID, "index": idx, "user_comment_id": commentID, "content": req.Text,
	}, nil); err != nil {
		return domain.Comment{}, err
	}
	replyID := d.nextID("wc-cmt")
	return domain.Comment{
		Subject:         domain.CommentSubject(req.Target.ID, replyID),
		CommentID:       replyID,
		AccountID:       d.Config().AccountID,
		Platform:        Platform,
		Target:          req.Target,
		ParentCommentID: req.ParentCommentID,
		AuthorID:        d.appID,
		Text:            req.Text,
		CreatedAt:       d.Now(),
	}, nil
}

// -----------------------------------------------------------------------------
// 5. InteractionPort
// -----------------------------------------------------------------------------

func (d *Driver) SetPinned(ctx context.Context, req provider.SetPinnedRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	if req.Subject.Kind != domain.SubjectComment {
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "wechat.oa only supports pinning comments (markelect)")
	}
	commentID, err := strconv.ParseInt(req.Subject.ID, 10, 64)
	if err != nil {
		return false, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid user_comment_id %q", req.Subject.ID))
	}
	idx, _ := req.Extras.GetInt64("wechat.article_index")
	apiPath := "/cgi-bin/comment/markelect"
	if !req.Pinned {
		apiPath = "/cgi-bin/comment/unmarkelect"
	}
	if err := d.callJSON(ctx, http.MethodPost, apiPath, nil, map[string]any{
		"msg_data_id": req.Subject.ContainerID, "index": idx, "user_comment_id": commentID,
	}, nil); err != nil {
		return false, err
	}
	return req.Pinned, nil
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	idx, _ := req.Extras.GetInt64("wechat.article_index")
	switch req.Subject.Kind {
	case domain.SubjectPublication:
		return d.callJSON(ctx, http.MethodPost, "/cgi-bin/freepublish/delete", nil, map[string]any{
			"article_id": req.Subject.ID, "index": idx,
		}, nil)
	case domain.SubjectComment:
		commentID, err := strconv.ParseInt(req.Subject.ID, 10, 64)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid user_comment_id %q", req.Subject.ID))
		}
		apiPath := "/cgi-bin/comment/delete"
		if replyOnly, ok := req.Extras.GetBool("wechat.delete_reply_only"); ok && replyOnly {
			apiPath = "/cgi-bin/comment/reply/delete"
		}
		return d.callJSON(ctx, http.MethodPost, apiPath, nil, map[string]any{
			"msg_data_id": req.Subject.ContainerID, "index": idx, "user_comment_id": commentID,
		}, nil)
	default:
		return domain.WrapError(domain.ErrUnsupportedCapability, "unsupported delete kind: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 6. TaxonomyPort (Subscriber Tags)
// -----------------------------------------------------------------------------

func (d *Driver) ListTags(ctx context.Context, scope domain.TagScope) ([]domain.Tag, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	if scope != domain.TagScopeSubscriber && scope != domain.TagScopeUnspecified {
		return nil, domain.WrapError(domain.ErrUnsupportedCapability, "wechat.oa only supports subscriber tags")
	}
	var resp struct {
		Tags []struct {
			ID    int64  `json:"id"`
			Name  string `json:"name"`
			Count int64  `json:"count"`
		} `json:"tags"`
	}
	if err := d.callJSON(ctx, http.MethodGet, "/cgi-bin/tags/get", nil, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]domain.Tag, len(resp.Tags))
	for i, tg := range resp.Tags {
		out[i] = domain.Tag{Scope: domain.TagScopeSubscriber, TagID: strconv.FormatInt(tg.ID, 10), Name: tg.Name, Count: tg.Count}
	}
	return out, nil
}

func (d *Driver) CreateTag(ctx context.Context, req provider.CreateTagRequest) (domain.Tag, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Tag{}, err
	}
	var resp struct {
		Tag struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"tag"`
	}
	if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/tags/create", nil, map[string]any{"tag": map[string]string{"name": req.Name}}, &resp); err != nil {
		return domain.Tag{}, err
	}
	return domain.Tag{Scope: domain.TagScopeSubscriber, TagID: strconv.FormatInt(resp.Tag.ID, 10), Name: resp.Tag.Name}, nil
}

func (d *Driver) DeleteTag(ctx context.Context, req provider.DeleteTagRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	id, err := strconv.ParseInt(strings.TrimSpace(req.TagID), 10, 64)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, "invalid numeric subscriber tag id")
	}
	return d.callJSON(ctx, http.MethodPost, "/cgi-bin/tags/delete", nil, map[string]any{"tag": map[string]int64{"id": id}}, nil)
}

func (d *Driver) AssignTags(ctx context.Context, req provider.AssignTagsRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	for _, raw := range req.TagIDs {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, "invalid numeric subscriber tag id")
		}
		if err := d.callJSON(ctx, http.MethodPost, "/cgi-bin/tags/members/batchtagging", nil, map[string]any{
			"openid_list": []string{req.Subject.ID},
			"tagid":       id,
		}, nil); err != nil {
			return err
		}
	}
	return nil
}

// -----------------------------------------------------------------------------
// 7. MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	const maxBytes = 20 << 20
	var (
		data     []byte
		filename string
		mimeType string
		err      error
	)
	if req.Reader != nil {
		data, err = providerkit.ReadBounded(req.Reader, maxBytes)
		filename = req.Meta.Filename
		mimeType = req.Meta.MimeType
	} else {
		if err := req.Ref.Validate(); err != nil {
			return domain.MediaRef{}, err
		}
		filename = req.Ref.Filename
		mimeType = req.Ref.MimeType
		switch req.Ref.State() {
		case domain.MediaRefStateInline:
			data = req.Ref.InlineBytes
		case domain.MediaRefStateBlob:
			if d.Host().OpenMedia == nil {
				return domain.MediaRef{}, domain.WrapError(domain.ErrAccountNotReady, "media blob opener is not configured")
			}
			rc, meta, oErr := d.Host().OpenMedia(ctx, req.Ref)
			if oErr != nil {
				return domain.MediaRef{}, oErr
			}
			defer func() { _ = rc.Close() }()
			data, err = providerkit.ReadBounded(rc, maxBytes)
			if filename == "" {
				filename = meta.Filename
			}
			if mimeType == "" {
				mimeType = meta.MimeType
			}
		case domain.MediaRefStateRemoteURL:
			var meta domain.BlobMeta
			data, meta, err = providerkit.FetchSafeURL(ctx, d.safeMediaClient(), req.Ref.RemoteURL, maxBytes)
			if mimeType == "" {
				mimeType = meta.MimeType
			}
		}
	}
	if err != nil {
		return domain.MediaRef{}, err
	}
	matType := "image"
	if req.Purpose == "thumb" {
		matType = "thumb"
	} else if strings.HasPrefix(mimeType, "video/") {
		matType = "video"
	} else if strings.HasPrefix(mimeType, "audio/") {
		matType = "voice"
	}
	fields := map[string]string{}
	if matType == "video" {
		descJSON, _ := json.Marshal(map[string]string{"title": filename, "introduction": filename})
		fields["description"] = string(descJSON)
	}
	var resp struct {
		MediaID string `json:"media_id"`
		URL     string `json:"url"`
	}
	if err := d.callMultipart(ctx, "/cgi-bin/material/add_material", url.Values{"type": {matType}}, fields, "media", filename, data, &resp); err != nil {
		return domain.MediaRef{}, err
	}
	extras := req.Ref.Extras.Merge(domain.Extras{"wechat.media_id": resp.MediaID})
	if resp.URL != "" {
		extras = extras.Merge(domain.Extras{"wechat.media_url": resp.URL})
	}
	return domain.MediaRef{
		ProviderMediaID: resp.MediaID,
		MimeType:        mimeType,
		Filename:        filename,
		SizeBytes:       int64(len(data)),
		Extras:          extras,
	}, nil
}

func (d *Driver) downloadTempMedia(ctx context.Context, tok, mediaID, filename, mimeType string, maxBytes int64) (io.ReadCloser, domain.BlobMeta, error) {
	u := fmt.Sprintf("%s/cgi-bin/media/get?access_token=%s&media_id=%s",
		d.apiBaseURL, url.QueryEscape(tok), url.QueryEscape(mediaID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
	}
	resp, err := d.httpClient.Do(httpReq)
	if err != nil {
		return nil, domain.BlobMeta{}, providerkit.MapTransportError(err)
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, domain.BlobMeta{}, mapWeChatError(resp.StatusCode, resp.Header, 0, "")
	}
	ct := resp.Header.Get("Content-Type")
	if strings.Contains(strings.ToLower(ct), "application/json") || strings.Contains(strings.ToLower(ct), "text/plain") {
		raw, err := providerkit.ReadBounded(resp.Body, 4<<20)
		_ = resp.Body.Close()
		if err != nil {
			return nil, domain.BlobMeta{}, err
		}
		var errBody wcErrorBody
		if json.Unmarshal(raw, &errBody) == nil && errBody.ErrCode != 0 {
			return nil, domain.BlobMeta{}, mapWeChatError(resp.StatusCode, resp.Header, errBody.ErrCode, errBody.ErrMsg)
		}
		var urlBody struct {
			VideoURL string `json:"video_url"`
			DownURL  string `json:"down_url"`
		}
		if json.Unmarshal(raw, &urlBody) == nil {
			target := strings.TrimSpace(urlBody.VideoURL)
			if target == "" {
				target = strings.TrimSpace(urlBody.DownURL)
			}
			if target != "" {
				data, meta, fErr := providerkit.FetchSafeURL(ctx, d.safeMediaClient(), target, maxBytes)
				if fErr != nil {
					return nil, domain.BlobMeta{}, fErr
				}
				if meta.AccountID == "" {
					meta.AccountID = d.Config().AccountID
				}
				if meta.Filename == "" {
					meta.Filename = filename
				}
				if meta.MimeType == "" {
					meta.MimeType = mimeType
				}
				return io.NopCloser(bytes.NewReader(data)), meta, nil
			}
		}
		return io.NopCloser(bytes.NewReader(raw)), domain.BlobMeta{AccountID: d.Config().AccountID, MimeType: ct, Filename: filename, SizeBytes: int64(len(raw))}, nil
	}
	return resp.Body, domain.BlobMeta{AccountID: d.Config().AccountID, MimeType: ct, Filename: filename, SizeBytes: resp.ContentLength}, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireOnline(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	const maxBytes = 20 << 20
	mediaID := ref.ProviderMediaID
	if mediaID == "" {
		mediaID, _ = ref.Extras.GetString("wechat.media_id")
	}
	if mediaID == "" {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "DownloadMedia requires ProviderMediaID or wechat.media_id")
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
			return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := d.httpClient.Do(httpReq)
		if err != nil {
			return nil, domain.BlobMeta{}, providerkit.MapTransportError(err)
		}
		if resp.StatusCode >= 400 {
			_ = resp.Body.Close()
			return nil, domain.BlobMeta{}, mapWeChatError(resp.StatusCode, resp.Header, 0, "")
		}
		ct := resp.Header.Get("Content-Type")
		if strings.Contains(strings.ToLower(ct), "application/json") || strings.Contains(strings.ToLower(ct), "text/plain") {
			raw, err := providerkit.ReadBounded(resp.Body, 4<<20)
			_ = resp.Body.Close()
			if err != nil {
				return nil, domain.BlobMeta{}, err
			}
			var errBody wcErrorBody
			if json.Unmarshal(raw, &errBody) == nil && errBody.ErrCode != 0 {
				if isTokenExpiredCode(errBody.ErrCode) && attempt == 0 {
					d.invalidateToken()
					continue
				}
				switch errBody.ErrCode {
				case 40007, 40004, 44001, 46001:
					rc, meta, fbErr := d.downloadTempMedia(ctx, tok, mediaID, ref.Filename, ref.MimeType, maxBytes)
					if fbErr == nil {
						return rc, meta, nil
					}
					if errors.Is(fbErr, context.Canceled) || errors.Is(fbErr, context.DeadlineExceeded) {
						return nil, domain.BlobMeta{}, fbErr
					}
				}
				return nil, domain.BlobMeta{}, mapWeChatError(resp.StatusCode, resp.Header, errBody.ErrCode, errBody.ErrMsg)
			}
			var matURL struct {
				DownURL string `json:"down_url"`
			}
			if json.Unmarshal(raw, &matURL) == nil && strings.TrimSpace(matURL.DownURL) != "" {
				data, meta, fErr := providerkit.FetchSafeURL(ctx, d.safeMediaClient(), matURL.DownURL, maxBytes)
				if fErr != nil {
					return nil, domain.BlobMeta{}, fErr
				}
				if meta.AccountID == "" {
					meta.AccountID = d.Config().AccountID
				}
				if meta.Filename == "" {
					meta.Filename = ref.Filename
				}
				if meta.MimeType == "" {
					meta.MimeType = ref.MimeType
				}
				return io.NopCloser(bytes.NewReader(data)), meta, nil
			}
			return io.NopCloser(bytes.NewReader(raw)), domain.BlobMeta{AccountID: d.Config().AccountID, MimeType: ct, Filename: ref.Filename, SizeBytes: int64(len(raw))}, nil
		}
		return resp.Body, domain.BlobMeta{AccountID: d.Config().AccountID, MimeType: ct, Filename: ref.Filename, SizeBytes: resp.ContentLength}, nil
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
		out.ProviderMediaID = ""
		out.RemoteURL = u
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 8. InsightPort
// -----------------------------------------------------------------------------

func (d *Driver) dateRange(start, end time.Time) (string, string) {
	now := d.Now()
	if end.IsZero() {
		if !start.IsZero() {
			end = start
		} else {
			end = now.AddDate(0, 0, -1)
		}
	}
	if start.IsZero() {
		start = end
	}
	return start.UTC().Format("2006-01-02"), end.UTC().Format("2006-01-02")
}

func (d *Driver) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	beginDate, endDate := d.dateRange(req.Since, req.Until)
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		var resp struct {
			List []struct {
				RefDate    string  `json:"ref_date"`
				UserSource int     `json:"user_source"`
				NewUser    float64 `json:"new_user"`
				CancelUser float64 `json:"cancel_user"`
			} `json:"list"`
		}
		if err := d.callJSON(ctx, http.MethodPost, "/datacube/getusersummary", nil, map[string]string{"begin_date": beginDate, "end_date": endDate}, &resp); err != nil {
			return domain.MetricSnapshot{}, err
		}
		var totalNew, totalCancel float64
		points := make([]domain.MetricPoint, 0, len(resp.List))
		for _, item := range resp.List {
			totalNew += item.NewUser
			totalCancel += item.CancelUser
			ts, _ := time.Parse("2006-01-02", item.RefDate)
			points = append(points, domain.MetricPoint{Timestamp: ts.UTC(), Value: item.NewUser, Labels: map[string]string{"user_source": strconv.Itoa(item.UserSource)}})
		}
		return domain.MetricSnapshot{
			Subject:    domain.SelfSubject(),
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			CapturedAt: d.Now(),
			Counters:   map[string]float64{"new_user": totalNew, "cancel_user": totalCancel, "net_user": totalNew - totalCancel},
			Series:     []domain.MetricSeries{{Name: "new_user", Unit: "users", Points: points}},
		}, nil
	case domain.SubjectPublication:
		var resp struct {
			List []struct {
				MsgID           string  `json:"msgid"`
				IntPageReadUser float64 `json:"int_page_read_user"`
				IntPageReadCnt  float64 `json:"int_page_read_count"`
				OriPageReadUser float64 `json:"ori_page_read_user"`
				ShareUser       float64 `json:"share_user"`
				ShareCount      float64 `json:"share_count"`
				AddToFavUser    float64 `json:"add_to_fav_user"`
			} `json:"list"`
		}
		if err := d.callJSON(ctx, http.MethodPost, "/datacube/getarticlesummary", nil, map[string]string{"begin_date": endDate, "end_date": endDate}, &resp); err != nil {
			return domain.MetricSnapshot{}, err
		}
		counters := map[string]float64{"int_page_read_user": 0, "int_page_read_count": 0, "ori_page_read_user": 0, "share_user": 0, "share_count": 0, "add_to_fav_user": 0}
		for _, item := range resp.List {
			if req.Subject.ID != "" && item.MsgID != "" && item.MsgID != req.Subject.ID {
				continue
			}
			counters["int_page_read_user"] += item.IntPageReadUser
			counters["int_page_read_count"] += item.IntPageReadCnt
			counters["ori_page_read_user"] += item.OriPageReadUser
			counters["share_user"] += item.ShareUser
			counters["share_count"] += item.ShareCount
			counters["add_to_fav_user"] += item.AddToFavUser
		}
		return domain.MetricSnapshot{Subject: req.Subject, AccountID: d.Config().AccountID, Platform: Platform, CapturedAt: d.Now(), Counters: counters}, nil
	default:
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported metrics subject: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 9. WebhookInboundPort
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
	return provider.WebhookSpec{Methods: []string{http.MethodGet, http.MethodPost}, MaxBodyBytes: 4 << 20}
}

func queryFirst(q map[string][]string, key string) string {
	if vals := q[key]; len(vals) > 0 {
		return vals[0]
	}
	return ""
}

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
	ts, nonce := queryFirst(q, "timestamp"), queryFirst(q, "nonce")
	if encrypt != "" {
		msgSig := queryFirst(q, "msg_signature")
		if msgSig == "" || subtle.ConstantTimeCompare([]byte(computeWeChatSignature(d.webhookToken, ts, nonce, encrypt)), []byte(msgSig)) != 1 {
			return domain.WrapError(domain.ErrPermissionDenied, "invalid WeChat msg_signature")
		}
		return nil
	}
	if subtle.ConstantTimeCompare([]byte(computeWeChatSignature(d.webhookToken, ts, nonce)), []byte(queryFirst(q, "signature"))) != 1 {
		return domain.WrapError(domain.ErrPermissionDenied, "invalid WeChat webhook SHA-1 signature")
	}
	return nil
}

func (d *Driver) decryptWeChatXML(encryptedB64 string) ([]byte, error) {
	if d.encodingAESKey == "" {
		return nil, domain.WrapError(domain.ErrAuthRequired, "encoding_aes_key is not configured")
	}
	aesKey, err := base64.StdEncoding.DecodeString(d.encodingAESKey + "=")
	if err != nil || len(aesKey) != 32 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "invalid WeChat encoding_aes_key")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(encryptedB64)
	if err != nil || len(ciphertext) < aes.BlockSize || len(ciphertext)%aes.BlockSize != 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "invalid WeChat encrypted payload")
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, err.Error())
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, aesKey[:aes.BlockSize]).CryptBlocks(plain, ciphertext)
	pad := int(plain[len(plain)-1])
	if pad < 1 || pad > 32 || pad > len(plain) {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "invalid PKCS#7 padding")
	}
	plain = plain[:len(plain)-pad]
	if len(plain) < 20 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "decrypted payload too short")
	}
	msgLen := binary.BigEndian.Uint32(plain[16:20])
	if uint64(msgLen) > uint64(len(plain)-20) {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "invalid message length")
	}
	end := 20 + int(msgLen)
	if trailing := string(plain[end:]); d.appID != "" && trailing != "" && trailing != d.appID {
		return nil, domain.WrapError(domain.ErrPermissionDenied, "WeChat app_id mismatch")
	}
	return plain[20:end], nil
}

func (d *Driver) HandleWebhook(_ context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	switch req.Method {
	case http.MethodGet:
		if err := d.verifyWebhookSignature(req.Query, ""); err != nil {
			return provider.WebhookResponse{}, err
		}
		return provider.WebhookResponse{StatusCode: http.StatusOK, ContentType: "text/plain; charset=utf-8", Body: []byte(queryFirst(req.Query, "echostr"))}, nil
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
				return provider.WebhookResponse{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
			}
			msg = inner
		}
		d.emitWebhookXML(msg)
		return provider.WebhookResponse{StatusCode: http.StatusOK, ContentType: "text/plain; charset=utf-8", Body: []byte("success")}, nil
	default:
		return provider.WebhookResponse{}, domain.WrapError(domain.ErrInvalidArgument, "unsupported webhook method: "+req.Method)
	}
}

func (d *Driver) emitWebhookXML(x wcXMLMessage) {
	ts := d.Now()
	if x.CreateTime > 0 {
		ts = time.Unix(x.CreateTime, 0).UTC()
	}
	subj := domain.UserSubject(x.FromUserName)
	extras := domain.Extras{"wechat.to_user": x.ToUserName, "wechat.msg_type": x.MsgType}
	if strings.EqualFold(x.MsgType, "event") {
		extras["wechat.event"] = x.Event
		payload, _ := json.Marshal(x)
		topic := domain.EventTopicSystem
		if strings.EqualFold(x.Event, "PUBLISHJOBFINISH") {
			topic = domain.EventTopicPublication
		}
		d.Emit(domain.EventEnvelope{EventID: d.nextID("wc-evt"), Topic: topic, Subject: &subj, Timestamp: ts, PayloadJSON: string(payload), Extras: extras})
		return
	}
	kind := domain.MessageKindText
	var media []domain.MediaRef
	switch strings.ToLower(x.MsgType) {
	case "image":
		kind = domain.MessageKindImage
		media = append(media, domain.MediaRef{ProviderMediaID: x.MediaID, MimeType: "image/jpeg", Extras: domain.Extras{"wechat.media_id": x.MediaID}})
	case "voice":
		kind = domain.MessageKindAudio
		media = append(media, domain.MediaRef{ProviderMediaID: x.MediaID, MimeType: "audio/amr", Extras: domain.Extras{"wechat.media_id": x.MediaID}})
	case "video", "shortvideo":
		kind = domain.MessageKindVideo
		media = append(media, domain.MediaRef{ProviderMediaID: x.MediaID, MimeType: "video/mp4", Extras: domain.Extras{"wechat.media_id": x.MediaID}})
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
		Subject: domain.MessageSubject(x.FromUserName, msgID), MessageID: msgID, AccountID: d.Config().AccountID,
		Platform: Platform, Target: subj, SenderID: x.FromUserName, Kind: kind, Text: x.Content, Media: media, Timestamp: ts, Extras: extras,
	}
	d.Emit(domain.EventEnvelope{EventID: d.nextID("wc-evt"), Topic: domain.EventTopicInboundMessage, Subject: &subj, Timestamp: ts, Message: &m, Extras: extras})
}
