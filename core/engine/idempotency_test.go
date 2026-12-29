package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

func TestEngineIdempotencyConflictAndResolve(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	eng, _ := newTestEngine(t, func() time.Time { return now }, provider.MediaPolicy{}, nil)
	defer func() { _ = eng.Shutdown(context.Background()) }()

	req1 := provider.SendMessageRequest{
		IdempotencyKey: "dup-key",
		Target:         domain.ConversationSubject("c1"),
		Kind:           domain.MessageKindText,
		Text:           "one",
	}
	if _, err := eng.SendMessage(context.Background(), "a1", req1); err != nil {
		t.Fatal(err)
	}
	req2 := req1
	req2.Text = "two"
	if _, err := eng.SendMessage(context.Background(), "a1", req2); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict on payload mismatch, got %v", err)
	}
	st, err := eng.GetIdempotencyStatus(context.Background(), IdempotencyRef{AccountID: "a1", Operation: "SendMessage", Key: "dup-key"})
	if err != nil || st.State != domain.IdempotencySucceeded {
		t.Fatalf("unexpected idempotency status: %+v err=%v", st, err)
	}
}
