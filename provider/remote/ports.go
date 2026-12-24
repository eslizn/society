package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

var (
	authCaps = []capability.Cap{
		capability.AuthQR,
		capability.AuthCode,
		capability.AuthOAuth,
	}
	publishAnyCaps = []capability.Cap{
		capability.PublishText,
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishVideo,
		capability.PublishArticleHTML,
		capability.PublishDraft,
		capability.PublishSchedule,
		capability.PublishDelete,
	}
)

// -----------------------------------------------------------------------------
// 1. AuthPort
// -----------------------------------------------------------------------------

func (d *RemoteDriver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.requireCapAndOnline("AuthPort", authCaps...); err != nil {
		return domain.AuthChallenge{}, err
	}
	ch, err := dispatchJSON[provider.StartAuthRequest, domain.AuthChallenge](ctx, d, MethodAuthStart, req)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if ch.AccountID == "" {
		ch.AccountID = d.cfg.AccountID
	}
	return ch, nil
}

func (d *RemoteDriver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if err := d.requireCapAndOnline("AuthPort", authCaps...); err != nil {
		return domain.AuthChallenge{}, err
	}
	if sub.AccountID == "" {
		sub.AccountID = d.cfg.AccountID
	}
	ch, err := dispatchJSON[domain.AuthSubmission, domain.AuthChallenge](ctx, d, MethodAuthSubmit, sub)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if ch.AccountID == "" {
		ch.AccountID = d.cfg.AccountID
	}
	return ch, nil
}

func (d *RemoteDriver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if err := d.requireCapAndOnline("AuthPort", authCaps...); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	out := make(chan domain.AuthChallenge, 8)
	internal := make(chan domain.AuthChallenge, 8)

	d.authWatchM.Lock()
	d.authWatch[sessionID] = append(d.authWatch[sessionID], internal)
	d.authWatchM.Unlock()

	// Optionally poll initial challenge state from worker; ignore ErrUnsupportedCapability
	// if worker pushes auth updates exclusively via PushEvents.
	initial, err := dispatchJSON[WatchAuthRequest, domain.AuthChallenge](ctx, d, MethodAuthWatch, WatchAuthRequest{
		SessionID: sessionID,
	})
	if err != nil && !errors.Is(err, domain.ErrUnsupportedCapability) {
		d.removeAuthWatcher(sessionID, internal)
		return nil, err
	}

	go func() {
		defer close(out)
		defer d.removeAuthWatcher(sessionID, internal)

		if initial.SessionID != "" || initial.Kind != domain.AuthStepKindUnspecified {
			if initial.AccountID == "" {
				initial.AccountID = d.cfg.AccountID
			}
			select {
			case out <- initial:
			case <-ctx.Done():
				return
			}
			if initial.Kind == domain.AuthStepKindCompleted || initial.Kind == domain.AuthStepKindFailed {
				return
			}
		}

		for {
			select {
			case <-ctx.Done():
				return
			case ch, ok := <-internal:
				if !ok {
					return
				}
				if ch.AccountID == "" {
					ch.AccountID = d.cfg.AccountID
				}
				select {
				case out <- ch:
				case <-ctx.Done():
					return
				}
				if ch.Kind == domain.AuthStepKindCompleted || ch.Kind == domain.AuthStepKindFailed {
					return
				}
			}
		}
	}()

	return out, nil
}

