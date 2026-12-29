package tiktok

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

type authWatcher struct {
	ch   chan domain.AuthChallenge
	done chan struct{}
	once sync.Once
}

func (w *authWatcher) close() {
	w.once.Do(func() {
		close(w.done)
		close(w.ch)
	})
}

type authSession struct {
	state        string
	codeVerifier string
	redirectURI  string
	challenge    domain.AuthChallenge
	watchers     map[*authWatcher]struct{}
}

type ttUserInfo struct {
	OpenID        string  `json:"open_id"`
	DisplayName   string  `json:"display_name,omitempty"`
	AvatarURL     string  `json:"avatar_url,omitempty"`
	FollowerCount float64 `json:"follower_count,omitempty"`
	FollowingCnt  float64 `json:"following_count,omitempty"`
	LikesCount    float64 `json:"likes_count,omitempty"`
	VideoCount    float64 `json:"video_count,omitempty"`
}

type storedMedia struct {
	data []byte
	meta domain.BlobMeta
	url  string
}

// Driver implements AccountDriver and 5 optional ports for tiktok.api.
type Driver struct {
	mu      sync.RWMutex
	tokenMu sync.Mutex

	desc       provider.ProviderDescriptor
	cfg        provider.AccountConfig
	host       provider.HostServices
	httpClient *http.Client
	now        func() time.Time

	clientKey     string
	clientSecret  string
	redirectURI   string
	apiBaseURL    string
	authorizeURL  string
	webhookSecret string
	audited       bool

	accessToken  string
	refreshToken string
	tokenExpiry  time.Time
	me           *ttUserInfo

	lifeGen      uint64
	started      bool
	status       domain.AccountStatus
	statusMsg    string
	events       chan domain.EventEnvelope
	eventsClosed bool

	seq          uint64
	authSessions map[string]*authSession
	mediaCache   map[string]storedMedia
	mediaOrder   []string
}

var (
	_ provider.AccountDriver      = (*Driver)(nil)
	_ provider.AuthPort           = (*Driver)(nil)
	_ provider.PublishingPort     = (*Driver)(nil)
	_ provider.MediaPort          = (*Driver)(nil)
	_ provider.AnalyticsPort      = (*Driver)(nil)
	_ provider.WebhookInboundPort = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, host provider.HostServices, client *http.Client) *Driver {
	nowFn := host.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if client == nil {
		client = newDefaultHTTPClient()
	} else if client.Transport == nil {
		cloned := *client
		cloned.Transport = newDefaultHTTPClient().Transport
		client = &cloned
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
	return &Driver{
		desc:          desc,
		cfg:           cfg,
		host:          host,
		httpClient:    client,
		now:           nowFn,
		clientKey:     configString(cfg.Config, "client_key"),
		clientSecret:  configString(cfg.Config, "client_secret"),
		redirectURI:   configString(cfg.Config, "redirect_uri"),
		apiBaseURL:    apiBase,
		authorizeURL:  authURL,
		webhookSecret: configString(cfg.Config, "webhook_secret"),
		audited:       configBool(cfg.Config, "audited", true),
		accessToken:   configString(cfg.Config, "access_token"),
		refreshToken:  configString(cfg.Config, "refresh_token"),
		status:        domain.AccountStatusStopped,
		statusMsg:     "stopped",
		events:        make(chan domain.EventEnvelope, 128),
		authSessions:  make(map[string]*authSession),
		mediaCache:    make(map[string]storedMedia),
	}
}

func (d *Driver) Descriptor() provider.ProviderDescriptor { return d.desc }

// Start brings the driver online if access_token is configured (verifying via /v2/user/info/),
// or enters auth_required waiting for OAuth 2.0 PKCE StartAuth.
func (d *Driver) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return wrapTransportError("context", ctx.Err())
	}

	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return nil
	}
	d.lifeGen++
	gen := d.lifeGen
	tok := d.accessToken
	d.mu.Unlock()

	if tok != "" {
		me, err := d.fetchUserInfo(ctx)
		if err != nil {
			return err
		}
		d.mu.Lock()
		if d.lifeGen != gen {
			d.mu.Unlock()
			return domain.WrapError(domain.ErrAccountNotReady, "tiktok.api driver stopped during start")
		}
		if d.eventsClosed || d.events == nil {
			d.events = make(chan domain.EventEnvelope, 128)
			d.eventsClosed = false
		}
		d.me = &me
		d.started = true
		d.status = domain.AccountStatusOnline
		d.statusMsg = fmt.Sprintf("online as %s", me.DisplayName)
		d.mu.Unlock()
		return nil
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.lifeGen != gen {
		return domain.WrapError(domain.ErrAccountNotReady, "tiktok.api driver stopped during start")
	}
	if d.eventsClosed || d.events == nil {
		d.events = make(chan domain.EventEnvelope, 128)
		d.eventsClosed = false
	}
	d.started = true
	d.status = domain.AccountStatusAuthRequired
	d.statusMsg = "TikTok OAuth 2.0 PKCE authentication required"
	return nil
}

// Stop gracefully closes auth watchers and the driver event channel.
func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("context", ctx.Err())
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lifeGen++
	d.started = false
	d.status = domain.AccountStatusStopped
	d.statusMsg = "stopped"
	clear(d.mediaCache)
	d.mediaOrder = nil
	for _, sess := range d.authSessions {
		for w := range sess.watchers {
			w.close()
		}
		clear(sess.watchers)
	}
	if !d.eventsClosed && d.events != nil {
		close(d.events)
		d.eventsClosed = true
	}
	return nil
}

