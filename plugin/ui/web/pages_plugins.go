package web

import (
	"fmt"
	"strings"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/ui"
)

var gojaTemplates = map[string]struct {
	Name        string
	Permissions []domain.PluginPermission
	Source      string
}{
	"auto-reply": {
		Name:        "Keyword Auto-Reply Bot",
		Permissions: []domain.PluginPermission{domain.PluginPermissionReadEvents, domain.PluginPermissionSendMessages, domain.PluginPermissionKVStorage},
		Source: `// Auto-reply template (actor queue + ReentrancyGuard safe)
export default function setup(ctx) {
  ctx.events.on("message.received", function(ev) {
    if (ev.payload && ev.payload.text === "/ping") {
      var n = Number(ctx.kv.get("count") || "0") + 1;
      ctx.kv.set("count", String(n));
      ctx.accounts.sendMessage({
        account_id: ev.account_id,
        target_id: ev.target_id,
        idempotency_key: "pong:" + ev.event_id,
        kind: "text",
        text: "pong (#" + n + ")"
      });
    }
  });
}`,
	},
	"waterfall": {
		Name:        "Outbound Waterfall Compliance Hook",
		Permissions: []domain.PluginPermission{domain.PluginPermissionHooks},
		Source: `// Synchronous Waterfall hook template (no external I/O)
export default function setup(ctx) {
  ctx.hooks.onOutboundSend(function(req) {
    if (req.text && req.text.indexOf("FORBIDDEN") >= 0) {
      throw new Error("blocked by compliance policy");
    }
    return req;
  });
}`,
	},
	"cron": {
		Name:        "Scheduled Digest Cron Plugin",
		Permissions: []domain.PluginPermission{domain.PluginPermissionCron, domain.PluginPermissionKVStorage, domain.PluginPermissionUI},
		Source: `// Scope-reversible Cron + SDUI dashboard widget template
export default function setup(ctx) {
  ctx.cron.add("0 * * * *", function() {
    var runs = Number(ctx.kv.get("runs") || "0") + 1;
    ctx.kv.set("runs", String(runs));
  });
  ctx.ui.registerSlot("dashboard.widgets", {
    id: "cron-digest-stat",
    order: 50,
    render: function() {
      return { type: "stat_metric", label: "Hourly Runs", value: ctx.kv.get("runs") || "0" };
    }
  });
}`,
	},
	"custom-provider": {
		Name:        "Custom Lightweight Goja Provider",
		Permissions: []domain.PluginPermission{domain.PluginPermissionProvider, domain.PluginPermissionHTTPOutbound},
		Source: `// Custom goja.<plugin_id> Provider template (requires allowed_hosts for HTTP)
export default function setup(ctx) {
  ctx.provider.register({
    display_name: "Custom Webhook Platform",
    capabilities: ["messaging.send_text"],
    onSendMessage: function(req) {
      return { message_id: "custom-" + Date.now(), text: req.text };
    }
  });
}`,
	},
}

func (s *Server) registerPluginsPageAndActions() {
	s.root.Effect(s.registry.RegisterPage(ui.PageSpec{
		ID:       "plugins",
		Path:     "/plugins",
		Group:    "menu",
		Title:    ui.T("ui.nav.plugins"),
		Icon:     "plugin",
		Order:    50,
		PluginID: "ui.web",
		Render:   s.renderPluginsPage,
	}))

	actions := map[string]ui.ActionHandler{
		"builtin-toggle": s.actionBuiltinPluginToggle,
		"goja-new-modal": s.actionGojaNewModal,
		"goja-edit":      s.actionGojaEditModal,
		"goja-validate":  s.actionGojaValidate,
		"goja-save":      s.actionGojaSave,
		"goja-toggle":    s.actionGojaToggle,
		"goja-delete":    s.actionGojaDelete,
		"goja-inspect":   s.actionGojaInspectDrawer,
		"goja-kv-set":    s.actionGojaKVSet,
		"goja-kv-del":    s.actionGojaKVDelete,
	}
	for name, fn := range actions {
		s.root.Effect(s.registry.RegisterAction("plugins", name, fn))
	}
}

