package douyinpersonal

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
)

// MemoryWebTransport is a deterministic, thread-safe in-memory implementation of
// WebTransport used by TCK and unit tests.
type MemoryWebTransport struct {
	mu            sync.RWMutex
	now           func() time.Time
	seq           int64
	loggedIn      bool
	qrTokens      map[string]bool
	self          WebUserProfile
	users         map[string]WebUserProfile
	conversations map[string]WebConversation
	messages      map[string][]WebIMMessage
	awemes        map[string]WebAweme
	awemeOrder    []string
	comments      map[string][]WebComment
	folders       map[string]WebCollectionFolder
	folderItems   map[string]map[string]bool
	media         map[string]WebMediaObject
}

// NewMemoryWebTransport constructs a seeded in-memory Douyin Web transport.
func NewMemoryWebTransport(now func() time.Time) *MemoryWebTransport {
	if now == nil {
		now = time.Now
	}
	t := now().UTC()
	m := &MemoryWebTransport{
		now:           now,
		loggedIn:      true,
		qrTokens:      make(map[string]bool),
		users:         make(map[string]WebUserProfile),
		conversations: make(map[string]WebConversation),
		messages:      make(map[string][]WebIMMessage),
		awemes:        make(map[string]WebAweme),
		comments:      make(map[string][]WebComment),
		folders:       make(map[string]WebCollectionFolder),
		folderItems:   make(map[string]map[string]bool),
		media:         make(map[string]WebMediaObject),
		self: WebUserProfile{
			UID:            "dy-self-1",
			SecUID:         "MS4wLjABAAAA_self_douyin",
			ShortID:        "100001",
			Nickname:       "Society Douyin Studio",
			Signature:      "Unified social SDK test account",
			AvatarURL:      "https://example.invalid/dy/self.png",
			FollowerCount:  12400,
			FollowingCount: 120,
			TotalFavorited: 98500,
			AwemeCount:     24,
			Verified:       true,
		},
	}

	u1 := WebUserProfile{
		UID:            "dy-user-1",
		SecUID:         "MS4wLjABAAAA_creator_alice",
		ShortID:        "200001",
		Nickname:       "Alice Creator",
		Signature:      "Go & AI short videos",
		AvatarURL:      "https://example.invalid/dy/alice.png",
		FollowerCount:  5300,
		FollowingCount: 88,
		AwemeCount:     42,
		IsFollowing:    true,
	}
	u2 := WebUserProfile{
		UID:            "dy-user-2",
		SecUID:         "MS4wLjABAAAA_creator_bob",
		ShortID:        "200002",
		Nickname:       "Bob Tech",
		Signature:      "Camera reviews",
		AvatarURL:      "https://example.invalid/dy/bob.png",
		FollowerCount:  8900,
		FollowingCount: 41,
		AwemeCount:     19,
		IsFollowing:    false,
	}
	m.users[u1.SecUID] = u1
	m.users[u2.SecUID] = u2

	conv := WebConversation{
		ConversationID:      "conv-dy-1",
		ConversationShortID: "9001",
		PeerUID:             u1.UID,
		PeerSecUID:          u1.SecUID,
		Name:                u1.Nickname,
		AvatarURL:           u1.AvatarURL,
		UnreadCount:         1,
		UpdatedAt:           t,
	}
	m.conversations[conv.ConversationID] = conv
	m.messages[conv.ConversationID] = []WebIMMessage{
		{
			MessageID:      "msg-dy-seed-1",
			ConversationID: conv.ConversationID,
			SenderID:       u1.UID,
			SenderName:     u1.Nickname,
			Kind:           "text",
			Text:           "hello from douyin creator",
			Timestamp:      t.Add(-2 * time.Minute),
		},
	}

	aweme := WebAweme{
		AwemeID:      "7400000000000000001",
		AuthorID:     u1.UID,
		AuthorSecUID: u1.SecUID,
		AuthorName:   u1.Nickname,
		Kind:         "video",
		Title:        "Society Go SDK Walkthrough",
		Desc:         "Zero-dependency Douyin Web provider demo #golang #sdk",
		ShareURL:     "https://www.douyin.com/video/7400000000000000001",
		CoverURL:     "https://example.invalid/dy/cover1.jpg",
		MediaURLs:    []string{"https://example.invalid/dy/video1.mp4"},
		Tags:         []string{"golang", "sdk"},
		DiggCount:    320,
		CommentCount: 15,
		ShareCount:   42,
		CollectCount: 80,
		PlayCount:    12500,
		CreatedAt:    t.Add(-time.Hour),
		Status:       "published",
		Collected:    true,
	}
	m.awemes[aweme.AwemeID] = aweme
	m.awemeOrder = append(m.awemeOrder, aweme.AwemeID)

	m.folders["folder-default"] = WebCollectionFolder{FolderID: "folder-default", Name: "Tech Picks", ItemCount: 1}
	m.folderItems["folder-default"] = map[string]bool{aweme.AwemeID: true}
	return m
}

