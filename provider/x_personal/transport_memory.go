package xpersonal

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

type memMedia struct {
	data     []byte
	mimeType string
	filename string
}

// MemoryTransport is a deterministic, seeded in-memory X Web backend used by
// TCK tests, unit tests, and local examples.
type MemoryTransport struct {
	mu          sync.RWMutex
	now         func() time.Time
	nextSeq     uint64
	creds       Credentials
	selfID      string
	users       map[string]domain.Contact
	tweets      map[string]domain.Publication
	tweetOrder  []string
	replies     map[string][]domain.Comment
	likes       map[string]bool
	retweets    map[string]bool
	following   map[string]domain.Subscription
	convs       map[string]domain.Target
	messages    map[string][]domain.Message
	bookmarks   map[string]domain.CollectionItem
	bookmarkOrd []string
	folders     []domain.CollectionTag
	mediaStore  map[string]memMedia
	pinnedID    string
	ownProfile  domain.OwnProfile
}

// NewMemoryTransport constructs a seeded MemoryTransport with @self_dev, @NASA,
// and @golang fixtures.
func NewMemoryTransport(now func() time.Time) *MemoryTransport {
	if now == nil {
		now = time.Now
	}
	t0 := now().UTC()
	m := &MemoryTransport{
		now:        now,
		nextSeq:    2137264126087016900,
		selfID:     "100001",
		users:      make(map[string]domain.Contact),
		tweets:     make(map[string]domain.Publication),
		replies:    make(map[string][]domain.Comment),
		likes:      make(map[string]bool),
		retweets:   make(map[string]bool),
		following:  make(map[string]domain.Subscription),
		convs:      make(map[string]domain.Target),
		messages:   make(map[string][]domain.Message),
		bookmarks:  make(map[string]domain.CollectionItem),
		folders:    []domain.CollectionTag{{TagID: "reading-list", Name: "Reading List"}},
		mediaStore: make(map[string]memMedia),
	}

	self := domain.Contact{
		ContactID: "100001",
		Platform:  Platform,
		Name:      "Self Dev",
		Handle:    "self_dev",
		AvatarURL: "https://pbs.twimg.com/profile_images/self_normal.jpg",
		Bio:       "Society SDK developer account",
		UpdatedAt: t0,
		Extras: domain.Extras{
			"x.rest_id":         "100001",
			"x.followers_count": int64(420),
			"x.friends_count":   int64(18),
			"x.statuses_count":  int64(12),
			"x.likes_count":     int64(34),
			"x.listed_count":    int64(2),
			"x.verified":        false,
		},
	}
	nasa := domain.Contact{
		ContactID: "11348282",
		Platform:  Platform,
		Name:      "NASA",
		Handle:    "NASA",
		AvatarURL: "https://pbs.twimg.com/profile_images/nasa_normal.jpg",
		Bio:       "There's space for everybody.",
		IsFriend:  true,
		UpdatedAt: t0,
		Extras: domain.Extras{
			"x.rest_id":         "11348282",
			"x.followers_count": int64(82000000),
			"x.verified":        true,
		},
	}
	golang := domain.Contact{
		ContactID: "113419064",
		Platform:  Platform,
		Name:      "Go",
		Handle:    "golang",
		AvatarURL: "https://pbs.twimg.com/profile_images/golang_normal.jpg",
		Bio:       "The Go programming language.",
		UpdatedAt: t0,
		Extras: domain.Extras{
			"x.rest_id":         "113419064",
			"x.followers_count": int64(310000),
			"x.verified":        true,
		},
	}
	m.users["100001"] = self
	m.users["self_dev"] = self
	m.users["11348282"] = nasa
	m.users["nasa"] = nasa
	m.users["113419064"] = golang
	m.users["golang"] = golang

	m.ownProfile = domain.OwnProfile{
		UserID:      self.ContactID,
		Platform:    Platform,
		Handle:      self.Handle,
		DisplayName: self.Name,
		Bio:         self.Bio,
		AvatarURL:   self.AvatarURL,
		SyncedAt:    t0,
		Extras:      self.Extras,
	}

	m.following["nasa"] = domain.Subscription{
		SubscriptionID: "NASA",
		Platform:       Platform,
		Name:           "NASA",
		Handle:         "NASA",
		AvatarURL:      nasa.AvatarURL,
		Description:    nasa.Bio,
		Kind:           "user",
		Extras:         domain.Extras{"x.rest_id": nasa.ContactID},
	}

	convID := "100001-11348282"
	m.convs[convID] = domain.Target{
		TargetID:       convID,
		Platform:       Platform,
		Kind:           domain.TargetKindUser,
		Name:           "NASA",
		AvatarURL:      nasa.AvatarURL,
		LastActivityAt: t0.Add(-5 * time.Minute),
	}
	m.messages[convID] = []domain.Message{
		{
			MessageID:  "dm-1001",
			Platform:   Platform,
			TargetID:   convID,
			TargetKind: domain.TargetKindUser,
			SenderID:   nasa.ContactID,
			SenderName: nasa.Name,
			Kind:       domain.MessageKindText,
			Text:       "Welcome to orbital updates.",
			Timestamp:  t0.Add(-5 * time.Minute),
		},
	}

	pinned := domain.Publication{
		PublicationID:   "2137141555320287367",
		RemoteID:        "2137141555320287367",
		RemoteURL:       "https://x.com/NASA/status/2137141555320287367",
		Platform:        Platform,
		Kind:            domain.ContentKindPost,
		Status:          domain.PublishStatusPublished,
		AuthorID:        nasa.ContactID,
		AuthorName:      nasa.Name,
		AuthorHandle:    nasa.Handle,
		AuthorAvatarURL: nasa.AvatarURL,
		Title:           "Mission Overview",
		Body:            "Pinned mission overview from earlier today with detailed notes.",
		PublishedAt:     t0.Add(-8 * time.Hour),
		CreatedAt:       t0.Add(-8 * time.Hour),
		UpdatedAt:       t0.Add(-8 * time.Hour),
		Extras: domain.Extras{
			"x.rest_id":        "2137141555320287367",
			"x.favorite_count": int64(1420),
			"x.retweet_count":  int64(320),
			"x.reply_count":    int64(98),
			"x.bookmark_count": int64(45),
			"x.quote_count":    int64(12),
			"x.view_count":     int64(95000),
			"x.is_retweet":     false,
		},
	}
	latest := domain.Publication{
		PublicationID:   "2137264126087016835",
		RemoteID:        "2137264126087016835",
		RemoteURL:       "https://x.com/NASA/status/2137264126087016835",
		Platform:        Platform,
		Kind:            domain.ContentKindPost,
		Status:          domain.PublishStatusPublished,
		AuthorID:        nasa.ContactID,
		AuthorName:      nasa.Name,
		AuthorHandle:    nasa.Handle,
		AuthorAvatarURL: nasa.AvatarURL,
		Body:            "Artemis orbital telemetry update.",
		PublishedAt:     t0.Add(-10 * time.Minute),
		CreatedAt:       t0.Add(-10 * time.Minute),
		UpdatedAt:       t0.Add(-10 * time.Minute),
		Extras: domain.Extras{
			"x.rest_id":        "2137264126087016835",
			"x.favorite_count": int64(5120),
			"x.retweet_count":  int64(1200),
			"x.reply_count":    int64(340),
			"x.bookmark_count": int64(210),
			"x.quote_count":    int64(80),
			"x.view_count":     int64(420000),
			"x.is_retweet":     false,
		},
	}
	m.tweets[pinned.PublicationID] = pinned
	m.tweets[latest.PublicationID] = latest
	m.tweetOrder = []string{pinned.PublicationID, latest.PublicationID}
	m.replies[latest.PublicationID] = []domain.Comment{
		{
			CommentID:  "2137264126087016840",
			Platform:   Platform,
			ContentID:  latest.PublicationID,
			AuthorID:   golang.ContactID,
			AuthorName: golang.Name,
			Text:       "Telemetry looks smooth!",
			LikeCount:  12,
			CreatedAt:  t0.Add(-5 * time.Minute),
		},
	}

	bm := domain.CollectionItem{
		ItemID:     latest.PublicationID,
		Platform:   Platform,
		Kind:       "bookmark",
		Title:      "@NASA",
		Text:       latest.Body,
		SourceID:   latest.PublicationID,
		SourceName: nasa.Name,
		URL:        latest.RemoteURL,
		Tags:       []string{"Reading List"},
		CreatedAt:  t0.Add(-3 * time.Minute),
		UpdatedAt:  t0.Add(-3 * time.Minute),
	}
	m.bookmarks[bm.ItemID] = bm
	m.bookmarkOrd = []string{bm.ItemID}
	return m
}

