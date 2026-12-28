package wechatpersonal

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 10. ProfilePort
// -----------------------------------------------------------------------------

func (d *Driver) toDomainOwnProfile(p OwnProfileView, qrPNG []byte) domain.OwnProfile {
	handle := ""
	if p.Alias != nil {
		handle = *p.Alias
	}
	extras := domain.Extras{}
	if p.PatSuffixVersion > 0 {
		extras["wechat.pat_suffix_version"] = p.PatSuffixVersion
	}
	if p.AvatarRevision != nil {
		extras["wechat.avatar_revision"] = *p.AvatarRevision
	}
	if p.Cover != nil && p.Cover.Revision != nil {
		extras["wechat.cover_revision"] = *p.Cover.Revision
	}
	avatarURL := ""
	if p.AvatarAvailable {
		avatarURL = "wechat://profile/avatar"
	}
	coverURL := ""
	if p.Cover != nil && p.Cover.Available {
		coverURL = "wechat://profile/cover"
	}
	return domain.OwnProfile{
		AccountID:   d.cfg.AccountID,
		Platform:    Platform,
		UserID:      p.Username,
		Handle:      handle,
		DisplayName: p.Nickname,
		AvatarURL:   avatarURL,
		CoverURL:    coverURL,
		Bio:         p.Signature,
		Gender:      p.Gender,
		Country:     p.Region.Country,
		Province:    p.Region.Province,
		City:        p.Region.City,
		PatSuffix:   p.PatSuffix,
		QRCodePNG:   qrPNG,
		SyncedAt:    parseRFC3339Or(p.SyncedAt, time.Time{}),
		Extras:      extras,
	}
}

func (d *Driver) GetOwnProfile(ctx context.Context, req provider.GetOwnProfileRequest) (domain.OwnProfile, error) {
	if err := d.requireOnline(); err != nil {
		return domain.OwnProfile{}, err
	}
	p, err := d.transport.GetOwnProfile(ctx, req.Refresh)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	var qrPNG []byte
	if req.IncludeQRCode {
		qrPNG, _ = d.transport.GetProfileQRCode(ctx)
	}
	return d.toDomainOwnProfile(p, qrPNG), nil
}

func (d *Driver) UpdateOwnProfile(ctx context.Context, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	if err := d.requireOnline(); err != nil {
		return domain.OwnProfile{}, err
	}
	if req.Avatar != nil {
		data, _, mt, err := d.resolveMediaBytes(ctx, *req.Avatar)
		if err != nil {
			return domain.OwnProfile{}, err
		}
		if err := d.transport.UploadProfileAvatar(ctx, mt, data); err != nil {
			return domain.OwnProfile{}, err
		}
	}
	if req.Cover != nil {
		data, _, mt, err := d.resolveMediaBytes(ctx, *req.Cover)
		if err != nil {
			return domain.OwnProfile{}, err
		}
		if err := d.transport.UploadProfileCover(ctx, mt, data); err != nil {
			return domain.OwnProfile{}, err
		}
	}
	patch := OwnProfilePatchInput{
		Nickname:  req.DisplayName,
		Gender:    req.Gender,
		Signature: req.Bio,
		PatSuffix: req.PatSuffix,
	}
	if req.Country != nil || req.Province != nil || req.City != nil {
		reg := OwnProfileRegion{}
		if req.Country == nil || req.Province == nil || req.City == nil {
			if cur, err := d.transport.GetOwnProfile(ctx, false); err == nil {
				reg = cur.Region
			}
		}
		if req.Country != nil {
			reg.Country = *req.Country
		}
		if req.Province != nil {
			reg.Province = *req.Province
		}
		if req.City != nil {
			reg.City = *req.City
		}
		patch.Region = &reg
	}
	p, err := d.transport.UpdateOwnProfile(ctx, patch)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	return d.toDomainOwnProfile(p, nil), nil
}

func normalizeTextStatusVisibility(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all", "everyone":
		return "everyone"
	case "only_me", "visible_to", "hidden_from":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func (d *Driver) toDomainTextStatus(st *OwnTextStatus) domain.TextStatus {
	if st == nil {
		return domain.TextStatus{AccountID: d.cfg.AccountID, Active: false}
	}
	vis := st.Visibility.Kind
	if vis == "" {
		vis = "everyone"
	}
	return domain.TextStatus{
		AccountID:          d.cfg.AccountID,
		StatusID:           st.StatusID,
		Active:             true,
		IconID:             st.IconID,
		IconLabel:          st.IconLabel,
		Text:               st.Text,
		Visibility:         vis,
		VisibilityUsers:    st.Visibility.Users,
		VisibilityLabelIDs: st.Visibility.LabelIDs,
		CreatedAt:          parseRFC3339Or(st.CreatedAt, time.Time{}),
		ExpiresAt:          parseRFC3339Or(st.ExpiresAt, time.Time{}),
	}
}

func (d *Driver) GetTextStatus(ctx context.Context) (domain.TextStatus, error) {
	if err := d.requireOnline(); err != nil {
		return domain.TextStatus{}, err
	}
	view, err := d.transport.GetTextStatus(ctx)
	if err != nil {
		return domain.TextStatus{}, err
	}
	return d.toDomainTextStatus(view.Status), nil
}

func (d *Driver) SetTextStatus(ctx context.Context, req provider.SetTextStatusRequest) (domain.TextStatus, error) {
	if err := d.requireOnline(); err != nil {
		return domain.TextStatus{}, err
	}
	st, err := d.transport.SetTextStatus(ctx, req.IdempotencyKey, SetOwnTextStatusInput{
		IconID:    req.IconID,
		IconLabel: req.IconLabel,
		Text:      req.Text,
		Visibility: TextStatusVisibility{
			Kind:     normalizeTextStatusVisibility(req.Visibility),
			Users:    req.VisibilityUsers,
			LabelIDs: req.VisibilityLabelIDs,
		},
	})
	if err != nil {
		return domain.TextStatus{}, err
	}
	return d.toDomainTextStatus(&st), nil
}

func (d *Driver) ClearTextStatus(ctx context.Context) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	_, err := d.transport.ClearTextStatus(ctx)
	return err
}

