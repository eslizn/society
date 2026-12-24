package gojascript

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/scheduler"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/ui"
)

type execMode int

const (
	modeTestScope execMode = iota
	modeLiveMain
	modeLiveWaterfallInit
	modeLiveWaterfallExec
	modeDriverBootstrap
)

type bindEnv struct {
	rt           *Runtime
	pluginID     string
	sourceCode   string
	perms        []domain.PluginPermission
	allowedHosts []string
	sc           *scope.Scope
	host         script.HostAPI
	uiReg        *ui.Registry
	catalog      *i18n.Catalog
	kvStore      storage.PluginKVStore
	logs         *consoleRing
	mp           *mountedPlugin // nil in TestScope / DriverBootstrap
	mode         execMode

	// Ephemeral scratch KV used inside TestScope so validation never mutates live storage.
	testKVMu sync.Mutex
	testKV   map[string]storage.PluginKVEntry

	// Validation / bootstrap capture state.
	mu                sync.Mutex
	registeredTopics  []string
	registeredHooks   int
	registeredCrons   int
	registeredSpecs   []parsedProviderSpec
	driverCaptureType string
	capturedSpec      *parsedProviderSpec
}

func (b *bindEnv) currentMode() execMode {
	if b.mp != nil && b.mode == modeLiveWaterfallInit {
		if b.mp.wfInitDone.Load() {
			return modeLiveWaterfallExec
		}
	}
	return b.mode
}

func (b *bindEnv) getCtx() context.Context {
	if b.mp != nil {
		if b.mode == modeLiveWaterfallInit {
			if c := b.mp.wfCtx; c != nil {
				return c
			}
		} else if c := b.mp.currentCtx; c != nil {
			return c
		}
	}
	return context.Background()
}

func (b *bindEnv) now() time.Time {
	return b.rt.nowTime(b.host)
}

func (b *bindEnv) buildJSContext(vm *goja.Runtime) *goja.Object {
	jsCtx := vm.NewObject()
	_ = jsCtx.Set("id", b.pluginID)
	_ = jsCtx.Set("plugin_id", b.pluginID)

	_ = jsCtx.Set("events", b.buildEventsAPI(vm))
	_ = jsCtx.Set("hooks", b.buildHooksAPI(vm))
	_ = jsCtx.Set("accounts", b.buildAccountsAPI(vm))
	_ = jsCtx.Set("ui", b.buildUIAPI(vm))
	schedObj := b.buildSchedulerAPI(vm)
	_ = jsCtx.Set("scheduler", schedObj)
	_ = jsCtx.Set("cron", schedObj)
	_ = jsCtx.Set("kv", b.buildKVAPI(vm))
	_ = jsCtx.Set("http", b.rt.buildHTTPObject(vm, b.perms, b.allowedHosts, b.getCtx, b.checkHTTPAllowed))
	provObj := b.buildProvidersAPI(vm)
	_ = jsCtx.Set("providers", provObj)
	_ = jsCtx.Set("provider", provObj)

	return jsCtx
}

func (b *bindEnv) checkHTTPAllowed() error {
	switch b.currentMode() {
	case modeTestScope:
		return domain.WrapError(domain.ErrPluginValidationFailed, "external HTTP requests are disallowed during TestScope validation")
	case modeLiveWaterfallInit, modeLiveWaterfallExec:
		return domain.WrapError(domain.ErrPermissionDenied, "waterfall hook fast-path forbids external HTTP requests")
	default:
		return nil
	}
}

func (b *bindEnv) checkAccountWriteAllowed() error {
	switch b.currentMode() {
	case modeTestScope:
		return domain.WrapError(domain.ErrPluginValidationFailed, "outbound account writes are disallowed during TestScope validation")
	case modeLiveWaterfallInit, modeLiveWaterfallExec:
		return domain.WrapError(domain.ErrPermissionDenied, "waterfall hook fast-path forbids outbound account writes")
	case modeDriverBootstrap:
		return domain.WrapError(domain.ErrPermissionDenied, "outbound account writes are disallowed during provider bootstrap")
	default:
		return nil
	}
}

// -----------------------------------------------------------------------------
// (1) Events & Accounts
// -----------------------------------------------------------------------------

func normalizeEventTopic(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case engine.TopicInboundMessage.Name(), "message.received", "inbound.message":
		return engine.TopicInboundMessage.Name(), true
	case engine.TopicAccountStatus.Name(), "account.status", "account.ready":
		return engine.TopicAccountStatus.Name(), true
	case engine.TopicAuthChallenge.Name(), "auth.challenge":
		return engine.TopicAuthChallenge.Name(), true
	case engine.TopicEngagement.Name(), "comment.created", "engagement":
		return engine.TopicEngagement.Name(), true
	case engine.TopicPublication.Name(), "publication.completed", "publication":
		return engine.TopicPublication.Name(), true
	case engine.TopicSystem.Name(), "system":
		return engine.TopicSystem.Name(), true
	default:
		return "", false
	}
}

