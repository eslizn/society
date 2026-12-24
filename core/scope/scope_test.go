package scope

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
)

func TestScopeLIFODisposal(t *testing.T) {
	root := NewRoot("root")
	if root.Name() != "root" {
		t.Fatalf("expected name root, got %q", root.Name())
	}
	if root.Parent() != nil {
		t.Fatalf("expected nil parent on root")
	}

	var order []string
	root.Effect(func() { order = append(order, "root-1") })
	root.Effect(func() { order = append(order, "root-2") })

	c1 := root.Child("child-1")
	if c1.Parent() != root {
		t.Fatalf("expected child parent to be root")
	}
	c1.Effect(func() { order = append(order, "c1-1") })
	c1.Effect(func() { order = append(order, "c1-2") })

	c2 := root.Child("child-2")
	c2.Effect(func() { order = append(order, "c2-1") })

	root.Close()
	if !root.Closed() || !c1.Closed() || !c2.Closed() {
		t.Fatalf("expected root and all children to be closed")
	}

	want := []string{"c2-1", "c1-2", "c1-1", "root-2", "root-1"}
	if !slices.Equal(order, want) {
		t.Fatalf("LIFO order mismatch: got %v, want %v", order, want)
	}

	// Second Close must be a safe no-op.
	root.Close()
	if len(order) != len(want) {
		t.Fatalf("expected idempotent Close, got %v", order)
	}
}

func TestEffectEarlyDisposeAndIdempotency(t *testing.T) {
	root := NewRoot("root")
	var calls atomic.Int32

	dispose := root.Effect(func() {
		calls.Add(1)
	})
	dispose()
	dispose()
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 call after repeated dispose, got %d", got)
	}

	// Closing root must not re-run the already-disposed effect.
	root.Close()
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 call after Close, got %d", got)
	}
}

func TestClosedScopeImmediateBehavior(t *testing.T) {
	root := NewRoot("root")
	root.Close()

	ran := false
	root.Effect(func() { ran = true })
	if !ran {
		t.Fatalf("expected Effect on closed scope to run immediately")
	}

	child := root.Child("late-child")
	if !child.Closed() {
		t.Fatalf("expected Child of closed scope to start closed")
	}

	key := NewServiceKey[string]("svc")
	if key.Name() != "svc" {
		t.Fatalf("unexpected key name %q", key.Name())
	}
	Provide(root, key, "val")
	if _, ok := Resolve(root, key); ok {
		t.Fatalf("expected Resolve on closed scope to return false")
	}
}

func TestProvideResolveHierarchyAndRestore(t *testing.T) {
	root := NewRoot("root")
	defer root.Close()

	key := NewServiceKey[string]("greeting")
	otherKey := NewServiceKey[int]("greeting") // same name, different type

	if _, ok := Resolve(root, key); ok {
		t.Fatalf("expected missing key to resolve false")
	}

	Provide(root, key, "hello")
	child := root.Child("child")
	if got, ok := Resolve(child, key); !ok || got != "hello" {
		t.Fatalf("expected inherited value hello, got %q (ok=%v)", got, ok)
	}
	if _, ok := Resolve(child, otherKey); ok {
		t.Fatalf("expected type mismatch to resolve false")
	}

	// Override in child, then dispose override to restore parent visibility.
	disposeOverride := Provide(child, key, "hola")
	if got, ok := Resolve(child, key); !ok || got != "hola" {
		t.Fatalf("expected overridden value hola, got %q (ok=%v)", got, ok)
	}
	disposeOverride()
	if got, ok := Resolve(child, key); !ok || got != "hello" {
		t.Fatalf("expected parent value hello after dispose, got %q (ok=%v)", got, ok)
	}

	// Override in same scope and restore previous value in same scope.
	disposeSame := Provide(root, key, "bonjour")
	if got, ok := Resolve(root, key); !ok || got != "bonjour" {
		t.Fatalf("expected bonjour, got %q", got)
	}
	disposeSame()
	if got, ok := Resolve(root, key); !ok || got != "hello" {
		t.Fatalf("expected restored hello, got %q", got)
	}
}

func TestNilScopeSafety(t *testing.T) {
	var s *Scope
	if s.Name() != "" || s.Parent() != nil || !s.Closed() {
		t.Fatalf("unexpected nil scope state")
	}
	s.Close()
	ran := false
	s.Effect(func() { ran = true })
	if !ran {
		t.Fatalf("expected Effect on nil scope to run immediately")
	}
	key := NewServiceKey[int]("k")
	Provide(s, key, 1)
	if _, ok := Resolve(s, key); ok {
		t.Fatalf("expected false from nil Resolve")
	}
}

func TestScopeConcurrency(t *testing.T) {
	root := NewRoot("root")
	key := NewServiceKey[int]("counter")
	Provide(root, key, 42)

	var wg sync.WaitGroup
	var effectCount atomic.Int64
	const workers = 32

	wg.Add(workers)
	for i := range workers {
		go func(id int) {
			defer wg.Done()
			child := root.Child("worker")
			child.Effect(func() { effectCount.Add(1) })
			if v, ok := Resolve(child, key); ok && v != 42 {
				t.Errorf("unexpected resolved value %d", v)
			}
			if id%2 == 0 {
				child.Close()
			}
		}(i)
	}
	wg.Wait()
	root.Close()

	if got := effectCount.Load(); got != workers {
		t.Fatalf("expected %d effect executions, got %d", workers, got)
	}
}