func (d *Driver) SetTyping(ctx context.Context, req provider.SetTypingRequest) (provider.SetTypingResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SetTypingResult{}, err
	}
	if strings.TrimSpace(req.TargetID) == "" {
		return provider.SetTypingResult{}, domain.WrapError(domain.ErrInvalidArgument, "target_id is required")
	}
	mode := string(req.Mode)
	if mode == "" {
		mode = string(domain.TypingModeTyping)
	}
	res, err := d.transport.SetTyping(ctx, req.TargetID, TypingSendRequest{Active: req.Active, Mode: mode})
	if err != nil {
		return provider.SetTypingResult{}, err
	}
	return provider.SetTypingResult{
		TargetID:  res.ThreadID,
		Active:    res.Active,
		Mode:      domain.TypingMode(res.Mode),
		Delivered: res.Delivered,
		Status:    res.Status,
	}, nil
}

// -----------------------------------------------------------------------------
// 11. ConversationPort
// -----------------------------------------------------------------------------

func (d *Driver) SearchMessages(ctx context.Context, req provider.SearchMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	page, err := d.transport.SearchMessages(ctx, req.TargetID, req.Query, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	msgs := make([]domain.Message, len(page.Items))
	for i, nm := range page.Items {
		msgs[i] = d.toDomainMessage(nm)
	}
	return provider.ListMessagesResult{Messages: msgs, NextPageToken: page.NextCursor}, nil
}

func (d *Driver) TranslateMessage(ctx context.Context, req provider.TranslateMessageRequest) (domain.MessageTranslation, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MessageTranslation{}, err
	}
	if req.Clear {
		if err := d.transport.ClearMessageTranslation(ctx, req.MessageID); err != nil {
			return domain.MessageTranslation{}, err
		}
		return domain.MessageTranslation{MessageID: req.MessageID}, nil
	}
	tr, err := d.transport.TranslateMessage(ctx, req.MessageID, MessageTranslationRequest{To: req.TargetLanguage})
	if err != nil {
		return domain.MessageTranslation{}, err
	}
	return domain.MessageTranslation{
		MessageID:      firstNonEmpty(tr.MessageID, req.MessageID),
		Provider:       tr.Provider,
		TargetLanguage: tr.To,
		Text:           tr.Text,
	}, nil
}

func (d *Driver) TranscribeMessage(ctx context.Context, req provider.TranscribeMessageRequest) (domain.MessageTranscript, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MessageTranscript{}, err
	}
	ts, err := d.transport.TranscribeMessage(ctx, req.MessageID)
	if err != nil {
		return domain.MessageTranscript{}, err
	}
	return domain.MessageTranscript{
		MessageID: firstNonEmpty(ts.MessageID, req.MessageID),
		Provider:  ts.Provider,
		Status:    ts.Status,
		Text:      ts.Text,
	}, nil
}

func (d *Driver) SetTargetSettings(ctx context.Context, req provider.SetTargetSettingsRequest) (domain.Target, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Target{}, err
	}
	var last NativeThread
	last.ID = req.TargetID
	if req.Muted != nil {
		th, err := d.transport.SetThreadNotifications(ctx, req.TargetID, ThreadNotificationsRequest{Muted: *req.Muted})
		if err != nil {
			return domain.Target{}, err
		}
		last = th
	}
	if req.Pinned != nil {
		th, err := d.transport.SetThreadPin(ctx, req.TargetID, ThreadPinRequest{Pinned: *req.Pinned})
		if err != nil {
			return domain.Target{}, err
		}
		last = th
	}
	if req.Folded != nil {
		th, err := d.transport.SetThreadFold(ctx, req.TargetID, ThreadFoldRequest{Folded: *req.Folded})
		if err != nil {
			return domain.Target{}, err
		}
		last = th
	}
	if req.MarkUnread != nil {
		th, err := d.transport.SetThreadUnreadMark(ctx, req.TargetID, ThreadUnreadMarkRequest{MarkedUnread: *req.MarkUnread})
		if err != nil {
			return domain.Target{}, err
		}
		last = th
	}
	if last.ID == "" {
		last.ID = req.TargetID
	}
	return d.toDomainTarget(last), nil
}

