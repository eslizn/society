package telegram

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// MessagingPort
// -----------------------------------------------------------------------------

func (d *BotDriver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	if req.TargetID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id must not be empty")
	}
	return d.sendChatPayload(ctx, req.TargetID, req.Kind, req.Text, req.Media, "", req.Extras)
}

func (d *BotDriver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	if req.TargetID == "" || req.ReplyToMessageID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id and reply_to_message_id must not be empty")
	}
	return d.sendChatPayload(ctx, req.TargetID, req.Kind, req.Text, req.Media, req.ReplyToMessageID, req.Extras)
}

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
		if strings.HasPrefix(mimeType, "image/") {
			return "sendPhoto", "photo"
		}
		if strings.HasPrefix(mimeType, "video/") {
			return "sendVideo", "video"
		}
		if strings.HasPrefix(mimeType, "audio/") {
			return "sendAudio", "audio"
		}
		return "sendDocument", "document"
	}
}

func (d *BotDriver) sendChatPayload(
	ctx context.Context,
	targetID string,
	kind domain.MessageKind,
	text string,
	media []domain.MediaRef,
	replyToID string,
	extras domain.Extras,
) (domain.Message, error) {
	payload := map[string]any{
		"chat_id": targetID,
	}
	var replyNum int64
	if replyToID != "" {
		var err error
		replyNum, err = parseMessageID(replyToID)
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
		refStr := resolveTelegramMediaValue(m)
		if refStr != "" {
			var field string
			method, field = telegramMediaMethodAndField(kind, m.MimeType)
			payload[field] = refStr
			if text != "" {
				payload["caption"] = text
			}
		} else if m.State() == domain.MediaRefStateInline || m.State() == domain.MediaRefStateBlob {
			var rawData []byte
			filename := m.Filename
			mimeType := m.MimeType
			if m.State() == domain.MediaRefStateInline {
				rawData = m.InlineBytes
			} else {
				if d.host.ResolveBlob == nil {
					return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "host ResolveBlob is unavailable to resolve blob_sha256")
				}
				var meta domain.BlobMeta
				var err error
				rawData, meta, err = d.host.ResolveBlob(ctx, m.BlobSHA256)
				if err != nil {
					return domain.Message{}, normalizeResolveBlobErr(err)
				}
				if filename == "" {
					filename = meta.Filename
				}
				if mimeType == "" {
					mimeType = meta.MimeType
				}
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
	if msg.TargetID == "" || msg.TargetID == "0" {
		msg.TargetID = targetID
	}
	if replyToID != "" && msg.ReplyToMessageID == "" {
		msg.ReplyToMessageID = replyToID
	}
	return msg, nil
}

func resolveTelegramMediaValue(m domain.MediaRef) string {
	if fid, ok := m.Extras.GetString("telegram.file_id"); ok && fid != "" {
		return fid
	}
	if m.RemoteURL != "" {
		return m.RemoteURL
	}
	return ""
}

func (d *BotDriver) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	if req.TargetID == "" || req.Text == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id and text must not be empty")
	}
	msgID, err := parseMessageID(req.MessageID)
	if err != nil {
		return domain.Message{}, err
	}
	payload := map[string]any{
		"chat_id":    req.TargetID,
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
	if msg.TargetID == "" || msg.TargetID == "0" {
		msg.TargetID = req.TargetID
	}
	if msg.MessageID == "" || msg.MessageID == "0" {
		msg.MessageID = req.MessageID
	}
	msg.IsEdited = true
	return msg, nil
}

func (d *BotDriver) RecallMessage(ctx context.Context, req provider.RecallMessageRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	if req.TargetID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "target_id must not be empty")
	}
	msgID, err := parseMessageID(req.MessageID)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"chat_id":    req.TargetID,
		"message_id": msgID,
	}
	var deleted bool
	return d.callJSON(ctx, "deleteMessage", payload, &deleted)
}

func (d *BotDriver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	if req.SourceTargetID == "" || len(req.DestinationTargetIDs) == 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "source_target_id and destination_target_ids must not be empty")
	}
	msgID, err := parseMessageID(req.MessageID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Message, 0, len(req.DestinationTargetIDs))
	for _, dst := range req.DestinationTargetIDs {
		payload := map[string]any{
			"chat_id":      dst,
			"from_chat_id": req.SourceTargetID,
			"message_id":   msgID,
		}
		var fwd tgMessage
		if err := d.callJSON(ctx, "forwardMessage", payload, &fwd); err != nil {
			return nil, err
		}
		msg := d.normalizeMessage(fwd, true, false)
		if msg.TargetID == "" || msg.TargetID == "0" {
			msg.TargetID = dst
		}
		out = append(out, msg)
	}
	return out, nil
}

