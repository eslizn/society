package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/capabilities"
	"app/models"
	"app/modules"
	"app/plugins"
	"app/services"
	"app/telegram"
)

// MaxPendingPerBot bounds unfinished delivery tasks per account so burst
// traffic cannot grow the persistent SQLite queue unbounded.
var MaxPendingPerBot = 1000

func memberExists(ctx context.Context, accountID, telegramUserID int64) (bool, error) {
	count, err := model.Query[models.AccountMember]().
		WhereEq("account_id", accountID).
		WhereEq("telegram_user_id", telegramUserID).
		Count(ctx)

	return count > 0, err
}

func pendingCountForAccount(ctx context.Context, accountID int64) (int, error) {
	return model.Query[models.DeliveryTask]().
		WhereEq("account_id", accountID).
		WhereEq("status", models.TaskPending).
		Count(ctx)
}

func isRelayLoop(ctx context.Context, ownerUserID, accountID, chatID, messageID int64) (bool, error) {
	if messageID == 0 {
		return false, nil
	}
	now := date.Now(ctx)
	q := model.Query[models.RelayFingerprint]().
		WhereEq("chat_id", chatID).
		WhereEq("message_id", messageID).
		Where("expires_at", ">", now)

	// Shared group/channel message IDs are global within the chat, so match
	// fingerprints across all accounts owned by the same operator to prevent
	// cross-account relay loops (e.g. Personal watches what Bot just relayed).
	if chatID < 0 && ownerUserID > 0 {
		q = q.WhereRaw("account_id IN (SELECT id FROM accounts WHERE owner_user_id = ?)", ownerUserID)
	} else {
		q = q.WhereEq("account_id", accountID)
	}

	count, err := q.Count(ctx)

	return count > 0, err
}

func targetByChatID(ctx context.Context, accountID, chatID int64) (*models.AccountTarget, error) {
	rows, err := model.Query[models.AccountTarget]().
		WhereEq("account_id", accountID).
		WhereEq("telegram_chat_id", chatID).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}

	return &rows[0], nil
}

func bindingFor(ctx context.Context, accountID, targetKey int64, pluginKey string) (*models.PluginBinding, error) {
	rows, err := model.Query[models.PluginBinding]().
		WhereEq("account_id", accountID).
		WhereEq("target_key", targetKey).
		WhereEq("plugin_key", pluginKey).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}

	return &rows[0], nil
}

// ResolveEffectiveBinding determines the active PluginBinding for (accountID, target, plugin).
// Target-level bindings take precedence (disabled suppresses; override supplies
// a complete independent config; inherit falls back to account default for
// plugins supporting ScopeAccount).
func ResolveEffectiveBinding(ctx context.Context, accountID int64, target *models.AccountTarget, plugin plugins.Plugin) (*models.PluginBinding, bool, error) {
	if target != nil {
		row, err := bindingFor(ctx, accountID, target.ID, plugin.Key())
		if err != nil {
			return nil, false, err
		}
		if row != nil {
			switch row.Mode {
			case models.BindingModeDisabled:
				return nil, false, nil
			case models.BindingModeOverride:
				return row, row.Enabled, nil
			}
		}
	}

	if plugins.SupportsScope(plugin, plugins.ScopeAccount) {
		row, err := bindingFor(ctx, accountID, 0, plugin.Key())
		if err != nil {
			return nil, false, err
		}
		if row != nil {
			return row, row.Enabled, nil
		}
	}

	return nil, false, nil
}

