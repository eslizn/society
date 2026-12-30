package wechatpersonal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/provider/wechat_personal/internal/driver"
	"github.com/eslizn/society/provider/wechat_personal/internal/model"
	"github.com/eslizn/society/provider/wechat_personal/internal/state/msgxml"
)

const (
	nativeMaxMessages          = 10000
	nativeMaxEvents            = 512
	nativeMaxInitContactPages  = 100
	nativeHydrateChunkSize     = 20
	nativeInitialSyncMaxPages  = 8
	nativeInitialSyncBudget    = 20 * time.Second
	nativeSyncRPCTimeout       = 25 * time.Second
	nativeMaxAvatars           = 512
	nativeMaxAvatarBytes       = 32 << 20
	nativeMaxFriendRequests    = 64
	nativeFriendRequestTTL     = 24 * time.Hour
	nativeMaxFriendReqBytes    = 256 << 10
	nativeMaxFriendReqNodes    = 4096
	nativeMaxFriendUserBytes   = 512
	nativeMaxFriendTicketBytes = 65536
	nativeMaxFriendHelloBytes  = 4096
	nativeMaxStatusNotifyBytes = 64 << 10
)

type nativeMessageRecord struct {
	msg        NativeMessage
	msgType    int32
	serverID   string
	peer       string
	sender     string
	outgoing   bool
	createTime int64
	localID    uint64
}

type nativeMessageStore struct {
	mu       sync.Mutex
	byID     map[string]nativeMessageRecord
	byServer map[string]string // peer + "\x00" + serverID -> id
	dedupe   map[string]bool
	idDedupe map[string]string
	order    []string
	limit    int
}

func newNativeMessageStore(limit int) *nativeMessageStore {
	if limit <= 0 {
		limit = nativeMaxMessages
	}
	return &nativeMessageStore{
		byID:     make(map[string]nativeMessageRecord),
		byServer: make(map[string]string),
		dedupe:   make(map[string]bool),
		idDedupe: make(map[string]string),
		limit:    limit,
	}
}

func (s *nativeMessageStore) put(rec nativeMessageRecord, dedupeKey string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := rec.msg.ID
	if id == "" {
		return false
	}
	if _, exists := s.byID[id]; exists {
		return false
	}
	if dedupeKey != "" && s.dedupe[dedupeKey] {
		return false
	}
	if dedupeKey != "" {
		s.dedupe[dedupeKey] = true
		s.idDedupe[id] = dedupeKey
	}
	s.byID[id] = rec
	if rec.peer != "" && rec.serverID != "" {
		s.byServer[rec.peer+"\x00"+rec.serverID] = id
	}
	s.order = append(s.order, id)
	for len(s.order) > s.limit {
		oldest := s.order[0]
		s.order = s.order[1:]
		if old, ok := s.byID[oldest]; ok {
			if old.peer != "" && old.serverID != "" {
				delete(s.byServer, old.peer+"\x00"+old.serverID)
			}
			delete(s.byID, oldest)
		}
		if dk, ok := s.idDedupe[oldest]; ok {
			delete(s.dedupe, dk)
			delete(s.idDedupe, oldest)
		}
	}
	return true
}

func (s *nativeMessageStore) get(id string) (nativeMessageRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.byID[id]
	return rec, ok
}

func (s *nativeMessageStore) markRecalledByServer(peer, serverID string) (NativeMessage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.byServer[peer+"\x00"+serverID]
	if !ok {
		return NativeMessage{}, false
	}
	rec, ok := s.byID[id]
	if !ok {
		return NativeMessage{}, false
	}
	rec.msg.Recalled = true
	rec.msg.Kind = "recalled"
	s.byID[id] = rec
	return rec.msg, true
}

func (s *nativeMessageStore) list(threadID, before, after string, limit int32, cursor string) NativePage[NativeMessage] {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 50
	}
	offset := 0
	if cursor != "" {
		if n, err := strconv.Atoi(cursor); err == nil && n >= 0 {
			offset = n
		}
	}
	var matched []NativeMessage
	seenBefore := before == ""
	for i := len(s.order) - 1; i >= 0; i-- {
		id := s.order[i]
		rec, ok := s.byID[id]
		if !ok {
			continue
		}
		if threadID != "" && rec.peer != threadID {
			continue
		}
		if after != "" && id == after {
			break
		}
		if !seenBefore {
			if id == before {
				seenBefore = true
			}
			continue
		}
		matched = append(matched, rec.msg)
	}
	if offset >= len(matched) {
		return NativePage[NativeMessage]{Items: []NativeMessage{}}
	}
	end := offset + int(limit)
	hasMore := end < len(matched)
	if end > len(matched) {
		end = len(matched)
	}
	next := ""
	if hasMore {
		next = strconv.Itoa(end)
	}
	return NativePage[NativeMessage]{
		Items:      matched[offset:end],
		NextCursor: next,
		HasMore:    hasMore,
	}
}

func (s *nativeMessageStore) search(threadID, query string, limit int32, cursor string) NativePage[NativeMessage] {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 50
	}
	offset := 0
	if cursor != "" {
		if n, err := strconv.Atoi(cursor); err == nil && n >= 0 {
			offset = n
		}
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var matched []NativeMessage
	for i := len(s.order) - 1; i >= 0; i-- {
		rec, ok := s.byID[s.order[i]]
		if !ok {
			continue
		}
		if threadID != "" && rec.peer != threadID {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(rec.msg.Text), q) {
			continue
		}
		matched = append(matched, rec.msg)
	}
	if offset >= len(matched) {
		return NativePage[NativeMessage]{Items: []NativeMessage{}}
	}
	end := offset + int(limit)
	hasMore := end < len(matched)
	if end > len(matched) {
		end = len(matched)
	}
	next := ""
	if hasMore {
		next = strconv.Itoa(end)
	}
	return NativePage[NativeMessage]{
		Items:      matched[offset:end],
		NextCursor: next,
		HasMore:    hasMore,
	}
}

func (s *nativeMessageStore) clear() {
	s.mu.Lock()
	s.byID = make(map[string]nativeMessageRecord)
	s.byServer = make(map[string]string)
	s.dedupe = make(map[string]bool)
	s.idDedupe = make(map[string]string)
	s.order = nil
	s.mu.Unlock()
}

// -----------------------------------------------------------------------------
// Online Inventory Cache
// -----------------------------------------------------------------------------

