package admin

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/eslizn/telegram/panel"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/capabilities"
	"app/connectors"
	"app/i18n"
	"app/models"
	"app/plugins"
	"app/schemaform"
	"app/services"
)

type pluginTargetSummaryView struct {
	TargetID       int64                 `json:"target_id"`
	TelegramChatID string                `json:"telegram_chat_id"`
	ChatType       string                `json:"chat_type"`
	Label          string                `json:"label"`
	Managed        bool                  `json:"managed"`
	Role           string                `json:"role"`
	Mode           string                `json:"mode"`
	Enabled        bool                  `json:"enabled"`
	Support        plugins.SupportReport `json:"support"`
	Href           string                `json:"href"`
}

type pluginPageMeta struct {
	Key             string                `json:"key"`
	Label           string                `json:"label"`
	Description     string                `json:"description"`
	Category        plugins.Category      `json:"category"`
	Icon            string                `json:"icon"`
	Scopes          []plugins.Scope       `json:"scopes"`
	SupportsAccount bool                  `json:"supports_account"`
	Support         plugins.SupportReport `json:"support"`
	Mode            string                `json:"mode"`
	Enabled         bool                  `json:"enabled"`
	Degraded        bool                  `json:"degraded"`
	UpdatedAt       string                `json:"updated_at"`
}

type targetRefView struct {
	ID             int64  `json:"id"`
	TelegramChatID string `json:"telegram_chat_id"`
	ChatType       string `json:"chat_type"`
	Label          string `json:"label"`
	Managed        bool   `json:"managed"`
	Role           string `json:"role"`
}

type platformCatalogView struct {
	Key         string          `json:"key"`
	Label       string          `json:"label"`
	Description string          `json:"description"`
	Icon        string          `json:"icon"`
	Tier        connectors.Tier `json:"tier"`
	Category    string          `json:"category"`
	Integrated  bool            `json:"integrated"`
}

type matrixAccountView struct {
	ID            int64  `json:"id"`
	Platform      string `json:"platform"`
	PlatformLabel string `json:"platform_label"`
	Kind          string `json:"kind"`
	AccountType   string `json:"account_type"`
	Label         string `json:"label"`
	Enabled       bool   `json:"enabled"`
	WriteEnabled  bool   `json:"write_enabled"`
	Status        string `json:"status"`
}

type pluginMatrixCellView struct {
	AccountID     int64                 `json:"account_id"`
	Support       plugins.SupportReport `json:"support"`
	Enabled       bool                  `json:"enabled"`
	ActiveTargets int                   `json:"active_targets"`
	Degraded      bool                  `json:"degraded"`
	Href          string                `json:"href"`
}

type pluginMatrixRowView struct {
	Key         string                 `json:"key"`
	Label       string                 `json:"label"`
	Description string                 `json:"description"`
	Category    plugins.Category       `json:"category"`
	Icon        string                 `json:"icon"`
	Scopes      []plugins.Scope        `json:"scopes"`
	Evaluations []pluginMatrixCellView `json:"evaluations"`
}

func localizedPlatforms(r *web.Request) []platformCatalogView {
	catalog := connectors.Catalog()
	out := make([]platformCatalogView, 0, len(catalog))
	for _, meta := range catalog {
		out = append(out, platformCatalogView{
			Key:         meta.Key,
			Label:       i18n.Text(r, meta.Label),
			Description: i18n.Text(r, meta.Description),
			Icon:        meta.Icon,
			Tier:        meta.Tier,
			Category:    meta.Category,
			Integrated:  meta.Integrated,
		})
	}

	return out
}

func pluginBindingActivity(r *web.Request, accountID int64, pluginKey string) (accountEnabled bool, activeTargets int, err error) {
	rows, err := model.Query[models.PluginBinding]().
		WhereEq("account_id", accountID).
		WhereEq("plugin_key", pluginKey).
		Get(r)
	if err != nil {
		return false, 0, err
	}
	for _, row := range rows {
		if row.TargetKey == 0 {
			accountEnabled = row.Enabled
		} else if row.Enabled && row.Mode == models.BindingModeOverride {
			activeTargets++
		}
	}

	return accountEnabled, activeTargets, nil
}

