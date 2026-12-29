package mock

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 3. DirectoryPort
// -----------------------------------------------------------------------------

func (d *Driver) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListTargetsResult{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListTargetsResult{}, err
	}

	q := strings.ToLower(strings.TrimSpace(req.Query))
	out := make([]domain.Target, 0, len(d.targets))
	for _, tgt := range d.targets {
		if req.Kind != "" && tgt.Kind != req.Kind {
			continue
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(tgt.Name), q) &&
				!strings.Contains(strings.ToLower(tgt.Alias), q) &&
				!strings.Contains(strings.ToLower(tgt.TargetID), q) {
				continue
			}
		}
		cp := tgt
		cp.Extras = tgt.Extras.Clone()
		out = append(out, cp)
	}
	slices.SortFunc(out, func(a, b domain.Target) int {
		return strings.Compare(a.TargetID, b.TargetID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListTargetsResult{}, err
	}
	return provider.ListTargetsResult{Targets: page, NextPageToken: next}, nil
}

func (d *Driver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Contact{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Contact{}, err
	}
	c, ok := d.contacts[contactID]
	if !ok {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("contact %q not found", contactID))
	}
	return cloneContact(c), nil
}

func (d *Driver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.SearchContactsResult{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.SearchContactsResult{}, err
	}

	q := strings.ToLower(strings.TrimSpace(req.Query))
	out := make([]domain.Contact, 0, len(d.contacts))
	for _, c := range d.contacts {
		if q != "" {
			if !strings.Contains(strings.ToLower(c.Name), q) &&
				!strings.Contains(strings.ToLower(c.Alias), q) &&
				!strings.Contains(strings.ToLower(c.Handle), q) &&
				!strings.Contains(strings.ToLower(c.ContactID), q) {
				continue
			}
		}
		out = append(out, cloneContact(c))
	}
	slices.SortFunc(out, func(a, b domain.Contact) int {
		return strings.Compare(a.ContactID, b.ContactID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.SearchContactsResult{}, err
	}
	return provider.SearchContactsResult{Contacts: page, NextPageToken: next}, nil
}

func (d *Driver) SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Contact{}, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Contact{}, err
	}
	c, ok := d.contacts[contactID]
	if !ok {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("contact %q not found", contactID))
	}
	c.Alias = alias
	c.UpdatedAt = d.now()
	d.contacts[contactID] = c
	return cloneContact(c), nil
}

func (d *Driver) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.SyncDirectoryResult{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	return provider.SyncDirectoryResult{
		ContactsSynced: int32(len(d.contacts)),
		TargetsSynced:  int32(len(d.targets)),
		SyncedAt:       d.now(),
	}, nil
}

func (d *Driver) HandleFriendship(ctx context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.HandleFriendshipResult{}, ctx.Err()
	}
	if !req.Action.Valid() {
		return provider.HandleFriendshipResult{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid friendship action %q", req.Action))
	}
	if req.ContactID == "" && req.RequestID == "" {
		return provider.HandleFriendshipResult{}, domain.WrapError(domain.ErrInvalidArgument, "contact_id or request_id is required")
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.HandleFriendshipResult{}, err
	}

	cid := req.ContactID
	if cid == "" {
		cid = req.RequestID
	}
	c, exists := d.contacts[cid]
	if !exists {
		c = domain.Contact{
			ContactID: cid,
			AccountID: d.cfg.AccountID,
			Platform:  d.desc.Platform,
			Name:      cid,
		}
	}
	switch req.Action {
	case domain.FriendshipActionAccept, domain.FriendshipActionRequest:
		c.IsFriend = true
	case domain.FriendshipActionReject, domain.FriendshipActionRemove:
		c.IsFriend = false
	}
	c.UpdatedAt = d.now()
	d.contacts[cid] = c
	cp := cloneContact(c)
	return provider.HandleFriendshipResult{Handled: true, Contact: &cp}, nil
}

// -----------------------------------------------------------------------------
// 4. RoomModerationPort
// -----------------------------------------------------------------------------

