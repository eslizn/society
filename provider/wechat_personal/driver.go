package wechatpersonal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

// Driver implements AccountDriver plus 12 segregated optional capability ports
// for personal WeChat accounts via the agent-wechat daemon.
type Driver struct {
	cfg        provider.AccountConfig
	host       provider.HostServices
	transport  Transport
	descriptor provider.ProviderDescriptor
	now        func() time.Time

	mu              sync.RWMutex
	started         bool
	stopped         bool
	status          domain.AccountStatus
	statusMsg       string
	remoteCaps      *AccountCapabilities
	lastCursor      string
	lastAuthSession string
	pollInterval    time.Duration

	events   chan domain.EventEnvelope
	pumpStop context.CancelFunc
	pumpWG   sync.WaitGroup
}

// Compile-time assertions for AccountDriver and all 12 supported ports.
var (
	_ provider.AccountDriver      = (*Driver)(nil)
	_ provider.AuthPort           = (*Driver)(nil)
	_ provider.MessagingPort      = (*Driver)(nil)
	_ provider.DirectoryPort      = (*Driver)(nil)
	_ provider.RoomModerationPort = (*Driver)(nil)
	_ provider.PublishingPort     = (*Driver)(nil)
	_ provider.EngagementPort     = (*Driver)(nil)
	_ provider.MediaPort          = (*Driver)(nil)
	_ provider.ProfilePort        = (*Driver)(nil)
	_ provider.ConversationPort   = (*Driver)(nil)
	_ provider.FeedPort           = (*Driver)(nil)
	_ provider.CollectionPort     = (*Driver)(nil)
	_ provider.PaymentPort        = (*Driver)(nil)
)

func newDriver(cfg provider.AccountConfig, host provider.HostServices, tr Transport, desc provider.ProviderDescriptor, now func() time.Time) *Driver {
	return &Driver{
		cfg:        cfg,
		host:       host,
		transport:  tr,
		descriptor: desc,
		now:        now,
		status:     domain.AccountStatusStopped,
		events:     make(chan domain.EventEnvelope, 128),
	}
}

func (d *Driver) Descriptor() provider.ProviderDescriptor {
	return d.descriptor
}

func (d *Driver) Events() <-chan domain.EventEnvelope {
	return d.events
}

func (d *Driver) authPollInterval() time.Duration {
	d.mu.RLock()
	pi := d.pollInterval
	d.mu.RUnlock()
	if pi > 0 {
		return pi
	}
	if _, ok := d.transport.(*InMemoryTransport); ok {
		return 100 * time.Millisecond
	}
	return 2 * time.Second
}

func (d *Driver) markOnline(ctx context.Context) {
	caps, capsErr := d.transport.GetCapabilities(ctx)
	d.mu.Lock()
	if !d.started || d.stopped {
		d.mu.Unlock()
		return
	}
	if capsErr == nil {
		cp := caps
		d.remoteCaps = &cp
	}
	d.status = domain.AccountStatusOnline
	d.statusMsg = "connected"
	shouldStartPump := d.pumpStop == nil
	var pumpCtx context.Context
	if shouldStartPump {
		var cancel context.Context
		var stop context.CancelFunc
		cancel, stop = context.WithCancel(context.Background())
		pumpCtx = cancel
		d.pumpStop = stop
		d.pumpWG.Add(1)
	}
	d.mu.Unlock()
	if shouldStartPump {
		go d.runEventPump(pumpCtx)
	}
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, err.Error(), domain.WithRetryable(false, 0))
		}
	}
	d.mu.Lock()
	if d.started && !d.stopped {
		d.mu.Unlock()
		return nil
	}
	d.started = true
	d.stopped = false
	d.status = domain.AccountStatusStarting
	d.mu.Unlock()

	lt, hasLT := d.transport.(lifecycleTransport)
	if hasLT {
		if err := lt.Start(ctx); err != nil {
			d.mu.Lock()
			if !d.stopped {
				d.status = domain.AccountStatusError
				d.statusMsg = err.Error()
			}
			d.mu.Unlock()
			return err
		}
	}

	caps, capsErr := d.transport.GetCapabilities(ctx)
	acc, err := d.transport.GetAccount(ctx)
	if err != nil {
		d.mu.Lock()
		if d.stopped || !d.started {
			d.mu.Unlock()
			if hasLT {
				_ = lt.Close()
			}
			return nil
		}
		if capsErr == nil {
			cp := caps
			d.remoteCaps = &cp
		}
		if errors.Is(err, domain.ErrAuthRequired) {
			d.status = domain.AccountStatusAuthRequired
			d.statusMsg = "authentication required"
			pumpCtx, cancel := context.WithCancel(context.Background())
			d.pumpStop = cancel
			d.pumpWG.Add(1)
			d.mu.Unlock()
			go d.runEventPump(pumpCtx)
			return nil
		}
		d.status = domain.AccountStatusError
		d.statusMsg = err.Error()
		d.mu.Unlock()
		return err
	}

	d.mu.Lock()
	if d.stopped || !d.started {
		d.mu.Unlock()
		if hasLT {
			_ = lt.Close()
		}
		return nil
	}
	if capsErr == nil {
		cp := caps
		d.remoteCaps = &cp
	}
	if acc.LoggedIn || strings.EqualFold(acc.Status, "online") {
		d.status = domain.AccountStatusOnline
		d.statusMsg = "connected"
	} else {
		d.status = domain.AccountStatusAuthRequired
		d.statusMsg = acc.StatusError
		if d.statusMsg == "" {
			d.statusMsg = "login required"
		}
	}
	pumpCtx, cancel := context.WithCancel(context.Background())
	d.pumpStop = cancel
	d.pumpWG.Add(1)
	d.mu.Unlock()

	go d.runEventPump(pumpCtx)
	return nil
}

