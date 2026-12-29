package xguest

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

// Driver implements AccountDriver and 5 optional ports for x.guest_web.
// It deliberately does NOT implement AuthPort and starts Online with zero credentials.
type Driver struct {
	desc      provider.ProviderDescriptor
	cfg       provider.AccountConfig
	xCfg      Config
	host      provider.HostServices
	transport Transport
	events    chan domain.EventEnvelope

	mu         sync.RWMutex
	started    bool
	stopped    bool
	lastCheck  time.Time
	watchMap   map[string]domain.Subscription
	pollCancel context.CancelFunc
	pollDone   chan struct{}
	poller     *poller
}

var (
	_ provider.AccountDriver  = (*Driver)(nil)
	_ provider.DirectoryPort  = (*Driver)(nil)
	_ provider.EngagementPort = (*Driver)(nil)
	_ provider.MediaPort      = (*Driver)(nil)
	_ provider.AnalyticsPort  = (*Driver)(nil)
	_ provider.FeedPort       = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, xCfg Config, host provider.HostServices, tr Transport) *Driver {
	if host.Now == nil {
		host.Now = time.Now
	}
	watchMap := make(map[string]domain.Subscription, len(xCfg.WatchUsers))
	for _, u := range xCfg.WatchUsers {
		h := normalizeHandle(u)
		if h == "" {
			continue
		}
		watchMap[strings.ToLower(h)] = domain.Subscription{
			SubscriptionID: h,
			AccountID:      cfg.AccountID,
			Platform:       Platform,
			Name:           "@" + h,
			Handle:         h,
			Kind:           "user",
		}
	}
	d := &Driver{
		desc:      desc,
		cfg:       cfg,
		xCfg:      xCfg,
		host:      host,
		transport: tr,
		events:    make(chan domain.EventEnvelope, 64),
		watchMap:  watchMap,
	}
	d.poller = newPoller(xCfg.PollInterval, d.watchHandles, d.fetchWatched, d.emitInboundPublication)
	return d
}

func (d *Driver) now() time.Time { return d.host.Now().UTC() }

func (d *Driver) Descriptor() provider.ProviderDescriptor { return d.desc }

func (d *Driver) Events() <-chan domain.EventEnvelope { return d.events }

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("start x.guest_web", ctx.Err())
	}
	d.mu.Lock()
	d.started = true
	d.stopped = false
	d.lastCheck = d.now()
	d.ensurePollerLocked()
	d.mu.Unlock()
	return nil
}

func (d *Driver) ensurePollerLocked() {
	if d.started && !d.stopped && d.xCfg.PollInterval > 0 && len(d.watchMap) > 0 && d.pollCancel == nil {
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
		status = domain.AccountStatusOnline
	}
	return provider.HealthReport{
		Status:    status,
		CheckedAt: d.lastCheck,
		Details:   map[string]any{"account_kind": "guest", "feed_mode": d.xCfg.FeedMode},
	}
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	d.mu.RLock()
	started := d.started && !d.stopped
	d.mu.RUnlock()

	rep := capability.NewReport(d.desc.StaticCaps.Slice()...)
	if !started {
		reason := i18n.Text{Key: "x.guest_web.cap.stopped", Literal: "X guest driver is stopped"}
		for _, c := range rep.StaticCaps.Slice() {
			rep.Disable(c, reason)
		}
	}
	return rep
}

func (d *Driver) requireOnline() error {
	d.mu.RLock()
	started := d.started && !d.stopped
	d.mu.RUnlock()
	if !started {
		return domain.WrapError(domain.ErrAccountNotReady, "x.guest_web driver is not started")
	}
	return nil
}

func (d *Driver) watchHandles() []string {
	d.mu.RLock()
	out := make([]string, 0, len(d.watchMap))
	for _, s := range d.watchMap {
		out = append(out, s.SubscriptionID)
	}
	d.mu.RUnlock()
	slices.Sort(out)
	return out
}

func (d *Driver) fetchWatched(ctx context.Context, handle string) ([]domain.Publication, error) {
	items, _, err := d.transport.ListUserTweets(ctx, handle, d.xCfg.FeedMode, 20, "")
	return items, err
}

func (d *Driver) emitInboundPublication(pub domain.Publication) {
	pub.AccountID = d.cfg.AccountID
	if pub.Platform == "" {
		pub.Platform = Platform
	}
	pubCopy := pub
	env := domain.EventEnvelope{
		EventID:     "x-guest-pub-" + pub.PublicationID,
		Topic:       domain.EventTopicInboundPublication,
		AccountID:   d.cfg.AccountID,
		Platform:    Platform,
		TargetID:    pub.AuthorHandle,
		Timestamp:   d.now(),
		Publication: &pubCopy,
	}
	select {
	case d.events <- env:
	default:
		if d.host.Logger != nil {
			d.host.Logger.Warn("x.guest_web dropped inbound publication event due to full buffer", "publication_id", pub.PublicationID)
		}
	}
}