func (s *Server) renderPluginsPage(req *ui.Request) (ui.Node, error) {
	ctx := req.Context()

	// 1. Built-in Go Management Plugins section.
	var builtinRows [][]ui.TableCell
	if s.builtinPlugins != nil {
		for _, st := range s.builtinPlugins.List() {
			tone := "gray"
			statusText := s.catalog.T(req.Locale, "ui.common.disabled", nil)
			btnLabel := ui.T("ui.common.enable")
			if st.Enabled {
				tone = "success"
				statusText = s.catalog.T(req.Locale, "ui.common.active", nil)
				btnLabel = ui.T("ui.common.disable")
			}
			badge := ui.Badge(ui.S(statusText), tone, "light")
			toggleBtn := ui.ActionButton(btnLabel, "outline", ui.ActionRef{
				Plugin: "plugins",
				Action: "builtin-toggle",
				Params: map[string]string{"plugin_id": st.ID},
			})
			builtinRows = append(builtinRows, []ui.TableCell{
				{Text: st.ID, Subtitle: st.Name, Code: true},
				{Text: st.Description},
				{Node: &badge},
				{Node: &toggleBtn},
			})
		}
	}
	builtinCard := ui.Card(ui.T("ui.plugins.builtin"), ui.Node{
		Kind: ui.KindTable,
		Columns: []ui.TableCol{
			{Key: "id", Label: ui.S("Plugin ID")},
			{Key: "desc", Label: ui.S("Description")},
			{Key: "status", Label: ui.T("ui.common.status")},
			{Key: "act", Label: ui.T("ui.common.actions")},
		},
		Rows: builtinRows,
	})

	// 2. Goja Runtime Script Plugins section.
	var gojaRecords []domain.PluginRecord
	if s.store != nil {
		gojaRecords, _ = s.store.ListPlugins(ctx, storage.PluginFilter{Kind: domain.PluginKindJS})
	}

	gojaHeaderActions := []ui.Node{
		ui.ActionButton(ui.T("ui.plugins.new_goja"), "primary", ui.ActionRef{
			Plugin: "plugins",
			Action: "goja-new-modal",
			Params: map[string]string{"template": "auto-reply"},
			Target: "#ui-overlay",
		}),
	}

	var gojaRows [][]ui.TableCell
	for _, rec := range gojaRecords {
		tone := "gray"
		statusText := s.catalog.T(req.Locale, "ui.common.disabled", nil)
		toggleLabel := ui.T("ui.common.enable")
		if rec.Enabled {
			tone = "success"
			statusText = s.catalog.T(req.Locale, "ui.common.active", nil)
			toggleLabel = ui.T("ui.common.disable")
		}
		if s.scriptRuntime != nil {
			if rtState, ok := s.scriptRuntime.State(rec.PluginID); ok && rtState.LastError != "" {
				tone = "error"
				statusText = "error"
			}
		}
		if rec.LastError != "" {
			tone = "error"
			statusText = "error"
		}
		stBadge := ui.Badge(ui.S(statusText), tone, "light")
		permNode := ui.PermissionBadges(ui.S(""), buildPermissionBadgeItems(rec.Permissions))

		actStack := ui.Stack("row", 2,
			ui.ActionButton(toggleLabel, "outline", ui.ActionRef{
				Plugin: "plugins", Action: "goja-toggle", Params: map[string]string{"plugin_id": rec.PluginID},
			}),
			ui.ActionButton(ui.T("ui.common.inspect"), "outline", ui.ActionRef{
				Plugin: "plugins", Action: "goja-inspect", Params: map[string]string{"plugin_id": rec.PluginID}, Target: "#ui-overlay",
			}),
			ui.ActionButton(ui.T("ui.common.edit"), "outline", ui.ActionRef{
				Plugin: "plugins", Action: "goja-edit", Params: map[string]string{"plugin_id": rec.PluginID}, Target: "#ui-overlay",
			}),
			ui.ActionButton(ui.T("ui.common.delete"), "danger", ui.ActionRef{
				Plugin: "plugins", Action: "goja-delete", Params: map[string]string{"plugin_id": rec.PluginID},
			}),
		)

		gojaRows = append(gojaRows, []ui.TableCell{
			{Text: rec.PluginID, Subtitle: rec.Name, Code: true},
			{Node: &stBadge},
			{Node: &permNode},
			{Node: &actStack},
		})
	}

	var gojaBody ui.Node
	if len(gojaRows) == 0 {
		gojaBody = ui.Node{
			Kind:        ui.KindEmptyState,
			Icon:        "code",
			Title:       ui.T("ui.plugins.goja"),
			Description: ui.S("Create a sandboxed Goja JavaScript plugin from a starter template."),
			Actions:     gojaHeaderActions,
		}
	} else {
		gojaBody = ui.Node{
			Kind: ui.KindTable,
			Columns: []ui.TableCol{
				{Key: "id", Label: ui.S("Plugin ID")},
				{Key: "status", Label: ui.T("ui.common.status")},
				{Key: "perms", Label: ui.T("ui.plugins.permissions")},
				{Key: "act", Label: ui.T("ui.common.actions")},
			},
			Rows: gojaRows,
		}
	}

	gojaCard := ui.Node{
		Kind:    ui.KindCard,
		Title:   ui.T("ui.plugins.goja"),
		Actions: gojaHeaderActions,
		Body:    []ui.Node{gojaBody},
	}

	return ui.Stack("col", 6, builtinCard, gojaCard), nil
}

