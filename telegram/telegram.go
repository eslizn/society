// Package telegram is a minimal client for the Telegram Bot API. It only
// sends and receives metadata: file contents stay on Telegram's servers and
// are referenced by file_id, never downloaded through this client.
package telegram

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
	"time"
)

const (
	DefaultBaseURL               = "https://api.telegram.org"
	CurrentWebhookUpdatesVersion = 2
)

// Client calls the Bot API. The zero value is usable via New.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func New() *Client {
	return &Client{
		BaseURL: DefaultBaseURL,
		HTTP: &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: noRedirect,
		},
	}
}

// APIError is a rejection the Bot API returned explicitly (ok=false). Its
// message never contains the bot token or the request URL.
type APIError struct {
	Code        int
	Description string
	RetryAfter  int
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram api error %d: %s", e.Code, e.Description)
}

// IsExplicit reports whether err is a definitive Bot API rejection, as
// opposed to a transport failure whose outcome is unknown.
func IsExplicit(err error) bool {
	var target *APIError

	return errors.As(err, &target)
}

func IsRateLimit(err error) bool {
	var target *APIError

	return errors.As(err, &target) && target.Code == 429
}

func RetryAfter(err error) time.Duration {
	var target *APIError
	if !errors.As(err, &target) || target.RetryAfter <= 0 {
		return time.Second
	}

	return time.Duration(target.RetryAfter) * time.Second
}

type BotInfo struct {
	ID                      int64  `json:"id"`
	Username                string `json:"username"`
	FirstName               string `json:"first_name"`
	CanJoinGroups           bool   `json:"can_join_groups"`
	CanReadAllGroupMessages bool   `json:"can_read_all_group_messages"`
}

type Chat struct {
	ID                  int64  `json:"id"`
	Type                string `json:"type"`
	Username            string `json:"username"`
	Title               string `json:"title"`
	HasProtectedContent bool   `json:"has_protected_content"`
}

type File struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id"`
}

type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

func (u User) DisplayName() string {
	full := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if full != "" {
		return full
	}
	if u.Username != "" {
		return "@" + u.Username
	}

	return fmt.Sprintf("User %d", u.ID)
}

type ChatMember struct {
	Status             string `json:"status"`
	User               User   `json:"user"`
	CanPostMessages    bool   `json:"can_post_messages"`
	CanDeleteMessages  bool   `json:"can_delete_messages"`
	CanRestrictMembers bool   `json:"can_restrict_members"`
	CanPinMessages     bool   `json:"can_pin_messages"`
	CanSendMessages    *bool  `json:"can_send_messages"`
	CanSendDocuments   *bool  `json:"can_send_documents"`
	CanSendPhotos      *bool  `json:"can_send_photos"`
	CanSendVideos      *bool  `json:"can_send_videos"`
	CanSendAudios      *bool  `json:"can_send_audios"`
}

type ChatMemberUpdated struct {
	Chat          Chat       `json:"chat"`
	From          User       `json:"from"`
	OldChatMember ChatMember `json:"old_chat_member"`
	NewChatMember ChatMember `json:"new_chat_member"`
}

// MessageOrigin is the subset of Telegram's MessageOriginChannel we use to
// locate a public source message.
type MessageOrigin struct {
	Type      string `json:"type"`
	Chat      Chat   `json:"chat"`
	MessageID int64  `json:"message_id"`
}

type Message struct {
	MessageID           int64          `json:"message_id"`
	From                *User          `json:"from"`
	Chat                Chat           `json:"chat"`
	Text                string         `json:"text"`
	Caption             string         `json:"caption"`
	Document            *File          `json:"document"`
	Photo               []File         `json:"photo"`
	Video               *File          `json:"video"`
	Audio               *File          `json:"audio"`
	MediaGroupID        string         `json:"media_group_id"`
	HasProtectedContent bool           `json:"has_protected_content"`
	ForwardOrigin       *MessageOrigin `json:"forward_origin"`
	NewChatMembers      []User         `json:"new_chat_members"`
	ReplyToMessage      *Message       `json:"reply_to_message"`
}

type Update struct {
	UpdateID     int64              `json:"update_id"`
	Message      *Message           `json:"message"`
	ChannelPost  *Message           `json:"channel_post"`
	MyChatMember *ChatMemberUpdated `json:"my_chat_member"`
	ChatMember   *ChatMemberUpdated `json:"chat_member"`
}

type envelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  *struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

type messageIDResult struct {
	MessageID int64 `json:"message_id"`
}

func (c *Client) baseURL() string {
	if c.BaseURL == "" {
		return DefaultBaseURL
	}

	return strings.TrimRight(c.BaseURL, "/")
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}

	return &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: noRedirect,
	}
}

func (c *Client) call(ctx context.Context, token, method string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("telegram %s: encode request: %w", method, err)
		}
		body = bytes.NewReader(encoded)
	}

	endpoint := c.baseURL() + "/bot" + token + "/" + method
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return fmt.Errorf("telegram %s: build request", method)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		// The transport error embeds the request URL, which contains the
		// bot token, so it is deliberately not wrapped or returned.
		return fmt.Errorf("telegram %s: request failed", method)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("telegram %s: unexpected redirect", method)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("telegram %s: request failed", method)
	}

	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return fmt.Errorf("telegram %s: unexpected response", method)
	}
	if !env.OK {
		code := env.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		retryAfter := 0
		if env.Parameters != nil {
			retryAfter = env.Parameters.RetryAfter
		}

		return &APIError{Code: code, Description: env.Description, RetryAfter: retryAfter}
	}
	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("telegram %s: decode result: %w", method, err)
		}
	}

	return nil
}

func (c *Client) GetMe(ctx context.Context, token string) (BotInfo, error) {
	var info BotInfo
	err := c.call(ctx, token, "getMe", map[string]any{}, &info)

	return info, err
}

func (c *Client) SetWebhook(ctx context.Context, token, url, secretToken string) error {
	return c.call(ctx, token, "setWebhook", map[string]any{
		"url":             url,
		"secret_token":    secretToken,
		"allowed_updates": []string{"message", "channel_post", "my_chat_member", "chat_member"},
	}, nil)
}

func (c *Client) DeleteWebhook(ctx context.Context, token string) error {
	return c.call(ctx, token, "deleteWebhook", map[string]any{
		"drop_pending_updates": false,
	}, nil)
}

func (c *Client) GetChat(ctx context.Context, token string, chatID int64) (Chat, error) {
	return c.GetChatByRef(ctx, token, chatID)
}

func (c *Client) GetChatByRef(ctx context.Context, token string, chatRef any) (Chat, error) {
	var chat Chat
	err := c.call(ctx, token, "getChat", map[string]any{"chat_id": chatRef}, &chat)

	return chat, err
}

func (c *Client) GetChatMember(ctx context.Context, token string, chatID, userID int64) (ChatMember, error) {
	var member ChatMember
	err := c.call(ctx, token, "getChatMember", map[string]any{
		"chat_id": chatID,
		"user_id": userID,
	}, &member)

	return member, err
}

var sendMethods = map[string][2]string{
	"document": {"sendDocument", "document"},
	"photo":    {"sendPhoto", "photo"},
	"video":    {"sendVideo", "video"},
	"audio":    {"sendAudio", "audio"},
}

func replyPayload(base map[string]any, replyTo int64, silent bool) map[string]any {
	if replyTo != 0 {
		base["reply_parameters"] = map[string]any{"message_id": replyTo}
	}
	if silent {
		base["disable_notification"] = true
	}

	return base
}

// SendByFileID resends a file Telegram already stores, referenced by the
// file_id this bot received. Telegram does not re-upload the contents.
func (c *Client) SendByFileID(ctx context.Context, token, kind string, chatID int64, fileID string, replyTo int64, silent bool) error {
	target, ok := sendMethods[kind]
	if !ok {
		return &APIError{Code: 400, Description: "unsupported media kind"}
	}

	payload := replyPayload(map[string]any{
		"chat_id": chatID,
		target[1]: fileID,
	}, replyTo, silent)

	return c.call(ctx, token, target[0], payload, nil)
}

func (c *Client) SendMessage(ctx context.Context, token string, chatID int64, text string, replyTo int64, silent bool) error {
	_, err := c.SendMessageWithID(ctx, token, chatID, text, replyTo, silent)

	return err
}

