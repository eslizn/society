package wechatpersonal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/provider/wechat_personal/internal/client"
	"github.com/eslizn/society/provider/wechat_personal/internal/driver"
	"github.com/eslizn/society/provider/wechat_personal/internal/qrdecode"
	"github.com/eslizn/society/provider/wechat_personal/internal/state/cache"
	"github.com/eslizn/society/provider/wechat_personal/internal/state/msgxml"
	"github.com/eslizn/society/provider/wechat_personal/internal/storage/credential"
	"github.com/eslizn/society/provider/wechat_personal/internal/storage/runtime"
)

// nativeActiveCaps enumerates the exact 25 capabilities backed by the pure-Go
// native Linux PC WeChat protocol stack. All other StaticCaps() entries are
// marked false in GetCapabilities with an explicit daemon-mode reason.
var nativeActiveCaps = map[capability.Cap]bool{
	capability.RuntimeNativeProtocol:  true,
	capability.AuthQR:                 true,
	capability.MessagingSend:          true,
	capability.MessagingRecall:        true,
	capability.MessagingForward:       true,
	capability.MessagingHistory:       true,
	capability.MessagingSearch:        true,
	capability.DirectoryTargets:       true,
	capability.DirectoryContacts:      true,
	capability.DirectoryAlias:         true,
	capability.DirectorySync:          true,
	capability.DirectoryContactManage: true,
	capability.DirectoryLabelsRead:    true,
	capability.RoomRead:               true,
	capability.RoomMembers:            true,
	capability.RoomTopic:              true,
	capability.RoomAnnounce:           true,
	capability.RoomFriendship:         true,
	capability.RoomFriendshipRead:     true,
	capability.RoomCreate:             true,
	capability.RoomLeave:              true,
	capability.RoomQRCode:             true,
	capability.MediaUpload:            true,
	capability.MediaDownload:          true,
	capability.ProfileRead:            true,
}

type nativeLoginOp struct {
	mu        sync.Mutex
	id        string
	attempt   driver.LoginAttempt
	state     string
	message   string
	qrPNG     []byte
	qrURL     string
	refreshes int
	createdAt time.Time
	updatedAt time.Time
}

// NativeTransport implements Transport and lifecycleTransport directly over the
// pure-Go native Linux PC WeChat MMTLS protocol (no external daemon required).
type NativeTransport struct {
	cfg NativeTransportConfig
	now func() time.Time

	mu           sync.Mutex
	started      bool
	closed       bool
	loginClient  *client.LoginClient
	loginService driver.LoginService
	accountOpts  client.AccountOptions
	credStore    *credential.Store
	runtimeStore driver.RuntimeStateStore
	session      driver.AccountSession
	loginOp      *nativeLoginOp
	syncCancel   context.CancelFunc
	syncDone     chan struct{}
	outboxSeq    uint64

	messages     *nativeMessageStore
	inventory    *nativeInventory
	overlay      *cache.Overlay
	observed     *cache.Observed
	outboxMedia  *cache.OutboxMedia
	outboxRecall *cache.OutboxRecall
	mediaCache   *cache.DownloadedMedia
	uploads      *stagedMediaCache
	friendReqs   *incomingFriendReqStore
	broker       *eventBroker
}

var (
	_ Transport          = (*NativeTransport)(nil)
	_ lifecycleTransport = (*NativeTransport)(nil)
)

// NewNativeTransport constructs a NativeTransport without starting network I/O.
// Call Start before issuing authenticated operations.
func NewNativeTransport(cfg NativeTransportConfig) (*NativeTransport, error) {
	if strings.TrimSpace(cfg.AccountID) == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "account_id is required")
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if cfg.ComputerName == "" {
		cfg.ComputerName = DefaultComputerName()
	}
	if cfg.DeviceType == "" {
		cfg.DeviceType = DefaultDeviceType()
	}
	if cfg.MaxQRRefreshes <= 0 {
		cfg.MaxQRRefreshes = 3
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.SendTimeout <= 0 {
		cfg.SendTimeout = 30 * time.Second
	}
	if cfg.MediaTimeout <= 0 {
		cfg.MediaTimeout = 5 * time.Minute
	}
	nt := &NativeTransport{
		cfg:          cfg,
		now:          nowFn,
		loginService: cfg.loginService,
		credStore:    cfg.credStore,
		runtimeStore: cfg.runtimeStateStore,
		session:      cfg.initialSession,
		messages:     newNativeMessageStore(nativeMaxMessages),
		inventory:    newNativeInventory(),
		overlay:      cache.NewOverlay(),
		observed:     cache.NewObserved(),
		outboxMedia:  cache.NewOutboxMedia(cache.DefaultOutboxMediaBytes),
		outboxRecall: cache.NewOutboxRecall(cache.DefaultOutboxRecalls),
		mediaCache:   cache.NewDownloadedMedia(),
		friendReqs:   newIncomingFriendReqStore(),
		broker:       newEventBroker(nativeMaxEvents),
	}
	stagedCap := max(int64(defaultStagedMediaBytes), int64(nt.maxFileSendLimit()))
	nt.uploads = newStagedMediaCache(stagedCap)
	return nt, nil
}

func (t *NativeTransport) clientOptions() client.ClientOptions {
	pins := make([]client.Pin, len(t.cfg.Pins))
	copy(pins, t.cfg.Pins)
	var bpins map[uint32]client.BusinessPin
	if len(t.cfg.BusinessPins) > 0 {
		bpins = make(map[uint32]client.BusinessPin, len(t.cfg.BusinessPins))
		for k, v := range t.cfg.BusinessPins {
			bpins[k] = v
		}
	}
	return client.ClientOptions{
		LongHost:       t.cfg.LongHost,
		ShortHost:      t.cfg.ShortHost,
		Timeout:        t.cfg.Timeout,
		Pins:           pins,
		BusinessPins:   bpins,
		DialContext:    t.cfg.DialContext,
		HTTPClient:     t.cfg.HTTPClient,
		EnableLANLogin: t.cfg.EnableLANLogin,
	}
}

func (t *NativeTransport) initPersistence() error {
	if t.cfg.DisablePersistence {
		return nil
	}
	var err error
	if t.credStore == nil {
		switch {
		case t.cfg.Store != nil && t.cfg.KeyProvider != nil:
			t.credStore, err = credential.OpenStore(t.cfg.Store, t.cfg.KeyProvider)
		case t.cfg.Store != nil:
			return domain.WrapError(
				domain.ErrInvalidArgument,
				"KeyProvider is required when custom NativeStore is configured",
				domain.WithRemediation("Provide WithNativeKeyProvider or config.encryption_key alongside WithNativeStore."),
			)
		case t.cfg.StateDir != "":
			t.credStore, err = credential.Open(t.cfg.StateDir, t.cfg.KeyProvider)
		}
		if err != nil {
			return mapNativeError(err)
		}
	}
	if t.cfg.Store != nil && t.credStore != nil {
		keyFn := t.credStore.Key
		t.accountOpts.SyncStore = client.NewObjectCursorStore(t.cfg.Store, keyFn)
		if t.runtimeStore == nil {
			t.runtimeStore, err = runtime.NewEncrypted(t.cfg.Store, keyFn)
			if err != nil {
				return mapNativeError(err)
			}
		}
	} else if t.cfg.StateDir != "" && t.credStore != nil {
		key := t.credStore.Key()
		syncStore, syncErr := client.NewFileSyncStore(t.cfg.StateDir, key)
		for i := range key {
			key[i] = 0
		}
		if syncErr != nil {
			return mapNativeError(syncErr)
		}
		t.accountOpts.SyncStore = syncStore
		if t.runtimeStore == nil {
			ls, lsErr := NewNativeLocalStore(t.cfg.StateDir)
			if lsErr != nil {
				return mapNativeError(lsErr)
			}
			t.runtimeStore, err = runtime.NewEncrypted(ls, t.credStore.Key)
			if err != nil {
				return mapNativeError(err)
			}
		}
	}
	return nil
}

func (t *NativeTransport) Start(ctx context.Context) error {
	t.mu.Lock()
	if t.started && !t.closed {
		t.mu.Unlock()
		return nil
	}
	t.started = true
	t.closed = false
	t.accountOpts = client.AccountOptions{ClientOptions: t.clientOptions()}
	if err := t.initPersistence(); err != nil {
		t.started = false
		t.mu.Unlock()
		return err
	}
	if t.loginService == nil {
		lc, err := client.NewLoginClient(t.clientOptions())
		if err != nil {
			t.started = false
			t.mu.Unlock()
			return mapNativeError(err)
		}
		t.loginClient = lc
		qrLogin, err := client.NewQRLogin(lc, t.cfg.DeviceType, t.accountOpts)
		if err != nil {
			t.started = false
			t.mu.Unlock()
			return mapNativeError(err)
		}
		t.loginService = qrLogin
	}
	existing := t.session
	credStore := t.credStore
	lc := t.loginClient
	accOpts := t.accountOpts
	t.mu.Unlock()

	if existing != nil {
		t.startSyncLoop(existing)
		return nil
	}

	if credStore != nil && !t.cfg.FreshLogin && !t.cfg.DisablePersistence {
		state, err := credStore.Load(ctx)
		if err != nil {
			t.emitJSONEvent("recovery", "", map[string]any{"stage": "load", "error": err.Error()})
		} else if state != nil {
			sess, method, recErr := credential.RecoverSession(ctx, lc, credStore, state, accOpts, t.cfg.ComputerName, func(ev credential.RecoveryEvent) {
				payload := map[string]any{"stage": ev.Stage, "message": ev.Message}
				if ev.Err != nil {
					payload["error"] = ev.Err.Error()
				}
				t.emitJSONEvent("recovery", "", payload)
			})
			if recErr == nil && sess != nil {
				t.mu.Lock()
				t.session = sess
				t.mu.Unlock()
				t.emitJSONEvent("recovery", "", map[string]any{"stage": method, "recovered": true})
				t.startSyncLoop(sess)
				return nil
			}
		}
	}
	return nil
}

func (t *NativeTransport) Close() error {
	t.stopSyncLoop()
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	op := t.loginOp
	t.loginOp = nil
	sess := t.session
	t.session = nil
	creds := t.credStore
	t.credStore = nil
	t.mu.Unlock()

	if op != nil {
		op.mu.Lock()
		if op.attempt != nil {
			op.attempt.Close()
			op.attempt = nil
		}
		op.mu.Unlock()
	}
	var closeErr error
	if sess != nil {
		if err := sess.Close(); err != nil && closeErr == nil {
			closeErr = mapNativeError(err)
		}
	}
	if creds != nil {
		if err := creds.Close(); err != nil && closeErr == nil {
			closeErr = mapNativeError(err)
		}
	}
	return closeErr
}

func (t *NativeTransport) requireSession() (driver.AccountSession, error) {
	t.mu.Lock()
	sess := t.session
	t.mu.Unlock()
	if sess == nil {
		return nil, domain.WrapError(domain.ErrAuthRequired, "native WeChat session is not authenticated")
	}
	return sess, nil
}

