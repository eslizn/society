package telegram

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
)

// MTProtoUser represents an authenticated or peer Telegram user over MTProto.
type MTProtoUser struct {
	ID        string `json:"id"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Username  string `json:"username,omitempty"`
	Phone     string `json:"phone,omitempty"`
	Bio       string `json:"bio,omitempty"`
}

func (u MTProtoUser) displayName() string {
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if name != "" {
		return name
	}
	if u.Username != "" {
		return "@" + u.Username
	}
	return u.ID
}

// MTProtoSignInResult captures the outcome of signing in with a phone code.
type MTProtoSignInResult struct {
	NeedPassword bool         `json:"need_password,omitempty"`
	PasswordHint string       `json:"password_hint,omitempty"`
	User         *MTProtoUser `json:"user,omitempty"`
	SessionData  string       `json:"session_data,omitempty"`
}

// MTProtoSendRequest carries parameters to send a message over MTProto.
type MTProtoSendRequest struct {
	ChatID           string             `json:"chat_id"`
	Kind             domain.MessageKind `json:"kind,omitempty"`
	Text             string             `json:"text"`
	Media            []domain.MediaRef  `json:"media,omitempty"`
	ReplyToMessageID string             `json:"reply_to_message_id,omitempty"`
	Extras           domain.Extras      `json:"extras,omitempty"`
}

// MTProtoMessage represents a Telegram message exchanged via MTProto.
type MTProtoMessage struct {
	MessageID        string             `json:"message_id"`
	ChatID           string             `json:"chat_id"`
	SenderID         string             `json:"sender_id,omitempty"`
	SenderName       string             `json:"sender_name,omitempty"`
	Kind             domain.MessageKind `json:"kind,omitempty"`
	Text             string             `json:"text,omitempty"`
	Media            []domain.MediaRef  `json:"media,omitempty"`
	ReplyToMessageID string             `json:"reply_to_message_id,omitempty"`
	IsOutgoing       bool               `json:"is_outgoing,omitempty"`
	IsEdited         bool               `json:"is_edited,omitempty"`
	Timestamp        time.Time          `json:"timestamp,omitempty"`
}

// MTProtoDialog represents a Telegram dialog (private chat, group, or channel).
type MTProtoDialog struct {
	ChatID      string            `json:"chat_id"`
	Kind        domain.TargetKind `json:"kind"`
	Title       string            `json:"title"`
	UnreadCount int32             `json:"unread_count,omitempty"`
	MemberCount int32             `json:"member_count,omitempty"`
}

// MTProtoChat represents group or channel metadata over MTProto.
type MTProtoChat struct {
	ChatID      string `json:"chat_id"`
	Title       string `json:"title"`
	About       string `json:"about,omitempty"`
	OwnerID     string `json:"owner_id,omitempty"`
	MemberCount int32  `json:"member_count,omitempty"`
}

// MTProtoMember represents a member of a Telegram group or channel.
type MTProtoMember struct {
	MemberID string `json:"member_id"`
	Name     string `json:"name,omitempty"`
	Role     string `json:"role,omitempty"`
	Muted    bool   `json:"muted,omitempty"`
}

// MTProtoTransport abstracts the underlying MTProto session/RPC layer so
// telegram.mtproto can run against either a pure-Go in-memory transport (for
// deterministic tests) or a JSON-RPC MTProto bridge.
type MTProtoTransport interface {
	Connect(ctx context.Context, apiID int64, apiHash, sessionData string) error
	Disconnect(ctx context.Context) error
	IsAuthorized(ctx context.Context) (bool, *MTProtoUser, error)
	SendCode(ctx context.Context, phone string) (string, error)
	SignIn(ctx context.Context, phone, phoneCodeHash, code string) (*MTProtoSignInResult, error)
	CheckPassword(ctx context.Context, password string) (*MTProtoUser, string, error)
	Logout(ctx context.Context) error
	ExportSession(ctx context.Context) (string, error)

	SendMessage(ctx context.Context, req MTProtoSendRequest) (MTProtoMessage, error)
	EditMessage(ctx context.Context, chatID, messageID, text string) (MTProtoMessage, error)
	DeleteMessage(ctx context.Context, chatID, messageID string) error
	ForwardMessage(ctx context.Context, fromChatID, messageID, toChatID string) (MTProtoMessage, error)
	GetHistory(ctx context.Context, chatID string, limit int32, beforeID string) ([]MTProtoMessage, error)
	MarkRead(ctx context.Context, chatID, maxMessageID string) error

	GetDialogs(ctx context.Context) ([]MTProtoDialog, error)
	GetContacts(ctx context.Context) ([]MTProtoUser, error)

	GetChat(ctx context.Context, chatID string) (MTProtoChat, error)
	GetChatMembers(ctx context.Context, chatID string) ([]MTProtoMember, error)
	AddChatMembers(ctx context.Context, chatID string, userIDs []string) error
	RemoveChatMembers(ctx context.Context, chatID string, userIDs []string) error
	SetChatTitle(ctx context.Context, chatID, title string) (MTProtoChat, error)
	SetChatAbout(ctx context.Context, chatID, about string) (MTProtoChat, error)
	RestrictMember(ctx context.Context, chatID, memberID string, kind domain.MemberRestrictionKind, duration time.Duration) error
	PinMessage(ctx context.Context, chatID, messageID string, pinned bool) error

	SendReaction(ctx context.Context, chatID, messageID, emoji string, active bool) error
	GetComments(ctx context.Context, channelID, postID string) ([]MTProtoMessage, error)
	ReplyComment(ctx context.Context, channelID, postID, text string) (MTProtoMessage, error)
	DeleteComment(ctx context.Context, channelID, commentID string) error

	UploadMedia(ctx context.Context, filename, mimeType string, data []byte) (MTProtoMedia, error)
	DownloadMedia(ctx context.Context, mediaID string) (MTProtoMedia, []byte, error)
	GetAccountMetrics(ctx context.Context) (map[string]float64, error)
	GetContentMetrics(ctx context.Context, contentID string) (map[string]float64, error)
}

// MTProtoMedia describes a media object uploaded to or downloaded from MTProto.
type MTProtoMedia struct {
	MediaID   string `json:"media_id"`
	Filename  string `json:"filename,omitempty"`
	MimeType  string `json:"mime_type,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

// -----------------------------------------------------------------------------
// InMemoryMTProtoTransport (pure-Go deterministic transport for tests/dev)
// -----------------------------------------------------------------------------

type inMemorySessionBlob struct {
	Phone    string `json:"phone"`
	UserID   string `json:"user_id"`
	Username string `json:"username"`
	Token    string `json:"token"`
}

// InMemoryMTProtoOption configures InMemoryMTProtoTransport.
type InMemoryMTProtoOption func(*InMemoryMTProtoTransport)

// WithExpectedCode sets the verification code accepted by SignIn (default "12345").
func WithExpectedCode(code string) InMemoryMTProtoOption {
	return func(t *InMemoryMTProtoTransport) {
		if code != "" {
			t.expectedCode = code
		}
	}
}

// WithTwoFactorPassword enables 2FA password verification during SignIn.
func WithTwoFactorPassword(password, hint string) InMemoryMTProtoOption {
	return func(t *InMemoryMTProtoTransport) {
		t.twoFactorPassword = password
		t.twoFactorHint = hint
	}
}

// InMemoryMTProtoTransport is a thread-safe pure-Go MTProtoTransport implementation
// suitable for deterministic unit and integration testing without external daemons.
type InMemoryMTProtoTransport struct {
	mu sync.RWMutex

	connected         bool
	apiID             int64
	apiHash           string
	expectedCode      string
	twoFactorPassword string
	twoFactorHint     string
	floodWait         time.Duration

	pendingPhone     string
	pendingCodeHash  string
	awaitingPassword bool
	authorized       bool
	me               *MTProtoUser
	sessionData      string

	seq      int64
	dialogs  map[string]MTProtoDialog
	contacts map[string]MTProtoUser
	chats    map[string]MTProtoChat
	members  map[string]map[string]MTProtoMember
	messages map[string][]MTProtoMessage
	pinned   map[string]map[string]bool
	comments map[string][]MTProtoMessage
	media    map[string]struct {
		meta MTProtoMedia
		data []byte
	}
}

var _ MTProtoTransport = (*InMemoryMTProtoTransport)(nil)

// NewInMemoryMTProtoTransport creates a seeded deterministic MTProtoTransport.
func NewInMemoryMTProtoTransport(opts ...InMemoryMTProtoOption) *InMemoryMTProtoTransport {
	t := &InMemoryMTProtoTransport{
		expectedCode: "12345",
		dialogs:      make(map[string]MTProtoDialog),
		contacts:     make(map[string]MTProtoUser),
		chats:        make(map[string]MTProtoChat),
		members:      make(map[string]map[string]MTProtoMember),
		messages:     make(map[string][]MTProtoMessage),
		pinned:       make(map[string]map[string]bool),
		comments:     make(map[string][]MTProtoMessage),
		media: make(map[string]struct {
			meta MTProtoMedia
			data []byte
		}),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(t)
		}
	}
	t.seed()
	return t
}

