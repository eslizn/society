package gojascript

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/ui"
)

const (
	defaultEvalTimeout      = 5 * time.Second
	defaultWaterfallTimeout = 500 * time.Millisecond
	defaultEventQueueSize   = 256
)

// Optional host extension interfaces discovered dynamically when Host is *engine.Engine.
type catalogProvider interface {
	Catalog() *i18n.Catalog
}

type storeProvider interface {
	Store() storage.Store
}

type accountReader interface {
	GetAccount(ctx context.Context, accountID string) (domain.Account, error)
	ListAccounts(ctx context.Context, filter storage.AccountFilter) ([]domain.Account, error)
}

// Options configures a Goja script Runtime. Zero environment variables are read.
type Options struct {
	RootScope        *scope.Scope
	Host             script.HostAPI
	Store            storage.PluginStore
	KVStore          storage.PluginKVStore
	Catalog          *i18n.Catalog
	EvalTimeout      time.Duration
	WaterfallTimeout time.Duration
	HTTPTimeout      time.Duration
	MaxHTTPBodyBytes int64
	EventQueueSize   int
	HTTPTransport    http.RoundTripper
	AllowPrivateHTTP bool
	Now              func() time.Time
}

type actorTask struct {
	kind    string
	eventID string
	ctx     context.Context
	fn      goja.Callable
	arg     any
	done    chan struct{}
}

type mountedPlugin struct {
	pluginID  string
	sc        *scope.Scope
	loadedAt  time.Time
	evalTO    time.Duration
	wfTO      time.Duration
	logs      *consoleRing
	hookCount int
	cronCount int

	// Main VM (events, cron, UI render/action) guarded by vmMu.
	vmMu       sync.Mutex
	vm         *goja.Runtime
	currentCtx context.Context

	// Dedicated Waterfall VM (fast-path synchronous hooks; no HTTP / account writes).
	wfMu       sync.Mutex
	wfVM       *goja.Runtime
	wfCtx      context.Context
	wfInitDone atomic.Bool

	// Bounded async event/cron Actor queue.
	actorCtx      context.Context
	actorCancel   context.CancelFunc
	stopOnce      sync.Once
	stopCh        chan struct{}
	actorDone     chan struct{}
	eventQueue    chan actorTask
	droppedEvents atomic.Int64

	errMu     sync.RWMutex
	lastError string
}

func (mp *mountedPlugin) setLastError(msg string) {
	mp.errMu.Lock()
	mp.lastError = msg
	mp.errMu.Unlock()
}

func (mp *mountedPlugin) getLastError() string {
	mp.errMu.RLock()
	defer mp.errMu.RUnlock()
	return mp.lastError
}

func (mp *mountedPlugin) enqueue(task actorTask) bool {
	select {
	case <-mp.stopCh:
		return false
	default:
	}
	select {
	case <-mp.stopCh:
		return false
	case mp.eventQueue <- task:
		return true
	default:
		dropped := mp.droppedEvents.Add(1)
		mp.logs.append(
			"warn",
			fmt.Sprintf("event actor queue full (cap=%d); dropped %s (total_dropped=%d)", cap(mp.eventQueue), task.kind, dropped),
			task.eventID,
			map[string]any{"dropped_events": dropped},
		)
		return false
	}
}

func (mp *mountedPlugin) runActor() {
	defer close(mp.actorDone)
	for {
		select {
		case <-mp.stopCh:
			return
		case task := <-mp.eventQueue:
			select {
			case <-mp.stopCh:
				if task.done != nil {
					close(task.done)
				}
				return
			default:
			}
			mp.execActorTask(task)
		}
	}
}

func (mp *mountedPlugin) execActorTask(task actorTask) {
	defer func() {
		if task.done != nil {
			close(task.done)
		}
	}()
	if task.fn == nil {
		return
	}
	_, err := mp.execMainCall(task.ctx, task.fn, task.arg)
	if err != nil {
		mp.setLastError(err.Error())
		mp.logs.append("error", fmt.Sprintf("%s failed: %v", task.kind, err), task.eventID, nil)
	}
}

func (mp *mountedPlugin) execMainCall(ctx context.Context, fn goja.Callable, arg any) (any, error) {
	if ctx == nil {
		ctx = mp.actorCtx
	}
	mp.vmMu.Lock()
	defer mp.vmMu.Unlock()
	return runWithInterrupt(ctx, mp.evalTO, mp.vm, func(evalCtx context.Context) (any, error) {
		mp.currentCtx = evalCtx
		defer func() { mp.currentCtx = nil }()
		var res goja.Value
		var err error
		if arg == nil {
			res, err = fn(goja.Undefined())
		} else {
			res, err = fn(goja.Undefined(), mp.vm.ToValue(arg))
		}
		if err != nil {
			return nil, err
		}
		return unwrapValue(res)
	})
}

