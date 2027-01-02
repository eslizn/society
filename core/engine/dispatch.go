package engine

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

func cloneMediaSlice(in []domain.MediaRef) []domain.MediaRef {
	if len(in) == 0 {
		return in
	}
	out := make([]domain.MediaRef, len(in))
	for i, m := range in {
		out[i] = m.Clone()
	}
	return out
}

func cloneMediaPtr(in *domain.MediaRef) *domain.MediaRef {
	if in == nil {
		return nil
	}
	cp := in.Clone()
	return &cp
}

// -----------------------------------------------------------------------------
// Cap mapping helpers for polymorphic SubjectRef verbs
// -----------------------------------------------------------------------------

func entityReadCap(req provider.GetEntityRequest) capability.Cap {
	if req.IncludeQRCode {
		switch req.Subject.Kind {
		case domain.SubjectSelf:
			return capability.EntityQRSelf
		case domain.SubjectRoom, domain.SubjectChannel:
			return capability.EntityQRRoom
		}
	}
	switch req.Subject.Kind {
	case domain.SubjectSelf:
		return capability.EntityReadSelf
	case domain.SubjectUser:
		return capability.EntityReadUser
	case domain.SubjectConversation:
		return capability.EntityReadConversation
	case domain.SubjectRoom, domain.SubjectChannel:
		return capability.EntityReadRoom
	case domain.SubjectOfficialAccount:
		return capability.EntityReadOfficialAccount
	case domain.SubjectShop:
		return capability.EntityReadShop
	case domain.SubjectSymbol:
		return capability.EntityReadSymbol
	case domain.SubjectWork:
		return capability.EntityReadWork
	default:
		return ""
	}
}

func entityListCap(kind domain.SubjectKind) capability.Cap {
	switch kind {
	case domain.SubjectSelf:
		return capability.EntityReadSelf
	case domain.SubjectUser:
		return capability.EntityReadUser
	case domain.SubjectConversation:
		return capability.EntityReadConversation
	case domain.SubjectRoom, domain.SubjectChannel:
		return capability.EntityReadRoom
	case domain.SubjectOfficialAccount:
		return capability.EntityReadOfficialAccount
	case domain.SubjectShop:
		return capability.EntityReadShop
	case domain.SubjectSymbol:
		return capability.EntityReadSymbol
	case domain.SubjectWork:
		return capability.EntityReadWork
	default:
		return ""
	}
}

func entityWriteCap(kind domain.SubjectKind) capability.Cap {
	switch kind {
	case domain.SubjectSelf:
		return capability.EntityWriteSelf
	case domain.SubjectUser:
		return capability.EntityWriteUser
	case domain.SubjectConversation:
		return capability.EntityWriteConversation
	case domain.SubjectRoom, domain.SubjectChannel:
		return capability.EntityWriteRoom
	default:
		return ""
	}
}

func relationReadCap(kind domain.RelationKind) capability.Cap {
	switch kind {
	case domain.RelationKindFriend, domain.RelationKindFriendRequest:
		return capability.RelationReadFriend
	case domain.RelationKindBlocked:
		return capability.RelationReadBlock
	default:
		return capability.RelationReadFollow
	}
}

func relationActCap(req provider.ActRelationRequest) capability.Cap {
	switch req.Action {
	case domain.RelationActionRequest, domain.RelationActionAccept, domain.RelationActionReject, domain.RelationActionRemove:
		return capability.RelationActFriend
	}
	switch req.Target.Kind {
	case domain.SubjectOfficialAccount:
		return capability.RelationActOfficialAccount
	case domain.SubjectShop:
		return capability.RelationActShop
	case domain.SubjectSymbol:
		return capability.RelationActSymbol
	default:
		return capability.RelationActUser
	}
}

func isVideoMediaRef(m domain.MediaRef) bool {
	lowMime := strings.ToLower(strings.TrimSpace(m.MimeType))
	if strings.HasPrefix(lowMime, "video/") {
		return true
	}
	if lowMime != "" {
		return false
	}
	hasVideoExt := func(name string) bool {
		clean := strings.ToLower(strings.TrimSpace(name))
		if i := strings.IndexAny(clean, "?#"); i >= 0 {
			clean = clean[:i]
		}
		for _, ext := range []string{".mp4", ".mov", ".m4v", ".webm", ".mkv", ".avi", ".flv"} {
			if strings.HasSuffix(clean, ext) {
				return true
			}
		}
		return false
	}
	return hasVideoExt(m.Filename) || hasVideoExt(m.RemoteURL)
}

func publishCap(req provider.PublishContentRequest) capability.Cap {
	if !req.ScheduledAt.IsZero() {
		return capability.PublishRemoteSchedule
	}
	if req.Destination.Kind == domain.SubjectWork {
		return capability.PublishArticleHTML
	}
	if req.Destination.Kind == domain.SubjectShop || req.Kind == domain.ContentKindReview {
		return capability.PublishReviewShop
	}
	switch req.Kind {
	case domain.ContentKindArticle:
		return capability.PublishArticleHTML
	case domain.ContentKindVideo, domain.ContentKindShortVideo:
		return capability.PublishVideo
	case domain.ContentKindImageGallery:
		return capability.PublishGallery
	default:
		if len(req.Media) > 1 {
			return capability.PublishGallery
		}
		if len(req.Media) == 1 {
			if isVideoMediaRef(req.Media[0]) {
				return capability.PublishVideo
			}
			return capability.PublishImage
		}
		return capability.PublishText
	}
}

