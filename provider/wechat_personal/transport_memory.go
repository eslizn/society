package wechatpersonal

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// minimalPNG is a deterministic 1x1 transparent PNG used for QR codes in simulator mode.
var minimalPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

func memErr(status int, code, msg string) error {
	return mapAgentWeChatError(&APIError{StatusCode: status, Code: code, Message: msg})
}

type memMedia struct {
	id       string
	filename string
	mimeType string
	data     []byte
}

// InMemoryTransport is a pure-Go deterministic simulator of the agent-wechat
// daemon API with seeded WeChat fixtures covering all 12 supported ports.
type InMemoryTransport struct {
	mu        sync.Mutex
	accountID string
	now       func() time.Time
	seq       int64

	loggedIn bool
	ops      map[string]NativeOperation
	profile  OwnProfileView
	status   *OwnTextStatus

	threads     map[string]NativeThread
	messages    map[string]NativeMessage
	msgOrder    []string
	contacts    map[string]NativeContact
	labels      []NativeContactLabel
	requests    map[string]NativeContactRequest
	groups      map[string]NativeGroup
	members     map[string][]NativeGroupMember
	groupPins   map[string]map[string]bool
	moments     map[string]Moment
	momentOrder []string
	momentLikes map[string]bool
	officials   map[string]OfficialAccount
	oaFeed      []OfficialAccountFeedItem
	favorites   map[string]Favorite
	favTags     map[string]int64
	media       map[string]memMedia
	transfers   map[string]NativeTransfer
	redPackets  map[string]RedPacketView
	articles    map[string]MessageArticle

	streams map[int64]chan StreamEvent
}

var _ Transport = (*InMemoryTransport)(nil)

// NewInMemoryTransport creates a seeded deterministic InMemoryTransport.
func NewInMemoryTransport(accountID string, now func() time.Time) *InMemoryTransport {
	if accountID == "" {
		accountID = "wx-sim-1"
	}
	if now == nil {
		now = time.Now
	}
	ts := now().UTC().Format(time.RFC3339)
	t := &InMemoryTransport{
		accountID:   accountID,
		now:         now,
		loggedIn:    true,
		ops:         make(map[string]NativeOperation),
		threads:     make(map[string]NativeThread),
		messages:    make(map[string]NativeMessage),
		contacts:    make(map[string]NativeContact),
		requests:    make(map[string]NativeContactRequest),
		groups:      make(map[string]NativeGroup),
		members:     make(map[string][]NativeGroupMember),
		groupPins:   make(map[string]map[string]bool),
		moments:     make(map[string]Moment),
		momentLikes: make(map[string]bool),
		officials:   make(map[string]OfficialAccount),
		favorites:   make(map[string]Favorite),
		favTags:     make(map[string]int64),
		media:       make(map[string]memMedia),
		transfers:   make(map[string]NativeTransfer),
		redPackets:  make(map[string]RedPacketView),
		articles:    make(map[string]MessageArticle),
		streams:     make(map[int64]chan StreamEvent),
	}

	alias := "society_wx"
	avRev := "av-v1"
	t.profile = OwnProfileView{
		AccountID:       accountID,
		Username:        "wxid_self",
		Alias:           &alias,
		Nickname:        "Society Operator",
		Gender:          "unspecified",
		Region:          OwnProfileRegion{Country: "CN", Province: "Guangdong", City: "Shenzhen"},
		Signature:       "Managed by Society v2",
		PatSuffix:       "bot",
		AvatarAvailable: true,
		AvatarRevision:  &avRev,
		SyncedAt:        ts,
	}
	t.contacts["wxid_alice"] = NativeContact{
		ID: "wxid_alice", Username: "wxid_alice", DisplayName: "Alice Chen", Nickname: "Alice", Remark: "Alice Chen",
		Alias: "alice_wx", Relation: "friend", IsFriend: true,
		Labels: FlexibleTags{"VIP"}, LabelIDs: []int64{1},
		Privacy: &NativeContactPrivacySettings{}, PrivacyVersion: "v1",
		UpdatedAt: ts, Version: "v1",
	}
	t.contacts["wxid_bob"] = NativeContact{
		ID: "wxid_bob", Username: "wxid_bob", DisplayName: "Bob", Nickname: "Bob",
		Relation: "friend", IsFriend: true, Privacy: &NativeContactPrivacySettings{}, PrivacyVersion: "v1",
		UpdatedAt: ts, Version: "v1",
	}
	t.labels = []NativeContactLabel{
		{ID: 1, Name: "VIP", SortOrder: 0},
		{ID: 2, Name: "Engineering", SortOrder: 1},
	}
	t.requests["req-1"] = NativeContactRequest{
		ID: "req-1", PeerID: "wxid_carol", DisplayName: "Carol", Direction: "incoming",
		Greeting: "Hi, I'm Carol", State: "pending", Actionable: true, Version: "1", UpdatedAt: ts,
	}
	roomID := "123456@chatroom"
	t.threads["wxid_alice"] = NativeThread{ID: "wxid_alice", PeerID: "wxid_alice", Kind: "direct", DisplayName: "Alice", ReadStateVersion: "1", LastActivityAt: ts}
	t.threads[roomID] = NativeThread{ID: roomID, PeerID: roomID, Kind: "group", DisplayName: "Society Dev Group", MemberCount: 2, ReadStateVersion: "1", LastActivityAt: ts}
	t.groups[roomID] = NativeGroup{ID: roomID, RoomID: roomID, Name: "Society Dev Group", Topic: "Society Dev Group", DisplayName: "Society Dev Group", Announcement: "Welcome!", OwnerID: "wxid_self", MemberCount: 2, CreatedAt: ts}
	t.members[roomID] = []NativeGroupMember{
		{ID: "wxid_self", Username: "wxid_self", DisplayName: "Society Operator", Nickname: "Society Operator", Role: "owner", JoinedAt: ts},
		{ID: "wxid_alice", Username: "wxid_alice", DisplayName: "Alice", Nickname: "Alice", Role: "member", JoinedAt: ts},
	}
	t.groupPins[roomID] = make(map[string]bool)

	seedMsgs := []NativeMessage{
		{ID: "msg-1", ThreadID: "wxid_alice", ThreadKind: "user", SenderID: "wxid_alice", SenderName: "Alice", Type: 1, Kind: "text", Text: "Hello from WeChat", Timestamp: ts},
		{ID: "msg-audio-1", ThreadID: "wxid_alice", ThreadKind: "user", SenderID: "wxid_alice", SenderName: "Alice", Type: 34, Kind: "audio", Text: "", Timestamp: ts},
		{ID: "msg-link-1", ThreadID: "wxid_alice", ThreadKind: "user", SenderID: "wxid_alice", SenderName: "Alice", Type: 49, Kind: "link", Text: "WeChat Engineering Article", Timestamp: ts},
		{ID: "msg-xfer-1", ThreadID: "wxid_alice", ThreadKind: "user", SenderID: "wxid_alice", SenderName: "Alice", Type: 49, Kind: "payment", Text: "Transfer CNY 88.00", Timestamp: ts},
		{ID: "msg-rp-1", ThreadID: "wxid_alice", ThreadKind: "user", SenderID: "wxid_alice", SenderName: "Alice", Type: 49, Kind: "payment", Text: "Best wishes!", Timestamp: ts},
	}
	for _, m := range seedMsgs {
		t.messages[m.ID] = m
		t.msgOrder = append(t.msgOrder, m.ID)
	}

	t.moments["mom-1"] = Moment{
		ID: "mom-1", AuthorID: "wxid_alice", AuthorName: "Alice", Kind: "text",
		Title: "Sunny Weekend", Text: "Testing agent-wechat moments", CreatedAt: ts,
	}
	t.momentOrder = []string{"mom-1"}
	t.articles["mom-1"] = MessageArticle{
		URL: "https://mp.weixin.qq.com/s/demo-mom-1", Title: "Sunny Weekend", Author: "Alice",
		AccountName: "Society Weekly", PublishedAt: ts, Markdown: "# Sunny Weekend\n\nArticle body.",
	}
	t.articles["msg-link-1"] = MessageArticle{
		URL: "https://mp.weixin.qq.com/s/demo-msg-1", Title: "WeChat Engineering Article", Author: "Society Team",
		AccountName: "Society Weekly", PublishedAt: ts, Markdown: "# WeChat Engineering\n\nDeep dive.",
	}

	t.officials["gh_society"] = OfficialAccount{
		ID: "gh_society", Name: "Society Weekly", Alias: "society_weekly",
		Description: "Official Society updates", Kind: "subscription", Verified: true,
	}
	t.oaFeed = []OfficialAccountFeedItem{
		{ID: "oa-art-1", AccountID: "gh_society", AccountName: "Society Weekly", Title: "Release Notes v2", Digest: "Native protocol support", URL: "https://mp.weixin.qq.com/s/v2", PublishedAt: ts},
	}
	t.favorites["1001"] = Favorite{
		ID: 1001, Type: "note", Kind: "note", Title: "Pinned Note", Text: "Keep this safe", Description: "Keep this safe",
		Tags: FlexibleTags{"work"}, Starred: boolPtr(true), CreatedAt: FlexibleTimestamp(ts), UpdatedAt: FlexibleTimestamp(ts),
	}
	t.favTags["work"] = 1
	xferMsg := t.messages["msg-xfer-1"]
	t.transfers["xfer-1"] = NativeTransfer{
		ID: "xfer-1", MessageID: "msg-xfer-1", ThreadID: "wxid_alice", Direction: "received",
		Status: "pending", AmountText: "88.00", Currency: "CNY", Memo: "Dinner", SenderID: "wxid_alice", ReceiverID: "wxid_self",
		CreatedAt: ts, Message: &xferMsg,
	}
	t.redPackets["rp-1"] = RedPacketView{
		ID: "rp-1", MessageID: "msg-rp-1", ThreadID: "wxid_alice", Kind: "direct",
		RedPacketStatus: "unopened", Status: "unopened", CanOpen: true, CanViewDetails: true,
		AmountText: "6.66", Currency: "CNY", Wishing: "Best wishes!", Greeting: "Best wishes!",
		SenderUsername: "wxid_alice", SenderID: "wxid_alice", CreatedAt: ts,
	}
	return t
}

