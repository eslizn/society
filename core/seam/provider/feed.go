package provider

import (
	"context"
	"slices"
	"strings"

	"github.com/eslizn/society/core/domain"
)

// AggregateFeed merges the newest page from each target. A successful empty
// page counts as a success; no requested targets is not a failure.
func AggregateFeed(ctx context.Context, accountID string, targets []string, limit int32, fetch func(context.Context, string) ([]domain.Publication, error)) (ListFeedResult, error) {
	result := ListFeedResult{Items: []domain.Publication{}}
	seen := make(map[string]struct{})
	targets = slices.Clone(targets)
	slices.Sort(targets)
	targets = slices.Compact(targets)
	if err := ctx.Err(); err != nil {
		return ListFeedResult{}, err
	}
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return ListFeedResult{}, err
		}
		items, err := fetch(ctx, target)
		if ctx.Err() != nil {
			return ListFeedResult{}, ctx.Err()
		}
		if err != nil {
			result.Failures = append(result.Failures, domain.NewTargetFailure(target, err))
			continue
		}
		for _, it := range items {
			if it.PublicationID != "" {
				if _, dup := seen[it.PublicationID]; dup {
					continue
				}
				seen[it.PublicationID] = struct{}{}
			}
			it.AccountID = accountID
			result.Items = append(result.Items, it)
		}
	}
	if len(result.Failures) > 0 && len(result.Failures) == len(targets) {
		first := result.Failures[0]
		mixed := false
		anyRetryable := first.Retryable
		for _, f := range result.Failures[1:] {
			if f.Code != first.Code {
				mixed = true
			}
			anyRetryable = anyRetryable || f.Retryable
			first.RetryAfter = max(first.RetryAfter, f.RetryAfter)
		}
		if mixed {
			if anyRetryable {
				first.Code = "upstream_temporary"
				first.Retryable = true
			} else {
				first.Retryable = false
				first.RetryAfter = 0
			}
		} else {
			first.Retryable = anyRetryable
		}
		return ListFeedResult{}, domain.WrapError(first.Sentinel(), "all feed targets failed", domain.WithRetryable(first.Retryable, first.RetryAfter), domain.WithDetail("failures", result.Failures))
	}
	result.Partial = len(result.Failures) > 0
	slices.SortFunc(result.Items, func(a, b domain.Publication) int {
		if n := b.PublishedAt.Compare(a.PublishedAt); n != 0 {
			return n
		}
		return strings.Compare(b.PublicationID, a.PublicationID)
	})
	if limit > 0 && int(limit) < len(result.Items) {
		result.Items = result.Items[:limit]
	}
	return result, nil
}
