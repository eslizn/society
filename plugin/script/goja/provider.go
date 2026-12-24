package gojascript

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"
	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
)

type parsedProviderSpec struct {
	Descriptor   provider.ProviderDescriptor
	CreateDriver goja.Callable
}

func sanitizeProviderIdent(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	res := b.String()
	if res == "" || res[0] < 'a' || res[0] > 'z' {
		res = "p_" + res
	}
	return res
}

func parseProviderSpec(vm *goja.Runtime, pluginID string, val goja.Value) (parsedProviderSpec, error) {
	specObj := val.ToObject(vm)
	rawMap, ok := val.Export().(map[string]any)
	if !ok {
		return parsedProviderSpec{}, domain.WrapError(domain.ErrPluginValidationFailed, "provider spec must be an object")
	}

	rawType, _ := rawMap["type"].(string)
	if strings.TrimSpace(rawType) == "" {
		rawType, _ = rawMap["id"].(string)
	}
	rawType = strings.TrimSpace(rawType)
	var provType string
	switch {
	case rawType == "":
		provType = "goja." + sanitizeProviderIdent(pluginID)
	case strings.HasPrefix(rawType, "goja."):
		provType = rawType
	case !strings.Contains(rawType, "."):
		provType = "goja." + sanitizeProviderIdent(rawType)
	default:
		return parsedProviderSpec{}, domain.WrapError(
			domain.ErrPluginValidationFailed,
			fmt.Sprintf("goja provider type %q must use the goja.<id> namespace", rawType),
		)
	}
	if err := provider.ValidateProviderType(provType); err != nil {
		return parsedProviderSpec{}, wrapValidationError(err)
	}

	createVal := specObj.Get("createDriver")
	if createVal == nil || goja.IsUndefined(createVal) || goja.IsNull(createVal) {
		createVal = specObj.Get("create_driver")
	}
	createFn, ok := goja.AssertFunction(createVal)
	if !ok {
		return parsedProviderSpec{}, domain.WrapError(domain.ErrPluginValidationFailed, "provider spec requires createDriver(cfg, host) function")
	}

	platform, _ := rawMap["platform"].(string)
	if strings.TrimSpace(platform) == "" {
		platform = "goja"
	}
	displayName, _ := rawMap["display_name"].(string)
	if strings.TrimSpace(displayName) == "" {
		displayName, _ = rawMap["name"].(string)
	}
	if strings.TrimSpace(displayName) == "" {
		displayName = provType
	}
	description, _ := rawMap["description"].(string)
	version, _ := rawMap["version"].(string)
	if strings.TrimSpace(version) == "" {
		version = "1.0.0"
	}

	caps := capability.NewSet(capability.RuntimeGoja)
	if rawCaps, ok := rawMap["capabilities"].([]any); ok {
		for _, item := range rawCaps {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				caps.Add(capability.Cap(strings.TrimSpace(s)))
			}
		}
	}

	var configSchema json.RawMessage
	if cs, exists := rawMap["config_schema"]; exists && cs != nil {
		if raw, err := json.Marshal(cs); err == nil {
			configSchema = raw
		}
	} else if cs, exists := rawMap["configSchema"]; exists && cs != nil {
		if raw, err := json.Marshal(cs); err == nil {
			configSchema = raw
		}
	}

	return parsedProviderSpec{
		Descriptor: provider.ProviderDescriptor{
			Type:         provType,
			Platform:     platform,
			DisplayName:  displayName,
			Description:  description,
			Version:      version,
			StaticCaps:   caps,
			ConfigSchema: configSchema,
		},
		CreateDriver: createFn,
	}, nil
}

// gojaProviderFactory implements provider.ProviderFactory for a Goja plugin's
// custom lightweight provider (goja.<plugin_id>). Each constructed AccountDriver
// runs in its own completely isolated *goja.Runtime.
type gojaProviderFactory struct {
	rt           *Runtime
	pluginID     string
	sourceCode   string
	perms        []domain.PluginPermission
	allowedHosts []string
	desc         provider.ProviderDescriptor
	kvStore      storage.PluginKVStore
	logs         *consoleRing
	parentScope  *scope.Scope
}

var _ provider.ProviderFactory = (*gojaProviderFactory)(nil)

