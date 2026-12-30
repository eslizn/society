package wechatpersonal

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/provider/wechat_personal/internal/driver"
	"github.com/eslizn/society/provider/wechat_personal/internal/model"
	"github.com/eslizn/society/provider/wechat_personal/internal/protocol/media"
	"github.com/eslizn/society/provider/wechat_personal/internal/state/msgxml"
)

const (
	defaultNativeMaxFileBytes = 100 << 20
	hardNativeMaxFileBytes    = 512 << 20
	defaultStagedMediaBytes   = 64 << 20
	maxShareTitleBytes        = 16384
	maxShareDescBytes         = 16384
	maxShareXMLBytes          = msgxml.MaxCardContentBytes - len("<msg>") - len("</msg>")
	maxMentionIDs             = 128
	maxMentionIDBytes         = 256
)

type stagedMediaEntry struct {
	id        string
	filename  string
	mimeType  string
	data      []byte
	createdAt time.Time
}

type stagedMediaCache struct {
	mu      sync.Mutex
	entries map[string]stagedMediaEntry
	order   []string
	bytes   int64
	limit   int64
	seq     uint64
}

func newStagedMediaCache(limit int64) *stagedMediaCache {
	if limit <= 0 {
		limit = defaultStagedMediaBytes
	}
	return &stagedMediaCache{
		entries: make(map[string]stagedMediaEntry),
		limit:   limit,
	}
}

func (c *stagedMediaCache) put(filename, mimeType string, data []byte, now time.Time) (stagedMediaEntry, error) {
	if len(data) == 0 {
		return stagedMediaEntry{}, domain.WrapError(domain.ErrInvalidArgument, "uploaded media payload must not be empty")
	}
	size := int64(len(data))
	if size > c.limit {
		return stagedMediaEntry{}, domain.WrapError(domain.ErrPayloadTooLarge, "uploaded media exceeds staged upload buffer limit")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	id := "native_upload_" + strconv.FormatUint(c.seq, 10)
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	if filename == "" {
		filename = defaultFilenameForMIME(mimeType, "upload.bin")
	}
	for c.bytes+size > c.limit && len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		if old, ok := c.entries[oldest]; ok {
			c.bytes -= int64(len(old.data))
			delete(c.entries, oldest)
		}
	}
	entry := stagedMediaEntry{
		id:        id,
		filename:  sanitizeUploadFilename(filename),
		mimeType:  mimeType,
		data:      append([]byte(nil), data...),
		createdAt: now,
	}
	c.entries[id] = entry
	c.order = append(c.order, id)
	c.bytes += size
	return entry, nil
}

func (c *stagedMediaCache) get(id string) (stagedMediaEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[id]
	if !ok {
		return stagedMediaEntry{}, false
	}
	e.data = append([]byte(nil), e.data...)
	return e, true
}

func (c *stagedMediaCache) clear() {
	c.mu.Lock()
	c.entries = make(map[string]stagedMediaEntry)
	c.order = nil
	c.bytes = 0
	c.mu.Unlock()
}

func sanitizeUploadFilename(name string) string {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	if base == "" || base == "." || base == "/" || base == ".." {
		return "upload.bin"
	}
	var b strings.Builder
	for _, r := range base {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			continue
		}
		b.WriteRune(r)
	}
	out := b.String()
	if out == "" {
		return "upload.bin"
	}
	if len(out) > 255 {
		out = out[:255]
	}
	return out
}

func defaultFilenameForMIME(mimeType, fallback string) string {
	switch {
	case strings.HasPrefix(mimeType, "image/png"):
		return "image.png"
	case strings.HasPrefix(mimeType, "image/jpeg"):
		return "image.jpg"
	case strings.HasPrefix(mimeType, "image/gif"):
		return "image.gif"
	case strings.HasPrefix(mimeType, "image/webp"):
		return "image.webp"
	case strings.HasPrefix(mimeType, "video/"):
		return "video.mp4"
	case strings.HasPrefix(mimeType, "audio/"):
		return "voice.sil"
	default:
		return fallback
	}
}

type nativePayloadKind uint8

const (
	nativePayloadAttachment nativePayloadKind = iota
	nativePayloadImage
	nativePayloadVideo
	nativePayloadVoice
	nativePayloadAudioTranscode
	nativePayloadUnsupported
)