func (d *RemoteDriver) removeAuthWatcher(sessionID string, target chan domain.AuthChallenge) {
	d.authWatchM.Lock()
	defer d.authWatchM.Unlock()
	list := d.authWatch[sessionID]
	for i, ch := range list {
		if ch == target {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(d.authWatch, sessionID)
	} else {
		d.authWatch[sessionID] = list
	}
}

func (d *RemoteDriver) Logout(ctx context.Context) error {
	if err := d.requireCapAndOnline("AuthPort", authCaps...); err != nil {
		return err
	}
	_, err := d.dispatchRaw(ctx, MethodAuthLogout, map[string]string{
		"account_id": d.cfg.AccountID,
	})
	return err
}

// -----------------------------------------------------------------------------
// 2. MessagingPort
// -----------------------------------------------------------------------------

func (d *RemoteDriver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireCapAndOnline("MessagingPort", capability.MessagingSend); err != nil {
		return domain.Message{}, err
	}
	msg, err := dispatchJSON[provider.SendMessageRequest, domain.Message](ctx, d, MethodMessagingSend, req)
	if err != nil {
		return domain.Message{}, err
	}
	return d.fillMessageDefaults(msg, req.TargetID, req.TargetKind), nil
}

func (d *RemoteDriver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	if err := d.requireCapAndOnline("MessagingPort", capability.MessagingReply); err != nil {
		return domain.Message{}, err
	}
	msg, err := dispatchJSON[provider.ReplyMessageRequest, domain.Message](ctx, d, MethodMessagingReply, req)
	if err != nil {
		return domain.Message{}, err
	}
	return d.fillMessageDefaults(msg, req.TargetID, req.TargetKind), nil
}

func (d *RemoteDriver) RecallMessage(ctx context.Context, req provider.RecallMessageRequest) error {
	if err := d.requireCapAndOnline("MessagingPort", capability.MessagingRecall); err != nil {
		return err
	}
	_, err := d.dispatchRaw(ctx, MethodMessagingRecall, req)
	return err
}

func (d *RemoteDriver) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	if err := d.requireCapAndOnline("MessagingPort", capability.MessagingEdit); err != nil {
		return domain.Message{}, err
	}
	msg, err := dispatchJSON[provider.EditMessageRequest, domain.Message](ctx, d, MethodMessagingEdit, req)
	if err != nil {
		return domain.Message{}, err
	}
	return d.fillMessageDefaults(msg, req.TargetID, domain.TargetKindUnspecified), nil
}

func (d *RemoteDriver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if err := d.requireCapAndOnline("MessagingPort", capability.MessagingForward); err != nil {
		return nil, err
	}
	raw, err := d.dispatchRaw(ctx, MethodMessagingForward, req)
	if err != nil {
		return nil, err
	}
	if raw == "" {
		return nil, nil
	}
	// Accept either JSON array []domain.Message or {"messages": [...]}.
	var direct []domain.Message
	if err := json.Unmarshal([]byte(raw), &direct); err == nil {
		for i := range direct {
			direct[i] = d.fillMessageDefaults(direct[i], direct[i].TargetID, direct[i].TargetKind)
		}
		return direct, nil
	}
	var wrapped ForwardMessageResponse
	if err := json.Unmarshal([]byte(raw), &wrapped); err != nil {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, "decode messaging.forward response: "+err.Error())
	}
	for i := range wrapped.Messages {
		wrapped.Messages[i] = d.fillMessageDefaults(wrapped.Messages[i], wrapped.Messages[i].TargetID, wrapped.Messages[i].TargetKind)
	}
	return wrapped.Messages, nil
}

func (d *RemoteDriver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.requireCapAndOnline("MessagingPort", capability.MessagingHistory); err != nil {
		return provider.ListMessagesResult{}, err
	}
	return dispatchJSON[provider.ListMessagesRequest, provider.ListMessagesResult](ctx, d, MethodMessagingList, req)
}

func (d *RemoteDriver) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	if err := d.requireCapAndOnline("MessagingPort", capability.MessagingMarkRead); err != nil {
		return err
	}
	_, err := d.dispatchRaw(ctx, MethodMessagingMarkRead, req)
	return err
}

func (d *RemoteDriver) fillMessageDefaults(msg domain.Message, targetID string, targetKind domain.TargetKind) domain.Message {
	if msg.AccountID == "" {
		msg.AccountID = d.cfg.AccountID
	}
	if msg.Platform == "" {
		msg.Platform = d.cfg.Platform
	}
	if msg.TargetID == "" {
		msg.TargetID = targetID
	}
	if msg.TargetKind == domain.TargetKindUnspecified {
		msg.TargetKind = targetKind
	}
	return msg
}

// -----------------------------------------------------------------------------
// 3. DirectoryPort
// -----------------------------------------------------------------------------

func (d *RemoteDriver) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.requireCapAndOnline("DirectoryPort", capability.DirectoryTargets); err != nil {
		return provider.ListTargetsResult{}, err
	}
	return dispatchJSON[provider.ListTargetsRequest, provider.ListTargetsResult](ctx, d, MethodDirectoryListTargets, req)
}

func (d *RemoteDriver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if err := d.requireCapAndOnline("DirectoryPort", capability.DirectoryContacts); err != nil {
		return domain.Contact{}, err
	}
	return dispatchJSON[GetContactRequest, domain.Contact](ctx, d, MethodDirectoryGetContact, GetContactRequest{
		ContactID: contactID,
	})
}

