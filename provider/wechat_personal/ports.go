package wechatpersonal

import (
	"context"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 1. AuthPort
// -----------------------------------------------------------------------------

func (d *Driver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	strategy := req.Method
	if strategy == "" {
		strategy = "qr"
	}
	op, err := d.transport.StartLogin(ctx, LoginRequest{Strategy: strategy, Params: req.Params})
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	d.mu.Lock()
	d.lastAuthSession = op.ID
	d.mu.Unlock()

	qrPNG, _ := d.transport.GetOperationQR(ctx, op.ID)
	kind := domain.AuthStepKindQRCode
	if strings.EqualFold(op.State, "succeeded") {
		kind = domain.AuthStepKindCompleted
		d.markOnline(ctx)
	}
	return domain.AuthChallenge{
		SessionID: op.ID,
		AccountID: d.cfg.AccountID,
		Kind:      kind,
		Prompt:    "Scan QR code with WeChat to log in",
		QRCodeURL: op.QRURL,
		QRCodePNG: qrPNG,
		ExpiresAt: d.now().UTC().Add(2 * time.Minute),
	}, nil
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	sessionID := sub.SessionID
	if sessionID == "" {
		d.mu.RLock()
		sessionID = d.lastAuthSession
		d.mu.RUnlock()
	}
	if mem, ok := d.transport.(*InMemoryTransport); ok && sessionID != "" {
		mem.CompleteLogin(sessionID)
	}
	op, err := d.transport.GetOperation(ctx, sessionID)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	ch := domain.AuthChallenge{SessionID: op.ID, AccountID: d.cfg.AccountID}
	switch strings.ToLower(op.State) {
	case "succeeded":
		ch.Kind = domain.AuthStepKindCompleted
		d.markOnline(ctx)
	case "failed", "expired":
		ch.Kind = domain.AuthStepKindFailed
		ch.ErrorMessage = op.Message
	default:
		if strings.Contains(strings.ToLower(op.State), "qr") {
			ch.Kind = domain.AuthStepKindQRCode
			ch.Prompt = "Scan QR code with WeChat to log in"
			ch.QRCodeURL = op.QRURL
			ch.QRCodePNG, _ = d.transport.GetOperationQR(ctx, op.ID)
			ch.ExpiresAt = d.now().UTC().Add(2 * time.Minute)
		} else {
			ch.Kind = domain.AuthStepKindConfirmDevice
			ch.Prompt = "Waiting for confirmation on phone"
			ch.QRCodeURL = op.QRURL
		}
	}
	return ch, nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	out := make(chan domain.AuthChallenge, 4)
	interval := d.authPollInterval()
	go func() {
		defer close(out)
		lastState := ""
		lastQRURL := ""
		emit := func() bool {
			op, err := d.transport.GetOperation(ctx, sessionID)
			if err != nil {
				select {
				case out <- domain.AuthChallenge{SessionID: sessionID, AccountID: d.cfg.AccountID, Kind: domain.AuthStepKindFailed, ErrorMessage: err.Error()}:
				case <-ctx.Done():
				}
				return false
			}
			state := strings.ToLower(op.State)
			if state == "succeeded" {
				d.markOnline(ctx)
				select {
				case out <- domain.AuthChallenge{SessionID: sessionID, AccountID: d.cfg.AccountID, Kind: domain.AuthStepKindCompleted}:
				case <-ctx.Done():
				}
				return false
			}
			if state == "failed" || state == "expired" {
				select {
				case out <- domain.AuthChallenge{SessionID: sessionID, AccountID: d.cfg.AccountID, Kind: domain.AuthStepKindFailed, ErrorMessage: op.Message}:
				case <-ctx.Done():
				}
				return false
			}
			if state != lastState || (strings.Contains(state, "qr") && op.QRURL != "" && op.QRURL != lastQRURL) {
				lastState = state
				lastQRURL = op.QRURL
				kind := domain.AuthStepKindConfirmDevice
				prompt := "Waiting for confirmation on phone"
				var qrPNG []byte
				var expiresAt time.Time
				if strings.Contains(state, "qr") {
					kind = domain.AuthStepKindQRCode
					prompt = "Scan QR code with WeChat to log in"
					qrPNG, _ = d.transport.GetOperationQR(ctx, sessionID)
					expiresAt = d.now().UTC().Add(2 * time.Minute)
				}
				select {
				case out <- domain.AuthChallenge{
					SessionID: sessionID,
					AccountID: d.cfg.AccountID,
					Kind:      kind,
					Prompt:    prompt,
					QRCodeURL: op.QRURL,
					QRCodePNG: qrPNG,
					ExpiresAt: expiresAt,
				}:
				case <-ctx.Done():
					return false
				}
			}
			return true
		}

		if !emit() {
			return
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !emit() {
					return
				}
			}
		}
	}()
	return out, nil
}

