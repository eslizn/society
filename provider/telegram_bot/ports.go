package telegrambot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/provider/internal/telegramcommon"
)

// -----------------------------------------------------------------------------
// 1. EntityPort
// -----------------------------------------------------------------------------

func (d *Driver) GetEntity(ctx context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Entity{}, err
	}
	trimmedID := strings.TrimSpace(req.Subject.ID)
	if req.Subject.Kind == domain.SubjectSelf ||
		(req.Subject.Kind == domain.SubjectUnspecified && (trimmedID == "" || strings.EqualFold(trimmedID, "self"))) {
		me, err := d.ensureBotUser(ctx)
		if err != nil {
			return domain.Entity{}, err
		}
		id := strconv.FormatInt(me.ID, 10)
		handle := ""
		if me.Username != "" {
			handle = "@" + me.Username
		}
		fid, _ := d.resolveAvatarFileID(ctx, id, true)
		extras := domain.Extras{
			"telegram.user_id": id,
			"telegram.is_bot":  me.IsBot,
		}
		if fid != "" {
			extras["telegram.avatar_file_id"] = fid
		}
		return domain.Entity{
			Subject:   domain.SelfSubject(),
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Handle:    handle,
			Name:      me.displayName(),
			AvatarURL: telegramAvatarURL(id, fid),
			UpdatedAt: d.Now(),
			Extras:    extras,
		}, nil
	}
	if req.Subject.ID == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "subject id must not be empty")
	}
	var chat tgChat
	if err := d.callJSON(ctx, "getChat", map[string]any{"chat_id": req.Subject.ID}, &chat); err != nil {
		return domain.Entity{}, err
	}
	d.trackChatAndUser(chat, nil)

	id := req.Subject.ID
	if chat.ID != 0 {
		id = strconv.FormatInt(chat.ID, 10)
	}
	handle := ""
	if chat.Username != "" {
		handle = "@" + chat.Username
	}
	var fid string
	if chat.Photo != nil {
		fid = chatPhotoFileID(chat.Photo)
		d.avatarCacheSet(id, fid)
	} else if chat.Type == "private" || req.Subject.Kind == domain.SubjectUser {
		fid, _ = d.resolveAvatarFileID(ctx, id, true)
	}
	avatarURL := telegramAvatarURL(id, fid)
	var extras domain.Extras
	if fid != "" {
		extras = domain.Extras{"telegram.avatar_file_id": fid}
	}
	ent := domain.Entity{
		Subject:   domain.SubjectRef{Kind: req.Subject.Kind, ID: id},
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Handle:    handle,
		Name:      chat.displayName(),
		AvatarURL: avatarURL,
		Bio:       chat.Bio,
		UpdatedAt: d.Now(),
		Extras:    extras,
	}
	if req.Subject.Kind == domain.SubjectRoom || req.Subject.Kind == domain.SubjectChannel || chat.Type == "group" || chat.Type == "supergroup" || chat.Type == "channel" {
		var count int32
		_ = d.callJSON(ctx, "getChatMemberCount", map[string]any{"chat_id": req.Subject.ID}, &count)
		ent.Room = &domain.RoomFacet{
			Topic:        chat.displayName(),
			Announcement: chat.Description,
			MemberCount:  count,
		}
	}
	d.mu.Lock()
	d.entities[ent.Subject.Key()] = ent
	d.mu.Unlock()
	return ent, nil
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	if req.Kind == domain.SubjectSelf {
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	d.mu.RLock()
	out := make([]domain.Entity, 0, len(d.entities))
	for _, ent := range d.entities {
		if req.Kind != domain.SubjectUnspecified && ent.Subject.Kind != req.Kind {
			continue
		}
		if q != "" &&
			!strings.Contains(strings.ToLower(ent.Name), q) &&
			!strings.Contains(strings.ToLower(ent.Handle), q) &&
			!strings.Contains(strings.ToLower(ent.Subject.ID), q) {
			continue
		}
		out = append(out, ent)
	}
	d.mu.RUnlock()

	slices.SortFunc(out, func(a, b domain.Entity) int {
		return strings.Compare(a.Subject.Key(), b.Subject.Key())
	})
	if req.PageSize > 0 && int32(len(out)) > req.PageSize {
		out = out[:req.PageSize]
	}
	return provider.ListEntitiesResult{Entities: out}, nil
}

