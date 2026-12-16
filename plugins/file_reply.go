package plugins

import (
	"context"
	"encoding/json"
	"slices"

	"app/capabilities"
	"app/i18n"
	"app/models"
	"app/modules"
	"app/schemaform"
)

const (
	GroupTriggerAuthorized = "authorized_members"
	GroupTriggerAdmins     = "admins"
	GroupTriggerReplyToBot = "reply_to_bot"
)

// FileReplyConfig is the persisted configuration for the file_reply plugin.
type FileReplyConfig struct {
	Kinds        []string `json:"kinds"`
	Silent       bool     `json:"silent"`
	GroupTrigger string   `json:"group_trigger"`
}

func DecodeFileReplyConfig(raw json.RawMessage) FileReplyConfig {
	cfg := FileReplyConfig{
		Kinds:        modules.MediaKinds(),
		GroupTrigger: GroupTriggerAuthorized,
	}
	if len(raw) == 0 {
		return cfg
	}
	var parsed FileReplyConfig
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return cfg
	}
	if parsed.Kinds != nil {
		cfg.Kinds = parsed.Kinds
	}
	cfg.Silent = parsed.Silent
	if parsed.GroupTrigger != "" {
		cfg.GroupTrigger = parsed.GroupTrigger
	}

	return cfg
}

type fileReplyPlugin struct{}

func (fileReplyPlugin) Key() string   { return FileReplyKey }
func (fileReplyPlugin) Label() string { return "File reply" }
func (fileReplyPlugin) Description() string {
	return "Echo attachments back as native Telegram files using file_id without downloading file bodies."
}
func (fileReplyPlugin) Category() Category { return CategoryIM }
func (fileReplyPlugin) Icon() string       { return "paperClip" }
func (fileReplyPlugin) SchemaVersion() int { return 2 }
func (fileReplyPlugin) SupportedScopes() []Scope {
	return []Scope{ScopeAccount, ScopeTarget}
}
func (fileReplyPlugin) CustomComponent() string { return "" }

func (fileReplyPlugin) Evaluate(capCtx capabilities.Context) SupportReport {
	tr := func(s string) string { return i18n.TextL(capCtx.Locale, s) }
	if !capCtx.Has(capabilities.WriteMedia) {
		return SupportReport{
			Level:   SupportUnsupported,
			Summary: tr("Cannot send media replies with this account or target."),
			Missing: []string{capCtx.Reason(capabilities.WriteMedia)},
		}
	}

	if capCtx.Target != nil && capCtx.Target.IsGroup() {
		limitations := []string{
			tr("Group replies require a trigger guard to avoid echoing every group member's uploads."),
		}
		limitations = append(limitations, capCtx.Notes...)

		return SupportReport{
			Level:       SupportPartial,
			Summary:     tr("Supported in groups with trigger guardrails."),
			Limitations: limitations,
		}
	}

	return SupportReport{
		Level:   SupportFull,
		Summary: tr("All native attachment reply capabilities are available."),
	}
}