func (d *RemoteDriver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if err := d.requireCapAndOnline("DirectoryPort", capability.DirectoryContacts); err != nil {
		return provider.SearchContactsResult{}, err
	}
	return dispatchJSON[provider.SearchContactsRequest, provider.SearchContactsResult](ctx, d, MethodDirectorySearchContacts, req)
}

func (d *RemoteDriver) SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error) {
	if err := d.requireCapAndOnline("DirectoryPort", capability.DirectoryAlias); err != nil {
		return domain.Contact{}, err
	}
	return dispatchJSON[SetContactAliasRequest, domain.Contact](ctx, d, MethodDirectorySetContactAlias, SetContactAliasRequest{
		ContactID: contactID,
		Alias:     alias,
	})
}

func (d *RemoteDriver) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if err := d.requireCapAndOnline("DirectoryPort", capability.DirectorySync); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	return dispatchJSON[provider.SyncDirectoryRequest, provider.SyncDirectoryResult](ctx, d, MethodDirectorySync, req)
}

func (d *RemoteDriver) HandleFriendship(ctx context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	if err := d.requireCapAndOnline("DirectoryPort", capability.RoomFriendship); err != nil {
		return provider.HandleFriendshipResult{}, err
	}
	return dispatchJSON[provider.HandleFriendshipRequest, provider.HandleFriendshipResult](ctx, d, MethodDirectoryHandleFriendship, req)
}

// -----------------------------------------------------------------------------
// 4. RoomModerationPort
// -----------------------------------------------------------------------------

func (d *RemoteDriver) GetRoom(ctx context.Context, roomID string) (domain.Room, error) {
	if err := d.requireCapAndOnline("RoomModerationPort", capability.RoomRead); err != nil {
		return domain.Room{}, err
	}
	return dispatchJSON[GetRoomRequest, domain.Room](ctx, d, MethodRoomGet, GetRoomRequest{RoomID: roomID})
}

func (d *RemoteDriver) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	if err := d.requireCapAndOnline("RoomModerationPort", capability.RoomRead); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	return dispatchJSON[provider.ListRoomMembersRequest, provider.ListRoomMembersResult](ctx, d, MethodRoomListMembers, req)
}

func (d *RemoteDriver) AddRoomMembers(ctx context.Context, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := d.requireCapAndOnline("RoomModerationPort", capability.RoomMembers); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	return dispatchJSON[provider.AddRoomMembersRequest, provider.RoomMembersMutationResult](ctx, d, MethodRoomAddMembers, req)
}

func (d *RemoteDriver) RemoveRoomMembers(ctx context.Context, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := d.requireCapAndOnline("RoomModerationPort", capability.RoomMembers); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	return dispatchJSON[provider.RemoveRoomMembersRequest, provider.RoomMembersMutationResult](ctx, d, MethodRoomRemoveMembers, req)
}

func (d *RemoteDriver) SetRoomTopic(ctx context.Context, roomID, topic string) (domain.Room, error) {
	if err := d.requireCapAndOnline("RoomModerationPort", capability.RoomTopic); err != nil {
		return domain.Room{}, err
	}
	return dispatchJSON[SetRoomTopicRequest, domain.Room](ctx, d, MethodRoomSetTopic, SetRoomTopicRequest{
		RoomID: roomID,
		Topic:  topic,
	})
}

func (d *RemoteDriver) SetRoomAnnounce(ctx context.Context, roomID, announcement string) (domain.Room, error) {
	if err := d.requireCapAndOnline("RoomModerationPort", capability.RoomAnnounce); err != nil {
		return domain.Room{}, err
	}
	return dispatchJSON[SetRoomAnnounceRequest, domain.Room](ctx, d, MethodRoomSetAnnounce, SetRoomAnnounceRequest{
		RoomID:       roomID,
		Announcement: announcement,
	})
}

func (d *RemoteDriver) RestrictMember(ctx context.Context, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	if err := d.requireCapAndOnline("RoomModerationPort", capability.RoomModerate); err != nil {
		return provider.RestrictMemberResult{}, err
	}
	return dispatchJSON[provider.RestrictMemberRequest, provider.RestrictMemberResult](ctx, d, MethodRoomRestrictMember, req)
}