func (d *BotDriver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	return provider.ListMessagesResult{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.bot does not support fetching historical messages",
		domain.WithRemediation("Use telegram.mtproto for chat history queries, or consume inbound events from Society's EventStore."),
	)
}

func (d *BotDriver) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	return domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.bot does not support marking messages as read",
		domain.WithRemediation("Use telegram.mtproto if read-receipt synchronization is required."),
	)
}

// -----------------------------------------------------------------------------
// DirectoryPort
// -----------------------------------------------------------------------------

func (d *BotDriver) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListTargetsResult{}, err
	}
	d.mu.RLock()
	targets := make([]domain.Target, 0, len(d.targets))
	q := strings.ToLower(strings.TrimSpace(req.Query))
	for _, tgt := range d.targets {
		if req.Kind != "" && tgt.Kind != req.Kind {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(tgt.Name), q) && !strings.Contains(strings.ToLower(tgt.TargetID), q) {
			continue
		}
		targets = append(targets, tgt)
	}
	d.mu.RUnlock()

	slices.SortFunc(targets, func(a, b domain.Target) int {
		return strings.Compare(a.TargetID, b.TargetID)
	})
	if req.PageSize > 0 && int32(len(targets)) > req.PageSize {
		targets = targets[:req.PageSize]
	}
	return provider.ListTargetsResult{Targets: targets}, nil
}

func (d *BotDriver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Contact{}, err
	}
	if contactID == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrInvalidArgument, "contact_id must not be empty")
	}

	var chat tgChat
	if err := d.callJSON(ctx, "getChat", map[string]any{"chat_id": contactID}, &chat); err != nil {
		return domain.Contact{}, err
	}
	d.trackChatAndUser(chat, nil)

	handle := ""
	if chat.Username != "" {
		handle = "@" + chat.Username
	}
	cid := contactID
	if chat.ID != 0 {
		cid = strconv.FormatInt(chat.ID, 10)
	}
	return domain.Contact{
		ContactID: cid,
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		Name:      chat.displayName(),
		Handle:    handle,
		Bio:       chat.Bio,
		UpdatedAt: d.now(),
	}, nil
}

func (d *BotDriver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SearchContactsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	d.mu.RLock()
	contacts := make([]domain.Contact, 0, len(d.contacts))
	for _, c := range d.contacts {
		if q != "" &&
			!strings.Contains(strings.ToLower(c.Name), q) &&
			!strings.Contains(strings.ToLower(c.Handle), q) &&
			!strings.Contains(strings.ToLower(c.ContactID), q) {
			continue
		}
		contacts = append(contacts, c)
	}
	d.mu.RUnlock()

	slices.SortFunc(contacts, func(a, b domain.Contact) int {
		return strings.Compare(a.ContactID, b.ContactID)
	})
	if req.PageSize > 0 && int32(len(contacts)) > req.PageSize {
		contacts = contacts[:req.PageSize]
	}
	return provider.SearchContactsResult{Contacts: contacts}, nil
}

func (d *BotDriver) SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error) {
	return domain.Contact{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.bot does not support contact aliases",
		domain.WithRemediation("Manage display aliases in Society account metadata or use telegram.mtproto."),
	)
}

func (d *BotDriver) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	return provider.SyncDirectoryResult{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.bot does not support full directory sync",
		domain.WithRemediation("Bot API only learns chats interactively; use telegram.mtproto for dialog/contact sync."),
	)
}

func (d *BotDriver) HandleFriendship(ctx context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return provider.HandleFriendshipResult{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.bot does not support friendship actions",
		domain.WithRemediation("Telegram bots do not maintain friend lists."),
	)
}

// -----------------------------------------------------------------------------
// RoomModerationPort
// -----------------------------------------------------------------------------

func (d *BotDriver) GetRoom(ctx context.Context, roomID string) (domain.Room, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Room{}, err
	}
	if roomID == "" {
		return domain.Room{}, domain.WrapError(domain.ErrInvalidArgument, "room_id must not be empty")
	}

	var chat tgChat
	if err := d.callJSON(ctx, "getChat", map[string]any{"chat_id": roomID}, &chat); err != nil {
		return domain.Room{}, err
	}
	d.trackChatAndUser(chat, nil)

	var count int32
	_ = d.callJSON(ctx, "getChatMemberCount", map[string]any{"chat_id": roomID}, &count)

	id := roomID
	if chat.ID != 0 {
		id = strconv.FormatInt(chat.ID, 10)
	}
	return domain.Room{
		RoomID:       id,
		AccountID:    d.cfg.AccountID,
		Platform:     Platform,
		Topic:        chat.displayName(),
		Announcement: chat.Description,
		MemberCount:  count,
	}, nil
}

