package sdk

import (
	"context"
	"io"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
)

// ProvidersClient queries registered platform providers.
type ProvidersClient struct{ b Backend }

func (p *ProvidersClient) List(ctx context.Context, filter engine.ProviderFilter) ([]provider.ProviderDescriptor, error) {
	return p.b.ListProviders(ctx, filter)
}
func (p *ProvidersClient) Get(ctx context.Context, providerID string) (provider.ProviderDescriptor, error) {
	return p.b.GetProvider(ctx, providerID)
}

// AccountsClient manages account CRUD, lifecycle, guardrails, and capabilities.
type AccountsClient struct{ b Backend }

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
func (a *AccountsClient) SetCooldown(ctx context.Context, accountID string, defaultCooldown time.Duration, bucketOverrides map[capability.CooldownBucket]time.Duration) (domain.Account, error) {
	return a.b.SetCooldown(ctx, accountID, defaultCooldown, bucketOverrides)
}
func (a *AccountsClient) Capabilities(ctx context.Context, accountID string) (capability.Report, error) {
	return a.b.GetCapabilities(ctx, accountID)
}
func (a *AccountsClient) Logout(ctx context.Context, accountID string) (domain.Account, error) {
	return a.b.LogoutAccount(ctx, accountID)
}

// AccountHandle binds to an account ID and returns 12 non-nil single-value domain
// sub-clients directly (no stale cached capability snapshots).
type AccountHandle struct {
	b         Backend
	accountID string
}

func (h *AccountHandle) ID() string { return h.accountID }
func (h *AccountHandle) Get(ctx context.Context) (domain.Account, error) {
	return h.b.GetAccount(ctx, h.accountID)
}
func (h *AccountHandle) Start(ctx context.Context) error {
	_, err := h.b.StartAccount(ctx, h.accountID)
	return err
}
func (h *AccountHandle) Stop(ctx context.Context) error {
	_, err := h.b.StopAccount(ctx, h.accountID)
	return err
}
func (h *AccountHandle) Capabilities(ctx context.Context) (capability.Report, error) {
	return h.b.GetCapabilities(ctx, h.accountID)
}
func (h *AccountHandle) Can(ctx context.Context, c capability.Cap) (bool, error) {
	rep, err := h.b.GetCapabilities(ctx, h.accountID)
	if err != nil {
		return false, err
	}
	return rep.Has(c), nil
}
func (h *AccountHandle) SetWriteEnabled(ctx context.Context, enabled bool, reason string) error {
	_, err := h.b.SetWriteEnabled(ctx, h.accountID, enabled, reason)
	return err
}
func (h *AccountHandle) SetCooldown(ctx context.Context, defaultCooldown time.Duration, bucketOverrides map[capability.CooldownBucket]time.Duration) error {
	_, err := h.b.SetCooldown(ctx, h.accountID, defaultCooldown, bucketOverrides)
	return err
}

func (h *AccountHandle) Auth() *AuthClient          { return &AuthClient{b: h.b, id: h.accountID} }
func (h *AccountHandle) Entities() *EntityClient    { return &EntityClient{b: h.b, id: h.accountID} }
func (h *AccountHandle) Relations() *RelationClient { return &RelationClient{b: h.b, id: h.accountID} }
func (h *AccountHandle) Rooms() *RoomClient         { return &RoomClient{b: h.b, id: h.accountID} }
func (h *AccountHandle) Messaging() *MessagingClient {
	return &MessagingClient{b: h.b, id: h.accountID}
}
func (h *AccountHandle) Content() *ContentClient { return &ContentClient{b: h.b, id: h.accountID} }
func (h *AccountHandle) Interactions() *InteractionClient {
	return &InteractionClient{b: h.b, id: h.accountID}
}
func (h *AccountHandle) Collections() *CollectionClient {
	return &CollectionClient{b: h.b, id: h.accountID}
}
func (h *AccountHandle) Tags() *TagClient         { return &TagClient{b: h.b, id: h.accountID} }
func (h *AccountHandle) Watches() *WatchClient    { return &WatchClient{b: h.b, id: h.accountID} }
func (h *AccountHandle) Media() *MediaClient      { return &MediaClient{b: h.b, id: h.accountID} }
func (h *AccountHandle) Insights() *InsightClient { return &InsightClient{b: h.b, id: h.accountID} }

