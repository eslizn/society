package mock

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 5. PublishingPort
// -----------------------------------------------------------------------------

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Publication{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Publication{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Publication{}, err
	}

	now := d.now()
	kind := req.Kind
	if kind == domain.ContentKindUnspecified {
		kind = domain.ContentKindPost
	}
	pubID := d.nextID("pub")
	remoteID := "mock-" + pubID
	pub := clonePub(domain.Publication{
		PublicationID: pubID,
		DraftID:       req.DraftID,
		AccountID:     d.cfg.AccountID,
		Platform:      d.desc.Platform,
		Kind:          kind,
		Status:        domain.PublishStatusPublished,
		RemoteID:      remoteID,
		RemoteURL:     fmt.Sprintf("https://mock.society.local/posts/%s", remoteID),
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		Cover:         req.Cover,
		Tags:          req.Tags,
		PublishedAt:   now,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        req.Extras,
	})
	d.publications[pubID] = pub
	return clonePub(pub), nil
}

func (d *Driver) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.ContentDraft{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.ContentDraft{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.ContentDraft{}, err
	}

	now := d.now()
	draftID := req.DraftID
	createdAt := now
	if draftID == "" {
		draftID = d.nextID("draft")
	} else if existing, ok := d.drafts[draftID]; ok {
		createdAt = existing.CreatedAt
	}
	kind := req.Kind
	if kind == domain.ContentKindUnspecified {
		kind = domain.ContentKindPost
	}

	draft := cloneDraftVal(domain.ContentDraft{
		DraftID:    draftID,
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		Kind:       kind,
		Title:      req.Title,
		Body:       req.Body,
		Media:      req.Media,
		Cover:      req.Cover,
		Tags:       req.Tags,
		Visibility: req.Visibility,
		Location:   req.Location,
		CreatedAt:  createdAt,
		UpdatedAt:  now,
		Extras:     req.Extras,
	})
	d.drafts[draftID] = draft
	return cloneDraftVal(draft), nil
}

func (d *Driver) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Publication{}, ctx.Err()
	}
	if req.ScheduledAt.IsZero() {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "scheduled_at must not be zero")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Publication{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Publication{}, err
	}

	now := d.now()
	kind := req.Kind
	if kind == domain.ContentKindUnspecified {
		kind = domain.ContentKindPost
	}
	pubID := d.nextID("pub")
	pub := clonePub(domain.Publication{
		PublicationID: pubID,
		DraftID:       req.DraftID,
		AccountID:     d.cfg.AccountID,
		Platform:      d.desc.Platform,
		Kind:          kind,
		Status:        domain.PublishStatusScheduled,
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		Cover:         req.Cover,
		Tags:          req.Tags,
		ScheduledAt:   req.ScheduledAt,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        req.Extras,
	})
	d.publications[pubID] = pub
	return clonePub(pub), nil
}

func (d *Driver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Publication{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Publication{}, err
	}
	pub, ok := d.publications[publicationID]
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("publication %q not found", publicationID))
	}
	return clonePub(pub), nil
}

func (d *Driver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if req.PublicationID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "publication_id must not be empty")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return err
	}
	pub, ok := d.publications[req.PublicationID]
	if !ok {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("publication %q not found", req.PublicationID))
	}
	pub.Status = domain.PublishStatusDeleted
	pub.UpdatedAt = d.now()
	d.publications[req.PublicationID] = pub
	return nil
}

// -----------------------------------------------------------------------------
// 6. EngagementPort
// -----------------------------------------------------------------------------

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListCommentsResult{}, ctx.Err()
	}
	if req.ContentID == "" {
		return provider.ListCommentsResult{}, domain.WrapError(domain.ErrInvalidArgument, "content_id must not be empty")
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListCommentsResult{}, err
	}

	var out []domain.Comment
	for _, c := range d.comments {
		if c.ContentID != req.ContentID {
			continue
		}
		if req.ParentCommentID != "" && c.ParentCommentID != req.ParentCommentID {
			continue
		}
		out = append(out, cloneCmt(c))
	}
	slices.SortFunc(out, func(a, b domain.Comment) int {
		if cmp := a.CreatedAt.Compare(b.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.CommentID, b.CommentID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	return provider.ListCommentsResult{Comments: page, NextPageToken: next}, nil
}

func (d *Driver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Comment{}, ctx.Err()
	}
	if req.ContentID == "" || req.Text == "" {
		return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, "content_id and text must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Comment{}, err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Comment{}, err
	}
	if req.ParentCommentID != "" {
		parent, ok := d.comments[req.ParentCommentID]
		if !ok {
			return domain.Comment{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("parent comment %q not found", req.ParentCommentID))
		}
		parent.ReplyCount++
		d.comments[req.ParentCommentID] = parent
	}

	c := cloneCmt(domain.Comment{
		CommentID:       d.nextID("cmt"),
		AccountID:       d.cfg.AccountID,
		Platform:        d.desc.Platform,
		ContentID:       req.ContentID,
		ParentCommentID: req.ParentCommentID,
		AuthorID:        d.cfg.AccountID,
		AuthorName:      d.cfg.DisplayName,
		Text:            req.Text,
		Media:           req.Media,
		CreatedAt:       d.now(),
		Extras:          req.Extras,
	})
	d.comments[c.CommentID] = c
	return cloneCmt(c), nil
}

func (d *Driver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if req.CommentID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "comment_id must not be empty")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return err
	}
	if _, ok := d.comments[req.CommentID]; !ok {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("comment %q not found", req.CommentID))
	}
	delete(d.comments, req.CommentID)
	return nil
}

func (d *Driver) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Comment{}, ctx.Err()
	}
	if req.CommentID == "" {
		return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, "comment_id must not be empty")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Comment{}, err
	}
	c, ok := d.comments[req.CommentID]
	if !ok {
		return domain.Comment{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("comment %q not found", req.CommentID))
	}
	c.Pinned = req.Pinned
	d.comments[req.CommentID] = c
	return cloneCmt(c), nil
}

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if ctx != nil && ctx.Err() != nil {
		return false, ctx.Err()
	}
	if req.SubjectID == "" || req.Reaction == "" {
		return false, domain.WrapError(domain.ErrInvalidArgument, "subject_id and reaction must not be empty")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return false, err
	}
	kind := req.SubjectKind
	if kind == "" {
		kind = "message"
	}
	key := reactionKey{subjectKind: kind, subjectID: req.SubjectID, reaction: req.Reaction}
	prev := d.reactions[key]
	if req.Active {
		d.reactions[key] = true
	} else {
		delete(d.reactions, key)
	}
	if kind == "comment" && prev != req.Active {
		if c, ok := d.comments[req.SubjectID]; ok {
			if req.Active {
				c.LikeCount++
			} else if c.LikeCount > 0 {
				c.LikeCount--
			}
			d.comments[req.SubjectID] = c
		}
	}
	return req.Active, nil
}
