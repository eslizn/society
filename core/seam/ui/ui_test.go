package ui

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
)

func TestBuildSchemaFormAutoI18nAndSensitive(t *testing.T) {
	t.Parallel()

	cat := i18n.NewCatalog("zh-CN")
	cat.RegisterStrings("plugin.llm.openai", "zh-CN", map[string]string{
		"config.api_key.title":       "API 密钥",
		"config.api_key.description": "兼容 OpenAI 接口密钥",
		"config.enabled.title":       "启用适配器",
	})
	raw := json.RawMessage(`{
		"type": "object",
		"required": ["api_key"],
		"properties": {
			"api_key": {"type": "string", "writeOnly": true, "title": "API Key"},
			"enabled": {"type": "boolean", "default": true},
			"mode": {"type": "string", "enum": ["standard", "ptc"], "default": "standard"},
			"timeout_sec": {"type": "integer", "default": 30}
		}
	}`)
	form, err := BuildSchemaForm(raw, SchemaFormOptions{
		FormID:    "cfg",
		Namespace: "plugin.llm.openai",
		Title:     S("OpenAI"),
		Catalog:   cat,
	})
	if err != nil {
		t.Fatalf("BuildSchemaForm failed: %v", err)
	}
	if form.Kind != KindForm || len(form.Fields) != 4 {
		t.Fatalf("unexpected form: kind=%s fields=%d", form.Kind, len(form.Fields))
	}
	if form.Fields[0].InputType != "password" || !form.Fields[0].Masked {
		t.Fatalf("expected api_key to be masked password input, got %+v", form.Fields[0])
	}
	if form.Fields[0].Placeholder.Literal != SecretMask {
		t.Fatalf("expected api_key placeholder %q, got %+v", SecretMask, form.Fields[0].Placeholder)
	}
	if got := form.Fields[0].Label.Resolve(cat, "zh-CN"); got != "API 密钥" {
		t.Fatalf("expected localized label, got %q", got)
	}
	if form.Fields[1].Kind != KindToggle || !form.Fields[1].Checked {
		t.Fatalf("expected enabled toggle=true, got %+v", form.Fields[1])
	}
	if form.Fields[2].Kind != KindSelect || len(form.Fields[2].Options) != 2 {
		t.Fatalf("expected mode select with 2 options, got %+v", form.Fields[2])
	}
	if form.Fields[3].Kind != KindInput || form.Fields[3].InputType != "number" {
		t.Fatalf("expected timeout_sec number input, got %+v", form.Fields[3])
	}
}

func TestBuildSchemaFormSecretFieldMaskingAndBlankPreservesHint(t *testing.T) {
	t.Parallel()

	raw := json.RawMessage(`{
		"type": "object",
		"required": ["bot_token", "webhook_secret"],
		"properties": {
			"bot_token": {"type": "string", "secret": true, "title": "Bot Token"},
			"webhook_secret": {"type": "string", "x-secret": true, "title": "Webhook Secret"},
			"display_name": {"type": "string", "title": "Display Name"}
		}
	}`)

	// Case 1: New account (no existing values) -> required remains true, placeholder is "***", hint explains blank-preserves.
	newForm, err := BuildSchemaForm(raw, SchemaFormOptions{
		FormID: "tg-new",
		Title:  S("Telegram Bot"),
	})
	if err != nil {
		t.Fatalf("BuildSchemaForm failed: %v", err)
	}
	if len(newForm.Fields) != 3 {
		t.Fatalf("expected 3 fields, got %d", len(newForm.Fields))
	}
	botField := newForm.Fields[0]
	if botField.FieldName != "bot_token" || botField.InputType != "password" || !botField.Masked {
		t.Fatalf("expected masked password input for bot_token, got %+v", botField)
	}
	if botField.Placeholder.Literal != "***" {
		t.Fatalf("expected '***' placeholder, got %+v", botField.Placeholder)
	}
	if !strings.Contains(strings.ToLower(botField.Hint.Literal), "blank") {
		t.Fatalf("expected blank-preserves-previous hint, got %+v", botField.Hint)
	}
	if !botField.Required {
		t.Fatalf("expected required=true when no existing secret is stored")
	}

	// Case 2: Existing account with secret value present -> value MUST NOT leak plaintext, required relaxes to false.
	editForm, err := BuildSchemaForm(raw, SchemaFormOptions{
		FormID: "tg-edit",
		Title:  S("Telegram Bot"),
		Values: map[string]any{
			"bot_token":      "123456:SUPER_SECRET_PLAINTEXT",
			"webhook_secret": "***",
			"display_name":   "Support Bot",
		},
	})
	if err != nil {
		t.Fatalf("BuildSchemaForm failed: %v", err)
	}
	for _, idx := range []int{0, 2} {
		f := editForm.Fields[idx]
		if f.InputType != "password" || !f.Masked {
			t.Fatalf("expected password masked field for %s, got %+v", f.FieldName, f)
		}
		if f.Value != "" {
			t.Fatalf("secret field %s must never echo value in form AST, got %q", f.FieldName, f.Value)
		}
		if f.Placeholder.Literal != "***" {
			t.Fatalf("secret field %s expected '***' placeholder, got %+v", f.FieldName, f.Placeholder)
		}
		if f.Required {
			t.Fatalf("secret field %s with existing value should not block blank submit", f.FieldName)
		}
	}
	if editForm.Fields[1].FieldName != "display_name" || editForm.Fields[1].Value != "Support Bot" {
		t.Fatalf("expected non-secret display_name value preserved, got %+v", editForm.Fields[1])
	}
}

