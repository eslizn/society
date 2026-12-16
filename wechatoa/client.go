// Package wechatoa implements a minimal, stdlib-only WeChat Official Account
// API client with singleflight access_token caching, permanent material upload,
// draft box & free-publish calls, 48-hour customer service messaging, and
// webhook signature/AES-CBC helpers.
package wechatoa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	DefaultBaseURL = "https://api.weixin.qq.com"

	// Common WeChat Official Account API error codes.
	ErrCodeInvalidCredential = 40001
	ErrCodeInvalidAppID      = 40013
	ErrCodeInvalidSecret     = 40125
	ErrCodeExpiredToken      = 42001
	ErrCodeQuotaExceeded     = 45009
	ErrCodeFreqLimit         = 45011
	ErrCodeAPIUnauthorized   = 48001
	ErrCodeOutOf48hWindow    = 45015
)

// APIError represents an explicit non-zero errcode returned by WeChat API.
type APIError struct {
	Code    int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("wechat api error %d: %s", e.Code, e.Message)
}

func IsTokenError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}

	return apiErr.Code == ErrCodeInvalidCredential || apiErr.Code == ErrCodeExpiredToken
}

func IsAuthCredentialError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}

	return apiErr.Code == ErrCodeInvalidAppID || apiErr.Code == ErrCodeInvalidSecret
}

func IsRateLimitError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}

	return apiErr.Code == ErrCodeQuotaExceeded || apiErr.Code == ErrCodeFreqLimit
}

func IsExplicit(err error) bool {
	var apiErr *APIError

	return errors.As(err, &apiErr)
}

type cachedToken struct {
	token     string
	expiresAt time.Time
}

type tokenFlight struct {
	done  chan struct{}
	token string
	err   error
}

// Client calls WeChat Official Account APIs with per-AppID singleflight token
// caching so concurrent requests never invalidate each other's access_token.
type Client struct {
	BaseURL string
	HTTP    *http.Client

	mu      sync.Mutex
	tokens  map[string]cachedToken
	flights map[string]*tokenFlight
}

func New() *Client {
	return &Client{
		BaseURL: DefaultBaseURL,
		HTTP: &http.Client{
			Timeout: 20 * time.Second,
		},
		tokens:  map[string]cachedToken{},
		flights: map[string]*tokenFlight{},
	}
}

func (c *Client) baseURL() string {
	if strings.TrimSpace(c.BaseURL) == "" {
		return DefaultBaseURL
	}

	return strings.TrimRight(c.BaseURL, "/")
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}

	return &http.Client{Timeout: 20 * time.Second}
}

func (c *Client) ensureMapsLocked() {
	if c.tokens == nil {
		c.tokens = map[string]cachedToken{}
	}
	if c.flights == nil {
		c.flights = map[string]*tokenFlight{}
	}
}

// InvalidateToken evicts a cached access_token for appID (for example, after
// WeChat returns errcode 40001/42001).
func (c *Client) InvalidateToken(appID string) {
	c.mu.Lock()
	delete(c.tokens, appID)
	c.mu.Unlock()
}

// AccessToken returns a valid cached access_token for (appID, appSecret) or
// fetches a fresh one under a per-AppID singleflight guard, refreshing 5
// minutes before expiration.
func (c *Client) AccessToken(ctx context.Context, appID, appSecret string) (string, error) {
	return c.accessToken(ctx, appID, appSecret, false)
}

// VerifyCredentials forces a fresh access_token exchange to confirm AppID and
// AppSecret are valid.
func (c *Client) VerifyCredentials(ctx context.Context, appID, appSecret string) (string, error) {
	return c.accessToken(ctx, appID, appSecret, true)
}

