// Package instagram provides a lightweight, testable Meta Graph API client for
// Instagram Professional (Business / Creator) accounts: OAuth2 + long-lived
// token exchange, Business Account discovery, async media container creation/
// polling/publishing, comment & DM replies, webhook verification, and insights.
package instagram

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultGraphBaseURL = "https://graph.facebook.com/v21.0"
	DefaultOAuthURL     = "https://www.facebook.com/v21.0/dialog/oauth"
)

var (
	ErrNoBusinessAccount = errors.New("no Instagram Business or Creator account is linked to your Facebook Pages; switch your Instagram account to Professional and link a Facebook Page first")
)

var DefaultScopes = []string{
	"instagram_basic",
	"instagram_content_publish",
	"instagram_manage_comments",
	"instagram_manage_insights",
	"pages_show_list",
	"pages_read_engagement",
}

type APIError struct {
	StatusCode int
	Code       int
	Subcode    int
	Type       string
	Message    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("instagram graph api (%d/%d): %s", e.StatusCode, e.Code, e.Message)
	}

	return fmt.Sprintf("instagram graph api status %d", e.StatusCode)
}

func (e *APIError) IsUnauthorized() bool {
	return e.StatusCode == http.StatusUnauthorized || e.Code == 190
}

func (e *APIError) IsRateLimited() bool {
	return e.StatusCode == http.StatusTooManyRequests || e.Code == 4 || e.Code == 17 || e.Code == 32 || e.Code == 613
}

type TokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
}

type BusinessAccount struct {
	ID                string `json:"id"`
	Username          string `json:"username"`
	Name              string `json:"name"`
	FollowersCount    int64  `json:"followers_count"`
	FollowsCount      int64  `json:"follows_count"`
	MediaCount        int64  `json:"media_count"`
	ProfilePictureURL string `json:"profile_picture_url"`
	PageID            string `json:"-"`
	PageName          string `json:"-"`
}

type ContainerStatus struct {
	ID         string `json:"id"`
	StatusCode string `json:"status_code"` // IN_PROGRESS | FINISHED | PUBLISHED | ERROR | EXPIRED
	Status     string `json:"status"`
}

type MediaItem struct {
	ID            string `json:"id"`
	Caption       string `json:"caption"`
	MediaType     string `json:"media_type"`
	Permalink     string `json:"permalink"`
	LikeCount     int64  `json:"like_count"`
	CommentsCount int64  `json:"comments_count"`
	Timestamp     string `json:"timestamp"`
}

type WebhookEvent struct {
	Kind      string // "comment" | "mention" | "direct_message"
	EventID   string
	ObjectID  string // media ID or thread ID
	SenderID  string
	Sender    string
	Text      string
	Timestamp int64
}

type Client struct {
	GraphBaseURL string
	OAuthURL     string
	AppID        string
	AppSecret    string
	HTTP         *http.Client
}

func New() *Client {
	return &Client{
		GraphBaseURL: DefaultGraphBaseURL,
		OAuthURL:     DefaultOAuthURL,
		HTTP:         &http.Client{Timeout: 25 * time.Second},
	}
}

func (c *Client) Configured() bool {
	return c != nil && strings.TrimSpace(c.AppID) != "" && strings.TrimSpace(c.AppSecret) != ""
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}

	return &http.Client{Timeout: 25 * time.Second}
}

func (c *Client) graphBase() string {
	if c != nil && strings.TrimSpace(c.GraphBaseURL) != "" {
		return strings.TrimRight(c.GraphBaseURL, "/")
	}

	return DefaultGraphBaseURL
}

func (c *Client) oauthBase() string {
	if c != nil && strings.TrimSpace(c.OAuthURL) != "" {
		return strings.TrimSpace(c.OAuthURL)
	}

	return DefaultOAuthURL
}

func (c *Client) BuildAuthURL(redirectURI, state string, scopes []string) (string, error) {
	if !c.Configured() {
		return "", errors.New("META_APP_ID and META_APP_SECRET are not configured")
	}
	if len(scopes) == 0 {
		scopes = DefaultScopes
	}

	u, err := url.Parse(c.oauthBase())
	if err != nil {
		return "", fmt.Errorf("parse meta oauth url: %w", err)
	}
	q := u.Query()
	q.Set("client_id", strings.TrimSpace(c.AppID))
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("response_type", "code")
	q.Set("scope", strings.Join(scopes, ","))
	u.RawQuery = q.Encode()

	return u.String(), nil
}