func TestComputeDAGLayoutAndParseDiff(t *testing.T) {
	t.Parallel()

	layout := ComputeDAGLayout(
		[]DAGNode{{ID: "a", Label: S("Start")}, {ID: "b", Label: S("Tool")}, {ID: "c", Label: S("Approve")}},
		[]DAGEdge{{From: "a", To: "b"}, {From: "b", To: "c"}},
	)
	if len(layout.Nodes) != 3 || len(layout.Edges) != 2 {
		t.Fatalf("unexpected layout counts: %+v", layout)
	}
	if !(layout.Nodes[0].X < layout.Nodes[1].X && layout.Nodes[1].X < layout.Nodes[2].X) {
		t.Fatalf("expected left-to-right layering, got X=%d,%d,%d", layout.Nodes[0].X, layout.Nodes[1].X, layout.Nodes[2].X)
	}

	diff := "@@ -1,2 +1,3 @@\n line1\n-old\n+new1\n+new2\n"
	hunks, adds, dels := ParseUnifiedDiff(diff)
	if len(hunks) != 1 || adds != 2 || dels != 1 {
		t.Fatalf("unexpected diff stats hunks=%d +%d -%d", len(hunks), adds, dels)
	}
}

func TestDeclarativePluginReversibleMount(t *testing.T) {
	t.Parallel()

	root := scope.NewRoot("root")
	cat := i18n.NewCatalog("zh-CN")
	reg := NewRegistry()

	manifest := DeclarativePluginManifest{
		ID: "git-insights",
		Locales: map[string]map[string]string{
			"zh-CN": {"nav": "Git 洞察"},
			"en-US": {"nav": "Git Insights"},
		},
		Pages: []DeclarativePage{{
			ID:    "git-insights",
			Path:  "/p/git-insights",
			Title: T("plugin.git-insights.nav"),
			Node:  Card(S("Git Insights")),
		}},
		Slots: []DeclarativeSlot{{
			Slot: SlotDashboardWidgets,
			ID:   "git-kpi",
			Node: StatMetric(S("PRs"), "4", "git", "+2", "up", S("today")),
		}},
		Actions: []DeclarativeAction{{
			ID:      "ping",
			Type:    "toast",
			Message: S("pong"),
			Tone:    "success",
		}},
	}

	pluginScope, err := reg.MountDeclarativePlugin(root, cat, manifest)
	if err != nil {
		t.Fatalf("mount failed: %v", err)
	}
	if _, ok := reg.LookupPage("/p/git-insights"); !ok {
		t.Fatalf("expected mounted page")
	}
	if got := cat.T("zh-CN", "plugin.git-insights.nav", nil); got != "Git 洞察" {
		t.Fatalf("expected plugin i18n, got %q", got)
	}
	if resp, ok, err := reg.InvokeAction("git-insights", "ping", &Request{}); !ok || err != nil || resp.ToastMsg.Literal != "pong" {
		t.Fatalf("unexpected action result: %+v %v %v", resp, ok, err)
	}

	pluginScope.Close()
	if _, ok := reg.LookupPage("/p/git-insights"); ok {
		t.Fatalf("page must be removed after scope close")
	}
	if len(reg.SlotEntries(SlotDashboardWidgets)) != 0 {
		t.Fatalf("slot must be removed after scope close")
	}
	if got := cat.T("zh-CN", "plugin.git-insights.nav", nil); !strings.Contains(got, "plugin.git-insights.nav") {
		t.Fatalf("i18n must revert after scope close, got %q", got)
	}
}

