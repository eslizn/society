package admin

import (
	"context"
	"strconv"

	"github.com/eslizn/telegram/panel"
	"go.laravel.com/web"

	"app/i18n"
	"app/models"
	"app/plugins"
)

func Register(p *panel.Panel) {
	p.ResolveUser(accountUser)
	p.Translate(i18n.Text)
	p.Stats(overview)
	p.Search(searchAccounts)
	p.AccountSwitcher(accountSwitcherData)

	p.View("accounts", "Accounts", "paperAirplane", 0, accountsProps)
	p.View("content", "Content hub", "news", 1, contentHubProps)
	p.View("analytics", "Analytics", "chartBar", 2, analyticsProps)
	p.View("plugins", "Plugins", "stack", 3, pluginsCatalogProps)
	p.View("executors", "Executor nodes", "computer", 4, executorsProps)

	p.ViewPageWithOptions("user_settings", "User settings", "user", 95, panel.PageOptions{
		Hidden: true,
	}, func(r *web.Request) *web.Response {
		return userSettingsPage(p, r)
	})

	p.ViewPageWithOptions("account_overview", "Overview", "squares2x2", 0, panel.PageOptions{
		Scoped: true,
	}, func(r *web.Request) *web.Response {
		return accountOverviewPage(p, r)
	})

	p.ViewPageWithOptions("account_targets", "Targets", "megaphone", 1, panel.PageOptions{
		Scoped: true,
		Badge:  targetsNavBadge,
	}, func(r *web.Request) *web.Response {
		return accountTargetsPage(p, r)
	})

	p.ViewPageWithOptions("account_members", "Members", "users", 2, panel.PageOptions{
		Scoped:  true,
		Visible: isBotAccountRequest,
	}, func(r *web.Request) *web.Response {
		return accountMembersPage(p, r)
	})

	p.ViewPageWithOptions("account_analytics", "Analytics", "chartBar", 3, panel.PageOptions{
		Scoped:  true,
		Visible: accountHasAnalytics,
	}, func(r *web.Request) *web.Response {
		return accountAnalyticsPage(p, r)
	})

	for i, plugin := range plugins.All() {
		plugin := plugin
		icon := plugin.Icon()
		if icon == "" {
			icon = "paperClip"
		}
		p.ViewPageWithOptions(pluginPageKey(plugin.Key()), plugin.Label(), icon, 10+i, panel.PageOptions{
			Scoped:  true,
			Visible: pluginNavVisible(plugin),
			Badge:   pluginNavBadge(plugin),
		}, func(r *web.Request) *web.Response {
			return accountPluginPage(p, r, plugin.Key())
		})
	}

	p.ViewPageWithOptions("target_plugin", "Plugin", "cog", 50, panel.PageOptions{
		Scoped: true,
		Hidden: true,
	}, func(r *web.Request) *web.Response {
		return targetPluginPage(p, r)
	})

	p.ViewPageWithOptions("account_settings", "Settings", "cog", 90, panel.PageOptions{
		Scoped: true,
		Badge:  settingsNavBadge,
	}, func(r *web.Request) *web.Response {
		return accountSettingsPage(p, r)
	})

	// Legacy /bots and ?bot= compatibility redirects.
	p.Get("/bots", func(*web.Request) *web.Response {
		return web.Redirect("/accounts")
	})
	p.Get("/bot_overview", redirectLegacyScoped("account_overview"))
	p.Get("/bot_members", redirectLegacyScoped("account_members"))
	p.Get("/bot_settings", redirectLegacyScoped("account_settings"))
	p.Get("/module_file_reply", redirectLegacyScoped("plugin_file_reply"))

	// Unified OAuth2 start & callback endpoints (X, Instagram, and future OAuth platforms).
	p.Get("/oauth/{platform}/start", startOAuth)
	p.Get("/oauth/{platform}/callback", oauthCallback)

	// Write actions (including legacy /bots POST aliases where appropriate).
	p.Post("/accounts/bots", createBot)
	p.Post("/bots", createBot)
	p.Post("/accounts/wechat-oa", createWeChatOA)
	p.Post("/accounts/x", connectXToken)
	p.Post("/accounts/instagram", connectInstagramToken)
	p.Post("/accounts/remote/cookie", connectRemoteCookie)
	p.Post("/accounts/remote/auth/start", startRemoteQRAuth)
	p.Get("/accounts/remote/auth/{session}", remoteQRAuthStatus)
	p.Post("/accounts/remote/auth/{session}/cancel", cancelRemoteQRAuth)
	p.Post("/accounts/personal/login", startPersonalLogin)
	p.Get("/accounts/personal/login/{session}", personalLoginStatus)
	p.Post("/accounts/personal/login/{session}/code", submitPersonalCode)
	p.Post("/accounts/personal/login/{session}/password", submitPersonalPassword)
	p.Post("/accounts/personal/login/{session}/cancel", cancelPersonalLogin)
	p.Post("/accounts/{account}/dialogs/sync", requestPersonalDialogsSync)
	p.Post("/accounts/{account}/token", updateBotToken)
	p.Post("/accounts/{account}/token/refresh", refreshAccountToken)
	p.Post("/accounts/{account}/wechat-oa", updateWeChatOA)
	p.Post("/accounts/{account}/x", updateXAccount)
	p.Post("/accounts/{account}/instagram", updateInstagramAccount)
	p.Post("/accounts/{account}/remote", updateRemoteAccount)
	p.Post("/accounts/{account}/enabled", setAccountEnabled)
	p.Post("/accounts/{account}/write-enabled", setAccountWriteEnabled)
	p.Post("/accounts/{account}/webhook", syncAccountWebhook)
	p.Post("/accounts/{account}/delete", deleteAccount)
	p.Post("/accounts/{account}/members", addMember)
	p.Post("/accounts/{account}/members/remove", removeMember)
	p.Post("/accounts/{account}/targets/sync", syncTarget)
	p.Post("/accounts/{account}/targets/{target}/refresh", refreshTarget)
	p.Post("/accounts/{account}/targets/{target}/managed", setTargetManaged)
	p.Post("/accounts/{account}/plugins", savePluginBinding)
	p.Post("/accounts/{account}/analytics/sync", syncAccountAnalytics)
	p.Post("/analytics/sync", syncAllAnalytics)
	p.Post("/executors", createExecutorNode)
	p.Post("/executors/{node}/rotate-token", rotateExecutorToken)
	p.Post("/executors/{node}/delete", deleteExecutorNode)

	// Media asset library & Content Hub routes.
	p.Get("/media/{asset}/file", serveMediaFile)
	p.Post("/media", uploadMediaAsset)
	p.Post("/media/{asset}/delete", deleteMediaAsset)
	p.Post("/content", createContentItem)
	p.Post("/content/{item}", updateContentItem)
	p.Post("/content/{item}/delete", deleteContentItem)
	p.Post("/content/{item}/publish", publishContentItem)
	p.Post("/publications/{publication}/retry", retryPublication)
}

func redirectLegacyScoped(targetPage string) func(*web.Request) *web.Response {
	return func(r *web.Request) *web.Response {
		raw := r.URL.Query().Get("account")
		if raw == "" {
			raw = r.URL.Query().Get("bot")
		}
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			return web.Redirect(accountPageURL(targetPage, id))
		}

		return web.Redirect("/" + targetPage)
	}
}

func accountUser(ctx context.Context) *panel.Account {
	user := models.CurrentUser(ctx)
	if user == nil {
		return nil
	}

	return &panel.Account{Name: user.Name, Email: user.Email}
}