// 1. AuthClient
type AuthClient struct {
	b  Backend
	id string
}

// Methods returns the provider's declared authentication methods filtered by the
// account's live ActiveCaps when running (or all declared methods when stopped).
func (c *AuthClient) Methods(ctx context.Context) ([]provider.AuthMethodSpec, error) {
	acc, err := c.b.GetAccount(ctx, c.id)
	if err != nil {
		return nil, err
	}
	desc, err := c.b.GetProvider(ctx, acc.ProviderID)
	if err != nil {
		return nil, err
	}
	if acc.Status == domain.AccountStatusStopped || acc.Capabilities == nil {
		out := make([]provider.AuthMethodSpec, len(desc.AuthMethods))
		copy(out, desc.AuthMethods)
		return out, nil
	}
	var out []provider.AuthMethodSpec
	for _, spec := range desc.AuthMethods {
		capKey, ok := provider.CapForAuthMethod(spec.Method)
		if ok && acc.Capabilities.Has(capKey) {
			out = append(out, spec)
		}
	}
	return out, nil
}
func (c *AuthClient) Start(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	return c.b.StartAuth(ctx, c.id, req)
}
func (c *AuthClient) Get(ctx context.Context, sessionID string) (domain.AuthChallenge, error) {
	return c.b.GetAuth(ctx, c.id, sessionID)
}
func (c *AuthClient) Submit(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	return c.b.SubmitAuth(ctx, c.id, sub)
}

// SetTicket submits a session ticket (Cookie, web_session, auth_token+ct0, MTProto
// session_data, or pre-obtained OAuth tokens) in a single step without Start.
func (c *AuthClient) SetTicket(ctx context.Context, secret string, fields map[string]string) (domain.AuthChallenge, error) {
	return c.b.SubmitAuth(ctx, c.id, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Secret: secret,
		Fields: fields,
	})
}
func (c *AuthClient) Watch(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	return c.b.WatchAuth(ctx, c.id, sessionID)
}
func (c *AuthClient) Cancel(ctx context.Context, sessionID string) error {
	return c.b.CancelAuth(ctx, c.id, sessionID)
}
func (c *AuthClient) Logout(ctx context.Context) (domain.Account, error) {
	return c.b.LogoutAccount(ctx, c.id)
}

// 2. EntityClient
type EntityClient struct {
	b  Backend
	id string
}

func (c *EntityClient) Get(ctx context.Context, subj domain.SubjectRef) (domain.Entity, error) {
	return c.b.GetEntity(ctx, c.id, provider.GetEntityRequest{Subject: subj})
}
func (c *EntityClient) GetSelf(ctx context.Context) (domain.Entity, error) {
	return c.Get(ctx, domain.SelfSubject())
}
func (c *EntityClient) UpdateSelf(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	req.Subject = domain.SelfSubject()
	return c.b.UpdateEntity(ctx, c.id, req)
}
func (c *EntityClient) List(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	return c.b.ListEntities(ctx, c.id, req)
}
func (c *EntityClient) Search(ctx context.Context, kind domain.SubjectKind, query string, pageSize int32) (provider.ListEntitiesResult, error) {
	return c.b.ListEntities(ctx, c.id, provider.ListEntitiesRequest{Kind: kind, Query: query, IncludeRemote: true, PageSize: pageSize})
}
func (c *EntityClient) Update(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	return c.b.UpdateEntity(ctx, c.id, req)
}
func (c *EntityClient) GetQRCode(ctx context.Context, subj domain.SubjectRef) (*domain.QRCode, error) {
	ent, err := c.b.GetEntity(ctx, c.id, provider.GetEntityRequest{Subject: subj, IncludeQRCode: true})
	if err != nil {
		return nil, err
	}
	return ent.QRCode, nil
}
func (c *EntityClient) Sync(ctx context.Context, req provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	return c.b.SyncEntities(ctx, c.id, req)
}

