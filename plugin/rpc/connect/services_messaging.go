package connectrpc

import (
	"context"
	"time"

	"github.com/eslizn/society/core/seam/provider"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
)

var _ societyv1.MessagingServiceServer = (*handlers)(nil)

func (h *handlers) SendMessage(ctx context.Context, req *societyv1.SendMessageRequest) (*societyv1.SendMessageResponse, error) {
	msg, err := h.eng.SendMessage(ctx, req.AccountId, provider.SendMessageRequest{
		IdempotencyKey: req.IdempotencyKey,
		TargetID:       req.TargetId,
		TargetKind:     protoToTargetKind(req.TargetKind),
		Kind:           protoToMessageKind(req.Kind),
		Text:           req.Text,
		Media:          protoToMediaRefs(req.Media),
		MentionIDs:     req.MentionIds,
		Extras:         structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.SendMessageResponse{
		Message: messageToProto(msg),
	}, nil
}

func (h *handlers) ReplyMessage(ctx context.Context, req *societyv1.ReplyMessageRequest) (*societyv1.ReplyMessageResponse, error) {
	msg, err := h.eng.ReplyMessage(ctx, req.AccountId, provider.ReplyMessageRequest{
		IdempotencyKey:   req.IdempotencyKey,
		TargetID:         req.TargetId,
		TargetKind:       protoToTargetKind(req.TargetKind),
		ReplyToMessageID: req.ReplyToMessageId,
		Kind:             protoToMessageKind(req.Kind),
		Text:             req.Text,
		Media:            protoToMediaRefs(req.Media),
		MentionIDs:       req.MentionIds,
		Extras:           structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.ReplyMessageResponse{
		Message: messageToProto(msg),
	}, nil
}

func (h *handlers) RecallMessage(ctx context.Context, req *societyv1.RecallMessageRequest) (*societyv1.RecallMessageResponse, error) {
	if err := h.eng.RecallMessage(ctx, req.AccountId, provider.RecallMessageRequest{
		TargetID:  req.TargetId,
		MessageID: req.MessageId,
	}); err != nil {
		return nil, err
	}
	return &societyv1.RecallMessageResponse{Recalled: true}, nil
}

func (h *handlers) EditMessage(ctx context.Context, req *societyv1.EditMessageRequest) (*societyv1.EditMessageResponse, error) {
	msg, err := h.eng.EditMessage(ctx, req.AccountId, provider.EditMessageRequest{
		TargetID:  req.TargetId,
		MessageID: req.MessageId,
		Text:      req.Text,
		Media:     protoToMediaRefs(req.Media),
		Extras:    structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.EditMessageResponse{
		Message: messageToProto(msg),
	}, nil
}

func (h *handlers) ForwardMessage(ctx context.Context, req *societyv1.ForwardMessageRequest) (*societyv1.ForwardMessageResponse, error) {
	msgs, err := h.eng.ForwardMessage(ctx, req.AccountId, provider.ForwardMessageRequest{
		IdempotencyKey:       req.IdempotencyKey,
		SourceTargetID:       req.SourceTargetId,
		MessageID:            req.MessageId,
		DestinationTargetIDs: req.DestinationTargetIds,
		Comment:              req.Comment,
		Extras:               structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	out := make([]*societyv1.Message, len(msgs))
	for i, m := range msgs {
		out[i] = messageToProto(m)
	}
	return &societyv1.ForwardMessageResponse{Messages: out}, nil
}

func (h *handlers) ListMessages(ctx context.Context, req *societyv1.ListMessagesRequest) (*societyv1.ListMessagesResponse, error) {
	res, err := h.eng.ListMessages(ctx, req.AccountId, provider.ListMessagesRequest{
		TargetID:        req.TargetId,
		BeforeMessageID: req.BeforeMessageId,
		AfterMessageID:  req.AfterMessageId,
		PageSize:        req.PageSize,
		PageToken:       req.PageToken,
	})
	if err != nil {
		return nil, err
	}
	out := make([]*societyv1.Message, len(res.Messages))
	for i, m := range res.Messages {
		out[i] = messageToProto(m)
	}
	return &societyv1.ListMessagesResponse{
		Messages:      out,
		NextPageToken: res.NextPageToken,
	}, nil
}

func (h *handlers) MarkRead(ctx context.Context, req *societyv1.MarkReadRequest) (*societyv1.MarkReadResponse, error) {
	if err := h.eng.MarkRead(ctx, req.AccountId, provider.MarkReadRequest{
		TargetID:      req.TargetId,
		UpToMessageID: req.UpToMessageId,
	}); err != nil {
		return nil, err
	}
	return &societyv1.MarkReadResponse{Marked: true}, nil
}

func (h *handlers) ListTargets(ctx context.Context, req *societyv1.ListTargetsRequest) (*societyv1.ListTargetsResponse, error) {
	res, err := h.eng.ListTargets(ctx, req.AccountId, provider.ListTargetsRequest{
		Kind:      protoToTargetKind(req.Kind),
		Query:     req.Query,
		PageSize:  req.PageSize,
		PageToken: req.PageToken,
	})
	if err != nil {
		return nil, err
	}
	out := make([]*societyv1.Target, len(res.Targets))
	for i, t := range res.Targets {
		out[i] = targetToProto(t)
	}
	return &societyv1.ListTargetsResponse{
		Targets:       out,
		NextPageToken: res.NextPageToken,
	}, nil
}

func (h *handlers) GetContact(ctx context.Context, req *societyv1.GetContactRequest) (*societyv1.GetContactResponse, error) {
	c, err := h.eng.GetContact(ctx, req.AccountId, req.ContactId)
	if err != nil {
		return nil, err
	}
	return &societyv1.GetContactResponse{Contact: contactToProto(c)}, nil
}

func (h *handlers) SearchContacts(ctx context.Context, req *societyv1.SearchContactsRequest) (*societyv1.SearchContactsResponse, error) {
	res, err := h.eng.SearchContacts(ctx, req.AccountId, provider.SearchContactsRequest{
		Query:         req.Query,
		IncludeRemote: req.IncludeRemote,
		PageSize:      req.PageSize,
		PageToken:     req.PageToken,
	})
	if err != nil {
		return nil, err
	}
	out := make([]*societyv1.Contact, len(res.Contacts))
	for i, c := range res.Contacts {
		out[i] = contactToProto(c)
	}
	return &societyv1.SearchContactsResponse{
		Contacts:      out,
		NextPageToken: res.NextPageToken,
	}, nil
}

func (h *handlers) SetContactAlias(ctx context.Context, req *societyv1.SetContactAliasRequest) (*societyv1.SetContactAliasResponse, error) {
	c, err := h.eng.SetContactAlias(ctx, req.AccountId, req.ContactId, req.Alias)
	if err != nil {
		return nil, err
	}
	return &societyv1.SetContactAliasResponse{Contact: contactToProto(c)}, nil
}

func (h *handlers) SyncDirectory(ctx context.Context, req *societyv1.SyncDirectoryRequest) (*societyv1.SyncDirectoryResponse, error) {
	res, err := h.eng.SyncDirectory(ctx, req.AccountId, provider.SyncDirectoryRequest{
		IncludeContacts: req.IncludeContacts,
		IncludeRooms:    req.IncludeRooms,
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.SyncDirectoryResponse{
		ContactsSynced: res.ContactsSynced,
		TargetsSynced:  res.TargetsSynced,
		SyncedAt:       timeToProto(res.SyncedAt),
	}, nil
}

func (h *handlers) GetRoom(ctx context.Context, req *societyv1.GetRoomRequest) (*societyv1.GetRoomResponse, error) {
	room, err := h.eng.GetRoom(ctx, req.AccountId, req.RoomId)
	if err != nil {
		return nil, err
	}
	return &societyv1.GetRoomResponse{Room: roomToProto(room)}, nil
}

func (h *handlers) ListRoomMembers(ctx context.Context, req *societyv1.ListRoomMembersRequest) (*societyv1.ListRoomMembersResponse, error) {
	res, err := h.eng.ListRoomMembers(ctx, req.AccountId, provider.ListRoomMembersRequest{
		RoomID:    req.RoomId,
		PageSize:  req.PageSize,
		PageToken: req.PageToken,
	})
	if err != nil {
		return nil, err
	}
	out := make([]*societyv1.RoomMember, len(res.Members))
	for i, m := range res.Members {
		out[i] = roomMemberToProto(m)
	}
	return &societyv1.ListRoomMembersResponse{
		Members:       out,
		NextPageToken: res.NextPageToken,
	}, nil
}

func (h *handlers) AddRoomMembers(ctx context.Context, req *societyv1.AddRoomMembersRequest) (*societyv1.AddRoomMembersResponse, error) {
	res, err := h.eng.AddRoomMembers(ctx, req.AccountId, provider.AddRoomMembersRequest{
		RoomID:        req.RoomId,
		MemberIDs:     req.MemberIds,
		InviteMessage: req.InviteMessage,
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.AddRoomMembersResponse{
		AddedMemberIds:  res.SucceededIDs,
		FailedMemberIds: res.FailedIDs,
	}, nil
}

func (h *handlers) RemoveRoomMembers(ctx context.Context, req *societyv1.RemoveRoomMembersRequest) (*societyv1.RemoveRoomMembersResponse, error) {
	res, err := h.eng.RemoveRoomMembers(ctx, req.AccountId, provider.RemoveRoomMembersRequest{
		RoomID:    req.RoomId,
		MemberIDs: req.MemberIds,
		Reason:    req.Reason,
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.RemoveRoomMembersResponse{
		RemovedMemberIds: res.SucceededIDs,
		FailedMemberIds:  res.FailedIDs,
	}, nil
}

func (h *handlers) SetRoomTopic(ctx context.Context, req *societyv1.SetRoomTopicRequest) (*societyv1.SetRoomTopicResponse, error) {
	room, err := h.eng.SetRoomTopic(ctx, req.AccountId, req.RoomId, req.Topic)
	if err != nil {
		return nil, err
	}
	return &societyv1.SetRoomTopicResponse{Room: roomToProto(room)}, nil
}

func (h *handlers) SetRoomAnnounce(ctx context.Context, req *societyv1.SetRoomAnnounceRequest) (*societyv1.SetRoomAnnounceResponse, error) {
	room, err := h.eng.SetRoomAnnounce(ctx, req.AccountId, req.RoomId, req.Announcement)
	if err != nil {
		return nil, err
	}
	return &societyv1.SetRoomAnnounceResponse{Room: roomToProto(room)}, nil
}

func (h *handlers) RestrictMember(ctx context.Context, req *societyv1.RestrictMemberRequest) (*societyv1.RestrictMemberResponse, error) {
	res, err := h.eng.RestrictMember(ctx, req.AccountId, provider.RestrictMemberRequest{
		RoomID:      req.RoomId,
		MemberID:    req.MemberId,
		Restriction: protoToMemberRestriction(req.Restriction),
		Duration:    time.Duration(req.DurationSeconds) * time.Second,
		Reason:      req.Reason,
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.RestrictMemberResponse{
		Applied:   res.Applied,
		ExpiresAt: timeToProto(res.ExpiresAt),
	}, nil
}

func (h *handlers) PinMessage(ctx context.Context, req *societyv1.PinMessageRequest) (*societyv1.PinMessageResponse, error) {
	pinned, err := h.eng.PinMessage(ctx, req.AccountId, provider.PinMessageRequest{
		TargetID:  req.TargetId,
		MessageID: req.MessageId,
		Pinned:    req.Pinned,
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.PinMessageResponse{Pinned: pinned}, nil
}

func (h *handlers) HandleFriendship(ctx context.Context, req *societyv1.HandleFriendshipRequest) (*societyv1.HandleFriendshipResponse, error) {
	res, err := h.eng.HandleFriendship(ctx, req.AccountId, provider.HandleFriendshipRequest{
		ContactID: req.ContactId,
		RequestID: req.RequestId,
		Action:    protoToFriendshipAction(req.Action),
		Greeting:  req.Greeting,
		Extras:    structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	out := &societyv1.HandleFriendshipResponse{Handled: res.Handled}
	if res.Contact != nil {
		out.Contact = contactToProto(*res.Contact)
	}
	return out, nil
}
