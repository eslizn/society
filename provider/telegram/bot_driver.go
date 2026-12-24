package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

// BotDriver implements AccountDriver and 7 optional ports for telegram.bot.
type BotDriver struct {
	mu sync.RWMutex

	desc             provider.ProviderDescriptor
	cfg              provider.AccountConfig
	host             provider.HostServices
	httpClient       *http.Client
	now              func() time.Time
	botToken         string
	apiBaseURL       string
	webhookSecret    string
	pollInterval     time.Duration
	defaultChannelID string

	started      bool
	status       domain.AccountStatus
	statusMsg    string
	botUser      *tgUser
	events       chan domain.EventEnvelope
	eventsClosed bool

	pollCancel context.CancelFunc
	pollWG     sync.WaitGroup
	lastUpdate int64

	seq          uint64
	targets      map[string]domain.Target
	contacts     map[string]domain.Contact
	publications map[string]domain.Publication
}

// Compile-time checks for AccountDriver and implemented optional ports.
var (
	_ provider.AccountDriver      = (*BotDriver)(nil)
	_ provider.MessagingPort      = (*BotDriver)(nil)
	_ provider.DirectoryPort      = (*BotDriver)(nil)
	_ provider.RoomModerationPort = (*BotDriver)(nil)
	_ provider.PublishingPort     = (*BotDriver)(nil)
	_ provider.EngagementPort     = (*BotDriver)(nil)
	_ provider.MediaPort          = (*BotDriver)(nil)
	_ provider.WebhookInboundPort = (*BotDriver)(nil)
)

func newBotDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, host provider.HostServices, client *http.Client) *BotDriver {
	nowFn := host.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if cfg.AccountID == "" {
		cfg.AccountID = "telegram-bot"
	}
	if cfg.Platform == "" {
		cfg.Platform = Platform
	}

	baseURL := strings.TrimRight(configString(cfg.Config, "api_base_url"), "/")
	if baseURL == "" {
		baseURL = DefaultBotAPIBaseURL
	}
	pollMs := configInt64(cfg.Config, "poll_interval_ms")
	var pollInterval time.Duration
	if pollMs > 0 {
		pollInterval = time.Duration(pollMs) * time.Millisecond
	}

	return &BotDriver{
		desc:             desc,
		cfg:              cfg,
		host:             host,
		httpClient:       client,
		now:              nowFn,
		botToken:         configString(cfg.Config, "bot_token"),
		apiBaseURL:       baseURL,
		webhookSecret:    configString(cfg.Config, "webhook_secret"),
		pollInterval:     pollInterval,
		defaultChannelID: configString(cfg.Config, "default_channel_id"),
		status:           domain.AccountStatusStopped,
		statusMsg:        "stopped",
		events:           make(chan domain.EventEnvelope, 128),
		targets:          make(map[string]domain.Target),
		contacts:         make(map[string]domain.Contact),
		publications:     make(map[string]domain.Publication),
	}
}

// Descriptor returns static provider metadata.
func (d *BotDriver) Descriptor() provider.ProviderDescriptor {
	return d.desc
}

// Start verifies the Bot API token via getMe, brings the driver online, and
// starts optional getUpdates long-polling when configured without a webhook.
func (d *BotDriver) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, ctx.Err().Error(), domain.WithRetryable(true, 0))
	}

	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return nil
	}
	token := d.botToken
	d.mu.Unlock()

	if token == "" {
		return domain.WrapError(
			domain.ErrAuthRequired,
			"telegram.bot requires a non-empty bot_token",
			domain.WithRemediation("Set config.bot_token to a valid Telegram Bot API token from @BotFather."),
		)
	}

	var me tgUser
	if err := d.callJSON(ctx, "getMe", nil, &me); err != nil {
		return err
	}

	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return nil
	}
	if d.eventsClosed || d.events == nil {
		d.events = make(chan domain.EventEnvelope, 128)
		d.eventsClosed = false
	}
	d.botUser = &me
	d.started = true
	d.status = domain.AccountStatusOnline
	d.statusMsg = fmt.Sprintf("online as @%s", me.Username)
	shouldPoll := d.pollInterval > 0 && d.webhookSecret == ""
	if shouldPoll {
		pollCtx, cancel := context.WithCancel(context.Background())
		d.pollCancel = cancel
		d.pollWG.Add(1)
		go d.pollLoop(pollCtx)
	}
	d.mu.Unlock()
	return nil
}

