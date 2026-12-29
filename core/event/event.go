// Package event implements a zero-dependency Cordis-style typed event bus
// supporting Emit, Serial, Parallel, and Waterfall dispatch with reversible
// Scope-bound subscriptions and context-propagated ReentrancyGuard protection.
package event

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/eslizn/society/core/scope"
)

// Topic uniquely identifies a typed event channel.
type Topic[T any] struct {
	name string
}

// NewTopic creates a typed event Topic with the given canonical name.
func NewTopic[T any](name string) Topic[T] {
	return Topic[T]{name: name}
}

// Name returns the canonical topic name.
func (t Topic[T]) Name() string {
	return t.name
}

// BusKey binds a Bus instance inside a Cordis-style Scope tree.
var BusKey = scope.NewServiceKey[*Bus]("event.bus")

type listenerEntry struct {
	id       uint64
	pluginID string
	fn       any
}

// Bus coordinates typed publish/subscribe listeners with safe lock-free dispatch.
type Bus struct {
	mu         sync.RWMutex
	nextID     uint64
	listeners  map[string][]listenerEntry
	waterfalls map[string][]listenerEntry
}

// NewBus constructs an empty isolated event Bus.
func NewBus() *Bus {
	return &Bus{
		listeners:  make(map[string][]listenerEntry),
		waterfalls: make(map[string][]listenerEntry),
	}
}

// On subscribes fn to topic. If sc is non-nil, the returned DisposeFunc is
// automatically bound to sc.Effect for LIFO cleanup on scope close.
func On[T any](b *Bus, sc *scope.Scope, topic Topic[T], fn func(context.Context, T) error) scope.DisposeFunc {
	return OnPlugin(b, sc, "", topic, fn)
}

// OnPlugin subscribes fn to topic tagged with pluginID. When an event context
// already carries pluginID in its reentrancy chain, this listener is skipped
// automatically to prevent self-triggered loops.
func OnPlugin[T any](b *Bus, sc *scope.Scope, pluginID string, topic Topic[T], fn func(context.Context, T) error) scope.DisposeFunc {
	if b == nil || topic.name == "" || fn == nil {
		return func() {}
	}
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.listeners[topic.name] = append(b.listeners[topic.name], listenerEntry{
		id:       id,
		pluginID: pluginID,
		fn:       fn,
	})
	b.mu.Unlock()

	dispose := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		list := b.listeners[topic.name]
		for i, e := range list {
			if e.id == id {
				list = slices.Delete(list, i, i+1)
				if len(list) == 0 {
					delete(b.listeners, topic.name)
				} else {
					b.listeners[topic.name] = list
				}
				return
			}
		}
	}
	if sc != nil {
		return sc.Effect(dispose)
	}
	var once sync.Once
	return func() { once.Do(dispose) }
}

// OnWaterfall registers a transforming handler for Waterfall dispatch on topic.
func OnWaterfall[T any](b *Bus, sc *scope.Scope, topic Topic[T], fn func(context.Context, T) (T, error)) scope.DisposeFunc {
	return OnPluginWaterfall(b, sc, "", topic, fn)
}

// OnPluginWaterfall registers a transforming Waterfall handler tagged with
// pluginID. If the dispatch context already has pluginID as an origin, the
// hook is skipped automatically so plugins never deadlock on their own writes.
func OnPluginWaterfall[T any](b *Bus, sc *scope.Scope, pluginID string, topic Topic[T], fn func(context.Context, T) (T, error)) scope.DisposeFunc {
	if b == nil || topic.name == "" || fn == nil {
		return func() {}
	}
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.waterfalls[topic.name] = append(b.waterfalls[topic.name], listenerEntry{
		id:       id,
		pluginID: pluginID,
		fn:       fn,
	})
	b.mu.Unlock()

	dispose := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		list := b.waterfalls[topic.name]
		for i, e := range list {
			if e.id == id {
				list = slices.Delete(list, i, i+1)
				if len(list) == 0 {
					delete(b.waterfalls, topic.name)
				} else {
					b.waterfalls[topic.name] = list
				}
				return
			}
		}
	}
	if sc != nil {
		return sc.Effect(dispose)
	}
	var once sync.Once
	return func() { once.Do(dispose) }
}

type typedListener[T any] struct {
	pluginID string
	fn       func(context.Context, T) error
}

type typedWaterfall[T any] struct {
	pluginID string
	fn       func(context.Context, T) (T, error)
}

