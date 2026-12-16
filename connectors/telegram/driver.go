// Package telegram implements the connectors.Driver for Telegram (Bot API and
// Personal MTProto accounts).
package telegram

import (
	"context"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/model"
	"go.laravel.com/storage"

	"app/capabilities"
	"app/connectors"
	"app/i18n"
	"app/models"
	"app/services"
	tgclient "app/telegram"
)

// UndeliverableNotice is sent when an attachment cannot be echoed and no public
// channel source link is available.
const UndeliverableNotice = "Unable to deliver this file, and no public source link is available."

func init() {
	Register()
}

// Register installs the Telegram platform driver in the global connectors registry.
func Register() {
	connectors.Register(Driver{})
}

// Driver implements connectors.Driver for Telegram Bot API and Personal MTProto.
type Driver struct{}

func (Driver) Meta() connectors.PlatformMeta {
	return connectors.PlatformMeta{
		Key:         models.PlatformTelegram,
		Label:       "Telegram",
		Description: "Bot API webhooks and Personal MTProto sessions across private chats, groups, and channels.",
		Icon:        "paperAirplane",
		Tier:        connectors.TierOfficialAPI,
		Category:    "im",
		Integrated:  true,
		AuthOptions: []connectors.AuthOption{
			{
				AccountType: models.AccountKindBot,
				AuthType:    models.AuthTypeToken,
				Label:       "Telegram Bot",
				Description: "Connect via @BotFather token with automatic webhook configuration.",
				Available:   true,
			},
			{
				AccountType: models.AccountKindPersonal,
				AuthType:    models.AuthTypeQRSession,
				Label:       "Telegram Personal (MTProto)",
				Description: "Connect via QR code or phone verification (Read-only Safe Mode by default).",
				Available:   true,
			},
		},
	}
}

