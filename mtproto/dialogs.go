package mtproto

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/tg"
	"go.laravel.com/date"
	"go.laravel.com/model"

	"app/models"
)

const (
	channelIDPrefix = -1000000000000
	maxSyncDialogs  = 500
)

// BotAPIChannelID converts a raw MTProto channel ID into the Bot-API-compatible
// negative -100... chat ID format used uniformly across account_targets.
func BotAPIChannelID(channelID int64) int64 {
	if channelID <= 0 {
		return channelID
	}

	return channelIDPrefix - channelID
}

// RawChannelID converts a Bot-API -100... chat ID back to its raw positive
// MTProto channel ID.
func RawChannelID(chatID int64) (int64, bool) {
	if chatID >= channelIDPrefix {
		return 0, false
	}

	return channelIDPrefix - chatID, true
}

// DiscoveredTarget is a normalized chat/group/channel discovered via MTProto.
type DiscoveredTarget struct {
	TelegramChatID int64
	ChatType       string
	Title          string
	Username       string
	Role           string
	Permissions    models.TargetPermissions
	AccessHash     *int64
}

// UpsertTargets persists discovered MTProto targets for accountID. Existing
// Managed flags are preserved; newly discovered targets always default to
// Managed=false so operators opt in explicitly before plugins run.
func UpsertTargets(ctx context.Context, accountID int64, discovered []DiscoveredTarget) (int, error) {
	now := date.Now(ctx)
	count := 0

	for _, item := range discovered {
		if item.TelegramChatID == 0 || item.ChatType == "" {
			continue
		}

		existing, err := model.Query[models.AccountTarget]().
			WhereEq("account_id", accountID).
			WhereEq("telegram_chat_id", item.TelegramChatID).
			Get(ctx)
		if err != nil {
			return count, err
		}

		if len(existing) > 0 {
			target := existing[0]
			target.ChatType = item.ChatType
			if item.Title != "" {
				target.Title = item.Title
			}
			target.Username = item.Username
			if item.Role != "" {
				target.Role = item.Role
			}
			target.SetPermissions(item.Permissions)
			if item.AccessHash != nil {
				target.AccessHash = item.AccessHash
			}
			target.LastSyncedAt = &now
			if err := model.Save(ctx, &target); err != nil {
				return count, err
			}
			count++
			continue
		}

		target := models.AccountTarget{
			AccountID:      accountID,
			Platform:       models.PlatformTelegram,
			ExternalID:     strconv.FormatInt(item.TelegramChatID, 10),
			TargetKind:     models.TargetKindForChatType(item.ChatType),
			TelegramChatID: item.TelegramChatID,
			ChatType:       item.ChatType,
			Title:          item.Title,
			Username:       item.Username,
			Managed:        false,
			Role:           item.Role,
			AccessHash:     item.AccessHash,
			LastSyncedAt:   &now,
		}
		if target.Role == "" {
			target.Role = models.RoleMember
		}
		target.SetPermissions(item.Permissions)
		if err := model.Create(ctx, &target); err != nil {
			return count, err
		}
		count++
	}

	return count, nil
}

