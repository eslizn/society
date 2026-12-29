package engine

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/seam/storage"
)

// EventFrame is delivered on SubscribeEvents streams, carrying either a durable
// EventEnvelope or a stream lifecycle ControlFrame.
type EventFrame struct {
	Event   *domain.EventEnvelope `json:"event,omitempty"`
	Control *domain.ControlFrame  `json:"control,omitempty"`
}

// SubscribeOptions configures SubscribeEvents cursor replay, filtering, and heartbeats.
type SubscribeOptions struct {
	Cursor            int64
	Filter            storage.EventFilter
	HeartbeatInterval time.Duration
	IncludeBackfill   bool
}

// IngestEvent runs inbound Waterfall hooks (for message events), persists ev to
// EventStore with a monotonic cursor, broadcasts to live subscribers, and
// dispatches onto typed EventBus topics.
func (e *Engine) IngestEvent(ctx context.Context, ev domain.EventEnvelope) (domain.EventEnvelope, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = e.Now()
	}
	if ev.EventID == "" {
		ev.EventID = e.nextID("evt")
	}
	if ev.Topic == "" {
		ev.Topic = inferEventTopic(ev)
	}

	// Run inbound Waterfall hook for incoming messages before persistence/broadcast.
	if ev.Message != nil && !ev.Message.IsOutgoing {
		hooked, err := event.Waterfall(ctx, e.eventBus, TopicHookInboundMessage, InboundMessageHook{
			AccountID: ev.AccountID,
			Envelope:  ev,
		})
		if err != nil {
			return domain.EventEnvelope{}, domain.NormalizeError(err)
		}
		if hooked.Drop {
			return hooked.Envelope, nil
		}
		ev = hooked.Envelope
	}

	stored, err := e.store.AppendEvent(ctx, ev)
	if err != nil {
		return domain.EventEnvelope{}, domain.NormalizeError(err)
	}

	e.broadcastEvent(stored)
	e.dispatchBusTopic(ctx, stored)
	return stored, nil
}

func inferEventTopic(ev domain.EventEnvelope) string {
	switch {
	case ev.Message != nil:
		return TopicInboundMessage.Name()
	case ev.Comment != nil:
		return TopicEngagement.Name()
	case ev.Publication != nil:
		return TopicPublication.Name()
	case ev.Account != nil:
		return TopicAccountStatus.Name()
	default:
		return TopicSystem.Name()
	}
}

func (e *Engine) dispatchBusTopic(ctx context.Context, ev domain.EventEnvelope) {
	switch ev.Topic {
	case TopicInboundMessage.Name():
		_ = event.Emit(ctx, e.eventBus, TopicInboundMessage, ev)
	case TopicInboundPublication.Name():
		_ = event.Emit(ctx, e.eventBus, TopicInboundPublication, ev)
	case TopicAccountStatus.Name():
		_ = event.Emit(ctx, e.eventBus, TopicAccountStatus, ev)
	case TopicAuthChallenge.Name():
		_ = event.Emit(ctx, e.eventBus, TopicAuthChallenge, ev)
	case TopicEngagement.Name():
		_ = event.Emit(ctx, e.eventBus, TopicEngagement, ev)
	case TopicPublication.Name():
		_ = event.Emit(ctx, e.eventBus, TopicPublication, ev)
	default:
		_ = event.Emit(ctx, e.eventBus, TopicSystem, ev)
	}
}

func (e *Engine) pumpDriverEvents(ctx context.Context, accountID, platform string, rt *accountRuntime) {
	defer close(rt.pumpDone)
	ch := rt.driver.Events()
	if ch == nil {
		<-ctx.Done()
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.AccountID == "" {
				ev.AccountID = accountID
			}
			if ev.Platform == "" {
				ev.Platform = platform
			}
			_, _ = e.IngestEvent(ctx, ev)
		}
	}
}

func (e *Engine) broadcastEvent(ev domain.EventEnvelope) {
	e.subMu.RLock()
	defer e.subMu.RUnlock()
	for _, sub := range e.subscribers {
		if !sub.filter.Matches(ev) {
			continue
		}
		select {
		case sub.wake <- struct{}{}:
		default:
			// A wakeup is already queued. Events remain in the store.
		}
	}
}

func (e *Engine) addSubscriber(filter storage.EventFilter, cancel context.CancelFunc) *eventSubscriber {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	if e.subClosed {
		return nil
	}
	e.streamWG.Add(1)
	e.nextSubID++
	sub := &eventSubscriber{
		id:     e.nextSubID,
		filter: filter,
		wake:   make(chan struct{}, 1), cancel: cancel,
	}
	e.subscribers[sub.id] = sub
	return sub
}

func (e *Engine) removeSubscriber(id uint64) {
	defer e.streamWG.Done()
	e.subMu.Lock()
	sub, ok := e.subscribers[id]
	if ok {
		delete(e.subscribers, id)
	}
	e.subMu.Unlock()
	if ok {
		sub.cancel()
	}
}

func (e *Engine) closeAllSubscribers() {
	e.shutdownOnce.Do(func() {
		close(e.shutdownCh)
	})
	e.subMu.Lock()
	e.subClosed = true
	subs := e.subscribers
	e.subscribers = make(map[uint64]*eventSubscriber)
	e.subMu.Unlock()
	for _, sub := range subs {
		sub.cancel()
	}
}

