package provider

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
)

func TestAggregateContentPartialAndDedupe(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	u1 := domain.UserSubject("u1")
	u2 := domain.UserSubject("u2")
	res, err := AggregateContent(context.Background(), "acc1", []domain.SubjectRef{u1, u2, u1}, 10, func(_ context.Context, target domain.SubjectRef) ([]domain.Publication, error) {
		if target.ID == "u2" {
			return nil, domain.WrapError(domain.ErrRateLimited, "slow down", domain.WithRetryable(true, 5*time.Second))
		}
		return []domain.Publication{
			{PublicationID: "p1", Subject: domain.PublicationSubject("p1", ""), PublishedAt: now},
			{PublicationID: "p2", Subject: domain.PublicationSubject("p2", ""), PublishedAt: now.Add(time.Minute)},
		}, nil
	})
	if err != nil {
		t.Fatalf("unexpected error on partial success: %v", err)
	}
	if !res.Partial || len(res.Failures) != 1 || len(res.Items) != 2 || res.Items[0].PublicationID != "p2" {
		t.Fatalf("unexpected result: %+v", res)
	}
	_, err = AggregateContent(context.Background(), "acc1", []domain.SubjectRef{u2}, 10, func(context.Context, domain.SubjectRef) ([]domain.Publication, error) {
		return nil, domain.ErrNotFound
	})
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound when all targets fail, got %v", err)
	}
}
