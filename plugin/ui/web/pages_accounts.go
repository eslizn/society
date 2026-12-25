package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/ui"
)

func (s *Server) registerAccountsPageAndActions() {
	s.root.Effect(s.registry.RegisterPage(ui.PageSpec{
		ID:       "accounts",
		Path:     "/accounts",
		Group:    "menu",
		Title:    ui.T("ui.nav.accounts"),
		Icon:     "users",
		Order:    30,
		PluginID: "ui.web",
		Render:   s.renderAccountsPage,
	}))

	actions := map[string]ui.ActionHandler{
		"new-modal":       s.actionAccountNewModal,
		"create":          s.actionAccountCreate,
		"edit-modal":      s.actionAccountEditModal,
		"update":          s.actionAccountUpdate,
		"delete":          s.actionAccountDelete,
		"start":           s.actionAccountStart,
		"stop":            s.actionAccountStop,
		"toggle-readonly": s.actionAccountToggleReadOnly,
		"set-cooldown":    s.actionAccountSetCooldown,
		"clear-cooldown":  s.actionAccountClearCooldown,
		"capabilities":    s.actionAccountCapabilitiesDrawer,
		"auth-modal":      s.actionAccountAuthModal,
		"auth-submit":     s.actionAccountAuthSubmit,
		"logout":          s.actionAccountLogout,
		"test-drawer":     s.actionAccountTestDrawer,
		"test-send":       s.actionAccountTestSend,
		"test-publish":    s.actionAccountTestPublish,
	}
	for name, fn := range actions {
		s.root.Effect(s.registry.RegisterAction("accounts", name, fn))
	}
}

