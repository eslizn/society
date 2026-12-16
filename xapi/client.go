// Package xapi provides a lightweight, testable client for X (Twitter) API v2,
// OAuth2 PKCE token exchange/refresh, media uploads, thread splitting, mentions,
// direct messages, and account/post metrics.
package xapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	DefaultBaseURL   = "https://api.x.com"
	DefaultOAuthURL  = "https://x.com/i/oauth2/authorize"
	DefaultUploadURL = "https://upload.twitter.com"
	MaxTweetRunes    = 280
)

type APIError struct {
	StatusCode int
	Title      string
	Detail     string
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("x api (%d): %s", e.StatusCode, e.Detail)
	}
	if e.Title != "" {
		return fmt.Sprintf("x api (%d): %s", e.StatusCode, e.Title)
	}

	return fmt.Sprintf("x api status %d", e.StatusCode)
}

func (e *APIError) IsUnauthorized() bool {
	return e.StatusCode == http.StatusUnauthorized
}

func (e *APIError) IsRateLimited() bool {
	return e.StatusCode == http.StatusTooManyRequests
}

type TokenResponse struct {
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	AccessToken  string `json:"access_token"`
	Scope        string `json:"scope"`
	RefreshToken string `json:"refresh_token"`
}

type UserPublicMetrics struct {
	FollowersCount int64 `json:"followers_count"`
	FollowingCount int64 `json:"following_count"`
	TweetCount     int64 `json:"tweet_count"`
	ListedCount    int64 `json:"listed_count"`
}

type User struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Username        string            `json:"username"`
	Verified        bool              `json:"verified"`
	ProfileImageURL string            `json:"profile_image_url"`
	PublicMetrics   UserPublicMetrics `json:"public_metrics"`
}

type TweetPublicMetrics struct {
	RetweetCount    int64 `json:"retweet_count"`
	ReplyCount      int64 `json:"reply_count"`
	LikeCount       int64 `json:"like_count"`
	QuoteCount      int64 `json:"quote_count"`
	ImpressionCount int64 `json:"impression_count"`
	BookmarkCount   int64 `json:"bookmark_count"`
}

type Tweet struct {
	ID             string             `json:"id"`
	Text           string             `json:"text"`
	AuthorID       string             `json:"author_id"`
	AuthorUsername string             `json:"-"`
	AuthorName     string             `json:"-"`
	ConversationID string             `json:"conversation_id"`
	CreatedAt      string             `json:"created_at"`
	PublicMetrics  TweetPublicMetrics `json:"public_metrics"`
}

type TweetResult struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type Client struct {
	BaseURL      string
	OAuthURL     string
	UploadURL    string
	ClientID     string
	ClientSecret string
	HTTP         *http.Client
}

func New() *Client {
	return &Client{
		BaseURL:   DefaultBaseURL,
		OAuthURL:  DefaultOAuthURL,
		UploadURL: DefaultUploadURL,
		HTTP:      &http.Client{Timeout: 25 * time.Second},
	}
}

func (c *Client) Configured() bool {
	return c != nil && strings.TrimSpace(c.ClientID) != ""
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}

	return &http.Client{Timeout: 25 * time.Second}
}

func (c *Client) apiBase() string {
	if c != nil && strings.TrimSpace(c.BaseURL) != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}

	return DefaultBaseURL
}

func (c *Client) oauthBase() string {
	if c != nil && strings.TrimSpace(c.OAuthURL) != "" {
		return strings.TrimSpace(c.OAuthURL)
	}

	return DefaultOAuthURL
}

func (c *Client) uploadBase() string {
	if c != nil && strings.TrimSpace(c.UploadURL) != "" {
		return strings.TrimRight(c.UploadURL, "/")
	}
	if c != nil && strings.TrimSpace(c.BaseURL) != "" && c.BaseURL != DefaultBaseURL {
		return strings.TrimRight(c.BaseURL, "/")
	}

	return DefaultUploadURL
}

// PKCEChallenge computes the RFC 7636 S256 challenge for a PKCE code_verifier.
func PKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))

	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// ScopesForTier returns the recommended OAuth2 scopes for the given X API tier.
func ScopesForTier(tier string) []string {
	base := []string{"tweet.read", "tweet.write", "users.read", "offline.access"}
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "pro":
		return append(base, "dm.read", "dm.write")
	default:
		return base
	}
}