func (m *MemoryWebTransport) nextID(prefix string) string {
	m.seq++
	return fmt.Sprintf("%s-%d", prefix, m.seq)
}

func (m *MemoryWebTransport) GetQRCode(_ context.Context) (WebQRChallenge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tok := m.nextID("dy-qr")
	m.qrTokens[tok] = true
	return WebQRChallenge{
		Token:     tok,
		QRCodeURL: "https://sso.douyin.com/qr/" + tok,
		ExpiresAt: m.now().UTC().Add(5 * time.Minute),
	}, nil
}

func (m *MemoryWebTransport) CheckQRCode(_ context.Context, token string) (WebQRStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.qrTokens[token] {
		return WebQRStatus{}, domain.WrapError(domain.ErrNotFound, "douyin QR token not found")
	}
	m.loggedIn = true
	return WebQRStatus{
		Status:    "confirmed",
		Cookie:    "sessionid=mem-dy-session; ttwid=mem-ttwid",
		SecUID:    m.self.SecUID,
		UserID:    m.self.UID,
		Nickname:  m.self.Nickname,
		AvatarURL: m.self.AvatarURL,
	}, nil
}

// SeedAweme inserts an aweme item into the in-memory backend for deterministic poller tests.
func (m *MemoryWebTransport) SeedAweme(aw WebAweme) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if aw.AwemeID == "" {
		aw.AwemeID = m.nextID("7400000000000002")
	}
	if aw.Kind == "" {
		aw.Kind = "video"
	}
	if aw.Status == "" {
		aw.Status = "published"
	}
	if aw.CreatedAt.IsZero() {
		aw.CreatedAt = m.now().UTC()
	}
	if aw.ShareURL == "" {
		aw.ShareURL = "https://www.douyin.com/video/" + aw.AwemeID
	}
	m.awemes[aw.AwemeID] = aw
	m.awemeOrder = append([]string{aw.AwemeID}, m.awemeOrder...)
	return aw.AwemeID
}

func (m *MemoryWebTransport) SetCredentials(_ context.Context, creds WebCredentials) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(creds.Cookie) != "" || strings.TrimSpace(creds.MSToken) != "" || strings.TrimSpace(creds.TTWID) != "" {
		m.loggedIn = true
	}
	if strings.TrimSpace(creds.SecUID) != "" {
		m.self.SecUID = strings.TrimSpace(creds.SecUID)
	}
	return nil
}

func (m *MemoryWebTransport) CheckSession(_ context.Context) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.loggedIn, nil
}

func (m *MemoryWebTransport) Logout(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loggedIn = false
	return nil
}

func (m *MemoryWebTransport) GetSelfProfile(_ context.Context) (WebUserProfile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.self, nil
}

func (m *MemoryWebTransport) UpdateSelfProfile(ctx context.Context, displayName, bio, avatarURL string) (WebUserProfile, error) {
	var dnPtr, bioPtr *string
	if displayName != "" {
		dnPtr = &displayName
	}
	if bio != "" {
		bioPtr = &bio
	}
	return m.updateSelfProfileFields(ctx, dnPtr, bioPtr, avatarURL)
}

func (m *MemoryWebTransport) updateSelfProfileFields(_ context.Context, displayName, bio *string, avatarURL string) (WebUserProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if displayName != nil {
		m.self.Nickname = *displayName
	}
	if bio != nil {
		m.self.Signature = *bio
	}
	if avatarURL != "" {
		m.self.AvatarURL = avatarURL
	}
	return m.self, nil
}

func (m *MemoryWebTransport) GetUserProfile(_ context.Context, secUID string) (WebUserProfile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if secUID == m.self.SecUID || secUID == m.self.UID {
		return m.self, nil
	}
	for _, u := range m.users {
		if u.SecUID == secUID || u.UID == secUID {
			return u, nil
		}
	}
	return WebUserProfile{}, domain.WrapError(domain.ErrNotFound, "douyin user not found")
}

