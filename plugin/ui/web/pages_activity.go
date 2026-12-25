package web

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/ui"
)

func (s *Server) registerActivityPageAndActions() {
	s.root.Effect(s.registry.RegisterPage(ui.PageSpec{
		ID:       "activity",
		Path:     "/activity",
		Group:    "menu",
		Title:    ui.T("ui.nav.activity"),
		Icon:     "activity",
		Order:    40,
		PluginID: "ui.web",
		Render:   s.renderActivityPage,
	}))

	s.root.Effect(s.registry.RegisterAction("activity", "compose", s.actionActivityCompose))
}

func (s *Server) renderActivityPage(req *ui.Request) (ui.Node, error) {
	ctx := req.Context()
	filterAccount := strings.TrimSpace(req.Form["account_id"])
	filterPlatform := strings.TrimSpace(req.Form["platform"])
	filterTopic := strings.TrimSpace(req.Form["topic"])

	var accounts []domain.Account
	if s.eng != nil {
		accounts, _ = s.eng.ListAccounts(ctx, storage.AccountFilter{})
	}

	evFilter := storage.EventFilter{}
	if filterAccount != "" {
		evFilter.AccountIDs = []string{filterAccount}
	}
	if filterPlatform != "" {
		evFilter.Platforms = []string{filterPlatform}
	}
	if filterTopic != "" {
		evFilter.Topics = []string{filterTopic}
	}

	var events []domain.EventEnvelope
	if s.store != nil {
		events, _ = s.store.ListEventsAfter(ctx, 0, evFilter, 50)
	}

	feedItems := make([]ui.ActivityFeedItem, 0, len(events))
	// Show newest first in feed UI.
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		title := ev.Topic
		summary := ev.PayloadJSON
		if ev.Message != nil {
			title = fmt.Sprintf("%s -> %s", ev.Message.SenderID, ev.Message.TargetID)
			summary = ev.Message.Text
		} else if ev.Publication != nil {
			title = ev.Publication.Title
			if title == "" {
				title = ev.Publication.PublicationID
			}
			summary = ev.Publication.Body
		} else if ev.Comment != nil {
			title = "Comment by " + ev.Comment.AuthorName
			summary = ev.Comment.Text
		}
		ts := ""
		if !ev.Timestamp.IsZero() {
			ts = ev.Timestamp.Format("15:04:05")
		}
		feedItems = append(feedItems, ui.ActivityFeedItem{
			ID:        ev.EventID,
			Seq:       ev.Cursor,
			AccountID: ev.AccountID,
			Platform:  ev.Platform,
			EventKind: ev.Topic,
			Time:      ts,
			Title:     ui.S(title),
			Summary:   ui.S(summary),
			Tone:      "info",
		})
	}

	// Build SSE stream URL honoring active filters.
	qs := url.Values{}
	if filterAccount != "" {
		qs.Set("account_id", filterAccount)
	}
	if filterPlatform != "" {
		qs.Set("platform", filterPlatform)
	}
	if filterTopic != "" {
		qs.Set("topic", filterTopic)
	}
	sseURL := "/ui/stream/events"
	if enc := qs.Encode(); enc != "" {
		sseURL += "?" + enc
	}

	liveWidget := ui.HTMLFragment(`<div class="rounded-2xl border border-gray-200 bg-white p-4 dark:border-gray-800 dark:bg-white/[0.03]">
		<div class="flex flex-wrap items-center justify-between gap-3">
			<div class="inline-flex items-center gap-2 text-xs font-semibold text-gray-800 dark:text-white">
				<span id="sse-dot" class="size-2 rounded-full bg-green-500"></span>
				<span>` + esc(s.catalog.T(req.Locale, "ui.activity.live_stream", nil)) + `</span>
				<code class="rounded bg-gray-100 px-1.5 py-0.5 font-mono text-[11px] text-gray-500 dark:bg-gray-800 dark:text-gray-300">` + esc(sseURL) + `</code>
			</div>
			<form method="get" action="/activity" class="flex flex-wrap items-center gap-2">
				<input name="account_id" value="` + escAttr(filterAccount) + `" placeholder="account_id" class="h-8 rounded-lg border border-gray-200 bg-gray-50 px-2.5 text-xs dark:border-gray-700 dark:bg-gray-900">
				<input name="platform" value="` + escAttr(filterPlatform) + `" placeholder="platform" class="h-8 rounded-lg border border-gray-200 bg-gray-50 px-2.5 text-xs dark:border-gray-700 dark:bg-gray-900">
				<input name="topic" value="` + escAttr(filterTopic) + `" placeholder="topic" class="h-8 rounded-lg border border-gray-200 bg-gray-50 px-2.5 text-xs dark:border-gray-700 dark:bg-gray-900">
				<button type="submit" class="` + escAttr(buttonVariantClasses("outline", "sm")) + `">` + esc(s.catalog.T(req.Locale, "ui.activity.filter", nil)) + `</button>
			</form>
		</div>
		<ul id="sse-live-list" class="mt-3 space-y-1.5 font-mono text-xs text-gray-600 dark:text-gray-300"></ul>
		<script>(function(){if(!window.EventSource)return;var list=document.getElementById('sse-live-list');if(!list)return;var es=new EventSource('` + escJS(sseURL) + `');es.addEventListener('message',function(e){var li=document.createElement('li');li.className='rounded-lg border border-gray-100 bg-gray-50 px-3 py-1.5 dark:border-gray-800 dark:bg-gray-900';li.textContent=e.data;list.prepend(li);while(list.children.length>20)list.removeChild(list.lastChild);});})();</script>
	</div>`)

	// Capability-aware quick composer.
	accOpts := make([]ui.SelectOption, 0, len(accounts))
	selectedAcc := filterAccount
	var composerAlerts []ui.Node
	for _, acc := range accounts {
		label := acc.AccountID + " (" + acc.ProviderID + ")"
		if !acc.WriteEnabled {
			label += " [RO]"
		}
		accOpts = append(accOpts, ui.SelectOption{Value: acc.AccountID, Label: ui.S(label)})
		if selectedAcc == "" {
			selectedAcc = acc.AccountID
		}
	}

	canSend := true
	canPublish := true
	if selectedAcc != "" && s.eng != nil {
		if rep, err := s.eng.GetCapabilities(ctx, selectedAcc); err == nil {
			canSend = rep.ActiveCaps.Has(capability.MessagingSend)
			canPublish = rep.ActiveCaps.Has(capability.PublishText) || rep.ActiveCaps.Has(capability.PublishArticleHTML)
			if !canSend {
				if reason, ok := rep.Reason(capability.MessagingSend); ok && !reason.IsZero() {
					composerAlerts = append(composerAlerts, ui.Alert("warning", ui.S(selectedAcc+" — Messaging Restricted"), reason))
				}
			}
		}
	}

	modeOpts := []ui.SelectOption{}
	if canSend {
		modeOpts = append(modeOpts, ui.SelectOption{Value: "message", Label: ui.T("ui.common.send")})
	}
	if canPublish {
		modeOpts = append(modeOpts, ui.SelectOption{Value: "publish", Label: ui.T("ui.common.publish")})
	}
	if len(modeOpts) == 0 {
		modeOpts = []ui.SelectOption{
			{Value: "message", Label: ui.T("ui.common.send")},
			{Value: "publish", Label: ui.T("ui.common.publish")},
		}
	}

	var composerExtras []ui.Node
	var previewAcc domain.Account
	var previewSchemas []provider.ExtraSchema
	if selectedAcc != "" {
		var schemas []provider.ExtraSchema
		previewAcc, schemas = s.accountExtraSchemas(ctx, selectedAcc)
		previewSchemas = schemas
		scopeName := "message"
		if modeOpts[0].Value == "publish" {
			scopeName = "publication"
		}
		composerExtras = buildExtraSchemaFields(schemas, scopeName)
	}

	composerFields := []ui.Node{
		{Kind: ui.KindSelect, FieldName: "account_id", Label: ui.S("Account"), Value: selectedAcc, Options: accOpts, Required: true},
		{Kind: ui.KindSelect, FieldName: "mode", Label: ui.S("Mode"), Value: modeOpts[0].Value, Options: modeOpts},
		{Kind: ui.KindInput, FieldName: "target_id", Label: ui.S("Target ID / Title"), Placeholder: ui.S("Target ID (for message) or Title (for publish)")},
		{Kind: ui.KindTextarea, FieldName: "content", Label: ui.S("Content"), Required: true, RowsCount: 4},
	}
	composerFields = append(composerFields, composerExtras...)

	composerForm := ui.Node{
		Kind:        ui.KindForm,
		ID:          "activity-composer-form",
		Fields:      composerFields,
		SubmitLabel: ui.T("ui.common.send"),
		Action: &ui.ActionRef{
			Plugin: "activity",
			Action: "compose",
			Target: "#ui-overlay",
		},
	}

	composerBody := append(composerAlerts, composerForm)
	if selectedAcc != "" && canPublish {
		pName := previewAcc.DisplayName
		if pName == "" {
			pName = selectedAcc
		}
		composerBody = append(composerBody, ui.PublishPreview(ui.S("Publish Preview"), ui.PublishPreviewSpec{
			Platform:      previewAcc.Platform,
			AccountName:   pName,
			Handle:        previewAcc.Handle,
			Body:          "Ready to publish via " + selectedAcc,
			ExtrasSummary: summarizeDefaultExtras(previewSchemas, "publication"),
		}))
	}
	if extra := s.renderSlotNodes(req, ui.SlotActivityActions); len(extra) > 0 {
		composerBody = append(composerBody, extra...)
	}
	composerCard := ui.Card(ui.T("ui.activity.composer"), composerBody...)

	feedNode := ui.ActivityFeed(ui.T("ui.activity.title"), feedItems)

	return ui.Stack("col", 6,
		liveWidget,
		ui.Grid(12, 5,
			ui.Col(12, 8, feedNode),
			ui.Col(12, 4, composerCard),
		),
	), nil
}