// pluginNavVisible dynamically shows only plugins that are supported (full or
// partial) for the selected account, plus any already-enabled plugin that has
// degraded to unsupported so the operator can inspect or disable it.
func pluginNavVisible(plugin plugins.Plugin) func(*web.Request) bool {
	return func(r *web.Request) bool {
		user := models.CurrentUser(r)
		if user == nil {
			return false
		}
		id, ok := requestedAccountID(r)
		if !ok {
			return false
		}
		acc, err := lookupOwnedAccount(r, user.ID, id)
		if err != nil || acc == nil {
			return false
		}
		capCtx, err := capabilities.LoadContext(r, *acc, nil)
		if err != nil {
			return true
		}
		if report := plugin.Evaluate(capCtx); report.Level != plugins.SupportUnsupported {
			return true
		}
		accountEnabled, activeTargets, err := pluginBindingActivity(r, acc.ID, plugin.Key())
		if err != nil {
			return false
		}

		return accountEnabled || activeTargets > 0
	}
}

func pluginNavBadge(plugin plugins.Plugin) func(*web.Request) string {
	return func(r *web.Request) string {
		user := models.CurrentUser(r)
		if user == nil {
			return ""
		}
		id, ok := requestedAccountID(r)
		if !ok {
			return ""
		}
		acc, err := lookupOwnedAccount(r, user.ID, id)
		if err != nil || acc == nil {
			return ""
		}
		accountEnabled, activeTargets, err := pluginBindingActivity(r, acc.ID, plugin.Key())
		if err != nil {
			return ""
		}
		if accountEnabled || activeTargets > 0 {
			if capCtx, err := capabilities.LoadContext(r, *acc, nil); err == nil {
				if plugin.Evaluate(capCtx).Level == plugins.SupportUnsupported {
					return i18n.Text(r, "Degraded")
				}
			}
		}
		if activeTargets > 0 {
			return strconv.Itoa(activeTargets)
		}
		if accountEnabled {
			return i18n.Text(r, "On")
		}

		return ""
	}
}

func pluginsCatalogProps(r *web.Request) (string, inertia.Props, error) {
	user := models.CurrentUser(r)
	if user == nil {
		return "", nil, errors.New("unauthenticated")
	}

	accounts, err := model.Query[models.Account]().
		WhereEq("owner_user_id", user.ID).
		OrderBy("id").
		Get(r)
	if err != nil {
		return "", nil, err
	}

	accountIDs := make([]int64, 0, len(accounts))
	accountViews := make([]matrixAccountView, 0, len(accounts))
	for _, acc := range accounts {
		accountIDs = append(accountIDs, acc.ID)
		platform := acc.EffectivePlatform()
		accountViews = append(accountViews, matrixAccountView{
			ID:            acc.ID,
			Platform:      platform,
			PlatformLabel: i18n.Text(r, connectors.PlatformLabel(platform)),
			Kind:          acc.Kind,
			AccountType:   acc.EffectiveAccountType(),
			Label:         acc.Label(),
			Enabled:       acc.Enabled,
			WriteEnabled:  acc.WriteEnabled,
			Status:        acc.Status,
		})
	}

	var ownerTargets []models.AccountTarget
	var bindings []models.PluginBinding
	if len(accountIDs) > 0 {
		ownerTargets, err = model.Query[models.AccountTarget]().
			WhereIn("account_id", accountIDs).
			OrderBy("id").
			Get(r)
		if err != nil {
			return "", nil, err
		}
		bindings, err = model.Query[models.PluginBinding]().
			WhereIn("account_id", accountIDs).
			Get(r)
		if err != nil {
			return "", nil, err
		}
	}

	type bindingKey struct {
		accountID int64
		pluginKey string
	}
	accountEnabledMap := map[bindingKey]bool{}
	targetActiveMap := map[bindingKey]int{}
	for _, b := range bindings {
		k := bindingKey{accountID: b.AccountID, pluginKey: b.PluginKey}
		if b.TargetKey == 0 {
			accountEnabledMap[k] = b.Enabled
		} else if b.Enabled && b.Mode == models.BindingModeOverride {
			targetActiveMap[k]++
		}
	}

	maxMB := services.DefaultMediaBridgeMaxMB
	if svc := services.From(r); svc != nil {
		maxMB = svc.MediaBridgeMaxMB
	}
	locale := i18n.From(r)

	capByAccount := make(map[int64]capabilities.Context, len(accounts))
	for _, acc := range accounts {
		capByAccount[acc.ID] = capabilities.ResolveForLocale(locale, acc, nil, accounts, ownerTargets, maxMB)
	}

	allPlugins := plugins.All()
	rows := make([]pluginMatrixRowView, 0, len(allPlugins))
	for _, plugin := range allPlugins {
		cells := make([]pluginMatrixCellView, 0, len(accounts))
		for _, acc := range accounts {
			report := plugin.Evaluate(capByAccount[acc.ID])
			k := bindingKey{accountID: acc.ID, pluginKey: plugin.Key()}
			accOn := accountEnabledMap[k]
			targetOn := targetActiveMap[k]
			enabled := accOn || targetOn > 0
			cells = append(cells, pluginMatrixCellView{
				AccountID:     acc.ID,
				Support:       report,
				Enabled:       enabled,
				ActiveTargets: targetOn,
				Degraded:      enabled && report.Level == plugins.SupportUnsupported,
				Href:          accountPageURL(pluginPageKey(plugin.Key()), acc.ID),
			})
		}

		rows = append(rows, pluginMatrixRowView{
			Key:         plugin.Key(),
			Label:       i18n.Text(r, plugin.Label()),
			Description: i18n.Text(r, plugin.Description()),
			Category:    plugin.Category(),
			Icon:        plugin.Icon(),
			Scopes:      plugin.SupportedScopes(),
			Evaluations: cells,
		})
	}

	return "Panel/Plugins", inertia.Props{
		"accounts":  accountViews,
		"plugins":   rows,
		"platforms": localizedPlatforms(r),
	}, nil
}

