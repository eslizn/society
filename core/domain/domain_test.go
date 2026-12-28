package domain

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/event"
)

func TestDomainErrorsAndUnwrap(t *testing.T) {
	// Verify ErrMaxReentrancyDepth shares sentinel identity with core/event.
	if !errors.Is(ErrMaxReentrancyDepth, event.ErrMaxReentrancyDepth) {
		t.Fatalf("domain.ErrMaxReentrancyDepth must match event.ErrMaxReentrancyDepth")
	}

	err := WrapError(
		ErrCooldownActive,
		"cooldown in effect for account acc-1",
		WithRemediation("Wait until cooldown expires or adjust account cooldown_ms"),
		WithRetryable(true, 15*time.Second),
		WithDetail("account_id", "acc-1"),
		WithDetails(map[string]any{"cooldown_ms": int64(15000)}),
	)

	if !errors.Is(err, ErrCooldownActive) {
		t.Fatalf("expected errors.Is(err, ErrCooldownActive) true")
	}
	if !IsRetryable(err) {
		t.Fatalf("expected IsRetryable true")
	}
	if got := RetryAfterOf(err); got != 15*time.Second {
		t.Fatalf("expected RetryAfter 15s, got %v", got)
	}
	de, ok := AsDomainError(err)
	if !ok {
		t.Fatalf("expected AsDomainError true")
	}
	if de.Remediation == "" || de.Details["account_id"] != "acc-1" || de.Details["cooldown_ms"] != int64(15000) {
		t.Fatalf("unexpected DomainError metadata: %+v", de)
	}
	if !strings.Contains(err.Error(), "acc-1") {
		t.Fatalf("unexpected Error() string: %q", err.Error())
	}

	// Non-wrapped transient sentinels report retryable.
	if !IsRetryable(ErrRateLimited) || !IsRetryable(ErrUpstreamTemporary) || IsRetryable(ErrInvalidArgument) {
		t.Fatalf("unexpected default IsRetryable behavior")
	}
}

func TestEnumsValidity(t *testing.T) {
	if !AccountStatusOnline.Valid() || AccountStatusUnspecified.Valid() {
		t.Fatalf("AccountStatus.Valid mismatch")
	}
	if !TargetKindRoom.Valid() || TargetKind("bogus").Valid() {
		t.Fatalf("TargetKind.Valid mismatch")
	}
	if !MessageKindText.Valid() || MessageKindUnspecified.Valid() {
		t.Fatalf("MessageKind.Valid mismatch")
	}
	if !ContentKindArticle.Valid() || ContentKindUnspecified.Valid() {
		t.Fatalf("ContentKind.Valid mismatch")
	}
	if !PublishStatusScheduled.Valid() || PublishStatusUnspecified.Valid() {
		t.Fatalf("PublishStatus.Valid mismatch")
	}
	if !AuthStepKindQRCode.Valid() || AuthStepKindUnspecified.Valid() {
		t.Fatalf("AuthStepKind.Valid mismatch")
	}
	if !EventControlKindCursorExpired.Valid() || EventControlKindUnspecified.Valid() {
		t.Fatalf("EventControlKind.Valid mismatch")
	}
	if !MemberRestrictionKindMute.Valid() || MemberRestrictionKindUnspecified.Valid() {
		t.Fatalf("MemberRestrictionKind.Valid mismatch")
	}
	if !FriendshipActionAccept.Valid() || FriendshipActionUnspecified.Valid() {
		t.Fatalf("FriendshipAction.Valid mismatch")
	}
	for _, k := range []MessageKind{MessageKindPat, MessageKindGroupNote, MessageKindMiniProgram, MessageKindChatHistory, MessageKindPayment} {
		if !k.Valid() {
			t.Fatalf("expected MessageKind %q valid", k)
		}
	}
	if !TypingModeTyping.Valid() || !TypingModeRecording.Valid() || TypingModeUnspecified.Valid() {
		t.Fatalf("TypingMode.Valid mismatch")
	}
	if !SubscriptionActionFollow.Valid() || !SubscriptionActionMenuClick.Valid() || SubscriptionActionUnspecified.Valid() {
		t.Fatalf("SubscriptionAction.Valid mismatch")
	}
	if !PaymentActionAcceptTransfer.Valid() || !PaymentActionRefuseTransfer.Valid() || !PaymentActionOpenRedPacket.Valid() || PaymentActionUnspecified.Valid() {
		t.Fatalf("PaymentAction.Valid mismatch")
	}
}

func TestExtrasValidationAndHelpers(t *testing.T) {
	validKeys := []string{
		"telegram.parse_mode",
		"wechat_oa.need_open_comment",
		"xhs.topic_tags",
		"x.reply_settings",
		"tiktok.privacy.level-1",
	}
	for _, k := range validKeys {
		if err := ValidateExtraKey(k); err != nil {
			t.Errorf("expected key %q valid, got %v", k, err)
		}
	}

	invalidKeys := []string{
		"",
		"parse_mode",
		".field",
		"telegram.",
		"Telegram.parse_mode",
		"123.field",
		"telegram.a..b",
		"telegram.bad key",
	}
	for _, k := range invalidKeys {
		if err := ValidateExtraKey(k); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("expected ErrInvalidArgument for %q, got %v", k, err)
		}
	}

	var ex Extras
	if err := ex.Set("telegram.parse_mode", "MarkdownV2"); err != nil {
		t.Fatalf("Set valid key: %v", err)
	}
	if err := ex.Set("telegram.silent", true); err != nil {
		t.Fatalf("Set bool: %v", err)
	}
	if err := ex.Set("telegram.thread_id", 42); err != nil {
		t.Fatalf("Set int: %v", err)
	}
	if err := ex.Set("xhs.topic_tags", []any{"golang", "society"}); err != nil {
		t.Fatalf("Set slice: %v", err)
	}
	if err := ex.Set("unqualified", "nope"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument on unqualified key, got %v", err)
	}

	if s, ok := ex.GetString("telegram.parse_mode"); !ok || s != "MarkdownV2" {
		t.Fatalf("GetString mismatch: %q %v", s, ok)
	}
	if b, ok := ex.GetBool("telegram.silent"); !ok || !b {
		t.Fatalf("GetBool mismatch: %v %v", b, ok)
	}
	if n, ok := ex.GetInt64("telegram.thread_id"); !ok || n != 42 {
		t.Fatalf("GetInt64 mismatch: %d %v", n, ok)
	}
	if tags, ok := ex.GetStringSlice("xhs.topic_tags"); !ok || len(tags) != 2 || tags[0] != "golang" {
		t.Fatalf("GetStringSlice mismatch: %v %v", tags, ok)
	}

	tg := ex.ForPlatform("telegram")
	if len(tg) != 3 || tg["parse_mode"] != "MarkdownV2" {
		t.Fatalf("ForPlatform mismatch: %+v", tg)
	}
}

