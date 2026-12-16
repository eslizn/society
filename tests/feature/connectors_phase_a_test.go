package feature_test

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/actions"
	"app/capabilities"
	"app/connectors"
	"app/database/factories"
	"app/database/migrations"
	"app/i18n"
	"app/models"
	"app/plugins"
	"app/tests"
)

func TestMultiPlatformMigrationBackfillIsIdempotent(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(a *models.Account) {
		a.OwnerUserID = owner.ID
		a.Platform = ""
		a.Kind = models.AccountKindPersonal
		a.AccountType = ""
		a.AuthType = ""
		a.ExternalID = ""
		a.TelegramID = 555666777
		a.PublicID = nil
	})
	target := client.Create(factories.AccountTarget, func(tg *models.AccountTarget) {
		tg.AccountID = acc.ID
		tg.Platform = ""
		tg.ExternalID = ""
		tg.TargetKind = ""
		tg.TelegramChatID = -100999888777
		tg.ChatType = models.ChatTypeChannel
	})
	task := models.DeliveryTask{
		AccountID:         acc.ID,
		ExecutorAccountID: acc.ID,
		TargetID:          &target.ID,
		PluginKey:         plugins.MessageRelayKey,
		DedupeKey:         "backfill-test-1",
		DestChatID:        target.TelegramChatID,
		DestChatType:      models.ChatTypeChannel,
		ActionType:        models.TaskActionSendText,
		PayloadJSON:       `{"text":"hi"}`,
		Status:            models.TaskPending,
	}
	if err := model.Create(ctx, &task); err != nil {
		t.Fatal(err)
	}

	// Simulate pre-Phase-A empty generalized columns via raw SQL.
	if _, err := db.Exec(ctx, `UPDATE accounts SET platform = '', account_type = '', auth_type = '', external_id = '' WHERE id = ?`, acc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE account_targets SET platform = '', external_id = '', target_kind = '' WHERE id = ?`, target.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE delivery_tasks SET platform = '', executor_kind = '', dest_external_id = '', dest_kind = '' WHERE id = ?`, task.ID); err != nil {
		t.Fatal(err)
	}

	if err := migrations.BackfillMultiPlatformColumns(ctx); err != nil {
		t.Fatal(err)
	}
	if err := migrations.BackfillMultiPlatformColumns(ctx); err != nil {
		t.Fatal(err)
	}

	reloadedAcc, err := model.Find[models.Account](ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedAcc.Platform != models.PlatformTelegram || reloadedAcc.AccountType != models.AccountKindPersonal ||
		reloadedAcc.AuthType != models.AuthTypeQRSession || reloadedAcc.ExternalID != "555666777" {
		t.Fatalf("unexpected backfilled account: %+v", reloadedAcc)
	}

	reloadedTarget, err := model.Find[models.AccountTarget](ctx, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedTarget.Platform != models.PlatformTelegram || reloadedTarget.ExternalID != "-100999888777" ||
		reloadedTarget.TargetKind != models.TargetKindChatChannel {
		t.Fatalf("unexpected backfilled target: %+v", reloadedTarget)
	}

	reloadedTask, err := model.Find[models.DeliveryTask](ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedTask.Platform != models.PlatformTelegram || reloadedTask.ExecutorKind != models.ExecutorKindNative ||
		reloadedTask.DestExternalID != "-100999888777" || reloadedTask.DestKind != models.TargetKindChatChannel {
		t.Fatalf("unexpected backfilled task: %+v", reloadedTask)
	}
}

func TestDynamicSidebarHidesUnsupportedPluginsAndKeepsDegradedBindingsVisible(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()

	owner := client.Create(factories.User)
	// Create an enabled Bot so Personal read-only has partial Message relay support.
	client.Create(factories.Account, func(b *models.Account) {
		b.OwnerUserID = owner.ID
		b.Username = "helper_bot"
		b.Enabled = true
		b.WriteEnabled = true
		b.Status = models.AccountStatusOK
	})
	personal := client.Create(factories.Account, func(p *models.Account) {
		p.OwnerUserID = owner.ID
		p.Kind = models.AccountKindPersonal
		p.Username = "personal_guard"
		p.PublicID = nil
		p.Enabled = true
		p.WriteEnabled = false
		p.Status = models.AccountStatusConnected
	})
	personalID := strconv.FormatInt(personal.ID, 10)

	// Read-only Personal: only Message relay is supported (partial), File reply & Chat guard are hidden.
	client.ActingAs(&owner).Get("/account_overview?account="+personalID).
		AssertOK().
		AssertProp("panel.navigation.1.items.0.key", "account_overview").
		AssertProp("panel.navigation.1.items.1.key", "account_targets").
		AssertProp("panel.navigation.1.items.2.key", "plugin_message_relay").
		AssertProp("panel.navigation.1.items.3.key", "account_settings").
		AssertPropMissing("panel.navigation.1.items.4")

	// Unlock active write: all 5 supported plugins appear dynamically before Settings.
	if _, err := model.Query[models.Account]().WhereEq("id", personal.ID).Update(ctx, db.Values{"write_enabled": true}); err != nil {
		t.Fatal(err)
	}
	client.ActingAs(&owner).Get("/account_overview?account="+personalID).
		AssertOK().
		AssertProp("panel.navigation.1.items.2.key", "plugin_file_reply").
		AssertProp("panel.navigation.1.items.3.key", "plugin_message_relay").
		AssertProp("panel.navigation.1.items.4.key", "plugin_chat_guard").
		AssertProp("panel.navigation.1.items.5.key", "plugin_cross_publisher").
		AssertProp("panel.navigation.1.items.6.key", "plugin_comment_dm_responder").
		AssertProp("panel.navigation.1.items.7.key", "account_settings")

	// Enable file_reply while active write is on, then lock back to read-only:
	// the now-degraded plugin stays visible in sidebar with a "Degraded" badge so the operator can inspect/disable it.
	binding := models.PluginBinding{
		AccountID:     personal.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		Enabled:       true,
		SchemaVersion: 2,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(ctx, &binding); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Query[models.Account]().WhereEq("id", personal.ID).Update(ctx, db.Values{"write_enabled": false}); err != nil {
		t.Fatal(err)
	}

	client.ActingAs(&owner).Get("/account_overview?account="+personalID).
		AssertOK().
		AssertProp("panel.navigation.1.items.2.key", "plugin_file_reply").
		AssertProp("panel.navigation.1.items.2.badge", "Degraded").
		AssertProp("panel.navigation.1.items.3.key", "plugin_message_relay").
		AssertProp("panel.navigation.1.items.4.key", "account_settings")
}

func TestPluginsCatalogMatrixPageDisplaysAllPluginsAccountsAndPlatforms(t *testing.T) {
	client := tests.New(t)
	client.Get("/plugins").AssertRedirect("/login")

	owner := client.Create(factories.User)
	bot := client.Create(factories.Account, func(a *models.Account) {
		a.OwnerUserID = owner.ID
		a.Username = "matrix_bot"
		a.Enabled = true
		a.WriteEnabled = true
	})
	client.Create(factories.Account, func(p *models.Account) {
		p.OwnerUserID = owner.ID
		p.Kind = models.AccountKindPersonal
		p.Username = "matrix_personal"
		p.PublicID = nil
		p.Enabled = true
		p.WriteEnabled = false
		p.Status = models.AccountStatusConnected
	})

	client.ActingAs(&owner).Get("/plugins").
		AssertOK().
		AssertInertia("Panel/Plugins").
		AssertProp("accounts.0.id", bot.ID).
		AssertProp("accounts.0.platform", models.PlatformTelegram).
		AssertProp("accounts.0.platform_label", "Telegram").
		AssertProp("plugins.0.key", plugins.FileReplyKey).
		AssertProp("plugins.0.category", string(plugins.CategoryIM)).
		AssertProp("plugins.0.evaluations.0.support.level", string(plugins.SupportFull)).
		AssertProp("plugins.0.evaluations.1.support.level", string(plugins.SupportUnsupported)).
		AssertProp("plugins.1.key", plugins.MessageRelayKey).
		AssertProp("plugins.1.evaluations.1.support.level", string(plugins.SupportPartial)).
		AssertProp("platforms.0.key", models.PlatformTelegram).
		AssertProp("platforms.0.integrated", true).
		AssertProp("platforms.1.key", models.PlatformWeChatOA).
		AssertProp("platforms.1.integrated", true)

	// Chinese locale localizes catalog page title, nav, plugins, and platform descriptions.
	zhUser := client.Create(factories.User, func(u *models.User) {
		u.Locale = string(i18n.LocaleZhCN)
	})
	client.ActingAs(&zhUser).Get("/plugins").
		AssertOK().
		AssertSee(`<html lang="zh-CN"`).
		AssertInertia("Panel/Plugins").
		AssertProp("panel.navigation.0.items.2.label", "内容中心").
		AssertProp("panel.navigation.0.items.3.label", "数据洞察").
		AssertProp("panel.navigation.0.items.4.label", "插件中心").
		AssertProp("plugins.0.label", "文件原样回复").
		AssertProp("platforms.1.label", "微信公众号")
}

func TestUnifiedPlatformWebhookRouteDispatchesTelegramAndRejectsUnknown(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(a *models.Account) {
		a.OwnerUserID = owner.ID
		a.Enabled = true
		a.WriteEnabled = true
	})
	client.Create(factories.AccountMember, func(m *models.AccountMember) {
		m.AccountID = acc.ID
		m.TelegramUserID = 8080
	})
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		Enabled:       true,
		SchemaVersion: 2,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	// Unknown platform returns 404.
	client.PostBody("/api/hooks/unknown_platform/abc", "application/json", []byte(`{}`)).AssertNotFound()

	// Unified /api/hooks/telegram/{account} dispatches identically to legacy route and sets generalized task columns.
	updateJSON, _ := json.Marshal(map[string]any{
		"update_id": 91001,
		"message": map[string]any{
			"message_id": 12,
			"from":       map[string]any{"id": 8080, "first_name": "Ada"},
			"chat":       map[string]any{"id": 8080, "type": "private"},
			"document":   map[string]any{"file_id": "DOC_UNIFIED_HOOK"},
		},
	})
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", acc.WebhookSecretValue()).
		PostBody("/api/hooks/telegram/"+acc.PublicIDValue(), "application/json", updateJSON).
		AssertOK()

	tasks, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected 1 enqueued task, got %d", len(tasks))
	}
	if tasks[0].Platform != models.PlatformTelegram || tasks[0].ExecutorKind != models.ExecutorKindNative ||
		tasks[0].DestExternalID != "8080" || tasks[0].DestKind != models.TargetKindChatPrivate {
		t.Fatalf("unexpected generalized task metadata: %+v", tasks[0])
	}
}

type fakeSocialConnector struct {
	nextErr error
}

func (f *fakeSocialConnector) Meta() connectors.PlatformMeta {
	return connectors.PlatformMeta{
		Key:        "fake_social_test",
		Label:      "Fake Social",
		Tier:       connectors.TierOfficialAPI,
		Category:   "social",
		Integrated: true,
	}
}

func (f *fakeSocialConnector) ResolveCapabilities(in capabilities.ResolveInput) capabilities.Resolution {
	return capabilities.Resolution{
		Caps: capabilities.Set{
			capabilities.RuntimeOfficialAPI: true,
			capabilities.WriteMessage:       true,
			capabilities.PublishText:        true,
		},
	}
}

func (f *fakeSocialConnector) Execute(ctx context.Context, req connectors.ExecRequest) (connectors.ExecResult, error) {
	if f.nextErr != nil {
		return connectors.ExecResult{Contacted: true}, f.nextErr
	}
	return connectors.ExecResult{Contacted: true, ResultCode: "social_published"}, nil
}

func TestDeliveryEngineHandlesCustomConnectorErrorsAndRiskCooldown(t *testing.T) {
	driver := &fakeSocialConnector{}
	connectors.Register(driver)

	client := tests.New(t)
	ctx := client.Context()

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(a *models.Account) {
		a.OwnerUserID = owner.ID
		a.Platform = "fake_social_test"
		a.Kind = models.AccountTypeBusiness
		a.AccountType = models.AccountTypeBusiness
		a.AuthType = models.AuthTypeOAuth2
		a.ExternalID = "biz-42"
		a.Username = "acme_brand"
		a.PublicID = nil
		a.Enabled = true
		a.WriteEnabled = true
		a.Status = models.AccountStatusOK
	})
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		Enabled:       true,
		SchemaVersion: 2,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(ctx, &binding); err != nil {
		t.Fatal(err)
	}

	enqueue := func(dedupe string) models.DeliveryTask {
		t.Helper()
		task := models.DeliveryTask{
			Platform:          "fake_social_test",
			ExecutorKind:      models.ExecutorKindNative,
			AccountID:         acc.ID,
			ExecutorAccountID: acc.ID,
			PluginKey:         plugins.FileReplyKey,
			DedupeKey:         dedupe,
			DestExternalID:    "feed",
			DestKind:          models.TargetKindSocialFeed,
			ActionType:        models.TaskActionPublishPost,
			PayloadJSON:       `{"text":"Hello social"}`,
			Status:            models.TaskPending,
		}
		if err := model.Create(ctx, &task); err != nil {
			t.Fatal(err)
		}
		return task
	}

	// 1. Happy path dispatches via registered custom platform connector.
	t1 := enqueue("social-1")
	processed, err := actions.ProcessNext(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessNext = (%v, %v), want (true, nil)", processed, err)
	}
	got1, _ := model.Find[models.DeliveryTask](ctx, t1.ID)
	if got1.Status != models.TaskDone || got1.ResultCode == nil || *got1.ResultCode != "social_published" {
		t.Fatalf("task 1 = %+v, want done/social_published", got1)
	}

	// 2. RiskChallengeError puts account into cooldown and subsequent pending tasks wait until cooldown expires.
	driver.nextErr = &connectors.RiskChallengeError{Cooldown: 10 * time.Minute, Code: "captcha_required"}
	t2 := enqueue("social-2")
	t3 := enqueue("social-3")

	processed, err = actions.ProcessNext(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessNext(risk) = (%v, %v)", processed, err)
	}
	got2, _ := model.Find[models.DeliveryTask](ctx, t2.ID)
	if got2.Status != models.TaskFailed || got2.ResultCode == nil || *got2.ResultCode != "captcha_required" {
		t.Fatalf("task 2 = %+v, want failed/captcha_required", got2)
	}
	cooledAcc, _ := model.Find[models.Account](ctx, acc.ID)
	if cooledAcc.Status != models.AccountStatusCooldown || cooledAcc.RiskCooldownUntil == nil {
		t.Fatalf("expected account cooldown status, got %+v", cooledAcc)
	}

	// While cooling down, t3 is NOT picked up by ProcessNext.
	driver.nextErr = nil
	processed, err = actions.ProcessNext(ctx)
	if err != nil || processed {
		t.Fatalf("expected ProcessNext to skip cooling-down account, got (%v, %v)", processed, err)
	}
	got3, _ := model.Find[models.DeliveryTask](ctx, t3.ID)
	if got3.Status != models.TaskPending {
		t.Fatalf("expected task 3 to remain pending during cooldown, got %s", got3.Status)
	}

	// 3. After cooldown expires, AuthExpiredError marks account auth_required.
	client.Travel(11 * time.Minute)
	driver.nextErr = &connectors.AuthExpiredError{Code: "token_revoked"}
	processed, err = actions.ProcessNext(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessNext(after cooldown) = (%v, %v)", processed, err)
	}
	authAcc, _ := model.Find[models.Account](ctx, acc.ID)
	if authAcc.Status != models.AccountStatusAuthRequired {
		t.Fatalf("expected account auth_required, got %s", authAcc.Status)
	}
}
