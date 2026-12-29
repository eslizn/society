package engine

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

func TestEngineSynctestGracefulDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		eng, _ := newTestEngine(t, func() time.Time { return now }, provider.MediaPolicy{}, nil)
		if _, err := eng.SendMessage(context.Background(), "a1", provider.SendMessageRequest{
			Target: domain.ConversationSubject("c1"),
			Kind:   domain.MessageKindText,
			Text:   "drain-test",
		}); err != nil {
			t.Fatal(err)
		}
		if err := eng.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
		if !eng.IsDraining() {
			t.Fatal("expected IsDraining=true after Shutdown")
		}
	})
}
