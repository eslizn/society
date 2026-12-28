package societytest

import (
	"context"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 5. PublishingSuite
// -----------------------------------------------------------------------------

func RunPublishingSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx := context.Background()
	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.PublishingPort](drv)
	if !ok {
		t.Fatalf("driver does not implement PublishingPort")
	}
	rep := drv.ResolveCapabilities(ctx)

	var draftID string
	if rep.Has(capability.PublishDraft) {
		draft, err := port.SaveDraft(ctx, provider.SaveDraftRequest{
			Kind:  domain.ContentKindPost,
			Title: "TCK Draft",
			Body:  "Draft body",
		})
		if err != nil {
			t.Fatalf("SaveDraft: %v", err)
		}
		if draft.DraftID == "" {
			t.Fatalf("SaveDraft returned empty DraftID")
		}
		draftID = draft.DraftID
	}

	var pubID string
	if rep.Has(capability.PublishText) {
		pub, err := port.PublishContent(ctx, provider.PublishContentRequest{
			DraftID: draftID,
			Kind:    domain.ContentKindPost,
			Title:   "TCK Post",
			Body:    "Hello published world",
		})
		if err != nil {
			t.Fatalf("PublishContent: %v", err)
		}
		if pub.PublicationID == "" || !pub.Status.Valid() {
			t.Fatalf("PublishContent invalid result: %+v", pub)
		}
		pubID = pub.PublicationID

		status, err := port.GetPublishStatus(ctx, pubID)
		if err != nil {
			t.Fatalf("GetPublishStatus: %v", err)
		}
		if status.PublicationID != pubID {
			t.Fatalf("GetPublishStatus returned %q, want %q", status.PublicationID, pubID)
		}
	}

	if rep.Has(capability.PublishSchedule) {
		sched, err := port.SchedulePublish(ctx, provider.SchedulePublishRequest{
			Kind:        domain.ContentKindPost,
			Title:       "TCK Scheduled",
			Body:        "Later",
			ScheduledAt: opts.Now().Add(time.Hour),
		})
		if err != nil {
			t.Fatalf("SchedulePublish: %v", err)
		}
		if sched.PublicationID == "" || sched.Status != domain.PublishStatusScheduled {
			t.Fatalf("SchedulePublish invalid result: %+v", sched)
		}
	}

	if rep.Has(capability.PublishDelete) && pubID != "" {
		if err := port.DeletePublication(ctx, provider.DeletePublicationRequest{PublicationID: pubID}); err != nil {
			t.Fatalf("DeletePublication: %v", err)
		}
	}
}

// -----------------------------------------------------------------------------
// 6. EngagementSuite
// -----------------------------------------------------------------------------

func RunEngagementSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx := context.Background()
	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.EngagementPort](drv)
	if !ok {
		t.Fatalf("driver does not implement EngagementPort")
	}
	rep := drv.ResolveCapabilities(ctx)

	contentID := opts.ContentID
	if contentID == "" {
		if pubPort, hasPub := provider.As[provider.PublishingPort](drv); hasPub && rep.Has(capability.PublishText) {
			if pub, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{
				Kind: domain.ContentKindPost,
				Body: "engagement target",
			}); err == nil {
				contentID = pub.PublicationID
			}
		}
	}
	if contentID == "" {
		contentID = "content-tck-1"
	}

	var commentID string
	if rep.Has(capability.EngageCommentsReply) {
		c, err := port.ReplyComment(ctx, provider.ReplyCommentRequest{
			ContentID: contentID,
			Text:      "TCK comment",
		})
		if err != nil {
			t.Fatalf("ReplyComment: %v", err)
		}
		if c.CommentID == "" || c.ContentID != contentID {
			t.Fatalf("ReplyComment invalid result: %+v", c)
		}
		commentID = c.CommentID
	}

	if rep.Has(capability.EngageCommentsRead) {
		res, err := port.ListComments(ctx, provider.ListCommentsRequest{
			ContentID: contentID,
			PageSize:  20,
		})
		if err != nil {
			t.Fatalf("ListComments: %v", err)
		}
		if commentID != "" && len(res.Comments) == 0 {
			t.Fatalf("ListComments expected at least 1 comment after ReplyComment")
		}
	}

	if rep.Has(capability.EngageCommentsPin) && commentID != "" {
		c, err := port.PinComment(ctx, provider.PinCommentRequest{
			ContentID: contentID,
			CommentID: commentID,
			Pinned:    true,
		})
		if err != nil || !c.Pinned {
			t.Fatalf("PinComment(true) = %+v, %v", c, err)
		}
	}

	if rep.Has(capability.EngageReaction) {
		subject := commentID
		kind := "comment"
		if subject == "" {
			subject = contentID
			kind = "content"
		}
		active, err := port.SetReaction(ctx, provider.SetReactionRequest{
			SubjectID:   subject,
			SubjectKind: kind,
			Reaction:    "like",
			Active:      true,
		})
		if err != nil || !active {
			t.Fatalf("SetReaction(true) = %v, %v", active, err)
		}
		active, err = port.SetReaction(ctx, provider.SetReactionRequest{
			SubjectID:   subject,
			SubjectKind: kind,
			Reaction:    "like",
			Active:      false,
		})
		if err != nil || active {
			t.Fatalf("SetReaction(false) = %v, %v", active, err)
		}
	}

	if rep.Has(capability.EngageCommentsDelete) && commentID != "" {
		if err := port.DeleteComment(ctx, provider.DeleteCommentRequest{
			ContentID: contentID,
			CommentID: commentID,
		}); err != nil {
			t.Fatalf("DeleteComment: %v", err)
		}
	}
}
