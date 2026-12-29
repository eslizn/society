package mock

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 10. ProfilePort
// -----------------------------------------------------------------------------

func (d *Driver) GetOwnProfile(ctx context.Context, req provider.GetOwnProfileRequest) (domain.OwnProfile, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.OwnProfile{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.OwnProfile{}, err
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.OwnProfile{}, err
	}
	out := d.ownProfile
	out.Extras = d.ownProfile.Extras.Clone()
	if req.IncludeQRCode {
		out.QRCodeURL = fmt.Sprintf("https://mock.society.local/profile/qr/%s", d.cfg.AccountID)
		out.QRCodePNG = slices.Clone(sampleQRPNG)
	} else {
		out.QRCodePNG = slices.Clone(d.ownProfile.QRCodePNG)
	}
	return out, nil
}

func (d *Driver) UpdateOwnProfile(ctx context.Context, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.OwnProfile{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.OwnProfile{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.OwnProfile{}, err
	}
	if req.DisplayName != nil {
		d.ownProfile.DisplayName = *req.DisplayName
	}
	if req.Gender != nil {
		d.ownProfile.Gender = *req.Gender
	}
	if req.Country != nil {
		d.ownProfile.Country = *req.Country
	}
	if req.Province != nil {
		d.ownProfile.Province = *req.Province
	}
	if req.City != nil {
		d.ownProfile.City = *req.City
	}
	if req.Bio != nil {
		d.ownProfile.Bio = *req.Bio
	}
	if req.PatSuffix != nil {
		d.ownProfile.PatSuffix = *req.PatSuffix
	}
	if req.Avatar != nil {
		if req.Avatar.RemoteURL != "" {
			d.ownProfile.AvatarURL = req.Avatar.RemoteURL
		} else {
			d.ownProfile.AvatarURL = "https://mock.society.local/avatar/" + d.nextID("av")
		}
	}
	if req.Cover != nil {
		if req.Cover.RemoteURL != "" {
			d.ownProfile.CoverURL = req.Cover.RemoteURL
		} else {
			d.ownProfile.CoverURL = "https://mock.society.local/cover/" + d.nextID("cv")
		}
	}
	d.ownProfile.SyncedAt = d.now()
	out := d.ownProfile
	out.Extras = d.ownProfile.Extras.Clone()
	out.QRCodePNG = slices.Clone(d.ownProfile.QRCodePNG)
	return out, nil
}

func (d *Driver) GetTextStatus(ctx context.Context) (domain.TextStatus, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.TextStatus{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.TextStatus{}, err
	}
	out := d.textStatus
	if out.AccountID == "" {
		out.AccountID = d.cfg.AccountID
	}
	out.VisibilityUsers = slices.Clone(d.textStatus.VisibilityUsers)
	out.VisibilityLabelIDs = slices.Clone(d.textStatus.VisibilityLabelIDs)
	out.Extras = d.textStatus.Extras.Clone()
	return out, nil
}

func (d *Driver) SetTextStatus(ctx context.Context, req provider.SetTextStatusRequest) (domain.TextStatus, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.TextStatus{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.TextStatus{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.TextStatus{}, err
	}
	now := d.now()
	d.textStatus = domain.TextStatus{
		AccountID:          d.cfg.AccountID,
		StatusID:           d.nextID("status"),
		Active:             true,
		IconID:             req.IconID,
		IconLabel:          req.IconLabel,
		Text:               req.Text,
		Visibility:         req.Visibility,
		VisibilityUsers:    slices.Clone(req.VisibilityUsers),
		VisibilityLabelIDs: slices.Clone(req.VisibilityLabelIDs),
		CreatedAt:          now,
		ExpiresAt:          now.Add(24 * time.Hour),
		Extras:             req.Extras.Clone(),
	}
	out := d.textStatus
	out.VisibilityUsers = slices.Clone(d.textStatus.VisibilityUsers)
	out.VisibilityLabelIDs = slices.Clone(d.textStatus.VisibilityLabelIDs)
	out.Extras = d.textStatus.Extras.Clone()
	return out, nil
}

func (d *Driver) ClearTextStatus(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return err
	}
	d.textStatus = domain.TextStatus{AccountID: d.cfg.AccountID, Active: false}
	return nil
}

func (d *Driver) SetTyping(ctx context.Context, req provider.SetTypingRequest) (provider.SetTypingResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.SetTypingResult{}, ctx.Err()
	}
	if strings.TrimSpace(req.TargetID) == "" {
		return provider.SetTypingResult{}, domain.WrapError(domain.ErrInvalidArgument, "target_id must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return provider.SetTypingResult{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.SetTypingResult{}, err
	}
	mode := req.Mode
	if mode == domain.TypingModeUnspecified {
		mode = domain.TypingModeTyping
	}
	res := provider.SetTypingResult{
		TargetID:  req.TargetID,
		Active:    req.Active,
		Mode:      mode,
		Delivered: true,
		Status:    "sent",
	}
	d.typingState[req.TargetID] = res
	return res, nil
}

// -----------------------------------------------------------------------------
// 11. ConversationPort
// -----------------------------------------------------------------------------

func (d *Driver) SearchMessages(ctx context.Context, req provider.SearchMessagesRequest) (provider.ListMessagesResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListMessagesResult{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	var out []domain.Message
	for tid, list := range d.messages {
		if req.TargetID != "" && tid != req.TargetID {
			continue
		}
		for _, m := range list {
			if q == "" || strings.Contains(strings.ToLower(m.Text), q) || strings.Contains(strings.ToLower(m.SenderName), q) {
				out = append(out, cloneMsg(m))
			}
		}
	}
	slices.SortFunc(out, func(a, b domain.Message) int {
		return strings.Compare(a.MessageID, b.MessageID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	return provider.ListMessagesResult{Messages: page, NextPageToken: next}, nil
}

func (d *Driver) TranslateMessage(ctx context.Context, req provider.TranslateMessageRequest) (domain.MessageTranslation, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.MessageTranslation{}, ctx.Err()
	}
	if strings.TrimSpace(req.MessageID) == "" {
		return domain.MessageTranslation{}, domain.WrapError(domain.ErrInvalidArgument, "message_id must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.MessageTranslation{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.MessageTranslation{}, err
	}
	if req.Clear {
		delete(d.translations, req.MessageID)
		return domain.MessageTranslation{MessageID: req.MessageID, Provider: "mock"}, nil
	}
	lang := req.TargetLanguage
	if lang == "" {
		lang = "en"
	}
	tr := domain.MessageTranslation{
		MessageID:      req.MessageID,
		Provider:       "mock",
		TargetLanguage: lang,
		Text:           fmt.Sprintf("[%s] translated %s", lang, req.MessageID),
		Extras:         req.Extras.Clone(),
	}
	d.translations[req.MessageID] = tr
	return tr, nil
}

func (d *Driver) TranscribeMessage(ctx context.Context, req provider.TranscribeMessageRequest) (domain.MessageTranscript, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.MessageTranscript{}, ctx.Err()
	}
	if strings.TrimSpace(req.MessageID) == "" {
		return domain.MessageTranscript{}, domain.WrapError(domain.ErrInvalidArgument, "message_id must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.MessageTranscript{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.MessageTranscript{}, err
	}
	ts := domain.MessageTranscript{
		MessageID: req.MessageID,
		Provider:  "mock",
		Status:    "completed",
		Text:      "mock transcript for " + req.MessageID,
		Extras:    req.Extras.Clone(),
	}
	d.transcripts[req.MessageID] = ts
	return ts, nil
}

func (d *Driver) SetTargetSettings(ctx context.Context, req provider.SetTargetSettingsRequest) (domain.Target, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Target{}, ctx.Err()
	}
	if strings.TrimSpace(req.TargetID) == "" {
		return domain.Target{}, domain.WrapError(domain.ErrInvalidArgument, "target_id must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Target{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Target{}, err
	}
	tgt, ok := d.targets[req.TargetID]
	if !ok {
		return domain.Target{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("target %q not found", req.TargetID))
	}
	if req.Muted != nil {
		tgt.Muted = *req.Muted
	}
	if req.Pinned != nil {
		tgt.Pinned = *req.Pinned
	}
	if req.Folded != nil {
		if tgt.Extras == nil {
			tgt.Extras = make(domain.Extras)
		}
		tgt.Extras["folded"] = *req.Folded
	}
	if req.MarkUnread != nil {
		if *req.MarkUnread && tgt.UnreadCount == 0 {
			tgt.UnreadCount = 1
		} else if !*req.MarkUnread {
			tgt.UnreadCount = 0
		}
	}
	d.targets[req.TargetID] = tgt
	tgt.Extras = tgt.Extras.Clone()
	return tgt, nil
}

func (d *Driver) CreateRoom(ctx context.Context, req provider.CreateRoomRequest) (domain.Room, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Room{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Room{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Room{}, err
	}
	now := d.now()
	roomID := d.nextID("room")
	members := make(map[string]domain.RoomMember, len(req.MemberIDs))
	for _, mid := range req.MemberIDs {
		mid = strings.TrimSpace(mid)
		if mid == "" {
			continue
		}
		name := mid
		if c, ok := d.contacts[mid]; ok && c.Name != "" {
			name = c.Name
		}
		members[mid] = domain.RoomMember{
			MemberID: mid,
			RoomID:   roomID,
			Name:     name,
			Role:     "member",
			JoinedAt: now,
		}
	}
	topic := req.Topic
	if topic == "" {
		topic = "New Mock Room"
	}
	room := domain.Room{
		RoomID:      roomID,
		AccountID:   d.cfg.AccountID,
		Platform:    d.desc.Platform,
		Topic:       topic,
		OwnerID:     d.cfg.AccountID,
		MemberCount: int32(len(members)),
		CreatedAt:   now,
		Extras:      req.Extras.Clone(),
	}
	d.rooms[roomID] = room
	d.roomMembers[roomID] = members
	d.roomBanned[roomID] = make(map[string]bool)
	d.targets[roomID] = domain.Target{
		TargetID:       roomID,
		AccountID:      d.cfg.AccountID,
		Platform:       d.desc.Platform,
		Kind:           domain.TargetKindRoom,
		Name:           topic,
		MemberCount:    room.MemberCount,
		LastActivityAt: now,
	}
	return room, nil
}

func (d *Driver) LeaveRoom(ctx context.Context, req provider.LeaveRoomRequest) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if strings.TrimSpace(req.RoomID) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "room_id must not be empty")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return err
	}
	if _, ok := d.rooms[req.RoomID]; !ok {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", req.RoomID))
	}
	delete(d.rooms, req.RoomID)
	delete(d.roomMembers, req.RoomID)
	delete(d.roomBanned, req.RoomID)
	delete(d.targets, req.RoomID)
	return nil
}

func (d *Driver) UpdateRoomSettings(ctx context.Context, req provider.UpdateRoomSettingsRequest) (domain.Room, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Room{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Room{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Room{}, err
	}
	room, ok := d.rooms[req.RoomID]
	if !ok {
		return domain.Room{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", req.RoomID))
	}
	if room.Extras == nil {
		room.Extras = make(domain.Extras)
	}
	if req.JoinApproval != nil {
		room.Extras["join_approval"] = *req.JoinApproval
	}
	if req.MyDisplayName != nil {
		room.Extras["my_display_name"] = *req.MyDisplayName
	}
	if req.Remark != nil {
		room.Extras["remark"] = *req.Remark
	}
	if req.SavedToContacts != nil {
		room.Extras["saved_to_contacts"] = *req.SavedToContacts
	}
	if members := d.roomMembers[req.RoomID]; members != nil {
		for _, id := range req.AddAdminIDs {
			if m, exists := members[id]; exists {
				m.Role = "admin"
				members[id] = m
			}
		}
		for _, id := range req.RemoveAdminIDs {
			if m, exists := members[id]; exists {
				m.Role = "member"
				members[id] = m
			}
		}
	}
	if req.FetchInviteQR {
		room.Extras["invite_qr_url"] = fmt.Sprintf("https://mock.society.local/rooms/%s/qr", req.RoomID)
	}
	d.rooms[req.RoomID] = room
	room.Extras = room.Extras.Clone()
	return room, nil
}

func minimalMockPNG() []byte {
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func (d *Driver) GetRoomQRCode(ctx context.Context, roomID string) (domain.RoomQRCode, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.RoomQRCode{}, ctx.Err()
	}
	if strings.TrimSpace(roomID) == "" {
		return domain.RoomQRCode{}, domain.WrapError(domain.ErrInvalidArgument, "room_id is required")
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.RoomQRCode{}, err
	}
	if _, ok := d.rooms[roomID]; !ok {
		return domain.RoomQRCode{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", roomID))
	}
	return domain.RoomQRCode{
		RoomID:    roomID,
		AccountID: d.cfg.AccountID,
		Platform:  d.desc.Platform,
		QRCodeURL: fmt.Sprintf("https://mock.society.local/rooms/%s/qr", roomID),
		QRCodePNG: minimalMockPNG(),
	}, nil
}

func (d *Driver) UpdateContact(ctx context.Context, req provider.UpdateContactRequest) (domain.Contact, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Contact{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Contact{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Contact{}, err
	}
	c, ok := d.contacts[req.ContactID]
	if !ok {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("contact %q not found", req.ContactID))
	}
	if req.Alias != nil {
		c.Alias = *req.Alias
	}
	if req.Description != nil {
		c.Bio = *req.Description
	}
	if req.ReplaceLabels {
		c.Tags = slices.Clone(req.LabelIDs)
	} else if len(req.LabelIDs) > 0 {
		for _, id := range req.LabelIDs {
			if !slices.Contains(c.Tags, id) {
				c.Tags = append(c.Tags, id)
			}
		}
	}
	if req.Blocked != nil {
		c.IsBlocked = *req.Blocked
	}
	if c.Extras == nil && (req.Starred != nil || req.ChatsOnly != nil || req.HideMyFeed != nil || req.HideTheirFeed != nil) {
		c.Extras = make(domain.Extras)
	}
	if req.Starred != nil {
		c.Extras["starred"] = *req.Starred
	}
	if req.ChatsOnly != nil {
		c.Extras["chats_only"] = *req.ChatsOnly
	}
	if req.HideMyFeed != nil {
		c.Extras["hide_my_feed"] = *req.HideMyFeed
	}
	if req.HideTheirFeed != nil {
		c.Extras["hide_their_feed"] = *req.HideTheirFeed
	}
	c.UpdatedAt = d.now()
	d.contacts[req.ContactID] = c
	return cloneContact(c), nil
}

func (d *Driver) ListContactLabels(ctx context.Context) ([]domain.ContactLabel, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return nil, err
	}
	out := make([]domain.ContactLabel, len(d.contactLabels))
	for i, l := range d.contactLabels {
		l.Extras = l.Extras.Clone()
		out[i] = l
	}
	return out, nil
}

func (d *Driver) CreateContactLabel(ctx context.Context, req provider.CreateContactLabelRequest) (domain.ContactLabel, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.ContactLabel{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.ContactLabel{}, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return domain.ContactLabel{}, domain.WrapError(domain.ErrInvalidArgument, "label name is required")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.ContactLabel{}, err
	}
	for _, existing := range d.contactLabels {
		if existing.Name == name {
			return domain.ContactLabel{}, domain.WrapError(domain.ErrAlreadyExists, fmt.Sprintf("contact label %q already exists", name))
		}
	}
	d.seq++
	lbl := domain.ContactLabel{
		LabelID:   "lbl-" + strconv.FormatUint(d.seq, 10),
		Name:      name,
		SortOrder: int64(len(d.contactLabels) + 1),
		Extras:    req.Extras.Clone(),
	}
	d.contactLabels = append(d.contactLabels, lbl)
	return lbl, nil
}

func (d *Driver) DeleteContactLabel(ctx context.Context, req provider.DeleteContactLabelRequest) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return err
	}
	id := strings.TrimSpace(req.LabelID)
	name := strings.TrimSpace(req.Name)
	if id == "" && name == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "label_id or name is required")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return err
	}
	idx := -1
	for i, l := range d.contactLabels {
		if (id != "" && l.LabelID == id) || (id == "" && l.Name == name) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return domain.WrapError(domain.ErrNotFound, "contact label not found")
	}
	d.contactLabels = slices.Delete(d.contactLabels, idx, idx+1)
	return nil
}

func (d *Driver) ListFriendRequests(ctx context.Context, req provider.ListFriendRequestsRequest) (provider.ListFriendRequestsResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListFriendRequestsResult{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListFriendRequestsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	var out []domain.FriendRequest
	for _, fr := range d.friendRequests {
		if req.Direction != "" && !strings.EqualFold(fr.Direction, req.Direction) {
			continue
		}
		if req.ActionableOnly && !fr.Actionable {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(fr.DisplayName), q) && !strings.Contains(strings.ToLower(fr.Greeting), q) {
			continue
		}
		fr.Extras = fr.Extras.Clone()
		out = append(out, fr)
	}
	slices.SortFunc(out, func(a, b domain.FriendRequest) int {
		return strings.Compare(a.RequestID, b.RequestID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListFriendRequestsResult{}, err
	}
	return provider.ListFriendRequestsResult{Requests: page, NextPageToken: next}, nil
}

// -----------------------------------------------------------------------------
// 12. FeedPort
// -----------------------------------------------------------------------------

func (d *Driver) ListFeed(ctx context.Context, req provider.ListFeedRequest) (provider.ListFeedResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListFeedResult{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return provider.ListFeedResult{}, err
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListFeedResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	var out []domain.Publication
	for _, p := range d.publications {
		if p.Status == domain.PublishStatusDeleted {
			continue
		}
		if req.PinnedOnly {
			if pinned, ok := p.Extras["pinned"].(bool); !ok || !pinned {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(p.Title), q) && !strings.Contains(strings.ToLower(p.Body), q) {
			continue
		}
		out = append(out, clonePub(p))
	}
	slices.SortFunc(out, func(a, b domain.Publication) int {
		return strings.Compare(a.PublicationID, b.PublicationID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListFeedResult{}, err
	}
	return provider.ListFeedResult{Items: page, NextPageToken: next}, nil
}

func (d *Driver) GetFeedItem(ctx context.Context, req provider.GetFeedItemRequest) (domain.Publication, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Publication{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Publication{}, err
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Publication{}, err
	}
	p, ok := d.publications[req.ItemID]
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("feed item %q not found", req.ItemID))
	}
	return clonePub(p), nil
}

func (d *Driver) PinFeedItem(ctx context.Context, req provider.PinFeedItemRequest) (domain.Publication, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Publication{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Publication{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Publication{}, err
	}
	p, ok := d.publications[req.ItemID]
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("feed item %q not found", req.ItemID))
	}
	if p.Extras == nil {
		p.Extras = make(domain.Extras)
	}
	p.Extras["pinned"] = req.Pinned
	p.UpdatedAt = d.now()
	d.publications[req.ItemID] = p
	return clonePub(p), nil
}

func (d *Driver) ReadArticle(ctx context.Context, req provider.ReadArticleRequest) (domain.ArticleContent, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.ArticleContent{}, ctx.Err()
	}
	if strings.TrimSpace(req.SourceID) == "" {
		return domain.ArticleContent{}, domain.WrapError(domain.ErrInvalidArgument, "source_id must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.ArticleContent{}, err
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.ArticleContent{}, err
	}
	return domain.ArticleContent{
		Title:       "Mock Article " + req.SourceID,
		Author:      "Society Mock",
		SourceName:  "Society Official",
		URL:         fmt.Sprintf("https://mock.society.local/articles/%s", req.SourceID),
		Markdown:    fmt.Sprintf("# Article %s\n\nRendered from %s.", req.SourceID, req.SourceKind),
		PublishedAt: d.now(),
		Extras:      req.Extras.Clone(),
	}, nil
}

func (d *Driver) ListSubscriptions(ctx context.Context, req provider.ListSubscriptionsRequest) (provider.ListSubscriptionsResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListSubscriptionsResult{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	var out []domain.Subscription
	for _, s := range d.subscriptions {
		if req.Kind != "" && s.Kind != req.Kind {
			continue
		}
		if req.StarredOnly && !s.Starred {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(s.Name), q) && !strings.Contains(strings.ToLower(s.Description), q) {
			continue
		}
		s.Extras = s.Extras.Clone()
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b domain.Subscription) int {
		return strings.Compare(a.SubscriptionID, b.SubscriptionID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	return provider.ListSubscriptionsResult{Subscriptions: page, NextPageToken: next}, nil
}

func (d *Driver) HandleSubscription(ctx context.Context, req provider.HandleSubscriptionRequest) (provider.HandleSubscriptionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.HandleSubscriptionResult{}, ctx.Err()
	}
	if !req.Action.Valid() {
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid subscription action %q", req.Action))
	}
	if err := req.Extras.Validate(); err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	id := req.SubscriptionID
	if id == "" {
		id = req.TargetRef
	}
	if id == "" {
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrInvalidArgument, "subscription_id or target_ref is required")
	}
	sub, ok := d.subscriptions[id]
	if !ok {
		if req.Action == domain.SubscriptionActionFollow {
			sub = domain.Subscription{
				SubscriptionID: id,
				AccountID:      d.cfg.AccountID,
				Platform:       d.desc.Platform,
				Name:           id,
				Kind:           "subscription",
			}
		} else {
			return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("subscription %q not found", id))
		}
	}
	switch req.Action {
	case domain.SubscriptionActionFollow:
		d.subscriptions[id] = sub
	case domain.SubscriptionActionUnfollow:
		delete(d.subscriptions, id)
		return provider.HandleSubscriptionResult{Handled: true}, nil
	case domain.SubscriptionActionStar:
		sub.Starred = true
		d.subscriptions[id] = sub
	case domain.SubscriptionActionUnstar:
		sub.Starred = false
		d.subscriptions[id] = sub
	case domain.SubscriptionActionMenuClick:
		return provider.HandleSubscriptionResult{
			Handled:      true,
			Subscription: &sub,
			Extras:       domain.Extras{"menu_key": req.MenuKey},
		}, nil
	}
	cp := sub
	cp.Extras = sub.Extras.Clone()
	return provider.HandleSubscriptionResult{Handled: true, Subscription: &cp}, nil
}

// -----------------------------------------------------------------------------
// 13. CollectionPort
// -----------------------------------------------------------------------------

func cloneColItem(c domain.CollectionItem) domain.CollectionItem {
	out := c
	if len(c.Media) > 0 {
		out.Media = make([]domain.MediaRef, len(c.Media))
		for i, ref := range c.Media {
			out.Media[i] = ref.Clone()
		}
	}
	out.Tags = slices.Clone(c.Tags)
	out.Extras = c.Extras.Clone()
	return out
}

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListCollectionsResult{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	var out []domain.CollectionItem
	for _, item := range d.collections {
		if req.Kind != "" && item.Kind != req.Kind {
			continue
		}
		if req.StarredOnly && !item.Starred {
			continue
		}
		if req.Tag != "" && !slices.Contains(item.Tags, req.Tag) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(item.Title), q) && !strings.Contains(strings.ToLower(item.Text), q) {
			continue
		}
		out = append(out, cloneColItem(item))
	}
	slices.SortFunc(out, func(a, b domain.CollectionItem) int {
		return strings.Compare(a.ItemID, b.ItemID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	return provider.ListCollectionsResult{Items: page, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.CollectionItem{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.CollectionItem{}, err
	}
	item, ok := d.collections[itemID]
	if !ok {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("collection item %q not found", itemID))
	}
	return cloneColItem(item), nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.CollectionItem{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.CollectionItem{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.CollectionItem{}, err
	}
	now := d.now()
	kind := req.Kind
	if kind == "" {
		kind = "note"
	}
	item := cloneColItem(domain.CollectionItem{
		ItemID:    d.nextID("col"),
		AccountID: d.cfg.AccountID,
		Platform:  d.desc.Platform,
		Kind:      kind,
		Title:     req.Title,
		Text:      req.Text,
		SourceID:  req.SourceMessageID,
		Media:     req.Media,
		Tags:      req.Tags,
		CreatedAt: now,
		UpdatedAt: now,
		Extras:    req.Extras,
	})
	d.collections[item.ItemID] = item
	return cloneColItem(item), nil
}

func (d *Driver) UpdateCollection(ctx context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.CollectionItem{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.CollectionItem{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.CollectionItem{}, err
	}
	item, ok := d.collections[req.ItemID]
	if !ok {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("collection item %q not found", req.ItemID))
	}
	if req.Text != nil {
		item.Text = *req.Text
	}
	if req.Starred != nil {
		item.Starred = *req.Starred
	}
	if len(req.AddTags) > 0 {
		for _, t := range req.AddTags {
			if !slices.Contains(item.Tags, t) {
				item.Tags = append(item.Tags, t)
			}
		}
	}
	if len(req.RemoveTags) > 0 {
		item.Tags = slices.DeleteFunc(item.Tags, func(t string) bool {
			return slices.Contains(req.RemoveTags, t)
		})
	}
	item.UpdatedAt = d.now()
	d.collections[req.ItemID] = item
	return cloneColItem(item), nil
}

func (d *Driver) DeleteCollection(ctx context.Context, itemID string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return err
	}
	if _, ok := d.collections[itemID]; !ok {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("collection item %q not found", itemID))
	}
	delete(d.collections, itemID)
	return nil
}

func (d *Driver) ListCollectionTags(ctx context.Context) ([]domain.CollectionTag, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return nil, err
	}
	counts := make(map[string]int64)
	for _, item := range d.collections {
		for _, t := range item.Tags {
			counts[t]++
		}
	}
	out := make([]domain.CollectionTag, 0, len(counts))
	for name, cnt := range counts {
		out = append(out, domain.CollectionTag{TagID: name, Name: name, Count: cnt})
	}
	slices.SortFunc(out, func(a, b domain.CollectionTag) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

// -----------------------------------------------------------------------------
// 14. PaymentPort
// -----------------------------------------------------------------------------

func (d *Driver) ListPayments(ctx context.Context, req provider.ListPaymentsRequest) (provider.ListPaymentsResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListPaymentsResult{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListPaymentsResult{}, err
	}
	var out []domain.PaymentItem
	for _, p := range d.payments {
		if req.Direction != "" && p.Direction != req.Direction {
			continue
		}
		if req.Kind != "" && p.Kind != req.Kind {
			continue
		}
		p.Extras = p.Extras.Clone()
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b domain.PaymentItem) int {
		return strings.Compare(a.PaymentID, b.PaymentID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListPaymentsResult{}, err
	}
	return provider.ListPaymentsResult{Items: page, NextPageToken: next}, nil
}

func (d *Driver) findPaymentLocked(paymentID, messageID string) (string, domain.PaymentItem, bool) {
	if paymentID != "" {
		if p, ok := d.payments[paymentID]; ok {
			return paymentID, p, true
		}
	}
	if messageID != "" {
		for k, p := range d.payments {
			if p.MessageID == messageID {
				return k, p, true
			}
		}
	}
	return "", domain.PaymentItem{}, false
}

func (d *Driver) GetPayment(ctx context.Context, req provider.GetPaymentRequest) (domain.PaymentItem, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.PaymentItem{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.PaymentItem{}, err
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.PaymentItem{}, err
	}
	_, p, ok := d.findPaymentLocked(req.PaymentID, req.MessageID)
	if !ok {
		return domain.PaymentItem{}, domain.WrapError(domain.ErrNotFound, "payment item not found")
	}
	p.Extras = p.Extras.Clone()
	return p, nil
}

func (d *Driver) HandlePayment(ctx context.Context, req provider.HandlePaymentRequest) (domain.PaymentActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.PaymentActionResult{}, ctx.Err()
	}
	if !req.Confirm {
		return domain.PaymentActionResult{}, domain.WrapError(domain.ErrInvalidArgument, "payment action requires confirm=true")
	}
	if !req.Action.Valid() {
		return domain.PaymentActionResult{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid payment action %q", req.Action))
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.PaymentActionResult{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.PaymentActionResult{}, err
	}
	key, p, ok := d.findPaymentLocked(req.PaymentID, req.MessageID)
	if !ok {
		return domain.PaymentActionResult{}, domain.WrapError(domain.ErrNotFound, "payment item not found")
	}
	switch req.Action {
	case domain.PaymentActionAcceptTransfer:
		p.Status = "accepted"
	case domain.PaymentActionRefuseTransfer:
		p.Status = "rejected"
	case domain.PaymentActionOpenRedPacket:
		p.Status = "opened"
	}
	d.payments[key] = p
	cp := p
	cp.Extras = p.Extras.Clone()
	return domain.PaymentActionResult{
		PaymentID: p.PaymentID,
		MessageID: p.MessageID,
		Action:    req.Action,
		Outcome:   "done",
		Status:    p.Status,
		Payment:   &cp,
	}, nil
}
