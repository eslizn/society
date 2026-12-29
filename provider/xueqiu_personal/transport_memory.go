package xueqiupersonal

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

type memBlob struct {
	data []byte
	meta domain.BlobMeta
}

// MemoryTransport is a deterministic, seeded in-memory Xueqiu backend used by
// TCK tests and local examples.
type MemoryTransport struct {
	mu       sync.RWMutex
	now      func() time.Time
	cookie   string
	selfID   string
	nextSeq  uint64
	users    map[string]domain.Contact
	stocks   map[string]string
	posts    map[string]domain.Publication
	postOrd  []string
	comments map[string][]domain.Comment
	likes    map[string]bool
	subs     map[string]domain.Subscription
	favs     map[string]domain.CollectionItem
	favOrd   []string
	blobs    map[string]memBlob
}

// NewMemoryTransport constructs a seeded MemoryTransport.
func NewMemoryTransport(now func() time.Time) *MemoryTransport {
	if now == nil {
		now = time.Now
	}
	t0 := now().UTC()
	m := &MemoryTransport{
		now:      now,
		cookie:   "xq_a_token=mem-a-token; xq_id_token=mem-id-token; xq_is_login=1; u=100001",
		selfID:   "100001",
		nextSeq:  3000000000,
		users:    make(map[string]domain.Contact),
		stocks:   make(map[string]string),
		posts:    make(map[string]domain.Publication),
		comments: make(map[string][]domain.Comment),
		likes:    make(map[string]bool),
		subs:     make(map[string]domain.Subscription),
		favs:     make(map[string]domain.CollectionItem),
		blobs:    make(map[string]memBlob),
	}

	m.users["100001"] = domain.Contact{
		ContactID: "100001",
		Platform:  Platform,
		Name:      "雪球研究笔记",
		Handle:    "100001",
		Bio:       "Value investing & market notes",
		AvatarURL: "https://xavatar.imedao.com/community/default/avatar.png",
		UpdatedAt: t0,
		Extras: domain.Extras{
			"xueqiu.followers_count": int64(1250),
			"xueqiu.friends_count":   int64(88),
			"xueqiu.verified":        false,
		},
	}
	m.users["1955602780"] = domain.Contact{
		ContactID: "1955602780",
		Platform:  Platform,
		Name:      "不明真相的群众",
		Handle:    "1955602780",
		Bio:       "雪球社区用户",
		AvatarURL: "https://xavatar.imedao.com/community/default/avatar.png",
		IsFriend:  true,
		UpdatedAt: t0,
		Extras: domain.Extras{
			"xueqiu.followers_count": int64(850000),
			"xueqiu.friends_count":   int64(210),
			"xueqiu.verified":        true,
		},
	}
	m.stocks["SH600519"] = "贵州茅台"
	m.stocks["HK00700"] = "腾讯控股"

	p1 := domain.Publication{
		PublicationID: "2900000001",
		RemoteID:      "2900000001",
		RemoteURL:     "https://xueqiu.com/1955602780/2900000001",
		Platform:      Platform,
		Kind:          domain.ContentKindPost,
		Status:        domain.PublishStatusPublished,
		AuthorID:      "1955602780",
		AuthorName:    "不明真相的群众",
		AuthorHandle:  "1955602780",
		Title:         "长期观察",
		Body:          "关注 $贵州茅台(SH600519)$ 的现金流与分红节奏。",
		Tags:          []string{"SH600519"},
		PublishedAt:   t0.Add(-2 * time.Hour),
		CreatedAt:     t0.Add(-2 * time.Hour),
		UpdatedAt:     t0.Add(-2 * time.Hour),
		Extras: domain.Extras{
			"xueqiu.symbol":          "SH600519",
			"xueqiu.like_count":      int64(128),
			"xueqiu.reply_count":     int64(14),
			"xueqiu.retweet_count":   int64(9),
			"xueqiu.is_original":     true,
			"xueqiu.is_long_article": false,
		},
	}
	p2 := domain.Publication{
		PublicationID: "2900000002",
		RemoteID:      "2900000002",
		RemoteURL:     "https://xueqiu.com/1955602780/2900000002",
		Platform:      Platform,
		Kind:          domain.ContentKindArticle,
		Status:        domain.PublishStatusPublished,
		AuthorID:      "1955602780",
		AuthorName:    "不明真相的群众",
		AuthorHandle:  "1955602780",
		Title:         "港股互联网估值复盘",
		Body:          "深度复盘 $腾讯控股(HK00700)$ 的回购与经营杠杆。",
		Tags:          []string{"HK00700"},
		PublishedAt:   t0.Add(-1 * time.Hour),
		CreatedAt:     t0.Add(-1 * time.Hour),
		UpdatedAt:     t0.Add(-1 * time.Hour),
		Extras: domain.Extras{
			"xueqiu.symbol":          "HK00700",
			"xueqiu.like_count":      int64(340),
			"xueqiu.reply_count":     int64(42),
			"xueqiu.retweet_count":   int64(31),
			"xueqiu.is_original":     true,
			"xueqiu.is_long_article": true,
		},
	}
	m.posts[p1.PublicationID] = p1
	m.posts[p2.PublicationID] = p2
	m.postOrd = []string{p2.PublicationID, p1.PublicationID}

	m.comments[p1.PublicationID] = []domain.Comment{
		{
			CommentID:  "900001",
			Platform:   Platform,
			ContentID:  p1.PublicationID,
			AuthorID:   "100001",
			AuthorName: "雪球研究笔记",
			Text:       "非常有启发。",
			LikeCount:  5,
			CreatedAt:  t0.Add(-30 * time.Minute),
		},
	}
	m.subs["1955602780"] = domain.Subscription{
		SubscriptionID: "1955602780",
		Platform:       Platform,
		Name:           "不明真相的群众",
		Handle:         "1955602780",
		Description:    "雪球社区用户",
		Kind:           "user",
		Verified:       true,
	}
	m.subs["SH600519"] = domain.Subscription{
		SubscriptionID: "SH600519",
		Platform:       Platform,
		Name:           "贵州茅台",
		Handle:         "SH600519",
		Description:    "股票动态订阅",
		Kind:           "symbol",
	}
	m.favs[p2.PublicationID] = domain.CollectionItem{
		ItemID:     p2.PublicationID,
		Platform:   Platform,
		Kind:       "post",
		Title:      p2.Title,
		Text:       p2.Body,
		SourceID:   p2.AuthorID,
		SourceName: p2.AuthorName,
		URL:        p2.RemoteURL,
		Tags:       []string{"HK00700"},
		CreatedAt:  t0.Add(-45 * time.Minute),
		UpdatedAt:  t0.Add(-45 * time.Minute),
	}
	m.favOrd = []string{p2.PublicationID}
	return m
}