func (mp *mountedPlugin) execWaterfall(ctx context.Context, fn goja.Callable, arg any) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	mp.wfMu.Lock()
	defer mp.wfMu.Unlock()
	res, err := runWithInterrupt(ctx, mp.wfTO, mp.wfVM, func(evalCtx context.Context) (any, error) {
		mp.wfCtx = evalCtx
		defer func() { mp.wfCtx = nil }()
		v, cerr := fn(goja.Undefined(), mp.wfVM.ToValue(arg))
		if cerr != nil {
			return nil, cerr
		}
		return unwrapValue(v)
	})
	if err != nil {
		mp.setLastError(err.Error())
		mp.logs.append("error", fmt.Sprintf("waterfall hook failed: %v", err), "", nil)
	}
	return res, err
}

func (mp *mountedPlugin) stopActor() {
	mp.stopOnce.Do(func() {
		close(mp.stopCh)
		if mp.actorCancel != nil {
			mp.actorCancel()
		}
		<-mp.actorDone
	})
}

// Runtime implements core/seam/script.Runtime using github.com/dop251/goja with
// opMu-serialized lifecycle operations, atomic Validate-Before-Swap reloads,
// vm.Interrupt timeout guards, 64-line console ring buffers, declarative
// permission enforcement, bounded async event actor queues, dedicated waterfall
// VMs, and per-AccountDriver isolated provider VMs.
type Runtime struct {
	rootScope        *scope.Scope
	host             script.HostAPI
	store            storage.PluginStore
	kvStore          storage.PluginKVStore
	catalog          *i18n.Catalog
	evalTimeoutNs    atomic.Int64
	waterfallTimeout time.Duration
	httpTimeout      time.Duration
	maxHTTPBodyBytes int64
	eventQueueSize   int
	defaultTransport *http.Transport
	httpTransport    http.RoundTripper
	allowPrivateHTTP bool
	nowFunc          func() time.Time

	opMu       sync.Mutex
	mu         sync.RWMutex
	mounted    map[string]*mountedPlugin
	records    map[string]domain.PluginRecord
	logs       map[string]*consoleRing
	lastErrors map[string]string
}

var _ script.Runtime = (*Runtime)(nil)

// New constructs a Goja script Runtime with safe zero-env defaults.
func New(opts Options) *Runtime {
	root := opts.RootScope
	if root == nil {
		root = scope.NewRoot("goja.runtime")
	}
	evalTO := opts.EvalTimeout
	if evalTO <= 0 {
		evalTO = defaultEvalTimeout
	}
	wfTO := opts.WaterfallTimeout
	if wfTO <= 0 {
		wfTO = min(evalTO, defaultWaterfallTimeout)
	}
	httpTO := opts.HTTPTimeout
	if httpTO <= 0 {
		httpTO = defaultHTTPTimeout
	}
	maxBody := opts.MaxHTTPBodyBytes
	if maxBody <= 0 {
		maxBody = defaultMaxHTTPBodyBytes
	}
	qSize := opts.EventQueueSize
	if qSize <= 0 {
		qSize = defaultEventQueueSize
	}

	store := opts.Store
	kvStore := opts.KVStore
	cat := opts.Catalog
	if opts.Host != nil {
		if kvStore == nil {
			kvStore = opts.Host.PluginKV()
		}
		if store == nil {
			if sp, ok := opts.Host.(storeProvider); ok {
				store = sp.Store()
			}
		}
		if cat == nil {
			if cp, ok := opts.Host.(catalogProvider); ok {
				cat = cp.Catalog()
			}
		}
	}
	if cat == nil {
		if resolved, ok := scope.Resolve(root, i18n.CatalogKey); ok {
			cat = resolved
		}
	}

	nowFn := opts.Now
	if nowFn == nil && opts.Host != nil {
		nowFn = opts.Host.Now
	}
	if nowFn == nil {
		nowFn = time.Now
	}

	rt := &Runtime{
		rootScope:        root,
		host:             opts.Host,
		store:            store,
		kvStore:          kvStore,
		catalog:          cat,
		waterfallTimeout: wfTO,
		httpTimeout:      httpTO,
		maxHTTPBodyBytes: maxBody,
		eventQueueSize:   qSize,
		defaultTransport: newSafeHTTPTransport(httpTO),
		httpTransport:    opts.HTTPTransport,
		allowPrivateHTTP: opts.AllowPrivateHTTP,
		nowFunc:          nowFn,
		mounted:          make(map[string]*mountedPlugin),
		records:          make(map[string]domain.PluginRecord),
		logs:             make(map[string]*consoleRing),
		lastErrors:       make(map[string]string),
	}
	rt.evalTimeoutNs.Store(int64(evalTO))
	return rt
}

