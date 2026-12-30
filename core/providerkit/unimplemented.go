package providerkit

import (
	"context"
	"io"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

func unsupported(method string) error {
	return domain.WrapError(domain.ErrUnsupportedCapability, method+" is not supported by this provider")
}

// UnimplementedAuthPort provides default ErrUnsupportedCapability stubs for AuthPort.
type UnimplementedAuthPort struct{}

func (UnimplementedAuthPort) StartAuth(context.Context, provider.StartAuthRequest) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{}, unsupported("StartAuth")
}
func (UnimplementedAuthPort) GetAuth(context.Context, string) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{}, unsupported("GetAuth")
}
func (UnimplementedAuthPort) SubmitAuth(context.Context, domain.AuthSubmission) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{}, unsupported("SubmitAuth")
}
func (UnimplementedAuthPort) WatchAuth(context.Context, string) (<-chan domain.AuthChallenge, error) {
	return nil, unsupported("WatchAuth")
}
func (UnimplementedAuthPort) CancelAuth(context.Context, string) error {
	return unsupported("CancelAuth")
}
func (UnimplementedAuthPort) Logout(context.Context) error { return unsupported("Logout") }
func (UnimplementedAuthPort) SessionState(context.Context) (provider.SessionState, error) {
	return provider.SessionState{}, nil
}

// UnimplementedEntityPort provides default ErrUnsupportedCapability stubs for EntityPort.
type UnimplementedEntityPort struct{}

func (UnimplementedEntityPort) GetEntity(context.Context, provider.GetEntityRequest) (domain.Entity, error) {
	return domain.Entity{}, unsupported("GetEntity")
}
func (UnimplementedEntityPort) ListEntities(context.Context, provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	return provider.ListEntitiesResult{}, unsupported("ListEntities")
}
func (UnimplementedEntityPort) UpdateEntity(context.Context, provider.UpdateEntityRequest) (domain.Entity, error) {
	return domain.Entity{}, unsupported("UpdateEntity")
}
func (UnimplementedEntityPort) SyncEntities(context.Context, provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	return provider.SyncEntitiesResult{}, unsupported("SyncEntities")
}

// UnimplementedRelationPort provides default ErrUnsupportedCapability stubs for RelationPort.
type UnimplementedRelationPort struct{}

func (UnimplementedRelationPort) ListRelations(context.Context, provider.ListRelationsRequest) (provider.ListRelationsResult, error) {
	return provider.ListRelationsResult{}, unsupported("ListRelations")
}
func (UnimplementedRelationPort) ActRelation(context.Context, provider.ActRelationRequest) (provider.ActRelationResult, error) {
	return provider.ActRelationResult{}, unsupported("ActRelation")
}

// UnimplementedRoomPort provides default ErrUnsupportedCapability stubs for RoomPort.
type UnimplementedRoomPort struct{}

func (UnimplementedRoomPort) CreateRoom(context.Context, provider.CreateRoomRequest) (domain.Entity, error) {
	return domain.Entity{}, unsupported("CreateRoom")
}
func (UnimplementedRoomPort) LeaveRoom(context.Context, provider.LeaveRoomRequest) error {
	return unsupported("LeaveRoom")
}
func (UnimplementedRoomPort) ListRoomMembers(context.Context, provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	return provider.ListRoomMembersResult{}, unsupported("ListRoomMembers")
}
func (UnimplementedRoomPort) MutateRoomMembers(context.Context, provider.MutateRoomMembersRequest) (provider.MutateRoomMembersResult, error) {
	return provider.MutateRoomMembersResult{}, unsupported("MutateRoomMembers")
}
func (UnimplementedRoomPort) RestrictRoomMember(context.Context, provider.RestrictRoomMemberRequest) (provider.RestrictRoomMemberResult, error) {
	return provider.RestrictRoomMemberResult{}, unsupported("RestrictRoomMember")
}

// UnimplementedMessagingPort provides default ErrUnsupportedCapability stubs for MessagingPort.
type UnimplementedMessagingPort struct{}

func (UnimplementedMessagingPort) SendMessage(context.Context, provider.SendMessageRequest) (domain.Message, error) {
	return domain.Message{}, unsupported("SendMessage")
}
func (UnimplementedMessagingPort) ListMessages(context.Context, provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	return provider.ListMessagesResult{}, unsupported("ListMessages")
}
func (UnimplementedMessagingPort) EditMessage(context.Context, provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, unsupported("EditMessage")
}
func (UnimplementedMessagingPort) ForwardMessage(context.Context, provider.ForwardMessageRequest) ([]domain.Message, error) {
	return nil, unsupported("ForwardMessage")
}
func (UnimplementedMessagingPort) SetConversationState(context.Context, provider.SetConversationStateRequest) error {
	return unsupported("SetConversationState")
}