func (d *Driver) UpdateEntity(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind != domain.SubjectRoom && req.Subject.Kind != domain.SubjectChannel {
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "telegram.bot only supports updating room/channel entities")
	}
	if req.Topic == nil && req.Announcement == nil {
		return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "topic or announcement is required")
	}
	room := &domain.RoomFacet{}
	if req.Topic != nil {
		var ok bool
		if err := d.callJSON(ctx, "setChatTitle", map[string]any{"chat_id": req.Subject.ID, "title": *req.Topic}, &ok); err != nil {
			return domain.Entity{}, err
		}
		room.Topic = *req.Topic
	}
	if req.Announcement != nil {
		var ok bool
		if err := d.callJSON(ctx, "setChatDescription", map[string]any{"chat_id": req.Subject.ID, "description": *req.Announcement}, &ok); err != nil {
			return domain.Entity{}, err
		}
		room.Announcement = *req.Announcement
	}
	return domain.Entity{
		Subject:   req.Subject,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Name:      room.Topic,
		Room:      room,
		UpdatedAt: d.Now(),
	}, nil
}

// -----------------------------------------------------------------------------
// 2. RoomPort
// -----------------------------------------------------------------------------

func (d *Driver) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	if req.Room.ID == "" {
		return provider.ListRoomMembersResult{}, domain.WrapError(domain.ErrInvalidArgument, "room id must not be empty")
	}
	var admins []tgChatMember
	if err := d.callJSON(ctx, "getChatAdministrators", map[string]any{"chat_id": req.Room.ID}, &admins); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	members := make([]domain.RoomMember, 0, len(admins))
	for _, a := range admins {
		members = append(members, domain.RoomMember{
			MemberID:  strconv.FormatInt(a.User.ID, 10),
			RoomID:    req.Room.ID,
			Name:      a.User.displayName(),
			RoomAlias: a.CustomTitle,
			Role:      a.Status,
		})
	}
	if req.PageSize > 0 && int32(len(members)) > req.PageSize {
		members = members[:req.PageSize]
	}
	return provider.ListRoomMembersResult{Members: members}, nil
}

func (d *Driver) MutateRoomMembers(ctx context.Context, req provider.MutateRoomMembersRequest) (provider.MutateRoomMembersResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.MutateRoomMembersResult{}, err
	}
	switch req.Action {
	case domain.MemberMutationRemove, domain.MemberMutationSetAdmin, domain.MemberMutationUnsetAdmin:
	default:
		return provider.MutateRoomMembersResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "telegram.bot does not support room member mutation: "+string(req.Action))
	}
	if req.Room.ID == "" || len(req.MemberIDs) == 0 {
		return provider.MutateRoomMembersResult{}, domain.WrapError(domain.ErrInvalidArgument, "room id and member_ids must not be empty")
	}
	var res provider.MutateRoomMembersResult
	var firstErr error
	for _, mid := range req.MemberIDs {
		if ctx != nil && ctx.Err() != nil {
			return res, providerkit.MapTransportError(ctx.Err())
		}
		uid, err := strconv.ParseInt(mid, 10, 64)
		if err != nil {
			pErr := domain.WrapError(domain.ErrInvalidArgument, "invalid telegram user id: "+mid)
			if firstErr == nil {
				firstErr = pErr
			}
			res.FailedIDs = append(res.FailedIDs, mid)
			continue
		}
		var ok bool
		switch req.Action {
		case domain.MemberMutationRemove:
			if err := d.callJSON(ctx, "banChatMember", map[string]any{"chat_id": req.Room.ID, "user_id": uid}, &ok); err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return res, err
				}
				if firstErr == nil {
					firstErr = err
				}
				res.FailedIDs = append(res.FailedIDs, mid)
				continue
			}
			if err := d.callJSON(ctx, "unbanChatMember", map[string]any{"chat_id": req.Room.ID, "user_id": uid, "only_if_banned": true}, &ok); err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return res, err
				}
				lowMsg := strings.ToLower(err.Error())
				if errors.Is(err, domain.ErrInvalidArgument) && (strings.Contains(lowMsg, "supergroup") || strings.Contains(lowMsg, "channel")) {
					// Basic groups have no persistent ban list; banChatMember already removed the user.
				} else {
					if firstErr == nil {
						firstErr = err
					}
					res.FailedIDs = append(res.FailedIDs, mid)
					continue
				}
			}
		case domain.MemberMutationSetAdmin:
			if err := d.callJSON(ctx, "promoteChatMember", map[string]any{
				"chat_id":                req.Room.ID,
				"user_id":                uid,
				"can_manage_chat":        true,
				"can_delete_messages":    true,
				"can_manage_video_chats": true,
				"can_restrict_members":   true,
				"can_promote_members":    false,
				"can_change_info":        true,
				"can_invite_users":       true,
				"can_pin_messages":       true,
			}, &ok); err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return res, err
				}
				if firstErr == nil {
					firstErr = err
				}
				res.FailedIDs = append(res.FailedIDs, mid)
				continue
			}
		case domain.MemberMutationUnsetAdmin:
			if err := d.callJSON(ctx, "promoteChatMember", map[string]any{
				"chat_id":                req.Room.ID,
				"user_id":                uid,
				"is_anonymous":           false,
				"can_manage_chat":        false,
				"can_delete_messages":    false,
				"can_manage_video_chats": false,
				"can_restrict_members":   false,
				"can_promote_members":    false,
				"can_change_info":        false,
				"can_invite_users":       false,
				"can_post_stories":       false,
				"can_edit_stories":       false,
				"can_delete_stories":     false,
				"can_post_messages":      false,
				"can_edit_messages":      false,
				"can_pin_messages":       false,
				"can_manage_topics":      false,
			}, &ok); err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return res, err
				}
				if firstErr == nil {
					firstErr = err
				}
				res.FailedIDs = append(res.FailedIDs, mid)
				continue
			}
		}
		res.SucceededIDs = append(res.SucceededIDs, mid)
	}
	if len(res.SucceededIDs) == 0 && firstErr != nil {
		return res, firstErr
	}
	return res, nil
}

