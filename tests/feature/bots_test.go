package feature_test

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/database/factories"
	"app/models"
	"app/plugins"
	"app/telegram"
	"app/tests"
)

func TestUserRegistersBotWithEncryptedToken(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	user := client.Create(factories.User)
	response := client.ActingAs(&user).Post("/accounts/bots", url.Values{
		"token": {"123456:secret-token"},
	})

	if got := len(fake.callsFor("getMe")); got != 1 {
		t.Fatalf("getMe calls = %d, want 1", got)
	}
	webhooks := fake.callsFor("setWebhook")
	if len(webhooks) != 1 {
		t.Fatalf("setWebhook calls = %d, want 1", len(webhooks))
	}
	if hookURL, _ := webhooks[0].Body["url"].(string); !strings.Contains(hookURL, "/api/hooks/telegram/") {
		t.Fatalf("webhook url = %q, want Telegram hooks path", hookURL)
	}
	if secret, _ := webhooks[0].Body["secret_token"].(string); secret == "" || secret == "123456:secret-token" {
		t.Fatalf("webhook secret_token missing or reuses the bot token")
	}
	rawAllowed, _ := webhooks[0].Body["allowed_updates"].([]any)
	allowed := make([]string, 0, len(rawAllowed))
	for _, item := range rawAllowed {
		if s, ok := item.(string); ok {
			allowed = append(allowed, s)
		}
	}
	for _, want := range []string{"message", "channel_post", "my_chat_member", "chat_member"} {
		if !slices.Contains(allowed, want) {
			t.Fatalf("allowed_updates = %v, missing %q", allowed, want)
		}
	}

	accounts, err := model.Query[models.Account]().Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 {
		t.Fatalf("accounts = %d, want 1", len(accounts))
	}
	acc := accounts[0]
	response.AssertRedirect("/account_overview?account=" + strconv.FormatInt(acc.ID, 10))

	if acc.OwnerUserID != user.ID {
		t.Fatalf("owner = %d, want %d", acc.OwnerUserID, user.ID)
	}
	if acc.TelegramID != fake.botID || acc.Username != "my_test_bot" {
		t.Fatalf("identity = %d/@%s, want %d/@my_test_bot", acc.TelegramID, acc.Username, fake.botID)
	}
	if acc.TokenValue() != "123456:secret-token" {
		t.Fatalf("decrypted token = %q, want the submitted token", acc.TokenValue())
	}
	if acc.Status != models.AccountStatusOK {
		t.Fatalf("status = %q, want ok", acc.Status)
	}
	if acc.Meta().WebhookUpdatesVersion != telegram.CurrentWebhookUpdatesVersion {
		t.Fatalf("webhook_updates_version = %d, want %d", acc.Meta().WebhookUpdatesVersion, telegram.CurrentWebhookUpdatesVersion)
	}

	client.AssertDatabaseMissing("accounts", db.Values{"token_encrypted": "123456:secret-token"})
	client.AssertDatabaseHas("plugin_bindings", db.Values{
		"account_id": acc.ID,
		"target_key": 0,
		"plugin_key": plugins.FileReplyKey,
		"enabled":    false,
	})
}

func TestAccountsAreIsolatedBetweenUsers(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	client.ActingAs(&owner).Post("/accounts/bots", url.Values{
		"token": {"123456:secret-token"},
	})

	accounts, err := model.Query[models.Account]().Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 {
		t.Fatalf("accounts = %d, want 1 registered bot", len(accounts))
	}
	accountID := strconv.FormatInt(accounts[0].ID, 10)

	stranger := client.Create(factories.User)
	client.ActingAs(&stranger).Post("/accounts/"+accountID+"/members", url.Values{
		"telegram_user_id": {"4242"},
	}).AssertNotFound()
	client.ActingAs(&stranger).Post("/accounts/"+accountID+"/enabled", url.Values{
		"enabled": {"true"},
	}).AssertNotFound()
	client.ActingAs(&stranger).Get("/accounts").AssertOK().
		AssertInertia("Panel/Accounts").
		AssertPropMissing("accounts.0.username")
	client.ActingAs(&stranger).Get("/account_overview?account=" + accountID).AssertNotFound()

	client.AssertDatabaseMissing("account_members", db.Values{"account_id": accounts[0].ID})
}

