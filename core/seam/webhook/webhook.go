// Package webhook provides Scope-bound dynamic webhook route registration and
// dispatch for /webhooks/{provider}/{account}. Closing an account's Scope
// immediately removes its route so subsequent requests return 404 Not Found.
package webhook

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
)

const defaultMaxWebhookBodyBytes = 4 << 20 // 4 MiB

// RouteInfo describes one currently mounted inbound webhook endpoint.
type RouteInfo struct {
	ProviderType string `json:"provider_type"`
	AccountID    string `json:"account_id"`
	Path         string `json:"path"`
}

// Registry manages Scope-reversible HTTP webhook routes under /webhooks/{provider}/{account}.
type Registry interface {
	http.Handler
	Register(sc *scope.Scope, providerType, accountID string, handler http.Handler) (scope.DisposeFunc, error)
	Lookup(providerType, accountID string) (http.Handler, bool)
	Routes() []RouteInfo
	Prefix() string
}

type routeKey struct {
	providerType string
	accountID    string
}

// Router is the default zero-dependency pure-Go webhook Registry implementation.
type Router struct {
	prefix string

	mu     sync.RWMutex
	routes map[routeKey]http.Handler
}

// NewRouter constructs a webhook Router serving routes under prefix
// (defaulting to "/webhooks").
func NewRouter(prefix string) *Router {
	p := strings.TrimSpace(prefix)
	if p == "" {
		p = "/webhooks"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	return &Router{
		prefix: p,
		routes: make(map[routeKey]http.Handler),
	}
}

// Prefix returns the normalized mount prefix (e.g. "/webhooks").
func (r *Router) Prefix() string {
	if r == nil {
		return "/webhooks"
	}
	return r.prefix
}

// Register binds handler to /webhooks/{providerType}/{accountID} for the
// lifetime of sc. Closing sc (or calling the returned DisposeFunc) removes
// the route atomically so future HTTP requests immediately receive 404.
func (r *Router) Register(sc *scope.Scope, providerType, accountID string, handler http.Handler) (scope.DisposeFunc, error) {
	if handler == nil {
		return func() {}, domain.WrapError(domain.ErrInvalidArgument, "webhook handler must not be nil")
	}
	if err := validateSegment("provider_type", providerType); err != nil {
		return func() {}, err
	}
	if err := validateSegment("account_id", accountID); err != nil {
		return func() {}, err
	}
	if sc != nil && sc.Closed() {
		return func() {}, nil
	}

	key := routeKey{providerType: providerType, accountID: accountID}
	r.mu.Lock()
	if _, exists := r.routes[key]; exists {
		r.mu.Unlock()
		return func() {}, domain.WrapError(
			domain.ErrAlreadyExists,
			fmt.Sprintf("webhook route already registered for %s/%s", providerType, accountID),
		)
	}
	r.routes[key] = handler
	r.mu.Unlock()

	var once sync.Once
	dispose := func() {
		once.Do(func() {
			r.mu.Lock()
			delete(r.routes, key)
			r.mu.Unlock()
		})
	}
	if sc != nil {
		return sc.Effect(dispose), nil
	}
	return dispose, nil
}

// Lookup returns the active handler for (providerType, accountID), if mounted.
func (r *Router) Lookup(providerType, accountID string) (http.Handler, bool) {
	r.mu.RLock()
	h, ok := r.routes[routeKey{providerType: providerType, accountID: accountID}]
	r.mu.RUnlock()
	return h, ok
}

// Routes returns a deterministically sorted snapshot of all mounted routes.
func (r *Router) Routes() []RouteInfo {
	r.mu.RLock()
	out := make([]RouteInfo, 0, len(r.routes))
	for k := range r.routes {
		out = append(out, RouteInfo{
			ProviderType: k.providerType,
			AccountID:    k.accountID,
			Path:         r.prefix + "/" + k.providerType + "/" + k.accountID,
		})
	}
	r.mu.RUnlock()
	slices.SortFunc(out, func(a, b RouteInfo) int {
		return strings.Compare(a.Path, b.Path)
	})
	return out
}

// ServeHTTP dispatches /webhooks/{provider}/{account}[/subpath] to its
// registered handler, or replies 404 Not Found if unmounted or disposed.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	rest, ok := strings.CutPrefix(req.URL.Path, r.prefix+"/")
	if !ok || rest == "" {
		http.NotFound(w, req)
		return
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		http.NotFound(w, req)
		return
	}
	providerType, accountID := parts[0], parts[1]
	h, found := r.Lookup(providerType, accountID)
	if !found {
		http.NotFound(w, req)
		return
	}
	h.ServeHTTP(w, req)
}

