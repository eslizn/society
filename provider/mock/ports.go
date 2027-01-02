package mock

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// 1. AuthPort
func (d *Driver) StartAuth(_ context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	method, err := provider.ResolveAuthMethod(d.Descriptor().AuthMethods, req.Method)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	kind := domain.AuthStepKindQRCode
	var qrURL, oauthURL string
	switch method {
	case domain.AuthMethodCode:
		kind = domain.AuthStepKindSMSCode
	case domain.AuthMethodOAuth:
		kind = domain.AuthStepKindOAuthURL
		oauthURL = "https://mock.local/oauth/authorize"
	case domain.AuthMethodTicket:
		kind = domain.AuthStepKindTicket
	default:
		qrURL = "https://mock.local/auth/qr/" + d.Config().AccountID
	}
	ch := domain.AuthChallenge{
		SessionID: d.nextID("auth"), AccountID: d.Config().AccountID,
		Method: method, Kind: kind, Prompt: "mock challenge",
		QRCodeURL: qrURL, OAuthURL: oauthURL,
		ExpiresAt: d.Now().Add(5 * time.Minute),
	}
	return d.authMgr.StartInteractive(ch), nil
}

func (d *Driver) GetAuth(ctx context.Context, sessionID string) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	return d.authMgr.Get(ctx, sessionID)
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	if sub.Kind == domain.AuthStepKindTicket {
		if strings.TrimSpace(sub.Secret) == "" && len(sub.Fields) == 0 {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "ticket submission requires non-empty secret or fields")
		}
		if sub.SessionID != "" {
			cur, err := d.authMgr.Get(ctx, sub.SessionID)
			if err != nil {
				return domain.AuthChallenge{}, err
			}
			if cur.Kind.IsTerminal() {
				return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("auth session %q is already terminal (%s)", cur.SessionID, cur.Kind))
			}
		}
		ch := domain.AuthChallenge{SessionID: sub.SessionID, AccountID: d.Config().AccountID, Method: domain.AuthMethodTicket, Kind: domain.AuthStepKindCompleted}
		d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated")
		return d.authMgr.CompletePreempting(ch), nil
	}
	if sub.SessionID == "" {
		if cur, err := d.authMgr.Get(ctx, ""); err == nil && !cur.Kind.IsTerminal() && cur.Kind != domain.AuthStepKindTicket {
			if strings.TrimSpace(sub.Code) == "" && strings.TrimSpace(sub.Secret) == "" && len(sub.Fields) == 0 {
				return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "auth submission requires non-empty code, secret, or fields")
			}
			ch := domain.AuthChallenge{SessionID: cur.SessionID, AccountID: d.Config().AccountID, Method: cur.Method, Kind: domain.AuthStepKindCompleted}
			d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated")
			return d.authMgr.Advance(ch), nil
		}
		if strings.TrimSpace(sub.Secret) == "" && len(sub.Fields) == 0 {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "ticket submission requires non-empty secret or fields")
		}
		ch := domain.AuthChallenge{AccountID: d.Config().AccountID, Method: domain.AuthMethodTicket, Kind: domain.AuthStepKindCompleted}
		d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated")
		return d.authMgr.CompletePreempting(ch), nil
	}
	cur, err := d.authMgr.Get(ctx, sub.SessionID)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if cur.Kind.IsTerminal() {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("auth session %q is already terminal (%s)", cur.SessionID, cur.Kind))
	}
	if cur.Kind == domain.AuthStepKindTicket && strings.TrimSpace(sub.Secret) == "" && len(sub.Fields) == 0 {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "ticket submission requires non-empty secret or fields")
	}
	ch := domain.AuthChallenge{SessionID: sub.SessionID, AccountID: d.Config().AccountID, Method: cur.Method, Kind: domain.AuthStepKindCompleted}
	d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated")
	return d.authMgr.Advance(ch), nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return nil, err
	}
	return d.authMgr.Watch(ctx, sessionID)
}

func (d *Driver) CancelAuth(_ context.Context, sessionID string) error {
	if err := d.RequireStarted(); err != nil {
		return err
	}
	return d.authMgr.Cancel(sessionID)
}

func (d *Driver) Logout(context.Context) error {
	if err := d.RequireStarted(); err != nil {
		return err
	}
	d.authMgr.Reset()
	d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "logged out")
	return nil
}

func (d *Driver) SessionState(context.Context) (provider.SessionState, error) {
	return provider.SessionState{ClearKeys: []string{"mock_token"}}, nil
}