// 3. RelationClient
type RelationClient struct {
	b  Backend
	id string
}

func (c *RelationClient) List(ctx context.Context, req provider.ListRelationsRequest) (provider.ListRelationsResult, error) {
	return c.b.ListRelations(ctx, c.id, req)
}
func (c *RelationClient) Act(ctx context.Context, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	return c.b.ActRelation(ctx, c.id, req)
}
func (c *RelationClient) Follow(ctx context.Context, target domain.SubjectRef) (provider.ActRelationResult, error) {
	return c.Act(ctx, provider.ActRelationRequest{Target: target, Action: domain.RelationActionFollow})
}
func (c *RelationClient) Unfollow(ctx context.Context, target domain.SubjectRef) (provider.ActRelationResult, error) {
	return c.Act(ctx, provider.ActRelationRequest{Target: target, Action: domain.RelationActionUnfollow})
}
func (c *RelationClient) RequestFriend(ctx context.Context, userID, greeting string) (provider.ActRelationResult, error) {
	return c.Act(ctx, provider.ActRelationRequest{Target: domain.UserSubject(userID), Action: domain.RelationActionRequest, Greeting: greeting})
}
func (c *RelationClient) AcceptFriend(ctx context.Context, requestID string) (provider.ActRelationResult, error) {
	return c.Act(ctx, provider.ActRelationRequest{RequestID: requestID, Action: domain.RelationActionAccept})
}
func (c *RelationClient) RejectFriend(ctx context.Context, requestID string) (provider.ActRelationResult, error) {
	return c.Act(ctx, provider.ActRelationRequest{RequestID: requestID, Action: domain.RelationActionReject})
}
func (c *RelationClient) RemoveFriend(ctx context.Context, userID string) (provider.ActRelationResult, error) {
	return c.Act(ctx, provider.ActRelationRequest{Target: domain.UserSubject(userID), Action: domain.RelationActionRemove})
}
func (c *RelationClient) Block(ctx context.Context, target domain.SubjectRef) (provider.ActRelationResult, error) {
	return c.Act(ctx, provider.ActRelationRequest{Target: target, Action: domain.RelationActionBlock})
}
func (c *RelationClient) Unblock(ctx context.Context, target domain.SubjectRef) (provider.ActRelationResult, error) {
	return c.Act(ctx, provider.ActRelationRequest{Target: target, Action: domain.RelationActionUnblock})
}
func (c *RelationClient) Star(ctx context.Context, target domain.SubjectRef, active bool) (provider.ActRelationResult, error) {
	act := domain.RelationActionStar
	if !active {
		act = domain.RelationActionUnstar
	}
	return c.Act(ctx, provider.ActRelationRequest{Target: target, Action: act})
}
func (c *RelationClient) ClickMenu(ctx context.Context, oaID, menuKey string) (provider.ActRelationResult, error) {
	return c.Act(ctx, provider.ActRelationRequest{Target: domain.OfficialAccountSubject(oaID), Action: domain.RelationActionMenuClick, MenuKey: menuKey})
}

// 4. RoomClient
type RoomClient struct {
	b  Backend
	id string
}

