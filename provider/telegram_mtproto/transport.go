package telegrammtproto

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/provider/internal/telegramcommon"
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
	if name := strings.TrimSpace(u.FirstName + " " + u.LastName); name != "" {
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
	ChatID      string             `json:"chat_id"`
	Kind        domain.SubjectKind `json:"kind"`
	Title       string             `json:"title"`
	UnreadCount int32              `json:"unread_count,omitempty"`
	MemberCount int32              `json:"member_count,omitempty"`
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

// MTProtoMedia describes a media object uploaded to or downloaded from MTProto.
type MTProtoMedia struct {
	MediaID   string `json:"media_id"`
	Filename  string `json:"filename,omitempty"`
	MimeType  string `json:"mime_type,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

// JSONBridgeMTProtoTransport communicates with an HTTP JSON-RPC MTProto bridge.
type JSONBridgeMTProtoTransport struct {
	baseURL string
	client  *http.Client
}

// NewJSONBridgeMTProtoTransport constructs a JSONBridgeMTProtoTransport.
func NewJSONBridgeMTProtoTransport(baseURL string, client *http.Client) *JSONBridgeMTProtoTransport {
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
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
		return providerkit.MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := providerkit.ReadBounded(resp.Body, maxBridgeResponseBytes)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		var env telegramcommon.Envelope
		_ = json.Unmarshal(raw, &env)
		return telegramcommon.MapError(resp.StatusCode, resp.Header, &env)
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
func (j *JSONBridgeMTProtoTransport) PromoteChatMember(ctx context.Context, chatID, userID string, isAdmin bool) error {
	return j.rpc(ctx, "promote_chat_member", map[string]any{"chat_id": chatID, "user_id": userID, "is_admin": isAdmin}, nil)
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