func classifyOutgoingMedia(intentKind, fileName, mimeType string, data []byte, hasTranscoder bool) nativePayloadKind {
	k := strings.ToLower(strings.TrimSpace(intentKind))
	if media.IsSILK(data) || strings.EqualFold(path.Ext(fileName), ".sil") {
		return nativePayloadVoice
	}
	if k == "voice" || k == "audio" {
		if hasTranscoder {
			return nativePayloadAudioTranscode
		}
		return nativePayloadUnsupported
	}
	contentType := strings.ToLower(strings.TrimSpace(mimeType))
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	switch {
	case contentType == "image/jpeg", contentType == "image/png", contentType == "image/gif", contentType == "image/webp":
		return nativePayloadImage
	case strings.HasPrefix(contentType, "image/"):
		if k == "file" || k == "attachment" {
			return nativePayloadAttachment
		}
		detected := http.DetectContentType(data)
		switch detected {
		case "image/jpeg", "image/png", "image/gif", "image/webp":
			return nativePayloadImage
		}
		return nativePayloadUnsupported
	}
	detected := http.DetectContentType(data)
	switch detected {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return nativePayloadImage
	}
	ext := strings.ToLower(path.Ext(fileName))
	if ext == ".mp4" || ext == ".mov" || ext == ".m4v" || strings.HasPrefix(contentType, "video/") || strings.HasPrefix(detected, "video/") {
		return nativePayloadVideo
	}
	if _, err := media.InspectVideoContainer(data); err == nil {
		return nativePayloadVideo
	}
	extMIME := mime.TypeByExtension(ext)
	if strings.HasPrefix(extMIME, "video/") {
		return nativePayloadVideo
	}
	if strings.HasPrefix(extMIME, "audio/") || strings.HasPrefix(contentType, "audio/") || strings.HasPrefix(detected, "audio/") {
		if hasTranscoder {
			return nativePayloadAudioTranscode
		}
		return nativePayloadUnsupported
	}
	return nativePayloadAttachment
}

func parseImageQuality(raw string) model.ImageQuality {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "thumbnail", "thumb":
		return model.ImageQualityThumbnail
	case "standard", "mid", "normal":
		return model.ImageQualityStandard
	case "original", "hd", "artwork", "full":
		return model.ImageQualityOriginal
	default:
		return model.ImageQualityBest
	}
}

func (t *NativeTransport) maxFileSendLimit() int {
	if t.cfg.MaxFileBytes > 0 {
		if t.cfg.MaxFileBytes > hardNativeMaxFileBytes {
			return hardNativeMaxFileBytes
		}
		return t.cfg.MaxFileBytes
	}
	return defaultNativeMaxFileBytes
}

