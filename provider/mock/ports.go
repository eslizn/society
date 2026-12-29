package mock

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// Minimal valid 1x1 transparent PNG used for simulated QR auth challenges.
var sampleQRPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

// -----------------------------------------------------------------------------
// 1. AuthPort
// -----------------------------------------------------------------------------

func (d *Driver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.AuthChallenge{}, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "mock driver is stopped")
	}

	sessionID := d.nextID("auth")
	challengeID := d.nextID("chg")
	now := d.now()

	ch := domain.AuthChallenge{
		SessionID:   sessionID,
		AccountID:   d.cfg.AccountID,
		ChallengeID: challengeID,
		ExpiresAt:   now.Add(5 * time.Minute),
	}

	switch strings.ToLower(strings.TrimSpace(req.Method)) {
	case "", "qr", "qr_code":
		ch.Kind = domain.AuthStepKindQRCode
		ch.Prompt = "Scan the mock QR code or submit any confirmation code"
		ch.QRCodeURL = fmt.Sprintf("https://mock.society.local/auth/qr/%s", sessionID)
		ch.QRCodePNG = slices.Clone(sampleQRPNG)
	case "code", "sms", "sms_code":
		ch.Kind = domain.AuthStepKindSMSCode
		ch.Prompt = "Enter the 6-digit mock verification code"
	case "totp":
		ch.Kind = domain.AuthStepKindTOTP
		ch.Prompt = "Enter the mock TOTP code"
	case "oauth", "oauth2", "oauth_url":
		ch.Kind = domain.AuthStepKindOAuthURL
		ch.Prompt = "Authorize via mock OAuth URL and submit callback code"
		ch.OAuthURL = fmt.Sprintf("https://mock.society.local/oauth/authorize?session=%s", sessionID)
	case "cookie":
		ch.Kind = domain.AuthStepKindCookie
		ch.Prompt = "Provide mock session cookie"
	default:
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported auth method %q", req.Method))
	}

	d.authSessions[sessionID] = &authSession{
		challenge: ch,
		watchers:  make(map[*authWatcher]struct{}),
	}
	return ch, nil
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.AuthChallenge{}, ctx.Err()
	}
	if sub.SessionID == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "session_id must not be empty")
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "mock driver is stopped")
	}
	sess, ok := d.authSessions[sub.SessionID]
	if !ok {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("auth session %q not found", sub.SessionID))
	}

	var updated domain.AuthChallenge
	if strings.EqualFold(sub.Code, "fail") || strings.EqualFold(sub.Secret, "fail") {
		updated = domain.AuthChallenge{
			SessionID:    sub.SessionID,
			AccountID:    d.cfg.AccountID,
			ChallengeID:  sess.challenge.ChallengeID,
			Kind:         domain.AuthStepKindFailed,
			ErrorMessage: "simulated authentication failure",
		}
	} else {
		d.status = domain.AccountStatusOnline
		d.statusMsg = "online"
		acc := domain.Account{
			AccountID:   d.cfg.AccountID,
			ProviderID:  d.desc.Type,
			Platform:    d.desc.Platform,
			DisplayName: d.cfg.DisplayName,
			Handle:      d.cfg.Handle,
			Status:      domain.AccountStatusOnline,
		}
		updated = domain.AuthChallenge{
			SessionID:   sub.SessionID,
			AccountID:   d.cfg.AccountID,
			ChallengeID: sess.challenge.ChallengeID,
			Kind:        domain.AuthStepKindCompleted,
			Prompt:      "Authentication completed",
			Account:     &acc,
		}
	}

	sess.challenge = updated
	for w := range sess.watchers {
		select {
		case w.ch <- updated:
		default:
		}
		w.close()
	}
	clear(sess.watchers)
	return updated, nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	sess, ok := d.authSessions[sessionID]
	if !ok {
		return nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("auth session %q not found", sessionID))
	}

	ch := make(chan domain.AuthChallenge, 4)
	ch <- sess.challenge
	if sess.challenge.Kind == domain.AuthStepKindCompleted || sess.challenge.Kind == domain.AuthStepKindFailed {
		close(ch)
		return ch, nil
	}

	w := &authWatcher{
		ch:   ch,
		done: make(chan struct{}),
	}
	sess.watchers[w] = struct{}{}

	if ctx != nil {
		go func() {
			select {
			case <-ctx.Done():
				d.mu.Lock()
				if cur, exists := d.authSessions[sessionID]; exists {
					delete(cur.watchers, w)
				}
				w.close()
				d.mu.Unlock()
			case <-w.done:
			}
		}()
	}
	return ch, nil
}

func (d *Driver) Logout(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		return domain.WrapError(domain.ErrAccountNotReady, "mock driver is stopped")
	}
	d.status = domain.AccountStatusLoggedOut
	d.statusMsg = "logged out"
	for _, sess := range d.authSessions {
		for w := range sess.watchers {
			w.close()
		}
		clear(sess.watchers)
	}
	return nil
}
