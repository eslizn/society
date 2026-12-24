package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
)

// CrossPlatformRelayID is the canonical plugin identifier for CrossPlatformRelayPlugin.
const CrossPlatformRelayID = "builtin.cross_relay"

var crossRelaySchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "routes": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "source_account_id": { "type": "string" },
          "source_target_id": { "type": "string" },
          "dest_account_id": { "type": "string" },
          "dest_target_id": { "type": "string" },
          "dest_target_kind": { "type": "string" },
          "keywords": { "type": "array", "items": { "type": "string" } },
          "prefix_template": { "type": "string" },
          "include_media": { "type": "boolean", "default": true }
        },
        "required": ["source_account_id", "dest_account_id", "dest_target_id"]
      }
    },
    "ignore_outgoing": { "type": "boolean", "default": true },
    "max_depth": { "type": "integer", "minimum": 1, "default": 4 }
  }
}`)

type relayRouteConfig struct {
	SourceAccountID string   `json:"source_account_id"`
	SourceTargetID  string   `json:"source_target_id"`
	DestAccountID   string   `json:"dest_account_id"`
	DestTargetID    string   `json:"dest_target_id"`
	DestTargetKind  string   `json:"dest_target_kind"`
	Keywords        []string `json:"keywords"`
	PrefixTemplate  string   `json:"prefix_template"`
	IncludeMedia    *bool    `json:"include_media"`
}

type crossRelayConfig struct {
	Routes         []relayRouteConfig `json:"routes"`
	IgnoreOutgoing *bool              `json:"ignore_outgoing"`
	MaxDepth       int                `json:"max_depth"`
}

type compiledRelayRoute struct {
	sourceAccountID string
	sourceTargetID  string
	destAccountID   string
	destTargetID    string
	destTargetKind  domain.TargetKind
	keywordsLower   []string
	prefixTemplate  string
	includeMedia    bool
}

func (r compiledRelayRoute) matches(accountID, targetID, text string) bool {
	if r.sourceAccountID != accountID {
		return false
	}
	if r.sourceTargetID != "" && r.sourceTargetID != targetID {
		return false
	}
	// Prevent direct self-target loopback.
	if r.destAccountID == accountID && r.destTargetID == targetID {
		return false
	}
	if len(r.keywordsLower) == 0 {
		return true
	}
	low := strings.ToLower(text)
	for _, kw := range r.keywordsLower {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// CrossPlatformRelayPlugin forwards matching inbound messages from configured
// source account/target pairs to destination accounts/targets while enforcing
// event.ReentrancyGuard to prevent cross-account bounce loops.
type CrossPlatformRelayPlugin struct{}

// NewCrossPlatformRelayPlugin constructs a CrossPlatformRelayPlugin.
func NewCrossPlatformRelayPlugin() *CrossPlatformRelayPlugin { return &CrossPlatformRelayPlugin{} }

func (p *CrossPlatformRelayPlugin) ID() string   { return CrossPlatformRelayID }
func (p *CrossPlatformRelayPlugin) Name() string { return "Cross-Platform Message Relay" }
func (p *CrossPlatformRelayPlugin) Description() string {
	return "Forwards matching inbound messages across accounts and platforms with ReentrancyGuard loop protection."
}
func (p *CrossPlatformRelayPlugin) Version() string               { return "1.0.0" }
func (p *CrossPlatformRelayPlugin) ConfigSchema() json.RawMessage { return crossRelaySchema }

func (p *CrossPlatformRelayPlugin) Mount(sc *scope.Scope, eng *engine.Engine, cfg map[string]any) error {
	if sc == nil || eng == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "cross_relay requires non-nil scope and engine")
	}

	var parsed crossRelayConfig
	if err := decodeConfig(cfg, &parsed); err != nil {
		return err
	}
	if parsed.MaxDepth < 0 {
		return domain.WrapError(domain.ErrInvalidArgument, "cross_relay max_depth must be >= 0")
	}

	routes := make([]compiledRelayRoute, 0, len(parsed.Routes))
	for i, rc := range parsed.Routes {
		srcAcc := strings.TrimSpace(rc.SourceAccountID)
		dstAcc := strings.TrimSpace(rc.DestAccountID)
		dstTarget := strings.TrimSpace(rc.DestTargetID)
		if srcAcc == "" || dstAcc == "" || dstTarget == "" {
			return domain.WrapError(
				domain.ErrInvalidArgument,
				fmt.Sprintf("cross_relay route[%d]: source_account_id, dest_account_id, and dest_target_id are required", i),
			)
		}
		incMedia := true
		if rc.IncludeMedia != nil {
			incMedia = *rc.IncludeMedia
		}
		kws := make([]string, 0, len(rc.Keywords))
		for _, kw := range rc.Keywords {
			if trimmed := strings.TrimSpace(kw); trimmed != "" {
				kws = append(kws, strings.ToLower(trimmed))
			}
		}
		routes = append(routes, compiledRelayRoute{
			sourceAccountID: srcAcc,
			sourceTargetID:  strings.TrimSpace(rc.SourceTargetID),
			destAccountID:   dstAcc,
			destTargetID:    dstTarget,
			destTargetKind:  domain.TargetKind(strings.TrimSpace(rc.DestTargetKind)),
			keywordsLower:   kws,
			prefixTemplate:  rc.PrefixTemplate,
			includeMedia:    incMedia,
		})
	}

	ignoreOutgoing := true
	if parsed.IgnoreOutgoing != nil {
		ignoreOutgoing = *parsed.IgnoreOutgoing
	}
	guard := event.NewReentrancyGuard(parsed.MaxDepth)

	event.OnPlugin(eng.EventBus(), sc, CrossPlatformRelayID, engine.TopicInboundMessage, func(ctx context.Context, ev domain.EventEnvelope) error {
		if ev.Message == nil {
			return nil
		}
		msg := ev.Message
		if ignoreOutgoing && msg.IsOutgoing {
			return nil
		}
		if guard.ShouldSkip(ctx, CrossPlatformRelayID) {
			return nil
		}

		accountID := ev.AccountID
		if accountID == "" {
			accountID = msg.AccountID
		}
		platform := ev.Platform
		if platform == "" {
			platform = msg.Platform
		}
		sender := msg.SenderName
		if sender == "" {
			sender = msg.SenderID
		}

		var matchedRoutes []compiledRelayRoute
		for _, r := range routes {
			if r.matches(accountID, msg.TargetID, msg.Text) {
				matchedRoutes = append(matchedRoutes, r)
			}
		}
		if len(matchedRoutes) == 0 {
			return nil
		}

		nextCtx, err := guard.Enter(ctx, CrossPlatformRelayID)
		if err != nil {
			return err
		}

		var firstErr error
		for _, r := range matchedRoutes {
			text := formatRelayText(r.prefixTemplate, platform, accountID, sender, msg.Text)
			kind := msg.Kind
			if kind == domain.MessageKindUnspecified {
				kind = domain.MessageKindText
			}
			var media []domain.MediaRef
			if r.includeMedia && len(msg.Media) > 0 {
				media = slices.Clone(msg.Media)
			}
			_, err := eng.SendMessage(nextCtx, r.destAccountID, provider.SendMessageRequest{
				TargetID:   r.destTargetID,
				TargetKind: r.destTargetKind,
				Kind:       kind,
				Text:       text,
				Media:      media,
			})
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	})

	return nil
}

func formatRelayText(tmpl, platform, accountID, sender, text string) string {
	if tmpl == "" {
		return text
	}
	prefix := strings.ReplaceAll(tmpl, "{{platform}}", platform)
	prefix = strings.ReplaceAll(prefix, "{{account_id}}", accountID)
	prefix = strings.ReplaceAll(prefix, "{{sender}}", sender)
	return prefix + text
}
