package feature_test

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/actions"
	"app/capabilities"
	"app/database/factories"
	"app/database/migrations"
	"app/models"
	"app/plugins"
	"app/schemaform"
	"app/telegram"
	"app/tests"
)

func TestLegacyBotDataMigrationBackfillsUnifiedTablesIdempotently(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()

	owner := client.Create(factories.User)
	legacyBot := client.Create(factories.Bot, func(b *models.Bot) {
		b.OwnerUserID = owner.ID
		b.TelegramBotID = 888999000
		b.Username = "legacy_echo_bot"
		b.DisplayName = "Legacy Echo"
		b.PublicID = "legacy-pub-id"
		b.Enabled = true
		b.WebhookStatus = models.WebhookOK
	})
	client.Create(factories.BotMember, func(m *models.BotMember) {
		m.BotID = legacyBot.ID
		m.TelegramUserID = 7777
	})
	legacyMod := models.BotModule{
		BotID:         legacyBot.ID,
		ModuleKey:     "file_reply",
		SchemaVersion: 1,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":true}`,
	}
	if err := model.Create(ctx, &legacyMod); err != nil {
		t.Fatal(err)
	}

	pendingLegacy := models.TelegramUpdate{
		BotID:          legacyBot.ID,
		UpdateID:       5001,
		ModuleKey:      "file_reply",
		TelegramUserID: 7777,
		ChatID:         7777,
		MessageID:      55,
		MediaKind:      "document",
		FileID:         "LEGACY_FILE",
		Action:         models.ActionSendAttachment,
		Status:         models.UpdatePending,
	}
	doneLegacy := models.TelegramUpdate{
		BotID:          legacyBot.ID,
		UpdateID:       5002,
		ModuleKey:      "file_reply",
		TelegramUserID: 7777,
		ChatID:         7777,
		MessageID:      56,
		MediaKind:      "document",
		FileID:         "",
		Action:         models.ActionSendAttachment,
		Status:         models.UpdateDone,
	}
	if err := model.Create(ctx, &pendingLegacy); err != nil {
		t.Fatal(err)
	}
	if err := model.Create(ctx, &doneLegacy); err != nil {
		t.Fatal(err)
	}

	// Run twice to verify full idempotency and ciphertext preservation.
	if err := migrations.MigrateLegacyBotData(ctx); err != nil {
		t.Fatal(err)
	}
	if err := migrations.MigrateLegacyBotData(ctx); err != nil {
		t.Fatal(err)
	}

	acc, err := model.Find[models.Account](ctx, legacyBot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if acc.Kind != models.AccountKindBot || acc.Username != "legacy_echo_bot" {
		t.Fatalf("migrated account = %+v, want legacy_echo_bot", acc)
	}
	if acc.TokenValue() != legacyBot.TokenValue() {
		t.Fatalf("migrated token = %q, want %q", acc.TokenValue(), legacyBot.TokenValue())
	}
	if acc.WebhookSecretValue() != legacyBot.WebhookSecretValue() {
		t.Fatalf("migrated secret = %q, want %q", acc.WebhookSecretValue(), legacyBot.WebhookSecretValue())
	}
	if acc.Meta().WebhookUpdatesVersion != 1 {
		t.Fatalf("migrated webhook_updates_version = %d, want 1 (outdated)", acc.Meta().WebhookUpdatesVersion)
	}

	members, err := model.Query[models.AccountMember]().WhereEq("account_id", acc.ID).Get(ctx)
	if err != nil || len(members) != 1 || members[0].TelegramUserID != 7777 {
		t.Fatalf("migrated members = %+v, err = %v", members, err)
	}

	bindings, err := model.Query[models.PluginBinding]().WhereEq("account_id", acc.ID).Get(ctx)
	if err != nil || len(bindings) != 1 || !bindings[0].Enabled || bindings[0].TargetKey != 0 {
		t.Fatalf("migrated bindings = %+v, err = %v", bindings, err)
	}

	tasks, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].Payload().FileID != "LEGACY_FILE" || tasks[0].Status != models.TaskPending {
		t.Fatalf("migrated tasks = %+v, want exactly 1 pending task for LEGACY_FILE", tasks)
	}
}