func (m *MemoryTransport) SetCredentials(_ context.Context, creds Credentials) error {
	norm, _ := normalizeCredentials(creds)
	m.mu.Lock()
	m.creds = norm
	if norm.TWID != "" {
		m.selfID = norm.TWID
	}
	m.mu.Unlock()
	return nil
}

func (m *MemoryTransport) ClearCredentials(_ context.Context) error {
	m.mu.Lock()
	m.creds = Credentials{}
	m.mu.Unlock()
	return nil
}

func (m *MemoryTransport) HasAuthTicket() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.creds.AuthToken != "" && m.creds.CT0 != ""
}

func (m *MemoryTransport) SelfUserID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.selfID
}

// SeedTweet appends a new tweet to the in-memory store (used by unit tests).
func (m *MemoryTransport) SeedTweet(handle, body string) domain.Publication {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	id := strconv.FormatUint(m.nextSeq, 10)
	h := normalizeHandle(handle)
	u := m.users[strings.ToLower(h)]
	now := m.now().UTC()
	pub := domain.Publication{
		PublicationID:   id,
		RemoteID:        id,
		RemoteURL:       fmt.Sprintf("https://x.com/%s/status/%s", defaultStr(u.Handle, h), id),
		Platform:        Platform,
		Kind:            domain.ContentKindPost,
		Status:          domain.PublishStatusPublished,
		AuthorID:        u.ContactID,
		AuthorName:      defaultStr(u.Name, h),
		AuthorHandle:    defaultStr(u.Handle, h),
		AuthorAvatarURL: u.AvatarURL,
		Body:            body,
		PublishedAt:     now,
		CreatedAt:       now,
		UpdatedAt:       now,
		Extras: domain.Extras{
			"x.rest_id":        id,
			"x.favorite_count": int64(0),
			"x.retweet_count":  int64(0),
			"x.reply_count":    int64(0),
			"x.view_count":     int64(1),
			"x.is_retweet":     false,
		},
	}
	m.tweets[id] = pub
	m.tweetOrder = append(m.tweetOrder, id)
	return pub
}

