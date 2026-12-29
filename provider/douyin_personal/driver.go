package douyinpersonal

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

type dyAuthWatcher struct {
	ch     chan domain.AuthChallenge
	closed bool
}

// Driver implements AccountDriver and 10 optional ports for douyin.personal_web.
type Driver struct {
	desc      provider.ProviderDescriptor
	cfg       provider.AccountConfig
	webCfg    WebConfig
	host      provider.HostServices
	transport WebTransport
	events    chan domain.EventEnvelope

	mu           sync.RWMutex
	lifeGen      uint64
	started      bool
	stopped      bool
	authed       bool
	lastErr      string
	lastCheck    time.Time
	activeQR     string
	activeAuth   domain.AuthChallenge
	authWatchers map[*dyAuthWatcher]struct{}
	memMode      bool
	watchMap     map[string]struct{}
	pollCancel   context.CancelFunc
	pollDone     chan struct{}
	poller       *poller
}

var (
	_ provider.AccountDriver  = (*Driver)(nil)
	_ provider.AuthPort       = (*Driver)(nil)
	_ provider.MessagingPort  = (*Driver)(nil)
	_ provider.DirectoryPort  = (*Driver)(nil)
	_ provider.PublishingPort = (*Driver)(nil)
	_ provider.EngagementPort = (*Driver)(nil)
	_ provider.MediaPort      = (*Driver)(nil)
	_ provider.AnalyticsPort  = (*Driver)(nil)
	_ provider.ProfilePort    = (*Driver)(nil)
	_ provider.FeedPort       = (*Driver)(nil)
	_ provider.CollectionPort = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, webCfg WebConfig, host provider.HostServices, tr WebTransport) *Driver {
	if host.Now == nil {
		host.Now = time.Now
	}
	_, isMem := tr.(*MemoryWebTransport)
	watchMap := make(map[string]struct{}, len(webCfg.WatchUsers))
	for _, u := range webCfg.WatchUsers {
		watchMap[u] = struct{}{}
	}
	d := &Driver{
		desc:         desc,
		cfg:          cfg,
		webCfg:       webCfg,
		host:         host,
		transport:    tr,
		events:       make(chan domain.EventEnvelope, 64),
		authed:       webCfg.Cookie != "" || isMem,
		authWatchers: make(map[*dyAuthWatcher]struct{}),
		memMode:      isMem,
		watchMap:     watchMap,
	}
	d.poller = newPoller(webCfg.PollInterval, d.watchTargets, d.fetchWatched, d.emitInboundPublication)
	return d
}

func (d *Driver) now() time.Time {
	return d.host.Now().UTC()
}

func (d *Driver) Descriptor() provider.ProviderDescriptor {
	return d.desc
}

func (d *Driver) Events() <-chan domain.EventEnvelope {
	return d.events
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("start douyin.personal_web", ctx.Err())
	}
	d.mu.Lock()
	d.lifeGen++
	gen := d.lifeGen
	d.started = true
	d.stopped = false
	d.lastCheck = d.now()
	hasCookie := d.webCfg.Cookie != ""
	mem := d.memMode
	d.mu.Unlock()

	if mem {
		ok, err := d.transport.CheckSession(ctx)
		d.mu.Lock()
		if d.lifeGen == gen && d.started && !d.stopped {
			if err == nil {
				d.authed = ok
			}
			d.ensurePollerLocked()
		}
		d.mu.Unlock()
		return nil
	}
	if hasCookie {
		ok, err := d.transport.CheckSession(ctx)
		d.mu.Lock()
		if d.lifeGen == gen && d.started && !d.stopped {
			if err == nil && ok {
				d.authed = true
				d.lastErr = ""
			} else {
				d.authed = false
				if err != nil {
					d.lastErr = err.Error()
				} else {
					d.lastErr = "douyin session is not authenticated"
				}
			}
			d.ensurePollerLocked()
		}
		d.mu.Unlock()
	}
	return nil
}

func (d *Driver) ensurePollerLocked() {
	if d.started && !d.stopped && d.authed && d.webCfg.PollInterval > 0 && len(d.watchMap) > 0 && d.pollCancel == nil {
		pCtx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		d.pollCancel = cancel
		d.pollDone = done
		go d.poller.run(pCtx, done)
	}
}