func (t *InMemoryMTProtoTransport) seed() {
	t.contacts["1001"] = MTProtoUser{ID: "1001", FirstName: "Alice", Username: "alice", Phone: "+15550001001"}
	t.contacts["1002"] = MTProtoUser{ID: "1002", FirstName: "Bob", Username: "bob", Phone: "+15550001002"}

	t.dialogs["1001"] = MTProtoDialog{ChatID: "1001", Kind: domain.TargetKindUser, Title: "Alice"}
	t.dialogs["-100200"] = MTProtoDialog{ChatID: "-100200", Kind: domain.TargetKindRoom, Title: "Engineering", MemberCount: 2}
	t.dialogs["-100300"] = MTProtoDialog{ChatID: "-100300", Kind: domain.TargetKindChannel, Title: "Announcements", MemberCount: 100}

	t.chats["-100200"] = MTProtoChat{ChatID: "-100200", Title: "Engineering", About: "Society Dev Group", OwnerID: "1001", MemberCount: 2}
	t.chats["-100300"] = MTProtoChat{ChatID: "-100300", Title: "Announcements", About: "Official Updates", OwnerID: "1001", MemberCount: 100}
	t.members["-100200"] = map[string]MTProtoMember{
		"1001": {MemberID: "1001", Name: "Alice", Role: "creator"},
		"1002": {MemberID: "1002", Name: "Bob", Role: "member"},
	}
}