func (d *Driver) CreateRoom(ctx context.Context, req provider.CreateRoomRequest) (domain.Room, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Room{}, err
	}
	g, err := d.transport.CreateGroup(ctx, req.IdempotencyKey, CreateGroupRequest{
		Members: req.MemberIDs, Name: req.Topic,
	})
	if err != nil {
		return domain.Room{}, err
	}
	return d.toDomainRoom(g), nil
}

func (d *Driver) LeaveRoom(ctx context.Context, req provider.LeaveRoomRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	return d.transport.LeaveGroup(ctx, req.IdempotencyKey, req.RoomID)
}

func (d *Driver) UpdateRoomSettings(ctx context.Context, req provider.UpdateRoomSettingsRequest) (domain.Room, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Room{}, err
	}
	var last NativeGroup
	var err error
	if req.Remark != nil || req.SavedToContacts != nil {
		last, err = d.transport.UpdateGroup(ctx, req.RoomID, UpdateGroupRequest{
			Remark: req.Remark, SavedToContacts: req.SavedToContacts,
		})
		if err != nil {
			return domain.Room{}, err
		}
	}
	if req.JoinApproval != nil {
		last, err = d.transport.SetGroupJoinApproval(ctx, req.RoomID, GroupJoinApprovalRequest{Required: *req.JoinApproval})
		if err != nil {
			return domain.Room{}, err
		}
	}
	if req.MyDisplayName != nil {
		last, err = d.transport.SetGroupMyName(ctx, req.RoomID, GroupMyNameRequest{DisplayName: *req.MyDisplayName})
		if err != nil {
			return domain.Room{}, err
		}
	}
	for _, adm := range req.AddAdminIDs {
		if err := d.transport.SetGroupAdmin(ctx, req.RoomID, adm, true); err != nil {
			return domain.Room{}, err
		}
	}
	for _, adm := range req.RemoveAdminIDs {
		if err := d.transport.SetGroupAdmin(ctx, req.RoomID, adm, false); err != nil {
			return domain.Room{}, err
		}
	}
	if last.ID == "" && last.RoomID == "" {
		last, err = d.transport.GetGroup(ctx, req.RoomID)
		if err != nil {
			return domain.Room{}, err
		}
	}
	room := d.toDomainRoom(last)
	if req.FetchInviteQR {
		qr, err := d.transport.GetGroupQRCode(ctx, req.RoomID)
		if err != nil {
			return domain.Room{}, err
		}
		if room.Extras == nil {
			room.Extras = domain.Extras{}
		}
		if len(qr.Image) > 0 {
			room.Extras["wechat.invite_qr_png_b64"] = base64.StdEncoding.EncodeToString(qr.Image)
		}
		if qr.URL != "" {
			room.Extras["wechat.invite_qr_url"] = qr.URL
		}
	}
	return room, nil
}

func (d *Driver) GetRoomQRCode(ctx context.Context, roomID string) (domain.RoomQRCode, error) {
	if err := d.requireOnline(); err != nil {
		return domain.RoomQRCode{}, err
	}
	if strings.TrimSpace(roomID) == "" {
		return domain.RoomQRCode{}, domain.WrapError(domain.ErrInvalidArgument, "room_id is required")
	}
	qr, err := d.transport.GetGroupQRCode(ctx, roomID)
	if err != nil {
		return domain.RoomQRCode{}, err
	}
	return domain.RoomQRCode{
		RoomID:    roomID,
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		QRCodeURL: qr.URL,
		QRCodePNG: qr.Image,
	}, nil
}

func extractStringSlice(v any) []string {
	switch s := v.(type) {
	case []string:
		return s
	case []any:
		out := make([]string, 0, len(s))
		for _, it := range s {
			if str, ok := it.(string); ok && strings.TrimSpace(str) != "" {
				out = append(out, strings.TrimSpace(str))
			}
		}
		return out
	default:
		return nil
	}
}