func (c *Client) ExchangeCode(ctx context.Context, code, redirectURI string) (*TokenResponse, error) {
	if !c.Configured() {
		return nil, errors.New("META_APP_ID and META_APP_SECRET are not configured")
	}
	q := url.Values{
		"client_id":     {strings.TrimSpace(c.AppID)},
		"client_secret": {strings.TrimSpace(c.AppSecret)},
		"redirect_uri":  {redirectURI},
		"code":          {code},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.graphBase()+"/oauth/access_token?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}

	var out TokenResponse
	if err := c.doJSON(req, &out); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.AccessToken) == "" {
		return nil, errors.New("meta oauth exchange returned empty access_token")
	}

	return &out, nil
}

// ExchangeLongLivedToken exchanges a short-lived user token (or refreshes an
// existing long-lived token) for a 60-day Meta long-lived access token.
func (c *Client) ExchangeLongLivedToken(ctx context.Context, currentToken string) (*TokenResponse, error) {
	if !c.Configured() {
		return nil, errors.New("META_APP_ID and META_APP_SECRET are not configured")
	}
	q := url.Values{
		"grant_type":        {"fb_exchange_token"},
		"client_id":         {strings.TrimSpace(c.AppID)},
		"client_secret":     {strings.TrimSpace(c.AppSecret)},
		"fb_exchange_token": {currentToken},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.graphBase()+"/oauth/access_token?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}

	var out TokenResponse
	if err := c.doJSON(req, &out); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.AccessToken) == "" {
		return nil, errors.New("meta long-lived token exchange returned empty access_token")
	}

	return &out, nil
}