// SubscribeEvents snapshots the replay boundary before returning. Live notifications
// are hints only: both history and live events are read in durable cursor order.
func (e *Engine) SubscribeEvents(ctx context.Context, opts SubscribeOptions) (<-chan EventFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Cursor < 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "negative event cursor")
	}
	ctx, cancel := context.WithCancel(ctx)
	filter := storage.EventFilter{AccountIDs: slices.Clone(opts.Filter.AccountIDs), Platforms: slices.Clone(opts.Filter.Platforms), Topics: slices.Clone(opts.Filter.Topics)}
	sub := e.addSubscriber(filter, cancel)
	if sub == nil {
		cancel()
		return nil, domain.WrapError(domain.ErrAccountNotReady, "engine is shutting down")
	}
	latest, err := e.store.LatestCursor(ctx)
	if err != nil {
		e.removeSubscriber(sub.id)
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, "cannot read event cursor", domain.WithRetryable(true, time.Second))
	}
	after := opts.Cursor
	futureCursor := after > latest
	if after == 0 && !opts.IncludeBackfill {
		after = latest
	}
	interval := opts.HeartbeatInterval
	if interval == 0 {
		interval = e.defaultHeartbeatInterval
	}
	out := make(chan EventFrame, 64)
	stream := eventStream{engine: e, ctx: ctx, sub: sub, out: out, after: after, latest: latest, futureCursor: futureCursor}
	go stream.run(interval)
	return out, nil
}

type eventStream struct {
	engine                             *Engine
	ctx                                context.Context
	sub                                *eventSubscriber
	out                                chan EventFrame
	after, delivered, latest, earliest int64
	futureCursor                       bool
}

func (s *eventStream) send(frame EventFrame) bool {
	select {
	case <-s.ctx.Done():
		return false
	case s.out <- frame:
		return true
	}
}

func (s *eventStream) control(kind domain.EventControlKind, message string) bool {
	return s.send(EventFrame{Control: &domain.ControlFrame{
		Kind: kind, Message: message, Timestamp: s.engine.Now(),
		LatestCursor: s.latest, EarliestCursor: s.earliest, DeliveredCursor: s.delivered,
	}})
}

// catchUp stops at a fixed snapshot even when producers continuously append.
// after tracks scanned rows; delivered advances only after a successful send.
func (s *eventStream) catchUp() error {
	for {
		earliest, err := s.engine.store.EarliestCursor(s.ctx)
		if err != nil {
			return domain.NormalizeError(err)
		}
		s.earliest = earliest
		if s.futureCursor {
			s.futureCursor = false
			if !s.control(domain.EventControlKindCursorExpired, "cursor exceeds store head; resynchronizing") {
				return s.ctx.Err()
			}
			if earliest == 0 {
				s.after = s.latest
				return nil
			}
			s.after = earliest - 1
		}
		if s.after >= s.latest {
			return nil
		}
		if (earliest > 0 && s.after < earliest-1) || earliest == 0 {
			if !s.control(domain.EventControlKindCursorExpired, "history was pruned; resynchronize missing events") {
				return s.ctx.Err()
			}
			if earliest == 0 {
				s.after = s.latest
				return nil
			}
			s.after = earliest - 1
			if s.after >= s.latest {
				return nil
			}
		}
		page, err := s.engine.store.ListEventsAfter(s.ctx, s.after, s.sub.filter, 256)
		if errors.Is(err, domain.ErrCursorExpired) {
			// Retention advanced between the bounds check and the page read.
			next, readErr := s.engine.store.EarliestCursor(s.ctx)
			if readErr != nil {
				return readErr
			}
			if next != earliest {
				continue
			}
		}
		if err != nil {
			return err
		}
		// Cursor zero is a special "from beginning" query: stores may
		// silently skip pruned rows, so verify retention after the read.
		if s.after == 0 {
			current, readErr := s.engine.store.EarliestCursor(s.ctx)
			if readErr != nil {
				return readErr
			}
			if current != earliest {
				continue
			}
		}
		if len(page) == 0 {
			s.after = s.latest
			return nil
		}
		for i := range page {
			ev := page[i]
			if ev.Cursor > s.latest {
				s.after = s.latest
				return nil
			}
			if ev.Cursor <= s.after {
				return domain.ErrUpstreamTemporary
			}
			if !s.send(EventFrame{Event: &ev}) {
				return s.ctx.Err()
			}
			s.after = ev.Cursor
			s.delivered = ev.Cursor
		}
	}
}

func (s *eventStream) run(interval time.Duration) {
	defer close(s.out)
	defer s.engine.removeSubscriber(s.sub.id)
	// Poll even when heartbeat frames are disabled: another engine may append
	// through the same store without sending a local notification.
	poll := interval
	if poll <= 0 {
		poll = defaultHeartbeatInterval
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	replay, heartbeat := true, false
	for s.ctx.Err() == nil {
		var err error
		if !replay {
			var high int64
			high, err = s.engine.store.LatestCursor(s.ctx)
			if err == nil {
				s.latest = high
			}
		}
		if err == nil {
			err = s.catchUp()
		}
		if err != nil {
			if s.ctx.Err() != nil || !s.control(domain.EventControlKindBackpressure, "event store unavailable; retrying from last cursor") {
				return
			}
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		if replay {
			if !s.control(domain.EventControlKindReplayComplete, "") {
				return
			}
			replay = false
		} else if heartbeat && !s.control(domain.EventControlKindHeartbeat, "") {
			return
		}
		heartbeat = false
		select {
		case <-s.ctx.Done():
			return
		case <-s.sub.wake:
		case <-ticker.C:
			heartbeat = interval > 0
		}
	}
}