func (s *Server) renderAccountsPage(req *ui.Request) (ui.Node, error) {
	ctx := req.Context()
	var accounts []domain.Account
	if s.eng != nil {
		accounts, _ = s.eng.ListAccounts(ctx, storage.AccountFilter{})
	}
	var providers []provider.ProviderDescriptor
	if s.eng != nil {
		providers = s.eng.ListProviders(engine.ProviderFilter{})
	}

	headerActions := []ui.Node{
		ui.ActionButton(ui.T("ui.accounts.new"), "primary", ui.ActionRef{
			Plugin: "accounts",
			Action: "new-modal",
			Target: "#ui-overlay",
		}),
	}
	if extra := s.renderSlotNodes(req, ui.SlotAccountActions); len(extra) > 0 {
		headerActions = append(headerActions, extra...)
	}

	var bodyNode ui.Node
	if len(accounts) == 0 {
		bodyNode = ui.Node{
			Kind:        ui.KindEmptyState,
			Icon:        "users",
			Title:       ui.T("ui.accounts.title"),
			Description: ui.T("ui.accounts.empty"),
			Actions:     headerActions,
		}
	} else {
		now := s.now()
		rows := make([][]ui.TableCell, 0, len(accounts))
		for _, acc := range accounts {
			statusBadge := ui.Badge(ui.S(string(acc.Status)), accountStatusTone(acc.Status), "light")
			guardrailNodes := []ui.Node{}
			if acc.WriteEnabled {
				guardrailNodes = append(guardrailNodes, ui.Badge(ui.T("ui.common.write_enabled"), "success", "light"))
			} else {
				guardrailNodes = append(guardrailNodes, ui.Badge(ui.T("ui.common.read_only"), "warning", "light"))
			}
			if !acc.CoolingDownUntil.IsZero() && acc.CoolingDownUntil.After(now) {
				guardrailNodes = append(guardrailNodes, ui.Badge(ui.T("ui.common.cooldown"), "error", "light"))
			}
			guardrailStack := ui.Stack("row", 2, guardrailNodes...)

			var startStopBtn ui.Node
			if acc.Status == domain.AccountStatusOnline || acc.Status == domain.AccountStatusStarting {
				startStopBtn = ui.ActionButton(ui.T("ui.common.stop"), "outline", ui.ActionRef{
					Plugin: "accounts", Action: "stop", Params: map[string]string{"account_id": acc.AccountID},
				})
			} else {
				startStopBtn = ui.ActionButton(ui.T("ui.common.start"), "outline", ui.ActionRef{
					Plugin: "accounts", Action: "start", Params: map[string]string{"account_id": acc.AccountID},
				})
			}

			var cooldownBtn ui.Node
			if !acc.CoolingDownUntil.IsZero() && acc.CoolingDownUntil.After(now) {
				cooldownBtn = ui.ActionButton(ui.T("ui.accounts.clear_cooldown"), "outline", ui.ActionRef{
					Plugin: "accounts", Action: "clear-cooldown", Params: map[string]string{"account_id": acc.AccountID},
				})
			} else {
				cooldownBtn = ui.ActionButton(ui.T("ui.accounts.set_cooldown"), "outline", ui.ActionRef{
					Plugin: "accounts", Action: "set-cooldown", Params: map[string]string{"account_id": acc.AccountID, "seconds": "60"},
				})
			}

			actionStack := ui.Stack("row", 2,
				startStopBtn,
				ui.ActionButton(ui.T("ui.accounts.toggle_readonly"), "outline", ui.ActionRef{
					Plugin: "accounts", Action: "toggle-readonly", Params: map[string]string{"account_id": acc.AccountID},
				}),
				cooldownBtn,
				ui.ActionButton(ui.T("ui.accounts.capabilities"), "outline", ui.ActionRef{
					Plugin: "accounts", Action: "capabilities", Params: map[string]string{"account_id": acc.AccountID}, Target: "#ui-overlay",
				}),
				ui.ActionButton(ui.T("ui.accounts.auth"), "outline", ui.ActionRef{
					Plugin: "accounts", Action: "auth-modal", Params: map[string]string{"account_id": acc.AccountID}, Target: "#ui-overlay",
				}),
				ui.ActionButton(ui.T("ui.accounts.test_console"), "outline", ui.ActionRef{
					Plugin: "accounts", Action: "test-drawer", Params: map[string]string{"account_id": acc.AccountID}, Target: "#ui-overlay",
				}),
				ui.ActionButton(ui.T("ui.common.edit"), "outline", ui.ActionRef{
					Plugin: "accounts", Action: "edit-modal", Params: map[string]string{"account_id": acc.AccountID}, Target: "#ui-overlay",
				}),
				ui.ActionButton(ui.T("ui.common.delete"), "danger", ui.ActionRef{
					Plugin: "accounts", Action: "delete", Params: map[string]string{"account_id": acc.AccountID}, Confirm: ui.T("ui.accounts.confirm_delete"),
				}),
			)

			rows = append(rows, []ui.TableCell{
				{Text: acc.AccountID, Subtitle: acc.DisplayName, Code: true},
				{Text: acc.ProviderID, Subtitle: acc.Platform},
				{Node: &statusBadge},
				{Node: &guardrailStack},
				{Node: &actionStack},
			})
		}

		bodyNode = ui.Node{
			Kind: ui.KindTable,
			Columns: []ui.TableCol{
				{Key: "id", Label: ui.S("Account ID")},
				{Key: "provider", Label: ui.S("Provider")},
				{Key: "status", Label: ui.T("ui.common.status")},
				{Key: "guardrails", Label: ui.S("Guardrails")},
				{Key: "actions", Label: ui.T("ui.common.actions")},
			},
			Rows: rows,
		}
	}

	card := ui.Node{
		Kind:     ui.KindCard,
		Title:    ui.T("ui.accounts.title"),
		Subtitle: ui.S(fmt.Sprintf("%d accounts · %d providers", len(accounts), len(providers))),
		Actions:  headerActions,
		Body:     []ui.Node{bodyNode},
	}

	return card, nil
}

