package engine

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/storage/memory"
)

func streamFixture(t *testing.T) *Engine {
	t.Helper()
	now := time.Now()
	e, _, _ := newTestEngine(t, &now)
	e.store = memory.New()
	t.Cleanup(func() { e.Shutdown(context.Background()) })
	return e
}

func nextFrame(t *testing.T, ch <-chan EventFrame) EventFrame {
	t.Helper()
	select {
	case f, ok := <-ch:
		if !ok {
			t.Fatal("stream closed")
		}
		return f
	case <-time.After(3 * time.Second):
		t.Fatal("missing event frame")
	}
	return EventFrame{}
}

func TestReplayAndBlockedTail(t *testing.T) {
	e := streamFixture(t)
	ctx := context.Background()
	appendN := func(n int) {
		for range n {
			if _, err := e.IngestEvent(ctx, domain.EventEnvelope{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	appendN(10005)
	ch, err := e.SubscribeEvents(ctx, SubscribeOptions{IncludeBackfill: true, HeartbeatInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	// Fill the consumer buffer without receiving. Notifications must coalesce.
	appendN(1100)
	for i := int64(1); i <= 11105; i++ {
		if i == 10006 {
			c := nextFrame(t, ch).Control
			if c == nil || c.Kind != domain.EventControlKindReplayComplete || c.DeliveredCursor != 10005 || c.LatestCursor != 10005 {
				t.Fatalf("boundary %+v", c)
			}
		}
		ev := nextFrame(t, ch).Event
		if ev == nil || ev.Cursor != i {
			t.Fatalf("want %d got %+v", i, ev)
		}
	}
}

func TestLiveWakeOrderAndFilter(t *testing.T) {
	e := streamFixture(t)
	ctx := context.Background()
	appendEvent := func(topic string) domain.EventEnvelope {
		v, err := e.store.AppendEvent(ctx, domain.EventEnvelope{Topic: topic})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	appendEvent("a")
	appendEvent("b")
	filter := storage.EventFilter{Topics: []string{"a"}}
	ch, err := e.SubscribeEvents(ctx, SubscribeOptions{Filter: filter, IncludeBackfill: true, HeartbeatInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	filter.Topics[0] = "b"
	if ev := nextFrame(t, ch).Event; ev == nil || ev.Cursor != 1 {
		t.Fatal(ev)
	}
	if c := nextFrame(t, ch).Control; c == nil || c.LatestCursor != 2 || c.DeliveredCursor != 1 {
		t.Fatal(c)
	}
	first := appendEvent("a")
	second := appendEvent("a")
	e.broadcastEvent(second)
	for _, want := range []int64{3, 4} {
		if ev := nextFrame(t, ch).Event; ev == nil || ev.Cursor != want {
			t.Fatal(ev)
		}
	}
	e.broadcastEvent(first)
	e.broadcastEvent(appendEvent("a"))
	if ev := nextFrame(t, ch).Event; ev == nil || ev.Cursor != 5 {
		t.Fatal(ev)
	}
}

func TestLiveRetentionGap(t *testing.T) {
	e := streamFixture(t)
	ctx := context.Background()
	ch, err := e.SubscribeEvents(ctx, SubscribeOptions{HeartbeatInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	nextFrame(t, ch)
	for range 4 {
		if _, err = e.store.AppendEvent(ctx, domain.EventEnvelope{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = e.store.PruneEventsBefore(ctx, 3); err != nil {
		t.Fatal(err)
	}
	e.broadcastEvent(domain.EventEnvelope{})
	if c := nextFrame(t, ch).Control; c == nil || c.Kind != domain.EventControlKindCursorExpired || c.EarliestCursor != 3 {
		t.Fatal(c)
	}
	if ev := nextFrame(t, ch).Event; ev == nil || ev.Cursor != 3 {
		t.Fatal(ev)
	}
	resumed, err := e.SubscribeEvents(ctx, SubscribeOptions{Cursor: 2})
	if err != nil {
		t.Fatal(err)
	}
	if ev := nextFrame(t, resumed).Event; ev == nil || ev.Cursor != 3 {
		t.Fatal(ev)
	}
}

type failFirstPage struct {
	storage.Store
	failed bool
}

func (s *failFirstPage) ListEventsAfter(ctx context.Context, after int64, filter storage.EventFilter, limit int) ([]domain.EventEnvelope, error) {
	if !s.failed {
		s.failed = true
		return nil, domain.ErrUpstreamTemporary
	}
	return s.Store.ListEventsAfter(ctx, after, filter, limit)
}

func TestReplayRetryAndExternalAppend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := streamFixture(t)
		ctx := context.Background()
		e.store = &failFirstPage{Store: e.store}
		if _, err := e.store.AppendEvent(ctx, domain.EventEnvelope{}); err != nil {
			t.Fatal(err)
		}
		ch, err := e.SubscribeEvents(ctx, SubscribeOptions{IncludeBackfill: true, HeartbeatInterval: 2 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if c := nextFrame(t, ch).Control; c == nil || c.Kind != domain.EventControlKindBackpressure {
			t.Fatal(c)
		}
		if ev := nextFrame(t, ch).Event; ev == nil || ev.Cursor != 1 {
			t.Fatal(ev)
		}
		if c := nextFrame(t, ch).Control; c == nil || c.Kind != domain.EventControlKindReplayComplete {
			t.Fatal(c)
		}
		if _, err := e.store.AppendEvent(ctx, domain.EventEnvelope{}); err != nil {
			t.Fatal(err)
		}
		if ev := nextFrame(t, ch).Event; ev == nil || ev.Cursor != 2 {
			t.Fatal(ev)
		}
		if c := nextFrame(t, ch).Control; c == nil || c.Kind != domain.EventControlKindHeartbeat || c.DeliveredCursor != 2 {
			t.Fatal(c)
		}
	})
}