func TestCapabilitiesResolveBotAndPersonalContexts(t *testing.T) {
	bot := models.Account{
		ID:           1,
		Kind:         models.AccountKindBot,
		Enabled:      true,
		WriteEnabled: true,
	}
	groupMember := models.AccountTarget{
		ID:       10,
		ChatType: models.ChatTypeSupergroup,
		Role:     models.RoleMember,
	}
	groupMember.SetPermissions(models.TargetPermissions{CanSendMessages: true, CanSendMedia: true})

	memberCtx := capabilities.Resolve(bot, &groupMember, []models.Account{bot}, []models.AccountTarget{groupMember}, 20)
	if !memberCtx.Has(capabilities.WriteMessage) || memberCtx.Has(capabilities.WriteDelete) {
		t.Fatalf("group member caps = %+v, want WriteMessage=true WriteDelete=false", memberCtx.Caps)
	}

	groupAdmin := models.AccountTarget{
		ID:       11,
		ChatType: models.ChatTypeSupergroup,
		Role:     models.RoleAdministrator,
	}
	groupAdmin.SetPermissions(models.TargetPermissions{CanDeleteMessages: true, CanRestrictMembers: true, CanPinMessages: true})
	adminCtx := capabilities.Resolve(bot, &groupAdmin, []models.Account{bot}, []models.AccountTarget{groupAdmin}, 20)
	if !adminCtx.Has(capabilities.WriteDelete) || !adminCtx.Has(capabilities.WriteRestrict) || !adminCtx.Has(capabilities.WritePin) {
		t.Fatalf("group admin caps = %+v, want WriteDelete/WriteRestrict/WritePin", adminCtx.Caps)
	}

	// Protected source channel blocks RelayReuploadMedia even when MEDIA_BRIDGE_MAX_MB > 0.
	protectedChannel := models.AccountTarget{
		ID:       12,
		ChatType: models.ChatTypeChannel,
		Role:     models.RoleMember,
	}
	protectedChannel.SetPermissions(models.TargetPermissions{HasProtectedContent: true})

	personalReadOnly := models.Account{
		ID:           2,
		Kind:         models.AccountKindPersonal,
		Enabled:      true,
		WriteEnabled: false,
	}
	roCtx := capabilities.Resolve(personalReadOnly, &protectedChannel, []models.Account{bot}, []models.AccountTarget{protectedChannel}, 20)
	if roCtx.Has(capabilities.WriteMessage) || roCtx.Has(capabilities.WriteForward) {
		t.Fatalf("read-only personal account should not have WriteMessage/WriteForward: %+v", roCtx.Caps)
	}
	if !roCtx.Has(capabilities.RelayViaBotText) {
		t.Fatalf("read-only personal account with enabled bot should have RelayViaBotText")
	}
	if roCtx.Has(capabilities.RelayReuploadMedia) {
		t.Fatalf("protected channel must block RelayReuploadMedia")
	}

	// Unprotected channel with MEDIA_BRIDGE_MAX_MB=0 also disables RelayReuploadMedia,
	// while MEDIA_BRIDGE_MAX_MB=20 enables it.
	openChannel := models.AccountTarget{ID: 13, ChatType: models.ChatTypeChannel, Role: models.RoleMember}
	zeroBridge := capabilities.Resolve(personalReadOnly, &openChannel, []models.Account{bot}, []models.AccountTarget{openChannel}, 0)
	if zeroBridge.Has(capabilities.RelayReuploadMedia) {
		t.Fatalf("MEDIA_BRIDGE_MAX_MB=0 must disable RelayReuploadMedia")
	}
	openBridge := capabilities.Resolve(personalReadOnly, &openChannel, []models.Account{bot}, []models.AccountTarget{openChannel}, 20)
	if !openBridge.Has(capabilities.RelayReuploadMedia) {
		t.Fatalf("MEDIA_BRIDGE_MAX_MB=20 on open channel should enable RelayReuploadMedia")
	}
}

