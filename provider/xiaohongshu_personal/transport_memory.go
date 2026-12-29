package xiaohongshupersonal

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
)

// MemoryTransport is a deterministic, thread-safe in-memory Transport used by
// TCK and unit tests.
type MemoryTransport struct {
	mu         sync.RWMutex
	now        func() time.Time
	seq        int64
	loggedIn   bool
	qrSessions map[string]string
	self       UserProfile
	users      map[string]UserProfile
	notes      map[string]Note
	noteOrder  []string
	comments   map[string][]Comment
	media      map[string]MediaObject
	boards     []string
}

// NewMemoryTransport constructs a seeded in-memory Xiaohongshu transport.
func NewMemoryTransport(now func() time.Time) *MemoryTransport {
	if now == nil {
		now = time.Now
	}
	t := now().UTC()
	m := &MemoryTransport{
		now:        now,
		loggedIn:   true,
		qrSessions: make(map[string]string),
		users:      make(map[string]UserProfile),
		notes:      make(map[string]Note),
		comments:   make(map[string][]Comment),
		media:      make(map[string]MediaObject),
		boards:     []string{"AI Notes", "Go SDK", "Travel"},
		self: UserProfile{
			UserID:         "xhs-self-1",
			RedID:          "society_xhs",
			Nickname:       "Society RedNote",
			Desc:           "Zero-dependency Go SDK account",
			AvatarURL:      "https://example.invalid/xhs/self.png",
			FollowerCount:  3400,
			FollowingCount: 64,
			LikedCount:     18900,
			CollectedCount: 6200,
		},
	}

	u1 := UserProfile{
		UserID:         "xhs-user-1",
		RedID:          "alice_notes",
		Nickname:       "Alice RedNote",
		Desc:           "Tech & Lifestyle notes",
		AvatarURL:      "https://example.invalid/xhs/alice.png",
		FollowerCount:  12000,
		FollowingCount: 150,
		IsFollowing:    true,
	}
	u2 := UserProfile{
		UserID:         "xhs-user-2",
		RedID:          "bob_design",
		Nickname:       "Bob Design",
		Desc:           "Minimal UI inspiration",
		AvatarURL:      "https://example.invalid/xhs/bob.png",
		FollowerCount:  8200,
		FollowingCount: 90,
		IsFollowing:    false,
	}
	m.users[u1.UserID] = u1
	m.users[u2.UserID] = u2

	n := Note{
		NoteID:       "670000000000000000000001",
		XSecToken:    "xsec-seed-token",
		XSecSource:   "pc_feed",
		AuthorID:     u1.UserID,
		AuthorName:   u1.Nickname,
		Kind:         "normal",
		Title:        "Pure Go Social SDK Guide",
		Desc:         "Building clean multi-platform adapters in Go #golang #xiaohongshu",
		ShareURL:     "https://www.xiaohongshu.com/explore/670000000000000000000001",
		CoverURL:     "https://example.invalid/xhs/cover1.jpg",
		MediaURLs:    []string{"https://example.invalid/xhs/img1.jpg"},
		Tags:         []string{"golang", "xiaohongshu"},
		LikedCount:   210,
		CollectCount: 145,
		CommentCount: 12,
		ShareCount:   34,
		CreatedAt:    t.Add(-time.Hour),
		Status:       "published",
		Collected:    true,
	}
	m.notes[n.NoteID] = n
	m.noteOrder = append(m.noteOrder, n.NoteID)
	return m
}

func (m *MemoryTransport) nextID(prefix string) string {
	m.seq++
	return fmt.Sprintf("%s-%d", prefix, m.seq)
}

func (m *MemoryTransport) CreateQRCode(_ context.Context) (QRChallenge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	qrID := m.nextID("xhs-qr")
	code := "123456"
	m.qrSessions[qrID] = code
	return QRChallenge{
		QRID:      qrID,
		Code:      code,
		URL:       "https://www.xiaohongshu.com/mobile/login?qrId=" + qrID,
		ExpiresAt: m.now().UTC().Add(5 * time.Minute),
	}, nil
}