func reactCap(kind domain.SubjectKind) capability.Cap {
	switch kind {
	case domain.SubjectMessage:
		return capability.ReactMessage
	case domain.SubjectComment:
		return capability.ReactComment
	default:
		return capability.ReactPublication
	}
}

func pinCap(kind domain.SubjectKind) capability.Cap {
	switch kind {
	case domain.SubjectConversation:
		return capability.PinConversation
	case domain.SubjectMessage:
		return capability.PinMessage
	case domain.SubjectComment:
		return capability.PinComment
	default:
		return capability.PinPublication
	}
}

func deleteCap(kind domain.SubjectKind) capability.Cap {
	switch kind {
	case domain.SubjectMessage:
		return capability.DeleteMessage
	case domain.SubjectComment:
		return capability.DeleteComment
	case domain.SubjectCollection:
		return capability.DeleteCollection
	default:
		return capability.DeletePublication
	}
}

func metricsCap(kind domain.SubjectKind) capability.Cap {
	switch kind {
	case domain.SubjectSelf:
		return capability.InsightMetricsAccount
	case domain.SubjectPublication:
		return capability.InsightMetricsContent
	case domain.SubjectUser, domain.SubjectRoom, domain.SubjectChannel, domain.SubjectOfficialAccount,
		domain.SubjectShop, domain.SubjectSymbol, domain.SubjectWork, domain.SubjectConversation:
		return capability.InsightMetricsEntity
	default:
		return ""
	}
}

func mediaPtrs(slice []domain.MediaRef, single *domain.MediaRef) []*domain.MediaRef {
	var out []*domain.MediaRef
	for i := range slice {
		out = append(out, &slice[i])
	}
	if single != nil {
		out = append(out, single)
	}
	return out
}

// -----------------------------------------------------------------------------
// 2. EntityPort dispatch
// -----------------------------------------------------------------------------

func (e *Engine) GetEntity(ctx context.Context, accountID string, req provider.GetEntityRequest) (domain.Entity, error) {
	return executeRead(ctx, e, accountID, "EntityPort", entityReadCap(req), "entity", req,
		func(r provider.GetEntityRequest) error { return r.Subject.Validate() },
		func(r *provider.GetEntityRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.EntityPort, r provider.GetEntityRequest) (domain.Entity, error) {
			return p.GetEntity(c, r)
		},
	)
}

func (e *Engine) ListEntities(ctx context.Context, accountID string, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	return executeRead(ctx, e, accountID, "EntityPort", entityListCap(req.Kind), "entity", req,
		func(r provider.ListEntitiesRequest) error {
			if !r.Kind.Valid() {
				return domain.WrapError(domain.ErrInvalidArgument, "invalid entity subject kind")
			}
			return nil
		},
		func(r *provider.ListEntitiesRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.EntityPort, r provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
			return p.ListEntities(c, r)
		},
	)
}

func (e *Engine) UpdateEntity(ctx context.Context, accountID string, req provider.UpdateEntityRequest) (domain.Entity, error) {
	req.Avatar = cloneMediaPtr(req.Avatar)
	req.Cover = cloneMediaPtr(req.Cover)
	req.Extras = req.Extras.Clone()
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.EntityPort, provider.UpdateEntityRequest, domain.Entity]{
		command:    "UpdateEntity",
		portName:   "EntityPort",
		cap:        entityWriteCap(req.Subject.Kind),
		extraScope: "entity",
		purpose:    "avatar",
		validate:   func(r provider.UpdateEntityRequest) error { return r.Subject.Validate() },
		getExtras:  func(r *provider.UpdateEntityRequest) *domain.Extras { return &r.Extras },
		getMedia: func(r *provider.UpdateEntityRequest) []*domain.MediaRef {
			var out []*domain.MediaRef
			if r.Avatar != nil {
				out = append(out, r.Avatar)
			}
			if r.Cover != nil {
				out = append(out, r.Cover)
			}
			return out
		},
		call: func(c context.Context, p provider.EntityPort, r provider.UpdateEntityRequest) (domain.Entity, error) {
			return p.UpdateEntity(c, r)
		},
	})
}

func (e *Engine) SyncEntities(ctx context.Context, accountID string, req provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	return executeRead(ctx, e, accountID, "EntityPort", capability.EntitySync, "entity", req,
		nil,
		func(r *provider.SyncEntitiesRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.EntityPort, r provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
			return p.SyncEntities(c, r)
		},
	)
}

// -----------------------------------------------------------------------------
// 3. RelationPort dispatch
// -----------------------------------------------------------------------------

func (e *Engine) ListRelations(ctx context.Context, accountID string, req provider.ListRelationsRequest) (provider.ListRelationsResult, error) {
	return executeRead(ctx, e, accountID, "RelationPort", relationReadCap(req.Kind), "relation", req,
		func(r provider.ListRelationsRequest) error {
			if r.Kind != "" && !r.Kind.Valid() {
				return domain.WrapError(domain.ErrInvalidArgument, "invalid relation kind")
			}
			return nil
		},
		func(r *provider.ListRelationsRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.RelationPort, r provider.ListRelationsRequest) (provider.ListRelationsResult, error) {
			return p.ListRelations(c, r)
		},
	)
}

