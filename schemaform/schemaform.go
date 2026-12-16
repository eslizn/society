// Package schemaform defines a capability-aware declarative form schema used
// both to render dynamic Filament-style plugin pages and to validate incoming
// configurations on the server.
package schemaform

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"app/i18n"
)

type FieldType string

const (
	FieldToggle        FieldType = "toggle"
	FieldText          FieldType = "text"
	FieldTextarea      FieldType = "textarea"
	FieldNumber        FieldType = "number"
	FieldSelect        FieldType = "select"
	FieldMultiSelect   FieldType = "multi_select"
	FieldCheckboxCards FieldType = "checkbox_cards"
	FieldTags          FieldType = "tags"
	FieldTargetPicker  FieldType = "target_picker"
	FieldAccountPicker FieldType = "account_picker"
	FieldRepeater      FieldType = "repeater"
)

// Condition controls conditional field visibility based on a sibling field value.
type Condition struct {
	Field  string `json:"field"`
	Equals any    `json:"equals,omitempty"`
	In     []any  `json:"in,omitempty"`
}

// Option describes one selectable option for select/multi-select/picker fields.
type Option struct {
	Value          string `json:"value"`
	Label          string `json:"label"`
	Description    string `json:"description,omitempty"`
	Icon           string `json:"icon,omitempty"`
	Disabled       bool   `json:"disabled,omitempty"`
	DisabledReason string `json:"disabled_reason,omitempty"`
}

// Field describes one form input or non-nested repeater rule list.
type Field struct {
	Key            string     `json:"key"`
	Type           FieldType  `json:"type"`
	Label          string     `json:"label"`
	Description    string     `json:"description,omitempty"`
	Placeholder    string     `json:"placeholder,omitempty"`
	Required       bool       `json:"required,omitempty"`
	Default        any        `json:"default,omitempty"`
	Options        []Option   `json:"options,omitempty"`
	ItemFields     []Field    `json:"item_fields,omitempty"`
	ItemLabel      string     `json:"item_label,omitempty"`
	VisibleWhen    *Condition `json:"visible_when,omitempty"`
	Disabled       bool       `json:"disabled,omitempty"`
	DisabledReason string     `json:"disabled_reason,omitempty"`
	Min            *int       `json:"min,omitempty"`
	Max            *int       `json:"max,omitempty"`
	MaxItems       *int       `json:"max_items,omitempty"`
}

// Section groups related fields into one Filament card section.
type Section struct {
	Key         string  `json:"key"`
	Title       string  `json:"title"`
	Description string  `json:"description,omitempty"`
	Icon        string  `json:"icon,omitempty"`
	Fields      []Field `json:"fields"`
}

// Schema is the full configuration form definition for a plugin.
type Schema struct {
	Sections []Section `json:"sections"`
}

func (s Schema) allFields() []Field {
	var fields []Field
	for _, section := range s.Sections {
		fields = append(fields, section.Fields...)
	}

	return fields
}

// Defaults returns the canonical default value map for every field in schema.
func Defaults(schema Schema) map[string]any {
	return defaultsForFields(schema.allFields())
}

func defaultsForFields(fields []Field) map[string]any {
	out := make(map[string]any, len(fields))
	for _, field := range fields {
		out[field.Key] = defaultForField(field)
	}

	return out
}

func defaultForField(field Field) any {
	if field.Default != nil {
		return cloneValue(field.Default)
	}

	switch field.Type {
	case FieldToggle:
		return false
	case FieldNumber:
		return 0
	case FieldMultiSelect, FieldCheckboxCards, FieldTags:
		return []string{}
	case FieldRepeater:
		return []map[string]any{}
	default:
		return ""
	}
}

func cloneValue(v any) any {
	switch typed := v.(type) {
	case []string:
		return slices.Clone(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneValue(item)
		}

		return out
	case []map[string]any:
		out := make([]map[string]any, len(typed))
		for i, item := range typed {
			out[i] = cloneMap(item)
		}

		return out
	case map[string]any:
		return cloneMap(typed)
	default:
		return v
	}
}

func cloneMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = cloneValue(v)
	}

	return out
}

// Hydrate merges a stored JSON config onto schema defaults so UI forms always
// receive every declared key with sensible fallback values.
func Hydrate(schema Schema, stored string) map[string]any {
	out := Defaults(schema)
	if strings.TrimSpace(stored) == "" {
		return out
	}

	decoded, err := decodeObject([]byte(stored))
	if err != nil {
		return out
	}

	for _, field := range schema.allFields() {
		rawVal, ok := decoded[field.Key]
		if !ok || rawVal == nil {
			continue
		}
		if field.Type == FieldRepeater {
			items, ok := rawVal.([]any)
			if !ok {
				continue
			}
			hydrated := make([]map[string]any, 0, len(items))
			for _, item := range items {
				obj, ok := item.(map[string]any)
				if !ok {
					continue
				}
				merged := defaultsForFields(field.ItemFields)
				for _, child := range field.ItemFields {
					if childVal, exists := obj[child.Key]; exists && childVal != nil {
						merged[child.Key] = normalizeHydrated(child, childVal)
					}
				}
				hydrated = append(hydrated, merged)
			}
			out[field.Key] = hydrated
			continue
		}
		out[field.Key] = normalizeHydrated(field, rawVal)
	}

	return out
}

func normalizeHydrated(field Field, value any) any {
	switch field.Type {
	case FieldNumber:
		if n, err := toInt(value); err == nil {
			return n
		}
	case FieldMultiSelect, FieldCheckboxCards, FieldTags:
		if list, err := toStringSlice(i18n.LocaleEN, value); err == nil {
			return list
		}
	}

	return value
}

// Validate validates raw JSON against schema and the previous stored JSON,
// enforcing unknown-field rejection, option allowlists, repeater bounds,
// conditional visibility, and anti-tamper guards on disabled fields/options.
func Validate(schema Schema, raw, prev json.RawMessage) (json.RawMessage, error) {
	return ValidateForLocale(i18n.LocaleEN, schema, raw, prev)
}

// ValidateForLocale validates raw JSON against schema and returns localized error messages.
func ValidateForLocale(locale i18n.Locale, schema Schema, raw, prev json.RawMessage) (json.RawMessage, error) {
	input, err := decodeObject(raw)
	if err != nil {
		return nil, errors.New(i18n.FormatL(locale, "invalid configuration JSON: %v", err))
	}

	var prevMap map[string]any
	if len(bytes.TrimSpace(prev)) > 0 {
		prevMap, _ = decodeObject(prev)
	}

	cleaned, err := validateObject(locale, schema.allFields(), input, prevMap, false)
	if err != nil {
		return nil, err
	}

	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return nil, err
	}

	return encoded, nil
}

