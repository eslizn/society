package middleware

import (
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"app/i18n"
	"app/models"
)

// Locale resolves the active UI language for each web request from the signed-in
// user's saved setting (or guest cookie), falling back to Accept-Language and English.
type Locale struct{}

func (Locale) Handle(r *web.Request, next web.Next) *web.Response {
	pref := i18n.PreferenceAuto
	if user := models.CurrentUser(r); user != nil {
		if normalized, ok := i18n.NormalizePreference(user.Locale); ok {
			pref = normalized
		}
	} else if c, err := r.Cookie(i18n.CookieName); err == nil {
		if normalized, ok := i18n.NormalizePreference(c.Value); ok {
			pref = normalized
		}
	}

	state := i18n.Resolve(pref, r.Header.Get("Accept-Language"))

	return next(r.WithContext(i18n.WithState(r.Context(), state)))
}

// LocaleViewData exposes the resolved locale to the Inertia root template (<html lang="...">).
// It must run after inertia.Middleware initializes the Inertia request state.
type LocaleViewData struct{}

func (LocaleViewData) Handle(r *web.Request, next web.Next) *web.Response {
	inertia.ViewData(r, "lang", string(i18n.From(r)))

	return next(r)
}