func (m *MemoryWebTransport) ListConversations(_ context.Context, pageSize int32, _ string) ([]WebConversation, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WebConversation, 0, len(m.conversations))
	for _, c := range m.conversations {
		out = append(out, c)
		if pageSize > 0 && int32(len(out)) >= pageSize {
			break
		}
	}
	return out, "", nil
}

func (m *MemoryWebTransport) SearchUsers(_ context.Context, query string, pageSize int32, _ string) ([]WebUserProfile, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]WebUserProfile, 0, len(m.users))
	for _, u := range m.users {
		if q == "" || strings.Contains(strings.ToLower(u.Nickname), q) || strings.Contains(strings.ToLower(u.SecUID), q) {
			out = append(out, u)
			if pageSize > 0 && int32(len(out)) >= pageSize {
				break
			}
		}
	}
	return out, "", nil
}

func (m *MemoryWebTransport) ListFollowing(_ context.Context, _ string, pageSize int32, _ string) ([]WebUserProfile, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []WebUserProfile
	for _, u := range m.users {
		if u.IsFollowing {
			out = append(out, u)
			if pageSize > 0 && int32(len(out)) >= pageSize {
				break
			}
		}
	}
	return out, "", nil
}

func (m *MemoryWebTransport) ListFollowers(_ context.Context, _ string, pageSize int32, _ string) ([]WebUserProfile, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []WebUserProfile
	for _, u := range m.users {
		out = append(out, u)
		if pageSize > 0 && int32(len(out)) >= pageSize {
			break
		}
	}
	return out, "", nil
}

func (m *MemoryWebTransport) ListMessages(_ context.Context, conversationID string, pageSize int32, _ string) ([]WebIMMessage, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	msgs := m.messages[conversationID]
	if pageSize > 0 && int32(len(msgs)) > pageSize {
		msgs = msgs[:pageSize]
	}
	out := make([]WebIMMessage, len(msgs))
	copy(out, msgs)
	return out, "", nil
}

func (m *MemoryWebTransport) SendMessage(_ context.Context, conversationID, text, replyToID, shareAwemeID string) (WebIMMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now().UTC()
	kind := "text"
	if shareAwemeID != "" {
		kind = "share_aweme"
	}
	msg := WebIMMessage{
		MessageID:      m.nextID("msg-dy"),
		ConversationID: conversationID,
		SenderID:       m.self.UID,
		SenderName:     m.self.Nickname,
		Kind:           kind,
		Text:           text,
		ShareAwemeID:   shareAwemeID,
		ReplyToID:      replyToID,
		IsOutgoing:     true,
		Timestamp:      now,
	}
	m.messages[conversationID] = append(m.messages[conversationID], msg)
	if conv, ok := m.conversations[conversationID]; ok {
		conv.UpdatedAt = now
		m.conversations[conversationID] = conv
	}
	return msg, nil
}

func (m *MemoryWebTransport) MarkRead(_ context.Context, conversationID, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if conv, ok := m.conversations[conversationID]; ok {
		conv.UnreadCount = 0
		m.conversations[conversationID] = conv
	}
	return nil
}

func (m *MemoryWebTransport) ListFeed(_ context.Context, authorID, query, _, _ string, pageSize int32, _ string) ([]WebAweme, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var out []WebAweme
	for _, id := range m.awemeOrder {
		aw, ok := m.awemes[id]
		if !ok || aw.Status == "deleted" {
			continue
		}
		if authorID != "" && aw.AuthorID != authorID && aw.AuthorSecUID != authorID {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(aw.Title+" "+aw.Desc), q) {
			continue
		}
		out = append(out, aw)
		if pageSize > 0 && int32(len(out)) >= pageSize {
			break
		}
	}
	return out, "", nil
}

func (m *MemoryWebTransport) GetAwemeDetail(_ context.Context, awemeID string) (WebAweme, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	aw, ok := m.awemes[awemeID]
	if !ok || aw.Status == "deleted" {
		return WebAweme{}, domain.WrapError(domain.ErrNotFound, "douyin aweme not found")
	}
	return aw, nil
}

func (m *MemoryWebTransport) PinAweme(_ context.Context, awemeID string, pinned bool) (WebAweme, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	aw, ok := m.awemes[awemeID]
	if !ok || aw.Status == "deleted" {
		return WebAweme{}, domain.WrapError(domain.ErrNotFound, "douyin aweme not found")
	}
	aw.Pinned = pinned
	m.awemes[awemeID] = aw
	return aw, nil
}