func (b *bindEnv) buildEventsAPI(vm *goja.Runtime) *goja.Object {
	eventsObj := vm.NewObject()
	_ = eventsObj.Set("on", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionReadEvents); err != nil {
			throwGoError(vm, err)
		}
		if len(call.Arguments) < 2 {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.events.on(topic, fn) requires 2 arguments"))
		}
		rawTopic := call.Argument(0).String()
		canonical, ok := normalizeEventTopic(rawTopic)
		if !ok {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported event topic %q", rawTopic)))
		}
		fn, ok := goja.AssertFunction(call.Argument(1))
		if !ok {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.events.on listener must be a function"))
		}

		b.mu.Lock()
		b.registeredTopics = append(b.registeredTopics, canonical)
		b.mu.Unlock()

		// Only subscribe to live EventBus in modeLiveMain.
		if b.currentMode() != modeLiveMain || b.host == nil || b.host.EventBus() == nil || b.mp == nil {
			return goja.Undefined()
		}

		bus := b.host.EventBus()
		subscribe := func(topic event.Topic[domain.EventEnvelope]) {
			event.OnPlugin(bus, b.sc, b.pluginID, topic, func(evCtx context.Context, ev domain.EventEnvelope) error {
				// Non-blocking enqueue into per-plugin bounded async Actor queue.
				b.mp.enqueue(actorTask{
					kind:    "event:" + canonical,
					eventID: ev.EventID,
					ctx:     carryOrigins(b.mp.actorCtx, evCtx),
					fn:      fn,
					arg:     envelopeToJSMap(ev),
				})
				return nil
			})
		}

		switch canonical {
		case engine.TopicInboundMessage.Name():
			subscribe(engine.TopicInboundMessage)
		case engine.TopicAccountStatus.Name():
			subscribe(engine.TopicAccountStatus)
		case engine.TopicAuthChallenge.Name():
			subscribe(engine.TopicAuthChallenge)
		case engine.TopicEngagement.Name():
			subscribe(engine.TopicEngagement)
		case engine.TopicPublication.Name():
			subscribe(engine.TopicPublication)
		case engine.TopicSystem.Name():
			subscribe(engine.TopicSystem)
		}
		return goja.Undefined()
	})
	return eventsObj
}

func (b *bindEnv) buildAccountsAPI(vm *goja.Runtime) *goja.Object {
	accObj := vm.NewObject()

	_ = accObj.Set("sendMessage", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionSendMessages); err != nil {
			throwGoError(vm, err)
		}
		if err := b.checkAccountWriteAllowed(); err != nil {
			throwGoError(vm, err)
		}
		if b.host == nil {
			throwGoError(vm, domain.WrapError(domain.ErrAccountNotReady, "host API is not attached"))
		}
		accountID, m, err := parseAccountCallArgs(call)
		if err != nil {
			throwGoError(vm, err)
		}
		var req provider.SendMessageRequest
		if err := decodeMapToStruct(m, &req); err != nil {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid sendMessage request: %v", err)))
		}
		if req.Kind == domain.MessageKindUnspecified && req.Text != "" {
			req.Kind = domain.MessageKindText
		}
		outCtx := event.WithPluginOrigin(b.getCtx(), b.pluginID)
		msg, err := b.host.SendMessage(outCtx, accountID, req)
		if err != nil {
			throwGoError(vm, err)
		}
		return vm.ToValue(structToJSMap(msg))
	})

	_ = accObj.Set("publishContent", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionPublishContent); err != nil {
			throwGoError(vm, err)
		}
		if err := b.checkAccountWriteAllowed(); err != nil {
			throwGoError(vm, err)
		}
		if b.host == nil {
			throwGoError(vm, domain.WrapError(domain.ErrAccountNotReady, "host API is not attached"))
		}
		accountID, m, err := parseAccountCallArgs(call)
		if err != nil {
			throwGoError(vm, err)
		}
		var req provider.PublishContentRequest
		if err := decodeMapToStruct(m, &req); err != nil {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid publishContent request: %v", err)))
		}
		if req.Kind == domain.ContentKindUnspecified {
			req.Kind = domain.ContentKindPost
		}
		outCtx := event.WithPluginOrigin(b.getCtx(), b.pluginID)
		pub, err := b.host.PublishContent(outCtx, accountID, req)
		if err != nil {
			throwGoError(vm, err)
		}
		return vm.ToValue(structToJSMap(pub))
	})

	_ = accObj.Set("replyComment", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionEngage); err != nil {
			throwGoError(vm, err)
		}
		if err := b.checkAccountWriteAllowed(); err != nil {
			throwGoError(vm, err)
		}
		if b.host == nil {
			throwGoError(vm, domain.WrapError(domain.ErrAccountNotReady, "host API is not attached"))
		}
		accountID, m, err := parseAccountCallArgs(call)
		if err != nil {
			throwGoError(vm, err)
		}
		var req provider.ReplyCommentRequest
		if err := decodeMapToStruct(m, &req); err != nil {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid replyComment request: %v", err)))
		}
		outCtx := event.WithPluginOrigin(b.getCtx(), b.pluginID)
		cmt, err := b.host.ReplyComment(outCtx, accountID, req)
		if err != nil {
			throwGoError(vm, err)
		}
		return vm.ToValue(structToJSMap(cmt))
	})

	_ = accObj.Set("get", func(call goja.FunctionCall) goja.Value {
		if !hasAnyPerm(b.perms,
			domain.PluginPermissionReadEvents,
			domain.PluginPermissionManageAccounts,
			domain.PluginPermissionSendMessages,
			domain.PluginPermissionPublishContent,
			domain.PluginPermissionEngage,
		) {
			throwGoError(vm, requirePerm(b.perms, domain.PluginPermissionManageAccounts))
		}
		if b.currentMode() == modeTestScope {
			return goja.Null()
		}
		if len(call.Arguments) < 1 {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.accounts.get(accountID) requires accountID"))
		}
		reader, ok := b.host.(accountReader)
		if !ok {
			return goja.Null()
		}
		acc, err := reader.GetAccount(b.getCtx(), strings.TrimSpace(call.Argument(0).String()))
		if err != nil {
			throwGoError(vm, err)
		}
		return vm.ToValue(structToJSMap(acc))
	})

	_ = accObj.Set("list", func(call goja.FunctionCall) goja.Value {
		if !hasAnyPerm(b.perms,
			domain.PluginPermissionReadEvents,
			domain.PluginPermissionManageAccounts,
			domain.PluginPermissionSendMessages,
			domain.PluginPermissionPublishContent,
			domain.PluginPermissionEngage,
		) {
			throwGoError(vm, requirePerm(b.perms, domain.PluginPermissionManageAccounts))
		}
		if b.currentMode() == modeTestScope {
			return vm.ToValue([]any{})
		}
		reader, ok := b.host.(accountReader)
		if !ok {
			return vm.ToValue([]any{})
		}
		var filter storage.AccountFilter
		if len(call.Arguments) >= 1 && !goja.IsUndefined(call.Argument(0)) && !goja.IsNull(call.Argument(0)) {
			if m, ok := call.Argument(0).Export().(map[string]any); ok {
				if p, ok := m["platform"].(string); ok {
					filter.Platform = p
				}
				if pid, ok := m["provider_id"].(string); ok {
					filter.ProviderID = pid
				}
				if st, ok := m["status"].(string); ok {
					filter.Status = domain.AccountStatus(st)
				}
			}
		}
		accs, err := reader.ListAccounts(b.getCtx(), filter)
		if err != nil {
			throwGoError(vm, err)
		}
		out := make([]any, len(accs))
		for i, a := range accs {
			out[i] = structToJSMap(a)
		}
		return vm.ToValue(out)
	})

	return accObj
}

