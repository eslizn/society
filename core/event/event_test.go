package event

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/eslizn/society/core/scope"
)

func TestBusEmitSerialParallelAndScopeDispose(t *testing.T) {
	bus := NewBus()
	root := scope.NewRoot("root")
	topic := NewTopic[string]("message.received")
	if topic.Name() != "message.received" {
		t.Fatalf("unexpected topic name %q", topic.Name())
	}

	var seen []string
	var mu sync.Mutex
	errBoom := errors.New("boom")

	On(bus, root, topic, func(ctx context.Context, msg string) error {
		mu.Lock()
		seen = append(seen, "h1:"+msg)
		mu.Unlock()
		return errBoom
	})

	child := root.Child("plugin-child")
	On(bus, child, topic, func(ctx context.Context, msg string) error {
		mu.Lock()
		seen = append(seen, "h2:"+msg)
		mu.Unlock()
		return nil
	})

	// Emit does not short-circuit on error.
	if err := Emit(context.Background(), bus, topic, "hi"); !errors.Is(err, errBoom) {
		t.Fatalf("expected errBoom from Emit, got %v", err)
	}
	if !slices.Equal(seen, []string{"h1:hi", "h2:hi"}) {
		t.Fatalf("Emit order mismatch: %v", seen)
	}

	// Serial stops on first error.
	seen = nil
	if err := Serial(context.Background(), bus, topic, "s1"); !errors.Is(err, errBoom) {
		t.Fatalf("expected errBoom from Serial, got %v", err)
	}
	if !slices.Equal(seen, []string{"h1:s1"}) {
		t.Fatalf("Serial should stop after first error, got %v", seen)
	}

	// Parallel invokes both concurrently.
	seen = nil
	if err := Parallel(context.Background(), bus, topic, "p1"); !errors.Is(err, errBoom) {
		t.Fatalf("expected errBoom from Parallel, got %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("expected 2 parallel handlers, got %v", seen)
	}

	// Closing child scope disposes h2 only.
	child.Close()
	seen = nil
	_ = Emit(context.Background(), bus, topic, "after-child-close")
	if !slices.Equal(seen, []string{"h1:after-child-close"}) {
		t.Fatalf("expected only h1 after child close, got %v", seen)
	}

	// Closing root disposes h1 too.
	root.Close()
	seen = nil
	if err := Emit(context.Background(), bus, topic, "after-root-close"); err != nil {
		t.Fatalf("expected nil after root close, got %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("expected no handlers after root close, got %v", seen)
	}
}

func TestWaterfallTransformAndCancel(t *testing.T) {
	bus := NewBus()
	root := scope.NewRoot("root")
	defer root.Close()

	beforeSend := NewTopic[string]("before.message.send")
	OnWaterfall(bus, root, beforeSend, func(ctx context.Context, text string) (string, error) {
		return text + " [signed]", nil
	})
	OnWaterfall(bus, root, beforeSend, func(ctx context.Context, text string) (string, error) {
		return ">> " + text, nil
	})

	out, err := Waterfall(context.Background(), bus, beforeSend, "hello")
	if err != nil {
		t.Fatalf("unexpected waterfall err: %v", err)
	}
	if out != ">> hello [signed]" {
		t.Fatalf("unexpected waterfall output: %q", out)
	}

	// Cancelled context stops waterfall immediately.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Waterfall(ctx, bus, beforeSend, "hello"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestReentrancyGuardSelfSkipAndMaxDepth(t *testing.T) {
	bus := NewBus()
	root := scope.NewRoot("root")
	defer root.Close()

	beforeSend := NewTopic[string]("before.message.send")
	var pluginACalls, pluginBCalls atomic.Int32

	OnPluginWaterfall(bus, root, "plugin-a", beforeSend, func(ctx context.Context, s string) (string, error) {
		pluginACalls.Add(1)
		return s + "+A", nil
	})
	OnPluginWaterfall(bus, root, "plugin-b", beforeSend, func(ctx context.Context, s string) (string, error) {
		pluginBCalls.Add(1)
		return s + "+B", nil
	})

	// When plugin-a originates the send, plugin-a's own Waterfall hook MUST be skipped,
	// while plugin-b still runs.
	ctxA := WithPluginOrigin(context.Background(), "plugin-a")
	if !HasPluginOrigin(ctxA, "plugin-a") || HasPluginOrigin(ctxA, "plugin-b") {
		t.Fatalf("unexpected origin check for ctxA")
	}
	if PluginDepth(ctxA) != 1 {
		t.Fatalf("expected depth 1, got %d", PluginDepth(ctxA))
	}

	got, err := Waterfall(ctxA, bus, beforeSend, "msg")
	if err != nil {
		t.Fatalf("unexpected waterfall error: %v", err)
	}
	if got != "msg+B" {
		t.Fatalf("expected plugin-a skipped and plugin-b applied (msg+B), got %q", got)
	}
	if pluginACalls.Load() != 0 || pluginBCalls.Load() != 1 {
		t.Fatalf("unexpected call counts: A=%d B=%d", pluginACalls.Load(), pluginBCalls.Load())
	}

	// Cross-plugin ping-pong recursion must terminate with ErrMaxReentrancyDepth at depth > 4.
	pingTopic := NewTopic[int]("ping")
	var steps atomic.Int32
	On(bus, root, pingTopic, func(ctx context.Context, n int) error {
		steps.Add(1)
		nextPlugin := "p-even"
		if n%2 == 1 {
			nextPlugin = "p-odd"
		}
		nextCtx := WithPluginOrigin(ctx, nextPlugin)
		return Emit(nextCtx, bus, pingTopic, n+1)
	})

	err = Emit(context.Background(), bus, pingTopic, 0)
	if !errors.Is(err, ErrMaxReentrancyDepth) {
		t.Fatalf("expected ErrMaxReentrancyDepth, got %v", err)
	}
	// Depth 0 -> 1 -> 2 -> 3 -> 4 -> 5 (aborted at 5 > MaxReentrancyDepth=4) => 5 steps.
	if steps.Load() != MaxReentrancyDepth+1 {
		t.Fatalf("expected %d steps before cutoff, got %d", MaxReentrancyDepth+1, steps.Load())
	}

	// ReentrancyGuard struct helper checks.
	guard := NewReentrancyGuard(2)
	c1, err := guard.Enter(context.Background(), "p1")
	if err != nil || !guard.ShouldSkip(c1, "p1") {
		t.Fatalf("unexpected guard.Enter #1: err=%v", err)
	}
	c2, err := guard.Enter(c1, "p2")
	if err != nil {
		t.Fatalf("unexpected guard.Enter #2: err=%v", err)
	}
	if !slices.Equal(PluginOrigins(c2), []string{"p1", "p2"}) {
		t.Fatalf("unexpected origins: %v", PluginOrigins(c2))
	}
	if _, err := guard.Enter(c2, "p3"); !errors.Is(err, ErrMaxReentrancyDepth) {
		t.Fatalf("expected ErrMaxReentrancyDepth on #3, got %v", err)
	}
}

func TestBusConcurrentPublishAndSubscribe(t *testing.T) {
	bus := NewBus()
	topic := NewTopic[int]("tick")
	var handled atomic.Int64

	var wg sync.WaitGroup
	const workers = 16
	wg.Add(workers * 2)
	for i := range workers {
		go func(id int) {
			defer wg.Done()
			dispose := On(bus, nil, topic, func(ctx context.Context, v int) error {
				handled.Add(1)
				return nil
			})
			defer dispose()
			_ = Parallel(WithPluginOrigin(context.Background(), "sender"), bus, topic, id)
		}(i)
		go func(id int) {
			defer wg.Done()
			_ = Emit(context.Background(), bus, topic, id)
		}(i)
	}
	wg.Wait()
}

func TestOnPluginAutoOriginAndReentrancy(t *testing.T) {
	bus := NewBus()
	root := scope.NewRoot("root")
	defer root.Close()

	topic := NewTopic[int]("auto.origin")
	var selfHits, peerHits atomic.Int32

	OnPlugin(bus, root, "plugin-a", topic, func(ctx context.Context, depth int) error {
		selfHits.Add(1)
		// Emit without manually wrapping WithPluginOrigin; OnPlugin must stamp it.
		return Emit(ctx, bus, topic, depth+1)
	})
	OnPlugin(bus, root, "plugin-b", topic, func(ctx context.Context, depth int) error {
		peerHits.Add(1)
		return Emit(ctx, bus, topic, depth+1)
	})

	if err := Emit(context.Background(), bus, topic, 0); err != nil {
		t.Fatalf("expected non-infinite self-skipping Emit, got %v", err)
	}
	// Initial Emit fires A and B (1 each). A's re-emit fires B only; B's re-emit fires A only;
	// at depth 2 both A and B are already in origins so emission stops cleanly.
	if selfHits.Load() != 2 || peerHits.Load() != 2 {
		t.Fatalf("expected A=2, B=2 with auto plugin origin tracking, got A=%d B=%d", selfHits.Load(), peerHits.Load())
	}

	// Deep mutual recursion across distinct origins still hits ErrMaxReentrancyDepth.
	deepTopic := NewTopic[int]("auto.deep")
	OnPlugin(bus, root, "p0", deepTopic, func(ctx context.Context, _ int) error {
		return Emit(WithPluginOrigin(ctx, "p1"), bus, deepTopic, 1)
	})
	OnPlugin(bus, root, "p2", deepTopic, func(ctx context.Context, _ int) error {
		return Emit(WithPluginOrigin(ctx, "p3"), bus, deepTopic, 2)
	})
	OnPlugin(bus, root, "p4", deepTopic, func(ctx context.Context, _ int) error {
		return Emit(WithPluginOrigin(ctx, "p5"), bus, deepTopic, 3)
	})
	if err := Emit(context.Background(), bus, deepTopic, 0); !errors.Is(err, ErrMaxReentrancyDepth) {
		t.Fatalf("expected ErrMaxReentrancyDepth, got %v", err)
	}
}