func (m *MemoryTransport) lookupUserLocked(ref string) (domain.Contact, bool) {
	clean := normalizeHandle(ref)
	if c, ok := m.users[strings.ToLower(clean)]; ok {
		return c, true
	}
	if c, ok := m.users[clean]; ok {
		return c, true
	}
	return domain.Contact{}, false
}

func (m *MemoryTransport) GetUserByScreenName(_ context.Context, handle string) (domain.Contact, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.lookupUserLocked(handle)
	if !ok {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x user @%s not found", handle))
	}
	return c, nil
}

func (m *MemoryTransport) GetUserByRestID(_ context.Context, restID string) (domain.Contact, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.lookupUserLocked(restID)
	if !ok {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x user %q not found", restID))
	}
	return c, nil
}

func (m *MemoryTransport) SearchUsers(ctx context.Context, query string, pageSize int32, _ string) ([]domain.Contact, string, error) {
	users, err := m.ListCachedUsers(ctx, query, pageSize)
	return users, "", err
}

func (m *MemoryTransport) ListCachedUsers(_ context.Context, query string, pageSize int32) ([]domain.Contact, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	seen := make(map[string]struct{})
	var out []domain.Contact
	for _, c := range m.users {
		if _, dup := seen[c.ContactID]; dup {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(c.Name+" "+c.Handle+" "+c.ContactID), q) {
			continue
		}
		seen[c.ContactID] = struct{}{}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b domain.Contact) int {
		return strings.Compare(a.Handle, b.Handle)
	})
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, nil
}

func (m *MemoryTransport) GetOwnProfile(_ context.Context) (domain.OwnProfile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.ownProfile, nil
}

