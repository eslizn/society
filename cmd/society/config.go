package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	argoscfg "github.com/argos-io/argos/core/config"
	yamlconfig "github.com/argos-io/argos/plugin/config/yaml"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/security"
	cbsstore "github.com/eslizn/society/plugin/storage/cbs"
)

const (
	// Version is the semantic version reported by CLI, Web UI, and MCP ServerInfo.
	Version = "2.0.0"

	// Source names in strict precedence order:
	// code_default < file < persisted < flag < code_override
	SourceCodeDefault  = "code_default"
	SourceFile         = "file"
	SourcePersisted    = "persisted"
	SourceFlag         = "flag"
	SourceCodeOverride = "code_override"
)

// Config holds the fully resolved Society v2 runtime configuration.
// Zero environment variables are read anywhere in this package.
type Config struct {
	Listen             string        `json:"listen"`
	Storage            string        `json:"storage"`
	DSN                string        `json:"dsn"`
	SecretKeyFile      string        `json:"secret_key_file"`
	PublicBaseURL      string        `json:"public_base_url"`
	DefaultLocale      string        `json:"default_locale"`
	APIKeys            []string      `json:"api_keys"`
	RequireAPIAuth     bool          `json:"require_api_auth"`
	EnableExternalAPI  bool          `json:"enable_external_api"`
	EnableMCP          bool          `json:"enable_mcp"`
	EnableBridgeWS     bool          `json:"enable_bridge_ws"`
	WSListen           string        `json:"ws_listen"`
	GojaTimeout        time.Duration `json:"goja_timeout"`
	TrustProxy         bool          `json:"trust_proxy"`
	OAuthEnabled       bool          `json:"oauth_enabled"`
	OAuthProvider      string        `json:"oauth_provider"`
	OAuthIssuerURL     string        `json:"oauth_issuer_url"`
	OAuthAuthURL       string        `json:"oauth_auth_url"`
	OAuthTokenURL      string        `json:"oauth_token_url"`
	OAuthUserInfoURL   string        `json:"oauth_userinfo_url"`
	OAuthRedirectURL   string        `json:"oauth_redirect_url"`
	OAuthClientID      string        `json:"oauth_client_id"`
	OAuthClientSecret  string        `json:"oauth_client_secret"`
	OAuthSessionSecret string        `json:"oauth_session_secret"`
	OAuthScopes        []string      `json:"oauth_scopes"`
	OAuthAllowedUsers  []string      `json:"oauth_allowed_users"`
	OAuthAllowedDomain []string      `json:"oauth_allowed_domains"`
	OAuthCookieSecure  bool          `json:"oauth_cookie_secure"`
}

// ConfigExplainEntry describes one resolved configuration field with its source layer.
type ConfigExplainEntry struct {
	Path        string `json:"path"`
	Value       any    `json:"value"`
	Source      string `json:"source"`
	Location    string `json:"location,omitempty"`
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	Sensitive   bool   `json:"sensitive,omitempty"`
}

// ConfigLoadOptions specifies explicit inputs for 5-layer configuration resolution.
type ConfigLoadOptions struct {
	ConfigFile     string
	PersistedStore storage.ConfigStore
	// ProbeCBSIfExists optionally opens an existing local CBS database to read
	// persisted Layer 3 config during commands such as `config explain`.
	ProbeCBSIfExists bool
	// FlagValues holds explicit CLI flag overrides (Layer 4).
	FlagValues map[string]any
	// SetArgs holds raw `--set key=value` overrides (Layer 4).
	SetArgs []string
	// CodeOverrides holds highest-priority programmatic overrides (Layer 5).
	CodeOverrides map[string]any
}

// ResolvedConfig bundles the typed Config, Argos config.Store, and 5-layer provenance.
type ResolvedConfig struct {
	Config  Config
	Store   *argoscfg.Store
	Entries []ConfigExplainEntry
	Sources map[string]string
}

type configFieldDef struct {
	Path        string
	Type        string
	Description string
	Sensitive   bool
	Default     any
	Aliases     []string
}