func (d *Driver) GetRoom(ctx context.Context, roomID string) (domain.Room, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Room{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Room{}, err
	}
	r, ok := d.rooms[roomID]
	if !ok {
		return domain.Room{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", roomID))
	}
	r.Extras = r.Extras.Clone()
	return r, nil
}

func (d *Driver) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListRoomMembersResult{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	if _, ok := d.rooms[req.RoomID]; !ok {
		return provider.ListRoomMembersResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", req.RoomID))
	}

	members := d.roomMembers[req.RoomID]
	out := make([]domain.RoomMember, 0, len(members))
	for _, m := range members {
		cp := m
		cp.Extras = m.Extras.Clone()
		out = append(out, cp)
	}
	slices.SortFunc(out, func(a, b domain.RoomMember) int {
		return strings.Compare(a.MemberID, b.MemberID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	return provider.ListRoomMembersResult{Members: page, NextPageToken: next}, nil
}

func (d *Driver) AddRoomMembers(ctx context.Context, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.RoomMembersMutationResult{}, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	room, ok := d.rooms[req.RoomID]
	if !ok {
		return provider.RoomMembersMutationResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", req.RoomID))
	}
	if d.roomMembers[req.RoomID] == nil {
		d.roomMembers[req.RoomID] = make(map[string]domain.RoomMember)
	}

	var res provider.RoomMembersMutationResult
	now := d.now()
	for _, id := range req.MemberIDs {
		if id == "" || d.roomBanned[req.RoomID][id] {
			res.FailedIDs = append(res.FailedIDs, id)
			continue
		}
		name := id
		if c, exists := d.contacts[id]; exists && c.Name != "" {
			name = c.Name
		}
		d.roomMembers[req.RoomID][id] = domain.RoomMember{
			MemberID: id,
			RoomID:   req.RoomID,
			Name:     name,
			Role:     "member",
			JoinedAt: now,
		}
		res.SucceededIDs = append(res.SucceededIDs, id)
	}
	room.MemberCount = int32(len(d.roomMembers[req.RoomID]))
	d.rooms[req.RoomID] = room
	if tgt, ok := d.targets[req.RoomID]; ok {
		tgt.MemberCount = room.MemberCount
		d.targets[req.RoomID] = tgt
	}
	return res, nil
}

func (d *Driver) RemoveRoomMembers(ctx context.Context, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.RoomMembersMutationResult{}, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	room, ok := d.rooms[req.RoomID]
	if !ok {
		return provider.RoomMembersMutationResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", req.RoomID))
	}

	var res provider.RoomMembersMutationResult
	members := d.roomMembers[req.RoomID]
	for _, id := range req.MemberIDs {
		if _, exists := members[id]; !exists {
			res.FailedIDs = append(res.FailedIDs, id)
			continue
		}
		delete(members, id)
		res.SucceededIDs = append(res.SucceededIDs, id)
	}
	room.MemberCount = int32(len(members))
	d.rooms[req.RoomID] = room
	if tgt, ok := d.targets[req.RoomID]; ok {
		tgt.MemberCount = room.MemberCount
		d.targets[req.RoomID] = tgt
	}
	return res, nil
}

func (d *Driver) SetRoomTopic(ctx context.Context, roomID, topic string) (domain.Room, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Room{}, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Room{}, err
	}
	room, ok := d.rooms[roomID]
	if !ok {
		return domain.Room{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", roomID))
	}
	room.Topic = topic
	d.rooms[roomID] = room
	if tgt, ok := d.targets[roomID]; ok {
		tgt.Name = topic
		d.targets[roomID] = tgt
	}
	room.Extras = room.Extras.Clone()
	return room, nil
}

func (d *Driver) SetRoomAnnounce(ctx context.Context, roomID, announcement string) (domain.Room, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Room{}, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Room{}, err
	}
	room, ok := d.rooms[roomID]
	if !ok {
		return domain.Room{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", roomID))
	}
	room.Announcement = announcement
	d.rooms[roomID] = room
	room.Extras = room.Extras.Clone()
	return room, nil
}

func (d *Driver) RestrictMember(ctx context.Context, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.RestrictMemberResult{}, ctx.Err()
	}
	if !req.Restriction.Valid() {
		return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid restriction %q", req.Restriction))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.RestrictMemberResult{}, err
	}
	room, ok := d.rooms[req.RoomID]
	if !ok {
		return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", req.RoomID))
	}
	if d.roomBanned[req.RoomID] == nil {
		d.roomBanned[req.RoomID] = make(map[string]bool)
	}

	members := d.roomMembers[req.RoomID]
	var expiresAt time.Time
	if req.Duration > 0 {
		expiresAt = d.now().Add(req.Duration)
	}

	switch req.Restriction {
	case domain.MemberRestrictionKindMute:
		m, exists := members[req.MemberID]
		if !exists {
			return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("member %q not in room %q", req.MemberID, req.RoomID))
		}
		m.Muted = true
		members[req.MemberID] = m
	case domain.MemberRestrictionKindUnmute:
		m, exists := members[req.MemberID]
		if !exists {
			return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("member %q not in room %q", req.MemberID, req.RoomID))
		}
		m.Muted = false
		members[req.MemberID] = m
	case domain.MemberRestrictionKindKick:
		if _, exists := members[req.MemberID]; !exists {
			return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("member %q not in room %q", req.MemberID, req.RoomID))
		}
		delete(members, req.MemberID)
		room.MemberCount = int32(len(members))
		d.rooms[req.RoomID] = room
		if t, hasTarget := d.targets[req.RoomID]; hasTarget {
			t.MemberCount = room.MemberCount
			d.targets[req.RoomID] = t
		}
	case domain.MemberRestrictionKindBan:
		delete(members, req.MemberID)
		d.roomBanned[req.RoomID][req.MemberID] = true
		room.MemberCount = int32(len(members))
		d.rooms[req.RoomID] = room
		if t, hasTarget := d.targets[req.RoomID]; hasTarget {
			t.MemberCount = room.MemberCount
			d.targets[req.RoomID] = t
		}
	case domain.MemberRestrictionKindUnban:
		delete(d.roomBanned[req.RoomID], req.MemberID)
	}
	return provider.RestrictMemberResult{Applied: true, ExpiresAt: expiresAt}, nil
}

func (d *Driver) PinMessage(ctx context.Context, req provider.PinMessageRequest) (bool, error) {
	if ctx != nil && ctx.Err() != nil {
		return false, ctx.Err()
	}
	if req.TargetID == "" || req.MessageID == "" {
		return false, domain.WrapError(domain.ErrInvalidArgument, "target_id and message_id must not be empty")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return false, err
	}
	found := false
	for _, m := range d.messages[req.TargetID] {
		if m.MessageID == req.MessageID {
			found = true
			break
		}
	}
	if !found {
		return false, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("message %q not found in target %q", req.MessageID, req.TargetID))
	}
	key := pinKey{targetID: req.TargetID, messageID: req.MessageID}
	if req.Pinned {
		d.pinnedMsgs[key] = true
	} else {
		delete(d.pinnedMsgs, key)
	}
	return req.Pinned, nil
}