func (t *NativeTransport) requireExtended() (driver.ExtendedSession, driver.AccountSession, error) {
	sess, err := t.requireSession()
	if err != nil {
		return nil, nil, err
	}
	ext, ok := sess.(driver.ExtendedSession)
	if !ok {
		return nil, nil, domain.WrapError(domain.ErrUnsupportedCapability, "native session does not implement extended operations")
	}
	return ext, sess, nil
}

func (t *NativeTransport) nextIdempotencyKey(provided string) string {
	if strings.TrimSpace(provided) != "" {
		return strings.TrimSpace(provided)
	}
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

func (t *NativeTransport) nextOutboxSeq() uint64 {
	t.mu.Lock()
	t.outboxSeq++
	seq := t.outboxSeq
	t.mu.Unlock()
	return seq
}

func nativeUnsupported(feature string) error {
	return domain.WrapError(
		domain.ErrUnsupportedCapability,
		feature+" is not supported by the pure-Go native WeChat protocol",
		domain.WithRemediation("Configure transport_mode=\"daemon\" with config.daemon_url (agent-wechat) to use this capability."),
	)
}

// -----------------------------------------------------------------------------
// Account, Capabilities, Auth, Events
// -----------------------------------------------------------------------------

func (t *NativeTransport) GetCapabilities(_ context.Context) (AccountCapabilities, error) {
	static := StaticCaps().Slice()
	caps := make(map[string]bool, len(static))
	disabled := make(map[string]string)
	var features []string
	for _, c := range static {
		key := string(c)
		if nativeActiveCaps[c] {
			caps[key] = true
			features = append(features, key)
		} else {
			caps[key] = false
			disabled[key] = "not supported in pure-Go native mode; configure daemon_url (agent-wechat) to enable"
		}
	}
	sort.Strings(features)
	return AccountCapabilities{
		AccountID:    t.cfg.AccountID,
		Capabilities: caps,
		Features:     features,
		Disabled:     disabled,
	}, nil
}

func (t *NativeTransport) GetAccount(_ context.Context) (AccountSummary, error) {
	t.mu.Lock()
	sess := t.session
	t.mu.Unlock()
	if sess == nil {
		return AccountSummary{
			ID:          t.cfg.AccountID,
			Status:      "auth_required",
			LoggedIn:    false,
			Connected:   false,
			StatusError: "QR login required",
		}, nil
	}
	self := sess.OwnUsername()
	nickname := self
	alias := ""
	avatar := ""
	if c, ok := t.inventory.getContact(self); ok {
		nickname = firstNonEmpty(c.Nickname, self)
		alias = c.Alias
		avatar = firstNonEmpty(c.SmallAvatarURL, c.LargeAvatarURL)
	}
	return AccountSummary{
		ID:        t.cfg.AccountID,
		Username:  self,
		Alias:     alias,
		Nickname:  nickname,
		Status:    "online",
		LoggedIn:  true,
		Connected: true,
		AvatarURL: avatar,
	}, nil
}

func (t *NativeTransport) StartLogin(ctx context.Context, _ LoginRequest) (NativeOperation, error) {
	t.mu.Lock()
	ls := t.loginService
	prev := t.loginOp
	t.mu.Unlock()
	if ls == nil {
		return NativeOperation{}, domain.WrapError(domain.ErrAccountNotReady, "native login service is not initialized")
	}
	if prev != nil {
		prev.mu.Lock()
		if prev.attempt != nil {
			prev.attempt.Close()
			prev.attempt = nil
		}
		prev.mu.Unlock()
	}
	attempt, err := ls.Start(ctx, t.cfg.ComputerName)
	if err != nil {
		return NativeOperation{}, mapNativeError(err)
	}
	chal := attempt.Challenge()
	qrURL := ""
	if len(chal.QRCode) > 0 {
		if decoded, decErr := qrdecode.Decode(chal.QRCode); decErr == nil {
			qrURL = decoded
		}
	}
	now := t.now().UTC()
	opID := "native_login_" + strconv.FormatInt(now.UnixNano(), 10)
	op := &nativeLoginOp{
		id:        opID,
		attempt:   attempt,
		state:     "qr_ready",
		message:   "Scan QR code with WeChat to log in",
		qrPNG:     append([]byte(nil), chal.QRCode...),
		qrURL:     qrURL,
		createdAt: now,
		updatedAt: now,
	}
	t.mu.Lock()
	t.loginOp = op
	t.mu.Unlock()

	res := op.toNativeOperation(t.cfg.AccountID)
	t.emitJSONEvent("operation.updated", "", res)
	return res, nil
}

func (op *nativeLoginOp) toNativeOperation(accountID string) NativeOperation {
	return NativeOperation{
		ID:        op.id,
		AccountID: accountID,
		Kind:      "login",
		State:     op.state,
		Message:   op.message,
		QRURL:     op.qrURL,
		CreatedAt: op.createdAt.Format(time.RFC3339),
		UpdatedAt: op.updatedAt.Format(time.RFC3339),
	}
}

func (t *NativeTransport) GetOperation(ctx context.Context, operationID string) (NativeOperation, error) {
	t.mu.Lock()
	op := t.loginOp
	ls := t.loginService
	credStore := t.credStore
	t.mu.Unlock()
	if op == nil || (operationID != "" && op.id != operationID) {
		return NativeOperation{}, domain.WrapError(domain.ErrNotFound, "operation not found: "+operationID)
	}

	op.mu.Lock()
	if op.state == "succeeded" || op.state == "failed" || op.state == "expired" || op.attempt == nil {
		res := op.toNativeOperation(t.cfg.AccountID)
		op.mu.Unlock()
		return res, nil
	}

	status, err := op.attempt.Poll(ctx)
	if err != nil {
		op.state = "failed"
		op.message = err.Error()
		op.updatedAt = t.now().UTC()
		res := op.toNativeOperation(t.cfg.AccountID)
		op.mu.Unlock()
		t.emitJSONEvent("operation.updated", "", res)
		return res, mapNativeError(err)
	}

	now := t.now().UTC()
	switch status {
	case driver.LoginPending:
		// Keep current qr_ready / qr_refreshed_<N> state unchanged.
	case driver.LoginScanned:
		op.state = "scanned"
		op.message = "Waiting for confirmation on phone"
		op.updatedAt = now
	case driver.LoginApproved, driver.LoginCompleted:
		sess, compErr := op.attempt.Complete(ctx)
		if compErr != nil {
			op.state = "failed"
			op.message = compErr.Error()
			op.updatedAt = now
			res := op.toNativeOperation(t.cfg.AccountID)
			op.mu.Unlock()
			t.emitJSONEvent("operation.updated", "", res)
			return res, mapNativeError(compErr)
		}
		op.attempt.Close()
		op.attempt = nil
		op.state = "succeeded"
		op.message = "logged in"
		op.updatedAt = now
		res := op.toNativeOperation(t.cfg.AccountID)
		op.mu.Unlock()

		if credStore != nil && !t.cfg.DisablePersistence {
			if cs, ok := sess.(*client.Session); ok {
				state := cs.ExportState()
				if state != nil {
					_ = credStore.Save(ctx, state)
					state.Zero()
				}
			}
		}
		t.stopSyncLoop()
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			_ = sess.Close()
			return res, domain.WrapError(domain.ErrAccountNotReady, "native transport is closed")
		}
		oldSess := t.session
		t.session = sess
		t.mu.Unlock()
		if oldSess != nil && oldSess != sess {
			_ = oldSess.Close()
		}
		t.emitJSONEvent("operation.updated", "", res)
		t.startSyncLoop(sess)
		return res, nil
	case driver.LoginExpired:
		if !t.cfg.DisableQRAutoRefresh && ls != nil && op.refreshes < t.cfg.MaxQRRefreshes {
			if op.attempt != nil {
				op.attempt.Close()
			}
			nextAttempt, startErr := ls.Start(ctx, t.cfg.ComputerName)
			if startErr == nil {
				chal := nextAttempt.Challenge()
				qrURL := ""
				if len(chal.QRCode) > 0 {
					if decoded, decErr := qrdecode.Decode(chal.QRCode); decErr == nil {
						qrURL = decoded
					}
				}
				op.refreshes++
				op.attempt = nextAttempt
				op.qrPNG = append([]byte(nil), chal.QRCode...)
				op.qrURL = qrURL
				op.state = fmt.Sprintf("qr_refreshed_%d", op.refreshes)
				op.message = "QR code refreshed; please scan again"
				op.updatedAt = now
				res := op.toNativeOperation(t.cfg.AccountID)
				op.mu.Unlock()
				t.emitJSONEvent("operation.updated", "", res)
				return res, nil
			}
		}
		if op.attempt != nil {
			op.attempt.Close()
			op.attempt = nil
		}
		op.state = "expired"
		op.message = "QR login expired"
		op.updatedAt = now
	case driver.LoginCancelled, driver.LoginRejected:
		if op.attempt != nil {
			op.attempt.Close()
			op.attempt = nil
		}
		op.state = "failed"
		op.message = "login " + status.String()
		op.updatedAt = now
	}
	res := op.toNativeOperation(t.cfg.AccountID)
	op.mu.Unlock()
	t.emitJSONEvent("operation.updated", "", res)
	return res, nil
}

func (t *NativeTransport) GetOperationQR(_ context.Context, operationID string) ([]byte, error) {
	t.mu.Lock()
	op := t.loginOp
	t.mu.Unlock()
	if op == nil || (operationID != "" && op.id != operationID) {
		return nil, domain.WrapError(domain.ErrNotFound, "operation not found: "+operationID)
	}
	op.mu.Lock()
	png := append([]byte(nil), op.qrPNG...)
	op.mu.Unlock()
	if len(png) == 0 {
		return nil, domain.WrapError(domain.ErrNotFound, "QR image not available for operation: "+operationID)
	}
	return png, nil
}

func (t *NativeTransport) Logout(ctx context.Context, _ string) error {
	t.stopSyncLoop()
	t.mu.Lock()
	sess := t.session
	t.session = nil
	credStore := t.credStore
	t.mu.Unlock()

	var logoutErr error
	if sess != nil {
		if err := sess.Logout(ctx); err != nil {
			logoutErr = mapNativeError(err)
		}
		_ = sess.Close()
	}
	if credStore != nil {
		_ = credStore.Clear(ctx)
	}
	t.messages.clear()
	t.inventory.clear()
	t.overlay.Clear()
	t.observed.Clear()
	t.outboxMedia.Clear()
	t.outboxRecall.Clear()
	t.mediaCache.Clear()
	t.uploads.clear()
	t.friendReqs.clear()
	return logoutErr
}

