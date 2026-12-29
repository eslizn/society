package providerkit

import (
	"context"
	"sync"

	"github.com/eslizn/society/core/domain"
)

// AuthWatcherHub fans out interactive auth transitions (QR, SMS, confirm_device,
// completed, failed) to any number of WatchAuth subscribers safely.
type AuthWatcherHub struct {
	mu       sync.Mutex
	active   domain.AuthChallenge
	watchers map[chan domain.AuthChallenge]bool
}

// NewAuthWatcherHub creates a new AuthWatcherHub.
func NewAuthWatcherHub() *AuthWatcherHub {
	return &AuthWatcherHub{
		watchers: make(map[chan domain.AuthChallenge]bool),
	}
}

// Publish updates the latest active AuthChallenge and notifies all watchers.
// Terminal states (Completed / Failed) automatically close watcher channels.
func (h *AuthWatcherHub) Publish(ch domain.AuthChallenge) {
	terminal := ch.Kind == domain.AuthStepKindCompleted || ch.Kind == domain.AuthStepKindFailed
	h.mu.Lock()
	h.active = ch
	for w := range h.watchers {
		select {
		case w <- ch:
		default:
			// Drop stale intermediate frame to avoid blocking publisher.
		}
		if terminal {
			close(w)
			delete(h.watchers, w)
		}
	}
	h.mu.Unlock()
}

// Reset clears the active challenge and closes any pending watchers.
func (h *AuthWatcherHub) Reset() {
	h.mu.Lock()
	h.active = domain.AuthChallenge{}
	for w := range h.watchers {
		close(w)
		delete(h.watchers, w)
	}
	h.mu.Unlock()
}

// Active returns the most recently published AuthChallenge.
func (h *AuthWatcherHub) Active() domain.AuthChallenge {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.active
}

// Watch subscribes to updates for sessionID (or any active session when empty).
func (h *AuthWatcherHub) Watch(ctx context.Context, accountID, sessionID string) (<-chan domain.AuthChallenge, error) {
	h.mu.Lock()
	if h.active.SessionID != "" && sessionID != "" && sessionID != h.active.SessionID {
		h.mu.Unlock()
		return nil, domain.WrapError(domain.ErrNotFound, "auth session not found")
	}
	initial := h.active
	if initial.SessionID == "" {
		initial = domain.AuthChallenge{SessionID: sessionID, AccountID: accountID, Kind: domain.AuthStepKindQRCode}
	}
	ch := make(chan domain.AuthChallenge, 4)
	ch <- initial
	if initial.Kind == domain.AuthStepKindCompleted || initial.Kind == domain.AuthStepKindFailed {
		close(ch)
		h.mu.Unlock()
		return ch, nil
	}
	h.watchers[ch] = true
	h.mu.Unlock()

	go func() {
		<-ctx.Done()
		h.mu.Lock()
		if h.watchers[ch] {
			delete(h.watchers, ch)
			close(ch)
		}
		h.mu.Unlock()
	}()
	return ch, nil
}