func (d *BotDriver) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	if req.RoomID == "" {
		return provider.ListRoomMembersResult{}, domain.WrapError(domain.ErrInvalidArgument, "room_id must not be empty")
	}

	var admins []tgChatMember
	if err := d.callJSON(ctx, "getChatAdministrators", map[string]any{"chat_id": req.RoomID}, &admins); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	members := make([]domain.RoomMember, 0, len(admins))
	for _, a := range admins {
		members = append(members, domain.RoomMember{
			MemberID:  strconv.FormatInt(a.User.ID, 10),
			RoomID:    req.RoomID,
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

func (d *BotDriver) AddRoomMembers(ctx context.Context, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	return provider.RoomMembersMutationResult{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.bot cannot directly add members to chats",
		domain.WithRemediation("Create an invite link or use telegram.mtproto to add members."),
	)
}

func (d *BotDriver) RemoveRoomMembers(ctx context.Context, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	if req.RoomID == "" || len(req.MemberIDs) == 0 {
		return provider.RoomMembersMutationResult{}, domain.WrapError(domain.ErrInvalidArgument, "room_id and member_ids must not be empty")
	}
	var res provider.RoomMembersMutationResult
	for _, mid := range req.MemberIDs {
		uid, err := strconv.ParseInt(mid, 10, 64)
		if err != nil {
			res.FailedIDs = append(res.FailedIDs, mid)
			continue
		}
		var ok bool
		if err := d.callJSON(ctx, "banChatMember", map[string]any{"chat_id": req.RoomID, "user_id": uid}, &ok); err != nil {
			res.FailedIDs = append(res.FailedIDs, mid)
			continue
		}
		res.SucceededIDs = append(res.SucceededIDs, mid)
	}
	return res, nil
}

func (d *BotDriver) SetRoomTopic(ctx context.Context, roomID, topic string) (domain.Room, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Room{}, err
	}
	if roomID == "" || topic == "" {
		return domain.Room{}, domain.WrapError(domain.ErrInvalidArgument, "room_id and topic must not be empty")
	}
	var ok bool
	if err := d.callJSON(ctx, "setChatTitle", map[string]any{"chat_id": roomID, "title": topic}, &ok); err != nil {
		return domain.Room{}, err
	}
	return domain.Room{
		RoomID:    roomID,
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		Topic:     topic,
	}, nil
}

func (d *BotDriver) SetRoomAnnounce(ctx context.Context, roomID, announcement string) (domain.Room, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Room{}, err
	}
	if roomID == "" {
		return domain.Room{}, domain.WrapError(domain.ErrInvalidArgument, "room_id must not be empty")
	}
	var ok bool
	if err := d.callJSON(ctx, "setChatDescription", map[string]any{"chat_id": roomID, "description": announcement}, &ok); err != nil {
		return domain.Room{}, err
	}
	return domain.Room{
		RoomID:       roomID,
		AccountID:    d.cfg.AccountID,
		Platform:     Platform,
		Announcement: announcement,
	}, nil
}

func (d *BotDriver) RestrictMember(ctx context.Context, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.RestrictMemberResult{}, err
	}
	if req.RoomID == "" || req.MemberID == "" {
		return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrInvalidArgument, "room_id and member_id must not be empty")
	}
	uid, err := strconv.ParseInt(req.MemberID, 10, 64)
	if err != nil {
		return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid telegram member_id %q", req.MemberID))
	}

	var expiresAtUnix int64
	res := provider.RestrictMemberResult{Applied: true}
	if req.Duration > 0 {
		exp := d.now().Add(req.Duration).UTC()
		res.ExpiresAt = exp
		expiresAtUnix = exp.Unix()
	}

	var ok bool
	switch req.Restriction {
	case domain.MemberRestrictionKindBan:
		payload := map[string]any{"chat_id": req.RoomID, "user_id": uid}
		if expiresAtUnix > 0 {
			payload["until_date"] = expiresAtUnix
		}
		if err := d.callJSON(ctx, "banChatMember", payload, &ok); err != nil {
			return provider.RestrictMemberResult{}, err
		}
	case domain.MemberRestrictionKindUnban:
		payload := map[string]any{"chat_id": req.RoomID, "user_id": uid, "only_if_banned": true}
		if err := d.callJSON(ctx, "unbanChatMember", payload, &ok); err != nil {
			return provider.RestrictMemberResult{}, err
		}
	case domain.MemberRestrictionKindKick:
		if err := d.callJSON(ctx, "banChatMember", map[string]any{"chat_id": req.RoomID, "user_id": uid}, &ok); err != nil {
			return provider.RestrictMemberResult{}, err
		}
		if err := d.callJSON(ctx, "unbanChatMember", map[string]any{"chat_id": req.RoomID, "user_id": uid, "only_if_banned": true}, &ok); err != nil {
			return provider.RestrictMemberResult{}, err
		}
	case domain.MemberRestrictionKindMute:
		payload := map[string]any{
			"chat_id": req.RoomID,
			"user_id": uid,
			"permissions": map[string]bool{
				"can_send_messages": false,
			},
		}
		if expiresAtUnix > 0 {
			payload["until_date"] = expiresAtUnix
		}
		if err := d.callJSON(ctx, "restrictChatMember", payload, &ok); err != nil {
			return provider.RestrictMemberResult{}, err
		}
	case domain.MemberRestrictionKindUnmute:
		payload := map[string]any{
			"chat_id": req.RoomID,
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
			return provider.RestrictMemberResult{}, err
		}
	default:
		return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported restriction %q", req.Restriction))
	}
	return res, nil
}