func TestOwnerConfiguresMembersAndPlugins(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	client.ActingAs(&owner).Post("/accounts/bots", url.Values{
		"token": {"123456:secret-token"},
	})

	accounts, err := model.Query[models.Account]().Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 {
		t.Fatalf("accounts = %d, want 1 registered bot", len(accounts))
	}
	acc := accounts[0]
	accountID := strconv.FormatInt(acc.ID, 10)
	overviewURL := "/account_overview?account=" + accountID
	membersURL := "/account_members?account=" + accountID
	pluginURL := "/plugin_file_reply?account=" + accountID

	client.ActingAs(&owner).From(overviewURL).Post("/accounts/"+accountID+"/enabled", url.Values{
		"enabled": {"true"},
	}).AssertRedirect(overviewURL)

	client.ActingAs(&owner).From(membersURL).Post("/accounts/"+accountID+"/members", url.Values{
		"telegram_user_id": {"4242"},
	}).AssertRedirect(membersURL)
	client.ActingAs(&owner).From(membersURL).Post("/accounts/"+accountID+"/members", url.Values{
		"telegram_user_id": {"4242"},
	}).AssertRedirect(membersURL)

	members, err := model.Query[models.AccountMember]().WhereEq("account_id", acc.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 1 || members[0].TelegramUserID != 4242 {
		t.Fatalf("members = %+v, want exactly telegram user 4242", members)
	}

	client.ActingAs(&owner).From(pluginURL).PostJSON("/accounts/"+accountID+"/plugins", map[string]any{
		"plugin_key": plugins.FileReplyKey,
		"mode":       models.BindingModeOverride,
		"enabled":    true,
		"config": map[string]any{
			"kinds":         []string{"document", "photo"},
			"silent":        false,
			"group_trigger": "authorized_members",
		},
	}).AssertRedirect(pluginURL).
		AssertFlash("notification.status", "success").
		AssertFlash("notification.title", "Plugin settings saved").
		AssertProp("plugin.enabled", true)

	bindings, err := model.Query[models.PluginBinding]().
		WhereEq("account_id", acc.ID).
		WhereEq("target_key", 0).
		WhereEq("plugin_key", plugins.FileReplyKey).
		Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(bindings) != 1 || !bindings[0].Enabled {
		t.Fatalf("bindings = %+v, want one enabled file_reply row", bindings)
	}
	if !strings.Contains(bindings[0].ConfigJSON, `"document"`) || strings.Contains(bindings[0].ConfigJSON, "exe") {
		t.Fatalf("config = %s, want document kind only from the submitted set", bindings[0].ConfigJSON)
	}

	client.ActingAs(&owner).From(pluginURL).PostJSON("/accounts/"+accountID+"/plugins", map[string]any{
		"plugin_key": plugins.FileReplyKey,
		"mode":       models.BindingModeOverride,
		"enabled":    true,
		"config": map[string]any{
			"kinds":         []string{"exe"},
			"silent":        false,
			"group_trigger": "authorized_members",
		},
	}).AssertRedirect(pluginURL).
		AssertFlash("notification.status", "danger").
		AssertProp("plugin.enabled", true)

	bindings, err = model.Query[models.PluginBinding]().
		WhereEq("account_id", acc.ID).
		WhereEq("target_key", 0).
		WhereEq("plugin_key", plugins.FileReplyKey).
		Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(bindings[0].ConfigJSON, "exe") {
		t.Fatalf("invalid config was stored: %s", bindings[0].ConfigJSON)
	}
}

func TestWebhookFailureFlashesWarningOnRegisterDisableAndTokenUpdate(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)
	fake.failSetWebhook = true

	owner := client.Create(factories.User)
	response := client.ActingAs(&owner).Post("/accounts/bots", url.Values{
		"token": {"123456:initial-token"},
	})

	accounts, err := model.Query[models.Account]().Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 {
		t.Fatalf("accounts = %d, want 1", len(accounts))
	}
	acc := accounts[0]
	accountID := strconv.FormatInt(acc.ID, 10)
	overviewURL := "/account_overview?account=" + accountID
	settingsURL := "/account_settings?account=" + accountID

	response.AssertRedirect(overviewURL).
		AssertFlash("notification.status", "warning").
		AssertFlash("notification.title", "Bot registered, but webhook failed")
	if acc.Status != models.AccountStatusFailed {
		t.Fatalf("status = %q, want failed", acc.Status)
	}

	fake.failSetWebhook = false
	client.ActingAs(&owner).From(overviewURL).Post("/accounts/"+accountID+"/enabled", url.Values{
		"enabled": {"true"},
	}).AssertRedirect(overviewURL).
		AssertFlash("notification.status", "success")

	fake.failSetWebhook = true
	client.ActingAs(&owner).From(settingsURL).Post("/accounts/"+accountID+"/token", url.Values{
		"token": {"123456:rotated-token"},
	}).AssertRedirect(settingsURL).
		AssertFlash("notification.status", "warning").
		AssertFlash("notification.title", "Token updated, but webhook failed")

	updated, err := model.Find[models.Account](client.Context(), acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.TokenValue() != "123456:rotated-token" {
		t.Fatalf("rotated token = %q, want 123456:rotated-token", updated.TokenValue())
	}

	fake.failDeleteWebhook = true
	client.ActingAs(&owner).From(overviewURL).Post("/accounts/"+accountID+"/enabled", url.Values{
		"enabled": {"false"},
	}).AssertRedirect(overviewURL).
		AssertFlash("notification.status", "warning").
		AssertFlash("notification.title", "Account disabled, but webhook removal failed")

	disabled, err := model.Find[models.Account](client.Context(), acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if disabled.Enabled || disabled.Status != models.AccountStatusFailed {
		t.Fatalf("disabled account = enabled:%t status:%q, want enabled:false status:failed", disabled.Enabled, disabled.Status)
	}
}

func TestAccountsListBatchesMemberAndTargetCountsAccurately(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User)

	first := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.Username = "first_bot"
	})
	client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.Username = "second_bot"
	})
	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = first.ID
		member.TelegramUserID = 1001
	})
	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = first.ID
		member.TelegramUserID = 1002
	})
	client.Create(factories.AccountTarget, func(target *models.AccountTarget) {
		target.AccountID = first.ID
		target.TelegramChatID = -100999
		target.Managed = true
	})

	client.ActingAs(&owner).Get("/accounts").AssertOK().
		AssertInertia("Panel/Accounts").
		AssertProp("accounts.0.username", "first_bot").
		AssertProp("accounts.0.member_count", 2).
		AssertProp("accounts.0.target_count", 1).
		AssertProp("accounts.0.managed_count", 1).
		AssertProp("accounts.1.username", "second_bot").
		AssertProp("accounts.1.member_count", 0)
}