func (d *Driver) Stop(ctx context.Context) error {
	d.mu.Lock()
	if d.stopped || !d.started {
		d.stopped = true
		d.status = domain.AccountStatusStopped
		d.mu.Unlock()
		if lt, ok := d.transport.(lifecycleTransport); ok {
			_ = lt.Close()
		}
		return nil
	}
	d.stopped = true
	cancel := d.pumpStop
	d.pumpStop = nil
	d.status = domain.AccountStatusStopped
	d.statusMsg = "stopped"
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		d.pumpWG.Wait()
		close(done)
	}()

	var waitErr error
	select {
	case <-done:
	case <-ctx.Done():
		waitErr = mapAgentWeChatError(ctx.Err())
	}
	if lt, ok := d.transport.(lifecycleTransport); ok {
		if closeErr := lt.Close(); closeErr != nil && waitErr == nil {
			waitErr = closeErr
		}
	}
	return waitErr
}

func (d *Driver) Health(_ context.Context) provider.HealthReport {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return provider.HealthReport{
		Status:    d.status,
		Message:   d.statusMsg,
		CheckedAt: d.now().UTC(),
	}
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	rep := capability.NewReport(d.descriptor.StaticCaps.Slice()...)

	d.mu.RLock()
	status := d.status
	remote := d.remoteCaps
	d.mu.RUnlock()

	if status == domain.AccountStatusStopped {
		reason := i18n.Text{Key: "wechat.cap.stopped", Literal: "WeChat driver is stopped"}
		for _, c := range rep.ActiveCaps.Slice() {
			rep.Disable(c, reason)
		}
		return rep
	}
	if status == domain.AccountStatusAuthRequired {
		reason := i18n.Text{Key: "wechat.cap.auth_required", Literal: "WeChat account login required"}
		for _, c := range rep.ActiveCaps.Slice() {
			if c != capability.RuntimeNativeProtocol && c != capability.AuthQR {
				rep.Disable(c, reason)
			}
		}
	}
	if remote != nil {
		for rawCap, enabled := range remote.Capabilities {
			if !enabled {
				msg := remote.Disabled[rawCap]
				if msg == "" {
					msg = "disabled by agent-wechat daemon"
				}
				rep.Disable(capability.Cap(rawCap), i18n.Text{Key: "wechat.cap.remote_disabled", Literal: msg})
			}
		}
	}
	return rep
}

func (d *Driver) runEventPump(ctx context.Context) {
	defer d.pumpWG.Done()

	backoff := 100 * time.Millisecond
	newest := true
	for {
		if ctx.Err() != nil {
			return
		}
		d.mu.RLock()
		cursor := d.lastCursor
		d.mu.RUnlock()

		ch, err := d.transport.OpenEventStream(ctx, cursor, newest && cursor == "")
		if err != nil {
			if errors.Is(err, domain.ErrCursorExpired) {
				d.mu.Lock()
				d.lastCursor = ""
				d.mu.Unlock()
				newest = true
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
				if backoff < 5*time.Second {
					backoff *= 2
				}
				continue
			}
		}
		backoff = 100 * time.Millisecond
		newest = false

		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					goto reconnect
				}
				d.handleStreamEvent(ev)
			}
		}
	reconnect:
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