// SetFloodWait simulates Telegram FLOOD_WAIT_X rate limiting on subsequent calls.
func (t *InMemoryMTProtoTransport) SetFloodWait(d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.floodWait = d
}

func (t *InMemoryMTProtoTransport) checkReadyLocked() error {
	if t.floodWait > 0 {
		return domain.WrapError(
			domain.ErrRateLimited,
			fmt.Sprintf("FLOOD_WAIT_%d", int(t.floodWait.Seconds())),
			domain.WithRetryable(true, t.floodWait),
		)
	}
	if !t.connected {
		return domain.WrapError(domain.ErrAccountNotReady, "mtproto transport is not connected")
	}
	if !t.authorized {
		return domain.WrapError(domain.ErrAuthRequired, "mtproto session is not authorized")
	}
	return nil
}

func (t *InMemoryMTProtoTransport) Connect(ctx context.Context, apiID int64, apiHash, sessionData string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if apiID <= 0 || apiHash == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "telegram.mtproto requires positive api_id and non-empty api_hash")
	}
	t.apiID = apiID
	t.apiHash = apiHash
	t.connected = true

	if sessionData != "" {
		raw, err := base64.StdEncoding.DecodeString(sessionData)
		if err != nil {
			return domain.WrapError(domain.ErrAuthRequired, "invalid mtproto session_data encoding")
		}
		var blob inMemorySessionBlob
		if err := json.Unmarshal(raw, &blob); err != nil || blob.Token == "" {
			return domain.WrapError(domain.ErrAuthRequired, "corrupt mtproto session_data payload")
		}
		t.authorized = true
		t.sessionData = sessionData
		t.me = &MTProtoUser{
			ID:        blob.UserID,
			FirstName: "MTProto User",
			Username:  blob.Username,
			Phone:     blob.Phone,
		}
	}
	return nil
}

func (t *InMemoryMTProtoTransport) Disconnect(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.connected = false
	return nil
}

func (t *InMemoryMTProtoTransport) IsAuthorized(ctx context.Context) (bool, *MTProtoUser, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if !t.authorized || t.me == nil {
		return false, nil, nil
	}
	u := *t.me
	return true, &u, nil
}

func (t *InMemoryMTProtoTransport) SendCode(ctx context.Context, phone string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.connected {
		return "", domain.WrapError(domain.ErrAccountNotReady, "mtproto transport not connected")
	}
	if phone == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "phone_number must not be empty")
	}
	t.seq++
	t.pendingPhone = phone
	t.pendingCodeHash = fmt.Sprintf("hash-%d", t.seq)
	t.awaitingPassword = false
	return t.pendingCodeHash, nil
}

func (t *InMemoryMTProtoTransport) finalizeAuthLocked(phone string) (*MTProtoUser, string) {
	me := &MTProtoUser{
		ID:        "90001",
		FirstName: "Telegram",
		LastName:  "User",
		Username:  "tg_user",
		Phone:     phone,
	}
	blob := inMemorySessionBlob{
		Phone:    phone,
		UserID:   me.ID,
		Username: me.Username,
		Token:    fmt.Sprintf("sess-%d-%s", t.apiID, phone),
	}
	raw, _ := json.Marshal(blob)
	sess := base64.StdEncoding.EncodeToString(raw)
	t.me = me
	t.sessionData = sess
	t.authorized = true
	t.awaitingPassword = false
	cp := *me
	return &cp, sess
}

func (t *InMemoryMTProtoTransport) SignIn(ctx context.Context, phone, phoneCodeHash, code string) (*MTProtoSignInResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.connected {
		return nil, domain.WrapError(domain.ErrAccountNotReady, "mtproto transport not connected")
	}
	if phoneCodeHash == "" || phoneCodeHash != t.pendingCodeHash {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "phone_code_hash mismatch or expired")
	}
	if code != t.expectedCode {
		return nil, domain.WrapError(domain.ErrAuthRequired, "PHONE_CODE_INVALID: verification code rejected")
	}
	if t.twoFactorPassword != "" {
		t.awaitingPassword = true
		return &MTProtoSignInResult{
			NeedPassword: true,
			PasswordHint: t.twoFactorHint,
		}, nil
	}
	user, sess := t.finalizeAuthLocked(phone)
	return &MTProtoSignInResult{
		User:        user,
		SessionData: sess,
	}, nil
}

func (t *InMemoryMTProtoTransport) CheckPassword(ctx context.Context, password string) (*MTProtoUser, string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.connected {
		return nil, "", domain.WrapError(domain.ErrAccountNotReady, "mtproto transport not connected")
	}
	if !t.awaitingPassword {
		return nil, "", domain.WrapError(domain.ErrInvalidArgument, "2FA password check is not currently pending")
	}
	if password != t.twoFactorPassword {
		return nil, "", domain.WrapError(domain.ErrAuthRequired, "PASSWORD_HASH_INVALID: incorrect 2FA password")
	}
	user, sess := t.finalizeAuthLocked(t.pendingPhone)
	return user, sess, nil
}