// 2. EntityPort
func (d *Driver) GetEntity(_ context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	if err := d.RequireReadable(); err != nil {
		return domain.Entity{}, err
	}
	d.mu.RLock()
	ent, ok := d.entities[req.Subject.Key()]
	d.mu.RUnlock()
	if !ok {
		return domain.Entity{}, domain.WrapError(domain.ErrNotFound, "entity not found")
	}
	if req.IncludeQRCode {
		ent.QRCode = &domain.QRCode{Subject: req.Subject, URL: "https://mock.local/qr/" + req.Subject.ID, ExpiresAt: d.Now().Add(time.Hour)}
	}
	return ent, nil
}

func (d *Driver) ListEntities(_ context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if err := d.RequireReadable(); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	d.mu.RLock()
	var out []domain.Entity
	for _, e := range d.entities {
		if req.Kind != "" && e.Subject.Kind != req.Kind {
			continue
		}
		if req.Query != "" && !strings.Contains(strings.ToLower(e.Name+" "+e.Handle), strings.ToLower(req.Query)) {
			continue
		}
		out = append(out, e)
	}
	d.mu.RUnlock()
	return provider.ListEntitiesResult{Entities: out}, nil
}

func (d *Driver) UpdateEntity(_ context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Entity{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.entities[req.Subject.Key()]
	if !ok {
		e = domain.Entity{Subject: req.Subject, AccountID: d.Config().AccountID, Platform: Platform}
	}
	if req.DisplayName != nil {
		e.Name = *req.DisplayName
	}
	if req.Alias != nil {
		e.Alias = *req.Alias
	}
	if req.Bio != nil {
		e.Bio = *req.Bio
	}
	if req.Topic != nil {
		if e.Room == nil {
			e.Room = &domain.RoomFacet{}
		}
		e.Room.Topic = *req.Topic
	}
	if req.Announcement != nil {
		if e.Room == nil {
			e.Room = &domain.RoomFacet{}
		}
		e.Room.Announcement = *req.Announcement
	}
	if req.Muted != nil || req.Pinned != nil {
		if e.Conversation == nil {
			e.Conversation = &domain.ConversationFacet{}
		}
		if req.Muted != nil {
			e.Conversation.Muted = *req.Muted
		}
		if req.Pinned != nil {
			e.Conversation.Pinned = *req.Pinned
		}
	}
	e.UpdatedAt = d.Now()
	d.entities[req.Subject.Key()] = e
	return e, nil
}

func (d *Driver) SyncEntities(_ context.Context, _ provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	if err := d.RequireReadable(); err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	d.mu.RLock()
	counts := map[domain.SubjectKind]int32{}
	for _, e := range d.entities {
		counts[e.Subject.Kind]++
	}
	d.mu.RUnlock()
	return provider.SyncEntitiesResult{Counts: counts, SyncedAt: d.Now()}, nil
}

// 3. RelationPort
func (d *Driver) ListRelations(_ context.Context, req provider.ListRelationsRequest) (provider.ListRelationsResult, error) {
	if err := d.RequireReadable(); err != nil {
		return provider.ListRelationsResult{}, err
	}
	d.mu.RLock()
	var out []domain.RelationEdge
	for _, edge := range d.relations {
		if req.Kind != "" && edge.Kind != req.Kind {
			continue
		}
		out = append(out, edge)
	}
	d.mu.RUnlock()
	return provider.ListRelationsResult{Edges: out}, nil
}

func (d *Driver) ActRelation(_ context.Context, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ActRelationResult{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	kind := domain.RelationKindFollowing
	switch req.Action {
	case domain.RelationActionBlock, domain.RelationActionUnblock:
		kind = domain.RelationKindBlocked
	case domain.RelationActionStar, domain.RelationActionUnstar:
		kind = domain.RelationKindStarred
	case domain.RelationActionRequest:
		kind = domain.RelationKindFriendRequest
	case domain.RelationActionAccept, domain.RelationActionReject, domain.RelationActionRemove:
		kind = domain.RelationKindFriend
	}
	edge := domain.RelationEdge{
		EdgeID: d.nextID("rel"), AccountID: d.Config().AccountID, Platform: Platform,
		Target: req.Target, Kind: kind, State: string(req.Action), UpdatedAt: d.Now(),
	}
	key := req.Target.Key() + ":" + string(kind)
	switch req.Action {
	case domain.RelationActionAccept:
		delete(d.relations, req.Target.Key()+":"+string(domain.RelationKindFriendRequest))
		d.relations[key] = edge
	case domain.RelationActionReject:
		delete(d.relations, req.Target.Key()+":"+string(domain.RelationKindFriendRequest))
		delete(d.relations, key)
	case domain.RelationActionUnfollow, domain.RelationActionUnblock,
		domain.RelationActionUnstar, domain.RelationActionRemove:
		delete(d.relations, key)
	default:
		d.relations[key] = edge
	}
	return provider.ActRelationResult{Handled: true, Edge: &edge}, nil
}

// 4. RoomPort
func (d *Driver) CreateRoom(_ context.Context, req provider.CreateRoomRequest) (domain.Entity, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Entity{}, err
	}
	id := d.nextID("room")
	subj := domain.RoomSubject(id)
	ent := domain.Entity{
		Subject: subj, AccountID: d.Config().AccountID, Platform: Platform, Name: req.Topic,
		Room: &domain.RoomFacet{Topic: req.Topic, MemberCount: int32(len(req.MemberIDs))}, UpdatedAt: d.Now(),
	}
	d.mu.Lock()
	d.entities[subj.Key()] = ent
	for _, mid := range req.MemberIDs {
		d.roomMembers[id] = append(d.roomMembers[id], domain.RoomMember{MemberID: mid, RoomID: id, Role: "member", JoinedAt: d.Now()})
	}
	d.mu.Unlock()
	return ent, nil
}

func (d *Driver) LeaveRoom(_ context.Context, req provider.LeaveRoomRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	d.mu.Lock()
	delete(d.entities, req.Room.Key())
	delete(d.roomMembers, req.Room.ID)
	d.mu.Unlock()
	return nil
}

func (d *Driver) ListRoomMembers(_ context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	if err := d.RequireReadable(); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	d.mu.RLock()
	members := slices.Clone(d.roomMembers[req.Room.ID])
	d.mu.RUnlock()
	return provider.ListRoomMembersResult{Members: members}, nil
}

func (d *Driver) MutateRoomMembers(_ context.Context, req provider.MutateRoomMembersRequest) (provider.MutateRoomMembersResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.MutateRoomMembersResult{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	members := d.roomMembers[req.Room.ID]
	for _, mid := range req.MemberIDs {
		switch req.Action {
		case domain.MemberMutationAdd:
			members = append(members, domain.RoomMember{MemberID: mid, RoomID: req.Room.ID, Role: "member", JoinedAt: d.Now()})
		case domain.MemberMutationRemove:
			members = slices.DeleteFunc(members, func(m domain.RoomMember) bool { return m.MemberID == mid })
		case domain.MemberMutationSetAdmin:
			for i := range members {
				if members[i].MemberID == mid {
					members[i].Role = "admin"
				}
			}
		case domain.MemberMutationUnsetAdmin:
			for i := range members {
				if members[i].MemberID == mid {
					members[i].Role = "member"
				}
			}
		}
	}
	d.roomMembers[req.Room.ID] = members
	return provider.MutateRoomMembersResult{SucceededIDs: slices.Clone(req.MemberIDs)}, nil
}

func (d *Driver) RestrictRoomMember(_ context.Context, req provider.RestrictRoomMemberRequest) (provider.RestrictRoomMemberResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.RestrictRoomMemberResult{}, err
	}
	var until time.Time
	if req.Duration > 0 {
		until = d.Now().Add(req.Duration)
	}
	return provider.RestrictRoomMemberResult{Applied: true, Until: until}, nil
}

// 5. MessagingPort
func (d *Driver) SendMessage(_ context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Message{}, err
	}
	id := d.nextID("msg")
	msg := domain.Message{
		Subject: domain.MessageSubject(req.Target.ID, id), MessageID: id,
		AccountID: d.Config().AccountID, Platform: Platform, Target: req.Target,
		ReplyToMessageID: req.ReplyToMessageID, Kind: req.Kind, Text: req.Text,
		Media: req.Media, MentionIDs: req.MentionIDs, IsOutgoing: true,
		ScheduledAt: req.ScheduledAt, Timestamp: d.Now(), Extras: req.Extras,
	}
	d.mu.Lock()
	d.messages[req.Target.ID] = append(d.messages[req.Target.ID], msg)
	d.mu.Unlock()
	return msg, nil
}