// EvalTimeout returns the active per-invocation vm.Interrupt timeout.
func (r *Runtime) EvalTimeout() time.Duration {
	ns := r.evalTimeoutNs.Load()
	if ns <= 0 {
		return defaultEvalTimeout
	}
	return time.Duration(ns)
}

// SetEvalTimeout updates the per-invocation vm.Interrupt timeout dynamically.
func (r *Runtime) SetEvalTimeout(d time.Duration) {
	if d <= 0 {
		d = defaultEvalTimeout
	}
	r.evalTimeoutNs.Store(int64(d))
}

func (r *Runtime) nowTime(host script.HostAPI) time.Time {
	if host != nil {
		return host.Now()
	}
	if r.nowFunc != nil {
		return r.nowFunc()
	}
	return time.Now()
}

func (r *Runtime) getOrCreateRing(pluginID string, host script.HostAPI) *consoleRing {
	r.mu.Lock()
	defer r.mu.Unlock()
	ring, ok := r.logs[pluginID]
	if !ok {
		ring = newConsoleRing(pluginID, func() time.Time { return r.nowTime(host) })
		r.logs[pluginID] = ring
	}
	return ring
}

func (r *Runtime) setLastError(pluginID, msg string) {
	r.mu.Lock()
	if msg == "" {
		delete(r.lastErrors, pluginID)
	} else {
		r.lastErrors[pluginID] = msg
	}
	r.mu.Unlock()
}

func (r *Runtime) getLastError(pluginID string) string {
	r.mu.RLock()
	mp := r.mounted[pluginID]
	errMsg := r.lastErrors[pluginID]
	r.mu.RUnlock()
	if mp != nil {
		if liveErr := mp.getLastError(); liveErr != "" {
			return liveErr
		}
	}
	return errMsg
}

// compileAndFindEntry compiles sourceCode into vm and locates the plugin's
// apply(ctx) (or setup(ctx) / module.exports) entry function.
func compileAndFindEntry(vm *goja.Runtime, pluginID, sourceCode string) (goja.Callable, error) {
	moduleObj := vm.NewObject()
	exportsObj := vm.NewObject()
	_ = moduleObj.Set("exports", exportsObj)
	_ = vm.Set("module", moduleObj)
	_ = vm.Set("exports", exportsObj)

	prog, err := goja.Compile(pluginID+".js", sourceCode, true)
	if err != nil {
		return nil, err
	}
	if _, err := vm.RunProgram(prog); err != nil {
		return nil, err
	}

	for _, name := range []string{"apply", "setup"} {
		if v := vm.Get(name); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
			if fn, ok := goja.AssertFunction(v); ok {
				return fn, nil
			}
		}
	}
	if modVal := vm.Get("module"); modVal != nil && !goja.IsUndefined(modVal) {
		if modObj := modVal.ToObject(vm); modObj != nil {
			expVal := modObj.Get("exports")
			if fn, ok := goja.AssertFunction(expVal); ok {
				return fn, nil
			}
			if expVal != nil && !goja.IsUndefined(expVal) && !goja.IsNull(expVal) {
				if expObj := expVal.ToObject(vm); expObj != nil {
					for _, k := range []string{"default", "apply", "setup"} {
						if fn, ok := goja.AssertFunction(expObj.Get(k)); ok {
							return fn, nil
						}
					}
				}
			}
		}
	}
	return nil, domain.WrapError(
		domain.ErrPluginValidationFailed,
		fmt.Sprintf("Goja plugin %q must define function apply(ctx)", pluginID),
	)
}

// -----------------------------------------------------------------------------
// Validation (Isolated TestScope)
// -----------------------------------------------------------------------------

// Validate implements core/seam/script.Runtime.
func (r *Runtime) Validate(ctx context.Context, rec domain.PluginRecord) (script.ValidationResult, error) {
	return r.ValidatePlugin(ctx, rec)
}

// ValidatePlugin runs syntax compilation, permission/host allowlist verification,
// and apply(ctx) inside an isolated TestScope without mutating live state.
func (r *Runtime) ValidatePlugin(ctx context.Context, rec domain.PluginRecord) (script.ValidationResult, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()
	return r.validatePluginLocked(ctx, rec)
}