// Stop halts optional long-polling and closes the event stream cleanly.
func (d *BotDriver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, ctx.Err().Error(), domain.WithRetryable(true, 0))
	}

	d.mu.Lock()
	if !d.started {
		d.status = domain.AccountStatusStopped
		d.statusMsg = "stopped"
		d.mu.Unlock()
		return nil
	}
	d.started = false
	d.status = domain.AccountStatusStopped
	d.statusMsg = "stopped"
	cancel := d.pollCancel
	d.pollCancel = nil
	d.mu.Unlock()

	if cancel != nil {
		cancel()
		d.pollWG.Wait()
	}

	d.mu.Lock()
	if !d.eventsClosed && d.events != nil {
		close(d.events)
		d.eventsClosed = true
	}
	d.mu.Unlock()
	return nil
}

// Health returns the live status of the Telegram Bot driver.
func (d *BotDriver) Health(ctx context.Context) provider.HealthReport {
	d.mu.RLock()
	defer d.mu.RUnlock()
	details := map[string]any{
		"account_id": d.cfg.AccountID,
		"provider":   d.desc.Type,
		"started":    d.started,
		"polling":    d.pollCancel != nil,
	}
	if d.botUser != nil {
		details["bot_id"] = d.botUser.ID
		details["bot_username"] = d.botUser.Username
	}
	return provider.HealthReport{
		Status:    d.status,
		Message:   d.statusMsg,
		CheckedAt: d.now(),
		Details:   details,
	}
}

// ResolveCapabilities reports static vs runtime-active capabilities.
func (d *BotDriver) ResolveCapabilities(ctx context.Context) capability.Report {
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
	default:
		reason := i18n.Text{
			Key:     "telegram.bot.capability.stopped",
			Literal: "Telegram bot account is not running",
		}
		for _, c := range static.Slice() {
			rep.Disable(c, reason)
		}
	}

	rep.Notes = append(rep.Notes, i18n.Text{
		Key:     "telegram.bot.note.limits",
		Literal: "Telegram Bot API does not expose chat history or direct user addition; use telegram.mtproto for user-account capabilities.",
	})
	return rep
}

// Events returns the inbound event stream channel.
func (d *BotDriver) Events() <-chan domain.EventEnvelope {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.events
}

func (d *BotDriver) requireOnline() error {
	d.mu.RLock()
	started := d.started
	status := d.status
	d.mu.RUnlock()
	if !started || status == domain.AccountStatusStopped || status == domain.AccountStatusError {
		return domain.WrapError(domain.ErrAccountNotReady, fmt.Sprintf("telegram.bot account %q is not running (status=%s)", d.cfg.AccountID, status))
	}
	if status == domain.AccountStatusAuthRequired || status == domain.AccountStatusLoggedOut {
		return domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("telegram.bot account %q requires authentication", d.cfg.AccountID))
	}
	return nil
}

func (d *BotDriver) nextEventIDLocked() string {
	d.seq++
	return fmt.Sprintf("tg-evt-%d", d.seq)
}

func (d *BotDriver) emitEvent(ev domain.EventEnvelope) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.eventsClosed || d.events == nil {
		return
	}
	if ev.EventID == "" {
		ev.EventID = d.nextEventIDLocked()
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

func (d *BotDriver) endpoint(method string) string {
	return fmt.Sprintf("%s/bot%s/%s", d.apiBaseURL, d.botToken, method)
}

func (d *BotDriver) callJSON(ctx context.Context, method string, payload any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal telegram %s request: %v", method, err))
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.endpoint(method), bodyReader)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build telegram %s request: %v", method, err))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := d.httpClient.Do(req)
	if err != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("telegram %s transport error: %v", method, err), domain.WithRetryable(true, 0))
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("read telegram %s response: %v", method, err), domain.WithRetryable(true, 0))
	}

	var env tgEnvelope
	if len(raw) > 0 {
		if jsonErr := json.Unmarshal(raw, &env); jsonErr != nil {
			if resp.StatusCode >= 400 {
				return mapTelegramError(resp.StatusCode, resp.Header, nil)
			}
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode telegram %s response: %v", method, jsonErr), domain.WithRetryable(true, 0))
		}
	}

	if resp.StatusCode >= 400 || !env.OK {
		return mapTelegramError(resp.StatusCode, resp.Header, &env)
	}
	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode telegram %s result: %v", method, err), domain.WithRetryable(true, 0))
		}
	}
	return nil
}

