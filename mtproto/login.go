package mtproto

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/session"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"go.laravel.com/model"

	"app/models"
)

const (
	LoginMethodQR    = "qr"
	LoginMethodPhone = "phone"

	LoginStateStarting         = "starting"
	LoginStateQRReady          = "qr_ready"
	LoginStateCodeRequired     = "code_required"
	LoginStatePasswordRequired = "password_required"
	LoginStateSaving           = "saving"
	LoginStateCompleted        = "completed"
	LoginStateFailed           = "failed"
	LoginStateExpired          = "expired"
	LoginStateCancelled        = "cancelled"

	DefaultLoginTTL      = 5 * time.Minute
	MaxConcurrentLogins  = 3
	terminalRetainWindow = 2 * time.Minute
)

var (
	ErrMTProtoNotConfigured  = errors.New("TELEGRAM_API_ID and TELEGRAM_API_HASH are not configured")
	ErrLoginSessionNotFound  = errors.New("login session not found or expired")
	ErrTooManyLoginSessions  = errors.New("too many active personal login sessions; cancel one or wait for expiry")
	ErrInvalidLoginMethod    = errors.New("login method must be qr or phone")
	ErrPhoneRequired         = errors.New("phone number is required for phone login")
	ErrLoginInvalidState     = errors.New("login session is not awaiting this step")
	ErrAccountOwnedByAnother = errors.New("this Telegram personal account is already registered by another user")
)

// AuthenticatedUser is the result returned by a LoginDriver once authentication
// completes AND the temporary MTProto connection has fully closed.
type AuthenticatedUser struct {
	TelegramID   int64
	Username     string
	DisplayName  string
	PhoneHint    string
	SessionBytes []byte
}

// LoginCallbacks lets a LoginDriver report state transitions and wait for
// interactive user inputs (login code / 2FA password) without leaking state.
type LoginCallbacks struct {
	SetQR        func(url string, expiresAt time.Time)
	WaitCode     func(ctx context.Context) (string, error)
	WaitPassword func(ctx context.Context) (string, error)
}

// LoginDriver executes one interactive MTProto login session and MUST close
// its network connection completely before returning AuthenticatedUser so the
// long-running telegram:mtproto runtime never hits AUTH_KEY_DUPLICATED.
type LoginDriver interface {
	Run(ctx context.Context, apiID int, apiHash, method, phone string, cb LoginCallbacks) (AuthenticatedUser, error)
}

// LoginSessionView is the safe JSON snapshot polled by the web console.
// Credentials, raw tokens, and session bytes are never included.
type LoginSessionView struct {
	ID           string `json:"id"`
	Method       string `json:"method"`
	State        string `json:"state"`
	QRURL        string `json:"qr_url,omitempty"`
	QRSVG        string `json:"qr_svg,omitempty"`
	QRExpiresAt  string `json:"qr_expires_at,omitempty"`
	ExpiresAt    string `json:"expires_at"`
	Error        string `json:"error,omitempty"`
	AccountID    int64  `json:"account_id,omitempty"`
	AccountLabel string `json:"account_label,omitempty"`
	PhoneHint    string `json:"phone_hint,omitempty"`
}

type loginSession struct {
	id          string
	ownerUserID int64
	method      string
	phoneHint   string
	expiresAt   time.Time

	cancel context.CancelFunc
	codeCh chan string
	passCh chan string

	mu           sync.Mutex
	state        string
	qrURL        string
	qrSVG        string
	qrExpiresAt  time.Time
	errMsg       string
	accountID    int64
	accountLabel string
	finishedAt   time.Time
}

func (s *loginSession) snapshot() LoginSessionView {
	s.mu.Lock()
	defer s.mu.Unlock()

	view := LoginSessionView{
		ID:           s.id,
		Method:       s.method,
		State:        s.state,
		ExpiresAt:    s.expiresAt.UTC().Format(time.RFC3339),
		Error:        s.errMsg,
		AccountID:    s.accountID,
		AccountLabel: s.accountLabel,
		PhoneHint:    s.phoneHint,
	}
	if s.state == LoginStateQRReady {
		view.QRURL = s.qrURL
		view.QRSVG = s.qrSVG
		if !s.qrExpiresAt.IsZero() {
			view.QRExpiresAt = s.qrExpiresAt.UTC().Format(time.RFC3339)
		}
	}

	return view
}

