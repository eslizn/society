package xueqiupersonal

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

type xqAuthWatcher struct {
	ch     chan domain.AuthChallenge
	closed bool
}

// Driver implements AccountDriver and 9 optional ports for xueqiu.personal_web.
type Driver struct {
	desc      provider.ProviderDescriptor
	cfg       provider.AccountConfig
	xqCfg     Config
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
	authWatchers map[*xqAuthWatcher]struct{}
	pollCancel   context.CancelFunc
	pollDone     chan struct{}
	poller       *poller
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

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, xqCfg Config, host provider.HostServices, tr Transport) *Driver {
	if host.Now == nil {
		host.Now = time.Now
	}
	authed := tr.HasLoginSession() || hasLoginCookie(xqCfg.Cookie)
	d := &Driver{
		desc:         desc,
		cfg:          cfg,
		xqCfg:        xqCfg,
		host:         host,
		transport:    tr,
		events:       make(chan domain.EventEnvelope, 64),
		authed:       authed,
		authWatchers: make(map[*xqAuthWatcher]struct{}),
	}
	d.poller = newPoller(xqCfg.PollInterval, d.watchTargets, d.fetchWatched, d.emitInboundPublication, d.now)
	return d
}

func (d *Driver) now() time.Time { return d.host.Now().UTC() }

func (d *Driver) Descriptor() provider.ProviderDescriptor { return d.desc }

func (d *Driver) Events() <-chan domain.EventEnvelope { return d.events }

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("start xueqiu.personal_web", ctx.Err())
	}
	d.mu.Lock()
	d.started = true
	d.stopped = false
	d.authed = d.transport.HasLoginSession() || hasLoginCookie(d.xqCfg.Cookie)
	d.lastCheck = d.now()
	d.lastErr = ""
	d.ensurePollerLocked()
	d.mu.Unlock()
	// Anonymous fallback never performs blocking network I/O during Start();
	// xq_a_token is acquired lazily on the first read request.
	return nil
}