// ExtractDialogs maps a gotd messages.Dialogs response into DiscoveredTarget
// entries plus pagination cursors for the next page.
func ExtractDialogs(resp tg.MessagesDialogsClass) (targets []DiscoveredTarget, nextDate int, nextID int, nextPeer tg.InputPeerClass) {
	var (
		dialogs  []tg.DialogClass
		messages []tg.MessageClass
		chats    []tg.ChatClass
		users    []tg.UserClass
	)

	switch d := resp.(type) {
	case *tg.MessagesDialogs:
		dialogs, messages, chats, users = d.Dialogs, d.Messages, d.Chats, d.Users
	case *tg.MessagesDialogsSlice:
		dialogs, messages, chats, users = d.Dialogs, d.Messages, d.Chats, d.Users
	default:
		return nil, 0, 0, nil
	}

	userByID := make(map[int64]*tg.User, len(users))
	for _, u := range users {
		if typed, ok := u.(*tg.User); ok {
			userByID[typed.ID] = typed
		}
	}
	chatByID := make(map[int64]tg.ChatClass, len(chats))
	for _, c := range chats {
		switch typed := c.(type) {
		case *tg.Chat:
			chatByID[typed.ID] = typed
		case *tg.Channel:
			chatByID[typed.ID] = typed
		}
	}
	msgDateByID := make(map[int]int, len(messages))
	for _, m := range messages {
		switch typed := m.(type) {
		case *tg.Message:
			msgDateByID[typed.ID] = typed.Date
		case *tg.MessageService:
			msgDateByID[typed.ID] = typed.Date
		}
	}

	targets = make([]DiscoveredTarget, 0, len(dialogs))
	for _, rawDialog := range dialogs {
		dialog, ok := rawDialog.(*tg.Dialog)
		if !ok {
			continue
		}

		var peerInput tg.InputPeerClass
		switch peer := dialog.Peer.(type) {
		case *tg.PeerChannel:
			ch, ok := chatByID[peer.ChannelID].(*tg.Channel)
			if !ok {
				continue
			}
			targets = append(targets, targetFromChannel(ch))
			peerInput = &tg.InputPeerChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash}

		case *tg.PeerChat:
			ch, ok := chatByID[peer.ChatID].(*tg.Chat)
			if !ok {
				continue
			}
			targets = append(targets, targetFromChat(ch))
			peerInput = &tg.InputPeerChat{ChatID: ch.ID}

		case *tg.PeerUser:
			u, ok := userByID[peer.UserID]
			if !ok || u.Self || u.Deleted {
				continue
			}
			targets = append(targets, targetFromUser(u))
			peerInput = &tg.InputPeerUser{UserID: u.ID, AccessHash: u.AccessHash}
		}

		if peerInput != nil {
			nextPeer = peerInput
			nextID = dialog.TopMessage
			if d := msgDateByID[dialog.TopMessage]; d > 0 {
				nextDate = d
			}
		}
	}

	return targets, nextDate, nextID, nextPeer
}

func targetFromChannel(ch *tg.Channel) DiscoveredTarget {
	chatType := models.ChatTypeChannel
	if ch.Megagroup {
		chatType = models.ChatTypeSupergroup
	}

	role := models.RoleMember
	if ch.Left {
		role = models.RoleLeft
	} else if ch.Creator {
		role = models.RoleCreator
	} else if _, hasAdmin := ch.GetAdminRights(); hasAdmin {
		role = models.RoleAdministrator
	}

	perms := models.TargetPermissions{
		HasProtectedContent: ch.Noforwards,
	}

	if ch.Creator {
		perms.CanPostMessages = true
		perms.CanSendMessages = true
		perms.CanSendMedia = true
		perms.CanDeleteMessages = true
		perms.CanRestrictMembers = true
		perms.CanPinMessages = true
	} else if admin, ok := ch.GetAdminRights(); ok {
		perms.CanPostMessages = admin.PostMessages
		perms.CanSendMessages = chatType == models.ChatTypeSupergroup || admin.PostMessages
		perms.CanSendMedia = perms.CanSendMessages
		perms.CanDeleteMessages = admin.DeleteMessages
		perms.CanRestrictMembers = admin.BanUsers
		perms.CanPinMessages = admin.PinMessages
	} else if chatType == models.ChatTypeSupergroup && !ch.Left {
		perms.CanSendMessages = true
		perms.CanSendMedia = true
		if banned, ok := ch.GetBannedRights(); ok {
			if banned.SendMessages || banned.SendPlain {
				perms.CanSendMessages = false
			}
			if banned.SendMedia {
				perms.CanSendMedia = false
			}
		}
		if defBanned, ok := ch.GetDefaultBannedRights(); ok {
			if defBanned.SendMessages || defBanned.SendPlain {
				perms.CanSendMessages = false
			}
			if defBanned.SendMedia {
				perms.CanSendMedia = false
			}
		}
	}

	hash := ch.AccessHash
	return DiscoveredTarget{
		TelegramChatID: BotAPIChannelID(ch.ID),
		ChatType:       chatType,
		Title:          strings.TrimSpace(ch.Title),
		Username:       strings.TrimSpace(ch.Username),
		Role:           role,
		Permissions:    perms,
		AccessHash:     &hash,
	}
}

