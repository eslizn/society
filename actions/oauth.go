package actions

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/capabilities"
	"app/connectors"
	"app/models"
	"app/plugins"
	"app/xapi"
)

var (
	ErrOAuthUnsupported  = errors.New("platform does not support OAuth2")
	ErrOAuthStateInvalid = errors.New("OAuth authorization state is invalid or expired")
)

const oauthStateTTL = 15 * time.Minute

type UpdateXAccountInput struct {
	DisplayName  string
	APITier      string
	AccessToken  string
	RefreshToken string
}

type UpdateInstagramAccountInput struct {
	DisplayName  string
	AccountType  string
	WebhookToken string
	AccessToken  string
}

func OAuthCallbackURL(base, platform string) string {
	return strings.TrimRight(strings.TrimSpace(base), "/") + "/oauth/" + platform + "/callback"
}

// StartOAuth generates a single-use CSRF state and PKCE verifier, persists it
// in oauth_states, and returns the external provider authorization redirect URL.
func StartOAuth(
	ctx context.Context,
	ownerID int64,
	platform, accountType, redirectURI string,
	reconnectAccountID *int64,
	extra map[string]string,
) (string, error) {
	driver, ok := connectors.Lookup(platform)
	if !ok {
		return "", ErrOAuthUnsupported
	}
	oauthDriver, ok := driver.(connectors.OAuthDriver)
	if !ok {
		return "", ErrOAuthUnsupported
	}

	stateToken, err := randomHex(24)
	if err != nil {
		return "", err
	}
	codeVerifier, err := randomPKCEVerifier()
	if err != nil {
		return "", err
	}

	authURL, err := oauthDriver.AuthURL(ctx, connectors.OAuthStartInput{
		State:         stateToken,
		RedirectURI:   redirectURI,
		CodeChallenge: xapi.PKCEChallenge(codeVerifier),
		AccountType:   strings.TrimSpace(accountType),
		Extra:         extra,
	})
	if err != nil {
		return "", err
	}

	row := models.OAuthState{
		State:              stateToken,
		OwnerUserID:        ownerID,
		Platform:           platform,
		AccountType:        strings.TrimSpace(accountType),
		ReconnectAccountID: reconnectAccountID,
		CodeVerifier:       codeVerifier,
		ExpiresAt:          date.Now(ctx).Add(oauthStateTTL),
	}
	row.SetExtra(extra)

	if err := model.Create(ctx, &row); err != nil {
		return "", err
	}

	return authURL, nil
}

// CompleteOAuth validates and consumes the single-use OAuth state, exchanges
// the authorization code via the platform OAuthDriver, and creates or updates
// the connected social account.
func CompleteOAuth(
	ctx context.Context,
	ownerID int64,
	platform, stateToken, code, redirectURI string,
) (*models.Account, error) {
	if strings.TrimSpace(stateToken) == "" || strings.TrimSpace(code) == "" {
		return nil, ErrOAuthStateInvalid
	}

	driver, ok := connectors.Lookup(platform)
	if !ok {
		return nil, ErrOAuthUnsupported
	}
	oauthDriver, ok := driver.(connectors.OAuthDriver)
	if !ok {
		return nil, ErrOAuthUnsupported
	}

	rows, err := model.Query[models.OAuthState]().
		WhereEq("state", stateToken).
		WhereEq("owner_user_id", ownerID).
		WhereEq("platform", platform).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrOAuthStateInvalid
	}
	st := rows[0]
	_ = model.Delete(ctx, &st)

	if date.Now(ctx).After(st.ExpiresAt) {
		return nil, ErrOAuthStateInvalid
	}

	authRes, err := oauthDriver.ExchangeCode(ctx, connectors.OAuthExchangeInput{
		Code:         strings.TrimSpace(code),
		RedirectURI:  redirectURI,
		CodeVerifier: st.CodeVerifier,
		AccountType:  st.AccountType,
		Extra:        st.Extra(),
	})
	if err != nil {
		return nil, err
	}

	return upsertConnectedSocialAccount(ctx, ownerID, platform, models.AuthTypeOAuth2, st.ReconnectAccountID, authRes)
}