func (f *gojaProviderFactory) Descriptor() provider.ProviderDescriptor {
	d := f.desc
	d.StaticCaps = f.desc.StaticCaps.Clone()
	return d
}

func (f *gojaProviderFactory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	// Per-AccountDriver Isolated VM: never shares the plugin's main event/UI VM lock.
	drvVM := goja.New()
	attachConsole(drvVM, func(level, msg string) {
		f.logs.append(level, msg, "", map[string]any{
			"account_id": cfg.AccountID,
			"provider":   f.desc.Type,
		})
	})

	qSize := f.rt.eventQueueSize
	if qSize <= 0 {
		qSize = defaultEventQueueSize
	}
	nowFn := host.Now
	if nowFn == nil {
		nowFn = f.rt.nowFunc
	}

	drv := &gojaAccountDriver{
		rt:       f.rt,
		pluginID: f.pluginID,
		desc:     f.Descriptor(),
		cfg:      cfg,
		host:     host,
		logs:     f.logs,
		nowFn:    nowFn,
		vm:       drvVM,
		eventsCh: make(chan domain.EventEnvelope, qSize),
	}
	drv.status.Store(string(domain.AccountStatusStopped))

	// Bootstrap plugin source inside drvVM to obtain a CreateDriver closure owned by drvVM.
	bootEnv := &bindEnv{
		rt:                f.rt,
		pluginID:          f.pluginID,
		sourceCode:        f.sourceCode,
		perms:             f.perms,
		allowedHosts:      f.allowedHosts,
		kvStore:           f.kvStore,
		logs:              f.logs,
		mode:              modeDriverBootstrap,
		driverCaptureType: f.desc.Type,
	}
	jsCtx := bootEnv.buildJSContext(drvVM)

	drv.vmMu.Lock()
	_, err := runWithInterrupt(ctx, f.rt.EvalTimeout(), drvVM, func(evalCtx context.Context) (any, error) {
		drv.currentCtx = evalCtx
		defer func() { drv.currentCtx = nil }()
		applyFn, aerr := compileAndFindEntry(drvVM, f.pluginID, f.sourceCode)
		if aerr != nil {
			return nil, aerr
		}
		res, cerr := applyFn(goja.Undefined(), jsCtx)
		if cerr != nil {
			return nil, cerr
		}
		return unwrapValue(res)
	})
	if err != nil {
		drv.vmMu.Unlock()
		drv.closeEvents()
		return nil, err
	}

	if bootEnv.capturedSpec == nil || bootEnv.capturedSpec.CreateDriver == nil {
		drv.vmMu.Unlock()
		drv.closeEvents()
		return nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("provider %q createDriver not found in plugin %q", f.desc.Type, f.pluginID))
	}

	// Build driver-scoped host JS object with webhooks.register, emitMessage, emitEvent, http, kv.
	driverHostJS := drv.buildDriverHostJS(f.perms, f.allowedHosts, f.kvStore)
	driverCfgJS := drvVM.ToValue(structToJSMap(cfg))

	rawDriver, err := runWithInterrupt(ctx, f.rt.EvalTimeout(), drvVM, func(evalCtx context.Context) (any, error) {
		drv.currentCtx = evalCtx
		defer func() { drv.currentCtx = nil }()
		res, cerr := bootEnv.capturedSpec.CreateDriver(goja.Undefined(), driverCfgJS, driverHostJS)
		if cerr != nil {
			return nil, cerr
		}
		return res, nil
	})
	if err != nil {
		drv.vmMu.Unlock()
		drv.closeEvents()
		return nil, err
	}

	if val, ok := rawDriver.(goja.Value); ok && val != nil && !goja.IsUndefined(val) && !goja.IsNull(val) {
		drvObj := val.ToObject(drvVM)
		drv.bindMethods(drvObj)
	}
	drv.vmMu.Unlock()

	// Auto-infer declared capabilities from bound JS driver methods & webhook registration.
	if drv.fnSendMessage != nil {
		drv.desc.StaticCaps.Add(capability.MessagingSend)
	}
	if drv.fnReplyMessage != nil {
		drv.desc.StaticCaps.Add(capability.MessagingReply)
	}
	if drv.fnRecallMessage != nil {
		drv.desc.StaticCaps.Add(capability.MessagingRecall)
	}
	if drv.fnEditMessage != nil {
		drv.desc.StaticCaps.Add(capability.MessagingEdit)
	}
	if drv.fnForwardMessage != nil {
		drv.desc.StaticCaps.Add(capability.MessagingForward)
	}
	if drv.fnListMessages != nil {
		drv.desc.StaticCaps.Add(capability.MessagingHistory)
	}
	if drv.fnMarkRead != nil {
		drv.desc.StaticCaps.Add(capability.MessagingMarkRead)
	}
	if drv.fnPublishContent != nil {
		drv.desc.StaticCaps.Add(capability.PublishText)
	}
	if drv.fnReplyComment != nil {
		drv.desc.StaticCaps.Add(capability.EngageCommentsReply)
	}
	if drv.hasWebhook {
		drv.desc.StaticCaps.Add(capability.WebhookInbound)
	}

	if host.Scope != nil {
		host.Scope.Effect(func() {
			drv.closeEvents()
		})
	}

	if drv.hasWebhook {
		return &gojaWebhookDriver{gojaAccountDriver: drv}, nil
	}
	return drv, nil
}

