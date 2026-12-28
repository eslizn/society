package dianpingpersonal

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

// Driver implements AccountDriver and 8 optional ports for dianping.personal_web.
type Driver struct {
	desc      provider.ProviderDescriptor
	cfg       provider.AccountConfig
	dpCfg     Config
	host      provider.HostServices
	transport Transport
	events    chan domain.EventEnvelope

	mu         sync.RWMutex
	started    bool
	stopped    bool
	authed     bool
	lastErr    string
	lastCheck  time.Time
	activeAuth domain.AuthChallenge
	watchMap   map[string]domain.Subscription
	pollCancel context.CancelFunc
	pollDone   chan struct{}
	poller     *poller
}

var (
	_ provider.AccountDriver  = (*Driver)(nil)
	_ provider.AuthPort       = (*Driver)(nil)
	_ provider.DirectoryPort  = (*Driver)(nil)
	_ provider.EngagementPort = (*Driver)(nil)
	_ provider.MediaPort      = (*Driver)(nil)
	_ provider.AnalyticsPort  = (*Driver)(nil)
	_ provider.ProfilePort    = (*Driver)(nil)
	_ provider.FeedPort       = (*Driver)(nil)
	_ provider.CollectionPort = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, dpCfg Config, host provider.HostServices, tr Transport) *Driver {
	if host.Now == nil {
		host.Now = time.Now
	}
	watchMap := make(map[string]domain.Subscription)
	for _, u := range dpCfg.WatchUsers {
		if id := strings.TrimPrefix(strings.TrimSpace(u), "user:"); id != "" {
			watchMap[id] = domain.Subscription{
				SubscriptionID: id,
				AccountID:      cfg.AccountID,
				Platform:       Platform,
				Name:           "User " + id,
				Handle:         id,
				Kind:           "user",
			}
		}
	}
	for _, s := range dpCfg.WatchShops {
		if id := strings.TrimPrefix(strings.TrimSpace(s), "shop:"); id != "" {
			watchMap[id] = domain.Subscription{
				SubscriptionID: id,
				AccountID:      cfg.AccountID,
				Platform:       Platform,
				Name:           "Shop " + id,
				Handle:         id,
				Kind:           "shop",
			}
		}
	}
	d := &Driver{
		desc:      desc,
		cfg:       cfg,
		dpCfg:     dpCfg,
		host:      host,
		transport: tr,
		events:    make(chan domain.EventEnvelope, 64),
		authed:    tr.HasSession() || hasSessionCookie(dpCfg.Cookie) || dpCfg.DataGatewayURL != "",
		watchMap:  watchMap,
	}
	d.poller = newPoller(dpCfg.PollInterval, d.watchTargets, d.fetchWatched, d.emitInboundPublication)
	return d
}

func (d *Driver) now() time.Time { return d.host.Now().UTC() }

func (d *Driver) Descriptor() provider.ProviderDescriptor { return d.desc }

func (d *Driver) Events() <-chan domain.EventEnvelope { return d.events }

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("start dianping.personal_web", ctx.Err())
	}
	d.mu.Lock()
	d.started = true
	d.stopped = false
	d.authed = d.transport.HasSession() || hasSessionCookie(d.dpCfg.Cookie) || d.dpCfg.DataGatewayURL != ""
	d.lastCheck = d.now()
	d.lastErr = ""
	d.ensurePollerLocked()
	d.mu.Unlock()
	return nil
}

func (d *Driver) ensurePollerLocked() {
	if d.started && !d.stopped && d.dpCfg.PollInterval > 0 && len(d.watchMap) > 0 && d.pollCancel == nil {
		pCtx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		d.pollCancel = cancel
		d.pollDone = done
		go d.poller.run(pCtx, done)
	}
}

func (d *Driver) Stop(_ context.Context) error {
	d.mu.Lock()
	d.started = false
	d.stopped = true
	d.lastCheck = d.now()
	cancel := d.pollCancel
	done := d.pollDone
	d.pollCancel = nil
	d.pollDone = nil
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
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
		reason := i18n.Text{Key: "dianping.personal_web.cap.stopped", Literal: "Dianping driver is stopped"}
		for _, c := range rep.StaticCaps.Slice() {
			rep.Disable(c, reason)
		}
		return rep
	}
	if !authed {
		reason := i18n.Text{Key: "dianping.personal_web.cap.auth_required", Literal: "Dianping Cookie or data_gateway_url is required"}
		for _, c := range rep.StaticCaps.Slice() {
			if c != capability.RuntimePrivateWeb && c != capability.AuthCode {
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
		return domain.WrapError(domain.ErrAccountNotReady, "dianping.personal_web driver is not started")
	}
	if !authed {
		return domain.WrapError(domain.ErrAuthRequired, "dianping.personal_web requires a session cookie or data_gateway_url",
			domain.WithRemediation("submit a logged-in Dianping Cookie (dper) via SubmitAuth or configure data_gateway_url"))
	}
	return nil
}

func (d *Driver) watchTargets() []watchTarget {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]watchTarget, 0, len(d.watchMap))
	for _, s := range d.watchMap {
		if s.Kind == "user" {
			out = append(out, watchTarget{kind: "user", ref: s.SubscriptionID})
		}
	}
	return out
}

func (d *Driver) fetchWatched(ctx context.Context, tgt watchTarget) ([]domain.Publication, error) {
	items, _, err := d.transport.ListUserFeeds(ctx, tgt.ref, "", 20, "")
	return items, err
}

func (d *Driver) emitInboundPublication(pub domain.Publication) {
	pub.AccountID = d.cfg.AccountID
	if pub.Platform == "" {
		pub.Platform = Platform
	}
	pubCopy := pub
	env := domain.EventEnvelope{
		EventID:     "dianping-pub-" + pub.PublicationID,
		Topic:       domain.EventTopicInboundPublication,
		AccountID:   d.cfg.AccountID,
		Platform:    Platform,
		TargetID:    pub.AuthorID,
		Timestamp:   d.now(),
		Publication: &pubCopy,
	}
	select {
	case d.events <- env:
	default:
		if d.host.Logger != nil {
			d.host.Logger.Warn("dianping.personal_web dropped inbound publication event due to full buffer", "publication_id", pub.PublicationID)
		}
	}
}
