package douyinopen

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

const (
	defaultOpenAPIBaseURL   = "https://open.douyin.com"
	defaultOpenAPIAuthorize = "https://open.douyin.com/platform/oauth/connect/"
	maxPendingRedirects     = 64
)

type redirectEntry struct {
	uri       string
	expiresAt time.Time
}

// Driver implements AccountDriver and 6 domain ports for douyin.open_api.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedInteractionPort
	providerkit.UnimplementedInsightPort

	client       *http.Client
	customHTTP   bool
	clientKey    string
	clientSecret string
	redirectURI  string
	webhookSec   string
	apiBaseURL   string
	authorizeURL string

	mu          sync.RWMutex
	oauth       *providerkit.OAuth2Manager
	authMgr     *providerkit.AuthSessionManager
	redirectMap map[string]redirectEntry
	openID      string
	eventSeq    uint64
}

var (
	_ provider.AccountDriver      = (*Driver)(nil)
	_ provider.AuthPort           = (*Driver)(nil)
	_ provider.ContentPort        = (*Driver)(nil)
	_ provider.InteractionPort    = (*Driver)(nil)
	_ provider.MediaPort          = (*Driver)(nil)
	_ provider.InsightPort        = (*Driver)(nil)
	_ provider.WebhookInboundPort = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, host provider.HostServices, client *http.Client) *Driver {
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	if cfg.AccountID == "" {
		cfg.AccountID = "douyin-open"
	}
	if cfg.Platform == "" {
		cfg.Platform = Platform
	}
	base := providerkit.NewDriverBase(cfg, host, desc, 64)
	d := &Driver{
		DriverBase:   base,
		client:       client,
		clientKey:    configString(cfg.Config, "client_key"),
		clientSecret: configString(cfg.Config, "client_secret"),
		openID:       configString(cfg.Config, "open_id"),
		redirectURI:  configString(cfg.Config, "redirect_uri"),
		webhookSec:   configString(cfg.Config, "webhook_secret"),
		apiBaseURL:   strings.TrimRight(defaultStr(configString(cfg.Config, "api_base_url"), defaultOpenAPIBaseURL), "/"),
		authorizeURL: defaultStr(configString(cfg.Config, "authorize_url"), defaultOpenAPIAuthorize),
		authMgr:      providerkit.NewAuthSessionManager(cfg.AccountID, base.Now),
		redirectMap:  make(map[string]redirectEntry),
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
		return d.client
	}
	return nil
}

func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("start", ctx.Err())
	}
	status := domain.AccountStatusAuthRequired
	tier := domain.SessionTierAuthRequired
	msg := "Douyin OAuth 2.0 access_token required"
	if d.oauth.Tokens().AccessToken != "" {
		status = domain.AccountStatusOnline
		tier = domain.SessionTierAuthenticated
		msg = "online"
	}
	if _, started := d.MarkStarted(status, tier, msg); !started {
		return nil
	}
	return nil
}

func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("stop", ctx.Err())
	}
	d.authMgr.Reset()
	d.oauth.CancelPKCE("")
	d.mu.Lock()
	clear(d.redirectMap)
	d.mu.Unlock()
	d.MarkStopped("stopped")
	return nil
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	return d.BaseCapabilities(capability.AuthOAuth, capability.AuthTicket, capability.WebhookInbound)
}

func (d *Driver) nextEventID() (uint64, string) {
	d.mu.Lock()
	d.eventSeq++
	seq := d.eventSeq
	d.mu.Unlock()
	return seq, fmt.Sprintf("dy-wh-%d", seq)
}

