package dianpingpersonal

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
)

// MemoryTransport is a deterministic, seeded in-memory Dianping backend used by
// TCK tests and local examples.
type MemoryTransport struct {
	mu      sync.RWMutex
	now     func() time.Time
	cookie  string
	selfID  string
	nextSeq uint64
	members map[string]domain.Contact
	feeds   map[string]domain.Publication
	feedOrd []string
	reviews map[string][]domain.Comment
	shops   map[string]domain.MetricSnapshot
	colls   map[string]domain.CollectionItem
}

// NewMemoryTransport constructs a seeded MemoryTransport.
func NewMemoryTransport(now func() time.Time) *MemoryTransport {
	if now == nil {
		now = time.Now
	}
	t0 := now().UTC()
	m := &MemoryTransport{
		now:     now,
		cookie:  "dper=mem-dper-token; ll=7fd06e815b796be3df069dec7836c3df",
		selfID:  "88001001",
		nextSeq: 5000000000,
		members: make(map[string]domain.Contact),
		feeds:   make(map[string]domain.Publication),
		reviews: make(map[string][]domain.Comment),
		shops:   make(map[string]domain.MetricSnapshot),
		colls:   make(map[string]domain.CollectionItem),
	}

	m.members["88001001"] = domain.Contact{
		ContactID: "88001001",
		Platform:  Platform,
		Name:      "申城探店笔记",
		Handle:    "88001001",
		Bio:       "专注上海/江浙沪餐厅与咖啡店评测",
		AvatarURL: "https://p0.meituan.net/userheadpicbackend/default.jpg",
		UpdatedAt: t0,
		Extras: domain.Extras{
			"dianping.vip_level":     int64(7),
			"dianping.review_count":  int64(142),
			"dianping.checkin_count": int64(318),
			"dianping.followers":     int64(4200),
		},
	}
	m.members["88002002"] = domain.Contact{
		ContactID: "88002002",
		Platform:  Platform,
		Name:      "点评美食家林夕",
		Handle:    "88002002",
		Bio:       "V8 美食点评达人",
		AvatarURL: "https://p0.meituan.net/userheadpicbackend/linxi.jpg",
		UpdatedAt: t0,
		Extras: domain.Extras{
			"dianping.vip_level":     int64(8),
			"dianping.review_count":  int64(486),
			"dianping.checkin_count": int64(902),
			"dianping.followers":     int64(19800),
		},
	}

	f1 := domain.Publication{
		PublicationID: "4100000001",
		RemoteID:      "4100000001",
		RemoteURL:     "https://www.dianping.com/review/4100000001",
		Platform:      Platform,
		Kind:          domain.ContentKindPost,
		Status:        domain.PublishStatusPublished,
		AuthorID:      "88002002",
		AuthorName:    "点评美食家林夕",
		AuthorHandle:  "88002002",
		Title:         "本帮菜老字号午市体验",
		Body:          "环境安静，服务细致，红烧肉火候到位。",
		PublishedAt:   t0.Add(-2 * time.Hour),
		CreatedAt:     t0.Add(-2 * time.Hour),
		UpdatedAt:     t0.Add(-2 * time.Hour),
		Extras: domain.Extras{
			"dianping.feed_type":       int64(101),
			"dianping.shop_id":         "G123456",
			"dianping.shop_name":       "外滩老字号本帮馆",
			"dianping.star":            float64(4.5),
			"dianping.avg_price":       float64(168),
			"dianping.text_obfuscated": false,
		},
	}
	f2 := domain.Publication{
		PublicationID: "4100000002",
		RemoteID:      "4100000002",
		RemoteURL:     "https://www.dianping.com/note/4100000002",
		Platform:      Platform,
		Kind:          domain.ContentKindArticle,
		Status:        domain.PublishStatusPublished,
		AuthorID:      "88002002",
		AuthorName:    "点评美食家林夕",
		AuthorHandle:  "88002002",
		Title:         "静安寺周边手冲咖啡地图",
		Body:          "整理了五家适合周末静坐的手冲馆子。",
		PublishedAt:   t0.Add(-1 * time.Hour),
		CreatedAt:     t0.Add(-1 * time.Hour),
		UpdatedAt:     t0.Add(-1 * time.Hour),
		Extras: domain.Extras{
			"dianping.feed_type":       int64(4208),
			"dianping.shop_id":         "G654321",
			"dianping.shop_name":       "静安手冲研习社",
			"dianping.star":            float64(5.0),
			"dianping.text_obfuscated": false,
		},
	}
	m.feeds[f1.PublicationID] = f1
	m.feeds[f2.PublicationID] = f2
	m.feedOrd = []string{f2.PublicationID, f1.PublicationID}

	m.reviews["G123456"] = []domain.Comment{
		{
			CommentID:  "rev-9001",
			Platform:   Platform,
			ContentID:  "G123456",
			AuthorID:   "88002002",
			AuthorName: "点评美食家林夕",
			Text:       "环境安静，服务细致，推荐提前预约。",
			LikeCount:  23,
			CreatedAt:  t0.Add(-2 * time.Hour),
			Extras: domain.Extras{
				"dianping.star":            float64(4.5),
				"dianping.avg_price":       float64(168),
				"dianping.text_obfuscated": false,
			},
		},
	}
	m.shops["G123456"] = domain.MetricSnapshot{
		SubjectID:  "G123456",
		Platform:   Platform,
		CapturedAt: t0,
		Counters: map[string]float64{
			"star":         4.6,
			"review_count": 1248,
			"avg_price":    168,
			"taste_score":  8.9,
			"env_score":    8.7,
			"svc_score":    8.8,
		},
		Extras: domain.Extras{"dianping.shop_name": "外滩老字号本帮馆"},
	}
	m.colls["G123456"] = domain.CollectionItem{
		ItemID:     "G123456",
		Platform:   Platform,
		Kind:       "shop",
		Title:      "外滩老字号本帮馆",
		Text:       "人均 ¥168 · 4.6 分",
		SourceID:   "G123456",
		SourceName: "大众点评",
		URL:        "https://www.dianping.com/shop/G123456",
		CreatedAt:  t0.Add(-24 * time.Hour),
		UpdatedAt:  t0.Add(-24 * time.Hour),
	}
	return m
}

