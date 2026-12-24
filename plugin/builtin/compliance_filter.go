package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/scope"
)

// ComplianceFilterID is the canonical plugin identifier for ComplianceFilterPlugin.
const ComplianceFilterID = "builtin.compliance_filter"

var complianceFilterSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "blocked_keywords": { "type": "array", "items": { "type": "string" }, "description": "Forbidden keywords that reject outbound messages and publications with ErrPermissionDenied." },
    "case_sensitive": { "type": "boolean", "default": false, "description": "Whether blocked keyword checks are case-sensitive." },
    "suffix": { "type": "string", "description": "Optional default suffix/watermark appended to outbound messages and publication bodies." },
    "message_suffix": { "type": "string", "description": "Optional suffix/watermark specific to outbound messages (overrides suffix)." },
    "publish_suffix": { "type": "string", "description": "Optional suffix/watermark specific to outbound publications (overrides suffix)." },
    "account_ids": { "type": "array", "items": { "type": "string" }, "description": "Optional allowlist of account IDs covered by this filter (empty = all accounts)." }
  }
}`)

type complianceFilterConfig struct {
	BlockedKeywords []string `json:"blocked_keywords"`
	CaseSensitive   bool     `json:"case_sensitive"`
	Suffix          string   `json:"suffix"`
	MessageSuffix   string   `json:"message_suffix"`
	PublishSuffix   string   `json:"publish_suffix"`
	AccountIDs      []string `json:"account_ids"`
}

// ComplianceFilterPlugin registers outbound Waterfall hooks on
// TopicHookOutboundSendMessage and TopicHookOutboundPublish to block forbidden
// keywords (returning domain.ErrPermissionDenied) and optionally append a
// compliance suffix/watermark.
type ComplianceFilterPlugin struct{}

// NewComplianceFilterPlugin constructs a ComplianceFilterPlugin.
func NewComplianceFilterPlugin() *ComplianceFilterPlugin { return &ComplianceFilterPlugin{} }

func (p *ComplianceFilterPlugin) ID() string   { return ComplianceFilterID }
func (p *ComplianceFilterPlugin) Name() string { return "Compliance Content Filter" }
func (p *ComplianceFilterPlugin) Description() string {
	return "Intercepts outbound messages and publications via Waterfall hooks to reject blocked keywords and append optional compliance watermarks."
}
func (p *ComplianceFilterPlugin) Version() string               { return "1.0.0" }
func (p *ComplianceFilterPlugin) ConfigSchema() json.RawMessage { return complianceFilterSchema }

func (p *ComplianceFilterPlugin) Mount(sc *scope.Scope, eng *engine.Engine, cfg map[string]any) error {
	if sc == nil || eng == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "compliance_filter requires non-nil scope and engine")
	}

	var parsed complianceFilterConfig
	if err := decodeConfig(cfg, &parsed); err != nil {
		return err
	}

	keywords := make([]string, 0, len(parsed.BlockedKeywords))
	matchKeywords := make([]string, 0, len(parsed.BlockedKeywords))
	for _, kw := range parsed.BlockedKeywords {
		trimmed := strings.TrimSpace(kw)
		if trimmed == "" {
			continue
		}
		keywords = append(keywords, trimmed)
		if parsed.CaseSensitive {
			matchKeywords = append(matchKeywords, trimmed)
		} else {
			matchKeywords = append(matchKeywords, strings.ToLower(trimmed))
		}
	}

	msgSuffix := parsed.MessageSuffix
	if msgSuffix == "" {
		msgSuffix = parsed.Suffix
	}
	pubSuffix := parsed.PublishSuffix
	if pubSuffix == "" {
		pubSuffix = parsed.Suffix
	}

	accountFilter := makeStringSet(parsed.AccountIDs)

	findBlocked := func(fields ...string) (string, bool) {
		if len(matchKeywords) == 0 {
			return "", false
		}
		for _, field := range fields {
			if field == "" {
				continue
			}
			haystack := field
			if !parsed.CaseSensitive {
				haystack = strings.ToLower(field)
			}
			for i, needle := range matchKeywords {
				if strings.Contains(haystack, needle) {
					return keywords[i], true
				}
			}
		}
		return "", false
	}

	// Outbound message Waterfall hook (covers both SendMessage and ReplyMessage).
	event.OnPluginWaterfall(eng.EventBus(), sc, ComplianceFilterID, engine.TopicHookOutboundSendMessage, func(_ context.Context, hook engine.OutboundSendMessageHook) (engine.OutboundSendMessageHook, error) {
		if len(accountFilter) > 0 && !accountFilter[hook.AccountID] {
			return hook, nil
		}
		if kw, blocked := findBlocked(hook.Request.Text); blocked {
			return hook, domain.WrapError(
				domain.ErrPermissionDenied,
				fmt.Sprintf("outbound message blocked by compliance filter (matched keyword %q)", kw),
				domain.WithRemediation("Remove prohibited terms or update compliance_filter configuration"),
				domain.WithDetail("plugin_id", ComplianceFilterID),
				domain.WithDetail("account_id", hook.AccountID),
				domain.WithDetail("matched_keyword", kw),
			)
		}
		if msgSuffix != "" && hook.Request.Text != "" && !strings.HasSuffix(hook.Request.Text, msgSuffix) {
			hook.Request.Text += msgSuffix
		}
		return hook, nil
	})

	// Outbound publication Waterfall hook.
	event.OnPluginWaterfall(eng.EventBus(), sc, ComplianceFilterID, engine.TopicHookOutboundPublish, func(_ context.Context, hook engine.OutboundPublishHook) (engine.OutboundPublishHook, error) {
		if len(accountFilter) > 0 && !accountFilter[hook.AccountID] {
			return hook, nil
		}
		fields := make([]string, 0, 2+len(hook.Request.Tags))
		fields = append(fields, hook.Request.Title, hook.Request.Body)
		fields = append(fields, hook.Request.Tags...)
		if kw, blocked := findBlocked(fields...); blocked {
			return hook, domain.WrapError(
				domain.ErrPermissionDenied,
				fmt.Sprintf("outbound publication blocked by compliance filter (matched keyword %q)", kw),
				domain.WithRemediation("Remove prohibited terms or update compliance_filter configuration"),
				domain.WithDetail("plugin_id", ComplianceFilterID),
				domain.WithDetail("account_id", hook.AccountID),
				domain.WithDetail("matched_keyword", kw),
			)
		}
		if pubSuffix != "" && hook.Request.Body != "" && !strings.HasSuffix(hook.Request.Body, pubSuffix) {
			hook.Request.Body += pubSuffix
		}
		return hook, nil
	})

	return nil
}
