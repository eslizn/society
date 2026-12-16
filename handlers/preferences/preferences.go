package preferences

import (
	"net/url"
	"strings"

	"github.com/eslizn/telegram/panel"
	"go.laravel.com/cookie"
	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/i18n"
	"app/models"
)

type updateLocaleForm struct {
	Locale string `json:"locale"`
}

func UpdateLocale(r *web.Request) *web.Response {
	form, err := r.Bind[updateLocaleForm]()
	if err != nil {
		return web.Fail(err)
	}

	pref, ok := i18n.NormalizePreference(form.Locale)
	if !ok {
		return web.Invalid("locale", i18n.Text(r, "Choose a supported language (auto, en, or zh-CN)."))
	}

	fallback := "/login"
	if user := models.CurrentUser(r); user != nil {
		fallback = "/"
		user.Locale = pref
		if err := model.Save(r, user); err != nil {
			return web.Fail(err)
		}
	}

	nextState := i18n.Resolve(pref, r.Header.Get("Accept-Language"))
	panel.FlashNotification(r, panel.Notification{
		Status: "success",
		Title:  i18n.TextL(nextState.Locale, "Language updated"),
	})

	res := redirectBack(r, fallback)
	if pref == i18n.PreferenceAuto {
		return res.WithoutCookie(i18n.CookieName)
	}

	return res.WithCookie(cookie.Forever(i18n.CookieName, pref))
}

func redirectBack(r *web.Request, fallback string) *web.Response {
	if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		if target, ok := sameOriginURI(r, referer); ok {
			return web.Redirect(target)
		}
	}

	return web.Redirect(fallback)
}

func sameOriginURI(r *web.Request, referer string) (string, bool) {
	parsed, err := url.Parse(referer)
	if err != nil {
		return "", false
	}
	if parsed.Scheme == "" && parsed.Host == "" {
		if !strings.HasPrefix(parsed.Path, "/") || strings.HasPrefix(parsed.Path, "//") {
			return "", false
		}

		return parsed.RequestURI(), true
	}
	if parsed.Host != "" && strings.EqualFold(parsed.Host, r.Host) {
		return parsed.RequestURI(), true
	}

	return "", false
}