// SeedFeed inserts a publication into the in-memory backend for poller tests.
func (m *MemoryTransport) SeedFeed(pub domain.Publication) string {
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
	pub.CreatedAt = pub.PublishedAt
	pub.UpdatedAt = pub.PublishedAt
	m.feeds[pub.PublicationID] = pub
	m.feedOrd = append([]string{pub.PublicationID}, m.feedOrd...)
	return pub.PublicationID
}

func (m *MemoryTransport) SetCookie(_ context.Context, cookie string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cookie = cookie
	return nil
}

func (m *MemoryTransport) ClearCookie(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cookie = ""
	return nil
}

func (m *MemoryTransport) HasSession() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return hasSessionCookie(m.cookie)
}

func (m *MemoryTransport) SelfMemberID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.selfID
}

func (m *MemoryTransport) GetMember(_ context.Context, memberID string) (domain.Contact, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.members[strings.TrimSpace(memberID)]
	if !ok {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("dianping member %q not found", memberID))
	}
	return c, nil
}

func (m *MemoryTransport) SearchMembers(_ context.Context, query string, pageSize int32) ([]domain.Contact, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var out []domain.Contact
	for _, c := range m.members {
		if q == "" || strings.Contains(strings.ToLower(c.Name+" "+c.ContactID+" "+c.Bio), q) {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b domain.Contact) int {
		return strings.Compare(a.ContactID, b.ContactID)
	})
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, nil
}

func (m *MemoryTransport) GetOwnProfile(_ context.Context) (domain.OwnProfile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := m.members[m.selfID]
	return domain.OwnProfile{
		UserID:      c.ContactID,
		Platform:    Platform,
		Handle:      c.Handle,
		DisplayName: c.Name,
		AvatarURL:   c.AvatarURL,
		Bio:         c.Bio,
		SyncedAt:    m.now().UTC(),
		Extras:      c.Extras,
	}, nil
}

func (m *MemoryTransport) ListUserFeeds(_ context.Context, memberID string, feedKind string, pageSize int32, _ string) ([]domain.Publication, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.Publication
	for _, id := range m.feedOrd {
		p := m.feeds[id]
		if memberID != "" && p.AuthorID != memberID {
			continue
		}
		if feedKind == "checkin" && p.Kind != domain.ContentKindMoment {
			continue
		}
		if feedKind == "guide" && p.Kind != domain.ContentKindArticle {
			continue
		}
		if feedKind == "review" && p.Kind != domain.ContentKindPost {
			continue
		}
		out = append(out, p)
	}
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, "", nil
}

func (m *MemoryTransport) GetFeedItem(_ context.Context, itemID string) (domain.Publication, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.feeds[strings.TrimSpace(itemID)]
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("dianping feed item %q not found", itemID))
	}
	return p, nil
}

func (m *MemoryTransport) ListShopReviews(_ context.Context, shopID string, pageSize int32, _ string) ([]domain.Comment, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := slices.Clone(m.reviews[strings.TrimSpace(shopID)])
	if pageSize > 0 && int(pageSize) < len(list) {
		list = list[:pageSize]
	}
	return list, "", nil
}

func (m *MemoryTransport) ListCollections(_ context.Context, pageSize int32, _ string) ([]domain.CollectionItem, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.CollectionItem
	for _, it := range m.colls {
		out = append(out, it)
	}
	slices.SortFunc(out, func(a, b domain.CollectionItem) int {
		return strings.Compare(a.ItemID, b.ItemID)
	})
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, "", nil
}

func (m *MemoryTransport) GetCollection(_ context.Context, itemID string) (domain.CollectionItem, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	it, ok := m.colls[strings.TrimSpace(itemID)]
	if !ok {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("dianping collection %q not found", itemID))
	}
	return it, nil
}

func (m *MemoryTransport) GetAccountMetrics(_ context.Context) (domain.MetricSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := m.members[m.selfID]
	return domain.MetricSnapshot{
		SubjectID:  c.ContactID,
		Platform:   Platform,
		CapturedAt: m.now().UTC(),
		Counters: map[string]float64{
			"followers":     4200,
			"review_count":  142,
			"checkin_count": 318,
			"vip_level":     7,
		},
	}, nil
}

func (m *MemoryTransport) GetShopMetrics(_ context.Context, shopID string) (domain.MetricSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if snap, ok := m.shops[strings.TrimSpace(shopID)]; ok {
		return snap, nil
	}
	return domain.MetricSnapshot{
		SubjectID:  shopID,
		Platform:   Platform,
		CapturedAt: m.now().UTC(),
		Counters: map[string]float64{
			"star":         0,
			"review_count": 0,
		},
	}, nil
}

func (m *MemoryTransport) DownloadMedia(_ context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if len(ref.InlineBytes) > 0 {
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: sha256Hex(ref.InlineBytes),
			MimeType:   defaultStr(ref.MimeType, "application/octet-stream"),
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
			CreatedAt:  m.now().UTC(),
		}, nil
	}
	return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, "dianping media not found in memory transport")
}

func (m *MemoryTransport) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
	}
	return ref, nil
}