func snapshotListeners[T any](b *Bus, name string) []typedListener[T] {
	if b == nil || name == "" {
		return nil
	}
	b.mu.RLock()
	list := b.listeners[name]
	if len(list) == 0 {
		b.mu.RUnlock()
		return nil
	}
	out := make([]typedListener[T], 0, len(list))
	for _, e := range list {
		if fn, ok := e.fn.(func(context.Context, T) error); ok {
			out = append(out, typedListener[T]{pluginID: e.pluginID, fn: fn})
		}
	}
	b.mu.RUnlock()
	return out
}

func snapshotWaterfalls[T any](b *Bus, name string) []typedWaterfall[T] {
	if b == nil || name == "" {
		return nil
	}
	b.mu.RLock()
	list := b.waterfalls[name]
	if len(list) == 0 {
		b.mu.RUnlock()
		return nil
	}
	out := make([]typedWaterfall[T], 0, len(list))
	for _, e := range list {
		if fn, ok := e.fn.(func(context.Context, T) (T, error)); ok {
			out = append(out, typedWaterfall[T]{pluginID: e.pluginID, fn: fn})
		}
	}
	b.mu.RUnlock()
	return out
}

// Emit invokes every listener in registration order without short-circuiting,
// returning all collected errors joined together. Returns ErrMaxReentrancyDepth
// if ctx exceeds MaxReentrancyDepth.
func Emit[T any](ctx context.Context, b *Bus, topic Topic[T], payload T) error {
	if err := CheckReentrancy(ctx); err != nil {
		return err
	}
	fns := snapshotListeners[T](b, topic.name)
	var errs []error
	for _, h := range fns {
		if h.pluginID != "" && HasPluginOrigin(ctx, h.pluginID) {
			continue
		}
		callCtx := ctx
		if h.pluginID != "" {
			callCtx = WithPluginOrigin(ctx, h.pluginID)
		}
		if err := h.fn(callCtx, payload); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Serial invokes listeners in registration order and stops on the first error
// or context cancellation. Returns ErrMaxReentrancyDepth if ctx exceeds
// MaxReentrancyDepth.
func Serial[T any](ctx context.Context, b *Bus, topic Topic[T], payload T) error {
	if err := CheckReentrancy(ctx); err != nil {
		return err
	}
	fns := snapshotListeners[T](b, topic.name)
	for _, h := range fns {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if h.pluginID != "" && HasPluginOrigin(ctx, h.pluginID) {
			continue
		}
		callCtx := ctx
		if h.pluginID != "" {
			callCtx = WithPluginOrigin(ctx, h.pluginID)
		}
		if err := h.fn(callCtx, payload); err != nil {
			return err
		}
	}
	return nil
}

// Parallel invokes all eligible listeners concurrently and waits for completion,
// returning all collected errors joined together. Returns ErrMaxReentrancyDepth
// if ctx exceeds MaxReentrancyDepth.
func Parallel[T any](ctx context.Context, b *Bus, topic Topic[T], payload T) error {
	if err := CheckReentrancy(ctx); err != nil {
		return err
	}
	fns := snapshotListeners[T](b, topic.name)
	if len(fns) == 0 {
		return nil
	}
	eligible := make([]typedListener[T], 0, len(fns))
	for _, h := range fns {
		if h.pluginID != "" && HasPluginOrigin(ctx, h.pluginID) {
			continue
		}
		eligible = append(eligible, h)
	}
	if len(eligible) == 0 {
		return nil
	}
	errs := make([]error, len(eligible))
	var wg sync.WaitGroup
	wg.Add(len(eligible))
	for i, h := range eligible {
		callCtx := ctx
		if h.pluginID != "" {
			callCtx = WithPluginOrigin(ctx, h.pluginID)
		}
		go func(idx int, hCtx context.Context, handler func(context.Context, T) error) {
			defer wg.Done()
			errs[idx] = handler(hCtx, payload)
		}(i, callCtx, h.fn)
	}
	wg.Wait()
	return errors.Join(errs...)
}

// Waterfall threads initial through registered OnWaterfall handlers in order,
// skipping plugin-tagged hooks whose pluginID is already in ctx's origin chain
// and stopping on the first error or context cancellation.
func Waterfall[T any](ctx context.Context, b *Bus, topic Topic[T], initial T) (T, error) {
	if err := CheckReentrancy(ctx); err != nil {
		return initial, err
	}
	fns := snapshotWaterfalls[T](b, topic.name)
	val := initial
	for _, h := range fns {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return val, err
			}
		}
		if h.pluginID != "" && HasPluginOrigin(ctx, h.pluginID) {
			continue
		}
		callCtx := ctx
		if h.pluginID != "" {
			callCtx = WithPluginOrigin(ctx, h.pluginID)
		}
		next, err := h.fn(callCtx, val)
		if err != nil {
			return val, err
		}
		val = next
	}
	return val, nil
}
