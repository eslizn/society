package feature_test

import (
	"net/url"
	"strconv"
	"testing"

	"go.laravel.com/db"

	"app/database/factories"
	"app/i18n"
	"app/models"
	"app/tests"
)

func TestAutoLocaleAdaptsToAcceptLanguageAndFallsBackToEnglish(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)

	// Chinese browser header resolves auto -> zh-CN.
	client.ActingAs(&user).
		WithHeader("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8").
		Get("/").
		AssertOK().
		AssertSee(`<html lang="zh-CN"`).
		AssertInertia("Panel/Dashboard").
		AssertProp("i18n.locale", string(i18n.LocaleZhCN)).
		AssertProp("i18n.preference", i18n.PreferenceAuto).
		AssertProp("i18n.detected", string(i18n.LocaleZhCN)).
		AssertProp("i18n.fallback", string(i18n.LocaleEN)).
		AssertProp("panel.navigation.0.items.0.label", "欢迎").
		AssertProp("panel.navigation.0.items.1.label", "账号管理").
		AssertProp("stats.0.label", "账号管理")

	// Unsupported browser language falls back to English.
	client.ActingAs(&user).
		WithHeader("Accept-Language", "ja-JP,ja;q=0.9,fr;q=0.8").
		Get("/").
		AssertOK().
		AssertSee(`<html lang="en"`).
		AssertInertia("Panel/Dashboard").
		AssertProp("i18n.locale", string(i18n.LocaleEN)).
		AssertProp("i18n.preference", i18n.PreferenceAuto).
		AssertProp("i18n.detected", string(i18n.LocaleEN)).
		AssertProp("panel.navigation.0.items.0.label", "Welcome").
		AssertProp("stats.0.label", "Accounts")

	// Missing Accept-Language header falls back to English.
	client.ActingAs(&user).
		Get("/").
		AssertOK().
		AssertSee(`<html lang="en"`).
		AssertProp("i18n.locale", string(i18n.LocaleEN))
}

func TestUserLocaleSettingPersistsAndOverridesBrowserLanguage(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User, func(u *models.User) {
		u.Email = "locale-user@example.com"
	})

	client.Post("/login", url.Values{
		"email":    {user.Email},
		"password": {"password"},
	}).AssertRedirect("/")

	// Switch explicitly to zh-CN while browser sends English.
	client.WithHeader("Accept-Language", "en-US,en;q=0.9").
		WithoutRedirects().
		From("/user_settings").
		Post(i18n.Endpoint, url.Values{"locale": {"zh-CN"}}).
		AssertFound().
		AssertHeader("Location", "/user_settings").
		AssertCookie(i18n.CookieName, string(i18n.LocaleZhCN))

	client.AssertDatabaseHas("users", db.Values{
		"id":     user.ID,
		"locale": "zh-CN",
	})

	client.WithHeader("Accept-Language", "en-US,en;q=0.9").
		Get("/").
		AssertOK().
		AssertSee(`<html lang="zh-CN"`).
		AssertProp("i18n.locale", string(i18n.LocaleZhCN)).
		AssertProp("i18n.preference", string(i18n.LocaleZhCN)).
		AssertProp("i18n.detected", string(i18n.LocaleEN)).
		AssertProp("panel.navigation.0.items.0.label", "欢迎")

	// Switch explicitly to en while browser sends Chinese.
	client.WithHeader("Accept-Language", "zh-CN,zh;q=0.9").
		From("/user_settings").
		Post(i18n.Endpoint, url.Values{"locale": {"en"}}).
		AssertRedirect("/user_settings")

	client.AssertDatabaseHas("users", db.Values{
		"id":     user.ID,
		"locale": "en",
	})

	client.WithHeader("Accept-Language", "zh-CN,zh;q=0.9").
		Get("/").
		AssertOK().
		AssertSee(`<html lang="en"`).
		AssertProp("i18n.locale", string(i18n.LocaleEN)).
		AssertProp("i18n.preference", string(i18n.LocaleEN)).
		AssertProp("i18n.detected", string(i18n.LocaleZhCN)).
		AssertProp("panel.navigation.0.items.0.label", "Welcome")

	// Switch back to auto: expires cookie and follows Accept-Language again.
	client.WithHeader("Accept-Language", "zh-CN,zh;q=0.9").
		WithoutRedirects().
		From("/user_settings").
		Post(i18n.Endpoint, url.Values{"locale": {"auto"}}).
		AssertFound().
		AssertCookieExpired(i18n.CookieName)

	client.AssertDatabaseHas("users", db.Values{
		"id":     user.ID,
		"locale": "auto",
	})

	client.WithHeader("Accept-Language", "zh-CN,zh;q=0.9").
		Get("/").
		AssertOK().
		AssertProp("i18n.locale", string(i18n.LocaleZhCN)).
		AssertProp("i18n.preference", i18n.PreferenceAuto)

	// Invalid locale fails validation and leaves DB unchanged.
	client.From("/user_settings").
		Post(i18n.Endpoint, url.Values{"locale": {"fr-FR"}}).
		AssertRedirectBackWithErrors("locale")

	client.AssertDatabaseHas("users", db.Values{
		"id":     user.ID,
		"locale": "auto",
	})

	// External referer is ignored and falls back to dashboard for signed-in users.
	client.From("https://evil.example/phish").
		Post(i18n.Endpoint, url.Values{"locale": {"en"}}).
		AssertRedirect("/")
}