func TestOwnerCanDeleteAccountAndCascadesData(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	stranger := client.Create(factories.User)

	client.ActingAs(&owner).Post("/accounts/bots", url.Values{
		"token": {"123456:delete-me"},
	})
	accounts, err := model.Query[models.Account]().Get(client.Context())
	if err != nil || len(accounts) != 1 {
		t.Fatalf("accounts = %d, err = %v", len(accounts), err)
	}
	acc := accounts[0]
	accountID := strconv.FormatInt(acc.ID, 10)

	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = acc.ID
		member.TelegramUserID = 4242
	})
	pending := models.DeliveryTask{
		AccountID:         acc.ID,
		ExecutorAccountID: acc.ID,
		PluginKey:         plugins.FileReplyKey,
		DedupeKey:         "delete-test-task",
		DestChatID:        4242,
		DestChatType:      models.ChatTypePrivate,
		ActionType:        models.TaskActionSendAttachment,
		Status:            models.TaskPending,
	}
	pending.SetPayload(models.TaskPayload{MediaKind: "document", FileID: "FILE_DEL"})
	if err := model.Create(client.Context(), &pending); err != nil {
		t.Fatal(err)
	}

	client.ActingAs(&stranger).Post("/accounts/"+accountID+"/delete", url.Values{}).AssertNotFound()

	client.ActingAs(&owner).Post("/accounts/"+accountID+"/delete", url.Values{}).
		AssertRedirect("/accounts").
		AssertFlash("notification.status", "success").
		AssertFlash("notification.title", "Account deleted")

	if got := len(fake.callsFor("deleteWebhook")); got != 1 {
		t.Fatalf("deleteWebhook calls = %d, want 1", got)
	}
	client.AssertDatabaseMissing("accounts", db.Values{"id": acc.ID})
	client.AssertDatabaseMissing("account_members", db.Values{"account_id": acc.ID})
	client.AssertDatabaseMissing("plugin_bindings", db.Values{"account_id": acc.ID})
	client.AssertDatabaseMissing("delivery_tasks", db.Values{"account_id": acc.ID})

	// Re-registering the same Telegram bot works after deletion, and a
	// deleteWebhook failure still removes the account locally with a warning toast.
	client.ActingAs(&owner).Post("/bots", url.Values{
		"token": {"123456:re-registered"},
	})
	accounts, err = model.Query[models.Account]().Get(client.Context())
	if err != nil || len(accounts) != 1 {
		t.Fatalf("re-registered accounts = %d, err = %v", len(accounts), err)
	}
	secondID := strconv.FormatInt(accounts[0].ID, 10)

	fake.failDeleteWebhook = true
	client.ActingAs(&owner).Post("/accounts/"+secondID+"/delete", url.Values{}).
		AssertRedirect("/accounts").
		AssertFlash("notification.status", "warning").
		AssertFlash("notification.title", "Account deleted, but webhook removal failed")
	client.AssertDatabaseMissing("accounts", db.Values{"id": accounts[0].ID})
}

func TestUnknownPluginKeyIsRejectedSafely(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
	})
	accountID := strconv.FormatInt(acc.ID, 10)

	client.ActingAs(&owner).PostJSON("/accounts/"+accountID+"/plugins", map[string]any{
		"plugin_key": "nonexistent",
		"enabled":    true,
	}).AssertRedirect("/account_overview?account="+accountID).
		AssertFlash("notification.status", "danger").
		AssertFlash("notification.title", "Plugin not found")
}

func TestLegacyBotRoutesRedirectToAccountRoutes(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
	})
	id := strconv.FormatInt(acc.ID, 10)

	client.ActingAs(&owner).Get("/bots").AssertRedirect("/accounts")
	client.ActingAs(&owner).Get("/bot_overview?bot=" + id).AssertRedirect("/account_overview?account=" + id)
	client.ActingAs(&owner).Get("/bot_members?bot=" + id).AssertRedirect("/account_members?account=" + id)
	client.ActingAs(&owner).Get("/bot_settings?bot=" + id).AssertRedirect("/account_settings?account=" + id)
	client.ActingAs(&owner).Get("/module_file_reply?bot=" + id).AssertRedirect("/plugin_file_reply?account=" + id)
}