// DiscoverBusinessAccount queries the user's Facebook Pages and returns the
// first linked Instagram Business / Creator account.
func (c *Client) DiscoverBusinessAccount(ctx context.Context, accessToken string) (*BusinessAccount, error) {
	q := url.Values{
		"fields":       {"id,name,instagram_business_account{id,username,name,followers_count,follows_count,media_count,profile_picture_url}"},
		"access_token": {accessToken},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.graphBase()+"/me/accounts?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}

	var resp struct {
		Data []struct {
			ID                       string           `json:"id"`
			Name                     string           `json:"name"`
			InstagramBusinessAccount *BusinessAccount `json:"instagram_business_account"`
		} `json:"data"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return nil, err
	}
	for _, page := range resp.Data {
		if page.InstagramBusinessAccount != nil && strings.TrimSpace(page.InstagramBusinessAccount.ID) != "" {
			acc := *page.InstagramBusinessAccount
			acc.PageID = page.ID
			acc.PageName = page.Name
			return &acc, nil
		}
	}

	return nil, ErrNoBusinessAccount
}

func (c *Client) GetAccountProfile(ctx context.Context, accessToken, igUserID string) (*BusinessAccount, error) {
	q := url.Values{
		"fields":       {"id,username,name,followers_count,follows_count,media_count,profile_picture_url"},
		"access_token": {accessToken},
	}
	endpoint := c.graphBase() + "/" + url.PathEscape(igUserID) + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var out BusinessAccount
	if err := c.doJSON(req, &out); err != nil {
		return nil, err
	}
	if out.ID == "" {
		out.ID = igUserID
	}

	return &out, nil
}

func (c *Client) CreateImageContainer(ctx context.Context, accessToken, igUserID, imageURL, caption string, isCarouselItem bool) (string, error) {
	form := url.Values{
		"image_url":    {imageURL},
		"access_token": {accessToken},
	}
	if isCarouselItem {
		form.Set("is_carousel_item", "true")
	} else if strings.TrimSpace(caption) != "" {
		form.Set("caption", caption)
	}

	return c.postContainer(ctx, igUserID, form)
}

func (c *Client) CreateVideoContainer(ctx context.Context, accessToken, igUserID, videoURL, caption string, isCarouselItem bool) (string, error) {
	form := url.Values{
		"video_url":    {videoURL},
		"access_token": {accessToken},
	}
	if isCarouselItem {
		form.Set("media_type", "VIDEO")
		form.Set("is_carousel_item", "true")
	} else {
		form.Set("media_type", "REELS")
		if strings.TrimSpace(caption) != "" {
			form.Set("caption", caption)
		}
	}

	return c.postContainer(ctx, igUserID, form)
}

func (c *Client) CreateCarouselContainer(ctx context.Context, accessToken, igUserID string, children []string, caption string) (string, error) {
	form := url.Values{
		"media_type":   {"CAROUSEL"},
		"children":     {strings.Join(children, ",")},
		"access_token": {accessToken},
	}
	if strings.TrimSpace(caption) != "" {
		form.Set("caption", caption)
	}

	return c.postContainer(ctx, igUserID, form)
}

func (c *Client) postContainer(ctx context.Context, igUserID string, form url.Values) (string, error) {
	endpoint := c.graphBase() + "/" + url.PathEscape(igUserID) + "/media"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	var resp struct {
		ID string `json:"id"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return "", err
	}
	if strings.TrimSpace(resp.ID) == "" {
		return "", errors.New("instagram media container returned empty id")
	}

	return resp.ID, nil
}

func (c *Client) GetContainerStatus(ctx context.Context, accessToken, containerID string) (*ContainerStatus, error) {
	q := url.Values{
		"fields":       {"status_code,status"},
		"access_token": {accessToken},
	}
	endpoint := c.graphBase() + "/" + url.PathEscape(containerID) + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var out ContainerStatus
	if err := c.doJSON(req, &out); err != nil {
		return nil, err
	}
	if out.ID == "" {
		out.ID = containerID
	}

	return &out, nil
}

func (c *Client) PublishContainer(ctx context.Context, accessToken, igUserID, creationID string) (string, error) {
	form := url.Values{
		"creation_id":  {creationID},
		"access_token": {accessToken},
	}
	endpoint := c.graphBase() + "/" + url.PathEscape(igUserID) + "/media_publish"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	var resp struct {
		ID string `json:"id"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return "", err
	}
	if strings.TrimSpace(resp.ID) == "" {
		return "", errors.New("instagram media_publish returned empty id")
	}

	return resp.ID, nil
}

func (c *Client) GetMediaPermalink(ctx context.Context, accessToken, mediaID string) (string, error) {
	q := url.Values{
		"fields":       {"permalink"},
		"access_token": {accessToken},
	}
	endpoint := c.graphBase() + "/" + url.PathEscape(mediaID) + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}

	var resp struct {
		Permalink string `json:"permalink"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return "", err
	}

	return resp.Permalink, nil
}

func (c *Client) ReplyComment(ctx context.Context, accessToken, commentID, message string) (string, error) {
	form := url.Values{
		"message":      {message},
		"access_token": {accessToken},
	}
	endpoint := c.graphBase() + "/" + url.PathEscape(commentID) + "/replies"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	var resp struct {
		ID string `json:"id"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return "", err
	}

	return resp.ID, nil
}

func (c *Client) DeleteComment(ctx context.Context, accessToken, commentID string) error {
	q := url.Values{"access_token": {accessToken}}
	endpoint := c.graphBase() + "/" + url.PathEscape(commentID) + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return err
	}

	return c.doJSON(req, nil)
}

func (c *Client) SendDM(ctx context.Context, accessToken, igUserID, recipientID, text string) (string, error) {
	body, err := json.Marshal(map[string]any{
		"recipient": map[string]string{"id": recipientID},
		"message":   map[string]string{"text": text},
	})
	if err != nil {
		return "", err
	}
	q := url.Values{"access_token": {accessToken}}
	endpoint := c.graphBase() + "/" + url.PathEscape(igUserID) + "/messages?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	var resp struct {
		MessageID string `json:"message_id"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return "", err
	}

	return resp.MessageID, nil
}

func (c *Client) ListRecentMedia(ctx context.Context, accessToken, igUserID string, limit int) ([]MediaItem, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	q := url.Values{
		"fields":       {"id,caption,media_type,permalink,like_count,comments_count,timestamp"},
		"limit":        {strconv.Itoa(limit)},
		"access_token": {accessToken},
	}
	endpoint := c.graphBase() + "/" + url.PathEscape(igUserID) + "/media?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	var resp struct {
		Data []MediaItem `json:"data"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return nil, err
	}

	return resp.Data, nil
}

func (c *Client) GetAccountInsights(ctx context.Context, accessToken, igUserID string) (impressions int64, reach int64, err error) {
	q := url.Values{
		"metric":       {"impressions,reach"},
		"period":       {"day"},
		"access_token": {accessToken},
	}
	endpoint := c.graphBase() + "/" + url.PathEscape(igUserID) + "/insights?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, 0, err
	}

	var resp struct {
		Data []struct {
			Name   string `json:"name"`
			Values []struct {
				Value int64 `json:"value"`
			} `json:"values"`
		} `json:"data"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return 0, 0, err
	}
	for _, metric := range resp.Data {
		if len(metric.Values) == 0 {
			continue
		}
		latest := metric.Values[len(metric.Values)-1].Value
		switch metric.Name {
		case "impressions":
			impressions = latest
		case "reach":
			reach = latest
		}
	}

	return impressions, reach, nil
}