func (t *NativeTransport) Sync(ctx context.Context) (NativeOperation, error) {
	sess, err := t.requireSession()
	if err != nil {
		return NativeOperation{}, err
	}
	cursor, err := sess.LoadSyncCursor(ctx)
	if err != nil {
		return NativeOperation{}, mapNativeError(err)
	}
	batch, err := sess.Sync(ctx, cursor)
	if err != nil {
		return NativeOperation{}, mapNativeError(err)
	}
	for _, c := range batch.Contacts {
		t.handleSyncContact(c)
	}
	for _, del := range batch.DeletedContacts {
		t.handleSyncDeletedContact(del)
	}
	for _, m := range batch.Messages {
		if nm, ok := t.processSyncMessage(sess.OwnUsername(), m); ok {
			t.emitJSONEvent("message.committed", nm.ThreadID, nm)
		}
	}
	snapOK := t.persistRuntimeState(ctx, sess.OwnUsername())
	if snapOK {
		_ = sess.SaveSyncCursor(ctx, batch.Cursor)
	}
	now := t.now().UTC()
	return NativeOperation{
		ID:        "native_sync_" + strconv.FormatInt(now.UnixNano(), 10),
		AccountID: t.cfg.AccountID,
		Kind:      "sync",
		State:     "succeeded",
		CreatedAt: now.Format(time.RFC3339),
		UpdatedAt: now.Format(time.RFC3339),
	}, nil
}

func (t *NativeTransport) OpenEventStream(ctx context.Context, cursor string, newest bool) (<-chan StreamEvent, error) {
	return t.broker.subscribe(ctx, cursor, newest)
}

// -----------------------------------------------------------------------------
// Profile (Read Only)
// -----------------------------------------------------------------------------

func (t *NativeTransport) GetOwnProfile(ctx context.Context, refresh bool) (OwnProfileView, error) {
	sess, err := t.requireSession()
	if err != nil {
		return OwnProfileView{}, err
	}
	self := sess.OwnUsername()
	if refresh {
		if inv, ok := sess.(driver.InventorySession); ok {
			if contacts, err := inv.LookupContacts(ctx, []string{self}); err == nil {
				for _, sc := range contacts {
					t.inventory.upsertContact(sc)
				}
			}
		}
	}
	c, _ := t.inventory.getContact(self)
	var aliasPtr *string
	if c.Alias != "" {
		a := c.Alias
		aliasPtr = &a
	}
	gender := ""
	switch c.Sex {
	case 1:
		gender = "male"
	case 2:
		gender = "female"
	}
	return OwnProfileView{
		AccountID: t.cfg.AccountID,
		Username:  self,
		Alias:     aliasPtr,
		Nickname:  firstNonEmpty(c.Nickname, self),
		Gender:    gender,
		Region: OwnProfileRegion{
			Province: c.Province,
			City:     c.City,
		},
		Signature:       c.Signature,
		AvatarAvailable: c.SmallAvatarURL != "" || c.LargeAvatarURL != "",
		SyncedAt:        t.now().UTC().Format(time.RFC3339),
	}, nil
}

// -----------------------------------------------------------------------------
// Messaging
// -----------------------------------------------------------------------------

func (t *NativeTransport) storeOutgoingMessage(destination, sender string, createdAt time.Time, msgType int32, kind, text, serverID, rawXML, filename, mimeType string, sizeBytes int64, mentionIDs []string, extras map[string]any) NativeMessage {
	seq := t.nextOutboxSeq()
	msgID := "native_out_" + strconv.FormatUint(seq, 10)
	threadKind := "user"
	if msgxml.IsChatroom(destination) {
		threadKind = "room"
	}
	var serverIDPtr *string
	if serverID != "" {
		cp := serverID
		serverIDPtr = &cp
	}
	var mentionsJSON json.RawMessage
	if len(mentionIDs) > 0 {
		mentionsJSON, _ = json.Marshal(mentionIDs)
	}
	mediaID := ""
	mediaURL := ""
	if msgType == 3 || msgType == 34 || msgType == 43 || (msgType == 49 && kind == "file") {
		mediaID = "native_outbox_" + msgID
		mediaURL = "https://wechat-native.local/v1/media/" + mediaID
	}
	nm := NativeMessage{
		ID:         msgID,
		AccountID:  t.cfg.AccountID,
		ThreadID:   destination,
		ServerID:   serverIDPtr,
		ThreadKind: threadKind,
		SenderID:   sender,
		Type:       int(msgType),
		Kind:       kind,
		Text:       text,
		MediaID:    mediaID,
		MediaURL:   mediaURL,
		MimeType:   mimeType,
		Filename:   filename,
		SizeBytes:  sizeBytes,
		Mentions:   mentionsJSON,
		IsOutgoing: true,
		Timestamp:  createdAt.UTC().Format(time.RFC3339),
		Extras:     extras,
	}
	if rawXML != "" {
		t.mediaCache.PutXML(msgID, rawXML)
	}
	t.messages.put(nativeMessageRecord{
		msg:        nm,
		msgType:    msgType,
		serverID:   serverID,
		peer:       destination,
		sender:     sender,
		outgoing:   true,
		createTime: createdAt.Unix(),
		localID:    seq,
	}, "")
	if serverID != "" {
		t.outboxRecall.Put(msgID, driver.RecallRequest{
			PeerUsername:    destination,
			ServerMessageID: serverID,
			LocalID:         uint32(seq),
			CreateTime:      uint32(createdAt.Unix()),
		})
	}
	t.observed.TouchContact(sender, "")
	if msgxml.IsChatroom(destination) {
		t.inventory.touchRoomActivity(destination, createdAt.Unix())
		t.observed.TouchRoom(destination, "", sender)
	} else {
		t.observed.TouchContact(destination, "")
	}
	return nm
}