func (e *Engine) ActRelation(ctx context.Context, accountID string, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.RelationPort, provider.ActRelationRequest, provider.ActRelationResult]{
		command:    "ActRelation",
		portName:   "RelationPort",
		cap:        relationActCap(req),
		extraScope: "relation",
		idemKey:    req.IdempotencyKey,
		validate: func(r provider.ActRelationRequest) error {
			if !r.Action.Valid() {
				return domain.WrapError(domain.ErrInvalidArgument, "invalid relation action")
			}
			if r.Action != domain.RelationActionAccept && r.Action != domain.RelationActionReject && r.RequestID == "" {
				return r.Target.Validate()
			}
			return nil
		},
		getExtras: func(r *provider.ActRelationRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.RelationPort, r provider.ActRelationRequest) (provider.ActRelationResult, error) {
			return p.ActRelation(c, r)
		},
		onSuccess: func(c context.Context, acc domain.Account, r provider.ActRelationRequest, res provider.ActRelationResult) {
			t := r.Target
			_, _ = e.IngestEvent(c, domain.EventEnvelope{
				Topic:     TopicRelation.Name(),
				AccountID: accountID,
				Platform:  acc.Platform,
				Subject:   &t,
				Relation:  &domain.RelationEvent{Target: t, Action: r.Action, Edge: res.Edge},
			})
		},
	})
}

// -----------------------------------------------------------------------------
// 4. RoomPort dispatch
// -----------------------------------------------------------------------------

func (e *Engine) CreateRoom(ctx context.Context, accountID string, req provider.CreateRoomRequest) (domain.Entity, error) {
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.RoomPort, provider.CreateRoomRequest, domain.Entity]{
		command:    "CreateRoom",
		portName:   "RoomPort",
		cap:        capability.RoomCreate,
		extraScope: "room",
		idemKey:    req.IdempotencyKey,
		getExtras:  func(r *provider.CreateRoomRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.RoomPort, r provider.CreateRoomRequest) (domain.Entity, error) {
			return p.CreateRoom(c, r)
		},
	})
}

func (e *Engine) LeaveRoom(ctx context.Context, accountID string, req provider.LeaveRoomRequest) error {
	_, err := executeWrite(ctx, e, accountID, req, writeSpec[provider.RoomPort, provider.LeaveRoomRequest, struct{}]{
		command:    "LeaveRoom",
		portName:   "RoomPort",
		cap:        capability.RoomLeave,
		extraScope: "room",
		idemKey:    req.IdempotencyKey,
		validate:   func(r provider.LeaveRoomRequest) error { return r.Room.Validate() },
		getExtras:  func(r *provider.LeaveRoomRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.RoomPort, r provider.LeaveRoomRequest) (struct{}, error) {
			return struct{}{}, p.LeaveRoom(c, r)
		},
	})
	return err
}

func (e *Engine) ListRoomMembers(ctx context.Context, accountID string, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	return executeRead(ctx, e, accountID, "RoomPort", capability.RoomMembersRead, "room", req,
		func(r provider.ListRoomMembersRequest) error { return r.Room.Validate() },
		func(r *provider.ListRoomMembersRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.RoomPort, r provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
			return p.ListRoomMembers(c, r)
		},
	)
}

func (e *Engine) MutateRoomMembers(ctx context.Context, accountID string, req provider.MutateRoomMembersRequest) (provider.MutateRoomMembersResult, error) {
	capKey := capability.RoomMembersAdd
	if req.Action == domain.MemberMutationRemove {
		capKey = capability.RoomMembersRemove
	} else if req.Action == domain.MemberMutationSetAdmin || req.Action == domain.MemberMutationUnsetAdmin {
		capKey = capability.RoomModerate
	}
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.RoomPort, provider.MutateRoomMembersRequest, provider.MutateRoomMembersResult]{
		command:    "MutateRoomMembers",
		portName:   "RoomPort",
		cap:        capKey,
		extraScope: "room",
		idemKey:    req.IdempotencyKey,
		validate: func(r provider.MutateRoomMembersRequest) error {
			if err := r.Room.Validate(); err != nil {
				return err
			}
			if !r.Action.Valid() {
				return domain.WrapError(domain.ErrInvalidArgument, "invalid room member mutation action")
			}
			if len(r.MemberIDs) == 0 {
				return domain.WrapError(domain.ErrInvalidArgument, "member_ids must not be empty")
			}
			return nil
		},
		getExtras: func(r *provider.MutateRoomMembersRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.RoomPort, r provider.MutateRoomMembersRequest) (provider.MutateRoomMembersResult, error) {
			return p.MutateRoomMembers(c, r)
		},
	})
}