func (d *Driver) handleStreamEvent(ev StreamEvent) {
	if ev.Cursor != "" {
		d.mu.Lock()
		d.lastCursor = ev.Cursor
		d.mu.Unlock()
	}
	if ev.Kind == "session_error" {
		msg := "session expired or rejected; re-authentication required"
		if len(ev.Data) > 0 {
			var payload map[string]any
			if json.Unmarshal(ev.Data, &payload) == nil {
				if errText, _ := payload["error"].(string); strings.TrimSpace(errText) != "" {
					msg = errText
				}
			}
		}
		var emitStatus bool
		d.mu.Lock()
		if d.started && !d.stopped {
			d.status = domain.AccountStatusAuthRequired
			d.statusMsg = msg
			emitStatus = true
		}
		d.mu.Unlock()
		if emitStatus {
			statusEnv := domain.EventEnvelope{
				Topic:     "event.account.status",
				AccountID: d.cfg.AccountID,
				Platform:  Platform,
				Timestamp: parseRFC3339Or(ev.Timestamp, d.now().UTC()),
				Account: &domain.Account{
					AccountID:     d.cfg.AccountID,
					ProviderID:    ProviderType,
					Platform:      Platform,
					Status:        domain.AccountStatusAuthRequired,
					StatusMessage: msg,
				},
			}
			select {
			case d.events <- statusEnv:
			default:
			}
		}
	}

	env := d.translateStreamEvent(ev)
	if env.Topic == "" {
		return
	}
	select {
	case d.events <- env:
	default:
		if d.host.Logger != nil {
			d.host.Logger.Warn("wechat.personal dropped inbound event due to full buffer", "topic", env.Topic, "event_id", env.EventID)
		}
	}
}

func (d *Driver) translateStreamEvent(ev StreamEvent) domain.EventEnvelope {
	ts := parseRFC3339Or(ev.Timestamp, d.now().UTC())
	env := domain.EventEnvelope{
		EventID:     ev.ID,
		AccountID:   d.cfg.AccountID,
		Platform:    Platform,
		TargetID:    ev.ThreadID,
		Timestamp:   ts,
		PayloadJSON: string(ev.Data),
	}
	if env.EventID == "" {
		env.EventID = ev.Cursor
	}
	switch ev.Kind {
	case "message.committed", "message.updated":
		env.Topic = "event.inbound.message"
		var nm NativeMessage
		if len(ev.Data) > 0 && json.Unmarshal(ev.Data, &nm) == nil && nm.ID != "" {
			msg := d.toDomainMessage(nm)
			env.Message = &msg
			if env.TargetID == "" {
				env.TargetID = msg.TargetID
			}
		}
	case "thread.updated":
		env.Topic = "event.conversation.updated"
	case "thread.read-state":
		env.Topic = "event.conversation.read_state"
	case "operation.updated":
		env.Topic = "event.account.operation"
	case "send.updated":
		env.Topic = "event.messaging.send_updated"
	case "sticker-collections.changed":
		env.Topic = "event.wechat.stickers_changed"
	default:
		if ev.Kind == "" {
			return domain.EventEnvelope{}
		}
		env.Topic = "event.wechat." + ev.Kind
	}
	return env
}

func (d *Driver) requireOnline() error {
	d.mu.RLock()
	st := d.status
	d.mu.RUnlock()
	if st == domain.AccountStatusAuthRequired {
		return domain.WrapError(domain.ErrAuthRequired, "WeChat account requires authentication")
	}
	if st != domain.AccountStatusOnline {
		return domain.WrapError(domain.ErrAccountNotReady, "WeChat driver status is "+string(st))
	}
	return nil
}

func (d *Driver) maxMediaReadLimit() int64 {
	if nt, ok := d.transport.(*NativeTransport); ok {
		return int64(nt.maxFileSendLimit())
	}
	return defaultNativeMaxFileBytes
}

