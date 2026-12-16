package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"app/capabilities"
	"app/i18n"
	"app/models"
	"app/modules"
	"app/schemaform"
)

const (
	RelayModeDirect = "direct"
	RelayModeBot    = "relay_bot"

	MediaStrategyTextAndLink   = "text_and_link"
	MediaStrategyReuploadMedia = "reupload_media"
	MediaStrategySkipMedia     = "skip_media"

	KindText = "text"
)

type RelayRoute struct {
	Name            string   `json:"name"`
	DeliveryMode    string   `json:"delivery_mode"`
	RelayBotID      string   `json:"relay_bot_id"`
	DestTargetID    string   `json:"dest_target_id"`
	MediaStrategy   string   `json:"media_strategy"`
	Kinds           []string `json:"kinds"`
	IncludeKeywords []string `json:"include_keywords"`
	Silent          bool     `json:"silent"`
}

type MessageRelayConfig struct {
	Routes []RelayRoute `json:"routes"`
}

func DecodeMessageRelayConfig(raw json.RawMessage) MessageRelayConfig {
	var cfg MessageRelayConfig
	if len(raw) == 0 {
		return cfg
	}
	_ = json.Unmarshal(raw, &cfg)

	return cfg
}

type messageRelayPlugin struct{}

func (messageRelayPlugin) Key() string { return MessageRelayKey }
func (messageRelayPlugin) Label() string {
	return "Message relay"
}
func (messageRelayPlugin) Description() string {
	return "Route and forward matching channel, group, or private messages to destination targets with loop protection."
}
func (messageRelayPlugin) Category() Category       { return CategoryRelay }
func (messageRelayPlugin) Icon() string             { return "paperAirplane" }
func (messageRelayPlugin) SchemaVersion() int       { return 1 }
func (messageRelayPlugin) SupportedScopes() []Scope { return []Scope{ScopeTarget} }
func (messageRelayPlugin) CustomComponent() string  { return "" }

func (messageRelayPlugin) Evaluate(capCtx capabilities.Context) SupportReport {
	tr := func(s string) string { return i18n.TextL(capCtx.Locale, s) }
	canDirect := capCtx.Has(capabilities.WriteForward) && capCtx.Has(capabilities.RelayDirectMedia)
	canRelay := capCtx.Has(capabilities.RelayViaBotText)

	if !canDirect && !canRelay {
		return SupportReport{
			Level:   SupportUnsupported,
			Summary: tr("Neither direct forwarding nor Bot relay is available for this target."),
			Missing: []string{
				capCtx.Reason(capabilities.WriteForward),
				capCtx.Reason(capabilities.RelayViaBotText),
			},
		}
	}

	destOptions := relayDestinationOptions(capCtx)
	if !canDirect && canRelay {
		limitations := []string{
			tr("Direct forwarding is disabled; routes will deliver through one of your enabled Bot accounts."),
		}
		if !capCtx.Has(capabilities.RelayReuploadMedia) {
			limitations = append(limitations, capCtx.Reason(capabilities.RelayReuploadMedia))
		}
		if len(destOptions) == 0 {
			limitations = append(limitations, tr("Add or sync at least one other destination target before configuring routes."))
		}

		return SupportReport{
			Level:       SupportPartial,
			Summary:     tr("Bot relay mode active (read-only source)."),
			Limitations: limitations,
		}
	}

	limitations := slices.Clone(capCtx.Notes)
	if len(destOptions) == 0 {
		limitations = append(limitations, tr("Sync at least one additional destination target under any of your accounts to pick a relay destination."))
	}
	if len(limitations) > 0 {
		return SupportReport{
			Level:       SupportPartial,
			Summary:     tr("Relay available with minor constraints."),
			Limitations: limitations,
		}
	}

	return SupportReport{
		Level:   SupportFull,
		Summary: tr("Direct forwarding and Bot relay are available."),
	}
}

func relayDestinationOptions(capCtx capabilities.Context) []schemaform.Option {
	var currentID int64
	if capCtx.Target != nil {
		currentID = capCtx.Target.ID
	}

	options := make([]schemaform.Option, 0, len(capCtx.OwnerTargets))
	for _, target := range capCtx.OwnerTargets {
		if target.ID == currentID || !target.IsActiveMembership() {
			continue
		}
		chatTypeLabel := i18n.TextL(capCtx.Locale, target.ChatType)
		label := fmt.Sprintf("%s (%s)", target.Label(), chatTypeLabel)
		if target.Username != "" && target.Title != "" {
			label = fmt.Sprintf("%s (@%s · %s)", target.Title, target.Username, chatTypeLabel)
		}
		options = append(options, schemaform.Option{
			Value:       strconv.FormatInt(target.ID, 10),
			Label:       label,
			Description: i18n.FormatL(capCtx.Locale, "Chat %d", target.TelegramChatID),
		})
	}

	return options
}

