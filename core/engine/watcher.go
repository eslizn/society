package engine

import (
	"context"
	"math/rand/v2"
	"slices"
	"strconv"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

const (
	defaultWatchInterval = 30 * time.Second
	maxRecentWatchIDs    = 512
	defaultSchedTick     = 10 * time.Second
	defaultWatchBackoff  = 15 * time.Second
)

// AddWatchRequest creates a persistent engine-managed monitoring rule.
// Local watches operate even when WriteEnabled=false.
type AddWatchRequest struct {
	RuleID   string            `json:"rule_id,omitempty"`
	Target   domain.SubjectRef `json:"target"`
	FeedKind string            `json:"feed_kind,omitempty"`
	Interval time.Duration     `json:"interval,omitempty"`
	Extras   domain.Extras     `json:"extras,omitempty"`
}

// AddWatch persists a WatchRule in WatchStore.
func (e *Engine) AddWatch(ctx context.Context, accountID string, req AddWatchRequest) (domain.WatchRule, error) {
	if err := req.Target.Validate(); err != nil {
		return domain.WatchRule{}, err
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.WatchRule{}, err
	}
	if _, err := e.store.GetAccount(ctx, accountID); err != nil {
		return domain.WatchRule{}, domain.NormalizeError(err)
	}
	ruleID := req.RuleID
	if ruleID == "" {
		ruleID = e.nextID("watch")
	}
	interval := req.Interval
	if interval <= 0 {
		interval = defaultWatchInterval
	}
	now := e.Now()
	rule := domain.WatchRule{
		RuleID:     ruleID,
		AccountID:  accountID,
		Target:     req.Target,
		FeedKind:   req.FeedKind,
		Interval:   interval,
		NextPollAt: now,
		CreatedAt:  now,
		UpdatedAt:  now,
		Extras:     req.Extras.Clone(),
	}
	if err := e.store.SaveWatch(ctx, rule); err != nil {
		return domain.WatchRule{}, domain.NormalizeError(err)
	}
	return rule.Clone(), nil
}

// ListWatches returns all WatchRules persisted for accountID.
func (e *Engine) ListWatches(ctx context.Context, accountID string) ([]domain.WatchRule, error) {
	return checked(e.store.ListWatches(ctx, accountID))
}

// RemoveWatch deletes a WatchRule from WatchStore.
func (e *Engine) RemoveWatch(ctx context.Context, accountID, ruleID string) error {
	return domain.NormalizeError(e.store.DeleteWatch(ctx, accountID, ruleID))
}

// PollWatchesNow executes one deterministic pinned-post-safe poll pass across
// all persisted WatchRules for accountID, returning total newly emitted events.
func (e *Engine) PollWatchesNow(ctx context.Context, accountID string) (int, error) {
	rules, err := e.store.ListWatches(ctx, accountID)
	if err != nil {
		return 0, domain.NormalizeError(err)
	}
	if len(rules) == 0 {
		return 0, nil
	}
	totalEmitted := 0
	for _, rule := range rules {
		now := e.Now()
		if !rule.BackoffUntil.IsZero() && now.Before(rule.BackoffUntil) {
			continue
		}
		emitted, pollErr := e.pollSingleWatch(ctx, accountID, rule)
		if pollErr != nil {
			continue
		}
		totalEmitted += emitted
	}
	return totalEmitted, nil
}

func (e *Engine) pollSingleWatch(ctx context.Context, accountID string, rule domain.WatchRule) (int, error) {
	feedKind := rule.FeedKind
	if feedKind == "" {
		feedKind = "posts"
	}
	res, err := executeRead(ctx, e, accountID, "ContentPort", capability.ContentRead, "publication", provider.ListContentRequest{
		Target:   rule.Target,
		FeedKind: feedKind,
		PageSize: 20,
		Extras:   rule.Extras,
	}, nil, func(r *provider.ListContentRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.ContentPort, r provider.ListContentRequest) (provider.ListContentResult, error) {
			return p.ListContent(c, r)
		},
	)
	now := e.Now()
	if err != nil {
		rule.FailureCount++
		delay := defaultWatchBackoff << min(rule.FailureCount-1, 5)
		if ra := domain.RetryAfterOf(err); ra > delay {
			delay = ra
		}
		rule.BackoffUntil = now.Add(delay)
		rule.NextPollAt = rule.BackoffUntil
		rule.LastError = domain.NormalizeError(err).Error()
		rule.UpdatedAt = now
		_ = e.store.SaveWatch(ctx, rule)
		return 0, err
	}

	rule.FailureCount = 0
	rule.BackoffUntil = time.Time{}
	rule.LastError = ""
	interval := rule.Interval
	if interval <= 0 {
		interval = defaultWatchInterval
	}
	rule.NextPollAt = now.Add(jitterDuration(interval))

	recentSet := make(map[string]struct{}, len(rule.RecentIDs))
	for _, id := range rule.RecentIDs {
		recentSet[id] = struct{}{}
	}

	if !rule.BaselineSeeded {
		// Seed baseline across the entire page without emitting historical bursts.
		for _, it := range res.Items {
			id := itemID(it)
			if id == "" {
				continue
			}
			if _, seen := recentSet[id]; !seen {
				recentSet[id] = struct{}{}
				rule.RecentIDs = append(rule.RecentIDs, id)
			}
			if n, ok := parseNumericID(id); ok && n > rule.MaxNumericID {
				rule.MaxNumericID = n
			}
			if it.PublishedAt.After(rule.HighWaterTime) {
				rule.HighWaterTime = it.PublishedAt
			}
		}
		rule.RecentIDs = trimRecent(rule.RecentIDs)
		rule.BaselineSeeded = true
		rule.UpdatedAt = now
		_ = e.store.SaveWatch(ctx, rule)
		return 0, nil
	}

	// Scan the full page without breaking early on pinned old posts at index 0.
	var fresh []domain.Publication
	nextMaxID := rule.MaxNumericID
	nextHighTime := rule.HighWaterTime
	for _, it := range res.Items {
		id := itemID(it)
		if id == "" {
			continue
		}
		if _, seen := recentSet[id]; seen {
			continue
		}
		isNew := false
		if n, ok := parseNumericID(id); ok {
			if n > rule.MaxNumericID {
				isNew = true
			}
			if n > nextMaxID {
				nextMaxID = n
			}
		} else {
			if rule.HighWaterTime.IsZero() || !it.PublishedAt.Before(rule.HighWaterTime) {
				isNew = true
			}
		}
		if it.PublishedAt.After(nextHighTime) {
			nextHighTime = it.PublishedAt
		}
		recentSet[id] = struct{}{}
		rule.RecentIDs = append(rule.RecentIDs, id)
		if isNew {
			fresh = append(fresh, it)
		}
	}

	// Emit oldest-first for chronological consistency.
	slices.Reverse(fresh)
	for _, pub := range fresh {
		subj := pub.Subject
		if subj.IsZero() {
			subj = domain.PublicationSubject(pub.PublicationID, "")
		}
		pubCopy := pub
		_, _ = e.IngestEvent(ctx, domain.EventEnvelope{
			Topic:       TopicInboundPublication.Name(),
			AccountID:   accountID,
			Platform:    pub.Platform,
			Subject:     &subj,
			Publication: &pubCopy,
		})
	}
	rule.MaxNumericID = nextMaxID
	rule.HighWaterTime = nextHighTime
	rule.RecentIDs = trimRecent(rule.RecentIDs)
	rule.UpdatedAt = now
	_ = e.store.SaveWatch(ctx, rule)
	return len(fresh), nil
}

func (e *Engine) listWatchFeed(ctx context.Context, accountID string, req provider.ListContentRequest) (provider.ListContentResult, error) {
	rules, err := e.store.ListWatches(ctx, accountID)
	if err != nil {
		return provider.ListContentResult{}, domain.NormalizeError(err)
	}
	targets := make([]domain.SubjectRef, 0, len(rules))
	for _, r := range rules {
		targets = append(targets, r.Target)
	}
	if len(targets) == 0 {
		return provider.ListContentResult{Items: []domain.Publication{}}, nil
	}
	limit := req.PageSize
	if limit <= 0 {
		limit = 20
	}
	return provider.AggregateContent(ctx, accountID, targets, limit, func(c context.Context, target domain.SubjectRef) ([]domain.Publication, error) {
		page, err := e.ListContent(c, accountID, provider.ListContentRequest{
			Target:   target,
			FeedKind: "posts",
			PageSize: limit,
			Extras:   req.Extras,
		})
		if err != nil {
			return nil, err
		}
		return page.Items, nil
	})
}

func (e *Engine) runAccountSchedulers(ctx context.Context, accountID string, rt *accountRuntime) {
	defer close(rt.schedDone)
	ticker := time.NewTicker(defaultSchedTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = e.RunDueSchedules(ctx, accountID)
			if rules, err := e.store.ListWatches(ctx, accountID); err == nil {
				now := e.Now()
				for _, r := range rules {
					if !r.NextPollAt.IsZero() && now.Before(r.NextPollAt) {
						continue
					}
					if !r.BackoffUntil.IsZero() && now.Before(r.BackoffUntil) {
						continue
					}
					_, _ = e.pollSingleWatch(ctx, accountID, r)
				}
			}
		}
	}
}

func itemID(pub domain.Publication) string {
	if pub.PublicationID != "" {
		return pub.PublicationID
	}
	return pub.Subject.ID
}

func parseNumericID(id string) (uint64, bool) {
	if id == "" {
		return 0, false
	}
	n, err := strconv.ParseUint(id, 10, 64)
	if err != nil || n == 0 {
		return 0, false
	}
	return n, true
}

func trimRecent(ids []string) []string {
	if len(ids) <= maxRecentWatchIDs {
		return ids
	}
	out := make([]string, maxRecentWatchIDs)
	copy(out, ids[len(ids)-maxRecentWatchIDs:])
	return out
}

func jitterDuration(base time.Duration) time.Duration {
	if base <= 0 {
		return defaultWatchInterval
	}
	// Apply +/- 20% jitter.
	factor := 0.8 + rand.Float64()*0.4
	return time.Duration(float64(base) * factor)
}