func configFieldDefs() []configFieldDef {
	return []configFieldDef{
		{Path: "listen", Type: "string", Description: "HTTP/ConnectRPC/gRPC/Web UI mux listen address", Default: "127.0.0.1:8080", Aliases: []string{"server.listen"}},
		{Path: "storage", Type: "string", Description: "Storage driver (memory | cbs)", Default: "memory", Aliases: []string{"storage.driver"}},
		{Path: "dsn", Type: "string", Description: "CBS SQLite / container DSN (defaults to .society/society.db when storage=cbs)", Default: "", Aliases: []string{"storage.dsn", "storage.cbs.dsn"}},
		{Path: "secret_key_file", Type: "string", Description: "Path to master key file for SecretBox AES-256-GCM encryption", Default: "", Aliases: []string{"security.secret_key_file"}},
		{Path: "public_base_url", Type: "string", Description: "Public base URL used for webhooks and signed media links", Default: "", Aliases: []string{"server.public_base_url"}},
		{Path: "default_locale", Type: "string", Description: "Default UI/API locale (BCP-47)", Default: "zh-CN", Aliases: []string{"ui.default_locale"}},
		{Path: "api_keys", Type: "array", Description: "Static API keys accepted by ConnectRPC/gRPC/HTTP-JSON endpoints", Sensitive: true, Default: []string{}, Aliases: []string{"security.api_keys"}},
		{Path: "require_api_auth", Type: "boolean", Description: "Require API key authentication even when no keys are configured", Default: false, Aliases: []string{"security.require_api_auth"}},
		{Path: "enable_external_api", Type: "boolean", Description: "Enable ConnectRPC/gRPC/HTTP-JSON external API endpoints", Default: true, Aliases: []string{"api.enabled", "ui.external_api_enabled"}},
		{Path: "enable_mcp", Type: "boolean", Description: "Enable same-port Argos MCP Streamable HTTP endpoint (/mcp)", Default: false, Aliases: []string{"mcp.enabled", "ui.mcp_enabled"}},
		{Path: "enable_bridge_ws", Type: "boolean", Description: "Enable optional Connect WebSocket (RFC 008) bridge listener", Default: false, Aliases: []string{"bridge.ws.enabled"}},
		{Path: "ws_listen", Type: "string", Description: "Listen address for optional Connect WebSocket bridge", Default: "127.0.0.1:8081", Aliases: []string{"bridge.ws.listen"}},
		{Path: "goja_timeout", Type: "duration", Description: "Evaluation timeout for Goja JavaScript plugin execution", Default: "5s", Aliases: []string{"script.goja.timeout"}},
		{Path: "trust_proxy", Type: "boolean", Description: "Trust X-Forwarded-* headers for Web UI / OAuth redirects", Default: false, Aliases: []string{"server.trust_proxy"}},
		{Path: "oauth_enabled", Type: "boolean", Description: "Enable OAuth 2.0 / OIDC protection for Web UI", Default: false, Aliases: []string{"oauth.enabled"}},
		{Path: "oauth_provider", Type: "string", Description: "OAuth provider preset (github, google, oidc, custom)", Default: "", Aliases: []string{"oauth.provider"}},
		{Path: "oauth_issuer_url", Type: "string", Description: "OIDC issuer URL for discovery", Default: "", Aliases: []string{"oauth.issuer_url"}},
		{Path: "oauth_auth_url", Type: "string", Description: "OAuth authorization endpoint URL", Default: "", Aliases: []string{"oauth.auth_url"}},
		{Path: "oauth_token_url", Type: "string", Description: "OAuth token endpoint URL", Default: "", Aliases: []string{"oauth.token_url"}},
		{Path: "oauth_userinfo_url", Type: "string", Description: "OAuth userinfo endpoint URL", Default: "", Aliases: []string{"oauth.userinfo_url"}},
		{Path: "oauth_redirect_url", Type: "string", Description: "OAuth callback redirect URL", Default: "", Aliases: []string{"oauth.redirect_url"}},
		{Path: "oauth_client_id", Type: "string", Description: "OAuth client ID", Default: "", Aliases: []string{"oauth.client_id"}},
		{Path: "oauth_client_secret", Type: "string", Description: "OAuth client secret", Sensitive: true, Default: "", Aliases: []string{"oauth.client_secret"}},
		{Path: "oauth_session_secret", Type: "string", Description: "HMAC secret for signing Web UI OAuth session cookies", Sensitive: true, Default: "", Aliases: []string{"oauth.session_secret"}},
		{Path: "oauth_scopes", Type: "array", Description: "OAuth scopes requested during login", Default: []string{}, Aliases: []string{"oauth.scopes"}},
		{Path: "oauth_allowed_users", Type: "array", Description: "Optional allowlist of OAuth usernames/emails", Default: []string{}, Aliases: []string{"oauth.allowed_users"}},
		{Path: "oauth_allowed_domains", Type: "array", Description: "Optional allowlist of OAuth email domains", Default: []string{}, Aliases: []string{"oauth.allowed_domains"}},
		{Path: "oauth_cookie_secure", Type: "boolean", Description: "Set Secure attribute on OAuth session cookies", Default: false, Aliases: []string{"oauth.cookie_secure"}},
	}
}

