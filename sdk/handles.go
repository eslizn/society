package sdk

import (
	"context"
	"io"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
)

// -----------------------------------------------------------------------------
// ProvidersClient
// -----------------------------------------------------------------------------

// ProvidersClient queries registered local/remote providers and bridge nodes.
type ProvidersClient struct {
	b Backend
}

func (p *ProvidersClient) List(ctx context.Context, filter engine.ProviderFilter) ([]provider.ProviderDescriptor, error) {
	return p.b.ListProviders(ctx, filter)
}

func (p *ProvidersClient) Get(ctx context.Context, providerID string) (provider.ProviderDescriptor, error) {
	return p.b.GetProvider(ctx, providerID)
}

func (p *ProvidersClient) ListRemoteNodes(ctx context.Context, filter storage.RemoteNodeFilter) ([]domain.RemoteNodeInfo, error) {
	return p.b.ListRemoteNodes(ctx, filter)
}

func (p *ProvidersClient) GetRemoteNode(ctx context.Context, nodeID string) (domain.RemoteNodeInfo, error) {
	return p.b.GetRemoteNode(ctx, nodeID)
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
)

// AccountHandle binds to a single account and provides capability-gated typed
// accessors for Messaging, Directory, RoomModeration, Publishing, Engagement,
// Media, Analytics, and Auth.
type AccountHandle struct {
	b   Backend
	acc domain.Account
}

// ID returns the bound account's identifier.
func (h *AccountHandle) ID() string { return h.acc.AccountID }

// Info returns the last-fetched domain.Account snapshot.
func (h *AccountHandle) Info() domain.Account { return h.acc }

// Capabilities returns the account's resolved dual-layer capability.Report.
func (h *AccountHandle) Capabilities() capability.Report {
	if h.acc.Capabilities == nil {
		return capability.Report{}
	}
	return h.acc.Capabilities.Clone()
}

// HasCapability reports whether cap is currently active on this account.
func (h *AccountHandle) HasCapability(c capability.Cap) bool {
	return h.acc.Capabilities != nil && h.acc.Capabilities.Has(c)
}

// HasStaticCapability reports whether cap is statically declared by the provider.
func (h *AccountHandle) HasStaticCapability(c capability.Cap) bool {
	return h.acc.Capabilities != nil && h.acc.Capabilities.HasStatic(c)
}

// Refresh reloads live status and capabilities from the backend.
func (h *AccountHandle) Refresh(ctx context.Context) error {
	acc, err := h.b.GetAccount(ctx, h.acc.AccountID)
	if err != nil {
		return err
	}
	h.acc = acc
	return nil
}

// Start starts the account runtime and refreshes this handle's snapshot.
func (h *AccountHandle) Start(ctx context.Context) error {
	acc, err := h.b.StartAccount(ctx, h.acc.AccountID)
	if err != nil {
		return err
	}
	h.acc = acc
	return nil
}

// Stop gracefully stops the account runtime and refreshes this handle's snapshot.
func (h *AccountHandle) Stop(ctx context.Context) error {
	acc, err := h.b.StopAccount(ctx, h.acc.AccountID)
	if err != nil {
		return err
	}
	h.acc = acc
	return nil
}

// SetWriteEnabled toggles the account write guardrail and refreshes this handle.
func (h *AccountHandle) SetWriteEnabled(ctx context.Context, enabled bool, reason string) error {
	acc, err := h.b.SetWriteEnabled(ctx, h.acc.AccountID, enabled, reason)
	if err != nil {
		return err
	}
	h.acc = acc
	return nil
}

// SetCooldown configures the inter-write cooldown interval and refreshes this handle.
func (h *AccountHandle) SetCooldown(ctx context.Context, cooldown time.Duration) error {
	acc, err := h.b.SetCooldown(ctx, h.acc.AccountID, cooldown)
	if err != nil {
		return err
	}
	h.acc = acc
	return nil
}

