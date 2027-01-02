package wechatpersonal

import (
	"context"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 1. AuthPort
// -----------------------------------------------------------------------------

func parseWeChatRefreshCount(state string) int {
	if idx := strings.LastIndex(state, "qr_refreshed_"); idx >= 0 {
		if n, err := strconv.Atoi(state[idx+len("qr_refreshed_"):]); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func (d *Driver) mapWeChatOp(ctx context.Context, op NativeOperation) domain.AuthChallenge {
	state := strings.ToLower(op.State)
	ch := domain.AuthChallenge{
		SessionID:    op.ID,
		AccountID:    d.Config().AccountID,
		Method:       domain.AuthMethodQR,
		RefreshCount: parseWeChatRefreshCount(state),
	}
	switch state {
	case "succeeded":
		ch.Kind = domain.AuthStepKindCompleted
		ch.Prompt = "WeChat QR login completed"
		d.markOnline()
	case "failed", "expired":
		ch.Kind = domain.AuthStepKindFailed
		ch.ErrorMessage = op.Message
	case "canceled":
		ch.Kind = domain.AuthStepKindCanceled
		ch.ErrorMessage = op.Message
	default:
		if strings.Contains(state, "qr") {
			ch.Kind = domain.AuthStepKindQRCode
			ch.Prompt = "Scan QR code with WeChat to log in"
			ch.QRCodeURL = op.QRURL
			ch.QRCodePNG, _ = d.transport.GetOperationQR(ctx, op.ID)
			ch.ExpiresAt = d.Now().Add(2 * time.Minute)
		} else {
			ch.Kind = domain.AuthStepKindConfirmDevice
			ch.Prompt = "Waiting for confirmation on phone"
			ch.QRCodeURL = op.QRURL
		}
	}
	return ch
}

func (d *Driver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	method, err := provider.ResolveAuthMethod(d.Descriptor().AuthMethods, req.Method)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	op, err := d.transport.StartLogin(ctx, LoginRequest{Strategy: string(method), Params: req.Params})
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	d.mu.Lock()
	d.lastAuthSession = op.ID
	d.mu.Unlock()

	interval := d.authPollInterval()
	if req.Params != nil {
		interval, _ = providerkit.ParseQRParams(int(interval/time.Millisecond), nil, req.Params)
	}
	initial := d.mapWeChatOp(ctx, op)
	initial.PollInterval = interval
	// Outer AuthSessionManager uses MaxRefreshes=0 because NativeTransport owns MMTLS ECDH QR refresh.
	return d.authMgr.StartPolled(initial, providerkit.AuthPollConfig{
		Interval:     interval,
		MaxRefreshes: 0,
		PollFunc: func(pCtx context.Context, _ domain.AuthChallenge) (providerkit.AuthPollOutcome, error) {
			nextOp, pollErr := d.transport.GetOperation(pCtx, op.ID)
			if pollErr != nil {
				return providerkit.AuthPollOutcome{}, pollErr
			}
			return providerkit.AuthPollOutcome{
				Challenge: d.mapWeChatOp(pCtx, nextOp),
			}, nil
		},
	}), nil
}

func (d *Driver) GetAuth(ctx context.Context, sessionID string) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	return d.authMgr.Get(ctx, sessionID)
}

func (d *Driver) SubmitAuth(_ context.Context, _ domain.AuthSubmission) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{}, domain.WrapError(domain.ErrUnsupportedCapability, "wechat.personal uses QR login; poll status with GetAuth or WatchAuth")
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
	target := sessionID
	if target == "" {
		d.mu.RLock()
		target = d.lastAuthSession
		d.mu.RUnlock()
	}
	d.transport.cancelOperation(target)
	return nil
}

func (d *Driver) Logout(ctx context.Context) error {
	if err := d.RequireStarted(); err != nil {
		return err
	}
	d.authMgr.Reset()
	if err := d.transport.Logout(ctx, ""); err != nil {
		return err
	}
	d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "logged out")
	return nil
}

