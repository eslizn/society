package weibopersonal

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

const maxSeenMsgEntries = 4096

// Driver implements AccountDriver and 9 domain ports for weibo.personal_web.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedEntityPort
	providerkit.UnimplementedMessagingPort
	providerkit.UnimplementedInteractionPort
	providerkit.UnimplementedCollectionPort
	providerkit.UnimplementedInsightPort

	mu       sync.RWMutex
	cfg      Config
	tr       Transport
	authMgr  *providerkit.AuthSessionManager
	activeQR string
	eventSeq atomic.Uint64

	loopMu     sync.Mutex
	loopCancel context.CancelFunc
	loopSeq    uint64
	loopWG     sync.WaitGroup

	pollMu         sync.Mutex
	pollBaselineOK bool
	seenConvLastID map[string]string
	seenMsgIDs     map[string]struct{}
	seenMsgOrder   []string
}

var (
	_ provider.AccountDriver   = (*Driver)(nil)
	_ provider.AuthPort        = (*Driver)(nil)
	_ provider.EntityPort      = (*Driver)(nil)
	_ provider.RelationPort    = (*Driver)(nil)
	_ provider.MessagingPort   = (*Driver)(nil)
	_ provider.ContentPort     = (*Driver)(nil)
	_ provider.InteractionPort = (*Driver)(nil)
	_ provider.CollectionPort  = (*Driver)(nil)
	_ provider.MediaPort       = (*Driver)(nil)
	_ provider.InsightPort     = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, parsed Config, host provider.HostServices, tr Transport) *Driver {
	if cfg.AccountID == "" {
		cfg.AccountID = "weibo-personal"
	}
	if cfg.Platform == "" {
		cfg.Platform = Platform
	}
	base := providerkit.NewDriverBase(cfg, host, desc, 128)
	return &Driver{
		DriverBase:     base,
		cfg:            parsed,
		tr:             tr,
		authMgr:        providerkit.NewAuthSessionManager(cfg.AccountID, base.Now),
		seenConvLastID: make(map[string]string),
		seenMsgIDs:     make(map[string]struct{}),
	}
}

func (d *Driver) nextEventID(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, d.Now().UnixNano(), d.eventSeq.Add(1))
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return providerkit.MapTransportError(ctx.Err())
	}
	gen, started := d.MarkStarted(domain.AccountStatusStarting, domain.SessionTierAuthRequired, "starting")
	if !started {
		return nil
	}
	if d.tr.HasLoginSession() {
		u, ok, err := d.tr.CheckSession(ctx)
		if !d.IsActiveGen(gen) {
			return domain.WrapError(domain.ErrAccountNotReady, "weibo.personal_web stopped during start")
		}
		if err == nil && ok {
			snap := d.tr.SessionSnapshot()
			d.mu.Lock()
			d.cfg.Cookie = snap.Cookie
			if u.UID != "" {
				d.cfg.UID = u.UID
			} else if snap.UID != "" {
				d.cfg.UID = snap.UID
			}
			if snap.XSRFToken != "" {
				d.cfg.XSRFToken = snap.XSRFToken
			}
			d.mu.Unlock()
			if !d.IsActiveGen(gen) {
				return domain.WrapError(domain.ErrAccountNotReady, "weibo.personal_web stopped during start")
			}
			d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated")
			d.ensureIMLoop()
			return nil
		}
		if err != nil && !errors.Is(err, domain.ErrAuthRequired) {
			if !d.IsActiveGen(gen) {
				return domain.WrapError(domain.ErrAccountNotReady, "weibo.personal_web stopped during start")
			}
			d.MarkStopped(err.Error())
			return err
		}
		msg := "weibo session is not authenticated"
		if err != nil {
			msg = err.Error()
		}
		if !d.IsActiveGen(gen) {
			return domain.WrapError(domain.ErrAccountNotReady, "weibo.personal_web stopped during start")
		}
		d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, msg)
		return nil
	}
	if !d.IsActiveGen(gen) {
		return domain.WrapError(domain.ErrAccountNotReady, "weibo.personal_web stopped during start")
	}
	d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "Weibo QR login or browser Cookie is required")
	return nil
}

func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return providerkit.MapTransportError(ctx.Err())
	}
	d.MarkStopped("stopped")
	d.stopIMLoop()
	d.authMgr.Reset()
	return nil
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	return d.BaseCapabilities(capability.AuthQR, capability.AuthTicket)
}

func (d *Driver) persistSession(ctx context.Context, patch map[string]any, clearKeys []string) {
	if d.Host().PersistSessionConfig != nil {
		_ = d.Host().PersistSessionConfig(ctx, patch, clearKeys)
	}
}