// ConnectSocialToken connects an X or Instagram account directly using a
// developer/user access token via the platform's TokenDriver.
func ConnectSocialToken(
	ctx context.Context,
	ownerID int64,
	platform string,
	input map[string]string,
) (*models.Account, error) {
	driver, ok := connectors.Lookup(platform)
	if !ok {
		return nil, fmt.Errorf("platform driver %s is not registered", platform)
	}
	tokenDriver, ok := driver.(connectors.TokenDriver)
	if !ok {
		return nil, fmt.Errorf("platform %s does not support token onboarding", platform)
	}

	authRes, err := tokenDriver.ValidateAndConnect(ctx, input)
	if err != nil {
		return nil, err
	}

	return upsertConnectedSocialAccount(ctx, ownerID, platform, models.AuthTypeToken, nil, authRes)
}

func upsertConnectedSocialAccount(
	ctx context.Context,
	ownerID int64,
	platform, authType string,
	reconnectAccountID *int64,
	authRes *connectors.AuthResult,
) (*models.Account, error) {
	if authRes == nil || strings.TrimSpace(authRes.ExternalID) == "" {
		return nil, errors.New("platform connector returned empty account identity")
	}

	var existing *models.Account
	if reconnectAccountID != nil && *reconnectAccountID > 0 {
		rows, err := model.Query[models.Account]().
			WhereEq("id", *reconnectAccountID).
			WhereEq("owner_user_id", ownerID).
			WhereEq("platform", platform).
			Get(ctx)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			existing = &rows[0]
		}
	}

	if existing == nil {
		rows, err := model.Query[models.Account]().
			WhereEq("platform", platform).
			WhereEq("external_id", authRes.ExternalID).
			Get(ctx)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			if rows[0].OwnerUserID != ownerID {
				return nil, ErrAccountAlreadyRegistered
			}
			existing = &rows[0]
		}
	}

	if existing != nil {
		prevMeta := existing.Meta()
		mergedMeta := authRes.Meta
		if mergedMeta.APITier == "" {
			mergedMeta.APITier = prevMeta.APITier
		}
		if mergedMeta.PollCursor == "" {
			mergedMeta.PollCursor = prevMeta.PollCursor
		}
		if mergedMeta.MetricsSyncedAt == "" {
			mergedMeta.MetricsSyncedAt = prevMeta.MetricsSyncedAt
		}
		if mergedMeta.InstagramPageID == "" {
			mergedMeta.InstagramPageID = prevMeta.InstagramPageID
			mergedMeta.InstagramPageName = prevMeta.InstagramPageName
		}

		creds := existing.CredentialsMap()
		for k, v := range authRes.Credentials {
			creds[k] = v
		}

		existing.AuthType = authType
		existing.ExternalID = authRes.ExternalID
		if authRes.Username != "" {
			existing.Username = authRes.Username
		}
		if authRes.DisplayName != "" {
			existing.DisplayName = authRes.DisplayName
		}
		if authRes.AccountType != "" {
			existing.AccountType = authRes.AccountType
			existing.Kind = authRes.AccountType
		}
		existing.TokenExpiresAt = authRes.TokenExpiresAt
		existing.Status = models.AccountStatusConnected
		existing.StatusError = nil
		existing.SetCredentialsMap(creds)
		existing.SetMeta(mergedMeta)

		if err := model.Save(ctx, existing); err != nil {
			return nil, err
		}
		_ = EnsureSocialDefaultTarget(ctx, *existing)

		return existing, nil
	}

	publicID, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	webhookSecret, err := randomSecret()
	if err != nil {
		return nil, err
	}
	if v, ok := authRes.Credentials["webhook_token"].(string); ok && strings.TrimSpace(v) != "" {
		webhookSecret = strings.TrimSpace(v)
	} else {
		if authRes.Credentials == nil {
			authRes.Credentials = map[string]any{}
		}
		authRes.Credentials["webhook_token"] = webhookSecret
	}

	accType := authRes.AccountType
	if accType == "" {
		accType = models.AccountTypeStandard
	}

	account := models.Account{
		OwnerUserID:    ownerID,
		Platform:       platform,
		Kind:           accType,
		AccountType:    accType,
		AuthType:       authType,
		ExternalID:     authRes.ExternalID,
		TelegramID:     0,
		Username:       authRes.Username,
		DisplayName:    authRes.DisplayName,
		PublicID:       &publicID,
		WebhookSecret:  encrypted(webhookSecret),
		TokenExpiresAt: authRes.TokenExpiresAt,
		Enabled:        true,
		WriteEnabled:   true,
		Status:         models.AccountStatusConnected,
	}
	account.SetCredentialsMap(authRes.Credentials)
	account.SetMeta(authRes.Meta)

	err = db.Transaction(ctx, func(ctx context.Context) error {
		if err := model.Create(ctx, &account); err != nil {
			return err
		}

		feedTarget, err := ensureSocialDefaultTargetTx(ctx, account)
		if err != nil {
			return err
		}
		var targets []models.AccountTarget
		if feedTarget != nil {
			targets = append(targets, *feedTarget)
		}

		capCtx := capabilities.Resolve(account, nil, []models.Account{account}, targets, 0)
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

// EnsureSocialDefaultTarget guarantees that single-feed social accounts (X, Instagram)
// have a managed default social_feed target for Content Hub distribution and plugin overrides.
func EnsureSocialDefaultTarget(ctx context.Context, account models.Account) error {
	_, err := ensureSocialDefaultTargetTx(ctx, account)

	return err
}

func ensureSocialDefaultTargetTx(ctx context.Context, account models.Account) (*models.AccountTarget, error) {
	platform := account.EffectivePlatform()
	extID := "feed"
	title := "Feed"
	switch platform {
	case models.PlatformX:
		extID = "timeline"
		title = "X Timeline"
	case models.PlatformInstagram:
		extID = "feed"
		title = "Instagram Feed"
	default:
		return nil, nil
	}

	rows, err := model.Query[models.AccountTarget]().
		WhereEq("account_id", account.ID).
		WhereEq("platform", platform).
		WhereEq("external_id", extID).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		return &rows[0], nil
	}

	target := models.AccountTarget{
		AccountID:  account.ID,
		Platform:   platform,
		ExternalID: extID,
		TargetKind: models.TargetKindSocialFeed,
		ChatType:   models.TargetKindSocialFeed,
		Title:      title,
		Username:   account.Username,
		Managed:    true,
		Role:       models.RoleOwner,
	}
	if err := model.Create(ctx, &target); err != nil {
		return nil, err
	}

	return &target, nil
}

// UpdateXAccount updates an X account's API tier (which dynamically adjusts
// live capabilities and available plugins) and optional tokens.
func UpdateXAccount(ctx context.Context, ownerID, accountID int64, input UpdateXAccountInput) (*models.Account, error) {
	rows, err := model.Query[models.Account]().
		WhereEq("id", accountID).
		WhereEq("owner_user_id", ownerID).
		WhereEq("platform", models.PlatformX).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("X account not found")
	}
	acc := rows[0]

	meta := acc.Meta()
	switch strings.ToLower(strings.TrimSpace(input.APITier)) {
	case "free", "basic", "pro":
		meta.APITier = strings.ToLower(strings.TrimSpace(input.APITier))
	}
	if name := strings.TrimSpace(input.DisplayName); name != "" {
		acc.DisplayName = name
	}

	creds := acc.CredentialsMap()
	tokenChanged := false
	if tok := strings.TrimSpace(input.AccessToken); tok != "" {
		creds["access_token"] = tok
		tokenChanged = true
	}
	if rtok := strings.TrimSpace(input.RefreshToken); rtok != "" {
		creds["refresh_token"] = rtok
		tokenChanged = true
	}
	if tokenChanged {
		acc.SetCredentialsMap(creds)
		acc.Status = models.AccountStatusConnected
		acc.StatusError = nil
	}
	acc.SetMeta(meta)

	if err := model.Save(ctx, &acc); err != nil {
		return nil, err
	}

	return &acc, nil
}