func (t *InMemoryTransport) nextID(prefix string) string {
	t.seq++
	return fmt.Sprintf("%s-%d", prefix, t.seq)
}

func (t *InMemoryTransport) nowRFC3339() string {
	return t.now().UTC().Format(time.RFC3339)
}

// EmitStreamEvent pushes a synthetic StreamEvent to all active subscribers.
func (t *InMemoryTransport) EmitStreamEvent(ev StreamEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ev.Cursor == "" {
		ev.Cursor = t.nextID("cur")
	}
	if ev.ID == "" {
		ev.ID = ev.Cursor
	}
	if ev.AccountID == "" {
		ev.AccountID = t.accountID
	}
	if ev.Timestamp == "" {
		ev.Timestamp = t.nowRFC3339()
	}
	for _, ch := range t.streams {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (t *InMemoryTransport) GetAccount(context.Context) (AccountSummary, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	status := "auth_required"
	if t.loggedIn {
		status = "online"
	}
	return AccountSummary{
		ID: t.accountID, Username: t.profile.Username, Nickname: t.profile.Nickname,
		Status: status, LoggedIn: t.loggedIn, Connected: t.loggedIn,
	}, nil
}

func (t *InMemoryTransport) GetCapabilities(context.Context) (AccountCapabilities, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return AccountCapabilities{
		AccountID: t.accountID,
		Features:  []string{"messaging", "contacts", "groups", "moments", "official_accounts", "favorites", "profile", "payments"},
	}, nil
}

func (t *InMemoryTransport) StartLogin(_ context.Context, _ LoginRequest) (NativeOperation, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	opID := t.nextID("login")
	op := NativeOperation{
		ID: opID, AccountID: t.accountID, Kind: "login", State: "awaiting_qr",
		QRURL: "/v1/accounts/" + t.accountID + "/account-operations/" + opID + "/qr",
	}
	t.ops[opID] = op
	return op, nil
}

func (t *InMemoryTransport) GetOperation(_ context.Context, operationID string) (NativeOperation, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	op, ok := t.ops[operationID]
	if !ok {
		return NativeOperation{}, memErr(http.StatusNotFound, "not_found", "operation not found")
	}
	return op, nil
}

// CompleteLogin marks a simulator login operation as succeeded and sets loggedIn=true.
func (t *InMemoryTransport) CompleteLogin(operationID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.loggedIn = true
	if op, ok := t.ops[operationID]; ok {
		op.State = "succeeded"
		t.ops[operationID] = op
	}
}

func (t *InMemoryTransport) GetOperationQR(_ context.Context, operationID string) ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.ops[operationID]; !ok {
		return nil, memErr(http.StatusNotFound, "not_found", "operation not found")
	}
	return slices.Clone(minimalPNG), nil
}

func (t *InMemoryTransport) Logout(_ context.Context, _ string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.loggedIn = false
	return nil
}

func (t *InMemoryTransport) Sync(_ context.Context) (NativeOperation, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return NativeOperation{ID: t.nextID("sync"), AccountID: t.accountID, Kind: "sync", State: "succeeded"}, nil
}

func (t *InMemoryTransport) OpenEventStream(ctx context.Context, _ string, _ bool) (<-chan StreamEvent, error) {
	t.mu.Lock()
	id := t.seq + 1
	t.seq = id
	ch := make(chan StreamEvent, 64)
	t.streams[id] = ch
	t.mu.Unlock()
	go func() {
		<-ctx.Done()
		t.mu.Lock()
		delete(t.streams, id)
		close(ch)
		t.mu.Unlock()
	}()
	return ch, nil
}

func (t *InMemoryTransport) GetOwnProfile(_ context.Context, _ bool) (OwnProfileView, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.profile, nil
}

func (t *InMemoryTransport) UpdateOwnProfile(_ context.Context, patch OwnProfilePatchInput) (OwnProfileView, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if patch.Nickname != nil {
		t.profile.Nickname = *patch.Nickname
	}
	if patch.Gender != nil {
		t.profile.Gender = *patch.Gender
	}
	if patch.Region != nil {
		t.profile.Region = *patch.Region
	}
	if patch.Signature != nil {
		t.profile.Signature = *patch.Signature
	}
	if patch.PatSuffix != nil {
		t.profile.PatSuffix = *patch.PatSuffix
	}
	t.profile.SyncedAt = t.nowRFC3339()
	return t.profile, nil
}

func (t *InMemoryTransport) UploadProfileAvatar(context.Context, string, []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	rev := t.nextID("av")
	t.profile.AvatarAvailable = true
	t.profile.AvatarRevision = &rev
	return nil
}

func (t *InMemoryTransport) UploadProfileCover(context.Context, string, []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	rev := t.nextID("cov")
	t.profile.Cover = &OwnProfileCover{Available: true, Revision: &rev}
	return nil
}

func (t *InMemoryTransport) GetProfileQRCode(context.Context) ([]byte, error) {
	return slices.Clone(minimalPNG), nil
}

func (t *InMemoryTransport) GetTextStatus(context.Context) (OwnTextStatusView, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var cp *OwnTextStatus
	if t.status != nil {
		s := *t.status
		cp = &s
	}
	return OwnTextStatusView{AccountID: t.accountID, Status: cp}, nil
}

func (t *InMemoryTransport) SetTextStatus(_ context.Context, _ string, req SetOwnTextStatusInput) (OwnTextStatus, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := OwnTextStatus{
		AccountID:  t.accountID,
		StatusID:   t.nextID("st"),
		IconID:     req.IconID,
		IconLabel:  req.IconLabel,
		Text:       req.Text,
		Visibility: req.Visibility,
		CreatedAt:  t.nowRFC3339(),
		ExpiresAt:  t.now().UTC().Add(24 * time.Hour).Format(time.RFC3339),
	}
	t.status = &st
	return st, nil
}

func (t *InMemoryTransport) ClearTextStatus(context.Context) (OwnTextStatusClearResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var oldPtr *string
	cleared := false
	if t.status != nil {
		old := t.status.StatusID
		oldPtr = &old
		cleared = true
	}
	t.status = nil
	return OwnTextStatusClearResult{AccountID: t.accountID, Cleared: cleared, ClearedStatusID: oldPtr}, nil
}

func (t *InMemoryTransport) SetTyping(_ context.Context, threadID string, req TypingSendRequest) (TypingUpdate, error) {
	mode := req.Mode
	if mode == "" {
		mode = "typing"
	}
	return TypingUpdate{ThreadID: threadID, Active: req.Active, Mode: mode, Delivered: true, Status: "sent"}, nil
}

func (t *InMemoryTransport) ListThreads(_ context.Context, query string, limit int32, _ string) (NativePage[NativeThread], error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var items []NativeThread
	for _, th := range t.threads {
		if q != "" && !strings.Contains(strings.ToLower(th.DisplayName), q) && !strings.Contains(strings.ToLower(th.ID), q) {
			continue
		}
		items = append(items, th)
	}
	if limit > 0 && int(limit) < len(items) {
		items = items[:limit]
	}
	return NativePage[NativeThread]{Items: items}, nil
}

func (t *InMemoryTransport) ListMessages(_ context.Context, threadID, _, _ string, limit int32, _ string) (NativePage[NativeMessage], error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var items []NativeMessage
	for _, id := range t.msgOrder {
		m := t.messages[id]
		if threadID != "" && m.ThreadID != threadID {
			continue
		}
		items = append(items, m)
	}
	if limit > 0 && int(limit) < len(items) {
		items = items[:limit]
	}
	return NativePage[NativeMessage]{Items: items}, nil
}

func (t *InMemoryTransport) SearchMessages(_ context.Context, threadID, query string, limit int32, _ string) (NativePage[NativeMessage], error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var items []NativeMessage
	for _, id := range t.msgOrder {
		m := t.messages[id]
		if threadID != "" && m.ThreadID != threadID {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(m.Text), q) {
			continue
		}
		items = append(items, m)
	}
	if limit > 0 && int(limit) < len(items) {
		items = items[:limit]
	}
	return NativePage[NativeMessage]{Items: items}, nil
}

func (t *InMemoryTransport) GetMessage(_ context.Context, messageID string) (NativeMessage, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, ok := t.messages[messageID]
	if !ok {
		return NativeMessage{}, memErr(http.StatusNotFound, "not_found", "message not found")
	}
	return m, nil
}

func (t *InMemoryTransport) SendMessage(_ context.Context, _ string, intent SendIntent) (NativeMessage, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	id := t.nextID("msg")
	kind := intent.Kind
	if kind == "" {
		kind = "text"
	}
	replyTo := ""
	if intent.Quote != nil {
		replyTo = intent.Quote.MessageID
	}
	m := NativeMessage{
		ID: id, ThreadID: intent.ThreadID, SenderID: t.profile.Username, SenderName: t.profile.Nickname,
		Kind: kind, Text: intent.Text, MediaID: intent.SourceID,
		ReplyToMessageID: replyTo, IsOutgoing: true, Timestamp: t.nowRFC3339(),
	}
	t.messages[id] = m
	t.msgOrder = append(t.msgOrder, id)
	return m, nil
}

func (t *InMemoryTransport) RecallMessage(_ context.Context, _, messageID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, ok := t.messages[messageID]
	if !ok {
		return memErr(http.StatusNotFound, "not_found", "message not found")
	}
	m.Recalled = true
	t.messages[messageID] = m
	return nil
}

func (t *InMemoryTransport) ForwardMessages(_ context.Context, _ string, req ForwardRequest) ([]NativeMessage, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]NativeMessage, 0, len(req.MessageIDs))
	for _, mid := range req.MessageIDs {
		src, ok := t.messages[mid]
		if !ok {
			return nil, memErr(http.StatusNotFound, "not_found", "source message not found")
		}
		id := t.nextID("msg")
		m := src
		m.ID = id
		m.ThreadID = req.Destination
		m.IsOutgoing = true
		m.Timestamp = t.nowRFC3339()
		t.messages[id] = m
		t.msgOrder = append(t.msgOrder, id)
		out = append(out, m)
	}
	return out, nil
}