func (t *NativeTransport) SendMessage(ctx context.Context, idempotencyKey string, intent SendIntent) (NativeMessage, error) {
	sess, err := t.requireSession()
	if err != nil {
		return NativeMessage{}, err
	}
	dest := strings.TrimSpace(intent.ThreadID)
	if dest == "" {
		return NativeMessage{}, domain.WrapError(domain.ErrInvalidArgument, "thread_id is required")
	}
	kind := strings.ToLower(strings.TrimSpace(intent.Kind))
	if kind == "pat" || kind == "group_note" {
		return NativeMessage{}, nativeUnsupported(kind + " message sending")
	}
	if intent.Quote != nil && strings.TrimSpace(intent.Quote.MessageID) != "" {
		return NativeMessage{}, nativeUnsupported("quoted reply sending")
	}

	key := t.nextIdempotencyKey(idempotencyKey)
	createdAt := t.now().UTC()
	sendCtx, cancel := context.WithTimeout(ctx, t.cfg.SendTimeout)
	defer cancel()
	opts := driver.SendOptions{IdempotencyKey: key, CreatedAt: createdAt, PlaySeconds: intent.PlaySeconds}
	self := sess.OwnUsername()

	// Media upload path
	if intent.SourceID != "" {
		staged, ok := t.uploads.get(intent.SourceID)
		if !ok {
			return NativeMessage{}, domain.WrapError(domain.ErrNotFound, "staged upload not found: "+intent.SourceID)
		}
		if len(staged.data) > t.maxFileSendLimit() {
			return NativeMessage{}, domain.WrapError(domain.ErrPayloadTooLarge, "outgoing file exceeds max_file_bytes limit")
		}
		mediaCtx, mCancel := context.WithTimeout(ctx, t.cfg.MediaTimeout)
		defer mCancel()
		switch classifyOutgoingMedia(kind, staged.filename, staged.mimeType, staged.data, t.cfg.VoiceTranscoder != nil) {
		case nativePayloadImage:
			res, err := sess.SendImage(mediaCtx, dest, staged.filename, staged.data, opts)
			if err != nil {
				return NativeMessage{}, mapMediaSendError(err)
			}
			if !res.Accepted {
				return NativeMessage{}, mapNativeServiceCode("uploadmsgimg", res.ServiceCode, fmt.Sprintf("image send rejected (%d)", res.ServiceCode))
			}
			if res.ServerMessageID == nil || !res.ClientIDMatches {
				return NativeMessage{}, uncertainNativeError("send_image", nil)
			}
			nm := t.storeOutgoingMessage(dest, self, createdAt, 3, "image", "", *res.ServerMessageID, res.Content, staged.filename, staged.mimeType, int64(len(staged.data)), nil, nil)
			t.outboxMedia.Put(nm.ID, cache.OutboxMediaEntry{Data: staged.data, Name: staged.filename})
			return nm, nil
		case nativePayloadVideo:
			ms, ok := sess.(driver.MediaSession)
			if !ok {
				return NativeMessage{}, nativeUnsupported("video sending")
			}
			res, err := ms.SendVideo(mediaCtx, dest, staged.filename, staged.data, opts)
			if err != nil {
				return NativeMessage{}, mapMediaSendError(err)
			}
			if !res.Accepted {
				return NativeMessage{}, mapNativeServiceCode("uploadvideo", res.ServiceCode, fmt.Sprintf("video send rejected (%d)", res.ServiceCode))
			}
			if res.ServerMessageID == nil {
				return NativeMessage{}, uncertainNativeError("send_video", nil)
			}
			nm := t.storeOutgoingMessage(dest, self, createdAt, 43, "video", "", *res.ServerMessageID, res.Content, staged.filename, staged.mimeType, int64(len(staged.data)), nil, nil)
			t.outboxMedia.Put(nm.ID, cache.OutboxMediaEntry{Data: staged.data, Name: staged.filename})
			return nm, nil
		case nativePayloadVoice:
			ms, ok := sess.(driver.MediaSession)
			if !ok {
				return NativeMessage{}, nativeUnsupported("voice sending")
			}
			res, err := ms.SendVoice(mediaCtx, dest, staged.data, intent.DurationMS, opts)
			if err != nil {
				return NativeMessage{}, mapMediaSendError(err)
			}
			if res.NeedsReview {
				return NativeMessage{}, uncertainNativeError("send_voice", nil)
			}
			if !res.Accepted {
				return NativeMessage{}, mapNativeServiceCode("uploadvoice", res.ServiceCode, fmt.Sprintf("voice send rejected (%d)", res.ServiceCode))
			}
			if res.ServerMessageID == nil || !res.ClientIDMatches {
				return NativeMessage{}, uncertainNativeError("send_voice", nil)
			}
			nm := t.storeOutgoingMessage(dest, self, createdAt, 34, "voice", "", *res.ServerMessageID, res.Content, staged.filename, "audio/silk", int64(len(staged.data)), nil, nil)
			t.outboxMedia.Put(nm.ID, cache.OutboxMediaEntry{Data: staged.data, Name: staged.filename})
			return nm, nil
		case nativePayloadAudioTranscode:
			ms, ok := sess.(driver.MediaSession)
			if !ok {
				return NativeMessage{}, nativeUnsupported("voice sending")
			}
			silkBytes, durMS, err := t.cfg.VoiceTranscoder.EncodeSILK(mediaCtx, staged.filename, staged.data)
			if err != nil {
				return NativeMessage{}, mapNativeError(fmt.Errorf("%w: %v", driver.ErrMediaUpload, err))
			}
			if intent.DurationMS > 0 {
				durMS = intent.DurationMS
			}
			res, err := ms.SendVoice(mediaCtx, dest, silkBytes, durMS, opts)
			if err != nil {
				return NativeMessage{}, mapMediaSendError(err)
			}
			if res.NeedsReview {
				return NativeMessage{}, uncertainNativeError("send_voice", nil)
			}
			if !res.Accepted {
				return NativeMessage{}, mapNativeServiceCode("uploadvoice", res.ServiceCode, fmt.Sprintf("voice send rejected (%d)", res.ServiceCode))
			}
			if res.ServerMessageID == nil || !res.ClientIDMatches {
				return NativeMessage{}, uncertainNativeError("send_voice", nil)
			}
			nm := t.storeOutgoingMessage(dest, self, createdAt, 34, "voice", "", *res.ServerMessageID, res.Content, staged.filename, "audio/silk", int64(len(silkBytes)), nil, nil)
			t.outboxMedia.Put(nm.ID, cache.OutboxMediaEntry{Data: silkBytes, Name: staged.filename})
			return nm, nil
		case nativePayloadUnsupported:
			return NativeMessage{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported outgoing media format; configure VoiceTranscoder for non-SILK audio")
		default:
			res, err := sess.SendFile(mediaCtx, dest, staged.filename, staged.data, opts)
			if err != nil {
				return NativeMessage{}, mapMediaSendError(err)
			}
			if !res.Accepted {
				return NativeMessage{}, mapNativeServiceCode("sendapp", res.ServiceCode, fmt.Sprintf("file send rejected (%d)", res.ServiceCode))
			}
			if res.ServerMessageID == nil || !res.ClientIDMatches {
				return NativeMessage{}, uncertainNativeError("send_file", nil)
			}
			storedXML := res.Content
			if storedXML != "" && !strings.HasPrefix(storedXML, "<msg>") {
				storedXML = "<msg>" + storedXML + "</msg>"
			}
			nm := t.storeOutgoingMessage(dest, self, createdAt, 49, "file", staged.filename, *res.ServerMessageID, storedXML, staged.filename, staged.mimeType, int64(len(staged.data)), nil, nil)
			t.outboxMedia.Put(nm.ID, cache.OutboxMediaEntry{Data: staged.data, Name: staged.filename})
			return nm, nil
		}
	}

	// Non-media structured message kinds
	switch kind {
	case "share", "link":
		title := firstNonEmpty(intent.Title, intent.Text)
		rawXML, err := shareXML(self, title, intent.Description, intent.URL, intent.ThumbnailURL)
		if err != nil {
			return NativeMessage{}, err
		}
		res, err := sess.SendApp(sendCtx, dest, rawXML, opts)
		if err != nil {
			return NativeMessage{}, mapSendError("send_link", err)
		}
		if !res.Accepted {
			return NativeMessage{}, mapNativeServiceCode("sendapp", res.ServiceCode, fmt.Sprintf("link send rejected (%d)", res.ServiceCode))
		}
		if res.ServerMessageID == nil || !res.ClientIDMatches {
			return NativeMessage{}, uncertainNativeError("send_link", nil)
		}
		extras := map[string]any{"wechat.title": title, "wechat.url": intent.URL}
		if intent.Description != "" {
			extras["wechat.description"] = intent.Description
		}
		if intent.ThumbnailURL != "" {
			extras["wechat.thumbnail_url"] = intent.ThumbnailURL
		}
		return t.storeOutgoingMessage(dest, self, createdAt, 49, "link", title, *res.ServerMessageID, "<msg>"+rawXML+"</msg>", "", "", 0, nil, extras), nil

	case "contact_card", "contact":
		ext, _, err := t.requireExtended()
		if err != nil {
			return NativeMessage{}, err
		}
		cid := strings.TrimSpace(intent.ContactID)
		if cid == "" {
			return NativeMessage{}, domain.WrapError(domain.ErrInvalidArgument, "wechat.contact_id is required for contact card messages")
		}
		res, cardXML, err := ext.SendContactCard(sendCtx, dest, cid, opts)
		if err != nil {
			return NativeMessage{}, mapSendError("send_contact_card", err)
		}
		if !res.Accepted {
			code := res.OuterCode
			if res.ItemCode != nil && *res.ItemCode != 0 {
				code = *res.ItemCode
			}
			return NativeMessage{}, mapNativeServiceCode("newsendmsg", code, fmt.Sprintf("contact card send rejected (%d)", code))
		}
		if res.ServerMessageID == nil || !res.ReturnedDestinationMatches || !res.ReturnedClientIDMatches {
			return NativeMessage{}, uncertainNativeError("send_contact_card", nil)
		}
		return t.storeOutgoingMessage(dest, self, createdAt, 42, "contact_card", cid, *res.ServerMessageID, cardXML, "", "", 0, nil, map[string]any{"wechat.contact_id": cid}), nil

	case "location":
		ext, _, err := t.requireExtended()
		if err != nil {
			return NativeMessage{}, err
		}
		if math.IsNaN(intent.Latitude) || math.IsInf(intent.Latitude, 0) || intent.Latitude < -90 || intent.Latitude > 90 ||
			math.IsNaN(intent.Longitude) || math.IsInf(intent.Longitude, 0) || intent.Longitude < -180 || intent.Longitude > 180 {
			return NativeMessage{}, domain.WrapError(domain.ErrInvalidArgument, "invalid location coordinates")
		}
		scale := intent.LocationScale
		if scale <= 0 {
			scale = 15
		}
		res, locXML, err := ext.SendLocation(sendCtx, dest, driver.LocationInput{
			Latitude:  intent.Latitude,
			Longitude: intent.Longitude,
			Name:      intent.Name,
			Address:   intent.Address,
			Scale:     scale,
		}, opts)
		if err != nil {
			return NativeMessage{}, mapSendError("send_location", err)
		}
		if !res.Accepted {
			code := res.OuterCode
			if res.ItemCode != nil && *res.ItemCode != 0 {
				code = *res.ItemCode
			}
			return NativeMessage{}, mapNativeServiceCode("newsendmsg", code, fmt.Sprintf("location send rejected (%d)", code))
		}
		if res.ServerMessageID == nil || !res.ReturnedDestinationMatches || !res.ReturnedClientIDMatches {
			return NativeMessage{}, uncertainNativeError("send_location", nil)
		}
		extras := map[string]any{
			"wechat.latitude":       intent.Latitude,
			"wechat.longitude":      intent.Longitude,
			"wechat.location_name":  intent.Name,
			"wechat.address":        intent.Address,
			"wechat.location_scale": scale,
		}
		return t.storeOutgoingMessage(dest, self, createdAt, 48, "location", firstNonEmpty(intent.Name, intent.Address), *res.ServerMessageID, locXML, "", "", 0, nil, extras), nil

	default:
		if intent.Text == "" {
			return NativeMessage{}, domain.WrapError(domain.ErrInvalidArgument, "message text is required")
		}
		src, err := mentionSource(intent.Mentions)
		if err != nil {
			return NativeMessage{}, err
		}
		opts.Source = src
		res, err := sess.SendText(sendCtx, dest, intent.Text, opts)
		if err != nil {
			return NativeMessage{}, mapSendError("send_text", err)
		}
		if !res.Accepted {
			return NativeMessage{}, mapNativeServiceCode("newsendmsg", res.OuterCode, fmt.Sprintf("text send rejected (%d)", res.OuterCode))
		}
		if res.ServerMessageID == nil || !res.ReturnedDestinationMatches || !res.ReturnedClientIDMatches {
			return NativeMessage{}, uncertainNativeError("send_text", nil)
		}
		var mentionIDs []string
		if intent.Mentions != nil {
			mentionIDs = intent.Mentions.UserIDs
		}
		return t.storeOutgoingMessage(dest, self, createdAt, 1, "text", intent.Text, *res.ServerMessageID, "", "", "", 0, mentionIDs, nil), nil
	}
}

func mapSendError(op string, err error) error {
	if errors.Is(err, driver.ErrSessionStopped) {
		return mapNativeError(err)
	}
	var rej *driver.ServiceRejected
	if errors.As(err, &rej) {
		return mapNativeError(err)
	}
	return uncertainNativeError(op, err)
}

func mapMediaSendError(err error) error {
	if errors.Is(err, driver.ErrSessionStopped) || errors.Is(err, driver.ErrMediaUpload) {
		return mapNativeError(err)
	}
	var rej *driver.ServiceRejected
	if errors.As(err, &rej) {
		return mapNativeError(err)
	}
	return uncertainNativeError("send_media", err)
}

func (t *NativeTransport) RecallMessage(ctx context.Context, _, messageID string) error {
	sess, err := t.requireSession()
	if err != nil {
		return err
	}
	req, ok := t.outboxRecall.Get(messageID)
	if !ok {
		return domain.WrapError(domain.ErrInvalidArgument, "message cannot be recalled: missing native recall coordinates")
	}
	res, err := sess.Recall(ctx, req)
	if err != nil {
		return mapSendError("recall", err)
	}
	if !res.Accepted {
		return mapNativeServiceCode("revokemsg", res.ServiceCode, fmt.Sprintf("recall rejected (%d)", res.ServiceCode))
	}
	t.outboxRecall.Remove(messageID)
	if updated, hit := t.messages.markRecalledByServer(req.PeerUsername, req.ServerMessageID); hit {
		t.emitJSONEvent("message.updated", req.PeerUsername, updated)
	}
	return nil
}

func (t *NativeTransport) ForwardMessages(ctx context.Context, idempotencyKey string, req ForwardRequest) ([]NativeMessage, error) {
	sess, err := t.requireSession()
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(req.Mode, "combine") {
		return nil, nativeUnsupported("combined forward bundles")
	}
	dest := strings.TrimSpace(req.Destination)
	if dest == "" || len(req.MessageIDs) == 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "destination and message_ids are required")
	}
	var out []NativeMessage
	for i, mid := range req.MessageIDs {
		rec, ok := t.messages.get(mid)
		if !ok {
			return nil, domain.WrapError(domain.ErrNotFound, "message not found: "+mid)
		}
		idem := idempotencyKey
		if idem != "" && len(req.MessageIDs) > 1 {
			idem = idem + "-" + strconv.Itoa(i)
		}
		// Zero-reupload native app-message forward (excluding subtype-57 refermsg quotes).
		if rec.msgType == 49 {
			if rawXML, hasXML := t.mediaCache.GetXML(mid); hasXML && rawXML != "" {
				if _, isRefer := msgxml.ParseReferMessage(rawXML); !isRefer {
					if ext, ok := sess.(driver.ExtendedSession); ok {
						createdAt := t.now().UTC()
						res, storedXML, fwdErr := ext.ForwardAppMessage(ctx, dest, rawXML, driver.SendOptions{
							IdempotencyKey: t.nextIdempotencyKey(idem),
							CreatedAt:      createdAt,
						})
						if fwdErr != nil {
							return nil, mapSendError("forward_app_message", fwdErr)
						}
						if !res.Accepted {
							return nil, mapNativeServiceCode("sendappmsg", res.ServiceCode, fmt.Sprintf("forward rejected (%d)", res.ServiceCode))
						}
						if res.ServerMessageID == nil || !res.ClientIDMatches {
							return nil, uncertainNativeError("forward_app_message", nil)
						}
						out = append(out, t.storeOutgoingMessage(dest, sess.OwnUsername(), createdAt, 49, rec.msg.Kind, rec.msg.Text, *res.ServerMessageID, storedXML, rec.msg.Filename, rec.msg.MimeType, rec.msg.SizeBytes, nil, rec.msg.Extras))
						continue
					}
				}
			}
		}

		// Fallback by message kind.
		switch rec.msg.Kind {
		case "text", "":
			nm, err := t.SendMessage(ctx, idem, SendIntent{ThreadID: dest, Kind: "text", Text: rec.msg.Text})
			if err != nil {
				return nil, err
			}
			out = append(out, nm)
		case "link", "share":
			urlStr, _ := rec.msg.Extras["wechat.url"].(string)
			title, _ := rec.msg.Extras["wechat.title"].(string)
			desc, _ := rec.msg.Extras["wechat.description"].(string)
			thumb, _ := rec.msg.Extras["wechat.thumbnail_url"].(string)
			nm, err := t.SendMessage(ctx, idem, SendIntent{ThreadID: dest, Kind: "share", Title: firstNonEmpty(title, rec.msg.Text), Description: desc, URL: urlStr, ThumbnailURL: thumb})
			if err != nil {
				return nil, err
			}
			out = append(out, nm)
		case "contact_card":
			cid, _ := rec.msg.Extras["wechat.contact_id"].(string)
			nm, err := t.SendMessage(ctx, idem, SendIntent{ThreadID: dest, Kind: "contact_card", ContactID: firstNonEmpty(cid, rec.msg.Text)})
			if err != nil {
				return nil, err
			}
			out = append(out, nm)
		case "location":
			lat, _ := extractFloat64Extra(rec.msg.Extras["wechat.latitude"])
			lng, _ := extractFloat64Extra(rec.msg.Extras["wechat.longitude"])
			name, _ := rec.msg.Extras["wechat.location_name"].(string)
			addr, _ := rec.msg.Extras["wechat.address"].(string)
			nm, err := t.SendMessage(ctx, idem, SendIntent{ThreadID: dest, Kind: "location", Latitude: lat, Longitude: lng, Name: name, Address: addr})
			if err != nil {
				return nil, err
			}
			out = append(out, nm)
		case "image", "video", "voice", "file":
			mediaID := rec.msg.MediaID
			if mediaID == "" {
				mediaID = "native_msg_" + mid
			}
			rc, mt, fn, _, err := t.DownloadMedia(ctx, mediaID)
			if err != nil {
				return nil, err
			}
			data, readErr := readBoundedBody(rc, int64(t.maxFileSendLimit()))
			_ = rc.Close()
			if readErr != nil {
				return nil, readErr
			}
			src, err := t.UploadMedia(ctx, fn, mt, data)
			if err != nil {
				return nil, err
			}
			nm, err := t.SendMessage(ctx, idem, SendIntent{ThreadID: dest, Kind: rec.msg.Kind, SourceID: src.ID})
			if err != nil {
				return nil, err
			}
			out = append(out, nm)
		default:
			return nil, nativeUnsupported("forwarding message kind " + rec.msg.Kind)
		}
	}
	return out, nil
}