func (d *Driver) UpdateContact(ctx context.Context, req provider.UpdateContactRequest) (domain.Contact, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Contact{}, err
	}
	expectedVer := req.ExpectedVersion
	var cur *NativeContact
	needPrivacyMerge := req.ChatsOnly != nil || req.HideMyFeed != nil || req.HideTheirFeed != nil
	labelNames := extractStringSlice(req.Extras["wechat.label_names"])
	removeLabelRaw := extractStringSlice(req.Extras["wechat.remove_label_ids"])
	autoCreateLabels, _ := req.Extras["wechat.auto_create_labels"].(bool)
	hasLabelUpdate := req.LabelIDs != nil || len(labelNames) > 0 || len(removeLabelRaw) > 0

	if expectedVer == "" || needPrivacyMerge || (hasLabelUpdate && !req.ReplaceLabels) {
		if fetched, err := d.transport.GetContact(ctx, req.ContactID); err == nil {
			cur = &fetched
			if expectedVer == "" {
				expectedVer = firstNonEmpty(fetched.PrivacyVersion, fetched.Version)
			}
		}
	}
	patch := ContactPatchRequest{
		Remark:          req.Alias,
		Description:     req.Description,
		Starred:         req.Starred,
		Blocked:         req.Blocked,
		ExpectedVersion: expectedVer,
	}
	if needPrivacyMerge {
		priv := NativeContactPrivacySettings{}
		if cur != nil && cur.Privacy != nil {
			priv = *cur.Privacy
		} else if cur != nil {
			priv = NativeContactPrivacySettings{
				ChatsOnly:      cur.ChatsOnly,
				HideMyPosts:    cur.HideMyFeed,
				HideTheirPosts: cur.HideTheirFeed,
			}
		}
		if req.ChatsOnly != nil {
			priv.ChatsOnly = *req.ChatsOnly
		}
		if req.HideMyFeed != nil {
			priv.HideMyPosts = *req.HideMyFeed
		}
		if req.HideTheirFeed != nil {
			priv.HideTheirPosts = *req.HideTheirFeed
		}
		patch.Privacy = &priv
	}
	if hasLabelUpdate {
		var ids []int64
		seen := make(map[int64]bool)
		addUnique := func(id int64) {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		if !req.ReplaceLabels && cur != nil {
			for _, id := range cur.LabelIDs {
				addUnique(id)
			}
		}
		for _, raw := range req.LabelIDs {
			n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
			if err != nil {
				return domain.Contact{}, domain.WrapError(domain.ErrInvalidArgument, "label_ids entries must be numeric WeChat label IDs")
			}
			addUnique(n)
		}
		if len(labelNames) > 0 {
			existing, err := d.transport.ListContactLabels(ctx)
			if err != nil {
				return domain.Contact{}, err
			}
			byName := make(map[string]int64, len(existing.Items))
			for _, lbl := range existing.Items {
				byName[lbl.Name] = lbl.ID
			}
			for _, name := range labelNames {
				id, ok := byName[name]
				if !ok {
					if !autoCreateLabels {
						return domain.Contact{}, domain.WrapError(domain.ErrNotFound, "contact label not found: "+name)
					}
					created, err := d.transport.CreateContactLabel(ctx, name)
					if err != nil {
						return domain.Contact{}, err
					}
					id = created.ID
					byName[name] = id
				}
				addUnique(id)
			}
		}
		if len(removeLabelRaw) > 0 {
			rem := make(map[int64]bool, len(removeLabelRaw))
			for _, raw := range removeLabelRaw {
				n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
				if err != nil {
					return domain.Contact{}, domain.WrapError(domain.ErrInvalidArgument, "wechat.remove_label_ids entries must be numeric WeChat label IDs")
				}
				rem[n] = true
			}
			filtered := ids[:0]
			for _, id := range ids {
				if !rem[id] {
					filtered = append(filtered, id)
				}
			}
			ids = filtered
		}
		if ids == nil {
			ids = []int64{}
		}
		patch.LabelIDs = ids
	}
	c, err := d.transport.UpdateContact(ctx, req.ContactID, patch)
	if err != nil {
		return domain.Contact{}, err
	}
	return d.toDomainContact(c), nil
}

func (d *Driver) ListContactLabels(ctx context.Context) ([]domain.ContactLabel, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	res, err := d.transport.ListContactLabels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.ContactLabel, len(res.Items))
	for i, lbl := range res.Items {
		out[i] = domain.ContactLabel{
			LabelID:   formatInt64(lbl.ID),
			Name:      lbl.Name,
			SortOrder: lbl.SortOrder,
		}
	}
	return out, nil
}

func (d *Driver) CreateContactLabel(ctx context.Context, req provider.CreateContactLabelRequest) (domain.ContactLabel, error) {
	if err := d.requireOnline(); err != nil {
		return domain.ContactLabel{}, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return domain.ContactLabel{}, domain.WrapError(domain.ErrInvalidArgument, "label name is required")
	}
	lbl, err := d.transport.CreateContactLabel(ctx, name)
	if err != nil {
		return domain.ContactLabel{}, err
	}
	return domain.ContactLabel{
		LabelID:   formatInt64(lbl.ID),
		Name:      lbl.Name,
		SortOrder: lbl.SortOrder,
	}, nil
}

func (d *Driver) DeleteContactLabel(ctx context.Context, req provider.DeleteContactLabelRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	rawID := strings.TrimSpace(req.LabelID)
	name := strings.TrimSpace(req.Name)
	if rawID == "" && name == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "label_id or name is required")
	}
	var id int64
	if rawID != "" {
		parsed, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || parsed <= 0 {
			return domain.WrapError(domain.ErrInvalidArgument, "label_id must be a positive numeric WeChat label ID")
		}
		id = parsed
	} else {
		list, err := d.transport.ListContactLabels(ctx)
		if err != nil {
			return err
		}
		for _, lbl := range list.Items {
			if lbl.Name == name {
				id = lbl.ID
				break
			}
		}
		if id == 0 {
			return domain.WrapError(domain.ErrNotFound, "contact label not found: "+name)
		}
	}
	return d.transport.DeleteContactLabel(ctx, id)
}

func (d *Driver) ListFriendRequests(ctx context.Context, req provider.ListFriendRequestsRequest) (provider.ListFriendRequestsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListFriendRequestsResult{}, err
	}
	page, err := d.transport.ListContactRequests(ctx, req.Direction, req.ActionableOnly, req.Query, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListFriendRequestsResult{}, err
	}
	items := make([]domain.FriendRequest, len(page.Items))
	for i, r := range page.Items {
		items[i] = domain.FriendRequest{
			RequestID:   r.ID,
			AccountID:   d.cfg.AccountID,
			Platform:    Platform,
			PeerID:      r.PeerID,
			DisplayName: r.DisplayName,
			Direction:   r.Direction,
			Greeting:    r.Greeting,
			State:       r.State,
			Actionable:  r.Actionable,
			Version:     r.Version,
			UpdatedAt:   parseRFC3339Or(r.UpdatedAt, time.Time{}),
		}
	}
	return provider.ListFriendRequestsResult{Requests: items, NextPageToken: page.NextCursor}, nil
}