// Messaging returns a typed MessagingClient if any messaging capability is active.
func (h *AccountHandle) Messaging() (*MessagingClient, bool) {
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(messagingCaps...) {
		return nil, false
	}
	return &MessagingClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Directory returns a typed DirectoryClient if any directory capability is active.
func (h *AccountHandle) Directory() (*DirectoryClient, bool) {
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(directoryCaps...) {
		return nil, false
	}
	return &DirectoryClient{b: h.b, accountID: h.acc.AccountID}, true
}

// RoomModeration returns a typed RoomModerationClient if any room capability is active.
func (h *AccountHandle) RoomModeration() (*RoomModerationClient, bool) {
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(roomModerationCaps...) {
		return nil, false
	}
	return &RoomModerationClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Publishing returns a typed PublishingClient if any publishing capability is active.
func (h *AccountHandle) Publishing() (*PublishingClient, bool) {
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(publishingCaps...) {
		return nil, false
	}
	return &PublishingClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Engagement returns a typed EngagementClient if any engagement capability is active.
func (h *AccountHandle) Engagement() (*EngagementClient, bool) {
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(engagementCaps...) {
		return nil, false
	}
	return &EngagementClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Media returns an account-scoped media helper if any media capability is active.
func (h *AccountHandle) Media() (*AccountMediaClient, bool) {
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(mediaCaps...) {
		return nil, false
	}
	return &AccountMediaClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Analytics returns a typed AnalyticsClient if any analytics capability is active.
func (h *AccountHandle) Analytics() (*AnalyticsClient, bool) {
	if h.acc.Capabilities == nil || !h.acc.Capabilities.HasAny(analyticsCaps...) {
		return nil, false
	}
	return &AnalyticsClient{b: h.b, accountID: h.acc.AccountID}, true
}

// Auth returns a typed AuthClient if any auth capability is active (or statically
// declared while the account is in auth_required status).
func (h *AccountHandle) Auth() (*AuthClient, bool) {
	if h.acc.Capabilities == nil {
		return nil, false
	}
	if h.acc.Capabilities.HasAny(authCaps...) ||
		(h.acc.Status == domain.AccountStatusAuthRequired && h.acc.Capabilities.StaticCaps.HasAny(authCaps...)) {
		return &AuthClient{b: h.b, accountID: h.acc.AccountID}, true
	}
	return nil, false
}

// -----------------------------------------------------------------------------
// Typed Capability Sub-Clients
// -----------------------------------------------------------------------------

// MessagingClient exposes symmetrical messaging operations bound to one account.
type MessagingClient struct {
	b         Backend
	accountID string
}

// SendText is a Wechaty-style convenience helper for sending a plain text message.
func (m *MessagingClient) SendText(ctx context.Context, targetID, text string, idempotencyKey ...string) (domain.Message, error) {
	req := provider.SendMessageRequest{
		TargetID: targetID,
		Kind:     domain.MessageKindText,
		Text:     text,
	}
	if len(idempotencyKey) > 0 {
		req.IdempotencyKey = idempotencyKey[0]
	}
	return m.b.SendMessage(ctx, m.accountID, req)
}

func (m *MessagingClient) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	return m.b.SendMessage(ctx, m.accountID, req)
}

func (m *MessagingClient) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	return m.b.ReplyMessage(ctx, m.accountID, req)
}

func (m *MessagingClient) RecallMessage(ctx context.Context, req provider.RecallMessageRequest) error {
	return m.b.RecallMessage(ctx, m.accountID, req)
}

func (m *MessagingClient) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	return m.b.EditMessage(ctx, m.accountID, req)
}

func (m *MessagingClient) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	return m.b.ForwardMessage(ctx, m.accountID, req)
}

func (m *MessagingClient) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	return m.b.ListMessages(ctx, m.accountID, req)
}

func (m *MessagingClient) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	return m.b.MarkRead(ctx, m.accountID, req)
}