func (e *Engine) RestrictRoomMember(ctx context.Context, accountID string, req provider.RestrictRoomMemberRequest) (provider.RestrictRoomMemberResult, error) {
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.RoomPort, provider.RestrictRoomMemberRequest, provider.RestrictRoomMemberResult]{
		command:    "RestrictRoomMember",
		portName:   "RoomPort",
		cap:        capability.RoomModerate,
		extraScope: "room",
		validate: func(r provider.RestrictRoomMemberRequest) error {
			if err := r.Room.Validate(); err != nil {
				return err
			}
			if r.MemberID == "" || !r.Restriction.Valid() {
				return domain.WrapError(domain.ErrInvalidArgument, "member_id and valid restriction are required")
			}
			return nil
		},
		getExtras: func(r *provider.RestrictRoomMemberRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.RoomPort, r provider.RestrictRoomMemberRequest) (provider.RestrictRoomMemberResult, error) {
			return p.RestrictRoomMember(c, r)
		},
	})
}

// -----------------------------------------------------------------------------
// 5. MessagingPort dispatch
// -----------------------------------------------------------------------------

func (e *Engine) SendMessage(ctx context.Context, accountID string, req provider.SendMessageRequest) (domain.Message, error) {
	req.Media = cloneMediaSlice(req.Media)
	req.Extras = req.Extras.Clone()
	if req.Kind == domain.MessageKindUnspecified {
		req.Kind = domain.MessageKindText
	}
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.MessagingPort, provider.SendMessageRequest, domain.Message]{
		command:    "SendMessage",
		portName:   "MessagingPort",
		cap:        capability.MessagingSend,
		extraScope: "message",
		idemKey:    req.IdempotencyKey,
		purpose:    "message",
		validate: func(r provider.SendMessageRequest) error {
			if err := r.Target.Validate(); err != nil {
				return err
			}
			if !r.Kind.Valid() {
				return domain.WrapError(domain.ErrInvalidArgument, "invalid message kind")
			}
			return nil
		},
		getExtras: func(r *provider.SendMessageRequest) *domain.Extras { return &r.Extras },
		getMedia:  func(r *provider.SendMessageRequest) []*domain.MediaRef { return mediaPtrs(r.Media, nil) },
		call: func(c context.Context, p provider.MessagingPort, r provider.SendMessageRequest) (domain.Message, error) {
			return p.SendMessage(c, r)
		},
		onSuccess: func(c context.Context, acc domain.Account, r provider.SendMessageRequest, msg domain.Message) {
			msg.IsOutgoing = true
			if msg.AccountID == "" {
				msg.AccountID = accountID
			}
			subj := msg.Subject
			_, _ = e.IngestEvent(c, domain.EventEnvelope{
				Topic:     TopicInboundMessage.Name(),
				AccountID: accountID,
				Platform:  acc.Platform,
				Subject:   &subj,
				Message:   &msg,
			})
		},
	})
}

func (e *Engine) ListMessages(ctx context.Context, accountID string, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	capKey := capability.MessagingHistory
	if req.Query != "" {
		capKey = capability.MessagingSearch
	}
	return executeRead(ctx, e, accountID, "MessagingPort", capKey, "message", req,
		func(r provider.ListMessagesRequest) error {
			if r.Query != "" && r.Target.IsZero() {
				return nil
			}
			return r.Target.Validate()
		},
		func(r *provider.ListMessagesRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.MessagingPort, r provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
			return p.ListMessages(c, r)
		},
	)
}

func (e *Engine) EditMessage(ctx context.Context, accountID string, req provider.EditMessageRequest) (domain.Message, error) {
	req.Media = cloneMediaSlice(req.Media)
	req.Extras = req.Extras.Clone()
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.MessagingPort, provider.EditMessageRequest, domain.Message]{
		command:    "EditMessage",
		portName:   "MessagingPort",
		cap:        capability.MessagingEdit,
		extraScope: "message",
		purpose:    "message",
		validate:   func(r provider.EditMessageRequest) error { return r.Message.Validate() },
		getExtras:  func(r *provider.EditMessageRequest) *domain.Extras { return &r.Extras },
		getMedia:   func(r *provider.EditMessageRequest) []*domain.MediaRef { return mediaPtrs(r.Media, nil) },
		call: func(c context.Context, p provider.MessagingPort, r provider.EditMessageRequest) (domain.Message, error) {
			return p.EditMessage(c, r)
		},
	})
}

func (e *Engine) ForwardMessage(ctx context.Context, accountID string, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.MessagingPort, provider.ForwardMessageRequest, []domain.Message]{
		command:    "ForwardMessage",
		portName:   "MessagingPort",
		cap:        capability.MessagingForward,
		extraScope: "message",
		idemKey:    req.IdempotencyKey,
		validate: func(r provider.ForwardMessageRequest) error {
			if err := r.Message.Validate(); err != nil {
				return err
			}
			if len(r.Destinations) == 0 {
				return domain.WrapError(domain.ErrInvalidArgument, "destinations must not be empty")
			}
			for _, d := range r.Destinations {
				if err := d.Validate(); err != nil {
					return err
				}
			}
			return nil
		},
		getExtras: func(r *provider.ForwardMessageRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.MessagingPort, r provider.ForwardMessageRequest) ([]domain.Message, error) {
			return p.ForwardMessage(c, r)
		},
	})
}

