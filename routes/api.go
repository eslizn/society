package routes

import (
	"go.laravel.com/config"
	"go.laravel.com/routing"

	"app/handlers/executors"
	"app/handlers/signedmedia"
	"app/handlers/webhooks"
)

func API(route *routing.Router, cfg *config.Config) {
	route.Post("/hooks/telegram/{bot}", webhooks.Telegram)
	route.Get("/hooks/{platform}/{account}", webhooks.Platform)
	route.Post("/hooks/{platform}/{account}", webhooks.Platform)
	route.Get("/media/signed/{asset}", signedmedia.Show)

	// Remote RPA Executor node protocol endpoints (Bearer exec_... authenticated).
	route.Post("/executors/heartbeat", executors.Heartbeat)
	route.Post("/executors/tasks/claim", executors.ClaimTask)
	route.Post("/executors/tasks/{id}/report", executors.ReportTask)
	route.Post("/executors/events", executors.PushEvents)
	route.Post("/executors/auth/{session}/update", executors.UpdateAuth)
}