func (d *Driver) ensurePollerLocked() {
	shouldPoll := d.started && !d.stopped && (d.authed || d.xqCfg.AllowAnonymousFallback) && d.xqCfg.PollInterval > 0 && (len(d.xqCfg.WatchUsers) > 0 || len(d.xqCfg.WatchSymbols) > 0)
	if shouldPoll && d.pollCancel == nil {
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
	// Keep d.events open to avoid send-on-closed-channel races.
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

func (d *Driver) requireStarted() error {
	d.mu.RLock()
	started := d.started && !d.stopped
	d.mu.RUnlock()
	if !started {
		return domain.WrapError(domain.ErrAccountNotReady, "xueqiu.personal_web driver is not started")
	}
	return nil
}

func (d *Driver) Health(_ context.Context) provider.HealthReport {
	d.mu.RLock()
	defer d.mu.RUnlock()
	status := domain.AccountStatusStopped
	if d.started && !d.stopped {
		if d.authed || d.xqCfg.AllowAnonymousFallback {
			status = domain.AccountStatusOnline
		} else {
			status = domain.AccountStatusAuthRequired
		}
	}
	mode := "anonymous"
	if d.authed {
		mode = "authenticated"
	} else if !d.xqCfg.AllowAnonymousFallback {
		mode = "auth_required"
	}
	return provider.HealthReport{
		Status:    status,
		Message:   d.lastErr,
		CheckedAt: d.lastCheck,
		Details:   map[string]any{"session_mode": mode},
	}
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	d.mu.RLock()
	started := d.started && !d.stopped
	authed := d.authed
	allowAnon := d.xqCfg.AllowAnonymousFallback
	d.mu.RUnlock()

	rep := capability.NewReport(d.desc.StaticCaps.Slice()...)
	if !started {
		reason := i18n.Text{Key: "xueqiu.personal_web.cap.stopped", Literal: "Xueqiu driver is stopped"}
		for _, c := range rep.StaticCaps.Slice() {
			rep.Disable(c, reason)
		}
		return rep
	}
	if authed {
		return rep
	}
	if allowAnon {
		anon := anonymousActiveCaps()
		reason := i18n.Text{
			Key:     "xueqiu.personal_web.cap.login_required_for_write",
			Literal: "Anonymous read-only mode; submit a logged-in Xueqiu Cookie to enable write and personal capabilities",
		}
		for _, c := range rep.StaticCaps.Slice() {
			if !anon.Has(c) {
				rep.Disable(c, reason)
			}
		}
		return rep
	}
	reason := i18n.Text{
		Key:     "xueqiu.personal_web.cap.auth_required",
		Literal: "Xueqiu session Cookie is required (allow_anonymous_fallback is false)",
	}
	for _, c := range rep.StaticCaps.Slice() {
		if c != capability.RuntimePrivateWeb && c != capability.AuthCode {
			rep.Disable(c, reason)
		}
	}
	return rep
}

func (d *Driver) requireReadable() error {
	d.mu.RLock()
	started := d.started && !d.stopped
	authed := d.authed
	allowAnon := d.xqCfg.AllowAnonymousFallback
	d.mu.RUnlock()
	if !started {
		return domain.WrapError(domain.ErrAccountNotReady, "xueqiu.personal_web driver is not started")
	}
	if !authed && !allowAnon {
		return domain.WrapError(domain.ErrAuthRequired, "xueqiu.personal_web account requires login",
			domain.WithRemediation("submit a logged-in Xueqiu browser Cookie or enable allow_anonymous_fallback"))
	}
	return nil
}

func (d *Driver) requireLogin() error {
	d.mu.RLock()
	started := d.started && !d.stopped
	authed := d.authed
	d.mu.RUnlock()
	if !started {
		return domain.WrapError(domain.ErrAccountNotReady, "xueqiu.personal_web driver is not started")
	}
	if !authed {
		return domain.WrapError(domain.ErrAuthRequired, "operation requires a logged-in Xueqiu session",
			domain.WithRemediation("submit a logged-in Xueqiu browser Cookie (xq_a_token, xq_id_token, u) via SubmitAuth"))
	}
	return nil
}

func (d *Driver) watchTargets() []watchTarget {
	d.mu.RLock()
	users := append([]string(nil), d.xqCfg.WatchUsers...)
	symbols := append([]string(nil), d.xqCfg.WatchSymbols...)
	d.mu.RUnlock()

	out := make([]watchTarget, 0, len(users)+len(symbols))
	for _, u := range users {
		if id := strings.TrimPrefix(strings.TrimSpace(u), "user:"); id != "" {
			out = append(out, watchTarget{kind: "user", ref: id})
		}
	}
	for _, s := range symbols {
		if sym := strings.TrimPrefix(strings.TrimSpace(s), "symbol:"); sym != "" {
			out = append(out, watchTarget{kind: "symbol", ref: strings.ToUpper(sym)})
		}
	}
	slices.SortFunc(out, func(a, b watchTarget) int {
		if c := strings.Compare(a.kind, b.kind); c != 0 {
			return c
		}
		return strings.Compare(a.ref, b.ref)
	})
	return out
}

func (d *Driver) fetchWatched(ctx context.Context, tgt watchTarget) ([]domain.Publication, error) {
	if tgt.kind == "symbol" {
		items, _, err := d.transport.ListStockTimeline(ctx, tgt.ref, 20, "")
		return items, err
	}
	items, _, err := d.transport.ListUserTimeline(ctx, tgt.ref, "status", 20, "")
	return items, err
}

func (d *Driver) emitInboundPublication(pub domain.Publication) {
	pub.AccountID = d.cfg.AccountID
	if pub.Platform == "" {
		pub.Platform = Platform
	}
	pubCopy := pub
	env := domain.EventEnvelope{
		EventID:     "xueqiu-pub-" + pub.PublicationID,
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
			d.host.Logger.Warn("xueqiu.personal_web dropped inbound publication event due to full buffer", "publication_id", pub.PublicationID)
		}
	}
}
