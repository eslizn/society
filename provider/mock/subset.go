package mock

import (
	"context"
	"io"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

type mockDriverAccessor interface {
	mockDriver() *Driver
}

// AsDriver extracts the underlying *Driver from a full or port-subset mock driver,
// walking any provider.Unwrapper decorator chain.
func AsDriver(drv provider.AccountDriver) (*Driver, bool) {
	for cur := drv; cur != nil; {
		if d, ok := cur.(*Driver); ok {
			return d, true
		}
		if acc, ok := cur.(mockDriverAccessor); ok {
			return acc.mockDriver(), true
		}
		u, ok := cur.(provider.Unwrapper)
		if !ok {
			break
		}
		next := u.UnwrapDriver()
		if next == nil || next == cur {
			break
		}
		cur = next
	}
	return nil, false
}

// coreAdapter is the terminal node of a port-subset decorator chain. It exposes
// only AccountDriver (zero optional ports) and does NOT implement Unwrapper.
type coreAdapter struct{ d *Driver }

func (a *coreAdapter) Descriptor() provider.ProviderDescriptor          { return a.d.Descriptor() }
func (a *coreAdapter) Start(ctx context.Context) error                  { return a.d.Start(ctx) }
func (a *coreAdapter) Stop(ctx context.Context) error                   { return a.d.Stop(ctx) }
func (a *coreAdapter) Health(ctx context.Context) provider.HealthReport { return a.d.Health(ctx) }
func (a *coreAdapter) ResolveCapabilities(ctx context.Context) capability.Report {
	return a.d.ResolveCapabilities(ctx)
}
func (a *coreAdapter) Events() <-chan domain.EventEnvelope { return a.d.Events() }
func (a *coreAdapter) mockDriver() *Driver                 { return a.d }

// Single-port Unwrapper chain nodes: composing only the enabled ports produces
// any of the 2^9 possible subsets with zero reflection so provider.As[Port]
// discovers strictly the configured optional ports.

type authNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *authNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *authNode) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	return n.d.StartAuth(ctx, req)
}
func (n *authNode) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	return n.d.SubmitAuth(ctx, sub)
}
func (n *authNode) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	return n.d.WatchAuth(ctx, sessionID)
}
func (n *authNode) Logout(ctx context.Context) error { return n.d.Logout(ctx) }

type messagingNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *messagingNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *messagingNode) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	return n.d.SendMessage(ctx, req)
}
func (n *messagingNode) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	return n.d.ReplyMessage(ctx, req)
}
func (n *messagingNode) RecallMessage(ctx context.Context, req provider.RecallMessageRequest) error {
	return n.d.RecallMessage(ctx, req)
}
func (n *messagingNode) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	return n.d.EditMessage(ctx, req)
}
func (n *messagingNode) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	return n.d.ForwardMessage(ctx, req)
}
func (n *messagingNode) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	return n.d.ListMessages(ctx, req)
}
func (n *messagingNode) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	return n.d.MarkRead(ctx, req)
}

type directoryNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *directoryNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *directoryNode) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	return n.d.ListTargets(ctx, req)
}
func (n *directoryNode) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	return n.d.GetContact(ctx, contactID)
}
func (n *directoryNode) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	return n.d.SearchContacts(ctx, req)
}
func (n *directoryNode) SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error) {
	return n.d.SetContactAlias(ctx, contactID, alias)
}
func (n *directoryNode) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	return n.d.SyncDirectory(ctx, req)
}
func (n *directoryNode) HandleFriendship(ctx context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return n.d.HandleFriendship(ctx, req)
}

type roomModNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *roomModNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *roomModNode) GetRoom(ctx context.Context, roomID string) (domain.Room, error) {
	return n.d.GetRoom(ctx, roomID)
}
func (n *roomModNode) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	return n.d.ListRoomMembers(ctx, req)
}
func (n *roomModNode) AddRoomMembers(ctx context.Context, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	return n.d.AddRoomMembers(ctx, req)
}
func (n *roomModNode) RemoveRoomMembers(ctx context.Context, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	return n.d.RemoveRoomMembers(ctx, req)
}
func (n *roomModNode) SetRoomTopic(ctx context.Context, roomID, topic string) (domain.Room, error) {
	return n.d.SetRoomTopic(ctx, roomID, topic)
}
func (n *roomModNode) SetRoomAnnounce(ctx context.Context, roomID, announcement string) (domain.Room, error) {
	return n.d.SetRoomAnnounce(ctx, roomID, announcement)
}
func (n *roomModNode) RestrictMember(ctx context.Context, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	return n.d.RestrictMember(ctx, req)
}
func (n *roomModNode) PinMessage(ctx context.Context, req provider.PinMessageRequest) (bool, error) {
	return n.d.PinMessage(ctx, req)
}

type publishingNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *publishingNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *publishingNode) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	return n.d.PublishContent(ctx, req)
}
func (n *publishingNode) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return n.d.SaveDraft(ctx, req)
}
func (n *publishingNode) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	return n.d.SchedulePublish(ctx, req)
}
func (n *publishingNode) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	return n.d.GetPublishStatus(ctx, publicationID)
}
func (n *publishingNode) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	return n.d.DeletePublication(ctx, req)
}

type engagementNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *engagementNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *engagementNode) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	return n.d.ListComments(ctx, req)
}
func (n *engagementNode) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	return n.d.ReplyComment(ctx, req)
}
func (n *engagementNode) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	return n.d.DeleteComment(ctx, req)
}
func (n *engagementNode) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	return n.d.PinComment(ctx, req)
}
func (n *engagementNode) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	return n.d.SetReaction(ctx, req)
}

type mediaNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *mediaNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *mediaNode) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	return n.d.UploadMedia(ctx, req)
}
func (n *mediaNode) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	return n.d.DownloadMedia(ctx, ref)
}
func (n *mediaNode) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	return n.d.ResolveMediaRef(ctx, ref)
}

type analyticsNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *analyticsNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *analyticsNode) GetAccountMetrics(ctx context.Context, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	return n.d.GetAccountMetrics(ctx, req)
}
func (n *analyticsNode) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	return n.d.GetContentMetrics(ctx, req)
}

type webhookNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *webhookNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *webhookNode) WebhookSpec() provider.WebhookSpec    { return n.d.WebhookSpec() }
func (n *webhookNode) HandleWebhook(ctx context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	return n.d.HandleWebhook(ctx, req)
}

type profileNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *profileNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *profileNode) GetOwnProfile(ctx context.Context, req provider.GetOwnProfileRequest) (domain.OwnProfile, error) {
	return n.d.GetOwnProfile(ctx, req)
}
func (n *profileNode) UpdateOwnProfile(ctx context.Context, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	return n.d.UpdateOwnProfile(ctx, req)
}
func (n *profileNode) GetTextStatus(ctx context.Context) (domain.TextStatus, error) {
	return n.d.GetTextStatus(ctx)
}
func (n *profileNode) SetTextStatus(ctx context.Context, req provider.SetTextStatusRequest) (domain.TextStatus, error) {
	return n.d.SetTextStatus(ctx, req)
}
func (n *profileNode) ClearTextStatus(ctx context.Context) error { return n.d.ClearTextStatus(ctx) }
func (n *profileNode) SetTyping(ctx context.Context, req provider.SetTypingRequest) (provider.SetTypingResult, error) {
	return n.d.SetTyping(ctx, req)
}

type conversationNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *conversationNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *conversationNode) SearchMessages(ctx context.Context, req provider.SearchMessagesRequest) (provider.ListMessagesResult, error) {
	return n.d.SearchMessages(ctx, req)
}
func (n *conversationNode) TranslateMessage(ctx context.Context, req provider.TranslateMessageRequest) (domain.MessageTranslation, error) {
	return n.d.TranslateMessage(ctx, req)
}
func (n *conversationNode) TranscribeMessage(ctx context.Context, req provider.TranscribeMessageRequest) (domain.MessageTranscript, error) {
	return n.d.TranscribeMessage(ctx, req)
}
func (n *conversationNode) SetTargetSettings(ctx context.Context, req provider.SetTargetSettingsRequest) (domain.Target, error) {
	return n.d.SetTargetSettings(ctx, req)
}
func (n *conversationNode) CreateRoom(ctx context.Context, req provider.CreateRoomRequest) (domain.Room, error) {
	return n.d.CreateRoom(ctx, req)
}
func (n *conversationNode) LeaveRoom(ctx context.Context, req provider.LeaveRoomRequest) error {
	return n.d.LeaveRoom(ctx, req)
}
func (n *conversationNode) UpdateRoomSettings(ctx context.Context, req provider.UpdateRoomSettingsRequest) (domain.Room, error) {
	return n.d.UpdateRoomSettings(ctx, req)
}
func (n *conversationNode) GetRoomQRCode(ctx context.Context, roomID string) (domain.RoomQRCode, error) {
	return n.d.GetRoomQRCode(ctx, roomID)
}
func (n *conversationNode) UpdateContact(ctx context.Context, req provider.UpdateContactRequest) (domain.Contact, error) {
	return n.d.UpdateContact(ctx, req)
}
func (n *conversationNode) ListContactLabels(ctx context.Context) ([]domain.ContactLabel, error) {
	return n.d.ListContactLabels(ctx)
}
func (n *conversationNode) CreateContactLabel(ctx context.Context, req provider.CreateContactLabelRequest) (domain.ContactLabel, error) {
	return n.d.CreateContactLabel(ctx, req)
}
func (n *conversationNode) DeleteContactLabel(ctx context.Context, req provider.DeleteContactLabelRequest) error {
	return n.d.DeleteContactLabel(ctx, req)
}
func (n *conversationNode) ListFriendRequests(ctx context.Context, req provider.ListFriendRequestsRequest) (provider.ListFriendRequestsResult, error) {
	return n.d.ListFriendRequests(ctx, req)
}

type feedNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *feedNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *feedNode) ListFeed(ctx context.Context, req provider.ListFeedRequest) (provider.ListFeedResult, error) {
	return n.d.ListFeed(ctx, req)
}
func (n *feedNode) GetFeedItem(ctx context.Context, req provider.GetFeedItemRequest) (domain.Publication, error) {
	return n.d.GetFeedItem(ctx, req)
}
func (n *feedNode) PinFeedItem(ctx context.Context, req provider.PinFeedItemRequest) (domain.Publication, error) {
	return n.d.PinFeedItem(ctx, req)
}
func (n *feedNode) ReadArticle(ctx context.Context, req provider.ReadArticleRequest) (domain.ArticleContent, error) {
	return n.d.ReadArticle(ctx, req)
}
func (n *feedNode) ListSubscriptions(ctx context.Context, req provider.ListSubscriptionsRequest) (provider.ListSubscriptionsResult, error) {
	return n.d.ListSubscriptions(ctx, req)
}
func (n *feedNode) HandleSubscription(ctx context.Context, req provider.HandleSubscriptionRequest) (provider.HandleSubscriptionResult, error) {
	return n.d.HandleSubscription(ctx, req)
}

type collectionNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *collectionNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *collectionNode) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	return n.d.ListCollections(ctx, req)
}
func (n *collectionNode) GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error) {
	return n.d.GetCollection(ctx, itemID)
}
func (n *collectionNode) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	return n.d.SaveCollection(ctx, req)
}
func (n *collectionNode) UpdateCollection(ctx context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	return n.d.UpdateCollection(ctx, req)
}
func (n *collectionNode) DeleteCollection(ctx context.Context, itemID string) error {
	return n.d.DeleteCollection(ctx, itemID)
}
func (n *collectionNode) ListCollectionTags(ctx context.Context) ([]domain.CollectionTag, error) {
	return n.d.ListCollectionTags(ctx)
}

type paymentNode struct {
	provider.AccountDriver
	d *Driver
}

func (n *paymentNode) UnwrapDriver() provider.AccountDriver { return n.AccountDriver }
func (n *paymentNode) ListPayments(ctx context.Context, req provider.ListPaymentsRequest) (provider.ListPaymentsResult, error) {
	return n.d.ListPayments(ctx, req)
}
func (n *paymentNode) GetPayment(ctx context.Context, req provider.GetPaymentRequest) (domain.PaymentItem, error) {
	return n.d.GetPayment(ctx, req)
}
func (n *paymentNode) HandlePayment(ctx context.Context, req provider.HandlePaymentRequest) (domain.PaymentActionResult, error) {
	return n.d.HandlePayment(ctx, req)
}

func wrapSubsetDriver(drv *Driver, ports map[Port]bool) provider.AccountDriver {
	var cur provider.AccountDriver = &coreAdapter{d: drv}
	if ports[PortAuth] {
		cur = &authNode{AccountDriver: cur, d: drv}
	}
	if ports[PortMessaging] {
		cur = &messagingNode{AccountDriver: cur, d: drv}
	}
	if ports[PortDirectory] {
		cur = &directoryNode{AccountDriver: cur, d: drv}
	}
	if ports[PortRoomModeration] {
		cur = &roomModNode{AccountDriver: cur, d: drv}
	}
	if ports[PortPublishing] {
		cur = &publishingNode{AccountDriver: cur, d: drv}
	}
	if ports[PortEngagement] {
		cur = &engagementNode{AccountDriver: cur, d: drv}
	}
	if ports[PortMedia] {
		cur = &mediaNode{AccountDriver: cur, d: drv}
	}
	if ports[PortAnalytics] {
		cur = &analyticsNode{AccountDriver: cur, d: drv}
	}
	if ports[PortWebhookInbound] {
		cur = &webhookNode{AccountDriver: cur, d: drv}
	}
	if ports[PortProfile] {
		cur = &profileNode{AccountDriver: cur, d: drv}
	}
	if ports[PortConversation] {
		cur = &conversationNode{AccountDriver: cur, d: drv}
	}
	if ports[PortFeed] {
		cur = &feedNode{AccountDriver: cur, d: drv}
	}
	if ports[PortCollection] {
		cur = &collectionNode{AccountDriver: cur, d: drv}
	}
	if ports[PortPayment] {
		cur = &paymentNode{AccountDriver: cur, d: drv}
	}
	return cur
}