func enqueuePlannedAction(
	ctx context.Context,
	accountID int64,
	targetID *int64,
	pluginKey string,
	dedupeKey string,
	telegramUserID int64,
	action plugins.PlannedAction,
) error {
	if MaxPendingPerBot > 0 {
		pending, err := pendingCountForAccount(ctx, accountID)
		if err != nil {
			return err
		}
		if pending >= MaxPendingPerBot {
			return nil
		}
	}

	executorID := action.ExecutorAccountID
	if executorID == 0 {
		executorID = accountID
	}
	destType := action.DestChatType
	if destType == "" {
		destType = models.ChatTypePrivate
	}

	platform := action.Platform
	if platform == "" {
		platform = models.PlatformTelegram
	}
	destExternalID := action.DestExternalID
	if destExternalID == "" && action.DestChatID != 0 {
		destExternalID = strconv.FormatInt(action.DestChatID, 10)
	}
	destKind := action.DestKind
	if destKind == "" {
		destKind = models.TargetKindForChatType(destType)
	}

	execKind := models.ExecutorKindNative
	var execNodeID *int64
	if executorAcc, findErr := model.Find[models.Account](ctx, executorID); findErr == nil {
		if platform == models.PlatformTelegram && executorAcc.EffectivePlatform() != "" {
			platform = executorAcc.EffectivePlatform()
		}
		if executorAcc.IsRemoteRPA() {
			execKind = models.ExecutorKindRemote
			execNodeID = executorAcc.ExecutorNodeID
		}
	} else if models.IsRemotePlatform(platform) {
		execKind = models.ExecutorKindRemote
	}

	task := models.DeliveryTask{
		Platform:          platform,
		ExecutorKind:      execKind,
		ExecutorNodeID:    execNodeID,
		AccountID:         accountID,
		ExecutorAccountID: executorID,
		TargetID:          targetID,
		PluginKey:         pluginKey,
		DedupeKey:         dedupeKey,
		TelegramUserID:    telegramUserID,
		DestChatID:        action.DestChatID,
		DestChatType:      destType,
		DestExternalID:    destExternalID,
		DestKind:          destKind,
		ActionType:        action.ActionType,
		Status:            models.TaskPending,
	}
	task.SetPayload(action.Payload)

	if err := model.Create(ctx, &task); err != nil {
		if db.IsUniqueViolation(err) {
			return nil
		}

		return err
	}

	return nil
}

// IngestBotUpdate processes one verified Bot API webhook update: updates
// target membership/permissions, runs matching enabled plugins, and enqueues
// minimized delivery tasks. Out-of-scope updates are acknowledged and dropped.
func IngestBotUpdate(ctx context.Context, account *models.Account, update telegram.Update) error {
	if update.MyChatMember != nil {
		member := update.MyChatMember.NewChatMember
		target, err := UpsertBotTarget(ctx, account.ID, update.MyChatMember.Chat, &member)
		if err != nil {
			return err
		}
		if !target.IsActiveMembership() {
			return CancelPendingForTarget(ctx, target.ID, "target_left")
		}

		return nil
	}

	if update.ChatMember != nil {
		return ingestChatMemberJoin(ctx, account, update.UpdateID, update.ChatMember)
	}

	var msg *telegram.Message
	evtKind := plugins.EventMessage
	if update.Message != nil {
		msg = update.Message
	} else if update.ChannelPost != nil {
		msg = update.ChannelPost
		evtKind = plugins.EventChannelPost
	}
	if msg == nil {
		return nil
	}

	var target *models.AccountTarget
	var err error
	if msg.Chat.Type == models.ChatTypePrivate {
		target, err = targetByChatID(ctx, account.ID, msg.Chat.ID)
		if err != nil {
			return err
		}
	} else {
		target, err = UpsertBotTarget(ctx, account.ID, msg.Chat, nil)
		if err != nil {
			return err
		}
		if !target.Managed || !target.IsActiveMembership() {
			return nil
		}
	}

	if len(msg.NewChatMembers) > 0 && target != nil && target.IsGroup() {
		names := make([]string, 0, len(msg.NewChatMembers))
		for _, member := range msg.NewChatMembers {
			if member.IsBot {
				continue
			}
			names = append(names, member.DisplayName())
		}
		if len(names) > 0 {
			joinEvt := plugins.Event{
				Kind:        plugins.EventMemberJoined,
				AccountID:   account.ID,
				Target:      target,
				ChatID:      msg.Chat.ID,
				ChatType:    msg.Chat.Type,
				MessageID:   msg.MessageID,
				JoinedNames: names,
			}
			if err := dispatchEventToPlugins(ctx, *account, target, fmt.Sprintf("bot_update:%d:join", update.UpdateID), joinEvt); err != nil {
				return err
			}
		}
	}

	loop, err := isRelayLoop(ctx, account.OwnerUserID, account.ID, msg.Chat.ID, msg.MessageID)
	if err != nil {
		return err
	}

	kind, fileID, _ := modules.AttachmentFromMessage(*msg)

	evt := plugins.Event{
		Kind:                evtKind,
		AccountID:           account.ID,
		Target:              target,
		ChatID:              msg.Chat.ID,
		ChatType:            msg.Chat.Type,
		MessageID:           msg.MessageID,
		Text:                msg.Text,
		Caption:             msg.Caption,
		MediaKind:           kind,
		FileID:              fileID,
		HasProtectedContent: msg.HasProtectedContent,
		MediaGroupID:        msg.MediaGroupID,
		IsRelayLoop:         loop,
	}
	if msg.From != nil {
		evt.SenderID = msg.From.ID
		evt.SenderName = msg.From.DisplayName()
		authorized, err := memberExists(ctx, account.ID, msg.From.ID)
		if err != nil {
			return err
		}
		evt.SenderAuthorized = authorized
	}
	if msg.ReplyToMessage != nil && msg.ReplyToMessage.From != nil && msg.ReplyToMessage.From.ID == account.TelegramID {
		evt.ReplyToSelf = true
	}
	if origin := msg.ForwardOrigin; origin != nil && origin.Type == "channel" &&
		origin.Chat.ID != 0 && origin.Chat.Username != "" && origin.MessageID > 0 {
		evt.SourceChatID = new(origin.Chat.ID)
		evt.SourceUsername = new(origin.Chat.Username)
		evt.SourceMessageID = new(origin.MessageID)
	}

	return dispatchEventToPlugins(ctx, *account, target, fmt.Sprintf("bot_update:%d", update.UpdateID), evt)
}

