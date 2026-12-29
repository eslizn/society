package sdk

import (
	"context"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
)

// -----------------------------------------------------------------------------
// ProvidersClient
// -----------------------------------------------------------------------------

// ProvidersClient queries registered platform providers.
type ProvidersClient struct {
	b Backend
}

func (p *ProvidersClient) List(ctx context.Context, filter engine.ProviderFilter) ([]provider.ProviderDescriptor, error) {
	return p.b.ListProviders(ctx, filter)
}

func (p *ProvidersClient) Get(ctx context.Context, providerID string) (provider.ProviderDescriptor, error) {
	return p.b.GetProvider(ctx, providerID)
}

// -----------------------------------------------------------------------------
// AccountsClient
// -----------------------------------------------------------------------------

// AccountsClient manages account CRUD, lifecycle, guardrails, and capabilities.
type AccountsClient struct {
	b Backend
}

func (a *AccountsClient) List(ctx context.Context, filter storage.AccountFilter) ([]domain.Account, error) {
	return a.b.ListAccounts(ctx, filter)
}

func (a *AccountsClient) Get(ctx context.Context, accountID string) (domain.Account, error) {
	return a.b.GetAccount(ctx, accountID)
}

func (a *AccountsClient) Create(ctx context.Context, req engine.CreateAccountRequest) (domain.Account, error) {
	return a.b.CreateAccount(ctx, req)
}

func (a *AccountsClient) Update(ctx context.Context, req engine.UpdateAccountRequest) (domain.Account, error) {
	return a.b.UpdateAccount(ctx, req)
}

func (a *AccountsClient) Delete(ctx context.Context, accountID string, force bool) error {
	return a.b.DeleteAccount(ctx, accountID, force)
}

func (a *AccountsClient) Start(ctx context.Context, accountID string) (domain.Account, error) {
	return a.b.StartAccount(ctx, accountID)
}

func (a *AccountsClient) Stop(ctx context.Context, accountID string) (domain.Account, error) {
	return a.b.StopAccount(ctx, accountID)
}

func (a *AccountsClient) SetWriteEnabled(ctx context.Context, accountID string, enabled bool, reason string) (domain.Account, error) {
	return a.b.SetWriteEnabled(ctx, accountID, enabled, reason)
}

func (a *AccountsClient) SetCooldown(ctx context.Context, accountID string, cooldown time.Duration) (domain.Account, error) {
	return a.b.SetCooldown(ctx, accountID, cooldown)
}

func (a *AccountsClient) Capabilities(ctx context.Context, accountID string) (capability.Report, error) {
	return a.b.GetCapabilities(ctx, accountID)
}

func (a *AccountsClient) Logout(ctx context.Context, accountID string) (domain.Account, error) {
	return a.b.LogoutAccount(ctx, accountID)
}

// -----------------------------------------------------------------------------
// AccountHandle (Capability-Aware Fluent Handle)
// -----------------------------------------------------------------------------

