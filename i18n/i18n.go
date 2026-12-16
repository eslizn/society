// Package i18n resolves per-request locales (English and Simplified Chinese)
// from user preferences and Accept-Language headers, defaulting to auto with
// English as the fallback.
package i18n

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type Locale string

const (
	LocaleEN   Locale = "en"
	LocaleZhCN Locale = "zh-CN"

	PreferenceAuto = "auto"
	Endpoint       = "/preferences/locale"
	CookieName     = "locale"
)

// State carries the resolved locale metadata shared with Inertia pages and views.
type State struct {
	Locale     Locale `json:"locale"`
	Preference string `json:"preference"`
	Detected   Locale `json:"detected"`
	Fallback   Locale `json:"fallback"`
	Endpoint   string `json:"endpoint"`
}

type contextKey struct{}

// NormalizePreference validates and canonicalizes a user locale preference.
// Empty string maps to "auto"; "zh" and "zh-*" map to "zh-CN"; "en" and "en-*" map to "en".
func NormalizePreference(raw string) (string, bool) {
	cleaned := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "_", "-")))
	switch {
	case cleaned == "" || cleaned == PreferenceAuto:
		return PreferenceAuto, true
	case cleaned == "en" || strings.HasPrefix(cleaned, "en-"):
		return string(LocaleEN), true
	case cleaned == "zh" || strings.HasPrefix(cleaned, "zh-"):
		return string(LocaleZhCN), true
	default:
		return "", false
	}
}

// ParseAcceptLanguage picks the highest-priority supported locale from an HTTP
// Accept-Language header (RFC 9110 weighted list), falling back to English.
func ParseAcceptLanguage(header string) Locale {
	if strings.TrimSpace(header) == "" {
		return LocaleEN
	}

	type candidate struct {
		locale Locale
		q      float64
		order  int
	}

	var matched []candidate
	order := 0
	for part := range strings.SplitSeq(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		tag, rest, hasParams := strings.Cut(part, ";")
		tag = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(tag, "_", "-")))
		if tag == "" {
			continue
		}

		q := 1.0
		if hasParams {
			for param := range strings.SplitSeq(rest, ";") {
				k, v, ok := strings.Cut(strings.TrimSpace(param), "=")
				if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
					continue
				}
				parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				if err != nil || parsed < 0 || parsed > 1 {
					q = -1
				} else {
					q = parsed
				}
				break
			}
		}
		if q <= 0 {
			continue
		}

		var locale Locale
		switch {
		case tag == "zh" || strings.HasPrefix(tag, "zh-"):
			locale = LocaleZhCN
		case tag == "en" || strings.HasPrefix(tag, "en-"):
			locale = LocaleEN
		default:
			continue
		}

		matched = append(matched, candidate{locale: locale, q: q, order: order})
		order++
	}

	if len(matched) == 0 {
		return LocaleEN
	}

	slices.SortStableFunc(matched, func(a, b candidate) int {
		if c := cmp.Compare(b.q, a.q); c != 0 {
			return c
		}

		return cmp.Compare(a.order, b.order)
	})

	return matched[0].locale
}

// Resolve computes the active locale state from a stored preference and Accept-Language header.
func Resolve(preference, acceptLanguage string) State {
	detected := ParseAcceptLanguage(acceptLanguage)
	pref, ok := NormalizePreference(preference)
	if !ok {
		pref = PreferenceAuto
	}

	resolved := detected
	switch pref {
	case string(LocaleEN):
		resolved = LocaleEN
	case string(LocaleZhCN):
		resolved = LocaleZhCN
	}

	return State{
		Locale:     resolved,
		Preference: pref,
		Detected:   detected,
		Fallback:   LocaleEN,
		Endpoint:   Endpoint,
	}
}

func WithState(ctx context.Context, state State) context.Context {
	return context.WithValue(ctx, contextKey{}, state)
}

func WithLocale(ctx context.Context, locale Locale) context.Context {
	if locale != LocaleZhCN {
		locale = LocaleEN
	}

	return WithState(ctx, State{
		Locale:     locale,
		Preference: string(locale),
		Detected:   locale,
		Fallback:   LocaleEN,
		Endpoint:   Endpoint,
	})
}

func StateFrom(ctx context.Context) State {
	if ctx != nil {
		if state, ok := ctx.Value(contextKey{}).(State); ok && state.Locale != "" {
			return state
		}
	}

	return State{
		Locale:     LocaleEN,
		Preference: PreferenceAuto,
		Detected:   LocaleEN,
		Fallback:   LocaleEN,
		Endpoint:   Endpoint,
	}
}

func From(ctx context.Context) Locale {
	return StateFrom(ctx).Locale
}

// Text translates a canonical English phrase to the context's active locale,
// falling back to English when untranslated.
func Text(ctx context.Context, en string) string {
	return TextL(From(ctx), en)
}

// TextL translates a canonical English phrase to the given locale, falling back to English.
func TextL(locale Locale, en string) string {
	if locale == LocaleZhCN {
		if translated, ok := zhCNPhrases[en]; ok {
			return translated
		}
	}

	return en
}

// Format translates a canonical English fmt format string for the context's locale and formats args.
func Format(ctx context.Context, enFormat string, args ...any) string {
	return FormatL(From(ctx), enFormat, args...)
}

// FormatL translates a canonical English fmt format string for the given locale and formats args.
func FormatL(locale Locale, enFormat string, args ...any) string {
	return fmt.Sprintf(TextL(locale, enFormat), args...)
}

// TranslateError translates a known canonical error message if present, preserving unknown details.
func TranslateError(ctx context.Context, err error) string {
	if err == nil {
		return ""
	}

	return Text(ctx, err.Error())
}