func TestAllKindsUniqueAndJSONRoundTrip(t *testing.T) {
	t.Parallel()

	harnessKinds := HarnessKinds()
	if len(harnessKinds) != 72 {
		t.Fatalf("expected 72 canonical Harness TailAdmin AST kinds, got %d", len(harnessKinds))
	}
	societyKinds := SocietyKinds()
	if len(societyKinds) != 5 {
		t.Fatalf("expected 5 Society v2 extension AST kinds, got %d", len(societyKinds))
	}
	kinds := AllKinds()
	if len(kinds) != 77 {
		t.Fatalf("expected 77 total canonical AST kinds, got %d", len(kinds))
	}
	seen := make(map[Kind]bool, len(kinds))
	for _, k := range kinds {
		if k == "" || seen[k] {
			t.Fatalf("invalid or duplicate kind: %q", k)
		}
		seen[k] = true
	}

	sample := Node{
		Kind:   KindChatWorkspace,
		Ribbon: &RibbonSpec{Text: S("NEW"), Tone: "brand", Variant: "corner"},
		ChatWorkspace: &ChatWorkspaceSpec{
			SessionID:       "s1",
			Mode:            "PTC",
			ThinkingEnabled: true,
			StarterPrompts:  []StarterPrompt{{Title: S("Analyze"), Prompt: "hello"}},
		},
	}
	raw, err := json.Marshal(sample)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var out Node
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if out.Kind != KindChatWorkspace || out.ChatWorkspace == nil || out.ChatWorkspace.SessionID != "s1" || out.Ribbon == nil {
		t.Fatalf("round-trip mismatch: %+v", out)
	}
}