func (t *NativeTransport) ListMessages(_ context.Context, threadID, before, after string, limit int32, cursor string) (NativePage[NativeMessage], error) {
	if _, err := t.requireSession(); err != nil {
		return NativePage[NativeMessage]{}, err
	}
	return t.messages.list(threadID, before, after, limit, cursor), nil
}

func (t *NativeTransport) SearchMessages(_ context.Context, threadID, query string, limit int32, cursor string) (NativePage[NativeMessage], error) {
	if _, err := t.requireSession(); err != nil {
		return NativePage[NativeMessage]{}, err
	}
	return t.messages.search(threadID, query, limit, cursor), nil
}

func (t *NativeTransport) GetMessage(_ context.Context, messageID string) (NativeMessage, error) {
	if _, err := t.requireSession(); err != nil {
		return NativeMessage{}, err
	}
	rec, ok := t.messages.get(messageID)
	if !ok {
		return NativeMessage{}, domain.WrapError(domain.ErrNotFound, "message not found: "+messageID)
	}
	return rec.msg, nil
}

// -----------------------------------------------------------------------------
// Directory, Contacts, Labels, Friend Requests
// -----------------------------------------------------------------------------

func (t *NativeTransport) contactToNative(c driver.RuntimeContact) NativeContact {
	remark := c.Remark
	if ov, ok := t.overlay.Alias(c.Username); ok {
		remark = ov
	}
	avatar := ""
	if c.SmallAvatarURL != "" || c.LargeAvatarURL != "" {
		avatar = "wechat://avatar/" + c.Username
	}
	rel := ""
	if c.Friend {
		rel = "friend"
	}
	return NativeContact{
		ID:          c.Username,
		Username:    c.Username,
		DisplayName: firstNonEmpty(remark, c.Nickname, c.Username),
		Nickname:    c.Nickname,
		Remark:      remark,
		Alias:       c.Alias,
		AvatarURL:   avatar,
		Signature:   c.Signature,
		Relation:    rel,
		IsFriend:    c.Friend,
		Starred:     c.Star,
	}
}

