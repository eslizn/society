package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/capabilities"
	"app/connectors"
	"app/i18n"
	"app/models"
	"app/plugins"
)

type ConnectRemoteCookieInput struct {
	Platform       string
	AccountType    string
	DisplayName    string
	Username       string
	ExternalID     string
	CookiesOrState string
	ExecutorNodeID int64
}

type StartRemoteQRAuthInput struct {
	Platform       string
	AccountType    string
	DisplayName    string
	ExecutorNodeID int64
	AccountID      *int64
}

type UpdateRemoteAccountInput struct {
	DisplayName    string
	ExecutorNodeID *int64
	CookiesOrState string
	ClearCooldown  bool
}

func ParseCookieOrStorageState(raw string) (map[string]any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("cookie string or Playwright storageState JSON is required")
	}

	creds := map[string]any{}
	if strings.HasPrefix(trimmed, "{") {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return nil, fmt.Errorf("invalid storageState JSON: %w", err)
		}
		if cookiesRaw, ok := parsed["cookies"]; ok {
			creds["storage_state"] = parsed
			creds["cookies"] = cookiesRaw
			if hdr := cookieHeaderFromList(cookiesRaw); hdr != "" {
				creds["cookie_header"] = hdr
			}
			return creds, nil
		}
		if hdr, ok := parsed["cookie_header"].(string); ok && strings.TrimSpace(hdr) != "" {
			creds["cookie_header"] = strings.TrimSpace(hdr)
			return creds, nil
		}
		return nil, errors.New("JSON must contain a Playwright 'cookies' array or 'cookie_header' string")
	}

	if strings.HasPrefix(trimmed, "[") {
		var cookies []any
		if err := json.Unmarshal([]byte(trimmed), &cookies); err != nil {
			return nil, fmt.Errorf("invalid cookies JSON array: %w", err)
		}
		if len(cookies) == 0 {
			return nil, errors.New("cookies array cannot be empty")
		}
		creds["cookies"] = cookies
		creds["storage_state"] = map[string]any{"cookies": cookies, "origins": []any{}}
		if hdr := cookieHeaderFromList(cookies); hdr != "" {
			creds["cookie_header"] = hdr
		}
		return creds, nil
	}

	if !strings.Contains(trimmed, "=") {
		return nil, errors.New("enter a valid Cookie header (e.g. a1=...; web_session=...) or Playwright storageState JSON")
	}
	creds["cookie_header"] = trimmed

	return creds, nil
}

func cookieHeaderFromList(raw any) string {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return ""
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := obj["name"].(string)
		val, _ := obj["value"].(string)
		name = strings.TrimSpace(name)
		if name != "" {
			parts = append(parts, name+"="+val)
		}
	}

	return strings.Join(parts, "; ")
}

func normalizeRemoteAccountType(raw string) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case models.AccountTypeBusiness:
		return models.AccountTypeBusiness
	case models.AccountTypeStandard:
		return models.AccountTypeStandard
	default:
		return models.AccountTypeCreator
	}
}

// ConnectRemoteCookieAccount registers a Tier-2 RPA account (Xiaohongshu, Douyin,
// or WeChat Channels) using pasted Cookies / Playwright storageState JSON and
// binds it to an owned ExecutorNode. New RPA accounts start with WriteEnabled=false
// (Read-only Safe Mode) until explicitly unlocked.
func ConnectRemoteCookieAccount(ctx context.Context, ownerID int64, input ConnectRemoteCookieInput) (*models.Account, error) {
	platform := strings.TrimSpace(strings.ToLower(input.Platform))
	if !models.IsRemotePlatform(platform) {
		return nil, fmt.Errorf("unsupported remote RPA platform: %s", platform)
	}
	node, err := FindOwnedExecutorNode(ctx, ownerID, input.ExecutorNodeID)
	if err != nil {
		return nil, err
	}
	if node == nil {
		return nil, errors.New(i18n.Text(ctx, "Select a registered executor node owned by your account."))
	}
	if !node.SupportsPlatform(platform) {
		return nil, errors.New(i18n.Format(ctx, "Executor node %s does not advertise support for %s.", node.Name, connectors.PlatformLabel(platform)))
	}

	creds, err := ParseCookieOrStorageState(input.CookiesOrState)
	if err != nil {
		return nil, err
	}

	extID := strings.TrimSpace(input.ExternalID)
	if extID == "" {
		suffix, hexErr := randomHex(6)
		if hexErr != nil {
			return nil, hexErr
		}
		extID = platform + "_" + suffix
	}

	displayName := strings.TrimSpace(input.DisplayName)
	username := strings.TrimPrefix(strings.TrimSpace(input.Username), "@")
	if displayName == "" && username != "" {
		displayName = username
	}
	if displayName == "" {
		displayName = connectors.PlatformLabel(platform) + " (" + extID + ")"
	}

	return ProvisionRemoteAccount(ctx, ownerID, node.ID, platform, normalizeRemoteAccountType(input.AccountType), models.AuthTypeCookieRPA, extID, username, displayName, creds, nil)
}