// -----------------------------------------------------------------------------
// 12. FeedPort
// -----------------------------------------------------------------------------

func (d *Driver) ListFeed(ctx context.Context, req provider.ListFeedRequest) (provider.ListFeedResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListFeedResult{}, err
	}
	if strings.EqualFold(req.FeedKind, "official_account") || strings.EqualFold(req.FeedKind, "article") {
		page, err := d.transport.ListOfficialAccountFeed(ctx, req.Query, req.PageSize, req.PageToken)
		if err != nil {
			return provider.ListFeedResult{}, err
		}
		items := make([]domain.Publication, len(page.Items))
		for i, it := range page.Items {
			ts := parseRFC3339Or(it.PublishedAt, d.now().UTC())
			items[i] = domain.Publication{
				PublicationID: it.ID,
				AccountID:     d.cfg.AccountID,
				Platform:      Platform,
				Kind:          domain.ContentKindArticle,
				Status:        domain.PublishStatusPublished,
				RemoteID:      it.ID,
				RemoteURL:     it.URL,
				Title:         it.Title,
				Body:          it.Digest,
				PublishedAt:   ts,
				CreatedAt:     ts,
				UpdatedAt:     ts,
				Extras: domain.Extras{
					"wechat.official_account_id":   it.AccountID,
					"wechat.official_account_name": it.AccountName,
				},
			}
		}
		return provider.ListFeedResult{Items: items, NextPageToken: page.NextCursor}, nil
	}
	page, err := d.transport.ListMoments(ctx, req.AuthorID, req.Query, req.PinnedOnly, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListFeedResult{}, err
	}
	items := make([]domain.Publication, len(page.Items))
	for i, m := range page.Items {
		items[i] = d.toDomainPublication(m)
	}
	return provider.ListFeedResult{Items: items, NextPageToken: page.NextCursor}, nil
}

func (d *Driver) GetFeedItem(ctx context.Context, req provider.GetFeedItemRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	m, err := d.transport.GetMoment(ctx, req.ItemID, req.Refresh)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toDomainPublication(m), nil
}

func (d *Driver) PinFeedItem(ctx context.Context, req provider.PinFeedItemRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	m, err := d.transport.UpdateMoment(ctx, req.ItemID, MomentUpdate{Pinned: req.Pinned})
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toDomainPublication(m), nil
}

func (d *Driver) ReadArticle(ctx context.Context, req provider.ReadArticleRequest) (domain.ArticleContent, error) {
	if err := d.requireOnline(); err != nil {
		return domain.ArticleContent{}, err
	}
	var art MessageArticle
	var err error
	switch strings.ToLower(strings.TrimSpace(req.SourceKind)) {
	case "message":
		art, err = d.transport.GetMessageArticle(ctx, req.SourceID, req.ItemIndex)
	case "moment":
		art, err = d.transport.GetMomentArticle(ctx, req.SourceID, req.ItemIndex)
	case "collection", "favorite":
		art, err = d.transport.GetFavoriteArticle(ctx, req.SourceID, req.ItemIndex)
	default:
		return domain.ArticleContent{}, domain.WrapError(domain.ErrInvalidArgument, "source_kind must be message, moment, or collection")
	}
	if err != nil {
		return domain.ArticleContent{}, err
	}
	var media []domain.MediaRef
	for _, m := range art.Media {
		if m.URL != "" {
			media = append(media, domain.MediaRef{RemoteURL: m.URL, MimeType: m.Format})
		}
	}
	return domain.ArticleContent{
		Title:       art.Title,
		Author:      art.Author,
		SourceName:  art.AccountName,
		URL:         art.URL,
		Markdown:    art.Markdown,
		PublishedAt: parseRFC3339Or(art.PublishedAt, time.Time{}),
		Media:       media,
	}, nil
}

func (d *Driver) toDomainSubscription(oa OfficialAccount) domain.Subscription {
	extras := domain.Extras{}
	if oa.TargetRef != "" {
		extras["wechat.target_ref"] = oa.TargetRef
	}
	return domain.Subscription{
		SubscriptionID: oa.ID,
		AccountID:      d.cfg.AccountID,
		Platform:       Platform,
		Name:           oa.Name,
		Handle:         oa.Alias,
		Description:    oa.Description,
		AvatarURL:      oa.AvatarURL,
		Kind:           oa.Kind,
		Starred:        oa.Starred,
		Verified:       oa.Verified,
		MenuJSON:       string(oa.Menu),
		Extras:         extras,
	}
}

