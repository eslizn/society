package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"app/capabilities"
	"app/i18n"
	"app/models"
	"app/schemaform"
)

const (
	ReplyModeAuto    = "auto"
	ReplyModePassive = "passive"
	ReplyModeDM      = "dm"
	ReplyModeComment = "comment"
)

type ResponderKeywordRule struct {
	Keywords  []string `json:"keywords"`
	MatchMode string   `json:"match_mode"`
	ReplyMode string   `json:"reply_mode"`
	ReplyText string   `json:"reply_text"`
}

// CommentDMResponderConfig configures subscribe/follower welcome messages,
// keyword auto-replies, and fallback DM/comment responses.
type CommentDMResponderConfig struct {
	WelcomeEnabled  bool                   `json:"welcome_enabled"`
	WelcomeText     string                 `json:"welcome_text"`
	KeywordRules    []ResponderKeywordRule `json:"keyword_rules"`
	FallbackEnabled bool                   `json:"fallback_enabled"`
	FallbackText    string                 `json:"fallback_text"`
}

func DecodeCommentDMResponderConfig(raw json.RawMessage) CommentDMResponderConfig {
	var cfg CommentDMResponderConfig
	if len(raw) == 0 {
		return cfg
	}
	_ = json.Unmarshal(raw, &cfg)

	return cfg
}

type commentDMResponderPlugin struct{}

func (commentDMResponderPlugin) Key() string   { return CommentDMResponderKey }
func (commentDMResponderPlugin) Label() string { return "Comment & DM responder" }
func (commentDMResponderPlugin) Description() string {
	return "Audience engagement automation: new follower welcome, keyword auto-replies, and fallback direct message replies."
}
func (commentDMResponderPlugin) Category() Category       { return CategoryEngagement }
func (commentDMResponderPlugin) Icon() string             { return "chatBubbleLeftRight" }
func (commentDMResponderPlugin) SchemaVersion() int       { return 1 }
func (commentDMResponderPlugin) SupportedScopes() []Scope { return []Scope{ScopeAccount, ScopeTarget} }
func (commentDMResponderPlugin) CustomComponent() string  { return "" }

func (commentDMResponderPlugin) Evaluate(capCtx capabilities.Context) SupportReport {
	tr := func(s string) string { return i18n.TextL(capCtx.Locale, s) }

	canPassive := capCtx.Has(capabilities.EngageKeywordAutoReply)
	canDM := capCtx.Has(capabilities.EngageReplyDM)
	canComment := capCtx.Has(capabilities.EngageReplyComment)

	if !canPassive && !canDM && !canComment {
		reason := capCtx.Reason(capabilities.EngageReplyDM)
		if reason == "" {
			reason = capCtx.Reason(capabilities.EngageKeywordAutoReply)
		}

		return SupportReport{
			Level:   SupportUnsupported,
			Summary: tr("Direct message and comment auto-replies are unavailable for this account."),
			Missing: []string{reason},
		}
	}

	var limitations []string
	if !canDM {
		limitations = append(limitations, capCtx.Reason(capabilities.EngageReplyDM))
	}
	if !canComment {
		limitations = append(limitations, tr("Comment replies are not yet exposed by this platform driver; direct message and keyword replies are active."))
	}
	limitations = append(limitations, capCtx.Notes...)

	if canDM || (canPassive && canComment) {
		if len(capCtx.Notes) > 0 {
			return SupportReport{
				Level:       SupportPartial,
				Summary:     tr("Auto-replies are available with platform-specific constraints."),
				Limitations: limitations,
			}
		}

		return SupportReport{
			Level:   SupportFull,
			Summary: tr("Welcome greetings, keyword auto-replies, and direct message replies are ready."),
		}
	}

	return SupportReport{
		Level:       SupportPartial,
		Summary:     tr("Synchronous passive keyword auto-replies are available; async 48-hour customer service replies require higher verification."),
		Limitations: limitations,
	}
}

