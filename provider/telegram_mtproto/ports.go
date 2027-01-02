package telegrammtproto

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/provider/internal/telegramcommon"
)

// -----------------------------------------------------------------------------
// 1. AuthPort
// -----------------------------------------------------------------------------

func (d *Driver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	method, err := provider.ResolveAuthMethod(d.Descriptor().AuthMethods, req.Method)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if method == domain.AuthMethodTicket {
		d.mu.Lock()
		clear(d.authSessions)
		d.mu.Unlock()
		ch := domain.AuthChallenge{
			SessionID: d.nextID("mt-ticket"),
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Kind:      domain.AuthStepKindTicket,
			Prompt:    "Submit an exported MTProto session_data string",
			ExpiresAt: d.Now().Add(10 * time.Minute),
		}
		return d.authMgr.StartInteractive(ch), nil
	}
	d.mu.RLock()
	phone := d.phoneNumber
	d.mu.RUnlock()
	if p := telegramcommon.ConfigString(req.Params, "phone_number"); p != "" {
		phone = p
	}
	if phone == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "phone_number is required to start telegram.mtproto authentication")
	}
	hash, err := d.transport.SendCode(ctx, phone)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	sessID := d.nextID("mt-auth")
	ch := domain.AuthChallenge{
		SessionID:   sessID,
		AccountID:   d.Config().AccountID,
		Method:      domain.AuthMethodCode,
		Kind:        domain.AuthStepKindSMSCode,
		Prompt:      fmt.Sprintf("Enter the Telegram verification code sent to %s", phone),
		ChallengeID: hash,
		ExpiresAt:   d.Now().Add(5 * time.Minute),
		Extras:      domain.Extras{"telegram.phone_number": phone},
	}
	d.mu.Lock()
	clear(d.authSessions)
	d.authSessions[sessID] = authSessionMeta{phone: phone, phoneCodeHash: hash, step: domain.AuthStepKindSMSCode}
	d.mu.Unlock()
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
	d.mu.RLock()
	meta, hasInteractiveSession := d.authSessions[sub.SessionID]
	d.mu.RUnlock()

	isTicket := false
	if sub.Kind == domain.AuthStepKindTicket {
		if sub.SessionID != "" {
			cur, err := d.authMgr.Get(ctx, sub.SessionID)
			if err != nil {
				return domain.AuthChallenge{}, err
			}
			if cur.Kind.IsTerminal() {
				return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("auth session %q is already terminal (%s)", cur.SessionID, cur.Kind))
			}
		}
		isTicket = true
	} else if !hasInteractiveSession && sub.Kind != domain.AuthStepKindPassword && sub.Kind != domain.AuthStepKindSMSCode {
		hasTicketData := strings.TrimSpace(sub.Secret) != "" || (sub.Fields != nil && strings.TrimSpace(sub.Fields["session_data"]) != "")
		if sub.SessionID == "" && hasTicketData {
			isTicket = true
		} else if sub.SessionID != "" && hasTicketData {
			if cur, err := d.authMgr.Get(ctx, sub.SessionID); err == nil && !cur.Kind.IsTerminal() && cur.Kind == domain.AuthStepKindTicket {
				isTicket = true
			}
		}
	}
	if isTicket {
		sessData := strings.TrimSpace(sub.Secret)
		if sessData == "" && sub.Fields != nil {
			sessData = strings.TrimSpace(sub.Fields["session_data"])
		}
		if sessData == "" {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "session_data ticket must not be empty")
		}
		d.mu.RLock()
		apiID, apiHash, prevSess := d.apiID, d.apiHash, d.sessionData
		d.mu.RUnlock()
		wasOnline := d.Status() == domain.AccountStatusOnline
		restorePrev := func() {
			if wasOnline && prevSess != "" {
				rCtx, rCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer rCancel()
				_ = d.transport.Connect(rCtx, apiID, apiHash, prevSess)
			}
		}
		if err := d.transport.Connect(ctx, apiID, apiHash, sessData); err != nil {
			restorePrev()
			return domain.AuthChallenge{}, err
		}
		authed, me, err := d.transport.IsAuthorized(ctx)
		if err != nil {
			restorePrev()
			return domain.AuthChallenge{}, err
		}
		if !authed {
			restorePrev()
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, "MTProto session_data is not authorized")
		}
		return d.completeAuth(ctx, sub.SessionID, domain.AuthMethodTicket, me, sessData, true), nil
	}
	if !hasInteractiveSession {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("auth session %q not found", sub.SessionID))
	}
	switch meta.step {
	case domain.AuthStepKindSMSCode:
		code := strings.TrimSpace(sub.Code)
		if code == "" {
			code = strings.TrimSpace(sub.Fields["code"])
		}
		if code == "" {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "verification code must not be empty")
		}
		res, err := d.transport.SignIn(ctx, meta.phone, meta.phoneCodeHash, code)
		if err != nil {
			return domain.AuthChallenge{}, err
		}
		if res.NeedPassword {
			prompt := "Enter your Telegram 2FA cloud password"
			if res.PasswordHint != "" {
				prompt += fmt.Sprintf(" (hint: %s)", res.PasswordHint)
			}
			ch := domain.AuthChallenge{
				SessionID:   sub.SessionID,
				AccountID:   d.Config().AccountID,
				Method:      domain.AuthMethodCode,
				Kind:        domain.AuthStepKindPassword,
				Prompt:      prompt,
				ChallengeID: meta.phoneCodeHash,
				ExpiresAt:   d.Now().Add(5 * time.Minute),
				Extras:      domain.Extras{"telegram.password_hint": res.PasswordHint},
			}
			d.mu.Lock()
			meta.step = domain.AuthStepKindPassword
			d.authSessions[sub.SessionID] = meta
			d.mu.Unlock()
			return d.authMgr.Advance(ch), nil
		}
		return d.completeAuth(ctx, sub.SessionID, domain.AuthMethodCode, res.User, res.SessionData, false), nil
	case domain.AuthStepKindPassword:
		password := sub.Secret
		if password == "" {
			password = sub.Code
		}
		if password == "" {
			password = sub.Fields["password"]
		}
		if password == "" {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "2FA password must not be empty")
		}
		user, sessionData, err := d.transport.CheckPassword(ctx, password)
		if err != nil {
			return domain.AuthChallenge{}, err
		}
		return d.completeAuth(ctx, sub.SessionID, domain.AuthMethodCode, user, sessionData, false), nil
	default:
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("auth session %q cannot accept submissions in state %q", sub.SessionID, meta.step))
	}
}