func (c *RoomClient) Create(ctx context.Context, req provider.CreateRoomRequest) (domain.Entity, error) {
	return c.b.CreateRoom(ctx, c.id, req)
}
func (c *RoomClient) Leave(ctx context.Context, roomID string) error {
	return c.b.LeaveRoom(ctx, c.id, provider.LeaveRoomRequest{Room: domain.RoomSubject(roomID)})
}
func (c *RoomClient) ListMembers(ctx context.Context, roomID string, pageSize int32, pageToken string) (provider.ListRoomMembersResult, error) {
	return c.b.ListRoomMembers(ctx, c.id, provider.ListRoomMembersRequest{Room: domain.RoomSubject(roomID), PageSize: pageSize, PageToken: pageToken})
}
func (c *RoomClient) AddMembers(ctx context.Context, roomID string, memberIDs ...string) (provider.MutateRoomMembersResult, error) {
	return c.b.MutateRoomMembers(ctx, c.id, provider.MutateRoomMembersRequest{Room: domain.RoomSubject(roomID), Action: domain.MemberMutationAdd, MemberIDs: memberIDs})
}
func (c *RoomClient) RemoveMembers(ctx context.Context, roomID string, memberIDs ...string) (provider.MutateRoomMembersResult, error) {
	return c.b.MutateRoomMembers(ctx, c.id, provider.MutateRoomMembersRequest{Room: domain.RoomSubject(roomID), Action: domain.MemberMutationRemove, MemberIDs: memberIDs})
}
func (c *RoomClient) SetAdmins(ctx context.Context, roomID string, add bool, memberIDs ...string) (provider.MutateRoomMembersResult, error) {
	act := domain.MemberMutationSetAdmin
	if !add {
		act = domain.MemberMutationUnsetAdmin
	}
	return c.b.MutateRoomMembers(ctx, c.id, provider.MutateRoomMembersRequest{Room: domain.RoomSubject(roomID), Action: act, MemberIDs: memberIDs})
}
func (c *RoomClient) RestrictMember(ctx context.Context, req provider.RestrictRoomMemberRequest) (provider.RestrictRoomMemberResult, error) {
	return c.b.RestrictRoomMember(ctx, c.id, req)
}

// 5. MessagingClient
type MessagingClient struct {
	b  Backend
	id string
}

func (c *MessagingClient) Send(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	return c.b.SendMessage(ctx, c.id, req)
}
func (c *MessagingClient) SendText(ctx context.Context, target domain.SubjectRef, text string, idempotencyKey ...string) (domain.Message, error) {
	idem := ""
	if len(idempotencyKey) > 0 {
		idem = idempotencyKey[0]
	}
	return c.Send(ctx, provider.SendMessageRequest{IdempotencyKey: idem, Target: target, Kind: domain.MessageKindText, Text: text})
}
func (c *MessagingClient) ReplyText(ctx context.Context, target domain.SubjectRef, replyToMessageID, text string, idempotencyKey ...string) (domain.Message, error) {
	idem := ""
	if len(idempotencyKey) > 0 {
		idem = idempotencyKey[0]
	}
	return c.Send(ctx, provider.SendMessageRequest{IdempotencyKey: idem, Target: target, ReplyToMessageID: replyToMessageID, Kind: domain.MessageKindText, Text: text})
}
func (c *MessagingClient) List(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	return c.b.ListMessages(ctx, c.id, req)
}
func (c *MessagingClient) Search(ctx context.Context, target domain.SubjectRef, query string, pageSize int32) (provider.ListMessagesResult, error) {
	return c.b.ListMessages(ctx, c.id, provider.ListMessagesRequest{Target: target, Query: query, PageSize: pageSize})
}
func (c *MessagingClient) Edit(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	return c.b.EditMessage(ctx, c.id, req)
}
func (c *MessagingClient) Forward(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	return c.b.ForwardMessage(ctx, c.id, req)
}
func (c *MessagingClient) MarkRead(ctx context.Context, target domain.SubjectRef, upToMessageID string) error {
	return c.b.SetConversationState(ctx, c.id, provider.SetConversationStateRequest{Target: target, UpToMessageID: upToMessageID})
}
func (c *MessagingClient) SetTyping(ctx context.Context, target domain.SubjectRef, active bool, mode domain.TypingMode) error {
	return c.b.SetConversationState(ctx, c.id, provider.SetConversationStateRequest{Target: target, Typing: &active, TypingMode: mode})
}