func (r *Runtime) validatePluginLocked(ctx context.Context, rec domain.PluginRecord) (script.ValidationResult, error) {
	pluginID := strings.TrimSpace(rec.PluginID)
	if pluginID == "" {
		pluginID = strings.TrimSpace(rec.Name)
	}
	if pluginID == "" {
		err := domain.WrapError(domain.ErrPluginValidationFailed, "plugin_id is required")
		return script.ValidationResult{
			Valid:       false,
			Diagnostics: []script.Diagnostic{diagnosticFromError(err, "missing_plugin_id")},
		}, err
	}
	if strings.TrimSpace(rec.SourceCode) == "" {
		err := domain.WrapError(domain.ErrPluginValidationFailed, "plugin source_code is required")
		return script.ValidationResult{
			Valid:       false,
			Diagnostics: []script.Diagnostic{diagnosticFromError(err, "missing_source")},
		}, err
	}
	if rec.Extras != nil {
		if err := rec.Extras.Validate(); err != nil {
			verr := wrapValidationError(err)
			return script.ValidationResult{
				Valid:       false,
				Diagnostics: []script.Diagnostic{diagnosticFromError(verr, "invalid_extras")},
			}, verr
		}
	}

	normPerms := normalizePermissions(rec.Permissions)
	if err := script.ValidatePermissions(normPerms, rec.AllowedHosts); err != nil {
		return script.ValidationResult{
			Valid:       false,
			Diagnostics: []script.Diagnostic{diagnosticFromError(err, "invalid_permissions")},
		}, err
	}

	testScope := scope.NewRoot("test-scope:" + pluginID)
	defer testScope.Close()

	testUI := ui.NewRegistry()
	testCatalog := i18n.NewCatalog(i18n.DefaultLocale)
	testVM := goja.New()
	attachConsole(testVM, nil)

	env := &bindEnv{
		rt:           r,
		pluginID:     pluginID,
		sourceCode:   rec.SourceCode,
		perms:        normPerms,
		allowedHosts: slices.Clone(rec.AllowedHosts),
		sc:           testScope,
		uiReg:        testUI,
		catalog:      testCatalog,
		mode:         modeTestScope,
	}
	jsCtx := env.buildJSContext(testVM)

	_, err := runWithInterrupt(ctx, r.EvalTimeout(), testVM, func(context.Context) (any, error) {
		applyFn, cerr := compileAndFindEntry(testVM, pluginID, rec.SourceCode)
		if cerr != nil {
			return nil, cerr
		}
		res, aerr := applyFn(goja.Undefined(), jsCtx)
		if aerr != nil {
			return nil, aerr
		}
		return unwrapValue(res)
	})
	if err != nil {
		diag := diagnosticFromError(err, "validation_failed")
		verr := wrapValidationError(err)
		return script.ValidationResult{
			Valid:       false,
			Diagnostics: []script.Diagnostic{diag},
		}, verr
	}

	topics := slices.Clone(env.registeredTopics)
	if len(topics) == 0 && len(rec.SubscribedTopics) > 0 {
		topics = slices.Clone(rec.SubscribedTopics)
	}
	manifest := &script.Manifest{
		ID:               pluginID,
		Name:             rec.Name,
		Version:          rec.Version,
		Description:      rec.Description,
		SubscribedTopics: topics,
		Permissions:      normPerms,
		AllowedHosts:     slices.Clone(rec.AllowedHosts),
	}
	return script.ValidationResult{
		Valid:    true,
		Manifest: manifest,
	}, nil
}

// -----------------------------------------------------------------------------
// Atomic Load / Unload / SavePlugin / SetPluginEnabled / DeletePlugin / Sync
// -----------------------------------------------------------------------------

// Load implements core/seam/script.Runtime using Atomic Validate-Before-Swap:
// the candidate plugin is validated inside an isolated TestScope BEFORE any
// existing mounted Scope for pluginID is closed.
func (r *Runtime) Load(ctx context.Context, parentScope *scope.Scope, rec domain.PluginRecord, host script.HostAPI) (scope.DisposeFunc, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()
	return r.loadLocked(ctx, parentScope, rec, host)
}

func (r *Runtime) loadLocked(ctx context.Context, parentScope *scope.Scope, rec domain.PluginRecord, host script.HostAPI) (scope.DisposeFunc, error) {
	if host == nil {
		host = r.host
	}
	if parentScope == nil {
		parentScope = r.rootScope
	}

	// Step 1: Atomic Validate-Before-Swap in isolated TestScope.
	// If validation fails, any previously mounted version stays untouched!
	if _, err := r.validatePluginLocked(ctx, rec); err != nil {
		r.setLastError(rec.PluginID, err.Error())
		return func() {}, err
	}

	// Step 2: Dispose previous Scope only AFTER validation succeeded (eliminating double-fire windows).
	r.unmountLocked(rec.PluginID)

	// Step 3: Mount new plugin Scope.
	mp, err := r.mountPluginLocked(ctx, parentScope, rec, host)
	if err != nil {
		r.setLastError(rec.PluginID, err.Error())
		return func() {}, err
	}

	r.mu.Lock()
	r.mounted[rec.PluginID] = mp
	r.records[rec.PluginID] = rec
	delete(r.lastErrors, rec.PluginID)
	r.mu.Unlock()

	var once sync.Once
	dispose := func() {
		once.Do(func() {
			r.opMu.Lock()
			defer r.opMu.Unlock()
			r.mu.RLock()
			cur := r.mounted[rec.PluginID]
			r.mu.RUnlock()
			if cur == mp {
				r.unmountLocked(rec.PluginID)
			}
		})
	}
	return dispose, nil
}