type gojaAccountDriver struct {
	rt       *Runtime
	pluginID string
	desc     provider.ProviderDescriptor
	cfg      provider.AccountConfig
	host     provider.HostServices
	logs     *consoleRing
	nowFn    func() time.Time

	vmMu       sync.Mutex
	vm         *goja.Runtime
	currentCtx context.Context
	seqID      atomic.Uint64
	status     atomic.Value // string (domain.AccountStatus)

	emitMu       sync.Mutex
	eventsClosed bool
	eventsCh     chan domain.EventEnvelope

	hasWebhook  bool
	webhookSpec provider.WebhookSpec
	webhookFn   goja.Callable

	// Bound JS driver methods (owned by drv.vm).
	fnStart             goja.Callable
	fnStop              goja.Callable
	fnHealth            goja.Callable
	fnSendMessage       goja.Callable
	fnReplyMessage      goja.Callable
	fnRecallMessage     goja.Callable
	fnEditMessage       goja.Callable
	fnForwardMessage    goja.Callable
	fnListMessages      goja.Callable
	fnMarkRead          goja.Callable
	fnPublishContent    goja.Callable
	fnSaveDraft         goja.Callable
	fnSchedulePublish   goja.Callable
	fnGetPublishStatus  goja.Callable
	fnDeletePublication goja.Callable
	fnListComments      goja.Callable
	fnReplyComment      goja.Callable
	fnDeleteComment     goja.Callable
	fnPinComment        goja.Callable
	fnSetReaction       goja.Callable
}

var (
	_ provider.AccountDriver  = (*gojaAccountDriver)(nil)
	_ provider.MessagingPort  = (*gojaAccountDriver)(nil)
	_ provider.PublishingPort = (*gojaAccountDriver)(nil)
	_ provider.EngagementPort = (*gojaAccountDriver)(nil)
)

// gojaWebhookDriver wraps gojaAccountDriver when the JS driver registers a
// webhook handler, exposing provider.WebhookInboundPort to Engine.StartAccount.
type gojaWebhookDriver struct {
	*gojaAccountDriver
}

var (
	_ provider.WebhookInboundPort = (*gojaWebhookDriver)(nil)
	_ provider.Unwrapper          = (*gojaWebhookDriver)(nil)
)

func (w *gojaWebhookDriver) UnwrapDriver() provider.AccountDriver {
	return w.gojaAccountDriver
}

func (w *gojaWebhookDriver) WebhookSpec() provider.WebhookSpec {
	return w.webhookSpec
}