func (t *InMemoryTransport) MarkRead(_ context.Context, threadID string, _ ThreadReadStateRequest) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	th := t.threads[threadID]
	th.ID = threadID
	th.UnreadCount = 0
	th.MarkedUnread = false
	t.threads[threadID] = th
	return nil
}

func (t *InMemoryTransport) SetThreadUnreadMark(_ context.Context, threadID string, req ThreadUnreadMarkRequest) (NativeThread, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	th := t.threads[threadID]
	th.ID = threadID
	th.MarkedUnread = req.MarkedUnread
	t.threads[threadID] = th
	return th, nil
}

func (t *InMemoryTransport) SetThreadNotifications(_ context.Context, threadID string, req ThreadNotificationsRequest) (NativeThread, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	th := t.threads[threadID]
	th.ID = threadID
	th.Muted = req.Muted
	t.threads[threadID] = th
	return th, nil
}

func (t *InMemoryTransport) SetThreadPin(_ context.Context, threadID string, req ThreadPinRequest) (NativeThread, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	th := t.threads[threadID]
	th.ID = threadID
	th.Pinned = req.Pinned
	t.threads[threadID] = th
	return th, nil
}

func (t *InMemoryTransport) SetThreadFold(_ context.Context, threadID string, req ThreadFoldRequest) (NativeThread, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	th := t.threads[threadID]
	if req.Folded && !th.Muted {
		return NativeThread{}, memErr(http.StatusBadRequest, "fold_requires_mute", "thread must be muted before folding")
	}
	th.ID = threadID
	th.Folded = req.Folded
	t.threads[threadID] = th
	return th, nil
}