func (d *Driver) ListMessages(_ context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.RequireReadable(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	d.mu.RLock()
	var out []domain.Message
	for convID, list := range d.messages {
		if req.Target.ID != "" && convID != req.Target.ID {
			continue
		}
		for _, m := range list {
			if req.Query != "" && !strings.Contains(strings.ToLower(m.Text), strings.ToLower(req.Query)) {
				continue
			}
			out = append(out, m)
		}
	}
	d.mu.RUnlock()
	return provider.ListMessagesResult{Messages: out}, nil
}

func (d *Driver) EditMessage(_ context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Message{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	list := d.messages[req.Message.ContainerID]
	for i := range list {
		if list[i].MessageID == req.Message.ID {
			list[i].Text = req.Text
			list[i].Media = req.Media
			list[i].IsEdited = true
			list[i].EditedAt = d.Now()
			return list[i], nil
		}
	}
	return domain.Message{}, domain.WrapError(domain.ErrNotFound, "message not found")
}

func (d *Driver) ForwardMessage(_ context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return nil, err
	}
	var out []domain.Message
	for _, dst := range req.Destinations {
		m, err := d.SendMessage(context.Background(), provider.SendMessageRequest{
			Target: dst, Kind: domain.MessageKindText, Text: req.Comment,
		})
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func (d *Driver) SetConversationState(_ context.Context, _ provider.SetConversationStateRequest) error {
	return d.RequireAuthenticated()
}

// 6. ContentPort
func (d *Driver) GetContent(_ context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.RequireReadable(); err != nil {
		return domain.Publication{}, err
	}
	d.mu.RLock()
	pub, ok := d.posts[req.Subject.ID]
	d.mu.RUnlock()
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, "publication not found")
	}
	return pub, nil
}

func (d *Driver) ListContent(_ context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.RequireReadable(); err != nil {
		return provider.ListContentResult{}, err
	}
	d.mu.RLock()
	var out []domain.Publication
	for _, p := range d.posts {
		if req.Query != "" && !strings.Contains(strings.ToLower(p.Title+" "+p.Body), strings.ToLower(req.Query)) {
			continue
		}
		out = append(out, p)
	}
	d.mu.RUnlock()
	return provider.ListContentResult{Items: out}, nil
}

func (d *Driver) PublishContent(_ context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	id := d.nextID("post")
	now := d.Now()
	st := domain.PublishStatusPublished
	if !req.ScheduledAt.IsZero() {
		st = domain.PublishStatusScheduled
	}
	var container *domain.SubjectRef
	if !req.Destination.IsZero() {
		c := req.Destination
		container = &c
	}
	pub := domain.Publication{
		Subject: domain.PublicationSubject(id, "tok-"+id), PublicationID: id, DraftID: req.DraftID,
		AccountID: d.Config().AccountID, Platform: Platform, Container: container, ReplyTo: req.ReplyTo,
		Kind: req.Kind, Status: st, Title: req.Title, Body: req.Body, Media: req.Media, Cover: req.Cover,
		Tags: req.Tags, Visibility: req.Visibility, Location: req.Location, ScheduledAt: req.ScheduledAt,
		PublishedAt: now, CreatedAt: now, UpdatedAt: now, Extras: req.Extras,
	}
	d.mu.Lock()
	d.posts[id] = pub
	d.mu.Unlock()
	return pub, nil
}

func (d *Driver) ListComments(_ context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.RequireReadable(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	d.mu.RLock()
	list := slices.Clone(d.comments[req.Target.Key()])
	d.mu.RUnlock()
	return provider.ListCommentsResult{Comments: list}, nil
}

func (d *Driver) PostComment(_ context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Comment{}, err
	}
	id := d.nextID("cmt")
	cm := domain.Comment{
		Subject: domain.CommentSubject(req.Target.ID, id), CommentID: id,
		AccountID: d.Config().AccountID, Platform: Platform, Target: req.Target,
		ParentCommentID: req.ParentCommentID, Text: req.Text, Media: req.Media,
		CreatedAt: d.Now(), Extras: req.Extras,
	}
	d.mu.Lock()
	d.comments[req.Target.Key()] = append(d.comments[req.Target.Key()], cm)
	d.mu.Unlock()
	return cm, nil
}

// 7. RemoteDraftPort
func (d *Driver) SaveRemoteDraft(_ context.Context, req provider.SaveRemoteDraftRequest) (domain.ContentDraft, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.ContentDraft{}, err
	}
	id := req.DraftID
	if id == "" {
		id = d.nextID("rdraft")
	}
	draft := domain.ContentDraft{
		Subject: domain.DraftSubject(id), DraftID: id, RemoteDraftID: "rem-" + id,
		AccountID: d.Config().AccountID, Platform: Platform, Mode: domain.DraftModeRemote,
		State: domain.DraftStateDraft, Kind: req.Kind, Title: req.Title, Body: req.Body,
		Media: req.Media, Cover: req.Cover, Tags: req.Tags, CreatedAt: d.Now(), UpdatedAt: d.Now(),
	}
	d.mu.Lock()
	d.drafts[draft.RemoteDraftID] = draft
	d.mu.Unlock()
	return draft, nil
}

