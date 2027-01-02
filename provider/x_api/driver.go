package xapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

type xUser struct {
	ID              string `json:"id"`
	Name            string `json:"name,omitempty"`
	Username        string `json:"username,omitempty"`
	Description     string `json:"description,omitempty"`
	ProfileImageURL string `json:"profile_image_url,omitempty"`
	PublicMetrics   *struct {
		FollowersCount float64 `json:"followers_count"`
		FollowingCount float64 `json:"following_count"`
		TweetCount     float64 `json:"tweet_count"`
		ListedCount    float64 `json:"listed_count"`
		LikeCount      float64 `json:"like_count"`
	} `json:"public_metrics,omitempty"`
}

type xTokenResponse struct {
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	AccessToken  string `json:"access_token"`
	Scope        string `json:"scope"`
	RefreshToken string `json:"refresh_token"`
}

const maxPendingRedirects = 64

type redirectEntry struct {
	uri       string
	expiresAt time.Time
}

// Driver implements AccountDriver and 9 domain ports for x.api_v2.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedEntityPort
	providerkit.UnimplementedMessagingPort
	providerkit.UnimplementedInteractionPort
	providerkit.UnimplementedCollectionPort
	providerkit.UnimplementedInsightPort

	mu               sync.RWMutex
	refreshMu        sync.Mutex
	httpClient       *http.Client
	customHTTP       bool
	uploadChunkBytes int

	clientID      string
	clientSecret  string
	redirectURI   string
	apiBaseURL    string
	uploadBaseURL string
	authorizeURL  string
	scopes        string
	planTier      string

	oauth       *providerkit.OAuth2Manager
	authMgr     *providerkit.AuthSessionManager
	redirectMap map[string]redirectEntry
	me          *xUser
	convos      map[string]domain.Entity
	users       map[string]domain.Entity
}

var (
	_ provider.AccountDriver   = (*Driver)(nil)
	_ provider.AuthPort        = (*Driver)(nil)
	_ provider.EntityPort      = (*Driver)(nil)
	_ provider.RelationPort    = (*Driver)(nil)
	_ provider.MessagingPort   = (*Driver)(nil)
	_ provider.ContentPort     = (*Driver)(nil)
	_ provider.InteractionPort = (*Driver)(nil)
	_ provider.CollectionPort  = (*Driver)(nil)
	_ provider.MediaPort       = (*Driver)(nil)
	_ provider.InsightPort     = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, host provider.HostServices, client *http.Client, customHTTP bool, chunkBytes int) *Driver {
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	if cfg.AccountID == "" {
		cfg.AccountID = "x-account"
	}
	if cfg.Platform == "" {
		cfg.Platform = Platform
	}
	apiBase := strings.TrimRight(configString(cfg.Config, "api_base_url"), "/")
	if apiBase == "" {
		apiBase = DefaultAPIBaseURL
	}
	uploadBase := strings.TrimRight(configString(cfg.Config, "upload_base_url"), "/")
	if uploadBase == "" {
		uploadBase = DefaultUploadBaseURL
	}
	authURL := configString(cfg.Config, "authorize_url")
	if authURL == "" {
		authURL = DefaultAuthorizeURL
	}
	scopes := configString(cfg.Config, "scopes")
	if scopes == "" {
		scopes = DefaultScopes
	}
	planTier := strings.ToLower(strings.TrimSpace(configString(cfg.Config, "plan_tier")))
	switch planTier {
	case "free", "basic", "pro", "enterprise":
	default:
		planTier = "pro"
	}
	if chunkBytes <= 0 {
		chunkBytes = DefaultUploadChunkBytes
	}
	base := providerkit.NewDriverBase(cfg, host, desc, 128)
	d := &Driver{
		DriverBase:       base,
		httpClient:       client,
		customHTTP:       customHTTP,
		uploadChunkBytes: chunkBytes,
		clientID:         configString(cfg.Config, "client_id"),
		clientSecret:     configString(cfg.Config, "client_secret"),
		redirectURI:      configString(cfg.Config, "redirect_uri"),
		apiBaseURL:       apiBase,
		uploadBaseURL:    uploadBase,
		authorizeURL:     authURL,
		scopes:           scopes,
		planTier:         planTier,
		authMgr:          providerkit.NewAuthSessionManager(cfg.AccountID, base.Now),
		redirectMap:      make(map[string]redirectEntry),
		convos:           make(map[string]domain.Entity),
		users:            make(map[string]domain.Entity),
	}
	initial := providerkit.OAuthTokens{
		AccessToken:  configString(cfg.Config, "access_token"),
		RefreshToken: configString(cfg.Config, "refresh_token"),
	}
	d.oauth = providerkit.NewOAuth2Manager(
		initial,
		d.Now,
		d.refreshOAuthTokens,
		func(ctx context.Context, patch map[string]any, clearKeys []string) error {
			if host.PersistSessionConfig != nil {
				return host.PersistSessionConfig(ctx, patch, clearKeys)
			}
			return nil
		},
	)
	return d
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
		return wrapTransportError(ctx.Err())
	}
	gen, started := d.MarkStarted(domain.AccountStatusStarting, domain.SessionTierAuthRequired, "starting")
	if !started {
		return nil
	}
	if d.oauth.Tokens().AccessToken != "" {
		me, err := d.fetchMe(ctx)
		if err != nil {
			if !d.IsActiveGen(gen) {
				return domain.WrapError(domain.ErrAccountNotReady, "x.api_v2 driver stopped during start")
			}
			if errors.Is(err, domain.ErrAuthRequired) {
				d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, err.Error())
				return nil
			}
			d.MarkStopped(err.Error())
			return err
		}
		if !d.IsActiveGen(gen) {
			return domain.WrapError(domain.ErrAccountNotReady, "x.api_v2 driver stopped during start")
		}
		d.mu.Lock()
		d.me = &me
		d.mu.Unlock()
		d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, fmt.Sprintf("online as @%s", me.Username))
		return nil
	}
	d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "OAuth 2.0 PKCE authentication required")
	return nil
}