func (t *InMemoryTransport) TranslateMessage(_ context.Context, messageID string, req MessageTranslationRequest) (MessageTranslation, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, ok := t.messages[messageID]
	if !ok {
		return MessageTranslation{}, memErr(http.StatusNotFound, "not_found", "message not found")
	}
	lang := req.To
	if lang == "" {
		lang = "en"
	}
	return MessageTranslation{MessageID: messageID, Provider: "wechat", To: lang, Text: "[translated:" + lang + "] " + m.Text}, nil
}

func (t *InMemoryTransport) ClearMessageTranslation(context.Context, string) error { return nil }

func (t *InMemoryTransport) TranscribeMessage(_ context.Context, messageID string) (MessageTranscript, error) {
	return MessageTranscript{MessageID: messageID, Provider: "wechat", Status: "done", Text: "Simulated voice transcript"}, nil
}

func (t *InMemoryTransport) GetMessageArticle(_ context.Context, messageID string, _ int32) (MessageArticle, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if art, ok := t.articles[messageID]; ok {
		return art, nil
	}
	return MessageArticle{Title: "Article " + messageID, URL: "https://mp.weixin.qq.com/s/" + messageID, Markdown: "# " + messageID + "\n\nContent"}, nil
}

func (t *InMemoryTransport) ListContacts(_ context.Context, query string, limit int32, _ string) (NativePage[NativeContact], error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var items []NativeContact
	for _, c := range t.contacts {
		if q != "" && !strings.Contains(strings.ToLower(c.Nickname), q) && !strings.Contains(strings.ToLower(c.ID), q) && !strings.Contains(strings.ToLower(c.Remark), q) {
			continue
		}
		items = append(items, c)
	}
	if limit > 0 && int(limit) < len(items) {
		items = items[:limit]
	}
	return NativePage[NativeContact]{Items: items}, nil
}

func (t *InMemoryTransport) SearchContacts(ctx context.Context, req ContactSearchRequest) (NativePage[NativeContact], error) {
	return t.ListContacts(ctx, req.Query, req.Limit, req.Cursor)
}

