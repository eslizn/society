package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// injectExtraDefaults populates missing/nil ExtraSchema.Default values into a
// cloned Extras map without mutating caller state.
func injectExtraDefaults(extras domain.Extras, schemas []provider.ExtraSchema, scope string) domain.Extras {
	if len(schemas) == 0 {
		return extras
	}
	var out domain.Extras
	for _, s := range schemas {
		if s.Key == "" || s.Default == nil {
			continue
		}
		if s.Scope != "" && s.Scope != scope {
			continue
		}
		if extras != nil {
			if v, ok := extras[s.Key]; ok && v != nil {
				continue
			}
		}
		if out == nil {
			out = extras.Clone()
			if out == nil {
				out = make(domain.Extras)
			}
		}
		out[s.Key] = s.Default
	}
	if out != nil {
		return out
	}
	return extras
}

func validateExtrasForScope(extras domain.Extras, schemas []provider.ExtraSchema, scope string) error {
	if err := extras.Validate(); err != nil {
		return err
	}
	if len(schemas) == 0 {
		return nil
	}
	for _, s := range schemas {
		if s.Scope != "" && s.Scope != scope {
			continue
		}
		if s.Key == "" {
			continue
		}
		val, present := extras[s.Key]
		if !present || val == nil {
			if s.Required {
				return domain.WrapError(
					domain.ErrInvalidArgument,
					fmt.Sprintf("missing required extra %q for scope %q", s.Key, scope),
					domain.WithRemediation(fmt.Sprintf("provide extras[%q] matching type %s", s.Key, schemaTypeLabel(s.Type))),
					domain.WithDetail("key", s.Key),
					domain.WithDetail("scope", scope),
				)
			}
			continue
		}
		if s.Required {
			if str, ok := val.(string); ok && strings.TrimSpace(str) == "" {
				return domain.WrapError(
					domain.ErrInvalidArgument,
					fmt.Sprintf("required extra %q for scope %q cannot be empty", s.Key, scope),
					domain.WithDetail("key", s.Key),
					domain.WithDetail("scope", scope),
				)
			}
		}
		if s.Type != "" {
			if err := validateExtraValueType(s.Key, scope, s.Type, val); err != nil {
				return err
			}
		}
		if len(s.Enum) > 0 && !matchesEnum(val, s.Enum) {
			return domain.WrapError(
				domain.ErrInvalidArgument,
				fmt.Sprintf("extra %q value %v is not in allowed enum %v", s.Key, val, s.Enum),
				domain.WithDetail("key", s.Key),
				domain.WithDetail("scope", scope),
			)
		}
	}
	return nil
}

func schemaTypeLabel(t string) string {
	if t == "" {
		return "any"
	}
	return t
}

func validateExtraValueType(key, scope, want string, val any) error {
	ok := false
	switch strings.ToLower(strings.TrimSpace(want)) {
	case "string":
		_, ok = val.(string)
	case "boolean":
		_, ok = val.(bool)
	case "integer":
		ok = isIntegerValue(val)
	case "number":
		ok = isNumberValue(val)
	case "array":
		rv := reflect.ValueOf(val)
		ok = rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array
	case "object":
		if _, isExtras := val.(domain.Extras); isExtras {
			ok = true
		} else {
			rv := reflect.ValueOf(val)
			ok = rv.Kind() == reflect.Map && rv.Type().Key().Kind() == reflect.String
		}
	default:
		ok = true
	}
	if !ok {
		return domain.WrapError(
			domain.ErrInvalidArgument,
			fmt.Sprintf("extra %q for scope %q expects %s, got %T", key, scope, want, val),
			domain.WithDetail("key", key),
			domain.WithDetail("scope", scope),
		)
	}
	return nil
}

func isIntegerValue(val any) bool {
	switch v := val.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case float32:
		f := float64(v)
		return !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f
	case float64:
		return !math.IsNaN(v) && !math.IsInf(v, 0) && math.Trunc(v) == v
	case json.Number:
		_, err := v.Int64()
		return err == nil
	default:
		return false
	}
}

func isNumberValue(val any) bool {
	switch v := val.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case float32:
		f := float64(v)
		return !math.IsNaN(f) && !math.IsInf(f, 0)
	case float64:
		return !math.IsNaN(v) && !math.IsInf(v, 0)
	case json.Number:
		f, err := v.Float64()
		return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return false
	}
}

func asFloat64(val any) (float64, bool) {
	switch v := val.(type) {
	case int:
		return float64(v), true
	case int8:
		return float64(v), true
	case int16:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint8:
		return float64(v), true
	case uint16:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	case float32:
		return float64(v), true
	case float64:
		return v, true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func matchesEnum(val any, enum []any) bool {
	if vf, vok := asFloat64(val); vok {
		for _, candidate := range enum {
			if cf, cok := asFloat64(candidate); cok && vf == cf {
				return true
			}
		}
		return false
	}
	for _, candidate := range enum {
		if reflect.DeepEqual(val, candidate) {
			return true
		}
	}
	return false
}