func (w *gojaWebhookDriver) HandleWebhook(ctx context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	if w.webhookFn == nil {
		return provider.WebhookResponse{}, domain.WrapError(domain.ErrUnsupportedCapability, "webhook handler not registered")
	}
	headers := make(map[string]string, len(req.Headers))
	for k, vals := range req.Headers {
		if len(vals) > 0 {
			headers[strings.ToLower(k)] = strings.Join(vals, ", ")
		}
	}
	query := make(map[string]string, len(req.Query))
	for k, vals := range req.Query {
		if len(vals) > 0 {
			query[k] = vals[0]
		}
	}
	jsReq := map[string]any{
		"method":      req.Method,
		"path":        req.Path,
		"subpath":     req.Subpath,
		"query":       query,
		"headers":     headers,
		"body":        string(req.Body),
		"remote_addr": req.RemoteAddr,
	}
	res, err := w.invokeMethod(ctx, w.webhookFn, jsReq)
	if err != nil {
		return provider.WebhookResponse{}, err
	}
	return decodeWebhookResponse(res), nil
}

func decodeWebhookResponse(res any) provider.WebhookResponse {
	out := provider.WebhookResponse{
		StatusCode: http.StatusOK,
	}
	if res == nil {
		return out
	}
	switch v := res.(type) {
	case string:
		out.Body = []byte(v)
		out.ContentType = "text/plain; charset=utf-8"
		return out
	case map[string]any:
		if code, ok := toInt64(v["status_code"]); ok && code > 0 {
			out.StatusCode = int(code)
		} else if code, ok := toInt64(v["status"]); ok && code > 0 {
			out.StatusCode = int(code)
		}
		if ct, ok := v["content_type"].(string); ok {
			out.ContentType = ct
		}
		if hdrs, ok := v["headers"].(map[string]any); ok {
			out.Headers = make(http.Header, len(hdrs))
			for k, val := range hdrs {
				out.Headers.Set(k, fmt.Sprint(val))
			}
		}
		if body, exists := v["body"]; exists && body != nil {
			switch bv := body.(type) {
			case string:
				out.Body = []byte(bv)
			default:
				if raw, err := json.Marshal(bv); err == nil {
					out.Body = raw
					if out.ContentType == "" {
						out.ContentType = "application/json"
					}
				}
			}
		}
	}
	return out
}

