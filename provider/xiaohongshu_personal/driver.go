package xiaohongshupersonal

import (
	"context"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

// Driver implements AccountDriver and 9 optional ports for xiaohongshu.personal_web.
type Driver struct {
	desc      provider.ProviderDescriptor
	cfg       provider.AccountConfig
	xhsCfg    Config
	host      provider.HostServices
	transport Transport
	events    chan domain.EventEnvelope

	mu         sync.RWMutex
	started    bool
	stopped    bool
	authed     bool
	lastErr    string
	lastCheck  time.Time
	qrID       string
	qrCode     string
	activeAuth domain.AuthChallenge
	memMode    bool
	selfID     string
}

var (
	_ provider.AccountDriver  = (*Driver)(nil)
	_ provider.AuthPort       = (*Driver)(nil)
	_ provider.DirectoryPort  = (*Driver)(nil)
	_ provider.PublishingPort = (*Driver)(nil)
	_ provider.EngagementPort = (*Driver)(nil)
	_ provider.MediaPort      = (*Driver)(nil)
	_ provider.AnalyticsPort  = (*Driver)(nil)
	_ provider.ProfilePort    = (*Driver)(nil)
	_ provider.FeedPort       = (*Driver)(nil)
	_ provider.CollectionPort = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, xhsCfg Config, host provider.HostServices, tr Transport) *Driver {
	if host.Now == nil {
		host.Now = time.Now
	}
	_, isMem := tr.(*MemoryTransport)
	hasCred := xhsCfg.WebSession != "" || xhsCfg.Cookie != ""
	return &Driver{
		desc:      desc,
		cfg:       cfg,
		xhsCfg:    xhsCfg,
		host:      host,
		transport: tr,
		events:    make(chan domain.EventEnvelope, 64),
		authed:    hasCred || isMem,
		memMode:   isMem,
	}
}

func (d *Driver) now() time.Time { return d.host.Now().UTC() }

func (d *Driver) Descriptor() provider.ProviderDescriptor { return d.desc }

func (d *Driver) Events() <-chan domain.EventEnvelope { return d.events }

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("start xiaohongshu.personal_web", ctx.Err())
	}
	d.mu.Lock()
	d.started = true
	d.stopped = false
	d.lastCheck = d.now()
	mem := d.memMode
	hasCred := d.xhsCfg.WebSession != "" || d.xhsCfg.Cookie != ""
	d.mu.Unlock()

	if mem {
		if ok, err := d.transport.CheckSession(ctx); err == nil {
			d.mu.Lock()
			d.authed = ok
			d.mu.Unlock()
		}
		return nil
	}
	if hasCred {
		ok, err := d.transport.CheckSession(ctx)
		d.mu.Lock()
		if err == nil && ok {
			d.authed = true
			d.lastErr = ""
		} else if err != nil {
			d.authed = false
			d.lastErr = err.Error()
		}
		d.mu.Unlock()
	}
	return nil
}

func (d *Driver) Stop(_ context.Context) error {
	d.mu.Lock()
	d.started = false
	d.stopped = true
	d.lastCheck = d.now()
	d.mu.Unlock()
	return nil
}

func (d *Driver) Health(_ context.Context) provider.HealthReport {
	d.mu.RLock()
	defer d.mu.RUnlock()
	status := domain.AccountStatusStopped
	if d.started && !d.stopped {
		if d.authed {
			status = domain.AccountStatusOnline
		} else {
			status = domain.AccountStatusAuthRequired
		}
	}
	return provider.HealthReport{Status: status, Message: d.lastErr, CheckedAt: d.lastCheck}
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	d.mu.RLock()
	started := d.started && !d.stopped
	authed := d.authed
	d.mu.RUnlock()

	rep := capability.NewReport(d.desc.StaticCaps.Slice()...)
	if !started {
		reason := i18n.Text{Key: "xiaohongshu.personal_web.cap.stopped", Literal: "Xiaohongshu driver is stopped"}
		for _, c := range rep.StaticCaps.Slice() {
			rep.Disable(c, reason)
		}
		return rep
	}
	if !authed {
		reason := i18n.Text{Key: "xiaohongshu.personal_web.cap.auth_required", Literal: "Xiaohongshu login (QR/SMS/Cookie) is required"}
		for _, c := range rep.StaticCaps.Slice() {
			if c != capability.RuntimePrivateWeb && c != capability.AuthQR && c != capability.AuthCode {
				rep.Disable(c, reason)
			}
		}
	}
	return rep
}

func (d *Driver) requireOnline() error {
	d.mu.RLock()
	started := d.started && !d.stopped
	authed := d.authed
	d.mu.RUnlock()
	if !started {
		return domain.WrapError(domain.ErrAccountNotReady, "xiaohongshu.personal_web driver is not started")
	}
	if !authed {
		return domain.WrapError(domain.ErrAuthRequired, "xiaohongshu.personal_web account requires authentication",
			domain.WithRemediation("call StartAuth/SubmitAuth or supply a valid Xiaohongshu cookie/web_session"))
	}
	return nil
}
