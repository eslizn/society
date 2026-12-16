package routes

import (
	"go.laravel.com/config"
	"go.laravel.com/routing"

	"app/handlers/signedmedia"
	"app/handlers/webhooks"
)

func API(route *routing.Router, cfg *config.Config) {
	route.Post("/hooks/telegram/{bot}", webhooks.Telegram)
	route.Get("/hooks/{platform}/{account}", webhooks.Platform)
	route.Post("/hooks/{platform}/{account}", webhooks.Platform)
	route.Get("/media/signed/{asset}", signedmedia.Show)
}
