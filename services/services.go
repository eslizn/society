package services

import (
	"context"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"app/telegram"
)

type Services struct {
	Telegram         *telegram.Client
	MediaBridgeMaxMB int
}

const (
	DefaultMediaBridgeMaxMB = 20
	HardMaxMediaBridgeMB    = 50
)

func New(env *config.Env, app *laravel.App) Services {
	client := telegram.New()
	if base := strings.TrimSpace(env.String("TELEGRAM_API_BASE_URL", "")); base != "" {
		client.BaseURL = base
	}

	maxMB := env.Int("MEDIA_BRIDGE_MAX_MB", DefaultMediaBridgeMaxMB)
	if maxMB < 0 {
		maxMB = 0
	}
	if maxMB > HardMaxMediaBridgeMB {
		maxMB = HardMaxMediaBridgeMB
	}

	return Services{
		Telegram:         client,
		MediaBridgeMaxMB: maxMB,
	}
}

func From(ctx context.Context) *Services {
	return laravel.ServicesOf[*Services](ctx)
}