func (Driver) ResolveCapabilities(in capabilities.ResolveInput) capabilities.Resolution {
	tr := func(s string) string { return i18n.TextL(in.Locale, s) }
	account := in.Account
	target := in.Target
	caps := capabilities.Set{}
	missing := map[capabilities.Cap]string{}
	notes := []string{}

	hasEnabledBot := false
	for _, acc := range in.OwnerAccounts {
		if acc.IsBot() && acc.Enabled {
			hasEnabledBot = true
			break
		}
	}

	if target != nil {
		switch target.EffectiveTargetKind() {
		case models.TargetKindChatPrivate:
			caps[capabilities.TargetPrivate] = true
		case models.TargetKindChatGroup, models.TargetKindChatSupergroup:
			caps[capabilities.TargetGroup] = true
		case models.TargetKindChatChannel:
			caps[capabilities.TargetChannel] = true
		}
	}

	if account.IsBot() {
		caps[capabilities.RuntimeOfficialAPI] = true
		caps[capabilities.RuntimeBotAPI] = true
		caps[capabilities.ReadPrivate] = true
		caps[capabilities.ReadGroup] = true
		caps[capabilities.ReadChannel] = true
		caps[capabilities.RelayReadFeed] = true
		caps[capabilities.EngageReadDM] = true

		if target == nil {
			caps[capabilities.WriteMessage] = true
			caps[capabilities.WriteMedia] = true
			caps[capabilities.WriteForward] = true
			caps[capabilities.RelayDirectMedia] = true
			caps[capabilities.PublishText] = true
			caps[capabilities.PublishImage] = true
			caps[capabilities.PublishVideo] = true
			caps[capabilities.EngageReplyDM] = true
			caps[capabilities.EngageKeywordAutoReply] = true
			if hasEnabledBot {
				caps[capabilities.RelayViaBotText] = true
			}
		} else {
			perms := target.Permissions()
			switch {
			case target.IsPrivate():
				caps[capabilities.WriteMessage] = true
				caps[capabilities.WriteMedia] = true
				caps[capabilities.WriteForward] = true
				caps[capabilities.RelayDirectMedia] = true
				caps[capabilities.EngageReplyDM] = true
			case target.IsChannel():
				if target.IsAdmin() && perms.CanPostMessages {
					caps[capabilities.WriteMessage] = true
					caps[capabilities.WriteMedia] = true
					caps[capabilities.WriteForward] = true
					caps[capabilities.RelayDirectMedia] = true
					caps[capabilities.PublishText] = true
					caps[capabilities.PublishImage] = true
					caps[capabilities.PublishVideo] = true
				} else {
					reason := tr("Promote the bot to channel administrator with Post Messages permission.")
					missing[capabilities.WriteMessage] = reason
					missing[capabilities.WriteMedia] = reason
					missing[capabilities.WriteForward] = reason
					missing[capabilities.RelayDirectMedia] = reason
					missing[capabilities.PublishText] = reason
					missing[capabilities.PublishImage] = reason
					missing[capabilities.PublishVideo] = reason
				}
				if target.IsAdmin() && perms.CanDeleteMessages {
					caps[capabilities.WriteDelete] = true
					caps[capabilities.PublishDelete] = true
				} else {
					missing[capabilities.WriteDelete] = tr("Grant the bot Delete Messages permission in this channel.")
				}
				if target.IsAdmin() && perms.CanPinMessages {
					caps[capabilities.WritePin] = true
				}
			case target.IsGroup():
				if !target.IsActiveMembership() {
					reason := tr("The bot is no longer an active member of this group.")
					missing[capabilities.WriteMessage] = reason
					missing[capabilities.WriteMedia] = reason
					missing[capabilities.WriteForward] = reason
					missing[capabilities.RelayDirectMedia] = reason
					missing[capabilities.WriteDelete] = reason
				} else {
					if target.IsAdmin() || perms.CanSendMessages {
						caps[capabilities.WriteMessage] = true
						caps[capabilities.WriteForward] = true
						caps[capabilities.PublishText] = true
						caps[capabilities.EngageKeywordAutoReply] = true
					} else {
						missing[capabilities.WriteMessage] = tr("Allow the bot to send messages in this group.")
						missing[capabilities.WriteForward] = tr("Allow the bot to send messages in this group.")
					}
					if target.IsAdmin() || perms.CanSendMedia {
						caps[capabilities.WriteMedia] = true
						caps[capabilities.RelayDirectMedia] = true
						caps[capabilities.PublishImage] = true
						caps[capabilities.PublishVideo] = true
					} else {
						missing[capabilities.WriteMedia] = tr("Allow the bot to send media in this group.")
						missing[capabilities.RelayDirectMedia] = tr("Allow the bot to send media in this group.")
					}
					if target.IsAdmin() && perms.CanDeleteMessages {
						caps[capabilities.WriteDelete] = true
					} else {
						missing[capabilities.WriteDelete] = tr("Promote the bot to group administrator with Delete Messages permission.")
					}
					if target.IsAdmin() && perms.CanRestrictMembers {
						caps[capabilities.WriteRestrict] = true
					} else {
						missing[capabilities.WriteRestrict] = tr("Promote the bot to group administrator with Ban Users permission.")
					}
					if target.IsAdmin() && perms.CanPinMessages {
						caps[capabilities.WritePin] = true
					}
					if !target.IsAdmin() && !account.Meta().CanReadAllGroupMessages {
						notes = append(notes, tr("Bot Group Privacy is enabled; non-admin bots only receive commands, replies to the bot, and service messages."))
					}
				}
			}

			if hasEnabledBot {
				caps[capabilities.RelayViaBotText] = true
			} else {
				missing[capabilities.RelayViaBotText] = tr("Enable at least one Bot account to relay messages via Bot.")
			}
		}
	} else if account.IsPersonal() {
		caps[capabilities.RuntimeMTProto] = true
		caps[capabilities.ReadPrivate] = true
		caps[capabilities.ReadGroup] = true
		caps[capabilities.ReadChannel] = true
		caps[capabilities.ReadHistory] = true
		caps[capabilities.RelayReadFeed] = true
		caps[capabilities.EngageReadDM] = true

		if !account.WriteEnabled {
			reason := tr("Personal account is in Read-only Safe Mode. Enable active sending in Settings, or relay through a Bot.")
			missing[capabilities.WriteMessage] = reason
			missing[capabilities.WriteMedia] = reason
			missing[capabilities.WriteForward] = reason
			missing[capabilities.WriteDelete] = reason
			missing[capabilities.WriteRestrict] = reason
			missing[capabilities.RelayDirectMedia] = reason
			missing[capabilities.PublishText] = reason
			missing[capabilities.PublishImage] = reason
			missing[capabilities.PublishVideo] = reason
		} else {
			if target == nil || target.IsPrivate() {
				caps[capabilities.WriteMessage] = true
				caps[capabilities.WriteMedia] = true
				caps[capabilities.WriteForward] = true
				caps[capabilities.RelayDirectMedia] = true
				caps[capabilities.PublishText] = true
				caps[capabilities.PublishImage] = true
				caps[capabilities.PublishVideo] = true
				caps[capabilities.EngageReplyDM] = true
			} else {
				perms := target.Permissions()
				if target.IsChannel() {
					if target.IsAdmin() && perms.CanPostMessages {
						caps[capabilities.WriteMessage] = true
						caps[capabilities.WriteMedia] = true
						caps[capabilities.WriteForward] = true
						caps[capabilities.RelayDirectMedia] = true
						caps[capabilities.PublishText] = true
						caps[capabilities.PublishImage] = true
						caps[capabilities.PublishVideo] = true
					} else {
						reason := tr("This personal account cannot post to this channel.")
						missing[capabilities.WriteMessage] = reason
						missing[capabilities.WriteMedia] = reason
						missing[capabilities.WriteForward] = reason
						missing[capabilities.RelayDirectMedia] = reason
					}
				} else if target.IsGroup() && target.IsActiveMembership() {
					if target.IsAdmin() || perms.CanSendMessages {
						caps[capabilities.WriteMessage] = true
						caps[capabilities.WriteForward] = true
						caps[capabilities.PublishText] = true
					}
					if target.IsAdmin() || perms.CanSendMedia {
						caps[capabilities.WriteMedia] = true
						caps[capabilities.RelayDirectMedia] = true
						caps[capabilities.PublishImage] = true
						caps[capabilities.PublishVideo] = true
					}
				}
				if target.IsAdmin() && perms.CanDeleteMessages {
					caps[capabilities.WriteDelete] = true
				} else {
					missing[capabilities.WriteDelete] = tr("Administrator permission to delete messages is required.")
				}
				if target.IsAdmin() && perms.CanRestrictMembers {
					caps[capabilities.WriteRestrict] = true
				} else {
					missing[capabilities.WriteRestrict] = tr("Administrator permission to restrict members is required.")
				}
			}
		}

		if hasEnabledBot {
			caps[capabilities.RelayViaBotText] = true
			switch {
			case in.MediaBridgeMaxMB <= 0:
				missing[capabilities.RelayReuploadMedia] = tr("Media bridge re-upload is disabled by server configuration (MEDIA_BRIDGE_MAX_MB=0).")
			case target != nil && target.Permissions().HasProtectedContent:
				missing[capabilities.RelayReuploadMedia] = tr("Source chat has protected content enabled; media download and re-upload are forbidden.")
			default:
				caps[capabilities.RelayReuploadMedia] = true
			}
		} else {
			reason := tr("Enable at least one Bot account to relay messages via Bot.")
			missing[capabilities.RelayViaBotText] = reason
			missing[capabilities.RelayReuploadMedia] = reason
		}
	}

	chips := []capabilities.SummaryChip{}
	if caps[capabilities.RuntimeBotAPI] {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Bot API"), Color: "info"})
	}
	if caps[capabilities.RuntimeMTProto] {
		chips = append(chips, capabilities.SummaryChip{Label: tr("MTProto"), Color: "primary"})
	}
	if account.IsPersonal() && !account.WriteEnabled {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Read-only safe mode"), Color: "warning"})
	} else if caps[capabilities.WriteMessage] {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Active write"), Color: "success"})
	}
	if caps[capabilities.WriteDelete] {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Can delete messages"), Color: "success"})
	}
	if caps[capabilities.RelayViaBotText] {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Bot relay ready"), Color: "info"})
	}

	return capabilities.Resolution{
		Caps:           caps,
		MissingReasons: missing,
		Notes:          notes,
		SummaryChips:   chips,
	}
}