func (d *gojaAccountDriver) buildDriverHostJS(
	perms []domain.PluginPermission,
	allowedHosts []string,
	kvStore storage.PluginKVStore,
) *goja.Object {
	hostObj := d.vm.NewObject()
	_ = hostObj.Set("account_id", d.cfg.AccountID)
	_ = hostObj.Set("provider_type", d.desc.Type)
	_ = hostObj.Set("platform", d.cfg.Platform)
	_ = hostObj.Set("webhook_base", d.host.WebhookBase)

	registerWebhook := func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			throwGoError(d.vm, domain.WrapError(domain.ErrInvalidArgument, "host.webhooks.register requires a handler function"))
		}
		var spec provider.WebhookSpec
		var fnVal goja.Value
		if len(call.Arguments) == 1 {
			fnVal = call.Argument(0)
		} else {
			if m, ok := call.Argument(0).Export().(map[string]any); ok {
				_ = decodeMapToStruct(m, &spec)
			}
			fnVal = call.Argument(1)
		}
		fn, ok := goja.AssertFunction(fnVal)
		if !ok {
			throwGoError(d.vm, domain.WrapError(domain.ErrInvalidArgument, "webhook handler must be a function"))
		}
		d.hasWebhook = true
		d.webhookSpec = spec
		d.webhookFn = fn
		return goja.Undefined()
	}

	whObj := d.vm.NewObject()
	_ = whObj.Set("register", registerWebhook)
	_ = hostObj.Set("webhooks", whObj)
	_ = hostObj.Set("registerWebhook", registerWebhook)

	_ = hostObj.Set("emitMessage", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			throwGoError(d.vm, domain.WrapError(domain.ErrInvalidArgument, "host.emitMessage(msg) requires a message object"))
		}
		m, ok := call.Argument(0).Export().(map[string]any)
		if !ok {
			throwGoError(d.vm, domain.WrapError(domain.ErrInvalidArgument, "host.emitMessage argument must be an object"))
		}
		var msg domain.Message
		if err := decodeMapToStruct(m, &msg); err != nil {
			throwGoError(d.vm, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("decode emitMessage: %v", err)))
		}
		now := d.now()
		if msg.MessageID == "" {
			msg.MessageID = fmt.Sprintf("gmsg-%d", d.seqID.Add(1))
		}
		if msg.AccountID == "" {
			msg.AccountID = d.cfg.AccountID
		}
		if msg.Platform == "" {
			msg.Platform = d.cfg.Platform
		}
		if msg.Kind == domain.MessageKindUnspecified {
			msg.Kind = domain.MessageKindText
		}
		if msg.Timestamp.IsZero() {
			msg.Timestamp = now
		}
		ev := domain.EventEnvelope{
			EventID:   fmt.Sprintf("gevt-%d", d.seqID.Add(1)),
			Topic:     engine.TopicInboundMessage.Name(),
			AccountID: d.cfg.AccountID,
			Platform:  d.cfg.Platform,
			TargetID:  msg.TargetID,
			Timestamp: now,
			Message:   &msg,
		}
		return d.vm.ToValue(d.emitEnvelope(ev))
	})

	_ = hostObj.Set("emitEvent", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			throwGoError(d.vm, domain.WrapError(domain.ErrInvalidArgument, "host.emitEvent(ev) requires an event object"))
		}
		m, ok := call.Argument(0).Export().(map[string]any)
		if !ok {
			throwGoError(d.vm, domain.WrapError(domain.ErrInvalidArgument, "host.emitEvent argument must be an object"))
		}
		var ev domain.EventEnvelope
		if err := decodeMapToStruct(m, &ev); err != nil {
			throwGoError(d.vm, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("decode emitEvent: %v", err)))
		}
		if ev.EventID == "" {
			ev.EventID = fmt.Sprintf("gevt-%d", d.seqID.Add(1))
		}
		if ev.AccountID == "" {
			ev.AccountID = d.cfg.AccountID
		}
		if ev.Platform == "" {
			ev.Platform = d.cfg.Platform
		}
		if ev.Timestamp.IsZero() {
			ev.Timestamp = d.now()
		}
		return d.vm.ToValue(d.emitEnvelope(ev))
	})

	getCtx := func() context.Context {
		if d.currentCtx != nil {
			return d.currentCtx
		}
		return context.Background()
	}
	_ = hostObj.Set("http", d.rt.buildHTTPObject(d.vm, perms, allowedHosts, getCtx, nil))

	kvEnv := &bindEnv{
		rt:       d.rt,
		pluginID: d.pluginID,
		perms:    perms,
		kvStore:  kvStore,
		mode:     modeLiveMain,
	}
	_ = hostObj.Set("kv", kvEnv.buildKVAPI(d.vm))

	return hostObj
}

func (d *gojaAccountDriver) bindMethods(obj *goja.Object) {
	getFn := func(names ...string) goja.Callable {
		for _, n := range names {
			v := obj.Get(n)
			if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
				continue
			}
			if fn, ok := goja.AssertFunction(v); ok {
				return fn
			}
		}
		return nil
	}
	d.fnStart = getFn("start")
	d.fnStop = getFn("stop")
	d.fnHealth = getFn("health")
	d.fnSendMessage = getFn("sendMessage", "send_message")
	d.fnReplyMessage = getFn("replyMessage", "reply_message")
	d.fnRecallMessage = getFn("recallMessage", "recall_message")
	d.fnEditMessage = getFn("editMessage", "edit_message")
	d.fnForwardMessage = getFn("forwardMessage", "forward_message")
	d.fnListMessages = getFn("listMessages", "list_messages")
	d.fnMarkRead = getFn("markRead", "mark_read")
	d.fnPublishContent = getFn("publishContent", "publish_content")
	d.fnSaveDraft = getFn("saveDraft", "save_draft")
	d.fnSchedulePublish = getFn("schedulePublish", "schedule_publish")
	d.fnGetPublishStatus = getFn("getPublishStatus", "get_publish_status")
	d.fnDeletePublication = getFn("deletePublication", "delete_publication")
	d.fnListComments = getFn("listComments", "list_comments")
	d.fnReplyComment = getFn("replyComment", "reply_comment")
	d.fnDeleteComment = getFn("deleteComment", "delete_comment")
	d.fnPinComment = getFn("pinComment", "pin_comment")
	d.fnSetReaction = getFn("setReaction", "set_reaction")

	if d.webhookFn == nil {
		if whFn := getFn("handleWebhook", "handle_webhook"); whFn != nil {
			d.hasWebhook = true
			d.webhookFn = whFn
			if specVal := obj.Get("webhookSpec"); specVal != nil && !goja.IsUndefined(specVal) && !goja.IsNull(specVal) {
				if m, ok := specVal.Export().(map[string]any); ok {
					_ = decodeMapToStruct(m, &d.webhookSpec)
				}
			}
		}
	}
}

