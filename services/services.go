package services

import (
	"context"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"app/telegram"
)

type Services struct {
	Telegram *telegram.Client
}

func New(env *config.Env, app *laravel.App) Services {
	client := telegram.New()
	if base := strings.TrimSpace(env.String("TELEGRAM_API_BASE_URL", "")); base != "" {
		client.BaseURL = base
	}

	return Services{Telegram: client}
}

func From(ctx context.Context) *Services {
	return laravel.ServicesOf[*Services](ctx)
}
