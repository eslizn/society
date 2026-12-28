package provider

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
)

func TestAggregateFeedOutcomes(t *testing.T) {
	ctx := context.Background()
	fetch := func(_ context.Context, id string) ([]domain.Publication, error) {
		switch id {
		case "empty":
			return nil, nil
		case "ok":
			return []domain.Publication{{PublicationID: "p"}}, nil
		case "raw":
			return nil, errors.New("PRIVATE")
		default:
			return nil, domain.WrapError(domain.ErrRateLimited, "PRIVATE", domain.WithDetail("token", "PRIVATE"), domain.WithRetryable(true, 3*time.Second))
		}
	}
	for _, target := range []string{"empty", "ok"} {
		r, err := AggregateFeed(ctx, "a", []string{"raw", target, "limited"}, 20, fetch)
		if err != nil || !r.Partial || len(r.Failures) != 2 {
			t.Fatal(r, err)
		}
		if target == "ok" && (len(r.Items) != 1 || r.Items[0].AccountID != "a") {
			t.Fatal(r)
		}
		f := r.Failures[0]
		if f.TargetID != "limited" || f.Sentinel() != domain.ErrRateLimited || !f.Retryable || f.RetryAfter != 3*time.Second || r.Failures[1].Sentinel() != domain.ErrUpstreamTemporary {
			t.Fatal(r.Failures)
		}
		raw, err := json.Marshal(r)
		if err != nil || strings.Contains(string(raw), "PRIVATE") {
			t.Fatal("unsafe result")
		}
	}
	_, err := AggregateFeed(ctx, "a", []string{"a", "b"}, 20, fetch)
	if !errors.Is(err, domain.ErrRateLimited) || domain.RetryAfterOf(err) != 3*time.Second {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	calls := 0
	_, err = AggregateFeed(ctx, "a", []string{"a", "b"}, 20, func(context.Context, string) ([]domain.Publication, error) { calls++; cancel(); return nil, nil })
	if calls != 1 || !errors.Is(err, context.Canceled) {
		t.Fatal(calls, err)
	}
}