func (s *Server) actionBuiltinPluginToggle(req *ui.Request) (ui.ActionResponse, error) {
	if s.builtinPlugins == nil {
		return ui.ActionResponse{}, fmt.Errorf("builtin plugin registry unavailable")
	}
	id := strings.TrimSpace(req.Form["plugin_id"])
	if s.builtinPlugins.IsEnabled(id) {
		if err := s.builtinPlugins.Disable(id); err != nil {
			return ui.ActionResponse{}, err
		}
	} else {
		if err := s.builtinPlugins.Enable(id, nil); err != nil {
			return ui.ActionResponse{}, err
		}
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/plugins",
		ToastMsg:    ui.S("Updated built-in plugin " + id),
		Tone:        "success",
	}, nil
}

func (s *Server) actionGojaNewModal(req *ui.Request) (ui.ActionResponse, error) {
	tplKey := strings.TrimSpace(req.Form["template"])
	if _, ok := gojaTemplates[tplKey]; !ok {
		tplKey = "auto-reply"
	}
	tpl := gojaTemplates[tplKey]
	return s.buildGojaEditorModal(domain.PluginRecord{
		PluginID:    "my-" + tplKey,
		Name:        tpl.Name,
		Kind:        domain.PluginKindJS,
		Enabled:     true,
		Permissions: tpl.Permissions,
		SourceCode:  tpl.Source,
	}, tplKey), nil
}

func (s *Server) actionGojaEditModal(req *ui.Request) (ui.ActionResponse, error) {
	if s.store == nil {
		return ui.ActionResponse{}, fmt.Errorf("storage unavailable")
	}
	id := strings.TrimSpace(req.Form["plugin_id"])
	rec, err := s.store.GetPlugin(req.Context(), id)
	if err != nil {
		return ui.ActionResponse{}, err
	}
	return s.buildGojaEditorModal(rec, ""), nil
}