func (s *loginSession) isTerminal() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch s.state {
	case LoginStateCompleted, LoginStateFailed, LoginStateExpired, LoginStateCancelled:
		return true
	default:
		return false
	}
}

// LoginManager coordinates owner-scoped, time-bounded interactive Personal
// MTProto login flows in the web process.
type LoginManager struct {
	apiID   int
	apiHash string
	ttl     time.Duration
	driver  LoginDriver
	now     func() time.Time

	mu       sync.Mutex
	sessions map[string]*loginSession
}

func NewLoginManager(apiID int, apiHash string) *LoginManager {
	return &LoginManager{
		apiID:    apiID,
		apiHash:  strings.TrimSpace(apiHash),
		ttl:      DefaultLoginTTL,
		driver:   gotdLoginDriver{},
		now:      time.Now,
		sessions: map[string]*loginSession{},
	}
}

// Configured reports whether global TELEGRAM_API_ID and TELEGRAM_API_HASH are set.
func (m *LoginManager) Configured() bool {
	return m != nil && m.apiID > 0 && m.apiHash != ""
}

// SetDriver swaps the underlying MTProto login driver (intended for tests).
func (m *LoginManager) SetDriver(driver LoginDriver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.driver = driver
}

// SetTTL overrides the temporary login session TTL (intended for tests).
func (m *LoginManager) SetTTL(ttl time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ttl = ttl
}

// SetCredentials updates API credentials (intended for tests).
func (m *LoginManager) SetCredentials(apiID int, apiHash string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.apiID = apiID
	m.apiHash = strings.TrimSpace(apiHash)
}

func (m *LoginManager) reapLocked(now time.Time) {
	for id, sess := range m.sessions {
		sess.mu.Lock()
		terminal := sess.state == LoginStateCompleted || sess.state == LoginStateFailed ||
			sess.state == LoginStateExpired || sess.state == LoginStateCancelled
		if !terminal && now.After(sess.expiresAt) {
			sess.state = LoginStateExpired
			sess.errMsg = "Login session timed out after 5 minutes. Start a new session."
			sess.finishedAt = now
			sess.cancel()
			terminal = true
		}
		expiredRetain := terminal && !sess.finishedAt.IsZero() && now.Sub(sess.finishedAt) > terminalRetainWindow
		sess.mu.Unlock()

		if expiredRetain {
			delete(m.sessions, id)
		}
	}
}

// Start launches a new interactive QR or phone login session bound to ownerUserID.
// dbCtx carries the application's DB/encryption context (detached from the HTTP request).
func (m *LoginManager) Start(dbCtx context.Context, ownerUserID int64, method, phone string) (LoginSessionView, error) {
	m.mu.Lock()
	if m.apiID <= 0 || m.apiHash == "" {
		m.mu.Unlock()
		return LoginSessionView{}, ErrMTProtoNotConfigured
	}
	now := m.now()
	m.reapLocked(now)

	activeCount := 0
	for _, existing := range m.sessions {
		if existing.ownerUserID == ownerUserID && !existing.isTerminal() {
			activeCount++
		}
	}
	if activeCount >= MaxConcurrentLogins {
		m.mu.Unlock()
		return LoginSessionView{}, ErrTooManyLoginSessions
	}

	method = strings.ToLower(strings.TrimSpace(method))
	phone = strings.TrimSpace(phone)
	if method != LoginMethodQR && method != LoginMethodPhone {
		m.mu.Unlock()
		return LoginSessionView{}, ErrInvalidLoginMethod
	}
	if method == LoginMethodPhone && phone == "" {
		m.mu.Unlock()
		return LoginSessionView{}, ErrPhoneRequired
	}

	id := randomSessionID()
	ttl := m.ttl
	if ttl <= 0 {
		ttl = DefaultLoginTTL
	}
	apiID := m.apiID
	apiHash := m.apiHash
	driver := m.driver

	// Detach from the short-lived HTTP request cancellation while preserving
	// the application's DB/encryption context values.
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(dbCtx), ttl)

	sess := &loginSession{
		id:          id,
		ownerUserID: ownerUserID,
		method:      method,
		phoneHint:   MaskPhoneHint(phone),
		expiresAt:   now.Add(ttl),
		cancel:      cancel,
		codeCh:      make(chan string, 1),
		passCh:      make(chan string, 1),
		state:       LoginStateStarting,
	}
	m.sessions[id] = sess
	m.mu.Unlock()

	go m.runSession(runCtx, context.WithoutCancel(dbCtx), sess, driver, apiID, apiHash, method, phone)

	return sess.snapshot(), nil
}