func (d *Driver) Health(ctx context.Context) provider.HealthReport {
	d.mu.RLock()
	defer d.mu.RUnlock()
	details := map[string]any{
		"account_id": d.cfg.AccountID,
		"provider":   d.desc.Type,
		"started":    d.started,
		"audited":    d.audited,
	}
	if d.me != nil {
		details["open_id"] = d.me.OpenID
		details["display_name"] = d.me.DisplayName
	}
	return provider.HealthReport{
		Status:    d.status,
		Message:   d.statusMsg,
		CheckedAt: d.now(),
		Details:   details,
	}
}

func (d *Driver) ResolveCapabilities(ctx context.Context) capability.Report {
	d.mu.RLock()
	status := d.status
	audited := d.audited
	static := d.desc.StaticCaps.Clone()
	d.mu.RUnlock()

	rep := capability.Report{
		StaticCaps:      static,
		ActiveCaps:      capability.NewSet(),
		DisabledReasons: make(map[capability.Cap]i18n.Text),
	}

	switch status {
	case domain.AccountStatusOnline, domain.AccountStatusDegraded:
		rep.ActiveCaps = static.Clone()
		if !audited {
			rep.Notes = append(rep.Notes, i18n.Text{
				Key:     "tiktok.capability.unaudited",
				Literal: "Unaudited TikTok app: direct posting is restricted to SELF_ONLY or inbox drafts",
			})
		}
	case domain.AccountStatusAuthRequired, domain.AccountStatusLoggedOut:
		reason := i18n.Text{
			Key:     "tiktok.capability.auth_required",
			Literal: "TikTok account requires OAuth 2.0 PKCE authentication",
		}
		for _, c := range static.Slice() {
			cat := capability.Category(c)
			if cat == "runtime" || cat == "auth" || cat == "webhook" {
				rep.ActiveCaps.Add(c)
			} else {
				rep.Disable(c, reason)
			}
		}
	default:
		reason := i18n.Text{
			Key:     "tiktok.capability.stopped",
			Literal: "TikTok account is stopped",
		}
		for _, c := range static.Slice() {
			rep.Disable(c, reason)
		}
	}
	return rep
}

func (d *Driver) Events() <-chan domain.EventEnvelope {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.events
}

func (d *Driver) requireStarted() error {
	d.mu.RLock()
	started, status := d.started, d.status
	d.mu.RUnlock()
	if !started || status == domain.AccountStatusStopped || status == domain.AccountStatusError {
		return domain.WrapError(domain.ErrAccountNotReady, fmt.Sprintf("tiktok.api account %q is not running (status=%s)", d.cfg.AccountID, status))
	}
	return nil
}

func (d *Driver) requireOnline() error {
	d.mu.RLock()
	started, status := d.started, d.status
	d.mu.RUnlock()
	if !started || status == domain.AccountStatusStopped || status == domain.AccountStatusError {
		return domain.WrapError(domain.ErrAccountNotReady, fmt.Sprintf("tiktok.api account %q is not running (status=%s)", d.cfg.AccountID, status))
	}
	if status == domain.AccountStatusAuthRequired || status == domain.AccountStatusLoggedOut {
		return domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("tiktok.api account %q requires OAuth 2.0 authentication", d.cfg.AccountID))
	}
	return nil
}

func (d *Driver) emitEvent(ev domain.EventEnvelope) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.eventsClosed || d.events == nil {
		return
	}
	d.seq++
	if ev.EventID == "" {
		ev.EventID = fmt.Sprintf("%s-tt-%d", d.cfg.AccountID, d.seq)
	}
	ev.AccountID = d.cfg.AccountID
	ev.Platform = Platform
	if ev.Timestamp.IsZero() {
		ev.Timestamp = d.now()
	}
	select {
	case d.events <- ev:
	default:
	}
}

func (d *Driver) doJSON(ctx context.Context, method, path string, body any, out any) error {
	var rawBody []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, err.Error())
		}
		rawBody = b
	}

	d.mu.RLock()
	expiry := d.tokenExpiry
	hasRefresh := d.refreshToken != ""
	curToken := d.accessToken
	d.mu.RUnlock()
	if !expiry.IsZero() && !d.now().Before(expiry) && hasRefresh {
		_ = d.refreshIfStale(ctx, curToken)
	}

	for attempt := 0; attempt < 2; attempt++ {
		d.mu.RLock()
		baseURL := d.apiBaseURL
		token := d.accessToken
		hasRefresh = d.refreshToken != ""
		d.mu.RUnlock()

		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(rawBody)
		}

		req, err := http.NewRequestWithContext(ctx, method, baseURL+path, reader)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, err.Error())
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json; charset=UTF-8")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}

		resp, err := d.httpClient.Do(req)
		if err != nil {
			return wrapTransportError("tiktok api", err)
		}

		respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if err != nil {
			return wrapTransportError("tiktok api", err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 && hasRefresh {
			if d.refreshIfStale(ctx, token) == nil {
				continue
			}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return mapHTTPError(resp.StatusCode, resp.Header, respBytes, d.now())
		}

		var envelope struct {
			Error apiErrorBody `json:"error"`
		}
		if err := json.Unmarshal(respBytes, &envelope); err == nil {
			if strings.EqualFold(envelope.Error.Code, "access_token_invalid") && attempt == 0 && hasRefresh {
				if d.refreshIfStale(ctx, token) == nil {
					continue
				}
			}
			if apiErr := mapAPIError(envelope.Error); apiErr != nil {
				return apiErr
			}
		}
		if out != nil && len(respBytes) > 0 {
			if err := json.Unmarshal(respBytes, out); err != nil {
				return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("invalid tiktok JSON response: %v", err))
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