// DirectoryClient exposes conversation target, contact, alias, sync, and friendship operations.
type DirectoryClient struct {
	b         Backend
	accountID string
}

func (d *DirectoryClient) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	return d.b.ListTargets(ctx, d.accountID, req)
}

func (d *DirectoryClient) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	return d.b.GetContact(ctx, d.accountID, contactID)
}

func (d *DirectoryClient) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	return d.b.SearchContacts(ctx, d.accountID, req)
}

func (d *DirectoryClient) SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error) {
	return d.b.SetContactAlias(ctx, d.accountID, contactID, alias)
}

func (d *DirectoryClient) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	return d.b.SyncDirectory(ctx, d.accountID, req)
}

func (d *DirectoryClient) HandleFriendship(ctx context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return d.b.HandleFriendship(ctx, d.accountID, req)
}

// RoomModerationClient exposes group room inspection, membership, and moderation operations.
type RoomModerationClient struct {
	b         Backend
	accountID string
}

func (r *RoomModerationClient) GetRoom(ctx context.Context, roomID string) (domain.Room, error) {
	return r.b.GetRoom(ctx, r.accountID, roomID)
}

func (r *RoomModerationClient) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	return r.b.ListRoomMembers(ctx, r.accountID, req)
}

func (r *RoomModerationClient) AddRoomMembers(ctx context.Context, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	return r.b.AddRoomMembers(ctx, r.accountID, req)
}

func (r *RoomModerationClient) RemoveRoomMembers(ctx context.Context, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	return r.b.RemoveRoomMembers(ctx, r.accountID, req)
}

func (r *RoomModerationClient) SetRoomTopic(ctx context.Context, roomID, topic string) (domain.Room, error) {
	return r.b.SetRoomTopic(ctx, r.accountID, roomID, topic)
}

func (r *RoomModerationClient) SetRoomAnnounce(ctx context.Context, roomID, announcement string) (domain.Room, error) {
	return r.b.SetRoomAnnounce(ctx, r.accountID, roomID, announcement)
}

func (r *RoomModerationClient) RestrictMember(ctx context.Context, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	return r.b.RestrictMember(ctx, r.accountID, req)
}

func (r *RoomModerationClient) PinMessage(ctx context.Context, req provider.PinMessageRequest) (bool, error) {
	return r.b.PinMessage(ctx, r.accountID, req)
}

// PublishingClient exposes content publishing, drafting, scheduling, and deletion.
type PublishingClient struct {
	b         Backend
	accountID string
}

func (p *PublishingClient) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	return p.b.PublishContent(ctx, p.accountID, req)
}

func (p *PublishingClient) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return p.b.SaveDraft(ctx, p.accountID, req)
}

func (p *PublishingClient) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	return p.b.SchedulePublish(ctx, p.accountID, req)
}

func (p *PublishingClient) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	return p.b.GetPublishStatus(ctx, p.accountID, publicationID)
}

func (p *PublishingClient) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	return p.b.DeletePublication(ctx, p.accountID, req)
}

// EngagementClient exposes comment listing/reply/pin/delete and reaction operations.
type EngagementClient struct {
	b         Backend
	accountID string
}

func (e *EngagementClient) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	return e.b.ListComments(ctx, e.accountID, req)
}

func (e *EngagementClient) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	return e.b.ReplyComment(ctx, e.accountID, req)
}

func (e *EngagementClient) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	return e.b.DeleteComment(ctx, e.accountID, req)
}

func (e *EngagementClient) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	return e.b.PinComment(ctx, e.accountID, req)
}

func (e *EngagementClient) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	return e.b.SetReaction(ctx, e.accountID, req)
}

// AccountMediaClient scopes hub media blob operations to an account.
type AccountMediaClient struct {
	b         Backend
	accountID string
}

func (m *AccountMediaClient) UploadBlob(ctx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, bool, error) {
	if meta.AccountID == "" {
		meta.AccountID = m.accountID
	}
	return m.b.UploadBlob(ctx, meta, r)
}