func (commentDMResponderPlugin) Schema(capCtx capabilities.Context) schemaform.Schema {
	tr := func(s string) string { return i18n.TextL(capCtx.Locale, s) }
	canPassive := capCtx.Has(capabilities.EngageKeywordAutoReply)
	canDM := capCtx.Has(capabilities.EngageReplyDM)
	canComment := capCtx.Has(capabilities.EngageReplyComment)

	maxRules := 30
	maxKeywords := 12
	maxReply := 1000

	replyOptions := []schemaform.Option{
		{
			Value:       ReplyModeAuto,
			Label:       tr("Auto (best supported channel)"),
			Description: tr("Uses synchronous passive reply when supported, or queues an async DM/comment reply."),
		},
		{
			Value:          ReplyModePassive,
			Label:          tr("Passive webhook reply (5s)"),
			Description:    tr("Replies synchronously inside the webhook response (works on unverified Official Accounts)."),
			Disabled:       !canPassive,
			DisabledReason: capCtx.Reason(capabilities.EngageKeywordAutoReply),
		},
		{
			Value:          ReplyModeDM,
			Label:          tr("Async direct message / 48h CS API"),
			Description:    tr("Queues an outbound direct message or 48-hour customer service reply."),
			Disabled:       !canDM,
			DisabledReason: capCtx.Reason(capabilities.EngageReplyDM),
		},
		{
			Value:          ReplyModeComment,
			Label:          tr("Comment reply"),
			Description:    tr("Replies directly under the triggering post comment."),
			Disabled:       !canComment,
			DisabledReason: tr("Comment replies are unavailable on this platform or account."),
		},
	}

	return schemaform.Schema{
		Sections: []schemaform.Section{
			{
				Key:         "welcome",
				Title:       tr("New follower welcome"),
				Description: tr("Send an automatic greeting when a user subscribes or starts a direct conversation."),
				Icon:        "users",
				Fields: []schemaform.Field{
					{
						Key:         "welcome_enabled",
						Type:        schemaform.FieldToggle,
						Label:       tr("Enable welcome greeting"),
						Description: tr("Triggered automatically on Official Account subscribe events."),
						Default:     false,
					},
					{
						Key:         "welcome_text",
						Type:        schemaform.FieldTextarea,
						Label:       tr("Welcome message"),
						Placeholder: tr("Thanks for following! Reply with 'help' to see available guides."),
						Required:    true,
						Max:         &maxReply,
						VisibleWhen: &schemaform.Condition{Field: "welcome_enabled", Equals: true},
					},
				},
			},
			{
				Key:         "keywords",
				Title:       tr("Keyword auto-reply"),
				Description: tr("Automatically respond when incoming direct messages or comments match a keyword rule (first match wins)."),
				Icon:        "chatBubbleLeftRight",
				Fields: []schemaform.Field{
					{
						Key:       "keyword_rules",
						Type:      schemaform.FieldRepeater,
						Label:     tr("Keyword rules"),
						ItemLabel: tr("Add keyword rule"),
						MaxItems:  &maxRules,
						ItemFields: []schemaform.Field{
							{
								Key:         "keywords",
								Type:        schemaform.FieldTags,
								Label:       tr("Keywords"),
								Description: tr("Case-insensitive keywords or menu keys."),
								Placeholder: tr("pricing, docs, help"),
								Required:    true,
								MaxItems:    &maxKeywords,
							},
							{
								Key:      "match_mode",
								Type:     schemaform.FieldSelect,
								Label:    tr("Match mode"),
								Default:  MatchContains,
								Required: true,
								Options: []schemaform.Option{
									{Value: MatchContains, Label: tr("Contains")},
									{Value: MatchExact, Label: tr("Exact match")},
								},
							},
							{
								Key:      "reply_mode",
								Type:     schemaform.FieldSelect,
								Label:    tr("Delivery channel"),
								Default:  ReplyModeAuto,
								Required: true,
								Options:  replyOptions,
							},
							{
								Key:         "reply_text",
								Type:        schemaform.FieldTextarea,
								Label:       tr("Reply text"),
								Placeholder: tr("Here is the latest link and guide..."),
								Required:    true,
								Max:         &maxReply,
							},
						},
					},
				},
			},
			{
				Key:         "fallback",
				Title:       tr("Default fallback reply"),
				Description: tr("Optional catch-all reply sent when an incoming direct message matches no keyword rule."),
				Icon:        "informationCircle",
				Fields: []schemaform.Field{
					{
						Key:     "fallback_enabled",
						Type:    schemaform.FieldToggle,
						Label:   tr("Send fallback reply"),
						Default: false,
					},
					{
						Key:         "fallback_text",
						Type:        schemaform.FieldTextarea,
						Label:       tr("Fallback message"),
						Placeholder: tr("Thanks for reaching out! We'll get back to you shortly."),
						Required:    true,
						Max:         &maxReply,
						VisibleWhen: &schemaform.Condition{Field: "fallback_enabled", Equals: true},
					},
				},
			},
		},
	}
}

func (p commentDMResponderPlugin) Validate(capCtx capabilities.Context, raw, prev json.RawMessage) (json.RawMessage, error) {
	return schemaform.ValidateForLocale(capCtx.Locale, p.Schema(capCtx), raw, prev)
}