func buildCanonicalMaps() (map[string]configFieldDef, map[string]string) {
	defs := configFieldDefs()
	byPath := make(map[string]configFieldDef, len(defs))
	aliasToPath := make(map[string]string, len(defs)*2)
	for _, d := range defs {
		byPath[d.Path] = d
		aliasToPath[d.Path] = d.Path
		for _, a := range d.Aliases {
			aliasToPath[a] = d.Path
		}
	}
	return byPath, aliasToPath
}

// ConfigJSONSchema generates the machine-readable JSON Schema via Argos config.Store.
func ConfigJSONSchema() ([]byte, error) {
	st := newArgosConfigStore()
	return st.JSONSchema()
}

func newArgosConfigStore() *argoscfg.Store {
	st := argoscfg.NewStore()
	defs := configFieldDefs()
	metas := make([]argoscfg.FieldMeta, 0, len(defs))
	for _, d := range defs {
		metas = append(metas, argoscfg.FieldMeta{
			Path:        d.Path,
			Type:        d.Type,
			Description: d.Description,
			Mutability:  argoscfg.MutabilityStatic,
			Sensitive:   d.Sensitive,
			Default:     d.Default,
		})
		st.SetDefault(d.Path, d.Default)
		if d.Sensitive {
			st.MarkSensitive(d.Path)
		}
	}
	st.RegisterSchema(metas...)
	return st
}

type configLayerState struct {
	val      any
	source   string
	location string
}