func ingestChatMemberJoin(ctx context.Context, account *models.Account, updateID int64, updated *telegram.ChatMemberUpdated) error {
	if updated.NewChatMember.User.IsBot {
		return nil
	}
	wasOut := updated.OldChatMember.Status == models.RoleLeft || updated.OldChatMember.Status == models.RoleKicked
	nowIn := updated.NewChatMember.Status == models.RoleMember || updated.NewChatMember.Status == models.RoleRestricted
	if !wasOut || !nowIn {
		return nil
	}

	target, err := targetByChatID(ctx, account.ID, updated.Chat.ID)
	if err != nil || target == nil || !target.Managed || !target.IsActiveMembership() {
		return err
	}

	evt := plugins.Event{
		Kind:        plugins.EventMemberJoined,
		AccountID:   account.ID,
		Target:      target,
		ChatID:      updated.Chat.ID,
		ChatType:    updated.Chat.Type,
		JoinedNames: []string{updated.NewChatMember.User.DisplayName()},
	}

	return dispatchEventToPlugins(ctx, *account, target, fmt.Sprintf("bot_update:%d", updateID), evt)
}

func dispatchEventToPlugins(
	ctx context.Context,
	account models.Account,
	target *models.AccountTarget,
	baseDedupeKey string,
	evt plugins.Event,
) error {
	var capCtx *capabilities.Context
	adminChecked := false

	for _, plugin := range plugins.All() {
		binding, enabled, err := ResolveEffectiveBinding(ctx, account.ID, target, plugin)
		if err != nil {
			return err
		}
		if !enabled || binding == nil {
			continue
		}

		// Lazily check group sender admin status only when file_reply actually
		// requires it on a Bot account, avoiding an unnecessary Telegram API round-trip.
		if account.IsBot() && !adminChecked && plugin.Key() == plugins.FileReplyKey && target != nil && target.IsGroup() && evt.SenderID != 0 {
			cfg := plugins.DecodeFileReplyConfig(json.RawMessage(binding.ConfigJSON))
			if cfg.GroupTrigger == plugins.GroupTriggerAdmins {
				adminChecked = true
				member, memberErr := services.From(ctx).Telegram.GetChatMember(ctx, account.TokenValue(), evt.ChatID, evt.SenderID)
				if memberErr == nil && (member.Status == models.RoleAdministrator || member.Status == models.RoleCreator) {
					evt.SenderIsAdmin = true
				}
			}
		}

		if capCtx == nil {
			loaded, err := capabilities.LoadContext(ctx, account, target)
			if err != nil {
				return err
			}
			capCtx = &loaded
		}

		planned, err := plugin.Plan(ctx, evt, json.RawMessage(binding.ConfigJSON), *capCtx)
		if err != nil {
			return err
		}
		if len(planned) == 0 {
			continue
		}

		var targetID *int64
		if target != nil {
			targetID = new(target.ID)
		}

		for _, action := range planned {
			dedupe := baseDedupeKey
			if action.DedupeSuffix != "" {
				dedupe += ":" + action.DedupeSuffix
			}
			if err := enqueuePlannedAction(ctx, account.ID, targetID, plugin.Key(), dedupe, evt.SenderID, action); err != nil {
				return err
			}
		}
	}

	return nil
}