// SeedPost adds a post to the memory transport (used by deterministic poller tests).
func (m *MemoryTransport) SeedPost(pub domain.Publication) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if pub.PublicationID == "" {
		m.nextSeq++
		pub.PublicationID = strconv.FormatUint(m.nextSeq, 10)
	}
	if pub.RemoteID == "" {
		pub.RemoteID = pub.PublicationID
	}
	if pub.Platform == "" {
		pub.Platform = Platform
	}
	if pub.Status == "" {
		pub.Status = domain.PublishStatusPublished
	}
	if pub.PublishedAt.IsZero() {
		pub.PublishedAt = m.now().UTC()
	}
	if pub.CreatedAt.IsZero() {
		pub.CreatedAt = pub.PublishedAt
	}
	pub.UpdatedAt = pub.PublishedAt
	m.posts[pub.PublicationID] = pub
	m.postOrd = append([]string{pub.PublicationID}, m.postOrd...)
	return pub.PublicationID
}

func (m *MemoryTransport) setSelfID(id string) {
	m.mu.Lock()
	m.selfID = strings.TrimSpace(id)
	m.mu.Unlock()
}

func (m *MemoryTransport) SetCookie(_ context.Context, cookie string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cookie = cookie
	if u := extractCookieValue(cookie, "u"); u != "" {
		m.selfID = u
	}
	return nil
}

func (m *MemoryTransport) ClearCookie(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cookie = ""
	m.selfID = ""
	return nil
}

