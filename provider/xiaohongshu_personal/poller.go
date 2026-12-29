package xiaohongshupersonal

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
)

const maxSeenPerUser = 512

type pollWatermark struct {
	initialized bool
	maxID       uint64
	maxHexID    string
	maxTime     time.Time
	seen        map[string]struct{}
	seenOrder   []string
}

func (w *pollWatermark) remember(id string, pubTime time.Time) {
	if w.seen == nil {
		w.seen = make(map[string]struct{})
	}
	if _, exists := w.seen[id]; !exists {
		w.seen[id] = struct{}{}
		w.seenOrder = append(w.seenOrder, id)
		for len(w.seenOrder) > maxSeenPerUser {
			evict := w.seenOrder[0]
			w.seenOrder = w.seenOrder[1:]
			delete(w.seen, evict)
		}
	}
	if num, ok := parseUint64ID(id); ok && num > w.maxID {
		w.maxID = num
	} else if isHex24(id) {
		low := strings.ToLower(id)
		if low > w.maxHexID {
			w.maxHexID = low
		}
	}
	if pubTime.After(w.maxTime) {
		w.maxTime = pubTime
	}
}

func (w *pollWatermark) isNew(id string, pubTime time.Time) bool {
	if id == "" {
		return false
	}
	if _, exists := w.seen[id]; exists {
		return false
	}
	if num, ok := parseUint64ID(id); ok && w.maxID > 0 {
		return num > w.maxID
	}
	if !w.maxTime.IsZero() && !pubTime.IsZero() {
		return pubTime.After(w.maxTime)
	}
	if isHex24(id) && w.maxHexID != "" {
		return strings.ToLower(id) > w.maxHexID
	}
	return true
}

type poller struct {
	mu       sync.Mutex
	interval time.Duration
	marks    map[string]*pollWatermark
	targets  func() []string
	fetch    func(ctx context.Context, userID string) ([]domain.Publication, error)
	emit     func(pub domain.Publication)
}

func newPoller(
	interval time.Duration,
	targets func() []string,
	fetch func(ctx context.Context, userID string) ([]domain.Publication, error),
	emit func(pub domain.Publication),
) *poller {
	return &poller{
		interval: interval,
		marks:    make(map[string]*pollWatermark),
		targets:  targets,
		fetch:    fetch,
		emit:     emit,
	}
}

func (p *poller) forget(key string) {
	p.mu.Lock()
	delete(p.marks, key)
	p.mu.Unlock()
}

func (p *poller) run(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	if p.interval <= 0 {
		return
	}
	wait := p.pollOnce(ctx)
	for {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-timer.C:
			wait = p.pollOnce(ctx)
		}
	}
}

func (p *poller) pollOnce(ctx context.Context) time.Duration {
	nextWait := p.interval
	for _, target := range p.targets() {
		if ctx.Err() != nil {
			return nextWait
		}
		items, err := p.fetch(ctx, target)
		if err != nil {
			var derr *domain.DomainError
			if errors.Is(err, domain.ErrRateLimited) && errors.As(err, &derr) && derr.RetryAfter > nextWait {
				nextWait = derr.RetryAfter
			}
			continue
		}
		for _, pub := range p.processItems(target, items) {
			if ctx.Err() != nil {
				return nextWait
			}
			p.emit(pub)
		}
	}
	return nextWait
}

func (p *poller) processItems(key string, items []domain.Publication) []domain.Publication {
	p.mu.Lock()
	defer p.mu.Unlock()
	wm, ok := p.marks[key]
	if !ok {
		wm = &pollWatermark{}
		p.marks[key] = wm
	}
	if !wm.initialized {
		for _, it := range items {
			wm.remember(it.PublicationID, it.PublishedAt)
		}
		wm.initialized = true
		return nil
	}
	var fresh []domain.Publication
	for _, it := range items {
		if wm.isNew(it.PublicationID, it.PublishedAt) {
			fresh = append(fresh, it)
		}
	}
	slices.SortFunc(fresh, func(a, b domain.Publication) int {
		na, oka := parseUint64ID(a.PublicationID)
		nb, okb := parseUint64ID(b.PublicationID)
		if oka && okb && na != nb {
			if na < nb {
				return -1
			}
			return 1
		}
		if !a.PublishedAt.Equal(b.PublishedAt) {
			if a.PublishedAt.Before(b.PublishedAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.PublicationID, b.PublicationID)
	})
	for _, it := range fresh {
		wm.remember(it.PublicationID, it.PublishedAt)
	}
	return fresh
}
