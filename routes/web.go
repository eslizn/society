package routes

import (
	"net/http"

	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"app/handlers/preferences"
	"app/i18n"
)

func Web(route *routing.Router, cfg *config.Config) {
	route.Post(i18n.Endpoint, preferences.UpdateLocale).Name("preferences.locale")

	route.Fallback(func(*web.Request) *web.Response {
		return web.Abort(http.StatusNotFound)
	})
}
