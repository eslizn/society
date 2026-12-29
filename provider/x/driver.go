package x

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
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

type xAuthWatcher struct {
	ch   chan domain.AuthChallenge
	done chan struct{}
	once sync.Once
}

func (w *xAuthWatcher) close() {
	w.once.Do(func() {
		close(w.done)
		close(w.ch)
	})
}

type xAuthSession struct {
	state        string
	codeVerifier string
	redirectURI  string
	challenge    domain.AuthChallenge
	watchers     map[*xAuthWatcher]struct{}
}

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

// Driver implements AccountDriver and 7 optional ports for x.api_v2.
type Driver struct {
	mu      sync.RWMutex
	tokenMu sync.Mutex

	desc             provider.ProviderDescriptor
	cfg              provider.AccountConfig
	host             provider.HostServices
	httpClient       *http.Client
	now              func() time.Time
	uploadChunkBytes int

	clientID      string
	clientSecret  string
	redirectURI   string
	apiBaseURL    string
	uploadBaseURL string
	authorizeURL  string
	scopes        string
	planTier      string

	accessToken  string
	refreshToken string
	tokenExpiry  time.Time
	me           *xUser

	lifeGen      uint64
	started      bool
	status       domain.AccountStatus
	statusMsg    string
	events       chan domain.EventEnvelope
	eventsClosed bool

	seq          uint64
	authSessions map[string]*xAuthSession
	targets      map[string]domain.Target
	contacts     map[string]domain.Contact
}

var (
	_ provider.AccountDriver  = (*Driver)(nil)
	_ provider.AuthPort       = (*Driver)(nil)
	_ provider.MessagingPort  = (*Driver)(nil)
	_ provider.DirectoryPort  = (*Driver)(nil)
	_ provider.PublishingPort = (*Driver)(nil)
	_ provider.EngagementPort = (*Driver)(nil)
	_ provider.MediaPort      = (*Driver)(nil)
	_ provider.AnalyticsPort  = (*Driver)(nil)
)

func newDriver(desc provider.ProviderDescriptor, cfg provider.AccountConfig, host provider.HostServices, client *http.Client, chunkBytes int) *Driver {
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

	return &Driver{
		desc:             desc,
		cfg:              cfg,
		host:             host,
		httpClient:       client,
		now:              nowFn,
		uploadChunkBytes: chunkBytes,
		clientID:         configString(cfg.Config, "client_id"),
		clientSecret:     configString(cfg.Config, "client_secret"),
		redirectURI:      configString(cfg.Config, "redirect_uri"),
		apiBaseURL:       apiBase,
		uploadBaseURL:    uploadBase,
		authorizeURL:     authURL,
		scopes:           scopes,
		planTier:         planTier,
		accessToken:      configString(cfg.Config, "access_token"),
		refreshToken:     configString(cfg.Config, "refresh_token"),
		status:           domain.AccountStatusStopped,
		statusMsg:        "stopped",
		events:           make(chan domain.EventEnvelope, 128),
		authSessions:     make(map[string]*xAuthSession),
		targets:          make(map[string]domain.Target),
		contacts:         make(map[string]domain.Contact),
	}
}

func (d *Driver) Descriptor() provider.ProviderDescriptor { return d.desc }

// Start brings the driver online if an access_token is present (verifying via /2/users/me),
// or enters auth_required ready for OAuth 2.0 PKCE StartAuth.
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
		me, err := d.fetchMe(ctx)
		if err != nil {
			return err
		}
		d.mu.Lock()
		if d.lifeGen != gen {
			d.mu.Unlock()
			return domain.WrapError(domain.ErrAccountNotReady, "x.api_v2 driver stopped during start")
		}
		if d.eventsClosed || d.events == nil {
			d.events = make(chan domain.EventEnvelope, 128)
			d.eventsClosed = false
		}
		d.me = &me
		d.started = true
		d.status = domain.AccountStatusOnline
		d.statusMsg = fmt.Sprintf("online as @%s", me.Username)
		d.mu.Unlock()
		return nil
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.lifeGen != gen {
		return domain.WrapError(domain.ErrAccountNotReady, "x.api_v2 driver stopped during start")
	}
	if d.eventsClosed || d.events == nil {
		d.events = make(chan domain.EventEnvelope, 128)
		d.eventsClosed = false
	}
	d.started = true
	d.status = domain.AccountStatusAuthRequired
	d.statusMsg = "OAuth 2.0 PKCE authentication required"
	return nil
}