func (d *Driver) completeAuth(ctx context.Context, sessionID string, method domain.AuthMethod, user *MTProtoUser, sessionData string, preempt bool) domain.AuthChallenge {
	if sessionData == "" {
		if exported, err := d.transport.ExportSession(ctx); err == nil {
			sessionData = exported
		}
	}
	d.mu.Lock()
	d.me = user
	d.sessionData = sessionData
	if preempt {
		clear(d.authSessions)
	} else if sessionID != "" {
		if meta, exists := d.authSessions[sessionID]; exists {
			meta.step = domain.AuthStepKindCompleted
			d.authSessions[sessionID] = meta
		}
	}
	d.mu.Unlock()

	displayName := d.Config().DisplayName
	handle := ""
	msg := "online"
	if user != nil {
		displayName = user.displayName()
		if user.Username != "" {
			handle = "@" + user.Username
		}
		msg = fmt.Sprintf("online as %s", displayName)
	}
	d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, msg)
	if sessionData != "" && d.Host().PersistSessionConfig != nil {
		_ = d.Host().PersistSessionConfig(ctx, map[string]any{"session_data": sessionData}, nil)
	}
	acc := domain.Account{
		AccountID:   d.Config().AccountID,
		ProviderID:  ProviderType,
		Platform:    Platform,
		DisplayName: displayName,
		Handle:      handle,
		Status:      domain.AccountStatusOnline,
		SessionTier: domain.SessionTierAuthenticated,
		UpdatedAt:   d.Now(),
	}
	ch := domain.AuthChallenge{
		SessionID: sessionID,
		AccountID: d.Config().AccountID,
		Method:    method,
		Kind:      domain.AuthStepKindCompleted,
		Prompt:    "Telegram MTProto authentication completed",
		Account:   &acc,
	}
	if preempt {
		ch = d.authMgr.CompletePreempting(ch)
	} else {
		ch = d.authMgr.Advance(ch)
	}
	d.Emit(domain.EventEnvelope{EventID: d.nextID("mt-evt"), Topic: domain.EventTopicAccountStatus, Account: &acc})
	return ch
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
	if err := d.authMgr.Cancel(sessionID); err != nil {
		return err
	}
	d.mu.Lock()
	if sessionID == "" {
		clear(d.authSessions)
	} else {
		delete(d.authSessions, sessionID)
	}
	d.mu.Unlock()
	return nil
}