// UpdateInstagramAccount updates mutable settings and optional credentials for an Instagram account.
func UpdateInstagramAccount(ctx context.Context, ownerID, accountID int64, input UpdateInstagramAccountInput) (*models.Account, error) {
	rows, err := model.Query[models.Account]().
		WhereEq("id", accountID).
		WhereEq("owner_user_id", ownerID).
		WhereEq("platform", models.PlatformInstagram).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("Instagram account not found")
	}
	acc := rows[0]

	if name := strings.TrimSpace(input.DisplayName); name != "" {
		acc.DisplayName = name
	}
	if t := strings.TrimSpace(input.AccountType); t == models.AccountTypeBusiness || t == models.AccountTypeCreator {
		acc.AccountType = t
		acc.Kind = t
	}

	creds := acc.CredentialsMap()
	if wt := strings.TrimSpace(input.WebhookToken); wt != "" {
		creds["webhook_token"] = wt
		acc.WebhookSecret = encrypted(wt)
	}
	if tok := strings.TrimSpace(input.AccessToken); tok != "" {
		creds["access_token"] = tok
		acc.Status = models.AccountStatusConnected
		acc.StatusError = nil
	}
	acc.SetCredentialsMap(creds)

	if err := model.Save(ctx, &acc); err != nil {
		return nil, err
	}

	return &acc, nil
}