func TestSchemaFormAndCronValidationAndAntiTamper(t *testing.T) {
	// Cron validation: reject < 15 minutes, accept >= 15 minutes, check IANA timezone NextAfter.
	if err := schemaform.ValidateMinInterval("* * * * *", 15*time.Minute); err == nil {
		t.Fatal("expected * * * * * to fail 15-minute minimum interval")
	}
	if err := schemaform.ValidateMinInterval("*/5 * * * *", 15*time.Minute); err == nil {
		t.Fatal("expected */5 * * * * to fail 15-minute minimum interval")
	}
	if err := schemaform.ValidateMinInterval("*/15 * * * *", 15*time.Minute); err != nil {
		t.Fatalf("expected */15 * * * * to pass, got %v", err)
	}

	sched, err := schemaform.ParseCron("0 9 * * *")
	if err != nil {
		t.Fatal(err)
	}
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 16, 0, 30, 0, 0, time.UTC) // 08:30 CST
	next, ok := sched.NextAfter(base, shanghai)
	if !ok {
		t.Fatal("NextAfter returned !ok")
	}
	want := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC) // 09:00 CST = 01:00 UTC
	if !next.Equal(want) {
		t.Fatalf("NextAfter = %s, want %s", next, want)
	}

	maxOne := 1
	schema := schemaform.Schema{
		Sections: []schemaform.Section{{
			Key:   "main",
			Title: "Main",
			Fields: []schemaform.Field{
				{Key: "locked_flag", Type: schemaform.FieldToggle, Label: "Locked", Default: false, Disabled: true, DisabledReason: "missing perm"},
				{
					Key:      "strategy",
					Type:     schemaform.FieldSelect,
					Label:    "Strategy",
					Required: true,
					Default:  "text_and_link",
					Options: []schemaform.Option{
						{Value: "text_and_link", Label: "Text"},
						{Value: "reupload_media", Label: "Reupload", Disabled: true, DisabledReason: "bridge off"},
					},
				},
				{
					Key:      "dest",
					Type:     schemaform.FieldTargetPicker,
					Label:    "Destination",
					Required: true,
					Options:  []schemaform.Option{{Value: "10", Label: "Allowed Target"}},
				},
				{
					Key:      "items",
					Type:     schemaform.FieldRepeater,
					Label:    "Items",
					MaxItems: &maxOne,
					ItemFields: []schemaform.Field{
						{Key: "name", Type: schemaform.FieldText, Label: "Name", Required: true},
					},
				},
			},
		}},
	}

	// Unknown key rejected.
	if _, err := schemaform.Validate(schema, json.RawMessage(`{"strategy":"text_and_link","dest":"10","unknown":1}`), nil); err == nil {
		t.Fatal("expected unknown field to be rejected")
	}

	// Disabled field modification rejected (anti-tamper).
	if _, err := schemaform.Validate(schema, json.RawMessage(`{"locked_flag":true,"strategy":"text_and_link","dest":"10","items":[]}`), nil); err == nil {
		t.Fatal("expected modifying disabled field to be rejected")
	}

	// Disabled option selection rejected (anti-tamper).
	if _, err := schemaform.Validate(schema, json.RawMessage(`{"locked_flag":false,"strategy":"reupload_media","dest":"10","items":[]}`), nil); err == nil {
		t.Fatal("expected choosing disabled option to be rejected")
	}

	// Cross-tenant target_picker ID rejected.
	if _, err := schemaform.Validate(schema, json.RawMessage(`{"locked_flag":false,"strategy":"text_and_link","dest":"999","items":[]}`), nil); err == nil {
		t.Fatal("expected out-of-scope target_picker ID to be rejected")
	}

	// Exceeding repeater max_items rejected.
	if _, err := schemaform.Validate(schema, json.RawMessage(`{"locked_flag":false,"strategy":"text_and_link","dest":"10","items":[{"name":"a"},{"name":"b"}]}`), nil); err == nil {
		t.Fatal("expected exceeding max_items to be rejected")
	}

	// Valid payload passes.
	if _, err := schemaform.Validate(schema, json.RawMessage(`{"locked_flag":false,"strategy":"text_and_link","dest":"10","items":[{"name":"a"}]}`), nil); err != nil {
		t.Fatalf("expected valid payload to pass, got %v", err)
	}
}