func (d *Driver) DeleteRemoteDraft(_ context.Context, req provider.DeleteRemoteDraftRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	d.mu.Lock()
	delete(d.drafts, req.RemoteDraftID)
	d.mu.Unlock()
	return nil
}

// 8. InteractionPort
func (d *Driver) SetReaction(_ context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	d.mu.Lock()
	d.reactions[req.Subject.Key()+":"+req.Reaction] = req.Active
	d.mu.Unlock()
	return req.Active, nil
}

func (d *Driver) SetPinned(_ context.Context, req provider.SetPinnedRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	d.mu.Lock()
	d.pins[req.Subject.Key()] = req.Pinned
	if req.Subject.Kind == domain.SubjectPublication {
		if p, ok := d.posts[req.Subject.ID]; ok {
			p.Pinned = req.Pinned
			d.posts[req.Subject.ID] = p
		}
	}
	d.mu.Unlock()
	return req.Pinned, nil
}

func (d *Driver) DeleteSubject(_ context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	switch req.Subject.Kind {
	case domain.SubjectPublication:
		delete(d.posts, req.Subject.ID)
	case domain.SubjectCollection:
		delete(d.collections, req.Subject.ID)
	case domain.SubjectMessage:
		list := d.messages[req.Subject.ContainerID]
		for i := range list {
			if list[i].MessageID == req.Subject.ID {
				list[i].IsRecalled = true
			}
		}
	case domain.SubjectComment:
		for k, list := range d.comments {
			d.comments[k] = slices.DeleteFunc(list, func(c domain.Comment) bool { return c.CommentID == req.Subject.ID })
		}
	}
	return nil
}

