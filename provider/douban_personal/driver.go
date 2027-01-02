package doubanpersonal

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// Driver implements AccountDriver and 11 orthogonal domain ports for douban.personal_web.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedRoomPort
	providerkit.UnimplementedMessagingPort
	providerkit.UnimplementedCollectionPort
	providerkit.UnimplementedTaxonomyPort

	mu        sync.RWMutex
	dbCfg     Config
	transport *HTTPTransport
	authMgr   *providerkit.AuthSessionManager
	qrCode    string
	authed    bool
}

var (
	_ provider.AccountDriver   = (*Driver)(nil)
	_ provider.AuthPort        = (*Driver)(nil)
	_ provider.EntityPort      = (*Driver)(nil)
	_ provider.RelationPort    = (*Driver)(nil)
	_ provider.RoomPort        = (*Driver)(nil)
	_ provider.MessagingPort   = (*Driver)(nil)
	_ provider.ContentPort     = (*Driver)(nil)
	_ provider.InteractionPort = (*Driver)(nil)
	_ provider.CollectionPort  = (*Driver)(nil)
	_ provider.TaxonomyPort    = (*Driver)(nil)
	_ provider.MediaPort       = (*Driver)(nil)
	_ provider.InsightPort     = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, dbCfg Config, host provider.HostServices, tr *HTTPTransport) *Driver {
	if cfg.AccountID == "" {
		cfg.AccountID = "douban-personal"
	}
	if cfg.Platform == "" {
		cfg.Platform = Platform
	}
	base := providerkit.NewDriverBase(cfg, host, desc, 64)
	return &Driver{
		DriverBase: base,
		dbCfg:      dbCfg,
		transport:  tr,
		authMgr:    providerkit.NewAuthSessionManager(cfg.AccountID, base.Now),
	}
}

func (d *Driver) hasCred() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.dbCfg.DBCL2 != "" {
		return true
	}
	return d.dbCfg.Cookie != "" && parseCookieHeader(d.dbCfg.Cookie)["dbcl2"] != ""
}

func (d *Driver) anonEnabled() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.dbCfg.AllowAnonymousFallback
}

func (d *Driver) desiredState() (domain.AccountStatus, domain.SessionTier, string) {
	d.mu.RLock()
	authed := d.authed
	anon := d.dbCfg.AllowAnonymousFallback
	d.mu.RUnlock()
	if authed {
		return domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated"
	}
	if anon {
		return domain.AccountStatusOnline, domain.SessionTierGuestReadOnly, "anonymous read-only fallback active"
	}
	return domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "Douban login (QR or dbcl2 cookie ticket) is required"
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return providerkit.MapTransportError(ctx.Err())
	}
	gen, started := d.MarkStarted(domain.AccountStatusStarting, domain.SessionTierAuthRequired, "starting")
	if !started {
		return nil
	}
	if d.hasCred() {
		ok, err := d.transport.CheckSession(ctx)
		if !d.IsActiveGen(gen) {
			return domain.WrapError(domain.ErrAccountNotReady, "douban.personal_web stopped during start")
		}
		if err == nil && ok {
			snap := d.transport.SessionSnapshot()
			d.mu.Lock()
			d.authed = true
			if snap.UID != "" {
				d.dbCfg.UID = snap.UID
			}
			if snap.CK != "" {
				d.dbCfg.CK = snap.CK
			}
			if snap.BID != "" {
				d.dbCfg.BID = snap.BID
			}
			d.mu.Unlock()
			d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated")
			return nil
		}
		if err != nil && !errors.Is(err, domain.ErrAuthRequired) {
			d.mu.Lock()
			d.authed = false
			d.mu.Unlock()
			d.MarkStopped(err.Error())
			return err
		}
		msg := "douban session is not authenticated"
		if err != nil {
			msg = err.Error()
		}
		d.mu.Lock()
		d.authed = false
		d.mu.Unlock()
		if d.anonEnabled() {
			d.transport.ClearSession()
			d.SetState(domain.AccountStatusOnline, domain.SessionTierGuestReadOnly, msg)
			return nil
		}
		d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, msg)
		return nil
	}
	d.refreshTier("")
	return nil
}

func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return providerkit.MapTransportError(ctx.Err())
	}
	d.authMgr.Reset()
	d.MarkStopped("stopped")
	return nil
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	rep := d.BaseCapabilities(capability.AuthQR, capability.AuthTicket)
	if rep.ActiveCaps.Len() == 0 {
		return rep
	}
	if d.SessionTier() == domain.SessionTierGuestReadOnly {
		allowed := anonymousActiveCaps()
		reason := i18n.Text{
			Key:     "douban.personal_web.cap.login_required",
			Literal: "Anonymous read-only mode; sign in via Douban QR code or submit dbcl2/ck cookies to enable personal and write capabilities",
		}
		for _, c := range rep.ActiveCaps.Slice() {
			if !allowed.Has(c) {
				rep.Disable(c, reason)
			}
		}
		rep.Notes = append(rep.Notes, i18n.Text{
			Key:     "douban.personal_web.cap.tier_anonymous",
			Literal: "Running in SessionTierGuestReadOnly with anonymous bid cookie via Rexxar/Frodo endpoints",
		})
	}
	return rep
}

func (d *Driver) requireReadable() error {
	if err := d.RequireStarted(); err != nil {
		return err
	}
	tier := d.SessionTier()
	if tier == domain.SessionTierAuthenticated || tier == domain.SessionTierGuestReadOnly {
		return nil
	}
	return domain.WrapError(domain.ErrAuthRequired, "douban.personal_web requires authentication or allow_anonymous_fallback",
		domain.WithRemediation("scan the Douban QR code, submit a dbcl2/ck ticket, or set allow_anonymous_fallback=true"))
}

func (d *Driver) requireAuthed() error {
	if err := d.RequireStarted(); err != nil {
		return err
	}
	if d.SessionTier() == domain.SessionTierAuthenticated {
		return nil
	}
	return domain.WrapError(domain.ErrAuthRequired, "douban.personal_web operation requires an authenticated Douban session",
		domain.WithRemediation("call StartAuth(qr) or SubmitAuth with a logged-in dbcl2/ck ticket"))
}

func (d *Driver) refreshTier(msg string) {
	status, tier, fallbackMsg := d.desiredState()
	if strings.TrimSpace(msg) == "" {
		msg = fallbackMsg
	}
	d.SetState(status, tier, msg)
}

func (d *Driver) persistSession(ctx context.Context, patch map[string]any, clearKeys []string) {
	if d.Host().PersistSessionConfig != nil {
		_ = d.Host().PersistSessionConfig(ctx, patch, clearKeys)
	}
}