func (d *BotDriver) PinMessage(ctx context.Context, req provider.PinMessageRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	if req.TargetID == "" {
		return false, domain.WrapError(domain.ErrInvalidArgument, "target_id must not be empty")
	}
	msgID, err := parseMessageID(req.MessageID)
	if err != nil {
		return false, err
	}
	method := "pinChatMessage"
	if !req.Pinned {
		method = "unpinChatMessage"
	}
	var ok bool
	if err := d.callJSON(ctx, method, map[string]any{"chat_id": req.TargetID, "message_id": msgID}, &ok); err != nil {
		return false, err
	}
	return req.Pinned, nil
}

// -----------------------------------------------------------------------------
// PublishingPort (Telegram Channel Broadcasts)
// -----------------------------------------------------------------------------

func (d *BotDriver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	chatID, _ := req.Extras.GetString("telegram.chat_id")
	if chatID == "" {
		chatID = d.defaultChannelID
	}
	if chatID == "" {
		return domain.Publication{}, domain.WrapError(
			domain.ErrInvalidArgument,
			"publishing to Telegram requires extras[\"telegram.chat_id\"] or default_channel_id",
		)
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

	now := d.now()
	pubID := fmt.Sprintf("%s:%s", chatID, msg.MessageID)
	pub := domain.Publication{
		PublicationID: pubID,
		DraftID:       req.DraftID,
		AccountID:     d.cfg.AccountID,
		Platform:      Platform,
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

func (d *BotDriver) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.bot does not support server-side drafts",
		domain.WithRemediation("Store drafts locally in Society before calling PublishContent."),
	)
}

func (d *BotDriver) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.bot does not support native scheduled channel posts",
		domain.WithRemediation("Use Society's scheduler seam or telegram.mtproto for scheduled messages."),
	)
}

func (d *BotDriver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	d.mu.RLock()
	pub, ok := d.publications[publicationID]
	d.mu.RUnlock()
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("publication %q not found", publicationID))
	}
	return pub, nil
}

func (d *BotDriver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	chatID, _ := req.Extras.GetString("telegram.chat_id")
	msgIDStr := req.RemoteID

	d.mu.RLock()
	if pub, ok := d.publications[req.PublicationID]; ok {
		if chatID == "" {
			chatID, _ = pub.Extras.GetString("telegram.chat_id")
		}
		if msgIDStr == "" {
			msgIDStr = pub.RemoteID
		}
	}
	d.mu.RUnlock()

	if chatID == "" || msgIDStr == "" {
		if c, m, ok := strings.Cut(req.PublicationID, ":"); ok && c != "" && m != "" {
			if chatID == "" {
				chatID = c
			}
			if msgIDStr == "" {
				msgIDStr = m
			}
		}
	}
	if chatID == "" || msgIDStr == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "delete publication requires publication_id in <chat_id>:<message_id> format or telegram.chat_id + remote_id")
	}

	if err := d.RecallMessage(ctx, provider.RecallMessageRequest{
		TargetID:  chatID,
		MessageID: msgIDStr,
	}); err != nil {
		return err
	}

	d.mu.Lock()
	if pub, ok := d.publications[req.PublicationID]; ok {
		pub.Status = domain.PublishStatusDeleted
		pub.UpdatedAt = d.now()
		d.publications[req.PublicationID] = pub
	}
	d.mu.Unlock()
	return nil
}

