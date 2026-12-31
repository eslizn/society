package domain

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
)

func TestSubjectRefValidation(t *testing.T) {
	for _, ok := range []SubjectRef{
		SelfSubject(),
		FeedSubject("watch"),
		FeedSubject(""),
		UserSubject("u1"),
		ShopSubject("s1"),
		SymbolSubject("SH600519"),
		WorkSubject("movie:1292052"),
		PublicationSubject("p1", "xsec-123"),
		MessageSubject("c1", "m1"),
		CommentSubject("p1", "cm1"),
		DraftSubject("d1"),
	} {
		if err := ok.Validate(); err != nil {
			t.Errorf("expected valid SubjectRef %+v, got %v", ok, err)
		}
	}
	if err := (SubjectRef{Kind: "bogus"}).Validate(); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for unknown kind, got %v", err)
	}
	if err := (SubjectRef{Kind: SubjectShop}).Validate(); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty shop id, got %v", err)
	}
	if err := (SubjectRef{Kind: SubjectWork}).Validate(); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty work id, got %v", err)
	}
}

func TestMediaRefFourStates(t *testing.T) {
	validDigest := strings.Repeat("a", 64)
	cases := []MediaRef{
		{BlobSHA256: validDigest},
		{RemoteURL: "https://example.com/a.jpg"},
		{InlineBytes: []byte("abc")},
		{ProviderMediaID: "media-id-1"},
	}
	for _, m := range cases {
		if err := m.Validate(); err != nil {
			t.Errorf("expected valid MediaRef %+v, got %v", m, err)
		}
	}
	if !(MediaRef{BlobSHA256: validDigest}).NeedsUpload() || !(MediaRef{InlineBytes: []byte("x")}).NeedsUpload() {
		t.Fatal("blob and inline must report NeedsUpload=true")
	}
	if (MediaRef{ProviderMediaID: "id"}).NeedsUpload() || (MediaRef{RemoteURL: "https://example.com/a.jpg"}).NeedsUpload() {
		t.Fatal("provider_id and remote_url must report NeedsUpload=false")
	}
	if err := (MediaRef{BlobSHA256: validDigest, ProviderMediaID: "x"}).Validate(); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected exclusivity error, got %v", err)
	}
	if err := (MediaRef{InlineBytes: make([]byte, MaxInlineMediaBytes+1)}).Validate(); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge, got %v", err)
	}
}

func TestAccountCloneAndEffectiveCooldown(t *testing.T) {
	now := time.Now()
	acc := Account{
		AccountID: "a1",
		Cooldown:  2 * time.Second,
		BucketCooldowns: map[capability.CooldownBucket]time.Duration{
			capability.CooldownBucketPublic: 10 * time.Second,
		},
		CoolingDownUntil: map[capability.CooldownBucket]time.Time{
			capability.CooldownBucketPublic: now.Add(10 * time.Second),
		},
		Config: map[string]any{"nested": map[string]any{"k": "v"}},
	}
	cp := acc.Clone()
	cp.BucketCooldowns[capability.CooldownBucketPublic] = time.Minute
	cp.CoolingDownUntil[capability.CooldownBucketInteractive] = now
	if acc.EffectiveCooldown(capability.CooldownBucketPublic) != 10*time.Second {
		t.Fatal("clone mutated source BucketCooldowns")
	}
	if acc.EffectiveCooldown(capability.CooldownBucketInteractive) != 2*time.Second {
		t.Fatal("expected interactive fallback to Account.Cooldown")
	}
	if acc.EffectiveCooldown(capability.CooldownBucketNone) != 0 {
		t.Fatal("CooldownBucketNone must always have 0 cooldown")
	}
}
