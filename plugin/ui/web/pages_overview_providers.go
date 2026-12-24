package web

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/ui"
)

func (s *Server) registerOverviewAndProviders() {
	s.root.Effect(s.registry.RegisterPage(ui.PageSpec{
		ID:       "overview",
		Path:     "/",
		Group:    "menu",
		Title:    ui.T("ui.nav.overview"),
		Icon:     "dashboard",
		Order:    10,
		PluginID: "ui.web",
		Render:   s.renderOverviewPage,
	}))

	s.root.Effect(s.registry.RegisterPage(ui.PageSpec{
		ID:       "providers",
		Path:     "/providers",
		Group:    "menu",
		Title:    ui.T("ui.nav.providers"),
		Icon:     "plug",
		Order:    20,
		PluginID: "ui.web",
		Render:   s.renderProvidersPage,
	}))

	s.root.Effect(s.registry.RegisterAction("providers", "preview-schema", s.actionPreviewProviderSchema))
}

func (s *Server) renderOverviewPage(req *ui.Request) (ui.Node, error) {
	ctx := req.Context()
	var accounts []domain.Account
	if s.eng != nil {
		accounts, _ = s.eng.ListAccounts(ctx, storage.AccountFilter{})
	}
	var providersCount int
	if s.eng != nil {
		providersCount = len(s.eng.ListProviders(engine.ProviderFilter{}))
	}
	var remoteNodes []domain.RemoteNodeInfo
	if s.store != nil {
		remoteNodes, _ = s.store.ListRemoteNodes(ctx, storage.RemoteNodeFilter{})
	}

	onlineAccounts := 0
	cooldownAlerts := make([]ui.Node, 0)
	now := s.now()
	for _, acc := range accounts {
		if acc.Status == domain.AccountStatusOnline {
			onlineAccounts++
		}
		if !acc.CoolingDownUntil.IsZero() && acc.CoolingDownUntil.After(now) {
			cooldownAlerts = append(cooldownAlerts, ui.Alert(
				"warning",
				ui.S(acc.AccountID+" — "+s.catalog.T(req.Locale, "ui.common.cooldown", nil)),
				ui.S("Cooling down until "+acc.CoolingDownUntil.Format("15:04:05")),
			))
		} else if !acc.WriteEnabled {
			cooldownAlerts = append(cooldownAlerts, ui.Alert(
				"info",
				ui.S(acc.AccountID+" — "+s.catalog.T(req.Locale, "ui.common.read_only", nil)),
				ui.S(acc.ProviderID),
			))
		}
	}

	onlineNodes := 0
	for _, rn := range remoteNodes {
		if rn.Status == domain.BridgeNodeStatusOnline {
			onlineNodes++
		}
	}

	mountedPlugins := 0
	if s.builtinPlugins != nil {
		for _, st := range s.builtinPlugins.List() {
			if st.Enabled {
				mountedPlugins++
			}
		}
	}
	if s.scriptRuntime != nil {
		mountedPlugins += len(s.scriptRuntime.ListStates())
	}

	kpiGrid := ui.Grid(4, 5,
		ui.StatMetric(ui.T("ui.overview.online_accounts"), fmt.Sprintf("%d / %d", onlineAccounts, len(accounts)), "users", "", "", ui.T("ui.accounts.title")),
		ui.StatMetric(ui.T("ui.overview.registered_providers"), fmt.Sprintf("%d", providersCount), "plug", "", "", ui.T("ui.providers.title")),
		ui.StatMetric(ui.T("ui.overview.remote_nodes"), fmt.Sprintf("%d / %d", onlineNodes, len(remoteNodes)), "globe", "", "", ui.T("ui.providers.remote_title")),
		ui.StatMetric(ui.T("ui.overview.mounted_plugins"), fmt.Sprintf("%d", mountedPlugins), "plugin", "", "", ui.T("ui.plugins.title")),
	)

	var guardrailBody []ui.Node
	if len(cooldownAlerts) == 0 {
		guardrailBody = []ui.Node{ui.Alert("success", ui.T("ui.overview.guardrails_card"), ui.T("ui.overview.no_alerts"))}
	} else {
		guardrailBody = cooldownAlerts
	}
	guardrailCard := ui.Card(ui.T("ui.overview.guardrails_card"), ui.Stack("col", 3, guardrailBody...))

	rows := make([][]ui.TableCell, 0, len(accounts))
	for _, acc := range accounts {
		statusBadge := ui.Badge(ui.S(string(acc.Status)), accountStatusTone(acc.Status), "light")
		writeBadge := ui.Badge(ui.T("ui.common.read_only"), "warning", "light")
		if acc.WriteEnabled {
			writeBadge = ui.Badge(ui.T("ui.common.write_enabled"), "success", "light")
		}
		rows = append(rows, []ui.TableCell{
			{Text: acc.AccountID, Subtitle: acc.DisplayName, Code: true},
			{Text: acc.ProviderID, Subtitle: acc.Platform},
			{Node: &statusBadge},
			{Node: &writeBadge},
		})
	}
	accTable := ui.Card(ui.T("ui.overview.recent_accounts"), ui.Node{
		Kind: ui.KindTable,
		Columns: []ui.TableCol{
			{Key: "id", Label: ui.S("Account")},
			{Key: "provider", Label: ui.S("Provider")},
			{Key: "status", Label: ui.T("ui.common.status")},
			{Key: "write", Label: ui.S("Guardrail")},
		},
		Rows: rows,
	})

	children := []ui.Node{
		kpiGrid,
		ui.Grid(2, 5, guardrailCard, accTable),
	}

	if slotNodes := s.renderSlotNodes(req, ui.SlotDashboardWidgets); len(slotNodes) > 0 {
		children = append(children, ui.Grid(2, 5, slotNodes...))
	}

	return ui.Stack("col", 6, children...), nil
}

