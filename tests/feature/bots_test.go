package feature_test

import (
	"net/url"
	"strconv"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/database/factories"
	"app/models"
	"app/tests"
)

func TestUserRegistersBotWithEncryptedToken(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	user := client.Create(factories.User)
	response := client.ActingAs(&user).Post("/bots", url.Values{
		"token": {"123456:secret-token"},
	})

	if got := len(fake.callsFor("getMe")); got != 1 {
		t.Fatalf("getMe calls = %d, want 1", got)
	}
	webhooks := fake.callsFor("setWebhook")
	if len(webhooks) != 1 {
		t.Fatalf("setWebhook calls = %d, want 1", len(webhooks))
	}
	if url, _ := webhooks[0].Body["url"].(string); !strings.Contains(url, "/api/hooks/telegram/") {
		t.Fatalf("webhook url = %q, want Telegram hooks path", url)
	}
	if secret, _ := webhooks[0].Body["secret_token"].(string); secret == "" || secret == "123456:secret-token" {
		t.Fatalf("webhook secret_token missing or reuses the bot token")
	}

	bots, err := model.Query[models.Bot]().Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 1 {
		t.Fatalf("bots = %d, want 1", len(bots))
	}
	bot := bots[0]
	response.AssertRedirect("/bot_overview?bot=" + strconv.FormatInt(bot.ID, 10))

	if bot.OwnerUserID != user.ID {
		t.Fatalf("owner = %d, want %d", bot.OwnerUserID, user.ID)
	}
	if bot.TelegramBotID != fake.botID || bot.Username != "my_test_bot" {
		t.Fatalf("identity = %d/@%s, want %d/@my_test_bot", bot.TelegramBotID, bot.Username, fake.botID)
	}
	if bot.TokenValue() != "123456:secret-token" {
		t.Fatalf("decrypted token = %q, want the submitted token", bot.TokenValue())
	}
	if bot.WebhookStatus != models.WebhookOK {
		t.Fatalf("webhook status = %q, want ok", bot.WebhookStatus)
	}

	client.AssertDatabaseMissing("bots", db.Values{"token_encrypted": "123456:secret-token"})
	client.AssertDatabaseHas("bot_modules", db.Values{
		"bot_id":     bot.ID,
		"module_key": "file_reply",
		"enabled":    false,
	})
}

func TestBotsAreIsolatedBetweenUsers(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	client.ActingAs(&owner).Post("/bots", url.Values{
		"token": {"123456:secret-token"},
	})

	bots, err := model.Query[models.Bot]().Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 1 {
		t.Fatalf("bots = %d, want 1 registered bot", len(bots))
	}
	botID := strconv.FormatInt(bots[0].ID, 10)

	stranger := client.Create(factories.User)
	client.ActingAs(&stranger).Post("/bots/"+botID+"/members", url.Values{
		"telegram_user_id": {"4242"},
	}).AssertNotFound()
	client.ActingAs(&stranger).Post("/bots/"+botID+"/enabled", url.Values{
		"enabled": {"true"},
	}).AssertNotFound()
	client.ActingAs(&stranger).Get("/bots").AssertOK().
		AssertInertia("Panel/Bots").
		AssertPropMissing("bots.0.username")
	client.ActingAs(&stranger).Get("/bot_overview?bot=" + botID).AssertNotFound()

	client.AssertDatabaseMissing("bot_members", db.Values{"bot_id": bots[0].ID})
}