func (m *MemoryTransport) UpdateOwnProfile(_ context.Context, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if req.DisplayName != nil {
		m.ownProfile.DisplayName = *req.DisplayName
	}
	if req.Bio != nil {
		m.ownProfile.Bio = *req.Bio
	}
	if req.Avatar != nil && req.Avatar.RemoteURL != "" {
		m.ownProfile.AvatarURL = req.Avatar.RemoteURL
	}
	m.ownProfile.SyncedAt = m.now().UTC()
	return m.ownProfile, nil
}

func (m *MemoryTransport) ListDMConversations(_ context.Context, pageSize int32, _ string) ([]domain.Target, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.Target, 0, len(m.convs))
	for _, t := range m.convs {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b domain.Target) int {
		return strings.Compare(a.TargetID, b.TargetID)
	})
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, "", nil
}

func (m *MemoryTransport) SendDM(_ context.Context, targetID, text, replyToID string, _ []domain.MediaRef) (domain.Message, error) {
	if strings.TrimSpace(targetID) == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	id := "dm-" + strconv.FormatUint(m.nextSeq, 10)
	now := m.now().UTC()
	msg := domain.Message{
		MessageID:        id,
		Platform:         Platform,
		TargetID:         targetID,
		TargetKind:       domain.TargetKindUser,
		SenderID:         m.selfID,
		SenderName:       m.ownProfile.DisplayName,
		Kind:             domain.MessageKindText,
		Text:             text,
		ReplyToMessageID: replyToID,
		IsOutgoing:       true,
		Timestamp:        now,
	}
	m.messages[targetID] = append(m.messages[targetID], msg)
	if _, ok := m.convs[targetID]; !ok {
		m.convs[targetID] = domain.Target{TargetID: targetID, Platform: Platform, Kind: domain.TargetKindUser, Name: targetID}
	}
	tgt := m.convs[targetID]
	tgt.LastActivityAt = now
	m.convs[targetID] = tgt
	return msg, nil
}

func (m *MemoryTransport) ListDMMessages(_ context.Context, targetID string, pageSize int32, _ string) ([]domain.Message, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	msgs := slices.Clone(m.messages[targetID])
	if pageSize > 0 && int(pageSize) < len(msgs) {
		msgs = msgs[:pageSize]
	}
	return msgs, "", nil
}

func (m *MemoryTransport) MarkDMRead(_ context.Context, _ string, _ string) error {
	return nil
}

func (m *MemoryTransport) ListUserTweets(_ context.Context, userRef string, feedMode string, pageSize int32, _ string) ([]domain.Publication, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	clean := strings.ToLower(normalizeHandle(userRef))
	var out []domain.Publication
	for _, id := range m.tweetOrder {
		pub, ok := m.tweets[id]
		if !ok {
			continue
		}
		if clean != "" && strings.ToLower(pub.AuthorHandle) != clean && pub.AuthorID != userRef {
			continue
		}
		if feedMode != "all" {
			if isRT, _ := pub.Extras["x.is_retweet"].(bool); isRT {
				continue
			}
		}
		out = append(out, pub)
	}
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, "", nil
}

func (m *MemoryTransport) ListHomeTimeline(_ context.Context, _ string, pageSize int32, _ string) ([]domain.Publication, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.Publication, 0, len(m.tweetOrder))
	for i := len(m.tweetOrder) - 1; i >= 0; i-- {
		if pub, ok := m.tweets[m.tweetOrder[i]]; ok {
			out = append(out, pub)
		}
	}
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, "", nil
}

func (m *MemoryTransport) SearchTweets(_ context.Context, query, _ string, pageSize int32, _ string) ([]domain.Publication, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var out []domain.Publication
	for i := len(m.tweetOrder) - 1; i >= 0; i-- {
		pub, ok := m.tweets[m.tweetOrder[i]]
		if !ok {
			continue
		}
		if q == "" || strings.Contains(strings.ToLower(pub.Body+" "+pub.Title+" "+pub.AuthorHandle), q) {
			out = append(out, pub)
		}
	}
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, "", nil
}