func (m *MemoryTransport) HasLoginSession() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return hasLoginCookie(m.cookie)
}

func (m *MemoryTransport) SelfUserID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.selfID
}

func (m *MemoryTransport) GetUser(_ context.Context, userID string) (domain.Contact, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, ok := m.users[strings.TrimSpace(userID)]
	if !ok {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("xueqiu user %q not found", userID))
	}
	return u, nil
}

func (m *MemoryTransport) SearchUsers(_ context.Context, query string, page, size int32) ([]domain.Contact, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var matched []domain.Contact
	for _, u := range m.users {
		if q == "" || strings.Contains(strings.ToLower(u.Name), q) || strings.Contains(strings.ToLower(u.ContactID), q) || strings.Contains(strings.ToLower(u.Bio), q) {
			matched = append(matched, u)
		}
	}
	slices.SortFunc(matched, func(a, b domain.Contact) int {
		return strings.Compare(a.ContactID, b.ContactID)
	})
	return paginateSlice(matched, page, size)
}

func (m *MemoryTransport) GetOwnProfile(_ context.Context) (domain.OwnProfile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !hasLoginCookie(m.cookie) {
		return domain.OwnProfile{}, domain.WrapError(domain.ErrAuthRequired, "xueqiu profile requires login")
	}
	u := m.users[m.selfID]
	return domain.OwnProfile{
		UserID:      u.ContactID,
		Platform:    Platform,
		Handle:      u.Handle,
		DisplayName: u.Name,
		AvatarURL:   u.AvatarURL,
		Bio:         u.Bio,
		SyncedAt:    m.now().UTC(),
		Extras:      u.Extras,
	}, nil
}

func (m *MemoryTransport) ListHotFeed(_ context.Context, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	return m.filterPosts("", "", "", pageSize, pageToken)
}

func (m *MemoryTransport) ListUserTimeline(_ context.Context, userID string, feedKind string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	items, next, err := m.filterPosts(userID, "", "", pageSize, pageToken)
	if err != nil {
		return nil, "", err
	}
	if feedKind == "column" || feedKind == "article" {
		filtered := make([]domain.Publication, 0, len(items))
		for _, it := range items {
			if it.Kind == domain.ContentKindArticle {
				filtered = append(filtered, it)
			}
		}
		return filtered, "", nil
	}
	return items, next, nil
}

func (m *MemoryTransport) ListStockTimeline(_ context.Context, symbol string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	return m.filterPosts("", strings.ToUpper(strings.TrimSpace(symbol)), "", pageSize, pageToken)
}

func (m *MemoryTransport) SearchPosts(_ context.Context, query string, symbol string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	return m.filterPosts("", strings.ToUpper(strings.TrimSpace(symbol)), query, pageSize, pageToken)
}

func (m *MemoryTransport) filterPosts(authorID, symbol, query string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var matched []domain.Publication
	for _, id := range m.postOrd {
		p, ok := m.posts[id]
		if !ok || p.Status == domain.PublishStatusDeleted {
			continue
		}
		if authorID != "" && p.AuthorID != authorID {
			continue
		}
		if symbol != "" {
			hasSym := false
			if p.Extras != nil {
				if s, ok := p.Extras["xueqiu.symbol"].(string); ok && strings.EqualFold(s, symbol) {
					hasSym = true
				}
			}
			for _, tag := range p.Tags {
				if strings.EqualFold(tag, symbol) {
					hasSym = true
					break
				}
			}
			if !hasSym && !strings.Contains(strings.ToUpper(p.Body), symbol) {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(p.Title+" "+p.Body), q) {
			continue
		}
		matched = append(matched, p)
	}
	page, _ := strconv.Atoi(pageToken)
	if page <= 0 {
		page = 1
	}
	return paginateSlice(matched, int32(page), pageSize)
}

func (m *MemoryTransport) GetPost(_ context.Context, postID string) (domain.Publication, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.posts[strings.TrimSpace(postID)]
	if !ok || p.Status == domain.PublishStatusDeleted {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("xueqiu post %q not found", postID))
	}
	return p, nil
}

