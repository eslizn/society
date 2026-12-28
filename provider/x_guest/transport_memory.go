package xguest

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

// MemoryTransport is a deterministic, seeded in-memory X Guest backend used by
// TCK tests and local examples.
type MemoryTransport struct {
	mu      sync.RWMutex
	now     func() time.Time
	nextSeq uint64
	users   map[string]domain.Contact
	tweets  map[string]domain.Publication
	order   []string // intentionally can place an older pinned tweet at index 0
}

// NewMemoryTransport constructs a seeded MemoryTransport with @NASA sample data.
func NewMemoryTransport(now func() time.Time) *MemoryTransport {
	if now == nil {
		now = time.Now
	}
	t0 := now().UTC()
	m := &MemoryTransport{
		now:     now,
		nextSeq: 2137264126087016900,
		users:   make(map[string]domain.Contact),
		tweets:  make(map[string]domain.Publication),
	}

	m.users["nasa"] = domain.Contact{
		ContactID: "11348282",
		Platform:  Platform,
		Name:      "NASA",
		Handle:    "NASA",
		AvatarURL: "https://pbs.twimg.com/profile_images/nasa_normal.jpg",
		Bio:       "There's space for everybody.",
		UpdatedAt: t0,
		Extras: domain.Extras{
			"x.rest_id":         "11348282",
			"x.followers_count": int64(82000000),
			"x.verified":        true,
		},
	}
	m.users["golang"] = domain.Contact{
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

	pinned := domain.Publication{
		PublicationID:   "2137141555320287367",
		RemoteID:        "2137141555320287367",
		RemoteURL:       "https://x.com/NASA/status/2137141555320287367",
		Platform:        Platform,
		Kind:            domain.ContentKindPost,
		Status:          domain.PublishStatusPublished,
		AuthorID:        "11348282",
		AuthorName:      "NASA",
		AuthorHandle:    "NASA",
		AuthorAvatarURL: "https://pbs.twimg.com/profile_images/nasa_normal.jpg",
		Body:            "Pinned mission overview from earlier today.",
		PublishedAt:     t0.Add(-8 * time.Hour),
		CreatedAt:       t0.Add(-8 * time.Hour),
		UpdatedAt:       t0.Add(-8 * time.Hour),
		Extras: domain.Extras{
			"x.rest_id":        "2137141555320287367",
			"x.favorite_count": int64(1420),
			"x.retweet_count":  int64(320),
			"x.reply_count":    int64(98),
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
		AuthorID:        "11348282",
		AuthorName:      "NASA",
		AuthorHandle:    "NASA",
		AuthorAvatarURL: "https://pbs.twimg.com/profile_images/nasa_normal.jpg",
		Body:            "Artemis orbital telemetry update.",
		PublishedAt:     t0.Add(-10 * time.Minute),
		CreatedAt:       t0.Add(-10 * time.Minute),
		UpdatedAt:       t0.Add(-10 * time.Minute),
		Extras: domain.Extras{
			"x.rest_id":        "2137264126087016835",
			"x.favorite_count": int64(5120),
			"x.retweet_count":  int64(1200),
			"x.reply_count":    int64(340),
			"x.view_count":     int64(420000),
			"x.is_retweet":     false,
		},
	}
	m.tweets[pinned.PublicationID] = pinned
	m.tweets[latest.PublicationID] = latest
	// Place older pinned tweet at index 0 to mirror real X Guest UserTweets ordering.
	m.order = []string{pinned.PublicationID, latest.PublicationID}
	return m
}

// SeedTweet inserts a tweet into the memory transport (optionally prepended or appended).
func (m *MemoryTransport) SeedTweet(pub domain.Publication, appendAfterPinned bool) string {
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
	m.tweets[pub.PublicationID] = pub
	if appendAfterPinned && len(m.order) > 0 {
		// Keep index 0 pinned and place the newer tweet after it.
		m.order = append([]string{m.order[0], pub.PublicationID}, m.order[1:]...)
	} else {
		m.order = append([]string{pub.PublicationID}, m.order...)
	}
	return pub.PublicationID
}

func (m *MemoryTransport) GetUserByScreenName(_ context.Context, handle string) (domain.Contact, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	key := strings.ToLower(normalizeHandle(handle))
	if u, ok := m.users[key]; ok {
		return u, nil
	}
	for _, u := range m.users {
		if u.ContactID == handle {
			return u, nil
		}
	}
	return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x user %q not found", handle))
}

func (m *MemoryTransport) ListCachedUsers(_ context.Context, query string, pageSize int32) ([]domain.Contact, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var out []domain.Contact
	for _, u := range m.users {
		if q == "" || strings.Contains(strings.ToLower(u.Name+" "+u.Handle+" "+u.ContactID), q) {
			out = append(out, u)
		}
	}
	slices.SortFunc(out, func(a, b domain.Contact) int {
		return strings.Compare(a.Handle, b.Handle)
	})
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, nil
}

func (m *MemoryTransport) ListUserTweets(_ context.Context, userRef string, feedMode string, pageSize int32, _ string) ([]domain.Publication, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ref := strings.ToLower(normalizeHandle(userRef))
	var out []domain.Publication
	for _, id := range m.order {
		tw, ok := m.tweets[id]
		if !ok {
			continue
		}
		if ref != "" && !strings.EqualFold(tw.AuthorHandle, ref) && tw.AuthorID != userRef {
			continue
		}
		if feedMode != "all" {
			if isRT, ok := tw.Extras["x.is_retweet"].(bool); ok && isRT {
				continue
			}
		}
		out = append(out, tw)
	}
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, "", nil
}

func (m *MemoryTransport) GetUserByRestID(_ context.Context, restID string) (domain.Contact, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, u := range m.users {
		if u.ContactID == strings.TrimSpace(restID) {
			return u, nil
		}
	}
	return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x user %q not found", restID))
}

func (m *MemoryTransport) GetTweetDetail(_ context.Context, tweetID string) (domain.Publication, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tw, ok := m.tweets[strings.TrimSpace(tweetID)]
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x tweet %q not found", tweetID))
	}
	return tw, nil
}

func (m *MemoryTransport) ListReplies(_ context.Context, tweetID string, pageSize int32, _ string) ([]domain.Comment, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.tweets[strings.TrimSpace(tweetID)]; !ok {
		return []domain.Comment{}, "", nil
	}
	out := []domain.Comment{
		{
			CommentID:  tweetID + "-r1",
			Platform:   Platform,
			ContentID:  tweetID,
			AuthorID:   "113419064",
			AuthorName: "Go",
			Text:       "Guest-readable reply!",
			LikeCount:  5,
			CreatedAt:  m.now().UTC(),
		},
	}
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, "", nil
}

func (m *MemoryTransport) ReadArticle(_ context.Context, tweetID string) (domain.ArticleContent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tw, ok := m.tweets[strings.TrimSpace(tweetID)]
	if !ok {
		return domain.ArticleContent{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x tweet %q not found", tweetID))
	}
	return domain.ArticleContent{
		Title:    defaultStr(tw.Title, "@"+tw.AuthorHandle),
		Author:   tw.AuthorName,
		URL:      tw.RemoteURL,
		Markdown: tw.Body,
	}, nil
}

func (m *MemoryTransport) GetTweetMetrics(_ context.Context, tweetID string) (domain.MetricSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tw, ok := m.tweets[strings.TrimSpace(tweetID)]
	if !ok {
		// Provide deterministic metrics if TCK passes default "content-tck-1".
		if tweetID == "content-tck-1" {
			return domain.MetricSnapshot{
				SubjectID:  tweetID,
				Platform:   Platform,
				CapturedAt: m.now().UTC(),
				Counters:   map[string]float64{"views": 0, "likes": 0, "retweets": 0, "replies": 0},
			}, nil
		}
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x tweet %q not found", tweetID))
	}
	counters := map[string]float64{}
	for src, dst := range map[string]string{
		"x.favorite_count": "likes",
		"x.retweet_count":  "retweets",
		"x.reply_count":    "replies",
		"x.view_count":     "views",
	} {
		if v, ok := tw.Extras[src].(int64); ok {
			counters[dst] = float64(v)
		}
	}
	return domain.MetricSnapshot{
		SubjectID:  tweetID,
		Platform:   Platform,
		CapturedAt: m.now().UTC(),
		Counters:   counters,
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
	return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, "x guest media not found in memory transport")
}

func (m *MemoryTransport) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
	}
	return ref, nil
}
