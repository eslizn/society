package event

import (
	"context"
	"errors"
	"slices"
)

// MaxReentrancyDepth is the maximum nested plugin dispatch depth permitted
// before ReentrancyGuard aborts the chain to prevent cross-plugin infinite loops.
const MaxReentrancyDepth = 4

// ErrMaxReentrancyDepth is returned when nested plugin event/hook dispatch
// exceeds MaxReentrancyDepth.
var ErrMaxReentrancyDepth = errors.New("society: max plugin reentrancy depth exceeded")

type reentrancyCtxKey struct{}

// reentrancyState is an immutable chain snapshot stored in context.Context.
// Immutability guarantees race-free concurrent fan-out across goroutines.
type reentrancyState struct {
	origins []string
	depth   int
}

// WithPluginOrigin returns a derived context recording that pluginID originated
// the current event or write operation, incrementing PluginDepth by 1.
// If pluginID is empty, ctx is returned unchanged (or context.Background() if nil).
func WithPluginOrigin(ctx context.Context, pluginID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if pluginID == "" {
		return ctx
	}
	prev := stateFromContext(ctx)
	nextOrigins := make([]string, len(prev.origins)+1)
	copy(nextOrigins, prev.origins)
	nextOrigins[len(prev.origins)] = pluginID
	return context.WithValue(ctx, reentrancyCtxKey{}, reentrancyState{
		origins: nextOrigins,
		depth:   prev.depth + 1,
	})
}

// HasPluginOrigin reports whether pluginID appears anywhere in ctx's plugin
// origin chain.
func HasPluginOrigin(ctx context.Context, pluginID string) bool {
	if ctx == nil || pluginID == "" {
		return false
	}
	st := stateFromContext(ctx)
	return slices.Contains(st.origins, pluginID)
}

// PluginDepth returns the current nested plugin origin depth recorded in ctx.
func PluginDepth(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	return stateFromContext(ctx).depth
}

// PluginOrigins returns a defensive copy of the ordered plugin origin chain in ctx.
func PluginOrigins(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	st := stateFromContext(ctx)
	if len(st.origins) == 0 {
		return nil
	}
	return slices.Clone(st.origins)
}

// CheckReentrancy returns ErrMaxReentrancyDepth if PluginDepth(ctx) exceeds
// MaxReentrancyDepth.
func CheckReentrancy(ctx context.Context) error {
	if PluginDepth(ctx) > MaxReentrancyDepth {
		return ErrMaxReentrancyDepth
	}
	return nil
}

func stateFromContext(ctx context.Context) reentrancyState {
	if ctx == nil {
		return reentrancyState{}
	}
	if st, ok := ctx.Value(reentrancyCtxKey{}).(reentrancyState); ok {
		return st
	}
	return reentrancyState{}
}

// ReentrancyGuard enforces plugin loop prevention and configurable depth bounds
// for event handlers and Waterfall hooks.
type ReentrancyGuard struct {
	MaxDepth int
}

// NewReentrancyGuard creates a ReentrancyGuard with the given maxDepth
// (defaulting to MaxReentrancyDepth when maxDepth <= 0).
func NewReentrancyGuard(maxDepth int) *ReentrancyGuard {
	if maxDepth <= 0 {
		maxDepth = MaxReentrancyDepth
	}
	return &ReentrancyGuard{MaxDepth: maxDepth}
}

func (g *ReentrancyGuard) limit() int {
	if g == nil || g.MaxDepth <= 0 {
		return MaxReentrancyDepth
	}
	return g.MaxDepth
}

// Check verifies that ctx has not exceeded the guard's depth limit.
func (g *ReentrancyGuard) Check(ctx context.Context) error {
	if PluginDepth(ctx) > g.limit() {
		return ErrMaxReentrancyDepth
	}
	return nil
}

// ShouldSkip reports whether pluginID should skip handling an event/hook
// because pluginID is already present in ctx's origin chain.
func (g *ReentrancyGuard) ShouldSkip(ctx context.Context, pluginID string) bool {
	return HasPluginOrigin(ctx, pluginID)
}

// Enter records pluginID in ctx and checks whether the resulting depth exceeds
// the guard's MaxDepth.
func (g *ReentrancyGuard) Enter(ctx context.Context, pluginID string) (context.Context, error) {
	next := WithPluginOrigin(ctx, pluginID)
	if PluginDepth(next) > g.limit() {
		return next, ErrMaxReentrancyDepth
	}
	return next, nil
}