func (d *gojaAccountDriver) now() time.Time {
	if d.nowFn != nil {
		return d.nowFn()
	}
	return time.Now()
}

func (d *gojaAccountDriver) emitEnvelope(ev domain.EventEnvelope) bool {
	d.emitMu.Lock()
	defer d.emitMu.Unlock()
	if d.eventsClosed {
		return false
	}
	select {
	case d.eventsCh <- ev:
		return true
	default:
		d.logs.append("warn", fmt.Sprintf("driver %s/%s event queue full; dropped event", d.desc.Type, d.cfg.AccountID), ev.EventID, nil)
		return false
	}
}

func (d *gojaAccountDriver) closeEvents() {
	d.emitMu.Lock()
	if !d.eventsClosed {
		d.eventsClosed = true
		close(d.eventsCh)
	}
	d.emitMu.Unlock()
}

func (d *gojaAccountDriver) invokeMethod(ctx context.Context, fn goja.Callable, args ...any) (any, error) {
	d.vmMu.Lock()
	defer d.vmMu.Unlock()
	return runWithInterrupt(ctx, d.rt.EvalTimeout(), d.vm, func(evalCtx context.Context) (any, error) {
		d.currentCtx = evalCtx
		defer func() { d.currentCtx = nil }()
		jsArgs := make([]goja.Value, len(args))
		for i, a := range args {
			jsArgs[i] = d.vm.ToValue(a)
		}
		res, err := fn(goja.Undefined(), jsArgs...)
		if err != nil {
			return nil, err
		}
		return unwrapValue(res)
	})
}

func (d *gojaAccountDriver) Descriptor() provider.ProviderDescriptor {
	desc := d.desc
	desc.StaticCaps = d.desc.StaticCaps.Clone()
	return desc
}

func (d *gojaAccountDriver) Start(ctx context.Context) error {
	if d.fnStart != nil {
		if _, err := d.invokeMethod(ctx, d.fnStart); err != nil {
			d.status.Store(string(domain.AccountStatusError))
			return err
		}
	}
	d.status.Store(string(domain.AccountStatusOnline))
	return nil
}

func (d *gojaAccountDriver) Stop(ctx context.Context) error {
	var err error
	if d.fnStop != nil {
		_, err = d.invokeMethod(ctx, d.fnStop)
	}
	d.status.Store(string(domain.AccountStatusStopped))
	d.closeEvents()
	return err
}

func (d *gojaAccountDriver) Health(ctx context.Context) provider.HealthReport {
	st := domain.AccountStatus(d.status.Load().(string))
	if st == domain.AccountStatusUnspecified {
		st = domain.AccountStatusStopped
	}
	report := provider.HealthReport{
		Status:    st,
		CheckedAt: d.now(),
	}
	if d.fnHealth != nil {
		if res, err := d.invokeMethod(ctx, d.fnHealth); err == nil && res != nil {
			if m, ok := res.(map[string]any); ok {
				if s, ok := m["status"].(string); ok && domain.AccountStatus(s).Valid() {
					report.Status = domain.AccountStatus(s)
				}
				if msg, ok := m["message"].(string); ok {
					report.Message = msg
				}
			}
		} else if err != nil {
			report.Status = domain.AccountStatusDegraded
			report.Message = err.Error()
		}
	}
	return report
}

func (d *gojaAccountDriver) ResolveCapabilities(_ context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}

func (d *gojaAccountDriver) Events() <-chan domain.EventEnvelope {
	return d.eventsCh
}

// -----------------------------------------------------------------------------
// MessagingPort
// -----------------------------------------------------------------------------

