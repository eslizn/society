package actions

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/capabilities"
	"app/connectors"
	"app/models"
	"app/plugins"
	"app/services"
)

// RegisterWeChatOAInput captures developer credentials for connecting a WeChat
// Official Account (Service Account or Subscription Account).
type RegisterWeChatOAInput struct {
	AppID          string
	AppSecret      string
	DisplayName    string
	AccountType    string
	Verified       bool
	WebhookToken   string
	EncodingAESKey string
}

// UpdateWeChatOAInput updates mutable settings and credentials for an existing
// WeChat Official Account. Blank secret/AES key fields preserve existing values.
type UpdateWeChatOAInput struct {
	DisplayName    string
	AccountType    string
	Verified       bool
	AppSecret      string
	WebhookToken   string
	EncodingAESKey string
	ClearAESKey    bool
}

// PlatformWebhookURL returns the generic inbound webhook URL for a hosted account.
func PlatformWebhookURL(base, platform, publicID string) string {
	return strings.TrimRight(base, "/") + "/api/hooks/" + platform + "/" + publicID
}

// RegisterWeChatOA verifies AppID/AppSecret with WeChat, persists the encrypted
// credentials, creates default Draft Box & Published Feed targets, and seeds
// disabled account-scoped plugin bindings.
func RegisterWeChatOA(ctx context.Context, ownerID int64, input RegisterWeChatOAInput) (*models.Account, error) {
	appID := strings.TrimSpace(input.AppID)
	appSecret := strings.TrimSpace(input.AppSecret)
	displayName := strings.TrimSpace(input.DisplayName)
	accountType := strings.TrimSpace(input.AccountType)
	webhookToken := strings.TrimSpace(input.WebhookToken)
	encodingAESKey := strings.TrimSpace(input.EncodingAESKey)

	if accountType != models.AccountTypeService && accountType != models.AccountTypeSubscription {
		accountType = models.AccountTypeService
	}
	if displayName == "" {
		displayName = appID
	}
	if webhookToken == "" {
		generated, err := randomSecret()
		if err != nil {
			return nil, err
		}
		webhookToken = generated
	}

	driver, ok := connectors.Lookup(models.PlatformWeChatOA)
	if !ok {
		return nil, errors.New("wechat_oa platform driver is not registered")
	}
	tokenDriver, ok := driver.(connectors.TokenDriver)
	if !ok {
		return nil, errors.New("wechat_oa driver does not support token onboarding")
	}

	verifiedStr := "false"
	if input.Verified {
		verifiedStr = "true"
	}
	authRes, err := tokenDriver.ValidateAndConnect(ctx, map[string]string{
		"app_id":           appID,
		"app_secret":       appSecret,
		"display_name":     displayName,
		"account_type":     accountType,
		"verified":         verifiedStr,
		"webhook_token":    webhookToken,
		"encoding_aes_key": encodingAESKey,
	})
	if err != nil {
		return nil, err
	}

	existingCount, err := model.Query[models.Account]().
		WhereEq("platform", models.PlatformWeChatOA).
		WhereEq("external_id", authRes.ExternalID).
		Count(ctx)
	if err != nil {
		return nil, err
	}
	if existingCount > 0 {
		return nil, ErrAccountAlreadyRegistered
	}

	publicID, err := randomHex(16)
	if err != nil {
		return nil, err
	}

	account := models.Account{
		OwnerUserID:   ownerID,
		Platform:      models.PlatformWeChatOA,
		Kind:          authRes.AccountType,
		AccountType:   authRes.AccountType,
		AuthType:      models.AuthTypeToken,
		ExternalID:    authRes.ExternalID,
		TelegramID:    0,
		Username:      "",
		DisplayName:   authRes.DisplayName,
		PublicID:      &publicID,
		WebhookSecret: encrypted(webhookToken),
		Enabled:       false,
		WriteEnabled:  true,
		Status:        models.AccountStatusOK,
	}
	account.SetCredentialsMap(authRes.Credentials)
	account.SetMeta(authRes.Meta)

	err = db.Transaction(ctx, func(ctx context.Context) error {
		if err := model.Create(ctx, &account); err != nil {
			return err
		}

		defaultTargets := []models.AccountTarget{
			{
				AccountID:  account.ID,
				Platform:   models.PlatformWeChatOA,
				ExternalID: "draft_box",
				TargetKind: models.TargetKindSocialDraftBox,
				ChatType:   models.TargetKindSocialDraftBox,
				Title:      "Draft Box",
				Managed:    true,
				Role:       models.RoleOwner,
			},
			{
				AccountID:  account.ID,
				Platform:   models.PlatformWeChatOA,
				ExternalID: "feed",
				TargetKind: models.TargetKindSocialFeed,
				ChatType:   models.TargetKindSocialFeed,
				Title:      "Published Feed",
				Managed:    true,
				Role:       models.RoleOwner,
			},
		}
		for i := range defaultTargets {
			if err := model.Create(ctx, &defaultTargets[i]); err != nil {
				return err
			}
		}

		capCtx := capabilities.Resolve(account, nil, []models.Account{account}, defaultTargets, 0)
		for _, plugin := range plugins.All() {
			if !plugins.SupportsScope(plugin, plugins.ScopeAccount) {
				continue
			}
			raw, err := plugins.DefaultConfigJSON(plugin, capCtx)
			if err != nil {
				return err
			}
			row := models.PluginBinding{
				AccountID:     account.ID,
				TargetID:      nil,
				TargetKey:     0,
				PluginKey:     plugin.Key(),
				Mode:          models.BindingModeOverride,
				Enabled:       false,
				SchemaVersion: plugin.SchemaVersion(),
				ConfigJSON:    string(raw),
			}
			if err := model.Create(ctx, &row); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		if db.IsUniqueViolation(err) {
			return nil, ErrAccountAlreadyRegistered
		}

		return nil, err
	}

	return &account, nil
}

// UpdateWeChatOA rotates credentials or updates verification/type metadata for
// a WeChat Official Account after validating the AppSecret against WeChat.
func UpdateWeChatOA(ctx context.Context, account *models.Account, input UpdateWeChatOAInput) error {
	if account == nil || !account.IsWeChatOA() {
		return errors.New("not a WeChat Official Account")
	}

	creds := account.CredentialsMap()
	appID, _ := creds["app_id"].(string)
	if strings.TrimSpace(appID) == "" {
		appID = account.EffectiveExternalID()
	}
	appSecret, _ := creds["app_secret"].(string)
	if next := strings.TrimSpace(input.AppSecret); next != "" {
		appSecret = next
	}
	webhookToken, _ := creds["webhook_token"].(string)
	if next := strings.TrimSpace(input.WebhookToken); next != "" {
		webhookToken = next
	}
	encodingAESKey, _ := creds["encoding_aes_key"].(string)
	if input.ClearAESKey {
		encodingAESKey = ""
	} else if next := strings.TrimSpace(input.EncodingAESKey); next != "" {
		if len(next) != 43 {
			return fmt.Errorf("encoding_aes_key must be exactly 43 characters")
		}
		encodingAESKey = next
	}

	if _, err := services.From(ctx).WeChatOA.VerifyCredentials(ctx, appID, appSecret); err != nil {
		return err
	}

	if displayName := strings.TrimSpace(input.DisplayName); displayName != "" {
		account.DisplayName = displayName
	}
	if input.AccountType == models.AccountTypeService || input.AccountType == models.AccountTypeSubscription {
		account.Kind = input.AccountType
		account.AccountType = input.AccountType
	}

	nextCreds := map[string]any{
		"app_id":        appID,
		"app_secret":    appSecret,
		"webhook_token": webhookToken,
	}
	if encodingAESKey != "" {
		nextCreds["encoding_aes_key"] = encodingAESKey
	}
	account.SetCredentialsMap(nextCreds)
	account.WebhookSecret = encrypted(webhookToken)

	meta := account.Meta()
	meta.Verified = input.Verified
	account.SetMeta(meta)

	account.Status = models.AccountStatusOK
	account.StatusError = nil

	return model.Save(ctx, account)
}
