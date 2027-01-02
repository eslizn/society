package xueqiupersonal

import (
	"context"
	"net/http"
	"strings"
	"sync"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// Driver implements AccountDriver and 8 domain ports for xueqiu.personal_web.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedCollectionPort

	mu         sync.RWMutex
	cfg        Config
	transport  Transport
	authMgr    *providerkit.AuthSessionManager
	httpClient *http.Client
	customHTTP bool
}

var (
	_ provider.AccountDriver   = (*Driver)(nil)
	_ provider.AuthPort        = (*Driver)(nil)
	_ provider.EntityPort      = (*Driver)(nil)
	_ provider.RelationPort    = (*Driver)(nil)
	_ provider.ContentPort     = (*Driver)(nil)
	_ provider.InteractionPort = (*Driver)(nil)
	_ provider.CollectionPort  = (*Driver)(nil)
	_ provider.MediaPort       = (*Driver)(nil)
	_ provider.InsightPort     = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, acctCfg provider.AccountConfig, parsed Config, host provider.HostServices, tr Transport) *Driver {
	if acctCfg.AccountID == "" {
		acctCfg.AccountID = "xueqiu-personal"
	}
	if acctCfg.Platform == "" {
		acctCfg.Platform = Platform
	}
	return &Driver{
		DriverBase: providerkit.NewDriverBase(acctCfg, host, desc, 64),
		cfg:        parsed,
		transport:  tr,
		authMgr:    providerkit.NewAuthSessionManager(acctCfg.AccountID, host.Now),
	}
}

func (d *Driver) safeMediaClient() *http.Client {
	if d.customHTTP {
		return d.httpClient
	}
	return nil
}

func (d *Driver) desiredState() (domain.AccountStatus, domain.SessionTier, string) {
	if d.transport.HasLoginSession() {
		return domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated"
	}
	if d.cfg.AllowAnonymousFallback {
		return domain.AccountStatusOnline, domain.SessionTierGuestReadOnly, "anonymous read-only fallback active"
	}
	return domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "Xueqiu login cookie (xq_a_token + xq_is_login=1 or xq_id_token) required"
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("start xueqiu.personal_web", ctx.Err())
	}
	status, tier, msg := d.desiredState()
	_, _ = d.MarkStarted(status, tier, msg)
	return nil
}

func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("stop xueqiu.personal_web", ctx.Err())
	}
	d.authMgr.Reset()
	d.MarkStopped("stopped")
	return nil
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	rep := d.BaseCapabilities(capability.AuthTicket)
	if rep.ActiveCaps.Len() == 0 {
		return rep
	}
	if d.SessionTier() == domain.SessionTierGuestReadOnly {
		allowed := anonymousActiveCaps()
		reason := i18n.Text{
			Key:     "xueqiu.personal_web.cap.login_required",
			Literal: "Anonymous read-only fallback active; submit a logged-in Xueqiu cookie to enable write, self-profile, follow, and bookmark capabilities",
		}
		for _, c := range rep.ActiveCaps.Slice() {
			if !allowed.Has(c) {
				rep.Disable(c, reason)
			}
		}
		rep.Notes = append(rep.Notes, i18n.Text{
			Key:     "xueqiu.personal_web.cap.tier_anonymous",
			Literal: "Running in SessionTierGuestReadOnly via anonymous Xueqiu visitor session",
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
	return domain.WrapError(domain.ErrAuthRequired, "xueqiu.personal_web requires login cookie or allow_anonymous_fallback",
		domain.WithRemediation("submit a logged-in Xueqiu cookie or enable allow_anonymous_fallback"))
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
