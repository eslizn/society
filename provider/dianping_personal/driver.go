package dianpingpersonal

import (
	"context"
	"strings"
	"sync"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// Driver implements AccountDriver and 9 domain ports for dianping.personal_web.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedRelationPort
	providerkit.UnimplementedContentPort
	providerkit.UnimplementedInteractionPort
	providerkit.UnimplementedTaxonomyPort
	providerkit.UnimplementedMediaPort

	mu        sync.RWMutex
	cfg       Config
	transport Transport
	authMgr   *providerkit.AuthSessionManager
}

var (
	_ provider.AccountDriver   = (*Driver)(nil)
	_ provider.AuthPort        = (*Driver)(nil)
	_ provider.EntityPort      = (*Driver)(nil)
	_ provider.RelationPort    = (*Driver)(nil)
	_ provider.ContentPort     = (*Driver)(nil)
	_ provider.InteractionPort = (*Driver)(nil)
	_ provider.CollectionPort  = (*Driver)(nil)
	_ provider.TaxonomyPort    = (*Driver)(nil)
	_ provider.MediaPort       = (*Driver)(nil)
	_ provider.InsightPort     = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, acctCfg provider.AccountConfig, parsed Config, host provider.HostServices, tr Transport) *Driver {
	if acctCfg.AccountID == "" {
		acctCfg.AccountID = "dianping-personal"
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

func (d *Driver) desiredState() (domain.AccountStatus, domain.SessionTier, string) {
	if d.transport.HasSession() {
		return domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated"
	}
	if d.cfg.DataGatewayURL != "" {
		return domain.AccountStatusOnline, domain.SessionTierGuestReadOnly, "data gateway read-only fallback active"
	}
	return domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "Dianping session cookie (dper) or data_gateway_url required"
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("start dianping.personal_web", ctx.Err())
	}
	status, tier, msg := d.desiredState()
	_, _ = d.MarkStarted(status, tier, msg)
	return nil
}

func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("stop dianping.personal_web", ctx.Err())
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
	hasMemberID := d.transport.SelfMemberID() != ""
	if d.SessionTier() == domain.SessionTierGuestReadOnly {
		allowed := gatewayReadOnlyCaps(hasMemberID)
		reason := i18n.Text{
			Key:     "dianping.personal_web.cap.login_required",
			Literal: "Gateway read-only mode; submit a Dianping session cookie (or member_id for account reads) to enable write capabilities",
		}
		for _, c := range rep.ActiveCaps.Slice() {
			if !allowed.Has(c) {
				rep.Disable(c, reason)
			}
		}
		rep.Notes = append(rep.Notes, i18n.Text{
			Key:     "dianping.personal_web.cap.tier_gateway",
			Literal: "Running in SessionTierGuestReadOnly via configured data_gateway_url",
		})
	} else if d.SessionTier() == domain.SessionTierAuthenticated && !hasMemberID {
		reason := i18n.Text{
			Key:     "dianping.personal_web.cap.member_id_required",
			Literal: "member_id is required to read self profile and account metrics",
		}
		rep.Disable(capability.EntityReadSelf, reason)
		rep.Disable(capability.InsightMetricsAccount, reason)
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
	return domain.WrapError(domain.ErrAuthRequired, "dianping.personal_web requires a session cookie or data_gateway_url",
		domain.WithRemediation("submit a Dianping cookie or configure data_gateway_url"))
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
