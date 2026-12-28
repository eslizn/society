package sdk

import (
	"context"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// ProfileClient exposes own-profile, text status, and typing indicator operations.
type ProfileClient struct {
	b         Backend
	accountID string
}

func (p *ProfileClient) GetOwnProfile(ctx context.Context, req provider.GetOwnProfileRequest) (domain.OwnProfile, error) {
	return p.b.GetOwnProfile(ctx, p.accountID, req)
}

func (p *ProfileClient) UpdateOwnProfile(ctx context.Context, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	return p.b.UpdateOwnProfile(ctx, p.accountID, req)
}

func (p *ProfileClient) GetTextStatus(ctx context.Context) (domain.TextStatus, error) {
	return p.b.GetTextStatus(ctx, p.accountID)
}

func (p *ProfileClient) SetTextStatus(ctx context.Context, req provider.SetTextStatusRequest) (domain.TextStatus, error) {
	return p.b.SetTextStatus(ctx, p.accountID, req)
}

func (p *ProfileClient) ClearTextStatus(ctx context.Context) error {
	return p.b.ClearTextStatus(ctx, p.accountID)
}

func (p *ProfileClient) SetTyping(ctx context.Context, req provider.SetTypingRequest) (provider.SetTypingResult, error) {
	return p.b.SetTyping(ctx, p.accountID, req)
}

// ConversationClient exposes search, translation, transcription, target/room/contact extensions, labels, and friend requests.
type ConversationClient struct {
	b         Backend
	accountID string
}

func (c *ConversationClient) SearchMessages(ctx context.Context, req provider.SearchMessagesRequest) (provider.ListMessagesResult, error) {
	return c.b.SearchMessages(ctx, c.accountID, req)
}

func (c *ConversationClient) TranslateMessage(ctx context.Context, req provider.TranslateMessageRequest) (domain.MessageTranslation, error) {
	return c.b.TranslateMessage(ctx, c.accountID, req)
}

func (c *ConversationClient) TranscribeMessage(ctx context.Context, req provider.TranscribeMessageRequest) (domain.MessageTranscript, error) {
	return c.b.TranscribeMessage(ctx, c.accountID, req)
}

func (c *ConversationClient) SetTargetSettings(ctx context.Context, req provider.SetTargetSettingsRequest) (domain.Target, error) {
	return c.b.SetTargetSettings(ctx, c.accountID, req)
}

func (c *ConversationClient) CreateRoom(ctx context.Context, req provider.CreateRoomRequest) (domain.Room, error) {
	return c.b.CreateRoom(ctx, c.accountID, req)
}

func (c *ConversationClient) LeaveRoom(ctx context.Context, req provider.LeaveRoomRequest) error {
	return c.b.LeaveRoom(ctx, c.accountID, req)
}

func (c *ConversationClient) UpdateRoomSettings(ctx context.Context, req provider.UpdateRoomSettingsRequest) (domain.Room, error) {
	return c.b.UpdateRoomSettings(ctx, c.accountID, req)
}

func (c *ConversationClient) GetRoomQRCode(ctx context.Context, roomID string) (domain.RoomQRCode, error) {
	return c.b.GetRoomQRCode(ctx, c.accountID, roomID)
}

func (c *ConversationClient) UpdateContact(ctx context.Context, req provider.UpdateContactRequest) (domain.Contact, error) {
	return c.b.UpdateContact(ctx, c.accountID, req)
}

func (c *ConversationClient) ListContactLabels(ctx context.Context) ([]domain.ContactLabel, error) {
	return c.b.ListContactLabels(ctx, c.accountID)
}

func (c *ConversationClient) CreateContactLabel(ctx context.Context, req provider.CreateContactLabelRequest) (domain.ContactLabel, error) {
	return c.b.CreateContactLabel(ctx, c.accountID, req)
}

func (c *ConversationClient) DeleteContactLabel(ctx context.Context, req provider.DeleteContactLabelRequest) error {
	return c.b.DeleteContactLabel(ctx, c.accountID, req)
}

func (c *ConversationClient) ListFriendRequests(ctx context.Context, req provider.ListFriendRequestsRequest) (provider.ListFriendRequestsResult, error) {
	return c.b.ListFriendRequests(ctx, c.accountID, req)
}

// FeedClient exposes social feed browsing/pinning, article extraction, and subscription management.
type FeedClient struct {
	b         Backend
	accountID string
}

func (f *FeedClient) ListFeed(ctx context.Context, req provider.ListFeedRequest) (provider.ListFeedResult, error) {
	return f.b.ListFeed(ctx, f.accountID, req)
}

func (f *FeedClient) GetFeedItem(ctx context.Context, req provider.GetFeedItemRequest) (domain.Publication, error) {
	return f.b.GetFeedItem(ctx, f.accountID, req)
}

func (f *FeedClient) PinFeedItem(ctx context.Context, req provider.PinFeedItemRequest) (domain.Publication, error) {
	return f.b.PinFeedItem(ctx, f.accountID, req)
}

func (f *FeedClient) ReadArticle(ctx context.Context, req provider.ReadArticleRequest) (domain.ArticleContent, error) {
	return f.b.ReadArticle(ctx, f.accountID, req)
}

func (f *FeedClient) ListSubscriptions(ctx context.Context, req provider.ListSubscriptionsRequest) (provider.ListSubscriptionsResult, error) {
	return f.b.ListSubscriptions(ctx, f.accountID, req)
}

func (f *FeedClient) HandleSubscription(ctx context.Context, req provider.HandleSubscriptionRequest) (provider.HandleSubscriptionResult, error) {
	return f.b.HandleSubscription(ctx, f.accountID, req)
}

// CollectionClient exposes favorites, bookmarks, notes, and collection tags.
type CollectionClient struct {
	b         Backend
	accountID string
}

func (c *CollectionClient) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	return c.b.ListCollections(ctx, c.accountID, req)
}

func (c *CollectionClient) GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error) {
	return c.b.GetCollection(ctx, c.accountID, itemID)
}

func (c *CollectionClient) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	return c.b.SaveCollection(ctx, c.accountID, req)
}

func (c *CollectionClient) UpdateCollection(ctx context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	return c.b.UpdateCollection(ctx, c.accountID, req)
}

func (c *CollectionClient) DeleteCollection(ctx context.Context, itemID string) error {
	return c.b.DeleteCollection(ctx, c.accountID, itemID)
}

func (c *CollectionClient) ListCollectionTags(ctx context.Context) ([]domain.CollectionTag, error) {
	return c.b.ListCollectionTags(ctx, c.accountID)
}

// PaymentClient exposes transfer and red-packet inspection and confirmation-guarded actions.
type PaymentClient struct {
	b         Backend
	accountID string
}

func (p *PaymentClient) ListPayments(ctx context.Context, req provider.ListPaymentsRequest) (provider.ListPaymentsResult, error) {
	return p.b.ListPayments(ctx, p.accountID, req)
}

func (p *PaymentClient) GetPayment(ctx context.Context, req provider.GetPaymentRequest) (domain.PaymentItem, error) {
	return p.b.GetPayment(ctx, p.accountID, req)
}

func (p *PaymentClient) HandlePayment(ctx context.Context, req provider.HandlePaymentRequest) (domain.PaymentActionResult, error) {
	return p.b.HandlePayment(ctx, p.accountID, req)
}