func (c *Client) SendMessageWithID(ctx context.Context, token string, chatID int64, text string, replyTo int64, silent bool) (int64, error) {
	payload := replyPayload(map[string]any{
		"chat_id": chatID,
		"text":    text,
	}, replyTo, silent)

	var res messageIDResult
	if err := c.call(ctx, token, "sendMessage", payload, &res); err != nil {
		return 0, err
	}

	return res.MessageID, nil
}

func (c *Client) CopyMessage(ctx context.Context, token string, destChatID, fromChatID, messageID int64, silent bool) (int64, error) {
	payload := map[string]any{
		"chat_id":      destChatID,
		"from_chat_id": fromChatID,
		"message_id":   messageID,
	}
	if silent {
		payload["disable_notification"] = true
	}

	var res messageIDResult
	if err := c.call(ctx, token, "copyMessage", payload, &res); err != nil {
		return 0, err
	}

	return res.MessageID, nil
}

func (c *Client) ForwardMessage(ctx context.Context, token string, destChatID, fromChatID, messageID int64, silent bool) (int64, error) {
	payload := map[string]any{
		"chat_id":      destChatID,
		"from_chat_id": fromChatID,
		"message_id":   messageID,
	}
	if silent {
		payload["disable_notification"] = true
	}

	var res messageIDResult
	if err := c.call(ctx, token, "forwardMessage", payload, &res); err != nil {
		return 0, err
	}

	return res.MessageID, nil
}

func (c *Client) DeleteMessage(ctx context.Context, token string, chatID, messageID int64) error {
	return c.call(ctx, token, "deleteMessage", map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
	}, nil)
}

func (c *Client) uploadHTTPClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}

	return &http.Client{
		Timeout:       2 * time.Minute,
		CheckRedirect: noRedirect,
	}
}

// SendMediaStream uploads a bounded media stream through the Bot API using
// multipart/form-data. Only used for explicit reupload_media relay routes.
func (c *Client) SendMediaStream(
	ctx context.Context,
	token string,
	chatID int64,
	mediaKind string,
	filename string,
	content io.Reader,
	caption string,
	silent bool,
) (int64, error) {
	target, ok := sendMethods[mediaKind]
	if !ok {
		target = sendMethods["document"]
	}
	if strings.TrimSpace(filename) == "" {
		filename = "attachment.bin"
	}

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	contentType := mw.FormDataContentType()

	go func() {
		var writeErr error
		defer func() {
			if closeErr := mw.Close(); closeErr != nil && writeErr == nil {
				writeErr = closeErr
			}
			_ = pw.CloseWithError(writeErr)
		}()

		if err := mw.WriteField("chat_id", strconv.FormatInt(chatID, 10)); err != nil {
			writeErr = err
			return
		}
		if caption != "" {
			if err := mw.WriteField("caption", caption); err != nil {
				writeErr = err
				return
			}
		}
		if silent {
			if err := mw.WriteField("disable_notification", "true"); err != nil {
				writeErr = err
				return
			}
		}
		part, err := mw.CreateFormFile(target[1], filename)
		if err != nil {
			writeErr = err
			return
		}
		if _, err := io.Copy(part, content); err != nil {
			writeErr = err
			return
		}
	}()

	endpoint := c.baseURL() + "/bot" + token + "/" + target[0]
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, pr)
	if err != nil {
		_ = pr.Close()
		return 0, fmt.Errorf("telegram %s: build request", target[0])
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := c.uploadHTTPClient().Do(req)
	if err != nil {
		_ = pr.Close()
		return 0, fmt.Errorf("telegram %s: request failed", target[0])
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return 0, fmt.Errorf("telegram %s: unexpected redirect", target[0])
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, fmt.Errorf("telegram %s: request failed", target[0])
	}

	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return 0, fmt.Errorf("telegram %s: unexpected response", target[0])
	}
	if !env.OK {
		code := env.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		retryAfter := 0
		if env.Parameters != nil {
			retryAfter = env.Parameters.RetryAfter
		}

		return 0, &APIError{Code: code, Description: env.Description, RetryAfter: retryAfter}
	}

	var res messageIDResult
	if len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, &res); err != nil {
			return 0, fmt.Errorf("telegram %s: decode result: %w", target[0], err)
		}
	}

	return res.MessageID, nil
}
