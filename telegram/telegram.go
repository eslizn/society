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
	"net/http"
	"strings"
	"time"
)

const DefaultBaseURL = "https://api.telegram.org"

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
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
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
	ID int64 `json:"id"`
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
	Document            *File          `json:"document"`
	Photo               []File         `json:"photo"`
	Video               *File          `json:"video"`
	Audio               *File          `json:"audio"`
	MediaGroupID        string         `json:"media_group_id"`
	HasProtectedContent bool           `json:"has_protected_content"`
	ForwardOrigin       *MessageOrigin `json:"forward_origin"`
}

type Update struct {
	UpdateID int64    `json:"update_id"`
	Message  *Message `json:"message"`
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
		"allowed_updates": []string{"message"},
	}, nil)
}

func (c *Client) DeleteWebhook(ctx context.Context, token string) error {
	return c.call(ctx, token, "deleteWebhook", map[string]any{
		"drop_pending_updates": false,
	}, nil)
}

func (c *Client) GetChat(ctx context.Context, token string, chatID int64) (Chat, error) {
	var chat Chat
	err := c.call(ctx, token, "getChat", map[string]any{"chat_id": chatID}, &chat)

	return chat, err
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
	payload := replyPayload(map[string]any{
		"chat_id": chatID,
		"text":    text,
	}, replyTo, silent)

	return c.call(ctx, token, "sendMessage", payload, nil)
}