func (d *Driver) SessionState(_ context.Context) (provider.SessionState, error) {
	return provider.SessionState{}, nil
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
		v, err := d.transport.GetOwnProfile(ctx, req.Refresh)
		if err != nil {
			return domain.Entity{}, err
		}
		return d.toSelfEntity(v), nil
	case domain.SubjectUser:
		c, err := d.transport.GetContact(ctx, req.Subject.ID)
		if err != nil {
			return domain.Entity{}, err
		}
		return d.toUserEntity(c), nil
	case domain.SubjectRoom:
		g, err := d.transport.GetGroup(ctx, req.Subject.ID)
		if err != nil {
			return domain.Entity{}, err
		}
		ent := d.toRoomEntity(g)
		if req.IncludeQRCode {
			qr, err := d.transport.GetGroupQRCode(ctx, req.Subject.ID)
			if err != nil {
				return domain.Entity{}, err
			}
			ent.QRCode = &domain.QRCode{
				Subject: req.Subject,
				URL:     qr.URL,
				PNG:     qr.Image,
			}
		}
		return ent, nil
	case domain.SubjectConversation:
		page, err := d.transport.ListThreads(ctx, req.Subject.ID, 50, "")
		if err != nil {
			return domain.Entity{}, err
		}
		for _, th := range page.Items {
			if firstNonEmpty(th.ID, th.PeerID) == req.Subject.ID {
				return d.toConversationEntity(th), nil
			}
		}
		return domain.Entity{}, domain.WrapError(domain.ErrNotFound, "conversation not found: "+req.Subject.ID)
	default:
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Subject.Kind))
	}
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	switch req.Kind {
	case domain.SubjectSelf:
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject(), Extras: req.Extras})
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
	case domain.SubjectUser:
		var (
			page NativePage[NativeContact]
			err  error
		)
		if req.IncludeRemote {
			page, err = d.transport.SearchContacts(ctx, ContactSearchRequest{
				Query: req.Query, Limit: req.PageSize, Cursor: req.PageToken,
			})
		} else {
			page, err = d.transport.ListContacts(ctx, req.Query, req.PageSize, req.PageToken)
		}
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		entities := make([]domain.Entity, len(page.Items))
		for i, c := range page.Items {
			entities[i] = d.toUserEntity(c)
		}
		return provider.ListEntitiesResult{Entities: entities, NextPageToken: page.NextCursor}, nil
	case domain.SubjectConversation, domain.SubjectRoom, domain.SubjectUnspecified:
		page, err := d.transport.ListThreads(ctx, req.Query, req.PageSize, req.PageToken)
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		entities := make([]domain.Entity, 0, len(page.Items))
		for _, th := range page.Items {
			ent := d.toConversationEntity(th)
			if req.Kind == domain.SubjectRoom && ent.Subject.Kind != domain.SubjectRoom {
				continue
			}
			entities = append(entities, ent)
		}
		return provider.ListEntitiesResult{Entities: entities, NextPageToken: page.NextCursor}, nil
	default:
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Kind))
	}
}

func (d *Driver) UpdateEntity(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Entity{}, err
	}
	switch req.Subject.Kind {
	case domain.SubjectUser:
		patch := ContactPatchRequest{
			Remark:          req.Alias,
			Description:     req.Bio,
			Blocked:         req.Blocked,
			Starred:         req.Starred,
			ExpectedVersion: req.ExpectedVersion,
		}
		if req.ChatsOnly != nil || req.HideMyFeed != nil || req.HideTheirFeed != nil {
			privacy := &NativeContactPrivacySettings{}
			if req.ChatsOnly != nil {
				privacy.ChatsOnly = *req.ChatsOnly
			}
			if req.HideMyFeed != nil {
				privacy.HideMyPosts = *req.HideMyFeed
			}
			if req.HideTheirFeed != nil {
				privacy.HideTheirPosts = *req.HideTheirFeed
			}
			patch.Privacy = privacy
		}
		var curLabels []int64
		if cur, err := d.transport.GetContact(ctx, req.Subject.ID); err == nil {
			if patch.ExpectedVersion == "" {
				patch.ExpectedVersion = firstNonEmpty(cur.PrivacyVersion, cur.Version)
			}
			curLabels = append(curLabels, cur.LabelIDs...)
		}
		if req.Extras != nil {
			changedLabels := false
			labelSet := make(map[int64]bool, len(curLabels))
			for _, id := range curLabels {
				labelSet[id] = true
			}
			if names := stringSliceExtra(req.Extras["wechat.label_names"]); len(names) > 0 {
				autoCreate, _ := req.Extras["wechat.auto_create_labels"].(bool)
				labels, err := d.resolveLabelIDsByName(ctx, names, autoCreate)
				if err != nil {
					return domain.Entity{}, err
				}
				for _, id := range labels {
					labelSet[id] = true
				}
				changedLabels = true
			}
			if rem := int64SliceExtra(req.Extras["wechat.remove_label_ids"]); len(rem) > 0 {
				for _, id := range rem {
					delete(labelSet, id)
				}
				changedLabels = true
			}
			if changedLabels {
				merged := make([]int64, 0, len(labelSet))
				for id := range labelSet {
					merged = append(merged, id)
				}
				patch.LabelIDs = merged
			}
		}
		c, err := d.transport.UpdateContact(ctx, req.Subject.ID, patch)
		if err != nil {
			return domain.Entity{}, err
		}
		return d.toUserEntity(c), nil
	case domain.SubjectRoom:
		var latest NativeGroup
		var err error
		updated := false
		if req.Topic != nil {
			latest, err = d.transport.UpdateGroup(ctx, req.Subject.ID, UpdateGroupRequest{Name: req.Topic})
			if err != nil {
				return domain.Entity{}, err
			}
			updated = true
		}
		if req.Announcement != nil {
			latest, err = d.transport.SetGroupAnnouncement(ctx, "", req.Subject.ID, GroupAnnouncementRequest{Text: *req.Announcement})
			if err != nil {
				return domain.Entity{}, err
			}
			updated = true
		}
		if !updated {
			return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "topic or announcement is required for room update")
		}
		return d.toRoomEntity(latest), nil
	default:
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "UpdateEntity unsupported for kind: "+string(req.Subject.Kind))
	}
}