func (r *Runtime) mountPluginLocked(
	ctx context.Context,
	parentScope *scope.Scope,
	rec domain.PluginRecord,
	host script.HostAPI,
) (*mountedPlugin, error) {
	pluginID := strings.TrimSpace(rec.PluginID)
	normPerms := normalizePermissions(rec.Permissions)
	allowedHosts := slices.Clone(rec.AllowedHosts)

	pluginScope := parentScope.Child("goja:" + pluginID)
	actorCtx, actorCancel := context.WithCancel(context.Background())

	ring := r.getOrCreateRing(pluginID, host)
	qSize := r.eventQueueSize
	if qSize <= 0 {
		qSize = defaultEventQueueSize
	}

	mp := &mountedPlugin{
		pluginID:    pluginID,
		sc:          pluginScope,
		loadedAt:    r.nowTime(host),
		evalTO:      r.EvalTimeout(),
		wfTO:        r.waterfallTimeout,
		logs:        ring,
		vm:          goja.New(),
		actorCtx:    actorCtx,
		actorCancel: actorCancel,
		stopCh:      make(chan struct{}),
		actorDone:   make(chan struct{}),
		eventQueue:  make(chan actorTask, qSize),
	}

	// Register actor shutdown effect FIRST so on Scope.Close() (LIFO), all
	// event subscriptions, hooks, UI mounts, cron jobs, and providers are
	// disposed BEFORE the actor goroutine is stopped and drained.
	go mp.runActor()
	pluginScope.Effect(mp.stopActor)

	attachConsole(mp.vm, func(level, msg string) {
		ring.append(level, msg, "", nil)
	})

	uiReg := r.resolveUIRegistry(host)
	cat := r.resolveCatalog(host)
	kvStore := r.resolveKVStore(host)

	mainEnv := &bindEnv{
		rt:           r,
		pluginID:     pluginID,
		sourceCode:   rec.SourceCode,
		perms:        normPerms,
		allowedHosts: allowedHosts,
		sc:           pluginScope,
		host:         host,
		uiReg:        uiReg,
		catalog:      cat,
		kvStore:      kvStore,
		logs:         ring,
		mp:           mp,
		mode:         modeLiveMain,
	}
	mainJSCtx := mainEnv.buildJSContext(mp.vm)

	mp.vmMu.Lock()
	_, err := runWithInterrupt(ctx, mp.evalTO, mp.vm, func(evalCtx context.Context) (any, error) {
		mp.currentCtx = evalCtx
		defer func() { mp.currentCtx = nil }()
		applyFn, cerr := compileAndFindEntry(mp.vm, pluginID, rec.SourceCode)
		if cerr != nil {
			return nil, cerr
		}
		res, aerr := applyFn(goja.Undefined(), mainJSCtx)
		if aerr != nil {
			return nil, aerr
		}
		return unwrapValue(res)
	})
	mp.vmMu.Unlock()
	if err != nil {
		pluginScope.Close()
		return nil, err
	}

	mainEnv.mu.Lock()
	hookCount := mainEnv.registeredHooks
	cronCount := mainEnv.registeredCrons
	mainEnv.mu.Unlock()
	mp.hookCount = hookCount
	mp.cronCount = cronCount

	// If the plugin registered Waterfall hooks, spin up an isolated dedicated
	// Waterfall VM so synchronous waterfall hooks never contend on mp.vmMu and
	// cross-plugin AB-BA deadlocks are impossible.
	if hookCount > 0 {
		mp.wfVM = goja.New()
		attachConsole(mp.wfVM, func(level, msg string) {
			// Mute duplicate init logs during apply(ctx); log normally once hooks execute.
			if mp.wfInitDone.Load() {
				ring.append(level, msg, "", nil)
			}
		})
		wfEnv := &bindEnv{
			rt:           r,
			pluginID:     pluginID,
			sourceCode:   rec.SourceCode,
			perms:        normPerms,
			allowedHosts: allowedHosts,
			sc:           pluginScope,
			host:         host,
			uiReg:        uiReg,
			catalog:      cat,
			kvStore:      kvStore,
			logs:         ring,
			mp:           mp,
			mode:         modeLiveWaterfallInit,
		}
		wfJSCtx := wfEnv.buildJSContext(mp.wfVM)
		mp.wfMu.Lock()
		_, wfErr := runWithInterrupt(ctx, mp.evalTO, mp.wfVM, func(evalCtx context.Context) (any, error) {
			mp.wfCtx = evalCtx
			defer func() { mp.wfCtx = nil }()
			applyFn, cerr := compileAndFindEntry(mp.wfVM, pluginID, rec.SourceCode)
			if cerr != nil {
				return nil, cerr
			}
			res, aerr := applyFn(goja.Undefined(), wfJSCtx)
			if aerr != nil {
				return nil, aerr
			}
			return unwrapValue(res)
		})
		mp.wfInitDone.Store(true)
		mp.wfMu.Unlock()
		if wfErr != nil {
			pluginScope.Close()
			return nil, wfErr
		}
	}

	return mp, nil
}