// -----------------------------------------------------------------------------
// EngagementPort
// -----------------------------------------------------------------------------

func (d *BotDriver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	return provider.ListCommentsResult{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.bot does not support listing channel comments",
		domain.WithRemediation("Use telegram.mtproto to query discussion group comments."),
	)
}

func (d *BotDriver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.bot does not support commenting on publications via EngagementPort",
		domain.WithRemediation("Reply to the linked discussion group message using MessagingPort.ReplyMessage."),
	)
}

func (d *BotDriver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	return domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.bot does not support deleting comments via EngagementPort",
		domain.WithRemediation("Use MessagingPort.RecallMessage in the linked discussion group."),
	)
}

func (d *BotDriver) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"telegram.bot does not support pinning comments",
		domain.WithRemediation("Use RoomModerationPort.PinMessage in the discussion group."),
	)
}

func (d *BotDriver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	chatID := req.TargetID
	subjID := req.SubjectID
	if chatID == "" && strings.Contains(subjID, ":") {
		if c, m, ok := strings.Cut(subjID, ":"); ok && c != "" && m != "" {
			chatID = c
			subjID = m
		}
	}
	if chatID == "" || subjID == "" {
		return false, domain.WrapError(domain.ErrInvalidArgument, "target_id and subject_id must not be empty")
	}
	msgID, err := parseMessageID(subjID)
	if err != nil {
		return false, err
	}
	reactions := []tgReactionType{}
	if req.Active && req.Reaction != "" {
		reactions = append(reactions, tgReactionType{Type: "emoji", Emoji: req.Reaction})
	}
	payload := map[string]any{
		"chat_id":    chatID,
		"message_id": msgID,
		"reaction":   reactions,
	}
	var ok bool
	if err := d.callJSON(ctx, "setMessageReaction", payload, &ok); err != nil {
		return false, err
	}
	return req.Active, nil
}

// -----------------------------------------------------------------------------
// MediaPort
// -----------------------------------------------------------------------------

const maxBotMediaBytes = 50 << 20

func (d *BotDriver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := req.Ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}

	var data []byte
	filename := req.Ref.Filename
	mimeType := req.Ref.MimeType
	switch req.Ref.State() {
	case domain.MediaRefStateInline:
		data = req.Ref.InlineBytes
	case domain.MediaRefStateBlob:
		if d.host.ResolveBlob == nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "host ResolveBlob is unavailable to resolve blob_sha256")
		}
		var meta domain.BlobMeta
		var err error
		data, meta, err = d.host.ResolveBlob(ctx, req.Ref.BlobSHA256)
		if err != nil {
			return domain.MediaRef{}, normalizeResolveBlobErr(err)
		}
		if filename == "" {
			filename = meta.Filename
		}
		if mimeType == "" {
			mimeType = meta.MimeType
		}
	case domain.MediaRefStateRemoteURL:
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.Ref.RemoteURL, nil)
		if err != nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid media remote_url: %v", err))
		}
		resp, err := d.httpClient.Do(httpReq)
		if err != nil {
			return domain.MediaRef{}, wrapTransportError("fetch remote media", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return domain.MediaRef{}, mapTelegramError(resp.StatusCode, resp.Header, nil)
		}
		data, err = io.ReadAll(io.LimitReader(resp.Body, maxBotMediaBytes+1))
		if err != nil {
			return domain.MediaRef{}, wrapTransportError("read remote media", err)
		}
	}
	if int64(len(data)) > maxBotMediaBytes {
		return domain.MediaRef{}, domain.WrapError(domain.ErrPayloadTooLarge, "telegram media exceeds 50 MiB Bot API limit")
	}

	chatID, _ := req.Extras.GetString("telegram.chat_id")
	if chatID == "" {
		chatID = d.defaultChannelID
	}
	if chatID == "" {
		return domain.MediaRef{}, domain.WrapError(
			domain.ErrInvalidArgument,
			"telegram.bot UploadMedia requires extras[\"telegram.chat_id\"] or default_channel_id",
		)
	}

	method := "sendDocument"
	fileField := "document"
	if strings.HasPrefix(mimeType, "image/") {
		method = "sendPhoto"
		fileField = "photo"
	} else if strings.HasPrefix(mimeType, "video/") {
		method = "sendVideo"
		fileField = "video"
	}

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

	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	if d.host.StoreBlob != nil {
		_, _ = d.host.StoreBlob(ctx, domain.BlobMeta{
			BlobSHA256: digest,
			MimeType:   mimeType,
			Filename:   filename,
			SizeBytes:  int64(len(data)),
			AccountID:  d.cfg.AccountID,
			CreatedAt:  d.now(),
		}, data)
	}
	out := domain.MediaRef{
		BlobSHA256: digest,
		MimeType:   mimeType,
		Filename:   filename,
		SizeBytes:  int64(len(data)),
		Extras:     req.Ref.Extras.Merge(domain.Extras{"telegram.file_id": fileID}),
	}
	return out, nil
}