type invInflight struct {
	done chan struct{}
	err  error
}

type groupDetailMeta struct {
	editor      string
	publishedAt string
}

type nativeInventory struct {
	mu           sync.Mutex
	contactSeq   uint32
	roomSeq      uint32
	modSeq       int64
	contacts     map[string]driver.RuntimeContact
	rooms        map[string]driver.RuntimeRoom
	groupDetails map[string]groupDetailMeta
	avatars      map[string]model.CachedBytes
	avatarOrder  []string
	avatarBytes  int64
	dirty        bool

	sfMu     sync.Mutex
	inFlight map[string]*invInflight
}

func newNativeInventory() *nativeInventory {
	return &nativeInventory{
		contacts:     make(map[string]driver.RuntimeContact),
		rooms:        make(map[string]driver.RuntimeRoom),
		groupDetails: make(map[string]groupDetailMeta),
		avatars:      make(map[string]model.CachedBytes),
		inFlight:     make(map[string]*invInflight),
	}
}

func (o *nativeInventory) clear() {
	o.mu.Lock()
	o.contactSeq = 0
	o.roomSeq = 0
	o.modSeq = 0
	o.contacts = make(map[string]driver.RuntimeContact)
	o.rooms = make(map[string]driver.RuntimeRoom)
	o.groupDetails = make(map[string]groupDetailMeta)
	o.avatars = make(map[string]model.CachedBytes)
	o.avatarOrder = nil
	o.avatarBytes = 0
	o.dirty = false
	o.mu.Unlock()
}

func (o *nativeInventory) doSingleflight(key string, fn func() error) error {
	o.sfMu.Lock()
	if call, ok := o.inFlight[key]; ok {
		o.sfMu.Unlock()
		<-call.done
		return call.err
	}
	call := &invInflight{done: make(chan struct{})}
	o.inFlight[key] = call
	o.sfMu.Unlock()

	call.err = fn()

	o.sfMu.Lock()
	delete(o.inFlight, key)
	close(call.done)
	o.sfMu.Unlock()
	return call.err
}

func (o *nativeInventory) loadSnapshot(state *driver.RuntimeState) {
	if state == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.contactSeq = state.ContactSequence
	o.roomSeq = state.RoomSequence
	for id, c := range state.Contacts {
		if id != "" {
			o.contacts[id] = c
		}
	}
	for id, r := range state.Rooms {
		if id != "" {
			o.rooms[id] = cloneRuntimeRoom(r)
		}
	}
}

func (o *nativeInventory) snapshotIfDirty() (*driver.RuntimeState, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.dirty {
		return nil, false
	}
	o.dirty = false
	contacts := make(map[string]driver.RuntimeContact, len(o.contacts))
	for id, c := range o.contacts {
		contacts[id] = c
	}
	rooms := make(map[string]driver.RuntimeRoom, len(o.rooms))
	for id, r := range o.rooms {
		rooms[id] = cloneRuntimeRoom(r)
	}
	return &driver.RuntimeState{
		Version:         1,
		ContactSequence: o.contactSeq,
		RoomSequence:    o.roomSeq,
		Contacts:        contacts,
		Rooms:           rooms,
	}, true
}

func cloneRuntimeRoom(r driver.RuntimeRoom) driver.RuntimeRoom {
	out := r
	out.AdminIDs = append([]string(nil), r.AdminIDs...)
	out.MemberIDs = append([]string(nil), r.MemberIDs...)
	out.Members = append([]driver.RuntimeRoomMember(nil), r.Members...)
	return out
}

func (o *nativeInventory) sequences() (uint32, uint32) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.contactSeq, o.roomSeq
}

func (o *nativeInventory) setSequences(contactSeq, roomSeq uint32) {
	o.mu.Lock()
	o.contactSeq = contactSeq
	o.roomSeq = roomSeq
	o.dirty = true
	o.mu.Unlock()
}