func bindingRow(ctx context.Context, accountID, targetKey int64, pluginKey string) (models.PluginBinding, bool, error) {
	rows, err := model.Query[models.PluginBinding]().
		WhereEq("account_id", accountID).
		WhereEq("target_key", targetKey).
		WhereEq("plugin_key", pluginKey).
		Get(ctx)
	if err != nil {
		return models.PluginBinding{}, false, err
	}
	if len(rows) == 0 {
		return models.PluginBinding{}, false, nil
	}

	return rows[0], true, nil
}

func accountPluginPage(p *panel.Panel, r *web.Request, key string) *web.Response {
	plugin, ok := plugins.Lookup(key)
	if !ok {
		return web.Abort(404)
	}

	acc, denied := currentAccount(r)
	if denied != nil {
		return denied
	}

	baseCapCtx, err := capabilities.LoadContext(r, *acc, nil)
	if err != nil {
		return web.Fail(err)
	}

	targets, err := model.Query[models.AccountTarget]().
		WhereEq("account_id", acc.ID).
		OrderBy("id").
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	bindings, err := model.Query[models.PluginBinding]().
		WhereEq("account_id", acc.ID).
		WhereEq("plugin_key", plugin.Key()).
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	var accRow models.PluginBinding
	targetBindings := map[int64]models.PluginBinding{}
	for _, b := range bindings {
		if b.TargetKey == 0 {
			accRow = b
		} else {
			targetBindings[b.TargetKey] = b
		}
	}

	targetSummaries := make([]pluginTargetSummaryView, 0, len(targets))
	for i := range targets {
		target := targets[i]
		targetCapCtx := capabilities.ResolveForLocale(baseCapCtx.Locale, *acc, &target, baseCapCtx.OwnerAccounts, baseCapCtx.OwnerTargets, baseCapCtx.MediaBridgeMaxMB)
		report := plugin.Evaluate(targetCapCtx)

		mode := models.BindingModeInherit
		enabled := false
		if row, exists := targetBindings[target.ID]; exists {
			mode = row.Mode
			if row.Mode == models.BindingModeOverride {
				enabled = row.Enabled
			}
		} else if !plugins.SupportsScope(plugin, plugins.ScopeAccount) {
			mode = models.BindingModeOverride
		}
		if mode == models.BindingModeInherit && plugins.SupportsScope(plugin, plugins.ScopeAccount) {
			enabled = accRow.Enabled
		}

		targetSummaries = append(targetSummaries, pluginTargetSummaryView{
			TargetID:       target.ID,
			TelegramChatID: target.EffectiveExternalID(),
			ChatType:       target.ChatType,
			Label:          target.Label(),
			Managed:        target.Managed,
			Role:           target.Role,
			Mode:           mode,
			Enabled:        enabled,
			Support:        report,
			Href:           targetPluginURL(acc.ID, target.ID, plugin.Key()),
		})
	}

	supportsAccount := plugins.SupportsScope(plugin, plugins.ScopeAccount)
	support := plugin.Evaluate(baseCapCtx)
	var schema schemaform.Schema
	values := map[string]any{}
	if supportsAccount {
		schema = plugin.Schema(baseCapCtx)
		values = schemaform.Hydrate(schema, accRow.ConfigJSON)
	}

	updatedAt := ""
	if accRow.ID != 0 {
		updatedAt = accRow.UpdatedAt.Format(time.RFC3339Nano)
	}

	component := plugin.CustomComponent()
	if component == "" {
		component = "Panel/PluginConfig"
	}

	pluginLabel := i18n.Text(r, plugin.Label())

	return p.Render(r, component, pluginLabel, inertia.Props{
		"account": accountContextOf(*acc, webhookBaseOf(r), baseCapCtx),
		"target":  nil,
		"plugin": pluginPageMeta{
			Key:             plugin.Key(),
			Label:           pluginLabel,
			Description:     i18n.Text(r, plugin.Description()),
			Category:        plugin.Category(),
			Icon:            plugin.Icon(),
			Scopes:          plugin.SupportedScopes(),
			SupportsAccount: supportsAccount,
			Support:         support,
			Mode:            models.BindingModeOverride,
			Enabled:         accRow.Enabled,
			Degraded:        accRow.Enabled && support.Level == plugins.SupportUnsupported,
			UpdatedAt:       updatedAt,
		},
		"schema":  schema,
		"values":  values,
		"targets": targetSummaries,
	})
}