func (d *Driver) resolveLabelIDsByName(ctx context.Context, names []string, autoCreate bool) ([]int64, error) {
	list, err := d.transport.ListContactLabels(ctx)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]int64, len(list.Items))
	for _, l := range list.Items {
		byName[strings.ToLower(strings.TrimSpace(l.Name))] = l.ID
	}
	var ids []int64
	for _, name := range names {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			continue
		}
		if id, ok := byName[key]; ok {
			ids = append(ids, id)
			continue
		}
		if !autoCreate {
			return nil, domain.WrapError(domain.ErrNotFound, "contact label not found: "+name)
		}
		created, err := d.transport.CreateContactLabel(ctx, name)
		if err != nil {
			return nil, err
		}
		byName[key] = created.ID
		ids = append(ids, created.ID)
	}
	return ids, nil
}

func (d *Driver) SyncEntities(ctx context.Context, _ provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	if _, err := d.transport.Sync(ctx); err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	contacts, _ := d.transport.ListContacts(ctx, "", 0, "")
	threads, _ := d.transport.ListThreads(ctx, "", 0, "")
	return provider.SyncEntitiesResult{
		Counts: map[domain.SubjectKind]int32{
			domain.SubjectUser:         int32(len(contacts.Items)),
			domain.SubjectConversation: int32(len(threads.Items)),
		},
		SyncedAt: d.Now(),
	}, nil
}

// -----------------------------------------------------------------------------
// 3. RelationPort
// -----------------------------------------------------------------------------

func (d *Driver) ListRelations(ctx context.Context, req provider.ListRelationsRequest) (provider.ListRelationsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListRelationsResult{}, err
	}
	switch req.Kind {
	case domain.RelationKindFriendRequest, domain.RelationKindUnspecified:
		page, err := d.transport.ListContactRequests(ctx, req.Direction, req.ActionableOnly, req.Query, req.PageSize, req.PageToken)
		if err != nil {
			return provider.ListRelationsResult{}, err
		}
		edges := make([]domain.RelationEdge, len(page.Items))
		for i, r := range page.Items {
			edges[i] = domain.RelationEdge{
				EdgeID:    r.ID,
				AccountID: d.Config().AccountID,
				Platform:  Platform,
				Target:    domain.UserSubject(r.PeerID),
				Kind:      domain.RelationKindFriendRequest,
				Direction: firstNonEmpty(r.Direction, "incoming"),
				State:     r.State,
				Greeting:  r.Greeting,
				Version:   r.Version,
				UpdatedAt: parseRFC3339Or(r.UpdatedAt, time.Time{}),
			}
		}
		return provider.ListRelationsResult{Edges: edges, NextPageToken: page.NextCursor}, nil
	case domain.RelationKindFriend:
		page, err := d.transport.ListContacts(ctx, req.Query, req.PageSize, req.PageToken)
		if err != nil {
			return provider.ListRelationsResult{}, err
		}
		edges := make([]domain.RelationEdge, 0, len(page.Items))
		for _, c := range page.Items {
			ent := d.toUserEntity(c)
			edges = append(edges, domain.RelationEdge{
				EdgeID:    ent.Subject.ID,
				AccountID: d.Config().AccountID,
				Platform:  Platform,
				Target:    ent.Subject,
				Kind:      domain.RelationKindFriend,
				State:     "accepted",
				Entity:    &ent,
				UpdatedAt: ent.UpdatedAt,
			})
		}
		return provider.ListRelationsResult{Edges: edges, NextPageToken: page.NextCursor}, nil
	default:
		return provider.ListRelationsResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported relation kind: "+string(req.Kind))
	}
}