// BuildAuthURL constructs the OAuth2 PKCE authorization URL.
func (c *Client) BuildAuthURL(redirectURI, state, codeChallenge string, scopes []string) (string, error) {
	if !c.Configured() {
		return "", errors.New("X_CLIENT_ID is not configured")
	}
	if len(scopes) == 0 {
		scopes = ScopesForTier("free")
	}

	u, err := url.Parse(c.oauthBase())
	if err != nil {
		return "", fmt.Errorf("parse x oauth url: %w", err)
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", strings.TrimSpace(c.ClientID))
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", state)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()

	return u.String(), nil
}

func (c *Client) ExchangeCode(ctx context.Context, code, redirectURI, codeVerifier string) (*TokenResponse, error) {
	if !c.Configured() {
		return nil, errors.New("X_CLIENT_ID is not configured")
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {codeVerifier},
		"client_id":     {strings.TrimSpace(c.ClientID)},
	}

	return c.postTokenForm(ctx, form)
}

func (c *Client) RefreshToken(ctx context.Context, refreshToken string) (*TokenResponse, error) {
	if !c.Configured() {
		return nil, errors.New("X_CLIENT_ID is not configured")
	}
	if strings.TrimSpace(refreshToken) == "" {
		return nil, errors.New("refresh token is empty")
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {strings.TrimSpace(c.ClientID)},
	}

	return c.postTokenForm(ctx, form)
}

func (c *Client) postTokenForm(ctx context.Context, form url.Values) (*TokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase()+"/2/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if strings.TrimSpace(c.ClientSecret) != "" {
		req.SetBasicAuth(strings.TrimSpace(c.ClientID), strings.TrimSpace(c.ClientSecret))
	}

	var out TokenResponse
	if err := c.doJSON(req, &out); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.AccessToken) == "" {
		return nil, errors.New("x oauth token response missing access_token")
	}

	return &out, nil
}

func (c *Client) GetMe(ctx context.Context, accessToken string) (*User, error) {
	endpoint := c.apiBase() + "/2/users/me?user.fields=public_metrics,verified,profile_image_url"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	var resp struct {
		Data User `json:"data"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return nil, err
	}
	if resp.Data.ID == "" {
		return nil, errors.New("x get me response missing user id")
	}

	return &resp.Data, nil
}

func (c *Client) UploadMedia(ctx context.Context, accessToken, filename string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("empty media payload")
	}
	if strings.TrimSpace(filename) == "" {
		filename = "media.jpg"
	}

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("media", filename)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(data); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.uploadBase()+"/1.1/media/upload.json", &buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	var resp struct {
		MediaIDString string `json:"media_id_string"`
		MediaID       int64  `json:"media_id"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return "", err
	}
	id := strings.TrimSpace(resp.MediaIDString)
	if id == "" && resp.MediaID > 0 {
		id = strconv.FormatInt(resp.MediaID, 10)
	}
	if id == "" {
		return "", errors.New("x media upload returned empty media_id")
	}

	return id, nil
}

func (c *Client) CreateTweet(ctx context.Context, accessToken, text string, mediaIDs []string, replyToID string) (*TweetResult, error) {
	body := map[string]any{
		"text": text,
	}
	if len(mediaIDs) > 0 {
		body["media"] = map[string]any{
			"media_ids": mediaIDs,
		}
	}
	if strings.TrimSpace(replyToID) != "" {
		body["reply"] = map[string]any{
			"in_reply_to_tweet_id": strings.TrimSpace(replyToID),
		}
	}

	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase()+"/2/tweets", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")

	var resp struct {
		Data TweetResult `json:"data"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return nil, err
	}
	if resp.Data.ID == "" {
		return nil, errors.New("x create tweet returned empty id")
	}

	return &resp.Data, nil
}

func (c *Client) DeleteTweet(ctx context.Context, accessToken, tweetID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.apiBase()+"/2/tweets/"+url.PathEscape(tweetID), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	return c.doJSON(req, nil)
}

func (c *Client) SendDM(ctx context.Context, accessToken, participantID, text string) (string, error) {
	raw, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return "", err
	}
	endpoint := c.apiBase() + "/2/dm_conversations/with/" + url.PathEscape(participantID) + "/messages"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")

	var resp struct {
		Data struct {
			DMEventID string `json:"dm_event_id"`
		} `json:"data"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return "", err
	}

	return resp.Data.DMEventID, nil
}