func validateObject(locale i18n.Locale, fields []Field, input, prev map[string]any, nested bool) (map[string]any, error) {
	known := make(map[string]Field, len(fields))
	for _, field := range fields {
		if nested && field.Type == FieldRepeater {
			return nil, errors.New(i18n.FormatL(locale, "nested repeater fields are not supported (%s)", field.Key))
		}
		known[field.Key] = field
	}

	for key := range input {
		if _, ok := known[key]; !ok {
			return nil, errors.New(i18n.FormatL(locale, "unknown configuration field %q", key))
		}
	}

	// First pass builds candidate defaults + normalized values so VisibleWhen
	// conditions evaluate consistently regardless of field order.
	candidate := defaultsForFields(fields)
	for _, field := range fields {
		if val, ok := input[field.Key]; ok && val != nil {
			candidate[field.Key] = val
		}
	}

	result := make(map[string]any, len(fields))
	for _, field := range fields {
		visible := isVisible(field.VisibleWhen, candidate)
		rawVal, present := input[field.Key]
		defVal := defaultForField(field)

		var prevVal any
		hasPrev := false
		if prev != nil {
			prevVal, hasPrev = prev[field.Key]
		}

		if field.Disabled {
			safeVal := defVal
			if hasPrev && prevVal != nil {
				if normalized, err := coerceFieldValue(locale, field, prevVal, false); err == nil {
					safeVal = normalized
				}
			}
			if present && rawVal != nil {
				submitted, err := coerceFieldValue(locale, field, rawVal, false)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", field.Label, err)
				}
				if !valuesEqual(submitted, safeVal) && !valuesEqual(submitted, defVal) {
					reason := field.DisabledReason
					if reason == "" {
						reason = i18n.TextL(locale, "disabled by current account permissions")
					}

					return nil, errors.New(i18n.FormatL(locale, "%s cannot be modified: %s", field.Label, reason))
				}
			}
			result[field.Key] = safeVal
			continue
		}

		if !visible {
			result[field.Key] = defVal
			continue
		}

		if !present || rawVal == nil {
			if field.Required {
				return nil, errors.New(i18n.FormatL(locale, "%s is required", field.Label))
			}
			result[field.Key] = defVal
			continue
		}

		if field.Type == FieldRepeater {
			items, err := validateRepeater(locale, field, rawVal)
			if err != nil {
				return nil, err
			}
			result[field.Key] = items
			continue
		}

		normalized, err := coerceFieldValue(locale, field, rawVal, true)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", field.Label, err)
		}

		if field.Required && isEmptyValue(normalized) {
			return nil, errors.New(i18n.FormatL(locale, "%s is required", field.Label))
		}
		if err := validateBounds(locale, field, normalized); err != nil {
			return nil, fmt.Errorf("%s: %w", field.Label, err)
		}

		result[field.Key] = normalized
	}

	return result, nil
}

func validateRepeater(locale i18n.Locale, field Field, rawVal any) ([]map[string]any, error) {
	list, ok := rawVal.([]any)
	if !ok {
		return nil, errors.New(i18n.FormatL(locale, "%s must be a list", field.Label))
	}
	if field.MaxItems != nil && len(list) > *field.MaxItems {
		return nil, errors.New(i18n.FormatL(locale, "%s supports at most %d items", field.Label, *field.MaxItems))
	}
	if field.Required && len(list) == 0 {
		return nil, errors.New(i18n.FormatL(locale, "%s requires at least one item", field.Label))
	}

	cleaned := make([]map[string]any, 0, len(list))
	for i, rawItem := range list {
		obj, ok := rawItem.(map[string]any)
		if !ok {
			return nil, errors.New(i18n.FormatL(locale, "%s item #%d must be an object", field.Label, i+1))
		}
		item, err := validateObject(locale, field.ItemFields, obj, nil, true)
		if err != nil {
			return nil, errors.New(i18n.FormatL(locale, "%s item #%d: %v", field.Label, i+1, err))
		}
		cleaned = append(cleaned, item)
	}

	return cleaned, nil
}

func coerceFieldValue(locale i18n.Locale, field Field, raw any, checkOptions bool) (any, error) {
	switch field.Type {
	case FieldToggle:
		b, ok := raw.(bool)
		if !ok {
			return nil, errors.New(i18n.TextL(locale, "must be a boolean"))
		}

		return b, nil
	case FieldText, FieldTextarea:
		s, ok := raw.(string)
		if !ok {
			return nil, errors.New(i18n.TextL(locale, "must be a string"))
		}

		return strings.TrimSpace(s), nil
	case FieldNumber:
		return toIntLocale(locale, raw)
	case FieldSelect, FieldTargetPicker, FieldAccountPicker:
		s, ok := raw.(string)
		if !ok {
			return nil, errors.New(i18n.TextL(locale, "must be a string"))
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return "", nil
		}
		if checkOptions {
			if err := checkOptionAllowed(locale, field.Options, s); err != nil {
				return nil, err
			}
		}

		return s, nil
	case FieldMultiSelect, FieldCheckboxCards:
		items, err := toStringSlice(locale, raw)
		if err != nil {
			return nil, err
		}
		deduped := make([]string, 0, len(items))
		for _, item := range items {
			item = strings.TrimSpace(item)
			if item == "" || slices.Contains(deduped, item) {
				continue
			}
			if checkOptions {
				if err := checkOptionAllowed(locale, field.Options, item); err != nil {
					return nil, err
				}
			}
			deduped = append(deduped, item)
		}

		return deduped, nil
	case FieldTags:
		items, err := toStringSlice(locale, raw)
		if err != nil {
			return nil, err
		}
		deduped := make([]string, 0, len(items))
		for _, item := range items {
			item = strings.TrimSpace(item)
			if item == "" || slices.Contains(deduped, item) {
				continue
			}
			deduped = append(deduped, item)
		}

		return deduped, nil
	default:
		return nil, errors.New(i18n.FormatL(locale, "unsupported field type %q", field.Type))
	}
}

