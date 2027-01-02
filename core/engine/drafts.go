package engine

import (
	"context"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

const (
	defaultMaxScheduleAttempts = 5
	defaultScheduleLeaseTTL    = 2 * time.Minute
	defaultScheduleBaseBackoff = 5 * time.Second
)

// SaveDraftRequest saves a local draft (default) or explicitly syncs a remote draft
// via RemoteDraftPort when Mode is DraftModeRemote. Setting ScheduledAt queues
// the draft for bounded execution by the Engine DraftScheduleRunner.
type SaveDraftRequest struct {
	DraftID     string             `json:"draft_id,omitempty"`
	Mode        domain.DraftMode   `json:"mode,omitempty"`
	Destination domain.SubjectRef  `json:"destination,omitempty"`
	ReplyTo     *domain.SubjectRef `json:"reply_to,omitempty"`
	Kind        domain.ContentKind `json:"kind"`
	Title       string             `json:"title,omitempty"`
	Body        string             `json:"body,omitempty"`
	Media       []domain.MediaRef  `json:"media,omitempty"`
	Cover       *domain.MediaRef   `json:"cover,omitempty"`
	Tags        []string           `json:"tags,omitempty"`
	Visibility  string             `json:"visibility,omitempty"`
	Location    string             `json:"location,omitempty"`
	ScheduledAt time.Time          `json:"scheduled_at,omitempty"`
	MaxAttempts int                `json:"max_attempts,omitempty"`
	Extras      domain.Extras      `json:"extras,omitempty"`
}

// SaveDraft creates or updates a draft (local by default; remote only when Mode == DraftModeRemote).
func (e *Engine) SaveDraft(ctx context.Context, accountID string, req SaveDraftRequest) (domain.ContentDraft, error) {
	if req.Mode == domain.DraftModeUnspecified {
		req.Mode = domain.DraftModeLocal
	}
	if !req.Mode.Valid() {
		return domain.ContentDraft{}, domain.WrapError(domain.ErrInvalidArgument, "invalid draft mode")
	}
	if req.Kind == domain.ContentKindUnspecified {
		req.Kind = domain.ContentKindPost
	}
	if !req.Kind.Valid() {
		return domain.ContentDraft{}, domain.WrapError(domain.ErrInvalidArgument, "invalid content kind")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.ContentDraft{}, err
	}
	for _, m := range req.Media {
		if err := m.Validate(); err != nil {
			return domain.ContentDraft{}, err
		}
	}
	if req.Cover != nil {
		if err := req.Cover.Validate(); err != nil {
			return domain.ContentDraft{}, err
		}
	}
	acc, err := e.store.GetAccount(ctx, accountID)
	if err != nil {
		return domain.ContentDraft{}, domain.NormalizeError(err)
	}
	if !acc.WriteEnabled {
		return domain.ContentDraft{}, domain.WrapError(domain.ErrWriteDisabled, "write operations are disabled for this account")
	}
	now := e.Now()
	draftID := req.DraftID
	if draftID == "" {
		draftID = e.nextID("draft")
	}
	maxAttempts := req.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxScheduleAttempts
	}
	state := domain.DraftStateDraft
	nextAttempt := time.Time{}
	if !req.ScheduledAt.IsZero() {
		state = domain.DraftStateScheduled
		nextAttempt = req.ScheduledAt
	}
	draft := domain.ContentDraft{
		Subject:       domain.DraftSubject(draftID),
		DraftID:       draftID,
		AccountID:     accountID,
		Platform:      acc.Platform,
		Mode:          req.Mode,
		State:         state,
		Destination:   req.Destination,
		ReplyTo:       req.ReplyTo,
		Kind:          req.Kind,
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		Cover:         req.Cover,
		Tags:          req.Tags,
		Visibility:    req.Visibility,
		Location:      req.Location,
		ScheduledAt:   req.ScheduledAt,
		MaxAttempts:   maxAttempts,
		NextAttemptAt: nextAttempt,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        req.Extras.Clone(),
	}

	if req.Mode == domain.DraftModeRemote {
		purpose := "draft"
		if req.Kind == domain.ContentKindVideo || req.Kind == domain.ContentKindShortVideo || (len(req.Media) == 1 && isVideoMediaRef(req.Media[0])) {
			purpose = "video"
		}
		remote, err := executeWrite(ctx, e, accountID, provider.SaveRemoteDraftRequest{
			DraftID:     draftID,
			Destination: req.Destination,
			Kind:        req.Kind,
			Title:       req.Title,
			Body:        req.Body,
			Media:       cloneMediaSlice(req.Media),
			Cover:       cloneMediaPtr(req.Cover),
			Tags:        req.Tags,
			Visibility:  req.Visibility,
			Location:    req.Location,
			Extras:      req.Extras.Clone(),
		}, writeSpec[provider.RemoteDraftPort, provider.SaveRemoteDraftRequest, domain.ContentDraft]{
			command:    "SaveRemoteDraft",
			portName:   "RemoteDraftPort",
			cap:        capability.PublishRemoteDraft,
			extraScope: "draft",
			purpose:    purpose,
			getExtras:  func(r *provider.SaveRemoteDraftRequest) *domain.Extras { return &r.Extras },
			getMedia:   func(r *provider.SaveRemoteDraftRequest) []*domain.MediaRef { return mediaPtrs(r.Media, nil) },
			getCover:   func(r *provider.SaveRemoteDraftRequest) *domain.MediaRef { return r.Cover },
			call: func(c context.Context, p provider.RemoteDraftPort, r provider.SaveRemoteDraftRequest) (domain.ContentDraft, error) {
				return p.SaveRemoteDraft(c, r)
			},
		})
		if err != nil {
			return domain.ContentDraft{}, err
		}
		if remote.RemoteDraftID != "" {
			draft.RemoteDraftID = remote.RemoteDraftID
		} else {
			draft.RemoteDraftID = remote.DraftID
		}
	}

	if err := e.store.SaveDraft(ctx, draft); err != nil {
		return domain.ContentDraft{}, domain.NormalizeError(err)
	}
	return draft.Clone(), nil
}