// 6. ContentClient
type ContentClient struct {
	b  Backend
	id string
}

func (c *ContentClient) Publish(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	return c.b.PublishContent(ctx, c.id, req)
}
func (c *ContentClient) ReviewShop(ctx context.Context, shopID, body string, media []domain.MediaRef, extras domain.Extras) (domain.Publication, error) {
	return c.Publish(ctx, provider.PublishContentRequest{Destination: domain.ShopSubject(shopID), Kind: domain.ContentKindReview, Body: body, Media: media, Extras: extras})
}
func (c *ContentClient) PublishWorkReview(ctx context.Context, workID, title, body string, extras domain.Extras) (domain.Publication, error) {
	return c.Publish(ctx, provider.PublishContentRequest{Destination: domain.WorkSubject(workID), Kind: domain.ContentKindReview, Title: title, Body: body, Extras: extras})
}
func (c *ContentClient) Get(ctx context.Context, subj domain.SubjectRef) (domain.Publication, error) {
	return c.b.GetContent(ctx, c.id, provider.GetContentRequest{Subject: subj})
}
func (c *ContentClient) List(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	return c.b.ListContent(ctx, c.id, req)
}
func (c *ContentClient) ListWatchFeed(ctx context.Context, pageSize int32) (provider.ListContentResult, error) {
	return c.List(ctx, provider.ListContentRequest{Target: domain.FeedSubject("watch"), FeedKind: "watch", PageSize: pageSize})
}
func (c *ContentClient) Search(ctx context.Context, query string, pageSize int32, pageToken string) (provider.ListContentResult, error) {
	return c.List(ctx, provider.ListContentRequest{Query: query, PageSize: pageSize, PageToken: pageToken})
}
func (c *ContentClient) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	return c.b.ListComments(ctx, c.id, req)
}
func (c *ContentClient) PostComment(ctx context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	return c.b.PostComment(ctx, c.id, req)
}
func (c *ContentClient) SaveDraft(ctx context.Context, req engine.SaveDraftRequest) (domain.ContentDraft, error) {
	return c.b.SaveDraft(ctx, c.id, req)
}
func (c *ContentClient) Schedule(ctx context.Context, req engine.SaveDraftRequest) (domain.ContentDraft, error) {
	return c.b.SaveDraft(ctx, c.id, req)
}
func (c *ContentClient) GetDraft(ctx context.Context, draftID string) (domain.ContentDraft, error) {
	return c.b.GetDraft(ctx, c.id, draftID)
}
func (c *ContentClient) ListDrafts(ctx context.Context) ([]domain.ContentDraft, error) {
	return c.b.ListDrafts(ctx, c.id)
}
func (c *ContentClient) DeleteDraft(ctx context.Context, draftID string) error {
	return c.b.DeleteDraft(ctx, c.id, draftID)
}
func (c *ContentClient) RunDueSchedules(ctx context.Context) (int, error) {
	return c.b.RunDueSchedules(ctx, c.id)
}

// 7. InteractionClient
type InteractionClient struct {
	b  Backend
	id string
}

func (c *InteractionClient) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	return c.b.SetReaction(ctx, c.id, req)
}
func (c *InteractionClient) Like(ctx context.Context, subj domain.SubjectRef) (bool, error) {
	return c.SetReaction(ctx, provider.SetReactionRequest{Subject: subj, Reaction: "like", Active: true})
}
func (c *InteractionClient) Unlike(ctx context.Context, subj domain.SubjectRef) (bool, error) {
	return c.SetReaction(ctx, provider.SetReactionRequest{Subject: subj, Reaction: "like", Active: false})
}
func (c *InteractionClient) SetPinned(ctx context.Context, subj domain.SubjectRef, pinned bool) (bool, error) {
	return c.b.SetPinned(ctx, c.id, provider.SetPinnedRequest{Subject: subj, Pinned: pinned})
}
func (c *InteractionClient) Pin(ctx context.Context, subj domain.SubjectRef) (bool, error) {
	return c.SetPinned(ctx, subj, true)
}
func (c *InteractionClient) Unpin(ctx context.Context, subj domain.SubjectRef) (bool, error) {
	return c.SetPinned(ctx, subj, false)
}
func (c *InteractionClient) Delete(ctx context.Context, subj domain.SubjectRef) error {
	return c.b.DeleteSubject(ctx, c.id, provider.DeleteSubjectRequest{Subject: subj})
}