func (o *nativeInventory) upsertContact(sc driver.SyncContact) {
	if sc.Username == "" || msgxml.IsChatroom(sc.Username) {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	prev := o.contacts[sc.Username]
	next := prev
	next.Username = sc.Username
	if sc.Nickname != "" {
		next.Nickname = sc.Nickname
	}
	if sc.Remark != "" || prev.Remark == "" {
		next.Remark = sc.Remark
	}
	if sc.Alias != "" {
		next.Alias = sc.Alias
	}
	if sc.LargeAvatarURL != "" {
		next.LargeAvatarURL = sc.LargeAvatarURL
	}
	if sc.SmallAvatarURL != "" {
		next.SmallAvatarURL = sc.SmallAvatarURL
	}
	if sc.Sex != 0 {
		next.Sex = sc.Sex
	}
	if sc.Province != "" {
		next.Province = sc.Province
	}
	if sc.City != "" {
		next.City = sc.City
	}
	if sc.Signature != "" {
		next.Signature = sc.Signature
	}
	if sc.BitMask != 0 {
		if sc.BitMask&1 != 0 {
			next.Friend = sc.BitVal&1 != 0
		}
		if sc.BitMask&0x40 != 0 {
			next.Star = sc.BitVal&0x40 != 0
		}
	} else {
		if !prev.Friend {
			next.Friend = sc.BitVal&1 != 0
		}
		if !prev.Star {
			next.Star = sc.BitVal&0x40 != 0
		}
	}
	next.Hydrated = true
	if next == prev {
		return
	}
	o.contacts[sc.Username] = next
	o.dirty = true
}

func (o *nativeInventory) ensureStubContact(username string) {
	if username == "" || msgxml.IsChatroom(username) {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, exists := o.contacts[username]; !exists {
		o.contacts[username] = driver.RuntimeContact{Username: username}
		o.dirty = true
	}
}

func (o *nativeInventory) ensureStubRoom(roomID string) {
	if !msgxml.IsChatroom(roomID) {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, exists := o.rooms[roomID]; !exists {
		o.rooms[roomID] = driver.RuntimeRoom{ID: roomID}
		o.dirty = true
	}
}

func (o *nativeInventory) deleteContact(username string) {
	if username == "" {
		return
	}
	o.mu.Lock()
	if _, ok := o.contacts[username]; ok {
		delete(o.contacts, username)
		o.dirty = true
	}
	o.mu.Unlock()
}

func (o *nativeInventory) upsertRoomFromContact(sc driver.SyncContact) {
	if !msgxml.IsChatroom(sc.Username) {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	next := cloneRuntimeRoom(o.rooms[sc.Username])
	next.ID = sc.Username
	if sc.Nickname != "" {
		next.Topic = sc.Nickname
	}
	if sc.ChatRoomOwner != "" {
		next.Owner = sc.ChatRoomOwner
	}
	if sc.SmallAvatarURL != "" {
		next.AvatarURL = sc.SmallAvatarURL
	} else if sc.LargeAvatarURL != "" && next.AvatarURL == "" {
		next.AvatarURL = sc.LargeAvatarURL
	}
	o.rooms[sc.Username] = next
	o.dirty = true
}

func (o *nativeInventory) applyRoomRoster(roster driver.RoomRoster) {
	if roster.RoomID == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	prev := o.rooms[roster.RoomID]
	next := cloneRuntimeRoom(prev)
	next.ID = roster.RoomID
	if roster.Version != 0 {
		next.RosterVersion = roster.Version
	}
	if roster.Owner != "" {
		next.Owner = roster.Owner
	}
	if roster.HasAdminIDs {
		next.AdminIDs = append([]string(nil), roster.AdminIDs...)
	}
	byID := make(map[string]driver.RuntimeRoomMember, len(prev.Members)+len(roster.Members))
	for _, m := range prev.Members {
		byID[m.Username] = m
	}
	for _, m := range roster.Members {
		entry := byID[m.Username]
		entry.Username = m.Username
		if m.Nickname != "" {
			entry.Nickname = m.Nickname
		}
		if m.RoomDisplayName != "" {
			entry.RoomDisplayName = m.RoomDisplayName
		}
		byID[m.Username] = entry
	}
	if roster.HasFullMemberIDs {
		next.MemberIDs = append([]string(nil), roster.FullMemberIDs...)
	} else if len(roster.Members) > 0 {
		ids := make([]string, 0, len(roster.Members))
		for _, m := range roster.Members {
			ids = append(ids, m.Username)
		}
		next.MemberIDs = ids
	}
	members := make([]driver.RuntimeRoomMember, 0, len(byID))
	if roster.HasFullMemberIDs {
		for _, id := range next.MemberIDs {
			if m, ok := byID[id]; ok {
				members = append(members, m)
			}
		}
	} else {
		for _, m := range byID {
			members = append(members, m)
		}
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Username < members[j].Username })
	next.Members = members
	o.rooms[roster.RoomID] = next
	o.dirty = true
}

func (o *nativeInventory) applyGroupDetail(detail driver.GroupDetail) {
	if detail.GroupID == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	next := cloneRuntimeRoom(o.rooms[detail.GroupID])
	next.ID = detail.GroupID
	next.Announcement = detail.Announcement
	next.HasAnnouncement = true
	o.rooms[detail.GroupID] = next
	meta := groupDetailMeta{editor: detail.Editor}
	if detail.PublishedAt > 0 {
		meta.publishedAt = time.Unix(int64(detail.PublishedAt), 0).UTC().Format(time.RFC3339)
	}
	o.groupDetails[detail.GroupID] = meta
	o.dirty = true
}

func (o *nativeInventory) deleteRoom(roomID string) {
	if roomID == "" {
		return
	}
	o.mu.Lock()
	if _, ok := o.rooms[roomID]; ok {
		delete(o.rooms, roomID)
		delete(o.groupDetails, roomID)
		o.dirty = true
	}
	o.mu.Unlock()
}

func (o *nativeInventory) touchRoomActivity(roomID string, activeAt int64) {
	if !msgxml.IsChatroom(roomID) {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	room := o.rooms[roomID]
	room.ID = roomID
	if activeAt > room.LastActiveAt {
		room.LastActiveAt = activeAt
		o.dirty = true
	} else if _, exists := o.rooms[roomID]; !exists {
		o.dirty = true
	}
	o.rooms[roomID] = room
}

func (o *nativeInventory) touchRoomSyncMod(roomID string) {
	if !msgxml.IsChatroom(roomID) {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.modSeq++
	room := o.rooms[roomID]
	room.ID = roomID
	if room.LastActiveAt < o.modSeq {
		room.LastActiveAt = o.modSeq
		o.dirty = true
	}
	o.rooms[roomID] = room
}

func (o *nativeInventory) getContact(id string) (driver.RuntimeContact, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	c, ok := o.contacts[id]
	return c, ok
}

func (o *nativeInventory) listContacts() []driver.RuntimeContact {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]driver.RuntimeContact, 0, len(o.contacts))
	for _, c := range o.contacts {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out
}

func (o *nativeInventory) getRoom(id string) (driver.RuntimeRoom, groupDetailMeta, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	r, ok := o.rooms[id]
	if !ok {
		return driver.RuntimeRoom{}, groupDetailMeta{}, false
	}
	return cloneRuntimeRoom(r), o.groupDetails[id], true
}

func (o *nativeInventory) getRoomMember(roomID, username string) (driver.RuntimeRoomMember, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	r, ok := o.rooms[roomID]
	if !ok {
		return driver.RuntimeRoomMember{}, false
	}
	for _, m := range r.Members {
		if m.Username == username {
			return m, true
		}
	}
	return driver.RuntimeRoomMember{}, false
}

func (o *nativeInventory) listRooms() []driver.RuntimeRoom {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]driver.RuntimeRoom, 0, len(o.rooms))
	for _, r := range o.rooms {
		out = append(out, cloneRuntimeRoom(r))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (o *nativeInventory) avatarURL(username string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if msgxml.IsChatroom(username) {
		return o.rooms[username].AvatarURL
	}
	c := o.contacts[username]
	return firstNonEmpty(c.SmallAvatarURL, c.LargeAvatarURL)
}

func (o *nativeInventory) getAvatar(username string) (model.CachedBytes, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	entry, ok := o.avatars[username]
	if !ok {
		return model.CachedBytes{}, false
	}
	entry.Bytes = append([]byte(nil), entry.Bytes...)
	return entry, true
}

func (o *nativeInventory) putAvatar(username string, entry model.CachedBytes) {
	if username == "" || len(entry.Bytes) == 0 || int64(len(entry.Bytes)) > nativeMaxAvatarBytes {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if old, ok := o.avatars[username]; ok {
		o.avatarBytes -= int64(len(old.Bytes))
		delete(o.avatars, username)
		for i, k := range o.avatarOrder {
			if k == username {
				o.avatarOrder = append(o.avatarOrder[:i], o.avatarOrder[i+1:]...)
				break
			}
		}
	}
	size := int64(len(entry.Bytes))
	for (len(o.avatarOrder) >= nativeMaxAvatars || o.avatarBytes+size > nativeMaxAvatarBytes) && len(o.avatarOrder) > 0 {
		oldest := o.avatarOrder[0]
		o.avatarOrder = o.avatarOrder[1:]
		if old, ok := o.avatars[oldest]; ok {
			o.avatarBytes -= int64(len(old.Bytes))
			delete(o.avatars, oldest)
		}
	}
	entry.Bytes = append([]byte(nil), entry.Bytes...)
	o.avatars[username] = entry
	o.avatarOrder = append(o.avatarOrder, username)
	o.avatarBytes += size
}

// -----------------------------------------------------------------------------
// Private Incoming Friend Request Store (tickets stay strictly in memory)
// -----------------------------------------------------------------------------

type incomingFriendReq struct {
	id        string
	contactID string
	ticket    string // NEVER serialized or exposed in public structs/events
	hello     string
	stranger  string
	scene     uint32
	timestamp int64
	received  time.Time
}

type incomingFriendReqStore struct {
	mu        sync.Mutex
	byID      map[string]incomingFriendReq
	byContact map[string]string
}

func newIncomingFriendReqStore() *incomingFriendReqStore {
	return &incomingFriendReqStore{
		byID:      make(map[string]incomingFriendReq),
		byContact: make(map[string]string),
	}
}

func (s *incomingFriendReqStore) remember(req incomingFriendReq, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	_, existed := s.byID[req.id]
	if prev, ok := s.byContact[req.contactID]; ok && prev != req.id {
		delete(s.byID, prev)
	}
	for len(s.byID) >= nativeMaxFriendRequests {
		oldestID := ""
		var oldest incomingFriendReq
		for id, it := range s.byID {
			if oldestID == "" || it.received.Before(oldest.received) {
				oldestID, oldest = id, it
			}
		}
		if oldestID == "" {
			break
		}
		s.deleteLocked(oldest)
	}
	req.received = now
	s.byID[req.id] = req
	s.byContact[req.contactID] = req.id
	return !existed
}

func (s *incomingFriendReqStore) get(key string, now time.Time) (incomingFriendReq, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	req, ok := s.byID[key]
	if !ok {
		if id, mapped := s.byContact[key]; mapped {
			req, ok = s.byID[id]
		}
	}
	if !ok {
		return incomingFriendReq{}, false
	}
	if now.Sub(req.received) > nativeFriendRequestTTL {
		s.deleteLocked(req)
		return incomingFriendReq{}, false
	}
	return req, true
}

func (s *incomingFriendReqStore) forget(req incomingFriendReq) {
	s.mu.Lock()
	s.deleteLocked(req)
	s.mu.Unlock()
}

func (s *incomingFriendReqStore) list(now time.Time) []NativeContactRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	out := make([]NativeContactRequest, 0, len(s.byID))
	for _, r := range s.byID {
		out = append(out, NativeContactRequest{
			ID:          r.id,
			PeerID:      r.contactID,
			DisplayName: r.contactID,
			Direction:   "incoming",
			Greeting:    r.hello,
			State:       "pending",
			Actionable:  true,
			UpdatedAt:   time.Unix(r.timestamp, 0).UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out
}

func (s *incomingFriendReqStore) clear() {
	s.mu.Lock()
	s.byID = make(map[string]incomingFriendReq)
	s.byContact = make(map[string]string)
	s.mu.Unlock()
}

func (s *incomingFriendReqStore) deleteLocked(req incomingFriendReq) {
	delete(s.byID, req.id)
	if id, ok := s.byContact[req.contactID]; ok && id == req.id {
		delete(s.byContact, req.contactID)
	}
}

func (s *incomingFriendReqStore) pruneLocked(now time.Time) {
	for _, r := range s.byID {
		if now.Sub(r.received) > nativeFriendRequestTTL {
			s.deleteLocked(r)
		}
	}
}

func parseIncomingFriendRequest(text string) (incomingFriendReq, bool) {
	root, err := msgxml.ParseTree(text, "msg", nativeMaxFriendReqBytes, nativeMaxFriendReqNodes)
	if err != nil || root.Name.Local != "msg" {
		return incomingFriendReq{}, false
	}
	from, ok := msgxml.Attr(root, "fromusername")
	if !ok {
		return incomingFriendReq{}, false
	}
	if from == "" {
		from, _ = msgxml.Attr(root, "encryptusername")
	}
	if !validFriendText(from, nativeMaxFriendUserBytes, false) {
		return incomingFriendReq{}, false
	}
	for _, r := range from {
		if unicode.IsSpace(r) {
			return incomingFriendReq{}, false
		}
	}
	opRaw, _ := msgxml.Attr(root, "opcode")
	opcode, err := strconv.ParseUint(opRaw, 10, 32)
	if err != nil || opcode < 1 || opcode > 6 {
		return incomingFriendReq{}, false
	}
	sceneRaw, _ := msgxml.Attr(root, "scene")
	rawScene, err := strconv.ParseUint(sceneRaw, 10, 32)
	if err != nil || rawScene == 0 {
		return incomingFriendReq{}, false
	}
	ticket, _ := msgxml.Attr(root, "ticket")
	if !validFriendText(ticket, nativeMaxFriendTicketBytes, false) {
		return incomingFriendReq{}, false
	}
	hello, ok := msgxml.Attr(root, "content")
	if !ok || !validFriendText(hello, nativeMaxFriendHelloBytes, true) {
		return incomingFriendReq{}, false
	}
	stranger := ""
	if v, ok := msgxml.Attr(root, "encryptusername"); ok && validFriendText(v, nativeMaxFriendUserBytes, true) {
		stranger = v
	}
	return incomingFriendReq{
		contactID: from,
		ticket:    ticket,
		hello:     hello,
		stranger:  stranger,
		scene:     uint32(rawScene),
	}, true
}

func validFriendText(value string, max int, allowEmpty bool) bool {
	if (!allowEmpty && value == "") || len(value) > max || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// -----------------------------------------------------------------------------
// Event Ring Buffer & Subscriber Fanout
// -----------------------------------------------------------------------------

type eventBroker struct {
	mu      sync.Mutex
	seq     uint64
	ring    []StreamEvent
	ringCap int
	subs    map[uint64]chan StreamEvent
	nextSub uint64
}

func newEventBroker(ringCap int) *eventBroker {
	if ringCap <= 0 {
		ringCap = nativeMaxEvents
	}
	return &eventBroker{
		ringCap: ringCap,
		subs:    make(map[uint64]chan StreamEvent),
	}
}

func (b *eventBroker) publish(ev StreamEvent) {
	b.mu.Lock()
	b.seq++
	cur := strconv.FormatUint(b.seq, 10)
	if ev.ID == "" {
		ev.ID = "ev_" + cur
	}
	ev.Cursor = cur
	if len(b.ring) >= b.ringCap {
		b.ring = append(b.ring[1:], ev)
	} else {
		b.ring = append(b.ring, ev)
	}
	for _, ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	b.mu.Unlock()
}

func (b *eventBroker) subscribe(ctx context.Context, cursor string, newest bool) (<-chan StreamEvent, error) {
	b.mu.Lock()
	var replay []StreamEvent
	if !newest && cursor != "" {
		want, err := strconv.ParseUint(cursor, 10, 64)
		if err != nil {
			b.mu.Unlock()
			return nil, domain.WrapError(domain.ErrCursorExpired, "invalid event stream cursor")
		}
		if len(b.ring) > 0 {
			oldest, _ := strconv.ParseUint(b.ring[0].Cursor, 10, 64)
			if want < oldest-1 {
				b.mu.Unlock()
				return nil, domain.WrapError(domain.ErrCursorExpired, "event stream cursor expired")
			}
			for _, ev := range b.ring {
				seq, _ := strconv.ParseUint(ev.Cursor, 10, 64)
				if seq > want {
					replay = append(replay, ev)
				}
			}
		} else if want > b.seq {
			b.mu.Unlock()
			return nil, domain.WrapError(domain.ErrCursorExpired, "event stream cursor ahead of stream")
		}
	}
	b.nextSub++
	subID := b.nextSub
	ch := make(chan StreamEvent, 128+len(replay))
	for _, ev := range replay {
		ch <- ev
	}
	b.subs[subID] = ch
	b.mu.Unlock()

	go func() {
		<-ctx.Done()
		b.mu.Lock()
		if existing, ok := b.subs[subID]; ok {
			delete(b.subs, subID)
			close(existing)
		}
		b.mu.Unlock()
	}()
	return ch, nil
}

// -----------------------------------------------------------------------------
// Background Sync & Bootstrap Loop
// -----------------------------------------------------------------------------

func (t *NativeTransport) startSyncLoop(sess driver.AccountSession) {
	if t.cfg.DisableSync || sess == nil {
		return
	}
	t.mu.Lock()
	if t.syncCancel != nil {
		t.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.syncCancel = cancel
	t.syncDone = done
	t.mu.Unlock()

	go func() {
		defer func() {
			t.mu.Lock()
			if t.syncDone == done {
				t.syncCancel = nil
				t.syncDone = nil
			}
			t.mu.Unlock()
			close(done)
		}()
		t.runSyncLoop(ctx, sess)
	}()
}

func (t *NativeTransport) stopSyncLoop() {
	t.mu.Lock()
	cancel := t.syncCancel
	done := t.syncDone
	t.syncCancel = nil
	t.syncDone = nil
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (t *NativeTransport) emitJSONEvent(kind, threadID string, payload any) {
	var data json.RawMessage
	if payload != nil {
		if raw, err := json.Marshal(payload); err == nil {
			data = raw
		}
	}
	t.broker.publish(StreamEvent{
		Kind:      kind,
		AccountID: t.cfg.AccountID,
		ThreadID:  threadID,
		Timestamp: t.now().UTC().Format(time.RFC3339),
		Data:      data,
	})
}

func (t *NativeTransport) bootstrapInventory(ctx context.Context, sess driver.AccountSession) {
	if t.cfg.DisableBootstrap {
		return
	}
	if t.runtimeStore != nil {
		if snap, err := t.runtimeStore.LoadRuntimeState(ctx, sess.OwnUsername()); err == nil && snap != nil {
			t.inventory.loadSnapshot(snap)
		}
	}
	inv, ok := sess.(driver.InventorySession)
	if !ok {
		return
	}
	contactSeq, roomSeq := t.inventory.sequences()
	var usernames []string
	seen := make(map[string]bool)
	for page := 0; page < nativeMaxInitContactPages; page++ {
		if ctx.Err() != nil {
			return
		}
		res, err := inv.InitContacts(ctx, contactSeq, roomSeq)
		if err != nil {
			t.emitJSONEvent("init_progress", "", map[string]any{"stage": "bootstrap", "error": err.Error()})
			return
		}
		for _, u := range res.Usernames {
			if u != "" && !seen[u] {
				seen[u] = true
				usernames = append(usernames, u)
			}
		}
		if res.ContactSequence != 0 {
			contactSeq = res.ContactSequence
		}
		if res.RoomSequence != 0 {
			roomSeq = res.RoomSequence
		}
		if !res.More {
			break
		}
	}
	t.inventory.setSequences(contactSeq, roomSeq)
	if self := strings.TrimSpace(sess.OwnUsername()); self != "" && !seen[self] {
		seen[self] = true
		usernames = append(usernames, self)
	}
	for i := 0; i < len(usernames); i += nativeHydrateChunkSize {
		if ctx.Err() != nil {
			return
		}
		end := i + nativeHydrateChunkSize
		if end > len(usernames) {
			end = len(usernames)
		}
		contacts, err := inv.LookupContacts(ctx, usernames[i:end])
		if err != nil {
			break
		}
		for _, sc := range contacts {
			if msgxml.IsChatroom(sc.Username) {
				t.inventory.upsertRoomFromContact(sc)
				t.observed.TouchRoom(sc.Username, sc.Nickname)
			} else {
				t.inventory.upsertContact(sc)
				t.observed.TouchContact(sc.Username, firstNonEmpty(sc.Remark, sc.Nickname))
			}
		}
	}
	_ = t.persistRuntimeState(ctx, sess.OwnUsername())
}

func (t *NativeTransport) persistRuntimeState(ctx context.Context, account string) bool {
	if t.runtimeStore == nil || account == "" {
		return true
	}
	snap, dirty := t.inventory.snapshotIfDirty()
	if !dirty {
		return true
	}
	if err := t.runtimeStore.SaveRuntimeState(ctx, account, snap); err != nil {
		return false
	}
	return true
}

func (t *NativeTransport) runSyncLoop(ctx context.Context, sess driver.AccountSession) {
	t.bootstrapInventory(ctx, sess)

	cursor, err := sess.LoadSyncCursor(ctx)
	if err != nil && ctx.Err() != nil {
		return
	}
	_, isInv := sess.(driver.InventorySession)
	catchupActive := len(cursor) == 0 && isInv

	interval := t.cfg.SyncInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	heartbeatInterval := t.cfg.HeartbeatInterval
	if heartbeatInterval <= 0 {
		heartbeatInterval = 60 * time.Second
	}
	lastHeartbeat := time.Time{}
	backoff := time.Duration(0)
	initialSignaled := false
	var deferred []NativeMessage

	t.emitJSONEvent("init_progress", "", map[string]any{"stage": "sync", "message": "catching up initial sync"})

	for {
		maxPages := 100
		if !initialSignaled {
			maxPages = nativeInitialSyncMaxPages
		}
		pages := 0
		more := false
		passStart := t.now()
		for pages < maxPages {
			if ctx.Err() != nil {
				return
			}
			if push, ok := sess.(driver.PushSession); ok {
				if err := push.Keepalive(ctx); err != nil && ctx.Err() == nil && !errors.Is(err, driver.ErrSessionStopped) {
					t.emitJSONEvent("sync_warning", "", map[string]any{"error": err.Error()})
				}
			}
			rpcCtx, rpcCancel := context.WithTimeout(ctx, nativeSyncRPCTimeout)
			batch, err := sess.Sync(rpcCtx, cursor)
			rpcCancel()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				var rejected *driver.ServiceRejected
				if errors.As(err, &rejected) || errors.Is(err, driver.ErrSessionStopped) {
					t.handleFatalSessionError(sess, err)
					return
				}
				t.emitJSONEvent("sync_warning", "", map[string]any{"error": err.Error()})
				if !initialSignaled {
					if !t.waitForSync(ctx, sess, interval, &backoff) {
						return
					}
					continue
				}
				more = false
				break
			}
			for _, c := range batch.Contacts {
				t.handleSyncContact(c)
			}
			for _, del := range batch.DeletedContacts {
				t.handleSyncDeletedContact(del)
			}
			var pageMsgs []NativeMessage
			for _, m := range batch.Messages {
				if nm, ok := t.processSyncMessage(sess.OwnUsername(), m); ok && !catchupActive {
					if !initialSignaled {
						deferred = append(deferred, nm)
					} else {
						pageMsgs = append(pageMsgs, nm)
					}
				}
			}
			prevCursor := cursor
			cursor = batch.Cursor
			if t.now().Sub(lastHeartbeat) >= heartbeatInterval {
				lastHeartbeat = t.now()
				t.emitJSONEvent("heartbeat", "", map[string]any{"source": "sync"})
			}
			if initialSignaled {
				snapOK := t.persistRuntimeState(ctx, sess.OwnUsername())
				for _, nm := range pageMsgs {
					t.emitJSONEvent("message.committed", nm.ThreadID, nm)
				}
				if snapOK && ctx.Err() == nil {
					_ = sess.SaveSyncCursor(ctx, cursor)
				}
			}
			pages++
			stalled := len(prevCursor) > 0 && bytes.Equal(batch.Cursor, prevCursor) &&
				len(batch.Messages) == 0 && len(batch.Contacts) == 0 && len(batch.DeletedContacts) == 0
			more = batch.Continuation && !stalled
			if !more {
				catchupActive = false
				break
			}
			if !initialSignaled && t.now().Sub(passStart) >= nativeInitialSyncBudget {
				break
			}
		}
		if !initialSignaled {
			initialSignaled = true
			snapOK := t.persistRuntimeState(ctx, sess.OwnUsername())
			t.emitJSONEvent("ready", "", map[string]any{"accountId": t.cfg.AccountID, "buffered": len(deferred)})
			for _, nm := range deferred {
				if ctx.Err() != nil {
					return
				}
				t.emitJSONEvent("message.committed", nm.ThreadID, nm)
			}
			deferred = nil
			if snapOK && ctx.Err() == nil {
				_ = sess.SaveSyncCursor(ctx, cursor)
			}
			if more {
				continue
			}
		} else if more {
			continue
		}
		if !t.waitForSync(ctx, sess, interval, &backoff) {
			return
		}
	}
}

func (t *NativeTransport) handleFatalSessionError(sess driver.AccountSession, err error) {
	t.mu.Lock()
	if t.session == sess {
		t.session = nil
	}
	t.mu.Unlock()
	_ = sess.Close()
	t.emitJSONEvent("session_error", "", map[string]any{"error": err.Error()})
}

func (t *NativeTransport) waitForSync(ctx context.Context, sess driver.AccountSession, interval time.Duration, backoff *time.Duration) bool {
	if push, ok := sess.(driver.PushSession); ok {
		waitCtx, cancel := context.WithTimeout(ctx, interval)
		_, _, err := push.PollPush(waitCtx)
		cancel()
		if ctx.Err() != nil {
			return false
		}
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			if *backoff == 0 {
				*backoff = time.Second
			} else if *backoff < 60*time.Second {
				*backoff *= 2
				if *backoff > 60*time.Second {
					*backoff = 60 * time.Second
				}
			}
			wait := *backoff
			if wait < interval {
				wait = interval
			}
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return false
			case <-timer.C:
				return true
			}
		}
		*backoff = 0
		return true
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (t *NativeTransport) handleSyncContact(sc driver.SyncContact) {
	if sc.Username == "" {
		return
	}
	if msgxml.IsChatroom(sc.Username) {
		t.inventory.upsertRoomFromContact(sc)
		t.inventory.touchRoomSyncMod(sc.Username)
		t.observed.TouchRoom(sc.Username, sc.Nickname)
		t.overlay.ConfirmRoom(sc.Username, sc.Nickname != "", false, false)
		t.emitJSONEvent("thread.updated", sc.Username, map[string]any{"threadId": sc.Username})
		return
	}
	t.inventory.upsertContact(sc)
	t.observed.TouchContact(sc.Username, firstNonEmpty(sc.Remark, sc.Nickname))
	t.overlay.ConfirmContact(sc.Username, sc.Remark)
}

func (t *NativeTransport) handleSyncDeletedContact(username string) {
	if username == "" {
		return
	}
	if msgxml.IsChatroom(username) {
		t.inventory.deleteRoom(username)
		t.overlay.RecordRemoved(username)
		return
	}
	t.inventory.deleteContact(username)
	t.overlay.ForgetContact(username)
}

func splitGroupSenderPrefix(text string) (sender, body string, ok bool) {
	idx := strings.Index(text, ":\n")
	if idx <= 0 || idx > msgxml.MaxMentionIDBytes {
		return "", "", false
	}
	cand := text[:idx]
	if msgxml.IsChatroom(cand) || !msgxml.ValidMentionID(cand) {
		return "", "", false
	}
	return cand, text[idx+2:], true
}

var nativeSyncSeq atomic.Uint64

func nextNativeSeq() uint64 {
	return nativeSyncSeq.Add(1)
}

func (t *NativeTransport) syncLocalMessageID(selfID, dedupeKey string) string {
	if dedupeKey == "" {
		return "nm_" + strconv.FormatUint(nextNativeSeq(), 10)
	}
	sum := sha256.Sum256([]byte(selfID + "\x00" + dedupeKey))
	return "ns_" + strconv.FormatUint(binary.BigEndian.Uint64(sum[:8]), 16)
}

func (t *NativeTransport) resolveSenderName(peer, sender string) string {
	sender = strings.TrimSpace(sender)
	peer = strings.TrimSpace(peer)
	if sender == "" {
		return ""
	}
	ov, _ := t.overlay.Alias(sender)
	ov = strings.TrimSpace(ov)
	var cRemark, cNick string
	if c, hasC := t.inventory.getContact(sender); hasC {
		cRemark = strings.TrimSpace(c.Remark)
		cNick = strings.TrimSpace(c.Nickname)
	}
	if msgxml.IsChatroom(peer) {
		var mAlias, mNick string
		if mem, hasM := t.inventory.getRoomMember(peer, sender); hasM {
			mAlias = strings.TrimSpace(mem.RoomDisplayName)
			mNick = strings.TrimSpace(mem.Nickname)
		}
		if name := firstNonEmpty(mAlias, ov, cRemark, mNick, cNick); name != "" {
			return name
		}
	} else {
		if name := firstNonEmpty(ov, cRemark, cNick); name != "" {
			return name
		}
	}
	if obs, hasObs := t.observed.Contact(sender); hasObs {
		if name := strings.TrimSpace(obs.Name); name != "" && name != sender {
			return name
		}
	}
	if sender == "filehelper" {
		return "文件传输助手"
	}
	return ""
}

func (t *NativeTransport) processSyncMessage(selfID string, m driver.SyncMessage) (NativeMessage, bool) {
	peer := m.Peer
	sender := ""
	if m.SenderID != nil {
		sender = *m.SenderID
	}
	rawText := ""
	if m.Text != nil {
		rawText = *m.Text
	}

	if msgxml.IsChatroom(peer) && !m.Outgoing && sender == "" && rawText != "" && m.Type != 10000 && m.Type != 10002 {
		if gs, body, ok := splitGroupSenderPrefix(rawText); ok {
			sender = gs
			rawText = body
		}
	}
	if sender == "" && !msgxml.IsChatroom(peer) {
		if m.Outgoing {
			sender = selfID
		} else {
			sender = peer
		}
	}

	// Status notify (type 51) updates recent chatroom ordering without emitting a chat message.
	if m.Type == 51 {
		baseTS := m.CreatedAt.Unix()
		if baseTS <= 0 {
			baseTS = t.now().Unix()
		}
		if msgxml.IsChatroom(peer) {
			t.inventory.touchRoomActivity(peer, baseTS)
			t.observed.TouchRoom(peer, "")
		}
		for i, roomID := range extractStatusNotifyRooms(rawText) {
			ts := baseTS - int64(i)
			if ts < 1 {
				ts = 1
			}
			t.inventory.touchRoomActivity(roomID, ts)
			t.observed.TouchRoom(roomID, "")
		}
		return NativeMessage{}, false
	}

	// Incoming friend request (types 37 / 65): retain ticket strictly in memory.
	if (m.Type == 37 || m.Type == 65) && !m.Outgoing && rawText != "" {
		if req, ok := parseIncomingFriendRequest(rawText); ok && req.contactID != selfID {
			if m.DedupeKey != "" {
				req.id = "friendship:" + m.DedupeKey
			} else {
				req.id = "friendship:" + peer + ":" + strconv.FormatInt(m.CreatedAt.Unix(), 10)
			}
			req.timestamp = m.CreatedAt.Unix()
			isNew := t.friendReqs.remember(req, t.now())
			t.observed.TouchContact(req.contactID, "")
			if isNew {
				t.emitJSONEvent("friendship.requested", req.contactID, map[string]any{
					"requestId": req.id,
					"peerId":    req.contactID,
					"greeting":  req.hello,
					"direction": "incoming",
				})
			}
		}
	}

	// Recall notice (type 10002): mark referenced message as recalled if known.
	if m.Type == 10002 && rawText != "" {
		if notice, ok := msgxml.ParseRecallNotice(rawText); ok {
			if notice.Thread != "" {
				peer = notice.Thread
			}
			if updated, hit := t.messages.markRecalledByServer(peer, notice.ServerID); hit {
				t.emitJSONEvent("message.updated", peer, updated)
			}
		}
	}

	msgID := t.syncLocalMessageID(selfID, m.DedupeKey)
	extras := make(map[string]any)
	text := rawText
	kind := ""
	replyTo := ""
	var mentionsJSON json.RawMessage
	var appSubtype *int
	mediaID := ""
	mediaURL := ""
	mimeType := ""
	filename := ""

	switch m.Type {
	case 1:
		kind = "text"
	case 3:
		kind = "image"
		text = ""
		mediaID = "native_msg_" + msgID
		mediaURL = "https://wechat-native.local/v1/media/native_msg_" + msgID
		mimeType = "image/jpeg"
	case 34:
		kind = "voice"
		text = ""
		mediaID = "native_msg_" + msgID
		mediaURL = "https://wechat-native.local/v1/media/native_msg_" + msgID
		mimeType = "audio/silk"
	case 42:
		kind = "contact_card"
		if cid, err := msgxml.ParseContactCard(rawText); err == nil {
			extras["wechat.contact_id"] = cid
			text = cid
		}
	case 43:
		kind = "video"
		text = ""
		mediaID = "native_msg_" + msgID
		mediaURL = "https://wechat-native.local/v1/media/native_msg_" + msgID
		mimeType = "video/mp4"
	case 48:
		kind = "location"
		if loc, err := msgxml.ParseLocationCard(rawText); err == nil {
			extras["wechat.latitude"] = loc.Latitude
			extras["wechat.longitude"] = loc.Longitude
			if loc.Name != "" {
				extras["wechat.location_name"] = loc.Name
			}
			if loc.Address != "" {
				extras["wechat.address"] = loc.Address
			}
			text = firstNonEmpty(loc.Name, loc.Address)
		}
	case 49:
		sub := msgxml.AppSubtype("49", rawText)
		if sub > 0 {
			appSubtype = &sub
		}
		switch {
		case sub == 57:
			if ref, ok := msgxml.ParseReferMessage(rawText); ok {
				kind = "text"
				text = ref.ReplyTitle
				replyTo = ref.SourceMsgID
				extras["wechat.refer_content"] = ref.Content
				if ref.DisplayName != "" {
					extras["wechat.refer_display_name"] = ref.DisplayName
				}
			}
		case sub == 6:
			kind = "file"
			title := msgxml.AttachmentTitle(rawText)
			filename = title
			text = title
			mediaID = "native_msg_" + msgID
			mediaURL = "https://wechat-native.local/v1/media/native_msg_" + msgID
			mimeType = "application/octet-stream"
		case sub >= 3 && sub <= 5:
			kind = "link"
			if card, err := msgxml.ParseLinkCard("49", rawText); err == nil {
				text = firstNonEmpty(card.Title, card.URL)
				if card.Title != "" {
					extras["wechat.title"] = card.Title
				}
				if card.Description != "" {
					extras["wechat.description"] = card.Description
				}
				if card.URL != "" {
					extras["wechat.url"] = card.URL
				}
				if card.ThumbnailURL != "" {
					extras["wechat.thumbnail_url"] = card.ThumbnailURL
				}
			}
		case sub == 33 || sub == 36:
			kind = "mini_program"
			text = msgxml.AttachmentTitle(rawText)
		default:
			kind = "link"
			if title := msgxml.AttachmentTitle(rawText); title != "" {
				text = title
			}
		}
	case 10000:
		kind = "system"
	case 10002:
		kind = "recalled"
	}

	if msgxml.IsChatroom(peer) {
		if mids := msgxml.ParseMentionIDs(m.Source); len(mids) > 0 {
			mentionsJSON, _ = json.Marshal(mids)
			for _, mid := range mids {
				t.observed.TouchContact(mid, "")
			}
		}
		ts := m.CreatedAt.Unix()
		if ts <= 0 {
			ts = t.now().Unix()
		}
		t.inventory.touchRoomActivity(peer, ts)
		t.observed.TouchRoom(peer, "", sender)
	} else {
		t.observed.TouchContact(peer, "")
	}
	if sender != "" {
		t.observed.TouchContact(sender, "")
	}

	// Never expose raw media XML (which carries CDN AES keys) or friend request tickets in Message.Text.
	if (m.Type == 37 || m.Type == 65) && !m.Outgoing {
		text = ""
	}
	if rawText != "" && (m.Type == 3 || m.Type == 34 || m.Type == 43 || m.Type == 49) {
		t.mediaCache.PutXML(msgID, rawText)
	}

	ts := m.CreatedAt.UTC()
	if ts.IsZero() {
		ts = t.now().UTC()
	}
	threadKind := "user"
	if msgxml.IsChatroom(peer) {
		threadKind = "room"
	}
	serverID := ""
	var serverIDPtr *string
	if m.ServerMessageID != nil && *m.ServerMessageID != "" {
		serverID = *m.ServerMessageID
		cp := serverID
		serverIDPtr = &cp
	}
	nm := NativeMessage{
		ID:               msgID,
		AccountID:        t.cfg.AccountID,
		ThreadID:         peer,
		ServerID:         serverIDPtr,
		ThreadKind:       threadKind,
		SenderID:         sender,
		SenderName:       t.resolveSenderName(peer, sender),
		Type:             int(m.Type),
		AppMessageType:   appSubtype,
		Kind:             kind,
		Text:             text,
		MediaID:          mediaID,
		MediaURL:         mediaURL,
		MimeType:         mimeType,
		Filename:         filename,
		ReplyToMessageID: replyTo,
		Mentions:         mentionsJSON,
		IsOutgoing:       m.Outgoing,
		Recalled:         m.Type == 10002,
		Timestamp:        ts.Format(time.RFC3339),
	}
	if len(extras) > 0 {
		nm.Extras = extras
	}
	rec := nativeMessageRecord{
		msg:        nm,
		msgType:    m.Type,
		serverID:   serverID,
		peer:       peer,
		sender:     sender,
		outgoing:   m.Outgoing,
		createTime: ts.Unix(),
	}
	if !t.messages.put(rec, m.DedupeKey) {
		return NativeMessage{}, false
	}
	return nm, true
}

func extractStatusNotifyRooms(raw string) []string {
	if raw == "" || len(raw) > nativeMaxStatusNotifyBytes {
		return nil
	}
	dec := xml.NewDecoder(strings.NewReader(raw))
	var rooms []string
	seen := make(map[string]bool)
	inTarget := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) || err != nil {
			break
		}
		switch el := tok.(type) {
		case xml.StartElement:
			inTarget = el.Name.Local == "username" || el.Name.Local == "StatusNotifyUserName"
		case xml.EndElement:
			if el.Name.Local == "username" || el.Name.Local == "StatusNotifyUserName" {
				inTarget = false
			}
		case xml.CharData:
			if !inTarget {
				continue
			}
			for _, part := range strings.Split(string(el), ",") {
				id := strings.TrimSpace(part)
				if msgxml.IsChatroom(id) && !seen[id] {
					seen[id] = true
					rooms = append(rooms, id)
				}
			}
		}
	}
	return rooms
}