// GetDraft loads a persisted draft by ID.
func (e *Engine) GetDraft(ctx context.Context, accountID, draftID string) (domain.ContentDraft, error) {
	return checked(e.store.GetDraft(ctx, accountID, draftID))
}

// ListDrafts returns all persisted drafts for accountID.
func (e *Engine) ListDrafts(ctx context.Context, accountID string) ([]domain.ContentDraft, error) {
	return checked(e.store.ListDrafts(ctx, accountID))
}

// DeleteDraft cancels/deletes a draft locally and remotely if RemoteDraftID is set.
func (e *Engine) DeleteDraft(ctx context.Context, accountID, draftID string) error {
	draft, err := e.store.GetDraft(ctx, accountID, draftID)
	if err != nil {
		return domain.NormalizeError(err)
	}
	if draft.Mode == domain.DraftModeRemote && draft.RemoteDraftID != "" {
		_, _ = executeWrite(ctx, e, accountID, provider.DeleteRemoteDraftRequest{
			RemoteDraftID: draft.RemoteDraftID,
		}, writeSpec[provider.RemoteDraftPort, provider.DeleteRemoteDraftRequest, struct{}]{
			command:    "DeleteRemoteDraft",
			portName:   "RemoteDraftPort",
			cap:        capability.PublishRemoteDraft,
			extraScope: "draft",
			call: func(c context.Context, p provider.RemoteDraftPort, r provider.DeleteRemoteDraftRequest) (struct{}, error) {
				return struct{}{}, p.DeleteRemoteDraft(c, r)
			},
		})
	}
	return domain.NormalizeError(e.store.DeleteDraft(ctx, accountID, draftID))
}

// RunDueSchedules atomically claims and executes due local scheduled drafts for
// accountID using bounded exponential backoff and terminal failure events.
func (e *Engine) RunDueSchedules(ctx context.Context, accountID string) (int, error) {
	now := e.Now()
	claimed, err := e.store.ClaimDueScheduledDrafts(ctx, accountID, now, defaultScheduleLeaseTTL, 10)
	if err != nil {
		return 0, domain.NormalizeError(err)
	}
	published := 0
	for _, d := range claimed {
		d.AttemptCount++
		pub, pubErr := e.PublishContent(ctx, d.AccountID, provider.PublishContentRequest{
			DraftID:     d.DraftID,
			Destination: d.Destination,
			ReplyTo:     d.ReplyTo,
			Kind:        d.Kind,
			Title:       d.Title,
			Body:        d.Body,
			Media:       d.Media,
			Cover:       d.Cover,
			Tags:        d.Tags,
			Visibility:  d.Visibility,
			Location:    d.Location,
			Extras:      d.Extras,
		})
		finishNow := e.Now()
		d.LeaseUntil = time.Time{}
		d.UpdatedAt = finishNow
		if pubErr == nil {
			d.State = domain.DraftStatePublished
			d.PublicationID = pub.PublicationID
			d.LastError = ""
			_ = e.store.SaveDraft(ctx, d)
			subj := domain.DraftSubject(d.DraftID)
			_, _ = e.IngestEvent(ctx, domain.EventEnvelope{
				Topic:       TopicMutation.Name(),
				AccountID:   d.AccountID,
				Platform:    d.Platform,
				Subject:     &subj,
				Publication: &pub,
				Mutation:    &domain.MutationEvent{Subject: subj, Kind: "draft_published"},
			})
			published++
			continue
		}

		maxAttempts := d.MaxAttempts
		if maxAttempts <= 0 {
			maxAttempts = defaultMaxScheduleAttempts
		}
		d.LastError = domain.NormalizeError(pubErr).Error()
		if domain.IsRetryable(pubErr) && d.AttemptCount < maxAttempts {
			delay := defaultScheduleBaseBackoff << min(d.AttemptCount-1, 6)
			if ra := domain.RetryAfterOf(pubErr); ra > delay {
				delay = ra
			}
			d.State = domain.DraftStateScheduled
			d.NextAttemptAt = finishNow.Add(delay)
			_ = e.store.SaveDraft(ctx, d)
			continue
		}

		// Permanent rejection or exhausted retry budget -> terminal failed state.
		d.State = domain.DraftStateFailed
		_ = e.store.SaveDraft(ctx, d)
		subj := domain.DraftSubject(d.DraftID)
		_, _ = e.IngestEvent(ctx, domain.EventEnvelope{
			Topic:     TopicScheduleFailed.Name(),
			AccountID: d.AccountID,
			Platform:  d.Platform,
			Subject:   &subj,
			Mutation:  &domain.MutationEvent{Subject: subj, Kind: "schedule_failed", Error: d.LastError},
		})
	}
	return published, nil
}