func targetFromChat(ch *tg.Chat) DiscoveredTarget {
	role := models.RoleMember
	if ch.Left || ch.Deactivated {
		role = models.RoleLeft
	} else if ch.Creator {
		role = models.RoleCreator
	} else if _, hasAdmin := ch.GetAdminRights(); hasAdmin {
		role = models.RoleAdministrator
	}

	perms := models.TargetPermissions{
		HasProtectedContent: ch.Noforwards,
		CanSendMessages:     role != models.RoleLeft,
		CanSendMedia:        role != models.RoleLeft,
	}
	if ch.Creator {
		perms.CanDeleteMessages = true
		perms.CanRestrictMembers = true
		perms.CanPinMessages = true
	} else if admin, ok := ch.GetAdminRights(); ok {
		perms.CanDeleteMessages = admin.DeleteMessages
		perms.CanRestrictMembers = admin.BanUsers
		perms.CanPinMessages = admin.PinMessages
	} else if defBanned, ok := ch.GetDefaultBannedRights(); ok {
		if defBanned.SendMessages || defBanned.SendPlain {
			perms.CanSendMessages = false
		}
		if defBanned.SendMedia {
			perms.CanSendMedia = false
		}
	}

	return DiscoveredTarget{
		TelegramChatID: -ch.ID,
		ChatType:       models.ChatTypeGroup,
		Title:          strings.TrimSpace(ch.Title),
		Role:           role,
		Permissions:    perms,
	}
}

func targetFromUser(u *tg.User) DiscoveredTarget {
	title := strings.TrimSpace(strings.TrimSpace(u.FirstName) + " " + strings.TrimSpace(u.LastName))
	if title == "" {
		title = u.Username
	}
	hash := u.AccessHash

	return DiscoveredTarget{
		TelegramChatID: u.ID,
		ChatType:       models.ChatTypePrivate,
		Title:          title,
		Username:       strings.TrimSpace(u.Username),
		Role:           models.RoleMember,
		Permissions: models.TargetPermissions{
			CanSendMessages: true,
			CanSendMedia:    true,
		},
		AccessHash: &hash,
	}
}

// SyncAccountDialogs paginates Telegram dialogs for a connected Personal
// account (capped at maxSyncDialogs to keep memory bounded on 512MB instances),
// upserts account_targets, and records last_dialogs_sync_at.
func SyncAccountDialogs(ctx context.Context, api *tg.Client, account *models.Account) (int, error) {
	var (
		offsetDate int
		offsetID   int
		offsetPeer tg.InputPeerClass = &tg.InputPeerEmpty{}
		all        []DiscoveredTarget
		seen       = map[int64]bool{}
	)

	for len(all) < maxSyncDialogs {
		resp, err := api.MessagesGetDialogs(ctx, &tg.MessagesGetDialogsRequest{
			OffsetDate: offsetDate,
			OffsetID:   offsetID,
			OffsetPeer: offsetPeer,
			Limit:      100,
		})
		if err != nil {
			return 0, err
		}

		page, nextDate, nextID, nextPeer := ExtractDialogs(resp)
		if len(page) == 0 {
			break
		}

		added := 0
		for _, item := range page {
			if seen[item.TelegramChatID] {
				continue
			}
			seen[item.TelegramChatID] = true
			all = append(all, item)
			added++
			if len(all) >= maxSyncDialogs {
				break
			}
		}

		if added == 0 || nextPeer == nil || len(page) < 100 {
			break
		}
		offsetDate = nextDate
		offsetID = nextID
		offsetPeer = nextPeer
	}

	synced, err := UpsertTargets(ctx, account.ID, all)
	if err != nil {
		return 0, err
	}

	fresh, err := model.Find[models.Account](ctx, account.ID)
	if err == nil {
		meta := fresh.Meta()
		meta.LastDialogsSyncAt = date.Now(ctx).UTC().Format(time.RFC3339)
		meta.SyncRequestedAt = ""
		fresh.SetMeta(meta)
		_ = model.Save(ctx, &fresh)
	}

	return synced, nil
}
