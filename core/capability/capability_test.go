package capability

import (
	"testing"
	"time"
)

func TestAllCapsAndBuckets(t *testing.T) {
	caps := AllCaps()
	if len(caps) == 0 {
		t.Fatal("AllCaps returned empty slice")
	}
	seen := NewSet()
	for _, c := range caps {
		if seen.Has(c) {
			t.Fatalf("duplicate cap %q in AllCaps", c)
		}
		seen.Add(c)
		if b := BucketOf(c); !b.Valid() {
			t.Fatalf("cap %q has invalid bucket %q", c, b)
		}
		if BucketOf(c) != CooldownBucketNone && !IsWriteCap(c) {
			t.Fatalf("cap %q has cooldown bucket %q but IsWriteCap=false", c, BucketOf(c))
		}
	}
	if IsWriteCap(WatchLocal) {
		t.Fatal("WatchLocal must remain allowed when WriteEnabled=false")
	}
	if BucketOf(MessagingSend) != CooldownBucketInteractive {
		t.Fatalf("MessagingSend bucket = %q, want interactive", BucketOf(MessagingSend))
	}
	if BucketOf(PublishText) != CooldownBucketPublic {
		t.Fatalf("PublishText bucket = %q, want public", BucketOf(PublishText))
	}
	if BucketOf(MediaUpload) != CooldownBucketNone || BucketOf(PublishRemoteDraft) != CooldownBucketNone {
		t.Fatal("staging writes must use CooldownBucketNone")
	}
}

func TestApplyGuardrailsBucketIsolation(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	base := NewReport(MessagingSend, PublishText, MessagingMarkRead, MediaUpload, WatchLocal, ContentRead)

	// Public cooldown must not block Interactive or None writes.
	rep := ApplyGuardrails(base, true, map[CooldownBucket]time.Time{
		CooldownBucketPublic: now.Add(5 * time.Second),
	}, now)
	if rep.Has(PublishText) {
		t.Fatal("expected PublishText disabled during public cooldown")
	}
	if !rep.Has(MessagingSend) || !rep.Has(MessagingMarkRead) || !rep.Has(MediaUpload) || !rep.Has(WatchLocal) {
		t.Fatal("public cooldown must not disable interactive, none, or read caps")
	}

	// WriteDisabled disables all write caps but preserves reads and WatchLocal.
	ro := ApplyGuardrails(base, false, nil, now)
	if ro.HasAny(MessagingSend, PublishText, MessagingMarkRead, MediaUpload) {
		t.Fatal("expected all write caps disabled when writeEnabled=false")
	}
	if !ro.Has(ContentRead) || !ro.Has(WatchLocal) {
		t.Fatal("expected read and WatchLocal preserved when writeEnabled=false")
	}
}