func (d *Driver) ListSubscriptions(ctx context.Context, req provider.ListSubscriptionsRequest) (provider.ListSubscriptionsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	var page NativePage[OfficialAccount]
	var err error
	if req.IncludeRemote && req.Query != "" {
		page, err = d.transport.SearchOfficialAccounts(ctx, OfficialAccountSearchRequest{
			Query: req.Query, Limit: req.PageSize, Cursor: req.PageToken,
		})
	} else {
		page, err = d.transport.ListOfficialAccounts(ctx, req.Kind, req.StarredOnly, req.PageSize, req.PageToken)
	}
	if err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	subs := make([]domain.Subscription, len(page.Items))
	for i, oa := range page.Items {
		subs[i] = d.toDomainSubscription(oa)
	}
	return provider.ListSubscriptionsResult{Subscriptions: subs, NextPageToken: page.NextCursor}, nil
}

func (d *Driver) HandleSubscription(ctx context.Context, req provider.HandleSubscriptionRequest) (provider.HandleSubscriptionResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	switch req.Action {
	case domain.SubscriptionActionFollow:
		oa, err := d.transport.FollowOfficialAccount(ctx, req.IdempotencyKey, FollowOfficialAccountRequest{
			ID: req.SubscriptionID, TargetRef: req.TargetRef,
		})
		if err != nil {
			return provider.HandleSubscriptionResult{}, err
		}
		sub := d.toDomainSubscription(oa)
		return provider.HandleSubscriptionResult{Handled: true, Subscription: &sub}, nil
	case domain.SubscriptionActionUnfollow:
		err := d.transport.UnfollowOfficialAccount(ctx, req.SubscriptionID)
		return provider.HandleSubscriptionResult{Handled: err == nil}, err
	case domain.SubscriptionActionStar, domain.SubscriptionActionUnstar:
		oa, err := d.transport.SetOfficialAccountStar(ctx, req.SubscriptionID, OfficialAccountStarRequest{
			Starred: req.Action == domain.SubscriptionActionStar,
		})
		if err != nil {
			return provider.HandleSubscriptionResult{}, err
		}
		sub := d.toDomainSubscription(oa)
		return provider.HandleSubscriptionResult{Handled: true, Subscription: &sub}, nil
	case domain.SubscriptionActionMenuClick:
		btnID := 0
		if v, ok := req.Extras["wechat.button_id"].(int); ok {
			btnID = v
		} else if vf, ok := req.Extras["wechat.button_id"].(float64); ok {
			btnID = int(vf)
		}
		err := d.transport.ClickOfficialAccountMenu(ctx, req.IdempotencyKey, req.SubscriptionID, OfficialAccountMenuClickRequest{
			ButtonID: btnID,
			Key:      req.MenuKey,
		})
		return provider.HandleSubscriptionResult{Handled: err == nil}, err
	default:
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrInvalidArgument, "unsupported subscription action")
	}
}

// -----------------------------------------------------------------------------
// 13. CollectionPort
// -----------------------------------------------------------------------------

func (d *Driver) toDomainCollectionItem(f Favorite) domain.CollectionItem {
	sourceID := f.SourceID
	sourceName := f.SourceName
	u := f.URL
	if f.Source != nil {
		sourceID = firstNonEmpty(sourceID, f.Source.SourceID, f.Source.FromUser)
		sourceName = firstNonEmpty(sourceName, f.Source.SourceName)
		u = firstNonEmpty(u, f.Source.Link)
	}
	starred := f.Starred != nil && *f.Starred
	return domain.CollectionItem{
		ItemID:     formatInt64(f.ID),
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		Kind:       firstNonEmpty(f.Type, f.Kind),
		Title:      f.Title,
		Text:       firstNonEmpty(f.Text, f.Description),
		SourceID:   sourceID,
		SourceName: sourceName,
		URL:        u,
		Tags:       []string(f.Tags),
		Starred:    starred,
		CreatedAt:  parseRFC3339Or(string(f.CreatedAt), time.Time{}),
		UpdatedAt:  parseRFC3339Or(string(f.UpdatedAt), time.Time{}),
		Extras:     domain.Extras{},
	}
}

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	page, err := d.transport.ListFavorites(ctx, req.Kind, req.Tag, req.StarredOnly, req.Query, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	items := make([]domain.CollectionItem, len(page.Items))
	for i, f := range page.Items {
		items[i] = d.toDomainCollectionItem(f)
	}
	return provider.ListCollectionsResult{Items: items, NextPageToken: page.NextCursor}, nil
}

func (d *Driver) GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error) {
	if err := d.requireOnline(); err != nil {
		return domain.CollectionItem{}, err
	}
	f, err := d.transport.GetFavorite(ctx, itemID)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	return d.toDomainCollectionItem(f), nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireOnline(); err != nil {
		return domain.CollectionItem{}, err
	}
	f, err := d.transport.CreateFavorite(ctx, req.IdempotencyKey, FavoriteCreateRequest{
		Kind:            req.Kind,
		SourceMessageID: req.SourceMessageID,
		Title:           req.Title,
		Text:            req.Text,
		Tags:            req.Tags,
	})
	if err != nil {
		return domain.CollectionItem{}, err
	}
	return d.toDomainCollectionItem(f), nil
}