// IngestPersonalEvent processes one normalized MTProto message or join event
// for an enabled Personal account. Only explicitly managed, active targets
// trigger plugins to prevent unintended actions across all user dialogs.
func IngestPersonalEvent(ctx context.Context, account *models.Account, evt plugins.Event) error {
	if account == nil || !account.IsPersonal() || !account.Enabled {
		return nil
	}

	target, err := targetByChatID(ctx, account.ID, evt.ChatID)
	if err != nil || target == nil || !target.Managed || !target.IsActiveMembership() {
		return err
	}

	loop, err := isRelayLoop(ctx, account.OwnerUserID, account.ID, evt.ChatID, evt.MessageID)
	if err != nil {
		return err
	}

	evt.AccountID = account.ID
	evt.Target = target
	evt.ChatType = target.ChatType
	evt.IsRelayLoop = loop
	if target.Permissions().HasProtectedContent {
		evt.HasProtectedContent = true
	}

	baseDedupe := fmt.Sprintf("mtproto:%d:%d", evt.ChatID, evt.MessageID)
	if evt.Kind == plugins.EventMemberJoined {
		baseDedupe += ":join"
	}

	return dispatchEventToPlugins(ctx, *account, target, baseDedupe, evt)
}

// IngestPlatformEvents processes normalized inbound events from any non-Telegram
// WebhookDriver (such as WeChat Official Account). When an enabled plugin plans
// a synchronous passive reply (PublishMode=="passive"), the first reply text is
// returned directly for the webhook HTTP response while async actions are queued.
func IngestPlatformEvents(ctx context.Context, account *models.Account, dedupePrefix string, events []plugins.Event) (string, error) {
	if account == nil || !account.Enabled || len(events) == 0 {
		return "", nil
	}

	var passiveReply string
	for idx, evt := range events {
		evt.AccountID = account.ID
		if evt.Platform == "" {
			evt.Platform = account.EffectivePlatform()
		}
		RecordInboundEvent(ctx, *account, evt)

		capCtx, err := capabilities.LoadContext(ctx, *account, evt.Target)
		if err != nil {
			return "", err
		}

		baseDedupe := dedupePrefix
		if baseDedupe == "" {
			baseDedupe = fmt.Sprintf("%s:%d", evt.Platform, date.Now(ctx).UnixNano())
		}
		if evt.ExternalMessageID != "" {
			baseDedupe = fmt.Sprintf("%s:%s", baseDedupe, evt.ExternalMessageID)
		} else if len(events) > 1 {
			baseDedupe = fmt.Sprintf("%s:%d", baseDedupe, idx)
		}

		for _, plugin := range plugins.All() {
			binding, enabled, err := ResolveEffectiveBinding(ctx, account.ID, evt.Target, plugin)
			if err != nil {
				return "", err
			}
			if !enabled || binding == nil {
				continue
			}

			planned, err := plugin.Plan(ctx, evt, json.RawMessage(binding.ConfigJSON), capCtx)
			if err != nil {
				return "", err
			}
			for _, action := range planned {
				if action.Payload.PublishMode == "passive" && action.Payload.Text != "" {
					if passiveReply == "" {
						passiveReply = action.Payload.Text
					}
					continue
				}
				var targetID *int64
				if evt.Target != nil {
					targetID = new(evt.Target.ID)
				}
				dedupe := baseDedupe
				if action.DedupeSuffix != "" {
					dedupe += ":" + action.DedupeSuffix
				}
				if err := enqueuePlannedAction(ctx, account.ID, targetID, plugin.Key(), dedupe, evt.SenderID, action); err != nil {
					return "", err
				}
			}
		}
	}

	return passiveReply, nil
}
