package actions

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/capabilities"
	"app/models"
	"app/plugins"
	"app/services"
	"app/telegram"
)

var (
	ErrAccountAlreadyRegistered = errors.New("account is already registered")
	ErrAccountIdentityMismatch  = errors.New("token belongs to a different bot")
	ErrWebhookSyncFailed        = errors.New("webhook sync failed")
	ErrWebhookDeleteFailed      = errors.New("webhook delete failed")

	// Legacy aliases preserved for concise callers and tests.
	ErrBotAlreadyRegistered = ErrAccountAlreadyRegistered
	ErrBotIdentityMismatch  = ErrAccountIdentityMismatch
)

func encrypted(value string) *crypt.Encrypted[string] {
	return new(crypt.NewEncrypted(value))
}

func randomHex(bytes int) (string, error) {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random id: %w", err)
	}

	return hex.EncodeToString(buf), nil
}

func randomSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate webhook secret: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// WebhookURL builds the public webhook endpoint for a Bot account.
func WebhookURL(base, publicID string) string {
	return base + "/api/hooks/telegram/" + publicID
}

func accountByTelegramID(ctx context.Context, kind string, telegramID int64) (models.Account, bool, error) {
	rows, err := model.Query[models.Account]().
		WhereEq("kind", kind).
		WhereEq("telegram_id", telegramID).
		Get(ctx)
	if err != nil {
		return models.Account{}, false, err
	}
	if len(rows) == 0 {
		return models.Account{}, false, nil
	}

	return rows[0], true, nil
}

