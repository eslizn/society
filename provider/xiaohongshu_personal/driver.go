package xiaohongshupersonal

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

// Driver implements AccountDriver and 9 domain ports for xiaohongshu.personal_web.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedCollectionPort
	providerkit.UnimplementedInsightPort

	mu          sync.RWMutex
	xhsCfg      Config
	transport   Transport
	authMgr     *providerkit.AuthSessionManager
	qrID        string
	qrCode      string
	selfID      string
	selfProfile UserProfile
	authed      bool
}

var (
	_ provider.AccountDriver   = (*Driver)(nil)
	_ provider.AuthPort        = (*Driver)(nil)
	_ provider.EntityPort      = (*Driver)(nil)
	_ provider.RelationPort    = (*Driver)(nil)
	_ provider.ContentPort     = (*Driver)(nil)
	_ provider.RemoteDraftPort = (*Driver)(nil)
	_ provider.InteractionPort = (*Driver)(nil)
	_ provider.CollectionPort  = (*Driver)(nil)
	_ provider.MediaPort       = (*Driver)(nil)
	_ provider.InsightPort     = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, xhsCfg Config, host provider.HostServices, tr Transport) *Driver {
	if cfg.AccountID == "" {
		cfg.AccountID = "xiaohongshu-personal"
	}
	if cfg.Platform == "" {
		cfg.Platform = Platform
	}
	base := providerkit.NewDriverBase(cfg, host, desc, 64)
	initUID := strings.TrimSpace(xhsCfg.UserID)
	return &Driver{
		DriverBase:  base,
		xhsCfg:      xhsCfg,
		transport:   tr,
		authMgr:     providerkit.NewAuthSessionManager(cfg.AccountID, base.Now),
		selfID:      initUID,
		selfProfile: UserProfile{UserID: initUID},
	}
}

func (d *Driver) hasCred() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.xhsCfg.WebSession != "" || d.xhsCfg.Cookie != ""
}

func (d *Driver) gatewayReady() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.xhsCfg.DataGatewayURL != ""
}

func (d *Driver) desiredState() (domain.AccountStatus, domain.SessionTier, string) {
	d.mu.RLock()
	authed := d.authed
	gw := d.xhsCfg.DataGatewayURL != ""
	d.mu.RUnlock()
	if authed {
		return domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated"
	}
	if gw {
		return domain.AccountStatusOnline, domain.SessionTierGuestReadOnly, "data gateway read-only fallback active"
	}
	return domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "Xiaohongshu login (QR/SMS/Cookie) is required"
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("start xiaohongshu.personal_web", ctx.Err())
	}
	gen, started := d.MarkStarted(domain.AccountStatusStarting, domain.SessionTierAuthRequired, "starting")
	if !started {
		return nil
	}
	if d.hasCred() {
		ok, err := d.transport.CheckSession(ctx)
		if !d.IsActiveGen(gen) {
			return domain.WrapError(domain.ErrAccountNotReady, "xiaohongshu.personal_web stopped during start")
		}
		if err == nil && ok {
			var (
				resolvedSelfID string
				resolvedProf   UserProfile
			)
			if ht, okHT := d.transport.(*HTTPTransport); okHT {
				resolvedSelfID = strings.TrimSpace(ht.selfUserID())
				resolvedProf = ht.lastSelfProfile()
				if resolvedSelfID == "" {
					resolvedSelfID = strings.TrimSpace(resolvedProf.UserID)
				}
			}
			d.mu.Lock()
			prevUID := strings.TrimSpace(d.xhsCfg.UserID)
			d.authed = true
			if resolvedSelfID != "" {
				resolvedProf.UserID = defaultStr(strings.TrimSpace(resolvedProf.UserID), resolvedSelfID)
			}
			d.mergeSelfProfileLocked(resolvedProf)
			needPersistUID := resolvedSelfID != "" && prevUID != resolvedSelfID
			d.mu.Unlock()
			if needPersistUID {
				d.persistSession(ctx, map[string]any{"user_id": resolvedSelfID}, nil)
			}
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
		msg := "xiaohongshu session is not authenticated"
		if err != nil {
			msg = err.Error()
		}
		d.mu.Lock()
		d.authed = false
		d.mu.Unlock()
		if d.gatewayReady() {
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
		return wrapTransportError("stop xiaohongshu.personal_web", ctx.Err())
	}
	d.authMgr.Reset()
	d.MarkStopped("stopped")
	return nil
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	rep := d.BaseCapabilities(capability.AuthQR, capability.AuthCode, capability.AuthTicket)
	if rep.ActiveCaps.Len() == 0 {
		return rep
	}
	if d.SessionTier() == domain.SessionTierGuestReadOnly {
		allowed := gatewayReadOnlyCaps()
		reason := i18n.Text{
			Key:     "xiaohongshu.personal_web.cap.login_required_for_write",
			Literal: "Gateway read-only mode; submit a logged-in Xiaohongshu Cookie/web_session to enable write and personal capabilities",
		}
		for _, c := range rep.ActiveCaps.Slice() {
			if !allowed.Has(c) {
				rep.Disable(c, reason)
			}
		}
		rep.Notes = append(rep.Notes, i18n.Text{
			Key:     "xiaohongshu.personal_web.cap.tier_gateway",
			Literal: "Running in SessionTierGuestReadOnly via configured rnote.dev-compatible data_gateway_url",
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
	return domain.WrapError(domain.ErrAuthRequired, "xiaohongshu.personal_web requires authentication or data_gateway_url",
		domain.WithRemediation("call StartAuth/SubmitAuth with QR/SMS/Cookie or configure data_gateway_url"))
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