func (s *Server) buildGojaEditorModal(rec domain.PluginRecord, tplKey string) ui.ActionResponse {
	permStrs := make([]string, 0, len(rec.Permissions))
	for _, p := range rec.Permissions {
		permStrs = append(permStrs, string(p))
	}
	tplBar := ui.Stack("row", 2,
		ui.ActionButton(ui.S("auto-reply"), "outline", ui.ActionRef{Plugin: "plugins", Action: "goja-new-modal", Params: map[string]string{"template": "auto-reply"}, Target: "#ui-overlay"}),
		ui.ActionButton(ui.S("waterfall"), "outline", ui.ActionRef{Plugin: "plugins", Action: "goja-new-modal", Params: map[string]string{"template": "waterfall"}, Target: "#ui-overlay"}),
		ui.ActionButton(ui.S("cron"), "outline", ui.ActionRef{Plugin: "plugins", Action: "goja-new-modal", Params: map[string]string{"template": "cron"}, Target: "#ui-overlay"}),
		ui.ActionButton(ui.S("custom-provider"), "outline", ui.ActionRef{Plugin: "plugins", Action: "goja-new-modal", Params: map[string]string{"template": "custom-provider"}, Target: "#ui-overlay"}),
	)

	validateBtn := ui.ActionButton(ui.T("ui.common.validate"), "outline", ui.ActionRef{
		Plugin:  "plugins",
		Action:  "goja-validate",
		Include: "#goja-plugin-form",
		Target:  "#ui-overlay",
	})

	form := ui.Node{
		Kind: ui.KindForm,
		ID:   "goja-plugin-form",
		Fields: []ui.Node{
			{Kind: ui.KindInput, FieldName: "plugin_id", Label: ui.S("Plugin ID"), Value: rec.PluginID, Required: true},
			{Kind: ui.KindInput, FieldName: "name", Label: ui.S("Name"), Value: rec.Name},
			{Kind: ui.KindInput, FieldName: "permissions", Label: ui.T("ui.plugins.permissions"), Value: strings.Join(permStrs, ", "), Placeholder: ui.S("read_events, send_messages, kv_storage, ui, hooks, cron, http_outbound, provider")},
			{Kind: ui.KindInput, FieldName: "allowed_hosts", Label: ui.S("Allowed Hosts (for http_outbound)"), Value: strings.Join(rec.AllowedHosts, ", "), Placeholder: ui.S("api.example.com, *.example.org")},
			{Kind: ui.KindToggle, FieldName: "enabled", Label: ui.T("ui.common.enable"), Checked: rec.Enabled},
			{Kind: ui.KindTextarea, FieldName: "source_code", Label: ui.S("JavaScript Source"), Value: rec.SourceCode, RowsCount: 12, Required: true},
		},
		SubmitLabel: ui.T("ui.common.save"),
		Action: &ui.ActionRef{
			Plugin: "plugins",
			Action: "goja-save",
			Target: "#ui-overlay",
		},
	}

	title := ui.T("ui.plugins.new_goja")
	if tplKey == "" && rec.PluginID != "" {
		title = ui.S("Edit Goja Plugin — " + rec.PluginID)
	}
	modal := ui.Node{
		Kind:    ui.KindModal,
		Title:   title,
		Actions: []ui.Node{validateBtn},
		Body:    []ui.Node{tplBar, form},
	}
	return ui.ActionResponse{Type: ui.ResponseModal, Node: &modal}
}

func parseGojaFormRecord(form map[string]string) domain.PluginRecord {
	var perms []domain.PluginPermission
	for _, raw := range strings.Split(form["permissions"], ",") {
		if p := domain.PluginPermission(strings.TrimSpace(raw)); p != "" {
			perms = append(perms, p)
		}
	}
	var hosts []string
	for _, raw := range strings.Split(form["allowed_hosts"], ",") {
		if h := strings.TrimSpace(raw); h != "" {
			hosts = append(hosts, h)
		}
	}
	id := strings.TrimSpace(form["plugin_id"])
	name := strings.TrimSpace(form["name"])
	if name == "" {
		name = id
	}
	return domain.PluginRecord{
		PluginID:     id,
		Name:         name,
		Kind:         domain.PluginKindJS,
		Enabled:      parseBoolForm(form["enabled"]),
		Permissions:  perms,
		AllowedHosts: hosts,
		SourceCode:   form["source_code"],
	}
}

