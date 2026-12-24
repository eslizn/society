package wechatoa

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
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

// Driver implements AccountDriver and 7 optional ports for wechat.oa.
type Driver struct {
	mu sync.RWMutex

	desc           provider.ProviderDescriptor
	cfg            provider.AccountConfig
	host           provider.HostServices
	httpClient     *http.Client
	now            func() time.Time
	appID          string
	appSecret      string
	webhookToken   string
	encodingAESKey string
	apiBaseURL     string

	tokenMu     sync.Mutex
	accessToken string
	tokenExpiry time.Time

	started      bool
	status       domain.AccountStatus
	statusMsg    string
	events       chan domain.EventEnvelope
	eventsClosed bool

	seq         uint64
	subscribers map[string]domain.Contact
	drafts      map[string]domain.ContentDraft
}

var (
	_ provider.AccountDriver      = (*Driver)(nil)
	_ provider.MessagingPort      = (*Driver)(nil)
	_ provider.DirectoryPort      = (*Driver)(nil)
	_ provider.PublishingPort     = (*Driver)(nil)
	_ provider.EngagementPort     = (*Driver)(nil)
	_ provider.MediaPort          = (*Driver)(nil)
	_ provider.AnalyticsPort      = (*Driver)(nil)
	_ provider.WebhookInboundPort = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, host provider.HostServices, client *http.Client) *Driver {
	nowFn := host.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if cfg.AccountID == "" {
		cfg.AccountID = "wechat-oa"
	}
	if cfg.Platform == "" {
		cfg.Platform = Platform
	}
	baseURL := strings.TrimRight(configString(cfg.Config, "api_base_url"), "/")
	if baseURL == "" {
		baseURL = DefaultAPIBaseURL
	}
	return &Driver{
		desc:           desc,
		cfg:            cfg,
		host:           host,
		httpClient:     client,
		now:            nowFn,
		appID:          configString(cfg.Config, "app_id"),
		appSecret:      configString(cfg.Config, "app_secret"),
		webhookToken:   configString(cfg.Config, "webhook_token"),
		encodingAESKey: configString(cfg.Config, "encoding_aes_key"),
		apiBaseURL:     baseURL,
		status:         domain.AccountStatusStopped,
		statusMsg:      "stopped",
		events:         make(chan domain.EventEnvelope, 128),
		subscribers:    make(map[string]domain.Contact),
		drafts:         make(map[string]domain.ContentDraft),
	}
}

func (d *Driver) Descriptor() provider.ProviderDescriptor { return d.desc }

// Start acquires/validates the initial WeChat access_token and brings the account online.
func (d *Driver) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, ctx.Err().Error(), domain.WithRetryable(true, 0))
	}

	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return nil
	}
	appID, appSecret := d.appID, d.appSecret
	d.mu.Unlock()

	if appID == "" || appSecret == "" {
		return domain.WrapError(
			domain.ErrAuthRequired,
			"wechat.oa requires non-empty app_id and app_secret",
			domain.WithRemediation("Configure app_id and app_secret from the WeChat Official Account developer console."),
		)
	}

	if _, err := d.getAccessToken(ctx, false); err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started {
		return nil
	}
	if d.eventsClosed || d.events == nil {
		d.events = make(chan domain.EventEnvelope, 128)
		d.eventsClosed = false
	}
	d.started = true
	d.status = domain.AccountStatusOnline
	d.statusMsg = fmt.Sprintf("online (app_id=%s)", d.appID)
	return nil
}

// Stop gracefully stops the driver and closes the event stream.
func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return domain.WrapError(domain.ErrUpstreamTemporary, ctx.Err().Error(), domain.WithRetryable(true, 0))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		d.status = domain.AccountStatusStopped
		d.statusMsg = "stopped"
		return nil
	}
	d.started = false
	d.status = domain.AccountStatusStopped
	d.statusMsg = "stopped"
	if !d.eventsClosed && d.events != nil {
		close(d.events)
		d.eventsClosed = true
	}
	return nil
}