func (s *Server) actionAccountNewModal(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	providers := s.eng.ListProviders(engine.ProviderFilter{})
	selectedProvider := strings.TrimSpace(req.Form["provider_id"])
	if selectedProvider == "" && len(providers) > 0 {
		selectedProvider = providers[0].Type
	}

	provOpts := make([]ui.SelectOption, 0, len(providers))
	var activeSchema json.RawMessage
	for _, p := range providers {
		provOpts = append(provOpts, ui.SelectOption{Value: p.Type, Label: ui.S(p.Type + " (" + p.DisplayName + ")")})
		if p.Type == selectedProvider {
			activeSchema = p.ConfigSchema
		}
	}

	fields := []ui.Node{
		{Kind: ui.KindSelect, FieldName: "provider_id", Label: ui.S("Provider"), Value: selectedProvider, Options: provOpts, Required: true},
		{Kind: ui.KindInput, FieldName: "account_id", Label: ui.S("Account ID (optional)"), Placeholder: ui.S("auto-generated if empty")},
		{Kind: ui.KindInput, FieldName: "display_name", Label: ui.S("Display Name"), Placeholder: ui.S("My Bot / Social Account")},
		{Kind: ui.KindToggle, FieldName: "write_enabled", Label: ui.T("ui.common.write_enabled"), Checked: false},
	}

	if len(activeSchema) > 0 {
		if schemaForm, err := ui.BuildSchemaForm(activeSchema, ui.SchemaFormOptions{
			Namespace: "provider." + selectedProvider,
			Catalog:   s.catalog,
		}); err == nil && schemaForm.Kind == ui.KindForm {
			for _, f := range schemaForm.Fields {
				f.FieldName = "cfg." + f.FieldName
				fields = append(fields, f)
			}
		}
	}

	formNode := ui.Node{
		Kind:        ui.KindForm,
		ID:          "account-create-form",
		Fields:      fields,
		SubmitLabel: ui.T("ui.common.create"),
		Action: &ui.ActionRef{
			Plugin: "accounts",
			Action: "create",
			Target: "#ui-overlay",
		},
	}

	modal := ui.Node{
		Kind:  ui.KindModal,
		Title: ui.T("ui.accounts.new"),
		Body:  []ui.Node{formNode},
	}
	return ui.ActionResponse{Type: ui.ResponseModal, Node: &modal}, nil
}

func (s *Server) actionAccountCreate(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	providerID := strings.TrimSpace(req.Form["provider_id"])
	if providerID == "" {
		return ui.ActionResponse{}, fmt.Errorf("provider_id is required")
	}
	desc, err := s.eng.GetProvider(providerID)
	if err != nil {
		return ui.ActionResponse{}, err
	}
	cfg := extractConfigFromForm(req.Form, desc.ConfigSchema)
	writeEnabled := parseBoolForm(req.Form["write_enabled"])

	acc, err := s.eng.CreateAccount(req.Context(), engine.CreateAccountRequest{
		AccountID:    strings.TrimSpace(req.Form["account_id"]),
		ProviderID:   providerID,
		DisplayName:  strings.TrimSpace(req.Form["display_name"]),
		WriteEnabled: writeEnabled,
		Config:       cfg,
	})
	if err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/accounts",
		ToastMsg:    ui.S(s.catalog.T(req.Locale, "ui.accounts.created", nil) + ": " + acc.AccountID),
		Tone:        "success",
	}, nil
}

func (s *Server) actionAccountEditModal(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	acc, err := s.eng.GetAccount(req.Context(), accountID)
	if err != nil {
		return ui.ActionResponse{}, err
	}
	desc, _ := s.eng.GetProvider(acc.ProviderID)

	fields := []ui.Node{
		{Kind: ui.KindInput, FieldName: "account_id", Label: ui.S("Account ID"), Value: acc.AccountID, ReadOnly: true},
		{Kind: ui.KindInput, FieldName: "display_name", Label: ui.S("Display Name"), Value: acc.DisplayName},
	}

	if len(desc.ConfigSchema) > 0 {
		schemaForm, err := ui.BuildSchemaForm(desc.ConfigSchema, ui.SchemaFormOptions{
			Namespace: "provider." + acc.ProviderID,
			Values:    acc.Config,
			Catalog:   s.catalog,
		})
		if err == nil && schemaForm.Kind == ui.KindForm {
			for _, f := range schemaForm.Fields {
				f.FieldName = "cfg." + f.FieldName
				fields = append(fields, f)
			}
		}
	}

	formNode := ui.Node{
		Kind:        ui.KindForm,
		ID:          "account-edit-form",
		Fields:      fields,
		SubmitLabel: ui.T("ui.common.save"),
		Action: &ui.ActionRef{
			Plugin: "accounts",
			Action: "update",
			Params: map[string]string{"account_id": acc.AccountID},
			Target: "#ui-overlay",
		},
	}

	modal := ui.Node{
		Kind:  ui.KindModal,
		Title: ui.T("ui.accounts.edit"),
		Body:  []ui.Node{formNode},
	}
	return ui.ActionResponse{Type: ui.ResponseModal, Node: &modal}, nil
}