// -----------------------------------------------------------------------------
// (2) Waterfall Hooks
// -----------------------------------------------------------------------------

func normalizeWaterfallTopic(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case engine.TopicHookInboundMessage.Name(), "before.message.receive", "inbound.message":
		return engine.TopicHookInboundMessage.Name(), true
	case engine.TopicHookOutboundSendMessage.Name(), "before.message.send", "outbound.send_message":
		return engine.TopicHookOutboundSendMessage.Name(), true
	case engine.TopicHookOutboundPublish.Name(), "before.content.publish", "outbound.publish":
		return engine.TopicHookOutboundPublish.Name(), true
	case engine.TopicHookOutboundReplyComment.Name(), "before.comment.reply", "outbound.reply_comment":
		return engine.TopicHookOutboundReplyComment.Name(), true
	default:
		return "", false
	}
}

func (b *bindEnv) buildHooksAPI(vm *goja.Runtime) *goja.Object {
	hooksObj := vm.NewObject()
	_ = hooksObj.Set("waterfall", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionHooks); err != nil {
			throwGoError(vm, err)
		}
		if len(call.Arguments) < 2 {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.hooks.waterfall(topic, fn) requires 2 arguments"))
		}
		rawTopic := call.Argument(0).String()
		canonical, ok := normalizeWaterfallTopic(rawTopic)
		if !ok {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported waterfall topic %q", rawTopic)))
		}
		fn, ok := goja.AssertFunction(call.Argument(1))
		if !ok {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.hooks.waterfall handler must be a function"))
		}

		b.mu.Lock()
		b.registeredHooks++
		b.mu.Unlock()

		// In modeLiveMain we only note that waterfall hooks exist; actual EventBus
		// registration happens in the dedicated waterfall VM (modeLiveWaterfallInit)
		// to prevent cross-plugin AB-BA lock deadlocks and keep waterfall fast-path
		// completely isolated from main VM I/O.
		if b.mode != modeLiveWaterfallInit || b.host == nil || b.host.EventBus() == nil || b.mp == nil {
			return goja.Undefined()
		}

		bus := b.host.EventBus()
		switch canonical {
		case engine.TopicHookInboundMessage.Name():
			event.OnPluginWaterfall(bus, b.sc, b.pluginID, engine.TopicHookInboundMessage, func(wfCtx context.Context, h engine.InboundMessageHook) (engine.InboundMessageHook, error) {
				payload := map[string]any{
					"account_id": h.AccountID,
					"envelope":   envelopeToJSMap(h.Envelope),
					"drop":       h.Drop,
				}
				if h.Envelope.Message != nil {
					payload["message"] = structToJSMap(h.Envelope.Message)
				}
				res, err := b.mp.execWaterfall(wfCtx, fn, payload)
				if err != nil {
					return h, err
				}
				return applyInboundHookResult(h, res)
			})
		case engine.TopicHookOutboundSendMessage.Name():
			event.OnPluginWaterfall(bus, b.sc, b.pluginID, engine.TopicHookOutboundSendMessage, func(wfCtx context.Context, h engine.OutboundSendMessageHook) (engine.OutboundSendMessageHook, error) {
				payload := map[string]any{
					"account_id": h.AccountID,
					"request":    structToJSMap(h.Request),
				}
				res, err := b.mp.execWaterfall(wfCtx, fn, payload)
				if err != nil {
					return h, err
				}
				return applyOutboundSendHookResult(h, res)
			})
		case engine.TopicHookOutboundPublish.Name():
			event.OnPluginWaterfall(bus, b.sc, b.pluginID, engine.TopicHookOutboundPublish, func(wfCtx context.Context, h engine.OutboundPublishHook) (engine.OutboundPublishHook, error) {
				payload := map[string]any{
					"account_id": h.AccountID,
					"request":    structToJSMap(h.Request),
				}
				res, err := b.mp.execWaterfall(wfCtx, fn, payload)
				if err != nil {
					return h, err
				}
				return applyOutboundPublishHookResult(h, res)
			})
		case engine.TopicHookOutboundReplyComment.Name():
			event.OnPluginWaterfall(bus, b.sc, b.pluginID, engine.TopicHookOutboundReplyComment, func(wfCtx context.Context, h engine.OutboundReplyCommentHook) (engine.OutboundReplyCommentHook, error) {
				payload := map[string]any{
					"account_id": h.AccountID,
					"request":    structToJSMap(h.Request),
				}
				res, err := b.mp.execWaterfall(wfCtx, fn, payload)
				if err != nil {
					return h, err
				}
				return applyOutboundReplyCommentHookResult(h, res)
			})
		}

		return goja.Undefined()
	})
	return hooksObj
}

