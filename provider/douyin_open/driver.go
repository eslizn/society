package douyinopen

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

const (
	defaultOpenAPIBaseURL   = "https://open.douyin.com"
	defaultOpenAPIAuthorize = "https://open.douyin.com/platform/oauth/connect/"
)

// Driver implements AccountDriver and 6 optional ports for douyin.open_api.
type Driver struct {
	desc         provider.ProviderDescriptor
	cfg          provider.AccountConfig
	host         provider.HostServices
	client       *http.Client
	events       chan domain.EventEnvelope
	clientKey    string
	clientSecret string
	redirectURI  string
	webhookSec   string
	apiBaseURL   string
	authorizeURL string

	mu           sync.RWMutex
	started      bool
	stopped      bool
	accessToken  string
	refreshToken string
	openID       string
	lastCheck    time.Time
	activeAuth   domain.AuthChallenge
	eventSeq     int64
}

var (
	_ provider.AccountDriver      = (*Driver)(nil)
	_ provider.AuthPort           = (*Driver)(nil)
	_ provider.PublishingPort     = (*Driver)(nil)
	_ provider.EngagementPort     = (*Driver)(nil)
	_ provider.MediaPort          = (*Driver)(nil)
	_ provider.AnalyticsPort      = (*Driver)(nil)
	_ provider.WebhookInboundPort = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, host provider.HostServices, client *http.Client) *Driver {
	if host.Now == nil {
		host.Now = time.Now
	}
	return &Driver{
		desc:         desc,
		cfg:          cfg,
		host:         host,
		client:       client,
		events:       make(chan domain.EventEnvelope, 64),
		clientKey:    configString(cfg.Config, "client_key"),
		clientSecret: configString(cfg.Config, "client_secret"),
		accessToken:  configString(cfg.Config, "access_token"),
		refreshToken: configString(cfg.Config, "refresh_token"),
		openID:       configString(cfg.Config, "open_id"),
		redirectURI:  configString(cfg.Config, "redirect_uri"),
		webhookSec:   configString(cfg.Config, "webhook_secret"),
		apiBaseURL:   strings.TrimRight(defaultStr(configString(cfg.Config, "api_base_url"), defaultOpenAPIBaseURL), "/"),
		authorizeURL: defaultStr(configString(cfg.Config, "authorize_url"), defaultOpenAPIAuthorize),
	}
}

func (d *Driver) now() time.Time { return d.host.Now().UTC() }

func (d *Driver) Descriptor() provider.ProviderDescriptor { return d.desc }

func (d *Driver) Events() <-chan domain.EventEnvelope { return d.events }

func (d *Driver) Start(_ context.Context) error {
	d.mu.Lock()
	d.started = true
	d.stopped = false
	d.lastCheck = d.now()
	d.mu.Unlock()
	return nil
}

func (d *Driver) Stop(_ context.Context) error {
	d.mu.Lock()
	d.started = false
	d.stopped = true
	d.lastCheck = d.now()
	d.mu.Unlock()
	return nil
}

func (d *Driver) Health(_ context.Context) provider.HealthReport {
	d.mu.RLock()
	defer d.mu.RUnlock()
	status := domain.AccountStatusStopped
	if d.started && !d.stopped {
		if d.accessToken != "" {
			status = domain.AccountStatusOnline
		} else {
			status = domain.AccountStatusAuthRequired
		}
	}
	return provider.HealthReport{Status: status, CheckedAt: d.lastCheck}
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	d.mu.RLock()
	started := d.started && !d.stopped
	authed := d.accessToken != ""
	d.mu.RUnlock()

	rep := capability.NewReport(d.desc.StaticCaps.Slice()...)
	if !started {
		reason := i18n.Text{Key: "douyin.open_api.cap.stopped", Literal: "Douyin Open API driver is stopped"}
		for _, c := range rep.StaticCaps.Slice() {
			rep.Disable(c, reason)
		}
		return rep
	}
	if !authed {
		reason := i18n.Text{Key: "douyin.open_api.cap.auth_required", Literal: "Douyin OAuth 2.0 access_token required"}
		for _, c := range rep.StaticCaps.Slice() {
			if c != capability.RuntimeOfficialAPI && c != capability.AuthOAuth && c != capability.WebhookInbound {
				rep.Disable(c, reason)
			}
		}
	}
	return rep
}

func (d *Driver) requireOnline() error {
	d.mu.RLock()
	started := d.started && !d.stopped
	tok := d.accessToken
	d.mu.RUnlock()
	if !started {
		return domain.WrapError(domain.ErrAccountNotReady, "douyin.open_api driver is not started")
	}
	if tok == "" {
		return domain.WrapError(domain.ErrAuthRequired, "douyin.open_api requires OAuth access_token")
	}
	return nil
}

func (d *Driver) doJSON(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	if query == nil {
		query = make(url.Values)
	}
	d.mu.RLock()
	tok := d.accessToken
	openID := d.openID
	d.mu.RUnlock()
	if openID != "" && query.Get("open_id") == "" {
		query.Set("open_id", openID)
	}
	fullURL := d.apiBaseURL + path
	if enc := query.Encode(); enc != "" {
		fullURL += "?" + enc
	}
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, "failed to encode Douyin Open API payload")
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, r)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, "invalid Douyin Open API request")
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("access-token", tok)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return wrapTransportError(method+" "+path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return wrapTransportError("read "+path, err)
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
	errCode := env.Extra.ErrorCode
	desc := env.Extra.Description
	if errCode == 0 && env.Data.ErrorCode != 0 {
		errCode = env.Data.ErrorCode
		desc = env.Data.Description
	}
	if resp.StatusCode >= 400 || errCode != 0 {
		return mapOpenAPIError(resp.StatusCode, errCode, desc, resp.Header, d.now())
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, "invalid JSON from Douyin Open API")
		}
	}
	return nil
}