func (d *BotDriver) callMultipart(ctx context.Context, method string, fields map[string]string, fileField, filename string, fileData []byte, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("write multipart field %s: %v", k, err))
		}
	}
	if filename == "" {
		filename = "upload.bin"
	}
	fw, err := mw.CreateFormFile(fileField, filename)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("create multipart file %s: %v", fileField, err))
	}
	if _, err := fw.Write(fileData); err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("write multipart payload: %v", err))
	}
	if err := mw.Close(); err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("close multipart payload: %v", err))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.endpoint(method), &buf)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build telegram multipart %s request: %v", method, err))
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := d.httpClient.Do(req)
	if err != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("telegram %s multipart transport error: %v", method, err), domain.WithRetryable(true, 0))
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("read telegram %s multipart response: %v", method, err), domain.WithRetryable(true, 0))
	}
	var env tgEnvelope
	if len(raw) > 0 {
		if jsonErr := json.Unmarshal(raw, &env); jsonErr != nil {
			if resp.StatusCode >= 400 {
				return mapTelegramError(resp.StatusCode, resp.Header, nil)
			}
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode telegram %s multipart response: %v", method, jsonErr), domain.WithRetryable(true, 0))
		}
	}
	if resp.StatusCode >= 400 || !env.OK {
		return mapTelegramError(resp.StatusCode, resp.Header, &env)
	}
	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode telegram %s multipart result: %v", method, err), domain.WithRetryable(true, 0))
		}
	}
	return nil
}

func (d *BotDriver) pollLoop(ctx context.Context) {
	defer d.pollWG.Done()
	ticker := time.NewTicker(d.pollInterval)
	defer ticker.Stop()

	d.pollOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.pollOnce(ctx)
		}
	}
}

func (d *BotDriver) pollOnce(ctx context.Context) {
	d.mu.RLock()
	offset := d.lastUpdate + 1
	d.mu.RUnlock()

	payload := map[string]any{
		"offset":  offset,
		"timeout": 0,
	}
	var updates []tgUpdate
	if err := d.callJSON(ctx, "getUpdates", payload, &updates); err != nil {
		return
	}
	for _, upd := range updates {
		d.mu.Lock()
		if upd.UpdateID >= d.lastUpdate {
			d.lastUpdate = upd.UpdateID
		}
		d.mu.Unlock()
		d.processUpdate(upd)
	}
}

// Telegram Bot API wire models.
type tgUser struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Username  string `json:"username,omitempty"`
}

func (u tgUser) displayName() string {
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if name != "" {
		return name
	}
	if u.Username != "" {
		return "@" + u.Username
	}
	return strconv.FormatInt(u.ID, 10)
}

type tgChat struct {
	ID          int64  `json:"id"`
	Type        string `json:"type,omitempty"` // private, group, supergroup, channel
	Title       string `json:"title,omitempty"`
	Username    string `json:"username,omitempty"`
	FirstName   string `json:"first_name,omitempty"`
	LastName    string `json:"last_name,omitempty"`
	Description string `json:"description,omitempty"`
	Bio         string `json:"bio,omitempty"`
}

func (c tgChat) targetKind() domain.TargetKind {
	switch c.Type {
	case "private":
		return domain.TargetKindUser
	case "channel":
		return domain.TargetKindChannel
	case "group", "supergroup":
		return domain.TargetKindRoom
	default:
		return domain.TargetKindUser
	}
}

func (c tgChat) displayName() string {
	if c.Title != "" {
		return c.Title
	}
	name := strings.TrimSpace(c.FirstName + " " + c.LastName)
	if name != "" {
		return name
	}
	if c.Username != "" {
		return "@" + c.Username
	}
	return strconv.FormatInt(c.ID, 10)
}

type tgPhotoSize struct {
	FileID   string `json:"file_id"`
	Width    int32  `json:"width,omitempty"`
	Height   int32  `json:"height,omitempty"`
	FileSize int64  `json:"file_size,omitempty"`
}

type tgDocument struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	FileSize int64  `json:"file_size,omitempty"`
}

