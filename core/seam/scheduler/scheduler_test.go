package scheduler

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/scope"
)

func TestParseCronAndNext(t *testing.T) {
	// Weekday 9:00 AM.
	sched, err := ParseCron("0 9 * * 1-5")
	if err != nil {
		t.Fatalf("ParseCron: %v", err)
	}
	// 2026-12-25 is Friday; 2026-12-26 is Saturday; 2026-12-28 is Monday.
	friAfternoon := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	got := sched.Next(friAfternoon)
	want := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("Next(%v) = %v, want %v", friAfternoon, got, want)
	}

	// Step expression */15.
	every15, err := ParseCron("*/15 * * * *")
	if err != nil {
		t.Fatalf("ParseCron */15: %v", err)
	}
	base := time.Date(2026, 12, 24, 10, 2, 30, 0, time.UTC)
	if next := every15.Next(base); !next.Equal(time.Date(2026, 12, 24, 10, 15, 0, 0, time.UTC)) {
		t.Fatalf("unexpected */15 next: %v", next)
	}

	// @every duration.
	ev, err := ParseCron("@every 30s")
	if err != nil {
		t.Fatalf("ParseCron @every: %v", err)
	}
	if next := ev.Next(base); !next.Equal(base.Add(30 * time.Second)) {
		t.Fatalf("unexpected @every next: %v", next)
	}

	// Invalid specs rejected.
	for _, bad := range []string{"", "* * *", "0 9 ? * 1-5", "60 * * * *", "@every -5s"} {
		if _, err := ParseCron(bad); !errors.Is(err, domain.ErrInvalidArgument) {
			t.Errorf("expected ErrInvalidArgument for %q, got %v", bad, err)
		}
	}
}

func TestCoreSchedulerDeterministicTickAndScopeCancel(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	s := NewCoreScheduler(WithClock(func() time.Time { return now }))

	root := scope.NewRoot("root")
	pluginScope := root.Child("plugin-a")

	var cronHits, afterHits atomic.Int32
	if _, err := s.AddCron(pluginScope, "@every 1m", func(ctx context.Context) {
		cronHits.Add(1)
	}); err != nil {
		t.Fatalf("AddCron: %v", err)
	}
	s.After(pluginScope, 30*time.Second, func(ctx context.Context) {
		afterHits.Add(1)
	})

	// At t+20s nothing is due.
	if n := s.Tick(context.Background(), now.Add(20*time.Second)); n != 0 {
		t.Fatalf("expected 0 due at +20s, got %d", n)
	}

	// At t+30s the one-shot After fires once.
	if n := s.Tick(context.Background(), now.Add(30*time.Second)); n != 1 {
		t.Fatalf("expected 1 due at +30s, got %d", n)
	}
	s.WaitJobs()
	if afterHits.Load() != 1 || cronHits.Load() != 0 {
		t.Fatalf("unexpected counts at +30s: after=%d cron=%d", afterHits.Load(), cronHits.Load())
	}

	// At t+1m the cron fires, and After does NOT fire again.
	if n := s.Tick(context.Background(), now.Add(time.Minute)); n != 1 {
		t.Fatalf("expected 1 due at +1m, got %d", n)
	}
	s.WaitJobs()
	if afterHits.Load() != 1 || cronHits.Load() != 1 {
		t.Fatalf("unexpected counts at +1m: after=%d cron=%d", afterHits.Load(), cronHits.Load())
	}

	// Closing pluginScope cancels the cron job.
	pluginScope.Close()
	if n := s.Tick(context.Background(), now.Add(5*time.Minute)); n != 0 {
		t.Fatalf("expected 0 due after pluginScope.Close(), got %d", n)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}