func (r *Runtime) resolveUIRegistry(host script.HostAPI) *ui.Registry {
	if host != nil {
		return host.UIRegistry()
	}
	return nil
}

func (r *Runtime) resolveCatalog(host script.HostAPI) *i18n.Catalog {
	if r.catalog != nil {
		return r.catalog
	}
	if host != nil {
		if cp, ok := host.(catalogProvider); ok {
			return cp.Catalog()
		}
	}
	return nil
}

func (r *Runtime) resolveKVStore(host script.HostAPI) storage.PluginKVStore {
	if r.kvStore != nil {
		return r.kvStore
	}
	if host != nil {
		return host.PluginKV()
	}
	return nil
}

func (r *Runtime) unmountLocked(pluginID string) {
	r.mu.Lock()
	mp, ok := r.mounted[pluginID]
	if ok {
		delete(r.mounted, pluginID)
	}
	r.mu.Unlock()
	if ok && mp != nil {
		mp.sc.Close()
	}
}

// Unload implements core/seam/script.Runtime.
func (r *Runtime) Unload(_ context.Context, pluginID string) error {
	r.opMu.Lock()
	defer r.opMu.Unlock()
	r.unmountLocked(pluginID)
	return nil
}

// SavePlugin validates rec in TestScope before persisting or mutating any
// currently mounted plugin (Atomic Validate-Before-Swap). If enabled, it closes
// the previous Scope and mounts the new Scope atomically.
func (r *Runtime) SavePlugin(ctx context.Context, rec domain.PluginRecord) (domain.PluginRecord, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()

	rec.PluginID = strings.TrimSpace(rec.PluginID)
	if rec.PluginID == "" {
		return domain.PluginRecord{}, domain.WrapError(domain.ErrPluginValidationFailed, "plugin_id is required")
	}
	if strings.TrimSpace(rec.Name) == "" {
		rec.Name = rec.PluginID
	}
	if rec.Kind == domain.PluginKindUnspecified {
		rec.Kind = domain.PluginKindJS
	}

	// Validate BEFORE touching store or previously running plugin Scope!
	valRes, err := r.validatePluginLocked(ctx, rec)
	if err != nil {
		r.setLastError(rec.PluginID, err.Error())
		return domain.PluginRecord{}, err
	}
	if valRes.Manifest != nil && len(rec.SubscribedTopics) == 0 && len(valRes.Manifest.SubscribedTopics) > 0 {
		rec.SubscribedTopics = valRes.Manifest.SubscribedTopics
	}

	now := r.nowTime(r.host)
	if rec.CreatedAt.IsZero() {
		if prev, gerr := r.getRecordLocked(ctx, rec.PluginID); gerr == nil && !prev.CreatedAt.IsZero() {
			rec.CreatedAt = prev.CreatedAt
		} else {
			rec.CreatedAt = now
		}
	}
	rec.UpdatedAt = now
	rec.LastError = ""

	if r.store != nil {
		if err := r.store.SavePlugin(ctx, rec); err != nil {
			return domain.PluginRecord{}, err
		}
	}

	r.mu.Lock()
	r.records[rec.PluginID] = rec
	r.mu.Unlock()

	if rec.Enabled {
		r.unmountLocked(rec.PluginID)
		mp, err := r.mountPluginLocked(ctx, r.rootScope, rec, r.host)
		if err != nil {
			rec.LastError = err.Error()
			r.setLastError(rec.PluginID, rec.LastError)
			if r.store != nil {
				_ = r.store.SavePlugin(ctx, rec)
			}
			r.mu.Lock()
			r.records[rec.PluginID] = rec
			r.mu.Unlock()
			return rec, err
		}
		r.mu.Lock()
		r.mounted[rec.PluginID] = mp
		delete(r.lastErrors, rec.PluginID)
		r.mu.Unlock()
	} else {
		r.unmountLocked(rec.PluginID)
		r.setLastError(rec.PluginID, "")
	}

	return rec, nil
}

