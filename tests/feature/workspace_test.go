package feature_test

import (
	"net/url"
	"strconv"
	"testing"

	"app/database/factories"
	"app/models"
	"app/plugins"
	"app/tests"
)

func TestAccountWorkspaceSelectionAndNavigation(t *testing.T) {
	client := tests.New(t)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.Username = "my_test_bot"
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	accountID := strconv.FormatInt(acc.ID, 10)

	// Missing selection falls back to the first owned account's overview.
	client.ActingAs(&owner).Get("/account_overview").
		AssertRedirect("/account_overview?account=" + accountID)

	// Unknown selection is a 404.
	client.ActingAs(&owner).Get("/account_overview?account=999999").AssertNotFound()

	client.ActingAs(&owner).Get("/account_overview?account="+accountID).
		AssertOK().
		AssertInertia("Panel/AccountOverview").
		AssertProp("panel.current_account_id", acc.ID).
		AssertProp("panel.accounts.0.username", "my_test_bot").
		AssertProp("panel.accounts.0.enabled", true).
		AssertProp("account.username", "my_test_bot").
		AssertProp("panel.navigation.1.group", "@my_test_bot").
		AssertProp("panel.navigation.1.items.0.label", "Overview").
		AssertProp("panel.navigation.1.items.1.label", "Targets").
		AssertProp("panel.navigation.1.items.2.label", "Members").
		AssertProp("panel.navigation.1.items.3.label", "File reply").
		AssertProp("panel.navigation.1.items.4.label", "Message relay").
		AssertProp("panel.navigation.1.items.5.label", "Chat guard").
		AssertProp("panel.navigation.1.items.6.label", "Cross publisher").
		AssertProp("panel.navigation.1.items.7.label", "Comment & DM responder").
		AssertProp("panel.navigation.1.items.8.label", "Settings")

	// Personal account in read-only mode hides Members and unsupported plugins (File reply, Chat guard)
	// while dynamically showing Message relay (partial support via the owner's enabled Bot).
	personal := client.Create(factories.Account, func(p *models.Account) {
		p.OwnerUserID = owner.ID
		p.Kind = models.AccountKindPersonal
		p.Username = "alice_personal"
		p.DisplayName = "Alice"
		p.PublicID = nil
		p.WriteEnabled = false
		p.Status = models.AccountStatusConnected
	})
	personalID := strconv.FormatInt(personal.ID, 10)
	client.ActingAs(&owner).Get("/account_overview?account="+personalID).
		AssertOK().
		AssertInertia("Panel/AccountOverview").
		AssertProp("panel.navigation.1.items.0.label", "Overview").
		AssertProp("panel.navigation.1.items.1.label", "Targets").
		AssertProp("panel.navigation.1.items.2.label", "Message relay").
		AssertProp("panel.navigation.1.items.3.label", "Settings")
	client.ActingAs(&owner).Get("/account_members?account=" + personalID).
		AssertRedirect("/account_overview?account=" + personalID)

	// Another user neither sees the account in the switcher nor can open it.
	stranger := client.Create(factories.User)
	client.ActingAs(&stranger).Get("/account_overview?account=" + accountID).AssertNotFound()
	client.ActingAs(&stranger).Get("/accounts").AssertOK().
		AssertInertia("Panel/Accounts").
		AssertPropMissing("panel.accounts.0.username")
}

func TestAccountMembersPartialReload(t *testing.T) {
	client := tests.New(t)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = acc.ID
		member.TelegramUserID = 4242
	})

	accountID := strconv.FormatInt(acc.ID, 10)
	page := client.ActingAs(&owner).Get("/account_members?account="+accountID).
		AssertOK().
		AssertInertia("Panel/AccountMembers").
		AssertProp("members.0.telegram_user_id", "4242").
		AssertProp("account.username", acc.Username)

	page.ReloadOnly("members").
		AssertProp("members.0.telegram_user_id", "4242").
		AssertPropMissing("account")
}

func TestAccountWorkspaceWithoutAccountsRedirectsToList(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)

	client.ActingAs(&user).Get("/account_overview").AssertRedirect("/accounts")
	client.ActingAs(&user).Get("/account_targets").AssertRedirect("/accounts")
	client.ActingAs(&user).Get("/account_members").AssertRedirect("/accounts")
}

func TestGlobalSearchMatchesUsernameWithAtPrefixAndDisplayName(t *testing.T) {
	client := tests.New(t)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.Username = "file_echo_bot"
		acc.DisplayName = "Archive Helper"
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	other := client.Create(factories.User)
	client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = other.ID
		acc.Username = "file_echo_other"
		acc.DisplayName = "Archive Other"
	})

	wantHref := "/account_overview?account=" + strconv.FormatInt(acc.ID, 10)

	client.ActingAs(&owner).GetJSON("/search?q=@file_echo").
		AssertOK().
		AssertJSONCount("", 1).
		AssertJSONPath("0.title", "@file_echo_bot").
		AssertJSONPath("0.detail", "Archive Helper · Telegram · Bot · Enabled").
		AssertJSONPath("0.href", wantHref)

	client.ActingAs(&owner).GetJSON("/search?q=Archive").
		AssertOK().
		AssertJSONCount("", 1).
		AssertJSONPath("0.title", "@file_echo_bot").
		AssertJSONPath("0.href", wantHref)
}

func TestAccountActionsIgnoreExternalRefererHeader(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.Enabled = false
		acc.Status = models.AccountStatusOK
	})
	accountID := strconv.FormatInt(acc.ID, 10)

	client.ActingAs(&owner).
		From("https://evil.example/phish").
		Post("/accounts/"+accountID+"/members", url.Values{"telegram_user_id": {"4242"}}).
		AssertRedirect("/account_members?account=" + accountID)
}

func TestPluginSaveAcceptsJSONPayloadFromInertia(t *testing.T) {
	client := tests.New(t)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	accountID := strconv.FormatInt(acc.ID, 10)
	pluginURL := "/plugin_file_reply?account=" + accountID

	client.ActingAs(&owner).
		From(pluginURL).
		PostJSON("/accounts/"+accountID+"/plugins", map[string]any{
			"plugin_key": plugins.FileReplyKey,
			"mode":       models.BindingModeOverride,
			"enabled":    true,
			"config": map[string]any{
				"kinds":         []string{"document", "video"},
				"silent":        true,
				"group_trigger": "admins",
			},
		}).
		AssertRedirect(pluginURL).
		AssertFlash("notification.status", "success").
		AssertProp("plugin.enabled", true).
		AssertProp("values.silent", true).
		AssertProp("values.group_trigger", "admins")
}
