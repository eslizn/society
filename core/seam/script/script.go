// Package script defines the hexagonal host port for sandboxed script plugins
// (implemented by plugin/script/goja), including permission checks, SSRF
// host allowlist validation, validation diagnostics, runtime state, and HostAPI.
package script

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/scheduler"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/seam/ui"
)

// Permission aliases domain.PluginPermission for script runtime ergonomics.
type Permission = domain.PluginPermission

// HasPermission reports whether perms grants want.
func HasPermission(perms []Permission, want Permission) bool {
	return slices.Contains(perms, want)
}

// RequirePermission returns domain.ErrPermissionDenied if perms does not grant want.
func RequirePermission(perms []Permission, want Permission) error {
	if HasPermission(perms, want) {
		return nil
	}
	return domain.WrapError(
		domain.ErrPermissionDenied,
		fmt.Sprintf("plugin missing required permission %q", want),
		domain.WithDetail("permission", string(want)),
	)
}

// ValidateAllowedHosts verifies that every host pattern in allowedHosts is
// syntactically safe and forbids global wildcard "*" or empty entries.
func ValidateAllowedHosts(allowedHosts []string) error {
	for _, raw := range allowedHosts {
		h := strings.ToLower(strings.TrimSpace(raw))
		if h == "" || h == "*" || h == "*.*" {
			return domain.WrapError(
				domain.ErrPluginValidationFailed,
				fmt.Sprintf("invalid allowed_hosts entry %q: global wildcard is forbidden", raw),
			)
		}
		if strings.ContainsAny(h, "/:@ ") {
			return domain.WrapError(
				domain.ErrPluginValidationFailed,
				fmt.Sprintf("invalid allowed_hosts entry %q: must be a bare hostname or *.domain pattern", raw),
			)
		}
		if strings.HasPrefix(h, "*.") {
			suffix := strings.TrimPrefix(h, "*.")
			if suffix == "" || !strings.Contains(suffix, ".") || strings.Contains(suffix, "*") {
				return domain.WrapError(
					domain.ErrPluginValidationFailed,
					fmt.Sprintf("invalid wildcard host pattern %q", raw),
				)
			}
		} else if strings.Contains(h, "*") {
			return domain.WrapError(
				domain.ErrPluginValidationFailed,
				fmt.Sprintf("invalid wildcard host pattern %q", raw),
			)
		}
	}
	return nil
}

// MatchAllowedHost reports whether targetHost matches at least one pattern in allowedHosts.
// Patterns may be exact hostnames ("api.telegram.org") or single-level/subdomain
// wildcards ("*.example.com").
func MatchAllowedHost(targetHost string, allowedHosts []string) bool {
	host := strings.ToLower(strings.TrimSpace(targetHost))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return false
	}
	for _, raw := range allowedHosts {
		pat := strings.ToLower(strings.TrimSpace(raw))
		if pat == "" || pat == "*" || pat == "*.*" {
			continue
		}
		if strings.HasPrefix(pat, "*.") {
			suffix := strings.TrimPrefix(pat, "*") // ".example.com"
			if len(host) > len(suffix) && strings.HasSuffix(host, suffix) {
				return true
			}
			continue
		}
		if host == pat {
			return true
		}
	}
	return false
}

// IsBlockedSSRFIP reports whether ip belongs to a loopback, private (RFC 1918 /
// RFC 4193), link-local (including cloud metadata 169.254.169.254), unspecified,
// or multicast range that must be blocked for outbound plugin HTTP requests.
func IsBlockedSSRFIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return true
	}
	ip = ip.Unmap()
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified()
}

// ValidatePermissions checks that all requested permissions are valid and that
// HTTP outbound grants declare at least one safe allowed_hosts entry.
func ValidatePermissions(perms []Permission, allowedHosts []string) error {
	for _, p := range perms {
		if !p.Valid() {
			return domain.WrapError(
				domain.ErrPluginValidationFailed,
				fmt.Sprintf("unknown plugin permission %q", p),
			)
		}
	}
	if err := ValidateAllowedHosts(allowedHosts); err != nil {
		return err
	}
	if HasPermission(perms, domain.PluginPermissionHTTPOutbound) && len(allowedHosts) == 0 {
		return domain.WrapError(
			domain.ErrPluginValidationFailed,
			"http_outbound permission requires a non-empty allowed_hosts allowlist",
		)
	}
	return nil
}