// Stop gracefully shuts down the driver and closes watchers and event stream.
func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return wrapTransportError("context", ctx.Err())
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lifeGen++
	if !d.started {
		d.status = domain.AccountStatusStopped
		d.statusMsg = "stopped"
		return nil
	}
	d.started = false
	d.status = domain.AccountStatusStopped
	d.statusMsg = "stopped"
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
	}
	if d.me != nil {
		details["user_id"] = d.me.ID
		details["username"] = d.me.Username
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
	planTier := d.planTier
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
		switch planTier {
		case "free":
			reason := i18n.Text{
				Key:     "x.capability.plan_tier_basic_required",
				Literal: "Requires X API Basic or higher tier",
			}
			for _, c := range []capability.Cap{
				capability.MessagingSend,
				capability.MessagingHistory,
				capability.EngageCommentsRead,
				capability.AnalyticsAccount,
				capability.AnalyticsContent,
			} {
				if rep.ActiveCaps.Has(c) {
					rep.Disable(c, reason)
				}
			}
			rep.Notes = append(rep.Notes, i18n.Text{
				Key:     "x.capability.plan_tier_free",
				Literal: "X API plan_tier=free: DMs, comment reads, and analytics are restricted",
			})
		case "basic":
			rep.Notes = append(rep.Notes, i18n.Text{
				Key:     "x.capability.plan_tier_basic",
				Literal: "X API plan_tier=basic: lower rate limits apply to reads and DMs",
			})
		}
	case domain.AccountStatusAuthRequired, domain.AccountStatusLoggedOut:
		reason := i18n.Text{
			Key:     "x.capability.auth_required",
			Literal: "X account requires OAuth 2.0 PKCE authentication",
		}
		for _, c := range static.Slice() {
			cat := capability.Category(c)
			if cat == "runtime" || cat == "auth" {
				rep.ActiveCaps.Add(c)
			} else {
				rep.Disable(c, reason)
			}
		}
	default:
		reason := i18n.Text{
			Key:     "x.capability.stopped",
			Literal: "X account is stopped",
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

// ExportSession exports the OAuth 2.0 token bundle as JSON for encrypted persistence.
func (d *Driver) ExportSession(ctx context.Context) (string, error) {
	if err := d.requireOnline(); err != nil {
		return "", err
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.accessToken == "" {
		return "", domain.WrapError(domain.ErrAuthRequired, "no active X OAuth 2.0 access token")
	}
	sess := map[string]any{
		"access_token":  d.accessToken,
		"refresh_token": d.refreshToken,
	}
	if !d.tokenExpiry.IsZero() {
		sess["expires_at"] = d.tokenExpiry.UTC().Format(time.RFC3339)
	}
	if d.me != nil {
		sess["user_id"] = d.me.ID
		sess["username"] = d.me.Username
	}
	b, _ := json.Marshal(sess)
	return string(b), nil
}

// GetSessionConfigPatch returns non-empty OAuth tokens for encrypted persistence.
func (d *Driver) GetSessionConfigPatch(_ context.Context) (map[string]any, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	patch := make(map[string]any)
	if d.accessToken != "" {
		patch["access_token"] = d.accessToken
	}
	if d.refreshToken != "" {
		patch["refresh_token"] = d.refreshToken
	}
	if len(patch) == 0 {
		return nil, nil
	}
	return patch, nil
}

// ClearSessionConfigKeys returns OAuth token config keys to strip on Logout.
func (d *Driver) ClearSessionConfigKeys() []string {
	return []string{"access_token", "refresh_token"}
}

func (d *Driver) requireStarted() error {
	d.mu.RLock()
	started, status := d.started, d.status
	d.mu.RUnlock()
	if !started || status == domain.AccountStatusStopped || status == domain.AccountStatusError {
		return domain.WrapError(domain.ErrAccountNotReady, fmt.Sprintf("x.api_v2 account %q is not running (status=%s)", d.cfg.AccountID, status))
	}
	return nil
}

func (d *Driver) requireOnline() error {
	d.mu.RLock()
	started, status := d.started, d.status
	d.mu.RUnlock()
	if !started || status == domain.AccountStatusStopped || status == domain.AccountStatusError {
		return domain.WrapError(domain.ErrAccountNotReady, fmt.Sprintf("x.api_v2 account %q is not running (status=%s)", d.cfg.AccountID, status))
	}
	if status == domain.AccountStatusAuthRequired || status == domain.AccountStatusLoggedOut {
		return domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("x.api_v2 account %q requires OAuth 2.0 authentication", d.cfg.AccountID))
	}
	return nil
}

func (d *Driver) nextIDLocked(prefix string) string {
	d.seq++
	return fmt.Sprintf("%s-%d", prefix, d.seq)
}

func (d *Driver) emitEventLocked(ev domain.EventEnvelope) {
	if d.eventsClosed || d.events == nil {
		return
	}
	if ev.EventID == "" {
		ev.EventID = d.nextIDLocked("x-evt")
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

func (d *Driver) currentToken(ctx context.Context) (string, error) {
	d.mu.RLock()
	tok := d.accessToken
	refresh := d.refreshToken
	expiry := d.tokenExpiry
	d.mu.RUnlock()

	if tok == "" {
		return "", domain.WrapError(domain.ErrAuthRequired, "x.api_v2 access_token is not configured")
	}
	if !expiry.IsZero() && !d.now().Before(expiry) && refresh != "" {
		if err := d.refreshAccessToken(ctx, tok); err != nil {
			return "", err
		}
		d.mu.RLock()
		tok = d.accessToken
		d.mu.RUnlock()
	}
	return tok, nil
}

func (d *Driver) refreshAccessToken(ctx context.Context, staleToken string) error {
	d.tokenMu.Lock()
	defer d.tokenMu.Unlock()

	d.mu.RLock()
	curTok := d.accessToken
	refreshTok := d.refreshToken
	d.mu.RUnlock()
	if refreshTok == "" {
		return domain.WrapError(domain.ErrAuthRequired, "x.api_v2 refresh_token is not configured")
	}
	if curTok != "" && curTok != staleToken {
		return nil
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshTok},
		"client_id":     {d.clientID},
	}
	tokResp, err := d.exchangeTokenForm(ctx, form)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.accessToken = tokResp.AccessToken
	if tokResp.RefreshToken != "" {
		d.refreshToken = tokResp.RefreshToken
	}
	if tokResp.ExpiresIn > 0 {
		d.tokenExpiry = d.now().Add(time.Duration(tokResp.ExpiresIn)*time.Second - 30*time.Second)
	}
	d.mu.Unlock()
	return nil
}

type xTokenResponse struct {
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	AccessToken  string `json:"access_token"`
	Scope        string `json:"scope"`
	RefreshToken string `json:"refresh_token"`
}

func (d *Driver) exchangeTokenForm(ctx context.Context, form url.Values) (xTokenResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint := d.apiBaseURL + "/2/oauth2/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return xTokenResponse{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build oauth2 token request: %v", err))
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if d.clientSecret != "" {
		req.SetBasicAuth(d.clientID, d.clientSecret)
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return xTokenResponse{}, wrapTransportError("oauth2 token", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return xTokenResponse{}, wrapTransportError("read oauth2 token", err)
	}
	if resp.StatusCode >= 400 {
		return xTokenResponse{}, mapXError(resp.StatusCode, resp.Header, raw, d.now())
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
		tok, err := d.currentToken(ctx)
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
			return wrapTransportError("x "+apiPath, err)
		}

		raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if err != nil {
			return wrapTransportError("read x "+apiPath, err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			d.mu.RLock()
			hasRefresh := d.refreshToken != ""
			d.mu.RUnlock()
			if hasRefresh && d.refreshAccessToken(ctx, tok) == nil {
				continue
			}
		}
		if resp.StatusCode >= 400 {
			return mapXError(resp.StatusCode, resp.Header, raw, d.now())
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