func (c *Client) accessToken(ctx context.Context, appID, appSecret string, forceRefresh bool) (string, error) {
	appID = strings.TrimSpace(appID)
	appSecret = strings.TrimSpace(appSecret)
	if appID == "" || appSecret == "" {
		return "", &APIError{Code: ErrCodeInvalidAppID, Message: "missing app_id or app_secret"}
	}

	now := time.Now()
	c.mu.Lock()
	c.ensureMapsLocked()
	if !forceRefresh {
		if entry, ok := c.tokens[appID]; ok && entry.expiresAt.After(now.Add(5*time.Minute)) {
			c.mu.Unlock()
			return entry.token, nil
		}
	}
	if flight, ok := c.flights[appID]; ok {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-flight.done:
			return flight.token, flight.err
		}
	}

	flight := &tokenFlight{done: make(chan struct{})}
	c.flights[appID] = flight
	c.mu.Unlock()

	token, ttl, err := c.fetchAccessToken(ctx, appID, appSecret)

	c.mu.Lock()
	if err == nil && token != "" {
		if ttl <= 0 {
			ttl = 7200
		}
		c.tokens[appID] = cachedToken{
			token:     token,
			expiresAt: time.Now().Add(time.Duration(ttl) * time.Second),
		}
	}
	flight.token = token
	flight.err = err
	close(flight.done)
	delete(c.flights, appID)
	c.mu.Unlock()

	return token, err
}

func (c *Client) fetchAccessToken(ctx context.Context, appID, appSecret string) (string, int, error) {
	q := url.Values{}
	q.Set("grant_type", "client_credential")
	q.Set("appid", appID)
	q.Set("secret", appSecret)

	endpoint := c.baseURL() + "/cgi-bin/token?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", 0, fmt.Errorf("wechat token: build request")
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("wechat token: request failed")
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", 0, fmt.Errorf("wechat token: read response")
	}

	var parsed struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", 0, fmt.Errorf("wechat token: unexpected response")
	}
	if parsed.ErrCode != 0 {
		return "", 0, &APIError{Code: parsed.ErrCode, Message: parsed.ErrMsg}
	}
	if parsed.AccessToken == "" {
		return "", 0, fmt.Errorf("wechat token: empty access_token")
	}

	return parsed.AccessToken, parsed.ExpiresIn, nil
}

type apiStatus struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

func (c *Client) postJSON(ctx context.Context, path, accessToken string, payload any, out any) error {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("wechat %s: encode payload: %w", path, err)
	}

	endpoint := c.baseURL() + path + "?access_token=" + url.QueryEscape(accessToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("wechat %s: build request", path)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("wechat %s: request failed", path)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return fmt.Errorf("wechat %s: read response", path)
	}

	var status apiStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		return fmt.Errorf("wechat %s: unexpected response", path)
	}
	if status.ErrCode != 0 {
		return &APIError{Code: status.ErrCode, Message: status.ErrMsg}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("wechat %s: decode response: %w", path, err)
		}
	}

	return nil
}

// MaterialResult holds the permanent media_id and optional URL returned by
// WeChat material/add_material.
type MaterialResult struct {
	MediaID string `json:"media_id"`
	URL     string `json:"url"`
}

// UploadPermanentMaterial uploads a permanent image/thumb/voice asset used as
// article cover (thumb_media_id) or permanent library asset.
func (c *Client) UploadPermanentMaterial(ctx context.Context, accessToken, mediaType, filename string, data []byte) (MaterialResult, error) {
	if strings.TrimSpace(mediaType) == "" {
		mediaType = "image"
	}
	if strings.TrimSpace(filename) == "" {
		filename = "cover.jpg"
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("media", filename)
	if err != nil {
		return MaterialResult{}, err
	}
	if _, err := part.Write(data); err != nil {
		return MaterialResult{}, err
	}
	if err := mw.Close(); err != nil {
		return MaterialResult{}, err
	}

	q := url.Values{}
	q.Set("access_token", accessToken)
	q.Set("type", mediaType)
	endpoint := c.baseURL() + "/cgi-bin/material/add_material?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return MaterialResult{}, fmt.Errorf("wechat add_material: build request")
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return MaterialResult{}, fmt.Errorf("wechat add_material: request failed")
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return MaterialResult{}, fmt.Errorf("wechat add_material: read response")
	}

	var status apiStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		return MaterialResult{}, fmt.Errorf("wechat add_material: unexpected response")
	}
	if status.ErrCode != 0 {
		return MaterialResult{}, &APIError{Code: status.ErrCode, Message: status.ErrMsg}
	}

	var out MaterialResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return MaterialResult{}, fmt.Errorf("wechat add_material: decode response: %w", err)
	}

	return out, nil
}