func (d *Driver) ActRelation(ctx context.Context, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ActRelationResult{}, err
	}
	expectedVer := ""
	if v, ok := req.Extras["wechat.expected_version"].(string); ok {
		expectedVer = v
	}
	switch req.Action {
	case domain.RelationActionRequest:
		if req.Target.ID == "" {
			return provider.ActRelationResult{}, domain.WrapError(domain.ErrInvalidArgument, "target id is required for friend request")
		}
		_, err := d.transport.CreateContactRequest(ctx, req.IdempotencyKey, CreateContactRequestInput{
			RecipientRef: req.Target.ID,
			Message:      req.Greeting,
		})
		return provider.ActRelationResult{Handled: err == nil}, err
	case domain.RelationActionAccept:
		id := firstNonEmpty(req.RequestID, req.Target.ID)
		c, err := d.transport.AcceptContactRequest(ctx, req.IdempotencyKey, id, ContactRequestVersionInput{ExpectedVersion: expectedVer})
		if err != nil {
			return provider.ActRelationResult{}, err
		}
		ent := d.toUserEntity(c)
		return provider.ActRelationResult{Handled: true, Entity: &ent}, nil
	default:
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported relation action in native mode: "+string(req.Action))
	}
}

// -----------------------------------------------------------------------------
// 4. RoomPort
// -----------------------------------------------------------------------------

func (d *Driver) CreateRoom(ctx context.Context, req provider.CreateRoomRequest) (domain.Entity, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Entity{}, err
	}
	g, err := d.transport.CreateGroup(ctx, req.IdempotencyKey, CreateGroupRequest{
		Name:    req.Topic,
		Members: req.MemberIDs,
	})
	if err != nil {
		return domain.Entity{}, err
	}
	return d.toRoomEntity(g), nil
}

func (d *Driver) LeaveRoom(ctx context.Context, req provider.LeaveRoomRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	return d.transport.LeaveGroup(ctx, req.IdempotencyKey, req.Room.ID)
}

func (d *Driver) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	page, err := d.transport.ListGroupMembers(ctx, req.Room.ID, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	members := make([]domain.RoomMember, len(page.Items))
	for i, m := range page.Items {
		members[i] = domain.RoomMember{
			MemberID:  firstNonEmpty(m.ID, m.Username),
			RoomID:    req.Room.ID,
			Name:      firstNonEmpty(m.DisplayName, m.Nickname),
			RoomAlias: firstNonEmpty(m.RoomDisplayName, m.GroupAlias),
			AvatarURL: m.AvatarURL,
			Role:      m.Role,
			JoinedAt:  parseRFC3339Or(m.JoinedAt, time.Time{}),
		}
	}
	return provider.ListRoomMembersResult{Members: members, NextPageToken: page.NextCursor}, nil
}

func (d *Driver) MutateRoomMembers(ctx context.Context, req provider.MutateRoomMembersRequest) (provider.MutateRoomMembersResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.MutateRoomMembersResult{}, err
	}
	switch req.Action {
	case domain.MemberMutationAdd:
		okIDs, failIDs, err := d.transport.AddGroupMembers(ctx, req.IdempotencyKey, req.Room.ID, GroupMembersRequest{Members: req.MemberIDs})
		return provider.MutateRoomMembersResult{SucceededIDs: okIDs, FailedIDs: failIDs}, err
	case domain.MemberMutationRemove:
		okIDs, failIDs, err := d.transport.RemoveGroupMembers(ctx, req.IdempotencyKey, req.Room.ID, GroupMembersRequest{Members: req.MemberIDs})
		return provider.MutateRoomMembersResult{SucceededIDs: okIDs, FailedIDs: failIDs}, err
	default:
		return provider.MutateRoomMembersResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported room member mutation: "+string(req.Action))
	}
}

func (d *Driver) RestrictRoomMember(context.Context, provider.RestrictRoomMemberRequest) (provider.RestrictRoomMemberResult, error) {
	return provider.RestrictRoomMemberResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "WeChat personal groups do not support mute/ban restrictions; use MutateRoomMembers(remove) to kick")
}