func (t *NativeTransport) DownloadMedia(ctx context.Context, mediaID string) (io.ReadCloser, string, string, int64, error) {
	trimmed := strings.TrimSpace(mediaID)
	if trimmed == "" {
		return nil, "", "", 0, domain.WrapError(domain.ErrInvalidArgument, "media_id is required")
	}

	// Staged upload buffer
	if strings.HasPrefix(trimmed, "native_upload_") {
		entry, ok := t.uploads.get(trimmed)
		if !ok {
			return nil, "", "", 0, domain.WrapError(domain.ErrNotFound, "staged upload not found: "+trimmed)
		}
		return io.NopCloser(bytes.NewReader(entry.data)), entry.mimeType, entry.filename, int64(len(entry.data)), nil
	}

	// Sent outbox media
	if strings.HasPrefix(trimmed, "native_outbox_") {
		msgID := strings.TrimPrefix(trimmed, "native_outbox_")
		entry, ok := t.outboxMedia.Get(msgID)
		if !ok {
			return nil, "", "", 0, domain.WrapError(domain.ErrNotFound, "outbox media not found: "+msgID)
		}
		mt := http.DetectContentType(entry.Data)
		return io.NopCloser(bytes.NewReader(entry.Data)), mt, entry.Name, int64(len(entry.Data)), nil
	}

	// Contact/room avatar
	if strings.HasPrefix(trimmed, "native_avatar_") {
		user := strings.TrimPrefix(trimmed, "native_avatar_")
		avatar, err := t.fetchAvatarOnline(ctx, user)
		if err != nil {
			return nil, "", "", 0, err
		}
		mt := avatar.MediaType
		if mt == "" {
			mt = http.DetectContentType(avatar.Bytes)
		}
		return io.NopCloser(bytes.NewReader(avatar.Bytes)), mt, user + ".jpg", int64(len(avatar.Bytes)), nil
	}

	// Message media (with optional ?quality=...)
	msgID := trimmed
	qualityRaw := ""
	if base, query, ok := strings.Cut(trimmed, "?"); ok {
		msgID = base
		for _, part := range strings.Split(query, "&") {
			if k, v, hasEq := strings.Cut(part, "="); hasEq && k == "quality" {
				qualityRaw = v
			}
		}
	}
	msgID = strings.TrimPrefix(msgID, "native_msg_")

	// Check outbox cache first for fast read-back of sent media.
	if entry, ok := t.outboxMedia.Get(msgID); ok {
		mt := http.DetectContentType(entry.Data)
		return io.NopCloser(bytes.NewReader(entry.Data)), mt, entry.Name, int64(len(entry.Data)), nil
	}

	rec, ok := t.messages.get(msgID)
	if !ok {
		return nil, "", "", 0, domain.WrapError(domain.ErrNotFound, "media message not found: "+msgID)
	}
	rawXML, hasXML := t.mediaCache.GetXML(msgID)
	if !hasXML || rawXML == "" {
		return nil, "", "", 0, domain.WrapError(domain.ErrNotFound, "media descriptor unavailable for message: "+msgID)
	}

	sess, err := t.requireSession()
	if err != nil {
		return nil, "", "", 0, err
	}
	ms, ok := sess.(driver.MediaSession)
	if !ok {
		return nil, "", "", 0, domain.WrapError(domain.ErrUnsupportedCapability, "native session does not support CDN media downloads")
	}

	quality := parseImageQuality(qualityRaw)
	cacheKey := "file:" + msgID
	if rec.msgType == 3 {
		cacheKey = "img:" + msgID + ":" + strconv.Itoa(int(quality))
	}
	dlTimeout := t.cfg.MediaTimeout
	if dlTimeout <= 0 {
		dlTimeout = 5 * time.Minute
	}
	cached, err := t.mediaCache.Fetch(ctx, cacheKey, func() (model.CachedBytes, error) {
		dlCtx, cancel := context.WithTimeout(ctx, dlTimeout)
		defer cancel()
		switch rec.msgType {
		case 3:
			return ms.DownloadImage(dlCtx, rawXML, quality)
		case 34:
			return ms.DownloadVoice(dlCtx, rec.serverID, rawXML)
		case 43:
			return ms.DownloadVideo(dlCtx, rawXML)
		case 49:
			return ms.DownloadFile(dlCtx, rawXML)
		default:
			return model.CachedBytes{}, domain.WrapError(domain.ErrUnsupportedCapability, "message type does not carry downloadable media")
		}
	})
	if err != nil {
		return nil, "", "", 0, mapNativeError(err)
	}
	mt := cached.MediaType
	if mt == "" {
		mt = http.DetectContentType(cached.Bytes)
	}
	fn := cached.FileName
	if fn == "" {
		switch rec.msgType {
		case 3:
			fn = defaultFilenameForMIME(mt, "image.bin")
		case 34:
			fn = "voice.sil"
		case 43:
			fn = "video.mp4"
		default:
			fn = "file.bin"
		}
	}
	return io.NopCloser(bytes.NewReader(cached.Bytes)), mt, fn, int64(len(cached.Bytes)), nil
}

func (t *NativeTransport) fetchAvatarOnline(ctx context.Context, username string) (driver.AvatarData, error) {
	if strings.TrimSpace(username) == "" {
		return driver.AvatarData{}, domain.WrapError(domain.ErrInvalidArgument, "avatar username is required")
	}
	if cached, ok := t.inventory.getAvatar(username); ok {
		return driver.AvatarData{Bytes: cached.Bytes, MediaType: cached.MediaType}, nil
	}
	sess, err := t.requireSession()
	if err != nil {
		return driver.AvatarData{}, err
	}
	inv, ok := sess.(driver.InventorySession)
	if !ok {
		return driver.AvatarData{}, domain.WrapError(domain.ErrUnsupportedCapability, "native session does not support online avatar fetching")
	}
	avatarURL := t.inventory.avatarURL(username)
	if avatarURL == "" {
		if contacts, err := inv.LookupContacts(ctx, []string{username}); err == nil {
			for _, sc := range contacts {
				if msgxml.IsChatroom(sc.Username) {
					t.inventory.upsertRoomFromContact(sc)
				} else {
					t.inventory.upsertContact(sc)
				}
			}
			avatarURL = t.inventory.avatarURL(username)
		}
	}
	var fetched driver.AvatarData
	err = t.inventory.doSingleflight("avatar:"+username, func() error {
		if cached, hit := t.inventory.getAvatar(username); hit {
			fetched = driver.AvatarData{Bytes: cached.Bytes, MediaType: cached.MediaType}
			return nil
		}
		dlTimeout := t.cfg.MediaTimeout
		if dlTimeout <= 0 {
			dlTimeout = 30 * time.Second
		}
		dlCtx, cancel := context.WithTimeout(ctx, dlTimeout)
		defer cancel()
		data, err := inv.FetchAvatar(dlCtx, username, avatarURL)
		if err != nil {
			return err
		}
		fetched = data
		t.inventory.putAvatar(username, model.CachedBytes{Bytes: data.Bytes, MediaType: data.MediaType})
		return nil
	})
	if err != nil {
		return driver.AvatarData{}, mapNativeError(err)
	}
	return fetched, nil
}

