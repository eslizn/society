package admin

import (
	"net/http"

	"github.com/eslizn/telegram/panel"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"app/i18n"
	"app/models"
)

type userProfileView struct {
	Name   string `json:"name"`
	Email  string `json:"email"`
	Locale string `json:"locale"`
}

func userSettingsPage(p *panel.Panel, r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}

	pref, ok := i18n.NormalizePreference(user.Locale)
	if !ok {
		pref = i18n.PreferenceAuto
	}

	return p.Render(r, "Panel/UserSettings", "User settings", inertia.Props{
		"profile": userProfileView{
			Name:   user.Name,
			Email:  user.Email,
			Locale: pref,
		},
	})
}