// -----------------------------------------------------------------------------
// 5. MessagingPort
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
		if media[0].ProviderMediaID != "" {
			intent.SourceID = media[0].ProviderMediaID
		} else {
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
	}
	return intent, nil
}

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	if strings.TrimSpace(req.Target.ID) == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target id is required")
	}
	intent, err := d.buildSendIntent(ctx, req.Target.ID, req.ReplyToMessageID, req.Kind, req.Text, req.Media, req.MentionIDs, req.Extras)
	if err != nil {
		return domain.Message{}, err
	}
	nm, err := d.transport.SendMessage(ctx, req.IdempotencyKey, intent)
	if err != nil {
		return domain.Message{}, err
	}
	return d.toDomainMessage(nm), nil
}

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	var (
		page NativePage[NativeMessage]
		err  error
	)
	if strings.TrimSpace(req.Query) != "" {
		page, err = d.transport.SearchMessages(ctx, req.Target.ID, req.Query, req.PageSize, req.PageToken)
	} else {
		page, err = d.transport.ListMessages(ctx, req.Target.ID, req.BeforeMessageID, req.AfterMessageID, req.PageSize, req.PageToken)
	}
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	msgs := make([]domain.Message, len(page.Items))
	for i, nm := range page.Items {
		msgs[i] = d.toDomainMessage(nm)
	}
	return provider.ListMessagesResult{Messages: msgs, NextPageToken: page.NextCursor}, nil
}

func (d *Driver) EditMessage(context.Context, provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, domain.WrapError(domain.ErrUnsupportedCapability, "WeChat personal protocol does not support editing sent messages")
}

func (d *Driver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	if len(req.Destinations) == 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "destinations must not be empty")
	}
	mode := "separate"
	if m, ok := req.Extras["wechat.forward_mode"].(string); ok && (m == "separate" || m == "combine") {
		mode = m
	}
	var out []domain.Message
	for i, dst := range req.Destinations {
		idem := req.IdempotencyKey
		if idem != "" && len(req.Destinations) > 1 {
			idem = idem + "-" + strconv.Itoa(i)
		}
		nms, err := d.transport.ForwardMessages(ctx, idem, ForwardRequest{
			Destination:    dst.ID,
			MessageIDs:     []string{req.Message.ID},
			SourceThreadID: req.Message.ContainerID,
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

func (d *Driver) SetConversationState(context.Context, provider.SetConversationStateRequest) error {
	return domain.WrapError(domain.ErrUnsupportedCapability, "typing indicators and read receipts are not supported in pure-Go native mode")
}

// -----------------------------------------------------------------------------
// 6. InteractionPort
// -----------------------------------------------------------------------------

func (d *Driver) SetReaction(context.Context, provider.SetReactionRequest) (bool, error) {
	return false, domain.WrapError(domain.ErrUnsupportedCapability, "reactions are not supported in pure-Go native mode")
}

func (d *Driver) SetPinned(context.Context, provider.SetPinnedRequest) (bool, error) {
	return false, domain.WrapError(domain.ErrUnsupportedCapability, "pinning is not supported in pure-Go native mode")
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	if req.Subject.Kind != domain.SubjectMessage {
		return domain.WrapError(domain.ErrUnsupportedCapability, "only message recall is supported in pure-Go native mode")
	}
	return d.transport.RecallMessage(ctx, "", req.Subject.ID)
}

// -----------------------------------------------------------------------------
// 7. TaxonomyPort (Contact Labels)
// -----------------------------------------------------------------------------

func (d *Driver) ListTags(ctx context.Context, scope domain.TagScope) ([]domain.Tag, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	if scope != domain.TagScopeContact && scope != domain.TagScopeUnspecified {
		return nil, domain.WrapError(domain.ErrUnsupportedCapability, "only contact labels are supported in pure-Go native mode")
	}
	res, err := d.transport.ListContactLabels(ctx)
	if err != nil {
		return nil, err
	}
	tags := make([]domain.Tag, len(res.Items))
	for i, l := range res.Items {
		tags[i] = domain.Tag{
			Scope: domain.TagScopeContact,
			TagID: strconv.FormatInt(l.ID, 10),
			Name:  l.Name,
		}
	}
	return tags, nil
}

func (d *Driver) CreateTag(ctx context.Context, req provider.CreateTagRequest) (domain.Tag, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Tag{}, err
	}
	if req.Scope != domain.TagScopeContact && req.Scope != domain.TagScopeUnspecified {
		return domain.Tag{}, domain.WrapError(domain.ErrUnsupportedCapability, "only contact labels are supported in pure-Go native mode")
	}
	l, err := d.transport.CreateContactLabel(ctx, req.Name)
	if err != nil {
		return domain.Tag{}, err
	}
	return domain.Tag{Scope: domain.TagScopeContact, TagID: strconv.FormatInt(l.ID, 10), Name: l.Name}, nil
}

func (d *Driver) DeleteTag(ctx context.Context, req provider.DeleteTagRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	if req.Scope != domain.TagScopeContact && req.Scope != domain.TagScopeUnspecified {
		return domain.WrapError(domain.ErrUnsupportedCapability, "only contact labels are supported in pure-Go native mode")
	}
	id, err := strconv.ParseInt(strings.TrimSpace(req.TagID), 10, 64)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, "invalid numeric contact label id: "+req.TagID)
	}
	return d.transport.DeleteContactLabel(ctx, id)
}