func (d *Driver) Logout(ctx context.Context) error {
	if err := d.RequireStarted(); err != nil {
		return err
	}
	d.authMgr.Reset()
	if err := d.transport.Logout(ctx); err != nil {
		return err
	}
	d.mu.Lock()
	d.me = nil
	d.sessionData = ""
	clear(d.authSessions)
	d.mu.Unlock()
	d.SetState(domain.AccountStatusLoggedOut, domain.SessionTierAuthRequired, "logged out")
	if d.Host().PersistSessionConfig != nil {
		_ = d.Host().PersistSessionConfig(ctx, nil, []string{"session_data"})
	}
	return nil
}

func (d *Driver) SessionState(_ context.Context) (provider.SessionState, error) {
	d.mu.RLock()
	sess := d.sessionData
	status := d.Status()
	d.mu.RUnlock()
	if status == domain.AccountStatusOnline && sess != "" {
		return provider.SessionState{
			Patch:     map[string]any{"session_data": sess},
			ClearKeys: []string{"session_data"},
		}, nil
	}
	return provider.SessionState{ClearKeys: []string{"session_data"}}, nil
}

// -----------------------------------------------------------------------------
// 2. EntityPort
// -----------------------------------------------------------------------------

func (d *Driver) GetEntity(ctx context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Entity{}, err
	}
	switch req.Subject.Kind {
	case domain.SubjectSelf:
		d.mu.RLock()
		me := d.me
		d.mu.RUnlock()
		if me == nil {
			authed, u, err := d.transport.IsAuthorized(ctx)
			if err != nil {
				return domain.Entity{}, err
			}
			if !authed || u == nil {
				return domain.Entity{}, domain.WrapError(domain.ErrAuthRequired, "telegram.mtproto self profile requires authentication")
			}
			d.mu.Lock()
			d.me = u
			d.mu.Unlock()
			me = u
		}
		handle := ""
		if me.Username != "" {
			handle = "@" + me.Username
		}
		return domain.Entity{
			Subject:   domain.SelfSubject(),
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Handle:    handle,
			Name:      me.displayName(),
			Bio:       me.Bio,
			UpdatedAt: d.Now(),
			Extras:    domain.Extras{"telegram.user_id": me.ID},
		}, nil
	case domain.SubjectUser:
		contacts, err := d.transport.GetContacts(ctx)
		if err != nil {
			return domain.Entity{}, err
		}
		for _, u := range contacts {
			if u.ID == req.Subject.ID {
				return d.userEntity(u), nil
			}
		}
		return domain.Entity{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("contact %q not found", req.Subject.ID))
	case domain.SubjectRoom, domain.SubjectChannel, domain.SubjectConversation:
		chat, err := d.transport.GetChat(ctx, req.Subject.ID)
		if err != nil {
			return domain.Entity{}, err
		}
		return domain.Entity{
			Subject:   req.Subject,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Name:      chat.Title,
			Room: &domain.RoomFacet{
				Topic:        chat.Title,
				Announcement: chat.About,
				OwnerID:      chat.OwnerID,
				MemberCount:  chat.MemberCount,
			},
		}, nil
	default:
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Subject.Kind))
	}
}