func (m *MemoryWebTransport) SetFollow(_ context.Context, targetSecUID string, follow bool) (WebUserProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[targetSecUID]
	if !ok {
		for k, cand := range m.users {
			if cand.UID == targetSecUID {
				u = cand
				targetSecUID = k
				ok = true
				break
			}
		}
	}
	if !ok {
		u = WebUserProfile{
			UID:      targetSecUID,
			SecUID:   targetSecUID,
			Nickname: targetSecUID,
		}
	}
	u.IsFollowing = follow
	m.users[targetSecUID] = u
	return u, nil
}

func (m *MemoryWebTransport) ListComments(_ context.Context, awemeID, parentCommentID string, pageSize int32, _ string) ([]WebComment, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	all := m.comments[awemeID]
	var out []WebComment
	for _, c := range all {
		if parentCommentID != "" && c.ParentCommentID != parentCommentID {
			continue
		}
		out = append(out, c)
		if pageSize > 0 && int32(len(out)) >= pageSize {
			break
		}
	}
	return out, "", nil
}

func (m *MemoryWebTransport) PublishComment(_ context.Context, awemeID, parentCommentID, text string) (WebComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := WebComment{
		CommentID:       m.nextID("cmt-dy"),
		AwemeID:         awemeID,
		ParentCommentID: parentCommentID,
		AuthorID:        m.self.UID,
		AuthorName:      m.self.Nickname,
		AuthorAvatarURL: m.self.AvatarURL,
		Text:            text,
		CreatedAt:       m.now().UTC(),
	}
	m.comments[awemeID] = append(m.comments[awemeID], c)
	if aw, ok := m.awemes[awemeID]; ok {
		aw.CommentCount++
		m.awemes[awemeID] = aw
	}
	return c, nil
}

func (m *MemoryWebTransport) DeleteComment(_ context.Context, awemeID, commentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.comments[awemeID]
	for i, c := range list {
		if c.CommentID == commentID {
			m.comments[awemeID] = append(list[:i], list[i+1:]...)
			return nil
		}
	}
	return domain.WrapError(domain.ErrNotFound, "douyin comment not found")
}

func (m *MemoryWebTransport) PinComment(_ context.Context, awemeID, commentID string, pinned bool) (WebComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.comments[awemeID]
	for i, c := range list {
		if c.CommentID == commentID {
			c.Pinned = pinned
			list[i] = c
			return c, nil
		}
	}
	return WebComment{}, domain.WrapError(domain.ErrNotFound, "douyin comment not found")
}

func (m *MemoryWebTransport) SetAwemeDigg(_ context.Context, awemeID string, like bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	aw, ok := m.awemes[awemeID]
	if !ok {
		return like, nil
	}
	if like && !aw.Liked {
		aw.DiggCount++
	} else if !like && aw.Liked && aw.DiggCount > 0 {
		aw.DiggCount--
	}
	aw.Liked = like
	m.awemes[awemeID] = aw
	return like, nil
}

func (m *MemoryWebTransport) SetCommentDigg(_ context.Context, awemeID, commentID string, like bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.comments[awemeID]
	for i, c := range list {
		if c.CommentID == commentID {
			if like {
				c.DiggCount++
			} else if c.DiggCount > 0 {
				c.DiggCount--
			}
			list[i] = c
			return like, nil
		}
	}
	return like, nil
}

func (m *MemoryWebTransport) findCommentAwemeID(commentID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for awemeID, list := range m.comments {
		for _, c := range list {
			if c.CommentID == commentID {
				return awemeID
			}
		}
	}
	return ""
}

func (m *MemoryWebTransport) UploadMedia(_ context.Context, filename, mimeType string, data []byte, _ string) (WebMediaObject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	uri := m.nextID("tos-cn-v-dy")
	copied := make([]byte, len(data))
	copy(copied, data)
	obj := WebMediaObject{
		URI:      uri,
		URL:      "https://example.invalid/dy/media/" + uri,
		Filename: filename,
		MimeType: mimeType,
		Data:     copied,
	}
	m.media[uri] = obj
	m.media[obj.URL] = obj
	return obj, nil
}

func (m *MemoryWebTransport) DownloadMedia(_ context.Context, uriOrURL string) (WebMediaObject, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	obj, ok := m.media[uriOrURL]
	if !ok {
		return WebMediaObject{}, domain.WrapError(domain.ErrNotFound, "douyin media object not found")
	}
	copied := make([]byte, len(obj.Data))
	copy(copied, obj.Data)
	obj.Data = copied
	return obj, nil
}

