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
	"github.com/eslizn/society/core/seam/provider"
)

// KeywordAutoReplyID is the canonical plugin identifier for KeywordAutoReplyPlugin.
const KeywordAutoReplyID = "builtin.keyword_autoreply"

var keywordAutoReplySchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "rules": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "match": { "type": "string", "enum": ["prefix", "contains", "exact"], "default": "contains" },
          "keyword": { "type": "string" },
          "prefix": { "type": "string" },
          "reply": { "type": "string" },
          "case_sensitive": { "type": "boolean", "default": false },
          "account_ids": { "type": "array", "items": { "type": "string" } },
          "target_ids": { "type": "array", "items": { "type": "string" } }
        },
        "required": ["reply"]
      }
    },
    "account_ids": { "type": "array", "items": { "type": "string" } },
    "ignore_outgoing": { "type": "boolean", "default": true },
    "stop_on_first": { "type": "boolean", "default": true }
  }
}`)

type autoReplyRuleConfig struct {
	Match         string   `json:"match"`
	Keyword       string   `json:"keyword"`
	Prefix        string   `json:"prefix"`
	Reply         string   `json:"reply"`
	CaseSensitive bool     `json:"case_sensitive"`
	AccountIDs    []string `json:"account_ids"`
	TargetIDs     []string `json:"target_ids"`
}

type keywordAutoReplyConfig struct {
	Rules          []autoReplyRuleConfig `json:"rules"`
	AccountIDs     []string              `json:"account_ids"`
	IgnoreOutgoing *bool                 `json:"ignore_outgoing"`
	StopOnFirst    *bool                 `json:"stop_on_first"`
}

type compiledAutoReplyRule struct {
	matchMode     string
	needle        string
	reply         string
	caseSensitive bool
	accounts      map[string]bool
	targets       map[string]bool
}

func (r compiledAutoReplyRule) matches(accountID, targetID, text string) bool {
	if len(r.accounts) > 0 && !r.accounts[accountID] {
		return false
	}
	if len(r.targets) > 0 && !r.targets[targetID] {
		return false
	}
	candidate := text
	if !r.caseSensitive {
		candidate = strings.ToLower(candidate)
	}
	switch r.matchMode {
	case "prefix":
		return strings.HasPrefix(candidate, r.needle)
	case "exact":
		return strings.TrimSpace(candidate) == r.needle
	default:
		return strings.Contains(candidate, r.needle)
	}
}

// KeywordAutoReplyPlugin listens on engine.TopicInboundMessage, evaluates
// keyword/prefix rules, and replies via Engine.ReplyMessage while propagating
// event.WithPluginOrigin(ctx, KeywordAutoReplyID) to prevent reply loops.
type KeywordAutoReplyPlugin struct{}

// NewKeywordAutoReplyPlugin constructs a KeywordAutoReplyPlugin.
func NewKeywordAutoReplyPlugin() *KeywordAutoReplyPlugin { return &KeywordAutoReplyPlugin{} }

func (p *KeywordAutoReplyPlugin) ID() string   { return KeywordAutoReplyID }
func (p *KeywordAutoReplyPlugin) Name() string { return "Keyword Auto-Reply" }
func (p *KeywordAutoReplyPlugin) Description() string {
	return "Matches inbound messages against keyword or prefix rules and sends loop-safe automatic replies."
}
func (p *KeywordAutoReplyPlugin) Version() string               { return "1.0.0" }
func (p *KeywordAutoReplyPlugin) ConfigSchema() json.RawMessage { return keywordAutoReplySchema }

func (p *KeywordAutoReplyPlugin) Mount(sc *scope.Scope, eng *engine.Engine, cfg map[string]any) error {
	if sc == nil || eng == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "keyword_autoreply requires non-nil scope and engine")
	}

	var parsed keywordAutoReplyConfig
	if err := decodeConfig(cfg, &parsed); err != nil {
		return err
	}

	compiled := make([]compiledAutoReplyRule, 0, len(parsed.Rules))
	for i, rc := range parsed.Rules {
		mode := strings.ToLower(strings.TrimSpace(rc.Match))
		pattern := rc.Keyword
		if rc.Prefix != "" {
			if mode == "" {
				mode = "prefix"
			}
			if pattern == "" {
				pattern = rc.Prefix
			}
		}
		if mode == "" {
			mode = "contains"
		}
		switch mode {
		case "prefix", "contains", "exact":
		default:
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("keyword_autoreply rule[%d]: unsupported match mode %q", i, rc.Match))
		}
		if pattern == "" {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("keyword_autoreply rule[%d]: keyword or prefix must not be empty", i))
		}
		if rc.Reply == "" {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("keyword_autoreply rule[%d]: reply must not be empty", i))
		}

		needle := pattern
		if !rc.CaseSensitive {
			needle = strings.ToLower(needle)
		}
		if mode == "exact" {
			needle = strings.TrimSpace(needle)
		}
		compiled = append(compiled, compiledAutoReplyRule{
			matchMode:     mode,
			needle:        needle,
			reply:         rc.Reply,
			caseSensitive: rc.CaseSensitive,
			accounts:      makeStringSet(rc.AccountIDs),
			targets:       makeStringSet(rc.TargetIDs),
		})
	}

	globalAccounts := makeStringSet(parsed.AccountIDs)
	ignoreOutgoing := true
	if parsed.IgnoreOutgoing != nil {
		ignoreOutgoing = *parsed.IgnoreOutgoing
	}
	stopOnFirst := true
	if parsed.StopOnFirst != nil {
		stopOnFirst = *parsed.StopOnFirst
	}

	event.OnPlugin(eng.EventBus(), sc, KeywordAutoReplyID, engine.TopicInboundMessage, func(ctx context.Context, ev domain.EventEnvelope) error {
		if ev.Message == nil {
			return nil
		}
		msg := ev.Message
		if ignoreOutgoing && msg.IsOutgoing {
			return nil
		}
		if event.HasPluginOrigin(ctx, KeywordAutoReplyID) {
			return nil
		}
		accountID := ev.AccountID
		if accountID == "" {
			accountID = msg.AccountID
		}
		if len(globalAccounts) > 0 && !globalAccounts[accountID] {
			return nil
		}

		sender := msg.SenderName
		if sender == "" {
			sender = msg.SenderID
		}

		replyCtx := event.WithPluginOrigin(ctx, KeywordAutoReplyID)
		var firstErr error
		for _, rule := range compiled {
			if !rule.matches(accountID, msg.TargetID, msg.Text) {
				continue
			}
			replyText := strings.ReplaceAll(rule.reply, "{{sender}}", sender)
			replyText = strings.ReplaceAll(replyText, "{{text}}", msg.Text)
			_, err := eng.ReplyMessage(replyCtx, accountID, provider.ReplyMessageRequest{
				TargetID:         msg.TargetID,
				TargetKind:       msg.TargetKind,
				ReplyToMessageID: msg.MessageID,
				Kind:             domain.MessageKindText,
				Text:             replyText,
			})
			if err != nil && firstErr == nil {
				firstErr = err
			}
			if stopOnFirst {
				break
			}
		}
		return firstErr
	})

	return nil
}
