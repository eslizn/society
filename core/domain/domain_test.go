package domain

import (
	"encoding/json"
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

func TestExtrasNumericGetters(t *testing.T) {
	ex := Extras{
		"demo.i16":  int16(12),
		"demo.u":    uint(34),
		"demo.u64":  uint64(56),
		"demo.f32":  float32(7.0),
		"demo.jint": json.Number("89"),
		"demo.jflt": json.Number("12.0"),
		"demo.jdec": json.Number("12.5"),
		"demo.over": uint64(1) << 63,
	}
	for _, tc := range []struct {
		key  string
		want int64
		ok   bool
	}{
		{"demo.i16", 12, true},
		{"demo.u", 34, true},
		{"demo.u64", 56, true},
		{"demo.f32", 7, true},
		{"demo.jint", 89, true},
		{"demo.jflt", 12, true},
		{"demo.jdec", 0, false},
		{"demo.over", 0, false},
	} {
		got, ok := ex.GetInt64(tc.key)
		if ok != tc.ok || got != tc.want {
			t.Errorf("GetInt64(%q) = (%d, %v), want (%d, %v)", tc.key, got, ok, tc.want, tc.ok)
		}
	}
	if f, ok := ex.GetFloat64("demo.jdec"); !ok || f != 12.5 {
		t.Fatalf("GetFloat64(demo.jdec) = (%v, %v), want (12.5, true)", f, ok)
	}
	if f, ok := ex.GetFloat64("demo.i16"); !ok || f != 12 {
		t.Fatalf("GetFloat64(demo.i16) = (%v, %v), want (12, true)", f, ok)
	}
}
