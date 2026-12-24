// Package builtin provides the BuiltinPlugin contract, Scope-managed Registry,
// and production-ready built-in Go automation and safety plugins for Society v2.
package builtin

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/scope"
)

// BuiltinPlugin defines a native Go plugin mounted into a dedicated Cordis-style
// child Scope so disabling or reloading cleanly unwinds all event listeners,
// Waterfall hooks, and scheduled jobs in strict LIFO order.
type BuiltinPlugin interface {
	ID() string
	Name() string
	Description() string
	Version() string
	ConfigSchema() json.RawMessage
	Mount(sc *scope.Scope, eng *engine.Engine, cfg map[string]any) error
}

// PluginState describes the metadata and live mount status of a registered
// built-in plugin.
type PluginState struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Version      string          `json:"version,omitempty"`
	ConfigSchema json.RawMessage `json:"config_schema,omitempty"`
	Enabled      bool            `json:"enabled"`
	Config       map[string]any  `json:"config,omitempty"`
	MountedAt    time.Time       `json:"mounted_at,omitempty"`
	LastError    string          `json:"last_error,omitempty"`
}

type pluginEntry struct {
	plugin    BuiltinPlugin
	scope     *scope.Scope
	config    map[string]any
	mountedAt time.Time
	lastError string
}

// Registry manages registration and Scope-isolated enable/disable lifecycles
// for built-in Go plugins.
type Registry struct {
	parent *scope.Scope
	engine *engine.Engine

	mu      sync.RWMutex
	entries map[string]*pluginEntry
}

// NewRegistry creates an empty built-in plugin Registry bound to parent Scope
// and eng. If parent is nil and eng is non-nil, eng.RootScope().Child("builtin")
// is used.
func NewRegistry(parent *scope.Scope, eng *engine.Engine) *Registry {
	if parent == nil {
		if eng != nil && eng.RootScope() != nil {
			parent = eng.RootScope().Child("builtin")
		} else {
			parent = scope.NewRoot("builtin")
		}
	}
	return &Registry{
		parent:  parent,
		engine:  eng,
		entries: make(map[string]*pluginEntry),
	}
}

// DefaultPlugins returns fresh instances of all 5 standard built-in Go plugins.
func DefaultPlugins() []BuiltinPlugin {
	return []BuiltinPlugin{
		NewRiskGuardPlugin(),
		NewComplianceFilterPlugin(),
		NewKeywordAutoReplyPlugin(),
		NewCrossPlatformRelayPlugin(),
		NewScheduleDispatcherPlugin(),
	}
}

// DefaultRegistry creates a Registry pre-populated with all 5 standard built-in
// Go plugins (initially disabled until Enable is called).
func DefaultRegistry(parent *scope.Scope, eng *engine.Engine) (*Registry, error) {
	reg := NewRegistry(parent, eng)
	for _, p := range DefaultPlugins() {
		if err := reg.Register(p); err != nil {
			return nil, err
		}
	}
	return reg, nil
}

// Register adds p to the Registry without enabling it.
func (r *Registry) Register(p BuiltinPlugin) error {
	if r == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "builtin registry must not be nil")
	}
	if p == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "builtin plugin must not be nil")
	}
	id := strings.TrimSpace(p.ID())
	if id == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "builtin plugin ID must not be empty")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.entries[id]; exists {
		return domain.WrapError(domain.ErrAlreadyExists, fmt.Sprintf("builtin plugin %q is already registered", id))
	}
	r.entries[id] = &pluginEntry{plugin: p}
	return nil
}

// Get retrieves a registered BuiltinPlugin by ID.
func (r *Registry) Get(id string) (BuiltinPlugin, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[id]
	if !ok {
		return nil, false
	}
	return e.plugin, true
}

// IsEnabled reports whether the built-in plugin identified by id is currently
// mounted with an active (non-closed) Scope.
func (r *Registry) IsEnabled(id string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[id]
	if !ok {
		return false
	}
	return e.scope != nil && !e.scope.Closed()
}

// Enable mounts (or remounts with updated config) the registered built-in
// plugin inside a fresh child Scope. If Mount fails, the temporary child Scope
// is immediately closed and LastError is recorded.
func (r *Registry) Enable(id string, cfg map[string]any) error {
	if r == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "builtin registry must not be nil")
	}
	if r.engine == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "builtin registry requires a non-nil engine")
	}
	if r.parent == nil || r.parent.Closed() {
		return domain.WrapError(domain.ErrAccountNotReady, "builtin registry parent scope is closed")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	e, ok := r.entries[id]
	if !ok {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("builtin plugin %q not found", id))
	}

	// Capture previous state so failed remount can roll back cleanly or report error.
	var prevScope *scope.Scope
	if e.scope != nil && !e.scope.Closed() {
		prevScope = e.scope
	}

	clonedCfg := cloneConfigMap(cfg)
	child := r.parent.Child("builtin:" + id)

	// Close previous scope before mounting the replacement to avoid any
	// double-firing window on shared EventBus / Scheduler hooks.
	if prevScope != nil {
		prevScope.Close()
		e.scope = nil
	}

	if err := e.plugin.Mount(child, r.engine, cloneConfigMap(clonedCfg)); err != nil {
		child.Close()
		e.lastError = err.Error()
		e.mountedAt = time.Time{}
		return err
	}

	e.scope = child
	e.config = clonedCfg
	e.mountedAt = r.engine.Now()
	e.lastError = ""
	return nil
}

