package providerkit

import (
	"bytes"
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
)

const (
	// DefaultQRPollInterval is the default background polling cadence for QR auth flows.
	DefaultQRPollInterval = 2 * time.Second
	// DefaultMaxQRRefreshes is the default number of automatic QR renewals per login session.
	DefaultMaxQRRefreshes = 3
	// minQRPollInterval floors polling cadence to protect upstream services while allowing fast tests.
	minQRPollInterval = 20 * time.Millisecond
)

// AuthPollOutcome captures the result of one upstream poll step for an AuthSessionManager.
type AuthPollOutcome struct {
	Challenge domain.AuthChallenge
	// Expired triggers RefreshFunc when refreshes < MaxRefreshes, otherwise terminates as Failed.
	Expired bool
}

// AuthPollConfig configures single-flight background polling and QR auto-renewal.
type AuthPollConfig struct {
	Interval     time.Duration
	MaxRefreshes int
	PollFunc     func(ctx context.Context, cur domain.AuthChallenge) (AuthPollOutcome, error)
	RefreshFunc  func(ctx context.Context, cur domain.AuthChallenge) (domain.AuthChallenge, error)
}

// ParseQRParams resolves polling cadence and max auto-refresh count from account config
// values and per-request StartAuthRequest.Params overrides.
func ParseQRParams(cfgPollMS int, cfgMaxRefreshes *int, params map[string]any) (interval time.Duration, maxRefreshes int) {
	interval = DefaultQRPollInterval
	if cfgPollMS > 0 {
		interval = time.Duration(cfgPollMS) * time.Millisecond
	}
	maxRefreshes = DefaultMaxQRRefreshes
	if cfgMaxRefreshes != nil {
		if *cfgMaxRefreshes < 0 {
			maxRefreshes = 0
		} else {
			maxRefreshes = *cfgMaxRefreshes
		}
	}
	if params != nil {
		if ms, ok := parseIntParam(params, "auth_poll_interval_ms"); ok && ms > 0 {
			interval = time.Duration(ms) * time.Millisecond
		} else if ms, ok := parseIntParam(params, "poll_interval_ms"); ok && ms > 0 {
			interval = time.Duration(ms) * time.Millisecond
		}
		if mr, ok := parseIntParam(params, "max_qr_refreshes"); ok {
			if mr < 0 {
				maxRefreshes = 0
			} else {
				maxRefreshes = mr
			}
		}
		if dis, ok := parseBoolParam(params, "disable_qr_auto_refresh"); ok && dis {
			maxRefreshes = 0
		}
	}
	if interval < minQRPollInterval {
		interval = minQRPollInterval
	}
	return interval, maxRefreshes
}

func parseIntParam(params map[string]any, key string) (int, bool) {
	v, ok := params[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case string:
		p, err := strconv.Atoi(n)
		if err == nil {
			return p, true
		}
	}
	return 0, false
}

func parseBoolParam(params map[string]any, key string) (bool, bool) {
	v, ok := params[key]
	if !ok || v == nil {
		return false, false
	}
	switch b := v.(type) {
	case bool:
		return b, true
	case string:
		p, err := strconv.ParseBool(b)
		if err == nil {
			return p, true
		}
	}
	return false, false
}

// AuthSessionManager manages one active interactive or polled authentication session
// per AccountDriver: single-flight polling, automatic QR code renewal with a stable
// SessionID, pure-Go QRCodePNG hydration, deduplicated watcher fan-out, and clean
// preemption/cancellation.
type AuthSessionManager struct {
	accountID string
	now       func() time.Time

	mu        sync.Mutex
	pollMu    sync.Mutex // serializes background ticker and on-demand Get polls
	active    domain.AuthChallenge
	hasActive bool
	polled    bool
	pollCfg   AuthPollConfig
	cancel    context.CancelFunc
	pollDone  chan struct{}
	watchers  map[chan domain.AuthChallenge]bool
}

// NewAuthSessionManager constructs an AuthSessionManager bound to accountID.
func NewAuthSessionManager(accountID string, now func() time.Time) *AuthSessionManager {
	if now == nil {
		now = time.Now
	}
	return &AuthSessionManager{
		accountID: accountID,
		now:       now,
		watchers:  make(map[chan domain.AuthChallenge]bool),
	}
}

func (m *AuthSessionManager) hydrate(ch domain.AuthChallenge) domain.AuthChallenge {
	if ch.AccountID == "" {
		ch.AccountID = m.accountID
	}
	if ch.Kind == domain.AuthStepKindQRCode && ch.QRCodeURL != "" && len(ch.QRCodePNG) == 0 {
		if pngBytes, err := EncodeQRPNG(ch.QRCodeURL, 256); err == nil {
			ch.QRCodePNG = pngBytes
		}
	}
	return cloneChallenge(ch)
}