func targetPluginPage(p *panel.Panel, r *web.Request) *web.Response {
	acc, denied := currentAccount(r)
	if denied != nil {
		return denied
	}

	pluginKey := r.URL.Query().Get("plugin")
	plugin, ok := plugins.Lookup(pluginKey)
	if !ok {
		return web.Abort(404)
	}

	targetID, err := strconv.ParseInt(r.URL.Query().Get("target"), 10, 64)
	if err != nil || targetID <= 0 {
		return web.Abort(404)
	}
	targets, err := model.Query[models.AccountTarget]().
		WhereEq("id", targetID).
		WhereEq("account_id", acc.ID).
		Get(r)
	if err != nil {
		return web.Fail(err)
	}
	if len(targets) == 0 {
		return web.Abort(404)
	}
	target := targets[0]

	capCtx, err := capabilities.LoadContext(r, *acc, &target)
	if err != nil {
		return web.Fail(err)
	}

	accRow, _, err := bindingRow(r, acc.ID, 0, plugin.Key())
	if err != nil {
		return web.Fail(err)
	}
	targetRow, hasTargetRow, err := bindingRow(r, acc.ID, target.ID, plugin.Key())
	if err != nil {
		return web.Fail(err)
	}

	supportsAccount := plugins.SupportsScope(plugin, plugins.ScopeAccount)
	mode := models.BindingModeOverride
	enabled := false
	storedConfig := ""
	updatedAt := ""

	if hasTargetRow {
		mode = targetRow.Mode
		enabled = targetRow.Enabled
		storedConfig = targetRow.ConfigJSON
		updatedAt = targetRow.UpdatedAt.Format(time.RFC3339Nano)
	} else if supportsAccount {
		mode = models.BindingModeInherit
		enabled = accRow.Enabled
		storedConfig = accRow.ConfigJSON
	}

	// When switching from Inherit to Override, seed the form with the account's
	// current default config so the operator starts from a known working state.
	if mode == models.BindingModeInherit && storedConfig == "" {
		storedConfig = accRow.ConfigJSON
	}

	schema := plugin.Schema(capCtx)
	values := schemaform.Hydrate(schema, storedConfig)

	component := plugin.CustomComponent()
	if component == "" {
		component = "Panel/PluginConfig"
	}

	pluginLabel := i18n.Text(r, plugin.Label())

	support := plugin.Evaluate(capCtx)

	return p.Render(r, component, pluginLabel+" · "+target.Label(), inertia.Props{
		"account": accountContextOf(*acc, webhookBaseOf(r), capCtx),
		"target": targetRefView{
			ID:             target.ID,
			TelegramChatID: target.EffectiveExternalID(),
			ChatType:       target.ChatType,
			Label:          target.Label(),
			Managed:        target.Managed,
			Role:           target.Role,
		},
		"plugin": pluginPageMeta{
			Key:             plugin.Key(),
			Label:           pluginLabel,
			Description:     i18n.Text(r, plugin.Description()),
			Category:        plugin.Category(),
			Icon:            plugin.Icon(),
			Scopes:          plugin.SupportedScopes(),
			SupportsAccount: supportsAccount,
			Support:         support,
			Mode:            mode,
			Enabled:         enabled,
			Degraded:        enabled && support.Level == plugins.SupportUnsupported,
			UpdatedAt:       updatedAt,
		},
		"schema":  schema,
		"values":  values,
		"targets": []pluginTargetSummaryView{},
	})
}

type savePluginForm struct {
	PluginKey string         `json:"plugin_key"`
	TargetID  *int64         `json:"target_id"`
	Mode      string         `json:"mode"`
	Enabled   bool           `json:"enabled"`
	Config    map[string]any `json:"config"`
}