func checkOptionAllowed(locale i18n.Locale, options []Option, value string) error {
	for _, option := range options {
		if option.Value == value {
			if option.Disabled {
				reason := option.DisabledReason
				if reason == "" {
					reason = i18n.TextL(locale, "option is unavailable for this account or target")
				}

				return errors.New(i18n.FormatL(locale, "%q is unavailable: %s", option.Label, reason))
			}

			return nil
		}
	}

	return errors.New(i18n.FormatL(locale, "unsupported value %q", value))
}

func validateBounds(locale i18n.Locale, field Field, value any) error {
	switch typed := value.(type) {
	case int:
		if field.Min != nil && typed < *field.Min {
			return errors.New(i18n.FormatL(locale, "must be at least %d", *field.Min))
		}
		if field.Max != nil && typed > *field.Max {
			return errors.New(i18n.FormatL(locale, "must be at most %d", *field.Max))
		}
	case string:
		if field.Max != nil && len([]rune(typed)) > *field.Max {
			return errors.New(i18n.FormatL(locale, "must be at most %d characters", *field.Max))
		}
	case []string:
		if field.MaxItems != nil && len(typed) > *field.MaxItems {
			return errors.New(i18n.FormatL(locale, "supports at most %d items", *field.MaxItems))
		}
	}

	return nil
}

func isVisible(cond *Condition, values map[string]any) bool {
	if cond == nil {
		return true
	}
	actual, ok := values[cond.Field]
	if !ok {
		return false
	}
	if len(cond.In) > 0 {
		for _, allowed := range cond.In {
			if valuesEqual(actual, allowed) {
				return true
			}
		}

		return false
	}

	return valuesEqual(actual, cond.Equals)
}

func isEmptyValue(value any) bool {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed) == ""
	case []string:
		return len(typed) == 0
	case []map[string]any:
		return len(typed) == 0
	default:
		return false
	}
}

func valuesEqual(a, b any) bool {
	if na, err := toInt(a); err == nil {
		if nb, err := toInt(b); err == nil {
			return na == nb
		}
	}

	return reflect.DeepEqual(a, b)
}

func toInt(value any) (int, error) {
	return toIntLocale(i18n.LocaleEN, value)
}

func toIntLocale(locale i18n.Locale, value any) (int, error) {
	switch typed := value.(type) {
	case int:
		return typed, nil
	case int64:
		return int(typed), nil
	case float64:
		if float64(int(typed)) != typed {
			return 0, errors.New(i18n.TextL(locale, "must be an integer"))
		}

		return int(typed), nil
	case json.Number:
		n, err := typed.Int64()
		if err != nil {
			return 0, errors.New(i18n.TextL(locale, "must be an integer"))
		}

		return int(n), nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0, errors.New(i18n.TextL(locale, "must be an integer"))
		}

		return n, nil
	default:
		return 0, errors.New(i18n.TextL(locale, "must be an integer"))
	}
}

func toStringSlice(locale i18n.Locale, value any) ([]string, error) {
	switch typed := value.(type) {
	case []string:
		return typed, nil
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			s, ok := item.(string)
			if !ok {
				return nil, errors.New(i18n.TextL(locale, "must be a list of strings"))
			}
			out = append(out, s)
		}

		return out, nil
	default:
		return nil, errors.New(i18n.TextL(locale, "must be a list of strings"))
	}
}

func decodeObject(raw []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()

	var out map[string]any
	if err := decoder.Decode(&out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}

	return out, nil
}
