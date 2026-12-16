package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"app/capabilities"
	"app/i18n"
	"app/models"
	"app/schemaform"
)

const (
	MatchContains = "contains"
	MatchExact    = "exact"

	MinScheduleInterval = 15 * time.Minute
)

type KeywordRule struct {
	Keywords      []string `json:"keywords"`
	MatchMode     string   `json:"match_mode"`
	ReplyText     string   `json:"reply_text"`
	DeleteTrigger bool     `json:"delete_trigger"`
	Silent        bool     `json:"silent"`
}

type ScheduleRule struct {
	Name        string `json:"name"`
	Cron        string `json:"cron"`
	Timezone    string `json:"timezone"`
	MessageText string `json:"message_text"`
	Silent      bool   `json:"silent"`
}

type ChatGuardConfig struct {
	WelcomeEnabled bool           `json:"welcome_enabled"`
	WelcomeText    string         `json:"welcome_text"`
	KeywordRules   []KeywordRule  `json:"keyword_rules"`
	Schedules      []ScheduleRule `json:"schedules"`
}

func DecodeChatGuardConfig(raw json.RawMessage) ChatGuardConfig {
	var cfg ChatGuardConfig
	if len(raw) == 0 {
		return cfg
	}
	_ = json.Unmarshal(raw, &cfg)

	return cfg
}

type chatGuardPlugin struct{}

func (chatGuardPlugin) Key() string   { return ChatGuardKey }
func (chatGuardPlugin) Label() string { return "Chat guard" }
func (chatGuardPlugin) Description() string {
	return "Lightweight group and channel automation: welcome messages, keyword replies, and scheduled posts."
}
func (chatGuardPlugin) Category() Category       { return CategoryIM }
func (chatGuardPlugin) Icon() string             { return "shieldCheck" }
func (chatGuardPlugin) SchemaVersion() int       { return 1 }
func (chatGuardPlugin) SupportedScopes() []Scope { return []Scope{ScopeTarget} }
func (chatGuardPlugin) CustomComponent() string  { return "" }

func (chatGuardPlugin) Evaluate(capCtx capabilities.Context) SupportReport {
	tr := func(s string) string { return i18n.TextL(capCtx.Locale, s) }
	if capCtx.Target != nil && capCtx.Target.IsPrivate() {
		return SupportReport{
			Level:   SupportUnsupported,
			Summary: tr("Chat guard only applies to groups, supergroups, and channels."),
			Missing: []string{tr("Select a managed group or channel target to configure Chat guard.")},
		}
	}
	if !capCtx.Has(capabilities.WriteMessage) {
		return SupportReport{
			Level:   SupportUnsupported,
			Summary: tr("Cannot post replies or announcements in this target."),
			Missing: []string{capCtx.Reason(capabilities.WriteMessage)},
		}
	}

	var limitations []string
	if !capCtx.Has(capabilities.WriteDelete) {
		limitations = append(limitations, capCtx.Reason(capabilities.WriteDelete))
	}
	limitations = append(limitations, capCtx.Notes...)

	if len(limitations) > 0 {
		return SupportReport{
			Level:       SupportPartial,
			Summary:     tr("Replies and scheduled posts are available; some moderation actions require extra admin rights."),
			Limitations: limitations,
		}
	}

	return SupportReport{
		Level:   SupportFull,
		Summary: tr("All moderation replies, triggers, and scheduled announcements are available."),
	}
}

