package services

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/date"

	"app/instagram"
	"app/mtproto"
	"app/telegram"
	"app/wechatoa"
	"app/xapi"
)

type Services struct {
	Telegram         *telegram.Client
	WeChatOA         *wechatoa.Client
	X                *xapi.Client
	Instagram        *instagram.Client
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

func (s *Services) XOAuthConfigured() bool {
	return s != nil && s.X != nil && s.X.Configured()
}

func (s *Services) InstagramOAuthConfigured() bool {
	return s != nil && s.Instagram != nil && s.Instagram.Configured()
}

// SignedMediaURL returns a short-lived HMAC-signed public URL for streaming a
// MediaAsset to external platforms (such as Instagram Graph API) that require
// an HTTP URL to ingest images or videos.
func (s *Services) SignedMediaURL(ctx context.Context, assetID int64, ttl time.Duration) (string, error) {
	if assetID <= 0 {
		return "", fmt.Errorf("invalid media asset id")
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	cfg := config.From(ctx)
	base := strings.TrimRight(strings.TrimSpace(cfg.App.URL), "/")
	if base == "" {
		base = "http://localhost"
	}
	expires := date.Now(ctx).Add(ttl).Unix()
	sig := mediaHMAC(cfg.App.Key, assetID, expires)

	return fmt.Sprintf("%s/api/media/signed/%d?expires=%d&sig=%s", base, assetID, expires, sig), nil
}

// VerifyMediaSignature validates the HMAC signature and expiry timestamp of a
// signed media asset URL.
func (s *Services) VerifyMediaSignature(ctx context.Context, assetID int64, expires int64, sig string) bool {
	if assetID <= 0 || expires <= 0 || strings.TrimSpace(sig) == "" {
		return false
	}
	if date.Now(ctx).Unix() > expires {
		return false
	}
	expected := mediaHMAC(config.From(ctx).App.Key, assetID, expires)

	return subtle.ConstantTimeCompare([]byte(strings.ToLower(strings.TrimSpace(sig))), []byte(expected)) == 1
}

func mediaHMAC(appKey string, assetID, expires int64) string {
	key := strings.TrimSpace(appKey)
	if key == "" {
		key = "local-dev-media-signing-key"
	}
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte("media:" + strconv.FormatInt(assetID, 10) + ":" + strconv.FormatInt(expires, 10)))

	return hex.EncodeToString(mac.Sum(nil))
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

	xClient := xapi.New()
	xClient.ClientID = strings.TrimSpace(env.String("X_CLIENT_ID", ""))
	xClient.ClientSecret = strings.TrimSpace(env.String("X_CLIENT_SECRET", ""))
	if base := strings.TrimSpace(env.String("X_API_BASE_URL", "")); base != "" {
		xClient.BaseURL = base
	}
	if oauth := strings.TrimSpace(env.String("X_OAUTH_BASE_URL", "")); oauth != "" {
		xClient.OAuthURL = oauth
	}
	if upload := strings.TrimSpace(env.String("X_UPLOAD_BASE_URL", "")); upload != "" {
		xClient.UploadURL = upload
	}

	igClient := instagram.New()
	igClient.AppID = strings.TrimSpace(env.String("META_APP_ID", env.String("INSTAGRAM_CLIENT_ID", "")))
	igClient.AppSecret = strings.TrimSpace(env.String("META_APP_SECRET", env.String("INSTAGRAM_CLIENT_SECRET", "")))
	if base := strings.TrimSpace(env.String("META_GRAPH_BASE_URL", "")); base != "" {
		igClient.GraphBaseURL = base
	}
	if oauth := strings.TrimSpace(env.String("META_OAUTH_BASE_URL", "")); oauth != "" {
		igClient.OAuthURL = oauth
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
		X:                xClient,
		Instagram:        igClient,
		MediaBridgeMaxMB: maxMB,
		TelegramAPIID:    apiID,
		TelegramAPIHash:  apiHash,
		MTProto:          mtproto.NewLoginManager(apiID, apiHash),
	}
}

func From(ctx context.Context) *Services {
	return laravel.ServicesOf[*Services](ctx)
}