func (d *Driver) RestrictRoomMember(ctx context.Context, req provider.RestrictRoomMemberRequest) (provider.RestrictRoomMemberResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.RestrictRoomMemberResult{}, err
	}
	if req.Room.ID == "" || req.MemberID == "" {
		return provider.RestrictRoomMemberResult{}, domain.WrapError(domain.ErrInvalidArgument, "room id and member_id must not be empty")
	}
	uid, err := strconv.ParseInt(req.MemberID, 10, 64)
	if err != nil {
		return provider.RestrictRoomMemberResult{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid telegram member_id %q", req.MemberID))
	}
	var expiresAtUnix int64
	res := provider.RestrictRoomMemberResult{Applied: true}
	if req.Duration > 0 {
		exp := d.Now().Add(req.Duration).UTC()
		res.Until = exp
		expiresAtUnix = exp.Unix()
	}
	var ok bool
	switch req.Restriction {
	case domain.MemberRestrictionKindBan:
		payload := map[string]any{"chat_id": req.Room.ID, "user_id": uid}
		if expiresAtUnix > 0 {
			payload["until_date"] = expiresAtUnix
		}
		if err := d.callJSON(ctx, "banChatMember", payload, &ok); err != nil {
			return provider.RestrictRoomMemberResult{}, err
		}
	case domain.MemberRestrictionKindUnban:
		if err := d.callJSON(ctx, "unbanChatMember", map[string]any{"chat_id": req.Room.ID, "user_id": uid, "only_if_banned": true}, &ok); err != nil {
			return provider.RestrictRoomMemberResult{}, err
		}
	case domain.MemberRestrictionKindKick:
		if err := d.callJSON(ctx, "banChatMember", map[string]any{"chat_id": req.Room.ID, "user_id": uid}, &ok); err != nil {
			return provider.RestrictRoomMemberResult{}, err
		}
		if err := d.callJSON(ctx, "unbanChatMember", map[string]any{"chat_id": req.Room.ID, "user_id": uid, "only_if_banned": true}, &ok); err != nil {
			return provider.RestrictRoomMemberResult{}, err
		}
	case domain.MemberRestrictionKindMute:
		payload := map[string]any{"chat_id": req.Room.ID, "user_id": uid, "permissions": map[string]bool{"can_send_messages": false}}
		if expiresAtUnix > 0 {
			payload["until_date"] = expiresAtUnix
		}
		if err := d.callJSON(ctx, "restrictChatMember", payload, &ok); err != nil {
			return provider.RestrictRoomMemberResult{}, err
		}
	case domain.MemberRestrictionKindUnmute:
		payload := map[string]any{
			"chat_id": req.Room.ID,
			"user_id": uid,
			"permissions": map[string]bool{
				"can_send_messages":       true,
				"can_send_audios":         true,
				"can_send_documents":      true,
				"can_send_photos":         true,
				"can_send_videos":         true,
				"can_send_other_messages": true,
			},
		}
		if err := d.callJSON(ctx, "restrictChatMember", payload, &ok); err != nil {
			return provider.RestrictRoomMemberResult{}, err
		}
	default:
		return provider.RestrictRoomMemberResult{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported restriction %q", req.Restriction))
	}
	return res, nil
}

// -----------------------------------------------------------------------------
// 3. MessagingPort
// -----------------------------------------------------------------------------

func telegramMediaMethodAndField(kind domain.MessageKind, mimeType string) (string, string) {
	switch kind {
	case domain.MessageKindImage:
		return "sendPhoto", "photo"
	case domain.MessageKindVideo:
		return "sendVideo", "video"
	case domain.MessageKindAudio:
		return "sendAudio", "audio"
	case domain.MessageKindFile:
		return "sendDocument", "document"
	default:
		switch {
		case strings.HasPrefix(mimeType, "image/"):
			return "sendPhoto", "photo"
		case strings.HasPrefix(mimeType, "video/"):
			return "sendVideo", "video"
		case strings.HasPrefix(mimeType, "audio/"):
			return "sendAudio", "audio"
		default:
			return "sendDocument", "document"
		}
	}
}

func resolveTelegramMediaValue(m domain.MediaRef) string {
	if m.ProviderMediaID != "" {
		return m.ProviderMediaID
	}
	if fid, ok := m.Extras.GetString("telegram.file_id"); ok && fid != "" {
		return fid
	}
	if m.RemoteURL != "" {
		return m.RemoteURL
	}
	return ""
}

func (d *Driver) readMediaStream(ctx context.Context, m domain.MediaRef) ([]byte, string, string, error) {
	filename := m.Filename
	mimeType := m.MimeType
	switch m.State() {
	case domain.MediaRefStateInline:
		return m.InlineBytes, filename, mimeType, nil
	case domain.MediaRefStateBlob:
		if d.Host().OpenMedia == nil {
			return nil, "", "", domain.WrapError(domain.ErrInvalidArgument, "host OpenMedia is unavailable to resolve blob_sha256")
		}
		rc, meta, err := d.Host().OpenMedia(ctx, m)
		if err != nil {
			return nil, "", "", err
		}
		defer func() { _ = rc.Close() }()
		raw, err := providerkit.ReadBounded(rc, maxBotMediaBytes)
		if err != nil {
			return nil, "", "", err
		}
		if filename == "" {
			filename = meta.Filename
		}
		if mimeType == "" {
			mimeType = meta.MimeType
		}
		return raw, filename, mimeType, nil
	default:
		return nil, "", "", domain.WrapError(domain.ErrInvalidArgument, "unsupported media ref state for multipart upload")
	}
}

func (d *Driver) sendChatPayload(ctx context.Context, targetID string, kind domain.MessageKind, text string, media []domain.MediaRef, replyToID string, extras domain.Extras) (domain.Message, error) {
	payload := map[string]any{"chat_id": targetID}
	var replyNum int64
	if replyToID != "" {
		var err error
		replyNum, err = telegramcommon.ParseMessageID(replyToID)
		if err != nil {
			return domain.Message{}, err
		}
		payload["reply_to_message_id"] = replyNum
	}
	parseMode, _ := extras.GetString("telegram.parse_mode")
	if parseMode != "" {
		payload["parse_mode"] = parseMode
	}
	replyMarkup, hasMarkup := extras.Get("telegram.reply_markup")
	if hasMarkup && replyMarkup != nil {
		payload["reply_markup"] = replyMarkup
	}
	disableNotif, _ := extras.GetBool("telegram.disable_notification")
	if disableNotif {
		payload["disable_notification"] = true
	}

	var sent tgMessage
	usedMultipart := false
	method := "sendMessage"
	if len(media) > 0 {
		m := media[0]
		if refStr := resolveTelegramMediaValue(m); refStr != "" {
			var field string
			method, field = telegramMediaMethodAndField(kind, m.MimeType)
			payload[field] = refStr
			if text != "" {
				payload["caption"] = text
			}
		} else if m.State() == domain.MediaRefStateInline || m.State() == domain.MediaRefStateBlob {
			rawData, filename, mimeType, err := d.readMediaStream(ctx, m)
			if err != nil {
				return domain.Message{}, err
			}
			if int64(len(rawData)) > maxBotMediaBytes {
				return domain.Message{}, domain.WrapError(domain.ErrPayloadTooLarge, "telegram media exceeds 50 MiB Bot API limit")
			}
			var fileField string
			method, fileField = telegramMediaMethodAndField(kind, mimeType)
			fields := map[string]string{"chat_id": targetID}
			if text != "" {
				fields["caption"] = text
			}
			if replyToID != "" {
				fields["reply_to_message_id"] = strconv.FormatInt(replyNum, 10)
			}
			if parseMode != "" {
				fields["parse_mode"] = parseMode
			}
			if hasMarkup && replyMarkup != nil {
				if rmBytes, err := json.Marshal(replyMarkup); err == nil {
					fields["reply_markup"] = string(rmBytes)
				}
			}
			if disableNotif {
				fields["disable_notification"] = "true"
			}
			if err := d.callMultipart(ctx, method, fields, fileField, filename, rawData, &sent); err != nil {
				return domain.Message{}, err
			}
			usedMultipart = true
		}
	}
	if !usedMultipart {
		if method == "sendMessage" {
			if text == "" {
				return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "message text must not be empty")
			}
			payload["text"] = text
		}
		if err := d.callJSON(ctx, method, payload, &sent); err != nil {
			return domain.Message{}, err
		}
	}
	msg := d.normalizeMessage(sent, true, false)
	if msg.Target.ID == "" || msg.Target.ID == "0" {
		msg.Target = domain.ConversationSubject(targetID)
		msg.Subject = domain.MessageSubject(targetID, msg.MessageID)
	}
	if replyToID != "" && msg.ReplyToMessageID == "" {
		msg.ReplyToMessageID = replyToID
	}
	return msg, nil
}

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	if req.Target.ID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target id must not be empty")
	}
	return d.sendChatPayload(ctx, req.Target.ID, req.Kind, req.Text, req.Media, req.ReplyToMessageID, req.Extras)
}