func (d *Driver) userEntity(u MTProtoUser) domain.Entity {
	handle := ""
	if u.Username != "" {
		handle = "@" + u.Username
	}
	return domain.Entity{
		Subject:   domain.UserSubject(u.ID),
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Handle:    handle,
		Name:      u.displayName(),
		Bio:       u.Bio,
		Relation:  &domain.RelationFacet{IsFriend: true},
		UpdatedAt: d.Now(),
	}
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	switch req.Kind {
	case domain.SubjectSelf:
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
	case domain.SubjectUser:
		contacts, err := d.transport.GetContacts(ctx)
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		out := make([]domain.Entity, 0, len(contacts))
		for _, u := range contacts {
			ent := d.userEntity(u)
			if q != "" && !strings.Contains(strings.ToLower(ent.Name), q) && !strings.Contains(strings.ToLower(ent.Handle), q) && !strings.Contains(strings.ToLower(ent.Subject.ID), q) {
				continue
			}
			out = append(out, ent)
		}
		if req.PageSize > 0 && int32(len(out)) > req.PageSize {
			out = out[:req.PageSize]
		}
		return provider.ListEntitiesResult{Entities: out}, nil
	case domain.SubjectConversation, domain.SubjectRoom, domain.SubjectChannel, domain.SubjectUnspecified:
		dialogs, err := d.transport.GetDialogs(ctx)
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		out := make([]domain.Entity, 0, len(dialogs))
		for _, dlg := range dialogs {
			kind := dlg.Kind
			if kind == domain.SubjectUnspecified {
				kind = domain.SubjectConversation
			}
			if req.Kind != domain.SubjectUnspecified && req.Kind != domain.SubjectConversation && kind != req.Kind {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(dlg.Title), q) && !strings.Contains(strings.ToLower(dlg.ChatID), q) {
				continue
			}
			out = append(out, domain.Entity{
				Subject:   domain.SubjectRef{Kind: kind, ID: dlg.ChatID},
				AccountID: d.Config().AccountID,
				Platform:  Platform,
				Name:      dlg.Title,
				Conversation: &domain.ConversationFacet{
					UnreadCount: dlg.UnreadCount,
				},
				Room: &domain.RoomFacet{
					Topic:       dlg.Title,
					MemberCount: dlg.MemberCount,
				},
			})
		}
		if req.PageSize > 0 && int32(len(out)) > req.PageSize {
			out = out[:req.PageSize]
		}
		return provider.ListEntitiesResult{Entities: out}, nil
	default:
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Kind))
	}
}

func (d *Driver) UpdateEntity(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind != domain.SubjectRoom && req.Subject.Kind != domain.SubjectChannel {
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "telegram.mtproto only updates room/channel entities")
	}
	var chat MTProtoChat
	var err error
	if req.Topic != nil {
		chat, err = d.transport.SetChatTitle(ctx, req.Subject.ID, *req.Topic)
		if err != nil {
			return domain.Entity{}, err
		}
	}
	if req.Announcement != nil {
		chat, err = d.transport.SetChatAbout(ctx, req.Subject.ID, *req.Announcement)
		if err != nil {
			return domain.Entity{}, err
		}
	}
	return domain.Entity{
		Subject:   req.Subject,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Name:      chat.Title,
		Room: &domain.RoomFacet{
			Topic:        chat.Title,
			Announcement: chat.About,
			MemberCount:  chat.MemberCount,
		},
	}, nil
}