func cloneChallenge(ch domain.AuthChallenge) domain.AuthChallenge {
	if len(ch.QRCodePNG) > 0 {
		ch.QRCodePNG = bytes.Clone(ch.QRCodePNG)
	}
	if len(ch.FallbackMethods) > 0 {
		fb := make([]domain.AuthMethod, len(ch.FallbackMethods))
		copy(fb, ch.FallbackMethods)
		ch.FallbackMethods = fb
	}
	return ch
}

func challengeChanged(prev, next domain.AuthChallenge) bool {
	return prev.Kind != next.Kind ||
		prev.ChallengeID != next.ChallengeID ||
		prev.QRCodeURL != next.QRCodeURL ||
		prev.RefreshCount != next.RefreshCount ||
		prev.Prompt != next.Prompt ||
		prev.ErrorMessage != next.ErrorMessage ||
		!bytes.Equal(prev.QRCodePNG, next.QRCodePNG)
}

// StartInteractive replaces any active session (notifying watchers with Canceled)
// and records ch without starting a background poller.
func (m *AuthSessionManager) StartInteractive(ch domain.AuthChallenge) domain.AuthChallenge {
	ch = m.hydrate(ch)
	m.mu.Lock()
	cancel, done := m.preemptLocked("superseded by a new authentication session")
	m.active = ch
	m.hasActive = true
	m.polled = false
	m.pollCfg = AuthPollConfig{}
	m.cancel = nil
	m.pollDone = nil
	m.mu.Unlock()
	waitPollDone(cancel, done)
	return cloneChallenge(ch)
}

// StartPolled replaces any active session and starts a single background polling
// goroutine for initial. The SessionID remains constant across auto-refreshes.
func (m *AuthSessionManager) StartPolled(initial domain.AuthChallenge, cfg AuthPollConfig) domain.AuthChallenge {
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultQRPollInterval
	}
	if cfg.Interval < minQRPollInterval {
		cfg.Interval = minQRPollInterval
	}
	if cfg.MaxRefreshes < 0 {
		cfg.MaxRefreshes = 0
	}
	if initial.PollInterval <= 0 {
		initial.PollInterval = cfg.Interval
	}
	initial = m.hydrate(initial)

	pollCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	m.mu.Lock()
	prevCancel, prevDone := m.preemptLocked("superseded by a new authentication session")
	m.active = initial
	m.hasActive = true
	m.polled = cfg.PollFunc != nil
	m.pollCfg = cfg
	m.cancel = cancel
	m.pollDone = done
	sessionID := initial.SessionID
	m.mu.Unlock()

	waitPollDone(prevCancel, prevDone)

	if cfg.PollFunc != nil && !initial.Kind.IsTerminal() {
		go m.runPoller(pollCtx, done, sessionID, cfg.Interval)
	} else {
		cancel()
		close(done)
	}
	return cloneChallenge(initial)
}

func waitPollDone(cancel context.CancelFunc, done chan struct{}) {
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (m *AuthSessionManager) preemptLocked(msg string) (context.CancelFunc, chan struct{}) {
	prevCancel := m.cancel
	prevDone := m.pollDone
	m.cancel = nil
	m.pollDone = nil
	m.polled = false
	m.pollCfg = AuthPollConfig{}
	if m.hasActive && !m.active.Kind.IsTerminal() {
		canceled := cloneChallenge(m.active)
		canceled.Kind = domain.AuthStepKindCanceled
		canceled.Prompt = ""
		canceled.ErrorMessage = msg
		m.active = canceled
		m.broadcastLocked(canceled, true)
	}
	return prevCancel, prevDone
}

func (m *AuthSessionManager) broadcastLocked(ch domain.AuthChallenge, terminal bool) {
	for w := range m.watchers {
		snap := cloneChallenge(ch)
		select {
		case w <- snap:
		default:
			if terminal {
				// Best-effort evict one stale intermediate frame so terminal event delivers.
				select {
				case <-w:
				default:
				}
				select {
				case w <- snap:
				default:
				}
			}
		}
		if terminal {
			close(w)
			delete(m.watchers, w)
		}
	}
}

func (m *AuthSessionManager) runPoller(ctx context.Context, done chan struct{}, sessionID string, interval time.Duration) {
	defer close(done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cont := m.pollOnce(ctx, sessionID)
			if !cont {
				return
			}
		}
	}
}

