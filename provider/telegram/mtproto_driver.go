package telegram

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

var mtprotoConfigSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["api_id", "api_hash"],
  "properties": {
    "api_id": {
      "type": "integer",
      "title": "API ID",
      "description": "Telegram API ID from https://my.telegram.org"
    },
    "api_hash": {
      "type": "string",
      "title": "API Hash",
      "description": "Telegram API hash from https://my.telegram.org",
      "secret": true
    },
    "phone_number": {
      "type": "string",
      "title": "Phone Number",
      "description": "International phone number for interactive login (e.g. +15551234567)"
    },
    "session_data": {
      "type": "string",
      "title": "Session Data",
      "description": "Previously exported encrypted/encoded MTProto session string",
      "secret": true
    },
    "bridge_url": {
      "type": "string",
      "title": "MTProto JSON Bridge URL",
      "description": "HTTP JSON-RPC MTProto gateway endpoint (required unless use_in_memory_transport is enabled)"
    },
    "use_in_memory_transport": {
      "type": "boolean",
      "title": "Use In-Memory Simulator",
      "description": "Explicitly opt into the deterministic in-memory MTProto simulator for local development or testing",
      "default": false
    },
    "default_channel_id": {
      "type": "string",
      "title": "Default Channel ID",
      "description": "Default Telegram channel ID used by PublishingPort when telegram.chat_id is omitted"
    }
  }
}`)

func mtprotoStaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimeMTProto,
		capability.AuthCode,
		capability.MessagingSend,
		capability.MessagingReply,
		capability.MessagingRecall,
		capability.MessagingEdit,
		capability.MessagingForward,
		capability.MessagingHistory,
		capability.MessagingMarkRead,
		capability.DirectoryTargets,
		capability.DirectoryContacts,
		capability.DirectorySync,
		capability.RoomRead,
		capability.RoomMembers,
		capability.RoomTopic,
		capability.RoomAnnounce,
		capability.RoomModerate,
		capability.RoomPin,
		capability.PublishText,
		capability.PublishImage,
		capability.PublishVideo,
		capability.PublishDelete,
		capability.EngageCommentsRead,
		capability.EngageCommentsReply,
		capability.EngageCommentsDelete,
		capability.EngageReaction,
		capability.MediaUpload,
		capability.MediaDownload,
		capability.AnalyticsAccount,
		capability.AnalyticsContent,
	)
}

// MTProtoFactoryOption customizes an MTProtoFactory.
type MTProtoFactoryOption func(*MTProtoFactory)

// WithMTProtoTransportFactory injects a custom transport constructor per driver.
func WithMTProtoTransportFactory(fn func(cfg provider.AccountConfig) MTProtoTransport) MTProtoFactoryOption {
	return func(f *MTProtoFactory) {
		f.transportFactory = fn
	}
}

// WithMTProtoHTTPClient sets the HTTP client used by JSONBridgeMTProtoTransport.
func WithMTProtoHTTPClient(client *http.Client) MTProtoFactoryOption {
	return func(f *MTProtoFactory) {
		f.httpClient = client
	}
}

// WithAllowInMemoryFallback permits NewDriver to fall back to InMemoryMTProtoTransport
// when neither a transport factory nor config.bridge_url is supplied.
// Disabled by default to prevent accidental production simulation.
func WithAllowInMemoryFallback(allow bool) MTProtoFactoryOption {
	return func(f *MTProtoFactory) {
		f.allowInMemory = allow
	}
}

// MTProtoFactory implements provider.ProviderFactory for telegram.mtproto.
type MTProtoFactory struct {
	transportFactory func(cfg provider.AccountConfig) MTProtoTransport
	httpClient       *http.Client
	allowInMemory    bool
}

var _ provider.ProviderFactory = (*MTProtoFactory)(nil)

// NewMTProtoFactory constructs a ProviderFactory for telegram.mtproto.
func NewMTProtoFactory(opts ...MTProtoFactoryOption) *MTProtoFactory {
	f := &MTProtoFactory{}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor publishes static metadata, ConfigSchema, and capabilities for telegram.mtproto.
func (f *MTProtoFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          MTProtoProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelOfficial,
		AccountKind:   provider.AccountKindPersonal,
		DisplayName:   "Telegram User Account (MTProto)",
		Description:   "Telegram MTProto user-account adapter supporting Phone/Code/2FA authentication, history, dialogs, moderation, publishing, engagement, media, and analytics",
		Version:       "1.0.0",
		StaticCaps:    mtprotoStaticCaps(),
		ConfigSchema:  slices.Clone(mtprotoConfigSchema),
		ExtraSchemas:  slices.Clone(botExtraSchemas),
	}
}

// NewDriver constructs an MTProtoDriver for cfg and host services.
func (f *MTProtoFactory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, wrapTransportError("context", ctx.Err())
	}
	var tr MTProtoTransport
	if f.transportFactory != nil {
		tr = f.transportFactory(cfg)
	}
	if tr == nil {
		if bridgeURL := configString(cfg.Config, "bridge_url"); bridgeURL != "" {
			tr = NewJSONBridgeMTProtoTransport(bridgeURL, f.httpClient)
		} else if f.allowInMemory || configBool(cfg.Config, "use_in_memory_transport") {
			tr = NewInMemoryMTProtoTransport()
		} else {
			return nil, domain.WrapError(
				domain.ErrInvalidArgument,
				"telegram.mtproto requires config.bridge_url (or explicit config.use_in_memory_transport=true for local simulation)",
				domain.WithRemediation("Set config.bridge_url to an external MTProto JSON bridge endpoint, or explicitly set use_in_memory_transport=true for development/testing."),
			)
		}
	}
	return newMTProtoDriver(f.Descriptor(), cfg, host, tr), nil
}

type mtAuthWatcher struct {
	ch   chan domain.AuthChallenge
	done chan struct{}
	once sync.Once
}

func (w *mtAuthWatcher) close() {
	w.once.Do(func() {
		close(w.done)
		close(w.ch)
	})
}

type mtAuthSession struct {
	phone         string
	phoneCodeHash string
	challenge     domain.AuthChallenge
	watchers      map[*mtAuthWatcher]struct{}
}

// MTProtoDriver implements AccountDriver, AuthPort, MessagingPort, DirectoryPort,
// RoomModerationPort, PublishingPort, EngagementPort, MediaPort, and AnalyticsPort
// for telegram.mtproto.
type MTProtoDriver struct {
	mu sync.RWMutex

	desc             provider.ProviderDescriptor
	cfg              provider.AccountConfig
	host             provider.HostServices
	now              func() time.Time
	transport        MTProtoTransport
	apiID            int64
	apiHash          string
	phoneNumber      string
	sessionData      string
	defaultChannelID string

	lifeGen      uint64
	started      bool
	status       domain.AccountStatus
	statusMsg    string
	me           *MTProtoUser
	events       chan domain.EventEnvelope
	eventsClosed bool

	seq          uint64
	authSessions map[string]*mtAuthSession
	publications map[string]domain.Publication
}

var (
	_ provider.AccountDriver      = (*MTProtoDriver)(nil)
	_ provider.AuthPort           = (*MTProtoDriver)(nil)
	_ provider.MessagingPort      = (*MTProtoDriver)(nil)
	_ provider.DirectoryPort      = (*MTProtoDriver)(nil)
	_ provider.RoomModerationPort = (*MTProtoDriver)(nil)
	_ provider.PublishingPort     = (*MTProtoDriver)(nil)
	_ provider.EngagementPort     = (*MTProtoDriver)(nil)
	_ provider.MediaPort          = (*MTProtoDriver)(nil)
	_ provider.AnalyticsPort      = (*MTProtoDriver)(nil)
)

func newMTProtoDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, host provider.HostServices, tr MTProtoTransport) *MTProtoDriver {
	nowFn := host.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if cfg.AccountID == "" {
		cfg.AccountID = "telegram-mtproto"
	}
	if cfg.Platform == "" {
		cfg.Platform = Platform
	}
	return &MTProtoDriver{
		desc:             desc,
		cfg:              cfg,
		host:             host,
		now:              nowFn,
		transport:        tr,
		apiID:            configInt64(cfg.Config, "api_id"),
		apiHash:          configString(cfg.Config, "api_hash"),
		phoneNumber:      configString(cfg.Config, "phone_number"),
		sessionData:      configString(cfg.Config, "session_data"),
		defaultChannelID: configString(cfg.Config, "default_channel_id"),
		status:           domain.AccountStatusStopped,
		statusMsg:        "stopped",
		events:           make(chan domain.EventEnvelope, 128),
		authSessions:     make(map[string]*mtAuthSession),
		publications:     make(map[string]domain.Publication),
	}
}

func (d *MTProtoDriver) Descriptor() provider.ProviderDescriptor { return d.desc }

func (d *MTProtoDriver) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return wrapTransportError("context", ctx.Err())
	}

	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return nil
	}
	d.lifeGen++
	gen := d.lifeGen
	apiID, apiHash, sessData := d.apiID, d.apiHash, d.sessionData
	d.mu.Unlock()

	if err := d.transport.Connect(ctx, apiID, apiHash, sessData); err != nil {
		return err
	}
	authed, me, err := d.transport.IsAuthorized(ctx)
	if err != nil {
		_ = d.transport.Disconnect(context.Background())
		return err
	}

	d.mu.Lock()
	if d.lifeGen != gen {
		d.mu.Unlock()
		_ = d.transport.Disconnect(context.Background())
		return domain.WrapError(domain.ErrAccountNotReady, "telegram.mtproto driver stopped during start")
	}
	if d.eventsClosed || d.events == nil {
		d.events = make(chan domain.EventEnvelope, 128)
		d.eventsClosed = false
	}
	d.started = true
	if authed {
		d.me = me
		d.status = domain.AccountStatusOnline
		if me != nil {
			d.statusMsg = fmt.Sprintf("online as %s", me.displayName())
		} else {
			d.statusMsg = "online"
		}
	} else {
		d.status = domain.AccountStatusAuthRequired
		d.statusMsg = "interactive phone/code authentication required"
	}
	d.mu.Unlock()
	return nil
}

func (d *MTProtoDriver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("context", ctx.Err())
	}

	d.mu.Lock()
	d.lifeGen++
	if !d.started {
		d.status = domain.AccountStatusStopped
		d.statusMsg = "stopped"
		d.mu.Unlock()
		return nil
	}
	d.started = false
	d.status = domain.AccountStatusStopped
	d.statusMsg = "stopped"
	for _, sess := range d.authSessions {
		for w := range sess.watchers {
			w.close()
		}
		clear(sess.watchers)
	}
	if !d.eventsClosed && d.events != nil {
		close(d.events)
		d.eventsClosed = true
	}
	d.mu.Unlock()

	return d.transport.Disconnect(context.Background())
}

func (d *MTProtoDriver) Health(ctx context.Context) provider.HealthReport {
	d.mu.RLock()
	defer d.mu.RUnlock()
	details := map[string]any{
		"account_id": d.cfg.AccountID,
		"provider":   d.desc.Type,
		"started":    d.started,
	}
	if d.me != nil {
		details["user_id"] = d.me.ID
		details["username"] = d.me.Username
	}
	return provider.HealthReport{
		Status:    d.status,
		Message:   d.statusMsg,
		CheckedAt: d.now(),
		Details:   details,
	}
}

func (d *MTProtoDriver) ResolveCapabilities(ctx context.Context) capability.Report {
	d.mu.RLock()
	status := d.status
	static := d.desc.StaticCaps.Clone()
	d.mu.RUnlock()

	rep := capability.Report{
		StaticCaps:      static,
		ActiveCaps:      capability.NewSet(),
		DisabledReasons: make(map[capability.Cap]i18n.Text),
	}

	switch status {
	case domain.AccountStatusOnline, domain.AccountStatusDegraded:
		rep.ActiveCaps = static.Clone()
	case domain.AccountStatusAuthRequired, domain.AccountStatusLoggedOut:
		reason := i18n.Text{
			Key:     "telegram.mtproto.capability.auth_required",
			Literal: "Telegram MTProto account requires phone/code authentication",
		}
		for _, c := range static.Slice() {
			cat := capability.Category(c)
			if cat == "runtime" || cat == "auth" {
				rep.ActiveCaps.Add(c)
			} else {
				rep.Disable(c, reason)
			}
		}
	default:
		reason := i18n.Text{
			Key:     "telegram.mtproto.capability.stopped",
			Literal: "Telegram MTProto account is stopped",
		}
		for _, c := range static.Slice() {
			rep.Disable(c, reason)
		}
	}
	return rep
}

func (d *MTProtoDriver) Events() <-chan domain.EventEnvelope {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.events
}

// ExportSession exports the serialized MTProto session string for encrypted persistence.
func (d *MTProtoDriver) ExportSession(ctx context.Context) (string, error) {
	if err := d.requireOnline(); err != nil {
		return "", err
	}
	sess, err := d.transport.ExportSession(ctx)
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	d.sessionData = sess
	d.mu.Unlock()
	return sess, nil
}

// GetSessionConfigPatch returns session_data for encrypted persistence when authorized.
func (d *MTProtoDriver) GetSessionConfigPatch(_ context.Context) (map[string]any, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.status != domain.AccountStatusOnline || d.sessionData == "" {
		return nil, nil
	}
	return map[string]any{"session_data": d.sessionData}, nil
}

// ClearSessionConfigKeys returns session_data to remove from Account.Config on Logout.
func (d *MTProtoDriver) ClearSessionConfigKeys() []string {
	return []string{"session_data"}
}

func (d *MTProtoDriver) requireOnline() error {
	d.mu.RLock()
	started, status := d.started, d.status
	d.mu.RUnlock()
	if !started || status == domain.AccountStatusStopped || status == domain.AccountStatusError {
		return domain.WrapError(domain.ErrAccountNotReady, fmt.Sprintf("telegram.mtproto account %q is not running (status=%s)", d.cfg.AccountID, status))
	}
	if status == domain.AccountStatusAuthRequired || status == domain.AccountStatusLoggedOut {
		return domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("telegram.mtproto account %q requires authentication", d.cfg.AccountID))
	}
	return nil
}

func (d *MTProtoDriver) nextIDLocked(prefix string) string {
	d.seq++
	return fmt.Sprintf("%s-%d", prefix, d.seq)
}

func (d *MTProtoDriver) emitEventLocked(ev domain.EventEnvelope) {
	if d.eventsClosed || d.events == nil {
		return
	}
	if ev.EventID == "" {
		ev.EventID = d.nextIDLocked("tg-mt-evt")
	}
	if ev.AccountID == "" {
		ev.AccountID = d.cfg.AccountID
	}
	if ev.Platform == "" {
		ev.Platform = Platform
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = d.now()
	}
	select {
	case d.events <- ev:
	default:
	}
}

func (d *MTProtoDriver) broadcastAuthLocked(sess *mtAuthSession, ch domain.AuthChallenge) {
	sess.challenge = ch
	for w := range sess.watchers {
		select {
		case w.ch <- ch:
		default:
		}
		if ch.Kind == domain.AuthStepKindCompleted || ch.Kind == domain.AuthStepKindFailed {
			w.close()
			delete(sess.watchers, w)
		}
	}
}

// -----------------------------------------------------------------------------
// AuthPort (Phone -> SMS/App Code -> Optional 2FA Password -> Completed)
// -----------------------------------------------------------------------------

func (d *MTProtoDriver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	d.mu.RLock()
	started := d.started
	phone := d.phoneNumber
	d.mu.RUnlock()

	if !started {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "mtproto driver must be started before StartAuth")
	}
	if p := configString(req.Params, "phone_number"); p != "" {
		phone = p
	}
	if phone == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "phone_number is required to start telegram.mtproto authentication")
	}

	hash, err := d.transport.SendCode(ctx, phone)
	if err != nil {
		return domain.AuthChallenge{}, err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "mtproto driver must be started before StartAuth")
	}
	sessID := d.nextIDLocked("mt-auth")
	ch := domain.AuthChallenge{
		SessionID:   sessID,
		AccountID:   d.cfg.AccountID,
		Kind:        domain.AuthStepKindSMSCode,
		Prompt:      fmt.Sprintf("Enter the Telegram verification code sent to %s", phone),
		ChallengeID: hash,
		ExpiresAt:   d.now().Add(5 * time.Minute),
		Extras:      domain.Extras{"telegram.phone_number": phone},
	}
	d.authSessions[sessID] = &mtAuthSession{
		phone:         phone,
		phoneCodeHash: hash,
		challenge:     ch,
		watchers:      make(map[*mtAuthWatcher]struct{}),
	}
	return ch, nil
}

func (d *MTProtoDriver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	d.mu.RLock()
	if !d.started {
		d.mu.RUnlock()
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "mtproto driver must be started before SubmitAuth")
	}
	gen := d.lifeGen
	sess, ok := d.authSessions[sub.SessionID]
	if !ok {
		d.mu.RUnlock()
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("auth session %q not found", sub.SessionID))
	}
	phone := sess.phone
	codeHash := sess.phoneCodeHash
	curKind := sess.challenge.Kind
	d.mu.RUnlock()

	switch curKind {
	case domain.AuthStepKindSMSCode:
		code := strings.TrimSpace(sub.Code)
		if code == "" {
			code = strings.TrimSpace(sub.Fields["code"])
		}
		if code == "" {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "verification code must not be empty")
		}
		res, err := d.transport.SignIn(ctx, phone, codeHash, code)
		if err != nil {
			return domain.AuthChallenge{}, err
		}

		d.mu.Lock()
		defer d.mu.Unlock()
		if !d.started || d.lifeGen != gen {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "mtproto driver stopped during SubmitAuth")
		}
		if res.NeedPassword {
			prompt := "Enter your Telegram 2FA cloud password"
			if res.PasswordHint != "" {
				prompt += fmt.Sprintf(" (hint: %s)", res.PasswordHint)
			}
			ch := domain.AuthChallenge{
				SessionID:   sub.SessionID,
				AccountID:   d.cfg.AccountID,
				Kind:        domain.AuthStepKindPassword,
				Prompt:      prompt,
				ChallengeID: codeHash,
				ExpiresAt:   d.now().Add(5 * time.Minute),
				Extras:      domain.Extras{"telegram.password_hint": res.PasswordHint},
			}
			d.broadcastAuthLocked(sess, ch)
			return ch, nil
		}
		return d.completeAuthLocked(sess, sub.SessionID, res.User, res.SessionData), nil

	case domain.AuthStepKindPassword:
		password := sub.Secret
		if password == "" {
			password = sub.Code
		}
		if password == "" {
			password = sub.Fields["password"]
		}
		if password == "" {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "2FA password must not be empty")
		}
		user, sessionData, err := d.transport.CheckPassword(ctx, password)
		if err != nil {
			return domain.AuthChallenge{}, err
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		if !d.started || d.lifeGen != gen {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "mtproto driver stopped during SubmitAuth")
		}
		return d.completeAuthLocked(sess, sub.SessionID, user, sessionData), nil

	default:
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("auth session %q is in state %q and cannot accept submissions", sub.SessionID, curKind))
	}
}

func (d *MTProtoDriver) completeAuthLocked(sess *mtAuthSession, sessionID string, user *MTProtoUser, sessionData string) domain.AuthChallenge {
	d.me = user
	d.sessionData = sessionData
	d.status = domain.AccountStatusOnline
	handle := ""
	displayName := d.cfg.DisplayName
	if user != nil {
		if user.Username != "" {
			handle = "@" + user.Username
		}
		displayName = user.displayName()
		d.statusMsg = fmt.Sprintf("online as %s", displayName)
	} else {
		d.statusMsg = "online"
	}

	acc := domain.Account{
		AccountID:   d.cfg.AccountID,
		ProviderID:  d.desc.Type,
		Platform:    Platform,
		DisplayName: displayName,
		Handle:      handle,
		Status:      d.status,
		UpdatedAt:   d.now(),
	}
	ch := domain.AuthChallenge{
		SessionID: sessionID,
		AccountID: d.cfg.AccountID,
		Kind:      domain.AuthStepKindCompleted,
		Prompt:    "Telegram MTProto authentication completed",
		Account:   &acc,
		Extras:    domain.Extras{"telegram.session_data": sessionData},
	}
	d.broadcastAuthLocked(sess, ch)
	d.emitEventLocked(domain.EventEnvelope{
		Topic:   "event.account.status",
		Account: &acc,
	})
	return ch
}

func (d *MTProtoDriver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.Lock()
	if !d.started {
		d.mu.Unlock()
		return nil, domain.WrapError(domain.ErrAccountNotReady, "mtproto driver must be started before WatchAuth")
	}
	sess, ok := d.authSessions[sessionID]
	if !ok {
		d.mu.Unlock()
		return nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("auth session %q not found", sessionID))
	}
	w := &mtAuthWatcher{
		ch:   make(chan domain.AuthChallenge, 8),
		done: make(chan struct{}),
	}
	cur := sess.challenge
	w.ch <- cur
	if cur.Kind == domain.AuthStepKindCompleted || cur.Kind == domain.AuthStepKindFailed {
		w.close()
		d.mu.Unlock()
		return w.ch, nil
	}
	sess.watchers[w] = struct{}{}
	d.mu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
			d.mu.Lock()
			delete(sess.watchers, w)
			d.mu.Unlock()
			w.close()
		case <-w.done:
		}
	}()
	return w.ch, nil
}

func (d *MTProtoDriver) Logout(ctx context.Context) error {
	d.mu.RLock()
	started := d.started
	d.mu.RUnlock()
	if !started {
		return domain.WrapError(domain.ErrAccountNotReady, "mtproto driver must be started before Logout")
	}
	if err := d.transport.Logout(ctx); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.me = nil
	d.sessionData = ""
	if d.started {
		d.status = domain.AccountStatusLoggedOut
		d.statusMsg = "logged out"
		acc := domain.Account{
			AccountID:  d.cfg.AccountID,
			ProviderID: d.desc.Type,
			Platform:   Platform,
			Status:     d.status,
			UpdatedAt:  d.now(),
		}
		d.emitEventLocked(domain.EventEnvelope{
			Topic:   "event.account.status",
			Account: &acc,
		})
	}
	return nil
}

// -----------------------------------------------------------------------------
// MessagingPort
// -----------------------------------------------------------------------------

func (d *MTProtoDriver) resolveMTProtoMedia(ctx context.Context, refs []domain.MediaRef) ([]domain.MediaRef, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	out := make([]domain.MediaRef, 0, len(refs))
	for _, ref := range refs {
		if mid, ok := ref.Extras.GetString("telegram.media_id"); ok && mid != "" {
			out = append(out, ref.Clone())
			continue
		}
		if ref.State() == domain.MediaRefStateInline || ref.State() == domain.MediaRefStateBlob {
			uploaded, err := d.UploadMedia(ctx, provider.UploadMediaRequest{Ref: ref})
			if err != nil {
				return nil, err
			}
			out = append(out, uploaded)
			continue
		}
		out = append(out, ref.Clone())
	}
	return out, nil
}

func (d *MTProtoDriver) toDomainMessage(m MTProtoMessage) domain.Message {
	kind := m.Kind
	if kind == domain.MessageKindUnspecified {
		if len(m.Media) > 0 {
			if strings.HasPrefix(m.Media[0].MimeType, "video/") {
				kind = domain.MessageKindVideo
			} else if strings.HasPrefix(m.Media[0].MimeType, "image/") {
				kind = domain.MessageKindImage
			} else if strings.HasPrefix(m.Media[0].MimeType, "audio/") {
				kind = domain.MessageKindAudio
			} else {
				kind = domain.MessageKindFile
			}
		} else {
			kind = domain.MessageKindText
		}
	}
	var mediaCopy []domain.MediaRef
	if len(m.Media) > 0 {
		mediaCopy = make([]domain.MediaRef, len(m.Media))
		for i, ref := range m.Media {
			mediaCopy[i] = ref.Clone()
		}
	}
	return domain.Message{
		MessageID:        m.MessageID,
		AccountID:        d.cfg.AccountID,
		Platform:         Platform,
		TargetID:         m.ChatID,
		SenderID:         m.SenderID,
		SenderName:       m.SenderName,
		Kind:             kind,
		Text:             m.Text,
		Media:            mediaCopy,
		ReplyToMessageID: m.ReplyToMessageID,
		IsOutgoing:       m.IsOutgoing,
		IsEdited:         m.IsEdited,
		Timestamp:        m.Timestamp,
	}
}

func (d *MTProtoDriver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	resolvedMedia, err := d.resolveMTProtoMedia(ctx, req.Media)
	if err != nil {
		return domain.Message{}, err
	}
	m, err := d.transport.SendMessage(ctx, MTProtoSendRequest{
		ChatID: req.TargetID,
		Kind:   req.Kind,
		Text:   req.Text,
		Media:  resolvedMedia,
		Extras: req.Extras,
	})
	if err != nil {
		return domain.Message{}, err
	}
	return d.toDomainMessage(m), nil
}

func (d *MTProtoDriver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	resolvedMedia, err := d.resolveMTProtoMedia(ctx, req.Media)
	if err != nil {
		return domain.Message{}, err
	}
	m, err := d.transport.SendMessage(ctx, MTProtoSendRequest{
		ChatID:           req.TargetID,
		Kind:             req.Kind,
		Text:             req.Text,
		Media:            resolvedMedia,
		ReplyToMessageID: req.ReplyToMessageID,
		Extras:           req.Extras,
	})
	if err != nil {
		return domain.Message{}, err
	}
	return d.toDomainMessage(m), nil
}

func (d *MTProtoDriver) RecallMessage(ctx context.Context, req provider.RecallMessageRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	return d.transport.DeleteMessage(ctx, req.TargetID, req.MessageID)
}

func (d *MTProtoDriver) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	m, err := d.transport.EditMessage(ctx, req.TargetID, req.MessageID, req.Text)
	if err != nil {
		return domain.Message{}, err
	}
	return d.toDomainMessage(m), nil
}

func (d *MTProtoDriver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	if len(req.DestinationTargetIDs) == 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "destination_target_ids must not be empty")
	}
	out := make([]domain.Message, 0, len(req.DestinationTargetIDs))
	for _, dst := range req.DestinationTargetIDs {
		m, err := d.transport.ForwardMessage(ctx, req.SourceTargetID, req.MessageID, dst)
		if err != nil {
			return nil, err
		}
		out = append(out, d.toDomainMessage(m))
	}
	return out, nil
}

func (d *MTProtoDriver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	msgs, err := d.transport.GetHistory(ctx, req.TargetID, req.PageSize, req.BeforeMessageID)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	out := make([]domain.Message, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, d.toDomainMessage(m))
	}
	return provider.ListMessagesResult{Messages: out}, nil
}

func (d *MTProtoDriver) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	return d.transport.MarkRead(ctx, req.TargetID, req.UpToMessageID)
}

// -----------------------------------------------------------------------------
// DirectoryPort
// -----------------------------------------------------------------------------

func (d *MTProtoDriver) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListTargetsResult{}, err
	}
	dialogs, err := d.transport.GetDialogs(ctx)
	if err != nil {
		return provider.ListTargetsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	out := make([]domain.Target, 0, len(dialogs))
	for _, dlg := range dialogs {
		if req.Kind != "" && dlg.Kind != req.Kind {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(dlg.Title), q) && !strings.Contains(strings.ToLower(dlg.ChatID), q) {
			continue
		}
		out = append(out, domain.Target{
			TargetID:    dlg.ChatID,
			AccountID:   d.cfg.AccountID,
			Platform:    Platform,
			Kind:        dlg.Kind,
			Name:        dlg.Title,
			UnreadCount: dlg.UnreadCount,
			MemberCount: dlg.MemberCount,
		})
	}
	if req.PageSize > 0 && int32(len(out)) > req.PageSize {
		out = out[:req.PageSize]
	}
	return provider.ListTargetsResult{Targets: out}, nil
}

func (d *MTProtoDriver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Contact{}, err
	}
	contacts, err := d.transport.GetContacts(ctx)
	if err != nil {
		return domain.Contact{}, err
	}
	for _, u := range contacts {
		if u.ID == contactID {
			handle := ""
			if u.Username != "" {
				handle = "@" + u.Username
			}
			return domain.Contact{
				ContactID: u.ID,
				AccountID: d.cfg.AccountID,
				Platform:  Platform,
				Name:      u.displayName(),
				Handle:    handle,
				Bio:       u.Bio,
				IsFriend:  true,
				UpdatedAt: d.now(),
			}, nil
		}
	}
	return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("contact %q not found", contactID))
}

func (d *MTProtoDriver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SearchContactsResult{}, err
	}
	contacts, err := d.transport.GetContacts(ctx)
	if err != nil {
		return provider.SearchContactsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	out := make([]domain.Contact, 0, len(contacts))
	for _, u := range contacts {
		name := u.displayName()
		handle := ""
		if u.Username != "" {
			handle = "@" + u.Username
		}
		if q != "" &&
			!strings.Contains(strings.ToLower(name), q) &&
			!strings.Contains(strings.ToLower(handle), q) &&
			!strings.Contains(strings.ToLower(u.ID), q) {
			continue
		}
		out = append(out, domain.Contact{
			ContactID: u.ID,
			AccountID: d.cfg.AccountID,
			Platform:  Platform,
			Name:      name,
			Handle:    handle,
			Bio:       u.Bio,
			IsFriend:  true,
			UpdatedAt: d.now(),
		})
	}
	if req.PageSize > 0 && int32(len(out)) > req.PageSize {
		out = out[:req.PageSize]
	}
	return provider.SearchContactsResult{Contacts: out}, nil
}

func (d *MTProtoDriver) SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error) {
	return domain.Contact{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.mtproto contact alias mutation is not enabled",
		domain.WithRemediation("Update local contact metadata in Society."),
	)
}

func (d *MTProtoDriver) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	var res provider.SyncDirectoryResult
	if req.IncludeContacts || !req.IncludeRooms {
		contacts, err := d.transport.GetContacts(ctx)
		if err != nil {
			return provider.SyncDirectoryResult{}, err
		}
		res.ContactsSynced = int32(len(contacts))
	}
	if req.IncludeRooms || !req.IncludeContacts {
		dialogs, err := d.transport.GetDialogs(ctx)
		if err != nil {
			return provider.SyncDirectoryResult{}, err
		}
		res.TargetsSynced = int32(len(dialogs))
	}
	res.SyncedAt = d.now()
	return res, nil
}

func (d *MTProtoDriver) HandleFriendship(ctx context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return provider.HandleFriendshipResult{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.mtproto does not support friendship approval workflows",
		domain.WithRemediation("Telegram uses asymmetric contacts rather than friend requests."),
	)
}

// -----------------------------------------------------------------------------
// RoomModerationPort
// -----------------------------------------------------------------------------

func (d *MTProtoDriver) GetRoom(ctx context.Context, roomID string) (domain.Room, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Room{}, err
	}
	chat, err := d.transport.GetChat(ctx, roomID)
	if err != nil {
		return domain.Room{}, err
	}
	return domain.Room{
		RoomID:       chat.ChatID,
		AccountID:    d.cfg.AccountID,
		Platform:     Platform,
		Topic:        chat.Title,
		Announcement: chat.About,
		OwnerID:      chat.OwnerID,
		MemberCount:  chat.MemberCount,
	}, nil
}

func (d *MTProtoDriver) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	members, err := d.transport.GetChatMembers(ctx, req.RoomID)
	if err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	out := make([]domain.RoomMember, 0, len(members))
	for _, m := range members {
		out = append(out, domain.RoomMember{
			MemberID: m.MemberID,
			RoomID:   req.RoomID,
			Name:     m.Name,
			Role:     m.Role,
			Muted:    m.Muted,
		})
	}
	if req.PageSize > 0 && int32(len(out)) > req.PageSize {
		out = out[:req.PageSize]
	}
	return provider.ListRoomMembersResult{Members: out}, nil
}

func (d *MTProtoDriver) AddRoomMembers(ctx context.Context, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	if err := d.transport.AddChatMembers(ctx, req.RoomID, req.MemberIDs); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	return provider.RoomMembersMutationResult{SucceededIDs: slices.Clone(req.MemberIDs)}, nil
}

func (d *MTProtoDriver) RemoveRoomMembers(ctx context.Context, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	if err := d.transport.RemoveChatMembers(ctx, req.RoomID, req.MemberIDs); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	return provider.RoomMembersMutationResult{SucceededIDs: slices.Clone(req.MemberIDs)}, nil
}

func (d *MTProtoDriver) SetRoomTopic(ctx context.Context, roomID, topic string) (domain.Room, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Room{}, err
	}
	chat, err := d.transport.SetChatTitle(ctx, roomID, topic)
	if err != nil {
		return domain.Room{}, err
	}
	return domain.Room{
		RoomID:       chat.ChatID,
		AccountID:    d.cfg.AccountID,
		Platform:     Platform,
		Topic:        chat.Title,
		Announcement: chat.About,
		MemberCount:  chat.MemberCount,
	}, nil
}

func (d *MTProtoDriver) SetRoomAnnounce(ctx context.Context, roomID, announcement string) (domain.Room, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Room{}, err
	}
	chat, err := d.transport.SetChatAbout(ctx, roomID, announcement)
	if err != nil {
		return domain.Room{}, err
	}
	return domain.Room{
		RoomID:       chat.ChatID,
		AccountID:    d.cfg.AccountID,
		Platform:     Platform,
		Topic:        chat.Title,
		Announcement: chat.About,
		MemberCount:  chat.MemberCount,
	}, nil
}

func (d *MTProtoDriver) RestrictMember(ctx context.Context, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.RestrictMemberResult{}, err
	}
	if err := d.transport.RestrictMember(ctx, req.RoomID, req.MemberID, req.Restriction, req.Duration); err != nil {
		return provider.RestrictMemberResult{}, err
	}
	res := provider.RestrictMemberResult{Applied: true}
	if req.Duration > 0 {
		res.ExpiresAt = d.now().Add(req.Duration).UTC()
	}
	return res, nil
}

func (d *MTProtoDriver) PinMessage(ctx context.Context, req provider.PinMessageRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	if err := d.transport.PinMessage(ctx, req.TargetID, req.MessageID, req.Pinned); err != nil {
		return false, err
	}
	return req.Pinned, nil
}

// -----------------------------------------------------------------------------
// PublishingPort
// -----------------------------------------------------------------------------

func (d *MTProtoDriver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	chatID, _ := req.Extras.GetString("telegram.chat_id")
	if chatID == "" {
		chatID = d.defaultChannelID
	}
	if chatID == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "publishing via telegram.mtproto requires extras[\"telegram.chat_id\"] or default_channel_id")
	}
	text := req.Body
	if req.Title != "" && text != "" {
		text = req.Title + "\n\n" + text
	} else if req.Title != "" {
		text = req.Title
	}
	resolvedMedia, err := d.resolveMTProtoMedia(ctx, req.Media)
	if err != nil {
		return domain.Publication{}, err
	}
	msgKind := domain.MessageKindText
	switch req.Kind {
	case domain.ContentKindVideo, domain.ContentKindShortVideo:
		if len(resolvedMedia) > 0 {
			msgKind = domain.MessageKindVideo
		}
	case domain.ContentKindImageGallery:
		if len(resolvedMedia) > 0 {
			msgKind = domain.MessageKindImage
		}
	default:
		if len(resolvedMedia) > 0 {
			if strings.HasPrefix(resolvedMedia[0].MimeType, "video/") {
				msgKind = domain.MessageKindVideo
			} else if strings.HasPrefix(resolvedMedia[0].MimeType, "image/") {
				msgKind = domain.MessageKindImage
			}
		}
	}
	sent, err := d.transport.SendMessage(ctx, MTProtoSendRequest{
		ChatID: chatID,
		Kind:   msgKind,
		Text:   text,
		Media:  resolvedMedia,
		Extras: req.Extras,
	})
	if err != nil {
		return domain.Publication{}, err
	}
	now := d.now()
	pubID := fmt.Sprintf("%s:%s", chatID, sent.MessageID)
	pub := domain.Publication{
		PublicationID: pubID,
		DraftID:       req.DraftID,
		AccountID:     d.cfg.AccountID,
		Platform:      Platform,
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		RemoteID:      sent.MessageID,
		Title:         req.Title,
		Body:          req.Body,
		Media:         resolvedMedia,
		Tags:          req.Tags,
		PublishedAt:   now,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        domain.Extras{"telegram.chat_id": chatID, "telegram.message_id": sent.MessageID},
	}
	d.mu.Lock()
	d.publications[pubID] = pub
	d.mu.Unlock()
	return pub, nil
}

func (d *MTProtoDriver) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.mtproto SaveDraft is not enabled",
		domain.WithRemediation("Persist drafts in Society storage prior to publishing."),
	)
}

func (d *MTProtoDriver) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.mtproto SchedulePublish is not enabled",
		domain.WithRemediation("Use Society's scheduler seam to trigger PublishContent."),
	)
}

func (d *MTProtoDriver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	d.mu.RLock()
	pub, ok := d.publications[publicationID]
	d.mu.RUnlock()
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("publication %q not found", publicationID))
	}
	return pub, nil
}

func (d *MTProtoDriver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	chatID, _ := req.Extras.GetString("telegram.chat_id")
	msgID := req.RemoteID
	if chatID == "" || msgID == "" {
		if c, m, ok := strings.Cut(req.PublicationID, ":"); ok && c != "" && m != "" {
			if chatID == "" {
				chatID = c
			}
			if msgID == "" {
				msgID = m
			}
		}
	}
	if chatID == "" || msgID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "delete publication requires <chat_id>:<message_id> or telegram.chat_id + remote_id")
	}
	if err := d.transport.DeleteMessage(ctx, chatID, msgID); err != nil {
		return err
	}
	d.mu.Lock()
	if pub, ok := d.publications[req.PublicationID]; ok {
		pub.Status = domain.PublishStatusDeleted
		pub.UpdatedAt = d.now()
		d.publications[req.PublicationID] = pub
	}
	d.mu.Unlock()
	return nil
}

// -----------------------------------------------------------------------------
// EngagementPort
// -----------------------------------------------------------------------------

func (d *MTProtoDriver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	chatID, postID, ok := strings.Cut(req.ContentID, ":")
	if !ok {
		chatID = d.defaultChannelID
		postID = req.ContentID
	}
	msgs, err := d.transport.GetComments(ctx, chatID, postID)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	comments := make([]domain.Comment, 0, len(msgs))
	for _, m := range msgs {
		comments = append(comments, domain.Comment{
			CommentID:  m.MessageID,
			AccountID:  d.cfg.AccountID,
			Platform:   Platform,
			ContentID:  req.ContentID,
			AuthorID:   m.SenderID,
			AuthorName: m.SenderName,
			Text:       m.Text,
			CreatedAt:  m.Timestamp,
		})
	}
	return provider.ListCommentsResult{Comments: comments}, nil
}

func (d *MTProtoDriver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Comment{}, err
	}
	chatID, postID, ok := strings.Cut(req.ContentID, ":")
	if !ok {
		chatID = d.defaultChannelID
		postID = req.ContentID
	}
	m, err := d.transport.ReplyComment(ctx, chatID, postID, req.Text)
	if err != nil {
		return domain.Comment{}, err
	}
	return domain.Comment{
		CommentID:       m.MessageID,
		AccountID:       d.cfg.AccountID,
		Platform:        Platform,
		ContentID:       req.ContentID,
		ParentCommentID: req.ParentCommentID,
		AuthorID:        m.SenderID,
		AuthorName:      m.SenderName,
		Text:            m.Text,
		CreatedAt:       m.Timestamp,
	}, nil
}

func (d *MTProtoDriver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	chatID, _, ok := strings.Cut(req.ContentID, ":")
	if !ok {
		chatID = d.defaultChannelID
	}
	return d.transport.DeleteComment(ctx, chatID, req.CommentID)
}

func (d *MTProtoDriver) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.mtproto PinComment is not enabled",
		domain.WithRemediation("Use RoomModerationPort.PinMessage in the discussion chat."),
	)
}

func (d *MTProtoDriver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	if err := d.transport.SendReaction(ctx, req.TargetID, req.SubjectID, req.Reaction, req.Active); err != nil {
		return false, err
	}
	return req.Active, nil
}

// -----------------------------------------------------------------------------
// MediaPort
// -----------------------------------------------------------------------------

func (d *MTProtoDriver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := req.Ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}

	var data []byte
	mimeType := req.Ref.MimeType
	filename := req.Ref.Filename

	switch req.Ref.State() {
	case domain.MediaRefStateInline:
		data = req.Ref.InlineBytes
	case domain.MediaRefStateBlob:
		if d.host.ResolveBlob == nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "host ResolveBlob unavailable for blob_sha256 media")
		}
		var meta domain.BlobMeta
		var err error
		data, meta, err = d.host.ResolveBlob(ctx, req.Ref.BlobSHA256)
		if err != nil {
			return domain.MediaRef{}, normalizeResolveBlobErr(err)
		}
		if mimeType == "" {
			mimeType = meta.MimeType
		}
		if filename == "" {
			filename = meta.Filename
		}
	default:
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "telegram.mtproto UploadMedia requires inline_bytes or blob_sha256")
	}

	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	uploaded, err := d.transport.UploadMedia(ctx, filename, mimeType, data)
	if err != nil {
		return domain.MediaRef{}, err
	}
	digest := uploaded.SHA256
	if digest == "" {
		sum := sha256.Sum256(data)
		digest = hex.EncodeToString(sum[:])
	}
	if d.host.StoreBlob != nil {
		_, _ = d.host.StoreBlob(ctx, domain.BlobMeta{
			BlobSHA256: digest,
			MimeType:   mimeType,
			SizeBytes:  int64(len(data)),
			Filename:   filename,
			CreatedAt:  d.now(),
		}, data)
	}
	extras := req.Extras.Clone()
	if extras == nil {
		extras = make(domain.Extras)
	}
	extras["telegram.media_id"] = uploaded.MediaID
	return domain.MediaRef{
		BlobSHA256: digest,
		MimeType:   mimeType,
		SizeBytes:  int64(len(data)),
		Filename:   filename,
		Extras:     extras,
	}, nil
}

func (d *MTProtoDriver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireOnline(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if mediaID, ok := ref.Extras.GetString("telegram.media_id"); ok && mediaID != "" {
		meta, data, err := d.transport.DownloadMedia(ctx, mediaID)
		if err != nil {
			return nil, domain.BlobMeta{}, err
		}
		digest := meta.SHA256
		if digest == "" {
			sum := sha256.Sum256(data)
			digest = hex.EncodeToString(sum[:])
		}
		return io.NopCloser(bytes.NewReader(data)), domain.BlobMeta{
			BlobSHA256: digest,
			MimeType:   meta.MimeType,
			SizeBytes:  int64(len(data)),
			Filename:   meta.Filename,
			CreatedAt:  d.now(),
		}, nil
	}
	if ref.State() == domain.MediaRefStateBlob && d.host.ResolveBlob != nil {
		data, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
		if err != nil {
			return nil, domain.BlobMeta{}, normalizeResolveBlobErr(err)
		}
		return io.NopCloser(bytes.NewReader(data)), meta, nil
	}
	if ref.State() == domain.MediaRefStateInline {
		sum := sha256.Sum256(ref.InlineBytes)
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			MimeType:   ref.MimeType,
			SizeBytes:  int64(len(ref.InlineBytes)),
			Filename:   ref.Filename,
			CreatedAt:  d.now(),
		}, nil
	}
	return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "telegram.mtproto DownloadMedia requires telegram.media_id, blob_sha256, or inline_bytes")
}

func (d *MTProtoDriver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	if ref.State() == domain.MediaRefStateInline && d.host.StoreBlob != nil {
		sum := sha256.Sum256(ref.InlineBytes)
		digest := hex.EncodeToString(sum[:])
		meta, err := d.host.StoreBlob(ctx, domain.BlobMeta{
			BlobSHA256: digest,
			MimeType:   ref.MimeType,
			SizeBytes:  int64(len(ref.InlineBytes)),
			Filename:   ref.Filename,
			CreatedAt:  d.now(),
		}, ref.InlineBytes)
		if err == nil {
			out := ref
			out.InlineBytes = nil
			out.BlobSHA256 = meta.BlobSHA256
			out.SizeBytes = meta.SizeBytes
			return out, nil
		}
	}
	return ref, nil
}

// -----------------------------------------------------------------------------
// AnalyticsPort
// -----------------------------------------------------------------------------

func (d *MTProtoDriver) GetAccountMetrics(ctx context.Context, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	counters, err := d.transport.GetAccountMetrics(ctx)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	if len(counters) == 0 {
		counters = map[string]float64{"dialogs": 0}
	}
	now := d.now()
	return domain.MetricSnapshot{
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		SubjectID:  d.cfg.AccountID,
		CapturedAt: now,
		Counters:   counters,
	}, nil
}

func (d *MTProtoDriver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	if strings.TrimSpace(req.ContentID) == "" {
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrInvalidArgument, "content_id must not be empty")
	}
	counters, err := d.transport.GetContentMetrics(ctx, req.ContentID)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	now := d.now()
	return domain.MetricSnapshot{
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		SubjectID:  req.ContentID,
		CapturedAt: now,
		Counters:   counters,
	}, nil
}
