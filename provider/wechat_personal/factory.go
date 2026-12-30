package wechatpersonal

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

const (
	// ProviderType is the canonical Society v2 provider identifier.
	ProviderType = "wechat.personal"
	// Platform is the canonical platform name shared with wechat.oa.
	Platform = "wechat"
)

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "state_dir": {
      "type": "string",
      "title": "Native State Directory",
      "description": "Owner-only directory for encrypted native session credentials, sync cursors, and runtime caches"
    },
    "encryption_key": {
      "type": "string",
      "title": "Credential Encryption Key",
      "description": "Optional 32-byte AES-256 key (64 hex chars or base64) used to encrypt persisted native credentials",
      "secret": true
    },
    "computer_name": {
      "type": "string",
      "title": "Computer Name",
      "description": "Display name shown on the phone during native QR login confirmation"
    },
    "device_type": {
      "type": "string",
      "title": "Device Type",
      "description": "Native desktop device profile string (defaults to host architecture UnifiedPCLinux profile)"
    },
    "fresh_login": {
      "type": "boolean",
      "title": "Force Fresh Login",
      "description": "Skip recovering saved native credentials on start and require a fresh QR login",
      "default": false
    },
    "disable_persistence": {
      "type": "boolean",
      "title": "Disable Persistence",
      "description": "Disable persisting native credentials, sync cursors, and runtime inventory snapshots",
      "default": false
    },
    "disable_bootstrap": {
      "type": "boolean",
      "title": "Disable Contact Bootstrap",
      "description": "Skip initial online contact/room bootstrap hydration on native session start",
      "default": false
    },
    "disable_sync": {
      "type": "boolean",
      "title": "Disable Background Sync",
      "description": "Disable the background native NewSync and long-link push loop",
      "default": false
    },
    "enable_lan_login": {
      "type": "boolean",
      "title": "Enable LAN Risk Challenge",
      "description": "Allow temporary local LAN TCP listener for WeChat phone risk-check verification during login",
      "default": false
    },
    "disable_qr_auto_refresh": {
      "type": "boolean",
      "title": "Disable QR Auto-Refresh",
      "description": "Stop automatically refreshing expired login QR codes",
      "default": false
    },
    "max_qr_refreshes": {
      "type": "integer",
      "title": "Max QR Refreshes",
      "description": "Maximum number of automatic QR code refreshes during a single login attempt"
    },
    "max_file_bytes": {
      "type": "integer",
      "title": "Max Outgoing File Bytes",
      "description": "Maximum outgoing file upload size in bytes (capped at 512 MiB)"
    },
    "long_host": {
      "type": "string",
      "title": "Long-Link Host",
      "description": "Optional override for the native MMTLS long-link host (default long.weixin.qq.com)"
    },
    "short_host": {
      "type": "string",
      "title": "Short-Link Host",
      "description": "Optional override for the native MMTLS short-link host (default short.weixin.qq.com)"
    }
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{
		Key:         "wechat.pat_target",
		Scope:       "message",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.pat_target", Literal: "Pat Target User ID"},
		Description: i18n.Text{Key: "wechat.extra.pat_target_desc", Literal: "Target user ID for a WeChat pat (tickle) message"},
	},
	{
		Key:         "wechat.group_note",
		Scope:       "message",
		Type:        "boolean",
		Title:       i18n.Text{Key: "wechat.extra.group_note", Literal: "Group Note (Solitaire)"},
		Description: i18n.Text{Key: "wechat.extra.group_note_desc", Literal: "Format outgoing message as a WeChat group note"},
	},
	{
		Key:         "wechat.url",
		Scope:       "message",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.url", Literal: "Shared Link URL"},
		Description: i18n.Text{Key: "wechat.extra.url_desc", Literal: "Target HTTP/HTTPS URL for a shared link card message"},
	},
	{
		Key:         "wechat.title",
		Scope:       "message",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.title", Literal: "Card Title"},
		Description: i18n.Text{Key: "wechat.extra.title_desc", Literal: "Title for a shared link card or rich message"},
	},
	{
		Key:         "wechat.description",
		Scope:       "message",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.description", Literal: "Card Description"},
		Description: i18n.Text{Key: "wechat.extra.description_desc", Literal: "Description summary for a shared link card"},
	},
	{
		Key:         "wechat.thumbnail_url",
		Scope:       "message",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.thumbnail_url", Literal: "Card Thumbnail URL"},
		Description: i18n.Text{Key: "wechat.extra.thumbnail_url_desc", Literal: "Optional HTTP/HTTPS thumbnail URL for a shared link card"},
	},
	{
		Key:         "wechat.contact_id",
		Scope:       "message",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.contact_id", Literal: "Shared Contact ID"},
		Description: i18n.Text{Key: "wechat.extra.contact_id_desc", Literal: "Username of the contact to share in a type-42 contact card message"},
	},
	{
		Key:         "wechat.latitude",
		Scope:       "message",
		Type:        "number",
		Title:       i18n.Text{Key: "wechat.extra.latitude", Literal: "Location Latitude"},
		Description: i18n.Text{Key: "wechat.extra.latitude_desc", Literal: "Latitude (-90..90) for a static location message"},
	},
	{
		Key:         "wechat.longitude",
		Scope:       "message",
		Type:        "number",
		Title:       i18n.Text{Key: "wechat.extra.longitude", Literal: "Location Longitude"},
		Description: i18n.Text{Key: "wechat.extra.longitude_desc", Literal: "Longitude (-180..180) for a static location message"},
	},
	{
		Key:         "wechat.location_name",
		Scope:       "message",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.location_name", Literal: "Location Name"},
		Description: i18n.Text{Key: "wechat.extra.location_name_desc", Literal: "POI name for a static location message"},
	},
	{
		Key:         "wechat.address",
		Scope:       "message",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.address", Literal: "Location Address"},
		Description: i18n.Text{Key: "wechat.extra.address_desc", Literal: "Human-readable address label for a static location message"},
	},
	{
		Key:         "wechat.location_scale",
		Scope:       "message",
		Type:        "integer",
		Title:       i18n.Text{Key: "wechat.extra.location_scale", Literal: "Location Map Scale"},
		Description: i18n.Text{Key: "wechat.extra.location_scale_desc", Literal: "Optional map zoom scale for a static location message (default 15)"},
	},
	{
		Key:         "wechat.play_seconds",
		Scope:       "message",
		Type:        "integer",
		Title:       i18n.Text{Key: "wechat.extra.play_seconds", Literal: "Video Play Seconds"},
		Description: i18n.Text{Key: "wechat.extra.play_seconds_desc", Literal: "Optional duration metadata in seconds for video messages"},
	},
	{
		Key:         "wechat.duration_ms",
		Scope:       "message",
		Type:        "integer",
		Title:       i18n.Text{Key: "wechat.extra.duration_ms", Literal: "Voice Duration (ms)"},
		Description: i18n.Text{Key: "wechat.extra.duration_ms_desc", Literal: "Optional duration metadata in milliseconds for voice messages"},
	},
	{
		Key:         "wechat.image_quality",
		Scope:       "media",
		Type:        "string",
		Enum:        []any{"thumbnail", "standard", "hd", "original", "best"},
		Title:       i18n.Text{Key: "wechat.extra.image_quality", Literal: "Image Download Quality"},
		Description: i18n.Text{Key: "wechat.extra.image_quality_desc", Literal: "Preferred image variant when downloading native WeChat image messages"},
	},
	{
		Key:         "wechat.label_names",
		Scope:       "entity",
		Type:        "array",
		Title:       i18n.Text{Key: "wechat.extra.label_names", Literal: "Contact Label Names"},
		Description: i18n.Text{Key: "wechat.extra.label_names_desc", Literal: "Assign contact labels by name during UpdateEntity"},
	},
	{
		Key:         "wechat.auto_create_labels",
		Scope:       "entity",
		Type:        "boolean",
		Title:       i18n.Text{Key: "wechat.extra.auto_create_labels", Literal: "Auto-Create Missing Labels"},
		Description: i18n.Text{Key: "wechat.extra.auto_create_labels_desc", Literal: "Create missing labels when referenced in wechat.label_names"},
	},
	{
		Key:         "wechat.remove_label_ids",
		Scope:       "entity",
		Type:        "array",
		Title:       i18n.Text{Key: "wechat.extra.remove_label_ids", Literal: "Remove Contact Label IDs"},
		Description: i18n.Text{Key: "wechat.extra.remove_label_ids_desc", Literal: "Numeric WeChat label IDs to remove during UpdateEntity"},
	},
	{
		Key:         "wechat.admin_ids",
		Scope:       "room",
		Type:        "array",
		Title:       i18n.Text{Key: "wechat.extra.admin_ids", Literal: "Room Administrator IDs"},
		Description: i18n.Text{Key: "wechat.extra.admin_ids_desc", Literal: "Administrator user IDs reported for a WeChat group room"},
	},
}