func (d *Driver) Logout(ctx context.Context) error {
	if err := d.transport.Logout(ctx, ""); err != nil {
		return err
	}
	d.mu.Lock()
	d.status = domain.AccountStatusAuthRequired
	d.statusMsg = "logged out"
	d.mu.Unlock()
	return nil
}

// -----------------------------------------------------------------------------
// 2. MessagingPort
// -----------------------------------------------------------------------------

func (d *Driver) buildSendIntent(ctx context.Context, targetID, replyTo string, kind domain.MessageKind, text string, media []domain.MediaRef, mentions []string, extras domain.Extras) (SendIntent, error) {
	if err := extras.Validate(); err != nil {
		return SendIntent{}, err
	}
	intent := SendIntent{
		ThreadID: targetID,
		Text:     text,
	}
	if kind != domain.MessageKindUnspecified && kind != domain.MessageKindText {
		switch kind {
		case domain.MessageKindAudio:
			intent.Kind = "voice"
		case domain.MessageKindLink:
			intent.Kind = "share"
		case domain.MessageKindContact:
			intent.Kind = "contact_card"
		default:
			intent.Kind = toWireMessageKind(kind)
		}
	}
	if replyTo != "" {
		intent.Quote = &QuoteSendReference{MessageID: replyTo}
	}
	if len(mentions) > 0 {
		intent.Mentions = &TextMentions{UserIDs: mentions}
	}
	if len(extras) > 0 {
		if patTarget, ok := extras["wechat.pat_target"].(string); ok && patTarget != "" {
			intent.Kind = "pat"
			intent.UserID = patTarget
			intent.Text = ""
			if refID, ok := extras["wechat.reference_message_id"].(string); ok && refID != "" {
				intent.ReferenceMessageID = refID
			}
		}
		if gn, ok := extras["wechat.group_note"].(bool); ok && gn {
			intent.Kind = "group_note"
			if jid, ok := extras["wechat.join_message_id"].(string); ok && jid != "" {
				intent.JoinMessageID = jid
			}
		}
		if u, ok := extras["wechat.url"].(string); ok && u != "" {
			intent.URL = u
			if intent.Kind == "" {
				intent.Kind = "share"
			}
		}
		if title, ok := extras["wechat.title"].(string); ok && title != "" {
			intent.Title = title
		}
		if desc, ok := extras["wechat.description"].(string); ok && desc != "" {
			intent.Description = desc
		}
		if thumb, ok := extras["wechat.thumbnail_url"].(string); ok && thumb != "" {
			intent.ThumbnailURL = thumb
		}
		if cid, ok := extras["wechat.contact_id"].(string); ok && cid != "" {
			intent.Kind = "contact_card"
			intent.ContactID = cid
		}
		if lat, ok := extractFloat64Extra(extras["wechat.latitude"]); ok {
			intent.Latitude = lat
		}
		if lng, ok := extractFloat64Extra(extras["wechat.longitude"]); ok {
			intent.Longitude = lng
		}
		if scale, ok := extractInt64Extra(extras["wechat.location_scale"]); ok && scale > 0 {
			intent.LocationScale = int32(scale)
		}
		if playSec, ok := extractInt64Extra(extras["wechat.play_seconds"]); ok && playSec > 0 {
			intent.PlaySeconds = uint32(playSec)
		}
		if durMS, ok := extractInt64Extra(extras["wechat.duration_ms"]); ok && durMS > 0 {
			intent.DurationMS = uint32(durMS)
		}
		if locName, ok := extras["wechat.location_name"].(string); ok && locName != "" {
			intent.Kind = "location"
			intent.Name = locName
		}
		if addr, ok := extras["wechat.address"].(string); ok && addr != "" {
			intent.Address = addr
		}
	}
	if intent.Kind == "share" && intent.Title == "" && intent.Text != "" {
		intent.Title = intent.Text
	}
	if len(media) > 0 {
		data, fn, mt, err := d.resolveMediaBytes(ctx, media[0])
		if err != nil {
			return SendIntent{}, err
		}
		src, err := d.transport.UploadMedia(ctx, fn, mt, data)
		if err != nil {
			return SendIntent{}, err
		}
		intent.SourceID = src.ID
	}
	return intent, nil
}

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	if strings.TrimSpace(req.TargetID) == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id is required")
	}
	intent, err := d.buildSendIntent(ctx, req.TargetID, "", req.Kind, req.Text, req.Media, req.MentionIDs, req.Extras)
	if err != nil {
		return domain.Message{}, err
	}
	nm, err := d.transport.SendMessage(ctx, req.IdempotencyKey, intent)
	if err != nil {
		return domain.Message{}, err
	}
	return d.toDomainMessage(nm), nil
}