func checkWaterfallRejection(res any) error {
	if b, ok := res.(bool); ok && !b {
		return domain.WrapError(domain.ErrPermissionDenied, "operation blocked by plugin waterfall hook")
	}
	m, ok := res.(map[string]any)
	if !ok {
		return nil
	}
	blocked, _ := m["block"].(bool)
	rejected, _ := m["reject"].(bool)
	if blocked || rejected {
		reason, _ := m["reason"].(string)
		if strings.TrimSpace(reason) == "" {
			reason = "operation blocked by plugin waterfall hook"
		}
		return domain.WrapError(domain.ErrPermissionDenied, reason)
	}
	return nil
}

func applyInboundHookResult(h engine.InboundMessageHook, res any) (engine.InboundMessageHook, error) {
	if res == nil {
		return h, nil
	}
	if b, ok := res.(bool); ok {
		if !b {
			h.Drop = true
		}
		return h, nil
	}
	m, ok := res.(map[string]any)
	if !ok {
		return h, nil
	}
	if err := checkWaterfallRejection(m); err != nil {
		return h, err
	}
	if drop, ok := m["drop"].(bool); ok {
		h.Drop = drop
	}
	if envMap, ok := m["envelope"].(map[string]any); ok {
		if err := decodeMapToStruct(envMap, &h.Envelope); err != nil {
			return h, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid mutated envelope: %v", err))
		}
	}
	if msgMap, ok := m["message"].(map[string]any); ok {
		var msg domain.Message
		if h.Envelope.Message != nil {
			msg = *h.Envelope.Message
		}
		if err := decodeMapToStruct(msgMap, &msg); err != nil {
			return h, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid mutated message: %v", err))
		}
		h.Envelope.Message = &msg
	}
	return h, nil
}

func applyOutboundSendHookResult(h engine.OutboundSendMessageHook, res any) (engine.OutboundSendMessageHook, error) {
	if res == nil {
		return h, nil
	}
	if err := checkWaterfallRejection(res); err != nil {
		return h, err
	}
	m, ok := res.(map[string]any)
	if !ok {
		return h, nil
	}
	reqMap, hasReq := m["request"].(map[string]any)
	if !hasReq {
		reqMap = m
	}
	if err := decodeMapToStruct(reqMap, &h.Request); err != nil {
		return h, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid mutated send request: %v", err))
	}
	return h, nil
}

func applyOutboundPublishHookResult(h engine.OutboundPublishHook, res any) (engine.OutboundPublishHook, error) {
	if res == nil {
		return h, nil
	}
	if err := checkWaterfallRejection(res); err != nil {
		return h, err
	}
	m, ok := res.(map[string]any)
	if !ok {
		return h, nil
	}
	reqMap, hasReq := m["request"].(map[string]any)
	if !hasReq {
		reqMap = m
	}
	if err := decodeMapToStruct(reqMap, &h.Request); err != nil {
		return h, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid mutated publish request: %v", err))
	}
	return h, nil
}

func applyOutboundReplyCommentHookResult(h engine.OutboundReplyCommentHook, res any) (engine.OutboundReplyCommentHook, error) {
	if res == nil {
		return h, nil
	}
	if err := checkWaterfallRejection(res); err != nil {
		return h, err
	}
	m, ok := res.(map[string]any)
	if !ok {
		return h, nil
	}
	reqMap, hasReq := m["request"].(map[string]any)
	if !hasReq {
		reqMap = m
	}
	if err := decodeMapToStruct(reqMap, &h.Request); err != nil {
		return h, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid mutated reply comment request: %v", err))
	}
	return h, nil
}

// -----------------------------------------------------------------------------
// (3) Declarative SDUI
// -----------------------------------------------------------------------------

func normalizePluginPagePath(pluginID, rawPath, pageID string) string {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		if pageID != "" && pageID != pluginID {
			return "/p/" + pluginID + "/" + strings.TrimLeft(pageID, "/")
		}
		return "/p/" + pluginID
	}
	if !strings.HasPrefix(p, "/") {
		return "/p/" + pluginID + "/" + strings.TrimLeft(p, "/")
	}
	return p
}