func (d *Driver) resolveMediaBytes(ctx context.Context, ref domain.MediaRef) ([]byte, string, string, error) {
	if err := ref.Validate(); err != nil {
		return nil, "", "", err
	}
	filename := ref.Filename
	mimeType := ref.MimeType
	switch ref.State() {
	case domain.MediaRefStateInline:
		return ref.InlineBytes, filename, mimeType, nil
	case domain.MediaRefStateBlob:
		if d.host.ResolveBlob == nil {
			return nil, "", "", domain.WrapError(domain.ErrUnsupportedCapability, "host ResolveBlob callback not configured")
		}
		data, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
		if err != nil {
			return nil, "", "", domain.NormalizeError(err)
		}
		if filename == "" {
			filename = meta.Filename
		}
		if mimeType == "" {
			mimeType = meta.MimeType
		}
		return data, filename, mimeType, nil
	case domain.MediaRefStateRemoteURL:
		rc, mt, fn, _, err := d.transport.DownloadMedia(ctx, extractWeChatMediaID(ref))
		if err != nil {
			return nil, "", "", err
		}
		defer rc.Close()
		limit := d.maxMediaReadLimit()
		data, err := io.ReadAll(io.LimitReader(rc, limit+1))
		if err != nil {
			return nil, "", "", domain.WrapError(domain.ErrUpstreamTemporary, err.Error(), domain.WithRetryable(true, 0))
		}
		if int64(len(data)) > limit {
			return nil, "", "", domain.WrapError(domain.ErrPayloadTooLarge, "remote media exceeds max_file_bytes limit")
		}
		if filename == "" {
			filename = fn
		}
		if mimeType == "" {
			mimeType = mt
		}
		return data, filename, mimeType, nil
	default:
		return nil, "", "", domain.WrapError(domain.ErrInvalidArgument, "media reference is empty")
	}
}

func (d *Driver) mediaRefForID(id, rawURL, mimeType, filename string, sizeBytes int64) domain.MediaRef {
	remoteURL := strings.TrimSpace(rawURL)
	if !strings.HasPrefix(remoteURL, "http://") && !strings.HasPrefix(remoteURL, "https://") {
		if ht, ok := d.transport.(*HTTPTransport); ok && id != "" {
			remoteURL = ht.accountPath("/media/" + url.PathEscape(id) + "/content")
		} else if _, ok := d.transport.(*NativeTransport); ok && id != "" {
			remoteURL = "https://wechat-native.local/v1/media/" + url.PathEscape(id)
		} else {
			remoteURL = "https://agent-wechat.local/v1/media/" + url.PathEscape(id)
		}
	}
	var extras domain.Extras
	if id != "" {
		extras = domain.Extras{"wechat.media_id": id}
	}
	return domain.MediaRef{
		RemoteURL: remoteURL,
		MimeType:  mimeType,
		Filename:  filename,
		SizeBytes: sizeBytes,
		Extras:    extras,
	}
}

func parseRFC3339Or(raw string, fallback time.Time) time.Time {
	if raw == "" {
		return fallback
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	return fallback
}

func toDomainMessageKind(raw string) domain.MessageKind {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "text":
		return domain.MessageKindText
	case "image", "photo":
		return domain.MessageKindImage
	case "video":
		return domain.MessageKindVideo
	case "audio", "voice":
		return domain.MessageKindAudio
	case "file", "attachment":
		return domain.MessageKindFile
	case "location":
		return domain.MessageKindLocation
	case "link", "url", "article", "share":
		return domain.MessageKindLink
	case "sticker", "emoji":
		return domain.MessageKindSticker
	case "contact", "card", "contact_card":
		return domain.MessageKindContact
	case "system":
		return domain.MessageKindSystem
	case "recalled", "revoked":
		return domain.MessageKindRecalled
	case "pat", "tickle":
		return domain.MessageKindPat
	case "group_note", "solitaire":
		return domain.MessageKindGroupNote
	case "mini_program", "miniprogram":
		return domain.MessageKindMiniProgram
	case "chat_history", "forward_bundle":
		return domain.MessageKindChatHistory
	case "payment", "transfer", "red_packet":
		return domain.MessageKindPayment
	default:
		return domain.MessageKindCustom
	}
}

func toWireMessageKind(k domain.MessageKind) string {
	if k == domain.MessageKindUnspecified {
		return "text"
	}
	return string(k)
}

func toDomainTargetKind(raw string) domain.TargetKind {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "room", "group", "chatroom":
		return domain.TargetKindRoom
	case "channel", "official_account":
		return domain.TargetKindChannel
	case "thread":
		return domain.TargetKindThread
	case "broadcast":
		return domain.TargetKindBroadcast
	default:
		return domain.TargetKindUser
	}
}