// 8. CollectionClient
type CollectionClient struct {
	b  Backend
	id string
}

func (c *CollectionClient) List(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	return c.b.ListCollections(ctx, c.id, req)
}
func (c *CollectionClient) Get(ctx context.Context, subj domain.SubjectRef) (domain.CollectionItem, error) {
	return c.b.GetCollection(ctx, c.id, subj)
}
func (c *CollectionClient) Bookmark(ctx context.Context, source domain.SubjectRef) (domain.CollectionItem, error) {
	return c.b.SaveCollection(ctx, c.id, provider.SaveCollectionRequest{Source: &source})
}
func (c *CollectionClient) SaveNote(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	return c.b.SaveCollection(ctx, c.id, req)
}
func (c *CollectionClient) UpdateNote(ctx context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	return c.b.UpdateCollection(ctx, c.id, req)
}

// 9. TagClient
type TagClient struct {
	b  Backend
	id string
}

func (c *TagClient) List(ctx context.Context, scope domain.TagScope) ([]domain.Tag, error) {
	return c.b.ListTags(ctx, c.id, scope)
}
func (c *TagClient) Create(ctx context.Context, scope domain.TagScope, name string) (domain.Tag, error) {
	return c.b.CreateTag(ctx, c.id, provider.CreateTagRequest{Scope: scope, Name: name})
}
func (c *TagClient) Delete(ctx context.Context, scope domain.TagScope, tagID string) error {
	return c.b.DeleteTag(ctx, c.id, provider.DeleteTagRequest{Scope: scope, TagID: tagID})
}
func (c *TagClient) Assign(ctx context.Context, req provider.AssignTagsRequest) error {
	return c.b.AssignTags(ctx, c.id, req)
}

// 10. WatchClient
type WatchClient struct {
	b  Backend
	id string
}

func (c *WatchClient) Add(ctx context.Context, req engine.AddWatchRequest) (domain.WatchRule, error) {
	return c.b.AddWatch(ctx, c.id, req)
}
func (c *WatchClient) Remove(ctx context.Context, ruleID string) error {
	return c.b.RemoveWatch(ctx, c.id, ruleID)
}
func (c *WatchClient) List(ctx context.Context) ([]domain.WatchRule, error) {
	return c.b.ListWatches(ctx, c.id)
}
func (c *WatchClient) PollNow(ctx context.Context) (int, error) {
	return c.b.PollWatchesNow(ctx, c.id)
}

// 11. MediaClient
type MediaClient struct {
	b  Backend
	id string
}

func (c *MediaClient) Upload(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	return c.b.UploadMedia(ctx, c.id, req)
}
func (c *MediaClient) Download(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	return c.b.DownloadMedia(ctx, c.id, ref)
}
func (c *MediaClient) Resolve(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	return c.b.ResolveMediaRef(ctx, c.id, ref)
}

// 12. InsightClient
type InsightClient struct {
	b  Backend
	id string
}

func (c *InsightClient) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	return c.b.GetMetrics(ctx, c.id, req)
}
func (c *InsightClient) ExtractArticle(ctx context.Context, req provider.ExtractArticleRequest) (domain.ArticleContent, error) {
	return c.b.ExtractArticle(ctx, c.id, req)
}