func (d *Driver) UpdateCollection(ctx context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireOnline(); err != nil {
		return domain.CollectionItem{}, err
	}
	var noteChange *FavoriteNoteChange
	if req.Text != nil {
		nc, err := d.transport.SetFavoriteNote(ctx, req.ItemID, FavoriteNoteRequest{Text: *req.Text})
		if err != nil {
			return domain.CollectionItem{}, err
		}
		noteChange = &nc
	}
	var tagEdits []FavoriteTagEdit
	for _, t := range req.AddTags {
		tagEdits = append(tagEdits, FavoriteTagEdit{Name: t, Action: "add"})
	}
	for _, t := range req.RemoveTags {
		tagEdits = append(tagEdits, FavoriteTagEdit{Name: t, Action: "remove"})
	}
	var fav Favorite
	var err error
	if len(tagEdits) > 0 || req.Starred != nil {
		fav, err = d.transport.PatchFavorite(ctx, req.ItemID, FavoritePatchRequest{TagEdits: tagEdits, Starred: req.Starred})
		if err != nil {
			return domain.CollectionItem{}, err
		}
	} else {
		fav, err = d.transport.GetFavorite(ctx, req.ItemID)
		if err != nil {
			return domain.CollectionItem{}, err
		}
	}
	item := d.toDomainCollectionItem(fav)
	if noteChange != nil {
		if noteChange.Outcome != "" {
			item.Extras["wechat.note_outcome"] = noteChange.Outcome
		}
		if noteChange.ConflictCopyID != nil {
			item.Extras["wechat.conflict_copy_id"] = *noteChange.ConflictCopyID
		}
	}
	return item, nil
}

func (d *Driver) DeleteCollection(ctx context.Context, itemID string) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	return d.transport.DeleteFavorite(ctx, itemID)
}