func (d *BotDriver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireOnline(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	downloadURL := ref.RemoteURL
	var meta domain.BlobMeta
	meta.AccountID = d.cfg.AccountID
	meta.MimeType = ref.MimeType
	meta.Filename = ref.Filename

	if fileID, ok := ref.Extras.GetString("telegram.file_id"); ok && fileID != "" {
		var f tgFile
		if err := d.callJSON(ctx, "getFile", map[string]any{"file_id": fileID}, &f); err != nil {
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
	if downloadURL == "" {
		if len(ref.InlineBytes) > 0 {
			sum := sha256.Sum256(ref.InlineBytes)
			meta.BlobSHA256 = hex.EncodeToString(sum[:])
			meta.SizeBytes = int64(len(ref.InlineBytes))
			return io.NopCloser(bytes.NewReader(ref.InlineBytes)), meta, nil
		}
		if ref.BlobSHA256 != "" && d.host.ResolveBlob != nil {
			data, blobMeta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
			if err != nil {
				return nil, domain.BlobMeta{}, normalizeResolveBlobErr(err)
			}
			if blobMeta.SizeBytes == 0 {
				blobMeta.SizeBytes = int64(len(data))
			}
			return io.NopCloser(bytes.NewReader(data)), blobMeta, nil
		}
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "DownloadMedia requires extras[\"telegram.file_id\"], remote_url, inline_bytes, or blob_sha256")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build download request: %v", err))
	}
	resp, err := d.httpClient.Do(httpReq)
	if err != nil {
		return nil, domain.BlobMeta{}, wrapTransportError("download telegram file", err)
	}
	if resp.StatusCode >= 400 {
		resp.Body.Close()
		return nil, domain.BlobMeta{}, mapTelegramError(resp.StatusCode, resp.Header, nil)
	}
	if meta.MimeType == "" {
		meta.MimeType = resp.Header.Get("Content-Type")
	}
	if meta.SizeBytes == 0 && resp.ContentLength > 0 {
		meta.SizeBytes = resp.ContentLength
	}
	return resp.Body, meta, nil
}

func (d *BotDriver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	out := ref.Clone()
	if fileID, ok := ref.Extras.GetString("telegram.file_id"); ok && fileID != "" {
		var f tgFile
		if err := d.callJSON(ctx, "getFile", map[string]any{"file_id": fileID}, &f); err != nil {
			return domain.MediaRef{}, err
		}
		if f.FilePath != "" {
			// Preserve BlobSHA256/InlineBytes to keep the 3-state MediaRef valid,
			// and never embed botToken in RemoteURL (which may be logged or persisted);
			// callers should fetch media bytes via DownloadMedia instead.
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
// WebhookInboundPort
// -----------------------------------------------------------------------------

func (d *BotDriver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{
		Methods:      []string{http.MethodPost},
		VerifyHeader: "X-Telegram-Bot-Api-Secret-Token",
		MaxBodyBytes: 4 << 20,
	}
}

func (d *BotDriver) HandleWebhook(ctx context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	if req.Method != http.MethodPost {
		return provider.WebhookResponse{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported webhook method %q", req.Method))
	}
	if d.webhookSecret != "" {
		got := ""
		if req.Headers != nil {
			got = req.Headers.Get("X-Telegram-Bot-Api-Secret-Token")
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(d.webhookSecret)) != 1 {
			return provider.WebhookResponse{}, domain.WrapError(
				domain.ErrPermissionDenied,
				"invalid X-Telegram-Bot-Api-Secret-Token header",
				domain.WithRemediation("Ensure Telegram setWebhook secret_token matches account config webhook_secret."),
			)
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