func (s *Server) actionActivityCompose(req *ui.Request) (ui.ActionResponse, error) {
	if s.eng == nil {
		return ui.ActionResponse{}, fmt.Errorf("engine unavailable")
	}
	accountID := strings.TrimSpace(req.Form["account_id"])
	mode := strings.TrimSpace(req.Form["mode"])
	targetOrTitle := strings.TrimSpace(req.Form["target_id"])
	content := req.Form["content"]
	_, schemas := s.accountExtraSchemas(req.Context(), accountID)

	if mode == "publish" {
		pub, err := s.eng.PublishContent(req.Context(), accountID, provider.PublishContentRequest{
			Kind:   domain.ContentKindPost,
			Title:  targetOrTitle,
			Body:   content,
			Extras: extractExtrasFromForm(req.Form, schemas, "publication"),
		})
		if err != nil {
			return ui.ActionResponse{}, err
		}
		return ui.ActionResponse{
			Type:        ui.ResponseReload,
			Refresh:     true,
			RefreshPath: "/activity",
			ToastMsg:    ui.S("Published " + pub.PublicationID),
			Tone:        "success",
		}, nil
	}

	msg, err := s.eng.SendMessage(req.Context(), accountID, provider.SendMessageRequest{
		TargetID: targetOrTitle,
		Kind:     domain.MessageKindText,
		Text:     content,
		Extras:   extractExtrasFromForm(req.Form, schemas, "message"),
	})
	if err != nil {
		return ui.ActionResponse{}, err
	}
	return ui.ActionResponse{
		Type:        ui.ResponseReload,
		Refresh:     true,
		RefreshPath: "/activity",
		ToastMsg:    ui.S("Sent message " + msg.MessageID),
		Tone:        "success",
	}, nil
}
