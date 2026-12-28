package engine

import (
	"context"
	"errors"
	"fmt"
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
			return domain.EventEnvelope{}, err
		}
		if hooked.Drop {
			return hooked.Envelope, nil
		}
		ev = hooked.Envelope
	}

	stored, err := e.store.AppendEvent(ctx, ev)
	if err != nil {
		return domain.EventEnvelope{}, err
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
		case sub.ch <- ev:
		default:
			// Slow subscriber: drop non-blocking so ingestion never stalls.
		}
	}
}

func (e *Engine) addSubscriber(filter storage.EventFilter) *eventSubscriber {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	if e.subClosed {
		return nil
	}
	e.nextSubID++
	sub := &eventSubscriber{
		id:     e.nextSubID,
		filter: filter,
		ch:     make(chan domain.EventEnvelope, 64),
	}
	e.subscribers[sub.id] = sub
	return sub
}

func (e *Engine) removeSubscriber(id uint64) {
	e.subMu.Lock()
	sub, ok := e.subscribers[id]
	if ok {
		delete(e.subscribers, id)
	}
	e.subMu.Unlock()
	if ok {
		close(sub.ch)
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
		close(sub.ch)
	}
}

// SubscribeEvents opens a cursor-resumable event stream.
// It always emits an initial ControlFrame with EventControlKindReplayComplete
// immediately after registering the live subscription (and after any optional
// cursor replay) so callers and streaming transports observe deterministic
// readiness without subscribe-before-emit races.
// If opts.Cursor > 0 and earlier than EventStore.EarliestCursor() (when events
// have been pruned), it first emits a ControlFrame with
// EventControlKindCursorExpired carrying EarliestCursor and LatestCursor.
func (e *Engine) SubscribeEvents(ctx context.Context, opts SubscribeOptions) (<-chan EventFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	// Register live subscriber BEFORE reading backfill so no event is missed
	// between replay and live tail.
	sub := e.addSubscriber(opts.Filter)
	if sub == nil {
		return nil, domain.WrapError(domain.ErrAccountNotReady, "engine is shutting down")
	}
	out := make(chan EventFrame, 64)

	hbInterval := opts.HeartbeatInterval
	if hbInterval == 0 {
		hbInterval = e.defaultHeartbeatInterval
	}

	go func() {
		defer close(out)
		defer e.removeSubscriber(sub.id)

		sendFrame := func(frame EventFrame) bool {
			select {
			case out <- frame:
				return true
			case <-ctx.Done():
				return false
			case <-e.shutdownCh:
				return false
			}
		}

		var lastCursor int64
		earliest, _ := e.store.EarliestCursor(ctx)
		latest, _ := e.store.LatestCursor(ctx)

		if opts.Cursor > 0 || opts.IncludeBackfill {
			if opts.Cursor > 0 && earliest > 0 && opts.Cursor < earliest {
				if !sendFrame(EventFrame{
					Control: &domain.ControlFrame{
						Kind:           domain.EventControlKindCursorExpired,
						EarliestCursor: earliest,
						LatestCursor:   latest,
						Message:        fmt.Sprintf("requested cursor %d expired; earliest available cursor is %d", opts.Cursor, earliest),
						Timestamp:      e.Now(),
					},
				}) {
					return
				}
			}

			replayCursor := opts.Cursor
			if replayCursor > 0 && earliest > 0 && replayCursor < earliest {
				replayCursor = earliest - 1
			}
			backfill, err := e.store.ListEventsAfter(ctx, replayCursor, opts.Filter, 1000)
			if errors.Is(err, domain.ErrCursorExpired) {
				if !sendFrame(EventFrame{
					Control: &domain.ControlFrame{
						Kind:           domain.EventControlKindCursorExpired,
						EarliestCursor: earliest,
						LatestCursor:   latest,
						Message:        "requested cursor expired; resync or resume from earliest_cursor",
						Timestamp:      e.Now(),
					},
				}) {
					return
				}
			} else if err == nil {
				for i := range backfill {
					ev := backfill[i]
					if ev.Cursor > lastCursor {
						lastCursor = ev.Cursor
					}
					if !sendFrame(EventFrame{Event: &ev}) {
						return
					}
				}
			}
		}

		// Always emit an initial REPLAY_COMPLETE control frame after registering
		// the live subscription (and finishing any requested replay) so remote
		// streams flush headers immediately and callers have a deterministic ready barrier.
		if !sendFrame(EventFrame{
			Control: &domain.ControlFrame{
				Kind:           domain.EventControlKindReplayComplete,
				EarliestCursor: earliest,
				LatestCursor:   max(lastCursor, latest),
				Timestamp:      e.Now(),
			},
		}) {
			return
		}

		var hbCh <-chan time.Time
		if hbInterval > 0 {
			ticker := time.NewTicker(hbInterval)
			defer ticker.Stop()
			hbCh = ticker.C
		}

		for {
			select {
			case <-ctx.Done():
				return
			case <-e.shutdownCh:
				return
			case ev, ok := <-sub.ch:
				if !ok {
					return
				}
				if ev.Cursor <= lastCursor {
					continue
				}
				lastCursor = ev.Cursor
				evCopy := ev
				if !sendFrame(EventFrame{Event: &evCopy}) {
					return
				}
			case <-hbCh:
				latest, _ := e.store.LatestCursor(ctx)
				if !sendFrame(EventFrame{
					Control: &domain.ControlFrame{
						Kind:         domain.EventControlKindHeartbeat,
						LatestCursor: max(lastCursor, latest),
						Timestamp:    e.Now(),
					},
				}) {
					return
				}
			}
		}
	}()

	return out, nil
}