func TestOwnerConfiguresMembersAndModules(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	client.ActingAs(&owner).Post("/bots", url.Values{
		"token": {"123456:secret-token"},
	})

	bots, err := model.Query[models.Bot]().Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 1 {
		t.Fatalf("bots = %d, want 1 registered bot", len(bots))
	}
	bot := bots[0]
	botID := strconv.FormatInt(bot.ID, 10)
	overviewURL := "/bot_overview?bot=" + botID
	membersURL := "/bot_members?bot=" + botID
	moduleURL := "/module_file_reply?bot=" + botID

	client.ActingAs(&owner).From(overviewURL).Post("/bots/"+botID+"/enabled", url.Values{
		"enabled": {"true"},
	}).AssertRedirect(overviewURL)

	client.ActingAs(&owner).From(membersURL).Post("/bots/"+botID+"/members", url.Values{
		"telegram_user_id": {"4242"},
	}).AssertRedirect(membersURL)
	client.ActingAs(&owner).From(membersURL).Post("/bots/"+botID+"/members", url.Values{
		"telegram_user_id": {"4242"},
	}).AssertRedirect(membersURL)

	members, err := model.Query[models.BotMember]().WhereEq("bot_id", bot.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 1 || members[0].TelegramUserID != 4242 {
		t.Fatalf("members = %+v, want exactly telegram user 4242", members)
	}

	client.ActingAs(&owner).From(moduleURL).Post("/bots/"+botID+"/modules", url.Values{
		"module_key": {"file_reply"},
		"enabled":    {"true"},
		"kinds[]":    {"document", "photo"},
		"silent":     {"false"},
	}).AssertRedirect(moduleURL).
		AssertFlash("notification.status", "success").
		AssertFlash("notification.title", "Module settings saved").
		AssertProp("module.enabled", true)

	modules, err := model.Query[models.BotModule]().WhereEq("bot_id", bot.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(modules) != 1 || !modules[0].Enabled {
		t.Fatalf("modules = %+v, want one enabled file_reply row", modules)
	}
	if !strings.Contains(modules[0].ConfigJSON, `"document"`) || strings.Contains(modules[0].ConfigJSON, "exe") {
		t.Fatalf("config = %s, want document kind only from the submitted set", modules[0].ConfigJSON)
	}

	client.ActingAs(&owner).From(moduleURL).Post("/bots/"+botID+"/modules", url.Values{
		"module_key": {"file_reply"},
		"enabled":    {"true"},
		"kinds[]":    {"exe"},
		"silent":     {"false"},
	}).AssertRedirect(moduleURL).
		AssertFlash("notification.status", "danger").
		AssertProp("module.enabled", true)

	modules, err = model.Query[models.BotModule]().WhereEq("bot_id", bot.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(modules[0].ConfigJSON, "exe") {
		t.Fatalf("invalid config was stored: %s", modules[0].ConfigJSON)
	}
}

func TestWebhookFailureFlashesWarningOnRegisterDisableAndTokenUpdate(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)
	fake.failSetWebhook = true

	owner := client.Create(factories.User)
	response := client.ActingAs(&owner).Post("/bots", url.Values{
		"token": {"123456:initial-token"},
	})

	bots, err := model.Query[models.Bot]().Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 1 {
		t.Fatalf("bots = %d, want 1", len(bots))
	}
	bot := bots[0]
	botID := strconv.FormatInt(bot.ID, 10)
	overviewURL := "/bot_overview?bot=" + botID
	settingsURL := "/bot_settings?bot=" + botID

	response.AssertRedirect(overviewURL).
		AssertFlash("notification.status", "warning").
		AssertFlash("notification.title", "Bot registered, but webhook failed")
	if bot.WebhookStatus != models.WebhookFailed {
		t.Fatalf("webhook status = %q, want failed", bot.WebhookStatus)
	}

	fake.failSetWebhook = false
	client.ActingAs(&owner).From(overviewURL).Post("/bots/"+botID+"/enabled", url.Values{
		"enabled": {"true"},
	}).AssertRedirect(overviewURL).
		AssertFlash("notification.status", "success")

	fake.failSetWebhook = true
	client.ActingAs(&owner).From(settingsURL).Post("/bots/"+botID+"/token", url.Values{
		"token": {"123456:rotated-token"},
	}).AssertRedirect(settingsURL).
		AssertFlash("notification.status", "warning").
		AssertFlash("notification.title", "Token updated, but webhook failed")

	updated, err := model.Find[models.Bot](client.Context(), bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.TokenValue() != "123456:rotated-token" {
		t.Fatalf("rotated token = %q, want 123456:rotated-token", updated.TokenValue())
	}

	fake.failDeleteWebhook = true
	client.ActingAs(&owner).From(overviewURL).Post("/bots/"+botID+"/enabled", url.Values{
		"enabled": {"false"},
	}).AssertRedirect(overviewURL).
		AssertFlash("notification.status", "warning").
		AssertFlash("notification.title", "Bot disabled, but webhook removal failed")

	disabled, err := model.Find[models.Bot](client.Context(), bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if disabled.Enabled || disabled.WebhookStatus != models.WebhookFailed {
		t.Fatalf("disabled bot = enabled:%t status:%q, want enabled:false status:failed", disabled.Enabled, disabled.WebhookStatus)
	}
}

func TestBotsListBatchesMemberCountsAccurately(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User)

	first := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.Username = "first_bot"
	})
	client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.Username = "second_bot"
	})
	client.Create(factories.BotMember, func(member *models.BotMember) {
		member.BotID = first.ID
		member.TelegramUserID = 1001
	})
	client.Create(factories.BotMember, func(member *models.BotMember) {
		member.BotID = first.ID
		member.TelegramUserID = 1002
	})

	client.ActingAs(&owner).Get("/bots").AssertOK().
		AssertInertia("Panel/Bots").
		AssertProp("bots.0.username", "first_bot").
		AssertProp("bots.0.member_count", 2).
		AssertProp("bots.1.username", "second_bot").
		AssertProp("bots.1.member_count", 0)
}

