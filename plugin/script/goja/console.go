package gojascript

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/eslizn/society/core/seam/script"
)

const (
	maxConsoleLogs = 64
)

// consoleRing is a bounded 64-line thread-safe console ring buffer per plugin.
type consoleRing struct {
	mu       sync.Mutex
	pluginID string
	now      func() time.Time
	nextSeq  int64
	entries  []script.LogEntry
}

func newConsoleRing(pluginID string, now func() time.Time) *consoleRing {
	if now == nil {
		now = time.Now
	}
	return &consoleRing{
		pluginID: pluginID,
		now:      now,
		entries:  make([]script.LogEntry, 0, maxConsoleLogs),
	}
}

func (c *consoleRing) append(level, msg, eventID string, fields map[string]any) script.LogEntry {
	if level == "" {
		level = "info"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextSeq++
	entry := script.LogEntry{
		Seq:       c.nextSeq,
		PluginID:  c.pluginID,
		Level:     strings.ToLower(level),
		Message:   msg,
		EventID:   eventID,
		Timestamp: c.now(),
		Fields:    fields,
	}
	if len(c.entries) >= maxConsoleLogs {
		copy(c.entries, c.entries[1:])
		c.entries[len(c.entries)-1] = entry
		return entry
	}
	c.entries = append(c.entries, entry)
	return entry
}

func (c *consoleRing) query(level string, afterSeq int64, limit int) []script.LogEntry {
	if c == nil {
		return nil
	}
	wantLevel := strings.ToLower(strings.TrimSpace(level))
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) == 0 {
		return nil
	}
	out := make([]script.LogEntry, 0, len(c.entries))
	for _, e := range c.entries {
		if e.Seq <= afterSeq {
			continue
		}
		if wantLevel != "" && e.Level != wantLevel {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func attachConsole(vm *goja.Runtime, logFn func(level, msg string)) {
	console := vm.NewObject()
	mk := func(level string) func(goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			parts := make([]string, 0, len(call.Arguments))
			for _, a := range call.Arguments {
				if goja.IsUndefined(a) {
					parts = append(parts, "undefined")
					continue
				}
				if goja.IsNull(a) {
					parts = append(parts, "null")
					continue
				}
				parts = append(parts, fmt.Sprint(a.Export()))
			}
			if logFn != nil {
				logFn(level, strings.Join(parts, " "))
			}
			return goja.Undefined()
		}
	}
	_ = console.Set("log", mk("info"))
	_ = console.Set("info", mk("info"))
	_ = console.Set("debug", mk("debug"))
	_ = console.Set("warn", mk("warn"))
	_ = console.Set("error", mk("error"))
	_ = vm.Set("console", console)
}

// runWithInterrupt executes fn against vm guarded by a hard context timeout
// watchdog that calls vm.Interrupt on expiry or cancellation.
func runWithInterrupt[T any](ctx context.Context, timeout time.Duration, vm *goja.Runtime, fn func(context.Context) (T, error)) (T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = defaultEvalTimeout
	}
	evalCtx, cancel := context.WithTimeout(ctx, timeout)
	done := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case <-evalCtx.Done():
			vm.Interrupt(evalCtx.Err())
		case <-done:
		}
	}()
	defer func() {
		close(done)
		cancel()
		<-exited
		vm.ClearInterrupt()
	}()
	res, err := fn(evalCtx)
	if err != nil {
		return res, unwrapGojaError(err)
	}
	return res, nil
}

// unwrapValue exports a Goja value, resolving fulfilled or rejected Promises.
func unwrapValue(val goja.Value) (any, error) {
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return nil, nil
	}
	exported := val.Export()
	if p, ok := exported.(*goja.Promise); ok {
		switch p.State() {
		case goja.PromiseStateFulfilled:
			res := p.Result()
			if res == nil || goja.IsUndefined(res) || goja.IsNull(res) {
				return nil, nil
			}
			return res.Export(), nil
		case goja.PromiseStateRejected:
			res := p.Result()
			if res == nil || goja.IsUndefined(res) || goja.IsNull(res) {
				return nil, fmt.Errorf("JavaScript promise rejected")
			}
			return nil, fmt.Errorf("JavaScript promise rejected: %v", res.Export())
		default:
			return nil, fmt.Errorf("JavaScript promise remained pending")
		}
	}
	return exported, nil
}
