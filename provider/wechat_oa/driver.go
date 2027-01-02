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
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// Driver implements AccountDriver and 8 domain ports for wechat.oa.
type Driver struct {
	*providerkit.DriverBase
	providerkit.UnimplementedEntityPort
	providerkit.UnimplementedMessagingPort
	providerkit.UnimplementedContentPort
	providerkit.UnimplementedInteractionPort
	providerkit.UnimplementedInsightPort

	mu             sync.RWMutex
	httpClient     *http.Client
	customHTTP     bool
	appID          string
	appSecret      string
	webhookToken   string
	encodingAESKey string
	apiBaseURL     string

	tokenMu     sync.Mutex
	accessToken string
	tokenExpiry time.Time

	seq         uint64
	subscribers map[string]domain.Entity
	drafts      map[string]domain.ContentDraft
}

var (
	_ provider.AccountDriver      = (*Driver)(nil)
	_ provider.EntityPort         = (*Driver)(nil)
	_ provider.MessagingPort      = (*Driver)(nil)
	_ provider.ContentPort        = (*Driver)(nil)
	_ provider.RemoteDraftPort    = (*Driver)(nil)
	_ provider.InteractionPort    = (*Driver)(nil)
	_ provider.TaxonomyPort       = (*Driver)(nil)
	_ provider.MediaPort          = (*Driver)(nil)
	_ provider.InsightPort        = (*Driver)(nil)
	_ provider.WebhookInboundPort = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, host provider.HostServices, client *http.Client, customHTTP bool) *Driver {
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
		customHTTP = false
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
		DriverBase:     providerkit.NewDriverBase(cfg, host, desc, 128),
		httpClient:     client,
		customHTTP:     customHTTP,
		appID:          configString(cfg.Config, "app_id"),
		appSecret:      configString(cfg.Config, "app_secret"),
		webhookToken:   configString(cfg.Config, "webhook_token"),
		encodingAESKey: configString(cfg.Config, "encoding_aes_key"),
		apiBaseURL:     baseURL,
		subscribers:    make(map[string]domain.Entity),
		drafts:         make(map[string]domain.ContentDraft),
	}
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
		return providerkit.MapTransportError(ctx.Err())
	}
	gen, started := d.MarkStarted(domain.AccountStatusStarting, domain.SessionTierAuthenticated, "starting")
	if !started {
		return nil
	}
	if d.appID == "" || d.appSecret == "" {
		d.MarkStopped("wechat.oa requires app_id and app_secret")
		return domain.WrapError(domain.ErrAuthRequired, "wechat.oa requires non-empty app_id and app_secret")
	}
	if _, err := d.getAccessToken(ctx, false); err != nil {
		d.MarkStopped(err.Error())
		return err
	}
	if !d.IsActiveGen(gen) {
		return domain.WrapError(domain.ErrAccountNotReady, "wechat.oa driver stopped during start")
	}
	d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, fmt.Sprintf("online (app_id=%s)", d.appID))
	return nil
}

func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return providerkit.MapTransportError(ctx.Err())
	}
	d.MarkStopped("stopped")
	return nil
}

func (d *Driver) ResolveCapabilities(_ context.Context) capability.Report {
	rep := d.BaseCapabilities()
	rep.Notes = append(rep.Notes, i18n.Text{
		Key:     "wechat.oa.note.48h_window",
		Literal: "Customer service messages are permitted only within 48 hours of a follower's latest interaction.",
	})
	return rep
}

func (d *Driver) requireOnline() error {
	return d.RequireAuthenticated()
}

func (d *Driver) nextID(prefix string) string {
	d.mu.Lock()
	d.seq++
	id := fmt.Sprintf("%s-%d", prefix, d.seq)
	d.mu.Unlock()
	return id
}

func (d *Driver) getAccessToken(ctx context.Context, forceRefresh bool) (string, error) {
	d.tokenMu.Lock()
	defer d.tokenMu.Unlock()

	now := d.Now()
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
		return "", providerkit.MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := providerkit.ReadBounded(resp.Body, 4<<20)
	if err != nil {
		return "", err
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
			return providerkit.MapTransportError(err)
		}
		raw, readErr := providerkit.ReadBounded(resp.Body, 16<<20)
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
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
			return providerkit.MapTransportError(err)
		}
		raw, readErr := providerkit.ReadBounded(resp.Body, 16<<20)
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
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