func (t *InMemoryTransport) GetContact(_ context.Context, contactID string) (NativeContact, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	c, ok := t.contacts[contactID]
	if !ok {
		return NativeContact{}, memErr(http.StatusNotFound, "not_found", "contact not found")
	}
	return c, nil
}

func (t *InMemoryTransport) UpdateContact(_ context.Context, contactID string, patch ContactPatchRequest) (NativeContact, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	c, ok := t.contacts[contactID]
	if !ok {
		c = NativeContact{ID: contactID, Username: contactID, Nickname: contactID}
	}
	if patch.Remark != nil {
		c.Remark = *patch.Remark
	}
	if patch.Description != nil {
		c.Description = *patch.Description
	}
	if patch.Starred != nil {
		c.Starred = *patch.Starred
	}
	if patch.Blocked != nil {
		c.Blocked = *patch.Blocked
	}
	if patch.Privacy != nil {
		p := *patch.Privacy
		c.Privacy = &p
		c.ChatsOnly = p.ChatsOnly
		c.HideMyFeed = p.HideMyPosts
		c.HideTheirFeed = p.HideTheirPosts
	}
	if patch.LabelIDs != nil {
		c.LabelIDs = slices.Clone(patch.LabelIDs)
	}
	c.UpdatedAt = t.nowRFC3339()
	t.contacts[contactID] = c
	return c, nil
}

func (t *InMemoryTransport) DeleteContact(_ context.Context, contactID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.contacts, contactID)
	return nil
}

func (t *InMemoryTransport) ListContactLabels(context.Context) (NativeContactLabelList, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return NativeContactLabelList{Items: slices.Clone(t.labels)}, nil
}

func (t *InMemoryTransport) CreateContactLabel(_ context.Context, name string) (NativeContactLabel, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return NativeContactLabel{}, memErr(http.StatusBadRequest, "invalid_argument", "label name is required")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var maxID int64
	for _, lbl := range t.labels {
		if lbl.Name == trimmed {
			return NativeContactLabel{}, memErr(http.StatusConflict, "duplicate_entry", "contact label already exists")
		}
		if lbl.ID > maxID {
			maxID = lbl.ID
		}
	}
	lbl := NativeContactLabel{
		ID:        maxID + 1,
		Name:      trimmed,
		SortOrder: int64(len(t.labels) + 1),
	}
	t.labels = append(t.labels, lbl)
	return lbl, nil
}

func (t *InMemoryTransport) DeleteContactLabel(_ context.Context, labelID int64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, lbl := range t.labels {
		if lbl.ID == labelID {
			t.labels = slices.Delete(t.labels, i, i+1)
			return nil
		}
	}
	return memErr(http.StatusNotFound, "not_found", "contact label not found")
}

func (t *InMemoryTransport) ListContactRequests(_ context.Context, direction string, actionableOnly bool, _ string, limit int32, _ string) (NativePage[NativeContactRequest], error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var items []NativeContactRequest
	for _, r := range t.requests {
		if direction != "" && r.Direction != direction {
			continue
		}
		if actionableOnly && !r.Actionable {
			continue
		}
		items = append(items, r)
	}
	if limit > 0 && int(limit) < len(items) {
		items = items[:limit]
	}
	return NativePage[NativeContactRequest]{Items: items}, nil
}

func (t *InMemoryTransport) CreateContactRequest(_ context.Context, _ string, req CreateContactRequestInput) (NativeContactRequest, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	id := t.nextID("req")
	r := NativeContactRequest{ID: id, PeerID: req.RecipientRef, Direction: "outgoing", Greeting: req.Message, State: "pending", UpdatedAt: t.nowRFC3339()}
	t.requests[id] = r
	return r, nil
}

func (t *InMemoryTransport) AcceptContactRequest(_ context.Context, _, requestID string, _ ContactRequestVersionInput) (NativeContact, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, ok := t.requests[requestID]
	if !ok {
		return NativeContact{}, memErr(http.StatusNotFound, "not_found", "request not found")
	}
	r.State = "accepted"
	r.Actionable = false
	t.requests[requestID] = r
	c := NativeContact{ID: r.PeerID, Username: r.PeerID, Nickname: r.DisplayName, Relation: "friend", IsFriend: true, UpdatedAt: t.nowRFC3339()}
	t.contacts[c.ID] = c
	return c, nil
}

func (t *InMemoryTransport) RejectContactRequest(_ context.Context, requestID string, _ ContactRequestVersionInput) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if r, ok := t.requests[requestID]; ok {
		r.State = "rejected"
		r.Actionable = false
		t.requests[requestID] = r
	}
	return nil
}

func (t *InMemoryTransport) GetGroup(_ context.Context, groupID string) (NativeGroup, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	g, ok := t.groups[groupID]
	if !ok {
		return NativeGroup{}, memErr(http.StatusNotFound, "not_found", "group not found")
	}
	return g, nil
}

func (t *InMemoryTransport) ListGroupMembers(_ context.Context, groupID string, limit int32, _ string) (NativePage[NativeGroupMember], error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	items := slices.Clone(t.members[groupID])
	if limit > 0 && int(limit) < len(items) {
		items = items[:limit]
	}
	return NativePage[NativeGroupMember]{Items: items}, nil
}

func (t *InMemoryTransport) CreateGroup(_ context.Context, _ string, req CreateGroupRequest) (NativeGroup, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	id := t.nextID("room") + "@chatroom"
	g := NativeGroup{
		ID: id, RoomID: id, Name: req.Name, Topic: req.Name, DisplayName: req.Name,
		OwnerID: t.profile.Username, MemberCount: int32(len(req.Members) + 1), CreatedAt: t.nowRFC3339(),
	}
	t.groups[id] = g
	t.threads[id] = NativeThread{ID: id, PeerID: id, Kind: "group", DisplayName: req.Name, MemberCount: g.MemberCount, LastActivityAt: g.CreatedAt}
	mem := []NativeGroupMember{{ID: t.profile.Username, Username: t.profile.Username, DisplayName: t.profile.Nickname, Role: "owner"}}
	for _, m := range req.Members {
		mem = append(mem, NativeGroupMember{ID: m, Username: m, DisplayName: m, Role: "member"})
	}
	t.members[id] = mem
	t.groupPins[id] = make(map[string]bool)
	return g, nil
}