func (m *AuthSessionManager) pollOnce(ctx context.Context, sessionID string) bool {
	m.pollMu.Lock()
	defer m.pollMu.Unlock()

	m.mu.Lock()
	if !m.hasActive || m.active.SessionID != sessionID || !m.polled || m.active.Kind.IsTerminal() {
		m.mu.Unlock()
		return false
	}
	cur := cloneChallenge(m.active)
	cfg := m.pollCfg
	m.mu.Unlock()

	if cfg.PollFunc == nil || ctx.Err() != nil {
		return false
	}

	outcome, err := cfg.PollFunc(ctx, cur)
	if ctx.Err() != nil {
		return false
	}

	var next domain.AuthChallenge
	switch {
	case err != nil:
		next = cur
		next.Kind = domain.AuthStepKindFailed
		next.Prompt = ""
		next.ErrorMessage = err.Error()
		if len(outcome.Challenge.FallbackMethods) > 0 {
			next.FallbackMethods = outcome.Challenge.FallbackMethods
		}
	case outcome.Expired:
		if cfg.RefreshFunc != nil && cur.RefreshCount < cfg.MaxRefreshes {
			refreshed, refErr := cfg.RefreshFunc(ctx, cur)
			if ctx.Err() != nil {
				return false
			}
			if refErr != nil {
				next = cur
				next.Kind = domain.AuthStepKindFailed
				next.Prompt = ""
				next.ErrorMessage = refErr.Error()
			} else {
				next = m.hydrate(refreshed)
				next.SessionID = cur.SessionID
				next.AccountID = m.accountID
				if next.Method == domain.AuthMethodAuto {
					next.Method = cur.Method
				}
				if next.Kind == domain.AuthStepKindUnspecified {
					next.Kind = domain.AuthStepKindQRCode
				}
				if next.PollInterval <= 0 {
					next.PollInterval = cur.PollInterval
				}
				next.RefreshCount = cur.RefreshCount + 1
			}
		} else {
			next = cur
			next.Kind = domain.AuthStepKindFailed
			next.Prompt = ""
			if outcome.Challenge.ErrorMessage != "" {
				next.ErrorMessage = outcome.Challenge.ErrorMessage
			} else {
				next.ErrorMessage = "QR code expired"
			}
			if len(outcome.Challenge.FallbackMethods) > 0 {
				next.FallbackMethods = outcome.Challenge.FallbackMethods
			}
		}
	default:
		next = outcome.Challenge
		next.SessionID = cur.SessionID
		next.AccountID = m.accountID
		if next.Method == domain.AuthMethodAuto {
			next.Method = cur.Method
		}
		if next.PollInterval <= 0 {
			next.PollInterval = cur.PollInterval
		}
		if next.RefreshCount < cur.RefreshCount {
			next.RefreshCount = cur.RefreshCount
		}
		if next.ChallengeID == "" {
			next.ChallengeID = cur.ChallengeID
		}
		if next.QRCodeURL == "" && next.Kind == domain.AuthStepKindQRCode {
			next.QRCodeURL = cur.QRCodeURL
		}
		if len(next.QRCodePNG) == 0 && next.Kind == domain.AuthStepKindQRCode {
			next.QRCodePNG = cur.QRCodePNG
		}
		if next.ExpiresAt.IsZero() && !next.Kind.IsTerminal() {
			next.ExpiresAt = cur.ExpiresAt
		}
		next = m.hydrate(next)
	}

	terminal := next.Kind.IsTerminal()
	m.mu.Lock()
	if !m.hasActive || m.active.SessionID != sessionID || m.active.Kind.IsTerminal() {
		m.mu.Unlock()
		return false
	}
	changed := challengeChanged(m.active, next)
	m.active = next
	var cancelFn context.CancelFunc
	if terminal {
		cancelFn = m.cancel
		m.cancel = nil
		m.polled = false
	}
	if changed || terminal {
		m.broadcastLocked(next, terminal)
	}
	m.mu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}
	return !terminal
}

// Advance publishes a state transition for the current active session (preserving
// SessionID when omitted). Terminal states cancel polling and close watchers.
func (m *AuthSessionManager) Advance(ch domain.AuthChallenge) domain.AuthChallenge {
	ch = m.hydrate(ch)
	terminal := ch.Kind.IsTerminal()

	m.mu.Lock()
	if ch.SessionID == "" && m.hasActive {
		ch.SessionID = m.active.SessionID
	}
	if ch.Method == domain.AuthMethodAuto && m.hasActive {
		ch.Method = m.active.Method
	}
	m.active = ch
	m.hasActive = true
	var cancelFn context.CancelFunc
	if terminal {
		cancelFn = m.cancel
		m.cancel = nil
		m.polled = false
	}
	m.broadcastLocked(ch, terminal)
	m.mu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}
	return cloneChallenge(ch)
}