func (d *Driver) ListCollectionTags(ctx context.Context) ([]domain.CollectionTag, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	tags, err := d.transport.ListFavoriteTags(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.CollectionTag, len(tags))
	for i, t := range tags {
		cnt := t.ItemCount
		if cnt == 0 {
			cnt = t.Count
		}
		out[i] = domain.CollectionTag{
			TagID: formatInt64(t.ID),
			Name:  t.Name,
			Count: cnt,
		}
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 14. PaymentPort
// -----------------------------------------------------------------------------

func (d *Driver) transferToPaymentItem(x NativeTransfer) domain.PaymentItem {
	msgID := x.MessageID
	targetID := x.ThreadID
	senderID := x.SenderID
	memo := x.Memo
	createdRaw := x.CreatedAt
	if x.Message != nil {
		msgID = firstNonEmpty(msgID, x.Message.ID)
		targetID = firstNonEmpty(targetID, x.Message.ThreadID)
		senderID = firstNonEmpty(senderID, x.Message.SenderID)
		if memo == "" && x.Message.Body != nil {
			memo = *x.Message.Body
		}
		if memo == "" {
			memo = x.Message.Text
		}
		if createdRaw == "" && x.Message.CreatedAt != nil {
			createdRaw = *x.Message.CreatedAt
		}
		if createdRaw == "" {
			createdRaw = x.Message.Timestamp
		}
	}
	expiresRaw := ""
	if x.ExpiresAt != nil {
		expiresRaw = *x.ExpiresAt
	}
	payID := firstNonEmpty(x.ID, msgID)
	return domain.PaymentItem{
		PaymentID:  payID,
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		MessageID:  msgID,
		TargetID:   targetID,
		Kind:       "transfer",
		Direction:  x.Direction,
		Status:     x.Status,
		AmountText: x.AmountText,
		Currency:   x.Currency,
		Memo:       memo,
		SenderID:   senderID,
		ReceiverID: x.ReceiverID,
		ExpiresAt:  parseRFC3339Or(expiresRaw, time.Time{}),
		CreatedAt:  parseRFC3339Or(createdRaw, time.Time{}),
	}
}

func (d *Driver) redPacketToPaymentItem(rp RedPacketView) domain.PaymentItem {
	greeting := firstNonEmpty(rp.Wishing, rp.Greeting)
	extras := domain.Extras{}
	if greeting != "" {
		extras["wechat.red_packet_greeting"] = greeting
	}
	if rp.Detail != nil && rp.Detail.AmountCents > 0 {
		extras["wechat.amount_cents"] = rp.Detail.AmountCents
	}
	amountText := rp.AmountText
	if amountText == "" && rp.Detail != nil {
		amountText = formatCents(rp.Detail.AmountCents)
	}
	direction := "received"
	if rp.IsSender {
		direction = "sent"
	}
	return domain.PaymentItem{
		PaymentID:  firstNonEmpty(rp.ID, rp.MessageID),
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		MessageID:  rp.MessageID,
		TargetID:   rp.ThreadID,
		Kind:       "red_packet",
		Direction:  direction,
		Status:     firstNonEmpty(rp.RedPacketStatus, rp.Status),
		AmountText: amountText,
		Currency:   rp.Currency,
		Memo:       greeting,
		SenderID:   firstNonEmpty(rp.SenderUsername, rp.SenderID),
		ExpiresAt:  parseRFC3339Or(rp.ExpiresAt, time.Time{}),
		CreatedAt:  parseRFC3339Or(rp.CreatedAt, time.Time{}),
		Extras:     extras,
	}
}

func (d *Driver) ListPayments(ctx context.Context, req provider.ListPaymentsRequest) (provider.ListPaymentsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListPaymentsResult{}, err
	}
	if strings.EqualFold(req.Kind, "red_packet") {
		return provider.ListPaymentsResult{}, nil
	}
	page, err := d.transport.ListTransfers(ctx, req.Direction, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListPaymentsResult{}, err
	}
	items := make([]domain.PaymentItem, len(page.Items))
	for i, x := range page.Items {
		items[i] = d.transferToPaymentItem(x)
	}
	return provider.ListPaymentsResult{Items: items, NextPageToken: page.NextCursor}, nil
}

func (d *Driver) GetPayment(ctx context.Context, req provider.GetPaymentRequest) (domain.PaymentItem, error) {
	if err := d.requireOnline(); err != nil {
		return domain.PaymentItem{}, err
	}
	if req.MessageID != "" {
		if rp, err := d.transport.GetRedPacket(ctx, req.MessageID); err == nil {
			return d.redPacketToPaymentItem(rp), nil
		}
	}
	page, err := d.transport.ListTransfers(ctx, "", 0, "")
	if err != nil {
		return domain.PaymentItem{}, err
	}
	for _, x := range page.Items {
		pi := d.transferToPaymentItem(x)
		if (req.PaymentID != "" && pi.PaymentID == req.PaymentID) || (req.MessageID != "" && pi.MessageID == req.MessageID) {
			return pi, nil
		}
	}
	return domain.PaymentItem{}, domain.WrapError(domain.ErrNotFound, "payment item not found")
}

func (d *Driver) HandlePayment(ctx context.Context, req provider.HandlePaymentRequest) (domain.PaymentActionResult, error) {
	if err := d.requireOnline(); err != nil {
		return domain.PaymentActionResult{}, err
	}
	if !req.Confirm {
		return domain.PaymentActionResult{}, domain.WrapError(domain.ErrInvalidArgument, "HandlePayment requires Confirm=true")
	}
	if !req.Action.Valid() {
		return domain.PaymentActionResult{}, domain.WrapError(domain.ErrInvalidArgument, "invalid payment action")
	}
	msgID := req.MessageID
	if msgID == "" {
		msgID = req.PaymentID
	}
	if strings.TrimSpace(msgID) == "" {
		return domain.PaymentActionResult{}, domain.WrapError(domain.ErrInvalidArgument, "message_id or payment_id is required")
	}
	switch req.Action {
	case domain.PaymentActionAcceptTransfer:
		res, err := d.transport.AcceptTransfer(ctx, req.IdempotencyKey, msgID)
		if err != nil {
			return domain.PaymentActionResult{}, err
		}
		out := domain.PaymentActionResult{
			PaymentID: req.PaymentID,
			MessageID: firstNonEmpty(res.MessageID, msgID),
			Action:    req.Action,
			Outcome:   res.Outcome,
			Status:    firstNonEmpty(res.TransferStatus, res.Status),
			Message:   firstNonEmpty(res.ErrorMessage, res.Message),
		}
		if res.Transfer != nil {
			pi := d.transferToPaymentItem(*res.Transfer)
			out.Payment = &pi
			out.PaymentID = pi.PaymentID
		}
		return out, nil
	case domain.PaymentActionRefuseTransfer:
		res, err := d.transport.RefuseTransfer(ctx, req.IdempotencyKey, msgID)
		if err != nil {
			return domain.PaymentActionResult{}, err
		}
		out := domain.PaymentActionResult{
			PaymentID: req.PaymentID,
			MessageID: firstNonEmpty(res.MessageID, msgID),
			Action:    req.Action,
			Outcome:   res.Outcome,
			Status:    firstNonEmpty(res.TransferStatus, res.Status),
			Message:   firstNonEmpty(res.ErrorMessage, res.Message),
		}
		if res.Transfer != nil {
			pi := d.transferToPaymentItem(*res.Transfer)
			out.Payment = &pi
			out.PaymentID = pi.PaymentID
		}
		return out, nil
	case domain.PaymentActionOpenRedPacket:
		res, err := d.transport.OpenRedPacket(ctx, req.IdempotencyKey, msgID)
		if err != nil {
			return domain.PaymentActionResult{}, err
		}
		out := domain.PaymentActionResult{
			PaymentID: req.PaymentID,
			MessageID: firstNonEmpty(res.MessageID, msgID),
			Action:    req.Action,
			Outcome:   res.Outcome,
			Status:    firstNonEmpty(res.RedPacketStatus, res.Status),
			Message:   firstNonEmpty(res.ErrorMessage, res.SystemMessage, res.StatusMessage, res.Message),
		}
		if res.RedPacket != nil {
			pi := d.redPacketToPaymentItem(*res.RedPacket)
			out.Payment = &pi
			out.PaymentID = pi.PaymentID
		} else if res.Detail != nil || res.RedPacketStatus != "" {
			pi := d.redPacketToPaymentItem(RedPacketView{
				MessageID:       firstNonEmpty(res.MessageID, msgID),
				Kind:            res.Kind,
				RedPacketStatus: res.RedPacketStatus,
				SenderUsername:  res.SenderUsername,
				Wishing:         res.Wishing,
				Detail:          res.Detail,
			})
			out.Payment = &pi
			out.PaymentID = pi.PaymentID
		}
		return out, nil
	default:
		return domain.PaymentActionResult{}, domain.WrapError(domain.ErrInvalidArgument, "unsupported payment action")
	}
}

func formatInt64(v int64) string {
	return strconv.FormatInt(v, 10)
}