// 9. CollectionPort
func (d *Driver) ListCollections(_ context.Context, _ provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.RequireReadable(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	d.mu.RLock()
	var out []domain.CollectionItem
	for _, it := range d.collections {
		out = append(out, it)
	}
	d.mu.RUnlock()
	return provider.ListCollectionsResult{Items: out}, nil
}

func (d *Driver) GetCollection(_ context.Context, subject domain.SubjectRef) (domain.CollectionItem, error) {
	if err := d.RequireReadable(); err != nil {
		return domain.CollectionItem{}, err
	}
	d.mu.RLock()
	it, ok := d.collections[subject.ID]
	d.mu.RUnlock()
	if !ok {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrNotFound, "collection not found")
	}
	return it, nil
}

func (d *Driver) SaveCollection(_ context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	id := d.nextID("col")
	it := domain.CollectionItem{
		Subject: domain.CollectionSubject(id), ItemID: id, AccountID: d.Config().AccountID,
		Platform: Platform, Source: req.Source, Kind: req.Kind, Title: req.Title, Text: req.Text,
		URL: req.URL, Media: req.Media, Tags: req.Tags, Starred: req.Starred,
		CreatedAt: d.Now(), UpdatedAt: d.Now(), Extras: req.Extras,
	}
	d.mu.Lock()
	d.collections[id] = it
	d.mu.Unlock()
	return it, nil
}

func (d *Driver) UpdateCollection(_ context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	it, ok := d.collections[req.Subject.ID]
	if !ok {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrNotFound, "collection not found")
	}
	if req.Title != nil {
		it.Title = *req.Title
	}
	if req.Text != nil {
		it.Text = *req.Text
	}
	if req.Tags != nil {
		it.Tags = slices.Clone(req.Tags)
	}
	if req.Starred != nil {
		it.Starred = *req.Starred
	}
	it.UpdatedAt = d.Now()
	d.collections[req.Subject.ID] = it
	return it, nil
}

// 10. TaxonomyPort
func (d *Driver) ListTags(_ context.Context, scope domain.TagScope) ([]domain.Tag, error) {
	if err := d.RequireReadable(); err != nil {
		return nil, err
	}
	d.mu.RLock()
	var out []domain.Tag
	for _, t := range d.tags {
		if scope == "" || t.Scope == scope {
			out = append(out, t)
		}
	}
	d.mu.RUnlock()
	return out, nil
}

