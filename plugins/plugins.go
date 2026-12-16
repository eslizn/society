// Package plugins is the built-in Go plugin registry. Plugins declare their
// supported scopes, evaluate live capabilities, generate dynamic FormSchemas,
// validate configuration payloads, and plan minimized outbound delivery actions.
package plugins

import (
	"context"
	"encoding/json"
	"slices"

	"app/capabilities"
	"app/models"
	"app/schemaform"
)

const (
	FileReplyKey          = "file_reply"
	MessageRelayKey       = "message_relay"
	ChatGuardKey          = "chat_guard"
	CrossPublisherKey     = "cross_publisher"
	CommentDMResponderKey = "comment_dm_responder"
	AnalyticsCollectorKey = "analytics_collector"
)

type Scope string

const (
	ScopeAccount Scope = "account"
	ScopeTarget  Scope = "target"
)

type Category string

const (
	CategoryIM         Category = "im"
	CategoryPublishing Category = "publishing"
	CategoryEngagement Category = "engagement"
	CategoryRelay      Category = "relay"
	CategoryAnalytics  Category = "analytics"
)

type SupportLevel string

const (
	SupportFull        SupportLevel = "full"
	SupportPartial     SupportLevel = "partial"
	SupportUnsupported SupportLevel = "unsupported"
)

// SupportReport describes how completely a plugin can run for a given context.
type SupportReport struct {
	Level       SupportLevel `json:"level"`
	Summary     string       `json:"summary,omitempty"`
	Limitations []string     `json:"limitations,omitempty"`
	Missing     []string     `json:"missing,omitempty"`
}

type EventKind string

const (
	EventMessage       EventKind = "message"
	EventChannelPost   EventKind = "channel_post"
	EventMemberJoined  EventKind = "member_joined"
	EventScheduledTick EventKind = "scheduled_tick"
	EventComment       EventKind = "comment"
	EventDirectMessage EventKind = "direct_message"
	EventMention       EventKind = "mention"
)

// Event is the transport-agnostic inbound event passed to plugins for planning.
type Event struct {
	Kind                EventKind
	Platform            string
	AccountID           int64
	Target              *models.AccountTarget
	ExternalChatID      string
	ExternalMessageID   string
	ExternalSenderID    string
	ChatID              int64
	ChatType            string
	MessageID           int64
	SenderID            int64
	SenderName          string
	SenderAuthorized    bool
	SenderIsAdmin       bool
	ReplyToSelf         bool
	Text                string
	Caption             string
	MediaKind           string
	FileID              string
	HasProtectedContent bool
	MediaGroupID        string
	SourceChatID        *int64
	SourceUsername      *string
	SourceMessageID     *int64
	IsRelayLoop         bool
	JoinedNames         []string
	ScheduleRuleID      string
}

func (e Event) ContentText() string {
	if e.Text != "" {
		return e.Text
	}

	return e.Caption
}

// PlannedAction is one minimized outbound task returned by Plugin.Plan.
type PlannedAction struct {
	Platform          string
	ExecutorAccountID int64
	DestChatID        int64
	DestChatType      string
	DestExternalID    string
	DestKind          string
	ActionType        string
	Payload           models.TaskPayload
	DedupeSuffix      string
}

// Plugin is a compiled-in capability-aware IM or social automation feature.
type Plugin interface {
	Key() string
	Label() string
	Description() string
	Category() Category
	Icon() string
	SchemaVersion() int
	SupportedScopes() []Scope
	CustomComponent() string

	Evaluate(capCtx capabilities.Context) SupportReport
	Schema(capCtx capabilities.Context) schemaform.Schema
	Validate(capCtx capabilities.Context, raw, prev json.RawMessage) (json.RawMessage, error)
	Plan(ctx context.Context, evt Event, cfg json.RawMessage, capCtx capabilities.Context) ([]PlannedAction, error)
}

var registry = []Plugin{
	fileReplyPlugin{},
	messageRelayPlugin{},
	chatGuardPlugin{},
	crossPublisherPlugin{},
	commentDMResponderPlugin{},
	analyticsCollectorPlugin{},
}

// All returns every registered plugin in display order.
func All() []Plugin {
	return slices.Clone(registry)
}

// Lookup finds a registered plugin by key.
func Lookup(key string) (Plugin, bool) {
	for _, plugin := range registry {
		if plugin.Key() == key {
			return plugin, true
		}
	}

	return nil, false
}

// SupportsScope reports whether plugin supports the given configuration scope.
func SupportsScope(plugin Plugin, scope Scope) bool {
	return slices.Contains(plugin.SupportedScopes(), scope)
}

// DefaultConfigJSON serializes a plugin's canonical default configuration.
func DefaultConfigJSON(plugin Plugin, capCtx capabilities.Context) ([]byte, error) {
	defaults := schemaform.Defaults(plugin.Schema(capCtx))

	return json.Marshal(defaults)
}