func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError(ctx.Err())
	}
	d.authMgr.Reset()
	d.oauth.CancelPKCE("")
	d.mu.Lock()
	clear(d.redirectMap)
	d.mu.Unlock()
	d.MarkStopped("stopped")
	return nil
}

func (d *Driver) Health(ctx context.Context) provider.HealthReport {
	h := d.DriverBase.Health(ctx)
	d.mu.RLock()
	details := map[string]any{"account_id": d.Config().AccountID, "provider": d.Descriptor().Type, "plan_tier": d.planTier}
	if d.me != nil {
		details["user_id"] = d.me.ID
		details["username"] = d.me.Username
	}
	d.mu.RUnlock()
	h.Details = details
	return h
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	rep := d.BaseCapabilities(capability.AuthOAuth, capability.AuthTicket)
	if rep.ActiveCaps.Len() == 0 || d.Status() != domain.AccountStatusOnline && d.Status() != domain.AccountStatusDegraded {
		return rep
	}
	switch d.planTier {
	case "free":
		reason := i18n.Text{Key: "x.capability.plan_tier_basic_required", Literal: "Requires X API Basic or higher tier"}
		for _, c := range []capability.Cap{
			capability.MessagingSend,
			capability.MessagingHistory,
			capability.ContentRead,
			capability.ContentSearch,
			capability.CommentRead,
			capability.CollectionRead,
			capability.InsightMetricsAccount,
			capability.InsightMetricsContent,
		} {
			if rep.ActiveCaps.Has(c) {
				rep.Disable(c, reason)
			}
		}
		rep.Notes = append(rep.Notes, i18n.Text{
			Key:     "x.capability.plan_tier_free",
			Literal: "X API plan_tier=free: DMs, reads, search, bookmarks read, and analytics are restricted",
		})
	case "basic":
		rep.Notes = append(rep.Notes, i18n.Text{
			Key:     "x.capability.plan_tier_basic",
			Literal: "X API plan_tier=basic: lower rate limits apply to reads and DMs",
		})
	}
	return rep
}

func (d *Driver) exchangeTokenForm(ctx context.Context, form url.Values) (xTokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.apiBaseURL+"/2/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return xTokenResponse{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build oauth2 token request: %v", err))
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if d.clientSecret != "" {
		req.SetBasicAuth(d.clientID, d.clientSecret)
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return xTokenResponse{}, wrapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := providerkit.ReadBounded(resp.Body, 4<<20)
	if err != nil {
		return xTokenResponse{}, err
	}
	if resp.StatusCode >= 400 {
		return xTokenResponse{}, mapXError(resp.StatusCode, resp.Header, raw, d.Now())
	}
	var out xTokenResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return xTokenResponse{}, domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode oauth2 token response: %v", err), domain.WithRetryable(true, 0))
	}
	if out.AccessToken == "" {
		return xTokenResponse{}, domain.WrapError(domain.ErrAuthRequired, "oauth2 token endpoint returned empty access_token")
	}
	return out, nil
}

