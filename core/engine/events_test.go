package engine

import (
	"context"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
)

func TestEngineUniversalInboundHookDrop(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	eng, _ := newTestEngine(t, func() time.Time { return now }, provider.MediaPolicy{}, nil)
	defer func() { _ = eng.Shutdown(context.Background()) }()

	sc := scope.NewRoot("hook-test")
	defer sc.Close()
	event.OnWaterfall(eng.EventBus(), sc, TopicHookInboundEvent, func(_ context.Context, h InboundEventHook) (InboundEventHook, error) {
		if h.Envelope.Topic == TopicRelation.Name() {
			h.Drop = true
		}
		return h, nil
	})
	_, err := eng.IngestEvent(context.Background(), domain.EventEnvelope{
		Topic: TopicRelation.Name(), AccountID: "a1", Relation: &domain.RelationEvent{Action: domain.RelationActionFollow},
	})
	if err != nil {
		t.Fatal(err)
	}
	events, _ := eng.Store().ListEventsAfter(context.Background(), 0, storage.EventFilter{Topics: []string{TopicRelation.Name()}}, 10)
	if len(events) != 0 {
		t.Fatalf("expected dropped relation event not persisted, got %d", len(events))
	}
}

func TestEngineSubscribeEventsReplayAndCursorExpired(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	eng, _ := newTestEngine(t, func() time.Time { return now }, provider.MediaPolicy{}, nil)
	defer func() { _ = eng.Shutdown(context.Background()) }()

	for i := range 5 {
		_, _ = eng.IngestEvent(context.Background(), domain.EventEnvelope{
			EventID:   "e-" + string(rune('a'+i)),
			AccountID: "a1",
			Topic:     TopicSystem.Name(),
		})
	}
	latest, _ := eng.Store().LatestCursor(context.Background())
	_, _ = eng.Store().PruneEventsBefore(context.Background(), latest-1)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ch, err := eng.SubscribeEvents(ctx, SubscribeOptions{Cursor: 1, HeartbeatInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	f := <-ch
	if f.Control == nil || f.Control.Kind != domain.EventControlKindCursorExpired {
		t.Fatalf("expected cursor_expired control frame, got %+v", f)
	}
}