func relayBotOptions(capCtx capabilities.Context) []schemaform.Option {
	options := make([]schemaform.Option, 0, len(capCtx.OwnerBots))
	for _, bot := range capCtx.OwnerBots {
		if !bot.IsBot() {
			continue
		}
		opt := schemaform.Option{
			Value: strconv.FormatInt(bot.ID, 10),
			Label: bot.Label(),
		}
		if !bot.Enabled {
			opt.Disabled = true
			opt.DisabledReason = i18n.TextL(capCtx.Locale, "Enable this Bot account first to use it for relay delivery.")
		}
		options = append(options, opt)
	}

	return options
}

func (messageRelayPlugin) Schema(capCtx capabilities.Context) schemaform.Schema {
	tr := func(s string) string { return i18n.TextL(capCtx.Locale, s) }
	canDirect := capCtx.Has(capabilities.WriteForward) && capCtx.Has(capabilities.RelayDirectMedia)
	canRelay := capCtx.Has(capabilities.RelayViaBotText)
	canReupload := capCtx.Has(capabilities.RelayReuploadMedia)

	defaultMode := RelayModeDirect
	if !canDirect && canRelay {
		defaultMode = RelayModeBot
	}

	maxRoutes := 10
	maxKeywords := 20
	maxNameLen := 60

	reuploadLabel := tr("Re-upload media via Bot")
	if capCtx.MediaBridgeMaxMB > 0 {
		reuploadLabel = i18n.FormatL(capCtx.Locale, "Re-upload media via Bot (up to %d MB)", capCtx.MediaBridgeMaxMB)
	}

	return schemaform.Schema{
		Sections: []schemaform.Section{
			{
				Key:         "routes",
				Title:       tr("Relay routes"),
				Description: tr("Define up to 10 forwarding rules for messages received in this target."),
				Icon:        "paperAirplane",
				Fields: []schemaform.Field{
					{
						Key:       "routes",
						Type:      schemaform.FieldRepeater,
						Label:     tr("Routing rules"),
						ItemLabel: tr("Add route"),
						MaxItems:  &maxRoutes,
						ItemFields: []schemaform.Field{
							{
								Key:         "name",
								Type:        schemaform.FieldText,
								Label:       tr("Rule name"),
								Placeholder: tr("Forward announcements"),
								Required:    true,
								Max:         &maxNameLen,
							},
							{
								Key:      "delivery_mode",
								Type:     schemaform.FieldSelect,
								Label:    tr("Delivery channel"),
								Default:  defaultMode,
								Required: true,
								Options: []schemaform.Option{
									{
										Value:          RelayModeDirect,
										Label:          tr("Direct (zero-copy copyMessage / forward)"),
										Description:    tr("Forwards using the current account without downloading file bodies."),
										Disabled:       !canDirect,
										DisabledReason: capCtx.Reason(capabilities.WriteForward),
									},
									{
										Value:          RelayModeBot,
										Label:          tr("Relay via Bot account"),
										Description:    tr("Delivers through one of your enabled Bots (ideal for read-only Personal listening)."),
										Disabled:       !canRelay,
										DisabledReason: capCtx.Reason(capabilities.RelayViaBotText),
									},
								},
							},
							{
								Key:         "relay_bot_id",
								Type:        schemaform.FieldAccountPicker,
								Label:       tr("Relay Bot"),
								Description: tr("Bot account that sends the relayed message to the destination target."),
								Required:    true,
								Options:     relayBotOptions(capCtx),
								VisibleWhen: &schemaform.Condition{Field: "delivery_mode", Equals: RelayModeBot},
							},
							{
								Key:         "dest_target_id",
								Type:        schemaform.FieldTargetPicker,
								Label:       tr("Destination target"),
								Description: tr("Where matching messages are delivered. Self-loops are excluded automatically."),
								Required:    true,
								Options:     relayDestinationOptions(capCtx),
							},
							{
								Key:         "media_strategy",
								Type:        schemaform.FieldSelect,
								Label:       tr("Media handling"),
								Description: tr("Choose how attachments are handled when relaying via a separate Bot."),
								Default:     MediaStrategyTextAndLink,
								VisibleWhen: &schemaform.Condition{Field: "delivery_mode", Equals: RelayModeBot},
								Options: []schemaform.Option{
									{
										Value:       MediaStrategyTextAndLink,
										Label:       tr("Text & public source link (zero download)"),
										Description: tr("Sends caption/text plus a verified t.me link for public channels."),
									},
									{
										Value:          MediaStrategyReuploadMedia,
										Label:          reuploadLabel,
										Description:    tr("Streams media within server limits and uploads via Bot without persistent storage."),
										Disabled:       !canReupload,
										DisabledReason: capCtx.Reason(capabilities.RelayReuploadMedia),
									},
									{
										Value:       MediaStrategySkipMedia,
										Label:       tr("Skip media (text only)"),
										Description: tr("Ignore attachments and relay only text content."),
									},
								},
							},
							{
								Key:         "kinds",
								Type:        schemaform.FieldMultiSelect,
								Label:       tr("Content filter"),
								Description: tr("Leave empty to match all supported content types."),
								Default:     []string{},
								Options: []schemaform.Option{
									{Value: KindText, Label: tr("Text messages")},
									{Value: modules.KindDocument, Label: tr("Documents")},
									{Value: modules.KindPhoto, Label: tr("Photos")},
									{Value: modules.KindVideo, Label: tr("Videos")},
									{Value: modules.KindAudio, Label: tr("Audio")},
								},
							},
							{
								Key:         "include_keywords",
								Type:        schemaform.FieldTags,
								Label:       tr("Required keywords"),
								Description: tr("Optional case-insensitive keywords. Leave empty to match any text."),
								Placeholder: tr("Add keyword and press Enter"),
								MaxItems:    &maxKeywords,
							},
							{
								Key:         "silent",
								Type:        schemaform.FieldToggle,
								Label:       tr("Silent delivery"),
								Description: tr("Send relayed messages without notification sound."),
								Default:     false,
							},
						},
					},
				},
			},
		},
	}
}