func (d *Driver) refreshOAuthTokens(ctx context.Context, refreshToken string) (providerkit.OAuthTokens, error) {
	if d.clientKey == "" {
		return providerkit.OAuthTokens{}, domain.WrapError(domain.ErrAuthRequired, "douyin.open_api client_key is required to refresh OAuth2 tokens")
	}
	form := url.Values{
		"client_key":    {d.clientKey},
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.apiBaseURL+"/oauth/refresh_token/", strings.NewReader(form.Encode()))
	if err != nil {
		return providerkit.OAuthTokens{}, domain.WrapError(domain.ErrInvalidArgument, "failed to build Douyin OAuth refresh request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := d.client.Do(req)
	if err != nil {
		return providerkit.OAuthTokens{}, wrapTransportError("oauth refresh_token", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := providerkit.ReadBounded(resp.Body, 1<<20)
	if err != nil {
		return providerkit.OAuthTokens{}, err
	}
	var parsed struct {
		Data struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			ExpiresIn    int64  `json:"expires_in"`
			ErrorCode    int    `json:"error_code"`
			Description  string `json:"description"`
		} `json:"data"`
		Extra struct {
			ErrorCode   int    `json:"error_code"`
			Description string `json:"description"`
		} `json:"extra"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return providerkit.OAuthTokens{}, domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON from OAuth refresh endpoint")
	}
	errCode, desc := parsed.Extra.ErrorCode, parsed.Extra.Description
	if errCode == 0 && parsed.Data.ErrorCode != 0 {
		errCode, desc = parsed.Data.ErrorCode, parsed.Data.Description
	}
	if resp.StatusCode >= 400 || errCode != 0 {
		return providerkit.OAuthTokens{}, mapOpenAPIError(resp.StatusCode, errCode, desc, resp.Header, d.Now())
	}
	if parsed.Data.AccessToken == "" {
		return providerkit.OAuthTokens{}, domain.WrapError(domain.ErrAuthRequired, "OAuth refresh endpoint returned empty access_token")
	}
	var exp time.Time
	if parsed.Data.ExpiresIn > 0 {
		exp = d.Now().Add(time.Duration(parsed.Data.ExpiresIn) * time.Second)
	}
	return providerkit.OAuthTokens{
		AccessToken:  parsed.Data.AccessToken,
		RefreshToken: parsed.Data.RefreshToken,
		ExpiresAt:    exp,
	}, nil
}

func (d *Driver) doJSON(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var bodyBytes []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, "failed to encode Douyin Open API payload")
		}
		bodyBytes = b
	}
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := d.oauth.AccessToken(ctx)
		if err != nil {
			return err
		}
		q := make(url.Values, len(query)+1)
		for k, vs := range query {
			q[k] = append([]string(nil), vs...)
		}
		d.mu.RLock()
		openID := d.openID
		d.mu.RUnlock()
		if openID != "" && q.Get("open_id") == "" {
			q.Set("open_id", openID)
		}
		fullURL := d.apiBaseURL + path
		if enc := q.Encode(); enc != "" {
			fullURL += "?" + enc
		}
		var r io.Reader
		if body != nil {
			r = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, fullURL, r)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, "invalid Douyin Open API request")
		}
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("access-token", tok)
		resp, err := d.client.Do(req)
		if err != nil {
			return wrapTransportError(method+" "+path, err)
		}
		raw, readErr := providerkit.ReadBounded(resp.Body, 4<<20)
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		var env struct {
			Data struct {
				ErrorCode   int    `json:"error_code"`
				Description string `json:"description"`
			} `json:"data"`
			Extra struct {
				ErrorCode   int    `json:"error_code"`
				Description string `json:"description"`
			} `json:"extra"`
		}
		_ = json.Unmarshal(raw, &env)
		errCode, desc := env.Extra.ErrorCode, env.Extra.Description
		if errCode == 0 && env.Data.ErrorCode != 0 {
			errCode, desc = env.Data.ErrorCode, env.Data.Description
		}
		if resp.StatusCode >= 400 || errCode != 0 {
			cur := d.oauth.Tokens()
			if attempt == 0 && cur.RefreshToken != "" && (errCode == 10008 || errCode == 2190008) {
				if newTok, rerr := d.refreshOAuthTokens(ctx, cur.RefreshToken); rerr == nil {
					_ = d.oauth.SetTokens(ctx, newTok, map[string]any{
						"access_token":  newTok.AccessToken,
						"refresh_token": newTok.RefreshToken,
					})
					continue
				}
			}
			return mapOpenAPIError(resp.StatusCode, errCode, desc, resp.Header, d.Now())
		}
		if out != nil && len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, out); err != nil {
				return domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON from Douyin Open API")
			}
		}
		return nil
	}
	return domain.WrapError(domain.ErrAuthRequired, "douyin.open_api OAuth token refresh retry exhausted")
}