func (d *gojaAccountDriver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if d.fnSendMessage == nil {
		return domain.Message{}, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement sendMessage")
	}
	res, err := d.invokeMethod(ctx, d.fnSendMessage, structToJSMap(req))
	if err != nil {
		return domain.Message{}, err
	}
	var msg domain.Message
	if res != nil {
		if err := decodeAnyToStruct(res, &msg); err != nil {
			return domain.Message{}, domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode sendMessage result: %v", err))
		}
	}
	if msg.MessageID == "" {
		msg.MessageID = fmt.Sprintf("gmsg-%d", d.seqID.Add(1))
	}
	if msg.AccountID == "" {
		msg.AccountID = d.cfg.AccountID
	}
	if msg.Platform == "" {
		msg.Platform = d.cfg.Platform
	}
	if msg.TargetID == "" {
		msg.TargetID = req.TargetID
	}
	if msg.Kind == domain.MessageKindUnspecified {
		msg.Kind = req.Kind
		if msg.Kind == domain.MessageKindUnspecified {
			msg.Kind = domain.MessageKindText
		}
	}
	if msg.Text == "" {
		msg.Text = req.Text
	}
	msg.IsOutgoing = true
	if msg.Timestamp.IsZero() {
		msg.Timestamp = d.now()
	}
	return msg, nil
}

func (d *gojaAccountDriver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	if d.fnReplyMessage == nil {
		return domain.Message{}, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement replyMessage")
	}
	res, err := d.invokeMethod(ctx, d.fnReplyMessage, structToJSMap(req))
	if err != nil {
		return domain.Message{}, err
	}
	var msg domain.Message
	if res != nil {
		_ = decodeAnyToStruct(res, &msg)
	}
	if msg.MessageID == "" {
		msg.MessageID = fmt.Sprintf("gmsg-%d", d.seqID.Add(1))
	}
	msg.AccountID = d.cfg.AccountID
	msg.Platform = d.cfg.Platform
	if msg.TargetID == "" {
		msg.TargetID = req.TargetID
	}
	if msg.ReplyToMessageID == "" {
		msg.ReplyToMessageID = req.ReplyToMessageID
	}
	msg.IsOutgoing = true
	if msg.Timestamp.IsZero() {
		msg.Timestamp = d.now()
	}
	return msg, nil
}

func (d *gojaAccountDriver) RecallMessage(ctx context.Context, req provider.RecallMessageRequest) error {
	if d.fnRecallMessage == nil {
		return domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement recallMessage")
	}
	_, err := d.invokeMethod(ctx, d.fnRecallMessage, structToJSMap(req))
	return err
}

func (d *gojaAccountDriver) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	if d.fnEditMessage == nil {
		return domain.Message{}, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement editMessage")
	}
	res, err := d.invokeMethod(ctx, d.fnEditMessage, structToJSMap(req))
	if err != nil {
		return domain.Message{}, err
	}
	var msg domain.Message
	if res != nil {
		_ = decodeAnyToStruct(res, &msg)
	}
	msg.AccountID = d.cfg.AccountID
	msg.IsEdited = true
	return msg, nil
}

func (d *gojaAccountDriver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if d.fnForwardMessage == nil {
		return nil, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement forwardMessage")
	}
	res, err := d.invokeMethod(ctx, d.fnForwardMessage, structToJSMap(req))
	if err != nil {
		return nil, err
	}
	var msgs []domain.Message
	if res != nil {
		_ = decodeAnyToStruct(res, &msgs)
	}
	return msgs, nil
}

func (d *gojaAccountDriver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if d.fnListMessages == nil {
		return provider.ListMessagesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement listMessages")
	}
	res, err := d.invokeMethod(ctx, d.fnListMessages, structToJSMap(req))
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	var out provider.ListMessagesResult
	if res != nil {
		_ = decodeAnyToStruct(res, &out)
	}
	return out, nil
}

func (d *gojaAccountDriver) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	if d.fnMarkRead == nil {
		return domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement markRead")
	}
	_, err := d.invokeMethod(ctx, d.fnMarkRead, structToJSMap(req))
	return err
}

// -----------------------------------------------------------------------------
// PublishingPort
// -----------------------------------------------------------------------------