func (chatGuardPlugin) Schema(capCtx capabilities.Context) schemaform.Schema {
	tr := func(s string) string { return i18n.TextL(capCtx.Locale, s) }
	canDelete := capCtx.Has(capabilities.WriteDelete)
	maxKeywordRules := 20
	maxKeywordsPerRule := 10
	maxReplyLen := 1000
	maxSchedules := 5
	maxScheduleName := 60
	maxScheduleText := 2000

	sections := []schemaform.Section{}

	if capCtx.Target == nil || capCtx.Target.IsGroup() {
		sections = append(sections, schemaform.Section{
			Key:         "welcome",
			Title:       tr("Welcome message"),
			Description: tr("Greet newly joined members in this group. Large groups use Telegram chat_member updates."),
			Icon:        "users",
			Fields: []schemaform.Field{
				{
					Key:         "welcome_enabled",
					Type:        schemaform.FieldToggle,
					Label:       tr("Send welcome message"),
					Description: tr("Automatically post a greeting when a new member joins the group."),
					Default:     false,
				},
				{
					Key:         "welcome_text",
					Type:        schemaform.FieldTextarea,
					Label:       tr("Welcome template"),
					Description: tr("Use {name} to insert the joined member's display name."),
					Placeholder: tr("Welcome to the group, {name}!"),
					Required:    true,
					Max:         &maxReplyLen,
					VisibleWhen: &schemaform.Condition{Field: "welcome_enabled", Equals: true},
				},
			},
		})
	}

	sections = append(sections,
		schemaform.Section{
			Key:         "keywords",
			Title:       tr("Keyword auto-reply"),
			Description: tr("Reply automatically when incoming messages match any configured keyword rule (first match wins)."),
			Icon:        "chatBubbleLeftRight",
			Fields: []schemaform.Field{
				{
					Key:       "keyword_rules",
					Type:      schemaform.FieldRepeater,
					Label:     tr("Keyword rules"),
					ItemLabel: tr("Add keyword rule"),
					MaxItems:  &maxKeywordRules,
					ItemFields: []schemaform.Field{
						{
							Key:         "keywords",
							Type:        schemaform.FieldTags,
							Label:       tr("Trigger keywords"),
							Description: tr("Case-insensitive trigger phrases."),
							Placeholder: tr("Add keyword and press Enter"),
							Required:    true,
							MaxItems:    &maxKeywordsPerRule,
						},
						{
							Key:      "match_mode",
							Type:     schemaform.FieldSelect,
							Label:    tr("Match mode"),
							Default:  MatchContains,
							Required: true,
							Options: []schemaform.Option{
								{Value: MatchContains, Label: tr("Contains phrase")},
								{Value: MatchExact, Label: tr("Exact message match")},
							},
						},
						{
							Key:         "reply_text",
							Type:        schemaform.FieldTextarea,
							Label:       tr("Reply text"),
							Placeholder: tr("Type the automatic reply…"),
							Required:    true,
							Max:         &maxReplyLen,
						},
						{
							Key:            "delete_trigger",
							Type:           schemaform.FieldToggle,
							Label:          tr("Delete trigger message"),
							Description:    tr("Remove the triggering message after replying."),
							Default:        false,
							Disabled:       !canDelete,
							DisabledReason: capCtx.Reason(capabilities.WriteDelete),
						},
						{
							Key:     "silent",
							Type:    schemaform.FieldToggle,
							Label:   tr("Silent reply"),
							Default: false,
						},
					},
				},
			},
		},
		schemaform.Section{
			Key:         "schedules",
			Title:       tr("Scheduled announcements"),
			Description: tr("Post recurring notices on a 5-field cron schedule (minimum 15 minutes between runs)."),
			Icon:        "clock",
			Fields: []schemaform.Field{
				{
					Key:       "schedules",
					Type:      schemaform.FieldRepeater,
					Label:     tr("Scheduled posts"),
					ItemLabel: tr("Add schedule"),
					MaxItems:  &maxSchedules,
					ItemFields: []schemaform.Field{
						{
							Key:         "name",
							Type:        schemaform.FieldText,
							Label:       tr("Label"),
							Placeholder: tr("Daily digest reminder"),
							Required:    true,
							Max:         &maxScheduleName,
						},
						{
							Key:         "cron",
							Type:        schemaform.FieldText,
							Label:       tr("Cron schedule"),
							Description: tr("Standard 5-field crontab (min hour dom month dow), at least 15 minutes apart."),
							Placeholder: "0 9 * * *",
							Required:    true,
						},
						{
							Key:         "timezone",
							Type:        schemaform.FieldText,
							Label:       tr("Time zone"),
							Description: tr("IANA time zone name such as UTC or Asia/Shanghai."),
							Default:     "UTC",
							Required:    true,
						},
						{
							Key:         "message_text",
							Type:        schemaform.FieldTextarea,
							Label:       tr("Announcement text"),
							Placeholder: tr("Write the recurring announcement…"),
							Required:    true,
							Max:         &maxScheduleText,
						},
						{
							Key:     "silent",
							Type:    schemaform.FieldToggle,
							Label:   tr("Silent post"),
							Default: false,
						},
					},
				},
			},
		},
	)

	return schemaform.Schema{Sections: sections}
}

func (p chatGuardPlugin) Validate(capCtx capabilities.Context, raw, prev json.RawMessage) (json.RawMessage, error) {
	cleaned, err := schemaform.ValidateForLocale(capCtx.Locale, p.Schema(capCtx), raw, prev)
	if err != nil {
		return nil, err
	}

	cfg := DecodeChatGuardConfig(cleaned)
	for i, sched := range cfg.Schedules {
		if _, err := time.LoadLocation(sched.Timezone); err != nil {
			return nil, errors.New(i18n.FormatL(capCtx.Locale, "scheduled post #%d: invalid timezone %q", i+1, sched.Timezone))
		}
		if err := schemaform.ValidateMinIntervalForLocale(capCtx.Locale, sched.Cron, MinScheduleInterval); err != nil {
			return nil, errors.New(i18n.FormatL(capCtx.Locale, "scheduled post #%d: %v", i+1, err))
		}
	}

	return cleaned, nil
}