func shareXML(sender, title, description, rawURL, thumbURL string) (string, error) {
	if sender == "" || len(sender) > 256 || !utf8.ValidString(sender) {
		return "", domain.WrapError(domain.ErrInvalidArgument, "invalid sender username for link card")
	}
	if strings.TrimSpace(title) == "" || !validShareText(title, maxShareTitleBytes, false) {
		return "", domain.WrapError(domain.ErrInvalidArgument, "link card title is required and must be valid UTF-8")
	}
	if !validShareText(description, maxShareDescBytes, true) {
		return "", domain.WrapError(domain.ErrInvalidArgument, "link card description contains invalid characters or exceeds limit")
	}
	if !msgxml.ValidSharedLinkURL(rawURL) {
		return "", domain.WrapError(domain.ErrInvalidArgument, "link card URL must be a valid http/https URL")
	}
	if thumbURL != "" && !msgxml.ValidThumbnailURL(thumbURL) {
		return "", domain.WrapError(domain.ErrInvalidArgument, "link card thumbnail URL must be a valid http/https URL")
	}
	var b strings.Builder
	b.WriteString(`<appmsg appid="" sdkver="0">`)
	writeShareTag(&b, "title", title)
	writeShareTag(&b, "des", description)
	writeShareTag(&b, "action", "view")
	writeShareTag(&b, "type", "5")
	writeShareTag(&b, "showtype", "0")
	writeShareTag(&b, "url", rawURL)
	writeShareTag(&b, "lowurl", "")
	writeShareTag(&b, "thumburl", thumbURL)
	writeShareTag(&b, "sourceusername", "")
	writeShareTag(&b, "sourcedisplayname", "")
	b.WriteString("</appmsg>")
	writeShareTag(&b, "fromusername", sender)
	if b.Len() > maxShareXMLBytes {
		return "", domain.WrapError(domain.ErrPayloadTooLarge, "link card XML exceeds maximum size")
	}
	return b.String(), nil
}

func validShareText(value string, max int, allowEmpty bool) bool {
	if (!allowEmpty && value == "") || len(value) > max || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return false
		}
	}
	return true
}

var xmlTagEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&apos;",
)

func writeShareTag(b *strings.Builder, name, value string) {
	b.WriteByte('<')
	b.WriteString(name)
	b.WriteByte('>')
	b.WriteString(xmlTagEscaper.Replace(value))
	b.WriteString("</")
	b.WriteString(name)
	b.WriteByte('>')
}

func mentionSource(m *TextMentions) (string, error) {
	if m == nil || len(m.UserIDs) == 0 {
		return "", nil
	}
	if len(m.UserIDs) > maxMentionIDs {
		return "", domain.WrapError(domain.ErrInvalidArgument, "too many mention IDs")
	}
	seen := make(map[string]struct{}, len(m.UserIDs))
	ids := make([]string, 0, len(m.UserIDs))
	for _, raw := range m.UserIDs {
		id := strings.TrimSpace(raw)
		if id == "" || len(id) > maxMentionIDBytes || id == "notify@all" || !msgxml.ValidMentionID(id) {
			return "", domain.WrapError(domain.ErrInvalidArgument, "invalid mention user ID: "+id)
		}
		if _, dup := seen[id]; dup {
			return "", domain.WrapError(domain.ErrInvalidArgument, "duplicate mention user ID: "+id)
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return "<msgsource><atuserlist>" + strings.Join(ids, ",") + "</atuserlist><alnode><fr>1</fr></alnode></msgsource>", nil
}
