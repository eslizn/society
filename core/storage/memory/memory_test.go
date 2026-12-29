package memory

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
)

func TestMemoryStoreNewContracts(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	s := New(WithClock(func() time.Time { return now }))

	if err := s.CreateAccount(ctx, domain.Account{AccountID: "a1", ProviderID: "mock.memory", Platform: "mock"}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	// Bucketed locks are independent.
	relPub, err := s.TryLockWrite(ctx, "a1", capability.CooldownBucketPublic)
	if err != nil {
		t.Fatalf("TryLockWrite public: %v", err)
	}
	if _, err := s.TryLockWrite(ctx, "a1", capability.CooldownBucketPublic); !errors.Is(err, domain.ErrCooldownActive) {
		t.Fatalf("expected ErrCooldownActive on same bucket, got %v", err)
	}
	relInt, err := s.TryLockWrite(ctx, "a1", capability.CooldownBucketInteractive)
	if err != nil {
		t.Fatalf("interactive bucket must not contend with public: %v", err)
	}
	relInt()
	relPub()

	// Streaming BlobStore.
	meta, dedup, err := s.PutBlobStream(ctx, domain.BlobMeta{MimeType: "text/plain"}, bytes.NewReader([]byte("hello")))
	if err != nil || dedup || meta.SizeBytes != 5 {
		t.Fatalf("PutBlobStream unexpected: meta=%+v dedup=%v err=%v", meta, dedup, err)
	}
	rc, _, err := s.OpenBlob(ctx, meta.BlobSHA256)
	if err != nil {
		t.Fatalf("OpenBlob: %v", err)
	}
	_, _ = rc.Seek(2, io.SeekStart)
	tail, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(tail) != "llo" {
		t.Fatalf("seeked read = %q, want llo", tail)
	}

	// Atomic ClaimDueScheduledDrafts.
	_ = s.SaveDraft(ctx, domain.ContentDraft{
		AccountID: "a1", DraftID: "d1", State: domain.DraftStateScheduled, ScheduledAt: now.Add(-time.Second),
	})
	_ = s.SaveDraft(ctx, domain.ContentDraft{
		AccountID: "a1", DraftID: "d2", State: domain.DraftStateScheduled, ScheduledAt: now.Add(time.Minute),
	})
	claimed, err := s.ClaimDueScheduledDrafts(ctx, "a1", now, 30*time.Second, 10)
	if err != nil || len(claimed) != 1 || claimed[0].DraftID != "d1" || claimed[0].State != domain.DraftStatePublishing {
		t.Fatalf("ClaimDueScheduledDrafts unexpected: %+v err=%v", claimed, err)
	}
	again, _ := s.ClaimDueScheduledDrafts(ctx, "a1", now.Add(5*time.Second), 30*time.Second, 10)
	if len(again) != 0 {
		t.Fatalf("expected active lease to prevent double claim, got %+v", again)
	}

	// WatchStore & MediaCacheStore.
	_ = s.SaveWatch(ctx, domain.WatchRule{AccountID: "a1", RuleID: "w1", Target: domain.UserSubject("u1")})
	watches, _ := s.ListWatches(ctx, "a1")
	if len(watches) != 1 {
		t.Fatalf("ListWatches got %d, want 1", len(watches))
	}
	_ = s.PutCachedMedia(ctx, "a1", "post", meta.BlobSHA256, domain.MediaRef{ProviderMediaID: "pm1"}, now.Add(time.Minute))
	if ref, ok, _ := s.GetCachedMedia(ctx, "a1", "post", meta.BlobSHA256, now); !ok || ref.ProviderMediaID != "pm1" {
		t.Fatalf("expected cache hit, got ok=%v ref=%+v", ok, ref)
	}
	if _, ok, _ := s.GetCachedMedia(ctx, "a1", "post", meta.BlobSHA256, now.Add(2*time.Minute)); ok {
		t.Fatal("expected expired media cache miss")
	}

	// DeleteAccount cascades watches, drafts, media cache, locks.
	if err := s.DeleteAccount(ctx, "a1"); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}
	if ws, _ := s.ListWatches(ctx, "a1"); len(ws) != 0 {
		t.Fatal("expected watches deleted with account")
	}
}