type tgVideo struct {
	FileID   string `json:"file_id"`
	Width    int32  `json:"width,omitempty"`
	Height   int32  `json:"height,omitempty"`
	Duration int64  `json:"duration,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	FileSize int64  `json:"file_size,omitempty"`
	FileName string `json:"file_name,omitempty"`
}

type tgAudio struct {
	FileID   string `json:"file_id"`
	Duration int64  `json:"duration,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	FileSize int64  `json:"file_size,omitempty"`
	FileName string `json:"file_name,omitempty"`
}

type tgMessage struct {
	MessageID      int64         `json:"message_id"`
	From           *tgUser       `json:"from,omitempty"`
	Chat           tgChat        `json:"chat"`
	Date           int64         `json:"date,omitempty"`
	EditDate       int64         `json:"edit_date,omitempty"`
	Text           string        `json:"text,omitempty"`
	Caption        string        `json:"caption,omitempty"`
	ReplyToMessage *tgMessage    `json:"reply_to_message,omitempty"`
	Photo          []tgPhotoSize `json:"photo,omitempty"`
	Video          *tgVideo      `json:"video,omitempty"`
	Audio          *tgAudio      `json:"audio,omitempty"`
	Document       *tgDocument   `json:"document,omitempty"`
}

type tgChatMember struct {
	Status      string `json:"status"`
	User        tgUser `json:"user"`
	CustomTitle string `json:"custom_title,omitempty"`
}

type tgFile struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id,omitempty"`
	FileSize     int64  `json:"file_size,omitempty"`
	FilePath     string `json:"file_path,omitempty"`
}

type tgReactionType struct {
	Type  string `json:"type"`
	Emoji string `json:"emoji,omitempty"`
}

type tgMessageReactionUpdated struct {
	Chat        tgChat           `json:"chat"`
	MessageID   int64            `json:"message_id"`
	User        *tgUser          `json:"user,omitempty"`
	Date        int64            `json:"date,omitempty"`
	OldReaction []tgReactionType `json:"old_reaction,omitempty"`
	NewReaction []tgReactionType `json:"new_reaction,omitempty"`
}

type tgUpdate struct {
	UpdateID        int64                     `json:"update_id"`
	Message         *tgMessage                `json:"message,omitempty"`
	EditedMessage   *tgMessage                `json:"edited_message,omitempty"`
	ChannelPost     *tgMessage                `json:"channel_post,omitempty"`
	MessageReaction *tgMessageReactionUpdated `json:"message_reaction,omitempty"`
}

func (d *BotDriver) trackChatAndUser(chat tgChat, user *tgUser) {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if chat.ID != 0 {
		id := strconv.FormatInt(chat.ID, 10)
		d.targets[id] = domain.Target{
			TargetID:       id,
			AccountID:      d.cfg.AccountID,
			Platform:       Platform,
			Kind:           chat.targetKind(),
			Name:           chat.displayName(),
			LastActivityAt: now,
		}
		if chat.Type == "private" {
			handle := ""
			if chat.Username != "" {
				handle = "@" + chat.Username
			}
			d.contacts[id] = domain.Contact{
				ContactID: id,
				AccountID: d.cfg.AccountID,
				Platform:  Platform,
				Name:      chat.displayName(),
				Handle:    handle,
				Bio:       chat.Bio,
				UpdatedAt: now,
			}
		}
	}
	if user != nil && user.ID != 0 {
		uid := strconv.FormatInt(user.ID, 10)
		handle := ""
		if user.Username != "" {
			handle = "@" + user.Username
		}
		d.contacts[uid] = domain.Contact{
			ContactID: uid,
			AccountID: d.cfg.AccountID,
			Platform:  Platform,
			Name:      user.displayName(),
			Handle:    handle,
			UpdatedAt: now,
		}
	}
}

