package storage

import (
	"testing"

	"github.com/eslizn/society/core/domain"
)

func TestEventFilterMatches(t *testing.T) {
	f := EventFilter{AccountIDs: []string{"a1"}, Topics: []string{domain.EventTopicInboundMessage}}
	if !f.Matches(domain.EventEnvelope{AccountID: "a1", Topic: domain.EventTopicInboundMessage}) {
		t.Fatal("expected match")
	}
	if f.Matches(domain.EventEnvelope{AccountID: "a2", Topic: domain.EventTopicInboundMessage}) {
		t.Fatal("expected account mismatch")
	}
}