// VerifyWebhookSignature validates Meta's X-Hub-Signature-256 header against appSecret.
func VerifyWebhookSignature(appSecret, sigHeader string, body []byte) bool {
	if strings.TrimSpace(appSecret) == "" {
		return true
	}
	const prefix = "sha256="
	if !strings.HasPrefix(sigHeader, prefix) {
		return false
	}
	given, err := hex.DecodeString(strings.TrimPrefix(sigHeader, prefix))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(appSecret))
	_, _ = mac.Write(body)
	expected := mac.Sum(nil)

	return subtle.ConstantTimeCompare(given, expected) == 1
}

// ParseWebhookPayload extracts normalized comment, mention, and DM events from
// an Instagram Meta Graph webhook POST payload.
func ParseWebhookPayload(body []byte) ([]WebhookEvent, error) {
	var payload struct {
		Object string `json:"object"`
		Entry  []struct {
			ID      string `json:"id"`
			Time    int64  `json:"time"`
			Changes []struct {
				Field string `json:"field"`
				Value struct {
					ID    string `json:"id"`
					Text  string `json:"text"`
					Media struct {
						ID string `json:"id"`
					} `json:"media"`
					From struct {
						ID       string `json:"id"`
						Username string `json:"username"`
					} `json:"from"`
				} `json:"value"`
			} `json:"changes"`
			Messaging []struct {
				Sender struct {
					ID string `json:"id"`
				} `json:"sender"`
				Timestamp int64 `json:"timestamp"`
				Message   struct {
					MID    string `json:"mid"`
					Text   string `json:"text"`
					IsEcho bool   `json:"is_echo"`
				} `json:"message"`
			} `json:"messaging"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}

	var out []WebhookEvent
	for _, entry := range payload.Entry {
		for _, ch := range entry.Changes {
			switch ch.Field {
			case "comments", "mentions":
				if strings.TrimSpace(ch.Value.ID) == "" && strings.TrimSpace(ch.Value.Text) == "" {
					continue
				}
				kind := "comment"
				if ch.Field == "mentions" {
					kind = "mention"
				}
				sender := ch.Value.From.Username
				if sender != "" {
					sender = "@" + sender
				}
				out = append(out, WebhookEvent{
					Kind:      kind,
					EventID:   ch.Value.ID,
					ObjectID:  ch.Value.Media.ID,
					SenderID:  ch.Value.From.ID,
					Sender:    sender,
					Text:      ch.Value.Text,
					Timestamp: entry.Time,
				})
			}
		}
		for _, msg := range entry.Messaging {
			if msg.Message.IsEcho || strings.TrimSpace(msg.Message.Text) == "" {
				continue
			}
			out = append(out, WebhookEvent{
				Kind:      "direct_message",
				EventID:   msg.Message.MID,
				ObjectID:  entry.ID,
				SenderID:  msg.Sender.ID,
				Text:      msg.Message.Text,
				Timestamp: msg.Timestamp,
			})
		}
	}

	return out, nil
}

func (c *Client) doJSON(req *http.Request, out any) error {
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}

	if resp.StatusCode >= 400 {
		apiErr := &APIError{StatusCode: resp.StatusCode}
		var errWrap struct {
			Error struct {
				Message      string `json:"message"`
				Type         string `json:"type"`
				Code         int    `json:"code"`
				ErrorSubcode int    `json:"error_subcode"`
			} `json:"error"`
		}
		if json.Unmarshal(body, &errWrap) == nil && errWrap.Error.Message != "" {
			apiErr.Message = errWrap.Error.Message
			apiErr.Type = errWrap.Error.Type
			apiErr.Code = errWrap.Error.Code
			apiErr.Subcode = errWrap.Error.ErrorSubcode
		} else {
			apiErr.Message = strings.TrimSpace(string(body))
		}

		return apiErr
	}

	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decode instagram response: %w", err)
		}
	}

	return nil
}