func (m *MemoryTransport) ReadArticle(_ context.Context, postID string) (domain.ArticleContent, error) {
	p, err := m.GetPost(context.Background(), postID)
	if err != nil {
		return domain.ArticleContent{}, err
	}
	title := p.Title
	if title == "" {
		title = "雪球长文 " + p.PublicationID
	}
	md := "# " + title + "\n\n" + p.Body
	return domain.ArticleContent{
		Title:       title,
		Author:      p.AuthorName,
		SourceName:  "雪球",
		URL:         p.RemoteURL,
		Markdown:    md,
		PublishedAt: p.PublishedAt,
		Media:       slices.Clone(p.Media),
	}, nil
}

func (m *MemoryTransport) ListSubscriptions(_ context.Context, query string) ([]domain.Subscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var out []domain.Subscription
	for _, s := range m.subs {
		if q == "" || strings.Contains(strings.ToLower(s.Name+" "+s.SubscriptionID+" "+s.Handle), q) {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b domain.Subscription) int {
		return strings.Compare(a.SubscriptionID, b.SubscriptionID)
	})
	return out, nil
}

func (m *MemoryTransport) FollowUser(_ context.Context, userID string) (domain.Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := strings.TrimSpace(userID)
	if id == "" {
		return domain.Subscription{}, domain.WrapError(domain.ErrInvalidArgument, "user_id is required")
	}
	if existing, ok := m.subs[id]; ok {
		return existing, nil
	}
	name := id
	kind := "user"
	if u, ok := m.users[id]; ok {
		name = u.Name
	} else if sn, ok := m.stocks[strings.ToUpper(id)]; ok {
		id = strings.ToUpper(id)
		name = sn
		kind = "symbol"
	}
	sub := domain.Subscription{
		SubscriptionID: id,
		Platform:       Platform,
		Name:           name,
		Handle:         id,
		Kind:           kind,
	}
	m.subs[id] = sub
	return sub, nil
}

func (m *MemoryTransport) UnfollowUser(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.subs, strings.TrimSpace(userID))
	return nil
}

func (m *MemoryTransport) UpdateOwnProfile(_ context.Context, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.users[m.selfID]
	if req.DisplayName != nil {
		u.Name = *req.DisplayName
	}
	if req.Bio != nil {
		u.Bio = *req.Bio
	}
	m.users[m.selfID] = u
	return domain.OwnProfile{
		UserID:      u.ContactID,
		Platform:    Platform,
		Handle:      u.Handle,
		DisplayName: u.Name,
		AvatarURL:   u.AvatarURL,
		Bio:         u.Bio,
		SyncedAt:    m.now().UTC(),
		Extras:      u.Extras,
	}, nil
}

func (m *MemoryTransport) ListHomeTimeline(ctx context.Context, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	return m.ListHotFeed(ctx, pageSize, pageToken)
}

func (m *MemoryTransport) PinPost(_ context.Context, postID string, pinned bool) (domain.Publication, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.posts[strings.TrimSpace(postID)]
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("xueqiu post %q not found", postID))
	}
	if p.Extras == nil {
		p.Extras = domain.Extras{}
	}
	p.Extras["xueqiu.pinned"] = pinned
	m.posts[p.PublicationID] = p
	return p, nil
}

func (m *MemoryTransport) GetAccountMetrics(_ context.Context) (domain.MetricSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u := m.users[m.selfID]
	followers := float64(0)
	following := float64(0)
	if v, ok := u.Extras["xueqiu.followers_count"].(int64); ok {
		followers = float64(v)
	}
	if v, ok := u.Extras["xueqiu.friends_count"].(int64); ok {
		following = float64(v)
	}
	return domain.MetricSnapshot{
		SubjectID:  m.selfID,
		Platform:   Platform,
		CapturedAt: m.now().UTC(),
		Counters: map[string]float64{
			"followers": followers,
			"following": following,
			"posts":     float64(len(m.posts)),
		},
	}, nil
}

