package wechatpersonal

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/provider/wechat_personal/internal/client"
	"github.com/eslizn/society/provider/wechat_personal/internal/driver"
	"github.com/eslizn/society/provider/wechat_personal/internal/storage/credential"
	"github.com/eslizn/society/provider/wechat_personal/internal/store"
)

// NativeStore persists encrypted native WeChat session state, sync cursors, and
// runtime contact/room snapshots without exposing internal packages.
type NativeStore = store.Store

// NewNativeMemoryStore returns an in-memory NativeStore for tests and ephemeral sessions.
func NewNativeMemoryStore() NativeStore {
	return store.NewMemoryStore()
}

// NewNativeLocalStore creates or opens an owner-only (0700) local directory NativeStore.
func NewNativeLocalStore(root string) (NativeStore, error) {
	return store.NewLocalStore(root)
}

// NativeKeyProvider supplies the 32-byte AES-256 key protecting persisted native credentials.
type NativeKeyProvider = credential.KeyProvider

// NativeKeyProviderFunc adapts a function into a NativeKeyProvider.
type NativeKeyProviderFunc = credential.KeyProviderFunc

// StaticKeyProvider wraps a fixed 32-byte AES-256 key into a NativeKeyProvider.
func StaticKeyProvider(key []byte) (NativeKeyProvider, error) {
	return credential.StaticKeyProvider(key)
}

// VoiceTranscoder converts non-SILK audio payloads (e.g. WAV/MP3/OGG) into SILK v3 bytes.
type VoiceTranscoder = driver.VoiceTranscoder

// NativeLoginPin pins an MMTLS server public key for the native WeChat transport.
type NativeLoginPin = client.Pin

// NativeBusinessPin pins a business certificate profile for the native WeChat transport.
type NativeBusinessPin = client.BusinessPin

// DefaultDeviceType returns the native Linux desktop device profile string for the current architecture.
func DefaultDeviceType() string {
	return client.DefaultDeviceType()
}

// DefaultComputerName returns a bounded default workstation name derived from os.Hostname
// (never reading environment variables).
func DefaultComputerName() string {
	name, err := os.Hostname()
	if err != nil {
		return "society-linux"
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "society-linux"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

// NativeTransportOptions configures the pure-Go native Linux PC WeChat protocol transport.
type NativeTransportOptions struct {
	LongHost             string
	ShortHost            string
	DeviceType           string
	ComputerName         string
	Timeout              time.Duration
	SendTimeout          time.Duration
	MediaTimeout         time.Duration
	SyncInterval         time.Duration
	HeartbeatInterval    time.Duration
	MaxFileBytes         int
	FreshLogin           bool
	DisablePersistence   bool
	DisableBootstrap     bool
	DisableSync          bool
	EnableLANLogin       bool
	DisableQRAutoRefresh bool
	MaxQRRefreshes       int
	Store                NativeStore
	KeyProvider          NativeKeyProvider
	VoiceTranscoder      VoiceTranscoder
	DialContext          func(ctx context.Context, network, address string) (net.Conn, error)
	HTTPClient           *http.Client
	Pins                 []NativeLoginPin
	BusinessPins         map[uint32]NativeBusinessPin
}

// NativeTransportConfig holds per-account configuration for NewNativeTransport.
type NativeTransportConfig struct {
	AccountID    string
	StateDir     string
	Now          func() time.Time
	PollInterval time.Duration
	NativeTransportOptions

	// Unexported test injection hooks.
	loginService      driver.LoginService
	initialSession    driver.AccountSession
	runtimeStateStore driver.RuntimeStateStore
	credStore         *credential.Store
}

// WithNativeStore configures the default NativeStore used by native-mode drivers.
func WithNativeStore(s NativeStore) FactoryOption {
	return func(f *Factory) {
		f.nativeOpts.Store = s
	}
}

// WithNativeKeyProvider configures the default NativeKeyProvider protecting persisted credentials.
func WithNativeKeyProvider(kp NativeKeyProvider) FactoryOption {
	return func(f *Factory) {
		f.nativeOpts.KeyProvider = kp
	}
}

// WithVoiceTranscoder configures an optional non-SILK to SILK v3 voice transcoder.
func WithVoiceTranscoder(vt VoiceTranscoder) FactoryOption {
	return func(f *Factory) {
		f.nativeOpts.VoiceTranscoder = vt
	}
}

// WithNativeTransportOptions configures default NativeTransportOptions for native-mode drivers.
func WithNativeTransportOptions(opts NativeTransportOptions) FactoryOption {
	return func(f *Factory) {
		f.nativeOpts = opts
	}
}

func parseEncryptionKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if len(trimmed) == credential.KeyBytes*2 {
		if b, err := hex.DecodeString(trimmed); err == nil && len(b) == credential.KeyBytes {
			return b, nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(trimmed); err == nil && len(b) == credential.KeyBytes {
			return b, nil
		}
	}
	return nil, domain.WrapError(
		domain.ErrInvalidArgument,
		"encryption_key must decode to exactly 32 bytes (64 hex chars or base64)",
		domain.WithRemediation("Provide a 32-byte AES-256 key encoded as 64 hex characters or base64, or omit encryption_key to auto-generate <state_dir>/ticket.key."),
	)
}
