package admin

import (
	"strconv"
	"strings"

	"github.com/eslizn/telegram/panel"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/capabilities"
	"app/i18n"
	"app/models"
	"app/plugins"
)

type targetPluginStatusView struct {
	Key     string               `json:"key"`
	Label   string               `json:"label"`
	Enabled bool                 `json:"enabled"`
	Mode    string               `json:"mode"`
	Support plugins.SupportLevel `json:"support"`
	Href    string               `json:"href"`
}

type targetView struct {
	ID             int64                    `json:"id"`
	TelegramChatID string                   `json:"telegram_chat_id"`
	ChatType       string                   `json:"chat_type"`
	Title          string                   `json:"title"`
	Username       string                   `json:"username"`
	Label          string                   `json:"label"`
	Managed        bool                     `json:"managed"`
	Role           string                   `json:"role"`
	Active         bool                     `json:"active"`
	Permissions    models.TargetPermissions `json:"permissions"`
	LastSyncedAt   string                   `json:"last_synced_at"`
	Plugins        []targetPluginStatusView `json:"plugins"`
}

func targetsNavBadge(r *web.Request) string {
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
	count, err := model.Query[models.AccountTarget]().
		WhereEq("account_id", acc.ID).
		WhereEq("managed", true).
		Count(r)
	if err != nil || count == 0 {
		return ""
	}

	return strconv.Itoa(count)
}

func targetPluginURL(accountID, targetID int64, pluginKey string) string {
	return "/target_plugin?account=" + strconv.FormatInt(accountID, 10) +
		"&target=" + strconv.FormatInt(targetID, 10) +
		"&plugin=" + pluginKey
}

func accountTargetsPage(p *panel.Panel, r *web.Request) *web.Response {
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
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	type bindingKey struct {
		targetKey int64
		pluginKey string
	}
	byKey := make(map[bindingKey]models.PluginBinding, len(bindings))
	for _, b := range bindings {
		byKey[bindingKey{targetKey: b.TargetKey, pluginKey: b.PluginKey}] = b
	}

	allPlugins := plugins.All()
	views := make([]targetView, 0, len(targets))
	for i := range targets {
		target := targets[i]
		targetCapCtx := capabilities.ResolveForLocale(baseCapCtx.Locale, *acc, &target, baseCapCtx.OwnerBots, baseCapCtx.OwnerTargets, baseCapCtx.MediaBridgeMaxMB)

		pluginStatuses := make([]targetPluginStatusView, 0, len(allPlugins))
		for _, plugin := range allPlugins {
			report := plugin.Evaluate(targetCapCtx)
			mode := models.BindingModeInherit
			enabled := false
			if row, ok := byKey[bindingKey{targetKey: target.ID, pluginKey: plugin.Key()}]; ok {
				mode = row.Mode
				if row.Mode == models.BindingModeOverride {
					enabled = row.Enabled
				}
			} else if !plugins.SupportsScope(plugin, plugins.ScopeAccount) {
				mode = models.BindingModeOverride
			}
			if mode == models.BindingModeInherit && plugins.SupportsScope(plugin, plugins.ScopeAccount) {
				if accRow, ok := byKey[bindingKey{targetKey: 0, pluginKey: plugin.Key()}]; ok {
					enabled = accRow.Enabled
				}
			}

			pluginStatuses = append(pluginStatuses, targetPluginStatusView{
				Key:     plugin.Key(),
				Label:   i18n.Text(r, plugin.Label()),
				Enabled: enabled,
				Mode:    mode,
				Support: report.Level,
				Href:    targetPluginURL(acc.ID, target.ID, plugin.Key()),
			})
		}

		synced := ""
		if target.LastSyncedAt != nil {
			synced = target.LastSyncedAt.Format("2006-01-02 15:04")
		}

		views = append(views, targetView{
			ID:             target.ID,
			TelegramChatID: strconv.FormatInt(target.TelegramChatID, 10),
			ChatType:       target.ChatType,
			Title:          target.Title,
			Username:       target.Username,
			Label:          target.Label(),
			Managed:        target.Managed,
			Role:           target.Role,
			Active:         target.IsActiveMembership(),
			Permissions:    target.Permissions(),
			LastSyncedAt:   synced,
			Plugins:        pluginStatuses,
		})
	}

	return p.Render(r, "Panel/AccountTargets", "Targets", inertia.Props{
		"account": accountContextOf(*acc, webhookBaseOf(r), baseCapCtx),
		"targets": views,
	})
}

func ownedTarget(r *web.Request) (*models.Account, *models.AccountTarget, *web.Response) {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return nil, nil, denied
	}

	targetID, err := strconv.ParseInt(r.PathValue("target"), 10, 64)
	if err != nil || targetID <= 0 {
		return nil, nil, web.Abort(404)
	}

	rows, err := model.Query[models.AccountTarget]().
		WhereEq("id", targetID).
		WhereEq("account_id", acc.ID).
		Get(r)
	if err != nil {
		return nil, nil, web.Fail(err)
	}
	if len(rows) == 0 {
		return nil, nil, web.Abort(404)
	}

	return acc, &rows[0], nil
}

type syncTargetForm struct {
	ChatRef string `json:"chat_ref"`
}

func (f *syncTargetForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.ChatRef, rule.Required))
}

func syncTarget(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	fallback := accountPageURL("account_targets", acc.ID)

	form, err := r.Validate[syncTargetForm]()
	if err != nil {
		return web.Fail(err)
	}

	target, err := actions.SyncBotTarget(r, acc, strings.TrimSpace(form.ChatRef))
	if err != nil {
		return backError(r, fallback, i18n.Text(r, "Could not sync target"), err.Error())
	}

	return backWith(r, fallback, i18n.Format(r, "Synced %s", target.Label()))
}

func refreshTarget(r *web.Request) *web.Response {
	acc, target, denied := ownedTarget(r)
	if denied != nil {
		return denied
	}
	fallback := accountPageURL("account_targets", acc.ID)

	if err := actions.RefreshBotTarget(r, acc, target); err != nil {
		return backError(r, fallback, i18n.Text(r, "Could not refresh target"), err.Error())
	}

	return backWith(r, fallback, i18n.Text(r, "Permissions refreshed"))
}

type managedForm struct {
	Managed bool `json:"managed"`
}

func setTargetManaged(r *web.Request) *web.Response {
	acc, target, denied := ownedTarget(r)
	if denied != nil {
		return denied
	}
	fallback := accountPageURL("account_targets", acc.ID)

	form, err := r.Bind[managedForm]()
	if err != nil {
		return web.Fail(err)
	}

	if err := actions.SetTargetManaged(r, target, form.Managed); err != nil {
		return backError(r, fallback, i18n.Text(r, "Target state unchanged"), err.Error())
	}
	if form.Managed {
		return backWith(r, fallback, i18n.Text(r, "Target enabled for plugins"))
	}

	return backWith(r, fallback, i18n.Text(r, "Target paused"))
}