func (d *BotDriver) normalizeMessage(m tgMessage, outgoing bool, edited bool) domain.Message {
	d.trackChatAndUser(m.Chat, m.From)

	kind := domain.MessageKindText
	text := m.Text
	if text == "" && m.Caption != "" {
		text = m.Caption
	}
	var media []domain.MediaRef
	switch {
	case len(m.Photo) > 0:
		kind = domain.MessageKindImage
		best := m.Photo[len(m.Photo)-1]
		media = append(media, domain.MediaRef{
			MimeType:  "image/jpeg",
			Width:     best.Width,
			Height:    best.Height,
			SizeBytes: best.FileSize,
			Extras:    domain.Extras{"telegram.file_id": best.FileID},
		})
	case m.Video != nil:
		kind = domain.MessageKindVideo
		media = append(media, domain.MediaRef{
			MimeType:   m.Video.MimeType,
			Filename:   m.Video.FileName,
			Width:      m.Video.Width,
			Height:     m.Video.Height,
			DurationMs: m.Video.Duration * 1000,
			SizeBytes:  m.Video.FileSize,
			Extras:     domain.Extras{"telegram.file_id": m.Video.FileID},
		})
	case m.Audio != nil:
		kind = domain.MessageKindAudio
		media = append(media, domain.MediaRef{
			MimeType:   m.Audio.MimeType,
			Filename:   m.Audio.FileName,
			DurationMs: m.Audio.Duration * 1000,
			SizeBytes:  m.Audio.FileSize,
			Extras:     domain.Extras{"telegram.file_id": m.Audio.FileID},
		})
	case m.Document != nil:
		kind = domain.MessageKindFile
		media = append(media, domain.MediaRef{
			MimeType:  m.Document.MimeType,
			Filename:  m.Document.FileName,
			SizeBytes: m.Document.FileSize,
			Extras:    domain.Extras{"telegram.file_id": m.Document.FileID},
		})
	}

	ts := d.now()
	if m.Date > 0 {
		ts = time.Unix(m.Date, 0).UTC()
	}
	var editedAt time.Time
	if m.EditDate > 0 {
		edited = true
		editedAt = time.Unix(m.EditDate, 0).UTC()
	}
	var senderID, senderName string
	if m.From != nil {
		senderID = strconv.FormatInt(m.From.ID, 10)
		senderName = m.From.displayName()
	}
	var replyID string
	if m.ReplyToMessage != nil && m.ReplyToMessage.MessageID != 0 {
		replyID = strconv.FormatInt(m.ReplyToMessage.MessageID, 10)
	}

	return domain.Message{
		MessageID:        strconv.FormatInt(m.MessageID, 10),
		AccountID:        d.cfg.AccountID,
		Platform:         Platform,
		TargetID:         strconv.FormatInt(m.Chat.ID, 10),
		TargetKind:       m.Chat.targetKind(),
		SenderID:         senderID,
		SenderName:       senderName,
		Kind:             kind,
		Text:             text,
		Media:            media,
		ReplyToMessageID: replyID,
		IsOutgoing:       outgoing,
		IsEdited:         edited,
		Timestamp:        ts,
		EditedAt:         editedAt,
	}
}

func (d *BotDriver) processUpdate(upd tgUpdate) {
	extras := domain.Extras{"telegram.update_id": upd.UpdateID}
	switch {
	case upd.Message != nil:
		msg := d.normalizeMessage(*upd.Message, false, false)
		msg.Extras = msg.Extras.Merge(extras)
		d.emitEvent(domain.EventEnvelope{
			Topic:     "event.inbound.message",
			TargetID:  msg.TargetID,
			Timestamp: msg.Timestamp,
			Message:   &msg,
			Extras:    extras,
		})
	case upd.EditedMessage != nil:
		msg := d.normalizeMessage(*upd.EditedMessage, false, true)
		msg.Extras = msg.Extras.Merge(extras)
		d.emitEvent(domain.EventEnvelope{
			Topic:     "event.inbound.message",
			TargetID:  msg.TargetID,
			Timestamp: msg.Timestamp,
			Message:   &msg,
			Extras:    extras,
		})
	case upd.ChannelPost != nil:
		msg := d.normalizeMessage(*upd.ChannelPost, false, false)
		msg.TargetKind = domain.TargetKindChannel
		msg.Extras = msg.Extras.Merge(extras)
		d.emitEvent(domain.EventEnvelope{
			Topic:     "event.inbound.message",
			TargetID:  msg.TargetID,
			Timestamp: msg.Timestamp,
			Message:   &msg,
			Extras:    extras,
		})
	case upd.MessageReaction != nil:
		d.trackChatAndUser(upd.MessageReaction.Chat, upd.MessageReaction.User)
		payload, _ := json.Marshal(upd.MessageReaction)
		ts := d.now()
		if upd.MessageReaction.Date > 0 {
			ts = time.Unix(upd.MessageReaction.Date, 0).UTC()
		}
		d.emitEvent(domain.EventEnvelope{
			Topic:       "event.engagement",
			TargetID:    strconv.FormatInt(upd.MessageReaction.Chat.ID, 10),
			Timestamp:   ts,
			PayloadJSON: string(payload),
			Extras:      extras,
		})
	}
}