func (m *LoginManager) runSession(
	runCtx context.Context,
	persistBase context.Context,
	sess *loginSession,
	driver LoginDriver,
	apiID int,
	apiHash string,
	method string,
	phone string,
) {
	defer sess.cancel()

	cb := LoginCallbacks{
		SetQR: func(qrURL string, expiresAt time.Time) {
			svg, err := RenderQRSVG(qrURL)
			if err != nil {
				return
			}
			sess.mu.Lock()
			if sess.state == LoginStateStarting || sess.state == LoginStateQRReady {
				sess.state = LoginStateQRReady
				sess.qrURL = qrURL
				sess.qrSVG = svg
				sess.qrExpiresAt = expiresAt
			}
			sess.mu.Unlock()
		},
		WaitCode: func(ctx context.Context) (string, error) {
			sess.mu.Lock()
			sess.state = LoginStateCodeRequired
			sess.mu.Unlock()

			select {
			case code := <-sess.codeCh:
				return code, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
		WaitPassword: func(ctx context.Context) (string, error) {
			sess.mu.Lock()
			sess.state = LoginStatePasswordRequired
			sess.mu.Unlock()

			select {
			case pass := <-sess.passCh:
				return pass, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
	}

	// driver.Run MUST close the temporary MTProto connection completely before
	// returning so telegram:mtproto can safely take exclusive ownership.
	authUser, err := driver.Run(runCtx, apiID, apiHash, method, phone, cb)
	if err != nil {
		sess.mu.Lock()
		if sess.state != LoginStateCancelled && sess.state != LoginStateExpired {
			if errors.Is(err, context.DeadlineExceeded) {
				sess.state = LoginStateExpired
				sess.errMsg = "Login session timed out. Start a new login to try again."
			} else if errors.Is(err, context.Canceled) {
				sess.state = LoginStateCancelled
			} else {
				sess.state = LoginStateFailed
				sess.errMsg = sanitizeLoginError(err)
			}
			sess.finishedAt = m.now()
		}
		sess.mu.Unlock()
		return
	}

	sess.mu.Lock()
	sess.state = LoginStateSaving
	sess.mu.Unlock()

	saveCtx, saveCancel := context.WithTimeout(persistBase, 10*time.Second)
	defer saveCancel()

	acc, err := persistPersonalAccount(saveCtx, sess.ownerUserID, authUser)
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if err != nil {
		sess.state = LoginStateFailed
		sess.errMsg = sanitizeLoginError(err)
		sess.finishedAt = m.now()
		return
	}

	sess.state = LoginStateCompleted
	sess.accountID = acc.ID
	sess.accountLabel = acc.Label()
	sess.finishedAt = m.now()
}

// Status returns the current view of a login session owned by ownerUserID.
func (m *LoginManager) Status(ownerUserID int64, sessionID string) (LoginSessionView, error) {
	m.mu.Lock()
	m.reapLocked(m.now())
	sess, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok || sess.ownerUserID != ownerUserID {
		return LoginSessionView{}, ErrLoginSessionNotFound
	}

	return sess.snapshot(), nil
}

// SubmitCode feeds the SMS / Telegram app login code to a waiting phone session.
func (m *LoginManager) SubmitCode(ownerUserID int64, sessionID, code string) (LoginSessionView, error) {
	m.mu.Lock()
	m.reapLocked(m.now())
	sess, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok || sess.ownerUserID != ownerUserID {
		return LoginSessionView{}, ErrLoginSessionNotFound
	}

	code = strings.TrimSpace(code)
	if code == "" {
		return LoginSessionView{}, errors.New("verification code is required")
	}

	sess.mu.Lock()
	if sess.state != LoginStateCodeRequired {
		sess.mu.Unlock()
		return sess.snapshot(), ErrLoginInvalidState
	}
	sess.mu.Unlock()

	select {
	case sess.codeCh <- code:
	default:
		return sess.snapshot(), ErrLoginInvalidState
	}

	return sess.snapshot(), nil
}

// SubmitPassword feeds the 2FA cloud password to a waiting QR or phone session.
func (m *LoginManager) SubmitPassword(ownerUserID int64, sessionID, password string) (LoginSessionView, error) {
	m.mu.Lock()
	m.reapLocked(m.now())
	sess, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok || sess.ownerUserID != ownerUserID {
		return LoginSessionView{}, ErrLoginSessionNotFound
	}
	if password == "" {
		return LoginSessionView{}, errors.New("2FA password is required")
	}

	sess.mu.Lock()
	if sess.state != LoginStatePasswordRequired {
		sess.mu.Unlock()
		return sess.snapshot(), ErrLoginInvalidState
	}
	sess.mu.Unlock()

	select {
	case sess.passCh <- password:
	default:
		return sess.snapshot(), ErrLoginInvalidState
	}

	return sess.snapshot(), nil
}

// Cancel aborts an active login session owned by ownerUserID.
func (m *LoginManager) Cancel(ownerUserID int64, sessionID string) error {
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok || sess.ownerUserID != ownerUserID {
		return ErrLoginSessionNotFound
	}

	sess.mu.Lock()
	if !isTerminalState(sess.state) {
		sess.state = LoginStateCancelled
		sess.finishedAt = m.now()
	}
	sess.mu.Unlock()
	sess.cancel()

	return nil
}

func isTerminalState(state string) bool {
	switch state {
	case LoginStateCompleted, LoginStateFailed, LoginStateExpired, LoginStateCancelled:
		return true
	default:
		return false
	}
}

func persistPersonalAccount(ctx context.Context, ownerUserID int64, authUser AuthenticatedUser) (*models.Account, error) {
	if authUser.TelegramID <= 0 || len(authUser.SessionBytes) == 0 {
		return nil, errors.New("incomplete Telegram session received")
	}

	existing, err := model.Query[models.Account]().
		WhereEq("kind", models.AccountKindPersonal).
		WhereEq("telegram_id", authUser.TelegramID).
		Get(ctx)
	if err != nil {
		return nil, err
	}

	if len(existing) > 0 {
		acc := existing[0]
		if acc.OwnerUserID != ownerUserID {
			return nil, ErrAccountOwnedByAnother
		}
		acc.Username = authUser.Username
		acc.DisplayName = authUser.DisplayName
		acc.SetSessionBytes(authUser.SessionBytes)
		acc.Enabled = true
		acc.Status = models.AccountStatusReady
		acc.StatusError = nil
		meta := acc.Meta()
		if authUser.PhoneHint != "" {
			meta.PhoneHint = authUser.PhoneHint
		}
		acc.SetMeta(meta)
		if err := model.Save(ctx, &acc); err != nil {
			return nil, err
		}

		return &acc, nil
	}

	acc := models.Account{
		OwnerUserID:  ownerUserID,
		Platform:     models.PlatformTelegram,
		Kind:         models.AccountKindPersonal,
		AccountType:  models.AccountKindPersonal,
		AuthType:     models.AuthTypeQRSession,
		ExternalID:   strconv.FormatInt(authUser.TelegramID, 10),
		TelegramID:   authUser.TelegramID,
		Username:     authUser.Username,
		DisplayName:  authUser.DisplayName,
		Enabled:      true,
		WriteEnabled: false, // Read-only safe mode by default (M1).
		Status:       models.AccountStatusReady,
	}
	acc.SetSessionBytes(authUser.SessionBytes)
	acc.SetMeta(models.AccountMeta{PhoneHint: authUser.PhoneHint})

	if err := model.Create(ctx, &acc); err != nil {
		return nil, err
	}

	return &acc, nil
}

func randomSessionID() string {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("sess-%d", time.Now().UnixNano())
	}

	return hex.EncodeToString(raw[:])
}

func sanitizeLoginError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrAccountOwnedByAnother) {
		return err.Error()
	}
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 220 {
		msg = msg[:220] + "…"
	}

	return msg
}

type gotdLoginDriver struct{}

func (gotdLoginDriver) Run(ctx context.Context, apiID int, apiHash, method, phone string, cb LoginCallbacks) (AuthenticatedUser, error) {
	mem := &session.StorageMemory{}
	dispatcher := tg.NewUpdateDispatcher()
	loggedIn := qrlogin.OnLoginToken(dispatcher)

	client := gotd.NewClient(apiID, apiHash, gotd.Options{
		SessionStorage: mem,
		UpdateHandler:  dispatcher,
		Device: gotd.DeviceConfig{
			DeviceModel:   "Telegram Console",
			SystemVersion: "Linux",
			AppVersion:    "2.0",
		},
	})

	var self *tg.User
	runErr := client.Run(ctx, func(ctx context.Context) error {
		switch method {
		case LoginMethodQR:
			qrAuth := qrlogin.NewQR(client.API(), apiID, apiHash, qrlogin.Options{
				Migrate:  client.MigrateTo,
				Password: cb.WaitPassword,
			})
			authorization, err := qrAuth.Auth(ctx, loggedIn, func(_ context.Context, token qrlogin.Token) error {
				if cb.SetQR != nil {
					cb.SetQR(token.URL(), token.Expires())
				}

				return nil
			})
			if err != nil {
				return err
			}
			self = extractAuthUser(authorization)

		case LoginMethodPhone:
			sent, err := client.Auth().SendCode(ctx, phone, auth.SendCodeOptions{})
			if err != nil {
				return err
			}
			sentCode, ok := sent.(*tg.AuthSentCode)
			if !ok {
				return errors.New("unexpected Telegram sendCode response")
			}

			code, err := cb.WaitCode(ctx)
			if err != nil {
				return err
			}

			authorization, err := client.Auth().SignIn(ctx, phone, code, sentCode.PhoneCodeHash)
			if errors.Is(err, auth.ErrPasswordAuthNeeded) {
				password, passErr := cb.WaitPassword(ctx)
				if passErr != nil {
					return passErr
				}
				authorization, err = client.Auth().Password(ctx, password)
			}
			if err != nil {
				return err
			}
			self = extractAuthUser(authorization)

		default:
			return ErrInvalidLoginMethod
		}

		if self == nil {
			fetched, err := client.Self(ctx)
			if err != nil {
				return err
			}
			self = fetched
		}

		// Returning nil cleanly closes the temporary MTProto connection inside
		// client.Run before control returns to persistPersonalAccount.
		return nil
	})
	if runErr != nil {
		return AuthenticatedUser{}, runErr
	}

	rawSession, err := mem.LoadSession(context.Background())
	if err != nil || len(rawSession) == 0 {
		return AuthenticatedUser{}, errors.New("failed to export MTProto session")
	}
	if self == nil || self.ID <= 0 {
		return AuthenticatedUser{}, errors.New("failed to resolve authenticated Telegram user")
	}

	displayName := strings.TrimSpace(strings.TrimSpace(self.FirstName) + " " + strings.TrimSpace(self.LastName))
	hint := MaskPhoneHint(phone)
	if hint == "" && self.Phone != "" {
		hint = MaskPhoneHint("+" + self.Phone)
	}

	return AuthenticatedUser{
		TelegramID:   self.ID,
		Username:     self.Username,
		DisplayName:  displayName,
		PhoneHint:    hint,
		SessionBytes: rawSession,
	}, nil
}

func extractAuthUser(authorization *tg.AuthAuthorization) *tg.User {
	if authorization == nil {
		return nil
	}
	u, ok := authorization.User.(*tg.User)
	if !ok {
		return nil
	}

	return u
}