func (b *bindEnv) buildUIAPI(vm *goja.Runtime) *goja.Object {
	uiObj := vm.NewObject()

	_ = uiObj.Set("mount", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionUI); err != nil {
			throwGoError(vm, err)
		}
		if b.mode == modeLiveWaterfallInit || b.mode == modeDriverBootstrap {
			return goja.Undefined()
		}
		if len(call.Arguments) < 1 || goja.IsUndefined(call.Argument(0)) || goja.IsNull(call.Argument(0)) {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.ui.mount(manifest) requires a manifest object"))
		}
		raw, err := json.Marshal(normalizeUINodeKeys(call.Argument(0).Export()))
		if err != nil {
			throwGoError(vm, domain.WrapError(domain.ErrPluginValidationFailed, fmt.Sprintf("encode UI manifest: %v", err)))
		}
		var manifest ui.DeclarativePluginManifest
		if err := json.Unmarshal(raw, &manifest); err != nil {
			throwGoError(vm, domain.WrapError(domain.ErrPluginValidationFailed, fmt.Sprintf("decode UI manifest: %v", err)))
		}
		if strings.TrimSpace(manifest.ID) == "" {
			manifest.ID = b.pluginID
		}
		for i := range manifest.Pages {
			if manifest.Pages[i].ID == "" {
				manifest.Pages[i].ID = fmt.Sprintf("page-%d", i+1)
			}
			manifest.Pages[i].Path = normalizePluginPagePath(b.pluginID, manifest.Pages[i].Path, manifest.Pages[i].ID)
			if err := ui.SanitizeDeclarativeNode(&manifest.Pages[i].Node); err != nil {
				throwGoError(vm, wrapValidationError(err))
			}
		}
		for i := range manifest.Slots {
			if err := ui.SanitizeDeclarativeNode(&manifest.Slots[i].Node); err != nil {
				throwGoError(vm, wrapValidationError(err))
			}
		}
		for i := range manifest.Actions {
			if manifest.Actions[i].Node != nil {
				if err := ui.SanitizeDeclarativeNode(manifest.Actions[i].Node); err != nil {
					throwGoError(vm, wrapValidationError(err))
				}
			}
		}
		if b.uiReg != nil {
			uiScope, err := b.uiReg.MountDeclarativePlugin(b.sc, b.catalog, manifest)
			if err != nil {
				throwGoError(vm, wrapValidationError(err))
			}
			b.sc.Effect(uiScope.Close)
		}
		return goja.Undefined()
	})

	_ = uiObj.Set("registerPage", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionUI); err != nil {
			throwGoError(vm, err)
		}
		if b.mode == modeLiveWaterfallInit || b.mode == modeDriverBootstrap {
			return goja.Undefined()
		}
		if len(call.Arguments) < 1 {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.ui.registerPage(spec) requires spec"))
		}
		specObj := call.Argument(0).ToObject(vm)
		rawMap, ok := call.Argument(0).Export().(map[string]any)
		if !ok {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.ui.registerPage spec must be an object"))
		}
		var decl ui.DeclarativePage
		_ = decodeAnyToStruct(normalizeUINodeKeys(rawMap), &decl)
		if decl.ID == "" {
			decl.ID = b.pluginID
		}
		decl.Path = normalizePluginPagePath(b.pluginID, decl.Path, decl.ID)

		renderVal := specObj.Get("render")
		renderFn, hasRender := goja.AssertFunction(renderVal)
		if !hasRender {
			if err := ui.SanitizeDeclarativeNode(&decl.Node); err != nil {
				throwGoError(vm, wrapValidationError(err))
			}
		}
		if b.uiReg != nil {
			staticNode := decl.Node
			pageSpec := ui.PageSpec{
				ID:       decl.ID,
				Path:     decl.Path,
				Group:    decl.Group,
				Title:    decl.Title,
				Icon:     decl.Icon,
				Badge:    decl.Badge,
				Order:    decl.Order,
				PluginID: b.pluginID,
			}
			if hasRender && b.mp != nil {
				mp := b.mp
				pageSpec.Render = func(req *ui.Request) (ui.Node, error) {
					res, err := mp.execMainCall(req.Context(), renderFn, uiReqToJSMap(req))
					if err != nil {
						return ui.Node{}, err
					}
					var node ui.Node
					if err := decodeAnyToStruct(normalizeUINodeKeys(res), &node); err != nil {
						return ui.Node{}, err
					}
					if err := ui.SanitizeDeclarativeNode(&node); err != nil {
						return ui.Node{}, err
					}
					return node, nil
				}
			} else {
				pageSpec.Render = func(_ *ui.Request) (ui.Node, error) {
					return staticNode, nil
				}
			}
			b.sc.Effect(b.uiReg.RegisterPage(pageSpec))
		}
		return goja.Undefined()
	})

	_ = uiObj.Set("registerSlot", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionUI); err != nil {
			throwGoError(vm, err)
		}
		if b.mode == modeLiveWaterfallInit || b.mode == modeDriverBootstrap {
			return goja.Undefined()
		}
		if len(call.Arguments) < 2 {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.ui.registerSlot(slot, spec) requires 2 arguments"))
		}
		slotName := strings.TrimSpace(call.Argument(0).String())
		if slotName == "" {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "slot name must not be empty"))
		}
		specObj := call.Argument(1).ToObject(vm)
		rawMap, ok := call.Argument(1).Export().(map[string]any)
		if !ok {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "slot spec must be an object"))
		}
		var decl ui.DeclarativeSlot
		_ = decodeAnyToStruct(normalizeUINodeKeys(rawMap), &decl)
		if decl.ID == "" {
			decl.ID = b.pluginID + "-slot"
		}
		renderVal := specObj.Get("render")
		renderFn, hasRender := goja.AssertFunction(renderVal)
		if !hasRender {
			if err := ui.SanitizeDeclarativeNode(&decl.Node); err != nil {
				throwGoError(vm, wrapValidationError(err))
			}
		}
		if b.uiReg != nil {
			staticNode := decl.Node
			entry := ui.SlotEntry{
				ID:       decl.ID,
				Order:    decl.Order,
				PluginID: b.pluginID,
			}
			if hasRender && b.mp != nil {
				mp := b.mp
				entry.Render = func(req *ui.Request) (ui.Node, error) {
					res, err := mp.execMainCall(req.Context(), renderFn, uiReqToJSMap(req))
					if err != nil {
						return ui.Node{}, err
					}
					var node ui.Node
					if err := decodeAnyToStruct(normalizeUINodeKeys(res), &node); err != nil {
						return ui.Node{}, err
					}
					if err := ui.SanitizeDeclarativeNode(&node); err != nil {
						return ui.Node{}, err
					}
					return node, nil
				}
			} else {
				entry.Render = func(_ *ui.Request) (ui.Node, error) {
					return staticNode, nil
				}
			}
			b.sc.Effect(b.uiReg.RegisterSlot(slotName, entry))
		}
		return goja.Undefined()
	})

	_ = uiObj.Set("onAction", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionUI); err != nil {
			throwGoError(vm, err)
		}
		if b.mode == modeLiveWaterfallInit || b.mode == modeDriverBootstrap {
			return goja.Undefined()
		}
		if len(call.Arguments) < 2 {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.ui.onAction(actionID, fn) requires 2 arguments"))
		}
		actionID := strings.TrimSpace(call.Argument(0).String())
		if actionID == "" {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "actionID must not be empty"))
		}
		fn, ok := goja.AssertFunction(call.Argument(1))
		if !ok {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.ui.onAction handler must be a function"))
		}
		if b.uiReg != nil && b.mp != nil {
			mp := b.mp
			b.sc.Effect(b.uiReg.RegisterAction(b.pluginID, actionID, func(req *ui.Request) (ui.ActionResponse, error) {
				res, err := mp.execMainCall(req.Context(), fn, uiReqToJSMap(req))
				if err != nil {
					return ui.ActionResponse{}, err
				}
				return decodeUIActionResponse(res)
			}))
		}
		return goja.Undefined()
	})

	return uiObj
}