func (d *RemoteDriver) PinMessage(ctx context.Context, req provider.PinMessageRequest) (bool, error) {
	if err := d.requireCapAndOnline("RoomModerationPort", capability.RoomPin); err != nil {
		return false, err
	}
	res, err := dispatchJSON[provider.PinMessageRequest, PinMessageResponse](ctx, d, MethodRoomPinMessage, req)
	if err != nil {
		return false, err
	}
	return res.Pinned, nil
}

// -----------------------------------------------------------------------------
// 5. PublishingPort
// -----------------------------------------------------------------------------

func (d *RemoteDriver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	reqCaps := publishCapsForKind(req.Kind)
	if err := d.requireCapAndOnline("PublishingPort", reqCaps...); err != nil {
		return domain.Publication{}, err
	}
	pub, err := dispatchJSON[provider.PublishContentRequest, domain.Publication](ctx, d, MethodPublishContent, req)
	if err != nil {
		return domain.Publication{}, err
	}
	if pub.AccountID == "" {
		pub.AccountID = d.cfg.AccountID
	}
	if pub.Platform == "" {
		pub.Platform = d.cfg.Platform
	}
	return pub, nil
}

func (d *RemoteDriver) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	if err := d.requireCapAndOnline("PublishingPort", capability.PublishDraft); err != nil {
		return domain.ContentDraft{}, err
	}
	draft, err := dispatchJSON[provider.SaveDraftRequest, domain.ContentDraft](ctx, d, MethodPublishSaveDraft, req)
	if err != nil {
		return domain.ContentDraft{}, err
	}
	if draft.AccountID == "" {
		draft.AccountID = d.cfg.AccountID
	}
	if draft.Platform == "" {
		draft.Platform = d.cfg.Platform
	}
	return draft, nil
}

func (d *RemoteDriver) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	if err := d.requireCapAndOnline("PublishingPort", capability.PublishSchedule); err != nil {
		return domain.Publication{}, err
	}
	pub, err := dispatchJSON[provider.SchedulePublishRequest, domain.Publication](ctx, d, MethodPublishSchedule, req)
	if err != nil {
		return domain.Publication{}, err
	}
	if pub.AccountID == "" {
		pub.AccountID = d.cfg.AccountID
	}
	if pub.Platform == "" {
		pub.Platform = d.cfg.Platform
	}
	return pub, nil
}

func (d *RemoteDriver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.requireCapAndOnline("PublishingPort", publishAnyCaps...); err != nil {
		return domain.Publication{}, err
	}
	return dispatchJSON[GetPublishStatusRequest, domain.Publication](ctx, d, MethodPublishGetStatus, GetPublishStatusRequest{
		PublicationID: publicationID,
	})
}

func (d *RemoteDriver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if err := d.requireCapAndOnline("PublishingPort", capability.PublishDelete); err != nil {
		return err
	}
	_, err := d.dispatchRaw(ctx, MethodPublishDelete, req)
	return err
}

func publishCapsForKind(kind domain.ContentKind) []capability.Cap {
	switch kind {
	case domain.ContentKindArticle:
		return []capability.Cap{capability.PublishArticleHTML}
	case domain.ContentKindImageGallery:
		return []capability.Cap{capability.PublishGallery}
	case domain.ContentKindShortVideo, domain.ContentKindVideo:
		return []capability.Cap{capability.PublishVideo}
	case domain.ContentKindPost, domain.ContentKindThread, domain.ContentKindStory, domain.ContentKindMoment:
		return []capability.Cap{capability.PublishText}
	default:
		return publishAnyCaps
	}
}

// -----------------------------------------------------------------------------
// 6. EngagementPort
// -----------------------------------------------------------------------------

func (d *RemoteDriver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireCapAndOnline("EngagementPort", capability.EngageCommentsRead); err != nil {
		return provider.ListCommentsResult{}, err
	}
	return dispatchJSON[provider.ListCommentsRequest, provider.ListCommentsResult](ctx, d, MethodEngageListComments, req)
}

func (d *RemoteDriver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := d.requireCapAndOnline("EngagementPort", capability.EngageCommentsReply); err != nil {
		return domain.Comment{}, err
	}
	comment, err := dispatchJSON[provider.ReplyCommentRequest, domain.Comment](ctx, d, MethodEngageReplyComment, req)
	if err != nil {
		return domain.Comment{}, err
	}
	if comment.AccountID == "" {
		comment.AccountID = d.cfg.AccountID
	}
	if comment.Platform == "" {
		comment.Platform = d.cfg.Platform
	}
	return comment, nil
}