// RegisterBot verifies a token with Telegram, stores it encrypted as a Bot
// account, creates default (disabled) account-scoped plugin bindings, and
// registers the webhook. A webhook failure is recorded on the account instead
// of failing the registration.
func RegisterBot(ctx context.Context, ownerID int64, token, webhookBase string) (*models.Account, error) {
	info, err := services.From(ctx).Telegram.GetMe(ctx, token)
	if err != nil {
		return nil, err
	}
	if info.ID == 0 {
		return nil, fmt.Errorf("telegram getMe returned no bot id")
	}
	if _, exists, err := accountByTelegramID(ctx, models.AccountKindBot, info.ID); err != nil {
		return nil, err
	} else if exists {
		return nil, ErrAccountAlreadyRegistered
	}

	publicID, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	secret, err := randomSecret()
	if err != nil {
		return nil, err
	}

	account := models.Account{
		OwnerUserID:   ownerID,
		Platform:      models.PlatformTelegram,
		Kind:          models.AccountKindBot,
		AccountType:   models.AccountKindBot,
		AuthType:      models.AuthTypeToken,
		ExternalID:    strconv.FormatInt(info.ID, 10),
		TelegramID:    info.ID,
		Username:      info.Username,
		DisplayName:   info.FirstName,
		PublicID:      &publicID,
		Token:         encrypted(token),
		WebhookSecret: encrypted(secret),
		Enabled:       false,
		WriteEnabled:  true,
		Status:        models.AccountStatusPending,
	}
	account.SetMeta(models.AccountMeta{
		CanJoinGroups:           info.CanJoinGroups,
		CanReadAllGroupMessages: info.CanReadAllGroupMessages,
	})

	err = db.Transaction(ctx, func(ctx context.Context) error {
		if err := model.Create(ctx, &account); err != nil {
			return err
		}

		capCtx := capabilities.Resolve(account, nil, []models.Account{account}, nil, 0)
		for _, plugin := range plugins.All() {
			if !plugins.SupportsScope(plugin, plugins.ScopeAccount) {
				continue
			}
			raw, err := plugins.DefaultConfigJSON(plugin, capCtx)
			if err != nil {
				return err
			}
			row := models.PluginBinding{
				AccountID:     account.ID,
				TargetID:      nil,
				TargetKey:     0,
				PluginKey:     plugin.Key(),
				Mode:          models.BindingModeOverride,
				Enabled:       false,
				SchemaVersion: plugin.SchemaVersion(),
				ConfigJSON:    string(raw),
			}
			if err := model.Create(ctx, &row); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		if db.IsUniqueViolation(err) {
			if _, exists, lookupErr := accountByTelegramID(ctx, models.AccountKindBot, info.ID); lookupErr == nil && exists {
				return nil, ErrAccountAlreadyRegistered
			}
		}

		return nil, err
	}

	_ = SyncAccountWebhook(ctx, &account, webhookBase)

	return &account, nil
}

// SyncAccountWebhook registers or refreshes a Bot account's webhook and records
// the outcome and allowed_updates schema version.
func SyncAccountWebhook(ctx context.Context, account *models.Account, webhookBase string) error {
	if !account.IsBot() {
		return nil
	}

	err := services.From(ctx).Telegram.SetWebhook(
		ctx,
		account.TokenValue(),
		WebhookURL(webhookBase, account.PublicIDValue()),
		account.WebhookSecretValue(),
	)
	if err != nil {
		account.Status = models.AccountStatusFailed
		message := err.Error()
		account.StatusError = &message
	} else {
		account.Status = models.AccountStatusOK
		account.StatusError = nil
		meta := account.Meta()
		meta.WebhookUpdatesVersion = telegram.CurrentWebhookUpdatesVersion
		account.SetMeta(meta)
	}
	if saveErr := model.Save(ctx, account); saveErr != nil {
		return saveErr
	}

	return err
}

// SyncAllOutdatedWebhooks re-registers webhooks for enabled Bot accounts whose
// recorded allowed_updates version is behind CurrentWebhookUpdatesVersion.
func SyncAllOutdatedWebhooks(ctx context.Context, webhookBase string) (synced, failed int, err error) {
	bots, err := model.Query[models.Account]().
		WhereEq("kind", models.AccountKindBot).
		WhereEq("enabled", true).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return 0, 0, err
	}

	for i := range bots {
		if bots[i].Meta().WebhookUpdatesVersion >= telegram.CurrentWebhookUpdatesVersion &&
			bots[i].Status == models.AccountStatusOK {
			continue
		}
		if syncErr := SyncAccountWebhook(ctx, &bots[i], webhookBase); syncErr != nil {
			failed++
		} else {
			synced++
		}
	}

	return synced, failed, nil
}

// SetAccountEnabled flips an account's processing state. Enabling a Bot first
// ensures its webhook is registered; disabling blocks new work locally, cancels
// pending deliveries, and removes the Bot webhook with Telegram.
func SetAccountEnabled(ctx context.Context, account *models.Account, enabled bool, webhookBase string) error {
	if enabled {
		if account.IsBot() && (account.Status != models.AccountStatusOK || account.Meta().WebhookUpdatesVersion < telegram.CurrentWebhookUpdatesVersion) {
			if err := SyncAccountWebhook(ctx, account, webhookBase); err != nil {
				return err
			}
		}
		account.Enabled = true

		return model.Save(ctx, account)
	}

	if err := db.Transaction(ctx, func(ctx context.Context) error {
		account.Enabled = false
		if err := model.Save(ctx, account); err != nil {
			return err
		}

		return CancelPendingForAccount(ctx, account.ID)
	}); err != nil {
		return err
	}

	if !account.IsBot() {
		return nil
	}

	if err := services.From(ctx).Telegram.DeleteWebhook(ctx, account.TokenValue()); err != nil {
		account.Status = models.AccountStatusFailed
		message := err.Error()
		account.StatusError = &message
	} else {
		account.Status = models.AccountStatusRemoved
		account.StatusError = nil
	}

	return model.Save(ctx, account)
}

// SetAccountWriteEnabled updates a Personal account's Read-only Safe Mode
// guardrail and cancels pending write tasks executed by this account when turned off.
func SetAccountWriteEnabled(ctx context.Context, account *models.Account, writeEnabled bool) error {
	return db.Transaction(ctx, func(ctx context.Context) error {
		account.WriteEnabled = writeEnabled
		if err := model.Save(ctx, account); err != nil {
			return err
		}
		if !writeEnabled {
			return CancelPendingExecutedByAccount(ctx, account.ID, "write_disabled")
		}

		return nil
	})
}

// UpdateBotToken replaces a Bot account's token after verifying it still
// belongs to the same Telegram bot, then refreshes webhook registration.
func UpdateBotToken(ctx context.Context, account *models.Account, token, webhookBase string) error {
	info, err := services.From(ctx).Telegram.GetMe(ctx, token)
	if err != nil {
		return err
	}
	if info.ID != account.TelegramID {
		return ErrAccountIdentityMismatch
	}

	account.Token = encrypted(token)
	account.Username = info.Username
	account.DisplayName = info.FirstName
	meta := account.Meta()
	meta.CanJoinGroups = info.CanJoinGroups
	meta.CanReadAllGroupMessages = info.CanReadAllGroupMessages
	account.SetMeta(meta)
	if err := model.Save(ctx, account); err != nil {
		return err
	}

	if err := SyncAccountWebhook(ctx, account, webhookBase); err != nil {
		return fmt.Errorf("%w: %w", ErrWebhookSyncFailed, err)
	}

	return nil
}

// DeleteAccount removes the account and its cascaded members, targets, plugin
// bindings, schedules, and queued tasks locally, then clears the Telegram
// webhook for Bot accounts.
func DeleteAccount(ctx context.Context, account *models.Account) error {
	isBot := account.IsBot()
	token := account.TokenValue()
	if _, err := model.Query[models.Account]().WhereEq("id", account.ID).Delete(ctx); err != nil {
		return err
	}

	if isBot && token != "" {
		if err := services.From(ctx).Telegram.DeleteWebhook(ctx, token); err != nil {
			return fmt.Errorf("%w: %w", ErrWebhookDeleteFailed, err)
		}
	}

	return nil
}

// PermissionsFromChatMember translates a Telegram ChatMember response into the
// cached TargetPermissions struct.
func PermissionsFromChatMember(chat telegram.Chat, member telegram.ChatMember) models.TargetPermissions {
	perms := models.TargetPermissions{
		HasProtectedContent: chat.HasProtectedContent,
	}

	switch member.Status {
	case models.RoleCreator:
		perms.CanPostMessages = true
		perms.CanSendMessages = true
		perms.CanSendMedia = true
		perms.CanDeleteMessages = true
		perms.CanRestrictMembers = true
		perms.CanPinMessages = true
	case models.RoleAdministrator:
		perms.CanPostMessages = member.CanPostMessages
		perms.CanSendMessages = true
		perms.CanSendMedia = true
		perms.CanDeleteMessages = member.CanDeleteMessages
		perms.CanRestrictMembers = member.CanRestrictMembers
		perms.CanPinMessages = member.CanPinMessages
	case models.RoleMember:
		if chat.Type != models.ChatTypeChannel {
			perms.CanSendMessages = true
			perms.CanSendMedia = true
		}
	case models.RoleRestricted:
		if member.CanSendMessages != nil {
			perms.CanSendMessages = *member.CanSendMessages
		}
		perms.CanSendMedia = boolPtrTrue(member.CanSendDocuments) ||
			boolPtrTrue(member.CanSendPhotos) ||
			boolPtrTrue(member.CanSendVideos) ||
			boolPtrTrue(member.CanSendAudios)
	}

	return perms
}

func boolPtrTrue(v *bool) bool {
	return v != nil && *v
}

// UpsertBotTarget creates or updates a target observed under a Bot account.
func UpsertBotTarget(ctx context.Context, accountID int64, chat telegram.Chat, member *telegram.ChatMember) (*models.AccountTarget, error) {
	now := date.Now(ctx)
	rows, err := model.Query[models.AccountTarget]().
		WhereEq("account_id", accountID).
		WhereEq("telegram_chat_id", chat.ID).
		Get(ctx)
	if err != nil {
		return nil, err
	}

	if len(rows) > 0 {
		target := rows[0]
		target.ChatType = chat.Type
		if chat.Title != "" {
			target.Title = chat.Title
		}
		target.Username = chat.Username
		if member != nil {
			target.Role = member.Status
			target.SetPermissions(PermissionsFromChatMember(chat, *member))
			if !target.IsActiveMembership() {
				target.Managed = false
			}
			target.LastSyncedAt = &now
		} else {
			perms := target.Permissions()
			perms.HasProtectedContent = chat.HasProtectedContent
			target.SetPermissions(perms)
		}
		if err := model.Save(ctx, &target); err != nil {
			return nil, err
		}

		return &target, nil
	}

	target := models.AccountTarget{
		AccountID:      accountID,
		Platform:       models.PlatformTelegram,
		ExternalID:     strconv.FormatInt(chat.ID, 10),
		TargetKind:     models.TargetKindForChatType(chat.Type),
		TelegramChatID: chat.ID,
		ChatType:       chat.Type,
		Title:          chat.Title,
		Username:       chat.Username,
		Managed:        false,
		Role:           models.RoleMember,
	}
	if member != nil {
		target.Role = member.Status
		target.SetPermissions(PermissionsFromChatMember(chat, *member))
		target.LastSyncedAt = &now
	} else {
		perms := models.TargetPermissions{HasProtectedContent: chat.HasProtectedContent}
		if chat.Type != models.ChatTypeChannel {
			perms.CanSendMessages = true
			perms.CanSendMedia = true
		}
		target.SetPermissions(perms)
	}

	if err := model.Create(ctx, &target); err != nil {
		if db.IsUniqueViolation(err) {
			return UpsertBotTarget(ctx, accountID, chat, member)
		}

		return nil, err
	}

	return &target, nil
}

// SyncBotTarget looks up a chat by numeric ID or @username via Telegram Bot API,
// queries the bot's live membership/permissions, and upserts the AccountTarget.
func SyncBotTarget(ctx context.Context, account *models.Account, rawRef string) (*models.AccountTarget, error) {
	if !account.IsBot() {
		return nil, fmt.Errorf("manual target sync is only supported for Bot accounts")
	}

	trimmed := strings.TrimSpace(rawRef)
	if trimmed == "" {
		return nil, fmt.Errorf("enter a Telegram chat ID or @username")
	}

	var ref any = trimmed
	if id, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		ref = id
	} else if !strings.HasPrefix(trimmed, "@") {
		ref = "@" + trimmed
	}

	client := services.From(ctx).Telegram
	chat, err := client.GetChatByRef(ctx, account.TokenValue(), ref)
	if err != nil {
		return nil, err
	}
	if chat.ID == 0 {
		return nil, fmt.Errorf("telegram getChat returned no chat id")
	}

	var memberPtr *telegram.ChatMember
	if chat.Type != models.ChatTypePrivate {
		member, err := client.GetChatMember(ctx, account.TokenValue(), chat.ID, account.TelegramID)
		if err == nil {
			memberPtr = &member
		}
	}

	return UpsertBotTarget(ctx, account.ID, chat, memberPtr)
}