// StaticCaps returns the 27 flat capabilities backed by the pure-Go native
// Linux PC WeChat protocol stack across 8 domain ports.
func StaticCaps() capability.Set {
	caps := capability.NewSet()
	for c, ok := range nativeActiveCaps {
		if ok {
			caps.Add(c)
		}
	}
	return caps
}

// FactoryOption customizes a Factory.
type FactoryOption func(*Factory)

// WithTransportFactory injects a custom *NativeTransport constructor per driver (for tests).
func WithTransportFactory(fn func(cfg provider.AccountConfig) *NativeTransport) FactoryOption {
	return func(f *Factory) {
		f.transportFactory = fn
	}
}

// WithPollInterval configures auth polling cadence.
func WithPollInterval(interval time.Duration) FactoryOption {
	return func(f *Factory) {
		f.pollInterval = interval
	}
}

// Factory implements provider.ProviderFactory for pure-Go native wechat.personal.
type Factory struct {
	transportFactory func(cfg provider.AccountConfig) *NativeTransport
	pollInterval     time.Duration
	nativeOpts       NativeTransportOptions
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory constructs a ProviderFactory for wechat.personal.
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor publishes static metadata, ConfigSchema, and capabilities for wechat.personal.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelPrivate,
		AccountKind:   provider.AccountKindPersonal,
		DisplayName:   "WeChat Personal (Native Protocol)",
		Description:   "Pure-Go native Linux PC WeChat MMTLS protocol adapter (no external daemon)",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		AuthMethods: []provider.AuthMethodSpec{
			{
				Method:      domain.AuthMethodQR,
				Default:     true,
				Title:       i18n.Text{Key: "wechat.auth.qr.title", Literal: "WeChat Native QR Login"},
				Description: i18n.Text{Key: "wechat.auth.qr.desc", Literal: "Scan QR code with mobile WeChat; native MMTLS ECDH auto-refresh supported"},
			},
		},
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:  true,
			MaxUploadBytes: defaultNativeMaxFileBytes,
		},
		ConfigSchema: slices.Clone(configSchema),
		ExtraSchemas: slices.Clone(extraSchemas),
	}
}

