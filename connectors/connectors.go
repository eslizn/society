// Package connectors defines the platform driver interfaces, semantic delivery
// errors, and platform catalog registry decoupling the hosting core from any
// specific IM or social network protocol.
package connectors

import (
	"context"
	"slices"
	"sync"
	"time"

	"go.laravel.com/web"

	"app/capabilities"
	"app/models"
	"app/plugins"
)

// Tier distinguishes direct official API drivers from external RPA executors.
type Tier string

const (
	TierOfficialAPI Tier = "official_api"
	TierRemoteRPA   Tier = "remote_rpa"
)

// AuthOption describes one account type / authentication path supported by a platform.
type AuthOption struct {
	AccountType string `json:"account_type"`
	AuthType    string `json:"auth_type"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Available   bool   `json:"available"`
}

// PlatformMeta describes a hosted IM or social platform for UI & discovery.
type PlatformMeta struct {
	Key         string       `json:"key"`
	Label       string       `json:"label"`
	Description string       `json:"description"`
	Icon        string       `json:"icon"`
	Tier        Tier         `json:"tier"`
	Category    string       `json:"category"` // "im" | "social" | "hybrid"
	Integrated  bool         `json:"integrated"`
	AuthOptions []AuthOption `json:"auth_options,omitempty"`
}

// ExecRequest passes a claimed delivery task and its resolved execution context
// to a platform Driver. Drivers may update Task.ActionType / Payload when
// transitioning across fallback steps (e.g. attachment -> source link).
type ExecRequest struct {
	Task          *models.DeliveryTask
	SourceAccount models.Account
	Executor      models.Account
	Target        *models.AccountTarget
	Payload       models.TaskPayload
	MaxAttempts   int
}

// ExecResult reports the outcome of one platform Driver.Execute invocation.
type ExecResult struct {
	Contacted       bool
	ResultCode      string
	SentMessageID   int64
	RemotePostID    string
	RemoteURL       string
	RecordRelayLoop bool
	AsyncWorkflow   bool
	WorkflowRunID   string
}

// Driver is the minimal core interface every integrated platform implements.
type Driver interface {
	Meta() PlatformMeta
	ResolveCapabilities(in capabilities.ResolveInput) capabilities.Resolution
	Execute(ctx context.Context, req ExecRequest) (ExecResult, error)
}

// WebhookOutcome carries the parsed inbound events and response builders for
// one verified platform webhook request.
type WebhookOutcome struct {
	ImmediateResponse *web.Response
	Events            []plugins.Event
	DedupePrefix      string
	AckResponse       *web.Response
	ReplyBuilder      func(replyText string) *web.Response
}

// WebhookDriver is optionally implemented by platforms accepting inbound HTTP webhooks.
type WebhookDriver interface {
	ParseWebhook(r *web.Request, account models.Account) WebhookOutcome
}

// AuthResult holds the normalized identity and encrypted credential bundle
// returned by OAuth or token onboarding flows.
type AuthResult struct {
	ExternalID     string
	Username       string
	DisplayName    string
	AccountType    string
	Credentials    map[string]any
	TokenExpiresAt *time.Time
	Meta           models.AccountMeta
}

// OAuthStartInput supplies state, callback URI, PKCE challenge, and options
// when initiating an OAuth2 redirect.
type OAuthStartInput struct {
	State         string
	RedirectURI   string
	CodeChallenge string
	AccountType   string
	Extra         map[string]string
}

// OAuthExchangeInput supplies the callback authorization code, PKCE verifier,
// and state options when finishing an OAuth2 redirect.
type OAuthExchangeInput struct {
	Code         string
	RedirectURI  string
	CodeVerifier string
	AccountType  string
	Extra        map[string]string
}

// OAuthDriver is optionally implemented by platforms using OAuth2 / OAuth2 PKCE.
type OAuthDriver interface {
	OAuthConfigured(ctx context.Context) bool
	AuthURL(ctx context.Context, in OAuthStartInput) (string, error)
	ExchangeCode(ctx context.Context, in OAuthExchangeInput) (*AuthResult, error)
	RefreshToken(ctx context.Context, account models.Account) (*AuthResult, error)
}

// TokenDriver is optionally implemented by token / AppID+Secret platforms.
type TokenDriver interface {
	ValidateAndConnect(ctx context.Context, input map[string]string) (*AuthResult, error)
}

// PollingDriver is optionally implemented by platforms that pull comments, DMs,
// or feed updates on a schedule instead of pushing webhooks.
type PollingDriver interface {
	PollInterval() time.Duration
	PollEvents(ctx context.Context, account models.Account, cursor string) ([]plugins.Event, string, error)
}

// TargetSyncDriver is optionally implemented by platforms that discover or sync
// remote targets (chats, groups, channels, collections, draft boxes).
type TargetSyncDriver interface {
	SyncTarget(ctx context.Context, account models.Account, ref string) (*models.AccountTarget, error)
}

// MetricPoint is one normalized analytics measurement returned by MetricsDriver.
type MetricPoint struct {
	Scope            string // "account" | "post"
	ExternalObjectID string
	ObjectTitle      string
	Followers        int64
	Following        int64
	PostsCount       int64
	Views            int64
	Likes            int64
	Comments         int64
	Shares           int64
	Extra            map[string]any
}

// MetricsDriver is optionally implemented by platforms exposing account or post analytics.
type MetricsDriver interface {
	FetchMetrics(ctx context.Context, account models.Account) ([]MetricPoint, error)
}

var (
	registryMu sync.RWMutex
	drivers    = map[string]Driver{}
	driverKeys []string
	planned    = []PlatformMeta{
		{
			Key:         models.PlatformWeChatOA,
			Label:       "WeChat Official Account",
			Description: "Draft box publishing, article distribution, customer service & keyword auto-replies via Official Account API.",
			Icon:        "megaphone",
			Tier:        TierOfficialAPI,
			Category:    "hybrid",
			Integrated:  false,
			AuthOptions: []AuthOption{
				{
					AccountType: models.AccountTypeService,
					AuthType:    models.AuthTypeToken,
					Label:       "Official Account (AppID & Secret)",
					Description: "Connect via Developer AppID/AppSecret and Webhook token.",
					Available:   false,
				},
			},
		},
		{
			Key:         models.PlatformInstagram,
			Label:       "Instagram",
			Description: "Image, carousel, and Reels publishing, comment replies, and insights via Meta Graph API (Professional/Business).",
			Icon:        "photo",
			Tier:        TierOfficialAPI,
			Category:    "social",
			Integrated:  false,
			AuthOptions: []AuthOption{
				{
					AccountType: models.AccountTypeBusiness,
					AuthType:    models.AuthTypeOAuth2,
					Label:       "Business / Creator (Meta OAuth)",
					Description: "Connect a Professional account linked to a Facebook Page.",
					Available:   false,
				},
			},
		},
		{
			Key:         models.PlatformX,
			Label:       "X (Twitter)",
			Description: "Post, media upload, thread publishing, mentions, and analytics via X API v2 (OAuth2 PKCE).",
			Icon:        "paperAirplane",
			Tier:        TierOfficialAPI,
			Category:    "social",
			Integrated:  false,
			AuthOptions: []AuthOption{
				{
					AccountType: models.AccountTypeStandard,
					AuthType:    models.AuthTypeOAuth2,
					Label:       "X Account (OAuth2 PKCE)",
					Description: "Capabilities adapt automatically to your X API tier.",
					Available:   false,
				},
			},
		},
		{
			Key:         models.PlatformDouyin,
			Label:       "Douyin",
			Description: "Short video publishing and comment/DM engagement via Open Platform or external RPA executor node.",
			Icon:        "film",
			Tier:        TierRemoteRPA,
			Category:    "social",
			Integrated:  false,
		},
		{
			Key:         models.PlatformWeChatChannels,
			Label:       "WeChat Channels",
			Description: "Short video drafts and publishing via external RPA executor node with QR session renewal.",
			Icon:        "film",
			Tier:        TierRemoteRPA,
			Category:    "social",
			Integrated:  false,
		},
		{
			Key:         models.PlatformXiaohongshu,
			Label:       "Xiaohongshu (XHS)",
			Description: "Image/video note publishing and comment monitoring via isolated external RPA executor node.",
			Icon:        "photo",
			Tier:        TierRemoteRPA,
			Category:    "social",
			Integrated:  false,
		},
	}
)

// Register registers an integrated platform driver and wires its capability resolver.
func Register(driver Driver) {
	if driver == nil {
		return
	}
	key := driver.Meta().Key
	if key == "" {
		return
	}

	registryMu.Lock()
	if _, exists := drivers[key]; !exists {
		driverKeys = append(driverKeys, key)
	}
	drivers[key] = driver
	registryMu.Unlock()

	capabilities.RegisterResolver(key, driver.ResolveCapabilities)
}

// Lookup returns the registered platform Driver for key.
func Lookup(key string) (Driver, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	d, ok := drivers[key]

	return d, ok
}

// All returns every integrated Driver in registration order.
func All() []Driver {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]Driver, 0, len(driverKeys))
	for _, key := range driverKeys {
		out = append(out, drivers[key])
	}

	return out
}

var canonicalPlatformOrder = []string{
	models.PlatformTelegram,
	models.PlatformWeChatOA,
	models.PlatformInstagram,
	models.PlatformX,
	models.PlatformXiaohongshu,
	models.PlatformDouyin,
	models.PlatformWeChatChannels,
}

// Catalog returns integrated platforms in canonical order followed by any
// remaining planned platform entries so the console displays the full matrix deterministically.
func Catalog() []PlatformMeta {
	registryMu.RLock()
	defer registryMu.RUnlock()

	seen := map[string]bool{}
	out := make([]PlatformMeta, 0, len(driverKeys)+len(planned))
	for _, key := range canonicalPlatformOrder {
		if drv, ok := drivers[key]; ok {
			meta := drv.Meta()
			meta.Integrated = true
			seen[key] = true
			out = append(out, meta)
		}
	}
	for _, key := range driverKeys {
		if seen[key] {
			continue
		}
		meta := drivers[key].Meta()
		meta.Integrated = true
		seen[key] = true
		out = append(out, meta)
	}
	for _, meta := range planned {
		if seen[meta.Key] {
			continue
		}
		out = append(out, meta)
	}

	return out
}

// PlatformLabel returns the canonical display label for a platform key.
func PlatformLabel(key string) string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	if d, ok := drivers[key]; ok {
		return d.Meta().Label
	}
	for _, meta := range planned {
		if meta.Key == key {
			return meta.Label
		}
	}

	return key
}

// IsIntegrated reports whether key has an active Driver registered.
func IsIntegrated(key string) bool {
	_, ok := Lookup(key)
	return ok
}

// PlannedKeys returns the list of roadmap platform keys without an active driver.
func PlannedKeys() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	var keys []string
	for _, meta := range planned {
		if _, ok := drivers[meta.Key]; !ok && !slices.Contains(keys, meta.Key) {
			keys = append(keys, meta.Key)
		}
	}

	return keys
}