func (commentDMResponderPlugin) Plan(_ context.Context, evt Event, rawCfg json.RawMessage, capCtx capabilities.Context) ([]PlannedAction, error) {
	if evt.IsRelayLoop {
		return nil, nil
	}
	cfg := DecodeCommentDMResponderConfig(rawCfg)

	platform := evt.Platform
	if platform == "" {
		platform = capCtx.Platform
	}

	// New follower / subscriber greeting (e.g. WeChat OA subscribe event).
	if evt.Kind == EventMemberJoined && platform != models.PlatformTelegram {
		if !cfg.WelcomeEnabled || strings.TrimSpace(cfg.WelcomeText) == "" {
			return nil, nil
		}

		return buildResponderAction(platform, evt, capCtx, cfg.WelcomeText, ReplyModeAuto, "welcome"), nil
	}

	isPrivateIM := evt.Kind == EventMessage && evt.ChatType == models.ChatTypePrivate && evt.SenderAuthorized
	isDirectOrComment := evt.Kind == EventDirectMessage || evt.Kind == EventComment || evt.Kind == EventMention
	if !isDirectOrComment && !isPrivateIM {
		return nil, nil
	}

	text := strings.TrimSpace(evt.ContentText())
	if text != "" {
		for idx, rule := range cfg.KeywordRules {
			if matchResponderKeywords(text, rule.Keywords, rule.MatchMode) {
				return buildResponderAction(platform, evt, capCtx, rule.ReplyText, rule.ReplyMode, fmt.Sprintf("kw:%d", idx)), nil
			}
		}
	}

	if cfg.FallbackEnabled && strings.TrimSpace(cfg.FallbackText) != "" && evt.Kind != EventComment && evt.Kind != EventMention {
		return buildResponderAction(platform, evt, capCtx, cfg.FallbackText, ReplyModeAuto, "fallback"), nil
	}

	return nil, nil
}

func buildResponderAction(platform string, evt Event, capCtx capabilities.Context, replyText, mode, suffix string) []PlannedAction {
	replyText = strings.TrimSpace(replyText)
	if replyText == "" {
		return nil
	}

	if evt.Kind == EventComment || evt.Kind == EventMention {
		if !capCtx.Has(capabilities.EngageReplyComment) {
			return nil
		}

		return []PlannedAction{{
			Platform:          platform,
			ExecutorAccountID: capCtx.Account.ID,
			DestExternalID:    evt.ExternalChatID,
			DestKind:          models.TargetKindPostComments,
			ActionType:        models.TaskActionReplyComment,
			Payload: models.TaskPayload{
				Text:            replyText,
				ExternalReplyTo: evt.ExternalMessageID,
			},
			DedupeSuffix: "responder:" + suffix,
		}}
	}

	publishMode := "async"
	if platform == models.PlatformWeChatOA {
		switch mode {
		case ReplyModePassive:
			if !capCtx.Has(capabilities.EngageKeywordAutoReply) {
				return nil
			}
			publishMode = "passive"
		case ReplyModeDM:
			if !capCtx.Has(capabilities.EngageReplyDM) {
				return nil
			}
			publishMode = "async"
		default:
			if capCtx.Has(capabilities.EngageKeywordAutoReply) {
				publishMode = "passive"
			} else if capCtx.Has(capabilities.EngageReplyDM) {
				publishMode = "async"
			} else {
				return nil
			}
		}
	} else {
		if !capCtx.Has(capabilities.EngageReplyDM) && !capCtx.Has(capabilities.WriteMessage) {
			return nil
		}
	}

	destExternal := evt.ExternalSenderID
	if destExternal == "" {
		destExternal = evt.ExternalChatID
	}

	return []PlannedAction{{
		Platform:          platform,
		ExecutorAccountID: capCtx.Account.ID,
		DestChatID:        evt.ChatID,
		DestChatType:      models.ChatTypePrivate,
		DestExternalID:    destExternal,
		DestKind:          models.TargetKindChatPrivate,
		ActionType:        models.TaskActionSendDM,
		Payload: models.TaskPayload{
			Text:            replyText,
			ReplyToID:       evt.MessageID,
			ExternalReplyTo: evt.ExternalSenderID,
			PublishMode:     publishMode,
		},
		DedupeSuffix: "responder:" + suffix,
	}}
}

func matchResponderKeywords(text string, keywords []string, mode string) bool {
	lowerText := strings.ToLower(strings.TrimSpace(text))
	if lowerText == "" {
		return false
	}
	for _, kw := range keywords {
		lowerKW := strings.ToLower(strings.TrimSpace(kw))
		if lowerKW == "" {
			continue
		}
		if mode == MatchExact {
			if lowerText == lowerKW {
				return true
			}
		} else if strings.Contains(lowerText, lowerKW) {
			return true
		}
	}

	return false
}