func TestGuestLocaleCookiePersistsAndSignedInUserPrefTakesPrecedence(t *testing.T) {
	client := tests.New(t)

	// Guest adapts to Accept-Language by default.
	client.WithHeader("Accept-Language", "zh-CN,zh;q=0.9").
		Get("/login").
		AssertOK().
		AssertSee(`<html lang="zh-CN"`).
		AssertInertia("Panel/Login").
		AssertProp("i18n.locale", string(i18n.LocaleZhCN)).
		AssertProp("i18n.preference", i18n.PreferenceAuto)

	// Guest switches explicitly to English; cookie persists across requests.
	client.WithHeader("Accept-Language", "zh-CN,zh;q=0.9").
		From("/login").
		Post(i18n.Endpoint, url.Values{"locale": {"en"}}).
		AssertRedirect("/login")

	client.WithHeader("Accept-Language", "zh-CN,zh;q=0.9").
		Get("/login").
		AssertOK().
		AssertSee(`<html lang="en"`).
		AssertProp("i18n.locale", string(i18n.LocaleEN)).
		AssertProp("i18n.preference", string(i18n.LocaleEN))

	// A signed-in user with preference zh-CN ignores the stale guest "en" cookie.
	user := client.Create(factories.User, func(u *models.User) {
		u.Locale = string(i18n.LocaleZhCN)
	})
	client.ActingAs(&user).
		WithCookie(i18n.CookieName, string(i18n.LocaleEN)).
		WithHeader("Accept-Language", "en-US").
		Get("/").
		AssertOK().
		AssertProp("i18n.locale", string(i18n.LocaleZhCN)).
		AssertProp("i18n.preference", string(i18n.LocaleZhCN))

	// Guest switching back to auto clears cookie and follows browser header again.
	guest := client.NewBrowser()
	guest.From("/login").
		Post(i18n.Endpoint, url.Values{"locale": {"zh-CN"}}).
		AssertRedirect("/login")
	guest.WithoutRedirects().
		From("/login").
		Post(i18n.Endpoint, url.Values{"locale": {"auto"}}).
		AssertFound().
		AssertCookieExpired(i18n.CookieName)
}

func TestUserSettingsPageRequiresAuthAndRendersProfile(t *testing.T) {
	client := tests.New(t)
	client.Get("/user_settings").AssertRedirect("/login")

	user := client.Create(factories.User, func(u *models.User) {
		u.Name = "Ada"
		u.Email = "ada@example.com"
		u.Locale = string(i18n.LocaleZhCN)
	})

	client.ActingAs(&user).
		Get("/user_settings").
		AssertOK().
		AssertSee(`<html lang="zh-CN"`).
		AssertInertia("Panel/UserSettings").
		AssertProp("profile.name", "Ada").
		AssertProp("profile.email", "ada@example.com").
		AssertProp("profile.locale", string(i18n.LocaleZhCN)).
		AssertProp("i18n.locale", string(i18n.LocaleZhCN))
}

func TestPluginSchemaAndWorkspaceLocalizeToChinese(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User, func(u *models.User) {
		u.Locale = string(i18n.LocaleZhCN)
	})
	acc := client.Create(factories.Account, func(a *models.Account) {
		a.OwnerUserID = owner.ID
		a.Username = "bilingual_bot"
		a.Enabled = true
		a.Status = models.AccountStatusOK
	})
	accountID := strconv.FormatInt(acc.ID, 10)

	client.ActingAs(&owner).
		Get("/plugin_file_reply?account="+accountID).
		AssertOK().
		AssertSee(`<html lang="zh-CN"`).
		AssertInertia("Panel/PluginConfig").
		AssertProp("plugin.label", "文件原样回复").
		AssertProp("plugin.support.summary", "所有原生附件回传能力均已就绪。").
		AssertProp("panel.navigation.1.items.0.label", "概览").
		AssertProp("panel.navigation.1.items.1.label", "目标会话").
		AssertProp("panel.navigation.1.items.2.label", "授权成员").
		AssertProp("panel.navigation.1.items.3.label", "文件原样回复").
		AssertProp("schema.sections.0.title", "附件回传设置").
		AssertProp("schema.sections.0.fields.0.label", "附件类型")
}