func wechatTypeToMessageKind(msgType int, appSubtype *int) domain.MessageKind {
	switch msgType {
	case 1:
		return domain.MessageKindText
	case 3:
		return domain.MessageKindImage
	case 34:
		return domain.MessageKindAudio
	case 42:
		return domain.MessageKindContact
	case 43:
		return domain.MessageKindVideo
	case 47:
		return domain.MessageKindSticker
	case 48:
		return domain.MessageKindLocation
	case 10000:
		return domain.MessageKindSystem
	case 49:
		if appSubtype != nil {
			switch *appSubtype {
			case 5:
				return domain.MessageKindLink
			case 6:
				return domain.MessageKindFile
			case 8:
				return domain.MessageKindSticker
			case 19:
				return domain.MessageKindChatHistory
			case 33, 36:
				return domain.MessageKindMiniProgram
			case 53:
				return domain.MessageKindGroupNote
			case 57:
				return domain.MessageKindText
			case 2000, 2001:
				return domain.MessageKindPayment
			}
		}
		return domain.MessageKindLink
	default:
		return domain.MessageKindCustom
	}
}

func (d *Driver) toDomainMessage(nm NativeMessage) domain.Message {
	kind := domain.MessageKindCustom
	if nm.Kind != "" {
		kind = toDomainMessageKind(nm.Kind)
	} else if nm.Type != 0 {
		kind = wechatTypeToMessageKind(nm.Type, nm.AppMessageType)
	}
	text := nm.Text
	if text == "" && nm.Body != nil {
		text = *nm.Body
	}
	replyTo := nm.ReplyToMessageID
	if replyTo == "" && nm.Quote != nil {
		replyTo = firstNonEmpty(nm.Quote.MessageID, nm.Quote.ServerID)
	}
	var mentionIDs []string
	if len(nm.Mentions) > 0 {
		if json.Unmarshal(nm.Mentions, &mentionIDs) != nil {
			var obj struct {
				UserIDs []string `json:"userIds"`
			}
			if json.Unmarshal(nm.Mentions, &obj) == nil {
				mentionIDs = obj.UserIDs
			}
		}
	}
	isOutgoing := nm.IsOutgoing
	if !isOutgoing && nm.Direction != nil && strings.EqualFold(*nm.Direction, "outgoing") {
		isOutgoing = true
	}
	isRecalled := nm.Recalled || nm.Recall != nil
	if isRecalled && kind != domain.MessageKindRecalled {
		kind = domain.MessageKindRecalled
	}
	tsRaw := nm.Timestamp
	if tsRaw == "" && nm.CreatedAt != nil {
		tsRaw = *nm.CreatedAt
	}
	threadKind := nm.ThreadKind
	if threadKind == "" && strings.HasSuffix(nm.ThreadID, "@chatroom") {
		threadKind = "room"
	}
	msg := domain.Message{
		MessageID:        nm.ID,
		AccountID:        d.cfg.AccountID,
		Platform:         Platform,
		TargetID:         nm.ThreadID,
		TargetKind:       toDomainTargetKind(threadKind),
		SenderID:         nm.SenderID,
		SenderName:       nm.SenderName,
		Kind:             kind,
		Text:             text,
		ReplyToMessageID: replyTo,
		MentionIDs:       mentionIDs,
		IsOutgoing:       isOutgoing,
		IsRecalled:       isRecalled,
		Timestamp:        parseRFC3339Or(tsRaw, d.now().UTC()),
	}
	if nm.MediaURL != "" || nm.MediaID != "" {
		msg.Media = []domain.MediaRef{d.mediaRefForID(nm.MediaID, nm.MediaURL, nm.MimeType, nm.Filename, nm.SizeBytes)}
	}
	if len(nm.Extras) > 0 {
		extras := domain.Extras{}
		for k, v := range nm.Extras {
			if strings.Contains(k, ".") {
				extras[k] = v
			}
		}
		if len(extras) > 0 {
			msg.Extras = extras
		}
	}
	return msg
}

func (d *Driver) toDomainTarget(th NativeThread) domain.Target {
	extras := domain.Extras{}
	if th.Folded {
		extras["wechat.folded"] = true
	}
	if th.MarkedUnread {
		extras["wechat.marked_unread"] = true
	}
	if th.ReadStateVersion != "" {
		extras["wechat.read_state_version"] = th.ReadStateVersion
	}
	return domain.Target{
		TargetID:       firstNonEmpty(th.ID, th.PeerID),
		AccountID:      d.cfg.AccountID,
		Platform:       Platform,
		Kind:           toDomainTargetKind(th.Kind),
		Name:           th.DisplayName,
		Alias:          th.Remark,
		AvatarURL:      th.AvatarURL,
		MemberCount:    th.MemberCount,
		Muted:          th.Muted,
		Pinned:         th.Pinned,
		UnreadCount:    th.UnreadCount,
		LastActivityAt: parseRFC3339Or(th.LastActivityAt, time.Time{}),
		Extras:         extras,
	}
}