func (d *Driver) refreshOAuthTokens(ctx context.Context, refreshToken string) (providerkit.OAuthTokens, error) {
	if d.clientID == "" {
		return providerkit.OAuthTokens{}, domain.WrapError(domain.ErrAuthRequired, "x.api_v2 client_id is required to refresh OAuth2 tokens")
	}
	tokResp, err := d.exchangeTokenForm(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {d.clientID},
	})
	if err != nil {
		return providerkit.OAuthTokens{}, err
	}
	var exp time.Time
	if tokResp.ExpiresIn > 0 {
		exp = d.Now().Add(time.Duration(tokResp.ExpiresIn) * time.Second)
	}
	rt := tokResp.RefreshToken
	if rt == "" {
		rt = refreshToken
	}
	return providerkit.OAuthTokens{
		AccessToken:  tokResp.AccessToken,
		RefreshToken: rt,
		ExpiresAt:    exp,
		Scope:        tokResp.Scope,
	}, nil
}

func (d *Driver) tryRefreshAfter401(ctx context.Context, failedAccessToken string) bool {
	d.refreshMu.Lock()
	defer d.refreshMu.Unlock()
	cur := d.oauth.Tokens()
	if cur.AccessToken != "" && cur.AccessToken != failedAccessToken {
		return true
	}
	if cur.RefreshToken == "" {
		return false
	}
	newTok, err := d.refreshOAuthTokens(ctx, cur.RefreshToken)
	if err != nil {
		return false
	}
	if newTok.RefreshToken == "" {
		newTok.RefreshToken = cur.RefreshToken
	}
	_ = d.oauth.SetTokens(ctx, newTok, map[string]any{
		"access_token":  newTok.AccessToken,
		"refresh_token": newTok.RefreshToken,
	})
	return true
}

func (d *Driver) callAPI(ctx context.Context, method, apiPath string, query url.Values, payload any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var payloadBytes []byte
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal x %s request: %v", apiPath, err))
		}
		payloadBytes = b
	}
	fullURL := d.apiBaseURL + apiPath
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := d.oauth.AccessToken(ctx)
		if err != nil {
			return err
		}
		var bodyReader io.Reader
		if payload != nil {
			bodyReader = bytes.NewReader(payloadBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build x %s request: %v", apiPath, err))
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := d.httpClient.Do(req)
		if err != nil {
			return wrapTransportError(err)
		}
		raw, readErr := providerkit.ReadBounded(resp.Body, 16<<20)
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 && d.tryRefreshAfter401(ctx, tok) {
			continue
		}
		if resp.StatusCode >= 400 {
			return mapXError(resp.StatusCode, resp.Header, raw, d.Now())
		}
		if out != nil && len(raw) > 0 {
			if err := json.Unmarshal(raw, out); err != nil {
				return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode x %s response: %v", apiPath, err), domain.WithRetryable(true, 0))
			}
		}
		return nil
	}
	return domain.WrapError(domain.ErrAuthRequired, "x.api_v2 OAuth token refresh retry exhausted")
}

func (d *Driver) fetchMeWithToken(ctx context.Context, accessToken string) (xUser, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(accessToken) == "" {
		return xUser{}, domain.WrapError(domain.ErrAuthRequired, "x.api_v2 access_token is required")
	}
	q := url.Values{"user.fields": {"id,name,username,description,profile_image_url,public_metrics"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.apiBaseURL+"/2/users/me?"+q.Encode(), nil)
	if err != nil {
		return xUser{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build x /2/users/me request: %v", err))
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return xUser{}, wrapTransportError(err)
	}
	raw, readErr := providerkit.ReadBounded(resp.Body, 4<<20)
	_ = resp.Body.Close()
	if readErr != nil {
		return xUser{}, readErr
	}
	if resp.StatusCode >= 400 {
		return xUser{}, mapXError(resp.StatusCode, resp.Header, raw, d.Now())
	}
	var out struct {
		Data xUser `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return xUser{}, domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode x /2/users/me response: %v", err), domain.WithRetryable(true, 0))
	}
	return out.Data, nil
}

func (d *Driver) fetchMe(ctx context.Context) (xUser, error) {
	q := url.Values{"user.fields": {"id,name,username,description,profile_image_url,public_metrics"}}
	var resp struct {
		Data xUser `json:"data"`
	}
	if err := d.callAPI(ctx, http.MethodGet, "/2/users/me", q, nil, &resp); err != nil {
		return xUser{}, err
	}
	return resp.Data, nil
}

func (d *Driver) ensureMeID(ctx context.Context) (string, error) {
	d.mu.RLock()
	if d.me != nil && d.me.ID != "" {
		id := d.me.ID
		d.mu.RUnlock()
		return id, nil
	}
	d.mu.RUnlock()
	me, err := d.fetchMe(ctx)
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	d.me = &me
	d.mu.Unlock()
	return me.ID, nil
}
