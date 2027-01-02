package tiktokapi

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

type ttUserInfo struct {
	OpenID        string  `json:"open_id"`
	DisplayName   string  `json:"display_name,omitempty"`
	AvatarURL     string  `json:"avatar_url,omitempty"`
	FollowerCount float64 `json:"follower_count,omitempty"`
	FollowingCnt  float64 `json:"following_count,omitempty"`
	LikesCount    float64 `json:"likes_count,omitempty"`
	VideoCount    float64 `json:"video_count,omitempty"`
}

const maxPendingRedirects = 64

type redirectEntry struct {
	uri       string
	expiresAt time.Time
}

// Driver implements AccountDriver and 6 domain ports for tiktok.api.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedEntityPort
	providerkit.UnimplementedContentPort
	providerkit.UnimplementedRemoteDraftPort
	providerkit.UnimplementedInsightPort

	mu            sync.RWMutex
	httpClient    *http.Client
	clientKey     string
	clientSecret  string
	redirectURI   string
	apiBaseURL    string
	authorizeURL  string
	webhookSecret string
	audited       bool

	oauth       *providerkit.OAuth2Manager
	authMgr     *providerkit.AuthSessionManager
	redirectMap map[string]redirectEntry
	me          *ttUserInfo
	openID      string
	seq         uint64
}

var (
	_ provider.AccountDriver      = (*Driver)(nil)
	_ provider.AuthPort           = (*Driver)(nil)
	_ provider.EntityPort         = (*Driver)(nil)
	_ provider.ContentPort        = (*Driver)(nil)
	_ provider.RemoteDraftPort    = (*Driver)(nil)
	_ provider.InsightPort        = (*Driver)(nil)
	_ provider.WebhookInboundPort = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, host provider.HostServices, client *http.Client) *Driver {
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	if cfg.AccountID == "" {
		cfg.AccountID = "tiktok-account"
	}
	if cfg.Platform == "" {
		cfg.Platform = Platform
	}
	apiBase := strings.TrimRight(configString(cfg.Config, "api_base_url"), "/")
	if apiBase == "" {
		apiBase = DefaultAPIBaseURL
	}
	authURL := configString(cfg.Config, "authorize_url")
	if authURL == "" {
		authURL = DefaultAuthorizeURL
	}
	base := providerkit.NewDriverBase(cfg, host, desc, 128)
	d := &Driver{
		DriverBase:    base,
		httpClient:    client,
		clientKey:     configString(cfg.Config, "client_key"),
		clientSecret:  configString(cfg.Config, "client_secret"),
		redirectURI:   configString(cfg.Config, "redirect_uri"),
		apiBaseURL:    apiBase,
		authorizeURL:  authURL,
		webhookSecret: configString(cfg.Config, "webhook_secret"),
		audited:       configBool(cfg.Config, "audited", true),
		authMgr:       providerkit.NewAuthSessionManager(cfg.AccountID, base.Now),
		redirectMap:   make(map[string]redirectEntry),
		openID:        configString(cfg.Config, "open_id"),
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
	tok := d.oauth.Tokens()
	if tok.AccessToken != "" {
		me, err := d.fetchUserInfo(ctx)
		if err != nil {
			if !d.IsActiveGen(gen) {
				return domain.WrapError(domain.ErrAccountNotReady, "tiktok.api driver stopped during start")
			}
			if errors.Is(err, domain.ErrAuthRequired) {
				d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, err.Error())
				return nil
			}
			d.MarkStopped(err.Error())
			return err
		}
		if !d.IsActiveGen(gen) {
			return domain.WrapError(domain.ErrAccountNotReady, "tiktok.api driver stopped during start")
		}
		d.mu.Lock()
		d.me = &me
		if me.OpenID != "" {
			d.openID = me.OpenID
		}
		d.mu.Unlock()
		d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, fmt.Sprintf("online as %s", me.DisplayName))
		return nil
	}
	d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "TikTok OAuth 2.0 PKCE authentication required")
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
	details := map[string]any{
		"account_id": d.Config().AccountID,
		"provider":   d.Descriptor().Type,
		"audited":    d.audited,
	}
	if d.me != nil {
		details["open_id"] = d.me.OpenID
		details["display_name"] = d.me.DisplayName
	}
	d.mu.RUnlock()
	h.Details = details
	return h
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	rep := d.BaseCapabilities(capability.AuthOAuth, capability.AuthTicket, capability.WebhookInbound)
	d.mu.RLock()
	audited := d.audited
	d.mu.RUnlock()
	if rep.Has(capability.PublishVideo) && !audited {
		rep.Notes = append(rep.Notes, i18n.Text{
			Key:     "tiktok.capability.unaudited",
			Literal: "Unaudited TikTok app: direct posting is restricted to SELF_ONLY or inbox drafts",
		})
	}
	return rep
}