var (
	messagingCaps = []capability.Cap{
		capability.MessagingSend, capability.MessagingReply, capability.MessagingRecall,
		capability.MessagingEdit, capability.MessagingForward, capability.MessagingHistory,
		capability.MessagingMarkRead,
	}
	directoryCaps = []capability.Cap{
		capability.DirectoryTargets, capability.DirectoryContacts, capability.DirectoryAlias,
		capability.DirectorySync, capability.RoomFriendship,
	}
	roomModerationCaps = []capability.Cap{
		capability.RoomRead, capability.RoomMembers, capability.RoomTopic,
		capability.RoomAnnounce, capability.RoomModerate, capability.RoomPin,
	}
	publishingCaps = []capability.Cap{
		capability.PublishText, capability.PublishImage, capability.PublishGallery,
		capability.PublishVideo, capability.PublishArticleHTML, capability.PublishDraft,
		capability.PublishSchedule, capability.PublishDelete,
	}
	engagementCaps = []capability.Cap{
		capability.EngageCommentsRead, capability.EngageCommentsReply,
		capability.EngageCommentsDelete, capability.EngageCommentsPin, capability.EngageReaction,
	}
	mediaCaps = []capability.Cap{
		capability.MediaUpload, capability.MediaDownload,
	}
	analyticsCaps = []capability.Cap{
		capability.AnalyticsAccount, capability.AnalyticsContent,
	}
	authCaps = []capability.Cap{
		capability.AuthQR, capability.AuthCode, capability.AuthOAuth,
	}
	profileCaps = []capability.Cap{
		capability.ProfileRead, capability.ProfileWrite, capability.ProfileStatus, capability.PresenceTyping,
	}
	conversationCaps = []capability.Cap{
		capability.MessagingSearch, capability.MessagingTranslate, capability.MessagingTranscribe,
		capability.DirectoryTargetSettings, capability.DirectoryContactManage, capability.DirectoryLabelsRead,
		capability.RoomCreate, capability.RoomLeave, capability.RoomSettings, capability.RoomQRCode, capability.RoomFriendshipRead,
	}
	feedCaps = []capability.Cap{
		capability.FeedRead, capability.FeedPin, capability.FeedArticleRead,
		capability.SubscriptionRead, capability.SubscriptionWrite,
	}
	collectionCaps = []capability.Cap{
		capability.CollectionRead, capability.CollectionWrite,
	}
	paymentCaps = []capability.Cap{
		capability.PaymentRead, capability.PaymentAct,
	}
)

// AccountHandle binds to a single account and provides capability-gated typed
// accessors for Messaging, Directory, RoomModeration, Publishing, Engagement,
// Media, Analytics, and Auth.
type AccountHandle struct {
	mu  sync.RWMutex
	b   Backend
	acc domain.Account
}

// ID returns the bound account's identifier.
func (h *AccountHandle) ID() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.acc.AccountID
}

// Info returns the last-fetched domain.Account snapshot.
func (h *AccountHandle) Info() domain.Account {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.acc.Clone()
}

// Capabilities returns the account's resolved dual-layer capability.Report.
func (h *AccountHandle) Capabilities() capability.Report {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil {
		return capability.Report{}
	}
	return h.acc.Capabilities.Clone()
}

// HasCapability reports whether cap is currently active on this account.
func (h *AccountHandle) HasCapability(c capability.Cap) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.acc.Capabilities != nil && h.acc.Capabilities.Has(c)
}

// HasStaticCapability reports whether cap is statically declared by the provider.
func (h *AccountHandle) HasStaticCapability(c capability.Cap) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.acc.Capabilities != nil && h.acc.Capabilities.HasStatic(c)
}

// Refresh reloads live status and capabilities from the backend.
func (h *AccountHandle) Refresh(ctx context.Context) error {
	acc, err := h.b.GetAccount(ctx, h.ID())
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.acc = acc.Clone()
	h.mu.Unlock()
	return nil
}

// Start starts the account runtime and refreshes this handle's snapshot.
func (h *AccountHandle) Start(ctx context.Context) error {
	acc, err := h.b.StartAccount(ctx, h.ID())
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.acc = acc.Clone()
	h.mu.Unlock()
	return nil
}

// Stop gracefully stops the account runtime and refreshes this handle's snapshot.
func (h *AccountHandle) Stop(ctx context.Context) error {
	acc, err := h.b.StopAccount(ctx, h.ID())
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.acc = acc.Clone()
	h.mu.Unlock()
	return nil
}

// SetWriteEnabled toggles the account write guardrail and refreshes this handle.
func (h *AccountHandle) SetWriteEnabled(ctx context.Context, enabled bool, reason string) error {
	acc, err := h.b.SetWriteEnabled(ctx, h.ID(), enabled, reason)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.acc = acc.Clone()
	h.mu.Unlock()
	return nil
}

// SetCooldown configures the inter-write cooldown interval and refreshes this handle.
func (h *AccountHandle) SetCooldown(ctx context.Context, cooldown time.Duration) error {
	acc, err := h.b.SetCooldown(ctx, h.ID(), cooldown)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.acc = acc.Clone()
	h.mu.Unlock()
	return nil
}

