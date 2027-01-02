package telegrambot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/provider/internal/telegramcommon"
)

const (
	avatarCacheHitTTL     = 10 * time.Minute
	avatarCacheMissTTL    = 2 * time.Minute
	avatarCacheMaxEntries = 2048
)

type cachedAvatarFile struct {
	fileID    string
	expiresAt time.Time
}

// Driver implements AccountDriver and 7 domain ports for telegram.bot.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedEntityPort
	providerkit.UnimplementedRoomPort
	providerkit.UnimplementedMessagingPort
	providerkit.UnimplementedContentPort
	providerkit.UnimplementedInteractionPort

	mu               sync.RWMutex
	httpClient       *http.Client
	customHTTP       bool
	botToken         string
	apiBaseURL       string
	webhookSecret    string
	pollInterval     time.Duration
	defaultChannelID string
	botUser          *tgUser

	pollCancel context.CancelFunc
	pollWG     sync.WaitGroup
	lastUpdate int64

	seq          uint64
	entities     map[string]domain.Entity
	publications map[string]domain.Publication
	avatarCache  map[string]cachedAvatarFile
}

var (
	_ provider.AccountDriver      = (*Driver)(nil)
	_ provider.EntityPort         = (*Driver)(nil)
	_ provider.RoomPort           = (*Driver)(nil)
	_ provider.MessagingPort      = (*Driver)(nil)
	_ provider.ContentPort        = (*Driver)(nil)
	_ provider.InteractionPort    = (*Driver)(nil)
	_ provider.MediaPort          = (*Driver)(nil)
	_ provider.WebhookInboundPort = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, host provider.HostServices, client *http.Client, customHTTP bool) *Driver {
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
		customHTTP = false
	}
	if cfg.AccountID == "" {
		cfg.AccountID = "telegram-bot"
	}
	if cfg.Platform == "" {
		cfg.Platform = Platform
	}
	baseURL := strings.TrimRight(telegramcommon.ConfigString(cfg.Config, "api_base_url"), "/")
	if baseURL == "" {
		baseURL = DefaultBotAPIBaseURL
	}
	var pollInterval time.Duration
	if pollMs := telegramcommon.ConfigInt64(cfg.Config, "poll_interval_ms"); pollMs > 0 {
		pollInterval = time.Duration(pollMs) * time.Millisecond
	}
	return &Driver{
		DriverBase:       providerkit.NewDriverBase(cfg, host, desc, 128),
		httpClient:       client,
		customHTTP:       customHTTP,
		botToken:         telegramcommon.ConfigString(cfg.Config, "bot_token"),
		apiBaseURL:       baseURL,
		webhookSecret:    telegramcommon.ConfigString(cfg.Config, "webhook_secret"),
		pollInterval:     pollInterval,
		defaultChannelID: telegramcommon.ConfigString(cfg.Config, "default_channel_id"),
		entities:         make(map[string]domain.Entity),
		publications:     make(map[string]domain.Publication),
		avatarCache:      make(map[string]cachedAvatarFile),
	}
}

func (d *Driver) safeMediaClient() *http.Client {
	if d.customHTTP {
		return d.httpClient
	}
	return nil
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return providerkit.MapTransportError(ctx.Err())
	}
	gen, started := d.MarkStarted(domain.AccountStatusStarting, domain.SessionTierAuthenticated, "starting")
	if !started {
		return nil
	}
	if d.botToken == "" {
		d.MarkStopped("telegram.bot requires bot_token")
		return domain.WrapError(
			domain.ErrAuthRequired,
			"telegram.bot requires a non-empty bot_token",
			domain.WithRemediation("Set config.bot_token to a valid Telegram Bot API token from @BotFather."),
		)
	}

	var me tgUser
	if err := d.callJSON(ctx, "getMe", nil, &me); err != nil {
		d.MarkStopped(err.Error())
		return err
	}
	if !d.IsActiveGen(gen) {
		return domain.WrapError(domain.ErrAccountNotReady, "telegram.bot driver stopped during start")
	}

	d.mu.Lock()
	d.botUser = &me
	shouldPoll := d.pollInterval > 0 && d.webhookSecret == "" && d.pollCancel == nil
	if shouldPoll {
		pollCtx, cancel := context.WithCancel(context.Background())
		d.pollCancel = cancel
		d.pollWG.Add(1)
		go d.pollLoop(pollCtx)
	}
	d.mu.Unlock()
	d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, fmt.Sprintf("online as @%s", me.Username))
	return nil
}