func (p messageRelayPlugin) Validate(capCtx capabilities.Context, raw, prev json.RawMessage) (json.RawMessage, error) {
	cleaned, err := schemaform.ValidateForLocale(capCtx.Locale, p.Schema(capCtx), raw, prev)
	if err != nil {
		return nil, err
	}

	cfg := DecodeMessageRelayConfig(cleaned)
	var sourceID int64
	if capCtx.Target != nil {
		sourceID = capCtx.Target.ID
	}
	targetByID := make(map[int64]models.AccountTarget, len(capCtx.OwnerTargets))
	for _, target := range capCtx.OwnerTargets {
		targetByID[target.ID] = target
	}

	for i, route := range cfg.Routes {
		destID, err := strconv.ParseInt(route.DestTargetID, 10, 64)
		if err != nil || destID <= 0 {
			return nil, errors.New(i18n.FormatL(capCtx.Locale, "route #%d: invalid destination target", i+1))
		}
		if sourceID != 0 && destID == sourceID {
			return nil, errors.New(i18n.FormatL(capCtx.Locale, "route #%d: destination cannot be the same as the source target", i+1))
		}
		dest, ok := targetByID[destID]
		if !ok {
			return nil, errors.New(i18n.FormatL(capCtx.Locale, "route #%d: destination target is not owned by this account", i+1))
		}
		if route.DeliveryMode == RelayModeDirect && dest.AccountID != capCtx.Account.ID {
			return nil, errors.New(i18n.FormatL(capCtx.Locale, "route #%d: direct forwarding requires a destination target on the same account; choose Relay via Bot for cross-account delivery", i+1))
		}
		if route.DeliveryMode == RelayModeBot {
			botID, err := strconv.ParseInt(route.RelayBotID, 10, 64)
			if err != nil || botID <= 0 {
				return nil, errors.New(i18n.FormatL(capCtx.Locale, "route #%d: select a valid relay Bot", i+1))
			}
			if dest.AccountID != botID {
				return nil, errors.New(i18n.FormatL(capCtx.Locale, "route #%d: destination target must belong to the selected relay Bot", i+1))
			}
		}
	}

	return cleaned, nil
}

