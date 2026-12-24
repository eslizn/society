package ui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/argos-io/argos/core/config"
	"github.com/eslizn/society/core/i18n"
)

// SecretMask is the canonical masked placeholder echoed for configured secret fields.
const SecretMask = "***"

// SchemaFormOptions controls how BuildSchemaForm maps an Argos JSON Schema
// (Descriptor.ConfigSchema or ExtraSchemas) into a TailAdmin KindForm Node.
type SchemaFormOptions struct {
	FormID      string
	Namespace   string // e.g. "provider.telegram.bot" for convention i18n lookup
	Title       i18n.Text
	Subtitle    i18n.Text
	SubmitLabel i18n.Text
	Action      ActionRef
	Values      map[string]any
	Catalog     *i18n.Catalog
}

type jsonSchemaObj struct {
	Type        string                    `json:"type"`
	Title       string                    `json:"title"`
	Description string                    `json:"description"`
	Required    []string                  `json:"required"`
	Properties  map[string]jsonSchemaProp `json:"properties"`
}

type jsonSchemaProp struct {
	Type            string `json:"type"`
	Title           string `json:"title"`
	Description     string `json:"description"`
	Default         any    `json:"default"`
	Enum            []any  `json:"enum"`
	Secret          bool   `json:"secret"`
	XSecret         bool   `json:"x-secret"`
	WriteOnly       bool   `json:"writeOnly"`
	Sensitive       bool   `json:"x-sensitive"`
	I18nTitle       string `json:"x-i18n-title"`
	I18nDescription string `json:"x-i18n-description"`
	I18nPlaceholder string `json:"x-i18n-placeholder"`
	Placeholder     string `json:"x-placeholder"`
}

// BuildSchemaForm compiles a standard JSON Schema Draft 2020-12 object schema
// (as published by argos core/plugin Descriptor.ConfigSchema or Society ExtraSchemas)
// into a TailAdmin KindForm node with automatic i18n key lookup and sensitive field
// masking (password input, "***" placeholder, blank-preserves-previous hint, no plaintext echo).
func BuildSchemaForm(rawSchema json.RawMessage, opts SchemaFormOptions) (Node, error) {
	if len(rawSchema) == 0 {
		return Node{
			Kind:   KindEmptyState,
			Title:  opts.Title,
			Action: &opts.Action,
		}, nil
	}
	var schema jsonSchemaObj
	if err := json.Unmarshal(rawSchema, &schema); err != nil {
		return Node{}, fmt.Errorf("ui.BuildSchemaForm: invalid JSON Schema: %w", err)
	}
	requiredSet := make(map[string]bool, len(schema.Required))
	for _, r := range schema.Required {
		requiredSet[r] = true
	}

	keys := make([]string, 0, len(schema.Properties))
	for k := range schema.Properties {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	fields := make([]Node, 0, len(keys))
	for _, name := range keys {
		prop := schema.Properties[name]
		label := resolveSchemaText(opts.Catalog, prop.I18nTitle, opts.Namespace, name, "title", fallbackStr(prop.Title, name))
		hint := resolveSchemaText(opts.Catalog, prop.I18nDescription, opts.Namespace, name, "description", prop.Description)
		ph := resolveSchemaText(opts.Catalog, prop.I18nPlaceholder, opts.Namespace, name, "placeholder", prop.Placeholder)

		val := prop.Default
		if opts.Values != nil {
			if override, ok := opts.Values[name]; ok {
				val = override
			}
		}
		strVal := ""
		if val != nil {
			strVal = fmt.Sprint(val)
		}

		isSensitive := prop.Secret || prop.XSecret || prop.WriteOnly || prop.Sensitive || config.IsSensitiveName(name)
		req := requiredSet[name]

		switch {
		case prop.Type == "boolean":
			checked := false
			if b, ok := val.(bool); ok {
				checked = b
			}
			fields = append(fields, Node{
				Kind:        KindToggle,
				FieldName:   name,
				Label:       label,
				Description: hint,
				Checked:     checked,
			})
		case len(prop.Enum) > 0:
			options := make([]SelectOption, 0, len(prop.Enum))
			for _, item := range prop.Enum {
				s := fmt.Sprint(item)
				optLabel := i18n.S(s)
				if opts.Namespace != "" {
					optLabel = i18n.Text{
						Key:     opts.Namespace + ".config." + name + ".enum." + s,
						Literal: s,
					}
				}
				options = append(options, SelectOption{Value: s, Label: optLabel})
			}
			fields = append(fields, Node{
				Kind:        KindSelect,
				FieldName:   name,
				Label:       label,
				Value:       strVal,
				Placeholder: ph,
				Options:     options,
				Hint:        hint,
				Required:    req,
			})
		case prop.Type == "integer" || prop.Type == "number":
			fields = append(fields, Node{
				Kind:        KindInput,
				FieldName:   name,
				InputType:   "number",
				Label:       label,
				Value:       strVal,
				Placeholder: ph,
				Hint:        hint,
				Required:    req,
			})
		default:
			inputType := "text"
			masked := false
			if isSensitive {
				inputType = "password"
				masked = true
				hasExisting := strVal != ""
				// Never echo plaintext secret values back into the rendered input.
				strVal = ""
				if ph.IsZero() {
					ph = S(SecretMask)
				}
				if hint.IsZero() {
					hint = i18n.Text{
						Key:     "ui.form.secret_blank_preserves",
						Literal: "Leave blank to preserve previous value",
					}
				}
				if hasExisting {
					// Allow submitting an empty password field to preserve the stored secret.
					req = false
				}
			}
			fields = append(fields, Node{
				Kind:        KindInput,
				FieldName:   name,
				InputType:   inputType,
				Label:       label,
				Value:       strVal,
				Placeholder: ph,
				Hint:        hint,
				Required:    req,
				Masked:      masked,
			})
		}
	}

	submit := opts.SubmitLabel
	if submit.IsZero() {
		submit = T("ui.common.save")
	}

	return Node{
		Kind:        KindForm,
		ID:          opts.FormID,
		Title:       opts.Title,
		Subtitle:    opts.Subtitle,
		Fields:      fields,
		SubmitLabel: submit,
		Action:      &opts.Action,
	}, nil
}

func resolveSchemaText(cat *i18n.Catalog, explicitKey, namespace, field, attr, fallback string) i18n.Text {
	if explicitKey != "" {
		return i18n.Text{Key: explicitKey, Literal: fallback}
	}
	if namespace != "" {
		key := strings.TrimRight(namespace, ".") + ".config." + field + "." + attr
		if fallback != "" || (cat != nil && cat.Has(cat.DefaultLocale(), key)) {
			return i18n.Text{
				Key:     key,
				Literal: fallback,
			}
		}
		return i18n.Text{}
	}
	return i18n.S(fallback)
}

func fallbackStr(val, fb string) string {
	if strings.TrimSpace(val) != "" {
		return val
	}
	return fb
}