func (Driver) Execute(ctx context.Context, req connectors.ExecRequest) (connectors.ExecResult, error) {
	task := req.Task
	executor := req.Executor
	payload := req.Payload

	if !executor.IsBot() {
		return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "mtproto_unavailable"}
	}

	token := executor.TokenValue()
	client := services.From(ctx).Telegram

	switch task.ActionType {
	case models.TaskActionSendAttachment:
		err := client.SendByFileID(ctx, token, payload.MediaKind, task.DestChatID, payload.FileID, payload.ReplyToID, payload.Silent)
		if err == nil {
			return connectors.ExecResult{Contacted: true, ResultCode: "delivered"}, nil
		}
		if tgclient.IsRateLimit(err) {
			return connectors.ExecResult{Contacted: true}, &connectors.RateLimitError{RetryAfter: tgclient.RetryAfter(err), Err: err}
		}
		if tgclient.IsExplicit(err) {
			// Transition to send_source_link before fallback so any 429 or
			// inconclusive getChat retry resumes directly at source-link.
			task.ActionType = models.TaskActionSendSourceLink
			payload.FileID = ""
			task.SetPayload(payload)

			return sendSourceLink(ctx, client, token, task, payload, req.MaxAttempts)
		}

		return connectors.ExecResult{Contacted: true}, &connectors.InconclusiveError{Code: "delivery_unknown", Err: err}

	case models.TaskActionSendSourceLink:
		return sendSourceLink(ctx, client, token, task, payload, req.MaxAttempts)

	case models.TaskActionSendText, models.TaskActionSendDM:
		sentID, err := client.SendMessageWithID(ctx, token, task.DestChatID, payload.Text, payload.ReplyToID, payload.Silent)
		if err == nil {
			return connectors.ExecResult{
				Contacted:       true,
				ResultCode:      "sent_text",
				SentMessageID:   sentID,
				RemotePostID:    strconv.FormatInt(sentID, 10),
				RecordRelayLoop: payload.RecordRelayLoop && sentID > 0,
			}, nil
		}
		return connectors.ExecResult{Contacted: true}, classifyTelegramError(err, "rejected")

	case models.TaskActionPublishPost:
		return publishToTelegram(ctx, client, token, executor, task, payload)

	case models.TaskActionCopyMessage:
		sentID, err := client.CopyMessage(ctx, token, task.DestChatID, payload.FromChatID, payload.MessageID, payload.Silent)
		if err == nil {
			return connectors.ExecResult{
				Contacted:       true,
				ResultCode:      "copied",
				SentMessageID:   sentID,
				RecordRelayLoop: payload.RecordRelayLoop && sentID > 0,
			}, nil
		}
		return connectors.ExecResult{Contacted: true}, classifyTelegramError(err, "copy_rejected")

	case models.TaskActionForwardMessage:
		sentID, err := client.ForwardMessage(ctx, token, task.DestChatID, payload.FromChatID, payload.MessageID, payload.Silent)
		if err == nil {
			return connectors.ExecResult{
				Contacted:       true,
				ResultCode:      "forwarded",
				SentMessageID:   sentID,
				RecordRelayLoop: payload.RecordRelayLoop && sentID > 0,
			}, nil
		}
		return connectors.ExecResult{Contacted: true}, classifyTelegramError(err, "forward_rejected")

	case models.TaskActionDeleteMessage:
		err := client.DeleteMessage(ctx, token, task.DestChatID, payload.MessageID)
		if err == nil {
			return connectors.ExecResult{Contacted: true, ResultCode: "deleted"}, nil
		}
		return connectors.ExecResult{Contacted: true}, classifyTelegramError(err, "delete_rejected")

	case models.TaskActionReuploadMedia:
		return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "mtproto_unavailable"}

	default:
		return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "unknown_action"}
	}
}