func (s *Server) actionAccountUpdate(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	acc, err := s.eng.GetAccount(req.Context(), accountID)
	if err != nil {
		return ui.ActionResponse{}, err
	}
	desc, _ := s.eng.GetProvider(acc.ProviderID)
	cfg := extractConfigFromForm(req.Form, desc.ConfigSchema)

	var dn *string
	if v, ok := req.Form["display_name"]; ok {
		trimmed := strings.TrimSpace(v)
		dn = &trimmed
	}
	if _, err := s.eng.UpdateAccount(req.Context(), engine.UpdateAccountRequest{
		AccountID:   accountID,
		DisplayName: dn,
		Config:      cfg,
	}); err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/accounts",
		ToastMsg:    ui.T("ui.accounts.updated"),
		Tone:        "success",
	}, nil
}

func (s *Server) actionAccountDelete(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	if err := s.eng.DeleteAccount(req.Context(), accountID, true); err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/accounts",
		ToastMsg:    ui.T("ui.accounts.deleted"),
		Tone:        "success",
	}, nil
}

func (s *Server) actionAccountStart(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	if _, err := s.eng.StartAccount(req.Context(), accountID); err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/accounts",
		ToastMsg:    ui.T("ui.accounts.started"),
		Tone:        "success",
	}, nil
}

func (s *Server) actionAccountStop(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	if _, err := s.eng.StopAccount(req.Context(), accountID); err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/accounts",
		ToastMsg:    ui.T("ui.accounts.stopped"),
		Tone:        "info",
	}, nil
}

func (s *Server) actionAccountToggleReadOnly(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	acc, err := s.eng.GetAccount(req.Context(), accountID)
	if err != nil {
		return ui.ActionResponse{}, err
	}
	nextWrite := !acc.WriteEnabled
	reason := "toggled via Web UI"
	if _, err := s.eng.SetWriteEnabled(req.Context(), accountID, nextWrite, reason); err != nil {
		return ui.ActionResponse{}, err
	}
	msgKey := "ui.common.read_only"
	if nextWrite {
		msgKey = "ui.common.write_enabled"
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/accounts",
		ToastMsg:    ui.T(msgKey),
		Tone:        "success",
	}, nil
}

func (s *Server) actionAccountSetCooldown(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	secs := 60
	if raw := strings.TrimSpace(req.Form["seconds"]); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			secs = n
		}
	}
	if _, err := s.eng.SetCooldown(req.Context(), accountID, time.Duration(secs)*time.Second); err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/accounts",
		ToastMsg:    ui.S(fmt.Sprintf("%s: %ds", s.catalog.T(req.Locale, "ui.common.cooldown", nil), secs)),
		Tone:        "warning",
	}, nil
}

func (s *Server) actionAccountClearCooldown(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	if _, err := s.eng.SetCooldown(req.Context(), accountID, 0); err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/accounts",
		ToastMsg:    ui.T("ui.accounts.clear_cooldown"),
		Tone:        "success",
	}, nil
}