func (t *InMemoryTransport) UpdateGroup(_ context.Context, groupID string, req UpdateGroupRequest) (NativeGroup, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	g, ok := t.groups[groupID]
	if !ok {
		return NativeGroup{}, memErr(http.StatusNotFound, "not_found", "group not found")
	}
	if req.Name != nil {
		g.Name = *req.Name
		g.Topic = *req.Name
		g.DisplayName = *req.Name
	}
	if req.Remark != nil {
		g.Remark = *req.Remark
	}
	if req.SavedToContacts != nil {
		g.SavedToContacts = *req.SavedToContacts
	}
	t.groups[groupID] = g
	return g, nil
}

func (t *InMemoryTransport) AddGroupMembers(_ context.Context, _, groupID string, req GroupMembersRequest) ([]string, []string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, m := range req.Members {
		t.members[groupID] = append(t.members[groupID], NativeGroupMember{ID: m, Username: m, DisplayName: m, Role: "member"})
	}
	g := t.groups[groupID]
	g.ID = groupID
	g.RoomID = groupID
	g.MemberCount = int32(len(t.members[groupID]))
	t.groups[groupID] = g
	return slices.Clone(req.Members), nil, nil
}

func (t *InMemoryTransport) RemoveGroupMembers(_ context.Context, _, groupID string, req GroupMembersRequest) ([]string, []string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rem := make(map[string]bool, len(req.Members))
	for _, id := range req.Members {
		rem[id] = true
	}
	cur := t.members[groupID]
	kept := cur[:0]
	for _, m := range cur {
		if !rem[m.ID] {
			kept = append(kept, m)
		}
	}
	t.members[groupID] = kept
	g := t.groups[groupID]
	g.MemberCount = int32(len(kept))
	t.groups[groupID] = g
	return slices.Clone(req.Members), nil, nil
}

func (t *InMemoryTransport) SetGroupAnnouncement(_ context.Context, _, groupID string, req GroupAnnouncementRequest) (NativeGroup, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	g := t.groups[groupID]
	g.ID = groupID
	g.RoomID = groupID
	g.Announcement = req.Text
	t.groups[groupID] = g
	return g, nil
}

func (t *InMemoryTransport) SetGroupMyName(_ context.Context, groupID string, req GroupMyNameRequest) (NativeGroup, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	g := t.groups[groupID]
	g.ID = groupID
	g.RoomID = groupID
	g.MyDisplayName = req.DisplayName
	t.groups[groupID] = g
	return g, nil
}

func (t *InMemoryTransport) SetGroupJoinApproval(_ context.Context, groupID string, req GroupJoinApprovalRequest) (NativeGroup, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	g := t.groups[groupID]
	g.ID = groupID
	g.RoomID = groupID
	g.JoinApproval = req.Required
	t.groups[groupID] = g
	return g, nil
}

func (t *InMemoryTransport) SetGroupAdmin(_ context.Context, groupID, memberID string, admin bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.members[groupID] {
		if t.members[groupID][i].ID == memberID {
			if admin {
				t.members[groupID][i].Role = "admin"
			} else {
				t.members[groupID][i].Role = "member"
			}
		}
	}
	return nil
}

func (t *InMemoryTransport) LeaveGroup(_ context.Context, _, groupID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.groups, groupID)
	delete(t.threads, groupID)
	return nil
}

func (t *InMemoryTransport) PinGroupMessage(_ context.Context, groupID, messageID string, pinned bool) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.groupPins[groupID] == nil {
		t.groupPins[groupID] = make(map[string]bool)
	}
	if pinned {
		t.groupPins[groupID][messageID] = true
		return true, nil
	}
	delete(t.groupPins[groupID], messageID)
	return false, nil
}

func (t *InMemoryTransport) GetGroupQRCode(_ context.Context, groupID string) (GroupQRCodeResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.groups[groupID]; !ok {
		return GroupQRCodeResult{}, memErr(http.StatusNotFound, "not_found", "group not found")
	}
	return GroupQRCodeResult{
		Image: slices.Clone(minimalPNG),
		URL:   "https://weixin.qq.com/g/" + groupID,
	}, nil
}

func (t *InMemoryTransport) ListMoments(_ context.Context, authorID, query string, pinnedOnly bool, limit int32, _ string) (NativePage[Moment], error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var items []Moment
	for _, id := range t.momentOrder {
		m, ok := t.moments[id]
		if !ok {
			continue
		}
		if authorID != "" && m.AuthorID != authorID {
			continue
		}
		if pinnedOnly && !m.Pinned {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(m.Text), q) && !strings.Contains(strings.ToLower(m.Title), q) {
			continue
		}
		items = append(items, m)
	}
	if limit > 0 && int(limit) < len(items) {
		items = items[:limit]
	}
	return NativePage[Moment]{Items: items}, nil
}

func (t *InMemoryTransport) GetMoment(_ context.Context, momentID string, _ bool) (Moment, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, ok := t.moments[momentID]
	if !ok {
		return Moment{}, memErr(http.StatusNotFound, "not_found", "moment not found")
	}
	return m, nil
}

func (t *InMemoryTransport) PostMoment(_ context.Context, _ string, req MomentPostRequest) (Moment, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	id := t.nextID("mom")
	m := Moment{
		ID: id, AuthorID: t.profile.Username, AuthorName: t.profile.Nickname,
		Kind: req.Content.Kind, Title: req.Content.Title, Text: req.Content.Text, URL: req.Content.URL,
		CreatedAt: t.nowRFC3339(),
	}
	t.moments[id] = m
	t.momentOrder = append([]string{id}, t.momentOrder...)
	return m, nil
}