func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return providerkit.MapTransportError(ctx.Err())
	}
	d.MarkStopped("stopped")
	d.mu.Lock()
	cancel := d.pollCancel
	d.pollCancel = nil
	d.mu.Unlock()
	if cancel != nil {
		cancel()
		d.pollWG.Wait()
	}
	return nil
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	rep := d.BaseCapabilities()
	rep.Notes = append(rep.Notes, i18n.Text{
		Key:     "telegram.bot.note.limits",
		Literal: "Telegram Bot API does not expose chat history or direct user addition; use telegram.mtproto for user-account capabilities.",
	})
	return rep
}

func (d *Driver) requireOnline() error {
	return d.RequireAuthenticated()
}

func (d *Driver) nextEventID() string {
	d.mu.Lock()
	d.seq++
	id := fmt.Sprintf("tg-evt-%d", d.seq)
	d.mu.Unlock()
	return id
}

func (d *Driver) endpoint(method string) string {
	return fmt.Sprintf("%s/bot%s/%s", d.apiBaseURL, d.botToken, method)
}

func (d *Driver) callJSON(ctx context.Context, method string, payload any, out any) error {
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
	return d.doEnvelopeRequest(req, method, out)
}

func (d *Driver) callMultipart(ctx context.Context, method string, fields map[string]string, fileField, filename string, fileData []byte, out any) error {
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
	return d.doEnvelopeRequest(req, method, out)
}

func (d *Driver) doEnvelopeRequest(req *http.Request, method string, out any) error {
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return providerkit.MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := providerkit.ReadBounded(resp.Body, 16<<20)
	if err != nil {
		return err
	}
	var env telegramcommon.Envelope
	if len(raw) > 0 {
		if jsonErr := json.Unmarshal(raw, &env); jsonErr != nil {
			if resp.StatusCode >= 400 {
				return telegramcommon.MapError(resp.StatusCode, resp.Header, nil)
			}
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode telegram %s response: %v", method, jsonErr), domain.WithRetryable(true, 0))
		}
	}
	if resp.StatusCode >= 400 || !env.OK {
		return telegramcommon.MapError(resp.StatusCode, resp.Header, &env)
	}
	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode telegram %s result: %v", method, err), domain.WithRetryable(true, 0))
		}
	}
	return nil
}

func (d *Driver) pollLoop(ctx context.Context) {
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

func (d *Driver) pollOnce(ctx context.Context) {
	d.mu.RLock()
	offset := d.lastUpdate + 1
	d.mu.RUnlock()

	var updates []tgUpdate
	if err := d.callJSON(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 0}, &updates); err != nil {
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

type tgUser struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Username  string `json:"username,omitempty"`
}

func (u tgUser) displayName() string {
	if name := strings.TrimSpace(u.FirstName + " " + u.LastName); name != "" {
		return name
	}
	if u.Username != "" {
		return "@" + u.Username
	}
	return strconv.FormatInt(u.ID, 10)
}

type tgChatPhoto struct {
	SmallFileID       string `json:"small_file_id,omitempty"`
	SmallFileUniqueID string `json:"small_file_unique_id,omitempty"`
	BigFileID         string `json:"big_file_id,omitempty"`
	BigFileUniqueID   string `json:"big_file_unique_id,omitempty"`
}

type tgUserProfilePhotos struct {
	TotalCount int32           `json:"total_count"`
	Photos     [][]tgPhotoSize `json:"photos,omitempty"`
}

type tgChat struct {
	ID          int64        `json:"id"`
	Type        string       `json:"type,omitempty"`
	Title       string       `json:"title,omitempty"`
	Username    string       `json:"username,omitempty"`
	FirstName   string       `json:"first_name,omitempty"`
	LastName    string       `json:"last_name,omitempty"`
	Description string       `json:"description,omitempty"`
	Bio         string       `json:"bio,omitempty"`
	Photo       *tgChatPhoto `json:"photo,omitempty"`
}

func (c tgChat) subjectKind() domain.SubjectKind {
	switch c.Type {
	case "private":
		return domain.SubjectConversation
	case "channel":
		return domain.SubjectChannel
	case "group", "supergroup":
		return domain.SubjectRoom
	default:
		return domain.SubjectConversation
	}
}

func (c tgChat) displayName() string {
	if c.Title != "" {
		return c.Title
	}
	if name := strings.TrimSpace(c.FirstName + " " + c.LastName); name != "" {
		return name
	}
	if c.Username != "" {
		return "@" + c.Username
	}
	return strconv.FormatInt(c.ID, 10)
}

func chatPhotoFileID(photo *tgChatPhoto) string {
	if photo == nil {
		return ""
	}
	if fid := strings.TrimSpace(photo.SmallFileID); fid != "" {
		return fid
	}
	return strings.TrimSpace(photo.BigFileID)
}

func pickProfilePhotoFileID(p tgUserProfilePhotos) string {
	if len(p.Photos) == 0 || len(p.Photos[0]) == 0 {
		return ""
	}
	for _, sz := range p.Photos[0] {
		if fid := strings.TrimSpace(sz.FileID); fid != "" {
			return fid
		}
	}
	return ""
}

func telegramAvatarURL(targetID, fileID string) string {
	if strings.TrimSpace(targetID) == "" || strings.TrimSpace(fileID) == "" {
		return ""
	}
	return "telegram://avatar/" + strings.TrimSpace(targetID)
}

func isPermanentNoAvatar(err error) bool {
	return errors.Is(err, domain.ErrNotFound) ||
		errors.Is(err, domain.ErrPermissionDenied) ||
		errors.Is(err, domain.ErrInvalidArgument)
}

func (d *Driver) avatarCacheGet(target string) (string, bool) {
	now := d.Now()
	d.mu.RLock()
	entry, ok := d.avatarCache[target]
	d.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return "", false
	}
	return entry.fileID, true
}