// ProvisionRemoteAccount creates or updates an RPA account record, creates default
// feed/draft_box targets, and initializes disabled account-scoped plugin bindings.
func ProvisionRemoteAccount(
	ctx context.Context,
	ownerID, nodeID int64,
	platform, accountType, authType, externalID, username, displayName string,
	creds map[string]any,
	targetAccountID *int64,
) (*models.Account, error) {
	platform = strings.TrimSpace(strings.ToLower(platform))
	accountType = normalizeRemoteAccountType(accountType)
	if authType == "" {
		authType = models.AuthTypeQRSession
	}
	externalID = strings.TrimSpace(externalID)
	username = strings.TrimPrefix(strings.TrimSpace(username), "@")
	displayName = strings.TrimSpace(displayName)
	if externalID == "" {
		suffix, err := randomHex(6)
		if err != nil {
			return nil, err
		}
		externalID = platform + "_" + suffix
	}
	if displayName == "" && username != "" {
		displayName = username
	}
	if displayName == "" {
		displayName = connectors.PlatformLabel(platform)
	}

	var existing *models.Account
	if targetAccountID != nil && *targetAccountID > 0 {
		found, err := model.Query[models.Account]().
			WhereEq("id", *targetAccountID).
			WhereEq("owner_user_id", ownerID).
			Get(ctx)
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			return nil, errors.New("target account not found")
		}
		existing = &found[0]
	} else {
		found, err := model.Query[models.Account]().
			WhereEq("owner_user_id", ownerID).
			WhereEq("platform", platform).
			WhereEq("external_id", externalID).
			Get(ctx)
		if err != nil {
			return nil, err
		}
		if len(found) > 0 {
			existing = &found[0]
		}
	}

	var result models.Account
	err := db.Transaction(ctx, func(ctx context.Context) error {
		if existing != nil {
			if len(creds) > 0 {
				merged := existing.CredentialsMap()
				for k, v := range creds {
					merged[k] = v
				}
				existing.SetCredentialsMap(merged)
			}
			existing.Platform = platform
			existing.AuthType = authType
			if nodeID > 0 {
				existing.ExecutorNodeID = new(nodeID)
			}
			if username != "" {
				existing.Username = username
			}
			if displayName != "" && existing.DisplayName == "" {
				existing.DisplayName = displayName
			}
			if existing.EffectiveExternalID() == "" || strings.HasPrefix(existing.ExternalID, platform+"_") {
				existing.ExternalID = externalID
			}
			existing.Status = models.AccountStatusConnected
			existing.StatusError = nil
			existing.RiskCooldownUntil = nil
			existing.Enabled = true
			if err := model.Save(ctx, existing); err != nil {
				return err
			}
			result = *existing
			return ensureRemoteDefaultTargets(ctx, &result)
		}

		pubID, err := randomHex(16)
		if err != nil {
			return err
		}
		acc := models.Account{
			OwnerUserID:    ownerID,
			Platform:       platform,
			Kind:           accountType,
			AccountType:    accountType,
			AuthType:       authType,
			ExternalID:     externalID,
			Username:       username,
			DisplayName:    displayName,
			PublicID:       &pubID,
			ExecutorNodeID: new(nodeID),
			Enabled:        true,
			WriteEnabled:   false, // Read-only safe mode by default for RPA accounts.
			Status:         models.AccountStatusConnected,
		}
		acc.SetCredentialsMap(creds)
		if err := model.Create(ctx, &acc); err != nil {
			return err
		}

		if err := ensureRemoteDefaultTargets(ctx, &acc); err != nil {
			return err
		}

		capCtx := capabilities.Resolve(acc, nil, []models.Account{acc}, nil, 0)
		for _, plugin := range plugins.All() {
			if !plugins.SupportsScope(plugin, plugins.ScopeAccount) {
				continue
			}
			raw, err := plugins.DefaultConfigJSON(plugin, capCtx)
			if err != nil {
				return err
			}
			row := models.PluginBinding{
				AccountID:     acc.ID,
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

		result = acc
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &result, nil
}

func ensureRemoteDefaultTargets(ctx context.Context, acc *models.Account) error {
	feedRows, err := model.Query[models.AccountTarget]().
		WhereEq("account_id", acc.ID).
		WhereEq("target_kind", models.TargetKindSocialFeed).
		Count(ctx)
	if err != nil {
		return err
	}
	if feedRows == 0 {
		feedTarget := models.AccountTarget{
			AccountID:       acc.ID,
			Platform:        acc.EffectivePlatform(),
			ExternalID:      "feed:" + acc.EffectiveExternalID(),
			TargetKind:      models.TargetKindSocialFeed,
			ChatType:        models.ChatTypeChannel,
			Title:           acc.Label() + " · Feed",
			Username:        acc.Username,
			Role:            models.RoleCreator,
			Managed:         true,
			PermissionsJSON: `{"can_post_messages":true,"can_send_media":true}`,
		}
		if err := model.Create(ctx, &feedTarget); err != nil {
			return err
		}
	}

	draftRows, err := model.Query[models.AccountTarget]().
		WhereEq("account_id", acc.ID).
		WhereEq("target_kind", models.TargetKindSocialDraftBox).
		Count(ctx)
	if err != nil {
		return err
	}
	if draftRows == 0 {
		draftTarget := models.AccountTarget{
			AccountID:       acc.ID,
			Platform:        acc.EffectivePlatform(),
			ExternalID:      "draft_box:" + acc.EffectiveExternalID(),
			TargetKind:      models.TargetKindSocialDraftBox,
			ChatType:        models.ChatTypeChannel,
			Title:           acc.Label() + " · Drafts",
			Username:        acc.Username,
			Role:            models.RoleCreator,
			Managed:         true,
			PermissionsJSON: `{"can_post_messages":true,"can_send_media":true}`,
		}
		if err := model.Create(ctx, &draftTarget); err != nil {
			return err
		}
	}

	return nil
}

// StartRemoteQRAuth creates a short-lived RemoteAuthSession queued for the bound
// Playwright ExecutorNode to capture a QR login screenshot and sync credentials.
func StartRemoteQRAuth(ctx context.Context, ownerID int64, input StartRemoteQRAuthInput) (*models.RemoteAuthSession, error) {
	platform := strings.TrimSpace(strings.ToLower(input.Platform))
	if !models.IsRemotePlatform(platform) {
		return nil, fmt.Errorf("unsupported remote RPA platform: %s", platform)
	}
	node, err := FindOwnedExecutorNode(ctx, ownerID, input.ExecutorNodeID)
	if err != nil {
		return nil, err
	}
	if node == nil {
		return nil, errors.New(i18n.Text(ctx, "Executor node not found."))
	}
	now := date.Now(ctx)
	if !node.IsLive(now) {
		return nil, errors.New(i18n.Format(ctx, "Executor node %s is offline. Start the Playwright worker first.", node.Name))
	}
	if !node.SupportsPlatform(platform) {
		return nil, errors.New(i18n.Format(ctx, "Executor node %s does not advertise support for %s.", node.Name, connectors.PlatformLabel(platform)))
	}

	var accountID *int64
	if input.AccountID != nil && *input.AccountID > 0 {
		accs, err := model.Query[models.Account]().
			WhereEq("id", *input.AccountID).
			WhereEq("owner_user_id", ownerID).
			Get(ctx)
		if err != nil {
			return nil, err
		}
		if len(accs) == 0 || accs[0].EffectivePlatform() != platform {
			return nil, errors.New(i18n.Text(ctx, "Target account mismatch for QR re-authentication."))
		}
		accountID = new(accs[0].ID)
	}

	sessionHex, err := randomHex(16)
	if err != nil {
		return nil, err
	}

	sess := models.RemoteAuthSession{
		SessionID:      "qr_" + sessionHex,
		OwnerUserID:    ownerID,
		ExecutorNodeID: node.ID,
		AccountID:      accountID,
		Platform:       platform,
		AccountType:    normalizeRemoteAccountType(input.AccountType),
		DisplayName:    strings.TrimSpace(input.DisplayName),
		Status:         models.RemoteAuthPending,
		ExpiresAt:      now.Add(5 * time.Minute),
	}
	if err := model.Create(ctx, &sess); err != nil {
		return nil, err
	}

	return &sess, nil
}

// GetRemoteQRAuthStatus retrieves an owner-scoped RemoteAuthSession, aging it
// into expired state if its 5-minute window elapsed.
func GetRemoteQRAuthStatus(ctx context.Context, ownerID int64, sessionID string) (*models.RemoteAuthSession, error) {
	rows, err := model.Query[models.RemoteAuthSession]().
		WhereEq("session_id", strings.TrimSpace(sessionID)).
		WhereEq("owner_user_id", ownerID).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	sess := rows[0]
	now := date.Now(ctx)
	if !sess.ExpiresAt.After(now) &&
		(sess.Status == models.RemoteAuthPending || sess.Status == models.RemoteAuthQRReady || sess.Status == models.RemoteAuthScanned) {
		sess.Status = models.RemoteAuthExpired
		_ = model.Save(ctx, &sess)
	}

	return &sess, nil
}

// CancelRemoteQRAuth marks an active QR handshake as cancelled.
func CancelRemoteQRAuth(ctx context.Context, ownerID int64, sessionID string) error {
	sess, err := GetRemoteQRAuthStatus(ctx, ownerID, sessionID)
	if err != nil || sess == nil {
		return err
	}
	if sess.Status == models.RemoteAuthAuthorized || sess.Status == models.RemoteAuthCancelled {
		return nil
	}
	sess.Status = models.RemoteAuthCancelled

	return model.Save(ctx, sess)
}

// UpdateRemoteAccountSettings updates display name, bound executor node, optional
// updated cookies/storageState, or clears an active risk cooldown for an RPA account.
func UpdateRemoteAccountSettings(ctx context.Context, account *models.Account, input UpdateRemoteAccountInput) error {
	if account == nil || !account.IsRemoteRPA() {
		return errors.New("remote RPA account expected")
	}

	if input.DisplayName != "" {
		account.DisplayName = strings.TrimSpace(input.DisplayName)
	}

	nodeChanged := false
	if input.ExecutorNodeID != nil {
		if *input.ExecutorNodeID <= 0 {
			account.ExecutorNodeID = nil
			nodeChanged = true
		} else {
			node, err := FindOwnedExecutorNode(ctx, account.OwnerUserID, *input.ExecutorNodeID)
			if err != nil {
				return err
			}
			if node == nil {
				return errors.New(i18n.Text(ctx, "Selected executor node was not found."))
			}
			if !node.SupportsPlatform(account.EffectivePlatform()) {
				return errors.New(i18n.Format(ctx, "Executor node %s does not advertise support for %s.", node.Name, connectors.PlatformLabel(account.EffectivePlatform())))
			}
			account.ExecutorNodeID = new(node.ID)
			nodeChanged = true
		}
	}

	if strings.TrimSpace(input.CookiesOrState) != "" {
		creds, err := ParseCookieOrStorageState(input.CookiesOrState)
		if err != nil {
			return err
		}
		merged := account.CredentialsMap()
		for k, v := range creds {
			merged[k] = v
		}
		account.SetCredentialsMap(merged)
		account.Status = models.AccountStatusConnected
		account.StatusError = nil
	}

	if input.ClearCooldown {
		account.RiskCooldownUntil = nil
		if account.Status == models.AccountStatusCooldown {
			account.Status = models.AccountStatusConnected
			account.StatusError = nil
		}
	}

	if err := model.Save(ctx, account); err != nil {
		return err
	}

	if nodeChanged {
		_, err := model.Query[models.DeliveryTask]().
			WhereEq("executor_account_id", account.ID).
			WhereEq("status", models.TaskPending).
			Update(ctx, db.Values{
				"executor_node_id": account.ExecutorNodeID,
			})
		if err != nil {
			return err
		}
	}

	return nil
}