// CompletePreempting cancels any running poller and notifies active watchers with
// a completed challenge (used by one-shot validated ticket authentication).
func (m *AuthSessionManager) CompletePreempting(ch domain.AuthChallenge) domain.AuthChallenge {
	ch.Kind = domain.AuthStepKindCompleted
	ch = m.hydrate(ch)
	m.mu.Lock()
	cancelFn := m.cancel
	done := m.pollDone
	m.cancel = nil
	m.pollDone = nil
	m.polled = false
	m.pollCfg = AuthPollConfig{}
	if ch.SessionID == "" {
		if m.hasActive && m.active.SessionID != "" {
			ch.SessionID = m.active.SessionID
		} else {
			ch.SessionID = "auth-ticket-" + strconv.FormatInt(m.now().UnixNano(), 10)
		}
	}
	m.active = ch
	m.hasActive = true
	m.broadcastLocked(ch, true)
	m.mu.Unlock()

	waitPollDone(cancelFn, done)
	return cloneChallenge(ch)
}

// Active returns the latest AuthChallenge snapshot, if any.
func (m *AuthSessionManager) Active() (domain.AuthChallenge, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.hasActive {
		return domain.AuthChallenge{}, false
	}
	return cloneChallenge(m.active), true
}

// Get returns the active authentication session (matching sessionID when non-empty).
// When the session is actively polled and non-terminal, Get executes one coalesced
// poll check before returning the updated snapshot.
func (m *AuthSessionManager) Get(ctx context.Context, sessionID string) (domain.AuthChallenge, error) {
	m.mu.Lock()
	if !m.hasActive || (sessionID != "" && sessionID != m.active.SessionID) {
		m.mu.Unlock()
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrNotFound, "auth session not found")
	}
	activeID := m.active.SessionID
	shouldPoll := m.polled && !m.active.Kind.IsTerminal()
	m.mu.Unlock()

	if shouldPoll {
		if ctx == nil {
			ctx = context.Background()
		}
		m.pollOnce(ctx, activeID)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.hasActive || m.active.SessionID != activeID {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrNotFound, "auth session not found")
	}
	return cloneChallenge(m.active), nil
}

// Watch subscribes to updates for sessionID (or the current active session when empty).
// Returns ErrNotFound if no matching session exists.
func (m *AuthSessionManager) Watch(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if !m.hasActive || (sessionID != "" && sessionID != m.active.SessionID) {
		m.mu.Unlock()
		return nil, domain.WrapError(domain.ErrNotFound, "auth session not found")
	}
	initial := cloneChallenge(m.active)
	ch := make(chan domain.AuthChallenge, 8)
	ch <- initial
	if initial.Kind.IsTerminal() {
		close(ch)
		m.mu.Unlock()
		return ch, nil
	}
	m.watchers[ch] = true
	m.mu.Unlock()

	go func() {
		<-ctx.Done()
		m.mu.Lock()
		if m.watchers[ch] {
			delete(m.watchers, ch)
			close(ch)
		}
		m.mu.Unlock()
	}()
	return ch, nil
}

// Cancel terminates the active session (emitting AuthStepKindCanceled) and stops
// its background poller immediately.
func (m *AuthSessionManager) Cancel(sessionID string) error {
	m.mu.Lock()
	if !m.hasActive {
		m.mu.Unlock()
		if sessionID != "" {
			return domain.WrapError(domain.ErrNotFound, "auth session not found")
		}
		return nil
	}
	if sessionID != "" && sessionID != m.active.SessionID {
		m.mu.Unlock()
		return domain.WrapError(domain.ErrNotFound, "auth session not found")
	}
	if m.active.Kind.IsTerminal() {
		m.mu.Unlock()
		return nil
	}
	cancelFn, done := m.preemptLocked("authentication session canceled")
	m.mu.Unlock()
	waitPollDone(cancelFn, done)
	return nil
}

// Reset cancels any running poller, clears active state, and closes all watchers.
func (m *AuthSessionManager) Reset() {
	m.mu.Lock()
	cancelFn := m.cancel
	done := m.pollDone
	m.cancel = nil
	m.pollDone = nil
	m.polled = false
	m.pollCfg = AuthPollConfig{}
	m.active = domain.AuthChallenge{}
	m.hasActive = false
	for w := range m.watchers {
		close(w)
		delete(m.watchers, w)
	}
	m.mu.Unlock()
	waitPollDone(cancelFn, done)
}