func (chatGuardPlugin) Plan(_ context.Context, evt Event, raw json.RawMessage, capCtx capabilities.Context) ([]PlannedAction, error) {
	if !capCtx.Has(capabilities.WriteMessage) {
		return nil, nil
	}
	if evt.Target != nil && evt.Target.IsPrivate() {
		return nil, nil
	}

	cfg := DecodeChatGuardConfig(raw)

	switch evt.Kind {
	case EventMemberJoined:
		if !cfg.WelcomeEnabled || strings.TrimSpace(cfg.WelcomeText) == "" || len(evt.JoinedNames) == 0 {
			return nil, nil
		}
		names := strings.Join(evt.JoinedNames, ", ")
		text := strings.ReplaceAll(cfg.WelcomeText, "{name}", names)

		return []PlannedAction{
			{
				ExecutorAccountID: evt.AccountID,
				DestChatID:        evt.ChatID,
				DestChatType:      evt.ChatType,
				ActionType:        models.TaskActionSendText,
				DedupeSuffix:      "welcome",
				Payload: models.TaskPayload{
					ReplyToID: evt.MessageID,
					Text:      text,
				},
			},
		}, nil

	case EventMessage, EventChannelPost:
		content := strings.TrimSpace(evt.ContentText())
		if content == "" || len(cfg.KeywordRules) == 0 {
			return nil, nil
		}
		lower := strings.ToLower(content)

		for idx, rule := range cfg.KeywordRules {
			if !matchesKeywordRule(lower, rule) {
				continue
			}

			actions := []PlannedAction{
				{
					ExecutorAccountID: evt.AccountID,
					DestChatID:        evt.ChatID,
					DestChatType:      evt.ChatType,
					ActionType:        models.TaskActionSendText,
					DedupeSuffix:      fmt.Sprintf("kw:%d:reply", idx),
					Payload: models.TaskPayload{
						ReplyToID: evt.MessageID,
						Text:      rule.ReplyText,
						Silent:    rule.Silent,
					},
				},
			}
			if rule.DeleteTrigger && capCtx.Has(capabilities.WriteDelete) && evt.MessageID > 0 {
				actions = append(actions, PlannedAction{
					ExecutorAccountID: evt.AccountID,
					DestChatID:        evt.ChatID,
					DestChatType:      evt.ChatType,
					ActionType:        models.TaskActionDeleteMessage,
					DedupeSuffix:      fmt.Sprintf("kw:%d:delete", idx),
					Payload: models.TaskPayload{
						MessageID: evt.MessageID,
					},
				})
			}

			return actions, nil
		}

		return nil, nil

	case EventScheduledTick:
		for idx, sched := range cfg.Schedules {
			if fmt.Sprintf("sched:%d", idx) != evt.ScheduleRuleID {
				continue
			}

			return []PlannedAction{
				{
					ExecutorAccountID: evt.AccountID,
					DestChatID:        evt.ChatID,
					DestChatType:      evt.ChatType,
					ActionType:        models.TaskActionSendText,
					DedupeSuffix:      evt.ScheduleRuleID,
					Payload: models.TaskPayload{
						Text:   sched.MessageText,
						Silent: sched.Silent,
					},
				},
			}, nil
		}

		return nil, nil

	default:
		return nil, nil
	}
}

func matchesKeywordRule(lowerContent string, rule KeywordRule) bool {
	for _, kw := range rule.Keywords {
		kw = strings.ToLower(strings.TrimSpace(kw))
		if kw == "" {
			continue
		}
		if rule.MatchMode == MatchExact {
			if lowerContent == kw {
				return true
			}
		} else if strings.Contains(lowerContent, kw) {
			return true
		}
	}

	return false
}

// ScheduleRuleID returns the stable rule identifier for the i-th schedule in config.
func ScheduleRuleID(index int) string {
	return fmt.Sprintf("sched:%d", index)
}

// AllowedChatGuardChatTypes returns the chat types supported by chat_guard.
func AllowedChatGuardChatTypes() []string {
	return slices.Clone([]string{models.ChatTypeGroup, models.ChatTypeSupergroup, models.ChatTypeChannel})
}