func (d *Driver) SyncEntities(ctx context.Context, req provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	contacts, err := d.transport.GetContacts(ctx)
	if err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	dialogs, err := d.transport.GetDialogs(ctx)
	if err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	_ = req
	return provider.SyncEntitiesResult{
		Counts: map[domain.SubjectKind]int32{
			domain.SubjectUser:         int32(len(contacts)),
			domain.SubjectConversation: int32(len(dialogs)),
		},
		SyncedAt: d.Now(),
	}, nil
}

// -----------------------------------------------------------------------------
// 3. RoomPort
// -----------------------------------------------------------------------------

func (d *Driver) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	members, err := d.transport.GetChatMembers(ctx, req.Room.ID)
	if err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	out := make([]domain.RoomMember, len(members))
	for i, m := range members {
		out[i] = domain.RoomMember{MemberID: m.MemberID, RoomID: req.Room.ID, Name: m.Name, Role: m.Role, Muted: m.Muted}
	}
	if req.PageSize > 0 && int32(len(out)) > req.PageSize {
		out = out[:req.PageSize]
	}
	return provider.ListRoomMembersResult{Members: out}, nil
}

func (d *Driver) MutateRoomMembers(ctx context.Context, req provider.MutateRoomMembersRequest) (provider.MutateRoomMembersResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.MutateRoomMembersResult{}, err
	}
	switch req.Action {
	case domain.MemberMutationAdd:
		if err := d.transport.AddChatMembers(ctx, req.Room.ID, req.MemberIDs); err != nil {
			return provider.MutateRoomMembersResult{}, err
		}
		return provider.MutateRoomMembersResult{SucceededIDs: slices.Clone(req.MemberIDs)}, nil
	case domain.MemberMutationRemove:
		if err := d.transport.RemoveChatMembers(ctx, req.Room.ID, req.MemberIDs); err != nil {
			return provider.MutateRoomMembersResult{}, err
		}
		return provider.MutateRoomMembersResult{SucceededIDs: slices.Clone(req.MemberIDs)}, nil
	case domain.MemberMutationSetAdmin, domain.MemberMutationUnsetAdmin:
		isAdmin := req.Action == domain.MemberMutationSetAdmin
		var res provider.MutateRoomMembersResult
		var firstErr error
		for _, mid := range req.MemberIDs {
			if ctx != nil && ctx.Err() != nil {
				return res, providerkit.MapTransportError(ctx.Err())
			}
			if err := d.transport.PromoteChatMember(ctx, req.Room.ID, mid, isAdmin); err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return res, err
				}
				if firstErr == nil {
					firstErr = err
				}
				res.FailedIDs = append(res.FailedIDs, mid)
				continue
			}
			res.SucceededIDs = append(res.SucceededIDs, mid)
		}
		if len(res.SucceededIDs) == 0 && firstErr != nil {
			return res, firstErr
		}
		return res, nil
	default:
		return provider.MutateRoomMembersResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported room member mutation: "+string(req.Action))
	}
}

func (d *Driver) RestrictRoomMember(ctx context.Context, req provider.RestrictRoomMemberRequest) (provider.RestrictRoomMemberResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.RestrictRoomMemberResult{}, err
	}
	if err := d.transport.RestrictMember(ctx, req.Room.ID, req.MemberID, req.Restriction, req.Duration); err != nil {
		return provider.RestrictRoomMemberResult{}, err
	}
	res := provider.RestrictRoomMemberResult{Applied: true}
	if req.Duration > 0 {
		res.Until = d.Now().Add(req.Duration).UTC()
	}
	return res, nil
}

// -----------------------------------------------------------------------------
// 4. MessagingPort
// -----------------------------------------------------------------------------