func (s *Server) renderProvidersPage(req *ui.Request) (ui.Node, error) {
	ctx := req.Context()
	var descs []struct {
		Type        string
		Platform    string
		DisplayName string
		Description string
		Version     string
		Origin      string
		Tone        string
		NodeID      string
		CapCount    int
		HasSchema   bool
	}
	if s.eng != nil {
		for _, d := range s.eng.ListProviders(engine.ProviderFilter{}) {
			origin := "Go Built-in"
			tone := "brand"
			if d.Remote {
				origin = "Remote Bridge"
				if d.NodeID != "" {
					origin += " (" + d.NodeID + ")"
				}
				tone = "info"
			} else if strings.HasPrefix(d.Type, "goja.") {
				origin = "Goja Script"
				tone = "warning"
			}
			descs = append(descs, struct {
				Type        string
				Platform    string
				DisplayName string
				Description string
				Version     string
				Origin      string
				Tone        string
				NodeID      string
				CapCount    int
				HasSchema   bool
			}{
				Type:        d.Type,
				Platform:    d.Platform,
				DisplayName: d.DisplayName,
				Description: d.Description,
				Version:     d.Version,
				Origin:      origin,
				Tone:        tone,
				NodeID:      d.NodeID,
				CapCount:    len(d.StaticCaps),
				HasSchema:   len(d.ConfigSchema) > 0,
			})
		}
	}

	provRows := make([][]ui.TableCell, 0, len(descs))
	for _, d := range descs {
		originBadge := ui.Badge(ui.S(d.Origin), d.Tone, "light")
		capBadge := ui.Badge(ui.S(fmt.Sprintf("%d caps", d.CapCount)), "gray", "light")
		schemaBtn := ui.ActionButton(ui.T("ui.providers.schema_preview"), "outline", ui.ActionRef{
			Plugin: "providers",
			Action: "preview-schema",
			Params: map[string]string{"provider_id": d.Type},
			Target: "#ui-overlay",
		})
		provRows = append(provRows, []ui.TableCell{
			{Text: d.Type, Subtitle: d.DisplayName, Code: true},
			{Text: d.Platform},
			{Node: &originBadge},
			{Node: &capBadge},
			{Node: &schemaBtn},
		})
	}

	provCard := ui.Card(ui.T("ui.providers.builtin_title"), ui.Node{
		Kind: ui.KindTable,
		Columns: []ui.TableCol{
			{Key: "type", Label: ui.S("Provider")},
			{Key: "platform", Label: ui.S("Platform")},
			{Key: "origin", Label: ui.S("Runtime")},
			{Key: "caps", Label: ui.T("ui.providers.capabilities")},
			{Key: "schema", Label: ui.T("ui.common.actions")},
		},
		Rows: provRows,
	})

	var remoteNodes []domain.RemoteNodeInfo
	if s.store != nil {
		remoteNodes, _ = s.store.ListRemoteNodes(ctx, storage.RemoteNodeFilter{})
	}
	var remoteSection ui.Node
	if len(remoteNodes) == 0 {
		remoteSection = ui.Card(ui.T("ui.providers.remote_title"), ui.Node{
			Kind:        ui.KindEmptyState,
			Icon:        "globe",
			Title:       ui.T("ui.providers.no_remote"),
			Description: ui.S("Connect a remote worker via BridgeService.RegisterNode to project external platforms."),
		})
	} else {
		rRows := make([][]ui.TableCell, 0, len(remoteNodes))
		for _, rn := range remoteNodes {
			tone := "gray"
			switch rn.Status {
			case domain.BridgeNodeStatusOnline:
				tone = "success"
			case domain.BridgeNodeStatusDegraded:
				tone = "warning"
			case domain.BridgeNodeStatusOffline:
				tone = "error"
			}
			stBadge := ui.Badge(ui.S(string(rn.Status)), tone, "light")
			hb := "-"
			if !rn.LastHeartbeatAt.IsZero() {
				hb = rn.LastHeartbeatAt.Format("2006-01-02 15:04:05")
			}
			rRows = append(rRows, []ui.TableCell{
				{Text: rn.NodeID, Subtitle: rn.Name, Code: true},
				{Node: &stBadge},
				{Text: strings.Join(rn.ProviderIDs, ", ")},
				{Text: hb},
			})
		}
		remoteSection = ui.Card(ui.T("ui.providers.remote_title"), ui.Node{
			Kind: ui.KindTable,
			Columns: []ui.TableCol{
				{Key: "node", Label: ui.S("Node ID")},
				{Key: "status", Label: ui.T("ui.common.status")},
				{Key: "providers", Label: ui.S("Providers")},
				{Key: "hb", Label: ui.S("Last Heartbeat")},
			},
			Rows: rRows,
		})
	}

	children := []ui.Node{provCard, remoteSection}
	if slotNodes := s.renderSlotNodes(req, ui.SlotProviderCards); len(slotNodes) > 0 {
		children = append(children, ui.Grid(2, 5, slotNodes...))
	}
	return ui.Stack("col", 6, children...), nil
}

