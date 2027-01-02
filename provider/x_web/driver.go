package xweb

import (
	"bytes"
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

const maxCachedMediaEntries = 16

// Driver implements AccountDriver and 10 domain ports for unified x.web.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedEntityPort
	providerkit.UnimplementedMessagingPort
	providerkit.UnimplementedInteractionPort
	providerkit.UnimplementedCollectionPort
	providerkit.UnimplementedTaxonomyPort

	cfg        Config
	tr         *httpTransport
	authMgr    *providerkit.AuthSessionManager
	customHTTP bool

	mediaMu    sync.Mutex
	mediaCache map[string][]byte
	mediaOrder []string
}

var (
	_ provider.AccountDriver   = (*Driver)(nil)
	_ provider.AuthPort        = (*Driver)(nil)
	_ provider.EntityPort      = (*Driver)(nil)
	_ provider.RelationPort    = (*Driver)(nil)
	_ provider.MessagingPort   = (*Driver)(nil)
	_ provider.ContentPort     = (*Driver)(nil)
	_ provider.InteractionPort = (*Driver)(nil)
	_ provider.CollectionPort  = (*Driver)(nil)
	_ provider.TaxonomyPort    = (*Driver)(nil)
	_ provider.MediaPort       = (*Driver)(nil)
	_ provider.InsightPort     = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, acctCfg provider.AccountConfig, parsed Config, host provider.HostServices, tr *httpTransport, customHTTP bool) *Driver {
	if acctCfg.AccountID == "" {
		acctCfg.AccountID = "x-web"
	}
	if acctCfg.Platform == "" {
		acctCfg.Platform = Platform
	}
	if parsed.GuestOnly {
		_ = tr.ClearCredentials(context.Background())
	}
	return &Driver{
		DriverBase: providerkit.NewDriverBase(acctCfg, host, desc, 128),
		cfg:        parsed,
		tr:         tr,
		authMgr:    providerkit.NewAuthSessionManager(acctCfg.AccountID, host.Now),
		customHTTP: customHTTP,
	}
}

func (d *Driver) safeMediaClient() *http.Client {
	if d.customHTTP {
		return d.tr.client
	}
	return nil
}

func (d *Driver) cacheMediaBytes(mediaID string, data []byte) {
	if mediaID == "" || len(data) == 0 {
		return
	}
	cp := bytes.Clone(data)
	d.mediaMu.Lock()
	defer d.mediaMu.Unlock()
	if d.mediaCache == nil {
		d.mediaCache = make(map[string][]byte, maxCachedMediaEntries)
	}
	if _, exists := d.mediaCache[mediaID]; exists {
		d.mediaCache[mediaID] = cp
		if idx := slices.Index(d.mediaOrder, mediaID); idx >= 0 {
			d.mediaOrder = append(d.mediaOrder[:idx], d.mediaOrder[idx+1:]...)
		}
		d.mediaOrder = append(d.mediaOrder, mediaID)
		return
	}
	for len(d.mediaOrder) >= maxCachedMediaEntries {
		evict := d.mediaOrder[0]
		d.mediaOrder = d.mediaOrder[1:]
		delete(d.mediaCache, evict)
	}
	d.mediaCache[mediaID] = cp
	d.mediaOrder = append(d.mediaOrder, mediaID)
}

func (d *Driver) cachedMediaBytes(mediaID string) ([]byte, bool) {
	if mediaID == "" {
		return nil, false
	}
	d.mediaMu.Lock()
	defer d.mediaMu.Unlock()
	b, ok := d.mediaCache[mediaID]
	if !ok || len(b) == 0 {
		return nil, false
	}
	return bytes.Clone(b), true
}

func (d *Driver) clearMediaCache() {
	d.mediaMu.Lock()
	clear(d.mediaCache)
	d.mediaOrder = nil
	d.mediaMu.Unlock()
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError(ctx.Err())
	}
	status, tier, msg := d.desiredState()
	_, _ = d.MarkStarted(status, tier, msg)
	return nil
}

func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError(ctx.Err())
	}
	d.authMgr.Reset()
	d.clearMediaCache()
	d.MarkStopped("stopped")
	return nil
}

func (d *Driver) desiredState() (domain.AccountStatus, domain.SessionTier, string) {
	if d.cfg.GuestOnly {
		return domain.AccountStatusOnline, domain.SessionTierGuestReadOnly, "guest-only read-only mode"
	}
	if d.tr.HasAuthTicket() {
		return domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated"
	}
	if d.cfg.AllowGuestFallback {
		return domain.AccountStatusOnline, domain.SessionTierGuestReadOnly, "guest read-only fallback active"
	}
	return domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "X auth_token and ct0 required"
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	rep := d.BaseCapabilities(capability.AuthTicket)
	if rep.ActiveCaps.Len() == 0 {
		return rep
	}
	tier := d.SessionTier()
	if tier == domain.SessionTierGuestReadOnly {
		allowed := guestReadOnlyCaps(!d.cfg.GuestOnly)
		reason := i18n.Text{
			Key:     "x.capability.guest_readonly",
			Literal: "Authenticated X session credentials (auth_token and ct0) required",
		}
		if d.cfg.GuestOnly {
			reason = i18n.Text{
				Key:     "x.capability.guest_only",
				Literal: "Account is locked to guest_only read-only mode",
			}
		}
		for _, c := range rep.ActiveCaps.Slice() {
			if !allowed.Has(c) {
				rep.Disable(c, reason)
			}
		}
		rep.Notes = append(rep.Notes, i18n.Text{
			Key:     "x.capability.tier_guest",
			Literal: "Running in SessionTierGuestReadOnly via X public guest GraphQL endpoints",
		})
	}
	return rep
}

func (d *Driver) persistSession(ctx context.Context, patch map[string]any, clearKeys []string) {
	if d.Host().PersistSessionConfig != nil {
		_ = d.Host().PersistSessionConfig(ctx, patch, clearKeys)
	}
}

func (d *Driver) refreshTier(msg string) {
	status, tier, fallbackMsg := d.desiredState()
	if strings.TrimSpace(msg) == "" {
		msg = fallbackMsg
	}
	d.SetState(status, tier, msg)
}
