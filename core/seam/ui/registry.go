package ui

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
)

// Standard built-in slot identifiers (Harness-compatible core slots).
// Additional Society v2 IM/social slots are defined in society_ext.go.
const (
	SlotDashboardWidgets    = "dashboard.widgets"
	SlotSessionHeaderAction = "session.header.actions"
	SlotSessionToolCardPfx  = "session.tool_card."
	SlotEvolveReviewPanel   = "evolve.review.panel"
	SlotSettingsTabs        = "settings.tabs"
	SlotHeaderUser          = "header.user"
)

// Request carries runtime metadata passed into dynamic page, slot, and action handlers.
type Request struct {
	Ctx     context.Context
	Locale  string
	Path    string
	Params  map[string]string
	Form    map[string]string
	Payload map[string]any
}

// Context returns the request context or context.Background() if unset.
func (r *Request) Context() context.Context {
	if r != nil && r.Ctx != nil {
		return r.Ctx
	}
	return context.Background()
}

// ResponseType specifies how the Web shell applies an ActionResponse.
type ResponseType string

const (
	ResponseReplace ResponseType = "replace"
	ResponseModal   ResponseType = "modal"
	ResponseDrawer  ResponseType = "drawer"
	ResponseToast   ResponseType = "toast"
	ResponseReload  ResponseType = "reload"
)

// ActionResponse is returned by plugin ActionHandlers.
type ActionResponse struct {
	Type        ResponseType
	Node        *Node
	ToastMsg    i18n.Text
	Tone        string // "success"|"error"|"warning"|"info"
	Redirect    string
	PushURL     string
	Refresh     bool
	RefreshPath string // optional target path+query for soft OOB refresh without browser reload
}

// ActionHandler executes a plugin UI interaction triggered by HTMX POST.
type ActionHandler func(req *Request) (ActionResponse, error)

// PageSpec registers a top-level navigable page and sidebar menu entry.
type PageSpec struct {
	ID       string
	Path     string
	Group    string // "menu" | "plugins" | "system"
	Title    i18n.Text
	Icon     string
	Badge    string
	Order    int
	PluginID string
	Render   func(req *Request) (Node, error)
}

// SlotEntry registers a fragment renderer into a named host UI slot.
type SlotEntry struct {
	ID       string
	Order    int
	PluginID string
	Render   func(req *Request) (Node, error)
}

// DeclarativePluginManifest allows Goja scripts or JSON/YAML extensions to mount
// i18n bundles, pages, slots, and static/toast actions as one reversible unit.
type DeclarativePluginManifest struct {
	ID      string                       `json:"id"`
	Locales map[string]map[string]string `json:"locales,omitempty"`
	Pages   []DeclarativePage            `json:"pages,omitempty"`
	Slots   []DeclarativeSlot            `json:"slots,omitempty"`
	Actions []DeclarativeAction          `json:"actions,omitempty"`
}

// DeclarativePage describes a JSON-backed plugin page.
type DeclarativePage struct {
	ID    string    `json:"id"`
	Path  string    `json:"path"`
	Group string    `json:"group,omitempty"`
	Title i18n.Text `json:"title"`
	Icon  string    `json:"icon,omitempty"`
	Badge string    `json:"badge,omitempty"`
	Order int       `json:"order,omitempty"`
	Node  Node      `json:"node"`
}

// DeclarativeSlot describes a JSON-backed contribution into a host UI slot.
type DeclarativeSlot struct {
	Slot  string `json:"slot"`
	ID    string `json:"id"`
	Order int    `json:"order,omitempty"`
	Node  Node   `json:"node"`
}

// DeclarativeAction describes a declarative action returning a toast or overlay node.
type DeclarativeAction struct {
	ID      string    `json:"id"`
	Type    string    `json:"type,omitempty"` // "toast"|"modal"|"drawer"|"replace"
	Message i18n.Text `json:"message,omitempty"`
	Tone    string    `json:"tone,omitempty"`
	Node    *Node     `json:"node,omitempty"`
}

// Registry owns all dynamically registered pages, slots, and actions.
// Every registration returns an idempotent dispose closure compatible with scope.Effect.
type Registry struct {
	mu      sync.RWMutex
	nextID  uint64
	pages   []pageRecord
	slots   map[string][]slotRecord
	actions map[string]actionRecord
}

type pageRecord struct {
	token uint64
	spec  PageSpec
}

type slotRecord struct {
	token uint64
	entry SlotEntry
}

type actionRecord struct {
	token   uint64
	handler ActionHandler
}

// NewRegistry creates an empty isolated UI Registry.
func NewRegistry() *Registry {
	return &Registry{
		slots:   make(map[string][]slotRecord),
		actions: make(map[string]actionRecord),
	}
}

// RegisterPage mounts a navigable page into the sidebar and router.
func (r *Registry) RegisterPage(spec PageSpec) func() {
	if r == nil || spec.Path == "" || spec.Render == nil {
		return func() {}
	}
	if !strings.HasPrefix(spec.Path, "/") {
		spec.Path = "/" + spec.Path
	}
	if spec.Group == "" {
		spec.Group = "plugins"
	}
	r.mu.Lock()
	r.nextID++
	tok := r.nextID
	r.pages = append(r.pages, pageRecord{token: tok, spec: spec})
	r.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			for i, rec := range r.pages {
				if rec.token == tok {
					r.pages = slices.Delete(r.pages, i, i+1)
					return
				}
			}
		})
	}
}