// Diagnostic reports a syntax, permission, manifest, or shadow-init error or warning.
type Diagnostic struct {
	Severity string `json:"severity"` // "error"|"warning"
	Code     string `json:"code,omitempty"`
	Message  string `json:"message"`
	Line     int32  `json:"line,omitempty"`
	Column   int32  `json:"column,omitempty"`
}

// Manifest describes a plugin's declarative metadata parsed during validation.
type Manifest struct {
	ID               string       `json:"id"`
	Name             string       `json:"name,omitempty"`
	Version          string       `json:"version,omitempty"`
	Description      string       `json:"description,omitempty"`
	SubscribedTopics []string     `json:"subscribed_topics,omitempty"`
	Permissions      []Permission `json:"permissions,omitempty"`
	AllowedHosts     []string     `json:"allowed_hosts,omitempty"`
}

// ValidationResult is returned by Runtime.Validate after syntax/TestScope verification.
type ValidationResult struct {
	Valid       bool         `json:"valid"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	Manifest    *Manifest    `json:"manifest,omitempty"`
}

// LogEntry represents one structured console log entry captured from a plugin's
// 64-line ring buffer.
type LogEntry struct {
	Seq       int64          `json:"seq"`
	PluginID  string         `json:"plugin_id"`
	Level     string         `json:"level"` // "debug"|"info"|"warn"|"error"
	Message   string         `json:"message"`
	EventID   string         `json:"event_id,omitempty"`
	Timestamp time.Time      `json:"timestamp"`
	Fields    map[string]any `json:"fields,omitempty"`
}

// PluginRuntimeState exposes live health and backpressure counters for a loaded plugin.
type PluginRuntimeState struct {
	PluginID        string    `json:"plugin_id"`
	Loaded          bool      `json:"loaded"`
	Running         bool      `json:"running"`
	LastError       string    `json:"last_error,omitempty"`
	LoadedAt        time.Time `json:"loaded_at,omitempty"`
	EventQueueDepth int       `json:"event_queue_depth"`
	DroppedEvents   int64     `json:"dropped_events"`
	HookCount       int       `json:"hook_count"`
	CronCount       int       `json:"cron_count"`
}

// HostAPI exposes controlled engine capabilities to a sandboxed script Runtime.
// Every outbound action receives a context tagged with event.WithPluginOrigin(ctx, pluginID).
type HostAPI interface {
	EventBus() *event.Bus
	UIRegistry() *ui.Registry
	Scheduler() scheduler.Scheduler
	PluginKV() storage.PluginKVStore
	Now() time.Time

	SendMessage(ctx context.Context, accountID string, req provider.SendMessageRequest) (domain.Message, error)
	PublishContent(ctx context.Context, accountID string, req provider.PublishContentRequest) (domain.Publication, error)
	ReplyComment(ctx context.Context, accountID string, req provider.ReplyCommentRequest) (domain.Comment, error)
	RegisterProvider(sc *scope.Scope, factory provider.ProviderFactory) (scope.DisposeFunc, error)
}

// Runtime is the hexagonal port implemented by plugin/script/goja (or test doubles).
type Runtime interface {
	// Validate compiles and shadow-tests rec inside an isolated TestScope without mutating live state.
	Validate(ctx context.Context, rec domain.PluginRecord) (ValidationResult, error)

	// Load activates rec inside a child Scope of parentScope, performing atomic
	// swap if pluginID is already running.
	Load(ctx context.Context, parentScope *scope.Scope, rec domain.PluginRecord, host HostAPI) (scope.DisposeFunc, error)

	// Unload disposes the active Scope for pluginID and drains its actor queue.
	Unload(ctx context.Context, pluginID string) error

	// State returns the live runtime state for pluginID.
	State(pluginID string) (PluginRuntimeState, bool)

	// ListStates returns runtime states for all currently loaded plugins.
	ListStates() []PluginRuntimeState

	// Logs retrieves entries from pluginID's bounded 64-line console ring buffer.
	Logs(pluginID, level string, afterSeq int64, limit int) []LogEntry

	// Close stops all loaded plugins and releases runtime resources.
	Close(ctx context.Context) error
}
