package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"app/capabilities"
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
func (messageRelayPlugin) Icon() string             { return "paperAirplane" }
func (messageRelayPlugin) SchemaVersion() int       { return 1 }
func (messageRelayPlugin) SupportedScopes() []Scope { return []Scope{ScopeTarget} }
func (messageRelayPlugin) CustomComponent() string  { return "" }

func (messageRelayPlugin) Evaluate(capCtx capabilities.Context) SupportReport {
	canDirect := capCtx.Has(capabilities.WriteForward) && capCtx.Has(capabilities.RelayDirectMedia)
	canRelay := capCtx.Has(capabilities.RelayViaBotText)

	if !canDirect && !canRelay {
		return SupportReport{
			Level:   SupportUnsupported,
			Summary: "Neither direct forwarding nor Bot relay is available for this target.",
			Missing: []string{
				capCtx.Reason(capabilities.WriteForward),
				capCtx.Reason(capabilities.RelayViaBotText),
			},
		}
	}

	destOptions := relayDestinationOptions(capCtx)
	if !canDirect && canRelay {
		limitations := []string{
			"Direct forwarding is disabled; routes will deliver through one of your enabled Bot accounts.",
		}
		if !capCtx.Has(capabilities.RelayReuploadMedia) {
			limitations = append(limitations, capCtx.Reason(capabilities.RelayReuploadMedia))
		}
		if len(destOptions) == 0 {
			limitations = append(limitations, "Add or sync at least one other destination target before configuring routes.")
		}

		return SupportReport{
			Level:       SupportPartial,
			Summary:     "Bot relay mode active (read-only source).",
			Limitations: limitations,
		}
	}

	limitations := slices.Clone(capCtx.Notes)
	if len(destOptions) == 0 {
		limitations = append(limitations, "Sync at least one additional destination target under any of your accounts to pick a relay destination.")
	}
	if len(limitations) > 0 {
		return SupportReport{
			Level:       SupportPartial,
			Summary:     "Relay available with minor constraints.",
			Limitations: limitations,
		}
	}

	return SupportReport{
		Level:   SupportFull,
		Summary: "Direct forwarding and Bot relay are available.",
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
		label := fmt.Sprintf("%s (%s)", target.Label(), target.ChatType)
		if target.Username != "" && target.Title != "" {
			label = fmt.Sprintf("%s (@%s · %s)", target.Title, target.Username, target.ChatType)
		}
		options = append(options, schemaform.Option{
			Value:       strconv.FormatInt(target.ID, 10),
			Label:       label,
			Description: fmt.Sprintf("Chat %d", target.TelegramChatID),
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
			opt.DisabledReason = "Enable this Bot account first to use it for relay delivery."
		}
		options = append(options, opt)
	}

	return options
}

func (messageRelayPlugin) Schema(capCtx capabilities.Context) schemaform.Schema {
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

	reuploadLabel := "Re-upload media via Bot"
	if capCtx.MediaBridgeMaxMB > 0 {
		reuploadLabel = fmt.Sprintf("Re-upload media via Bot (up to %d MB)", capCtx.MediaBridgeMaxMB)
	}

	return schemaform.Schema{
		Sections: []schemaform.Section{
			{
				Key:         "routes",
				Title:       "Relay routes",
				Description: "Define up to 10 forwarding rules for messages received in this target.",
				Icon:        "paperAirplane",
				Fields: []schemaform.Field{
					{
						Key:       "routes",
						Type:      schemaform.FieldRepeater,
						Label:     "Routing rules",
						ItemLabel: "Add route",
						MaxItems:  &maxRoutes,
						ItemFields: []schemaform.Field{
							{
								Key:         "name",
								Type:        schemaform.FieldText,
								Label:       "Rule name",
								Placeholder: "Forward announcements",
								Required:    true,
								Max:         &maxNameLen,
							},
							{
								Key:      "delivery_mode",
								Type:     schemaform.FieldSelect,
								Label:    "Delivery channel",
								Default:  defaultMode,
								Required: true,
								Options: []schemaform.Option{
									{
										Value:          RelayModeDirect,
										Label:          "Direct (zero-copy copyMessage / forward)",
										Description:    "Forwards using the current account without downloading file bodies.",
										Disabled:       !canDirect,
										DisabledReason: capCtx.Reason(capabilities.WriteForward),
									},
									{
										Value:          RelayModeBot,
										Label:          "Relay via Bot account",
										Description:    "Delivers through one of your enabled Bots (ideal for read-only Personal listening).",
										Disabled:       !canRelay,
										DisabledReason: capCtx.Reason(capabilities.RelayViaBotText),
									},
								},
							},
							{
								Key:         "relay_bot_id",
								Type:        schemaform.FieldAccountPicker,
								Label:       "Relay Bot",
								Description: "Bot account that sends the relayed message to the destination target.",
								Required:    true,
								Options:     relayBotOptions(capCtx),
								VisibleWhen: &schemaform.Condition{Field: "delivery_mode", Equals: RelayModeBot},
							},
							{
								Key:         "dest_target_id",
								Type:        schemaform.FieldTargetPicker,
								Label:       "Destination target",
								Description: "Where matching messages are delivered. Self-loops are excluded automatically.",
								Required:    true,
								Options:     relayDestinationOptions(capCtx),
							},
							{
								Key:         "media_strategy",
								Type:        schemaform.FieldSelect,
								Label:       "Media handling",
								Description: "Choose how attachments are handled when relaying via a separate Bot.",
								Default:     MediaStrategyTextAndLink,
								VisibleWhen: &schemaform.Condition{Field: "delivery_mode", Equals: RelayModeBot},
								Options: []schemaform.Option{
									{
										Value:       MediaStrategyTextAndLink,
										Label:       "Text & public source link (zero download)",
										Description: "Sends caption/text plus a verified t.me link for public channels.",
									},
									{
										Value:          MediaStrategyReuploadMedia,
										Label:          reuploadLabel,
										Description:    "Streams media within server limits and uploads via Bot without persistent storage.",
										Disabled:       !canReupload,
										DisabledReason: capCtx.Reason(capabilities.RelayReuploadMedia),
									},
									{
										Value:       MediaStrategySkipMedia,
										Label:       "Skip media (text only)",
										Description: "Ignore attachments and relay only text content.",
									},
								},
							},
							{
								Key:         "kinds",
								Type:        schemaform.FieldMultiSelect,
								Label:       "Content filter",
								Description: "Leave empty to match all supported content types.",
								Default:     []string{},
								Options: []schemaform.Option{
									{Value: KindText, Label: "Text messages"},
									{Value: modules.KindDocument, Label: "Documents"},
									{Value: modules.KindPhoto, Label: "Photos"},
									{Value: modules.KindVideo, Label: "Videos"},
									{Value: modules.KindAudio, Label: "Audio"},
								},
							},
							{
								Key:         "include_keywords",
								Type:        schemaform.FieldTags,
								Label:       "Required keywords",
								Description: "Optional case-insensitive keywords. Leave empty to match any text.",
								Placeholder: "Add keyword and press Enter",
								MaxItems:    &maxKeywords,
							},
							{
								Key:         "silent",
								Type:        schemaform.FieldToggle,
								Label:       "Silent delivery",
								Description: "Send relayed messages without notification sound.",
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
	cleaned, err := schemaform.Validate(p.Schema(capCtx), raw, prev)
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
			return nil, fmt.Errorf("route #%d: invalid destination target", i+1)
		}
		if sourceID != 0 && destID == sourceID {
			return nil, fmt.Errorf("route #%d: destination cannot be the same as the source target", i+1)
		}
		dest, ok := targetByID[destID]
		if !ok {
			return nil, fmt.Errorf("route #%d: destination target is not owned by this account", i+1)
		}
		if route.DeliveryMode == RelayModeDirect && dest.AccountID != capCtx.Account.ID {
			return nil, fmt.Errorf("route #%d: direct forwarding requires a destination target on the same account; choose Relay via Bot for cross-account delivery", i+1)
		}
		if route.DeliveryMode == RelayModeBot {
			botID, err := strconv.ParseInt(route.RelayBotID, 10, 64)
			if err != nil || botID <= 0 {
				return nil, fmt.Errorf("route #%d: select a valid relay Bot", i+1)
			}
			if dest.AccountID != botID {
				return nil, fmt.Errorf("route #%d: destination target must belong to the selected relay Bot", i+1)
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