func publishToTelegram(
	ctx context.Context,
	client *tgclient.Client,
	token string,
	executor models.Account,
	task *models.DeliveryTask,
	payload models.TaskPayload,
) (connectors.ExecResult, error) {
	destChatID := task.DestChatID
	if destChatID == 0 {
		if parsed, err := strconv.ParseInt(task.EffectiveDestExternalID(), 10, 64); err == nil {
			destChatID = parsed
		}
	}
	if destChatID == 0 {
		return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "missing_destination"}
	}

	text := formatTelegramPostText(payload)
	primaryAssetID := payload.CoverAssetID
	if primaryAssetID == 0 && len(payload.MediaAssetIDs) > 0 {
		primaryAssetID = payload.MediaAssetIDs[0]
	}

	if primaryAssetID > 0 {
		rows, err := model.Query[models.MediaAsset]().
			WhereEq("id", primaryAssetID).
			WhereEq("owner_user_id", executor.OwnerUserID).
			Get(ctx)
		if err == nil && len(rows) > 0 {
			asset := rows[0]
			disk := storage.From(ctx)
			if asset.Disk != "" {
				disk = disk.Disk(asset.Disk)
			}
			stream, openErr := disk.ReadStream(ctx, asset.Path)
			if openErr == nil {
				defer stream.Close()

				tgKind := "document"
				switch asset.MediaKind {
				case models.MediaKindImage:
					tgKind = "photo"
				case models.MediaKindVideo:
					tgKind = "video"
				case models.MediaKindAudio:
					tgKind = "audio"
				}

				caption := truncateRunes(text, 1024)
				sentID, sendErr := client.SendMediaStream(ctx, token, destChatID, tgKind, asset.OriginalName, stream, caption, payload.Silent)
				if sendErr == nil {
					return connectors.ExecResult{
						Contacted:     true,
						ResultCode:    "published",
						SentMessageID: sentID,
						RemotePostID:  strconv.FormatInt(sentID, 10),
					}, nil
				}
				return connectors.ExecResult{Contacted: true}, classifyTelegramError(sendErr, "publish_rejected")
			}
		}
	}

	sentID, err := client.SendMessageWithID(ctx, token, destChatID, truncateRunes(text, 4096), 0, payload.Silent)
	if err == nil {
		return connectors.ExecResult{
			Contacted:     true,
			ResultCode:    "published",
			SentMessageID: sentID,
			RemotePostID:  strconv.FormatInt(sentID, 10),
		}, nil
	}

	return connectors.ExecResult{Contacted: true}, classifyTelegramError(err, "publish_rejected")
}