func (t *InMemoryMTProtoTransport) Logout(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.authorized = false
	t.me = nil
	t.sessionData = ""
	t.awaitingPassword = false
	t.pendingCodeHash = ""
	return nil
}

func (t *InMemoryMTProtoTransport) ExportSession(ctx context.Context) (string, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if !t.authorized || t.sessionData == "" {
		return "", domain.WrapError(domain.ErrAuthRequired, "mtproto account is not authenticated")
	}
	return t.sessionData, nil
}

func (t *InMemoryMTProtoTransport) SendMessage(ctx context.Context, req MTProtoSendRequest) (MTProtoMessage, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return MTProtoMessage{}, err
	}
	if req.ChatID == "" || (req.Text == "" && len(req.Media) == 0) {
		return MTProtoMessage{}, domain.WrapError(domain.ErrInvalidArgument, "chat_id and text or media must not be empty")
	}
	t.seq++
	kind := req.Kind
	if kind == domain.MessageKindUnspecified {
		if len(req.Media) > 0 {
			if strings.HasPrefix(req.Media[0].MimeType, "video/") {
				kind = domain.MessageKindVideo
			} else if strings.HasPrefix(req.Media[0].MimeType, "image/") {
				kind = domain.MessageKindImage
			} else if strings.HasPrefix(req.Media[0].MimeType, "audio/") {
				kind = domain.MessageKindAudio
			} else {
				kind = domain.MessageKindFile
			}
		} else {
			kind = domain.MessageKindText
		}
	}
	var mediaCopy []domain.MediaRef
	if len(req.Media) > 0 {
		mediaCopy = make([]domain.MediaRef, len(req.Media))
		for i, m := range req.Media {
			mediaCopy[i] = m.Clone()
		}
	}
	msg := MTProtoMessage{
		MessageID:        strconv.FormatInt(t.seq, 10),
		ChatID:           req.ChatID,
		SenderID:         t.me.ID,
		SenderName:       t.me.displayName(),
		Kind:             kind,
		Text:             req.Text,
		Media:            mediaCopy,
		ReplyToMessageID: req.ReplyToMessageID,
		IsOutgoing:       true,
		Timestamp:        time.Now().UTC(),
	}
	t.messages[req.ChatID] = append(t.messages[req.ChatID], msg)
	if _, ok := t.dialogs[req.ChatID]; !ok {
		t.dialogs[req.ChatID] = MTProtoDialog{ChatID: req.ChatID, Kind: domain.TargetKindUser, Title: req.ChatID}
	}
	return msg, nil
}

func (t *InMemoryMTProtoTransport) EditMessage(ctx context.Context, chatID, messageID, text string) (MTProtoMessage, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return MTProtoMessage{}, err
	}
	list := t.messages[chatID]
	for i := range list {
		if list[i].MessageID == messageID {
			list[i].Text = text
			list[i].IsEdited = true
			return list[i], nil
		}
	}
	return MTProtoMessage{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("message %s not found in chat %s", messageID, chatID))
}

func (t *InMemoryMTProtoTransport) DeleteMessage(ctx context.Context, chatID, messageID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return err
	}
	list := t.messages[chatID]
	for i := range list {
		if list[i].MessageID == messageID {
			t.messages[chatID] = append(list[:i], list[i+1:]...)
			return nil
		}
	}
	return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("message %s not found in chat %s", messageID, chatID))
}

func (t *InMemoryMTProtoTransport) ForwardMessage(ctx context.Context, fromChatID, messageID, toChatID string) (MTProtoMessage, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return MTProtoMessage{}, err
	}
	var src *MTProtoMessage
	for i := range t.messages[fromChatID] {
		if t.messages[fromChatID][i].MessageID == messageID {
			src = &t.messages[fromChatID][i]
			break
		}
	}
	if src == nil {
		return MTProtoMessage{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("source message %s not found", messageID))
	}
	t.seq++
	var mediaCopy []domain.MediaRef
	if len(src.Media) > 0 {
		mediaCopy = make([]domain.MediaRef, len(src.Media))
		for i, m := range src.Media {
			mediaCopy[i] = m.Clone()
		}
	}
	fwd := MTProtoMessage{
		MessageID:  strconv.FormatInt(t.seq, 10),
		ChatID:     toChatID,
		SenderID:   t.me.ID,
		SenderName: t.me.displayName(),
		Kind:       src.Kind,
		Text:       src.Text,
		Media:      mediaCopy,
		IsOutgoing: true,
		Timestamp:  time.Now().UTC(),
	}
	t.messages[toChatID] = append(t.messages[toChatID], fwd)
	return fwd, nil
}

func (t *InMemoryMTProtoTransport) GetHistory(ctx context.Context, chatID string, limit int32, beforeID string) ([]MTProtoMessage, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if err := t.checkReadyLocked(); err != nil {
		return nil, err
	}
	list := slices.Clone(t.messages[chatID])
	if beforeID != "" {
		filtered := make([]MTProtoMessage, 0, len(list))
		for _, m := range list {
			if m.MessageID == beforeID {
				break
			}
			filtered = append(filtered, m)
		}
		list = filtered
	}
	if limit > 0 && int32(len(list)) > limit {
		list = list[len(list)-int(limit):]
	}
	return list, nil
}

