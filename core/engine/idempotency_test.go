package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/storage/memory"
)

func TestAttemptOwnershipAndReconciliation(t *testing.T) {
	now := time.Now()
	ctx := context.Background()
	a, _, _ := newTestEngine(t, &now)
	defer a.Shutdown(ctx)
	b, err := New(Options{Store: a.Store(), SecretBox: a.SecretBox(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Shutdown(ctx)
	ref := IdempotencyRef{"global", "CreateAccount", "key"}
	call := func(e *Engine, fn func() (int, error)) (int, error) {
		return runIdempotent(ctx, e, ref.AccountID, ref.Operation, ref.Key, "payload", fn)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := call(a, func() (int, error) { close(entered); <-release; return 0, domain.ErrUpstreamTemporary })
		done <- err
	}()
	<-entered
	blocked := func() (int, error) { t.Fatal("duplicate execution"); return 0, nil }
	_, err = call(b, blocked)
	close(release)
	if !errors.Is(<-done, domain.ErrIdempotencyConflict) || !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatal(err)
	}
	now = now.Add(48 * time.Hour)
	if _, err = call(b, blocked); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatal(err)
	}
	status, err := b.GetIdempotencyStatus(ctx, ref)
	if err != nil || status.State != domain.IdempotencyUnknown {
		t.Fatal(status, err)
	}
	if err = b.ResolveIdempotency(ctx, ref, "stale", domain.IdempotencyFailed); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatal(err)
	}
	if err = b.ResolveIdempotency(ctx, ref, status.AttemptID, domain.IdempotencyFailed); err != nil {
		t.Fatal(err)
	}
	if _, err = call(b, func() (int, error) { return 42, nil }); err != nil {
		t.Fatal(err)
	}
	if got, err := call(a, blocked); err != nil || got != 42 {
		t.Fatal(got, err)
	}
}

func TestCanceledAfterSuccessReplays(t *testing.T) {
	now := time.Now()
	e, _, _ := newTestEngine(t, &now)
	defer e.Shutdown(context.Background())
	e.store = memory.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for i := range 2 {
		got, err := runIdempotent(ctx, e, "global", "CreateAccount", "one", 1, func() (int, error) {
			if i != 0 {
				t.Fatal("duplicate after successful action")
			}
			cancel()
			return 17, nil
		})
		if got != 17 || err != nil {
			t.Fatal(got, err)
		}
		ctx = context.Background()
	}
}

type failCommitStore struct{ storage.Store }

func (s failCommitStore) CompareAndSwapIdempotency(ctx context.Context, old, next domain.IdempotencyRecord, now time.Time) (bool, error) {
	if next.State == domain.IdempotencySucceeded && old.State == domain.IdempotencyPending {
		return false, domain.ErrUpstreamTemporary
	}
	return s.Store.CompareAndSwapIdempotency(ctx, old, next, now)
}

func TestFailedCommitBlocksRepeatPublication(t *testing.T) {
	now := time.Now()
	e, _, f := newTestEngine(t, &now)
	ctx := context.Background()
	defer e.Shutdown(ctx)
	e.store = failCommitStore{e.store}
	if _, err := e.CreateAccount(ctx, CreateAccountRequest{AccountID: "a", ProviderID: f.desc.Type, WriteEnabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.StartAccount(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	req := provider.PublishContentRequest{IdempotencyKey: "one", Body: "test", Kind: domain.ContentKindPost}
	ref := IdempotencyRef{"a", "PublishContent", "one"}
	for i := range 3 {
		if _, err := e.PublishContent(ctx, "a", req); !errors.Is(err, domain.ErrIdempotencyConflict) {
			t.Fatal(err)
		}
		if i == 1 {
			status, err := e.GetIdempotencyStatus(ctx, ref)
			if err != nil || status.State != domain.IdempotencyUnknown {
				t.Fatal(status, err)
			}
			if err := e.ResolveIdempotency(ctx, ref, status.AttemptID, domain.IdempotencySucceeded); err != nil {
				t.Fatal(err)
			}
		}
	}
	if f.lastDriver.pubCalls.Load() != 1 {
		t.Fatal("duplicate publication")
	}
}