// Health returns the current health status of the WeChat OA driver.
func (d *Driver) Health(ctx context.Context) provider.HealthReport {
	d.mu.RLock()
	status := d.status
	msg := d.statusMsg
	started := d.started
	d.mu.RUnlock()

	d.tokenMu.Lock()
	tokenValid := d.accessToken != "" && d.now().Before(d.tokenExpiry)
	d.tokenMu.Unlock()

	return provider.HealthReport{
		Status:    status,
		Message:   msg,
		CheckedAt: d.now(),
		Details: map[string]any{
			"account_id":  d.cfg.AccountID,
			"provider":    d.desc.Type,
			"app_id":      d.appID,
			"started":     started,
			"token_valid": tokenValid,
		},
	}
}

// ResolveCapabilities computes static vs runtime-active capabilities.
func (d *Driver) ResolveCapabilities(ctx context.Context) capability.Report {
	d.mu.RLock()
	status := d.status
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
	default:
		reason := i18n.Text{
			Key:     "wechat.oa.capability.stopped",
			Literal: "WeChat Official Account is not running",
		}
		for _, c := range static.Slice() {
			rep.Disable(c, reason)
		}
	}

	rep.Notes = append(rep.Notes, i18n.Text{
		Key:     "wechat.oa.note.48h_window",
		Literal: "Customer service messages are permitted only within 48 hours of a follower's latest interaction.",
	})
	return rep
}

func (d *Driver) Events() <-chan domain.EventEnvelope {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.events
}

func (d *Driver) requireOnline() error {
	d.mu.RLock()
	started, status := d.started, d.status
	d.mu.RUnlock()
	if !started || status == domain.AccountStatusStopped || status == domain.AccountStatusError {
		return domain.WrapError(domain.ErrAccountNotReady, fmt.Sprintf("wechat.oa account %q is not running (status=%s)", d.cfg.AccountID, status))
	}
	if status == domain.AccountStatusAuthRequired || status == domain.AccountStatusLoggedOut {
		return domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("wechat.oa account %q requires authentication", d.cfg.AccountID))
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
		ev.EventID = fmt.Sprintf("wc-evt-%d", d.seq)
	}
	if ev.AccountID == "" {
		ev.AccountID = d.cfg.AccountID
	}
	if ev.Platform == "" {
		ev.Platform = Platform
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = d.now()
	}
	select {
	case d.events <- ev:
	default:
	}
}

// getAccessToken returns a cached access_token if not yet expired, or fetches a
// new one from /cgi-bin/token using the injectable clock d.now.
func (d *Driver) getAccessToken(ctx context.Context, forceRefresh bool) (string, error) {
	d.tokenMu.Lock()
	defer d.tokenMu.Unlock()

	now := d.now()
	if !forceRefresh && d.accessToken != "" && now.Before(d.tokenExpiry) {
		return d.accessToken, nil
	}

	u := fmt.Sprintf("%s/cgi-bin/token?grant_type=client_credential&appid=%s&secret=%s",
		d.apiBaseURL, url.QueryEscape(d.appID), url.QueryEscape(d.appSecret))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build token request: %v", err))
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("fetch access_token transport error: %v", err), domain.WithRetryable(true, 0))
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("read access_token response: %v", err), domain.WithRetryable(true, 0))
	}

	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &tr); err != nil {
		if resp.StatusCode >= 400 {
			return "", mapWeChatError(resp.StatusCode, resp.Header, 0, "")
		}
		return "", domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode access_token response: %v", err), domain.WithRetryable(true, 0))
	}
	if resp.StatusCode >= 400 || tr.ErrCode != 0 {
		return "", mapWeChatError(resp.StatusCode, resp.Header, tr.ErrCode, tr.ErrMsg)
	}
	if tr.AccessToken == "" {
		return "", domain.WrapError(domain.ErrAuthRequired, "wechat token endpoint returned empty access_token")
	}

	ttl := time.Duration(tr.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 7200 * time.Second
	}
	// Apply a 60-second safety margin (or half TTL for short test TTLs).
	margin := 60 * time.Second
	if ttl <= 2*margin {
		margin = ttl / 5
	}
	d.accessToken = tr.AccessToken
	d.tokenExpiry = now.Add(ttl - margin)
	return d.accessToken, nil
}