func (d *Driver) nextID(prefix string) string {
	d.mu.Lock()
	d.seq++
	id := fmt.Sprintf("%s-%d", prefix, d.seq)
	d.mu.Unlock()
	return id
}

func (d *Driver) refreshOAuthTokens(ctx context.Context, refreshToken string) (providerkit.OAuthTokens, error) {
	if d.clientKey == "" {
		return providerkit.OAuthTokens{}, domain.WrapError(domain.ErrAuthRequired, "tiktok.api client_key is required to refresh OAuth2 tokens")
	}
	form := url.Values{
		"client_key":    {d.clientKey},
		"client_secret": {d.clientSecret},
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
	}
	tok, err := d.postOAuthForm(ctx, "/v2/oauth/token/", form)
	if err != nil {
		return providerkit.OAuthTokens{}, err
	}
	if tok.AccessToken == "" {
		return providerkit.OAuthTokens{}, domain.WrapError(domain.ErrAuthRequired, "TikTok refresh_token returned empty access_token")
	}
	var exp time.Time
	if tok.ExpiresIn > 0 {
		exp = d.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	}
	if tok.OpenID != "" {
		d.mu.Lock()
		d.openID = tok.OpenID
		d.mu.Unlock()
	}
	return providerkit.OAuthTokens{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		ExpiresAt:    exp,
	}, nil
}

func (d *Driver) doJSON(ctx context.Context, method, path string, body any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var rawBody []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, err.Error())
		}
		rawBody = b
	}
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := d.oauth.AccessToken(ctx)
		if err != nil {
			return err
		}
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(rawBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, d.apiBaseURL+path, reader)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, err.Error())
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json; charset=UTF-8")
		}
		req.Header.Set("Authorization", "Bearer "+tok)

		resp, err := d.httpClient.Do(req)
		if err != nil {
			return wrapTransportError(err)
		}
		respBytes, readErr := providerkit.ReadBounded(resp.Body, 4<<20)
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		cur := d.oauth.Tokens()
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 && cur.RefreshToken != "" {
			if newTok, rerr := d.refreshOAuthTokens(ctx, cur.RefreshToken); rerr == nil {
				_ = d.oauth.SetTokens(ctx, newTok, map[string]any{
					"access_token":  newTok.AccessToken,
					"refresh_token": newTok.RefreshToken,
				})
				continue
			}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return mapHTTPError(resp.StatusCode, resp.Header, respBytes, d.Now())
		}
		var envelope struct {
			Error apiErrorBody `json:"error"`
		}
		if err := json.Unmarshal(respBytes, &envelope); err == nil {
			if strings.EqualFold(envelope.Error.Code, "access_token_invalid") && attempt == 0 && cur.RefreshToken != "" {
				if newTok, rerr := d.refreshOAuthTokens(ctx, cur.RefreshToken); rerr == nil {
					_ = d.oauth.SetTokens(ctx, newTok, map[string]any{
						"access_token":  newTok.AccessToken,
						"refresh_token": newTok.RefreshToken,
					})
					continue
				}
			}
			if apiErr := mapAPIError(envelope.Error); apiErr != nil {
				return apiErr
			}
		}
		if out != nil && len(respBytes) > 0 {
			if err := json.Unmarshal(respBytes, out); err != nil {
				return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("invalid tiktok JSON response: %v", err), domain.WithRetryable(true, 0))
			}
		}
		return nil
	}
	return domain.WrapError(domain.ErrAuthRequired, "tiktok OAuth token refresh retry exhausted")
}

func (d *Driver) fetchUserInfo(ctx context.Context) (ttUserInfo, error) {
	var resp struct {
		Data struct {
			User ttUserInfo `json:"user"`
		} `json:"data"`
	}
	path := "/v2/user/info/?fields=open_id,display_name,avatar_url,follower_count,following_count,likes_count,video_count"
	if err := d.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return ttUserInfo{}, err
	}
	return resp.Data.User, nil
}