func (s *Server) actionAccountCapabilitiesDrawer(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	acc, err := s.eng.GetAccount(req.Context(), accountID)
	if err != nil {
		return ui.ActionResponse{}, err
	}
	report, err := s.eng.GetCapabilities(req.Context(), accountID)
	if err != nil {
		return ui.ActionResponse{}, err
	}

	items := capabilityReportToMatrixItems(report)
	body := []ui.Node{
		ui.CapabilityMatrix(ui.S(acc.AccountID+" ("+acc.ProviderID+")"), items),
	}
	if len(report.Notes) > 0 {
		notes := make([]string, 0, len(report.Notes))
		for _, n := range report.Notes {
			notes = append(notes, n.Resolve(s.catalog, req.Locale))
		}
		body = append(body, ui.Alert("info", ui.S("Notes"), ui.S(strings.Join(notes, "; "))))
	}
	if extra := s.renderSlotNodes(req, ui.SlotAccountDetail); len(extra) > 0 {
		body = append(body, extra...)
	}

	drawer := ui.Node{
		Kind:  ui.KindDrawer,
		Title: ui.T("ui.accounts.capabilities"),
		Body:  body,
	}
	return ui.ActionResponse{Type: ui.ResponseDrawer, Node: &drawer}, nil
}

func capabilityReportToMatrixItems(report capability.Report) []ui.CapabilityMatrixItem {
	items := make([]ui.CapabilityMatrixItem, 0, len(report.StaticCaps))
	for _, capKey := range report.StaticCaps.Slice() {
		active := report.ActiveCaps.Has(capKey)
		reason := report.DisabledReasons[capKey]
		tone := "success"
		if !active {
			tone = "warning"
		}
		items = append(items, ui.CapabilityMatrixItem{
			Key:            string(capKey),
			Label:          ui.S(string(capKey)),
			Category:       capability.Category(capKey),
			StaticEnabled:  true,
			ActiveEnabled:  active,
			DisabledReason: reason,
			Tone:           tone,
		})
	}
	return items
}

func (s *Server) actionAccountAuthModal(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	ch, err := s.eng.StartAuth(req.Context(), accountID, provider.StartAuthRequest{
		Method: strings.TrimSpace(req.Form["method"]),
	})
	if err != nil {
		modal := ui.Node{
			Kind:  ui.KindModal,
			Title: ui.T("ui.accounts.auth"),
			Body:  []ui.Node{ui.Alert("warning", ui.S(accountID), ui.S(err.Error()))},
		}
		return ui.ActionResponse{Type: ui.ResponseModal, Node: &modal}, nil
	}

	return s.buildAuthModalResponse(accountID, ch), nil
}

func (s *Server) actionAccountAuthSubmit(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	ch, err := s.eng.SubmitAuth(req.Context(), accountID, domain.AuthSubmission{
		AccountID:   accountID,
		SessionID:   strings.TrimSpace(req.Form["session_id"]),
		ChallengeID: strings.TrimSpace(req.Form["challenge_id"]),
		Kind:        domain.AuthStepKind(strings.TrimSpace(req.Form["kind"])),
		Code:        strings.TrimSpace(req.Form["code"]),
		Secret:      req.Form["secret"],
	})
	if err != nil {
		return ui.ActionResponse{}, err
	}
	if ch.Kind == domain.AuthStepKindCompleted {
		return ui.ActionResponse{
			Type:        ui.ResponseReload,
			Refresh:     true,
			RefreshPath: "/accounts",
			ToastMsg:    ui.S("Authentication completed for " + accountID),
			Tone:        "success",
		}, nil
	}
	return s.buildAuthModalResponse(accountID, ch), nil
}

func (s *Server) actionAccountLogout(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	if _, err := s.eng.LogoutAccount(req.Context(), accountID); err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/accounts",
		ToastMsg:    ui.S("Logged out " + accountID),
		Tone:        "info",
	}, nil
}