func (e *Engine) SetConversationState(ctx context.Context, accountID string, req provider.SetConversationStateRequest) error {
	capKey := capability.MessagingMarkRead
	if req.Typing != nil {
		capKey = capability.MessagingTyping
	}
	_, err := executeWrite(ctx, e, accountID, req, writeSpec[provider.MessagingPort, provider.SetConversationStateRequest, struct{}]{
		command:    "SetConversationState",
		portName:   "MessagingPort",
		cap:        capKey,
		extraScope: "message",
		validate:   func(r provider.SetConversationStateRequest) error { return r.Target.Validate() },
		getExtras:  func(r *provider.SetConversationStateRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.MessagingPort, r provider.SetConversationStateRequest) (struct{}, error) {
			return struct{}{}, p.SetConversationState(c, r)
		},
	})
	return err
}

// -----------------------------------------------------------------------------
// 6. ContentPort dispatch (with native Engine FeedKind="watch" aggregation)
// -----------------------------------------------------------------------------

func (e *Engine) GetContent(ctx context.Context, accountID string, req provider.GetContentRequest) (domain.Publication, error) {
	return executeRead(ctx, e, accountID, "ContentPort", capability.ContentRead, "publication", req,
		func(r provider.GetContentRequest) error { return r.Subject.Validate() },
		func(r *provider.GetContentRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.ContentPort, r provider.GetContentRequest) (domain.Publication, error) {
			return p.GetContent(c, r)
		},
	)
}

func (e *Engine) ListContent(ctx context.Context, accountID string, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if (req.Target.Kind == domain.SubjectFeed && req.Target.ID == "watch") || req.FeedKind == "watch" {
		return e.listWatchFeed(ctx, accountID, req)
	}
	capKey := capability.ContentRead
	if req.Query != "" {
		capKey = capability.ContentSearch
	}
	return executeRead(ctx, e, accountID, "ContentPort", capKey, "publication", req,
		func(r provider.ListContentRequest) error {
			if r.Target.IsZero() {
				return nil
			}
			return r.Target.Validate()
		},
		func(r *provider.ListContentRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.ContentPort, r provider.ListContentRequest) (provider.ListContentResult, error) {
			return p.ListContent(c, r)
		},
	)
}

func (e *Engine) PublishContent(ctx context.Context, accountID string, req provider.PublishContentRequest) (domain.Publication, error) {
	req.Media = cloneMediaSlice(req.Media)
	req.Cover = cloneMediaPtr(req.Cover)
	req.Extras = req.Extras.Clone()
	if req.Kind == domain.ContentKindUnspecified {
		req.Kind = domain.ContentKindPost
	}
	capKey := publishCap(req)
	purpose := "post"
	if capKey == capability.PublishVideo {
		purpose = "video"
	}
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.ContentPort, provider.PublishContentRequest, domain.Publication]{
		command:    "PublishContent",
		portName:   "ContentPort",
		cap:        capKey,
		extraScope: "publication",
		idemKey:    req.IdempotencyKey,
		purpose:    purpose,
		validate: func(r provider.PublishContentRequest) error {
			if !r.Kind.Valid() {
				return domain.WrapError(domain.ErrInvalidArgument, "invalid content kind")
			}
			if !r.Destination.IsZero() {
				if err := r.Destination.Validate(); err != nil {
					return err
				}
			}
			return nil
		},
		getExtras: func(r *provider.PublishContentRequest) *domain.Extras { return &r.Extras },
		getMedia:  func(r *provider.PublishContentRequest) []*domain.MediaRef { return mediaPtrs(r.Media, nil) },
		getCover:  func(r *provider.PublishContentRequest) *domain.MediaRef { return r.Cover },
		call: func(c context.Context, p provider.ContentPort, r provider.PublishContentRequest) (domain.Publication, error) {
			return p.PublishContent(c, r)
		},
		onSuccess: func(c context.Context, acc domain.Account, r provider.PublishContentRequest, pub domain.Publication) {
			if pub.AccountID == "" {
				pub.AccountID = accountID
			}
			subj := pub.Subject
			_, _ = e.IngestEvent(c, domain.EventEnvelope{
				Topic:       TopicPublication.Name(),
				AccountID:   accountID,
				Platform:    acc.Platform,
				Subject:     &subj,
				Publication: &pub,
			})
		},
	})
}

func (e *Engine) ListComments(ctx context.Context, accountID string, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	return executeRead(ctx, e, accountID, "ContentPort", capability.CommentRead, "comment", req,
		func(r provider.ListCommentsRequest) error { return r.Target.Validate() },
		func(r *provider.ListCommentsRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.ContentPort, r provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
			return p.ListComments(c, r)
		},
	)
}

func (e *Engine) PostComment(ctx context.Context, accountID string, req provider.PostCommentRequest) (domain.Comment, error) {
	req.Media = cloneMediaSlice(req.Media)
	req.Extras = req.Extras.Clone()
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.ContentPort, provider.PostCommentRequest, domain.Comment]{
		command:    "PostComment",
		portName:   "ContentPort",
		cap:        capability.CommentWrite,
		extraScope: "comment",
		idemKey:    req.IdempotencyKey,
		purpose:    "comment",
		validate: func(r provider.PostCommentRequest) error {
			if err := r.Target.Validate(); err != nil {
				return err
			}
			if r.Text == "" && len(r.Media) == 0 {
				return domain.WrapError(domain.ErrInvalidArgument, "comment text or media is required")
			}
			return nil
		},
		getExtras: func(r *provider.PostCommentRequest) *domain.Extras { return &r.Extras },
		getMedia:  func(r *provider.PostCommentRequest) []*domain.MediaRef { return mediaPtrs(r.Media, nil) },
		call: func(c context.Context, p provider.ContentPort, r provider.PostCommentRequest) (domain.Comment, error) {
			return p.PostComment(c, r)
		},
		onSuccess: func(c context.Context, acc domain.Account, r provider.PostCommentRequest, cm domain.Comment) {
			subj := cm.Subject
			_, _ = e.IngestEvent(c, domain.EventEnvelope{
				Topic:     TopicEngagement.Name(),
				AccountID: accountID,
				Platform:  acc.Platform,
				Subject:   &subj,
				Comment:   &cm,
			})
		},
	})
}

