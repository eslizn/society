package domain

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"strings"
)

// Extras stores platform-specific extension attributes under strict
// "<platform>.<field>" namespaced keys so core domain structs remain clean.
type Extras map[string]any

// ValidateExtraKey checks that key follows the "<platform>.<field>" format:
//   - platform prefix must start with [a-z] and contain only [a-z0-9_]
//   - field suffix must be non-empty, contain no empty dot-segments, and use [a-zA-Z0-9_.-]
func ValidateExtraKey(key string) error {
	platform, field, ok := strings.Cut(key, ".")
	if !ok || platform == "" || field == "" {
		return WrapError(ErrInvalidArgument, fmt.Sprintf("extra key %q must follow <platform>.<field> namespace format", key))
	}
	if !isValidPlatformPrefix(platform) {
		return WrapError(ErrInvalidArgument, fmt.Sprintf("extra key %q has invalid platform prefix %q", key, platform))
	}
	if !isValidExtraField(field) {
		return WrapError(ErrInvalidArgument, fmt.Sprintf("extra key %q has invalid field suffix %q", key, field))
	}
	return nil
}

func isValidPlatformPrefix(s string) bool {
	if len(s) == 0 {
		return false
	}
	if s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func isValidExtraField(s string) bool {
	if len(s) == 0 || s[0] == '.' || s[len(s)-1] == '.' {
		return false
	}
	prevDot := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' {
			if prevDot {
				return false
			}
			prevDot = true
			continue
		}
		prevDot = false
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// Validate verifies that every key in e satisfies ValidateExtraKey.
func (e Extras) Validate() error {
	for k := range e {
		if err := ValidateExtraKey(k); err != nil {
			return err
		}
	}
	return nil
}

// Clone returns an isolated copy of e.
func (e Extras) Clone() Extras {
	if len(e) == 0 {
		return nil
	}
	return cloneContainers(e).(Extras)
}

// Set validates key and stores val into e.
func (e *Extras) Set(key string, val any) error {
	if err := ValidateExtraKey(key); err != nil {
		return err
	}
	if *e == nil {
		*e = make(Extras)
	}
	(*e)[key] = val
	return nil
}

// Get returns the raw value for key.
func (e Extras) Get(key string) (any, bool) {
	if len(e) == 0 {
		return nil, false
	}
	v, ok := e[key]
	return v, ok
}

// GetString returns the string value for key if present and of type string.
func (e Extras) GetString(key string) (string, bool) {
	v, ok := e.Get(key)
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

// GetBool returns the bool value for key if present and of type bool.
func (e Extras) GetBool(key string) (bool, bool) {
	v, ok := e.Get(key)
	if !ok {
		return false, false
	}
	b, ok := v.(bool)
	return b, ok
}

// GetInt64 returns an int64 value for key, converting common numeric types.
func (e Extras) GetInt64(key string) (int64, bool) {
	v, ok := e.Get(key)
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint:
		if uint64(n) > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		if n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case float32:
		return int64(n), true
	case float64:
		return int64(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i, true
		}
		if f, err := n.Float64(); err == nil && f == math.Trunc(f) && f >= math.MinInt64 && f <= math.MaxInt64 {
			return int64(f), true
		}
		return 0, false
	default:
		return 0, false
	}
}

// GetFloat64 returns a float64 value for key, converting common numeric types.
func (e Extras) GetFloat64(key string) (float64, bool) {
	v, ok := e.Get(key)
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint8:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

// GetStringSlice returns a []string value for key, converting []any of strings
// produced by JSON unmarshaling.
func (e Extras) GetStringSlice(key string) ([]string, bool) {
	v, ok := e.Get(key)
	if !ok {
		return nil, false
	}
	switch arr := v.(type) {
	case []string:
		out := make([]string, len(arr))
		copy(out, arr)
		return out, true
	case []any:
		out := make([]string, 0, len(arr))
		for _, item := range arr {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	default:
		return nil, false
	}
}

// Merge returns a new Extras containing e overlaid with other.
func (e Extras) Merge(other Extras) Extras {
	if len(e) == 0 && len(other) == 0 {
		return nil
	}
	out := make(Extras, len(e)+len(other))
	maps.Copy(out, e)
	maps.Copy(out, other)
	return out
}

// ForPlatform extracts all entries under "<platform>." with the prefix stripped.
func (e Extras) ForPlatform(platform string) map[string]any {
	if len(e) == 0 || platform == "" {
		return nil
	}
	prefix := platform + "."
	var out map[string]any
	for k, v := range e {
		if field, ok := strings.CutPrefix(k, prefix); ok {
			if out == nil {
				out = make(map[string]any)
			}
			out[field] = v
		}
	}
	return out
}