func (c *Client) ListMentions(ctx context.Context, accessToken, userID, sinceID string) ([]Tweet, string, error) {
	q := url.Values{
		"tweet.fields": {"author_id,created_at,conversation_id,public_metrics"},
		"expansions":   {"author_id"},
		"user.fields":  {"username,name"},
		"max_results":  {"20"},
	}
	if strings.TrimSpace(sinceID) != "" {
		q.Set("since_id", strings.TrimSpace(sinceID))
	}

	endpoint := c.apiBase() + "/2/users/" + url.PathEscape(userID) + "/mentions?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, sinceID, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	var resp struct {
		Data     []Tweet `json:"data"`
		Includes struct {
			Users []User `json:"users"`
		} `json:"includes"`
		Meta struct {
			NewestID string `json:"newest_id"`
		} `json:"meta"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return nil, sinceID, err
	}

	users := make(map[string]User, len(resp.Includes.Users))
	for _, u := range resp.Includes.Users {
		users[u.ID] = u
	}
	for i := range resp.Data {
		if u, ok := users[resp.Data[i].AuthorID]; ok {
			resp.Data[i].AuthorUsername = u.Username
			resp.Data[i].AuthorName = u.Name
		}
	}

	nextCursor := sinceID
	if resp.Meta.NewestID != "" {
		nextCursor = resp.Meta.NewestID
	} else if len(resp.Data) > 0 {
		nextCursor = resp.Data[0].ID
	}

	return resp.Data, nextCursor, nil
}

func (c *Client) ListRecentTweets(ctx context.Context, accessToken, userID string, maxResults int) ([]Tweet, error) {
	if maxResults <= 0 || maxResults > 50 {
		maxResults = 10
	}
	q := url.Values{
		"tweet.fields": {"created_at,public_metrics"},
		"max_results":  {strconv.Itoa(maxResults)},
	}

	endpoint := c.apiBase() + "/2/users/" + url.PathEscape(userID) + "/tweets?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	var resp struct {
		Data []Tweet `json:"data"`
	}
	if err := c.doJSON(req, &resp); err != nil {
		return nil, err
	}

	return resp.Data, nil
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
		var errBody struct {
			Title            string `json:"title"`
			Detail           string `json:"detail"`
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		if json.Unmarshal(body, &errBody) == nil {
			apiErr.Title = errBody.Title
			if apiErr.Title == "" {
				apiErr.Title = errBody.Error
			}
			apiErr.Detail = errBody.Detail
			if apiErr.Detail == "" {
				apiErr.Detail = errBody.ErrorDescription
			}
		}
		if apiErr.Detail == "" && len(body) > 0 {
			apiErr.Detail = strings.TrimSpace(string(body))
		}
		if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
			if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
				apiErr.RetryAfter = time.Duration(secs) * time.Second
			}
		} else if reset := strings.TrimSpace(resp.Header.Get("x-rate-limit-reset")); reset != "" {
			if ts, err := strconv.ParseInt(reset, 10, 64); err == nil {
				if wait := time.Until(time.Unix(ts, 0)); wait > 0 {
					apiErr.RetryAfter = wait
				}
			}
		}

		return apiErr
	}

	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decode x response: %w", err)
		}
	}

	return nil
}

// SplitThread breaks long text into X-sized chunks (default 280 runes) with
// trailing " (i/n)" numbering when more than one tweet is required.
func SplitThread(text string, maxRunes int) []string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	if maxRunes <= 20 {
		maxRunes = MaxTweetRunes
	}
	if len([]rune(trimmed)) <= maxRunes {
		return []string{trimmed}
	}

	// Reserve room for " (99/99)" suffix so every numbered chunk stays within maxRunes.
	chunkLimit := maxRunes - 8
	if chunkLimit < 20 {
		chunkLimit = maxRunes
	}

	runes := []rune(trimmed)
	var parts []string
	for len(runes) > 0 {
		for len(runes) > 0 && unicode.IsSpace(runes[0]) {
			runes = runes[1:]
		}
		if len(runes) == 0 {
			break
		}
		if len(runes) <= chunkLimit {
			parts = append(parts, strings.TrimSpace(string(runes)))
			break
		}

		cut := chunkLimit
		for i := chunkLimit; i > chunkLimit/2; i-- {
			if runes[i-1] == '\n' || runes[i-1] == ' ' || runes[i-1] == '。' || runes[i-1] == '.' || runes[i-1] == '!' || runes[i-1] == '?' {
				cut = i
				break
			}
		}
		parts = append(parts, strings.TrimSpace(string(runes[:cut])))
		runes = runes[cut:]
	}

	if len(parts) <= 1 {
		return parts
	}
	total := len(parts)
	for i := range parts {
		parts[i] = fmt.Sprintf("%s (%d/%d)", parts[i], i+1, total)
	}

	return parts
}
