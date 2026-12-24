package i18n

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
)

// Text is a polymorphic localizable string supporting:
//  1. Plain literal text ("Hello")
//  2. Catalog key lookup ({"$t": "ui.nav.home", "args": {"name": "Alice"}} or "$t:ui.nav.home")
//  3. Inline multi-locale map ({"zh-CN": "首页", "en-US": "Home"})
type Text struct {
	Literal string
	Key     string
	Args    map[string]any
	Locales map[string]string
}

// S wraps a plain literal string.
func S(literal string) Text {
	return Text{Literal: literal}
}

// Literal wraps a plain literal string (alias for S).
func Literal(literal string) Text {
	return S(literal)
}

// T references a catalog key with optional named interpolation arguments.
func T(key string, args ...any) Text {
	t := Text{Key: key}
	if len(args) == 1 {
		if m, ok := args[0].(map[string]any); ok {
			t.Args = maps.Clone(m)
			return t
		}
	}
	if len(args) >= 2 {
		m := make(map[string]any, len(args)/2)
		for i := 0; i+1 < len(args); i += 2 {
			k, ok := args[i].(string)
			if !ok {
				k = fmt.Sprint(args[i])
			}
			m[k] = args[i+1]
		}
		t.Args = m
	}
	return t
}

// L wraps inline locale->text translations.
func L(locales map[string]string) Text {
	norm := make(map[string]string, len(locales))
	for k, v := range locales {
		if nk := NormalizeLocale(k); nk != "" {
			norm[nk] = v
		}
	}
	return Text{Locales: norm}
}

// Inline wraps inline locale->text translations (alias for L).
func Inline(locales map[string]string) Text {
	return L(locales)
}

// IsZero reports whether t contains no text, key, or locale map.
func (t Text) IsZero() bool {
	return t.Literal == "" && t.Key == "" && len(t.Locales) == 0
}

// Resolve evaluates t for locale using cat.
func (t Text) Resolve(cat *Catalog, locale string) string {
	if len(t.Locales) > 0 {
		defLoc := DefaultLocale
		if cat != nil {
			defLoc = cat.DefaultLocale()
		}
		for _, loc := range FallbackChain(locale, defLoc) {
			if val, ok := t.Locales[loc]; ok {
				return interpolate(val, t.Args)
			}
		}
		for _, val := range t.Locales {
			return interpolate(val, t.Args)
		}
	}
	if t.Key != "" {
		fb := t.Literal
		if fb == "" {
			fb = t.Key
		}
		return cat.TFallback(locale, t.Key, fb, t.Args)
	}
	return interpolate(t.Literal, t.Args)
}

// MarshalJSON encodes Text into its compact polymorphic JSON representation.
func (t Text) MarshalJSON() ([]byte, error) {
	if len(t.Locales) > 0 {
		return json.Marshal(t.Locales)
	}
	if t.Key != "" {
		obj := map[string]any{"$t": t.Key}
		if len(t.Args) > 0 {
			obj["args"] = t.Args
		}
		return json.Marshal(obj)
	}
	return json.Marshal(t.Literal)
}

// UnmarshalJSON decodes literal strings, "$t:key" shorthand, {"$t":..., "args":...},
// or inline locale maps {"zh-CN": ..., "en-US": ...}.
func (t *Text) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*t = Text{}
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		if strings.HasPrefix(s, "$t:") {
			*t = Text{Key: strings.TrimPrefix(s, "$t:")}
			return nil
		}
		*t = Text{Literal: s}
		return nil
	}
	if trimmed[0] == '{' {
		var raw map[string]any
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		if keyVal, ok := raw["$t"]; ok {
			keyStr, ok := keyVal.(string)
			if !ok {
				return fmt.Errorf("i18n.Text: $t must be a string")
			}
			out := Text{Key: keyStr}
			if fb, ok := raw["fallback"].(string); ok {
				out.Literal = fb
			}
			if argsRaw, ok := raw["args"].(map[string]any); ok {
				out.Args = argsRaw
			}
			*t = out
			return nil
		}
		locs := make(map[string]string, len(raw))
		for k, v := range raw {
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("i18n.Text: locale %q value must be a string", k)
			}
			if nk := NormalizeLocale(k); nk != "" {
				locs[nk] = s
			}
		}
		*t = Text{Locales: locs}
		return nil
	}
	return fmt.Errorf("i18n.Text: unsupported JSON value %s", trimmed)
}
