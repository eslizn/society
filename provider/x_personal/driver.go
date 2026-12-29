package xpersonal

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

type xpAuthWatcher struct {
	ch     chan domain.AuthChallenge
	closed bool
}

// Driver implements AccountDriver and 10 optional ports for x.personal_web.
type Driver struct {
	desc      provider.ProviderDescriptor
	cfg       provider.AccountConfig
	xCfg      Config
	host      provider.HostServices
	transport Transport
	events    chan domain.EventEnvelope

	mu           sync.RWMutex
	started      bool
	stopped      bool
	authed       bool
	lastErr      string
	lastCheck    time.Time
	activeAuth   domain.AuthChallenge
	authWatchers map[*xpAuthWatcher]struct{}
	watchMap     map[string]domain.Subscription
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
	authed := tr.HasAuthTicket() || hasAuthTicket(xCfg.credentials())
	d := &Driver{
		desc:         desc,
		cfg:          cfg,
		xCfg:         xCfg,
		host:         host,
		transport:    tr,
		events:       make(chan domain.EventEnvelope, 64),
		authed:       authed,
		authWatchers: make(map[*xpAuthWatcher]struct{}),
		watchMap:     watchMap,
	}
	d.poller = newPoller(xCfg.PollInterval, d.watchHandles, d.fetchWatched, d.emitInboundPublication)
	return d
}

func (d *Driver) now() time.Time { return d.host.Now().UTC() }

func (d *Driver) Descriptor() provider.ProviderDescriptor { return d.desc }

func (d *Driver) Events() <-chan domain.EventEnvelope { return d.events }

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("start x.personal_web", ctx.Err())
	}
	d.mu.Lock()
	d.started = true
	d.stopped = false
	d.authed = d.transport.HasAuthTicket() || hasAuthTicket(d.xCfg.credentials())
	d.lastCheck = d.now()
	d.lastErr = ""
	d.ensurePollerLocked()
	d.mu.Unlock()
	return nil
}

func (d *Driver) ensurePollerLocked() {
	if d.started && !d.stopped && (d.authed || d.xCfg.AllowGuestFallback) && d.xCfg.PollInterval > 0 && len(d.watchMap) > 0 && d.pollCancel == nil {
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
		if d.authed || d.xCfg.AllowGuestFallback {
			status = domain.AccountStatusOnline
		} else {
			status = domain.AccountStatusAuthRequired
		}
	}
	mode := "guest"
	if d.authed {
		mode = "authenticated"
	} else if !d.xCfg.AllowGuestFallback {
		mode = "auth_required"
	}
	return provider.HealthReport{
		Status:    status,
		Message:   d.lastErr,
		CheckedAt: d.lastCheck,
		Details:   map[string]any{"session_mode": mode, "feed_mode": d.xCfg.FeedMode},
	}
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	d.mu.RLock()
	started := d.started && !d.stopped
	authed := d.authed
	allowGuest := d.xCfg.AllowGuestFallback
	d.mu.RUnlock()

	rep := capability.NewReport(d.desc.StaticCaps.Slice()...)
	if !started {
		reason := i18n.Text{Key: "x.personal_web.cap.stopped", Literal: "X personal web driver is stopped"}
		for _, c := range rep.StaticCaps.Slice() {
			rep.Disable(c, reason)
		}
		return rep
	}
	if authed {
		return rep
	}
	if allowGuest {
		guest := guestActiveCaps()
		reason := i18n.Text{
			Key:     "x.personal_web.cap.auth_ticket_required",
			Literal: "Guest read-only mode; submit X session credentials (auth_token and ct0) via SubmitAuth to enable authenticated capabilities",
		}
		for _, c := range rep.StaticCaps.Slice() {
			if !guest.Has(c) {
				rep.Disable(c, reason)
			}
		}
		return rep
	}
	reason := i18n.Text{
		Key:     "x.personal_web.cap.auth_required",
		Literal: "X session credentials (auth_token and ct0) are required (allow_guest_fallback is false)",
	}
	for _, c := range rep.StaticCaps.Slice() {
		if c != capability.RuntimePrivateWeb && c != capability.AuthCode {
			rep.Disable(c, reason)
		}
	}
	return rep
}

func (d *Driver) requireStarted() error {
	d.mu.RLock()
	started := d.started && !d.stopped
	d.mu.RUnlock()
	if !started {
		return domain.WrapError(domain.ErrAccountNotReady, "x.personal_web driver is not started")
	}
	return nil
}

func (d *Driver) requireReadable() error {
	d.mu.RLock()
	started := d.started && !d.stopped
	authed := d.authed
	allowGuest := d.xCfg.AllowGuestFallback
	d.mu.RUnlock()
	if !started {
		return domain.WrapError(domain.ErrAccountNotReady, "x.personal_web driver is not started")
	}
	if !authed && !allowGuest {
		return domain.WrapError(domain.ErrAuthRequired, "x.personal_web requires X session credentials (auth_token and ct0)",
			domain.WithRemediation("submit auth_token and ct0 via SubmitAuth or enable allow_guest_fallback"))
	}
	return nil
}

func (d *Driver) requireAuthTicket() error {
	d.mu.RLock()
	started := d.started && !d.stopped
	authed := d.authed
	d.mu.RUnlock()
	if !started {
		return domain.WrapError(domain.ErrAccountNotReady, "x.personal_web driver is not started")
	}
	if !authed {
		return domain.WrapError(domain.ErrAuthRequired, "operation requires an authenticated X session ticket (auth_token and ct0)",
			domain.WithRemediation("submit your X browser Cookie header or auth_token + ct0 via SubmitAuth"))
	}
	return nil
}

func (d *Driver) watchHandles() []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]string, 0, len(d.watchMap))
	for _, s := range d.watchMap {
		out = append(out, s.SubscriptionID)
	}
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
		EventID:     "x-personal-pub-" + pub.PublicationID,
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
			d.host.Logger.Warn("x.personal_web dropped inbound publication event due to full buffer", "publication_id", pub.PublicationID)
		}
	}
}