func (d *Driver) avatarCacheSet(target, fileID string) {
	target = strings.TrimSpace(target)
	if target == "" {
		return
	}
	fileID = strings.TrimSpace(fileID)
	ttl := avatarCacheMissTTL
	if fileID != "" {
		ttl = avatarCacheHitTTL
	}
	now := d.Now()
	d.mu.Lock()
	if d.avatarCache == nil {
		d.avatarCache = make(map[string]cachedAvatarFile)
	}
	if len(d.avatarCache) >= avatarCacheMaxEntries {
		for k, v := range d.avatarCache {
			if !now.Before(v.expiresAt) {
				delete(d.avatarCache, k)
			}
		}
		if len(d.avatarCache) >= avatarCacheMaxEntries {
			clear(d.avatarCache)
		}
	}
	d.avatarCache[target] = cachedAvatarFile{
		fileID:    fileID,
		expiresAt: now.Add(ttl),
	}
	d.mu.Unlock()
}

func (d *Driver) ensureBotUser(ctx context.Context) (tgUser, error) {
	d.mu.RLock()
	if d.botUser != nil {
		me := *d.botUser
		d.mu.RUnlock()
		return me, nil
	}
	d.mu.RUnlock()
	var me tgUser
	if err := d.callJSON(ctx, "getMe", nil, &me); err != nil {
		return tgUser{}, err
	}
	d.mu.Lock()
	d.botUser = &me
	d.mu.Unlock()
	return me, nil
}

func (d *Driver) resolveAvatarFileID(ctx context.Context, target string, allowCache bool) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" || strings.EqualFold(target, "self") {
		me, err := d.ensureBotUser(ctx)
		if err != nil {
			return "", err
		}
		target = strconv.FormatInt(me.ID, 10)
	}
	if allowCache {
		if fid, ok := d.avatarCacheGet(target); ok {
			return fid, nil
		}
	}
	d.mu.RLock()
	var botID int64
	if d.botUser != nil {
		botID = d.botUser.ID
	}
	d.mu.RUnlock()

	if uid, err := strconv.ParseInt(target, 10, 64); err == nil && uid > 0 {
		var photos tgUserProfilePhotos
		photoErr := d.callJSON(ctx, "getUserProfilePhotos", map[string]any{"user_id": uid, "limit": 1}, &photos)
		if photoErr == nil {
			if fid := pickProfilePhotoFileID(photos); fid != "" {
				d.avatarCacheSet(target, fid)
				return fid, nil
			}
			if botID != 0 && uid == botID {
				d.avatarCacheSet(target, "")
				return "", nil
			}
		} else if !isPermanentNoAvatar(photoErr) {
			return "", photoErr
		} else if botID != 0 && uid == botID {
			d.avatarCacheSet(target, "")
			return "", nil
		}

		// Fall back to getChat for non-bot positive IDs (e.g. private chat photo visibility).
		var chat tgChat
		chatErr := d.callJSON(ctx, "getChat", map[string]any{"chat_id": target}, &chat)
		if chatErr != nil {
			if isPermanentNoAvatar(chatErr) {
				d.avatarCacheSet(target, "")
				return "", nil
			}
			return "", chatErr
		}
		fid := chatPhotoFileID(chat.Photo)
		d.avatarCacheSet(target, fid)
		return fid, nil
	}

	var chat tgChat
	if err := d.callJSON(ctx, "getChat", map[string]any{"chat_id": target}, &chat); err != nil {
		if isPermanentNoAvatar(err) {
			d.avatarCacheSet(target, "")
			return "", nil
		}
		return "", err
	}
	fid := chatPhotoFileID(chat.Photo)
	d.avatarCacheSet(target, fid)
	return fid, nil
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

