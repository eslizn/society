package telegrammtproto

import (
	"context"
	"fmt"
	"sync"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/provider/internal/telegramcommon"
)

// Driver implements AccountDriver and 8 domain ports for telegram.mtproto.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedEntityPort
	providerkit.UnimplementedRoomPort
	providerkit.UnimplementedContentPort
	providerkit.UnimplementedInteractionPort
	providerkit.UnimplementedInsightPort

	mu               sync.RWMutex
	transport        *JSONBridgeMTProtoTransport
	authMgr          *providerkit.AuthSessionManager
	apiID            int64
	apiHash          string
	phoneNumber      string
	sessionData      string
	defaultChannelID string
	me               *MTProtoUser
	seq              uint64
	authSessions     map[string]authSessionMeta
	publications     map[string]domain.Publication
}

type authSessionMeta struct {
	phone         string
	phoneCodeHash string
	step          domain.AuthStepKind
}

var (
	_ provider.AccountDriver   = (*Driver)(nil)
	_ provider.AuthPort        = (*Driver)(nil)
	_ provider.EntityPort      = (*Driver)(nil)
	_ provider.RoomPort        = (*Driver)(nil)
	_ provider.MessagingPort   = (*Driver)(nil)
	_ provider.ContentPort     = (*Driver)(nil)
	_ provider.InteractionPort = (*Driver)(nil)
	_ provider.MediaPort       = (*Driver)(nil)
	_ provider.InsightPort     = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, host provider.HostServices, tr *JSONBridgeMTProtoTransport) *Driver {
	if cfg.AccountID == "" {
		cfg.AccountID = "telegram-mtproto"
	}
	if cfg.Platform == "" {
		cfg.Platform = Platform
	}
	base := providerkit.NewDriverBase(cfg, host, desc, 128)
	return &Driver{
		DriverBase:       base,
		transport:        tr,
		authMgr:          providerkit.NewAuthSessionManager(cfg.AccountID, base.Now),
		apiID:            telegramcommon.ConfigInt64(cfg.Config, "api_id"),
		apiHash:          telegramcommon.ConfigString(cfg.Config, "api_hash"),
		phoneNumber:      telegramcommon.ConfigString(cfg.Config, "phone_number"),
		sessionData:      telegramcommon.ConfigString(cfg.Config, "session_data"),
		defaultChannelID: telegramcommon.ConfigString(cfg.Config, "default_channel_id"),
		authSessions:     make(map[string]authSessionMeta),
		publications:     make(map[string]domain.Publication),
	}
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return providerkit.MapTransportError(ctx.Err())
	}
	gen, started := d.MarkStarted(domain.AccountStatusStarting, domain.SessionTierAuthRequired, "starting")
	if !started {
		return nil
	}
	d.mu.RLock()
	apiID, apiHash, sessData := d.apiID, d.apiHash, d.sessionData
	d.mu.RUnlock()

	if err := d.transport.Connect(ctx, apiID, apiHash, sessData); err != nil {
		d.MarkStopped(err.Error())
		return err
	}
	authed, me, err := d.transport.IsAuthorized(ctx)
	if err != nil {
		_ = d.transport.Disconnect(context.Background())
		d.MarkStopped(err.Error())
		return err
	}
	if !d.IsActiveGen(gen) {
		_ = d.transport.Disconnect(context.Background())
		return domain.WrapError(domain.ErrAccountNotReady, "telegram.mtproto driver stopped during start")
	}
	if authed {
		if sessData == "" {
			if exported, expErr := d.transport.ExportSession(ctx); expErr == nil && exported != "" {
				sessData = exported
			}
		}
		d.mu.Lock()
		d.me = me
		if sessData != "" {
			d.sessionData = sessData
		}
		d.mu.Unlock()
		msg := "online"
		if me != nil {
			msg = fmt.Sprintf("online as %s", me.displayName())
		}
		d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, msg)
	} else {
		d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "interactive phone/code authentication required")
	}
	return nil
}

func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return providerkit.MapTransportError(ctx.Err())
	}
	d.authMgr.Reset()
	d.mu.Lock()
	clear(d.authSessions)
	d.mu.Unlock()
	if !d.MarkStopped("stopped") {
		return nil
	}
	return d.transport.Disconnect(context.Background())
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	return d.BaseCapabilities(capability.AuthCode, capability.AuthTicket)
}

func (d *Driver) requireOnline() error {
	return d.RequireAuthenticated()
}

func (d *Driver) nextID(prefix string) string {
	d.mu.Lock()
	d.seq++
	id := fmt.Sprintf("%s-%d", prefix, d.seq)
	d.mu.Unlock()
	return id
}