// Messaging returns a typed MessagingClient if any messaging capability is active.
func (h *AccountHandle) Messaging() (*MessagingClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(messagingCaps...) {
		return nil, false
	}
	return &MessagingClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Directory returns a typed DirectoryClient if any directory capability is active.
func (h *AccountHandle) Directory() (*DirectoryClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(directoryCaps...) {
		return nil, false
	}
	return &DirectoryClient{b: h.b, accountID: h.acc.AccountID}, true
}

// RoomModeration returns a typed RoomModerationClient if any room capability is active.
func (h *AccountHandle) RoomModeration() (*RoomModerationClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(roomModerationCaps...) {
		return nil, false
	}
	return &RoomModerationClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Publishing returns a typed PublishingClient if any publishing capability is active
// (or temporarily suppressed solely by write/cooldown guardrails so GetStatus remains usable).
func (h *AccountHandle) Publishing() (*PublishingClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil || (!h.acc.Capabilities.HasAny(publishingCaps...) && !hasGuardrailOnlyDisabled(h.acc.Capabilities, publishingCaps...)) {
		return nil, false
	}
	return &PublishingClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Engagement returns a typed EngagementClient if any engagement capability is active.
func (h *AccountHandle) Engagement() (*EngagementClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(engagementCaps...) {
		return nil, false
	}
	return &EngagementClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Media returns an account-scoped media helper if any media capability is active.
func (h *AccountHandle) Media() (*AccountMediaClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(mediaCaps...) {
		return nil, false
	}
	return &AccountMediaClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Analytics returns a typed AnalyticsClient if any analytics capability is active.
func (h *AccountHandle) Analytics() (*AnalyticsClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(analyticsCaps...) {
		return nil, false
	}
	return &AnalyticsClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Auth returns a typed AuthClient if any auth capability is active (or statically
// declared while the account is in auth_required status).
func (h *AccountHandle) Auth() (*AuthClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil {
		return nil, false
	}
	if h.acc.Capabilities.HasAny(authCaps...) ||
		((h.acc.Status == domain.AccountStatusAuthRequired || h.acc.Status == domain.AccountStatusLoggedOut) && h.acc.Capabilities.StaticCaps.HasAny(authCaps...)) {
		return &AuthClient{b: h.b, accountID: h.acc.AccountID, handle: h}, true
	}
	return nil, false
}

// Profile returns a typed ProfileClient if any profile or presence capability is active.
func (h *AccountHandle) Profile() (*ProfileClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(profileCaps...) {
		return nil, false
	}
	return &ProfileClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Conversation returns a typed ConversationClient if any extended conversation capability is active
// (or temporarily suppressed solely by write/cooldown guardrails so read operations remain usable).
func (h *AccountHandle) Conversation() (*ConversationClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil || (!h.acc.Capabilities.HasAny(conversationCaps...) && !hasGuardrailOnlyDisabled(h.acc.Capabilities, conversationCaps...)) {
		return nil, false
	}
	return &ConversationClient{b: h.b, accountID: h.acc.AccountID}, true
}

func hasGuardrailOnlyDisabled(rep *capability.Report, caps ...capability.Cap) bool {
	if rep == nil {
		return false
	}
	for _, c := range caps {
		if !rep.StaticCaps.Has(c) {
			continue
		}
		if reason, ok := rep.Reason(c); ok &&
			(reason.Key == "capability.disabled.write_disabled" || reason.Key == "capability.disabled.cooldown_active") {
			return true
		}
	}
	return false
}

// Feed returns a typed FeedClient if any feed, article, or subscription capability is active.
func (h *AccountHandle) Feed() (*FeedClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(feedCaps...) {
		return nil, false
	}
	return &FeedClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Collections returns a typed CollectionClient if any collection capability is active.
func (h *AccountHandle) Collections() (*CollectionClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(collectionCaps...) {
		return nil, false
	}
	return &CollectionClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Payments returns a typed PaymentClient if any payment capability is active.
func (h *AccountHandle) Payments() (*PaymentClient, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(paymentCaps...) {
		return nil, false
	}
	return &PaymentClient{b: h.b, accountID: h.acc.AccountID}, true
}
