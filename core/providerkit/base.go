// Package providerkit provides zero-dependency shared infrastructure for
// Society platform providers: DriverBase lifecycle management, embeddable
// Unimplemented* port bases, OAuth2Manager (PKCE + singleflight refresh),
// CookieSession, QRPollLoop, HTTPX (Proxy: nil + SSRF-safe fetch + error mapping),
// and LayeredSession read-only fallback tracking.
package providerkit

import (
	"context"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

// DriverBase encapsulates thread-safe lifecycle state, lifeGen invalidation,
// SessionTier tracking, event emission, and capability report assembly for drivers.
type DriverBase struct {
	cfg  provider.AccountConfig
	host provider.HostServices
	desc provider.ProviderDescriptor
	now  func() time.Time

	mu          sync.RWMutex
	lifeGen     uint64
	started     bool
	stopped     bool
	status      domain.AccountStatus
	sessionTier domain.SessionTier
	statusMsg   string
	events      chan domain.EventEnvelope
}

// NewDriverBase constructs a DriverBase in AccountStatusStopped with a buffered event channel.
func NewDriverBase(cfg provider.AccountConfig, host provider.HostServices, desc provider.ProviderDescriptor, bufSize int) *DriverBase {
	if bufSize <= 0 {
		bufSize = 128
	}
	nowFn := host.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &DriverBase{
		cfg:    cfg,
		host:   host,
		desc:   desc,
		now:    nowFn,
		status: domain.AccountStatusStopped,
		events: make(chan domain.EventEnvelope, bufSize),
	}
}

// Config returns the driver's AccountConfig.
func (b *DriverBase) Config() provider.AccountConfig { return b.cfg }

// Host returns the injected HostServices.
func (b *DriverBase) Host() provider.HostServices { return b.host }

// Descriptor returns the static ProviderDescriptor.
func (b *DriverBase) Descriptor() provider.ProviderDescriptor { return b.desc }

// Now returns the current clock time.
func (b *DriverBase) Now() time.Time { return b.now().UTC() }

// Events returns the buffered inbound event channel consumed by core/engine.
func (b *DriverBase) Events() <-chan domain.EventEnvelope { return b.events }

// MarkStarted marks the driver started and returns its new lifecycle generation.
// Returns (gen, false) if already started and not stopped.
func (b *DriverBase) MarkStarted(initialStatus domain.AccountStatus, tier domain.SessionTier, msg string) (uint64, bool) {
	b.mu.Lock()
	if b.started && !b.stopped {
		gen := b.lifeGen
		b.mu.Unlock()
		return gen, false
	}
	b.lifeGen++
	gen := b.lifeGen
	b.started = true
	b.stopped = false
	if initialStatus == domain.AccountStatusUnspecified {
		initialStatus = domain.AccountStatusOnline
	}
	b.status = initialStatus
	b.sessionTier = tier
	b.statusMsg = msg
	b.mu.Unlock()
	b.NotifyCapabilitiesChanged()
	return gen, true
}

// MarkStopped transitions the driver to AccountStatusStopped and bumps lifeGen.
func (b *DriverBase) MarkStopped(msg string) bool {
	b.mu.Lock()
	if b.stopped && !b.started {
		b.mu.Unlock()
		return false
	}
	b.lifeGen++
	b.started = false
	b.stopped = true
	b.status = domain.AccountStatusStopped
	b.statusMsg = msg
	b.mu.Unlock()
	b.NotifyCapabilitiesChanged()
	return true
}

// Generation returns the current lifecycle generation counter.
func (b *DriverBase) Generation() uint64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.lifeGen
}

// IsActiveGen reports whether gen matches the current running lifecycle generation.
func (b *DriverBase) IsActiveGen(gen uint64) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.started && !b.stopped && b.lifeGen == gen
}

// RequireStarted returns ErrAccountNotReady when the driver is not running.
func (b *DriverBase) RequireStarted() error {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if !b.started || b.stopped {
		return domain.WrapError(domain.ErrAccountNotReady, b.desc.Type+" driver is not started")
	}
	return nil
}

// RequireAuthenticated verifies that the driver is started and in SessionTierAuthenticated
// (or unspecified when running as Online with non-guest credentials).
func (b *DriverBase) RequireAuthenticated() error {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if !b.started || b.stopped {
		return domain.WrapError(domain.ErrAccountNotReady, b.desc.Type+" driver is not started")
	}
	if b.status == domain.AccountStatusAuthRequired || b.sessionTier == domain.SessionTierAuthRequired || b.sessionTier == domain.SessionTierGuestReadOnly {
		return domain.WrapError(domain.ErrAuthRequired, b.desc.Type+" requires authenticated credentials")
	}
	return nil
}