func (s *Server) buildAuthModalResponse(accountID string, ch domain.AuthChallenge) ui.ActionResponse {
	qrImg := ""
	if len(ch.QRCodePNG) > 0 {
		qrImg = "data:image/png;base64," + base64.StdEncoding.EncodeToString(ch.QRCodePNG)
	}
	exp := ""
	if !ch.ExpiresAt.IsZero() {
		exp = ch.ExpiresAt.Format(time.RFC3339)
	}
	spec := ui.QRAuthSpec{
		AccountID:   accountID,
		SessionID:   ch.SessionID,
		ChallengeID: ch.ChallengeID,
		StepKind:    string(ch.Kind),
		Status:      string(ch.Kind),
		QRCodeData:  ch.QRCodeURL,
		QRImageSrc:  qrImg,
		AuthURL:     ch.OAuthURL,
		ExpiresAt:   exp,
		PollPath:    "/ui/stream/auth/" + accountID + "?session_id=" + ch.SessionID,
		RefreshAction: &ui.ActionRef{
			Plugin: "accounts", Action: "auth-modal", Params: map[string]string{"account_id": accountID}, Target: "#ui-overlay",
		},
	}

	submitForm := ui.Node{
		Kind: ui.KindForm,
		Fields: []ui.Node{
			{Kind: ui.KindInput, FieldName: "code", Label: ui.S("Code / OAuth Callback Code"), Placeholder: ui.S("123456")},
			{Kind: ui.KindInput, FieldName: "secret", InputType: "password", Label: ui.S("Password / 2FA Secret"), Masked: true, Placeholder: ui.S(ui.SecretMask)},
		},
		SubmitLabel: ui.T("ui.common.save"),
		Action: &ui.ActionRef{
			Plugin: "accounts",
			Action: "auth-submit",
			Params: map[string]string{
				"account_id":   accountID,
				"session_id":   ch.SessionID,
				"challenge_id": ch.ChallengeID,
				"kind":         string(ch.Kind),
			},
			Target: "#ui-overlay",
		},
	}

	modal := ui.Node{
		Kind:  ui.KindModal,
		Title: ui.S(accountID + " — Auth (" + string(ch.Kind) + ")"),
		Body: []ui.Node{
			ui.QRAuthCard(ui.S(accountID), ui.S(ch.Prompt), spec),
			submitForm,
		},
	}
	return ui.ActionResponse{Type: ui.ResponseModal, Node: &modal}
}

func (s *Server) actionAccountTestDrawer(req *ui.Request) (ui.ActionResponse, error) {
	accountID := strings.TrimSpace(req.Form["account_id"])
	acc, schemas := s.accountExtraSchemas(req.Context(), accountID)

	sendFields := []ui.Node{
		{Kind: ui.KindInput, FieldName: "target_id", Label: ui.S("Target ID"), Required: true, Placeholder: ui.S("room-1 or user-1")},
		{Kind: ui.KindTextarea, FieldName: "text", Label: ui.S("Message Text"), Required: true, RowsCount: 3},
	}
	sendFields = append(sendFields, buildExtraSchemaFields(schemas, "message")...)

	sendForm := ui.Node{
		Kind:        ui.KindForm,
		Title:       ui.T("ui.common.send"),
		Fields:      sendFields,
		SubmitLabel: ui.T("ui.common.send"),
		Action: &ui.ActionRef{
			Plugin: "accounts",
			Action: "test-send",
			Params: map[string]string{"account_id": accountID},
			Target: "#ui-overlay",
		},
	}

	pubFields := []ui.Node{
		{Kind: ui.KindInput, FieldName: "title", Label: ui.S("Title"), Placeholder: ui.S("Optional post title")},
		{Kind: ui.KindTextarea, FieldName: "body", Label: ui.S("Body"), Required: true, RowsCount: 3},
	}
	pubFields = append(pubFields, buildExtraSchemaFields(schemas, "publication")...)

	pubForm := ui.Node{
		Kind:        ui.KindForm,
		Title:       ui.T("ui.common.publish"),
		Fields:      pubFields,
		SubmitLabel: ui.T("ui.common.publish"),
		Action: &ui.ActionRef{
			Plugin: "accounts",
			Action: "test-publish",
			Params: map[string]string{"account_id": accountID},
			Target: "#ui-overlay",
		},
	}

	previewName := acc.DisplayName
	if previewName == "" {
		previewName = accountID
	}
	preview := ui.PublishPreview(ui.S("Publish Preview"), ui.PublishPreviewSpec{
		Platform:      acc.Platform,
		AccountName:   previewName,
		Handle:        acc.Handle,
		Title:         "Draft post preview",
		Body:          "Fill the form above to publish with platform-specific extras.",
		ExtrasSummary: summarizeDefaultExtras(schemas, "publication"),
	})

	drawer := ui.Node{
		Kind:  ui.KindDrawer,
		Title: ui.S(accountID + " — " + s.catalog.T(req.Locale, "ui.accounts.test_console", nil)),
		Body:  []ui.Node{sendForm, {Kind: ui.KindDivider}, pubForm, preview},
	}
	return ui.ActionResponse{Type: ui.ResponseDrawer, Node: &drawer}, nil
}

