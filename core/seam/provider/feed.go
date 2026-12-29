package provider

import (
	"context"
	"slices"
	"strings"

	"github.com/eslizn/society/core/domain"
)

// AggregateContent merges the newest page from each target SubjectRef. A
// successful empty page counts as a success; zero targets returns empty results.
func AggregateContent(ctx context.Context, accountID string, targets []domain.SubjectRef, limit int32, fetch func(context.Context, domain.SubjectRef) ([]domain.Publication, error)) (ListContentResult, error) {
	result := ListContentResult{Items: []domain.Publication{}}
	if err := ctx.Err(); err != nil {
		return ListContentResult{}, err
	}
	dedupTargets := make([]domain.SubjectRef, 0, len(targets))
	seenTargets := make(map[string]struct{}, len(targets))
	for _, t := range targets {
		k := t.Key()
		if _, dup := seenTargets[k]; dup {
			continue
		}
		seenTargets[k] = struct{}{}
		dedupTargets = append(dedupTargets, t)
	}
	slices.SortFunc(dedupTargets, func(a, b domain.SubjectRef) int {
		return strings.Compare(a.Key(), b.Key())
	})

	seenItems := make(map[string]struct{})
	for _, target := range dedupTargets {
		if err := ctx.Err(); err != nil {
			return ListContentResult{}, err
		}
		items, err := fetch(ctx, target)
		if ctx.Err() != nil {
			return ListContentResult{}, ctx.Err()
		}
		if err != nil {
			result.Failures = append(result.Failures, domain.NewTargetFailure(target.Key(), err))
			continue
		}
		for _, it := range items {
			key := it.PublicationID
			if key == "" {
				key = it.Subject.ID
			}
			if key != "" {
				if _, dup := seenItems[key]; dup {
					continue
				}
				seenItems[key] = struct{}{}
			}
			it.AccountID = accountID
			result.Items = append(result.Items, it)
		}
	}
	if len(result.Failures) > 0 && len(result.Failures) == len(dedupTargets) {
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
		return ListContentResult{}, domain.WrapError(first.Sentinel(), "all content targets failed", domain.WithRetryable(first.Retryable, first.RetryAfter), domain.WithDetail("failures", result.Failures))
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
