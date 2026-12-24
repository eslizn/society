package web

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/ui"
	"github.com/eslizn/society/plugin/auth/oauth"
)

func (s *Server) registerSettingsPageAndActions() {
	s.root.Effect(s.registry.RegisterPage(ui.PageSpec{
		ID:       "settings",
		Path:     "/settings",
		Group:    "system",
		Title:    ui.T("ui.nav.settings"),
		Icon:     "settings",
		Order:    90,
		PluginID: "ui.web",
		Render:   s.renderSettingsPage,
	}))

	actions := map[string]ui.ActionHandler{
		"apikey-create":    s.actionAPIKeyCreate,
		"apikey-revoke":    s.actionAPIKeyRevoke,
		"toggle-protocols": s.actionToggleProtocols,
		"save-oauth":       s.actionSaveOAuth,
		"save-prefs":       s.actionSavePreferences,
	}
	for name, fn := range actions {
		s.root.Effect(s.registry.RegisterAction("settings", name, fn))
	}
}

func (s *Server) renderSettingsPage(req *ui.Request) (ui.Node, error) {
	ctx := req.Context()

	// 1. SecretBox & Storage Status Card.
	secMode := "AES-256-GCM + HKDF (Protected)"
	secTone := "success"
	if s.secretBox == nil || s.secretBox.IsPlaintext() {
		secMode = "Dev Plaintext Mode (--secret-key-file not set)"
		secTone = "warning"
	}
	secBadge := ui.Badge(ui.S(secMode), secTone, "light")
	dsn := s.storageInfo.RedactedDSN
	if dsn == "" {
		dsn = "(in-memory)"
	}
	secCard := ui.Card(ui.T("ui.settings.security_storage"), ui.Node{
		Kind: ui.KindDescriptions,
		DescItems: []ui.DescItem{
			{Label: ui.S("SecretBox"), Node: &secBadge},
			{Label: ui.S("Storage Driver"), Value: s.storageInfo.Driver},
			{Label: ui.S("Storage Target (Redacted)"), Value: dsn},
		},
	})

	// 2. Live ConnectRPC & MCP Runtime Switches.
	protoForm := ui.Node{
		Kind: ui.KindForm,
		Fields: []ui.Node{
			{Kind: ui.KindToggle, FieldName: "external_api_enabled", Label: ui.S("ConnectRPC / gRPC / HTTP-JSON API"), Checked: s.ExternalAPIEnabled()},
			{Kind: ui.KindToggle, FieldName: "mcp_enabled", Label: ui.S("MCP Streamable HTTP (/mcp)"), Checked: s.MCPEnabled()},
		},
		SubmitLabel: ui.T("ui.common.save"),
		Action: &ui.ActionRef{
			Plugin: "settings",
			Action: "toggle-protocols",
			Target: "#ui-overlay",
		},
	}
	protoCard := ui.Card(ui.T("ui.settings.protocols"), protoForm)

	// 3. API Keys Management.
	var keys []storage.APIKeyRecord
	if s.store != nil {
		keys, _ = s.store.ListAPIKeys(ctx)
	}
	keyRows := make([][]ui.TableCell, 0, len(keys))
	for _, k := range keys {
		stTone := "success"
		stLabel := "active"
		if k.Revoked {
			stTone = "error"
			stLabel = "revoked"
		}
		stBadge := ui.Badge(ui.S(stLabel), stTone, "light")
		revokeBtn := ui.ActionButton(ui.T("ui.settings.revoke"), "danger", ui.ActionRef{
			Plugin: "settings", Action: "apikey-revoke", Params: map[string]string{"key_id": k.KeyID},
		})
		keyRows = append(keyRows, []ui.TableCell{
			{Text: k.KeyID, Subtitle: k.Name, Code: true},
			{Text: strings.Join(k.Scopes, ", ")},
			{Node: &stBadge},
			{Node: &revokeBtn},
		})
	}
	keyCreateForm := ui.Node{
		Kind: ui.KindForm,
		Fields: []ui.Node{
			{Kind: ui.KindInput, FieldName: "name", Label: ui.S("Key Name"), Placeholder: ui.S("bridge-worker-1 or sdk-client"), Required: true},
			{Kind: ui.KindInput, FieldName: "scopes", Label: ui.S("Scopes (comma-separated)"), Value: "rpc,bridge"},
		},
		SubmitLabel: ui.T("ui.settings.new_key"),
		Action: &ui.ActionRef{
			Plugin: "settings",
			Action: "apikey-create",
			Target: "#ui-overlay",
		},
	}
	keysCard := ui.Card(ui.T("ui.settings.api_keys"),
		ui.Node{
			Kind: ui.KindTable,
			Columns: []ui.TableCol{
				{Key: "id", Label: ui.S("Key ID")},
				{Key: "scopes", Label: ui.S("Scopes")},
				{Key: "status", Label: ui.T("ui.common.status")},
				{Key: "act", Label: ui.T("ui.common.actions")},
			},
			Rows: keyRows,
		},
		keyCreateForm,
	)

	// 4. Optional OAuth 2.0 / OIDC Protection Card.
	var oauthCfg oauth.Config
	if s.oauthManager != nil {
		oauthCfg = s.oauthManager.Config()
	}
	oauthForm := ui.Node{
		Kind: ui.KindForm,
		Fields: []ui.Node{
			{Kind: ui.KindToggle, FieldName: "enabled", Label: ui.T("ui.common.enable"), Checked: oauthCfg.Enabled},
			{Kind: ui.KindSelect, FieldName: "provider", Label: ui.S("Provider"), Value: oauthCfg.Provider, Options: []ui.SelectOption{
				{Value: "github", Label: ui.S("GitHub")},
				{Value: "google", Label: ui.S("Google")},
				{Value: "gitlab", Label: ui.S("GitLab")},
				{Value: "oidc", Label: ui.S("Generic OIDC")},
			}},
			{Kind: ui.KindInput, FieldName: "client_id", Label: ui.S("Client ID"), Value: oauthCfg.ClientID},
			{Kind: ui.KindInput, FieldName: "client_secret", InputType: "password", Label: ui.S("Client Secret"), Masked: true, Placeholder: ui.S(ui.SecretMask), Hint: ui.T("ui.form.secret_blank_preserves")},
			{Kind: ui.KindInput, FieldName: "redirect_url", Label: ui.S("Redirect URL"), Value: oauthCfg.RedirectURL, Placeholder: ui.S("http://127.0.0.1:8080/auth/callback")},
			{Kind: ui.KindInput, FieldName: "issuer_url", Label: ui.S("OIDC Issuer URL (optional)"), Value: oauthCfg.IssuerURL},
		},
		SubmitLabel: ui.T("ui.common.save"),
		Action: &ui.ActionRef{
			Plugin: "settings",
			Action: "save-oauth",
			Target: "#ui-overlay",
		},
	}
	oauthCard := ui.Card(ui.T("ui.settings.oauth"), oauthForm)

	// 5. Preferences Card.
	prefsForm := ui.Node{
		Kind: ui.KindForm,
		Fields: []ui.Node{
			{
				Kind:      ui.KindSelect,
				FieldName: "default_locale",
				Label:     ui.S("Default Locale"),
				Value:     s.catalog.DefaultLocale(),
				Options: []ui.SelectOption{
					{Value: "zh-CN", Label: ui.S("简体中文 (zh-CN)")},
					{Value: "en-US", Label: ui.S("English (en-US)")},
				},
			},
		},
		SubmitLabel: ui.T("ui.common.save"),
		Action: &ui.ActionRef{
			Plugin: "settings",
			Action: "save-prefs",
			Target: "#ui-overlay",
		},
	}
	prefsCard := ui.Card(ui.T("ui.settings.preferences"), prefsForm)

	children := []ui.Node{
		ui.Grid(2, 5, secCard, protoCard),
		keysCard,
		ui.Grid(2, 5, oauthCard, prefsCard),
	}
	if extra := s.renderSlotNodes(req, ui.SlotSettingsTabs); len(extra) > 0 {
		children = append(children, extra...)
	}
	return ui.Stack("col", 6, children...), nil
}