func (d *Driver) sessionPatchLocked() map[string]any {
	patch := make(map[string]any)
	if d.cfg.Cookie != "" {
		patch["cookie"] = d.cfg.Cookie
	}
	if d.cfg.UID != "" {
		patch["uid"] = d.cfg.UID
	}
	if d.cfg.XSRFToken != "" {
		patch["xsrf_token"] = d.cfg.XSRFToken
	}
	return patch
}

func (d *Driver) ensureIMLoop() {
	d.mu.RLock()
	dmSec := d.cfg.DMPollIntervalSec
	kaSec := d.cfg.KeepaliveIntervalSec
	d.mu.RUnlock()
	if dmSec <= 0 && kaSec <= 0 {
		return
	}
	d.loopMu.Lock()
	defer d.loopMu.Unlock()
	gen := d.Generation()
	if !d.IsActiveGen(gen) || d.loopCancel != nil {
		return
	}
	d.loopSeq++
	mySeq := d.loopSeq
	loopCtx, cancel := context.WithCancel(context.Background())
	d.loopCancel = cancel
	d.loopWG.Add(1)
	go d.imLoop(loopCtx, gen, mySeq, time.Duration(dmSec)*time.Second, time.Duration(kaSec)*time.Second)
}

func (d *Driver) stopIMLoop() {
	d.loopMu.Lock()
	cancel := d.loopCancel
	d.loopCancel = nil
	d.loopSeq++
	d.loopMu.Unlock()
	if cancel != nil {
		cancel()
		d.loopWG.Wait()
	}
}

func (d *Driver) imLoop(ctx context.Context, gen uint64, seq uint64, dmInterval, kaInterval time.Duration) {
	defer d.loopWG.Done()
	defer func() {
		d.loopMu.Lock()
		if d.loopSeq == seq {
			d.loopCancel = nil
		}
		d.loopMu.Unlock()
	}()

	var dmCh <-chan time.Time
	var kaCh <-chan time.Time
	if dmInterval > 0 {
		t := time.NewTicker(dmInterval)
		defer t.Stop()
		dmCh = t.C
		if !d.pollIMOnce(ctx, gen, seq) {
			return
		}
	}
	if kaInterval > 0 {
		t := time.NewTicker(kaInterval)
		defer t.Stop()
		kaCh = t.C
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-dmCh:
			if !d.pollIMOnce(ctx, gen, seq) {
				return
			}
		case <-kaCh:
			if !d.keepaliveOnce(ctx, gen, seq) {
				return
			}
		}
	}
}

func (d *Driver) isActiveLoop(gen, seq uint64) bool {
	if !d.IsActiveGen(gen) {
		return false
	}
	d.loopMu.Lock()
	active := d.loopSeq == seq
	d.loopMu.Unlock()
	return active
}

func (d *Driver) keepaliveOnce(ctx context.Context, gen, seq uint64) bool {
	if !d.isActiveLoop(gen, seq) || !d.tr.HasLoginSession() {
		return false
	}
	snap, changed, err := d.tr.Keepalive(ctx)
	if !d.isActiveLoop(gen, seq) {
		return false
	}
	if err != nil {
		if isAuthRequiredErr(err) {
			d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, err.Error())
			return false
		}
		return true
	}
	if changed {
		d.mu.Lock()
		d.cfg.Cookie = snap.Cookie
		if snap.UID != "" {
			d.cfg.UID = snap.UID
		}
		if snap.XSRFToken != "" {
			d.cfg.XSRFToken = snap.XSRFToken
		}
		patch := d.sessionPatchLocked()
		d.mu.Unlock()
		pCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		d.persistSession(pCtx, patch, nil)
		cancel()
	}
	return true
}

func (d *Driver) resetPollBaseline() {
	d.pollMu.Lock()
	defer d.pollMu.Unlock()
	d.pollBaselineOK = false
	clear(d.seenConvLastID)
	clear(d.seenMsgIDs)
	d.seenMsgOrder = nil
}

func (d *Driver) markMsgSeenLocked(key string) bool {
	if key == "" {
		return false
	}
	if _, exists := d.seenMsgIDs[key]; exists {
		return false
	}
	d.seenMsgIDs[key] = struct{}{}
	d.seenMsgOrder = append(d.seenMsgOrder, key)
	if len(d.seenMsgOrder) > maxSeenMsgEntries {
		evict := d.seenMsgOrder[0]
		d.seenMsgOrder = d.seenMsgOrder[1:]
		delete(d.seenMsgIDs, evict)
	}
	return true
}

func convMapKey(c WebConversation) string {
	if c.IsGroup {
		return formatGroupTargetID(c.ID)
	}
	return c.ID
}