func (m *MemoryWebTransport) CreateAweme(_ context.Context, kind, title, desc string, mediaURIs, tags []string, _ int, scheduledAt time.Time) (WebAweme, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now().UTC()
	id := m.nextID("7400000000000001")
	status := "published"
	if !scheduledAt.IsZero() && scheduledAt.After(now) {
		status = "scheduled"
	}
	aw := WebAweme{
		AwemeID:      id,
		AuthorID:     m.self.UID,
		AuthorSecUID: m.self.SecUID,
		AuthorName:   m.self.Nickname,
		Kind:         kind,
		Title:        title,
		Desc:         desc,
		ShareURL:     "https://www.douyin.com/video/" + id,
		MediaURLs:    append([]string(nil), mediaURIs...),
		Tags:         append([]string(nil), tags...),
		CreatedAt:    now,
		ScheduledAt:  scheduledAt,
		Status:       status,
	}
	m.awemes[id] = aw
	m.awemeOrder = append([]string{id}, m.awemeOrder...)
	return aw, nil
}

func (m *MemoryWebTransport) SaveDraft(_ context.Context, kind, title, desc string, mediaURIs, tags []string, _ int) (WebAweme, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now().UTC()
	id := m.nextID("7400000000000draft")
	aw := WebAweme{
		AwemeID:      id,
		AuthorID:     m.self.UID,
		AuthorSecUID: m.self.SecUID,
		AuthorName:   m.self.Nickname,
		Kind:         kind,
		Title:        title,
		Desc:         desc,
		ShareURL:     "https://www.douyin.com/video/" + id,
		MediaURLs:    append([]string(nil), mediaURIs...),
		Tags:         append([]string(nil), tags...),
		CreatedAt:    now,
		Status:       "draft",
	}
	m.awemes[id] = aw
	return aw, nil
}

func (m *MemoryWebTransport) DeleteAweme(_ context.Context, awemeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	aw, ok := m.awemes[awemeID]
	if !ok {
		return domain.WrapError(domain.ErrNotFound, "douyin aweme not found")
	}
	aw.Status = "deleted"
	m.awemes[awemeID] = aw
	return nil
}

func (m *MemoryWebTransport) ListCollectionFolders(_ context.Context) ([]WebCollectionFolder, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WebCollectionFolder, 0, len(m.folders))
	for _, f := range m.folders {
		out = append(out, f)
	}
	return out, nil
}

func (m *MemoryWebTransport) ListFavorites(_ context.Context, folderID string, pageSize int32, _ string) ([]WebAweme, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []WebAweme
	for _, id := range m.awemeOrder {
		aw, ok := m.awemes[id]
		if !ok || aw.Status == "deleted" || !aw.Collected {
			continue
		}
		if folderID != "" && !m.folderItems[folderID][id] {
			continue
		}
		out = append(out, aw)
		if pageSize > 0 && int32(len(out)) >= pageSize {
			break
		}
	}
	return out, "", nil
}

func (m *MemoryWebTransport) SetCollectAweme(_ context.Context, awemeID string, collect bool) (WebAweme, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	aw, ok := m.awemes[awemeID]
	if !ok {
		if !collect {
			return WebAweme{AwemeID: awemeID}, nil
		}
		aw = WebAweme{
			AwemeID:   awemeID,
			Title:     "Collected Aweme " + awemeID,
			Kind:      "video",
			Status:    "published",
			CreatedAt: m.now().UTC(),
		}
		m.awemeOrder = append(m.awemeOrder, awemeID)
	}
	aw.Collected = collect
	if collect {
		aw.CollectCount++
	} else if aw.CollectCount > 0 {
		aw.CollectCount--
	}
	m.awemes[awemeID] = aw
	return aw, nil
}

func (m *MemoryWebTransport) MoveCollectAweme(_ context.Context, awemeID, folderID, folderName string, remove bool) (WebAweme, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if folderID == "" {
		folderID = "folder-default"
	}
	if _, ok := m.folders[folderID]; !ok {
		if folderName == "" {
			folderName = folderID
		}
		m.folders[folderID] = WebCollectionFolder{FolderID: folderID, Name: folderName}
	}
	if m.folderItems[folderID] == nil {
		m.folderItems[folderID] = make(map[string]bool)
	}
	if remove {
		delete(m.folderItems[folderID], awemeID)
	} else {
		m.folderItems[folderID][awemeID] = true
	}
	f := m.folders[folderID]
	f.ItemCount = int64(len(m.folderItems[folderID]))
	m.folders[folderID] = f
	aw, ok := m.awemes[awemeID]
	if !ok {
		aw = WebAweme{AwemeID: awemeID, Collected: !remove}
		m.awemes[awemeID] = aw
	}
	return aw, nil
}
