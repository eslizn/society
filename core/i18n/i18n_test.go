package i18n

import (
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/eslizn/society/core/scope"
)

func TestNormalizeAndFallbackChain(t *testing.T) {
	cases := map[string]string{
		"zh_cn":      "zh-CN",
		"zh":         "zh-CN",
		"zh-Hans":    "zh-CN",
		"zh-Hant":    "zh-TW",
		"zh-Hans-CN": "zh-Hans-CN",
		"en":         "en-US",
		"en_GB.UTF8": "en-GB",
		"ja":         "ja",
		"":           "",
	}
	for in, want := range cases {
		if got := NormalizeLocale(in); got != want {
			t.Errorf("NormalizeLocale(%q) = %q, want %q", in, got, want)
		}
	}

	chain := FallbackChain("zh-HK", "zh-CN")
	want := []string{"zh-HK", "zh-CN", "zh", "en-US"}
	if !slices.Equal(chain, want) {
		t.Fatalf("FallbackChain mismatch: got %v, want %v", chain, want)
	}
}

func TestCatalogRegisterLookupPluralAndDispose(t *testing.T) {
	cat := NewCatalog("zh-CN")
	if cat.DefaultLocale() != "zh-CN" || cat.Locale() != "zh-CN" {
		t.Fatalf("unexpected default locale: %q", cat.Locale())
	}

	sc := scope.NewRoot("plugin-a")
	disposeEN := cat.RegisterBundle("ui", "en-US", map[string]Entry{
		"greeting": StringEntry("Hello, {{name}}!"),
		"messages": PluralEntry("{{count}} message", "{{count}} messages"),
	})
	sc.Effect(disposeEN)

	disposeZH := cat.RegisterStrings("ui", "zh-CN", map[string]string{
		"greeting": "你好，{{name}}！",
	})
	sc.Effect(disposeZH)

	if !slices.Equal(cat.Locales(), []string{"en-US", "zh-CN"}) {
		t.Fatalf("unexpected locales: %v", cat.Locales())
	}

	if got := cat.T("zh-CN", "ui.greeting", map[string]any{"name": "Alice"}); got != "你好，Alice！" {
		t.Fatalf("unexpected zh-CN translation: %q", got)
	}
	if got := cat.Format("zh-HK", "ui.greeting", map[string]any{"name": "Bob"}); got != "你好，Bob！" {
		t.Fatalf("expected BCP-47 fallback to zh-CN, got %q", got)
	}
	if got := cat.T("en-US", "ui.messages", map[string]any{"count": 1}); got != "1 message" {
		t.Fatalf("expected singular pluralization, got %q", got)
	}
	if got := cat.T("en-US", "ui.messages", map[string]any{"count": 3}); got != "3 messages" {
		t.Fatalf("expected plural form, got %q", got)
	}
	if got := cat.T("zh-CN", "ui.messages", map[string]any{"count": 2}); got != "2 messages" {
		t.Fatalf("expected fallback to en-US plural entry, got %q", got)
	}

	if _, ok := cat.Lookup("en-US", "ui.greeting"); !ok {
		t.Fatalf("expected Lookup hit")
	}
	if !cat.Has("zh-CN", "ui.greeting") {
		t.Fatalf("expected Has hit")
	}

	// Dispose via Scope LIFO cleanup.
	sc.Close()
	if cat.Has("zh-CN", "ui.greeting") || cat.Has("en-US", "ui.messages") {
		t.Fatalf("expected all registered bundles removed after Scope.Close")
	}
	if got := cat.T("en-US", "ui.greeting", map[string]any{"name": "Alice"}); got != "ui.greeting" {
		t.Fatalf("expected key fallback after dispose, got %q", got)
	}
}

func TestCatalogNegotiate(t *testing.T) {
	cat := NewCatalog("en-US")
	cat.RegisterStrings("core", "en-US", map[string]string{"ok": "OK"})
	cat.RegisterStrings("core", "zh-CN", map[string]string{"ok": "确定"})

	if got := cat.Negotiate("fr-FR;q=0.9, zh-CN;q=0.8, en-US;q=0.5"); got != "zh-CN" {
		t.Fatalf("expected zh-CN, got %q", got)
	}
	if got := cat.Negotiate("zh-CN", "en-GB"); got != "en-US" {
		t.Fatalf("expected preferred en-GB to match en-US, got %q", got)
	}
	if got := cat.Negotiate("de-DE"); got != "en-US" {
		t.Fatalf("expected default en-US, got %q", got)
	}
}

func TestTextResolveAndJSON(t *testing.T) {
	cat := NewCatalog("en-US")
	cat.RegisterStrings("nav", "zh-CN", map[string]string{"home": "首页 {{user}}"})
	cat.RegisterStrings("nav", "en-US", map[string]string{"home": "Home {{user}}"})

	lit := Literal("Hello {{x}}")
	lit.Args = map[string]any{"x": "World"}
	if got := lit.Resolve(cat, "zh-CN"); got != "Hello World" {
		t.Fatalf("unexpected literal resolve: %q", got)
	}

	keyed := T("nav.home", "user", "Ada")
	if got := keyed.Resolve(cat, "zh-CN"); got != "首页 Ada" {
		t.Fatalf("unexpected keyed resolve: %q", got)
	}
	if got := keyed.Resolve(cat, "en-US"); got != "Home Ada" {
		t.Fatalf("unexpected keyed resolve en-US: %q", got)
	}

	inline := Inline(map[string]string{"zh_cn": "账号", "en": "Account"})
	if got := inline.Resolve(cat, "zh-CN"); got != "账号" {
		t.Fatalf("unexpected inline zh-CN resolve: %q", got)
	}
	if got := inline.Resolve(cat, "en-GB"); got != "Account" {
		t.Fatalf("unexpected inline en-GB resolve: %q", got)
	}

	// JSON round-trip checks.
	raw, err := json.Marshal(keyed)
	if err != nil {
		t.Fatalf("marshal keyed: %v", err)
	}
	var decoded Text
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal keyed: %v", err)
	}
	if decoded.Key != "nav.home" || decoded.Args["user"] != "Ada" {
		t.Fatalf("unexpected decoded keyed text: %+v", decoded)
	}

	// Shorthand "$t:nav.home".
	var short Text
	if err := json.Unmarshal([]byte(`"$t:nav.home"`), &short); err != nil {
		t.Fatalf("unmarshal shorthand: %v", err)
	}
	if short.Key != "nav.home" {
		t.Fatalf("expected key nav.home, got %+v", short)
	}

	// Inline map unmarshal.
	var inl Text
	if err := json.Unmarshal([]byte(`{"zh-CN":"主页","en-US":"Home"}`), &inl); err != nil {
		t.Fatalf("unmarshal inline: %v", err)
	}
	if inl.Resolve(cat, "zh-CN") != "主页" {
		t.Fatalf("expected 主页, got %q", inl.Resolve(cat, "zh-CN"))
	}
}

func TestCatalogConcurrency(t *testing.T) {
	cat := NewCatalog("en-US")
	var wg sync.WaitGroup
	const n = 24
	wg.Add(n * 2)
	for i := range n {
		go func(idx int) {
			defer wg.Done()
			dispose := cat.RegisterStrings("dyn", "en-US", map[string]string{"k": "v"})
			_ = cat.T("en-US", "dyn.k", nil)
			if idx%2 == 0 {
				dispose()
			}
		}(i)
		go func() {
			defer wg.Done()
			_ = cat.T("zh-CN", "dyn.k", nil)
			_ = cat.Locales()
		}()
	}
	wg.Wait()
}