func (m *MemoryTransport) ListUserLikes(_ context.Context, _ string, pageSize int32, _ string) ([]domain.Publication, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.Publication
	for id, liked := range m.likes {
		if liked {
			if pub, ok := m.tweets[id]; ok {
				out = append(out, pub)
			}
		}
	}
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, "", nil
}

func (m *MemoryTransport) ListListTimeline(ctx context.Context, _ string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	return m.ListHomeTimeline(ctx, "for_you", pageSize, pageToken)
}

func (m *MemoryTransport) GetTweetDetail(_ context.Context, tweetID string) (domain.Publication, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	pub, ok := m.tweets[strings.TrimSpace(tweetID)]
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x tweet %q not found", tweetID))
	}
	return pub, nil
}

func (m *MemoryTransport) ReadArticle(_ context.Context, tweetID string) (domain.ArticleContent, error) {
	pub, err := m.GetTweetDetail(context.Background(), tweetID)
	if err != nil {
		return domain.ArticleContent{}, err
	}
	return domain.ArticleContent{
		Title:    defaultStr(pub.Title, "@"+pub.AuthorHandle),
		Author:   pub.AuthorName,
		URL:      pub.RemoteURL,
		Markdown: pub.Body,
	}, nil
}

func (m *MemoryTransport) PinTweet(_ context.Context, tweetID string, pinned bool) (domain.Publication, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pub, ok := m.tweets[strings.TrimSpace(tweetID)]
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x tweet %q not found", tweetID))
	}
	if pinned {
		m.pinnedID = pub.PublicationID
	} else if m.pinnedID == pub.PublicationID {
		m.pinnedID = ""
	}
	if pub.Extras == nil {
		pub.Extras = domain.Extras{}
	}
	pub.Extras["x.pinned"] = pinned
	m.tweets[pub.PublicationID] = pub
	return pub, nil
}

func (m *MemoryTransport) ListFollowing(_ context.Context, _ string, pageSize int32, _ string) ([]domain.Subscription, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.Subscription, 0, len(m.following))
	for _, s := range m.following {
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b domain.Subscription) int {
		return strings.Compare(a.SubscriptionID, b.SubscriptionID)
	})
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, "", nil
}

func (m *MemoryTransport) FollowUser(_ context.Context, userRef string) (domain.Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	clean := normalizeHandle(userRef)
	sub := domain.Subscription{
		SubscriptionID: clean,
		Platform:       Platform,
		Name:           "@" + clean,
		Handle:         clean,
		Kind:           "user",
	}
	if u, ok := m.lookupUserLocked(clean); ok {
		sub.Name = defaultStr(u.Name, "@"+clean)
		sub.Handle = defaultStr(u.Handle, clean)
		sub.AvatarURL = u.AvatarURL
		sub.Description = u.Bio
		sub.Extras = domain.Extras{"x.rest_id": u.ContactID}
	}
	m.following[strings.ToLower(clean)] = sub
	return sub, nil
}

func (m *MemoryTransport) UnfollowUser(_ context.Context, userRef string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.following, strings.ToLower(normalizeHandle(userRef)))
	return nil
}

func (m *MemoryTransport) CreateTweet(_ context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	id := strconv.FormatUint(m.nextSeq, 10)
	now := m.now().UTC()
	pub := domain.Publication{
		PublicationID:   id,
		RemoteID:        id,
		RemoteURL:       fmt.Sprintf("https://x.com/%s/status/%s", m.ownProfile.Handle, id),
		Platform:        Platform,
		Kind:            req.Kind,
		Status:          domain.PublishStatusPublished,
		AuthorID:        m.selfID,
		AuthorName:      m.ownProfile.DisplayName,
		AuthorHandle:    m.ownProfile.Handle,
		AuthorAvatarURL: m.ownProfile.AvatarURL,
		Title:           req.Title,
		Body:            req.Body,
		Media:           req.Media,
		Tags:            req.Tags,
		PublishedAt:     now,
		CreatedAt:       now,
		UpdatedAt:       now,
		Extras: domain.Extras{
			"x.rest_id":        id,
			"x.favorite_count": int64(0),
			"x.retweet_count":  int64(0),
			"x.reply_count":    int64(0),
			"x.view_count":     int64(1),
			"x.is_retweet":     false,
		},
	}
	m.tweets[id] = pub
	m.tweetOrder = append(m.tweetOrder, id)
	return pub, nil
}