// -----------------------------------------------------------------------------
// (4) Scheduler + Isolated KV
// -----------------------------------------------------------------------------

func (b *bindEnv) buildSchedulerAPI(vm *goja.Runtime) *goja.Object {
	schedObj := vm.NewObject()

	registerCron := func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionCron); err != nil {
			throwGoError(vm, err)
		}
		if len(call.Arguments) < 2 {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.scheduler.cron(spec, fn) requires 2 arguments"))
		}
		spec := strings.TrimSpace(call.Argument(0).String())
		if _, err := scheduler.ParseCron(spec); err != nil {
			throwGoError(vm, wrapValidationError(err))
		}
		fn, ok := goja.AssertFunction(call.Argument(1))
		if !ok {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "cron callback must be a function"))
		}

		b.mu.Lock()
		b.registeredCrons++
		b.mu.Unlock()

		if b.currentMode() != modeLiveMain || b.host == nil || b.host.Scheduler() == nil || b.mp == nil {
			return goja.Undefined()
		}

		mp := b.mp
		_, err := b.host.Scheduler().AddCron(b.sc, spec, func(jobCtx context.Context) {
			done := make(chan struct{})
			if !mp.enqueue(actorTask{
				kind: "cron:" + spec,
				ctx:  carryOrigins(mp.actorCtx, jobCtx),
				fn:   fn,
				done: done,
			}) {
				return
			}
			select {
			case <-done:
			case <-jobCtx.Done():
			case <-mp.stopCh:
			}
		})
		if err != nil {
			throwGoError(vm, err)
		}
		return goja.Undefined()
	}

	_ = schedObj.Set("cron", registerCron)
	_ = schedObj.Set("schedule", registerCron)

	_ = schedObj.Set("after", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionCron); err != nil {
			throwGoError(vm, err)
		}
		if len(call.Arguments) < 2 {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.scheduler.after(ms, fn) requires 2 arguments"))
		}
		ms, ok := toInt64(call.Argument(0).Export())
		if !ok || ms < 0 {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.scheduler.after delay must be a non-negative integer (ms)"))
		}
		fn, ok := goja.AssertFunction(call.Argument(1))
		if !ok {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.scheduler.after callback must be a function"))
		}

		b.mu.Lock()
		b.registeredCrons++
		b.mu.Unlock()

		if b.currentMode() != modeLiveMain || b.host == nil || b.host.Scheduler() == nil || b.mp == nil {
			return goja.Undefined()
		}

		mp := b.mp
		b.host.Scheduler().After(b.sc, time.Duration(ms)*time.Millisecond, func(jobCtx context.Context) {
			done := make(chan struct{})
			if !mp.enqueue(actorTask{
				kind: "after",
				ctx:  carryOrigins(mp.actorCtx, jobCtx),
				fn:   fn,
				done: done,
			}) {
				return
			}
			select {
			case <-done:
			case <-jobCtx.Done():
			case <-mp.stopCh:
			}
		})
		return goja.Undefined()
	})

	return schedObj
}

const (
	maxKVKeyBytes   = 256
	maxKVValueBytes = 64 << 10 // 64 KiB
)