func (d *Driver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	if strings.TrimSpace(req.TargetID) == "" || strings.TrimSpace(req.ReplyToMessageID) == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id and reply_to_message_id are required")
	}
	intent, err := d.buildSendIntent(ctx, req.TargetID, req.ReplyToMessageID, req.Kind, req.Text, req.Media, req.MentionIDs, req.Extras)
	if err != nil {
		return domain.Message{}, err
	}
	nm, err := d.transport.SendMessage(ctx, req.IdempotencyKey, intent)
	if err != nil {
		return domain.Message{}, err
	}
	return d.toDomainMessage(nm), nil
}

func (d *Driver) RecallMessage(ctx context.Context, req provider.RecallMessageRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	return d.transport.RecallMessage(ctx, "", req.MessageID)
}

func (d *Driver) EditMessage(_ context.Context, _ provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, domain.WrapError(domain.ErrUnsupportedCapability, "WeChat personal protocol does not support editing sent messages")
}

func (d *Driver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	if len(req.DestinationTargetIDs) == 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "destination_target_ids must not be empty")
	}
	mode := "separate"
	if m, ok := req.Extras["wechat.forward_mode"].(string); ok && (m == "separate" || m == "combine") {
		mode = m
	}
	var out []domain.Message
	for i, dst := range req.DestinationTargetIDs {
		idem := req.IdempotencyKey
		if idem != "" && len(req.DestinationTargetIDs) > 1 {
			idem = idem + "-" + strconv.Itoa(i)
		}
		nms, err := d.transport.ForwardMessages(ctx, idem, ForwardRequest{
			Destination:    dst,
			MessageIDs:     []string{req.MessageID},
			SourceThreadID: req.SourceTargetID,
			Mode:           mode,
			Note:           req.Comment,
		})
		if err != nil {
			return nil, err
		}
		for _, nm := range nms {
			out = append(out, d.toDomainMessage(nm))
		}
	}
	return out, nil
}

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	page, err := d.transport.ListMessages(ctx, req.TargetID, req.BeforeMessageID, req.AfterMessageID, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	msgs := make([]domain.Message, len(page.Items))
	for i, nm := range page.Items {
		msgs[i] = d.toDomainMessage(nm)
	}
	return provider.ListMessagesResult{Messages: msgs, NextPageToken: page.NextCursor}, nil
}

func (d *Driver) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	expected := ""
	if v, ok := req.Extras["wechat.expected_version"].(string); ok {
		expected = v
	}
	return d.transport.MarkRead(ctx, req.TargetID, ThreadReadStateRequest{
		ExpectedVersion: expected,
		UpToMessageID:   req.UpToMessageID,
	})
}

// -----------------------------------------------------------------------------
// 3. DirectoryPort
// -----------------------------------------------------------------------------

func (d *Driver) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListTargetsResult{}, err
	}
	page, err := d.transport.ListThreads(ctx, req.Query, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListTargetsResult{}, err
	}
	targets := make([]domain.Target, 0, len(page.Items))
	for _, th := range page.Items {
		dt := d.toDomainTarget(th)
		if req.Kind != domain.TargetKindUnspecified && dt.Kind != req.Kind {
			continue
		}
		targets = append(targets, dt)
	}
	return provider.ListTargetsResult{Targets: targets, NextPageToken: page.NextCursor}, nil
}

func (d *Driver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Contact{}, err
	}
	c, err := d.transport.GetContact(ctx, contactID)
	if err != nil {
		return domain.Contact{}, err
	}
	return d.toDomainContact(c), nil
}