func configString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func configBoolSet(m map[string]any, key string) (bool, bool) {
	if m == nil {
		return false, false
	}
	v, ok := m[key].(bool)
	return v, ok
}

func configInt(m map[string]any, key string) (int, bool) {
	if m == nil {
		return 0, false
	}
	switch v := m[key].(type) {
	case int:
		return v, true
	case int32:
		return int(v), true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n, true
		}
	}
	return 0, false
}

// NewDriver constructs an AccountDriver backed solely by NativeTransport.
func (f *Factory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if cfg.AccountID == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "account_id is required")
	}
	nowFn := host.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	var tr *NativeTransport
	if f.transportFactory != nil {
		tr = f.transportFactory(cfg)
	} else {
		opts := f.nativeOpts
		if v := configString(cfg.Config, "long_host"); v != "" {
			opts.LongHost = v
		}
		if v := configString(cfg.Config, "short_host"); v != "" {
			opts.ShortHost = v
		}
		if v := configString(cfg.Config, "device_type"); v != "" {
			opts.DeviceType = v
		}
		if v := configString(cfg.Config, "computer_name"); v != "" {
			opts.ComputerName = v
		}
		if b, ok := configBoolSet(cfg.Config, "fresh_login"); ok {
			opts.FreshLogin = b
		}
		if b, ok := configBoolSet(cfg.Config, "disable_persistence"); ok {
			opts.DisablePersistence = b
		}
		if b, ok := configBoolSet(cfg.Config, "disable_bootstrap"); ok {
			opts.DisableBootstrap = b
		}
		if b, ok := configBoolSet(cfg.Config, "disable_sync"); ok {
			opts.DisableSync = b
		}
		if b, ok := configBoolSet(cfg.Config, "enable_lan_login"); ok {
			opts.EnableLANLogin = b
		}
		if b, ok := configBoolSet(cfg.Config, "disable_qr_auto_refresh"); ok {
			opts.DisableQRAutoRefresh = b
		}
		if n, ok := configInt(cfg.Config, "max_qr_refreshes"); ok {
			opts.MaxQRRefreshes = n
		}
		if n, ok := configInt(cfg.Config, "max_file_bytes"); ok {
			opts.MaxFileBytes = n
		}
		if rawKey := configString(cfg.Config, "encryption_key"); rawKey != "" {
			keyBytes, err := parseEncryptionKey(rawKey)
			if err != nil {
				return nil, err
			}
			kp, err := StaticKeyProvider(keyBytes)
			for i := range keyBytes {
				keyBytes[i] = 0
			}
			if err != nil {
				return nil, domain.WrapError(domain.ErrInvalidArgument, err.Error())
			}
			opts.KeyProvider = kp
		}
		var err error
		tr, err = NewNativeTransport(NativeTransportConfig{
			AccountID:              cfg.AccountID,
			StateDir:               configString(cfg.Config, "state_dir"),
			Now:                    nowFn,
			PollInterval:           f.pollInterval,
			NativeTransportOptions: opts,
		})
		if err != nil {
			return nil, err
		}
	}

	drv := newDriver(cfg, host, tr, f.Descriptor())
	drv.pollInterval = f.pollInterval
	return drv, nil
}