func (d *Driver) toDomainContact(c NativeContact) domain.Contact {
	extras := domain.Extras{}
	if c.Starred {
		extras["wechat.starred"] = true
	}
	chatsOnly := c.ChatsOnly
	hideMyFeed := c.HideMyFeed
	hideTheirFeed := c.HideTheirFeed
	if c.Privacy != nil {
		chatsOnly = chatsOnly || c.Privacy.ChatsOnly
		hideMyFeed = hideMyFeed || c.Privacy.HideMyPosts
		hideTheirFeed = hideTheirFeed || c.Privacy.HideTheirPosts
	}
	if chatsOnly {
		extras["wechat.chats_only"] = true
	}
	if hideMyFeed {
		extras["wechat.hide_my_feed"] = true
	}
	if hideTheirFeed {
		extras["wechat.hide_their_feed"] = true
	}
	if c.Description != "" {
		extras["wechat.description"] = c.Description
	}
	if ver := firstNonEmpty(c.PrivacyVersion, c.Version); ver != "" {
		extras["wechat.version"] = ver
	}
	isFriend := c.IsFriend || strings.EqualFold(c.Relation, "friend")
	return domain.Contact{
		ContactID: firstNonEmpty(c.ID, c.Username),
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		Name:      firstNonEmpty(c.Nickname, c.DisplayName),
		Alias:     c.Remark,
		Handle:    c.Alias,
		AvatarURL: c.AvatarURL,
		Bio:       c.Signature,
		IsFriend:  isFriend,
		IsBlocked: c.Blocked,
		Tags:      []string(c.Labels),
		UpdatedAt: parseRFC3339Or(c.UpdatedAt, time.Time{}),
		Extras:    extras,
	}
}

func (d *Driver) toDomainRoom(g NativeGroup) domain.Room {
	extras := domain.Extras{}
	if g.JoinApproval {
		extras["wechat.join_approval"] = true
	}
	if g.MyDisplayName != "" {
		extras["wechat.my_display_name"] = g.MyDisplayName
	}
	if g.Remark != "" {
		extras["wechat.remark"] = g.Remark
	}
	if g.SavedToContacts {
		extras["wechat.saved_to_contacts"] = true
	}
	if len(g.AdminIDs) > 0 {
		extras["wechat.admin_ids"] = append([]string(nil), g.AdminIDs...)
	}
	if g.AnnouncementEditor != "" {
		extras["wechat.announcement_editor"] = g.AnnouncementEditor
	}
	if g.AnnouncementPublishedAt != "" {
		extras["wechat.announcement_published_at"] = g.AnnouncementPublishedAt
	}
	return domain.Room{
		RoomID:       firstNonEmpty(g.ID, g.RoomID),
		AccountID:    d.cfg.AccountID,
		Platform:     Platform,
		Topic:        firstNonEmpty(g.Name, g.Topic, g.DisplayName),
		Announcement: g.Announcement,
		AvatarURL:    g.AvatarURL,
		OwnerID:      g.OwnerID,
		MemberCount:  g.MemberCount,
		CreatedAt:    parseRFC3339Or(g.CreatedAt, time.Time{}),
		Extras:       extras,
	}
}

func (d *Driver) toDomainPublication(m Moment) domain.Publication {
	var media []domain.MediaRef
	for _, item := range m.Media {
		if item.URL != "" {
			media = append(media, domain.MediaRef{RemoteURL: item.URL, MimeType: item.MimeType})
		}
	}
	extras := domain.Extras{}
	if m.Pinned {
		extras["wechat.pinned"] = true
	}
	if m.AuthorID != "" {
		extras["wechat.author_id"] = m.AuthorID
	}
	if m.AuthorName != "" {
		extras["wechat.author_name"] = m.AuthorName
	}
	ts := parseRFC3339Or(m.CreatedAt, d.now().UTC())
	return domain.Publication{
		PublicationID: m.ID,
		AccountID:     d.cfg.AccountID,
		Platform:      Platform,
		Kind:          domain.ContentKindMoment,
		Status:        domain.PublishStatusPublished,
		RemoteID:      m.ID,
		RemoteURL:     m.URL,
		Title:         m.Title,
		Body:          m.Text,
		Media:         media,
		PublishedAt:   ts,
		CreatedAt:     ts,
		UpdatedAt:     ts,
		Extras:        extras,
	}
}