func (messageRelayPlugin) Plan(_ context.Context, evt Event, raw json.RawMessage, capCtx capabilities.Context) ([]PlannedAction, error) {
	if (evt.Kind != EventMessage && evt.Kind != EventChannelPost) || evt.IsRelayLoop {
		return nil, nil
	}

	cfg := DecodeMessageRelayConfig(raw)
	if len(cfg.Routes) == 0 {
		return nil, nil
	}

	targetByID := make(map[int64]models.AccountTarget, len(capCtx.OwnerTargets))
	for _, target := range capCtx.OwnerTargets {
		targetByID[target.ID] = target
	}

	contentKind := evt.MediaKind
	if contentKind == "" {
		if strings.TrimSpace(evt.Text) == "" {
			return nil, nil
		}
		contentKind = KindText
	}
	text := strings.TrimSpace(evt.ContentText())

	var actions []PlannedAction
	for idx, route := range cfg.Routes {
		if len(route.Kinds) > 0 && !slices.Contains(route.Kinds, contentKind) {
			continue
		}
		if len(route.IncludeKeywords) > 0 && !matchesAnyKeyword(text, route.IncludeKeywords) {
			continue
		}

		destID, err := strconv.ParseInt(route.DestTargetID, 10, 64)
		if err != nil {
			continue
		}
		dest, ok := targetByID[destID]
		if !ok || (evt.Target != nil && dest.ID == evt.Target.ID) {
			continue
		}

		suffix := fmt.Sprintf("route:%d", idx)

		switch route.DeliveryMode {
		case RelayModeDirect:
			if !capCtx.Has(capabilities.WriteForward) || dest.AccountID != evt.AccountID {
				continue
			}
			if evt.HasProtectedContent {
				continue
			}
			actions = append(actions, PlannedAction{
				ExecutorAccountID: evt.AccountID,
				DestChatID:        dest.TelegramChatID,
				DestChatType:      dest.ChatType,
				ActionType:        models.TaskActionCopyMessage,
				DedupeSuffix:      suffix,
				Payload: models.TaskPayload{
					FromChatID:      evt.ChatID,
					MessageID:       evt.MessageID,
					Silent:          route.Silent,
					RecordRelayLoop: true,
				},
			})
		case RelayModeBot:
			botID, err := strconv.ParseInt(route.RelayBotID, 10, 64)
			if err != nil || botID <= 0 || dest.AccountID != botID {
				continue
			}

			if evt.MediaKind != "" {
				switch route.MediaStrategy {
				case MediaStrategySkipMedia:
					if text == "" {
						continue
					}
					actions = append(actions, PlannedAction{
						ExecutorAccountID: botID,
						DestChatID:        dest.TelegramChatID,
						DestChatType:      dest.ChatType,
						ActionType:        models.TaskActionSendText,
						DedupeSuffix:      suffix,
						Payload: models.TaskPayload{
							Text:            text,
							Silent:          route.Silent,
							RecordRelayLoop: true,
						},
					})
				case MediaStrategyReuploadMedia:
					if evt.HasProtectedContent || (evt.Target != nil && evt.Target.Permissions().HasProtectedContent) {
						continue
					}
					if botID == evt.AccountID {
						actions = append(actions, PlannedAction{
							ExecutorAccountID: botID,
							DestChatID:        dest.TelegramChatID,
							DestChatType:      dest.ChatType,
							ActionType:        models.TaskActionCopyMessage,
							DedupeSuffix:      suffix,
							Payload: models.TaskPayload{
								FromChatID:      evt.ChatID,
								MessageID:       evt.MessageID,
								Silent:          route.Silent,
								RecordRelayLoop: true,
							},
						})
					} else {
						actions = append(actions, PlannedAction{
							ExecutorAccountID: botID,
							DestChatID:        dest.TelegramChatID,
							DestChatType:      dest.ChatType,
							ActionType:        models.TaskActionReuploadMedia,
							DedupeSuffix:      suffix,
							Payload: models.TaskPayload{
								FromChatID:      evt.ChatID,
								MessageID:       evt.MessageID,
								MediaKind:       evt.MediaKind,
								Text:            text,
								Silent:          route.Silent,
								RecordRelayLoop: true,
							},
						})
					}
				default: // text_and_link
					body := formatRelayTextAndLink(evt, text)
					if body == "" {
						continue
					}
					actions = append(actions, PlannedAction{
						ExecutorAccountID: botID,
						DestChatID:        dest.TelegramChatID,
						DestChatType:      dest.ChatType,
						ActionType:        models.TaskActionSendText,
						DedupeSuffix:      suffix,
						Payload: models.TaskPayload{
							Text:            body,
							Silent:          route.Silent,
							RecordRelayLoop: true,
						},
					})
				}
			} else if text != "" {
				body := formatRelayTextAndLink(evt, text)
				actions = append(actions, PlannedAction{
					ExecutorAccountID: botID,
					DestChatID:        dest.TelegramChatID,
					DestChatType:      dest.ChatType,
					ActionType:        models.TaskActionSendText,
					DedupeSuffix:      suffix,
					Payload: models.TaskPayload{
						Text:            body,
						Silent:          route.Silent,
						RecordRelayLoop: true,
					},
				})
			}
		}
	}

	return actions, nil
}

func matchesAnyKeyword(text string, keywords []string) bool {
	lower := strings.ToLower(text)
	for _, kw := range keywords {
		kw = strings.ToLower(strings.TrimSpace(kw))
		if kw != "" && strings.Contains(lower, kw) {
			return true
		}
	}

	return false
}

func formatRelayTextAndLink(evt Event, text string) string {
	var link string
	if evt.Target != nil && evt.Target.IsChannel() && evt.Target.Username != "" &&
		!evt.HasProtectedContent && !evt.Target.Permissions().HasProtectedContent && evt.MessageID > 0 {
		link = fmt.Sprintf("https://t.me/%s/%d", evt.Target.Username, evt.MessageID)
	}
	switch {
	case text != "" && link != "":
		return text + "\n\n" + link
	case text != "":
		return text
	default:
		return link
	}
}