func (s *Server) actionAccountTestSend(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	_, schemas := s.accountExtraSchemas(req.Context(), accountID)
	msg, err := s.eng.SendMessage(req.Context(), accountID, provider.SendMessageRequest{
		TargetID: strings.TrimSpace(req.Form["target_id"]),
		Kind:     domain.MessageKindText,
		Text:     req.Form["text"],
		Extras:   extractExtrasFromForm(req.Form, schemas, "message"),
	})
	if err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:     ui.ResponseToast,
		ToastMsg: ui.S("Sent message " + msg.MessageID),
		Tone:     "success",
	}, nil
}

func (s *Server) actionAccountTestPublish(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	_, schemas := s.accountExtraSchemas(req.Context(), accountID)
	pub, err := s.eng.PublishContent(req.Context(), accountID, provider.PublishContentRequest{
		Kind:   domain.ContentKindPost,
		Title:  strings.TrimSpace(req.Form["title"]),
		Body:   req.Form["body"],
		Extras: extractExtrasFromForm(req.Form, schemas, "publication"),
	})
	if err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:     ui.ResponseToast,
		ToastMsg: ui.S("Published " + pub.PublicationID),
		Tone:     "success",
	}, nil
}

func (s *Server) accountExtraSchemas(ctx context.Context, accountID string) (domain.Account, []provider.ExtraSchema) {
	if s.eng == nil || accountID == "" {
		return domain.Account{}, nil
	}
	acc, err := s.eng.GetAccount(ctx, accountID)
	if err != nil {
		return domain.Account{}, nil
	}
	for _, p := range s.eng.ListProviders(engine.ProviderFilter{}) {
		if p.Type == acc.ProviderID {
			return acc, p.ExtraSchemas
		}
	}
	return acc, nil
}

func buildExtraSchemaFields(schemas []provider.ExtraSchema, scope string) []ui.Node {
	var fields []ui.Node
	for _, sc := range schemas {
		if sc.Scope != "" && sc.Scope != scope {
			continue
		}
		if sc.Key == "" {
			continue
		}
		label := sc.Title
		if label.IsZero() {
			label = ui.S(sc.Key)
		}
		fieldName := "extra." + sc.Key
		defVal := ""
		if sc.Default != nil {
			defVal = fmt.Sprint(sc.Default)
		}
		if len(sc.Enum) > 0 {
			opts := make([]ui.SelectOption, 0, len(sc.Enum)+1)
			if !sc.Required {
				opts = append(opts, ui.SelectOption{Value: "", Label: ui.S("(default)")})
			}
			for _, ev := range sc.Enum {
				sv := fmt.Sprint(ev)
				opts = append(opts, ui.SelectOption{Value: sv, Label: ui.S(sv)})
			}
			fields = append(fields, ui.Node{
				Kind:      ui.KindSelect,
				FieldName: fieldName,
				Label:     label,
				Hint:      sc.Description,
				Value:     defVal,
				Options:   opts,
				Required:  sc.Required,
			})
			continue
		}
		switch strings.ToLower(strings.TrimSpace(sc.Type)) {
		case "boolean":
			checked := false
			if b, ok := sc.Default.(bool); ok {
				checked = b
			}
			fields = append(fields, ui.Node{
				Kind:      ui.KindToggle,
				FieldName: fieldName,
				Label:     label,
				Hint:      sc.Description,
				Checked:   checked,
			})
		case "integer", "number":
			fields = append(fields, ui.Node{
				Kind:      ui.KindInput,
				FieldName: fieldName,
				InputType: "number",
				Label:     label,
				Hint:      sc.Description,
				Value:     defVal,
				Required:  sc.Required,
			})
		case "array", "object":
			ph := "JSON"
			if strings.EqualFold(sc.Type, "array") {
				ph = `["a","b"] or a,b`
			}
			if sc.Default != nil {
				if raw, err := json.Marshal(sc.Default); err == nil {
					defVal = string(raw)
				}
			}
			fields = append(fields, ui.Node{
				Kind:        ui.KindTextarea,
				FieldName:   fieldName,
				Label:       label,
				Hint:        sc.Description,
				Placeholder: ui.S(ph),
				Value:       defVal,
				RowsCount:   2,
				Required:    sc.Required,
			})
		default:
			fields = append(fields, ui.Node{
				Kind:      ui.KindInput,
				FieldName: fieldName,
				InputType: "text",
				Label:     label,
				Hint:      sc.Description,
				Value:     defVal,
				Required:  sc.Required,
			})
		}
	}
	return fields
}