func (d *Driver) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	if req.Message.ContainerID == "" || req.Text == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "message container_id and text must not be empty")
	}
	msgID, err := telegramcommon.ParseMessageID(req.Message.ID)
	if err != nil {
		return domain.Message{}, err
	}
	payload := map[string]any{
		"chat_id":    req.Message.ContainerID,
		"message_id": msgID,
		"text":       req.Text,
	}
	if pm, ok := req.Extras.GetString("telegram.parse_mode"); ok && pm != "" {
		payload["parse_mode"] = pm
	}
	if rm, ok := req.Extras.Get("telegram.reply_markup"); ok && rm != nil {
		payload["reply_markup"] = rm
	}
	var edited tgMessage
	if err := d.callJSON(ctx, "editMessageText", payload, &edited); err != nil {
		return domain.Message{}, err
	}
	msg := d.normalizeMessage(edited, true, true)
	if msg.Target.ID == "" || msg.Target.ID == "0" {
		msg.Target = domain.ConversationSubject(req.Message.ContainerID)
	}
	if msg.MessageID == "" || msg.MessageID == "0" {
		msg.MessageID = req.Message.ID
	}
	msg.Subject = domain.MessageSubject(msg.Target.ID, msg.MessageID)
	msg.IsEdited = true
	return msg, nil
}

