package services

import (
	"context"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"app/telegram"
)

type Services struct {
	Telegram *telegram.Client
}

func New(env *config.Env, app *laravel.App) Services {
	return Services{Telegram: telegram.New()}
}

func From(ctx context.Context) *Services {
	return laravel.ServicesOf[*Services](ctx)
}