// Disable unmounts the plugin by closing its child Scope, unwinding all
// registered listeners, Waterfall hooks, and cron jobs in LIFO order.
// Disabling an already disabled registered plugin is a safe no-op.
func (r *Registry) Disable(id string) error {
	if r == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "builtin registry must not be nil")
	}

	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("builtin plugin %q not found", id))
	}
	sc := e.scope
	e.scope = nil
	e.mountedAt = time.Time{}
	r.mu.Unlock()

	if sc != nil && !sc.Closed() {
		sc.Close()
	}
	return nil
}

// List returns the sorted list of all registered built-in plugins and their
// current enabled/config/error states.
func (r *Registry) List() []PluginState {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]PluginState, 0, len(r.entries))
	for _, e := range r.entries {
		enabled := e.scope != nil && !e.scope.Closed()
		var mountedAt time.Time
		if enabled {
			mountedAt = e.mountedAt
		}
		out = append(out, PluginState{
			ID:           e.plugin.ID(),
			Name:         e.plugin.Name(),
			Description:  e.plugin.Description(),
			Version:      e.plugin.Version(),
			ConfigSchema: slices.Clone(e.plugin.ConfigSchema()),
			Enabled:      enabled,
			Config:       cloneConfigMap(e.config),
			MountedAt:    mountedAt,
			LastError:    e.lastError,
		})
	}
	r.mu.RUnlock()

	slices.SortFunc(out, func(a, b PluginState) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// PluginRecords projects registered built-in plugins as domain.PluginRecord
// entries with Kind = domain.PluginKindBuiltin.
func (r *Registry) PluginRecords() []domain.PluginRecord {
	states := r.List()
	out := make([]domain.PluginRecord, 0, len(states))
	for _, st := range states {
		out = append(out, domain.PluginRecord{
			PluginID:    st.ID,
			Name:        st.Name,
			Description: st.Description,
			Version:     st.Version,
			Kind:        domain.PluginKindBuiltin,
			Enabled:     st.Enabled,
			LastError:   st.LastError,
			UpdatedAt:   st.MountedAt,
		})
	}
	return out
}

// Close disables all enabled built-in plugins in reverse ID order.
func (r *Registry) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	var scopes []*scope.Scope
	ids := make([]string, 0, len(r.entries))
	for id := range r.entries {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for i := len(ids) - 1; i >= 0; i-- {
		e := r.entries[ids[i]]
		if e.scope != nil {
			scopes = append(scopes, e.scope)
			e.scope = nil
			e.mountedAt = time.Time{}
		}
	}
	r.mu.Unlock()

	for _, sc := range scopes {
		if !sc.Closed() {
			sc.Close()
		}
	}
}

// -----------------------------------------------------------------------------
// Shared config decoding helpers
// -----------------------------------------------------------------------------

func cloneConfigMap(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return maps.Clone(src)
	}
	var dst map[string]any
	if err := json.Unmarshal(raw, &dst); err != nil {
		return maps.Clone(src)
	}
	return dst
}

func decodeConfig[T any](cfg map[string]any, dst *T) error {
	if len(cfg) == 0 {
		return nil
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("encode plugin config: %v", err))
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("decode plugin config: %v", err))
	}
	return nil
}

// flexDuration unmarshals a Go duration string ("30s", "5m") or numeric seconds (30, 1.5).
type flexDuration time.Duration

func (d *flexDuration) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*d = 0
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*d = 0
			return nil
		}
		parsed, err := time.ParseDuration(s)
		if err != nil {
			return fmt.Errorf("invalid duration %q: %w", s, err)
		}
		*d = flexDuration(parsed)
		return nil
	}
	var secs float64
	if err := json.Unmarshal(data, &secs); err != nil {
		return fmt.Errorf("invalid duration %s: %w", trimmed, err)
	}
	*d = flexDuration(time.Duration(secs * float64(time.Second)))
	return nil
}

func (d flexDuration) Duration() time.Duration {
	return time.Duration(d)
}

func makeStringSet(items []string) map[string]bool {
	if len(items) == 0 {
		return nil
	}
	set := make(map[string]bool, len(items))
	for _, s := range items {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			set[trimmed] = true
		}
	}
	return set
}