func (s *Server) actionPreviewProviderSchema(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	pid := strings.TrimSpace(req.Form["provider_id"])
	desc, err := s.eng.GetProvider(pid)
	if err != nil {
		return ui.ActionResponse{}, err
	}

	prettySchema := "{}"
	if len(desc.ConfigSchema) > 0 {
		var tmp any
		if json.Unmarshal(desc.ConfigSchema, &tmp) == nil {
			if b, err := json.MarshalIndent(tmp, "", "  "); err == nil {
				prettySchema = string(b)
			}
		} else {
			prettySchema = string(desc.ConfigSchema)
		}
	}

	capItems := make([]ui.CapabilityMatrixItem, 0, len(desc.StaticCaps))
	for _, c := range desc.StaticCaps.Slice() {
		capItems = append(capItems, ui.CapabilityMatrixItem{
			Key:           string(c),
			Label:         ui.S(string(c)),
			StaticEnabled: true,
			ActiveEnabled: true,
			Tone:          "success",
		})
	}

	modal := ui.Node{
		Kind:  ui.KindModal,
		Title: ui.S(desc.Type + " — " + desc.DisplayName),
		Body: []ui.Node{
			ui.CapabilityMatrix(ui.T("ui.providers.capabilities"), capItems),
			ui.CodeBlock("json", ui.T("ui.providers.schema_preview"), prettySchema),
		},
	}
	return ui.ActionResponse{Type: ui.ResponseModal, Node: &modal}, nil
}

func accountStatusTone(st domain.AccountStatus) string {
	switch st {
	case domain.AccountStatusOnline:
		return "success"
	case domain.AccountStatusAuthRequired, domain.AccountStatusDegraded, domain.AccountStatusStarting:
		return "warning"
	case domain.AccountStatusError:
		return "error"
	default:
		return "gray"
	}
}