func (fileReplyPlugin) Schema(capCtx capabilities.Context) schemaform.Schema {
	tr := func(s string) string { return i18n.TextL(capCtx.Locale, s) }
	fields := []schemaform.Field{
		{
			Key:         "kinds",
			Type:        schemaform.FieldCheckboxCards,
			Label:       tr("Attachment types"),
			Description: tr("Choose which single-file media kinds are echoed back via Telegram file_id."),
			Default:     modules.MediaKinds(),
			Options: []schemaform.Option{
				{Value: modules.KindDocument, Label: tr("Documents"), Description: tr("PDFs, archives, and general files"), Icon: "document"},
				{Value: modules.KindPhoto, Label: tr("Photos"), Description: tr("Compressed Telegram images"), Icon: "photo"},
				{Value: modules.KindVideo, Label: tr("Videos"), Description: tr("Video clips and recordings"), Icon: "film"},
				{Value: modules.KindAudio, Label: tr("Audio"), Description: tr("Music tracks and audio files"), Icon: "musicalNote"},
			},
		},
		{
			Key:         "silent",
			Type:        schemaform.FieldToggle,
			Label:       tr("Silent replies"),
			Description: tr("Send echoed files without triggering a notification sound on the recipient's device."),
			Default:     false,
		},
	}

	if capCtx.Target == nil || capCtx.Target.IsGroup() {
		fields = append(fields, schemaform.Field{
			Key:         "group_trigger",
			Type:        schemaform.FieldSelect,
			Label:       tr("Group trigger guard"),
			Description: tr("Restrict who can trigger attachment echoes in managed groups so strangers cannot spam the chat."),
			Default:     GroupTriggerAuthorized,
			Options: []schemaform.Option{
				{Value: GroupTriggerAuthorized, Label: tr("Authorized members only"), Description: tr("Only Telegram user IDs on this account's Members allowlist.")},
				{Value: GroupTriggerAdmins, Label: tr("Group administrators only"), Description: tr("Only administrators or the creator of the group.")},
				{Value: GroupTriggerReplyToBot, Label: tr("Replies to this bot"), Description: tr("Any attachment sent directly as a reply to one of this bot's messages.")},
			},
		})
	}

	return schemaform.Schema{
		Sections: []schemaform.Section{
			{
				Key:         "delivery",
				Title:       tr("Attachment echo"),
				Description: tr("File bodies never enter this application; only Telegram file_id references are echoed."),
				Icon:        "paperClip",
				Fields:      fields,
			},
		},
	}
}

func (p fileReplyPlugin) Validate(capCtx capabilities.Context, raw, prev json.RawMessage) (json.RawMessage, error) {
	return schemaform.ValidateForLocale(capCtx.Locale, p.Schema(capCtx), raw, prev)
}

func (fileReplyPlugin) Plan(_ context.Context, evt Event, raw json.RawMessage, capCtx capabilities.Context) ([]PlannedAction, error) {
	if evt.Kind != EventMessage && evt.Kind != EventChannelPost {
		return nil, nil
	}
	if !capCtx.Has(capabilities.WriteMedia) {
		return nil, nil
	}
	if evt.HasProtectedContent || evt.MediaGroupID != "" || evt.MediaKind == "" || evt.FileID == "" {
		return nil, nil
	}

	cfg := DecodeFileReplyConfig(raw)
	if !slices.Contains(cfg.Kinds, evt.MediaKind) {
		return nil, nil
	}

	switch evt.ChatType {
	case models.ChatTypePrivate:
		if !evt.SenderAuthorized {
			return nil, nil
		}
	case models.ChatTypeGroup, models.ChatTypeSupergroup:
		switch cfg.GroupTrigger {
		case GroupTriggerAdmins:
			if !evt.SenderIsAdmin {
				return nil, nil
			}
		case GroupTriggerReplyToBot:
			if !evt.ReplyToSelf {
				return nil, nil
			}
		default:
			if !evt.SenderAuthorized {
				return nil, nil
			}
		}
	case models.ChatTypeChannel:
		// Channel posts have no individual sender; management opt-in + WriteMedia govern access.
	default:
		return nil, nil
	}

	return []PlannedAction{
		{
			ExecutorAccountID: evt.AccountID,
			DestChatID:        evt.ChatID,
			DestChatType:      evt.ChatType,
			ActionType:        models.TaskActionSendAttachment,
			Payload: models.TaskPayload{
				MessageID:       evt.MessageID,
				ReplyToID:       evt.MessageID,
				MediaKind:       evt.MediaKind,
				FileID:          evt.FileID,
				Silent:          cfg.Silent,
				SourceChatID:    evt.SourceChatID,
				SourceUsername:  evt.SourceUsername,
				SourceMessageID: evt.SourceMessageID,
			},
		},
	}, nil
}