func (t *InMemoryMTProtoTransport) MarkRead(ctx context.Context, chatID, maxMessageID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return err
	}
	if d, ok := t.dialogs[chatID]; ok {
		d.UnreadCount = 0
		t.dialogs[chatID] = d
	}
	return nil
}

func (t *InMemoryMTProtoTransport) GetDialogs(ctx context.Context) ([]MTProtoDialog, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if err := t.checkReadyLocked(); err != nil {
		return nil, err
	}
	out := make([]MTProtoDialog, 0, len(t.dialogs))
	for _, d := range t.dialogs {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b MTProtoDialog) int { return strings.Compare(a.ChatID, b.ChatID) })
	return out, nil
}

func (t *InMemoryMTProtoTransport) GetContacts(ctx context.Context) ([]MTProtoUser, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if err := t.checkReadyLocked(); err != nil {
		return nil, err
	}
	out := make([]MTProtoUser, 0, len(t.contacts))
	for _, u := range t.contacts {
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b MTProtoUser) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (t *InMemoryMTProtoTransport) GetChat(ctx context.Context, chatID string) (MTProtoChat, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if err := t.checkReadyLocked(); err != nil {
		return MTProtoChat{}, err
	}
	c, ok := t.chats[chatID]
	if !ok {
		return MTProtoChat{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("chat %s not found", chatID))
	}
	return c, nil
}

func (t *InMemoryMTProtoTransport) GetChatMembers(ctx context.Context, chatID string) ([]MTProtoMember, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if err := t.checkReadyLocked(); err != nil {
		return nil, err
	}
	if _, ok := t.chats[chatID]; !ok {
		return nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("chat %s not found", chatID))
	}
	out := make([]MTProtoMember, 0, len(t.members[chatID]))
	for _, m := range t.members[chatID] {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b MTProtoMember) int { return strings.Compare(a.MemberID, b.MemberID) })
	return out, nil
}

func (t *InMemoryMTProtoTransport) AddChatMembers(ctx context.Context, chatID string, userIDs []string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return err
	}
	chat, ok := t.chats[chatID]
	if !ok {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("chat %s not found", chatID))
	}
	if t.members[chatID] == nil {
		t.members[chatID] = make(map[string]MTProtoMember)
	}
	for _, uid := range userIDs {
		name := uid
		if u, ok := t.contacts[uid]; ok {
			name = u.displayName()
		}
		t.members[chatID][uid] = MTProtoMember{MemberID: uid, Name: name, Role: "member"}
	}
	chat.MemberCount = int32(len(t.members[chatID]))
	t.chats[chatID] = chat
	return nil
}

func (t *InMemoryMTProtoTransport) RemoveChatMembers(ctx context.Context, chatID string, userIDs []string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return err
	}
	chat, ok := t.chats[chatID]
	if !ok {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("chat %s not found", chatID))
	}
	for _, uid := range userIDs {
		delete(t.members[chatID], uid)
	}
	chat.MemberCount = int32(len(t.members[chatID]))
	t.chats[chatID] = chat
	return nil
}

func (t *InMemoryMTProtoTransport) SetChatTitle(ctx context.Context, chatID, title string) (MTProtoChat, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return MTProtoChat{}, err
	}
	chat, ok := t.chats[chatID]
	if !ok {
		return MTProtoChat{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("chat %s not found", chatID))
	}
	chat.Title = title
	t.chats[chatID] = chat
	return chat, nil
}

func (t *InMemoryMTProtoTransport) SetChatAbout(ctx context.Context, chatID, about string) (MTProtoChat, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return MTProtoChat{}, err
	}
	chat, ok := t.chats[chatID]
	if !ok {
		return MTProtoChat{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("chat %s not found", chatID))
	}
	chat.About = about
	t.chats[chatID] = chat
	return chat, nil
}

func (t *InMemoryMTProtoTransport) RestrictMember(ctx context.Context, chatID, memberID string, kind domain.MemberRestrictionKind, duration time.Duration) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return err
	}
	members, ok := t.members[chatID]
	if !ok {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("chat %s not found", chatID))
	}
	m, ok := members[memberID]
	if !ok && kind != domain.MemberRestrictionKindUnban {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("member %s not found in chat %s", memberID, chatID))
	}
	switch kind {
	case domain.MemberRestrictionKindMute:
		m.Muted = true
		members[memberID] = m
	case domain.MemberRestrictionKindUnmute:
		m.Muted = false
		members[memberID] = m
	case domain.MemberRestrictionKindBan, domain.MemberRestrictionKindKick:
		delete(members, memberID)
	case domain.MemberRestrictionKindUnban:
		// Lift ban cleanly.
	default:
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported restriction %q", kind))
	}
	return nil
}

func (t *InMemoryMTProtoTransport) PinMessage(ctx context.Context, chatID, messageID string, pinned bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return err
	}
	if t.pinned[chatID] == nil {
		t.pinned[chatID] = make(map[string]bool)
	}
	t.pinned[chatID][messageID] = pinned
	return nil
}

func (t *InMemoryMTProtoTransport) SendReaction(ctx context.Context, chatID, messageID, emoji string, active bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.checkReadyLocked()
}