func (d *Driver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SearchContactsResult{}, err
	}
	var page NativePage[NativeContact]
	var err error
	if req.IncludeRemote {
		page, err = d.transport.SearchContacts(ctx, ContactSearchRequest{
			Query: req.Query, Limit: req.PageSize, Cursor: req.PageToken,
		})
	} else {
		page, err = d.transport.ListContacts(ctx, req.Query, req.PageSize, req.PageToken)
	}
	if err != nil {
		return provider.SearchContactsResult{}, err
	}
	contacts := make([]domain.Contact, len(page.Items))
	for i, c := range page.Items {
		contacts[i] = d.toDomainContact(c)
	}
	return provider.SearchContactsResult{Contacts: contacts, NextPageToken: page.NextCursor}, nil
}

func (d *Driver) SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Contact{}, err
	}
	expectedVer := ""
	if cur, err := d.transport.GetContact(ctx, contactID); err == nil {
		expectedVer = firstNonEmpty(cur.PrivacyVersion, cur.Version)
	}
	c, err := d.transport.UpdateContact(ctx, contactID, ContactPatchRequest{
		Remark:          &alias,
		ExpectedVersion: expectedVer,
	})
	if err != nil {
		return domain.Contact{}, err
	}
	return d.toDomainContact(c), nil
}

func (d *Driver) SyncDirectory(ctx context.Context, _ provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	if _, err := d.transport.Sync(ctx); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	contacts, _ := d.transport.ListContacts(ctx, "", 0, "")
	threads, _ := d.transport.ListThreads(ctx, "", 0, "")
	return provider.SyncDirectoryResult{
		ContactsSynced: int32(len(contacts.Items)),
		TargetsSynced:  int32(len(threads.Items)),
		SyncedAt:       d.now().UTC(),
	}, nil
}

func (d *Driver) HandleFriendship(ctx context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.HandleFriendshipResult{}, err
	}
	expectedVer := ""
	if v, ok := req.Extras["wechat.expected_version"].(string); ok {
		expectedVer = v
	}
	switch req.Action {
	case domain.FriendshipActionRequest:
		if req.ContactID == "" {
			return provider.HandleFriendshipResult{}, domain.WrapError(domain.ErrInvalidArgument, "contact_id is required for friendship request")
		}
		_, err := d.transport.CreateContactRequest(ctx, "", CreateContactRequestInput{RecipientRef: req.ContactID, Message: req.Greeting})
		return provider.HandleFriendshipResult{Handled: err == nil}, err
	case domain.FriendshipActionAccept:
		id := req.RequestID
		if id == "" {
			id = req.ContactID
		}
		c, err := d.transport.AcceptContactRequest(ctx, "", id, ContactRequestVersionInput{ExpectedVersion: expectedVer})
		if err != nil {
			return provider.HandleFriendshipResult{}, err
		}
		dc := d.toDomainContact(c)
		return provider.HandleFriendshipResult{Handled: true, Contact: &dc}, nil
	case domain.FriendshipActionReject:
		id := req.RequestID
		if id == "" {
			id = req.ContactID
		}
		err := d.transport.RejectContactRequest(ctx, id, ContactRequestVersionInput{ExpectedVersion: expectedVer})
		return provider.HandleFriendshipResult{Handled: err == nil}, err
	case domain.FriendshipActionRemove:
		err := d.transport.DeleteContact(ctx, req.ContactID)
		return provider.HandleFriendshipResult{Handled: err == nil}, err
	default:
		return provider.HandleFriendshipResult{}, domain.WrapError(domain.ErrInvalidArgument, "unsupported friendship action")
	}
}

// -----------------------------------------------------------------------------
// 4. RoomModerationPort
// -----------------------------------------------------------------------------

func (d *Driver) GetRoom(ctx context.Context, roomID string) (domain.Room, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Room{}, err
	}
	g, err := d.transport.GetGroup(ctx, roomID)
	if err != nil {
		return domain.Room{}, err
	}
	return d.toDomainRoom(g), nil
}

func (d *Driver) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	page, err := d.transport.ListGroupMembers(ctx, req.RoomID, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	members := make([]domain.RoomMember, len(page.Items))
	for i, m := range page.Items {
		members[i] = domain.RoomMember{
			MemberID:  firstNonEmpty(m.ID, m.Username),
			RoomID:    req.RoomID,
			Name:      firstNonEmpty(m.DisplayName, m.Nickname),
			RoomAlias: firstNonEmpty(m.RoomDisplayName, m.GroupAlias),
			AvatarURL: m.AvatarURL,
			Role:      m.Role,
			JoinedAt:  parseRFC3339Or(m.JoinedAt, time.Time{}),
		}
	}
	return provider.ListRoomMembersResult{Members: members, NextPageToken: page.NextCursor}, nil
}