func (b *bindEnv) buildKVAPI(vm *goja.Runtime) *goja.Object {
	kvObj := vm.NewObject()

	_ = kvObj.Set("get", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionKVStorage); err != nil {
			throwGoError(vm, err)
		}
		if len(call.Arguments) < 1 {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.kv.get(key) requires key"))
		}
		key := strings.TrimSpace(call.Argument(0).String())
		if key == "" || len(key) > maxKVKeyBytes {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "invalid kv key"))
		}
		if b.currentMode() == modeTestScope {
			b.testKVMu.Lock()
			entry, ok := b.testKV[key]
			b.testKVMu.Unlock()
			if !ok {
				return goja.Null()
			}
			return decodeKVJSON(vm, entry.ValueJSON)
		}
		if b.kvStore == nil {
			return goja.Null()
		}
		entry, err := b.kvStore.GetPluginKV(b.getCtx(), b.pluginID, key)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return goja.Null()
			}
			throwGoError(vm, err)
		}
		return decodeKVJSON(vm, entry.ValueJSON)
	})

	_ = kvObj.Set("set", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionKVStorage); err != nil {
			throwGoError(vm, err)
		}
		mode := b.currentMode()
		if mode == modeLiveWaterfallInit {
			return goja.Undefined()
		}
		if mode == modeLiveWaterfallExec {
			throwGoError(vm, domain.WrapError(domain.ErrPermissionDenied, "waterfall hook fast-path forbids KV write operations"))
		}
		if len(call.Arguments) < 2 {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.kv.set(key, value) requires 2 arguments"))
		}
		key := strings.TrimSpace(call.Argument(0).String())
		if key == "" || len(key) > maxKVKeyBytes {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "invalid kv key"))
		}
		rawVal, err := json.Marshal(call.Argument(1).Export())
		if err != nil {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("encode kv value: %v", err)))
		}
		if len(rawVal) > maxKVValueBytes {
			throwGoError(vm, domain.WrapError(domain.ErrPayloadTooLarge, "kv value exceeds 64 KiB limit"))
		}
		now := b.now()
		if mode == modeTestScope {
			b.testKVMu.Lock()
			if b.testKV == nil {
				b.testKV = make(map[string]storage.PluginKVEntry)
			}
			b.testKV[key] = storage.PluginKVEntry{
				PluginID:  b.pluginID,
				Key:       key,
				ValueJSON: string(rawVal),
				UpdatedAt: now,
			}
			b.testKVMu.Unlock()
			return goja.Undefined()
		}
		if b.kvStore == nil {
			throwGoError(vm, domain.WrapError(domain.ErrAccountNotReady, "plugin KV store is not configured"))
		}
		if _, err := b.kvStore.SetPluginKV(b.getCtx(), b.pluginID, key, string(rawVal), now); err != nil {
			throwGoError(vm, err)
		}
		return goja.Undefined()
	})

	_ = kvObj.Set("delete", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionKVStorage); err != nil {
			throwGoError(vm, err)
		}
		mode := b.currentMode()
		if mode == modeLiveWaterfallInit {
			return goja.Undefined()
		}
		if mode == modeLiveWaterfallExec {
			throwGoError(vm, domain.WrapError(domain.ErrPermissionDenied, "waterfall hook fast-path forbids KV delete operations"))
		}
		if len(call.Arguments) < 1 {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.kv.delete(key) requires key"))
		}
		key := strings.TrimSpace(call.Argument(0).String())
		if key == "" {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "invalid kv key"))
		}
		if mode == modeTestScope {
			b.testKVMu.Lock()
			delete(b.testKV, key)
			b.testKVMu.Unlock()
			return goja.Undefined()
		}
		if b.kvStore == nil {
			return goja.Undefined()
		}
		if err := b.kvStore.DeletePluginKV(b.getCtx(), b.pluginID, key); err != nil && !errors.Is(err, domain.ErrNotFound) {
			throwGoError(vm, err)
		}
		return goja.Undefined()
	})

	_ = kvObj.Set("list", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionKVStorage); err != nil {
			throwGoError(vm, err)
		}
		prefix := ""
		limit := 100
		if len(call.Arguments) >= 1 && !goja.IsUndefined(call.Argument(0)) && !goja.IsNull(call.Argument(0)) {
			prefix = call.Argument(0).String()
		}
		if len(call.Arguments) >= 2 && !goja.IsUndefined(call.Argument(1)) && !goja.IsNull(call.Argument(1)) {
			if n, ok := toInt64(call.Argument(1).Export()); ok && n > 0 {
				limit = int(n)
			}
		}
		if b.currentMode() == modeTestScope {
			b.testKVMu.Lock()
			out := make([]any, 0, len(b.testKV))
			for k, e := range b.testKV {
				if prefix != "" && !strings.HasPrefix(k, prefix) {
					continue
				}
				var decoded any
				_ = json.Unmarshal([]byte(e.ValueJSON), &decoded)
				out = append(out, map[string]any{
					"key":        e.Key,
					"value":      decoded,
					"value_json": e.ValueJSON,
					"updated_at": e.UpdatedAt.UTC().Format(time.RFC3339Nano),
				})
				if limit > 0 && len(out) >= limit {
					break
				}
			}
			b.testKVMu.Unlock()
			return vm.ToValue(out)
		}
		if b.kvStore == nil {
			return vm.ToValue([]any{})
		}
		entries, err := b.kvStore.ListPluginKV(b.getCtx(), b.pluginID, prefix, limit)
		if err != nil {
			throwGoError(vm, err)
		}
		out := make([]any, len(entries))
		for i, e := range entries {
			var decoded any
			if jerr := json.Unmarshal([]byte(e.ValueJSON), &decoded); jerr != nil {
				decoded = e.ValueJSON
			}
			out[i] = map[string]any{
				"key":        e.Key,
				"value":      decoded,
				"value_json": e.ValueJSON,
				"updated_at": e.UpdatedAt.UTC().Format(time.RFC3339Nano),
			}
		}
		return vm.ToValue(out)
	})

	return kvObj
}

func decodeKVJSON(vm *goja.Runtime, raw string) goja.Value {
	if raw == "" {
		return goja.Null()
	}
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return vm.ToValue(raw)
	}
	return vm.ToValue(decoded)
}

// -----------------------------------------------------------------------------
// (5) Custom Lightweight Providers
// -----------------------------------------------------------------------------

func (b *bindEnv) buildProvidersAPI(vm *goja.Runtime) *goja.Object {
	provObj := vm.NewObject()
	_ = provObj.Set("register", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(b.perms, domain.PluginPermissionProvider); err != nil {
			throwGoError(vm, err)
		}
		if len(call.Arguments) < 1 || goja.IsUndefined(call.Argument(0)) || goja.IsNull(call.Argument(0)) {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.providers.register(spec) requires spec"))
		}
		parsed, err := parseProviderSpec(vm, b.pluginID, call.Argument(0))
		if err != nil {
			throwGoError(vm, err)
		}

		mode := b.currentMode()
		switch mode {
		case modeTestScope:
			// Validate spec only; disallow real provider activation in TestScope.
			b.mu.Lock()
			b.registeredSpecs = append(b.registeredSpecs, parsed)
			b.mu.Unlock()
		case modeDriverBootstrap:
			if b.driverCaptureType == "" || parsed.Descriptor.Type == b.driverCaptureType {
				cp := parsed
				b.capturedSpec = &cp
			}
		case modeLiveMain:
			if b.host != nil {
				factory := &gojaProviderFactory{
					rt:           b.rt,
					pluginID:     b.pluginID,
					sourceCode:   b.sourceCode,
					perms:        b.perms,
					allowedHosts: b.allowedHosts,
					desc:         parsed.Descriptor,
					kvStore:      b.kvStore,
					logs:         b.logs,
					parentScope:  b.sc,
				}
				if _, err := b.host.RegisterProvider(b.sc, factory); err != nil {
					throwGoError(vm, err)
				}
			}
		case modeLiveWaterfallInit, modeLiveWaterfallExec:
			// No-op in waterfall VM.
		}
		return goja.Undefined()
	})
	return provObj
}