func (d *Driver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	if req.Message.ContainerID == "" || len(req.Destinations) == 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "source container_id and destinations must not be empty")
	}
	msgID, err := telegramcommon.ParseMessageID(req.Message.ID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Message, 0, len(req.Destinations))
	for _, dst := range req.Destinations {
		var fwd tgMessage
		if err := d.callJSON(ctx, "forwardMessage", map[string]any{
			"chat_id":      dst.ID,
			"from_chat_id": req.Message.ContainerID,
			"message_id":   msgID,
		}, &fwd); err != nil {
			return nil, err
		}
		msg := d.normalizeMessage(fwd, true, false)
		if msg.Target.ID == "" || msg.Target.ID == "0" {
			msg.Target = dst
			msg.Subject = domain.MessageSubject(dst.ID, msg.MessageID)
		}
		out = append(out, msg)
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 4. ContentPort (Channel Broadcasts)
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
	switch req.Kind {
	case domain.ContentKindVideo, domain.ContentKindShortVideo:
		if len(req.Media) > 0 {
			msgKind = domain.MessageKindVideo
		}
	case domain.ContentKindImageGallery:
		if len(req.Media) > 0 {
			msgKind = domain.MessageKindImage
		}
	default:
		if len(req.Media) > 0 {
			if strings.HasPrefix(req.Media[0].MimeType, "video/") {
				msgKind = domain.MessageKindVideo
			} else if strings.HasPrefix(req.Media[0].MimeType, "image/") {
				msgKind = domain.MessageKindImage
			}
		}
	}

	msg, err := d.sendChatPayload(ctx, chatID, msgKind, text, req.Media, "", req.Extras)
	if err != nil {
		return domain.Publication{}, err
	}
	now := d.Now()
	pubID := fmt.Sprintf("%s:%s", chatID, msg.MessageID)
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
		RemoteID:      msg.MessageID,
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		Tags:          req.Tags,
		PublishedAt:   now,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        domain.Extras{"telegram.chat_id": chatID, "telegram.message_id": msg.MessageID},
	}
	d.mu.Lock()
	d.publications[pubID] = pub
	d.mu.Unlock()
	return pub, nil
}

