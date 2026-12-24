// Package scope implements a Cordis-inspired hierarchical Scope tree providing
// generic typed service injection and LIFO reversible Effect disposal.
package scope

import (
	"slices"
	"sync"
)

// DisposeFunc undoes a registered effect when a plugin unloads or a Scope closes.
type DisposeFunc func()

// ServiceKey uniquely identifies a typed service capability within a Scope tree.
type ServiceKey[T any] struct {
	name string
}

// NewServiceKey creates a named typed ServiceKey.
func NewServiceKey[T any](name string) ServiceKey[T] {
	return ServiceKey[T]{name: name}
}

// Name returns the canonical string identifier for this key.
func (k ServiceKey[T]) Name() string {
	return k.name
}

type effectEntry struct {
	id uint64
	fn DisposeFunc
}

// Scope represents a hierarchical lifetime boundary (Root -> Engine -> Account / Plugin / Bridge).
type Scope struct {
	name   string
	parent *Scope

	mu       sync.RWMutex
	closed   bool
	services map[string]any
	children []*Scope
	nextID   uint64
	effects  []effectEntry
}

// NewRoot creates an independent top-level Scope.
func NewRoot(name string) *Scope {
	return &Scope{
		name:     name,
		services: make(map[string]any),
	}
}

// Name returns the Scope label.
func (s *Scope) Name() string {
	if s == nil {
		return ""
	}
	return s.name
}

// Parent returns the parent Scope, or nil if s is a root Scope.
func (s *Scope) Parent() *Scope {
	if s == nil {
		return nil
	}
	return s.parent
}

// Child creates a nested child Scope whose lifetime is bound to s.
func (s *Scope) Child(name string) *Scope {
	c := &Scope{
		name:     name,
		parent:   s,
		services: make(map[string]any),
	}
	if s == nil {
		return c
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		c.Close()
		return c
	}
	s.children = append(s.children, c)
	s.mu.Unlock()
	return c
}

// Closed reports whether s has already been closed.
func (s *Scope) Closed() bool {
	if s == nil {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.closed
}

// Effect registers a reversible cleanup callback tied to s. If s is already
// closed, fn runs immediately. The returned DisposeFunc is idempotent and
// unregisters fn so it will not run twice when s.Close() executes.
func (s *Scope) Effect(fn DisposeFunc) DisposeFunc {
	if fn == nil {
		return func() {}
	}
	if s == nil {
		fn()
		return func() {}
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		fn()
		return func() {}
	}
	s.nextID++
	id := s.nextID
	s.effects = append(s.effects, effectEntry{id: id, fn: fn})
	s.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			var run DisposeFunc
			s.mu.Lock()
			for i, e := range s.effects {
				if e.id == id {
					run = e.fn
					s.effects = slices.Delete(s.effects, i, i+1)
					break
				}
			}
			s.mu.Unlock()
			if run != nil {
				run()
			}
		})
	}
}

// Close unwinds all child scopes and effects in strict LIFO reverse order.
// Calling Close more than once is a safe no-op.
func (s *Scope) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	children := s.children
	s.children = nil
	effects := s.effects
	s.effects = nil
	s.services = nil
	parent := s.parent
	s.mu.Unlock()

	// Detach from parent so repeated child creation/close doesn't leak slice entries.
	if parent != nil {
		parent.removeChild(s)
	}

	// Unwind children in LIFO order.
	for i := len(children) - 1; i >= 0; i-- {
		children[i].Close()
	}
	// Unwind effects in LIFO order.
	for i := len(effects) - 1; i >= 0; i-- {
		effects[i].fn()
	}
}

func (s *Scope) removeChild(child *Scope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	for i, c := range s.children {
		if c == child {
			s.children = slices.Delete(s.children, i, i+1)
			return
		}
	}
}

// Provide binds val to key in s and returns a reversible dispose function.
func Provide[T any](s *Scope, key ServiceKey[T], val T) DisposeFunc {
	if s == nil {
		return func() {}
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return func() {}
	}
	prev, hadPrev := s.services[key.name]
	s.services[key.name] = val
	s.mu.Unlock()

	return s.Effect(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.services == nil {
			return
		}
		if hadPrev {
			s.services[key.name] = prev
		} else {
			delete(s.services, key.name)
		}
	})
}

// Resolve looks up key starting at s and walking up ancestor Scopes.
func Resolve[T any](s *Scope, key ServiceKey[T]) (T, bool) {
	var zero T
	for cur := s; cur != nil; cur = cur.parent {
		cur.mu.RLock()
		if !cur.closed && cur.services != nil {
			if raw, ok := cur.services[key.name]; ok {
				if val, match := raw.(T); match {
					cur.mu.RUnlock()
					return val, true
				}
			}
		}
		cur.mu.RUnlock()
	}
	return zero, false
}
