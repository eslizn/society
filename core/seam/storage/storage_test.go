package storage

import (
	"testing"

	"github.com/eslizn/society/core/domain"
)

func TestEventFilterMatches(t *testing.T) {
	ev := domain.EventEnvelope{
		Cursor:    10,
		AccountID: "acc-1",
		Platform:  "telegram",
		Topic:     "event.inbound.message",
	}

	if !(EventFilter{}).Matches(ev) {
		t.Fatalf("empty filter must match every event")
	}
	if !(EventFilter{
		AccountIDs: []string{"acc-1", "acc-2"},
		Platforms:  []string{"telegram"},
		Topics:     []string{"event.inbound.message"},
	}).Matches(ev) {
		t.Fatalf("expected matching filter to return true")
	}
	if (EventFilter{AccountIDs: []string{"acc-2"}}).Matches(ev) {
		t.Fatalf("expected mismatched account_id to return false")
	}
	if (EventFilter{Platforms: []string{"x"}}).Matches(ev) {
		t.Fatalf("expected mismatched platform to return false")
	}
	if (EventFilter{Topics: []string{"event.system"}}).Matches(ev) {
		t.Fatalf("expected mismatched topic to return false")
	}
}