func TestTargetDiscoverySyncRefreshAndPause(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.TelegramID = fake.botID
		acc.PublicID = new("discover-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	accountID := strconv.FormatInt(acc.ID, 10)

	// 1. Automatic discovery via my_chat_member webhook.
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/discover-bot", map[string]any{
			"update_id": 3001,
			"my_chat_member": map[string]any{
				"chat": map[string]any{
					"id":    -100555111,
					"type":  "supergroup",
					"title": "Ops Group",
				},
				"from": map[string]any{"id": 9001},
				"new_chat_member": map[string]any{
					"status":              "administrator",
					"can_delete_messages": true,
				},
			},
		}).AssertOK()

	targets, err := model.Query[models.AccountTarget]().WhereEq("account_id", acc.ID).Get(client.Context())
	if err != nil || len(targets) != 1 {
		t.Fatalf("discovered targets = %+v, err = %v", targets, err)
	}
	if targets[0].Title != "Ops Group" || targets[0].Role != models.RoleAdministrator || targets[0].Managed || !targets[0].Permissions().CanDeleteMessages {
		t.Fatalf("discovered target = %+v, perms = %+v", targets[0], targets[0].Permissions())
	}

	// 2. Manual sync of a channel target via admin endpoint.
	fake.chatID = -100777222
	fake.chatType = "channel"
	fake.chatTitle = "Release Notes"
	fake.chatUsername = "release_notes"
	fake.memberStatus = "administrator"
	fake.memberCanPost = true
	fake.memberCanDelete = false

	client.ActingAs(&owner).From("/account_targets?account="+accountID).
		Post("/accounts/"+accountID+"/targets/sync", url.Values{"chat_ref": {"@release_notes"}}).
		AssertRedirect("/account_targets?account="+accountID).
		AssertFlash("notification.status", "success")

	synced, err := model.Query[models.AccountTarget]().
		WhereEq("account_id", acc.ID).
		WhereEq("telegram_chat_id", -100777222).
		Get(client.Context())
	if err != nil || len(synced) != 1 {
		t.Fatalf("synced target = %+v, err = %v", synced, err)
	}
	channelID := strconv.FormatInt(synced[0].ID, 10)

	// 3. Refresh permissions updates can_delete_messages dynamically.
	fake.memberCanDelete = true
	client.ActingAs(&owner).From("/account_targets?account="+accountID).
		Post("/accounts/"+accountID+"/targets/"+channelID+"/refresh", url.Values{}).
		AssertRedirect("/account_targets?account="+accountID).
		AssertFlash("notification.status", "success")

	refreshed, err := model.Find[models.AccountTarget](client.Context(), synced[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !refreshed.Permissions().CanDeleteMessages {
		t.Fatalf("expected CanDeleteMessages=true after refresh, got %+v", refreshed.Permissions())
	}

	// 4. Enabling then disabling Managed cancels pending tasks for that target.
	client.ActingAs(&owner).From("/account_targets?account="+accountID).
		PostJSON("/accounts/"+accountID+"/targets/"+channelID+"/managed", map[string]any{"managed": true}).
		AssertRedirect("/account_targets?account=" + accountID)

	task := models.DeliveryTask{
		AccountID:         acc.ID,
		ExecutorAccountID: acc.ID,
		TargetID:          new(synced[0].ID),
		PluginKey:         plugins.ChatGuardKey,
		DedupeKey:         "pause-target-task",
		DestChatID:        synced[0].TelegramChatID,
		DestChatType:      models.ChatTypeChannel,
		ActionType:        models.TaskActionSendText,
		Status:            models.TaskPending,
	}
	task.SetPayload(models.TaskPayload{Text: "hello"})
	if err := model.Create(client.Context(), &task); err != nil {
		t.Fatal(err)
	}

	client.ActingAs(&owner).From("/account_targets?account="+accountID).
		PostJSON("/accounts/"+accountID+"/targets/"+channelID+"/managed", map[string]any{"managed": false}).
		AssertRedirect("/account_targets?account=" + accountID)

	gotTask, err := model.Find[models.DeliveryTask](client.Context(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTask.Status != models.TaskCancelled {
		t.Fatalf("task status after target pause = %q, want cancelled", gotTask.Status)
	}
}

func TestFileReplyGroupTriggersAndTargetOverrides(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.TelegramID = fake.botID
		acc.PublicID = new("group-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	client.Create(factories.AccountMember, func(m *models.AccountMember) {
		m.AccountID = acc.ID
		m.TelegramUserID = 1001
	})
	group := client.Create(factories.AccountTarget, func(target *models.AccountTarget) {
		target.AccountID = acc.ID
		target.TelegramChatID = -100888111
		target.ChatType = models.ChatTypeSupergroup
		target.Title = "Files Group"
		target.Managed = true
		target.Role = models.RoleAdministrator
		target.SetPermissions(models.TargetPermissions{CanSendMessages: true, CanSendMedia: true})
	})

	// Account default enables file_reply with group_trigger="authorized_members".
	accBinding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &accBinding); err != nil {
		t.Fatal(err)
	}

	sendGroupDoc := func(updateID, fromID int64, replyToBot bool) {
		msg := map[string]any{
			"message_id": updateID,
			"from":       map[string]any{"id": fromID},
			"chat":       map[string]any{"id": group.TelegramChatID, "type": "supergroup", "title": "Files Group"},
			"document":   map[string]any{"file_id": "GRP_DOC_" + strconv.FormatInt(updateID, 10)},
		}
		if replyToBot {
			msg["reply_to_message"] = map[string]any{
				"message_id": 1,
				"from":       map[string]any{"id": fake.botID},
			}
		}
		client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
			PostJSON("/api/hooks/telegram/group-bot", map[string]any{"update_id": updateID, "message": msg}).
			AssertOK()
	}

	// Unauthorized user 2002 is ignored, authorized user 1001 is accepted.
	sendGroupDoc(4001, 2002, false)
	sendGroupDoc(4002, 1001, false)
	count, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Count(client.Context())
	if err != nil || count != 1 {
		t.Fatalf("authorized_members tasks = %d (err %v), want 1", count, err)
	}

	// Target override sets group_trigger="admins": only group admin passes.
	fake.memberStatusByUser[3003] = "administrator"
	fake.memberStatusByUser[2002] = "member"
	targetBinding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetID:      new(group.ID),
		TargetKey:     group.ID,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"admins"}`,
	}
	if err := model.Create(client.Context(), &targetBinding); err != nil {
		t.Fatal(err)
	}

	sendGroupDoc(4003, 2002, false)
	sendGroupDoc(4004, 3003, false)
	count, err = model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Count(client.Context())
	if err != nil || count != 2 {
		t.Fatalf("admins trigger tasks = %d (err %v), want 2", count, err)
	}

	// Target override sets group_trigger="reply_to_bot".
	targetBinding.ConfigJSON = `{"kinds":["document"],"silent":false,"group_trigger":"reply_to_bot"}`
	if err := model.Save(client.Context(), &targetBinding); err != nil {
		t.Fatal(err)
	}
	sendGroupDoc(4005, 2002, false)
	sendGroupDoc(4006, 2002, true)
	count, err = model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Count(client.Context())
	if err != nil || count != 3 {
		t.Fatalf("reply_to_bot trigger tasks = %d (err %v), want 3", count, err)
	}

	// Target mode="disabled" overrides enabled account default and ignores all files.
	targetBinding.Mode = models.BindingModeDisabled
	targetBinding.Enabled = false
	if err := model.Save(client.Context(), &targetBinding); err != nil {
		t.Fatal(err)
	}
	sendGroupDoc(4007, 1001, true)
	count, err = model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Count(client.Context())
	if err != nil || count != 3 {
		t.Fatalf("disabled target override tasks = %d (err %v), want still 3", count, err)
	}
}

func TestMessageRelayDirectCrossAccountAndAntiLoop(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.TelegramID = fake.botID
		acc.PublicID = new("relay-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	source := client.Create(factories.AccountTarget, func(target *models.AccountTarget) {
		target.AccountID = acc.ID
		target.TelegramChatID = -100111000
		target.ChatType = models.ChatTypeChannel
		target.Title = "News Source"
		target.Username = "news_src"
		target.Managed = true
		target.Role = models.RoleAdministrator
		target.SetPermissions(models.TargetPermissions{CanPostMessages: true})
	})
	dest := client.Create(factories.AccountTarget, func(target *models.AccountTarget) {
		target.AccountID = acc.ID
		target.TelegramChatID = -100222000
		target.ChatType = models.ChatTypeChannel
		target.Title = "News Mirror"
		target.Managed = true
		target.Role = models.RoleAdministrator
		target.SetPermissions(models.TargetPermissions{CanPostMessages: true})
	})

	accountID := strconv.FormatInt(acc.ID, 10)
	targetPageURL := "/target_plugin?account=" + accountID + "&target=" + strconv.FormatInt(source.ID, 10) + "&plugin=message_relay"

	// 1. Self-loop destination is rejected cleanly.
	client.ActingAs(&owner).From(targetPageURL).PostJSON("/accounts/"+accountID+"/plugins", map[string]any{
		"plugin_key": plugins.MessageRelayKey,
		"target_id":  source.ID,
		"mode":       models.BindingModeOverride,
		"enabled":    true,
		"config": map[string]any{
			"routes": []map[string]any{{
				"name":             "Self Loop",
				"delivery_mode":    "direct",
				"dest_target_id":   strconv.FormatInt(source.ID, 10),
				"kinds":            []string{},
				"include_keywords": []string{},
				"silent":           false,
			}},
		},
	}).AssertRedirect(targetPageURL).
		AssertFlash("notification.status", "danger")

	// 2. Valid direct route from source -> dest is saved.
	client.ActingAs(&owner).From(targetPageURL).PostJSON("/accounts/"+accountID+"/plugins", map[string]any{
		"plugin_key": plugins.MessageRelayKey,
		"target_id":  source.ID,
		"mode":       models.BindingModeOverride,
		"enabled":    true,
		"config": map[string]any{
			"routes": []map[string]any{{
				"name":             "Release Mirror",
				"delivery_mode":    "direct",
				"dest_target_id":   strconv.FormatInt(dest.ID, 10),
				"kinds":            []string{},
				"include_keywords": []string{"release"},
				"silent":           false,
			}},
		},
	}).AssertRedirect(targetPageURL).
		AssertFlash("notification.status", "success")

	// Also configure reverse route dest -> source to test anti-loop fingerprint!
	destBinding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetID:      new(dest.ID),
		TargetKey:     dest.ID,
		PluginKey:     plugins.MessageRelayKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 1,
		Enabled:       true,
		ConfigJSON:    `{"routes":[{"name":"Reverse","delivery_mode":"direct","dest_target_id":"` + strconv.FormatInt(source.ID, 10) + `","kinds":[],"include_keywords":[],"silent":false}]}`,
	}
	if err := model.Create(client.Context(), &destBinding); err != nil {
		t.Fatal(err)
	}

	// Non-matching post is ignored; matching post is relayed via copyMessage.
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/relay-bot", map[string]any{
			"update_id": 5001,
			"channel_post": map[string]any{
				"message_id": 80,
				"chat":       map[string]any{"id": source.TelegramChatID, "type": "channel", "username": "news_src"},
				"text":       "random status note",
			},
		}).AssertOK()
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/relay-bot", map[string]any{
			"update_id": 5002,
			"channel_post": map[string]any{
				"message_id": 81,
				"chat":       map[string]any{"id": source.TelegramChatID, "type": "channel", "username": "news_src"},
				"text":       "v2.0 release is live!",
			},
		}).AssertOK()

	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}
	copies := fake.callsFor("copyMessage")
	if len(copies) != 1 {
		t.Fatalf("copyMessage calls = %d, want 1", len(copies))
	}
	if copies[0].Body["chat_id"] != float64(dest.TelegramChatID) || copies[0].Body["message_id"] != float64(81) {
		t.Fatalf("copyMessage body = %+v, want dest chat & message 81", copies[0].Body)
	}

	// Fake copyMessage returns message_id 201 -> relay_fingerprints has (dest.TelegramChatID, 201).
	// Re-ingesting message 201 on dest must be stopped by anti-loop!
	client.AssertDatabaseHas("relay_fingerprints", db.Values{
		"chat_id":    dest.TelegramChatID,
		"message_id": 201,
	})
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/relay-bot", map[string]any{
			"update_id": 5003,
			"channel_post": map[string]any{
				"message_id": 201,
				"chat":       map[string]any{"id": dest.TelegramChatID, "type": "channel"},
				"text":       "v2.0 release is live!",
			},
		}).AssertOK()

	processed, err := actions.ProcessNext(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if processed {
		t.Fatal("anti-loop failed: relayed message 201 triggered a bounce task")
	}

	// 3. Cross-account relay_bot mode with text_and_link dispatches via relay Bot executor.
	relayBot := client.Create(factories.Account, func(b *models.Account) {
		b.OwnerUserID = owner.ID
		b.TelegramID = 888000222
		b.Username = "sender_relay_bot"
		b.PublicID = new("sender-relay")
		b.Enabled = true
		b.Status = models.AccountStatusOK
	})
	relayDest := client.Create(factories.AccountTarget, func(target *models.AccountTarget) {
		target.AccountID = relayBot.ID
		target.TelegramChatID = -100333000
		target.ChatType = models.ChatTypeChannel
		target.Title = "Cross Dest"
		target.Managed = true
		target.Role = models.RoleAdministrator
		target.SetPermissions(models.TargetPermissions{CanPostMessages: true})
	})

	personal := client.Create(factories.Account, func(p *models.Account) {
		p.OwnerUserID = owner.ID
		p.Kind = models.AccountKindPersonal
		p.TelegramID = 999000333
		p.Username = "reader_user"
		p.PublicID = nil
		p.Enabled = true
		p.WriteEnabled = false
		p.Status = models.AccountStatusConnected
	})
	personalSource := client.Create(factories.AccountTarget, func(target *models.AccountTarget) {
		target.AccountID = personal.ID
		target.TelegramChatID = -100444000
		target.ChatType = models.ChatTypeChannel
		target.Title = "Watched Feed"
		target.Username = "watched_feed"
		target.Managed = true
		target.Role = models.RoleMember
	})

	capCtx, err := capabilities.LoadContext(client.Context(), personal, &personalSource)
	if err != nil {
		t.Fatal(err)
	}
	relayPlugin, _ := plugins.Lookup(plugins.MessageRelayKey)
	if report := relayPlugin.Evaluate(capCtx); report.Level != plugins.SupportPartial {
		t.Fatalf("read-only personal with relay bot support = %q, want partial", report.Level)
	}
	cfgRaw := json.RawMessage(`{"routes":[{"name":"Cross Route","delivery_mode":"relay_bot","relay_bot_id":"` + strconv.FormatInt(relayBot.ID, 10) + `","dest_target_id":"` + strconv.FormatInt(relayDest.ID, 10) + `","media_strategy":"text_and_link","kinds":[],"include_keywords":[],"silent":false}]}`)
	if _, err := relayPlugin.Validate(capCtx, cfgRaw, nil); err != nil {
		t.Fatalf("cross-account relay_bot validation failed: %v", err)
	}
	planned, err := relayPlugin.Plan(client.Context(), plugins.Event{
		Kind:      plugins.EventChannelPost,
		AccountID: personal.ID,
		Target:    &personalSource,
		ChatID:    personalSource.TelegramChatID,
		ChatType:  models.ChatTypeChannel,
		MessageID: 99,
		Text:      "Breaking update",
		MediaKind: "photo",
	}, cfgRaw, capCtx)
	if err != nil {
		t.Fatal(err)
	}
	if len(planned) != 1 || planned[0].ExecutorAccountID != relayBot.ID || planned[0].ActionType != models.TaskActionSendText || !strings.Contains(planned[0].Payload.Text, "https://t.me/watched_feed/99") {
		t.Fatalf("planned cross-account relay = %+v", planned)
	}
}

func TestChatGuardWelcomeKeywordDeleteGateAndSchedules(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.TelegramID = fake.botID
		acc.PublicID = new("guard-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	group := client.Create(factories.AccountTarget, func(target *models.AccountTarget) {
		target.AccountID = acc.ID
		target.TelegramChatID = -100666111
		target.ChatType = models.ChatTypeSupergroup
		target.Title = "Community"
		target.Managed = true
		target.Role = models.RoleMember
		target.SetPermissions(models.TargetPermissions{CanSendMessages: true, CanDeleteMessages: false})
	})
	accountID := strconv.FormatInt(acc.ID, 10)
	guardURL := "/target_plugin?account=" + accountID + "&target=" + strconv.FormatInt(group.ID, 10) + "&plugin=chat_guard"

	// 1. Anti-tamper: trying to enable delete_trigger without WriteDelete is rejected.
	client.ActingAs(&owner).From(guardURL).PostJSON("/accounts/"+accountID+"/plugins", map[string]any{
		"plugin_key": plugins.ChatGuardKey,
		"target_id":  group.ID,
		"mode":       models.BindingModeOverride,
		"enabled":    true,
		"config": map[string]any{
			"welcome_enabled": true,
			"welcome_text":    "Welcome {name}!",
			"keyword_rules": []map[string]any{{
				"keywords":       []string{"spam"},
				"match_mode":     "contains",
				"reply_text":     "No spam please.",
				"delete_trigger": true,
				"silent":         false,
			}},
			"schedules": []map[string]any{},
		},
	}).AssertRedirect(guardURL).
		AssertFlash("notification.status", "danger")

	// 2. Promote bot to admin with CanDeleteMessages, save welcome + keyword + schedule.
	group.Role = models.RoleAdministrator
	group.SetPermissions(models.TargetPermissions{CanSendMessages: true, CanDeleteMessages: true})
	if err := model.Save(client.Context(), &group); err != nil {
		t.Fatal(err)
	}

	client.ActingAs(&owner).From(guardURL).PostJSON("/accounts/"+accountID+"/plugins", map[string]any{
		"plugin_key": plugins.ChatGuardKey,
		"target_id":  group.ID,
		"mode":       models.BindingModeOverride,
		"enabled":    true,
		"config": map[string]any{
			"welcome_enabled": true,
			"welcome_text":    "Welcome {name} to Community!",
			"keyword_rules": []map[string]any{{
				"keywords":       []string{"spam"},
				"match_mode":     "contains",
				"reply_text":     "No spam please.",
				"delete_trigger": true,
				"silent":         false,
			}},
			"schedules": []map[string]any{{
				"name":         "Reminder",
				"cron":         "*/15 * * * *",
				"timezone":     "UTC",
				"message_text": "Scheduled check-in!",
				"silent":       false,
			}},
		},
	}).AssertRedirect(guardURL).
		AssertFlash("notification.status", "success")

	// 3. Join event triggers welcome text.
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/guard-bot", map[string]any{
			"update_id": 6001,
			"message": map[string]any{
				"message_id": 10,
				"from":       map[string]any{"id": 5001, "first_name": "Alice"},
				"chat":       map[string]any{"id": group.TelegramChatID, "type": "supergroup", "title": "Community"},
				"new_chat_members": []map[string]any{
					{"id": 5002, "first_name": "Bob"},
				},
			},
		}).AssertOK()

	// 4. Keyword message triggers auto-reply AND delete_message.
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/guard-bot", map[string]any{
			"update_id": 6002,
			"message": map[string]any{
				"message_id": 11,
				"from":       map[string]any{"id": 5002, "first_name": "Bob"},
				"chat":       map[string]any{"id": group.TelegramChatID, "type": "supergroup", "title": "Community"},
				"text":       "Buy SPAM now",
			},
		}).AssertOK()

	for range 4 {
		if _, err := actions.ProcessNext(client.Context()); err != nil {
			t.Fatal(err)
		}
	}

	sent := fake.callsFor("sendMessage")
	if len(sent) != 2 {
		t.Fatalf("sendMessage calls = %d, want 2 (welcome + keyword reply)", len(sent))
	}
	if sent[0].Body["text"] != "Welcome Bob to Community!" {
		t.Fatalf("welcome text = %v", sent[0].Body["text"])
	}
	if sent[1].Body["text"] != "No spam please." {
		t.Fatalf("keyword reply = %v", sent[1].Body["text"])
	}
	deletes := fake.callsFor("deleteMessage")
	if len(deletes) != 1 || deletes[0].Body["message_id"] != float64(11) {
		t.Fatalf("deleteMessage calls = %+v, want message_id 11", deletes)
	}

	// 5. Schedule row exists, dispatches when due, and advances next_run_at.
	schedules, err := model.Query[models.PluginSchedule]().Get(client.Context())
	if err != nil || len(schedules) != 1 {
		t.Fatalf("plugin_schedules = %+v, err = %v", schedules, err)
	}
	initialNext := schedules[0].NextRunAt

	client.Travel(16 * time.Minute)
	dispatched, err := actions.DispatchDueSchedules(client.Context())
	if err != nil || dispatched != 1 {
		t.Fatalf("DispatchDueSchedules = (%d, %v), want (1, nil)", dispatched, err)
	}
	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}
	sent = fake.callsFor("sendMessage")
	if len(sent) != 3 || sent[2].Body["text"] != "Scheduled check-in!" {
		t.Fatalf("scheduled sendMessage = %+v, want Scheduled check-in!", sent)
	}

	updatedSched, err := model.Find[models.PluginSchedule](client.Context(), schedules[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !updatedSched.NextRunAt.After(initialNext) {
		t.Fatalf("next_run_at did not advance: before=%s after=%s", initialNext, updatedSched.NextRunAt)
	}
}

func TestTieredPacerSpacesGroupsLongerThanPrivateChats(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	group := client.Create(factories.AccountTarget, func(target *models.AccountTarget) {
		target.AccountID = acc.ID
		target.TelegramChatID = -100999000
		target.ChatType = models.ChatTypeSupergroup
		target.Title = "Paced Group"
		target.Managed = true
		target.Role = models.RoleAdministrator
	})
	// Enable file_reply on account so both private and group tasks are allowed to send.
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	for idx, item := range []struct {
		targetID *int64
		chatID   int64
		chatType string
	}{
		{nil, 4242, models.ChatTypePrivate},
		{nil, 4242, models.ChatTypePrivate},
		{new(group.ID), group.TelegramChatID, models.ChatTypeSupergroup},
		{new(group.ID), group.TelegramChatID, models.ChatTypeSupergroup},
	} {
		task := models.DeliveryTask{
			AccountID:         acc.ID,
			ExecutorAccountID: acc.ID,
			TargetID:          item.targetID,
			PluginKey:         plugins.FileReplyKey,
			DedupeKey:         "pacer-tier-" + strconv.Itoa(idx),
			DestChatID:        item.chatID,
			DestChatType:      item.chatType,
			ActionType:        models.TaskActionSendText,
			Status:            models.TaskPending,
		}
		task.SetPayload(models.TaskPayload{Text: "msg-" + strconv.Itoa(idx)})
		if err := model.Create(client.Context(), &task); err != nil {
			t.Fatal(err)
		}
	}

	pacer := actions.NewPacer(actions.DefaultPrivateCooldown)

	// First two calls deliver 1 private + 1 group immediately.
	for range 2 {
		processed, _, err := actions.ProcessNextWithPacer(client.Context(), pacer)
		if err != nil || !processed {
			t.Fatalf("initial delivery failed: processed=%t err=%v", processed, err)
		}
	}
	if got := len(fake.callsFor("sendMessage")); got != 2 {
		t.Fatalf("initial sendMessage calls = %d, want 2", got)
	}

	// After 1.5s, private (1s cooldown) is ready, while group (3s cooldown) must still wait.
	client.Travel(1500 * time.Millisecond)
	processed, _, err := actions.ProcessNextWithPacer(client.Context(), pacer)
	if err != nil || !processed {
		t.Fatalf("expected second private delivery after 1.5s, got (%t, %v)", processed, err)
	}
	processed, wait, err := actions.ProcessNextWithPacer(client.Context(), pacer)
	if err != nil || processed || wait <= 0 {
		t.Fatalf("expected group chat to still wait at 1.5s, got (processed:%t, wait:%v, err:%v)", processed, wait, err)
	}

	// After another 1.6s (total 3.1s), the second group message delivers.
	client.Travel(1600 * time.Millisecond)
	processed, _, err = actions.ProcessNextWithPacer(client.Context(), pacer)
	if err != nil || !processed {
		t.Fatalf("expected second group delivery after 3.1s, got (%t, %v)", processed, err)
	}
	if got := len(fake.callsFor("sendMessage")); got != 4 {
		t.Fatalf("total sendMessage calls = %d, want 4", got)
	}
}

func TestWebhooksSyncCommandUpgradesOutdatedBots(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	outdated := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.Username = "outdated_bot"
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
		acc.SetMeta(models.AccountMeta{WebhookUpdatesVersion: 1})
	})
	current := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.Username = "current_bot"
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
		acc.SetMeta(models.AccountMeta{WebhookUpdatesVersion: telegram.CurrentWebhookUpdatesVersion})
	})

	client.Command("telegram:webhooks:sync").AssertSuccessful()

	if got := len(fake.callsFor("setWebhook")); got != 1 {
		t.Fatalf("setWebhook calls = %d, want 1 (only outdated bot)", got)
	}
	updated, err := model.Find[models.Account](client.Context(), outdated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Meta().WebhookUpdatesVersion != telegram.CurrentWebhookUpdatesVersion {
		t.Fatalf("outdated bot version = %d, want %d", updated.Meta().WebhookUpdatesVersion, telegram.CurrentWebhookUpdatesVersion)
	}
	stillCurrent, err := model.Find[models.Account](client.Context(), current.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stillCurrent.Meta().WebhookUpdatesVersion != telegram.CurrentWebhookUpdatesVersion {
		t.Fatalf("current bot version changed unexpectedly: %d", stillCurrent.Meta().WebhookUpdatesVersion)
	}
}