// SetPluginEnabled enables (validating and mounting) or disables (unmounting in
// LIFO order) an existing plugin.
func (r *Runtime) SetPluginEnabled(ctx context.Context, pluginID string, enabled bool) (domain.PluginRecord, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()

	rec, err := r.getRecordLocked(ctx, pluginID)
	if err != nil {
		return domain.PluginRecord{}, err
	}

	if enabled {
		if _, verr := r.validatePluginLocked(ctx, rec); verr != nil {
			r.setLastError(pluginID, verr.Error())
			return domain.PluginRecord{}, verr
		}
		r.unmountLocked(pluginID)
		mp, merr := r.mountPluginLocked(ctx, r.rootScope, rec, r.host)
		if merr != nil {
			r.setLastError(pluginID, merr.Error())
			return domain.PluginRecord{}, merr
		}
		r.mu.Lock()
		r.mounted[pluginID] = mp
		delete(r.lastErrors, pluginID)
		r.mu.Unlock()
		rec.LastError = ""
	} else {
		r.unmountLocked(pluginID)
	}

	rec.Enabled = enabled
	rec.UpdatedAt = r.nowTime(r.host)
	if r.store != nil {
		if err := r.store.SavePlugin(ctx, rec); err != nil {
			return domain.PluginRecord{}, err
		}
	}
	r.mu.Lock()
	r.records[pluginID] = rec
	r.mu.Unlock()
	return rec, nil
}

// DeletePlugin unmounts a plugin (LIFO Scope disposal + actor drain), removes
// its persisted record, and optionally purges its isolated KV namespace.
func (r *Runtime) DeletePlugin(ctx context.Context, pluginID string, purgeKV bool) error {
	r.opMu.Lock()
	defer r.opMu.Unlock()

	r.unmountLocked(pluginID)

	if r.store != nil {
		if err := r.store.DeletePlugin(ctx, pluginID); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}

	r.mu.Lock()
	delete(r.records, pluginID)
	delete(r.logs, pluginID)
	delete(r.lastErrors, pluginID)
	r.mu.Unlock()

	if purgeKV {
		if kv := r.resolveKVStore(r.host); kv != nil {
			if err := kv.PurgePluginKV(ctx, pluginID); err != nil {
				return err
			}
		}
	}
	return nil
}

// SyncFromStore reconciles the live mounted Goja plugins with persisted records
// in storage.PluginStore.
func (r *Runtime) SyncFromStore(ctx context.Context) error {
	r.opMu.Lock()
	defer r.opMu.Unlock()

	if r.store == nil {
		return nil
	}
	records, err := r.store.ListPlugins(ctx, storage.PluginFilter{Kind: domain.PluginKindJS})
	if err != nil {
		return err
	}

	desired := make(map[string]domain.PluginRecord, len(records))
	for _, rec := range records {
		desired[rec.PluginID] = rec
	}

	// Unmount plugins that were removed or disabled in store.
	r.mu.RLock()
	activeIDs := make([]string, 0, len(r.mounted))
	for id := range r.mounted {
		activeIDs = append(activeIDs, id)
	}
	r.mu.RUnlock()

	for _, id := range activeIDs {
		rec, ok := desired[id]
		if !ok || !rec.Enabled {
			r.unmountLocked(id)
		}
	}

	var errs []error
	for _, rec := range records {
		r.mu.Lock()
		r.records[rec.PluginID] = rec
		r.mu.Unlock()

		if !rec.Enabled {
			continue
		}
		if _, err := r.validatePluginLocked(ctx, rec); err != nil {
			r.setLastError(rec.PluginID, err.Error())
			errs = append(errs, fmt.Errorf("plugin %q: %w", rec.PluginID, err))
			continue
		}
		r.unmountLocked(rec.PluginID)
		mp, err := r.mountPluginLocked(ctx, r.rootScope, rec, r.host)
		if err != nil {
			r.setLastError(rec.PluginID, err.Error())
			errs = append(errs, fmt.Errorf("plugin %q: %w", rec.PluginID, err))
			continue
		}
		r.mu.Lock()
		r.mounted[rec.PluginID] = mp
		delete(r.lastErrors, rec.PluginID)
		r.mu.Unlock()
	}
	return errors.Join(errs...)
}

func (r *Runtime) getRecordLocked(ctx context.Context, pluginID string) (domain.PluginRecord, error) {
	if r.store != nil {
		rec, err := r.store.GetPlugin(ctx, pluginID)
		if err == nil {
			return rec, nil
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return domain.PluginRecord{}, err
		}
	}
	r.mu.RLock()
	rec, ok := r.records[pluginID]
	r.mu.RUnlock()
	if !ok {
		return domain.PluginRecord{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("plugin %q not found", pluginID))
	}
	return rec, nil
}