func TestMediaRefThreeStatesAndLimit(t *testing.T) {
	validDigest := strings.Repeat("a1", 32)

	blob := MediaRef{BlobSHA256: validDigest, MimeType: "image/png"}
	if blob.State() != MediaRefStateBlob {
		t.Fatalf("expected blob state, got %q", blob.State())
	}
	if err := blob.Validate(); err != nil {
		t.Fatalf("valid blob failed validation: %v", err)
	}

	remote := MediaRef{RemoteURL: "https://cdn.example.com/img.jpg"}
	if remote.State() != MediaRefStateRemoteURL {
		t.Fatalf("expected remote_url state, got %q", remote.State())
	}
	if err := remote.Validate(); err != nil {
		t.Fatalf("valid remote failed validation: %v", err)
	}

	inlineOK := MediaRef{InlineBytes: make([]byte, MaxInlineMediaBytes)}
	if inlineOK.State() != MediaRefStateInline {
		t.Fatalf("expected inline state, got %q", inlineOK.State())
	}
	if err := inlineOK.Validate(); err != nil {
		t.Fatalf("exact 2 MiB inline should be valid, got %v", err)
	}

	inlineTooLarge := MediaRef{InlineBytes: make([]byte, MaxInlineMediaBytes+1)}
	if err := inlineTooLarge.Validate(); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge for >2 MiB inline, got %v", err)
	}

	// Empty or ambiguous states must fail.
	if err := (MediaRef{}).Validate(); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty MediaRef, got %v", err)
	}
	ambiguous := MediaRef{BlobSHA256: validDigest, RemoteURL: "https://example.com/a.png"}
	if err := ambiguous.Validate(); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for multi-state MediaRef, got %v", err)
	}

	// Invalid scheme or short digest must fail.
	if err := (MediaRef{RemoteURL: "file:///etc/passwd"}).Validate(); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for file:// URL, got %v", err)
	}
	if err := (MediaRef{BlobSHA256: "not-a-sha256"}).Validate(); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bad sha256, got %v", err)
	}
}

func TestModelsSummaryExpiryAndJSON(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	idem := IdempotencyRecord{
		Key:         "send:123",
		AccountID:   "acc-1",
		Operation:   "SendMessage",
		RequestHash: "abc",
		CreatedAt:   now,
		ExpiresAt:   now.Add(DefaultIdempotencyTTL),
	}
	if idem.IsExpired(now.Add(23 * time.Hour)) {
		t.Fatalf("expected record not expired at 23h")
	}
	if !idem.IsExpired(now.Add(24 * time.Hour)) {
		t.Fatalf("expected record expired at 24h boundary")
	}

	rep := capability.NewReport(capability.RuntimeBotAPI, capability.MessagingSend)
	acc := Account{
		AccountID:    "acc-1",
		ProviderID:   "mock.memory",
		Platform:     "mock",
		Status:       AccountStatusOnline,
		WriteEnabled: true,
		Cooldown:     500 * time.Millisecond,
		Capabilities: &rep,
		Extras:       Extras{"mock.seed": "1"},
	}
	raw, err := json.Marshal(acc)
	if err != nil {
		t.Fatalf("marshal Account: %v", err)
	}
	var decoded Account
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal Account: %v", err)
	}
	if decoded.AccountID != acc.AccountID || decoded.Capabilities == nil || !decoded.Capabilities.Has(capability.MessagingSend) {
		t.Fatalf("unexpected decoded Account: %+v", decoded)
	}
}

func TestPublicationAuthorFieldsAndInboundTopic(t *testing.T) {
	if EventTopicInboundPublication != "event.inbound.publication" {
		t.Fatalf("EventTopicInboundPublication = %q", EventTopicInboundPublication)
	}
	pub := Publication{
		PublicationID:   "pub-1",
		AccountID:       "acc-1",
		Platform:        "x",
		Kind:            ContentKindPost,
		Status:          PublishStatusPublished,
		AuthorID:        "11348282",
		AuthorName:      "NASA",
		AuthorHandle:    "@NASA",
		AuthorAvatarURL: "https://pbs.twimg.com/profile_images/nasa.jpg",
		Body:            "liftoff",
	}
	raw, err := json.Marshal(pub)
	if err != nil {
		t.Fatalf("marshal Publication: %v", err)
	}
	var got Publication
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal Publication: %v", err)
	}
	if got.AuthorID != pub.AuthorID || got.AuthorName != pub.AuthorName || got.AuthorHandle != pub.AuthorHandle || got.AuthorAvatarURL != pub.AuthorAvatarURL {
		t.Fatalf("author mismatch: got %+v want %+v", got, pub)
	}
}