func formatTelegramPostText(payload models.TaskPayload) string {
	var parts []string
	if title := strings.TrimSpace(payload.Title); title != "" {
		parts = append(parts, title)
	}
	if body := strings.TrimSpace(payload.Text); body != "" {
		parts = append(parts, body)
	} else if summary := strings.TrimSpace(payload.Summary); summary != "" {
		parts = append(parts, summary)
	}
	if len(payload.Tags) > 0 {
		tags := make([]string, 0, len(payload.Tags))
		for _, tag := range payload.Tags {
			tag = strings.TrimSpace(strings.TrimPrefix(tag, "#"))
			if tag != "" {
				tags = append(tags, "#"+tag)
			}
		}
		if len(tags) > 0 {
			parts = append(parts, strings.Join(tags, " "))
		}
	}

	return strings.Join(parts, "\n\n")
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if max <= 0 || len(runes) <= max {
		return s
	}
	if max <= 1 {
		return string(runes[:max])
	}

	return string(runes[:max-1]) + "…"
}

func classifyTelegramError(err error, rejectedCode string) error {
	if tgclient.IsRateLimit(err) {
		return &connectors.RateLimitError{RetryAfter: tgclient.RetryAfter(err), Err: err}
	}
	if tgclient.IsExplicit(err) {
		return &connectors.PermanentError{Code: rejectedCode, Err: err}
	}

	return &connectors.InconclusiveError{Code: "delivery_unknown", Err: err}
}

func notifyUndeliverable(ctx context.Context, client *tgclient.Client, token string, task *models.DeliveryTask, payload models.TaskPayload) {
	_ = client.SendMessage(ctx, token, task.DestChatID, UndeliverableNotice, payload.ReplyToID, payload.Silent)
}

func sendSourceLink(ctx context.Context, client *tgclient.Client, token string, task *models.DeliveryTask, payload models.TaskPayload, maxAttempts int) (connectors.ExecResult, error) {
	if payload.SourceChatID == nil || payload.SourceUsername == nil || payload.SourceMessageID == nil {
		notifyUndeliverable(ctx, client, token, task, payload)

		return connectors.ExecResult{Contacted: true}, &connectors.PermanentError{Code: "undeliverable"}
	}

	chat, err := client.GetChat(ctx, token, *payload.SourceChatID)
	if err != nil {
		if tgclient.IsRateLimit(err) {
			return connectors.ExecResult{Contacted: true}, &connectors.RateLimitError{RetryAfter: tgclient.RetryAfter(err), Err: err}
		}
		if tgclient.IsExplicit(err) {
			notifyUndeliverable(ctx, client, token, task, payload)

			return connectors.ExecResult{Contacted: true}, &connectors.PermanentError{Code: "source_unavailable", Err: err}
		}
		if task.Attempts >= maxAttempts {
			notifyUndeliverable(ctx, client, token, task, payload)

			return connectors.ExecResult{Contacted: true}, &connectors.PermanentError{Code: "source_unavailable", Err: err}
		}

		return connectors.ExecResult{Contacted: true}, &connectors.RetryLaterError{Delay: 30 * time.Second, Err: err}
	}

	if chat.ID != *payload.SourceChatID || chat.Type != "channel" || chat.Username == "" ||
		chat.HasProtectedContent || !strings.EqualFold(chat.Username, *payload.SourceUsername) {
		notifyUndeliverable(ctx, client, token, task, payload)

		return connectors.ExecResult{Contacted: true}, &connectors.PermanentError{Code: "source_unavailable"}
	}

	link := "https://t.me/" + chat.Username + "/" + strconv.FormatInt(*payload.SourceMessageID, 10)
	err = client.SendMessage(ctx, token, task.DestChatID, link, payload.ReplyToID, payload.Silent)
	if err == nil {
		return connectors.ExecResult{Contacted: true, ResultCode: "source_link"}, nil
	}

	return connectors.ExecResult{Contacted: true}, classifyTelegramError(err, "source_link_rejected")
}