func (s *Server) actionAPIKeyCreate(req *ui.Request) (ui.ActionResponse, error) {
	if s.store == nil {
		return ui.ActionResponse{}, fmt.Errorf("storage unavailable")
	}
	name := strings.TrimSpace(req.Form["name"])
	if name == "" {
		return ui.ActionResponse{}, fmt.Errorf("key name is required")
	}
	var rawBuf [24]byte
	if _, err := rand.Read(rawBuf[:]); err != nil {
		return ui.ActionResponse{}, err
	}
	rawToken := "soc_" + hex.EncodeToString(rawBuf[:])
	sum := sha256.Sum256([]byte(rawToken))
	hashHex := hex.EncodeToString(sum[:])

	var idBuf [6]byte
	_, _ = rand.Read(idBuf[:])
	keyID := "key_" + hex.EncodeToString(idBuf[:])

	var scopes []string
	for _, sc := range strings.Split(req.Form["scopes"], ",") {
		if trimmed := strings.TrimSpace(sc); trimmed != "" {
			scopes = append(scopes, trimmed)
		}
	}

	if err := s.store.SaveAPIKey(req.Context(), storage.APIKeyRecord{
		KeyID:     keyID,
		Name:      name,
		KeyHash:   hashHex,
		Scopes:    scopes,
		CreatedAt: s.now(),
	}); err != nil {
		return ui.ActionResponse{}, err
	}

	modal := ui.Node{
		Kind:  ui.KindModal,
		Title: ui.S("API Key Created — " + keyID),
		Body: []ui.Node{
			ui.Alert("warning", ui.S("Copy this secret token now"), ui.S("Only its SHA-256 hash is persisted; it will not be shown again.")),
			{Kind: ui.KindCopyBox, Label: ui.S("Bearer Token"), Value: rawToken},
		},
	}
	return ui.ActionResponse{
		Type:     ui.ResponseModal,
		Node:     &modal,
		ToastMsg: ui.S("Issued API key " + keyID),
		Tone:     "success",
	}, nil
}