func (f *savePluginForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.PluginKey, rule.Required))
}

func savePluginBinding(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}

	form, err := r.Validate[savePluginForm]()
	if err != nil {
		return web.Fail(err)
	}

	plugin, ok := plugins.Lookup(form.PluginKey)
	if !ok {
		return backError(r, accountPageURL("account_overview", acc.ID), i18n.Text(r, "Plugin not found"), i18n.Text(r, "Unknown plugin."))
	}

	var target *models.AccountTarget
	var targetKey int64
	fallback := accountPageURL(pluginPageKey(plugin.Key()), acc.ID)

	if form.TargetID != nil && *form.TargetID > 0 {
		rows, err := model.Query[models.AccountTarget]().
			WhereEq("id", *form.TargetID).
			WhereEq("account_id", acc.ID).
			Get(r)
		if err != nil {
			return web.Fail(err)
		}
		if len(rows) == 0 {
			return web.Abort(404)
		}
		target = &rows[0]
		targetKey = target.ID
		fallback = targetPluginURL(acc.ID, target.ID, plugin.Key())
	} else if !plugins.SupportsScope(plugin, plugins.ScopeAccount) {
		return backError(r, fallback, i18n.Text(r, "Target required"), i18n.Text(r, "This plugin must be configured on a specific target."))
	}

	mode := form.Mode
	if target == nil {
		mode = models.BindingModeOverride
	} else {
		switch mode {
		case models.BindingModeInherit:
			if !plugins.SupportsScope(plugin, plugins.ScopeAccount) {
				mode = models.BindingModeOverride
			}
		case models.BindingModeDisabled, models.BindingModeOverride:
		default:
			mode = models.BindingModeOverride
		}
	}

	capCtx, err := capabilities.LoadContext(r, *acc, target)
	if err != nil {
		return web.Fail(err)
	}
	report := plugin.Evaluate(capCtx)
	if mode == models.BindingModeOverride && form.Enabled && report.Level == plugins.SupportUnsupported {
		reason := report.Summary
		if len(report.Missing) > 0 {
			reason = report.Missing[0]
		}

		return backError(r, fallback, i18n.Text(r, "Plugin unsupported"), reason)
	}

	existing, found, err := bindingRow(r, acc.ID, targetKey, plugin.Key())
	if err != nil {
		return web.Fail(err)
	}

	var validatedRaw json.RawMessage
	if mode == models.BindingModeOverride {
		rawConfig := json.RawMessage("{}")
		if form.Config != nil {
			encoded, err := json.Marshal(form.Config)
			if err != nil {
				return backError(r, fallback, i18n.Text(r, "Configuration not saved"), i18n.Text(r, "Invalid configuration payload."))
			}
			rawConfig = encoded
		}
		var prevRaw json.RawMessage
		if found {
			prevRaw = json.RawMessage(existing.ConfigJSON)
		}
		validatedRaw, err = plugin.Validate(capCtx, rawConfig, prevRaw)
		if err != nil {
			return backError(r, fallback, i18n.Text(r, "Configuration not saved"), err.Error())
		}
	} else {
		if found && existing.ConfigJSON != "" {
			validatedRaw = json.RawMessage(existing.ConfigJSON)
		} else {
			validatedRaw = json.RawMessage("{}")
		}
	}

	if err := db.Transaction(r, func(ctx context.Context) error {
		saved := models.PluginBinding{
			AccountID:     acc.ID,
			TargetKey:     targetKey,
			PluginKey:     plugin.Key(),
			Mode:          mode,
			Enabled:       mode == models.BindingModeOverride && form.Enabled,
			SchemaVersion: plugin.SchemaVersion(),
			ConfigJSON:    string(validatedRaw),
		}
		if target != nil {
			saved.TargetID = new(target.ID)
		}

		if found {
			saved.ID = existing.ID
			saved.CreatedAt = existing.CreatedAt
			if err := model.Save(ctx, &saved); err != nil {
				return err
			}
		} else if err := model.Create(ctx, &saved); err != nil {
			return err
		}

		if err := actions.SyncBindingSchedules(ctx, saved); err != nil {
			return err
		}

		if !saved.Enabled {
			var cancelTargetID *int64
			if target != nil {
				cancelTargetID = new(target.ID)
			}
			if err := actions.CancelPendingForPlugin(ctx, acc.ID, cancelTargetID, plugin.Key()); err != nil {
				return err
			}
		}

		return nil
	}); err != nil {
		return web.Fail(err)
	}

	return backWith(r, fallback, i18n.Text(r, "Plugin settings saved"))
}