// RefreshBotTarget re-fetches live chat metadata and bot permissions for target.
func RefreshBotTarget(ctx context.Context, account *models.Account, target *models.AccountTarget) error {
	if !account.IsBot() {
		return nil
	}

	client := services.From(ctx).Telegram
	chat, err := client.GetChat(ctx, account.TokenValue(), target.TelegramChatID)
	if err != nil {
		return err
	}

	var memberPtr *telegram.ChatMember
	if chat.Type != models.ChatTypePrivate {
		member, err := client.GetChatMember(ctx, account.TokenValue(), chat.ID, account.TelegramID)
		if err == nil {
			memberPtr = &member
		}
	}

	updated, err := UpsertBotTarget(ctx, account.ID, chat, memberPtr)
	if err != nil {
		return err
	}
	*target = *updated
	if !target.IsActiveMembership() {
		return CancelPendingForTarget(ctx, target.ID, "target_left")
	}

	return nil
}

// SetTargetManaged toggles whether a target participates in plugin automation,
// cancelling pending tasks for the target atomically when disabled.
func SetTargetManaged(ctx context.Context, target *models.AccountTarget, managed bool) error {
	return db.Transaction(ctx, func(ctx context.Context) error {
		target.Managed = managed
		if err := model.Save(ctx, target); err != nil {
			return err
		}
		if !managed {
			return CancelPendingForTarget(ctx, target.ID, "target_unmanaged")
		}

		return nil
	})
}