func (d *Driver) CreateTag(_ context.Context, req provider.CreateTagRequest) (domain.Tag, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Tag{}, err
	}
	id := d.nextID("tag")
	tag := domain.Tag{Scope: req.Scope, TagID: id, Name: req.Name, Extras: req.Extras}
	d.mu.Lock()
	d.tags[string(req.Scope)+":"+id] = tag
	d.mu.Unlock()
	return tag, nil
}

func (d *Driver) DeleteTag(_ context.Context, req provider.DeleteTagRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	d.mu.Lock()
	delete(d.tags, string(req.Scope)+":"+req.TagID)
	d.mu.Unlock()
	return nil
}

func (d *Driver) AssignTags(_ context.Context, req provider.AssignTagsRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	d.mu.Lock()
	if e, ok := d.entities[req.Subject.Key()]; ok {
		if req.Replace {
			e.Tags = slices.Clone(req.TagIDs)
		} else {
			e.Tags = append(e.Tags, req.TagIDs...)
		}
		d.entities[req.Subject.Key()] = e
	}
	d.mu.Unlock()
	return nil
}

// 11. MediaPort
func (d *Driver) UploadMedia(_ context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MediaRef{}, err
	}
	var (
		data     []byte
		filename = req.Meta.Filename
		mimeType = req.Meta.MimeType
		err      error
	)
	if req.Reader != nil {
		data, err = providerkit.ReadBounded(req.Reader, 32<<20)
		if err != nil {
			return domain.MediaRef{}, err
		}
	} else if req.Ref.State() == domain.MediaRefStateInline {
		data = slices.Clone(req.Ref.InlineBytes)
		if filename == "" {
			filename = req.Ref.Filename
		}
		if mimeType == "" {
			mimeType = req.Ref.MimeType
		}
	} else {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "UploadMedia requires reader or inline_bytes")
	}
	id := d.nextID("media")
	d.mu.Lock()
	d.blobs[id] = data
	d.mu.Unlock()
	return domain.MediaRef{ProviderMediaID: id, MimeType: mimeType, Filename: filename, SizeBytes: int64(len(data))}, nil
}

func (d *Driver) DownloadMedia(_ context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.RequireReadable(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	d.mu.RLock()
	data, ok := d.blobs[ref.ProviderMediaID]
	d.mu.RUnlock()
	if !ok {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, "media not found")
	}
	return io.NopCloser(bytes.NewReader(data)), domain.BlobMeta{MimeType: ref.MimeType, Filename: ref.Filename, SizeBytes: int64(len(data))}, nil
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.RequireReadable(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref, nil
}

// 12. InsightPort
func (d *Driver) GetMetrics(_ context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.RequireReadable(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	return domain.MetricSnapshot{
		Subject: req.Subject, AccountID: d.Config().AccountID, Platform: Platform,
		CapturedAt: d.Now(), Counters: map[string]float64{"views": 42, "likes": 7},
	}, nil
}

func (d *Driver) ExtractArticle(_ context.Context, req provider.ExtractArticleRequest) (domain.ArticleContent, error) {
	if err := d.RequireReadable(); err != nil {
		return domain.ArticleContent{}, err
	}
	return domain.ArticleContent{
		Subject: req.Subject, Title: "Mock Article", URL: req.URL,
		Markdown: "# Mock Article\n\nBody.", PublishedAt: d.Now(),
	}, nil
}

// 13. WebhookInboundPort
func (d *Driver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{Methods: []string{http.MethodPost}, VerifyHeader: "X-Mock-Secret"}
}

func (d *Driver) HandleWebhook(ctx context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	if secret, _ := d.Config().Config["webhook_secret"].(string); secret != "" {
		if req.Headers.Get("X-Mock-Secret") != secret {
			return provider.WebhookResponse{StatusCode: http.StatusForbidden}, domain.WrapError(domain.ErrPermissionDenied, "invalid webhook secret")
		}
	}
	var payload map[string]any
	_ = json.Unmarshal(req.Body, &payload)
	_ = d.EmitSync(ctx, domain.EventEnvelope{Topic: domain.EventTopicSystem, PayloadJSON: string(req.Body)})
	return provider.WebhookResponse{StatusCode: http.StatusOK, ContentType: "application/json", Body: []byte(`{"ok":true}`)}, nil
}