func validateSegment(label, val string) error {
	if val == "" || val == "." || val == ".." || strings.ContainsAny(val, "/\\ \t\r\n") {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid webhook %s %q", label, val))
	}
	return nil
}

// AdaptProvider wraps a provider.WebhookInboundPort as an http.Handler
// enforcing WebhookSpec method restrictions, subpath opt-in, and body limits.
func AdaptProvider(port provider.WebhookInboundPort, mountPath string) http.Handler {
	spec := port.WebhookSpec()
	maxBody := spec.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = defaultMaxWebhookBodyBytes
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(spec.Methods) > 0 && !slices.Contains(spec.Methods, r.Method) {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		subpath := ""
		if mountPath != "" && strings.HasPrefix(r.URL.Path, mountPath) {
			subpath = strings.TrimPrefix(r.URL.Path, mountPath)
			subpath = strings.TrimPrefix(subpath, "/")
		}
		if subpath != "" && !spec.AcceptSubpath {
			http.NotFound(w, r)
			return
		}

		var body []byte
		if r.Body != nil {
			limited := io.LimitReader(r.Body, maxBody+1)
			var err error
			body, err = io.ReadAll(limited)
			if err != nil {
				http.Error(w, "failed to read webhook body", http.StatusBadRequest)
				return
			}
			if int64(len(body)) > maxBody {
				http.Error(w, "webhook payload too large", http.StatusRequestEntityTooLarge)
				return
			}
		}

		resp, err := port.HandleWebhook(r.Context(), provider.WebhookRequest{
			Method:     r.Method,
			Path:       r.URL.Path,
			Subpath:    subpath,
			Query:      r.URL.Query(),
			Headers:    r.Header.Clone(),
			Body:       body,
			RemoteAddr: r.RemoteAddr,
		})
		if err != nil {
			status, msg := mapWebhookError(resp.StatusCode, err)
			http.Error(w, msg, status)
			return
		}
		for k, vals := range resp.Headers {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		if resp.ContentType != "" {
			w.Header().Set("Content-Type", resp.ContentType)
		}
		status := resp.StatusCode
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		if len(resp.Body) > 0 {
			_, _ = w.Write(resp.Body)
		}
	})
}

func mapWebhookError(explicitStatus int, err error) (int, string) {
	norm := domain.NormalizeError(err)
	status := explicitStatus
	if status < 400 || status > 599 {
		switch {
		case errors.Is(norm, domain.ErrInvalidArgument):
			status = http.StatusBadRequest
		case errors.Is(norm, domain.ErrAuthRequired):
			status = http.StatusUnauthorized
		case errors.Is(norm, domain.ErrPermissionDenied):
			status = http.StatusForbidden
		case errors.Is(norm, domain.ErrNotFound):
			status = http.StatusNotFound
		case errors.Is(norm, domain.ErrPayloadTooLarge):
			status = http.StatusRequestEntityTooLarge
		case errors.Is(norm, domain.ErrRateLimited):
			status = http.StatusTooManyRequests
		case errors.Is(norm, domain.ErrAccountNotReady):
			status = http.StatusServiceUnavailable
		default:
			status = http.StatusBadGateway
		}
	}
	return status, strings.ToLower(http.StatusText(status))
}
