package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/seam/provider"
)

func TestEngineReentrancyAndWriteDisabledBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	eng, _ := newTestEngine(t, func() time.Time { return now }, provider.MediaPolicy{}, nil)
	defer func() { _ = eng.Shutdown(context.Background()) }()

	// Simulate exceeded plugin reentrancy depth.
	deepCtx := context.Background()
	for i := range 5 {
		deepCtx = event.WithPluginOrigin(deepCtx, "plugin-"+string(rune('a'+i)))
	}
	if _, err := eng.SendMessage(deepCtx, "a1", provider.SendMessageRequest{
		Target: domain.ConversationSubject("c1"),
		Kind:   domain.MessageKindText,
		Text:   "x",
	}); !errors.Is(err, domain.ErrMaxReentrancyDepth) {
		t.Fatalf("expected ErrMaxReentrancyDepth, got %v", err)
	}

	// WriteDisabled must reject outbound writes.
	if _, err := eng.SetWriteEnabled(context.Background(), "a1", false, "readonly"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(context.Background(), "a1", provider.SendMessageRequest{
		Target: domain.ConversationSubject("c1"),
		Kind:   domain.MessageKindText,
		Text:   "x",
	}); !errors.Is(err, domain.ErrWriteDisabled) {
		t.Fatalf("expected ErrWriteDisabled, got %v", err)
	}
}