func (m *MemoryTransport) GetContentMetrics(_ context.Context, postID string) (domain.MetricSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.posts[strings.TrimSpace(postID)]
	if !ok {
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("xueqiu post %q not found", postID))
	}
	counters := map[string]float64{"likes": 0, "replies": 0, "retweets": 0}
	for src, dst := range map[string]string{
		"xueqiu.like_count":    "likes",
		"xueqiu.reply_count":   "replies",
		"xueqiu.retweet_count": "retweets",
	} {
		if v, ok := p.Extras[src].(int64); ok {
			counters[dst] = float64(v)
		}
	}
	return domain.MetricSnapshot{
		SubjectID:  p.PublicationID,
		Platform:   Platform,
		CapturedAt: m.now().UTC(),
		Counters:   counters,
	}, nil
}

func (m *MemoryTransport) PublishPost(_ context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	id := strconv.FormatUint(m.nextSeq, 10)
	t := m.now().UTC()
	u := m.users[m.selfID]
	pub := domain.Publication{
		PublicationID: id,
		DraftID:       req.DraftID,
		RemoteID:      id,
		RemoteURL:     fmt.Sprintf("https://xueqiu.com/%s/%s", m.selfID, id),
		Platform:      Platform,
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		AuthorID:      m.selfID,
		AuthorName:    u.Name,
		AuthorHandle:  u.Handle,
		Title:         req.Title,
		Body:          req.Body,
		Media:         slices.Clone(req.Media),
		Tags:          slices.Clone(req.Tags),
		PublishedAt:   t,
		CreatedAt:     t,
		UpdatedAt:     t,
		Extras:        req.Extras,
	}
	if pub.Kind == "" {
		pub.Kind = domain.ContentKindPost
	}
	m.posts[id] = pub
	m.postOrd = append([]string{id}, m.postOrd...)
	return pub, nil
}

func (m *MemoryTransport) GetPostStatus(_ context.Context, postID string) (domain.Publication, error) {
	return m.GetPost(context.Background(), postID)
}

func (m *MemoryTransport) DeletePost(_ context.Context, postID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.posts[strings.TrimSpace(postID)]
	if !ok {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("xueqiu post %q not found", postID))
	}
	p.Status = domain.PublishStatusDeleted
	p.UpdatedAt = m.now().UTC()
	m.posts[p.PublicationID] = p
	return nil
}

func (m *MemoryTransport) ListComments(_ context.Context, postID string, pageSize int32, pageToken string) ([]domain.Comment, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	page, _ := strconv.Atoi(pageToken)
	if page <= 0 {
		page = 1
	}
	return paginateSlice(slices.Clone(m.comments[strings.TrimSpace(postID)]), int32(page), pageSize)
}

func (m *MemoryTransport) ReplyComment(_ context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	u := m.users[m.selfID]
	c := domain.Comment{
		CommentID:       strconv.FormatUint(m.nextSeq, 10),
		Platform:        Platform,
		ContentID:       req.ContentID,
		ParentCommentID: req.ParentCommentID,
		AuthorID:        m.selfID,
		AuthorName:      u.Name,
		Text:            req.Text,
		CreatedAt:       m.now().UTC(),
	}
	m.comments[req.ContentID] = append([]domain.Comment{c}, m.comments[req.ContentID]...)
	return c, nil
}

func (m *MemoryTransport) DeleteComment(_ context.Context, commentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := strings.TrimSpace(commentID)
	for postID, list := range m.comments {
		for i, c := range list {
			if c.CommentID == id {
				m.comments[postID] = append(list[:i], list[i+1:]...)
				return nil
			}
		}
	}
	return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("xueqiu comment %q not found", commentID))
}

func (m *MemoryTransport) SetLike(_ context.Context, postID string, active bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.likes[strings.TrimSpace(postID)] = active
	return active, nil
}

func (m *MemoryTransport) ListFavorites(_ context.Context, pageSize int32, pageToken string) ([]domain.CollectionItem, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []domain.CollectionItem
	for _, id := range m.favOrd {
		if it, ok := m.favs[id]; ok {
			list = append(list, it)
		}
	}
	page, _ := strconv.Atoi(pageToken)
	if page <= 0 {
		page = 1
	}
	return paginateSlice(list, int32(page), pageSize)
}