func (d *Driver) Stop(_ context.Context) error {
	d.mu.Lock()
	d.lifeGen++
	d.started = false
	d.stopped = true
	d.lastCheck = d.now()
	cancel := d.pollCancel
	done := d.pollDone
	d.pollCancel = nil
	d.pollDone = nil
	for w := range d.authWatchers {
		if !w.closed {
			w.closed = true
			close(w.ch)
		}
		delete(d.authWatchers, w)
	}
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	return nil
}

func (d *Driver) notifyAuthWatchersLocked(ch domain.AuthChallenge) {
	terminal := ch.Kind == domain.AuthStepKindCompleted || ch.Kind == domain.AuthStepKindFailed
	for w := range d.authWatchers {
		if w.closed {
			delete(d.authWatchers, w)
			continue
		}
		select {
		case w.ch <- ch:
		default:
			select {
			case <-w.ch:
			default:
			}
			select {
			case w.ch <- ch:
			default:
			}
		}
		if terminal {
			w.closed = true
			close(w.ch)
			delete(d.authWatchers, w)
		}
	}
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
	return provider.HealthReport{
		Status:    status,
		Message:   d.lastErr,
		CheckedAt: d.lastCheck,
	}
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	d.mu.RLock()
	started := d.started && !d.stopped
	authed := d.authed
	d.mu.RUnlock()

	rep := capability.NewReport(d.desc.StaticCaps.Slice()...)
	if !started {
		reason := i18n.Text{Key: "douyin.personal_web.cap.stopped", Literal: "Douyin web driver is stopped"}
		for _, c := range rep.StaticCaps.Slice() {
			rep.Disable(c, reason)
		}
		return rep
	}
	if !authed {
		reason := i18n.Text{Key: "douyin.personal_web.cap.auth_required", Literal: "Douyin QR login or Cookie is required"}
		for _, c := range rep.StaticCaps.Slice() {
			if c != capability.RuntimePrivateWeb && c != capability.AuthQR && c != capability.AuthCode {
				rep.Disable(c, reason)
			}
		}
	}
	return rep
}

func (d *Driver) requireStarted() error {
	d.mu.RLock()
	started := d.started && !d.stopped
	d.mu.RUnlock()
	if !started {
		return domain.WrapError(domain.ErrAccountNotReady, "douyin.personal_web driver is not started")
	}
	return nil
}

func (d *Driver) requireOnline() error {
	d.mu.RLock()
	started := d.started && !d.stopped
	authed := d.authed
	d.mu.RUnlock()
	if !started {
		return domain.WrapError(domain.ErrAccountNotReady, "douyin.personal_web driver is not started")
	}
	if !authed {
		return domain.WrapError(domain.ErrAuthRequired, "douyin.personal_web account requires authentication",
			domain.WithRemediation("call StartAuth/SubmitAuth or supply a valid Douyin cookie"))
	}
	return nil
}

func (d *Driver) watchTargets() []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]string, 0, len(d.watchMap))
	for u := range d.watchMap {
		out = append(out, u)
	}
	slices.Sort(out)
	return out
}

func (d *Driver) fetchWatched(ctx context.Context, secUID string) ([]domain.Publication, error) {
	items, _, err := d.transport.ListFeed(ctx, secUID, "", "", "", 20, "")
	if err != nil {
		return nil, err
	}
	out := make([]domain.Publication, 0, len(items))
	for _, aw := range items {
		out = append(out, d.toDomainPublication(aw))
	}
	return out, nil
}

func (d *Driver) emitInboundPublication(pub domain.Publication) {
	pub.AccountID = d.cfg.AccountID
	if pub.Platform == "" {
		pub.Platform = Platform
	}
	pubCopy := pub
	env := domain.EventEnvelope{
		EventID:     "douyin-pub-" + pub.PublicationID,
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
			d.host.Logger.Warn("douyin.personal_web dropped inbound publication event due to full buffer", "publication_id", pub.PublicationID)
		}
	}
}