// -----------------------------------------------------------------------------
// Helpers
// -----------------------------------------------------------------------------

func carryOrigins(base context.Context, src context.Context) context.Context {
	if base == nil {
		base = context.Background()
	}
	ctx := base
	for _, origin := range event.PluginOrigins(src) {
		ctx = event.WithPluginOrigin(ctx, origin)
	}
	return ctx
}

func parseAccountCallArgs(call goja.FunctionCall) (string, map[string]any, error) {
	if len(call.Arguments) == 0 {
		return "", nil, domain.WrapError(domain.ErrInvalidArgument, "missing request argument")
	}
	// Support both sendMessage({account_id, ...}) and sendMessage(accountID, {...}).
	if accID, ok := call.Argument(0).Export().(string); ok && len(call.Arguments) >= 2 {
		m, ok := call.Argument(1).Export().(map[string]any)
		if !ok {
			return "", nil, domain.WrapError(domain.ErrInvalidArgument, "request payload must be an object")
		}
		return strings.TrimSpace(accID), m, nil
	}
	m, ok := call.Argument(0).Export().(map[string]any)
	if !ok {
		return "", nil, domain.WrapError(domain.ErrInvalidArgument, "request payload must be an object")
	}
	accID, _ := m["account_id"].(string)
	accID = strings.TrimSpace(accID)
	if accID == "" {
		return "", nil, domain.WrapError(domain.ErrInvalidArgument, "account_id is required")
	}
	return accID, m, nil
}

func structToJSMap(v any) map[string]any {
	raw, err := json.Marshal(v)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}
	return out
}

func envelopeToJSMap(ev domain.EventEnvelope) map[string]any {
	m := structToJSMap(ev)
	if ev.PayloadJSON != "" {
		var payload any
		if err := json.Unmarshal([]byte(ev.PayloadJSON), &payload); err == nil {
			m["payload"] = payload
		}
	}
	if _, exists := m["payload"]; !exists && ev.Message != nil {
		m["payload"] = structToJSMap(ev.Message)
	}
	return m
}

func decodeMapToStruct(m map[string]any, dst any) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func decodeAnyToStruct(v any, dst any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func uiReqToJSMap(req *ui.Request) map[string]any {
	if req == nil {
		return map[string]any{}
	}
	return map[string]any{
		"locale":  req.Locale,
		"path":    req.Path,
		"params":  req.Params,
		"form":    req.Form,
		"payload": req.Payload,
	}
}

func decodeUIActionResponse(res any) (ui.ActionResponse, error) {
	if res == nil {
		return ui.ActionResponse{Type: ui.ResponseToast}, nil
	}
	m, ok := res.(map[string]any)
	if !ok {
		return ui.ActionResponse{
			Type:     ui.ResponseToast,
			ToastMsg: i18n.S(fmt.Sprint(res)),
		}, nil
	}
	var out ui.ActionResponse
	if t, ok := m["type"].(string); ok {
		out.Type = ui.ResponseType(t)
	}
	if out.Type == "" {
		out.Type = ui.ResponseToast
	}
	if tone, ok := m["tone"].(string); ok {
		out.Tone = tone
	}
	if redir, ok := m["redirect"].(string); ok {
		out.Redirect = redir
	}
	if pushURL, ok := m["push_url"].(string); ok {
		out.PushURL = pushURL
	}
	if refresh, ok := m["refresh"].(bool); ok {
		out.Refresh = refresh
	}
	if rp, ok := m["refresh_path"].(string); ok {
		out.RefreshPath = rp
	}
	if msgVal, exists := m["toast_msg"]; exists && msgVal != nil {
		_ = decodeAnyToStruct(msgVal, &out.ToastMsg)
	} else if msgVal, exists := m["message"]; exists && msgVal != nil {
		_ = decodeAnyToStruct(msgVal, &out.ToastMsg)
	}
	if nodeVal, exists := m["node"]; exists && nodeVal != nil {
		var node ui.Node
		if err := decodeAnyToStruct(normalizeUINodeKeys(nodeVal), &node); err != nil {
			return ui.ActionResponse{}, err
		}
		if err := ui.SanitizeDeclarativeNode(&node); err != nil {
			return ui.ActionResponse{}, err
		}
		out.Node = &node
	}
	return out, nil
}

// normalizeUINodeKeys recursively translates the JS shorthand "kind" field to
// Harness's canonical "type" JSON key on UI AST nodes when "type" is unset,
// ensuring both `{type: "card"}` and `{kind: "card"}` decode cleanly and that
// disallowed kinds ("html_fragment", "raw_html") cannot bypass sanitization.
func normalizeUINodeKeys(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeUINodeKeys(val)
		}
		if _, hasType := out["type"]; !hasType {
			if kindVal, hasKind := out["kind"]; hasKind {
				if ks, ok := kindVal.(string); ok && strings.TrimSpace(ks) != "" {
					out["type"] = ks
				}
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = normalizeUINodeKeys(item)
		}
		return out
	default:
		return v
	}
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		if n <= math.MaxInt64 {
			return int64(n), true
		}
		return 0, false
	case float32:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}