func (m *MemoryTransport) GetFavorite(_ context.Context, itemID string) (domain.CollectionItem, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	it, ok := m.favs[strings.TrimSpace(itemID)]
	if !ok {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("xueqiu favorite %q not found", itemID))
	}
	return it, nil
}

func (m *MemoryTransport) AddFavorite(_ context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := strings.TrimSpace(req.SourceMessageID)
	if id == "" {
		m.nextSeq++
		id = strconv.FormatUint(m.nextSeq, 10)
	}
	t := m.now().UTC()
	it := domain.CollectionItem{
		ItemID:    id,
		Platform:  Platform,
		Kind:      defaultStr(req.Kind, "post"),
		Title:     req.Title,
		Text:      req.Text,
		Tags:      slices.Clone(req.Tags),
		CreatedAt: t,
		UpdatedAt: t,
	}
	if _, exists := m.favs[id]; !exists {
		m.favOrd = append([]string{id}, m.favOrd...)
	}
	m.favs[id] = it
	return it, nil
}

func (m *MemoryTransport) updateFavorite(req provider.UpdateCollectionRequest, now time.Time) (domain.CollectionItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := strings.TrimSpace(req.ItemID)
	it, ok := m.favs[id]
	if !ok {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("xueqiu favorite %q not found", id))
	}
	if req.Text != nil {
		it.Text = *req.Text
	}
	it.Tags = applyTagUpdates(it.Tags, req.AddTags, req.RemoveTags)
	if req.Starred != nil {
		it.Starred = *req.Starred
	}
	it.UpdatedAt = now
	m.favs[id] = it
	return it, nil
}

func applyTagUpdates(existing, addTags, removeTags []string) []string {
	out := slices.Clone(existing)
	for _, tag := range addTags {
		t := strings.TrimSpace(tag)
		if t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	if len(removeTags) > 0 {
		filtered := make([]string, 0, len(out))
		for _, tag := range out {
			if !slices.Contains(removeTags, tag) {
				filtered = append(filtered, tag)
			}
		}
		out = filtered
	}
	return out
}

func (m *MemoryTransport) DeleteFavorite(_ context.Context, itemID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := strings.TrimSpace(itemID)
	delete(m.favs, id)
	for i, k := range m.favOrd {
		if k == id {
			m.favOrd = append(m.favOrd[:i], m.favOrd[i+1:]...)
			break
		}
	}
	return nil
}

func (m *MemoryTransport) UploadPhoto(_ context.Context, filename, mimeType string, data []byte) (domain.MediaRef, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sum := sha256Hex(data)
	url := "https://xqimg.imedao.com/" + sum[:16] + ".jpg"
	m.blobs[url] = memBlob{
		data: slices.Clone(data),
		meta: domain.BlobMeta{
			BlobSHA256: sum,
			MimeType:   defaultStr(mimeType, "application/octet-stream"),
			Filename:   filename,
			SizeBytes:  int64(len(data)),
			CreatedAt:  m.now().UTC(),
		},
	}
	return domain.MediaRef{
		RemoteURL: url,
		MimeType:  defaultStr(mimeType, "application/octet-stream"),
		Filename:  filename,
		SizeBytes: int64(len(data)),
	}, nil
}

func (m *MemoryTransport) DownloadMedia(_ context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(ref.InlineBytes) > 0 {
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: sha256Hex(ref.InlineBytes),
			MimeType:   defaultStr(ref.MimeType, "application/octet-stream"),
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
			CreatedAt:  m.now().UTC(),
		}, nil
	}
	if b, ok := m.blobs[ref.RemoteURL]; ok {
		return io.NopCloser(bytes.NewReader(b.data)), b.meta, nil
	}
	return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, "xueqiu media not found")
}

func (m *MemoryTransport) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
	}
	return ref, nil
}

func paginateSlice[T any](items []T, page, size int32) ([]T, string, error) {
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	start := int((page - 1) * size)
	if start >= len(items) {
		return nil, "", nil
	}
	end := min(start+int(size), len(items))
	next := ""
	if end < len(items) {
		next = strconv.Itoa(int(page + 1))
	}
	return items[start:end], next, nil
}