// -----------------------------------------------------------------------------
// 8. InteractionPort dispatch
// -----------------------------------------------------------------------------

func (e *Engine) SetReaction(ctx context.Context, accountID string, req provider.SetReactionRequest) (bool, error) {
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.InteractionPort, provider.SetReactionRequest, bool]{
		command:    "SetReaction",
		portName:   "InteractionPort",
		cap:        reactCap(req.Subject.Kind),
		extraScope: "interaction",
		validate:   func(r provider.SetReactionRequest) error { return r.Subject.Validate() },
		getExtras:  func(r *provider.SetReactionRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.InteractionPort, r provider.SetReactionRequest) (bool, error) {
			return p.SetReaction(c, r)
		},
		onSuccess: func(c context.Context, acc domain.Account, r provider.SetReactionRequest, active bool) {
			subj := r.Subject
			_, _ = e.IngestEvent(c, domain.EventEnvelope{
				Topic:       TopicEngagement.Name(),
				AccountID:   accountID,
				Platform:    acc.Platform,
				Subject:     &subj,
				Interaction: &domain.InteractionEvent{Subject: subj, Kind: "reaction", Reaction: r.Reaction, Active: active},
			})
		},
	})
}

func (e *Engine) SetPinned(ctx context.Context, accountID string, req provider.SetPinnedRequest) (bool, error) {
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.InteractionPort, provider.SetPinnedRequest, bool]{
		command:    "SetPinned",
		portName:   "InteractionPort",
		cap:        pinCap(req.Subject.Kind),
		extraScope: "interaction",
		validate:   func(r provider.SetPinnedRequest) error { return r.Subject.Validate() },
		getExtras:  func(r *provider.SetPinnedRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.InteractionPort, r provider.SetPinnedRequest) (bool, error) {
			return p.SetPinned(c, r)
		},
		onSuccess: func(c context.Context, acc domain.Account, r provider.SetPinnedRequest, pinned bool) {
			subj := r.Subject
			_, _ = e.IngestEvent(c, domain.EventEnvelope{
				Topic:       TopicEngagement.Name(),
				AccountID:   accountID,
				Platform:    acc.Platform,
				Subject:     &subj,
				Interaction: &domain.InteractionEvent{Subject: subj, Kind: "pin", Active: pinned},
			})
		},
	})
}

func (e *Engine) DeleteSubject(ctx context.Context, accountID string, req provider.DeleteSubjectRequest) error {
	if req.Subject.Kind == domain.SubjectDraft {
		return e.DeleteDraft(ctx, accountID, req.Subject.ID)
	}
	_, err := executeWrite(ctx, e, accountID, req, writeSpec[provider.InteractionPort, provider.DeleteSubjectRequest, struct{}]{
		command:    "DeleteSubject",
		portName:   "InteractionPort",
		cap:        deleteCap(req.Subject.Kind),
		extraScope: "interaction",
		validate:   func(r provider.DeleteSubjectRequest) error { return r.Subject.Validate() },
		getExtras:  func(r *provider.DeleteSubjectRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.InteractionPort, r provider.DeleteSubjectRequest) (struct{}, error) {
			return struct{}{}, p.DeleteSubject(c, r)
		},
		onSuccess: func(c context.Context, acc domain.Account, r provider.DeleteSubjectRequest, _ struct{}) {
			subj := r.Subject
			kind := "deleted"
			if subj.Kind == domain.SubjectMessage {
				kind = "recalled"
			}
			_, _ = e.IngestEvent(c, domain.EventEnvelope{
				Topic:     TopicMutation.Name(),
				AccountID: accountID,
				Platform:  acc.Platform,
				Subject:   &subj,
				Mutation:  &domain.MutationEvent{Subject: subj, Kind: kind},
			})
		},
	})
	return err
}

// -----------------------------------------------------------------------------
// 9. CollectionPort dispatch
// -----------------------------------------------------------------------------

func (e *Engine) ListCollections(ctx context.Context, accountID string, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	return executeRead(ctx, e, accountID, "CollectionPort", capability.CollectionRead, "collection", req,
		nil,
		func(r *provider.ListCollectionsRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.CollectionPort, r provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
			return p.ListCollections(c, r)
		},
	)
}

func (e *Engine) GetCollection(ctx context.Context, accountID string, subject domain.SubjectRef) (domain.CollectionItem, error) {
	return executeRead(ctx, e, accountID, "CollectionPort", capability.CollectionRead, "collection", subject,
		func(s domain.SubjectRef) error { return s.Validate() },
		nil,
		func(c context.Context, p provider.CollectionPort, s domain.SubjectRef) (domain.CollectionItem, error) {
			return p.GetCollection(c, s)
		},
	)
}

