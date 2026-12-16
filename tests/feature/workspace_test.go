package feature_test

import (
	"net/url"
	"strconv"
	"testing"

	"app/database/factories"
	"app/models"
	"app/tests"
)

func TestBotWorkspaceSelectionAndNavigation(t *testing.T) {
	client := tests.New(t)

	owner := client.Create(factories.User)
	bot := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.Username = "my_test_bot"
		bot.Enabled = true
		bot.WebhookStatus = models.WebhookOK
	})
	botID := strconv.FormatInt(bot.ID, 10)

	// Missing selection falls back to the first owned bot's overview.
	client.ActingAs(&owner).Get("/bot_overview").
		AssertRedirect("/bot_overview?bot=" + botID)

	// Unknown selection is a 404.
	client.ActingAs(&owner).Get("/bot_overview?bot=999999").AssertNotFound()

	page := client.ActingAs(&owner).Get("/bot_overview?bot="+botID).
		AssertOK().
		AssertInertia("Panel/BotOverview").
		AssertProp("panel.current_bot_id", bot.ID).
		AssertProp("panel.bots.0.username", "my_test_bot").
		AssertProp("panel.bots.0.enabled", true).
		AssertProp("bot.username", "my_test_bot").
		AssertProp("panel.navigation.1.group", "@my_test_bot").
		AssertProp("panel.navigation.1.items.0.label", "Overview").
		AssertProp("panel.navigation.1.items.1.label", "Members").
		AssertProp("panel.navigation.1.items.2.label", "File reply").
		AssertProp("panel.navigation.1.items.3.label", "Settings")

	_ = page

	// Another user neither sees the bot in the switcher nor can open it.
	stranger := client.Create(factories.User)
	client.ActingAs(&stranger).Get("/bot_overview?bot=" + botID).AssertNotFound()
	client.ActingAs(&stranger).Get("/bots").AssertOK().
		AssertInertia("Panel/Bots").
		AssertPropMissing("panel.bots.0.username")
}

func TestBotMembersPartialReload(t *testing.T) {
	client := tests.New(t)

	owner := client.Create(factories.User)
	bot := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.Enabled = true
		bot.WebhookStatus = models.WebhookOK
	})
	client.Create(factories.BotMember, func(member *models.BotMember) {
		member.BotID = bot.ID
		member.TelegramUserID = 4242
	})

	botID := strconv.FormatInt(bot.ID, 10)
	page := client.ActingAs(&owner).Get("/bot_members?bot="+botID).
		AssertOK().
		AssertInertia("Panel/BotMembers").
		AssertProp("members.0.telegram_user_id", "4242").
		AssertProp("bot.username", bot.Username)

	page.ReloadOnly("members").
		AssertProp("members.0.telegram_user_id", "4242").
		AssertPropMissing("bot")
}

func TestBotWorkspaceWithoutBotsRedirectsToList(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)

	client.ActingAs(&user).Get("/bot_overview").AssertRedirect("/bots")
	client.ActingAs(&user).Get("/bot_members").AssertRedirect("/bots")
}

func TestGlobalSearchMatchesUsernameWithAtPrefixAndDisplayName(t *testing.T) {
	client := tests.New(t)

	owner := client.Create(factories.User)
	bot := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.Username = "file_echo_bot"
		bot.DisplayName = "Archive Helper"
		bot.Enabled = true
		bot.WebhookStatus = models.WebhookOK
	})
	other := client.Create(factories.User)
	client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = other.ID
		bot.Username = "file_echo_other"
		bot.DisplayName = "Archive Other"
	})

	wantHref := "/bot_overview?bot=" + strconv.FormatInt(bot.ID, 10)

	client.ActingAs(&owner).GetJSON("/search?q=@file_echo").
		AssertOK().
		AssertJSONCount("", 1).
		AssertJSONPath("0.title", "@file_echo_bot").
		AssertJSONPath("0.detail", "Archive Helper · Enabled").
		AssertJSONPath("0.href", wantHref)

	client.ActingAs(&owner).GetJSON("/search?q=Archive").
		AssertOK().
		AssertJSONCount("", 1).
		AssertJSONPath("0.title", "@file_echo_bot").
		AssertJSONPath("0.href", wantHref)
}

func TestBotActionsIgnoreExternalRefererHeader(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	bot := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.Enabled = false
		bot.WebhookStatus = models.WebhookOK
	})
	botID := strconv.FormatInt(bot.ID, 10)

	client.ActingAs(&owner).
		From("https://evil.example/phish").
		Post("/bots/"+botID+"/members", url.Values{"telegram_user_id": {"4242"}}).
		AssertRedirect("/bot_members?bot=" + botID)
}

func TestModuleSaveAcceptsJSONPayloadFromInertiaUseForm(t *testing.T) {
	client := tests.New(t)

	owner := client.Create(factories.User)
	bot := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.Enabled = true
		bot.WebhookStatus = models.WebhookOK
	})
	botID := strconv.FormatInt(bot.ID, 10)
	moduleURL := "/module_file_reply?bot=" + botID

	client.ActingAs(&owner).
		From(moduleURL).
		PostJSON("/bots/"+botID+"/modules", map[string]any{
			"module_key": "file_reply",
			"enabled":    true,
			"kinds":      []string{"document", "video"},
			"silent":     true,
		}).
		AssertRedirect(moduleURL).
		AssertFlash("notification.status", "success").
		AssertProp("module.enabled", true).
		AssertProp("module.silent", true)
}