func (d *gojaAccountDriver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if d.fnPublishContent == nil {
		return domain.Publication{}, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement publishContent")
	}
	res, err := d.invokeMethod(ctx, d.fnPublishContent, structToJSMap(req))
	if err != nil {
		return domain.Publication{}, err
	}
	var pub domain.Publication
	if res != nil {
		_ = decodeAnyToStruct(res, &pub)
	}
	if pub.PublicationID == "" {
		pub.PublicationID = fmt.Sprintf("gpub-%d", d.seqID.Add(1))
	}
	pub.AccountID = d.cfg.AccountID
	pub.Platform = d.cfg.Platform
	if pub.Status == domain.PublishStatusUnspecified {
		pub.Status = domain.PublishStatusPublished
	}
	return pub, nil
}

func (d *gojaAccountDriver) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	if d.fnSaveDraft == nil {
		return domain.ContentDraft{}, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement saveDraft")
	}
	res, err := d.invokeMethod(ctx, d.fnSaveDraft, structToJSMap(req))
	if err != nil {
		return domain.ContentDraft{}, err
	}
	var draft domain.ContentDraft
	if res != nil {
		_ = decodeAnyToStruct(res, &draft)
	}
	return draft, nil
}

func (d *gojaAccountDriver) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	if d.fnSchedulePublish == nil {
		return domain.Publication{}, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement schedulePublish")
	}
	res, err := d.invokeMethod(ctx, d.fnSchedulePublish, structToJSMap(req))
	if err != nil {
		return domain.Publication{}, err
	}
	var pub domain.Publication
	if res != nil {
		_ = decodeAnyToStruct(res, &pub)
	}
	return pub, nil
}

func (d *gojaAccountDriver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if d.fnGetPublishStatus == nil {
		return domain.Publication{}, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement getPublishStatus")
	}
	res, err := d.invokeMethod(ctx, d.fnGetPublishStatus, publicationID)
	if err != nil {
		return domain.Publication{}, err
	}
	var pub domain.Publication
	if res != nil {
		_ = decodeAnyToStruct(res, &pub)
	}
	return pub, nil
}

func (d *gojaAccountDriver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if d.fnDeletePublication == nil {
		return domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement deletePublication")
	}
	_, err := d.invokeMethod(ctx, d.fnDeletePublication, structToJSMap(req))
	return err
}

// -----------------------------------------------------------------------------
// EngagementPort
// -----------------------------------------------------------------------------

func (d *gojaAccountDriver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if d.fnListComments == nil {
		return provider.ListCommentsResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement listComments")
	}
	res, err := d.invokeMethod(ctx, d.fnListComments, structToJSMap(req))
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	var out provider.ListCommentsResult
	if res != nil {
		_ = decodeAnyToStruct(res, &out)
	}
	return out, nil
}

func (d *gojaAccountDriver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if d.fnReplyComment == nil {
		return domain.Comment{}, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement replyComment")
	}
	res, err := d.invokeMethod(ctx, d.fnReplyComment, structToJSMap(req))
	if err != nil {
		return domain.Comment{}, err
	}
	var cmt domain.Comment
	if res != nil {
		_ = decodeAnyToStruct(res, &cmt)
	}
	if cmt.CommentID == "" {
		cmt.CommentID = fmt.Sprintf("gcmt-%d", d.seqID.Add(1))
	}
	cmt.AccountID = d.cfg.AccountID
	cmt.Platform = d.cfg.Platform
	return cmt, nil
}

func (d *gojaAccountDriver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if d.fnDeleteComment == nil {
		return domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement deleteComment")
	}
	_, err := d.invokeMethod(ctx, d.fnDeleteComment, structToJSMap(req))
	return err
}

func (d *gojaAccountDriver) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	if d.fnPinComment == nil {
		return domain.Comment{}, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement pinComment")
	}
	res, err := d.invokeMethod(ctx, d.fnPinComment, structToJSMap(req))
	if err != nil {
		return domain.Comment{}, err
	}
	var cmt domain.Comment
	if res != nil {
		_ = decodeAnyToStruct(res, &cmt)
	}
	return cmt, nil
}

func (d *gojaAccountDriver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if d.fnSetReaction == nil {
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "goja driver does not implement setReaction")
	}
	res, err := d.invokeMethod(ctx, d.fnSetReaction, structToJSMap(req))
	if err != nil {
		return false, err
	}
	if b, ok := res.(bool); ok {
		return b, nil
	}
	return true, nil
}