// UnimplementedContentPort provides default ErrUnsupportedCapability stubs for ContentPort.
type UnimplementedContentPort struct{}

func (UnimplementedContentPort) GetContent(context.Context, provider.GetContentRequest) (domain.Publication, error) {
	return domain.Publication{}, unsupported("GetContent")
}
func (UnimplementedContentPort) ListContent(context.Context, provider.ListContentRequest) (provider.ListContentResult, error) {
	return provider.ListContentResult{}, unsupported("ListContent")
}
func (UnimplementedContentPort) PublishContent(context.Context, provider.PublishContentRequest) (domain.Publication, error) {
	return domain.Publication{}, unsupported("PublishContent")
}
func (UnimplementedContentPort) ListComments(context.Context, provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	return provider.ListCommentsResult{}, unsupported("ListComments")
}
func (UnimplementedContentPort) PostComment(context.Context, provider.PostCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, unsupported("PostComment")
}

// UnimplementedRemoteDraftPort provides default ErrUnsupportedCapability stubs for RemoteDraftPort.
type UnimplementedRemoteDraftPort struct{}

func (UnimplementedRemoteDraftPort) SaveRemoteDraft(context.Context, provider.SaveRemoteDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, unsupported("SaveRemoteDraft")
}
func (UnimplementedRemoteDraftPort) DeleteRemoteDraft(context.Context, provider.DeleteRemoteDraftRequest) error {
	return unsupported("DeleteRemoteDraft")
}

// UnimplementedInteractionPort provides default ErrUnsupportedCapability stubs for InteractionPort.
type UnimplementedInteractionPort struct{}

func (UnimplementedInteractionPort) SetReaction(context.Context, provider.SetReactionRequest) (bool, error) {
	return false, unsupported("SetReaction")
}
func (UnimplementedInteractionPort) SetPinned(context.Context, provider.SetPinnedRequest) (bool, error) {
	return false, unsupported("SetPinned")
}
func (UnimplementedInteractionPort) DeleteSubject(context.Context, provider.DeleteSubjectRequest) error {
	return unsupported("DeleteSubject")
}

// UnimplementedCollectionPort provides default ErrUnsupportedCapability stubs for CollectionPort.
type UnimplementedCollectionPort struct{}

func (UnimplementedCollectionPort) ListCollections(context.Context, provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	return provider.ListCollectionsResult{}, unsupported("ListCollections")
}
func (UnimplementedCollectionPort) GetCollection(context.Context, domain.SubjectRef) (domain.CollectionItem, error) {
	return domain.CollectionItem{}, unsupported("GetCollection")
}
func (UnimplementedCollectionPort) SaveCollection(context.Context, provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	return domain.CollectionItem{}, unsupported("SaveCollection")
}
func (UnimplementedCollectionPort) UpdateCollection(context.Context, provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	return domain.CollectionItem{}, unsupported("UpdateCollection")
}

// UnimplementedTaxonomyPort provides default ErrUnsupportedCapability stubs for TaxonomyPort.
type UnimplementedTaxonomyPort struct{}

func (UnimplementedTaxonomyPort) ListTags(context.Context, domain.TagScope) ([]domain.Tag, error) {
	return nil, unsupported("ListTags")
}
func (UnimplementedTaxonomyPort) CreateTag(context.Context, provider.CreateTagRequest) (domain.Tag, error) {
	return domain.Tag{}, unsupported("CreateTag")
}
func (UnimplementedTaxonomyPort) DeleteTag(context.Context, provider.DeleteTagRequest) error {
	return unsupported("DeleteTag")
}
func (UnimplementedTaxonomyPort) AssignTags(context.Context, provider.AssignTagsRequest) error {
	return unsupported("AssignTags")
}

// UnimplementedMediaPort provides default ErrUnsupportedCapability stubs for MediaPort.
type UnimplementedMediaPort struct{}

func (UnimplementedMediaPort) UploadMedia(context.Context, provider.UploadMediaRequest) (domain.MediaRef, error) {
	return domain.MediaRef{}, unsupported("UploadMedia")
}
func (UnimplementedMediaPort) DownloadMedia(context.Context, domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	return nil, domain.BlobMeta{}, unsupported("DownloadMedia")
}
func (UnimplementedMediaPort) ResolveMediaRef(context.Context, domain.MediaRef) (domain.MediaRef, error) {
	return domain.MediaRef{}, unsupported("ResolveMediaRef")
}

// UnimplementedInsightPort provides default ErrUnsupportedCapability stubs for InsightPort.
type UnimplementedInsightPort struct{}

func (UnimplementedInsightPort) GetMetrics(context.Context, provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	return domain.MetricSnapshot{}, unsupported("GetMetrics")
}
func (UnimplementedInsightPort) ExtractArticle(context.Context, provider.ExtractArticleRequest) (domain.ArticleContent, error) {
	return domain.ArticleContent{}, unsupported("ExtractArticle")
}