func (t *InMemoryTransport) UpdateMoment(_ context.Context, momentID string, req MomentUpdate) (Moment, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, ok := t.moments[momentID]
	if !ok {
		return Moment{}, memErr(http.StatusNotFound, "not_found", "moment not found")
	}
	m.Pinned = req.Pinned
	t.moments[momentID] = m
	return m, nil
}

func (t *InMemoryTransport) DeleteMoment(_ context.Context, momentID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.moments, momentID)
	return nil
}

func (t *InMemoryTransport) SetMomentLike(_ context.Context, momentID string, liked bool) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.momentLikes[momentID] = liked
	return liked, nil
}

func (t *InMemoryTransport) AddMomentComment(_ context.Context, _, momentID string, req MomentCommentBody) (MomentComment, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m := t.moments[momentID]
	m.ID = momentID
	c := MomentComment{
		ID: t.nextID("mcmt"), MomentID: momentID, ParentCommentID: req.ReplyTo,
		AuthorID: t.profile.Username, AuthorName: t.profile.Nickname, Text: req.Text, CreatedAt: t.nowRFC3339(),
	}
	m.Comments = append(m.Comments, c)
	t.moments[momentID] = m
	return c, nil
}

func (t *InMemoryTransport) DeleteMomentComment(_ context.Context, momentID, commentID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, ok := t.moments[momentID]
	if !ok {
		return nil
	}
	kept := m.Comments[:0]
	for _, c := range m.Comments {
		if c.ID != commentID {
			kept = append(kept, c)
		}
	}
	m.Comments = kept
	t.moments[momentID] = m
	return nil
}

func (t *InMemoryTransport) GetMomentArticle(ctx context.Context, momentID string, itemIndex int32) (MessageArticle, error) {
	return t.GetMessageArticle(ctx, momentID, itemIndex)
}

func (t *InMemoryTransport) ListOfficialAccounts(_ context.Context, kind string, starredOnly bool, limit int32, _ string) (NativePage[OfficialAccount], error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var items []OfficialAccount
	for _, oa := range t.officials {
		if kind != "" && oa.Kind != kind {
			continue
		}
		if starredOnly && !oa.Starred {
			continue
		}
		items = append(items, oa)
	}
	if limit > 0 && int(limit) < len(items) {
		items = items[:limit]
	}
	return NativePage[OfficialAccount]{Items: items}, nil
}

func (t *InMemoryTransport) ListOfficialAccountFeed(_ context.Context, query string, limit int32, _ string) (NativePage[OfficialAccountFeedItem], error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var items []OfficialAccountFeedItem
	for _, it := range t.oaFeed {
		if q != "" && !strings.Contains(strings.ToLower(it.Title), q) {
			continue
		}
		items = append(items, it)
	}
	if limit > 0 && int(limit) < len(items) {
		items = items[:limit]
	}
	return NativePage[OfficialAccountFeedItem]{Items: items}, nil
}

func (t *InMemoryTransport) SearchOfficialAccounts(ctx context.Context, req OfficialAccountSearchRequest) (NativePage[OfficialAccount], error) {
	return t.ListOfficialAccounts(ctx, "", false, req.Limit, req.Cursor)
}

func (t *InMemoryTransport) FollowOfficialAccount(_ context.Context, _ string, req FollowOfficialAccountRequest) (OfficialAccount, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	id := req.ID
	if id == "" {
		id = t.nextID("gh")
	}
	oa := OfficialAccount{ID: id, Name: id, Kind: "subscription"}
	t.officials[id] = oa
	return oa, nil
}

func (t *InMemoryTransport) UnfollowOfficialAccount(_ context.Context, id string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.officials, id)
	return nil
}

func (t *InMemoryTransport) SetOfficialAccountStar(_ context.Context, id string, req OfficialAccountStarRequest) (OfficialAccount, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	oa, ok := t.officials[id]
	if !ok {
		return OfficialAccount{}, memErr(http.StatusNotFound, "not_found", "official account not found")
	}
	oa.Starred = req.Starred
	t.officials[id] = oa
	return oa, nil
}

func (t *InMemoryTransport) ClickOfficialAccountMenu(context.Context, string, string, OfficialAccountMenuClickRequest) error {
	return nil
}

func (t *InMemoryTransport) ListFavorites(_ context.Context, kind, tag string, starredOnly bool, query string, limit int32, _ string) (NativePage[Favorite], error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var items []Favorite
	for _, f := range t.favorites {
		fKind := firstNonEmpty(f.Type, f.Kind)
		if kind != "" && fKind != kind {
			continue
		}
		if tag != "" && !slices.Contains(f.Tags, tag) {
			continue
		}
		if starredOnly && (f.Starred == nil || !*f.Starred) {
			continue
		}
		text := firstNonEmpty(f.Text, f.Description)
		if q != "" && !strings.Contains(strings.ToLower(f.Title+text), q) {
			continue
		}
		items = append(items, f)
	}
	if limit > 0 && int(limit) < len(items) {
		items = items[:limit]
	}
	return NativePage[Favorite]{Items: items}, nil
}

func (t *InMemoryTransport) GetFavorite(_ context.Context, id string) (Favorite, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	f, ok := t.favorites[id]
	if !ok {
		return Favorite{}, memErr(http.StatusNotFound, "not_found", "favorite not found")
	}
	return f, nil
}

func (t *InMemoryTransport) GetFavoriteArticle(ctx context.Context, id string, itemIndex int32) (MessageArticle, error) {
	return t.GetMessageArticle(ctx, id, itemIndex)
}

func (t *InMemoryTransport) CreateFavorite(_ context.Context, _ string, req FavoriteCreateRequest) (Favorite, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seq++
	idNum := 1000 + t.seq
	idKey := strconv.FormatInt(idNum, 10)
	ts := FlexibleTimestamp(t.nowRFC3339())
	f := Favorite{
		ID: idNum, Type: req.Kind, Kind: req.Kind, Title: req.Title, Text: req.Text, Description: req.Text,
		SourceID: req.SourceMessageID, Tags: FlexibleTags(slices.Clone(req.Tags)), CreatedAt: ts, UpdatedAt: ts,
	}
	t.favorites[idKey] = f
	for _, tag := range req.Tags {
		t.favTags[tag]++
	}
	return f, nil
}