func (m *AccountMediaClient) DownloadBlob(ctx context.Context, sha256 string) (io.ReadCloser, domain.BlobMeta, error) {
	return m.b.DownloadBlob(ctx, sha256)
}

func (m *AccountMediaClient) GetBlobMeta(ctx context.Context, sha256 string) (domain.BlobMeta, error) {
	return m.b.GetBlobMeta(ctx, sha256)
}

func (m *AccountMediaClient) CreateSignedURL(ctx context.Context, sha256 string, ttl time.Duration) (string, time.Time, error) {
	return m.b.CreateSignedURL(ctx, sha256, ttl)
}

// AnalyticsClient fetches account-level and content-level metric snapshots.
type AnalyticsClient struct {
	b         Backend
	accountID string
}

func (a *AnalyticsClient) GetAccountMetrics(ctx context.Context, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	return a.b.GetAccountMetrics(ctx, a.accountID, req)
}

func (a *AnalyticsClient) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	return a.b.GetContentMetrics(ctx, a.accountID, req)
}

// AuthClient manages interactive account authentication flows and logout.
type AuthClient struct {
	b         Backend
	accountID string
}

func (a *AuthClient) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	return a.b.StartAuth(ctx, a.accountID, req)
}

func (a *AuthClient) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	return a.b.SubmitAuth(ctx, a.accountID, sub)
}

func (a *AuthClient) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	return a.b.WatchAuth(ctx, a.accountID, sessionID)
}

func (a *AuthClient) Logout(ctx context.Context) (domain.Account, error) {
	return a.b.LogoutAccount(ctx, a.accountID)
}

// -----------------------------------------------------------------------------
// PluginsClient
// -----------------------------------------------------------------------------

// PluginsClient manages installed automation plugins, logs, and isolated KV.
type PluginsClient struct {
	b Backend
}

func (p *PluginsClient) List(ctx context.Context, filter storage.PluginFilter) ([]domain.PluginRecord, error) {
	return p.b.ListPlugins(ctx, filter)
}

func (p *PluginsClient) Get(ctx context.Context, pluginID string) (domain.PluginRecord, error) {
	return p.b.GetPlugin(ctx, pluginID)
}

func (p *PluginsClient) Validate(ctx context.Context, rec domain.PluginRecord) (script.ValidationResult, error) {
	return p.b.ValidatePlugin(ctx, rec)
}

func (p *PluginsClient) Save(ctx context.Context, rec domain.PluginRecord) (domain.PluginRecord, error) {
	return p.b.SavePlugin(ctx, rec)
}

func (p *PluginsClient) SetEnabled(ctx context.Context, pluginID string, enabled bool) (domain.PluginRecord, error) {
	return p.b.SetPluginEnabled(ctx, pluginID, enabled)
}

func (p *PluginsClient) Delete(ctx context.Context, pluginID string, purgeKV bool) error {
	return p.b.DeletePlugin(ctx, pluginID, purgeKV)
}

func (p *PluginsClient) Logs(ctx context.Context, pluginID, level string, afterSeq int64, limit int) ([]script.LogEntry, error) {
	return p.b.GetPluginLogs(ctx, pluginID, level, afterSeq, limit)
}

func (p *PluginsClient) ListKV(ctx context.Context, pluginID, prefix string, limit int) ([]storage.PluginKVEntry, error) {
	return p.b.ListPluginKV(ctx, pluginID, prefix, limit)
}

func (p *PluginsClient) SetKV(ctx context.Context, pluginID, key, valueJSON string) (storage.PluginKVEntry, error) {
	return p.b.SetPluginKV(ctx, pluginID, key, valueJSON)
}

func (p *PluginsClient) DeleteKV(ctx context.Context, pluginID, key string) error {
	return p.b.DeletePluginKV(ctx, pluginID, key)
}