// LoadConfig resolves Society v2 configuration using the strict 5-layer precedence:
//
//	code_default < file (--config YAML) < persisted (CBS config) < flag (CLI --set/flags) < code_override
func LoadConfig(ctx context.Context, opts ConfigLoadOptions) (*ResolvedConfig, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	byPath, aliasToPath := buildCanonicalMaps()
	defs := configFieldDefs()

	state := make(map[string]configLayerState, len(defs))
	for _, d := range defs {
		state[d.Path] = configLayerState{
			val:    cloneConfigValue(d.Default),
			source: SourceCodeDefault,
		}
	}

	applyMap := func(m map[string]any, source, location string) error {
		flat := flattenConfigMap(m)
		for rawKey, rawVal := range flat {
			canon, ok := canonicalizeKey(rawKey, aliasToPath)
			if !ok {
				continue
			}
			def := byPath[canon]
			coerced, err := coerceFieldValue(def, rawVal)
			if err != nil {
				return fmt.Errorf("config %s (%s): %w", canon, source, err)
			}
			state[canon] = configLayerState{
				val:      coerced,
				source:   source,
				location: location,
			}
		}
		return nil
	}

	// Layer 2: --config YAML file via argos/plugin/config/yaml.
	var fileMap map[string]any
	if p := strings.TrimSpace(opts.ConfigFile); p != "" {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read config file %q: %w", p, err)
		}
		parsed, err := (yamlconfig.Parser{}).Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("parse yaml config %q: %w", p, err)
		}
		fileMap = parsed
		if err := applyMap(fileMap, SourceFile, p); err != nil {
			return nil, err
		}
	}

	// Parse Layer 4 (--set + flags) up front so we can validate syntax and resolve
	// storage/dsn for optional CBS probing without violating Layer 3 < Layer 4 order.
	flagMap := make(map[string]any, len(opts.FlagValues)+len(opts.SetArgs))
	for k, v := range opts.FlagValues {
		flagMap[k] = v
	}
	for _, expr := range opts.SetArgs {
		k, v, ok := strings.Cut(expr, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("invalid --set expression %q (expected key=value)", expr)
		}
		flagMap[k] = v
	}

	// Layer 3: Persisted config from storage.ConfigStore (or probed existing CBS DB).
	persistedStore := opts.PersistedStore
	var closeProbed func()
	if persistedStore == nil && opts.ProbeCBSIfExists {
		bootStorage, bootDSN := resolveBootstrapStorage(state, flagMap, opts.CodeOverrides, aliasToPath)
		if bootStorage == "cbs" && bootDSN != "" && bootDSN != ":memory:" {
			cleanPath := bootDSN
			if idx := strings.IndexByte(cleanPath, '?'); idx >= 0 {
				cleanPath = cleanPath[:idx]
			}
			if !strings.Contains(bootDSN, "://") {
				if info, err := os.Stat(cleanPath); err == nil && !info.IsDir() {
					if cs, err := cbsstore.Open(ctx, bootDSN); err == nil {
						persistedStore = cs
						closeProbed = func() { _ = cs.Close() }
					}
				}
			}
		}
	}
	if closeProbed != nil {
		defer closeProbed()
	}

	if persistedStore != nil {
		revs, err := persistedStore.ListConfig(ctx, "")
		if err != nil {
			return nil, fmt.Errorf("load persisted config: %w", err)
		}
		persistedMap := make(map[string]any, len(revs))
		for _, rev := range revs {
			var decoded any
			if err := json.Unmarshal([]byte(rev.ValueJSON), &decoded); err != nil {
				// Fallback to raw string if non-JSON scalar was stored.
				decoded = rev.ValueJSON
			}
			persistedMap[rev.Key] = decoded
		}
		if err := applyMap(persistedMap, SourcePersisted, "storage.kv_config"); err != nil {
			return nil, err
		}
	}

	// Layer 4: CLI flags & --set key=value.
	if len(flagMap) > 0 {
		if err := applyMap(flagMap, SourceFlag, "cli"); err != nil {
			return nil, err
		}
	}

	// Layer 5: Programmatic code_override.
	if len(opts.CodeOverrides) > 0 {
		if err := applyMap(opts.CodeOverrides, SourceCodeOverride, "code"); err != nil {
			return nil, err
		}
	}

	// Materialize typed Config + derive CBS default DSN when storage=cbs and dsn is empty.
	cfg, err := buildTypedConfig(state)
	if err != nil {
		return nil, err
	}
	if cfg.Storage == "cbs" && strings.TrimSpace(cfg.DSN) == "" {
		cfg.DSN = cbsstore.DefaultDSN
		state["dsn"] = configLayerState{
			val:    cfg.DSN,
			source: SourceCodeDefault,
		}
	}

	// Synchronize Argos config.Store for App inspection and schema consistency.
	argosStore := newArgosConfigStore()
	if len(fileMap) > 0 && strings.TrimSpace(opts.ConfigFile) != "" {
		// Mirror canonical file keys into Argos store when available.
		_ = argosStore.LoadFile(yamlconfig.Parser{}, opts.ConfigFile)
	}
	for _, d := range defs {
		st := state[d.Path]
		if st.source != SourceCodeDefault {
			argosStore.SetOverride(d.Path, st.val)
		}
	}

	// Build deterministic Explain entries with sensitive values masked as ***.
	entries := make([]ConfigExplainEntry, 0, len(defs))
	sources := make(map[string]string, len(defs))
	for _, d := range defs {
		st := state[d.Path]
		sources[d.Path] = st.source
		displayVal := st.val
		if d.Sensitive {
			displayVal = maskExplainValue(d.Type, st.val)
		} else if d.Path == "dsn" {
			if rawDSN, ok := st.val.(string); ok && rawDSN != "" {
				_, redacted := cbsstore.ClassifyAndRedactDSN(rawDSN)
				displayVal = redacted
			}
		}
		entries = append(entries, ConfigExplainEntry{
			Path:        d.Path,
			Value:       displayVal,
			Source:      st.source,
			Location:    st.location,
			Type:        d.Type,
			Description: d.Description,
			Sensitive:   d.Sensitive,
		})
	}
	slices.SortFunc(entries, func(a, b ConfigExplainEntry) int {
		return strings.Compare(a.Path, b.Path)
	})

	return &ResolvedConfig{
		Config:  cfg,
		Store:   argosStore,
		Entries: entries,
		Sources: sources,
	}, nil
}

