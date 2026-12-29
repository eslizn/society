package capability

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/eslizn/society/core/i18n"
)

func TestSetOperationsAndDeterministicJSON(t *testing.T) {
	s := NewSet(MessagingSend, AnalyticsAccount, MessagingHistory)
	if !s.Has(MessagingSend) || !s.HasAny(PublishText, MessagingSend) || s.Has(PublishText) {
		t.Fatalf("unexpected Set membership: %v", s.Slice())
	}
	if s.Len() != 3 {
		t.Fatalf("expected len 3, got %d", s.Len())
	}

	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal Set: %v", err)
	}
	wantJSON := `["analytics.account","messaging.history","messaging.send"]`
	if string(raw) != wantJSON {
		t.Fatalf("expected sorted JSON %s, got %s", wantJSON, string(raw))
	}

	var decoded Set
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal Set: %v", err)
	}
	if !slices.Equal(decoded.Slice(), s.Slice()) {
		t.Fatalf("decoded Set mismatch: got %v, want %v", decoded.Slice(), s.Slice())
	}
}

func TestIsWriteCapClassification(t *testing.T) {
	writeCaps := []Cap{
		MessagingSend, MessagingReply, MessagingRecall, MessagingEdit, MessagingForward, MessagingMarkRead,
		DirectoryAlias, DirectoryTargetSettings, DirectoryContactManage,
		RoomMembers, RoomTopic, RoomAnnounce, RoomModerate, RoomPin, RoomFriendship, RoomCreate, RoomLeave, RoomSettings,
		PublishText, PublishImage, PublishGallery, PublishVideo, PublishArticleHTML, PublishDraft, PublishSchedule, PublishDelete,
		EngageCommentsReply, EngageCommentsDelete, EngageCommentsPin, EngageReaction,
		MediaUpload,
		ProfileWrite, ProfileStatus, PresenceTyping,
		FeedPin, SubscriptionWrite,
		CollectionWrite,
		PaymentAct,
	}
	for _, c := range writeCaps {
		if !IsWriteCap(c) {
			t.Errorf("expected IsWriteCap(%q) = true", c)
		}
	}

	readOnlyCaps := []Cap{
		RuntimeOfficialAPI, RuntimeBotAPI, RuntimeMTProto, RuntimeNativeProtocol, RuntimePrivateWeb,
		AuthQR, AuthCode, AuthOAuth,
		MessagingHistory, MessagingSearch, MessagingTranslate, MessagingTranscribe,
		DirectoryTargets, DirectoryContacts, DirectorySync, DirectoryLabelsRead,
		RoomRead, RoomQRCode, RoomFriendshipRead,
		EngageCommentsRead,
		MediaDownload,
		AnalyticsAccount, AnalyticsContent,
		WebhookInbound,
		ProfileRead,
		FeedRead, FeedArticleRead, SubscriptionRead,
		CollectionRead,
		PaymentRead,
	}
	for _, c := range readOnlyCaps {
		if IsWriteCap(c) {
			t.Errorf("expected IsWriteCap(%q) = false", c)
		}
	}

	// Ensure every single canonical cap is accounted for above.
	if len(writeCaps)+len(readOnlyCaps) != len(AllCaps()) {
		t.Fatalf("classification mismatch: write(%d)+read(%d) != AllCaps(%d)", len(writeCaps), len(readOnlyCaps), len(AllCaps()))
	}
}

func TestApplyGuardrailsWriteDisabled(t *testing.T) {
	base := NewReport(
		RuntimeBotAPI,
		MessagingSend,
		MessagingHistory,
		RoomRead,
		RoomModerate,
		PublishArticleHTML,
		PublishDraft,
		EngageCommentsRead,
		EngageCommentsReply,
		MediaUpload,
		MediaDownload,
		AnalyticsAccount,
	)

	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	guarded := ApplyGuardrails(base, false, time.Time{}, now)

	// Input report must remain unmutated.
	if !base.Has(MessagingSend) {
		t.Fatalf("ApplyGuardrails must not mutate original report")
	}

	// All write caps stripped, all read/runtime caps preserved.
	for _, stripped := range []Cap{MessagingSend, RoomModerate, PublishArticleHTML, PublishDraft, EngageCommentsReply, MediaUpload} {
		if guarded.Has(stripped) {
			t.Errorf("expected %q stripped when writeEnabled=false", stripped)
		}
		if !guarded.HasStatic(stripped) {
			t.Errorf("expected %q preserved in StaticCaps", stripped)
		}
		reason, ok := guarded.Reason(stripped)
		if !ok || reason.IsZero() {
			t.Errorf("expected DisabledReason for %q", stripped)
		}
	}
	for _, kept := range []Cap{RuntimeBotAPI, MessagingHistory, RoomRead, EngageCommentsRead, MediaDownload, AnalyticsAccount} {
		if !guarded.Has(kept) {
			t.Errorf("expected read-only cap %q kept active", kept)
		}
	}

	// Warning SummaryChip added.
	foundChip := false
	for _, chip := range guarded.SummaryChips {
		if chip.Key == "guardrail.write_disabled" && chip.Tone == "warning" && !chip.Enabled {
			foundChip = true
		}
	}
	if !foundChip {
		t.Fatalf("expected guardrail.write_disabled warning chip, got %+v", guarded.SummaryChips)
	}
}

func TestApplyGuardrailsCooldown(t *testing.T) {
	base := NewReport(MessagingSend, MessagingHistory, PublishText, MediaUpload, PublishDraft)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	// Active cooldown strips non-staging write caps and preserves staging writes (MediaUpload, PublishDraft).
	cooling := ApplyGuardrails(base, true, now.Add(45*time.Second), now)
	if cooling.Has(MessagingSend) || cooling.Has(PublishText) {
		t.Fatalf("expected non-staging write caps stripped during cooldown")
	}
	if !cooling.Has(MediaUpload) || !cooling.Has(PublishDraft) {
		t.Fatalf("expected staging write caps (MediaUpload, PublishDraft) preserved during cooldown")
	}
	if !cooling.Has(MessagingHistory) {
		t.Fatalf("expected read cap preserved during cooldown")
	}
	reason, ok := cooling.Reason(MessagingSend)
	if !ok {
		t.Fatalf("expected cooldown reason on messaging.send")
	}
	if got := reason.Resolve(i18n.NewCatalog("en-US"), "en-US"); got != "Account is cooling down (45s remaining)" {
		t.Fatalf("unexpected resolved cooldown reason: %q", got)
	}
	foundChip := false
	for _, chip := range cooling.SummaryChips {
		if chip.Key == "guardrail.cooldown" && chip.Tone == "warning" {
			foundChip = true
		}
	}
	if !foundChip {
		t.Fatalf("expected guardrail.cooldown warning chip")
	}

	// Expired cooldown must not strip write caps.
	expired := ApplyGuardrails(base, true, now.Add(-1*time.Second), now)
	if !expired.Has(MessagingSend) || !expired.Has(PublishText) {
		t.Fatalf("expected write caps active after cooldown expires")
	}
	if len(expired.SummaryChips) != 0 {
		t.Fatalf("expected no warning chips after cooldown expires, got %+v", expired.SummaryChips)
	}
}