// Pages returns a deterministic sorted snapshot of active pages.
func (r *Registry) Pages() []PageSpec {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]PageSpec, len(r.pages))
	for i, rec := range r.pages {
		out[i] = rec.spec
	}
	r.mu.RUnlock()
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// LookupPage resolves the most recently registered active page matching path.
func (r *Registry) LookupPage(path string) (PageSpec, bool) {
	if r == nil {
		return PageSpec{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for i := len(r.pages) - 1; i >= 0; i-- {
		if r.pages[i].spec.Path == path {
			return r.pages[i].spec, true
		}
	}
	return PageSpec{}, false
}

// RegisterSlot attaches a contribution to slot (e.g. "dashboard.widgets").
func (r *Registry) RegisterSlot(slot string, entry SlotEntry) func() {
	if r == nil || slot == "" || entry.Render == nil {
		return func() {}
	}
	r.mu.Lock()
	r.nextID++
	tok := r.nextID
	r.slots[slot] = append(r.slots[slot], slotRecord{token: tok, entry: entry})
	r.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			list := r.slots[slot]
			for i, rec := range list {
				if rec.token == tok {
					r.slots[slot] = slices.Delete(list, i, i+1)
					if len(r.slots[slot]) == 0 {
						delete(r.slots, slot)
					}
					return
				}
			}
		})
	}
}

// SlotEntries returns sorted active contributions for slot.
func (r *Registry) SlotEntries(slot string) []SlotEntry {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	list := r.slots[slot]
	out := make([]SlotEntry, len(list))
	for i, rec := range list {
		out[i] = rec.entry
	}
	r.mu.RUnlock()
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// RegisterAction binds an HTMX interactive endpoint at /ui/actions/{pluginID}/{actionID}.
func (r *Registry) RegisterAction(pluginID, actionID string, handler ActionHandler) func() {
	if r == nil || pluginID == "" || actionID == "" || handler == nil {
		return func() {}
	}
	key := actionKey(pluginID, actionID)
	r.mu.Lock()
	r.nextID++
	tok := r.nextID
	r.actions[key] = actionRecord{token: tok, handler: handler}
	r.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if cur, ok := r.actions[key]; ok && cur.token == tok {
				delete(r.actions, key)
			}
		})
	}
}

// InvokeAction executes the action registered for pluginID/actionID.
func (r *Registry) InvokeAction(pluginID, actionID string, req *Request) (ActionResponse, bool, error) {
	if r == nil {
		return ActionResponse{}, false, nil
	}
	key := actionKey(pluginID, actionID)
	r.mu.RLock()
	rec, ok := r.actions[key]
	r.mu.RUnlock()
	if !ok {
		return ActionResponse{}, false, nil
	}
	resp, err := rec.handler(req)
	return resp, true, err
}

func actionKey(pluginID, actionID string) string {
	return pluginID + "::" + actionID
}

// MountDeclarativePlugin atomically registers a declarative plugin manifest's
// i18n bundles, pages, slots, and actions inside a fresh child Scope.
func (r *Registry) MountDeclarativePlugin(parent *scope.Scope, i18nCat *i18n.Catalog, manifest DeclarativePluginManifest) (*scope.Scope, error) {
	if manifest.ID == "" {
		return nil, fmt.Errorf("ui.MountDeclarativePlugin: plugin id is required")
	}
	for i := range manifest.Pages {
		if err := SanitizeDeclarativeNode(&manifest.Pages[i].Node); err != nil {
			return nil, fmt.Errorf("ui.MountDeclarativePlugin: plugin %q page %q: %w", manifest.ID, manifest.Pages[i].ID, err)
		}
	}
	for i := range manifest.Slots {
		if err := SanitizeDeclarativeNode(&manifest.Slots[i].Node); err != nil {
			return nil, fmt.Errorf("ui.MountDeclarativePlugin: plugin %q slot %q: %w", manifest.ID, manifest.Slots[i].ID, err)
		}
	}
	for i := range manifest.Actions {
		if manifest.Actions[i].Node != nil {
			if err := SanitizeDeclarativeNode(manifest.Actions[i].Node); err != nil {
				return nil, fmt.Errorf("ui.MountDeclarativePlugin: plugin %q action %q: %w", manifest.ID, manifest.Actions[i].ID, err)
			}
		}
	}
	var sc *scope.Scope
	if parent != nil {
		sc = parent.Child("ui-plugin:" + manifest.ID)
	} else {
		sc = scope.NewRoot("ui-plugin:" + manifest.ID)
	}

	if i18nCat != nil {
		ns := "plugin." + manifest.ID
		for loc, bundle := range manifest.Locales {
			dispose := i18nCat.RegisterStrings(ns, loc, bundle)
			sc.Effect(dispose)
		}
	}

	for _, p := range manifest.Pages {
		pageNode := p.Node
		sc.Effect(r.RegisterPage(PageSpec{
			ID:       p.ID,
			Path:     p.Path,
			Group:    p.Group,
			Title:    p.Title,
			Icon:     p.Icon,
			Badge:    p.Badge,
			Order:    p.Order,
			PluginID: manifest.ID,
			Render: func(_ *Request) (Node, error) {
				return pageNode, nil
			},
		}))
	}

	for _, sl := range manifest.Slots {
		slotNode := sl.Node
		sc.Effect(r.RegisterSlot(sl.Slot, SlotEntry{
			ID:       sl.ID,
			Order:    sl.Order,
			PluginID: manifest.ID,
			Render: func(_ *Request) (Node, error) {
				return slotNode, nil
			},
		}))
	}

	for _, act := range manifest.Actions {
		a := act
		sc.Effect(r.RegisterAction(manifest.ID, a.ID, func(_ *Request) (ActionResponse, error) {
			respType := ResponseType(a.Type)
			if respType == "" {
				respType = ResponseToast
			}
			return ActionResponse{
				Type:     respType,
				Node:     a.Node,
				ToastMsg: a.Message,
				Tone:     a.Tone,
			}, nil
		}))
	}

	return sc, nil
}