func resolveBootstrapStorage(
	current map[string]configLayerState,
	flags map[string]any,
	overrides map[string]any,
	aliasToPath map[string]string,
) (storageDriver, dsn string) {
	if v, ok := current["storage"].val.(string); ok {
		storageDriver = strings.ToLower(strings.TrimSpace(v))
	}
	if v, ok := current["dsn"].val.(string); ok {
		dsn = strings.TrimSpace(v)
	}
	applyBoot := func(m map[string]any) {
		for k, v := range flattenConfigMap(m) {
			canon, ok := canonicalizeKey(k, aliasToPath)
			if !ok {
				continue
			}
			switch canon {
			case "storage":
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					storageDriver = strings.ToLower(strings.TrimSpace(s))
				}
			case "dsn":
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					dsn = strings.TrimSpace(s)
				}
			}
		}
	}
	applyBoot(flags)
	applyBoot(overrides)
	if storageDriver == "cbs" && dsn == "" {
		dsn = cbsstore.DefaultDSN
	}
	return storageDriver, dsn
}

func canonicalizeKey(raw string, aliasToPath map[string]string) (string, bool) {
	k := strings.ToLower(strings.TrimSpace(raw))
	k = strings.ReplaceAll(k, "-", "_")
	if canon, ok := aliasToPath[k]; ok {
		return canon, true
	}
	return "", false
}

func flattenConfigMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	var walk func(prefix string, cur map[string]any)
	walk = func(prefix string, cur map[string]any) {
		for k, v := range cur {
			full := k
			if prefix != "" {
				full = prefix + "." + k
			}
			if sub, ok := v.(map[string]any); ok {
				walk(full, sub)
				continue
			}
			out[full] = v
		}
	}
	walk("", m)
	return out
}

func coerceFieldValue(def configFieldDef, raw any) (any, error) {
	if raw == nil {
		return cloneConfigValue(def.Default), nil
	}
	switch def.Type {
	case "string":
		switch v := raw.(type) {
		case string:
			return strings.TrimSpace(v), nil
		case fmt.Stringer:
			return strings.TrimSpace(v.String()), nil
		default:
			return strings.TrimSpace(fmt.Sprint(v)), nil
		}
	case "boolean":
		switch v := raw.(type) {
		case bool:
			return v, nil
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				return nil, fmt.Errorf("invalid boolean %q", v)
			}
			return b, nil
		default:
			return nil, fmt.Errorf("expected boolean, got %T", raw)
		}
	case "duration":
		switch v := raw.(type) {
		case time.Duration:
			if v <= 0 {
				return nil, errors.New("duration must be positive")
			}
			return v.String(), nil
		case string:
			d, err := time.ParseDuration(strings.TrimSpace(v))
			if err != nil {
				return nil, fmt.Errorf("invalid duration %q: %w", v, err)
			}
			if d <= 0 {
				return nil, errors.New("duration must be positive")
			}
			return d.String(), nil
		case int, int64, float64:
			d, err := argoscfg.ParseDuration(def.Path, raw)
			if err != nil {
				return nil, err
			}
			if d <= 0 {
				return nil, errors.New("duration must be positive")
			}
			return d.String(), nil
		default:
			return nil, fmt.Errorf("expected duration, got %T", raw)
		}
	case "array":
		switch v := raw.(type) {
		case []string:
			return cleanStringSlice(v), nil
		case []any:
			out := make([]string, 0, len(v))
			for _, item := range v {
				s := strings.TrimSpace(fmt.Sprint(item))
				if s != "" {
					out = append(out, s)
				}
			}
			return out, nil
		case string:
			trimmed := strings.TrimSpace(v)
			if trimmed == "" {
				return []string{}, nil
			}
			if strings.HasPrefix(trimmed, "[") {
				var parsed []string
				if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
					return cleanStringSlice(parsed), nil
				}
			}
			return cleanStringSlice(strings.Split(trimmed, ",")), nil
		default:
			return nil, fmt.Errorf("expected string list, got %T", raw)
		}
	default:
		return raw, nil
	}
}