func (t *InMemoryMTProtoTransport) GetComments(ctx context.Context, channelID, postID string) ([]MTProtoMessage, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if err := t.checkReadyLocked(); err != nil {
		return nil, err
	}
	return slices.Clone(t.comments[channelID+":"+postID]), nil
}

func (t *InMemoryMTProtoTransport) ReplyComment(ctx context.Context, channelID, postID, text string) (MTProtoMessage, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return MTProtoMessage{}, err
	}
	t.seq++
	msg := MTProtoMessage{
		MessageID:        strconv.FormatInt(t.seq, 10),
		ChatID:           channelID,
		SenderID:         t.me.ID,
		SenderName:       t.me.displayName(),
		Text:             text,
		ReplyToMessageID: postID,
		IsOutgoing:       true,
		Timestamp:        time.Now().UTC(),
	}
	key := channelID + ":" + postID
	t.comments[key] = append(t.comments[key], msg)
	return msg, nil
}

func (t *InMemoryMTProtoTransport) DeleteComment(ctx context.Context, channelID, commentID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return err
	}
	for key, list := range t.comments {
		if !strings.HasPrefix(key, channelID+":") {
			continue
		}
		for i := range list {
			if list[i].MessageID == commentID {
				t.comments[key] = append(list[:i], list[i+1:]...)
				return nil
			}
		}
	}
	return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("comment %s not found", commentID))
}

func (t *InMemoryMTProtoTransport) UploadMedia(ctx context.Context, filename, mimeType string, data []byte) (MTProtoMedia, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkReadyLocked(); err != nil {
		return MTProtoMedia{}, err
	}
	if len(data) == 0 {
		return MTProtoMedia{}, domain.WrapError(domain.ErrInvalidArgument, "media payload must not be empty")
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	t.seq++
	mediaID := fmt.Sprintf("mt-media-%d", t.seq)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	meta := MTProtoMedia{
		MediaID:   mediaID,
		Filename:  filename,
		MimeType:  mimeType,
		SizeBytes: int64(len(data)),
		SHA256:    digest,
	}
	t.media[mediaID] = struct {
		meta MTProtoMedia
		data []byte
	}{meta: meta, data: slices.Clone(data)}
	return meta, nil
}

func (t *InMemoryMTProtoTransport) DownloadMedia(ctx context.Context, mediaID string) (MTProtoMedia, []byte, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if err := t.checkReadyLocked(); err != nil {
		return MTProtoMedia{}, nil, err
	}
	item, ok := t.media[mediaID]
	if !ok {
		return MTProtoMedia{}, nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("media %q not found", mediaID))
	}
	return item.meta, slices.Clone(item.data), nil
}

func (t *InMemoryMTProtoTransport) GetAccountMetrics(ctx context.Context) (map[string]float64, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if err := t.checkReadyLocked(); err != nil {
		return nil, err
	}
	var totalMsgs float64
	for _, list := range t.messages {
		totalMsgs += float64(len(list))
	}
	return map[string]float64{
		"dialogs":  float64(len(t.dialogs)),
		"contacts": float64(len(t.contacts)),
		"messages": totalMsgs,
	}, nil
}

func (t *InMemoryMTProtoTransport) GetContentMetrics(ctx context.Context, contentID string) (map[string]float64, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if err := t.checkReadyLocked(); err != nil {
		return nil, err
	}
	var comments float64
	for k, list := range t.comments {
		if k == contentID || strings.HasSuffix(k, ":"+contentID) {
			comments += float64(len(list))
		}
	}
	return map[string]float64{
		"views":    1,
		"comments": comments,
	}, nil
}

// -----------------------------------------------------------------------------
// JSONBridgeMTProtoTransport (pure-Go HTTP JSON bridge transport)
// -----------------------------------------------------------------------------

// JSONBridgeMTProtoTransport communicates with an external MTProto JSON bridge
// over HTTP using standard library net/http (zero CGO, zero env vars).
type JSONBridgeMTProtoTransport struct {
	baseURL string
	client  *http.Client
}

var _ MTProtoTransport = (*JSONBridgeMTProtoTransport)(nil)

const maxBridgeResponseBytes = 64 << 20

// NewJSONBridgeMTProtoTransport constructs a JSONBridgeMTProtoTransport.
func NewJSONBridgeMTProtoTransport(baseURL string, client *http.Client) *JSONBridgeMTProtoTransport {
	if client == nil {
		client = newDefaultHTTPClient()
	} else if client.Transport == nil {
		cloned := *client
		cloned.Transport = newDefaultHTTPClient().Transport
		client = &cloned
	}
	return &JSONBridgeMTProtoTransport{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
	}
}

func (j *JSONBridgeMTProtoTransport) rpc(ctx context.Context, method string, in, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	b, err := json.Marshal(in)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal mtproto bridge %s: %v", method, err))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.baseURL+"/"+method, bytes.NewReader(b))
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build mtproto bridge %s: %v", method, err))
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := j.client.Do(req)
	if err != nil {
		return wrapTransportError("mtproto bridge "+method, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBridgeResponseBytes+1))
	if err != nil {
		return wrapTransportError("read mtproto bridge "+method, err)
	}
	if int64(len(raw)) > maxBridgeResponseBytes {
		return domain.WrapError(domain.ErrPayloadTooLarge, fmt.Sprintf("mtproto bridge %s response exceeds 64 MiB limit", method))
	}
	if resp.StatusCode >= 400 {
		var env tgEnvelope
		_ = json.Unmarshal(raw, &env)
		return mapTelegramError(resp.StatusCode, resp.Header, &env)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode mtproto bridge %s response: %v", method, err), domain.WithRetryable(true, 0))
		}
	}
	return nil
}