func TestSocietyExtensionComponentsAndSlots(t *testing.T) {
	t.Parallel()

	// Verify all 8 standard Society UI slot constants.
	expectedSlots := map[string]string{
		"SlotDashboardWidgets": SlotDashboardWidgets,
		"SlotProviderCards":    SlotProviderCards,
		"SlotAccountDetail":    SlotAccountDetail,
		"SlotAccountActions":   SlotAccountActions,
		"SlotActivityActions":  SlotActivityActions,
		"SlotPluginInspect":    SlotPluginInspect,
		"SlotSettingsTabs":     SlotSettingsTabs,
		"SlotHeaderUser":       SlotHeaderUser,
	}
	wantSlots := map[string]string{
		"SlotDashboardWidgets": "dashboard.widgets",
		"SlotProviderCards":    "providers.cards",
		"SlotAccountDetail":    "account.detail",
		"SlotAccountActions":   "account.actions",
		"SlotActivityActions":  "activity.actions",
		"SlotPluginInspect":    "plugin.inspect",
		"SlotSettingsTabs":     "settings.tabs",
		"SlotHeaderUser":       "header.user",
	}
	for name, want := range wantSlots {
		if got := expectedSlots[name]; got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}

	capNode := CapabilityMatrix(S("Account Capabilities"), []CapabilityMatrixItem{
		{
			Key:            "messaging.send",
			Label:          S("Send Messages"),
			Category:       "messaging",
			StaticEnabled:  true,
			ActiveEnabled:  false,
			DisabledReason: S("Write guard is disabled"),
			Tone:           "warning",
		},
	})
	qrNode := QRAuthCard(S("Scan QR"), S("Use mobile app to scan"), QRAuthSpec{
		AccountID:    "acct-1",
		SessionID:    "auth-1",
		StepKind:     "qr",
		Status:       "pending",
		QRCodeData:   "https://example.com/login?token=abc",
		ExpiresInSec: 120,
		PollPath:     "/ui/accounts/acct-1/auth/poll",
	})
	feedNode := ActivityFeed(S("Recent Activity"), []ActivityFeedItem{
		{
			ID:        "evt-1",
			Seq:       42,
			AccountID: "acct-1",
			Platform:  "telegram",
			EventKind: "message.received",
			Time:      "2026-12-24T10:00:00Z",
			Title:     S("New message from Alice"),
			Summary:   S("/ping"),
			Badges:    []Node{Badge(S("telegram"), "info", "light")},
		},
	})
	permNode := PermissionBadges(S("Plugin Permissions"), []PermissionBadgeItem{
		{
			Permission:  "events",
			Label:       S("Read Events"),
			Granted:     true,
			Description: S("Subscribe to normalized events"),
			Tone:        "success",
		},
		{
			Permission: "accounts:write",
			Label:      S("Write Accounts"),
			Granted:    false,
			Sensitive:  true,
			Tone:       "warning",
		},
	})

	composite := Stack("col", 4, capNode, qrNode, feedNode, permNode)
	if err := SanitizeDeclarativeNode(&composite); err != nil {
		t.Fatalf("expected valid Society extension composite node to pass sanitization: %v", err)
	}

	raw, err := json.Marshal(composite)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var decoded Node
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if len(decoded.Children) != 4 {
		t.Fatalf("expected 4 children, got %d", len(decoded.Children))
	}
	if decoded.Children[0].Kind != KindCapabilityMatrix || len(decoded.Children[0].CapabilityItems) != 1 {
		t.Fatalf("capability matrix round-trip mismatch: %+v", decoded.Children[0])
	}
	if decoded.Children[1].Kind != KindQRAuth || decoded.Children[1].QRAuth == nil || decoded.Children[1].QRAuth.AccountID != "acct-1" {
		t.Fatalf("qr auth round-trip mismatch: %+v", decoded.Children[1])
	}
	if decoded.Children[2].Kind != KindActivityFeed || len(decoded.Children[2].ActivityItems) != 1 || decoded.Children[2].ActivityItems[0].Seq != 42 {
		t.Fatalf("activity feed round-trip mismatch: %+v", decoded.Children[2])
	}
	if decoded.Children[3].Kind != KindPermissionBadges || len(decoded.Children[3].Permissions) != 2 {
		t.Fatalf("permission badges round-trip mismatch: %+v", decoded.Children[3])
	}
}

func TestMountDeclarativePluginRejectsHTMLFragment(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		manifest DeclarativePluginManifest
	}{
		{
			name: "nested_in_page",
			manifest: DeclarativePluginManifest{
				ID: "bad-page",
				Pages: []DeclarativePage{{
					ID:    "p",
					Path:  "/p/bad-page",
					Title: S("Bad"),
					Node:  Stack("col", 2, HTMLFragment("<script>alert(1)</script>")),
				}},
			},
		},
		{
			name: "raw_html_kind_in_page",
			manifest: DeclarativePluginManifest{
				ID: "bad-raw-html",
				Pages: []DeclarativePage{{
					ID:    "p",
					Path:  "/p/bad-raw",
					Title: S("Bad Raw"),
					Node:  Node{Kind: KindRawHTML, Value: "<div>x</div>"},
				}},
			},
		},
		{
			name: "nested_in_slot_table_cell",
			manifest: DeclarativePluginManifest{
				ID: "bad-slot",
				Slots: []DeclarativeSlot{{
					Slot: SlotDashboardWidgets,
					ID:   "s",
					Node: Node{
						Kind: KindTable,
						Rows: [][]TableCell{{{Node: &Node{Kind: KindHTMLFragment, HTML: "<b>x</b>"}}}},
					},
				}},
			},
		},
		{
			name: "nested_in_action",
			manifest: DeclarativePluginManifest{
				ID: "bad-action",
				Actions: []DeclarativeAction{{
					ID:   "a",
					Type: "modal",
					Node: &Node{Kind: KindModal, Body: []Node{HTMLFragment("<div>x</div>")}},
				}},
			},
		},
		{
			name: "script_tag_in_slot_title",
			manifest: DeclarativePluginManifest{
				ID: "bad-script-title",
				Slots: []DeclarativeSlot{{
					Slot: SlotDashboardWidgets,
					ID:   "s",
					Node: Card(S("Hello <SCRIPT>alert(1)</SCRIPT>")),
				}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg := NewRegistry()
			sc, err := reg.MountDeclarativePlugin(nil, nil, tc.manifest)
			if err == nil {
				sc.Close()
				t.Fatalf("expected error rejecting unsafe node in %s", tc.name)
			}
			if len(reg.Pages()) != 0 || len(reg.SlotEntries(SlotDashboardWidgets)) != 0 {
				t.Fatalf("expected nothing mounted on rejection")
			}
		})
	}
}