func (m *MemoryTransport) CheckQRCode(_ context.Context, qrID, _ string) (QRStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.qrSessions[qrID]; !ok {
		return QRStatus{}, domain.WrapError(domain.ErrNotFound, "xiaohongshu QR session not found")
	}
	m.loggedIn = true
	return QRStatus{
		CodeStatus: 2,
		WebSession: "mem-web-session",
		UserID:     m.self.UserID,
		Nickname:   m.self.Nickname,
		Cookie:     "a1=" + GenerateA1(m.now()) + "; web_session=mem-web-session",
	}, nil
}

func (m *MemoryTransport) SendSMSCode(_ context.Context, phone string) error {
	if strings.TrimSpace(phone) == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "phone is required")
	}
	return nil
}

func (m *MemoryTransport) LoginSMSCode(_ context.Context, _, code string) (UserProfile, error) {
	if strings.TrimSpace(code) == "" {
		return UserProfile{}, domain.WrapError(domain.ErrInvalidArgument, "SMS code is required")
	}
	m.mu.Lock()
	m.loggedIn = true
	self := m.self
	m.mu.Unlock()
	return self, nil
}

// SeedNote inserts a note into the in-memory backend for deterministic poller tests.
func (m *MemoryTransport) SeedNote(n Note) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n.NoteID == "" {
		n.NoteID = m.nextID("67000000000000000002")
	}
	if n.Kind == "" {
		n.Kind = "normal"
	}
	if n.Status == "" {
		n.Status = "published"
	}
	if n.CreatedAt.IsZero() {
		n.CreatedAt = m.now().UTC()
	}
	if n.ShareURL == "" {
		n.ShareURL = "https://www.xiaohongshu.com/explore/" + n.NoteID
	}
	m.notes[n.NoteID] = n
	m.noteOrder = append([]string{n.NoteID}, m.noteOrder...)
	return n.NoteID
}

func (m *MemoryTransport) SetCredentials(_ context.Context, creds Credentials) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(creds.Cookie) != "" || strings.TrimSpace(creds.WebSession) != "" {
		m.loggedIn = true
	}
	return nil
}

func (m *MemoryTransport) CheckSession(_ context.Context) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.loggedIn, nil
}

func (m *MemoryTransport) Logout(_ context.Context) error {
	m.mu.Lock()
	m.loggedIn = false
	m.mu.Unlock()
	return nil
}

func (m *MemoryTransport) GetSelfInfo(_ context.Context) (UserProfile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.self, nil
}

func (m *MemoryTransport) UpdateSelfProfile(ctx context.Context, displayName, bio, avatarURL string) (UserProfile, error) {
	var dnPtr, bioPtr *string
	if displayName != "" {
		dnPtr = &displayName
	}
	if bio != "" {
		bioPtr = &bio
	}
	return m.updateSelfProfileFields(ctx, dnPtr, bioPtr, avatarURL)
}

func (m *MemoryTransport) updateSelfProfileFields(_ context.Context, displayName, bio *string, avatarURL string) (UserProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if displayName != nil {
		m.self.Nickname = *displayName
	}
	if bio != nil {
		m.self.Desc = *bio
	}
	if avatarURL != "" {
		m.self.AvatarURL = avatarURL
	}
	return m.self, nil
}

func (m *MemoryTransport) GetAccountStats(_ context.Context) (AccountStats, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return AccountStats{
		FollowerCount:  m.self.FollowerCount,
		FollowingCount: m.self.FollowingCount,
		TotalLikes:     m.self.LikedCount,
		TotalCollects:  m.self.CollectedCount,
		TotalViews:     42500,
		NoteCount:      int64(len(m.notes)),
	}, nil
}

func (m *MemoryTransport) GetUserInfo(_ context.Context, userID string) (UserProfile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if userID == m.self.UserID {
		return m.self, nil
	}
	u, ok := m.users[userID]
	if !ok {
		return UserProfile{}, domain.WrapError(domain.ErrNotFound, "xiaohongshu user not found")
	}
	return u, nil
}

func (m *MemoryTransport) SearchUsers(_ context.Context, query string, pageSize int32, _ string) ([]UserProfile, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var out []UserProfile
	for _, u := range m.users {
		if q == "" || strings.Contains(strings.ToLower(u.Nickname), q) || strings.Contains(strings.ToLower(u.RedID), q) {
			out = append(out, u)
			if pageSize > 0 && int32(len(out)) >= pageSize {
				break
			}
		}
	}
	return out, "", nil
}