func (d *Driver) AssignTags(ctx context.Context, req provider.AssignTagsRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	if req.Scope != domain.TagScopeContact && req.Scope != domain.TagScopeUnspecified {
		return domain.WrapError(domain.ErrUnsupportedCapability, "only contact labels are supported in pure-Go native mode")
	}
	if req.Subject.Kind != domain.SubjectUser {
		return domain.WrapError(domain.ErrInvalidArgument, "contact label assignment requires a user subject")
	}
	var ids []int64
	for _, raw := range req.TagIDs {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, "invalid numeric contact label id: "+raw)
		}
		ids = append(ids, id)
	}
	cur, err := d.transport.GetContact(ctx, req.Subject.ID)
	if err != nil {
		return err
	}
	merged := ids
	if !req.Replace {
		seen := make(map[int64]bool, len(cur.LabelIDs)+len(ids))
		merged = make([]int64, 0, len(cur.LabelIDs)+len(ids))
		for _, id := range cur.LabelIDs {
			if !seen[id] {
				seen[id] = true
				merged = append(merged, id)
			}
		}
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				merged = append(merged, id)
			}
		}
	}
	if merged == nil {
		merged = []int64{}
	}
	patch := ContactPatchRequest{
		LabelIDs:        merged,
		ExpectedVersion: firstNonEmpty(cur.PrivacyVersion, cur.Version),
	}
	_, err = d.transport.UpdateContact(ctx, req.Subject.ID, patch)
	return err
}

// -----------------------------------------------------------------------------
// 8. MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	var (
		data []byte
		fn   string
		mt   string
		err  error
	)
	if req.Reader != nil {
		data, err = readBoundedBody(req.Reader, d.maxMediaReadLimit())
		fn = firstNonEmpty(req.Meta.Filename, req.Ref.Filename)
		mt = firstNonEmpty(req.Meta.MimeType, req.Ref.MimeType)
	} else {
		data, fn, mt, err = d.resolveMediaBytes(ctx, req.Ref)
	}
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
	if ref.ProviderMediaID != "" {
		id = strings.TrimSpace(ref.ProviderMediaID)
	}
	if id == "" {
		if raw, ok := ref.Extras["wechat.media_id"].(string); ok && strings.TrimSpace(raw) != "" {
			id = strings.TrimSpace(raw)
		}
	}
	u := strings.TrimSpace(ref.RemoteURL)
	if id == "" {
		if after, ok := strings.CutPrefix(u, "wechat://avatar/"); ok && after != "" {
			id = "native_avatar_" + after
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
		AccountID: d.Config().AccountID,
		CreatedAt: d.Now(),
		Extras:    domain.Extras{"wechat.media_id": mediaID},
	}, nil
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref, nil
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
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return parsed, true
		}
		return 0, false
	default:
		return 0, false
	}
}

func stringSliceExtra(v any) []string {
	switch list := v.(type) {
	case []string:
		return list
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func int64SliceExtra(v any) []int64 {
	switch list := v.(type) {
	case []int64:
		return list
	case []string:
		out := make([]int64, 0, len(list))
		for _, item := range list {
			if n, ok := extractInt64Extra(item); ok {
				out = append(out, n)
			}
		}
		return out
	case []any:
		out := make([]int64, 0, len(list))
		for _, item := range list {
			if n, ok := extractInt64Extra(item); ok {
				out = append(out, n)
			}
		}
		return out
	default:
		return nil
	}
}