func (d *Driver) toDomainMessage(m MTProtoMessage) domain.Message {
	kind := m.Kind
	if kind == domain.MessageKindUnspecified {
		if len(m.Media) > 0 {
			switch {
			case strings.HasPrefix(m.Media[0].MimeType, "video/"):
				kind = domain.MessageKindVideo
			case strings.HasPrefix(m.Media[0].MimeType, "image/"):
				kind = domain.MessageKindImage
			case strings.HasPrefix(m.Media[0].MimeType, "audio/"):
				kind = domain.MessageKindAudio
			default:
				kind = domain.MessageKindFile
			}
		} else {
			kind = domain.MessageKindText
		}
	}
	return domain.Message{
		Subject:          domain.MessageSubject(m.ChatID, m.MessageID),
		MessageID:        m.MessageID,
		AccountID:        d.Config().AccountID,
		Platform:         Platform,
		Target:           domain.ConversationSubject(m.ChatID),
		SenderID:         m.SenderID,
		SenderName:       m.SenderName,
		Kind:             kind,
		Text:             m.Text,
		Media:            slices.Clone(m.Media),
		ReplyToMessageID: m.ReplyToMessageID,
		IsOutgoing:       m.IsOutgoing,
		IsEdited:         m.IsEdited,
		Timestamp:        m.Timestamp,
	}
}

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	m, err := d.transport.SendMessage(ctx, MTProtoSendRequest{
		ChatID:           req.Target.ID,
		Kind:             req.Kind,
		Text:             req.Text,
		Media:            req.Media,
		ReplyToMessageID: req.ReplyToMessageID,
		Extras:           req.Extras,
	})
	if err != nil {
		return domain.Message{}, err
	}
	return d.toDomainMessage(m), nil
}

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	msgs, err := d.transport.GetHistory(ctx, req.Target.ID, req.PageSize, req.BeforeMessageID)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	out := make([]domain.Message, len(msgs))
	for i, m := range msgs {
		out[i] = d.toDomainMessage(m)
	}
	return provider.ListMessagesResult{Messages: out}, nil
}

func (d *Driver) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	m, err := d.transport.EditMessage(ctx, req.Message.ContainerID, req.Message.ID, req.Text)
	if err != nil {
		return domain.Message{}, err
	}
	return d.toDomainMessage(m), nil
}

func (d *Driver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	if len(req.Destinations) == 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "destinations must not be empty")
	}
	out := make([]domain.Message, 0, len(req.Destinations))
	for _, dst := range req.Destinations {
		m, err := d.transport.ForwardMessage(ctx, req.Message.ContainerID, req.Message.ID, dst.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, d.toDomainMessage(m))
	}
	return out, nil
}

func (d *Driver) SetConversationState(ctx context.Context, req provider.SetConversationStateRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	return d.transport.MarkRead(ctx, req.Target.ID, req.UpToMessageID)
}

// -----------------------------------------------------------------------------
// 5. ContentPort
// -----------------------------------------------------------------------------

func (d *Driver) GetContent(_ context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	d.mu.RLock()
	pub, ok := d.publications[req.Subject.ID]
	d.mu.RUnlock()
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("publication %q not found", req.Subject.ID))
	}
	return pub, nil
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	chatID := req.Destination.ID
	if chatID == "" {
		chatID, _ = req.Extras.GetString("telegram.chat_id")
	}
	if chatID == "" {
		chatID = d.defaultChannelID
	}
	if chatID == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "publishing requires Destination, extras[\"telegram.chat_id\"], or default_channel_id")
	}
	text := req.Body
	if req.Title != "" && text != "" {
		text = req.Title + "\n\n" + text
	} else if req.Title != "" {
		text = req.Title
	}
	msgKind := domain.MessageKindText
	if len(req.Media) > 0 {
		if strings.HasPrefix(req.Media[0].MimeType, "video/") {
			msgKind = domain.MessageKindVideo
		} else if strings.HasPrefix(req.Media[0].MimeType, "image/") {
			msgKind = domain.MessageKindImage
		}
	}
	sent, err := d.transport.SendMessage(ctx, MTProtoSendRequest{
		ChatID: chatID, Kind: msgKind, Text: text, Media: req.Media, Extras: req.Extras,
	})
	if err != nil {
		return domain.Publication{}, err
	}
	now := d.Now()
	pubID := fmt.Sprintf("%s:%s", chatID, sent.MessageID)
	container := domain.ChannelSubject(chatID)
	pub := domain.Publication{
		Subject:       domain.PublicationSubject(pubID, ""),
		PublicationID: pubID,
		DraftID:       req.DraftID,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Container:     &container,
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		RemoteID:      sent.MessageID,
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		Tags:          req.Tags,
		PublishedAt:   now,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        domain.Extras{"telegram.chat_id": chatID, "telegram.message_id": sent.MessageID},
	}
	d.mu.Lock()
	d.publications[pubID] = pub
	d.mu.Unlock()
	return pub, nil
}

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	chatID, postID, ok := strings.Cut(req.Target.ID, ":")
	if !ok {
		chatID = d.defaultChannelID
		postID = req.Target.ID
	}
	msgs, err := d.transport.GetComments(ctx, chatID, postID)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	comments := make([]domain.Comment, len(msgs))
	for i, m := range msgs {
		comments[i] = domain.Comment{
			Subject:    domain.CommentSubject(req.Target.ID, m.MessageID),
			CommentID:  m.MessageID,
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			Target:     req.Target,
			AuthorID:   m.SenderID,
			AuthorName: m.SenderName,
			Text:       m.Text,
			CreatedAt:  m.Timestamp,
		}
	}
	return provider.ListCommentsResult{Comments: comments}, nil
}