func (s *Server) actionGojaValidate(req *ui.Request) (ui.ActionResponse, error) {
	rec := parseGojaFormRecord(req.Form)
	if err := script.ValidatePermissions(rec.Permissions, rec.AllowedHosts); err != nil {
		return ui.ActionResponse{
			Type:     ui.ResponseToast,
			ToastMsg: ui.S("Validation failed: " + err.Error()),
			Tone:     "error",
		}, nil
	}
	if s.scriptRuntime != nil {
		res, err := s.scriptRuntime.Validate(req.Context(), rec)
		if err != nil {
			return ui.ActionResponse{
				Type:     ui.ResponseToast,
				ToastMsg: ui.S("Validation error: " + err.Error()),
				Tone:     "error",
			}, nil
		}
		if !res.Valid {
			msgs := make([]string, 0, len(res.Diagnostics))
			for _, d := range res.Diagnostics {
				msgs = append(msgs, fmt.Sprintf("[%s] %s", d.Severity, d.Message))
			}
			return ui.ActionResponse{
				Type:     ui.ResponseToast,
				ToastMsg: ui.S("Validation failed: " + strings.Join(msgs, "; ")),
				Tone:     "error",
			}, nil
		}
	}
	return ui.ActionResponse{
		Type:     ui.ResponseToast,
		ToastMsg: ui.T("ui.plugins.validated_ok"),
		Tone:     "success",
	}, nil
}

func (s *Server) actionGojaSave(req *ui.Request) (ui.ActionResponse, error) {
	if s.store == nil {
		return ui.ActionResponse{}, fmt.Errorf("storage unavailable")
	}
	rec := parseGojaFormRecord(req.Form)
	if rec.PluginID == "" {
		return ui.ActionResponse{}, fmt.Errorf("plugin_id is required")
	}
	if err := script.ValidatePermissions(rec.Permissions, rec.AllowedHosts); err != nil {
		return ui.ActionResponse{}, err
	}
	now := s.now()
	if existing, err := s.store.GetPlugin(req.Context(), rec.PluginID); err == nil {
		rec.CreatedAt = existing.CreatedAt
	} else {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now

	if s.scriptRuntime != nil {
		res, err := s.scriptRuntime.Validate(req.Context(), rec)
		if err != nil {
			return ui.ActionResponse{}, err
		}
		if !res.Valid {
			msgs := make([]string, 0, len(res.Diagnostics))
			for _, d := range res.Diagnostics {
				msgs = append(msgs, d.Message)
			}
			return ui.ActionResponse{}, fmt.Errorf("plugin validation failed: %s", strings.Join(msgs, "; "))
		}
	}

	if err := s.store.SavePlugin(req.Context(), rec); err != nil {
		return ui.ActionResponse{}, err
	}

	if s.scriptRuntime != nil {
		if rec.Enabled && s.eng != nil {
			if _, err := s.scriptRuntime.Load(req.Context(), s.root, rec, s.eng); err != nil {
				rec.LastError = err.Error()
				_ = s.store.SavePlugin(req.Context(), rec)
				return ui.ActionResponse{}, err
			}
		} else {
			_ = s.scriptRuntime.Unload(req.Context(), rec.PluginID)
		}
	}

	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/plugins",
		ToastMsg:    ui.T("ui.plugins.saved"),
		Tone:        "success",
	}, nil
}