func cleanStringSlice(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func cloneConfigValue(v any) any {
	if s, ok := v.([]string); ok {
		return slices.Clone(s)
	}
	return v
}

func maskExplainValue(typ string, val any) any {
	switch typ {
	case "array":
		list, _ := val.([]string)
		if len(list) == 0 {
			return []string{}
		}
		masked := make([]string, len(list))
		for i := range list {
			masked[i] = security.MaskSecret
		}
		return masked
	default:
		s, _ := val.(string)
		if strings.TrimSpace(s) == "" {
			return ""
		}
		return security.MaskSecret
	}
}

func buildTypedConfig(state map[string]configLayerState) (Config, error) {
	strVal := func(k string) string {
		s, _ := state[k].val.(string)
		return s
	}
	boolVal := func(k string) bool {
		b, _ := state[k].val.(bool)
		return b
	}
	sliceVal := func(k string) []string {
		s, _ := state[k].val.([]string)
		return slices.Clone(s)
	}

	storageDriver := strings.ToLower(strings.TrimSpace(strVal("storage")))
	if storageDriver == "" {
		storageDriver = "memory"
	}
	if storageDriver != "memory" && storageDriver != "cbs" {
		return Config{}, fmt.Errorf("unsupported storage driver %q (expected memory or cbs)", storageDriver)
	}

	gojaTO, err := time.ParseDuration(strVal("goja_timeout"))
	if err != nil || gojaTO <= 0 {
		return Config{}, fmt.Errorf("invalid goja_timeout %q", strVal("goja_timeout"))
	}

	return Config{
		Listen:             strVal("listen"),
		Storage:            storageDriver,
		DSN:                strVal("dsn"),
		SecretKeyFile:      strVal("secret_key_file"),
		PublicBaseURL:      strings.TrimRight(strVal("public_base_url"), "/"),
		DefaultLocale:      strVal("default_locale"),
		APIKeys:            sliceVal("api_keys"),
		RequireAPIAuth:     boolVal("require_api_auth"),
		EnableExternalAPI:  boolVal("enable_external_api"),
		EnableMCP:          boolVal("enable_mcp"),
		EnableBridgeWS:     boolVal("enable_bridge_ws"),
		WSListen:           strVal("ws_listen"),
		GojaTimeout:        gojaTO,
		TrustProxy:         boolVal("trust_proxy"),
		OAuthEnabled:       boolVal("oauth_enabled"),
		OAuthProvider:      strVal("oauth_provider"),
		OAuthIssuerURL:     strVal("oauth_issuer_url"),
		OAuthAuthURL:       strVal("oauth_auth_url"),
		OAuthTokenURL:      strVal("oauth_token_url"),
		OAuthUserInfoURL:   strVal("oauth_userinfo_url"),
		OAuthRedirectURL:   strVal("oauth_redirect_url"),
		OAuthClientID:      strVal("oauth_client_id"),
		OAuthClientSecret:  strVal("oauth_client_secret"),
		OAuthSessionSecret: strVal("oauth_session_secret"),
		OAuthScopes:        sliceVal("oauth_scopes"),
		OAuthAllowedUsers:  sliceVal("oauth_allowed_users"),
		OAuthAllowedDomain: sliceVal("oauth_allowed_domains"),
		OAuthCookieSecure:  boolVal("oauth_cookie_secure"),
	}, nil
}