func (m *MemoryTransport) ScheduleTweet(_ context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	id := "sched-" + strconv.FormatUint(m.nextSeq, 10)
	now := m.now().UTC()
	pub := domain.Publication{
		PublicationID: id,
		RemoteID:      id,
		Platform:      Platform,
		Kind:          req.Kind,
		Status:        domain.PublishStatusScheduled,
		AuthorID:      m.selfID,
		Title:         req.Title,
		Body:          req.Body,
		ScheduledAt:   req.ScheduledAt.UTC(),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	m.tweets[id] = pub
	m.tweetOrder = append(m.tweetOrder, id)
	return pub, nil
}

func (m *MemoryTransport) DeleteTweet(_ context.Context, tweetID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := strings.TrimSpace(tweetID)
	delete(m.tweets, id)
	return nil
}

func (m *MemoryTransport) ListReplies(_ context.Context, tweetID string, pageSize int32, _ string) ([]domain.Comment, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := slices.Clone(m.replies[strings.TrimSpace(tweetID)])
	if pageSize > 0 && int(pageSize) < len(list) {
		list = list[:pageSize]
	}
	return list, "", nil
}

func (m *MemoryTransport) ReplyTweet(_ context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	id := strconv.FormatUint(m.nextSeq, 10)
	c := domain.Comment{
		CommentID:       id,
		Platform:        Platform,
		ContentID:       req.ContentID,
		ParentCommentID: req.ParentCommentID,
		AuthorID:        m.selfID,
		AuthorName:      m.ownProfile.DisplayName,
		Text:            req.Text,
		CreatedAt:       m.now().UTC(),
	}
	m.replies[req.ContentID] = append(m.replies[req.ContentID], c)
	return c, nil
}

func (m *MemoryTransport) DeleteReply(_ context.Context, commentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for tid, list := range m.replies {
		filtered := list[:0]
		for _, c := range list {
			if c.CommentID == commentID {
				continue
			}
			filtered = append(filtered, c)
		}
		m.replies[tid] = filtered
	}
	return nil
}

func (m *MemoryTransport) SetReaction(_ context.Context, subjectID, reaction string, active bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch strings.ToLower(reaction) {
	case "retweet", "repost":
		m.retweets[subjectID] = active
	default:
		m.likes[subjectID] = active
	}
	return active, nil
}

func (m *MemoryTransport) UploadMedia(_ context.Context, filename, mimeType string, data []byte, altText string) (domain.MediaRef, error) {
	if len(data) == 0 {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "media data is empty")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	id := strconv.FormatUint(m.nextSeq, 10)
	remoteURL := fmt.Sprintf("https://pbs.twimg.com/media/mem-%s", id)
	cp := slices.Clone(data)
	m.mediaStore[remoteURL] = memMedia{
		data:     cp,
		mimeType: defaultStr(mimeType, "application/octet-stream"),
		filename: filename,
	}
	extras := domain.Extras{"x.media_id": id}
	if altText != "" {
		extras["x.alt_text"] = altText
	}
	return domain.MediaRef{
		RemoteURL: remoteURL,
		MimeType:  defaultStr(mimeType, "application/octet-stream"),
		Filename:  filename,
		SizeBytes: int64(len(cp)),
		Extras:    extras,
	}, nil
}

func (m *MemoryTransport) DownloadMedia(_ context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if item, ok := m.mediaStore[ref.RemoteURL]; ok {
		return io.NopCloser(bytes.NewReader(item.data)), domain.BlobMeta{
			BlobSHA256: sha256Hex(item.data),
			MimeType:   item.mimeType,
			Filename:   item.filename,
			SizeBytes:  int64(len(item.data)),
			CreatedAt:  m.now().UTC(),
		}, nil
	}
	if len(ref.InlineBytes) > 0 {
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: sha256Hex(ref.InlineBytes),
			MimeType:   defaultStr(ref.MimeType, "application/octet-stream"),
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
			CreatedAt:  m.now().UTC(),
		}, nil
	}
	return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("media %q not found", ref.RemoteURL))
}