// RequireReadable verifies that the driver is started and operational for reads
// (either authenticated or SessionTierGuestReadOnly).
func (b *DriverBase) RequireReadable() error {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if !b.started || b.stopped {
		return domain.WrapError(domain.ErrAccountNotReady, b.desc.Type+" driver is not started")
	}
	if b.status == domain.AccountStatusAuthRequired || b.sessionTier == domain.SessionTierAuthRequired {
		return domain.WrapError(domain.ErrAuthRequired, b.desc.Type+" requires authentication or fallback gateway")
	}
	return nil
}

// SetState updates status, SessionTier, and status message, notifying engine if changed.
func (b *DriverBase) SetState(status domain.AccountStatus, tier domain.SessionTier, msg string) {
	b.mu.Lock()
	changed := b.status != status || b.sessionTier != tier
	b.status = status
	b.sessionTier = tier
	b.statusMsg = msg
	b.mu.Unlock()
	if changed {
		b.NotifyCapabilitiesChanged()
		if b.host.NotifyStateChanged != nil {
			b.host.NotifyStateChanged()
		}
	}
}

// SessionTier returns the current live SessionTier.
func (b *DriverBase) SessionTier() domain.SessionTier {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.sessionTier
}

// Status returns the current AccountStatus.
func (b *DriverBase) Status() domain.AccountStatus {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.status
}

// Health builds a HealthReport snapshot from the current state.
func (b *DriverBase) Health(context.Context) provider.HealthReport {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return provider.HealthReport{
		Status:      b.status,
		SessionTier: b.sessionTier,
		Message:     b.statusMsg,
		CheckedAt:   b.now().UTC(),
	}
}

// BaseCapabilities constructs a capability.Report starting from StaticCaps and
// disabling capabilities automatically when stopped or auth-required.
func (b *DriverBase) BaseCapabilities(allowedWhileAuthReq ...capability.Cap) capability.Report {
	rep := capability.NewReport(b.desc.StaticCaps.Slice()...)
	b.mu.RLock()
	started := b.started
	stopped := b.stopped
	status := b.status
	tier := b.sessionTier
	b.mu.RUnlock()

	if !started || stopped || status == domain.AccountStatusStopped || status == domain.AccountStatusError {
		reason := i18n.Text{Key: "provider.cap.stopped", Literal: b.desc.Type + " driver is stopped"}
		if status == domain.AccountStatusError {
			reason = i18n.Text{Key: "provider.cap.error", Literal: b.desc.Type + " driver is in error state"}
		}
		for _, c := range rep.ActiveCaps.Slice() {
			rep.Disable(c, reason)
		}
		return rep
	}
	if status == domain.AccountStatusAuthRequired || tier == domain.SessionTierAuthRequired {
		keep := capability.NewSet(allowedWhileAuthReq...)
		keep.Add(capability.RuntimeOfficialAPI, capability.RuntimeBotAPI, capability.RuntimeMTProto, capability.RuntimeNativeProtocol, capability.RuntimePrivateWeb)
		reason := i18n.Text{Key: "provider.cap.auth_required", Literal: b.desc.Type + " authentication required"}
		for _, c := range rep.ActiveCaps.Slice() {
			if !keep.Has(c) {
				rep.Disable(c, reason)
			}
		}
	}
	return rep
}

// Emit non-blockingly pushes ev onto the driver's event channel, falling back
// to HostServices.EmitEvent only when explicitly requested via EmitSync.
func (b *DriverBase) Emit(ev domain.EventEnvelope) bool {
	if ev.AccountID == "" {
		ev.AccountID = b.cfg.AccountID
	}
	if ev.Platform == "" {
		ev.Platform = b.desc.Platform
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = b.Now()
	}
	select {
	case b.events <- ev:
		return true
	default:
		if b.host.Logger != nil {
			b.host.Logger.Warn("driver dropped event due to full buffer", "provider", b.desc.Type, "topic", ev.Topic)
		}
		return false
	}
}

// EmitSync delivers ev directly to HostServices.EmitEvent when configured,
// otherwise falls back to Emit.
func (b *DriverBase) EmitSync(ctx context.Context, ev domain.EventEnvelope) error {
	if ev.AccountID == "" {
		ev.AccountID = b.cfg.AccountID
	}
	if ev.Platform == "" {
		ev.Platform = b.desc.Platform
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = b.Now()
	}
	if b.host.EmitEvent != nil {
		return b.host.EmitEvent(ctx, ev)
	}
	b.Emit(ev)
	return nil
}

// NotifyCapabilitiesChanged triggers Engine capability cache invalidation if wired.
func (b *DriverBase) NotifyCapabilitiesChanged() {
	if b.host.NotifyCapabilitiesChanged != nil {
		b.host.NotifyCapabilitiesChanged()
	}
}