func TestOwnerCanDeleteBotAndCascadesData(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	stranger := client.Create(factories.User)

	client.ActingAs(&owner).Post("/bots", url.Values{
		"token": {"123456:delete-me"},
	})
	bots, err := model.Query[models.Bot]().Get(client.Context())
	if err != nil || len(bots) != 1 {
		t.Fatalf("bots = %d, err = %v", len(bots), err)
	}
	bot := bots[0]
	botID := strconv.FormatInt(bot.ID, 10)

	client.Create(factories.BotMember, func(member *models.BotMember) {
		member.BotID = bot.ID
		member.TelegramUserID = 4242
	})
	pending := models.TelegramUpdate{
		BotID:          bot.ID,
		UpdateID:       2001,
		ModuleKey:      "file_reply",
		TelegramUserID: 4242,
		ChatID:         4242,
		MessageID:      10,
		MediaKind:      "document",
		FileID:         "FILE_DEL",
		Action:         models.ActionSendAttachment,
		Status:         models.UpdatePending,
	}
	if err := model.Create(client.Context(), &pending); err != nil {
		t.Fatal(err)
	}

	client.ActingAs(&stranger).Post("/bots/"+botID+"/delete", url.Values{}).AssertNotFound()

	client.ActingAs(&owner).Post("/bots/"+botID+"/delete", url.Values{}).
		AssertRedirect("/bots").
		AssertFlash("notification.status", "success").
		AssertFlash("notification.title", "Bot deleted")

	if got := len(fake.callsFor("deleteWebhook")); got != 1 {
		t.Fatalf("deleteWebhook calls = %d, want 1", got)
	}
	client.AssertDatabaseMissing("bots", db.Values{"id": bot.ID})
	client.AssertDatabaseMissing("bot_members", db.Values{"bot_id": bot.ID})
	client.AssertDatabaseMissing("bot_modules", db.Values{"bot_id": bot.ID})
	client.AssertDatabaseMissing("telegram_updates", db.Values{"bot_id": bot.ID})

	// Re-registering the same Telegram bot works after deletion, and a
	// deleteWebhook failure still removes the bot locally with a warning toast.
	client.ActingAs(&owner).Post("/bots", url.Values{
		"token": {"123456:re-registered"},
	})
	bots, err = model.Query[models.Bot]().Get(client.Context())
	if err != nil || len(bots) != 1 {
		t.Fatalf("re-registered bots = %d, err = %v", len(bots), err)
	}
	secondID := strconv.FormatInt(bots[0].ID, 10)

	fake.failDeleteWebhook = true
	client.ActingAs(&owner).Post("/bots/"+secondID+"/delete", url.Values{}).
		AssertRedirect("/bots").
		AssertFlash("notification.status", "warning").
		AssertFlash("notification.title", "Bot deleted, but webhook removal failed")
	client.AssertDatabaseMissing("bots", db.Values{"id": bots[0].ID})
}

func TestUnknownModuleKeyIsRejectedSafely(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User)
	bot := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
	})
	botID := strconv.FormatInt(bot.ID, 10)

	client.ActingAs(&owner).Post("/bots/"+botID+"/modules", url.Values{
		"module_key": {"nonexistent"},
		"enabled":    {"true"},
	}).AssertRedirect("/bot_overview?bot="+botID).
		AssertFlash("notification.status", "danger").
		AssertFlash("notification.title", "Module not found")
}
