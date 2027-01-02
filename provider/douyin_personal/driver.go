package douyinpersonal

import (
	"context"
	"errors"
	"sync"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// Driver implements AccountDriver and 11 domain ports for douyin.personal_web.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedEntityPort
	providerkit.UnimplementedMessagingPort
	providerkit.UnimplementedCollectionPort
	providerkit.UnimplementedTaxonomyPort
	providerkit.UnimplementedInsightPort

	mu        sync.RWMutex
	webCfg    WebConfig
	transport WebTransport
	authMgr   *providerkit.AuthSessionManager
	activeQR  string
}

var (
	_ provider.AccountDriver   = (*Driver)(nil)
	_ provider.AuthPort        = (*Driver)(nil)
	_ provider.EntityPort      = (*Driver)(nil)
	_ provider.RelationPort    = (*Driver)(nil)
	_ provider.MessagingPort   = (*Driver)(nil)
	_ provider.ContentPort     = (*Driver)(nil)
	_ provider.RemoteDraftPort = (*Driver)(nil)
	_ provider.InteractionPort = (*Driver)(nil)
	_ provider.CollectionPort  = (*Driver)(nil)
	_ provider.TaxonomyPort    = (*Driver)(nil)
	_ provider.MediaPort       = (*Driver)(nil)
	_ provider.InsightPort     = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, webCfg WebConfig, host provider.HostServices, tr WebTransport) *Driver {
	if cfg.AccountID == "" {
		cfg.AccountID = "douyin-personal"
	}
	if cfg.Platform == "" {
		cfg.Platform = Platform
	}
	base := providerkit.NewDriverBase(cfg, host, desc, 64)
	return &Driver{
		DriverBase: base,
		webCfg:     webCfg,
		transport:  tr,
		authMgr:    providerkit.NewAuthSessionManager(cfg.AccountID, base.Now),
	}
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return providerkit.MapTransportError(ctx.Err())
	}
	gen, started := d.MarkStarted(domain.AccountStatusStarting, domain.SessionTierAuthRequired, "starting")
	if !started {
		return nil
	}
	d.mu.RLock()
	hasCookie := d.webCfg.Cookie != ""
	d.mu.RUnlock()
	if hasCookie {
		ok, err := d.transport.CheckSession(ctx)
		if !d.IsActiveGen(gen) {
			return domain.WrapError(domain.ErrAccountNotReady, "douyin.personal_web stopped during start")
		}
		if err == nil && ok {
			d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated")
			return nil
		}
		if err != nil && !errors.Is(err, domain.ErrAuthRequired) {
			d.MarkStopped(err.Error())
			return err
		}
		msg := "douyin session is not authenticated"
		if err != nil {
			msg = err.Error()
		}
		d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, msg)
		return nil
	}
	d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "Douyin QR login or ticket is required")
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
	return d.BaseCapabilities(capability.AuthQR, capability.AuthTicket)
}

func (d *Driver) persistSession(ctx context.Context, patch map[string]any, clearKeys []string) {
	if d.Host().PersistSessionConfig != nil {
		_ = d.Host().PersistSessionConfig(ctx, patch, clearKeys)
	}
}