func (d *Driver) invalidateToken() {
	d.tokenMu.Lock()
	d.accessToken = ""
	d.tokenExpiry = time.Time{}
	d.tokenMu.Unlock()
}

func (d *Driver) callJSON(ctx context.Context, method, apiPath string, query url.Values, payload any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := d.getAccessToken(ctx, attempt > 0)
		if err != nil {
			return err
		}
		q := url.Values{}
		for k, vs := range query {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		q.Set("access_token", tok)
		fullURL := fmt.Sprintf("%s%s?%s", d.apiBaseURL, apiPath, q.Encode())

		var bodyReader io.Reader
		if payload != nil {
			b, err := json.Marshal(payload)
			if err != nil {
				return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("marshal wechat %s request: %v", apiPath, err))
			}
			bodyReader = bytes.NewReader(b)
		}

		req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build wechat %s request: %v", apiPath, err))
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}

		resp, err := d.httpClient.Do(req)
		if err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("wechat %s transport error: %v", apiPath, err), domain.WithRetryable(true, 0))
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if readErr != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("read wechat %s response: %v", apiPath, readErr), domain.WithRetryable(true, 0))
		}

		var errBody wcErrorBody
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &errBody)
		}
		if isTokenExpiredCode(errBody.ErrCode) && attempt == 0 {
			d.invalidateToken()
			continue
		}
		if resp.StatusCode >= 400 || errBody.ErrCode != 0 {
			return mapWeChatError(resp.StatusCode, resp.Header, errBody.ErrCode, errBody.ErrMsg)
		}
		if out != nil && len(raw) > 0 {
			if err := json.Unmarshal(raw, out); err != nil {
				return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode wechat %s response: %v", apiPath, err), domain.WithRetryable(true, 0))
			}
		}
		return nil
	}
	return domain.WrapError(domain.ErrAuthRequired, "wechat access_token refresh exhausted")
}

func (d *Driver) callMultipart(ctx context.Context, apiPath string, query url.Values, fields map[string]string, fileField, filename string, data []byte, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := d.getAccessToken(ctx, attempt > 0)
		if err != nil {
			return err
		}
		q := url.Values{}
		for k, vs := range query {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		q.Set("access_token", tok)

		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range fields {
			if err := mw.WriteField(k, v); err != nil {
				return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("write multipart field %s: %v", k, err))
			}
		}
		if filename == "" {
			filename = "media.bin"
		}
		fw, err := mw.CreateFormFile(fileField, filename)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("create multipart file: %v", err))
		}
		if _, err := fw.Write(data); err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("write multipart bytes: %v", err))
		}
		if err := mw.Close(); err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("close multipart writer: %v", err))
		}

		fullURL := fmt.Sprintf("%s%s?%s", d.apiBaseURL, apiPath, q.Encode())
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, &buf)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build multipart request: %v", err))
		}
		req.Header.Set("Content-Type", mw.FormDataContentType())

		resp, err := d.httpClient.Do(req)
		if err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("wechat multipart transport error: %v", err), domain.WithRetryable(true, 0))
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if readErr != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("read multipart response: %v", readErr), domain.WithRetryable(true, 0))
		}

		var errBody wcErrorBody
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &errBody)
		}
		if isTokenExpiredCode(errBody.ErrCode) && attempt == 0 {
			d.invalidateToken()
			continue
		}
		if resp.StatusCode >= 400 || errBody.ErrCode != 0 {
			return mapWeChatError(resp.StatusCode, resp.Header, errBody.ErrCode, errBody.ErrMsg)
		}
		if out != nil && len(raw) > 0 {
			if err := json.Unmarshal(raw, out); err != nil {
				return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode multipart response: %v", err), domain.WithRetryable(true, 0))
			}
		}
		return nil
	}
	return domain.WrapError(domain.ErrAuthRequired, "wechat access_token refresh exhausted")
}