func (s *Server) actionAPIKeyRevoke(req *ui.Request) (ui.ActionResponse, error) {
	if s.store == nil {
		return ui.ActionResponse{}, fmt.Errorf("storage unavailable")
	}
	keyID := strings.TrimSpace(req.Form["key_id"])
	if err := s.store.DeleteAPIKey(req.Context(), keyID); err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/settings",
		ToastMsg:    ui.S("Revoked API key " + keyID),
		Tone:        "info",
	}, nil
}

func (s *Server) actionToggleProtocols(req *ui.Request) (ui.ActionResponse, error) {
	extOn := parseBoolForm(req.Form["external_api_enabled"])
	mcpOn := parseBoolForm(req.Form["mcp_enabled"])

	s.SetExternalAPIEnabled(extOn)
	s.SetMCPEnabled(mcpOn)

	if s.store != nil {
		now := s.now()
		bExt, _ := json.Marshal(extOn)
		bMCP, _ := json.Marshal(mcpOn)
		_, _ = s.store.SetConfig(req.Context(), "ui.external_api_enabled", string(bExt), "ui/settings", now)
		_, _ = s.store.SetConfig(req.Context(), "ui.mcp_enabled", string(bMCP), "ui/settings", now)
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/settings",
		ToastMsg:    ui.S(fmt.Sprintf("Protocols updated (API=%v, MCP=%v)", extOn, mcpOn)),
		Tone:        "success",
	}, nil
}

func (s *Server) actionSaveOAuth(req *ui.Request) (ui.ActionResponse, error) {
	if s.oauthManager == nil {
		return ui.ActionResponse{}, fmt.Errorf("oauth manager unavailable")
	}
	cur := s.oauthManager.Config()
	cur.Enabled = parseBoolForm(req.Form["enabled"])
	if v := strings.TrimSpace(req.Form["provider"]); v != "" {
		cur.Provider = v
	}
	cur.ClientID = strings.TrimSpace(req.Form["client_id"])
	cur.ClientSecret = req.Form["client_secret"] // blank or "***" preserves existing secret inside oauth.Manager
	cur.RedirectURL = strings.TrimSpace(req.Form["redirect_url"])
	cur.IssuerURL = strings.TrimSpace(req.Form["issuer_url"])

	if _, err := s.oauthManager.SaveConfig(req.Context(), cur); err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/settings",
		ToastMsg:    ui.S("OAuth configuration saved"),
		Tone:        "success",
	}, nil
}

func (s *Server) actionSavePreferences(req *ui.Request) (ui.ActionResponse, error) {
	loc := strings.TrimSpace(req.Form["default_locale"])
	if loc == "zh-CN" || loc == "en-US" {
		s.catalog.SetDefaultLocale(loc)
		if s.store != nil {
			raw, _ := json.Marshal(loc)
			_, _ = s.store.SetConfig(req.Context(), "ui.default_locale", string(raw), "ui/settings", s.now())
		}
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/settings",
		ToastMsg:    ui.S("Preferences saved"),
		Tone:        "success",
	}, nil
}