// UploadArticleImage uploads an inline image for use inside WeChat article HTML
// (cgi-bin/media/uploadimg) and returns its mmbiz URL.
func (c *Client) UploadArticleImage(ctx context.Context, accessToken, filename string, data []byte) (string, error) {
	if strings.TrimSpace(filename) == "" {
		filename = "image.jpg"
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("media", filename)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(data); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	endpoint := c.baseURL() + "/cgi-bin/media/uploadimg?access_token=" + url.QueryEscape(accessToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return "", fmt.Errorf("wechat uploadimg: build request")
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("wechat uploadimg: request failed")
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", fmt.Errorf("wechat uploadimg: read response")
	}

	var parsed struct {
		URL     string `json:"url"`
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("wechat uploadimg: unexpected response")
	}
	if parsed.ErrCode != 0 {
		return "", &APIError{Code: parsed.ErrCode, Message: parsed.ErrMsg}
	}

	return parsed.URL, nil
}

// DraftArticle matches one entry in WeChat cgi-bin/draft/add.
type DraftArticle struct {
	Title              string `json:"title"`
	Author             string `json:"author,omitempty"`
	Digest             string `json:"digest,omitempty"`
	Content            string `json:"content"`
	ContentSourceURL   string `json:"content_source_url,omitempty"`
	ThumbMediaID       string `json:"thumb_media_id,omitempty"`
	NeedOpenComment    int    `json:"need_open_comment,omitempty"`
	OnlyFansCanComment int    `json:"only_fans_can_comment,omitempty"`
}

// AddDraft creates a new draft in the Official Account Draft Box and returns
// its draft media_id.
func (c *Client) AddDraft(ctx context.Context, accessToken string, article DraftArticle) (string, error) {
	var out struct {
		MediaID string `json:"media_id"`
	}
	err := c.postJSON(ctx, "/cgi-bin/draft/add", accessToken, map[string]any{
		"articles": []DraftArticle{article},
	}, &out)

	return out.MediaID, err
}

// SubmitFreePublish publishes a Draft Box item via cgi-bin/freepublish/submit
// and returns the asynchronous publish_id.
func (c *Client) SubmitFreePublish(ctx context.Context, accessToken, draftMediaID string) (string, error) {
	var out struct {
		PublishID json.RawMessage `json:"publish_id"`
	}
	if err := c.postJSON(ctx, "/cgi-bin/freepublish/submit", accessToken, map[string]any{
		"media_id": draftMediaID,
	}, &out); err != nil {
		return "", err
	}

	id := strings.Trim(strings.TrimSpace(string(out.PublishID)), `"`)

	return id, nil
}

// SendCustomText sends a 48-hour customer service text message to an OpenID.
func (c *Client) SendCustomText(ctx context.Context, accessToken, openID, text string) error {
	return c.postJSON(ctx, "/cgi-bin/message/custom/send", accessToken, map[string]any{
		"touser":  openID,
		"msgtype": "text",
		"text":    map[string]string{"content": text},
	}, nil)
}

// UserCumulateItem holds one day's cumulative follower count from datacube/getusercumulate.
type UserCumulateItem struct {
	RefDate      string `json:"ref_date"`
	CumulateUser int64  `json:"cumulate_user"`
}

// GetUserCumulate queries cumulative Official Account follower statistics for [beginDate, endDate] (YYYY-MM-DD).
func (c *Client) GetUserCumulate(ctx context.Context, accessToken, beginDate, endDate string) ([]UserCumulateItem, error) {
	var out struct {
		List []UserCumulateItem `json:"list"`
	}
	err := c.postJSON(ctx, "/datacube/getusercumulate", accessToken, map[string]string{
		"begin_date": beginDate,
		"end_date":   endDate,
	}, &out)

	return out.List, err
}