func (d *RemoteDriver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if err := d.requireCapAndOnline("EngagementPort", capability.EngageCommentsDelete); err != nil {
		return err
	}
	_, err := d.dispatchRaw(ctx, MethodEngageDeleteComment, req)
	return err
}

func (d *RemoteDriver) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	if err := d.requireCapAndOnline("EngagementPort", capability.EngageCommentsPin); err != nil {
		return domain.Comment{}, err
	}
	return dispatchJSON[provider.PinCommentRequest, domain.Comment](ctx, d, MethodEngagePinComment, req)
}

func (d *RemoteDriver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireCapAndOnline("EngagementPort", capability.EngageReaction); err != nil {
		return false, err
	}
	res, err := dispatchJSON[provider.SetReactionRequest, SetReactionResponse](ctx, d, MethodEngageSetReaction, req)
	if err != nil {
		return false, err
	}
	return res.Active, nil
}

// -----------------------------------------------------------------------------
// 7. MediaPort
// -----------------------------------------------------------------------------

func (d *RemoteDriver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireCapAndOnline("MediaPort", capability.MediaUpload); err != nil {
		return domain.MediaRef{}, err
	}
	return dispatchJSON[provider.UploadMediaRequest, domain.MediaRef](ctx, d, MethodMediaUpload, req)
}

func (d *RemoteDriver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireCapAndOnline("MediaPort", capability.MediaDownload); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	res, err := dispatchJSON[domain.MediaRef, DownloadMediaResponse](ctx, d, MethodMediaDownload, ref)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if len(res.Data) > 0 {
		if res.Meta.SizeBytes == 0 {
			res.Meta.SizeBytes = int64(len(res.Data))
		}
		return io.NopCloser(bytes.NewReader(res.Data)), res.Meta, nil
	}
	sha := res.BlobSHA256
	if sha == "" {
		sha = res.Meta.BlobSHA256
	}
	if sha != "" && d.host.ResolveBlob != nil {
		data, meta, err := d.host.ResolveBlob(ctx, sha)
		if err != nil {
			return nil, domain.BlobMeta{}, err
		}
		if res.Meta.MimeType != "" && meta.MimeType == "" {
			meta.MimeType = res.Meta.MimeType
		}
		return io.NopCloser(bytes.NewReader(data)), meta, nil
	}
	return io.NopCloser(bytes.NewReader(nil)), res.Meta, nil
}

func (d *RemoteDriver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireCapAndOnline("MediaPort", capability.MediaDownload); err != nil {
		return domain.MediaRef{}, err
	}
	return dispatchJSON[domain.MediaRef, domain.MediaRef](ctx, d, MethodMediaResolveRef, ref)
}

// -----------------------------------------------------------------------------
// 8. AnalyticsPort
// -----------------------------------------------------------------------------

func (d *RemoteDriver) GetAccountMetrics(ctx context.Context, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireCapAndOnline("AnalyticsPort", capability.AnalyticsAccount); err != nil {
		return domain.MetricSnapshot{}, err
	}
	return dispatchJSON[provider.GetAccountMetricsRequest, domain.MetricSnapshot](ctx, d, MethodAnalyticsAccount, req)
}

func (d *RemoteDriver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireCapAndOnline("AnalyticsPort", capability.AnalyticsContent); err != nil {
		return domain.MetricSnapshot{}, err
	}
	return dispatchJSON[provider.GetContentMetricsRequest, domain.MetricSnapshot](ctx, d, MethodAnalyticsContent, req)
}

// -----------------------------------------------------------------------------
// 9. WebhookInboundPort
// -----------------------------------------------------------------------------

func (d *RemoteDriver) WebhookSpec() provider.WebhookSpec {
	out := d.webhookSpec
	out.Methods = slices.Clone(d.webhookSpec.Methods)
	return out
}

func (d *RemoteDriver) HandleWebhook(ctx context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	if err := d.requireCapAndOnline("WebhookInboundPort", capability.WebhookInbound); err != nil {
		return provider.WebhookResponse{}, err
	}
	return dispatchJSON[provider.WebhookRequest, provider.WebhookResponse](ctx, d, MethodWebhookHandle, req)
}