func (s *Server) actionGojaToggle(req *ui.Request) (ui.ActionResponse, error) {
	if s.store == nil {
		return ui.ActionResponse{}, fmt.Errorf("storage unavailable")
	}
	id := strings.TrimSpace(req.Form["plugin_id"])
	rec, err := s.store.GetPlugin(req.Context(), id)
	if err != nil {
		return ui.ActionResponse{}, err
	}
	rec.Enabled = !rec.Enabled
	rec.UpdatedAt = s.now()
	rec.LastError = ""
	if err := s.store.SavePlugin(req.Context(), rec); err != nil {
		return ui.ActionResponse{}, err
	}
	if s.scriptRuntime != nil {
		if rec.Enabled && s.eng != nil {
			if _, err := s.scriptRuntime.Load(req.Context(), s.root, rec, s.eng); err != nil {
				rec.LastError = err.Error()
				_ = s.store.SavePlugin(req.Context(), rec)
				return ui.ActionResponse{}, err
			}
		} else {
			_ = s.scriptRuntime.Unload(req.Context(), rec.PluginID)
		}
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/plugins",
		ToastMsg:    ui.S("Updated plugin " + id),
		Tone:        "success",
	}, nil
}

func (s *Server) actionGojaDelete(req *ui.Request) (ui.ActionResponse, error) {
	if s.store == nil {
		return ui.ActionResponse{}, fmt.Errorf("storage unavailable")
	}
	id := strings.TrimSpace(req.Form["plugin_id"])
	if s.scriptRuntime != nil {
		_ = s.scriptRuntime.Unload(req.Context(), id)
	}
	if err := s.store.DeletePlugin(req.Context(), id); err != nil {
		return ui.ActionResponse{}, err
	}
	_ = s.store.PurgePluginKV(req.Context(), id)
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/plugins",
		ToastMsg:    ui.S("Deleted plugin " + id),
		Tone:        "info",
	}, nil
}

func (s *Server) actionGojaInspectDrawer(req *ui.Request) (ui.ActionResponse, error) {
	if s.store == nil {
		return ui.ActionResponse{}, fmt.Errorf("storage unavailable")
	}
	ctx := req.Context()
	id := strings.TrimSpace(req.Form["plugin_id"])
	rec, err := s.store.GetPlugin(ctx, id)
	if err != nil {
		return ui.ActionResponse{}, err
	}

	descItems := []ui.DescItem{
		{Label: ui.S("Plugin ID"), Value: rec.PluginID},
		{Label: ui.S("Enabled"), Value: fmt.Sprintf("%v", rec.Enabled)},
	}
	var logLines []string
	if s.scriptRuntime != nil {
		if st, ok := s.scriptRuntime.State(id); ok {
			descItems = append(descItems,
				ui.DescItem{Label: ui.S("Running"), Value: fmt.Sprintf("%v", st.Running)},
				ui.DescItem{Label: ui.S("Queue Depth"), Value: fmt.Sprintf("%d", st.EventQueueDepth)},
				ui.DescItem{Label: ui.S("Dropped Events"), Value: fmt.Sprintf("%d", st.DroppedEvents)},
				ui.DescItem{Label: ui.S("Hooks / Crons"), Value: fmt.Sprintf("%d / %d", st.HookCount, st.CronCount)},
			)
			if st.LastError != "" {
				descItems = append(descItems, ui.DescItem{Label: ui.S("Last Error"), Value: st.LastError})
			}
		}
		for _, entry := range s.scriptRuntime.Logs(id, "", 0, 64) {
			logLines = append(logLines, fmt.Sprintf("[%s] [%s] %s", entry.Timestamp.Format("15:04:05"), entry.Level, entry.Message))
		}
	}
	if rec.LastError != "" {
		descItems = append(descItems, ui.DescItem{Label: ui.S("Stored Error"), Value: rec.LastError})
	}
	logsText := "(no logs yet)"
	if len(logLines) > 0 {
		logsText = strings.Join(logLines, "\n")
	}

	kvEntries, _ := s.store.ListPluginKV(ctx, id, "", 50)
	kvRows := make([][]ui.TableCell, 0, len(kvEntries))
	for _, kv := range kvEntries {
		delBtn := ui.ActionButton(ui.T("ui.common.delete"), "danger", ui.ActionRef{
			Plugin: "plugins", Action: "goja-kv-del", Params: map[string]string{"plugin_id": id, "key": kv.Key}, Target: "#ui-overlay",
		})
		kvRows = append(kvRows, []ui.TableCell{
			{Text: kv.Key, Code: true},
			{Text: kv.ValueJSON, Code: true},
			{Node: &delBtn},
		})
	}

	kvAddForm := ui.Node{
		Kind: ui.KindForm,
		Fields: []ui.Node{
			{Kind: ui.KindInput, FieldName: "key", Label: ui.S("KV Key"), Required: true},
			{Kind: ui.KindInput, FieldName: "value_json", Label: ui.S("Value (JSON)"), Value: `""`, Required: true},
		},
		SubmitLabel: ui.T("ui.common.save"),
		Action: &ui.ActionRef{
			Plugin: "plugins",
			Action: "goja-kv-set",
			Params: map[string]string{"plugin_id": id},
			Target: "#ui-overlay",
		},
	}

	body := []ui.Node{
		{Kind: ui.KindDescriptions, DescItems: descItems},
		ui.PermissionBadges(ui.T("ui.plugins.permissions"), buildPermissionBadgeItems(rec.Permissions)),
		ui.CodeBlock("log", ui.T("ui.plugins.logs"), logsText),
		ui.Card(ui.T("ui.plugins.kv"),
			ui.Node{
				Kind: ui.KindTable,
				Columns: []ui.TableCol{
					{Key: "k", Label: ui.S("Key")},
					{Key: "v", Label: ui.S("Value JSON")},
					{Key: "a", Label: ui.T("ui.common.actions")},
				},
				Rows: kvRows,
			},
			kvAddForm,
		),
	}
	if extra := s.renderSlotNodes(req, ui.SlotPluginInspect); len(extra) > 0 {
		body = append(body, extra...)
	}

	drawer := ui.Node{
		Kind:  ui.KindDrawer,
		Title: ui.S(id + " — " + s.catalog.T(req.Locale, "ui.plugins.inspect_drawer", nil)),
		Body:  body,
	}
	return ui.ActionResponse{Type: ui.ResponseDrawer, Node: &drawer}, nil
}