func (m *MemoryTransport) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
	}
	return ref, nil
}

func (m *MemoryTransport) GetAccountMetrics(_ context.Context) (domain.MetricSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return domain.MetricSnapshot{
		SubjectID:  m.selfID,
		Platform:   Platform,
		CapturedAt: m.now().UTC(),
		Counters: map[string]float64{
			"followers": float64(extraInt64(m.ownProfile.Extras, "x.followers_count")),
			"following": float64(extraInt64(m.ownProfile.Extras, "x.friends_count")),
			"posts":     float64(len(m.tweets)),
			"likes":     float64(extraInt64(m.ownProfile.Extras, "x.likes_count")),
		},
	}, nil
}

func (m *MemoryTransport) GetTweetMetrics(_ context.Context, tweetID string) (domain.MetricSnapshot, error) {
	pub, err := m.GetTweetDetail(context.Background(), tweetID)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	return domain.MetricSnapshot{
		SubjectID:  pub.PublicationID,
		Platform:   Platform,
		CapturedAt: m.now().UTC(),
		Counters: map[string]float64{
			"likes":     float64(extraInt64(pub.Extras, "x.favorite_count")),
			"retweets":  float64(extraInt64(pub.Extras, "x.retweet_count")),
			"replies":   float64(extraInt64(pub.Extras, "x.reply_count")),
			"views":     float64(extraInt64(pub.Extras, "x.view_count")),
			"bookmarks": float64(extraInt64(pub.Extras, "x.bookmark_count")),
			"quotes":    float64(extraInt64(pub.Extras, "x.quote_count")),
		},
	}, nil
}

func (m *MemoryTransport) ListBookmarks(_ context.Context, folderID string, pageSize int32, _ string) ([]domain.CollectionItem, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.CollectionItem
	for _, id := range m.bookmarkOrd {
		it, ok := m.bookmarks[id]
		if !ok {
			continue
		}
		if folderID != "" && !slices.Contains(it.Tags, folderID) {
			continue
		}
		out = append(out, it)
	}
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, "", nil
}

func (m *MemoryTransport) GetBookmark(_ context.Context, itemID string) (domain.CollectionItem, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	it, ok := m.bookmarks[strings.TrimSpace(itemID)]
	if !ok {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x bookmark %q not found", itemID))
	}
	return it, nil
}

func (m *MemoryTransport) AddBookmark(_ context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := defaultStr(extraString(req.Extras, "x.tweet_id"), req.SourceMessageID)
	if id == "" {
		m.nextSeq++
		id = strconv.FormatUint(m.nextSeq, 10)
	}
	now := m.now().UTC()
	it := domain.CollectionItem{
		ItemID:    id,
		Platform:  Platform,
		Kind:      defaultStr(req.Kind, "bookmark"),
		Title:     req.Title,
		Text:      req.Text,
		SourceID:  id,
		URL:       fmt.Sprintf("https://x.com/i/status/%s", id),
		Tags:      slices.Clone(req.Tags),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, exists := m.bookmarks[id]; !exists {
		m.bookmarkOrd = append(m.bookmarkOrd, id)
	}
	m.bookmarks[id] = it
	return it, nil
}

func (m *MemoryTransport) updateBookmark(req provider.UpdateCollectionRequest, now time.Time) (domain.CollectionItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := strings.TrimSpace(req.ItemID)
	it, ok := m.bookmarks[id]
	if !ok {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x bookmark %q not found", req.ItemID))
	}
	if req.Text != nil {
		it.Text = *req.Text
	}
	it.Tags = applyTagUpdates(it.Tags, req.AddTags, req.RemoveTags)
	if req.Starred != nil {
		it.Starred = *req.Starred
	}
	it.UpdatedAt = now
	m.bookmarks[id] = it
	return it, nil
}

func (m *MemoryTransport) DeleteBookmark(_ context.Context, itemID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.bookmarks, strings.TrimSpace(itemID))
	return nil
}

func (m *MemoryTransport) ListBookmarkFolders(_ context.Context) ([]domain.CollectionTag, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.folders), nil
}