func (t *InMemoryTransport) PatchFavorite(_ context.Context, id string, req FavoritePatchRequest) (Favorite, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	f, ok := t.favorites[id]
	if !ok {
		return Favorite{}, memErr(http.StatusNotFound, "not_found", "favorite not found")
	}
	if req.Starred != nil {
		s := *req.Starred
		f.Starred = &s
	}
	for _, ed := range req.TagEdits {
		switch ed.Action {
		case "add":
			if !slices.Contains(f.Tags, ed.Name) {
				f.Tags = append(f.Tags, ed.Name)
				t.favTags[ed.Name]++
			}
		case "remove":
			f.Tags = slices.DeleteFunc(f.Tags, func(s string) bool { return s == ed.Name })
		}
	}
	f.UpdatedAt = FlexibleTimestamp(t.nowRFC3339())
	t.favorites[id] = f
	return f, nil
}

func (t *InMemoryTransport) SetFavoriteNote(_ context.Context, id string, req FavoriteNoteRequest) (FavoriteNoteChange, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	f, ok := t.favorites[id]
	if !ok {
		return FavoriteNoteChange{}, memErr(http.StatusNotFound, "not_found", "favorite not found")
	}
	f.Text = req.Text
	f.Description = req.Text
	f.UpdatedAt = FlexibleTimestamp(t.nowRFC3339())
	t.favorites[id] = f
	return FavoriteNoteChange{ID: f.ID, Outcome: "applied"}, nil
}

func (t *InMemoryTransport) DeleteFavorite(_ context.Context, id string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.favorites, id)
	return nil
}

func (t *InMemoryTransport) ListFavoriteTags(context.Context) ([]FavoriteTag, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []FavoriteTag
	var idx int64 = 1
	for name, cnt := range t.favTags {
		out = append(out, FavoriteTag{ID: idx, Name: name, ItemCount: cnt, Count: cnt})
		idx++
	}
	return out, nil
}

func (t *InMemoryTransport) UploadMedia(_ context.Context, filename, mimeType string, data []byte) (OwnedMediaSource, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	id := t.nextID("med")
	t.media[id] = memMedia{id: id, filename: filename, mimeType: mimeType, data: slices.Clone(data)}
	return OwnedMediaSource{ID: id, Filename: filename, MimeType: mimeType, SizeBytes: int64(len(data))}, nil
}

func (t *InMemoryTransport) DownloadMedia(_ context.Context, mediaID string) (io.ReadCloser, string, string, int64, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, ok := t.media[mediaID]
	if !ok {
		return nil, "", "", 0, memErr(http.StatusNotFound, "not_found", "media not found")
	}
	return io.NopCloser(bytes.NewReader(m.data)), m.mimeType, m.filename, int64(len(m.data)), nil
}

func (t *InMemoryTransport) CreateDownload(_ context.Context, req DownloadRequest) (MediaJob, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, ok := t.media[req.MediaID]
	if !ok {
		return MediaJob{}, memErr(http.StatusNotFound, "not_found", "media not found")
	}
	return MediaJob{ID: m.id, State: "succeeded", MediaID: m.id, MimeType: m.mimeType, Filename: m.filename, SizeBytes: int64(len(m.data))}, nil
}

func (t *InMemoryTransport) GetDownloadContent(ctx context.Context, jobID string) (io.ReadCloser, string, string, int64, error) {
	return t.DownloadMedia(ctx, jobID)
}

func (t *InMemoryTransport) ListTransfers(_ context.Context, direction string, limit int32, _ string) (NativePage[NativeTransfer], error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var items []NativeTransfer
	for _, x := range t.transfers {
		if direction != "" && x.Direction != direction {
			continue
		}
		items = append(items, x)
	}
	if limit > 0 && int(limit) < len(items) {
		items = items[:limit]
	}
	return NativePage[NativeTransfer]{Items: items}, nil
}

func (t *InMemoryTransport) AcceptTransfer(_ context.Context, _, messageID string) (TransferActionResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, x := range t.transfers {
		if x.MessageID == messageID || x.ID == messageID {
			x.Status = "accepted"
			t.transfers[id] = x
			return TransferActionResult{MessageID: x.MessageID, Outcome: "done", Sent: true, TransferStatus: "accepted", Status: "accepted", Transfer: &x}, nil
		}
	}
	return TransferActionResult{}, memErr(http.StatusNotFound, "not_found", "transfer not found")
}

func (t *InMemoryTransport) RefuseTransfer(_ context.Context, _, messageID string) (TransferActionResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, x := range t.transfers {
		if x.MessageID == messageID || x.ID == messageID {
			x.Status = "refused"
			t.transfers[id] = x
			return TransferActionResult{MessageID: x.MessageID, Outcome: "done", Sent: true, TransferStatus: "refused", Status: "refused", Transfer: &x}, nil
		}
	}
	return TransferActionResult{}, memErr(http.StatusNotFound, "not_found", "transfer not found")
}

func (t *InMemoryTransport) GetRedPacket(_ context.Context, messageID string) (RedPacketView, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, rp := range t.redPackets {
		if rp.MessageID == messageID || rp.ID == messageID {
			return rp, nil
		}
	}
	return RedPacketView{}, memErr(http.StatusNotFound, "not_found", "red packet not found")
}

func (t *InMemoryTransport) OpenRedPacket(_ context.Context, _, messageID string) (RedPacketOpenResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, rp := range t.redPackets {
		if rp.MessageID == messageID || rp.ID == messageID {
			rp.Status = "opened"
			rp.RedPacketStatus = "opened"
			t.redPackets[id] = rp
			return RedPacketOpenResult{MessageID: rp.MessageID, Outcome: "done", Sent: true, RedPacketStatus: "opened", Status: "opened", RedPacket: &rp}, nil
		}
	}
	return RedPacketOpenResult{}, memErr(http.StatusNotFound, "not_found", "red packet not found")
}
