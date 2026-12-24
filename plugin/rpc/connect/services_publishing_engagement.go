package connectrpc

import (
	"context"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
)

var (
	_ societyv1.PublishingServiceServer = (*handlers)(nil)
	_ societyv1.EngagementServiceServer = (*handlers)(nil)
)

// -----------------------------------------------------------------------------
// PublishingService
// -----------------------------------------------------------------------------

func (h *handlers) PublishContent(ctx context.Context, req *societyv1.PublishContentRequest) (*societyv1.PublishContentResponse, error) {
	var cover *domain.MediaRef
	if req.Cover != nil {
		c := protoToMediaRef(req.Cover)
		cover = &c
	}
	pub, err := h.eng.PublishContent(ctx, req.AccountId, provider.PublishContentRequest{
		IdempotencyKey: req.IdempotencyKey,
		DraftID:        req.DraftId,
		Kind:           protoToContentKind(req.Kind),
		Title:          req.Title,
		Body:           req.Body,
		Media:          protoToMediaRefs(req.Media),
		Cover:          cover,
		Tags:           req.Tags,
		Visibility:     req.Visibility,
		Location:       req.Location,
		Extras:         structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.PublishContentResponse{
		Publication: publicationToProto(pub),
	}, nil
}

func (h *handlers) SaveDraft(ctx context.Context, req *societyv1.SaveDraftRequest) (*societyv1.SaveDraftResponse, error) {
	var cover *domain.MediaRef
	if req.Cover != nil {
		c := protoToMediaRef(req.Cover)
		cover = &c
	}
	draft, err := h.eng.SaveDraft(ctx, req.AccountId, provider.SaveDraftRequest{
		DraftID:    req.DraftId,
		Kind:       protoToContentKind(req.Kind),
		Title:      req.Title,
		Body:       req.Body,
		Media:      protoToMediaRefs(req.Media),
		Cover:      cover,
		Tags:       req.Tags,
		Visibility: req.Visibility,
		Location:   req.Location,
		Extras:     structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.SaveDraftResponse{
		Draft: contentDraftToProto(draft),
	}, nil
}

func (h *handlers) SchedulePublish(ctx context.Context, req *societyv1.SchedulePublishRequest) (*societyv1.SchedulePublishResponse, error) {
	var cover *domain.MediaRef
	if req.Cover != nil {
		c := protoToMediaRef(req.Cover)
		cover = &c
	}
	pub, err := h.eng.SchedulePublish(ctx, req.AccountId, provider.SchedulePublishRequest{
		IdempotencyKey: req.IdempotencyKey,
		DraftID:        req.DraftId,
		Kind:           protoToContentKind(req.Kind),
		Title:          req.Title,
		Body:           req.Body,
		Media:          protoToMediaRefs(req.Media),
		Cover:          cover,
		Tags:           req.Tags,
		Visibility:     req.Visibility,
		Location:       req.Location,
		ScheduledAt:    protoToTime(req.ScheduledAt),
		Extras:         structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.SchedulePublishResponse{
		Publication: publicationToProto(pub),
	}, nil
}

func (h *handlers) GetPublishStatus(ctx context.Context, req *societyv1.GetPublishStatusRequest) (*societyv1.GetPublishStatusResponse, error) {
	pub, err := h.eng.GetPublishStatus(ctx, req.AccountId, req.PublicationId)
	if err != nil {
		return nil, err
	}
	return &societyv1.GetPublishStatusResponse{
		Publication: publicationToProto(pub),
	}, nil
}

func (h *handlers) DeletePublication(ctx context.Context, req *societyv1.DeletePublicationRequest) (*societyv1.DeletePublicationResponse, error) {
	if err := h.eng.DeletePublication(ctx, req.AccountId, provider.DeletePublicationRequest{
		PublicationID: req.PublicationId,
		RemoteID:      req.RemoteId,
	}); err != nil {
		return nil, err
	}
	return &societyv1.DeletePublicationResponse{Deleted: true}, nil
}

// -----------------------------------------------------------------------------
// EngagementService
// -----------------------------------------------------------------------------

func (h *handlers) ListComments(ctx context.Context, req *societyv1.ListCommentsRequest) (*societyv1.ListCommentsResponse, error) {
	res, err := h.eng.ListComments(ctx, req.AccountId, provider.ListCommentsRequest{
		ContentID:       req.ContentId,
		ParentCommentID: req.ParentCommentId,
		SortBy:          req.SortBy,
		PageSize:        req.PageSize,
		PageToken:       req.PageToken,
	})
	if err != nil {
		return nil, err
	}
	out := make([]*societyv1.Comment, len(res.Comments))
	for i, c := range res.Comments {
		out[i] = commentToProto(c)
	}
	return &societyv1.ListCommentsResponse{
		Comments:      out,
		NextPageToken: res.NextPageToken,
	}, nil
}

func (h *handlers) ReplyComment(ctx context.Context, req *societyv1.ReplyCommentRequest) (*societyv1.ReplyCommentResponse, error) {
	c, err := h.eng.ReplyComment(ctx, req.AccountId, provider.ReplyCommentRequest{
		IdempotencyKey:  req.IdempotencyKey,
		ContentID:       req.ContentId,
		ParentCommentID: req.ParentCommentId,
		Text:            req.Text,
		Media:           protoToMediaRefs(req.Media),
		Extras:          structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.ReplyCommentResponse{
		Comment: commentToProto(c),
	}, nil
}

func (h *handlers) DeleteComment(ctx context.Context, req *societyv1.DeleteCommentRequest) (*societyv1.DeleteCommentResponse, error) {
	if err := h.eng.DeleteComment(ctx, req.AccountId, provider.DeleteCommentRequest{
		ContentID: req.ContentId,
		CommentID: req.CommentId,
	}); err != nil {
		return nil, err
	}
	return &societyv1.DeleteCommentResponse{Deleted: true}, nil
}

func (h *handlers) PinComment(ctx context.Context, req *societyv1.PinCommentRequest) (*societyv1.PinCommentResponse, error) {
	c, err := h.eng.PinComment(ctx, req.AccountId, provider.PinCommentRequest{
		ContentID: req.ContentId,
		CommentID: req.CommentId,
		Pinned:    req.Pinned,
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.PinCommentResponse{
		Comment: commentToProto(c),
	}, nil
}

func (h *handlers) SetReaction(ctx context.Context, req *societyv1.SetReactionRequest) (*societyv1.SetReactionResponse, error) {
	active, err := h.eng.SetReaction(ctx, req.AccountId, provider.SetReactionRequest{
		TargetID:    req.TargetId,
		SubjectID:   req.SubjectId,
		SubjectKind: req.SubjectKind,
		Reaction:    req.Reaction,
		Active:      req.Active,
		Extras:      structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.SetReactionResponse{Active: active}, nil
}

func (h *handlers) GetAccountMetrics(ctx context.Context, req *societyv1.GetAccountMetricsRequest) (*societyv1.GetAccountMetricsResponse, error) {
	snap, err := h.eng.GetAccountMetrics(ctx, req.AccountId, provider.GetAccountMetricsRequest{
		StartTime:   protoToTime(req.StartTime),
		EndTime:     protoToTime(req.EndTime),
		MetricNames: req.MetricNames,
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.GetAccountMetricsResponse{
		Snapshot: metricSnapshotToProto(snap),
	}, nil
}

func (h *handlers) GetContentMetrics(ctx context.Context, req *societyv1.GetContentMetricsRequest) (*societyv1.GetContentMetricsResponse, error) {
	snap, err := h.eng.GetContentMetrics(ctx, req.AccountId, provider.GetContentMetricsRequest{
		ContentID:   req.ContentId,
		StartTime:   protoToTime(req.StartTime),
		EndTime:     protoToTime(req.EndTime),
		MetricNames: req.MetricNames,
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.GetContentMetricsResponse{
		Snapshot: metricSnapshotToProto(snap),
	}, nil
}