func (j *JSONBridgeMTProtoTransport) Connect(ctx context.Context, apiID int64, apiHash, sessionData string) error {
	return j.rpc(ctx, "connect", map[string]any{"api_id": apiID, "api_hash": apiHash, "session_data": sessionData}, nil)
}
func (j *JSONBridgeMTProtoTransport) Disconnect(ctx context.Context) error {
	return j.rpc(ctx, "disconnect", map[string]any{}, nil)
}
func (j *JSONBridgeMTProtoTransport) IsAuthorized(ctx context.Context) (bool, *MTProtoUser, error) {
	var res struct {
		Authorized bool         `json:"authorized"`
		User       *MTProtoUser `json:"user,omitempty"`
	}
	if err := j.rpc(ctx, "is_authorized", map[string]any{}, &res); err != nil {
		return false, nil, err
	}
	return res.Authorized, res.User, nil
}
func (j *JSONBridgeMTProtoTransport) SendCode(ctx context.Context, phone string) (string, error) {
	var res struct {
		PhoneCodeHash string `json:"phone_code_hash"`
	}
	if err := j.rpc(ctx, "send_code", map[string]any{"phone": phone}, &res); err != nil {
		return "", err
	}
	return res.PhoneCodeHash, nil
}
func (j *JSONBridgeMTProtoTransport) SignIn(ctx context.Context, phone, phoneCodeHash, code string) (*MTProtoSignInResult, error) {
	var res MTProtoSignInResult
	if err := j.rpc(ctx, "sign_in", map[string]any{"phone": phone, "phone_code_hash": phoneCodeHash, "code": code}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}
func (j *JSONBridgeMTProtoTransport) CheckPassword(ctx context.Context, password string) (*MTProtoUser, string, error) {
	var res struct {
		User        *MTProtoUser `json:"user"`
		SessionData string       `json:"session_data"`
	}
	if err := j.rpc(ctx, "check_password", map[string]any{"password": password}, &res); err != nil {
		return nil, "", err
	}
	return res.User, res.SessionData, nil
}
func (j *JSONBridgeMTProtoTransport) Logout(ctx context.Context) error {
	return j.rpc(ctx, "logout", map[string]any{}, nil)
}
func (j *JSONBridgeMTProtoTransport) ExportSession(ctx context.Context) (string, error) {
	var res struct {
		SessionData string `json:"session_data"`
	}
	if err := j.rpc(ctx, "export_session", map[string]any{}, &res); err != nil {
		return "", err
	}
	return res.SessionData, nil
}
func (j *JSONBridgeMTProtoTransport) SendMessage(ctx context.Context, req MTProtoSendRequest) (MTProtoMessage, error) {
	var out MTProtoMessage
	return out, j.rpc(ctx, "send_message", req, &out)
}
func (j *JSONBridgeMTProtoTransport) EditMessage(ctx context.Context, chatID, messageID, text string) (MTProtoMessage, error) {
	var out MTProtoMessage
	return out, j.rpc(ctx, "edit_message", map[string]any{"chat_id": chatID, "message_id": messageID, "text": text}, &out)
}
func (j *JSONBridgeMTProtoTransport) DeleteMessage(ctx context.Context, chatID, messageID string) error {
	return j.rpc(ctx, "delete_message", map[string]any{"chat_id": chatID, "message_id": messageID}, nil)
}
func (j *JSONBridgeMTProtoTransport) ForwardMessage(ctx context.Context, fromChatID, messageID, toChatID string) (MTProtoMessage, error) {
	var out MTProtoMessage
	return out, j.rpc(ctx, "forward_message", map[string]any{"from_chat_id": fromChatID, "message_id": messageID, "to_chat_id": toChatID}, &out)
}
func (j *JSONBridgeMTProtoTransport) GetHistory(ctx context.Context, chatID string, limit int32, beforeID string) ([]MTProtoMessage, error) {
	var out []MTProtoMessage
	return out, j.rpc(ctx, "get_history", map[string]any{"chat_id": chatID, "limit": limit, "before_id": beforeID}, &out)
}
func (j *JSONBridgeMTProtoTransport) MarkRead(ctx context.Context, chatID, maxMessageID string) error {
	return j.rpc(ctx, "mark_read", map[string]any{"chat_id": chatID, "max_message_id": maxMessageID}, nil)
}
func (j *JSONBridgeMTProtoTransport) GetDialogs(ctx context.Context) ([]MTProtoDialog, error) {
	var out []MTProtoDialog
	return out, j.rpc(ctx, "get_dialogs", map[string]any{}, &out)
}
func (j *JSONBridgeMTProtoTransport) GetContacts(ctx context.Context) ([]MTProtoUser, error) {
	var out []MTProtoUser
	return out, j.rpc(ctx, "get_contacts", map[string]any{}, &out)
}
func (j *JSONBridgeMTProtoTransport) GetChat(ctx context.Context, chatID string) (MTProtoChat, error) {
	var out MTProtoChat
	return out, j.rpc(ctx, "get_chat", map[string]any{"chat_id": chatID}, &out)
}
func (j *JSONBridgeMTProtoTransport) GetChatMembers(ctx context.Context, chatID string) ([]MTProtoMember, error) {
	var out []MTProtoMember
	return out, j.rpc(ctx, "get_chat_members", map[string]any{"chat_id": chatID}, &out)
}
func (j *JSONBridgeMTProtoTransport) AddChatMembers(ctx context.Context, chatID string, userIDs []string) error {
	return j.rpc(ctx, "add_chat_members", map[string]any{"chat_id": chatID, "user_ids": userIDs}, nil)
}
func (j *JSONBridgeMTProtoTransport) RemoveChatMembers(ctx context.Context, chatID string, userIDs []string) error {
	return j.rpc(ctx, "remove_chat_members", map[string]any{"chat_id": chatID, "user_ids": userIDs}, nil)
}
func (j *JSONBridgeMTProtoTransport) SetChatTitle(ctx context.Context, chatID, title string) (MTProtoChat, error) {
	var out MTProtoChat
	return out, j.rpc(ctx, "set_chat_title", map[string]any{"chat_id": chatID, "title": title}, &out)
}
func (j *JSONBridgeMTProtoTransport) SetChatAbout(ctx context.Context, chatID, about string) (MTProtoChat, error) {
	var out MTProtoChat
	return out, j.rpc(ctx, "set_chat_about", map[string]any{"chat_id": chatID, "about": about}, &out)
}
func (j *JSONBridgeMTProtoTransport) RestrictMember(ctx context.Context, chatID, memberID string, kind domain.MemberRestrictionKind, duration time.Duration) error {
	return j.rpc(ctx, "restrict_member", map[string]any{"chat_id": chatID, "member_id": memberID, "restriction": kind, "duration_ms": duration.Milliseconds()}, nil)
}
func (j *JSONBridgeMTProtoTransport) PinMessage(ctx context.Context, chatID, messageID string, pinned bool) error {
	return j.rpc(ctx, "pin_message", map[string]any{"chat_id": chatID, "message_id": messageID, "pinned": pinned}, nil)
}
func (j *JSONBridgeMTProtoTransport) SendReaction(ctx context.Context, chatID, messageID, emoji string, active bool) error {
	return j.rpc(ctx, "send_reaction", map[string]any{"chat_id": chatID, "message_id": messageID, "emoji": emoji, "active": active}, nil)
}
func (j *JSONBridgeMTProtoTransport) GetComments(ctx context.Context, channelID, postID string) ([]MTProtoMessage, error) {
	var out []MTProtoMessage
	return out, j.rpc(ctx, "get_comments", map[string]any{"channel_id": channelID, "post_id": postID}, &out)
}
func (j *JSONBridgeMTProtoTransport) ReplyComment(ctx context.Context, channelID, postID, text string) (MTProtoMessage, error) {
	var out MTProtoMessage
	return out, j.rpc(ctx, "reply_comment", map[string]any{"channel_id": channelID, "post_id": postID, "text": text}, &out)
}
func (j *JSONBridgeMTProtoTransport) DeleteComment(ctx context.Context, channelID, commentID string) error {
	return j.rpc(ctx, "delete_comment", map[string]any{"channel_id": channelID, "comment_id": commentID}, nil)
}
func (j *JSONBridgeMTProtoTransport) UploadMedia(ctx context.Context, filename, mimeType string, data []byte) (MTProtoMedia, error) {
	var out MTProtoMedia
	return out, j.rpc(ctx, "upload_media", map[string]any{
		"filename":    filename,
		"mime_type":   mimeType,
		"data_base64": base64.StdEncoding.EncodeToString(data),
	}, &out)
}
func (j *JSONBridgeMTProtoTransport) DownloadMedia(ctx context.Context, mediaID string) (MTProtoMedia, []byte, error) {
	var resp struct {
		Meta       MTProtoMedia `json:"meta"`
		DataBase64 string       `json:"data_base64"`
	}
	if err := j.rpc(ctx, "download_media", map[string]any{"media_id": mediaID}, &resp); err != nil {
		return MTProtoMedia{}, nil, err
	}
	data, err := base64.StdEncoding.DecodeString(resp.DataBase64)
	if err != nil {
		return MTProtoMedia{}, nil, domain.WrapError(domain.ErrUpstreamTemporary, "invalid base64 media payload from MTProto bridge")
	}
	return resp.Meta, data, nil
}
func (j *JSONBridgeMTProtoTransport) GetAccountMetrics(ctx context.Context) (map[string]float64, error) {
	var out map[string]float64
	return out, j.rpc(ctx, "get_account_metrics", map[string]any{}, &out)
}
func (j *JSONBridgeMTProtoTransport) GetContentMetrics(ctx context.Context, contentID string) (map[string]float64, error) {
	var out map[string]float64
	return out, j.rpc(ctx, "get_content_metrics", map[string]any{"content_id": contentID}, &out)
}