// RefreshAccountToken rotates the OAuth2 access token for accountID via its
// platform OAuthDriver and updates expiry metadata and connection status.
func RefreshAccountToken(ctx context.Context, accountID int64) (*models.Account, error) {
	acc, err := model.Find[models.Account](ctx, accountID)
	if err != nil {
		return nil, err
	}
	driver, ok := connectors.Lookup(acc.EffectivePlatform())
	if !ok {
		return nil, ErrOAuthUnsupported
	}
	oauthDriver, ok := driver.(connectors.OAuthDriver)
	if !ok {
		return nil, ErrOAuthUnsupported
	}

	res, err := oauthDriver.RefreshToken(ctx, acc)
	if err != nil {
		if _, authErr := connectors.IsAuthExpired(err); authErr {
			markAccountAuthExpired(ctx, acc.ID, err.Error())
		}

		return nil, err
	}

	acc.SetCredentialsMap(res.Credentials)
	acc.TokenExpiresAt = res.TokenExpiresAt
	acc.SetMeta(res.Meta)
	acc.Status = models.AccountStatusConnected
	acc.StatusError = nil

	if err := model.Save(ctx, &acc); err != nil {
		return nil, err
	}

	return &acc, nil
}

// RefreshExpiringTokens proactively refreshes OAuth2 tokens approaching expiry
// across all enabled OAuth2 accounts.
func RefreshExpiringTokens(ctx context.Context) (refreshed int, failed int, err error) {
	accounts, err := model.Query[models.Account]().
		WhereEq("enabled", true).
		WhereEq("auth_type", models.AuthTypeOAuth2).
		Get(ctx)
	if err != nil {
		return 0, 0, err
	}

	now := date.Now(ctx)
	for _, acc := range accounts {
		if acc.Status == models.AccountStatusAuthRequired || acc.Status == models.AccountStatusRevoked {
			continue
		}
		window := 30 * time.Minute
		if acc.IsInstagram() {
			window = 7 * 24 * time.Hour
		}
		if !acc.TokenExpiringSoon(now, window) {
			continue
		}
		if _, refreshErr := RefreshAccountToken(ctx, acc.ID); refreshErr != nil {
			failed++
			continue
		}
		refreshed++
	}

	return refreshed, failed, nil
}

// PruneOAuthStates removes expired single-use OAuth redirect states.
func PruneOAuthStates(ctx context.Context) error {
	_, err := model.Query[models.OAuthState]().
		Where("expires_at", "<=", date.Now(ctx)).
		Delete(ctx)

	return err
}

func randomPKCEVerifier() (string, error) {
	buf := make([]byte, 48)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}

	return base64.RawURLEncoding.EncodeToString(buf), nil
}
