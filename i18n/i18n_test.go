package i18n

import (
	"context"
	"errors"
	"testing"
)

func TestNormalizePreference(t *testing.T) {
	tests := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"", PreferenceAuto, true},
		{"  ", PreferenceAuto, true},
		{"auto", PreferenceAuto, true},
		{"AUTO", PreferenceAuto, true},
		{"en", string(LocaleEN), true},
		{"en-US", string(LocaleEN), true},
		{"en_GB", string(LocaleEN), true},
		{"zh", string(LocaleZhCN), true},
		{"zh-CN", string(LocaleZhCN), true},
		{"zh_Hans_CN", string(LocaleZhCN), true},
		{"zh-TW", string(LocaleZhCN), true},
		{"zh-HK", string(LocaleZhCN), true},
		{"ja-JP", "", false},
		{"fr", "", false},
		{"unknown", "", false},
	}

	for _, tc := range tests {
		got, ok := NormalizePreference(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Errorf("NormalizePreference(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestParseAcceptLanguage(t *testing.T) {
	tests := []struct {
		header string
		want   Locale
	}{
		{"", LocaleEN},
		{"   ", LocaleEN},
		{"zh-CN,zh;q=0.9,en;q=0.8", LocaleZhCN},
		{"en-US,en;q=0.9,zh-CN;q=0.8", LocaleEN},
		{"fr-FR,fr;q=0.9,zh-HK;q=0.7,en;q=0.5", LocaleZhCN},
		{"ja-JP,ja;q=0.9,ko;q=0.8", LocaleEN},
		{"zh-CN;q=0,en;q=0.5", LocaleEN},
		{"zh-CN;q=0", LocaleEN},
		{"en;q=0.8,zh-TW;q=0.9", LocaleZhCN},
		{"zh_CN;q=0.9,en_US;q=0.8", LocaleZhCN},
		{"zh-CN;q=invalid,en;q=0.5", LocaleEN},
		{"zh-CN;q=1.5,en;q=0.5", LocaleEN},
		{"zh-CN;q=0.8,en;q=0.8", LocaleZhCN},
		{"en;q=0.8,zh-CN;q=0.8", LocaleEN},
		{"*,ja;q=0.9", LocaleEN},
	}

	for _, tc := range tests {
		if got := ParseAcceptLanguage(tc.header); got != tc.want {
			t.Errorf("ParseAcceptLanguage(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}

func TestResolve(t *testing.T) {
	autoZH := Resolve(PreferenceAuto, "zh-CN,zh;q=0.9,en;q=0.8")
	if autoZH.Locale != LocaleZhCN || autoZH.Preference != PreferenceAuto || autoZH.Detected != LocaleZhCN || autoZH.Fallback != LocaleEN {
		t.Fatalf("unexpected autoZH state: %+v", autoZH)
	}

	autoFallback := Resolve("", "ja-JP,ja;q=0.9")
	if autoFallback.Locale != LocaleEN || autoFallback.Preference != PreferenceAuto || autoFallback.Detected != LocaleEN {
		t.Fatalf("unexpected autoFallback state: %+v", autoFallback)
	}

	explicitEN := Resolve("en", "zh-CN,zh;q=0.9")
	if explicitEN.Locale != LocaleEN || explicitEN.Preference != string(LocaleEN) || explicitEN.Detected != LocaleZhCN {
		t.Fatalf("unexpected explicitEN state: %+v", explicitEN)
	}

	explicitZH := Resolve("zh-CN", "en-US,en;q=0.9")
	if explicitZH.Locale != LocaleZhCN || explicitZH.Preference != string(LocaleZhCN) || explicitZH.Detected != LocaleEN {
		t.Fatalf("unexpected explicitZH state: %+v", explicitZH)
	}

	invalidPref := Resolve("de-DE", "zh-CN")
	if invalidPref.Locale != LocaleZhCN || invalidPref.Preference != PreferenceAuto {
		t.Fatalf("invalid stored preference should fall back to auto: %+v", invalidPref)
	}
}

func TestContextAndTranslationFallback(t *testing.T) {
	if got := From(context.Background()); got != LocaleEN {
		t.Fatalf("default locale = %q, want %q", got, LocaleEN)
	}

	zhCtx := WithLocale(context.Background(), LocaleZhCN)
	if got := Text(zhCtx, "Welcome"); got != "欢迎" {
		t.Fatalf("Text(zh-CN, Welcome) = %q, want 欢迎", got)
	}
	if got := Text(zhCtx, "An untranslated phrase"); got != "An untranslated phrase" {
		t.Fatalf("untranslated phrase should fall back to English, got %q", got)
	}
	if got := TextL(LocaleEN, "Welcome"); got != "Welcome" {
		t.Fatalf("TextL(en, Welcome) = %q, want Welcome", got)
	}
	if got := FormatL(LocaleZhCN, "Chat %d", 42); got != "会话 42" {
		t.Fatalf("FormatL(zh-CN, Chat %%d, 42) = %q, want 会话 42", got)
	}
	if got := TranslateError(zhCtx, errors.New("Bot not found")); got == "" {
		t.Fatal("TranslateError returned empty string")
	}
	if got := TranslateError(zhCtx, nil); got != "" {
		t.Fatalf("TranslateError(nil) = %q, want empty", got)
	}
}