func extractExtrasFromForm(form map[string]string, schemas []provider.ExtraSchema, scope string) domain.Extras {
	byKey := make(map[string]provider.ExtraSchema, len(schemas))
	for _, sc := range schemas {
		if sc.Scope == "" || sc.Scope == scope {
			byKey[sc.Key] = sc
		}
	}
	var out domain.Extras
	for k, v := range form {
		if !strings.HasPrefix(k, "extra.") {
			continue
		}
		key := strings.TrimPrefix(k, "extra.")
		if key == "" {
			continue
		}
		sc, known := byKey[key]
		if !known {
			if strings.TrimSpace(v) == "" {
				continue
			}
			if out == nil {
				out = make(domain.Extras)
			}
			out[key] = v
			continue
		}
		t := strings.ToLower(strings.TrimSpace(sc.Type))
		if t != "boolean" && strings.TrimSpace(v) == "" {
			continue
		}
		if out == nil {
			out = make(domain.Extras)
		}
		switch t {
		case "boolean":
			out[key] = parseBoolForm(v)
		case "integer":
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				out[key] = n
			}
		case "number":
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				out[key] = f
			}
		case "array":
			trimmed := strings.TrimSpace(v)
			var arr []any
			if strings.HasPrefix(trimmed, "[") && json.Unmarshal([]byte(trimmed), &arr) == nil {
				out[key] = arr
			} else {
				parts := strings.Split(trimmed, ",")
				strArr := make([]string, 0, len(parts))
				for _, p := range parts {
					if s := strings.TrimSpace(p); s != "" {
						strArr = append(strArr, s)
					}
				}
				out[key] = strArr
			}
		case "object":
			var obj map[string]any
			if json.Unmarshal([]byte(strings.TrimSpace(v)), &obj) == nil {
				out[key] = obj
			}
		default:
			out[key] = v
		}
	}
	return out
}

func summarizeDefaultExtras(schemas []provider.ExtraSchema, scope string) map[string]string {
	var out map[string]string
	for _, sc := range schemas {
		if sc.Scope != "" && sc.Scope != scope {
			continue
		}
		if sc.Default == nil {
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		out[sc.Key] = fmt.Sprint(sc.Default)
	}
	return out
}

// extractConfigFromForm extracts "cfg.<name>" form fields typed according to ConfigSchema.
func extractConfigFromForm(form map[string]string, rawSchema json.RawMessage) map[string]any {
	type schemaProp struct {
		Type string `json:"type"`
	}
	type schemaObj struct {
		Properties map[string]schemaProp `json:"properties"`
	}
	var sch schemaObj
	if len(rawSchema) > 0 {
		_ = json.Unmarshal(rawSchema, &sch)
	}

	out := make(map[string]any)
	for k, v := range form {
		if !strings.HasPrefix(k, "cfg.") {
			continue
		}
		field := strings.TrimPrefix(k, "cfg.")
		prop := sch.Properties[field]
		switch prop.Type {
		case "boolean":
			out[field] = parseBoolForm(v)
		case "integer":
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				out[field] = n
			}
		case "number":
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				out[field] = f
			}
		default:
			out[field] = v
		}
	}
	return out
}

func parseBoolForm(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "on", "yes":
		return true
	default:
		return false
	}
}