// -----------------------------------------------------------------------------
// 5. InteractionPort
// -----------------------------------------------------------------------------

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	chatID := req.Subject.ContainerID
	msgIDStr := req.Subject.ID
	if chatID == "" && strings.Contains(msgIDStr, ":") {
		if c, m, ok := strings.Cut(msgIDStr, ":"); ok && c != "" && m != "" {
			chatID, msgIDStr = c, m
		}
	}
	if chatID == "" || msgIDStr == "" {
		return false, domain.WrapError(domain.ErrInvalidArgument, "message container_id and id must not be empty")
	}
	msgID, err := telegramcommon.ParseMessageID(msgIDStr)
	if err != nil {
		return false, err
	}
	reactions := []tgReactionType{}
	if req.Active && req.Reaction != "" {
		reactions = append(reactions, tgReactionType{Type: "emoji", Emoji: req.Reaction})
	}
	var ok bool
	if err := d.callJSON(ctx, "setMessageReaction", map[string]any{
		"chat_id":    chatID,
		"message_id": msgID,
		"reaction":   reactions,
	}, &ok); err != nil {
		return false, err
	}
	return req.Active, nil
}

func (d *Driver) SetPinned(ctx context.Context, req provider.SetPinnedRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	if req.Subject.Kind != domain.SubjectMessage {
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "telegram.bot only supports pinning messages")
	}
	if req.Subject.ContainerID == "" {
		return false, domain.WrapError(domain.ErrInvalidArgument, "message container_id must not be empty")
	}
	msgID, err := telegramcommon.ParseMessageID(req.Subject.ID)
	if err != nil {
		return false, err
	}
	method := "pinChatMessage"
	if !req.Pinned {
		method = "unpinChatMessage"
	}
	var ok bool
	if err := d.callJSON(ctx, method, map[string]any{"chat_id": req.Subject.ContainerID, "message_id": msgID}, &ok); err != nil {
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
		if req.Subject.ContainerID == "" {
			return domain.WrapError(domain.ErrInvalidArgument, "message container_id must not be empty")
		}
		msgID, err := telegramcommon.ParseMessageID(req.Subject.ID)
		if err != nil {
			return err
		}
		var ok bool
		return d.callJSON(ctx, "deleteMessage", map[string]any{"chat_id": req.Subject.ContainerID, "message_id": msgID}, &ok)
	case domain.SubjectPublication:
		chatID, msgIDStr := req.Subject.ContainerID, req.Subject.ID
		d.mu.RLock()
		if pub, ok := d.publications[req.Subject.ID]; ok {
			if chatID == "" {
				chatID, _ = pub.Extras.GetString("telegram.chat_id")
			}
			msgIDStr = pub.RemoteID
		}
		d.mu.RUnlock()
		if chatID == "" || strings.Contains(msgIDStr, ":") {
			if c, m, ok := strings.Cut(req.Subject.ID, ":"); ok && c != "" && m != "" {
				chatID, msgIDStr = c, m
			}
		}
		if chatID == "" || msgIDStr == "" {
			return domain.WrapError(domain.ErrInvalidArgument, "delete publication requires <chat_id>:<message_id>")
		}
		msgID, err := telegramcommon.ParseMessageID(msgIDStr)
		if err != nil {
			return err
		}
		var ok bool
		if err := d.callJSON(ctx, "deleteMessage", map[string]any{"chat_id": chatID, "message_id": msgID}, &ok); err != nil {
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
	default:
		return domain.WrapError(domain.ErrUnsupportedCapability, "unsupported delete kind: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 6. MediaPort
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
		data, err = providerkit.ReadBounded(req.Reader, maxBotMediaBytes)
		filename = req.Meta.Filename
		mimeType = req.Meta.MimeType
		if filename == "" {
			filename = req.Ref.Filename
		}
		if mimeType == "" {
			mimeType = req.Ref.MimeType
		}
	} else {
		if err := req.Ref.Validate(); err != nil {
			return domain.MediaRef{}, err
		}
		data, filename, mimeType, err = d.readMediaStream(ctx, req.Ref)
	}
	if err != nil {
		return domain.MediaRef{}, err
	}
	chatID, _ := req.Extras.GetString("telegram.chat_id")
	if chatID == "" {
		chatID = d.defaultChannelID
	}
	if chatID == "" {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "UploadMedia requires extras[\"telegram.chat_id\"] or default_channel_id")
	}
	method, fileField := telegramMediaMethodAndField(domain.MessageKindUnspecified, mimeType)
	var sent tgMessage
	if err := d.callMultipart(ctx, method, map[string]string{"chat_id": chatID}, fileField, filename, data, &sent); err != nil {
		return domain.MediaRef{}, err
	}
	var fileID string
	switch {
	case len(sent.Photo) > 0:
		fileID = sent.Photo[len(sent.Photo)-1].FileID
	case sent.Video != nil:
		fileID = sent.Video.FileID
	case sent.Document != nil:
		fileID = sent.Document.FileID
	case sent.Audio != nil:
		fileID = sent.Audio.FileID
	}
	return domain.MediaRef{
		ProviderMediaID: fileID,
		MimeType:        mimeType,
		Filename:        filename,
		SizeBytes:       int64(len(data)),
		Extras:          req.Ref.Extras.Merge(domain.Extras{"telegram.file_id": fileID}),
	}, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireOnline(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	meta := domain.BlobMeta{AccountID: d.Config().AccountID, MimeType: ref.MimeType, Filename: ref.Filename}
	downloadURL := ref.RemoteURL
	fileID := ref.ProviderMediaID
	if fileID == "" {
		fileID, _ = ref.Extras.GetString("telegram.file_id")
	}
	var isAvatar bool
	var avatarTarget string
	if strings.HasPrefix(fileID, "tg_avatar_") {
		isAvatar = true
		avatarTarget = strings.TrimPrefix(fileID, "tg_avatar_")
		resolvedFID, err := d.resolveAvatarFileID(ctx, avatarTarget, true)
		if err != nil {
			return nil, domain.BlobMeta{}, err
		}
		if resolvedFID == "" {
			return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, "telegram avatar not available for "+avatarTarget)
		}
		fileID = resolvedFID
	}
	if fileID != "" {
		var f tgFile
		err := d.callJSON(ctx, "getFile", map[string]any{"file_id": fileID}, &f)
		if err != nil && isAvatar && (errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrInvalidArgument)) {
			refreshedFID, rerr := d.resolveAvatarFileID(ctx, avatarTarget, false)
			if rerr == nil && refreshedFID != "" && refreshedFID != fileID {
				fileID = refreshedFID
				f = tgFile{}
				err = d.callJSON(ctx, "getFile", map[string]any{"file_id": fileID}, &f)
			}
		}
		if err != nil {
			return nil, domain.BlobMeta{}, err
		}
		if f.FilePath == "" {
			return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, "telegram getFile returned empty file_path")
		}
		downloadURL = fmt.Sprintf("%s/file/bot%s/%s", d.apiBaseURL, d.botToken, strings.TrimLeft(f.FilePath, "/"))
		meta.SizeBytes = f.FileSize
		if meta.Filename == "" {
			meta.Filename = path.Base(f.FilePath)
		}
	}
	if fileID == "" && ref.RemoteURL != "" {
		data, fmeta, err := providerkit.FetchSafeURL(ctx, d.safeMediaClient(), ref.RemoteURL, 20<<20)
		if err != nil {
			return nil, domain.BlobMeta{}, err
		}
		if meta.MimeType == "" {
			meta.MimeType = fmeta.MimeType
		}
		if meta.Filename == "" {
			meta.Filename = fmeta.Filename
		}
		meta.SizeBytes = int64(len(data))
		meta.BlobSHA256 = fmeta.BlobSHA256
		return io.NopCloser(bytes.NewReader(data)), meta, nil
	}
	if downloadURL == "" {
		if len(ref.InlineBytes) > 0 {
			sum := sha256.Sum256(ref.InlineBytes)
			meta.BlobSHA256 = hex.EncodeToString(sum[:])
			meta.SizeBytes = int64(len(ref.InlineBytes))
			return io.NopCloser(bytes.NewReader(ref.InlineBytes)), meta, nil
		}
		if ref.BlobSHA256 != "" && d.Host().OpenMedia != nil {
			return d.Host().OpenMedia(ctx, ref)
		}
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "DownloadMedia requires ProviderMediaID/telegram.file_id, remote_url, inline_bytes, or blob_sha256")
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build download request: %v", err))
	}
	resp, err := d.httpClient.Do(httpReq)
	if err != nil {
		return nil, domain.BlobMeta{}, providerkit.MapTransportError(err)
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, domain.BlobMeta{}, telegramcommon.MapError(resp.StatusCode, resp.Header, nil)
	}
	if meta.MimeType == "" {
		meta.MimeType = resp.Header.Get("Content-Type")
	}
	if meta.SizeBytes == 0 && resp.ContentLength > 0 {
		meta.SizeBytes = resp.ContentLength
	}
	return resp.Body, meta, nil
}