func (s *Server) actionGojaKVSet(req *ui.Request) (ui.ActionResponse, error) {
	if s.store == nil {
		return ui.ActionResponse{}, fmt.Errorf("storage unavailable")
	}
	id := strings.TrimSpace(req.Form["plugin_id"])
	key := strings.TrimSpace(req.Form["key"])
	val := req.Form["value_json"]
	if _, err := s.store.SetPluginKV(req.Context(), id, key, val, s.now()); err != nil {
		return ui.ActionResponse{}, err
	}
	return s.actionGojaInspectDrawer(req)
}

func (s *Server) actionGojaKVDelete(req *ui.Request) (ui.ActionResponse, error) {
	if s.store == nil {
		return ui.ActionResponse{}, fmt.Errorf("storage unavailable")
	}
	id := strings.TrimSpace(req.Form["plugin_id"])
	key := strings.TrimSpace(req.Form["key"])
	if err := s.store.DeletePluginKV(req.Context(), id, key); err != nil {
		return ui.ActionResponse{}, err
	}
	return s.actionGojaInspectDrawer(req)
}

func buildPermissionBadgeItems(perms []domain.PluginPermission) []ui.PermissionBadgeItem {
	items := make([]ui.PermissionBadgeItem, 0, len(perms))
	for _, p := range perms {
		sensitive := p == domain.PluginPermissionSendMessages ||
			p == domain.PluginPermissionPublishContent ||
			p == domain.PluginPermissionManageAccounts ||
			p == domain.PluginPermissionHTTPOutbound
		items = append(items, ui.PermissionBadgeItem{
			Permission: string(p),
			Label:      ui.S(string(p)),
			Granted:    true,
			Sensitive:  sensitive,
		})
	}
	return items
}