func (e *Engine) SaveCollection(ctx context.Context, accountID string, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	req.Media = cloneMediaSlice(req.Media)
	req.Extras = req.Extras.Clone()
	capKey := capability.CollectionNote
	if req.Source != nil {
		capKey = capability.CollectionBookmark
	}
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.CollectionPort, provider.SaveCollectionRequest, domain.CollectionItem]{
		command:    "SaveCollection",
		portName:   "CollectionPort",
		cap:        capKey,
		extraScope: "collection",
		idemKey:    req.IdempotencyKey,
		purpose:    "collection",
		validate: func(r provider.SaveCollectionRequest) error {
			if r.Source != nil {
				return r.Source.Validate()
			}
			return nil
		},
		getExtras: func(r *provider.SaveCollectionRequest) *domain.Extras { return &r.Extras },
		getMedia:  func(r *provider.SaveCollectionRequest) []*domain.MediaRef { return mediaPtrs(r.Media, nil) },
		call: func(c context.Context, p provider.CollectionPort, r provider.SaveCollectionRequest) (domain.CollectionItem, error) {
			return p.SaveCollection(c, r)
		},
	})
}

func (e *Engine) UpdateCollection(ctx context.Context, accountID string, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.CollectionPort, provider.UpdateCollectionRequest, domain.CollectionItem]{
		command:    "UpdateCollection",
		portName:   "CollectionPort",
		cap:        capability.CollectionNote,
		extraScope: "collection",
		validate:   func(r provider.UpdateCollectionRequest) error { return r.Subject.Validate() },
		getExtras:  func(r *provider.UpdateCollectionRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.CollectionPort, r provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
			return p.UpdateCollection(c, r)
		},
	})
}

// -----------------------------------------------------------------------------
// 10. TaxonomyPort dispatch
// -----------------------------------------------------------------------------

func (e *Engine) ListTags(ctx context.Context, accountID string, scope domain.TagScope) ([]domain.Tag, error) {
	return executeRead(ctx, e, accountID, "TaxonomyPort", capability.TagRead, "tag", scope,
		func(s domain.TagScope) error {
			if !s.Valid() {
				return domain.WrapError(domain.ErrInvalidArgument, "invalid tag scope")
			}
			return nil
		},
		nil,
		func(c context.Context, p provider.TaxonomyPort, s domain.TagScope) ([]domain.Tag, error) {
			return p.ListTags(c, s)
		},
	)
}

func (e *Engine) CreateTag(ctx context.Context, accountID string, req provider.CreateTagRequest) (domain.Tag, error) {
	return executeWrite(ctx, e, accountID, req, writeSpec[provider.TaxonomyPort, provider.CreateTagRequest, domain.Tag]{
		command:    "CreateTag",
		portName:   "TaxonomyPort",
		cap:        capability.TagManage,
		extraScope: "tag",
		idemKey:    req.IdempotencyKey,
		validate: func(r provider.CreateTagRequest) error {
			if !r.Scope.Valid() || r.Name == "" {
				return domain.WrapError(domain.ErrInvalidArgument, "valid scope and tag name are required")
			}
			return nil
		},
		getExtras: func(r *provider.CreateTagRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.TaxonomyPort, r provider.CreateTagRequest) (domain.Tag, error) {
			return p.CreateTag(c, r)
		},
	})
}

func (e *Engine) DeleteTag(ctx context.Context, accountID string, req provider.DeleteTagRequest) error {
	_, err := executeWrite(ctx, e, accountID, req, writeSpec[provider.TaxonomyPort, provider.DeleteTagRequest, struct{}]{
		command:    "DeleteTag",
		portName:   "TaxonomyPort",
		cap:        capability.TagManage,
		extraScope: "tag",
		validate: func(r provider.DeleteTagRequest) error {
			if !r.Scope.Valid() || r.TagID == "" {
				return domain.WrapError(domain.ErrInvalidArgument, "valid scope and tag_id are required")
			}
			return nil
		},
		getExtras: func(r *provider.DeleteTagRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.TaxonomyPort, r provider.DeleteTagRequest) (struct{}, error) {
			return struct{}{}, p.DeleteTag(c, r)
		},
	})
	return err
}

func (e *Engine) AssignTags(ctx context.Context, accountID string, req provider.AssignTagsRequest) error {
	_, err := executeWrite(ctx, e, accountID, req, writeSpec[provider.TaxonomyPort, provider.AssignTagsRequest, struct{}]{
		command:    "AssignTags",
		portName:   "TaxonomyPort",
		cap:        capability.TagAssign,
		extraScope: "tag",
		validate: func(r provider.AssignTagsRequest) error {
			if !r.Scope.Valid() {
				return domain.WrapError(domain.ErrInvalidArgument, "invalid tag scope")
			}
			return r.Subject.Validate()
		},
		getExtras: func(r *provider.AssignTagsRequest) *domain.Extras { return &r.Extras },
		call: func(c context.Context, p provider.TaxonomyPort, r provider.AssignTagsRequest) (struct{}, error) {
			return struct{}{}, p.AssignTags(c, r)
		},
	})
	return err
}

// -----------------------------------------------------------------------------
// 11. MediaPort & streaming BlobStore dispatch
// -----------------------------------------------------------------------------