func (d *Driver) PostComment(ctx context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Comment{}, err
	}
	chatID, postID, ok := strings.Cut(req.Target.ID, ":")
	if !ok {
		chatID = d.defaultChannelID
		postID = req.Target.ID
	}
	m, err := d.transport.ReplyComment(ctx, chatID, postID, req.Text)
	if err != nil {
		return domain.Comment{}, err
	}
	return domain.Comment{
		Subject:         domain.CommentSubject(req.Target.ID, m.MessageID),
		CommentID:       m.MessageID,
		AccountID:       d.Config().AccountID,
		Platform:        Platform,
		Target:          req.Target,
		ParentCommentID: req.ParentCommentID,
		AuthorID:        m.SenderID,
		AuthorName:      m.SenderName,
		Text:            m.Text,
		CreatedAt:       m.Timestamp,
	}, nil
}

// -----------------------------------------------------------------------------
// 6. InteractionPort
// -----------------------------------------------------------------------------

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	if err := d.transport.SendReaction(ctx, req.Subject.ContainerID, req.Subject.ID, req.Reaction, req.Active); err != nil {
		return false, err
	}
	return req.Active, nil
}

func (d *Driver) SetPinned(ctx context.Context, req provider.SetPinnedRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	if req.Subject.Kind != domain.SubjectMessage {
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "telegram.mtproto only supports pinning messages")
	}
	if err := d.transport.PinMessage(ctx, req.Subject.ContainerID, req.Subject.ID, req.Pinned); err != nil {
		return false, err
	}
	return req.Pinned, nil
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	switch req.Subject.Kind {
	case domain.SubjectMessage:
		return d.transport.DeleteMessage(ctx, req.Subject.ContainerID, req.Subject.ID)
	case domain.SubjectPublication:
		chatID, msgID := req.Subject.ContainerID, req.Subject.ID
		if c, m, ok := strings.Cut(req.Subject.ID, ":"); ok && c != "" && m != "" {
			chatID, msgID = c, m
		}
		if err := d.transport.DeleteMessage(ctx, chatID, msgID); err != nil {
			return err
		}
		d.mu.Lock()
		if pub, ok := d.publications[req.Subject.ID]; ok {
			pub.Status = domain.PublishStatusDeleted
			pub.UpdatedAt = d.Now()
			d.publications[req.Subject.ID] = pub
		}
		d.mu.Unlock()
		return nil
	case domain.SubjectComment:
		chatID, _, ok := strings.Cut(req.Subject.ContainerID, ":")
		if !ok {
			chatID = d.defaultChannelID
		}
		return d.transport.DeleteComment(ctx, chatID, req.Subject.ID)
	default:
		return domain.WrapError(domain.ErrUnsupportedCapability, "unsupported delete kind: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 7. MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	var (
		data     []byte
		filename string
		mimeType string
		err      error
	)
	if req.Reader != nil {
		data, err = providerkit.ReadBounded(req.Reader, maxBridgeResponseBytes)
		filename = req.Meta.Filename
		mimeType = req.Meta.MimeType
	} else {
		switch req.Ref.State() {
		case domain.MediaRefStateInline:
			data = req.Ref.InlineBytes
			filename = req.Ref.Filename
			mimeType = req.Ref.MimeType
		case domain.MediaRefStateBlob:
			if d.Host().OpenMedia == nil {
				return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "host OpenMedia is unavailable to resolve blob_sha256")
			}
			rc, meta, oErr := d.Host().OpenMedia(ctx, req.Ref)
			if oErr != nil {
				return domain.MediaRef{}, oErr
			}
			defer func() { _ = rc.Close() }()
			data, err = providerkit.ReadBounded(rc, maxBridgeResponseBytes)
			filename = meta.Filename
			mimeType = meta.MimeType
		default:
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "UploadMedia requires reader, inline_bytes, or blob_sha256")
		}
	}
	if err != nil {
		return domain.MediaRef{}, err
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	uploaded, err := d.transport.UploadMedia(ctx, filename, mimeType, data)
	if err != nil {
		return domain.MediaRef{}, err
	}
	return domain.MediaRef{
		ProviderMediaID: uploaded.MediaID,
		MimeType:        mimeType,
		SizeBytes:       int64(len(data)),
		Filename:        filename,
		Extras:          req.Extras.Merge(domain.Extras{"telegram.media_id": uploaded.MediaID}),
	}, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireOnline(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	mediaID := ref.ProviderMediaID
	if mediaID == "" {
		mediaID, _ = ref.Extras.GetString("telegram.media_id")
	}
	if mediaID != "" {
		meta, data, err := d.transport.DownloadMedia(ctx, mediaID)
		if err != nil {
			return nil, domain.BlobMeta{}, err
		}
		digest := meta.SHA256
		if digest == "" {
			sum := sha256.Sum256(data)
			digest = hex.EncodeToString(sum[:])
		}
		return io.NopCloser(bytes.NewReader(data)), domain.BlobMeta{
			BlobSHA256: digest,
			MimeType:   meta.MimeType,
			SizeBytes:  int64(len(data)),
			Filename:   meta.Filename,
			CreatedAt:  d.Now(),
		}, nil
	}
	if ref.State() == domain.MediaRefStateBlob && d.Host().OpenMedia != nil {
		return d.Host().OpenMedia(ctx, ref)
	}
	if ref.State() == domain.MediaRefStateInline {
		sum := sha256.Sum256(ref.InlineBytes)
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			MimeType:   ref.MimeType,
			SizeBytes:  int64(len(ref.InlineBytes)),
			Filename:   ref.Filename,
			CreatedAt:  d.Now(),
		}, nil
	}
	return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "DownloadMedia requires ProviderMediaID/telegram.media_id, blob_sha256, or inline_bytes")
}

func (d *Driver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref, nil
}

// -----------------------------------------------------------------------------
// 8. InsightPort
// -----------------------------------------------------------------------------

func (d *Driver) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	var (
		counters map[string]float64
		err      error
	)
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		counters, err = d.transport.GetAccountMetrics(ctx)
	case domain.SubjectPublication:
		counters, err = d.transport.GetContentMetrics(ctx, req.Subject.ID)
	default:
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported metrics subject: "+string(req.Subject.Kind))
	}
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	return domain.MetricSnapshot{
		Subject:    req.Subject,
		AccountID:  d.Config().AccountID,
		Platform:   Platform,
		CapturedAt: d.Now(),
		Counters:   counters,
	}, nil
}