func (d *Driver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	out := ref.Clone()
	fileID := ref.ProviderMediaID
	if fileID == "" {
		fileID, _ = ref.Extras.GetString("telegram.file_id")
	}
	if fileID != "" {
		var f tgFile
		if err := d.callJSON(ctx, "getFile", map[string]any{"file_id": fileID}, &f); err != nil {
			return domain.MediaRef{}, err
		}
		if f.FilePath != "" {
			if strings.Contains(out.RemoteURL, d.botToken) && d.botToken != "" {
				out.RemoteURL = ""
			}
			out.SizeBytes = f.FileSize
			if out.Filename == "" {
				out.Filename = path.Base(f.FilePath)
			}
			out.Extras = out.Extras.Merge(domain.Extras{"telegram.file_path": f.FilePath})
		}
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 7. WebhookInboundPort
// -----------------------------------------------------------------------------

func (d *Driver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{
		Methods:      []string{http.MethodPost},
		VerifyHeader: "X-Telegram-Bot-Api-Secret-Token",
		MaxBodyBytes: 4 << 20,
	}
}

func (d *Driver) HandleWebhook(_ context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	if req.Method != http.MethodPost {
		return provider.WebhookResponse{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported webhook method %q", req.Method))
	}
	if d.webhookSecret != "" {
		got := ""
		if req.Headers != nil {
			got = req.Headers.Get("X-Telegram-Bot-Api-Secret-Token")
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(d.webhookSecret)) != 1 {
			return provider.WebhookResponse{}, domain.WrapError(domain.ErrPermissionDenied, "invalid X-Telegram-Bot-Api-Secret-Token header")
		}
	}
	var upd tgUpdate
	if err := json.Unmarshal(req.Body, &upd); err != nil {
		return provider.WebhookResponse{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid telegram update JSON: %v", err))
	}
	d.processUpdate(upd)
	return provider.WebhookResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        []byte(`{"ok":true}`),
	}, nil
}