// pollIMOnce pulls WebIM conversations and emits unseen incoming messages without
// calling clear_unread (preserving unread state on the native Weibo app).
// Returns false if polling must stop because authentication expired.
func (d *Driver) pollIMOnce(ctx context.Context, gen, seq uint64) bool {
	if ctx.Err() != nil || !d.isActiveLoop(gen, seq) || !d.tr.HasLoginSession() {
		return false
	}
	convs, err := d.tr.ListConversations(ctx, 30)
	if !d.isActiveLoop(gen, seq) {
		return false
	}
	if err != nil {
		if isAuthRequiredErr(err) {
			d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, err.Error())
			return false
		}
		return true
	}

	d.pollMu.Lock()
	isBaseline := !d.pollBaselineOK
	if isBaseline {
		for _, c := range convs {
			ck := convMapKey(c)
			if c.LastMessageID != "" {
				d.seenConvLastID[ck] = c.LastMessageID
				d.markMsgSeenLocked(ck + "#" + c.LastMessageID)
			} else {
				d.seenConvLastID[ck] = ""
			}
		}
		d.pollBaselineOK = true
		d.pollMu.Unlock()
		return true
	}

	var toFetch []WebConversation
	for _, c := range convs {
		ck := convMapKey(c)
		prevLast, known := d.seenConvLastID[ck]
		if !known {
			if c.UnreadCount > 0 || c.LastMessageID != "" {
				toFetch = append(toFetch, c)
			}
			continue
		}
		if c.LastMessageID != "" && c.LastMessageID != prevLast {
			toFetch = append(toFetch, c)
			continue
		}
		if c.UnreadCount > 0 && c.LastMessageID == "" {
			toFetch = append(toFetch, c)
		}
	}
	d.pollMu.Unlock()

	selfUID := d.tr.SelfUID()
	for _, c := range toFetch {
		if ctx.Err() != nil || !d.isActiveLoop(gen, seq) {
			return false
		}
		msgs, _, merr := d.tr.ListDirectMessages(ctx, c.ID, c.IsGroup, "", 20)
		if !d.isActiveLoop(gen, seq) {
			return false
		}
		if merr != nil {
			if isAuthRequiredErr(merr) {
				d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, merr.Error())
				return false
			}
			continue
		}
		slices.SortFunc(msgs, func(a, b WebDirectMessage) int {
			if !a.CreatedAt.IsZero() && !b.CreatedAt.IsZero() {
				if cmp := a.CreatedAt.Compare(b.CreatedAt); cmp != 0 {
					return cmp
				}
			}
			ai, aErr := strconv.ParseInt(a.ID, 10, 64)
			bi, bErr := strconv.ParseInt(b.ID, 10, 64)
			if aErr == nil && bErr == nil {
				switch {
				case ai < bi:
					return -1
				case ai > bi:
					return 1
				}
			}
			if a.ID < b.ID {
				return -1
			}
			if a.ID > b.ID {
				return 1
			}
			return 0
		})

		ck := convMapKey(c)
		d.pollMu.Lock()
		if c.LastMessageID != "" {
			d.seenConvLastID[ck] = c.LastMessageID
		} else if len(msgs) > 0 && msgs[len(msgs)-1].ID != "" {
			d.seenConvLastID[ck] = msgs[len(msgs)-1].ID
		}
		var fresh []WebDirectMessage
		for _, m := range msgs {
			if m.ID == "" {
				continue
			}
			if d.markMsgSeenLocked(ck + "#" + m.ID) {
				fresh = append(fresh, m)
			}
		}
		d.pollMu.Unlock()

		for _, m := range fresh {
			if m.IsOutgoing || (selfUID != "" && m.SenderID == selfUID) {
				continue
			}
			var target domain.SubjectRef
			var extras domain.Extras
			if c.IsGroup {
				gid := formatGroupTargetID(c.ID)
				target = domain.RoomSubject(gid)
				if c.Name != "" {
					extras = domain.Extras{
						"weibo.group_name": c.Name,
					}
				}
			} else {
				target = domain.ConversationSubject(c.ID)
			}
			var media []domain.MediaRef
			for _, u := range m.MediaURLs {
				media = append(media, domain.MediaRef{RemoteURL: u})
			}
			kind := domain.MessageKindText
			if m.Text == "" && len(media) > 0 {
				kind = domain.MessageKindImage
			}
			ts := m.CreatedAt
			if ts.IsZero() {
				ts = d.Now()
			}
			dm := domain.Message{
				Subject:    domain.MessageSubject(target.ID, m.ID),
				MessageID:  m.ID,
				AccountID:  d.Config().AccountID,
				Platform:   Platform,
				Target:     target,
				SenderID:   m.SenderID,
				SenderName: m.SenderName,
				Kind:       kind,
				Text:       m.Text,
				Media:      media,
				IsOutgoing: false,
				Timestamp:  ts,
				Extras:     extras,
			}
			d.Emit(domain.EventEnvelope{
				EventID:   d.nextEventID("wb-im"),
				Topic:     domain.EventTopicInboundMessage,
				Subject:   &target,
				Timestamp: ts,
				Message:   &dm,
				Extras:    extras,
			})
		}
	}
	return true
}