func (e *Engine) UploadMedia(ctx context.Context, accountID string, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if req.Reader == nil {
		if err := req.Ref.Validate(); err != nil {
			return domain.MediaRef{}, err
		}
	}
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return domain.MediaRef{}, err
	}
	defer release()
	acc, err := e.admitAccountHealth(ctx, accountID, rt, true)
	if err != nil {
		return domain.MediaRef{}, err
	}
	port, err := requirePort[provider.MediaPort](rt, "MediaPort")
	if err != nil {
		return domain.MediaRef{}, err
	}
	if err := e.requireCap(ctx, acc, rt, capability.MediaUpload); err != nil {
		return domain.MediaRef{}, err
	}
	desc := rt.driver.Descriptor()
	req.Extras = injectExtraDefaults(req.Extras, desc.ExtraSchemas, "media")
	if err := validateExtrasForScope(req.Extras, desc.ExtraSchemas, "media"); err != nil {
		return domain.MediaRef{}, err
	}
	var closer io.Closer
	if req.Reader == nil {
		rc, meta, err := e.openMediaRef(ctx, desc.MediaPolicy, req.Ref)
		if err != nil {
			return domain.MediaRef{}, err
		}
		closer = rc
		req.Reader = rc
		req.Meta = meta
		defer func() { _ = closer.Close() }()
	}
	return checked(port.UploadMedia(ctx, req))
}

func (e *Engine) DownloadMedia(ctx context.Context, accountID string, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := ref.Validate(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	defer release()
	acc, err := e.admitAccountHealth(ctx, accountID, rt, false)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	port, err := requirePort[provider.MediaPort](rt, "MediaPort")
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if err := e.requireCap(ctx, acc, rt, capability.MediaDownload); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	return checkedPair(port.DownloadMedia(ctx, ref))
}

func (e *Engine) ResolveMediaRef(ctx context.Context, accountID string, ref domain.MediaRef) (domain.MediaRef, error) {
	return executeRead(ctx, e, accountID, "MediaPort", capability.MediaDownload, "media", ref,
		func(r domain.MediaRef) error { return r.Validate() },
		nil,
		func(c context.Context, p provider.MediaPort, r domain.MediaRef) (domain.MediaRef, error) {
			return p.ResolveMediaRef(c, r)
		},
	)
}

func (e *Engine) UploadBlobStream(ctx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, bool, error) {
	if err := meta.Extras.Validate(); err != nil {
		return domain.BlobMeta{}, false, err
	}
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = e.Now()
	}
	stored, dedup, err := e.store.PutBlobStream(ctx, meta, r)
	if err != nil {
		return domain.BlobMeta{}, false, domain.NormalizeError(err)
	}
	return stored, dedup, nil
}

func (e *Engine) OpenBlob(ctx context.Context, digest string) (domain.ReadSeekCloser, domain.BlobMeta, error) {
	return checkedPair(e.store.OpenBlob(ctx, digest))
}

func (e *Engine) GetBlobMeta(ctx context.Context, digest string) (domain.BlobMeta, error) {
	return checked(e.store.GetBlobMeta(ctx, digest))
}

func (e *Engine) CreateSignedMediaURL(ctx context.Context, digest string, ttl time.Duration) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if _, err := e.store.GetBlobMeta(ctx, digest); err != nil {
		return "", time.Time{}, domain.NormalizeError(err)
	}
	now := e.Now()
	token := e.mediaSigner.Sign(digest, ttl, now)
	expiresAt := now.Add(ttl)
	path := "/media/signed/" + token
	if e.baseURL != "" {
		return e.baseURL + path, expiresAt, nil
	}
	return path, expiresAt, nil
}

func (e *Engine) VerifySignedMediaToken(token string) (string, error) {
	digest, err := e.mediaSigner.Verify(token, e.Now())
	if err != nil {
		return "", domain.WrapError(domain.ErrPermissionDenied, "invalid or expired media token")
	}
	return digest, nil
}

// -----------------------------------------------------------------------------
// 12. InsightPort dispatch
// -----------------------------------------------------------------------------

func (e *Engine) GetMetrics(ctx context.Context, accountID string, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	return executeRead(ctx, e, accountID, "InsightPort", metricsCap(req.Subject.Kind), "entity", req,
		func(r provider.GetMetricsRequest) error { return r.Subject.Validate() },
		func(r *provider.GetMetricsRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.InsightPort, r provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
			return p.GetMetrics(c, r)
		},
	)
}

func (e *Engine) ExtractArticle(ctx context.Context, accountID string, req provider.ExtractArticleRequest) (domain.ArticleContent, error) {
	return executeRead(ctx, e, accountID, "InsightPort", capability.InsightArticleExtract, "publication", req,
		func(r provider.ExtractArticleRequest) error {
			if r.Subject.IsZero() && r.URL == "" {
				return domain.WrapError(domain.ErrInvalidArgument, "subject or url is required for ExtractArticle")
			}
			if !r.Subject.IsZero() {
				return r.Subject.Validate()
			}
			return nil
		},
		func(r *provider.ExtractArticleRequest) *domain.Extras { return &r.Extras },
		func(c context.Context, p provider.InsightPort, r provider.ExtractArticleRequest) (domain.ArticleContent, error) {
			return p.ExtractArticle(c, r)
		},
	)
}