func (m *MemoryTransport) ListConnections(_ context.Context, pageSize int32, _ string) ([]UserProfile, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []UserProfile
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

func (m *MemoryTransport) ListHomeFeed(_ context.Context, _ string, pageSize int32, _ string) ([]Note, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Note
	for _, id := range m.noteOrder {
		n, ok := m.notes[id]
		if !ok || n.Status == "deleted" {
			continue
		}
		out = append(out, n)
		if pageSize > 0 && int32(len(out)) >= pageSize {
			break
		}
	}
	return out, "", nil
}

func (m *MemoryTransport) ListUserPosted(_ context.Context, userID string, pageSize int32, _ string) ([]Note, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Note
	for _, id := range m.noteOrder {
		n, ok := m.notes[id]
		if !ok || n.Status == "deleted" || n.AuthorID != userID {
			continue
		}
		out = append(out, n)
		if pageSize > 0 && int32(len(out)) >= pageSize {
			break
		}
	}
	return out, "", nil
}

func (m *MemoryTransport) SearchNotes(_ context.Context, query, _, _ string, _ bool, pageSize int32, _ string) ([]Note, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var out []Note
	for _, id := range m.noteOrder {
		n, ok := m.notes[id]
		if !ok || n.Status == "deleted" {
			continue
		}
		if q == "" || strings.Contains(strings.ToLower(n.Title+" "+n.Desc), q) {
			out = append(out, n)
			if pageSize > 0 && int32(len(out)) >= pageSize {
				break
			}
		}
	}
	return out, "", nil
}

func (m *MemoryTransport) GetNoteDetail(_ context.Context, noteID, _, _ string) (Note, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n, ok := m.notes[noteID]
	if !ok || n.Status == "deleted" {
		return Note{}, domain.WrapError(domain.ErrNotFound, "xiaohongshu note not found")
	}
	return n, nil
}

func (m *MemoryTransport) PinNote(_ context.Context, noteID string, pinned bool) (Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[noteID]
	if !ok || n.Status == "deleted" {
		return Note{}, domain.WrapError(domain.ErrNotFound, "xiaohongshu note not found")
	}
	n.Pinned = pinned
	m.notes[noteID] = n
	return n, nil
}

func (m *MemoryTransport) SetFollow(_ context.Context, userID string, follow bool) (UserProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if !ok {
		u = UserProfile{UserID: userID, Nickname: userID}
	}
	u.IsFollowing = follow
	m.users[userID] = u
	return u, nil
}

func (m *MemoryTransport) UploadMedia(_ context.Context, filename, mimeType string, data []byte, _ string) (MediaObject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.nextID("xhs-media")
	copied := make([]byte, len(data))
	copy(copied, data)
	obj := MediaObject{
		FileID:   id,
		Token:    "tok-" + id,
		URL:      "https://example.invalid/xhs/media/" + id,
		Filename: filename,
		MimeType: mimeType,
		Data:     copied,
	}
	m.media[id] = obj
	m.media[obj.URL] = obj
	return obj, nil
}

func (m *MemoryTransport) DownloadMedia(_ context.Context, fileIDOrURL string) (MediaObject, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	obj, ok := m.media[fileIDOrURL]
	if !ok {
		return MediaObject{}, domain.WrapError(domain.ErrNotFound, "xiaohongshu media not found")
	}
	copied := make([]byte, len(obj.Data))
	copy(copied, obj.Data)
	obj.Data = copied
	return obj, nil
}

func (m *MemoryTransport) CreateNote(_ context.Context, kind, title, desc string, mediaIDs, tags []string, isPrivate bool, scheduledAt time.Time) (Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now().UTC()
	id := m.nextID("67000000000000000001")
	status := "published"
	if isPrivate {
		status = "draft"
	} else if !scheduledAt.IsZero() && scheduledAt.After(now) {
		status = "scheduled"
	}
	n := Note{
		NoteID:      id,
		AuthorID:    m.self.UserID,
		AuthorName:  m.self.Nickname,
		Kind:        defaultStr(kind, "normal"),
		Title:       title,
		Desc:        desc,
		ShareURL:    "https://www.xiaohongshu.com/explore/" + id,
		MediaURLs:   append([]string(nil), mediaIDs...),
		Tags:        append([]string(nil), tags...),
		CreatedAt:   now,
		ScheduledAt: scheduledAt,
		Status:      status,
	}
	m.notes[id] = n
	m.noteOrder = append([]string{id}, m.noteOrder...)
	return n, nil
}

func (m *MemoryTransport) DeleteNote(_ context.Context, noteID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[noteID]
	if !ok {
		return domain.WrapError(domain.ErrNotFound, "xiaohongshu note not found")
	}
	n.Status = "deleted"
	m.notes[noteID] = n
	return nil
}

func (m *MemoryTransport) ListComments(_ context.Context, noteID, parentCommentID, _ string, pageSize int32, _ string) ([]Comment, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Comment
	for _, c := range m.comments[noteID] {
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

func (m *MemoryTransport) PostComment(_ context.Context, noteID, parentCommentID, content string) (Comment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := Comment{
		CommentID:       m.nextID("cmt-xhs"),
		NoteID:          noteID,
		ParentCommentID: parentCommentID,
		AuthorID:        m.self.UserID,
		AuthorName:      m.self.Nickname,
		AuthorAvatarURL: m.self.AvatarURL,
		Content:         content,
		CreatedAt:       m.now().UTC(),
	}
	m.comments[noteID] = append(m.comments[noteID], c)
	return c, nil
}

func (m *MemoryTransport) DeleteComment(_ context.Context, noteID, commentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.comments[noteID]
	for i, c := range list {
		if c.CommentID == commentID {
			m.comments[noteID] = append(list[:i], list[i+1:]...)
			return nil
		}
	}
	return domain.WrapError(domain.ErrNotFound, "xiaohongshu comment not found")
}

func (m *MemoryTransport) PinComment(_ context.Context, noteID, commentID string, pinned bool) (Comment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.comments[noteID]
	for i, c := range list {
		if c.CommentID == commentID {
			c.Pinned = pinned
			list[i] = c
			return c, nil
		}
	}
	return Comment{}, domain.WrapError(domain.ErrNotFound, "xiaohongshu comment not found")
}

func (m *MemoryTransport) SetNoteLike(_ context.Context, noteID string, like bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n, ok := m.notes[noteID]; ok {
		n.Liked = like
		m.notes[noteID] = n
	}
	return like, nil
}

func (m *MemoryTransport) SetCommentLike(_ context.Context, noteID, commentID string, like bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.comments[noteID]
	for i, c := range list {
		if c.CommentID == commentID {
			if like {
				c.LikeCount++
			} else if c.LikeCount > 0 {
				c.LikeCount--
			}
			list[i] = c
			return like, nil
		}
	}
	return like, nil
}

func (m *MemoryTransport) ListCollectedNotes(_ context.Context, _ string, pageSize int32, _ string) ([]Note, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Note
	for _, id := range m.noteOrder {
		n, ok := m.notes[id]
		if !ok || n.Status == "deleted" || !n.Collected {
			continue
		}
		out = append(out, n)
		if pageSize > 0 && int32(len(out)) >= pageSize {
			break
		}
	}
	return out, "", nil
}

func (m *MemoryTransport) SetCollectNote(_ context.Context, noteID string, collect bool) (Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[noteID]
	if !ok {
		n = Note{NoteID: noteID, Title: "Note " + noteID, Kind: "normal", Status: "published", CreatedAt: m.now().UTC()}
		m.noteOrder = append(m.noteOrder, noteID)
	}
	n.Collected = collect
	m.notes[noteID] = n
	return n, nil
}

func (m *MemoryTransport) findCommentNoteID(commentID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for noteID, list := range m.comments {
		for _, c := range list {
			if c.CommentID == commentID {
				return noteID
			}
		}
	}
	return ""
}

func (m *MemoryTransport) updateNoteTags(noteID string, addTags, removeTags []string) (Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[noteID]
	if !ok || n.Status == "deleted" {
		return Note{}, domain.WrapError(domain.ErrNotFound, "xiaohongshu note not found")
	}
	n.Tags = mergeAndRemoveTags(n.Tags, addTags, removeTags)
	m.notes[noteID] = n
	return n, nil
}

func (m *MemoryTransport) ListBoards(_ context.Context) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, len(m.boards))
	copy(out, m.boards)
	return out, nil
}