func (t *NativeTransport) ListThreads(_ context.Context, query string, limit int32, cursor string) (NativePage[NativeThread], error) {
	if _, err := t.requireSession(); err != nil {
		return NativePage[NativeThread]{}, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	seen := make(map[string]bool)
	var items []NativeThread
	for _, r := range t.inventory.listRooms() {
		if t.overlay.Removed(r.ID) {
			continue
		}
		topic := r.Topic
		if ov, ok := t.overlay.Room(r.ID); ok && ov.HasTopic {
			topic = ov.Topic
		}
		name := firstNonEmpty(topic, r.ID)
		if q != "" && !strings.Contains(strings.ToLower(name), q) && !strings.Contains(strings.ToLower(r.ID), q) {
			continue
		}
		lastAt := ""
		if r.LastActiveAt > 0 {
			lastAt = time.Unix(r.LastActiveAt, 0).UTC().Format(time.RFC3339)
		}
		avatar := ""
		if r.AvatarURL != "" {
			avatar = "wechat://avatar/" + r.ID
		}
		seen[r.ID] = true
		items = append(items, NativeThread{
			ID:             r.ID,
			PeerID:         r.ID,
			Kind:           "room",
			DisplayName:    name,
			AvatarURL:      avatar,
			MemberCount:    int32(len(r.MemberIDs)),
			LastActivityAt: lastAt,
		})
	}
	for _, rid := range t.overlay.CreatedRooms() {
		if seen[rid] {
			continue
		}
		ov, _ := t.overlay.Room(rid)
		name := firstNonEmpty(ov.Topic, rid)
		if q != "" && !strings.Contains(strings.ToLower(name), q) && !strings.Contains(strings.ToLower(rid), q) {
			continue
		}
		seen[rid] = true
		items = append(items, NativeThread{
			ID:          rid,
			PeerID:      rid,
			Kind:        "room",
			DisplayName: name,
			MemberCount: int32(len(ov.Members)),
		})
	}
	for _, c := range t.inventory.listContacts() {
		if seen[c.Username] {
			continue
		}
		nc := t.contactToNative(c)
		if q != "" && !strings.Contains(strings.ToLower(nc.DisplayName), q) && !strings.Contains(strings.ToLower(nc.ID), q) {
			continue
		}
		seen[c.Username] = true
		items = append(items, NativeThread{
			ID:          nc.ID,
			PeerID:      nc.ID,
			Kind:        "user",
			DisplayName: nc.DisplayName,
			Remark:      nc.Remark,
			AvatarURL:   nc.AvatarURL,
		})
	}
	return paginateSlice(items, limit, cursor), nil
}

func (t *NativeTransport) ListContacts(_ context.Context, query string, limit int32, cursor string) (NativePage[NativeContact], error) {
	if _, err := t.requireSession(); err != nil {
		return NativePage[NativeContact]{}, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	seen := make(map[string]bool)
	var items []NativeContact
	for _, c := range t.inventory.listContacts() {
		nc := t.contactToNative(c)
		if q != "" && !strings.Contains(strings.ToLower(nc.DisplayName), q) &&
			!strings.Contains(strings.ToLower(nc.Nickname), q) &&
			!strings.Contains(strings.ToLower(nc.Remark), q) &&
			!strings.Contains(strings.ToLower(nc.ID), q) {
			continue
		}
		seen[nc.ID] = true
		items = append(items, nc)
	}
	for _, id := range t.observed.ContactIDs() {
		if seen[id] {
			continue
		}
		obs, _ := t.observed.Contact(id)
		remark := ""
		if ov, ok := t.overlay.Alias(id); ok {
			remark = ov
		}
		nc := NativeContact{
			ID:          id,
			Username:    id,
			DisplayName: firstNonEmpty(remark, obs.Name, id),
			Nickname:    obs.Name,
			Remark:      remark,
		}
		if q != "" && !strings.Contains(strings.ToLower(nc.DisplayName), q) && !strings.Contains(strings.ToLower(id), q) {
			continue
		}
		items = append(items, nc)
	}
	return paginateSlice(items, limit, cursor), nil
}

func (t *NativeTransport) SearchContacts(ctx context.Context, req ContactSearchRequest) (NativePage[NativeContact], error) {
	sess, err := t.requireSession()
	if err != nil {
		return NativePage[NativeContact]{}, err
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return t.ListContacts(ctx, "", req.Limit, req.Cursor)
	}
	match, err := sess.SearchFriend(ctx, query)
	if err != nil {
		return NativePage[NativeContact]{}, mapNativeError(err)
	}
	if match.Username == "" {
		return NativePage[NativeContact]{Items: []NativeContact{}}, nil
	}
	t.observed.TouchContact(match.Username, "")
	if c, ok := t.inventory.getContact(match.Username); ok {
		return NativePage[NativeContact]{Items: []NativeContact{t.contactToNative(c)}}, nil
	}
	return NativePage[NativeContact]{
		Items: []NativeContact{{ID: match.Username, Username: match.Username, DisplayName: match.Username}},
	}, nil
}

func (t *NativeTransport) GetContact(ctx context.Context, contactID string) (NativeContact, error) {
	sess, err := t.requireSession()
	if err != nil {
		return NativeContact{}, err
	}
	if strings.TrimSpace(contactID) == "" {
		return NativeContact{}, domain.WrapError(domain.ErrInvalidArgument, "contact_id is required")
	}
	c, ok := t.inventory.getContact(contactID)
	if !ok {
		if inv, hasInv := sess.(driver.InventorySession); hasInv {
			if found, err := inv.LookupContacts(ctx, []string{contactID}); err == nil {
				for _, sc := range found {
					t.inventory.upsertContact(sc)
				}
				c, ok = t.inventory.getContact(contactID)
			}
		}
	}
	var nc NativeContact
	if ok {
		nc = t.contactToNative(c)
	} else if obs, hasObs := t.observed.Contact(contactID); hasObs {
		remark := ""
		if ov, hasOv := t.overlay.Alias(contactID); hasOv {
			remark = ov
		}
		nc = NativeContact{ID: contactID, Username: contactID, DisplayName: firstNonEmpty(remark, obs.Name, contactID), Nickname: obs.Name, Remark: remark}
	} else {
		return NativeContact{}, domain.WrapError(domain.ErrNotFound, "contact not found: "+contactID)
	}
	if ext, hasExt := sess.(driver.ExtendedSession); hasExt {
		if ids, err := ext.ContactLabelIDs(ctx, contactID); err == nil && len(ids) > 0 {
			nc.LabelIDs = make([]int64, len(ids))
			for i, id := range ids {
				nc.LabelIDs[i] = int64(id)
			}
			if labels, err := ext.ListContactLabels(ctx); err == nil {
				byID := make(map[uint32]string, len(labels))
				for _, l := range labels {
					byID[l.ID] = l.Name
				}
				names := make([]string, 0, len(ids))
				for _, id := range ids {
					if name, exists := byID[id]; exists {
						names = append(names, name)
					}
				}
				nc.Labels = FlexibleTags(names)
			}
		}
	}
	return nc, nil
}

func (t *NativeTransport) UpdateContact(ctx context.Context, contactID string, patch ContactPatchRequest) (NativeContact, error) {
	sess, err := t.requireSession()
	if err != nil {
		return NativeContact{}, err
	}
	if patch.Privacy != nil || patch.Description != nil || patch.Starred != nil || patch.Blocked != nil {
		return NativeContact{}, nativeUnsupported("contact privacy/description/starred/blocked updates")
	}
	if patch.Remark != nil {
		res, err := sess.SetContactAlias(ctx, contactID, *patch.Remark)
		if err != nil {
			return NativeContact{}, mapSendError("set_contact_alias", err)
		}
		if res.Uncertain {
			return NativeContact{}, uncertainNativeError("set_contact_alias", nil)
		}
		if !res.Accepted {
			return NativeContact{}, mapNativeServiceCode("oplog", res.ServiceCode, fmt.Sprintf("set alias rejected (%d)", res.ServiceCode))
		}
		t.overlay.RecordAlias(contactID, *patch.Remark)
	}
	if patch.LabelIDs != nil {
		ext, _, err := t.requireExtended()
		if err != nil {
			return NativeContact{}, err
		}
		ids := make([]uint32, len(patch.LabelIDs))
		for i, id := range patch.LabelIDs {
			if id <= 0 || id > math.MaxUint32 {
				return NativeContact{}, domain.WrapError(domain.ErrInvalidArgument, "label_id out of valid uint32 range")
			}
			ids[i] = uint32(id)
		}
		if err := ext.SetContactLabels(ctx, contactID, ids); err != nil {
			return NativeContact{}, mapSendError("set_contact_labels", err)
		}
	}
	return t.GetContact(ctx, contactID)
}

func (t *NativeTransport) ListContactLabels(ctx context.Context) (NativeContactLabelList, error) {
	ext, _, err := t.requireExtended()
	if err != nil {
		return NativeContactLabelList{}, err
	}
	labels, err := ext.ListContactLabels(ctx)
	if err != nil {
		return NativeContactLabelList{}, mapNativeError(err)
	}
	items := make([]NativeContactLabel, len(labels))
	for i, l := range labels {
		items[i] = NativeContactLabel{ID: int64(l.ID), Name: l.Name, SortOrder: int64(i)}
	}
	return NativeContactLabelList{Items: items}, nil
}

func (t *NativeTransport) CreateContactLabel(ctx context.Context, name string) (NativeContactLabel, error) {
	ext, _, err := t.requireExtended()
	if err != nil {
		return NativeContactLabel{}, err
	}
	created, err := ext.AddContactLabel(ctx, strings.TrimSpace(name))
	if err != nil {
		return NativeContactLabel{}, mapNativeError(err)
	}
	return NativeContactLabel{ID: int64(created.ID), Name: created.Name}, nil
}

func (t *NativeTransport) DeleteContactLabel(ctx context.Context, labelID int64) error {
	ext, _, err := t.requireExtended()
	if err != nil {
		return err
	}
	if labelID <= 0 || labelID > math.MaxUint32 {
		return domain.WrapError(domain.ErrInvalidArgument, "label_id must be a positive uint32")
	}
	if err := ext.DeleteContactLabel(ctx, uint32(labelID)); err != nil {
		return mapNativeError(err)
	}
	return nil
}

func (t *NativeTransport) ListContactRequests(_ context.Context, direction string, _ bool, query string, limit int32, cursor string) (NativePage[NativeContactRequest], error) {
	if _, err := t.requireSession(); err != nil {
		return NativePage[NativeContactRequest]{}, err
	}
	if direction != "" && !strings.EqualFold(direction, "incoming") && !strings.EqualFold(direction, "all") {
		return NativePage[NativeContactRequest]{Items: []NativeContactRequest{}}, nil
	}
	items := t.friendReqs.list(t.now())
	q := strings.ToLower(strings.TrimSpace(query))
	if q != "" {
		filtered := items[:0]
		for _, r := range items {
			if strings.Contains(strings.ToLower(r.PeerID), q) || strings.Contains(strings.ToLower(r.Greeting), q) {
				filtered = append(filtered, r)
			}
		}
		items = filtered
	}
	return paginateSlice(items, limit, cursor), nil
}

func (t *NativeTransport) CreateContactRequest(ctx context.Context, _ string, req CreateContactRequestInput) (NativeContactRequest, error) {
	sess, err := t.requireSession()
	if err != nil {
		return NativeContactRequest{}, err
	}
	ref := strings.TrimSpace(req.RecipientRef)
	if ref == "" {
		return NativeContactRequest{}, domain.WrapError(domain.ErrInvalidArgument, "recipient_ref is required")
	}
	err = sess.AddFriend(ctx, ref, req.Message)
	if errors.Is(err, driver.ErrFriendSearchRequired) || errors.Is(err, client.ErrFriendTicketMissing) {
		match, searchErr := sess.SearchFriend(ctx, ref)
		if searchErr != nil {
			return NativeContactRequest{}, mapNativeError(searchErr)
		}
		if match.Username == "" {
			return NativeContactRequest{}, domain.WrapError(domain.ErrNotFound, "contact not found during friend search: "+ref)
		}
		ref = match.Username
		err = sess.AddFriend(ctx, ref, req.Message)
	}
	if err != nil {
		return NativeContactRequest{}, mapNativeError(err)
	}
	return NativeContactRequest{
		ID:        "out_friend_" + ref,
		PeerID:    ref,
		Direction: "outgoing",
		Greeting:  req.Message,
		State:     "pending",
		UpdatedAt: t.now().UTC().Format(time.RFC3339),
	}, nil
}

func (t *NativeTransport) AcceptContactRequest(ctx context.Context, _, requestID string, _ ContactRequestVersionInput) (NativeContact, error) {
	sess, err := t.requireSession()
	if err != nil {
		return NativeContact{}, err
	}
	req, ok := t.friendReqs.get(requestID, t.now())
	if !ok {
		return NativeContact{}, domain.WrapError(domain.ErrNotFound, "incoming friend request not found or expired: "+requestID)
	}
	if err := sess.AcceptFriend(ctx, req.contactID, req.ticket, req.scene); err != nil {
		return NativeContact{}, mapSendError("accept_friend", err)
	}
	t.friendReqs.forget(req)
	t.inventory.ensureStubContact(req.contactID)
	t.observed.TouchContact(req.contactID, "")
	return NativeContact{
		ID:          req.contactID,
		Username:    req.contactID,
		DisplayName: req.contactID,
		Relation:    "friend",
		IsFriend:    true,
	}, nil
}

// -----------------------------------------------------------------------------
// Rooms / Groups
// -----------------------------------------------------------------------------

func (t *NativeTransport) buildNativeGroup(roomID string, r driver.RuntimeRoom, meta groupDetailMeta) NativeGroup {
	topic := r.Topic
	announcement := r.Announcement
	memberIDs := append([]string(nil), r.MemberIDs...)
	if ov, ok := t.overlay.Room(roomID); ok {
		if ov.HasTopic {
			topic = ov.Topic
		}
		if ov.HasAnnouncement {
			announcement = ov.Announcement
		}
		if ov.Created {
			memberIDs = append([]string(nil), ov.Members...)
		} else {
			mset := make(map[string]bool, len(memberIDs))
			for _, id := range memberIDs {
				if !ov.RemovedMembers[id] {
					mset[id] = true
				}
			}
			for id := range ov.Added {
				mset[id] = true
			}
			memberIDs = memberIDs[:0]
			for id := range mset {
				memberIDs = append(memberIDs, id)
			}
		}
	}
	avatar := ""
	if r.AvatarURL != "" {
		avatar = "wechat://avatar/" + roomID
	}
	return NativeGroup{
		ID:                      roomID,
		RoomID:                  roomID,
		DisplayName:             firstNonEmpty(topic, roomID),
		Name:                    firstNonEmpty(topic, roomID),
		Topic:                   firstNonEmpty(topic, roomID),
		Announcement:            announcement,
		OwnerID:                 r.Owner,
		AvatarURL:               avatar,
		MemberCount:             int32(len(memberIDs)),
		AdminIDs:                append([]string(nil), r.AdminIDs...),
		AnnouncementEditor:      meta.editor,
		AnnouncementPublishedAt: meta.publishedAt,
	}
}

func (t *NativeTransport) GetGroup(ctx context.Context, groupID string) (NativeGroup, error) {
	sess, err := t.requireSession()
	if err != nil {
		return NativeGroup{}, err
	}
	if t.overlay.Removed(groupID) {
		return NativeGroup{}, domain.WrapError(domain.ErrNotFound, "room not found: "+groupID)
	}
	r, meta, ok := t.inventory.getRoom(groupID)
	if !ok {
		if inv, hasInv := sess.(driver.InventorySession); hasInv {
			if roster, err := inv.LookupRoom(ctx, groupID, 0); err == nil {
				t.inventory.applyRoomRoster(roster)
			}
			if detail, err := inv.GroupDetail(ctx, groupID); err == nil {
				t.inventory.applyGroupDetail(detail)
			}
			r, meta, ok = t.inventory.getRoom(groupID)
		}
	}
	if !ok {
		if ov, hasOv := t.overlay.Room(groupID); hasOv && !ov.Removed {
			r = driver.RuntimeRoom{ID: groupID}
			ok = true
		} else if topic, members, hasObs := t.observed.Room(groupID); hasObs {
			r = driver.RuntimeRoom{ID: groupID, Topic: topic, MemberIDs: members}
			ok = true
		}
	}
	if !ok {
		return NativeGroup{}, domain.WrapError(domain.ErrNotFound, "room not found: "+groupID)
	}
	return t.buildNativeGroup(groupID, r, meta), nil
}

func (t *NativeTransport) ListGroupMembers(ctx context.Context, groupID string, limit int32, cursor string) (NativePage[NativeGroupMember], error) {
	sess, err := t.requireSession()
	if err != nil {
		return NativePage[NativeGroupMember]{}, err
	}
	r, _, ok := t.inventory.getRoom(groupID)
	if !ok || (len(r.Members) == 0 && len(r.MemberIDs) == 0) {
		if inv, hasInv := sess.(driver.InventorySession); hasInv {
			if roster, err := inv.LookupRoom(ctx, groupID, r.RosterVersion); err == nil {
				t.inventory.applyRoomRoster(roster)
				r, _, ok = t.inventory.getRoom(groupID)
			}
		}
	}
	if !ok {
		if _, members, hasObs := t.observed.Room(groupID); hasObs {
			r = driver.RuntimeRoom{ID: groupID, MemberIDs: members}
		} else if ov, hasOv := t.overlay.Room(groupID); hasOv && !ov.Removed {
			r = driver.RuntimeRoom{ID: groupID, MemberIDs: ov.Members}
		} else {
			return NativePage[NativeGroupMember]{}, domain.WrapError(domain.ErrNotFound, "room not found: "+groupID)
		}
	}
	admins := make(map[string]bool, len(r.AdminIDs))
	for _, a := range r.AdminIDs {
		admins[a] = true
	}
	memberMeta := make(map[string]driver.RuntimeRoomMember, len(r.Members))
	for _, m := range r.Members {
		memberMeta[m.Username] = m
	}
	ids := append([]string(nil), r.MemberIDs...)
	if len(ids) == 0 {
		for _, m := range r.Members {
			ids = append(ids, m.Username)
		}
	}
	if ov, hasOv := t.overlay.Room(groupID); hasOv {
		if ov.Created {
			ids = append([]string(nil), ov.Members...)
		} else {
			mset := make(map[string]bool, len(ids))
			for _, id := range ids {
				if !ov.RemovedMembers[id] {
					mset[id] = true
				}
			}
			for id := range ov.Added {
				mset[id] = true
			}
			ids = ids[:0]
			for id := range mset {
				ids = append(ids, id)
			}
		}
	}
	sort.Strings(ids)
	items := make([]NativeGroupMember, 0, len(ids))
	for _, id := range ids {
		mm := memberMeta[id]
		role := "member"
		if id == r.Owner {
			role = "owner"
		} else if admins[id] {
			role = "admin"
		}
		avatar := ""
		if c, hasC := t.inventory.getContact(id); hasC && (c.SmallAvatarURL != "" || c.LargeAvatarURL != "") {
			avatar = "wechat://avatar/" + id
		}
		items = append(items, NativeGroupMember{
			ID:              id,
			Username:        id,
			DisplayName:     firstNonEmpty(mm.Nickname, id),
			Nickname:        mm.Nickname,
			RoomDisplayName: mm.RoomDisplayName,
			GroupAlias:      mm.RoomDisplayName,
			AvatarURL:       avatar,
			Role:            role,
		})
	}
	return paginateSlice(items, limit, cursor), nil
}

func (t *NativeTransport) CreateGroup(ctx context.Context, _ string, req CreateGroupRequest) (NativeGroup, error) {
	sess, err := t.requireSession()
	if err != nil {
		return NativeGroup{}, err
	}
	res, err := sess.CreateRoom(ctx, append([]string(nil), req.Members...), req.Name)
	if err != nil {
		return NativeGroup{}, mapSendError("create_room", err)
	}
	if res.Uncertain {
		return NativeGroup{}, uncertainNativeError("create_room", nil)
	}
	if !res.Accepted {
		return NativeGroup{}, mapNativeServiceCode("createchatroom", res.ServiceCode, fmt.Sprintf("create room rejected (%d)", res.ServiceCode))
	}
	if res.RoomID == "" {
		return NativeGroup{}, uncertainNativeError("create_room", nil)
	}
	members := append(append([]string(nil), req.Members...), sess.OwnUsername())
	t.overlay.RecordCreated(res.RoomID, req.Name, members)
	t.observed.TouchRoom(res.RoomID, req.Name, members...)
	return NativeGroup{
		ID:          res.RoomID,
		RoomID:      res.RoomID,
		DisplayName: firstNonEmpty(req.Name, res.RoomID),
		Name:        firstNonEmpty(req.Name, res.RoomID),
		Topic:       firstNonEmpty(req.Name, res.RoomID),
		OwnerID:     sess.OwnUsername(),
		MemberCount: int32(len(members)),
	}, nil
}

func (t *NativeTransport) UpdateGroup(ctx context.Context, groupID string, req UpdateGroupRequest) (NativeGroup, error) {
	sess, err := t.requireSession()
	if err != nil {
		return NativeGroup{}, err
	}
	if req.Remark != nil || req.SavedToContacts != nil {
		return NativeGroup{}, nativeUnsupported("room remark/saved-to-contacts settings")
	}
	if req.Name != nil {
		res, err := sess.RenameRoom(ctx, groupID, *req.Name)
		if err != nil {
			return NativeGroup{}, mapSendError("rename_room", err)
		}
		if res.Uncertain {
			return NativeGroup{}, uncertainNativeError("rename_room", nil)
		}
		if !res.Accepted {
			return NativeGroup{}, mapNativeServiceCode("oplog", res.ServiceCode, fmt.Sprintf("rename room rejected (%d)", res.ServiceCode))
		}
		t.overlay.RecordTopic(groupID, *req.Name)
	}
	return t.GetGroup(ctx, groupID)
}

func (t *NativeTransport) AddGroupMembers(ctx context.Context, _, groupID string, req GroupMembersRequest) ([]string, []string, error) {
	sess, err := t.requireSession()
	if err != nil {
		return nil, nil, err
	}
	res, err := sess.AddRoomMembers(ctx, groupID, append([]string(nil), req.Members...))
	if err != nil {
		return nil, nil, mapSendError("add_room_members", err)
	}
	if res.Uncertain {
		return nil, nil, uncertainNativeError("add_room_members", nil)
	}
	if !res.Accepted {
		return nil, req.Members, mapNativeServiceCode("addchatroommember", res.ServiceCode, fmt.Sprintf("add members rejected (%d)", res.ServiceCode))
	}
	t.overlay.RecordMembers(groupID, req.Members, true)
	t.observed.TouchRoom(groupID, "", req.Members...)
	return append([]string(nil), req.Members...), nil, nil
}

func (t *NativeTransport) RemoveGroupMembers(ctx context.Context, _, groupID string, req GroupMembersRequest) ([]string, []string, error) {
	sess, err := t.requireSession()
	if err != nil {
		return nil, nil, err
	}
	res, err := sess.RemoveRoomMembers(ctx, groupID, append([]string(nil), req.Members...))
	if err != nil {
		return nil, nil, mapSendError("remove_room_members", err)
	}
	if res.Uncertain {
		return nil, nil, uncertainNativeError("remove_room_members", nil)
	}
	if !res.Accepted {
		return nil, req.Members, mapNativeServiceCode("delchatroommember", res.ServiceCode, fmt.Sprintf("remove members rejected (%d)", res.ServiceCode))
	}
	t.overlay.RecordMembers(groupID, req.Members, false)
	return append([]string(nil), req.Members...), nil, nil
}

func (t *NativeTransport) SetGroupAnnouncement(ctx context.Context, _, groupID string, req GroupAnnouncementRequest) (NativeGroup, error) {
	sess, err := t.requireSession()
	if err != nil {
		return NativeGroup{}, err
	}
	var res driver.RoomMutationReceipt
	if req.Text == "" {
		res, err = sess.ClearRoomAnnouncement(ctx, groupID)
	} else {
		ext, ok := sess.(driver.ExtendedSession)
		if !ok {
			return NativeGroup{}, nativeUnsupported("non-empty room announcements")
		}
		res, err = ext.SetRoomAnnouncement(ctx, groupID, req.Text)
	}
	if err != nil {
		return NativeGroup{}, mapSendError("set_room_announcement", err)
	}
	if res.Uncertain {
		return NativeGroup{}, uncertainNativeError("set_room_announcement", nil)
	}
	if !res.Accepted {
		return NativeGroup{}, mapNativeServiceCode("setchatroomannouncement", res.ServiceCode, fmt.Sprintf("announcement update rejected (%d)", res.ServiceCode))
	}
	t.overlay.RecordAnnouncement(groupID, req.Text)
	t.inventory.applyGroupDetail(driver.GroupDetail{
		GroupID:      groupID,
		Announcement: req.Text,
		Editor:       sess.OwnUsername(),
		PublishedAt:  uint32(t.now().Unix()),
	})
	return t.GetGroup(ctx, groupID)
}

func (t *NativeTransport) LeaveGroup(ctx context.Context, _, groupID string) error {
	sess, err := t.requireSession()
	if err != nil {
		return err
	}
	res, err := sess.LeaveRoom(ctx, groupID)
	if err != nil {
		return mapSendError("leave_room", err)
	}
	if res.Uncertain {
		return uncertainNativeError("leave_room", nil)
	}
	if !res.Accepted {
		return mapNativeServiceCode("oplog", res.ServiceCode, fmt.Sprintf("leave room rejected (%d)", res.ServiceCode))
	}
	t.overlay.RecordRemoved(groupID)
	return nil
}

func (t *NativeTransport) GetGroupQRCode(ctx context.Context, groupID string) (GroupQRCodeResult, error) {
	ext, _, err := t.requireExtended()
	if err != nil {
		return GroupQRCodeResult{}, err
	}
	if !msgxml.IsChatroom(groupID) {
		return GroupQRCodeResult{}, domain.WrapError(domain.ErrInvalidArgument, "invalid WeChat room ID: "+groupID)
	}
	res, err := ext.RoomQRCode(ctx, groupID)
	if err != nil {
		return GroupQRCodeResult{}, mapNativeError(err)
	}
	qrURL := res.URL
	if qrURL == "" && len(res.Image) > 0 {
		if decoded, decErr := qrdecode.Decode(res.Image); decErr == nil {
			qrURL = decoded
		}
	}
	return GroupQRCodeResult{Image: append([]byte(nil), res.Image...), URL: qrURL}, nil
}

// -----------------------------------------------------------------------------
// Media Upload
// -----------------------------------------------------------------------------

func (t *NativeTransport) UploadMedia(_ context.Context, filename, mimeType string, data []byte) (OwnedMediaSource, error) {
	if _, err := t.requireSession(); err != nil {
		return OwnedMediaSource{}, err
	}
	entry, err := t.uploads.put(filename, mimeType, data, t.now().UTC())
	if err != nil {
		return OwnedMediaSource{}, err
	}
	return OwnedMediaSource{
		ID:        entry.id,
		MimeType:  entry.mimeType,
		Filename:  entry.filename,
		SizeBytes: int64(len(entry.data)),
		URL:       "https://wechat-native.local/v1/media/" + entry.id,
	}, nil
}

// -----------------------------------------------------------------------------
// Daemon-only methods (explicitly return ErrUnsupportedCapability)
// -----------------------------------------------------------------------------

func (t *NativeTransport) UpdateOwnProfile(context.Context, OwnProfilePatchInput) (OwnProfileView, error) {
	return OwnProfileView{}, nativeUnsupported("profile updates")
}
func (t *NativeTransport) UploadProfileAvatar(context.Context, string, []byte) error {
	return nativeUnsupported("profile avatar upload")
}
func (t *NativeTransport) UploadProfileCover(context.Context, string, []byte) error {
	return nativeUnsupported("profile cover upload")
}
func (t *NativeTransport) GetProfileQRCode(context.Context) ([]byte, error) {
	return nil, nativeUnsupported("own profile QR code")
}
func (t *NativeTransport) GetTextStatus(context.Context) (OwnTextStatusView, error) {
	return OwnTextStatusView{}, nativeUnsupported("text status")
}
func (t *NativeTransport) SetTextStatus(context.Context, string, SetOwnTextStatusInput) (OwnTextStatus, error) {
	return OwnTextStatus{}, nativeUnsupported("text status")
}
func (t *NativeTransport) ClearTextStatus(context.Context) (OwnTextStatusClearResult, error) {
	return OwnTextStatusClearResult{}, nativeUnsupported("text status")
}
func (t *NativeTransport) SetTyping(context.Context, string, TypingSendRequest) (TypingUpdate, error) {
	return TypingUpdate{}, nativeUnsupported("typing indicators")
}
func (t *NativeTransport) MarkRead(context.Context, string, ThreadReadStateRequest) error {
	return nativeUnsupported("mark read")
}
func (t *NativeTransport) SetThreadUnreadMark(context.Context, string, ThreadUnreadMarkRequest) (NativeThread, error) {
	return NativeThread{}, nativeUnsupported("thread unread mark")
}
func (t *NativeTransport) SetThreadNotifications(context.Context, string, ThreadNotificationsRequest) (NativeThread, error) {
	return NativeThread{}, nativeUnsupported("thread notification settings")
}
func (t *NativeTransport) SetThreadPin(context.Context, string, ThreadPinRequest) (NativeThread, error) {
	return NativeThread{}, nativeUnsupported("thread pinning")
}
func (t *NativeTransport) SetThreadFold(context.Context, string, ThreadFoldRequest) (NativeThread, error) {
	return NativeThread{}, nativeUnsupported("thread folding")
}
func (t *NativeTransport) TranslateMessage(context.Context, string, MessageTranslationRequest) (MessageTranslation, error) {
	return MessageTranslation{}, nativeUnsupported("message translation")
}
func (t *NativeTransport) ClearMessageTranslation(context.Context, string) error {
	return nativeUnsupported("message translation")
}
func (t *NativeTransport) TranscribeMessage(context.Context, string) (MessageTranscript, error) {
	return MessageTranscript{}, nativeUnsupported("voice transcription")
}
func (t *NativeTransport) GetMessageArticle(context.Context, string, int32) (MessageArticle, error) {
	return MessageArticle{}, nativeUnsupported("article reading")
}
func (t *NativeTransport) DeleteContact(context.Context, string) error {
	return nativeUnsupported("contact deletion")
}
func (t *NativeTransport) RejectContactRequest(context.Context, string, ContactRequestVersionInput) error {
	return nativeUnsupported("rejecting friend requests")
}
func (t *NativeTransport) SetGroupMyName(context.Context, string, GroupMyNameRequest) (NativeGroup, error) {
	return NativeGroup{}, nativeUnsupported("group display name")
}
func (t *NativeTransport) SetGroupJoinApproval(context.Context, string, GroupJoinApprovalRequest) (NativeGroup, error) {
	return NativeGroup{}, nativeUnsupported("group join approval")
}
func (t *NativeTransport) SetGroupAdmin(context.Context, string, string, bool) error {
	return nativeUnsupported("group admin management")
}
func (t *NativeTransport) PinGroupMessage(context.Context, string, string, bool) (bool, error) {
	return false, nativeUnsupported("group message pinning")
}
func (t *NativeTransport) ListMoments(context.Context, string, string, bool, int32, string) (NativePage[Moment], error) {
	return NativePage[Moment]{}, nativeUnsupported("Moments")
}
func (t *NativeTransport) GetMoment(context.Context, string, bool) (Moment, error) {
	return Moment{}, nativeUnsupported("Moments")
}
func (t *NativeTransport) PostMoment(context.Context, string, MomentPostRequest) (Moment, error) {
	return Moment{}, nativeUnsupported("Moments publishing")
}
func (t *NativeTransport) UpdateMoment(context.Context, string, MomentUpdate) (Moment, error) {
	return Moment{}, nativeUnsupported("Moments pinning")
}
func (t *NativeTransport) DeleteMoment(context.Context, string) error {
	return nativeUnsupported("Moments deletion")
}
func (t *NativeTransport) SetMomentLike(context.Context, string, bool) (bool, error) {
	return false, nativeUnsupported("Moments reactions")
}
func (t *NativeTransport) AddMomentComment(context.Context, string, string, MomentCommentBody) (MomentComment, error) {
	return MomentComment{}, nativeUnsupported("Moments comments")
}
func (t *NativeTransport) DeleteMomentComment(context.Context, string, string) error {
	return nativeUnsupported("Moments comments")
}
func (t *NativeTransport) GetMomentArticle(context.Context, string, int32) (MessageArticle, error) {
	return MessageArticle{}, nativeUnsupported("Moments articles")
}
func (t *NativeTransport) ListOfficialAccounts(context.Context, string, bool, int32, string) (NativePage[OfficialAccount], error) {
	return NativePage[OfficialAccount]{}, nativeUnsupported("Official Account subscriptions")
}
func (t *NativeTransport) ListOfficialAccountFeed(context.Context, string, int32, string) (NativePage[OfficialAccountFeedItem], error) {
	return NativePage[OfficialAccountFeedItem]{}, nativeUnsupported("Official Account feed")
}
func (t *NativeTransport) SearchOfficialAccounts(context.Context, OfficialAccountSearchRequest) (NativePage[OfficialAccount], error) {
	return NativePage[OfficialAccount]{}, nativeUnsupported("Official Account search")
}
func (t *NativeTransport) FollowOfficialAccount(context.Context, string, FollowOfficialAccountRequest) (OfficialAccount, error) {
	return OfficialAccount{}, nativeUnsupported("Official Account subscriptions")
}
func (t *NativeTransport) UnfollowOfficialAccount(context.Context, string) error {
	return nativeUnsupported("Official Account subscriptions")
}
func (t *NativeTransport) SetOfficialAccountStar(context.Context, string, OfficialAccountStarRequest) (OfficialAccount, error) {
	return OfficialAccount{}, nativeUnsupported("Official Account subscriptions")
}
func (t *NativeTransport) ClickOfficialAccountMenu(context.Context, string, string, OfficialAccountMenuClickRequest) error {
	return nativeUnsupported("Official Account menus")
}
func (t *NativeTransport) ListFavorites(context.Context, string, string, bool, string, int32, string) (NativePage[Favorite], error) {
	return NativePage[Favorite]{}, nativeUnsupported("Favorites")
}
func (t *NativeTransport) GetFavorite(context.Context, string) (Favorite, error) {
	return Favorite{}, nativeUnsupported("Favorites")
}
func (t *NativeTransport) GetFavoriteArticle(context.Context, string, int32) (MessageArticle, error) {
	return MessageArticle{}, nativeUnsupported("Favorites articles")
}
func (t *NativeTransport) CreateFavorite(context.Context, string, FavoriteCreateRequest) (Favorite, error) {
	return Favorite{}, nativeUnsupported("Favorites")
}
func (t *NativeTransport) PatchFavorite(context.Context, string, FavoritePatchRequest) (Favorite, error) {
	return Favorite{}, nativeUnsupported("Favorites")
}
func (t *NativeTransport) SetFavoriteNote(context.Context, string, FavoriteNoteRequest) (FavoriteNoteChange, error) {
	return FavoriteNoteChange{}, nativeUnsupported("Favorites")
}
func (t *NativeTransport) DeleteFavorite(context.Context, string) error {
	return nativeUnsupported("Favorites")
}
func (t *NativeTransport) ListFavoriteTags(context.Context) ([]FavoriteTag, error) {
	return nil, nativeUnsupported("Favorites")
}
func (t *NativeTransport) CreateDownload(context.Context, DownloadRequest) (MediaJob, error) {
	return MediaJob{}, nativeUnsupported("async media download jobs")
}
func (t *NativeTransport) GetDownloadContent(context.Context, string) (io.ReadCloser, string, string, int64, error) {
	return nil, "", "", 0, nativeUnsupported("async media download jobs")
}
func (t *NativeTransport) ListTransfers(context.Context, string, int32, string) (NativePage[NativeTransfer], error) {
	return NativePage[NativeTransfer]{}, nativeUnsupported("payments/transfers")
}
func (t *NativeTransport) AcceptTransfer(context.Context, string, string) (TransferActionResult, error) {
	return TransferActionResult{}, nativeUnsupported("payments/transfers")
}
func (t *NativeTransport) RefuseTransfer(context.Context, string, string) (TransferActionResult, error) {
	return TransferActionResult{}, nativeUnsupported("payments/transfers")
}
func (t *NativeTransport) GetRedPacket(context.Context, string) (RedPacketView, error) {
	return RedPacketView{}, nativeUnsupported("red packets")
}
func (t *NativeTransport) OpenRedPacket(context.Context, string, string) (RedPacketOpenResult, error) {
	return RedPacketOpenResult{}, nativeUnsupported("red packets")
}

func paginateSlice[T any](items []T, limit int32, cursor string) NativePage[T] {
	if limit <= 0 {
		limit = 50
	}
	offset := 0
	if cursor != "" {
		if n, err := strconv.Atoi(cursor); err == nil && n >= 0 {
			offset = n
		}
	}
	if offset >= len(items) {
		return NativePage[T]{Items: []T{}}
	}
	end := offset + int(limit)
	hasMore := end < len(items)
	if end > len(items) {
		end = len(items)
	}
	next := ""
	if hasMore {
		next = strconv.Itoa(end)
	}
	return NativePage[T]{
		Items:      items[offset:end],
		NextCursor: next,
		HasMore:    hasMore,
	}
}