func (d *Driver) trackChatAndUser(chat tgChat, user *tgUser) {
	now := d.Now()
	var chatCacheID, chatPhotoFID string
	if chat.ID != 0 && chat.Photo != nil {
		chatCacheID = strconv.FormatInt(chat.ID, 10)
		chatPhotoFID = chatPhotoFileID(chat.Photo)
	}
	d.mu.Lock()
	if chat.ID != 0 {
		id := strconv.FormatInt(chat.ID, 10)
		handle := ""
		if chat.Username != "" {
			handle = "@" + chat.Username
		}
		subj := domain.SubjectRef{Kind: chat.subjectKind(), ID: id}
		avatarURL := ""
		if chat.Photo != nil {
			avatarURL = telegramAvatarURL(id, chatPhotoFID)
		} else if prev, ok := d.entities[subj.Key()]; ok {
			avatarURL = prev.AvatarURL
		}
		ent := domain.Entity{
			Subject:   subj,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Handle:    handle,
			Name:      chat.displayName(),
			AvatarURL: avatarURL,
			Bio:       chat.Bio,
			Conversation: &domain.ConversationFacet{
				LastActivityAt: now,
			},
			UpdatedAt: now,
		}
		if subj.Kind == domain.SubjectRoom || subj.Kind == domain.SubjectChannel {
			ent.Room = &domain.RoomFacet{
				Topic:        chat.displayName(),
				Announcement: chat.Description,
			}
		}
		d.entities[subj.Key()] = ent
		if chat.Type == "private" {
			uSubj := domain.UserSubject(id)
			uAvatar := avatarURL
			if uAvatar == "" {
				if prev, ok := d.entities[uSubj.Key()]; ok {
					uAvatar = prev.AvatarURL
				}
			}
			d.entities[uSubj.Key()] = domain.Entity{
				Subject:   uSubj,
				AccountID: d.Config().AccountID,
				Platform:  Platform,
				Handle:    handle,
				Name:      chat.displayName(),
				AvatarURL: uAvatar,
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
		uSubj := domain.UserSubject(uid)
		uAvatar := ""
		if prev, ok := d.entities[uSubj.Key()]; ok {
			uAvatar = prev.AvatarURL
		}
		d.entities[uSubj.Key()] = domain.Entity{
			Subject:   uSubj,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Handle:    handle,
			Name:      user.displayName(),
			AvatarURL: uAvatar,
			UpdatedAt: now,
		}
	}
	d.mu.Unlock()
	if chatCacheID != "" {
		d.avatarCacheSet(chatCacheID, chatPhotoFID)
	}
}

func (d *Driver) normalizeMessage(m tgMessage, outgoing, edited bool) domain.Message {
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
			ProviderMediaID: best.FileID,
			MimeType:        "image/jpeg",
			Width:           best.Width,
			Height:          best.Height,
			SizeBytes:       best.FileSize,
			Extras:          domain.Extras{"telegram.file_id": best.FileID},
		})
	case m.Video != nil:
		kind = domain.MessageKindVideo
		media = append(media, domain.MediaRef{
			ProviderMediaID: m.Video.FileID,
			MimeType:        m.Video.MimeType,
			Filename:        m.Video.FileName,
			Width:           m.Video.Width,
			Height:          m.Video.Height,
			DurationMs:      m.Video.Duration * 1000,
			SizeBytes:       m.Video.FileSize,
			Extras:          domain.Extras{"telegram.file_id": m.Video.FileID},
		})
	case m.Audio != nil:
		kind = domain.MessageKindAudio
		media = append(media, domain.MediaRef{
			ProviderMediaID: m.Audio.FileID,
			MimeType:        m.Audio.MimeType,
			Filename:        m.Audio.FileName,
			DurationMs:      m.Audio.Duration * 1000,
			SizeBytes:       m.Audio.FileSize,
			Extras:          domain.Extras{"telegram.file_id": m.Audio.FileID},
		})
	case m.Document != nil:
		kind = domain.MessageKindFile
		media = append(media, domain.MediaRef{
			ProviderMediaID: m.Document.FileID,
			MimeType:        m.Document.MimeType,
			Filename:        m.Document.FileName,
			SizeBytes:       m.Document.FileSize,
			Extras:          domain.Extras{"telegram.file_id": m.Document.FileID},
		})
	}

	ts := d.Now()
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
	chatID := strconv.FormatInt(m.Chat.ID, 10)
	msgID := strconv.FormatInt(m.MessageID, 10)
	target := domain.SubjectRef{Kind: m.Chat.subjectKind(), ID: chatID}
	return domain.Message{
		Subject:          domain.MessageSubject(chatID, msgID),
		MessageID:        msgID,
		AccountID:        d.Config().AccountID,
		Platform:         Platform,
		Target:           target,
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

func (d *Driver) processUpdate(upd tgUpdate) {
	extras := domain.Extras{"telegram.update_id": upd.UpdateID}
	switch {
	case upd.Message != nil:
		msg := d.normalizeMessage(*upd.Message, false, false)
		msg.Extras = msg.Extras.Merge(extras)
		subj := msg.Target
		d.Emit(domain.EventEnvelope{
			EventID:   d.nextEventID(),
			Topic:     domain.EventTopicInboundMessage,
			Subject:   &subj,
			Timestamp: msg.Timestamp,
			Message:   &msg,
			Extras:    extras,
		})
	case upd.EditedMessage != nil:
		msg := d.normalizeMessage(*upd.EditedMessage, false, true)
		msg.Extras = msg.Extras.Merge(extras)
		subj := msg.Target
		d.Emit(domain.EventEnvelope{
			EventID:   d.nextEventID(),
			Topic:     domain.EventTopicInboundMessage,
			Subject:   &subj,
			Timestamp: msg.Timestamp,
			Message:   &msg,
			Extras:    extras,
		})
	case upd.ChannelPost != nil:
		msg := d.normalizeMessage(*upd.ChannelPost, false, false)
		msg.Target = domain.ChannelSubject(msg.Target.ID)
		msg.Extras = msg.Extras.Merge(extras)
		subj := msg.Target
		d.Emit(domain.EventEnvelope{
			EventID:   d.nextEventID(),
			Topic:     domain.EventTopicInboundMessage,
			Subject:   &subj,
			Timestamp: msg.Timestamp,
			Message:   &msg,
			Extras:    extras,
		})
	case upd.MessageReaction != nil:
		d.trackChatAndUser(upd.MessageReaction.Chat, upd.MessageReaction.User)
		payload, _ := json.Marshal(upd.MessageReaction)
		ts := d.Now()
		if upd.MessageReaction.Date > 0 {
			ts = time.Unix(upd.MessageReaction.Date, 0).UTC()
		}
		chatID := strconv.FormatInt(upd.MessageReaction.Chat.ID, 10)
		msgID := strconv.FormatInt(upd.MessageReaction.MessageID, 10)
		subj := domain.MessageSubject(chatID, msgID)
		emoji := ""
		if len(upd.MessageReaction.NewReaction) > 0 {
			emoji = upd.MessageReaction.NewReaction[0].Emoji
		}
		actorID := ""
		if upd.MessageReaction.User != nil {
			actorID = strconv.FormatInt(upd.MessageReaction.User.ID, 10)
		}
		d.Emit(domain.EventEnvelope{
			EventID:   d.nextEventID(),
			Topic:     domain.EventTopicEngagement,
			Subject:   &subj,
			Timestamp: ts,
			Interaction: &domain.InteractionEvent{
				Subject:  subj,
				ActorID:  actorID,
				Kind:     "reaction",
				Reaction: emoji,
				Active:   len(upd.MessageReaction.NewReaction) > 0,
			},
			PayloadJSON: string(payload),
			Extras:      extras,
		})
	}
}
