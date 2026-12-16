package services

import (
	"context"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"app/mtproto"
	"app/telegram"
	"app/wechatoa"
)

type Services struct {
	Telegram         *telegram.Client
	WeChatOA         *wechatoa.Client
	MediaBridgeMaxMB int
	TelegramAPIID    int
	TelegramAPIHash  string
	MTProto          *mtproto.LoginManager
}

const (
	DefaultMediaBridgeMaxMB = 20
	HardMaxMediaBridgeMB    = 50
)

func (s *Services) PersonalAuthConfigured() bool {
	return s != nil && s.MTProto != nil && s.MTProto.Configured()
}

func New(env *config.Env, app *laravel.App) Services {
	client := telegram.New()
	if base := strings.TrimSpace(env.String("TELEGRAM_API_BASE_URL", "")); base != "" {
		client.BaseURL = base
	}

	wechatClient := wechatoa.New()
	if base := strings.TrimSpace(env.String("WECHAT_OA_API_BASE_URL", "")); base != "" {
		wechatClient.BaseURL = base
	}

	maxMB := env.Int("MEDIA_BRIDGE_MAX_MB", DefaultMediaBridgeMaxMB)
	if maxMB < 0 {
		maxMB = 0
	}
	if maxMB > HardMaxMediaBridgeMB {
		maxMB = HardMaxMediaBridgeMB
	}

	apiID := env.Int("TELEGRAM_API_ID", 0)
	apiHash := strings.TrimSpace(env.String("TELEGRAM_API_HASH", ""))

	return Services{
		Telegram:         client,
		WeChatOA:         wechatClient,
		MediaBridgeMaxMB: maxMB,
		TelegramAPIID:    apiID,
		TelegramAPIHash:  apiHash,
		MTProto:          mtproto.NewLoginManager(apiID, apiHash),
	}
}

func From(ctx context.Context) *Services {
	return laravel.ServicesOf[*Services](ctx)
}