func TestSanitizeDeclarativeNode(t *testing.T) {
	t.Parallel()

	if err := SanitizeDeclarativeNode(nil); err != nil {
		t.Fatalf("nil node should be allowed: %v", err)
	}

	safeCode := CodeBlock("html", S("Example"), "<script>console.log('demo')</script>")
	if err := SanitizeDeclarativeNode(&safeCode); err != nil {
		t.Fatalf("escaped CodeBlock source should be allowed: %v", err)
	}

	unsafeCases := []struct {
		name string
		node Node
	}{
		{
			name: "html_fragment",
			node: HTMLFragment("<b>hi</b>"),
		},
		{
			name: "raw_html_kind",
			node: Node{Kind: KindRawHTML},
		},
		{
			name: "disguised_html_payload",
			node: Node{Kind: KindCard, HTML: "<img src=x onerror=alert(1)>"},
		},
		{
			name: "script_in_sandbox_srcdoc",
			node: SandboxIsland(S("Widget"), "<div><script>alert(1)</script></div>", "200px"),
		},
		{
			name: "script_in_i18n_locales",
			node: Card(L(map[string]string{"en-US": "ok", "zh-CN": "<script >evil()</script>"})),
		},
		{
			name: "javascript_href",
			node: Link(S("Click"), "  java\tscript:alert(1)", "brand", false),
		},
		{
			name: "data_html_qr_auth_url",
			node: QRAuthCard(S("Auth"), S("Desc"), QRAuthSpec{AuthURL: "data:text/html,<svg onload=alert(1)>"}),
		},
		{
			name: "nested_in_activity_feed",
			node: ActivityFeed(S("Feed"), []ActivityFeedItem{
				{
					ID:    "e1",
					Title: S("Safe"),
					Body:  []Node{{Kind: KindRawHTML}},
				},
			}),
		},
		{
			name: "unsafe_publish_preview_media_url",
			node: PublishPreview(S("Preview"), PublishPreviewSpec{
				MediaURLs: []string{"javascript:alert(1)"},
			}),
		},
		{
			name: "unsafe_publish_preview_body_script",
			node: PublishPreview(S("Preview"), PublishPreviewSpec{
				Body: "<script>alert(1)</script>",
			}),
		},
	}

	for _, tc := range unsafeCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			n := tc.node
			if err := SanitizeDeclarativeNode(&n); err == nil {
				t.Fatalf("expected SanitizeDeclarativeNode to reject %s", tc.name)
			}
		})
	}

	// Excessively deep tree guard.
	deep := Node{Kind: KindCard}
	for range maxDeclarativeDepth + 5 {
		deep = Node{Kind: KindStack, Children: []Node{deep}}
	}
	if err := SanitizeDeclarativeNode(&deep); err == nil {
		t.Fatalf("expected deep node tree exceeding max depth to be rejected")
	}
}

func TestRegistryConcurrentAccess(t *testing.T) {
	t.Parallel()

	reg := NewRegistry()
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			disposePage := reg.RegisterPage(PageSpec{
				ID:    "p",
				Path:  "/p/concurrent",
				Order: idx,
				Render: func(_ *Request) (Node, error) {
					return Card(S("ok")), nil
				},
			})
			disposeSlot := reg.RegisterSlot(SlotAccountDetail, SlotEntry{
				ID:    "s",
				Order: idx,
				Render: func(_ *Request) (Node, error) {
					return Badge(S("ok"), "success", "light"), nil
				},
			})
			disposeAct := reg.RegisterAction("plug", "act", func(_ *Request) (ActionResponse, error) {
				return ActionResponse{Type: ResponseToast, ToastMsg: S("ok")}, nil
			})
			_ = reg.Pages()
			_, _ = reg.LookupPage("/p/concurrent")
			_ = reg.SlotEntries(SlotAccountDetail)
			_, _, _ = reg.InvokeAction("plug", "act", &Request{})
			disposeAct()
			disposeSlot()
			disposePage()
		}(i)
	}
	wg.Wait()
}