// GetPlugin returns the persisted/tracked PluginRecord enriched with runtime LastError.
func (r *Runtime) GetPlugin(ctx context.Context, pluginID string) (domain.PluginRecord, error) {
	r.opMu.Lock()
	rec, err := r.getRecordLocked(ctx, pluginID)
	r.opMu.Unlock()
	if err != nil {
		return domain.PluginRecord{}, err
	}
	if le := r.getLastError(pluginID); le != "" {
		rec.LastError = le
	}
	return rec, nil
}

// ListPlugins returns installed plugins matching filter, sorted by PluginID.
func (r *Runtime) ListPlugins(ctx context.Context, filter storage.PluginFilter) ([]domain.PluginRecord, error) {
	r.opMu.Lock()
	var list []domain.PluginRecord
	var err error
	if r.store != nil {
		list, err = r.store.ListPlugins(ctx, filter)
	} else {
		r.mu.RLock()
		list = make([]domain.PluginRecord, 0, len(r.records))
		for _, rec := range r.records {
			if filter.Kind != "" && rec.Kind != filter.Kind {
				continue
			}
			if filter.Enabled != nil && rec.Enabled != *filter.Enabled {
				continue
			}
			list = append(list, rec)
		}
		r.mu.RUnlock()
	}
	r.opMu.Unlock()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if le := r.getLastError(list[i].PluginID); le != "" {
			list[i].LastError = le
		}
	}
	slices.SortFunc(list, func(a, b domain.PluginRecord) int {
		return strings.Compare(a.PluginID, b.PluginID)
	})
	return list, nil
}

// State implements core/seam/script.Runtime.
func (r *Runtime) State(pluginID string) (script.PluginRuntimeState, bool) {
	r.mu.RLock()
	mp, mounted := r.mounted[pluginID]
	lastErr := r.lastErrors[pluginID]
	_, hasRec := r.records[pluginID]
	r.mu.RUnlock()

	if !mounted {
		if !hasRec && lastErr == "" {
			return script.PluginRuntimeState{}, false
		}
		return script.PluginRuntimeState{
			PluginID:  pluginID,
			Loaded:    false,
			Running:   false,
			LastError: lastErr,
		}, true
	}

	if liveErr := mp.getLastError(); liveErr != "" {
		lastErr = liveErr
	}
	return script.PluginRuntimeState{
		PluginID:        mp.pluginID,
		Loaded:          true,
		Running:         !mp.sc.Closed(),
		LastError:       lastErr,
		LoadedAt:        mp.loadedAt,
		EventQueueDepth: len(mp.eventQueue),
		DroppedEvents:   mp.droppedEvents.Load(),
		HookCount:       mp.hookCount,
		CronCount:       mp.cronCount,
	}, true
}

// ListStates implements core/seam/script.Runtime.
func (r *Runtime) ListStates() []script.PluginRuntimeState {
	r.mu.RLock()
	ids := make([]string, 0, len(r.mounted))
	for id := range r.mounted {
		ids = append(ids, id)
	}
	r.mu.RUnlock()
	slices.Sort(ids)
	out := make([]script.PluginRuntimeState, 0, len(ids))
	for _, id := range ids {
		if st, ok := r.State(id); ok {
			out = append(out, st)
		}
	}
	return out
}

// Logs implements core/seam/script.Runtime.
func (r *Runtime) Logs(pluginID, level string, afterSeq int64, limit int) []script.LogEntry {
	r.mu.RLock()
	ring := r.logs[pluginID]
	r.mu.RUnlock()
	if ring == nil {
		return nil
	}
	return ring.query(level, afterSeq, limit)
}

// GetPluginLogs retrieves structured console entries from pluginID's 64-line ring buffer.
func (r *Runtime) GetPluginLogs(pluginID, level string, afterSeq int64, limit int) []script.LogEntry {
	return r.Logs(pluginID, level, afterSeq, limit)
}

// Close implements core/seam/script.Runtime, stopping all loaded plugins and
// releasing idle HTTP connections.
func (r *Runtime) Close(_ context.Context) error {
	r.opMu.Lock()
	defer r.opMu.Unlock()

	r.mu.Lock()
	mps := make([]*mountedPlugin, 0, len(r.mounted))
	for id, mp := range r.mounted {
		mps = append(mps, mp)
		delete(r.mounted, id)
	}
	r.mu.Unlock()

	for _, mp := range mps {
		mp.sc.Close()
	}
	if r.defaultTransport != nil {
		r.defaultTransport.CloseIdleConnections()
	}
	return nil
}