func (d *Driver) AddRoomMembers(ctx context.Context, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	okIDs, failIDs, err := d.transport.AddGroupMembers(ctx, "", req.RoomID, GroupMembersRequest{
		Members: req.MemberIDs,
	})
	return provider.RoomMembersMutationResult{SucceededIDs: okIDs, FailedIDs: failIDs}, err
}

func (d *Driver) RemoveRoomMembers(ctx context.Context, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	okIDs, failIDs, err := d.transport.RemoveGroupMembers(ctx, "", req.RoomID, GroupMembersRequest{Members: req.MemberIDs})
	return provider.RoomMembersMutationResult{SucceededIDs: okIDs, FailedIDs: failIDs}, err
}

func (d *Driver) SetRoomTopic(ctx context.Context, roomID, topic string) (domain.Room, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Room{}, err
	}
	g, err := d.transport.UpdateGroup(ctx, roomID, UpdateGroupRequest{Name: &topic})
	if err != nil {
		return domain.Room{}, err
	}
	return d.toDomainRoom(g), nil
}

func (d *Driver) SetRoomAnnounce(ctx context.Context, roomID, announcement string) (domain.Room, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Room{}, err
	}
	g, err := d.transport.SetGroupAnnouncement(ctx, "", roomID, GroupAnnouncementRequest{Text: announcement})
	if err != nil {
		return domain.Room{}, err
	}
	return d.toDomainRoom(g), nil
}

func (d *Driver) RestrictMember(_ context.Context, _ provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "WeChat personal groups do not support member mute/ban restrictions; use RemoveRoomMembers to kick")
}

func (d *Driver) PinMessage(ctx context.Context, req provider.PinMessageRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	return d.transport.PinGroupMessage(ctx, req.TargetID, req.MessageID, req.Pinned)
}

// -----------------------------------------------------------------------------
// 5. PublishingPort (Moments)
// -----------------------------------------------------------------------------

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	content := MomentContent{Kind: "text", Text: req.Body}
	if len(req.Media) > 0 {
		if strings.HasPrefix(req.Media[0].MimeType, "video/") || req.Kind == domain.ContentKindVideo || req.Kind == domain.ContentKindShortVideo {
			data, fn, mt, err := d.resolveMediaBytes(ctx, req.Media[0])
			if err != nil {
				return domain.Publication{}, err
			}
			src, err := d.transport.UploadMedia(ctx, fn, mt, data)
			if err != nil {
				return domain.Publication{}, err
			}
			content = MomentContent{Kind: "video", Text: req.Body, Source: src.ID}
		} else {
			sources := make([]string, 0, len(req.Media))
			for _, ref := range req.Media {
				data, fn, mt, err := d.resolveMediaBytes(ctx, ref)
				if err != nil {
					return domain.Publication{}, err
				}
				src, err := d.transport.UploadMedia(ctx, fn, mt, data)
				if err != nil {
					return domain.Publication{}, err
				}
				sources = append(sources, src.ID)
			}
			content = MomentContent{Kind: "images", Text: req.Body, Sources: sources}
		}
	}
	m, err := d.transport.PostMoment(ctx, req.IdempotencyKey, MomentPostRequest{
		Content:    content,
		Visibility: req.Visibility,
	})
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toDomainPublication(m), nil
}

func (d *Driver) SaveDraft(_ context.Context, _ provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.WrapError(domain.ErrUnsupportedCapability, "WeChat Moments do not support remote drafts")
}

func (d *Driver) SchedulePublish(_ context.Context, _ provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.WrapError(domain.ErrUnsupportedCapability, "WeChat Moments do not support native scheduling")
}

func (d *Driver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	m, err := d.transport.GetMoment(ctx, publicationID, false)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toDomainPublication(m), nil
}

func (d *Driver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	id := req.RemoteID
	if id == "" {
		id = req.PublicationID
	}
	return d.transport.DeleteMoment(ctx, id)
}

// -----------------------------------------------------------------------------
// 6. EngagementPort (Moments)
// -----------------------------------------------------------------------------

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	m, err := d.transport.GetMoment(ctx, req.ContentID, false)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	comments := make([]domain.Comment, len(m.Comments))
	for i, c := range m.Comments {
		comments[i] = domain.Comment{
			CommentID:       c.ID,
			AccountID:       d.cfg.AccountID,
			Platform:        Platform,
			ContentID:       req.ContentID,
			ParentCommentID: c.ParentCommentID,
			AuthorID:        c.AuthorID,
			AuthorName:      c.AuthorName,
			Text:            c.Text,
			CreatedAt:       parseRFC3339Or(c.CreatedAt, time.Time{}),
		}
	}
	return provider.ListCommentsResult{Comments: comments}, nil
}

func (d *Driver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Comment{}, err
	}
	c, err := d.transport.AddMomentComment(ctx, req.IdempotencyKey, req.ContentID, MomentCommentBody{
		Text: req.Text, ReplyTo: req.ParentCommentID,
	})
	if err != nil {
		return domain.Comment{}, err
	}
	return domain.Comment{
		CommentID:       c.ID,
		AccountID:       d.cfg.AccountID,
		Platform:        Platform,
		ContentID:       req.ContentID,
		ParentCommentID: c.ParentCommentID,
		AuthorID:        c.AuthorID,
		AuthorName:      c.AuthorName,
		Text:            c.Text,
		CreatedAt:       parseRFC3339Or(c.CreatedAt, d.now().UTC()),
	}, nil
}

func (d *Driver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	return d.transport.DeleteMomentComment(ctx, req.ContentID, req.CommentID)
}

func (d *Driver) PinComment(_ context.Context, _ provider.PinCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, domain.WrapError(domain.ErrUnsupportedCapability, "WeChat Moments do not support pinning comments")
}

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	return d.transport.SetMomentLike(ctx, req.SubjectID, req.Active)
}

// -----------------------------------------------------------------------------
// 7. MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	data, fn, mt, err := d.resolveMediaBytes(ctx, req.Ref)
	if err != nil {
		return domain.MediaRef{}, err
	}
	src, err := d.transport.UploadMedia(ctx, fn, mt, data)
	if err != nil {
		return domain.MediaRef{}, err
	}
	return d.mediaRefForID(src.ID, src.URL, src.MimeType, src.Filename, src.SizeBytes), nil
}

func extractWeChatMediaID(ref domain.MediaRef) string {
	var id string
	if raw, ok := ref.Extras["wechat.media_id"].(string); ok && strings.TrimSpace(raw) != "" {
		id = strings.TrimSpace(raw)
	}
	u := strings.TrimSpace(ref.RemoteURL)
	if id == "" {
		if after, ok := strings.CutPrefix(u, "wechat://avatar/"); ok && after != "" {
			id = "native_avatar_" + after
		} else if after, ok := strings.CutPrefix(u, "https://agent-wechat.local/v1/media/"); ok {
			id = after
		} else if _, after, ok := strings.Cut(u, "/media/"); ok {
			seg, _, _ := strings.Cut(after, "/content")
			seg, _, _ = strings.Cut(seg, "?")
			if seg != "" {
				id = seg
			}
		} else {
			id = u
		}
	}
	if strings.HasPrefix(id, "native_msg_") && !strings.Contains(id, "?") {
		if q, ok := ref.Extras["wechat.image_quality"].(string); ok && strings.TrimSpace(q) != "" {
			id += "?quality=" + strings.ToLower(strings.TrimSpace(q))
		}
	}
	return id
}

func extractFloat64Extra(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	default:
		return 0, false
	}
}

func extractInt64Extra(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireOnline(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	mediaID := extractWeChatMediaID(ref)
	if mediaID == "" {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "media URL/ID is required for DownloadMedia")
	}
	rc, mt, fn, sz, err := d.transport.DownloadMedia(ctx, mediaID)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if mt == "" {
		mt = ref.MimeType
	}
	if fn == "" {
		fn = ref.Filename
	}
	if sz < 0 {
		sz = ref.SizeBytes
	}
	return rc, domain.BlobMeta{
		MimeType:  mt,
		Filename:  fn,
		SizeBytes: sz,
		AccountID: d.cfg.AccountID,
		CreatedAt: d.now().UTC(),
		Extras:    domain.Extras{"wechat.media_id": mediaID},
	}, nil
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref, nil
}
