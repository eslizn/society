// Package scheduler provides the Scope-bound cron and delayed-trigger scheduling
// port along with a zero-dependency pure-Go 5-field cron parser and in-memory
// CoreScheduler with injectable deterministic clock support.
package scheduler

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/scope"
)

// Scheduler manages recurring cron jobs and one-shot delayed timers bound to
// Cordis-style Scopes so closing a plugin or account Scope automatically cancels
// all scheduled callbacks.
type Scheduler interface {
	AddCron(sc *scope.Scope, spec string, fn func(context.Context)) (scope.DisposeFunc, error)
	After(sc *scope.Scope, d time.Duration, fn func(context.Context)) scope.DisposeFunc
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
}

// CronSchedule computes the next trigger time after a given timestamp.
type CronSchedule interface {
	Next(after time.Time) time.Time
}

type intervalSchedule struct {
	every time.Duration
}

func (s intervalSchedule) Next(after time.Time) time.Time {
	return after.Add(s.every)
}

type fieldSchedule struct {
	minutes uint64 // bits 0..59
	hours   uint32 // bits 0..23
	dom     uint32 // bits 1..31
	months  uint16 // bits 1..12
	dow     uint8  // bits 0..6 (0=Sunday)
	domStar bool
	dowStar bool
}

// ParseCron parses a standard 5-field crontab expression
// ("minute hour day-of-month month day-of-week") or descriptors
// ("@hourly", "@daily", "@weekly", "@monthly", "@every <duration>").
// '?' is explicitly unsupported per Society / Argos conventions.
func ParseCron(spec string) (CronSchedule, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "cron spec must not be empty")
	}
	if strings.Contains(spec, "?") {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "cron spec does not support '?' wildcard")
	}

	if strings.HasPrefix(spec, "@") {
		switch {
		case spec == "@hourly":
			spec = "0 * * * *"
		case spec == "@daily" || spec == "@midnight":
			spec = "0 0 * * *"
		case spec == "@weekly":
			spec = "0 0 * * 0"
		case spec == "@monthly":
			spec = "0 0 1 * *"
		case strings.HasPrefix(spec, "@every "):
			rawDur := strings.TrimSpace(strings.TrimPrefix(spec, "@every "))
			d, err := time.ParseDuration(rawDur)
			if err != nil || d <= 0 {
				return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid @every duration %q", rawDur))
			}
			return intervalSchedule{every: d}, nil
		default:
			return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported cron descriptor %q", spec))
		}
	}

	fields := strings.Fields(spec)
	if len(fields) != 5 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("cron spec %q must have 5 fields (minute hour dom month dow)", spec))
	}

	minMask, err := parseCronField(fields[0], 0, 59)
	if err != nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("cron minute field %q: %v", fields[0], err))
	}
	hourMask, err := parseCronField(fields[1], 0, 23)
	if err != nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("cron hour field %q: %v", fields[1], err))
	}
	domMask, err := parseCronField(fields[2], 1, 31)
	if err != nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("cron day-of-month field %q: %v", fields[2], err))
	}
	monthMask, err := parseCronField(fields[3], 1, 12)
	if err != nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("cron month field %q: %v", fields[3], err))
	}
	dowMask, err := parseCronField(fields[4], 0, 7)
	if err != nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("cron day-of-week field %q: %v", fields[4], err))
	}
	// Normalize Sunday=7 to bit 0.
	if dowMask&(1<<7) != 0 {
		dowMask |= 1 << 0
		dowMask &^= 1 << 7
	}

	return fieldSchedule{
		minutes: minMask,
		hours:   uint32(hourMask),
		dom:     uint32(domMask),
		months:  uint16(monthMask),
		dow:     uint8(dowMask),
		domStar: fields[2] == "*",
		dowStar: fields[4] == "*",
	}, nil
}

func parseCronField(expr string, minVal, maxVal int) (uint64, error) {
	var mask uint64
	for part := range strings.SplitSeq(expr, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return 0, fmt.Errorf("empty list segment")
		}
		step := 1
		rangeExpr := part
		if base, stepStr, hasStep := strings.Cut(part, "/"); hasStep {
			s, err := strconv.Atoi(stepStr)
			if err != nil || s <= 0 {
				return 0, fmt.Errorf("invalid step %q", stepStr)
			}
			step = s
			rangeExpr = base
		}
		var lo, hi int
		switch {
		case rangeExpr == "*":
			lo, hi = minVal, maxVal
		case strings.Contains(rangeExpr, "-"):
			a, b, _ := strings.Cut(rangeExpr, "-")
			var err error
			lo, err = strconv.Atoi(a)
			if err != nil {
				return 0, fmt.Errorf("invalid range start %q", a)
			}
			hi, err = strconv.Atoi(b)
			if err != nil {
				return 0, fmt.Errorf("invalid range end %q", b)
			}
		default:
			v, err := strconv.Atoi(rangeExpr)
			if err != nil {
				return 0, fmt.Errorf("invalid value %q", rangeExpr)
			}
			lo, hi = v, v
			if strings.Contains(part, "/") {
				hi = maxVal
			}
		}
		if lo < minVal || hi > maxVal || lo > hi {
			return 0, fmt.Errorf("value out of range [%d,%d]: %q", minVal, maxVal, part)
		}
		for v := lo; v <= hi; v += step {
			mask |= 1 << uint(v)
		}
	}
	if mask == 0 {
		return 0, fmt.Errorf("matched no values")
	}
	return mask, nil
}

// Next returns the next time strictly after after matching the 5-field schedule.
func (s fieldSchedule) Next(after time.Time) time.Time {
	// Advance to the start of the next minute.
	t := after.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)

	for t.Before(limit) {
		if s.months&(1<<uint(t.Month())) == 0 {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !s.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
			continue
		}
		if s.hours&(1<<uint(t.Hour())) == 0 {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, t.Location())
			continue
		}
		if s.minutes&(1<<uint(t.Minute())) == 0 {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}

func (s fieldSchedule) dayMatches(t time.Time) bool {
	domMatch := s.dom&(1<<uint(t.Day())) != 0
	dowMatch := s.dow&(1<<uint(t.Weekday())) != 0
	if s.domStar && s.dowStar {
		return true
	}
	if s.domStar {
		return dowMatch
	}
	if s.dowStar {
		return domMatch
	}
	// Standard Vixie cron semantics: when both DOM and DOW are restricted, either matches.
	return domMatch || dowMatch
}

// Option customizes CoreScheduler.
type Option func(*CoreScheduler)

// WithClock overrides the clock used by CoreScheduler (ideal for deterministic tests).
func WithClock(now func() time.Time) Option {
	return func(s *CoreScheduler) {
		if now != nil {
			s.now = now
		}
	}
}

// WithTickInterval sets the polling tick granularity for CoreScheduler.Start.
func WithTickInterval(d time.Duration) Option {
	return func(s *CoreScheduler) {
		if d > 0 {
			s.tickInterval = d
		}
	}
}

type cronEntry struct {
	id      uint64
	sched   CronSchedule
	nextRun time.Time
	fn      func(context.Context)
	oneShot bool
}

// CoreScheduler is the default zero-dependency in-memory Scheduler implementation.
type CoreScheduler struct {
	now          func() time.Time
	tickInterval time.Duration

	mu      sync.Mutex
	nextID  uint64
	entries []*cronEntry
	running bool
	stopped bool
	cancel  context.CancelFunc
	loopWG  sync.WaitGroup
	jobWG   sync.WaitGroup
}

// NewCoreScheduler constructs a CoreScheduler with optional deterministic clock settings.
func NewCoreScheduler(opts ...Option) *CoreScheduler {
	s := &CoreScheduler{
		now:          time.Now,
		tickInterval: 250 * time.Millisecond,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// AddCron registers a recurring cron callback bound to sc.
func (s *CoreScheduler) AddCron(sc *scope.Scope, spec string, fn func(context.Context)) (scope.DisposeFunc, error) {
	if fn == nil {
		return func() {}, domain.WrapError(domain.ErrInvalidArgument, "cron callback must not be nil")
	}
	sched, err := ParseCron(spec)
	if err != nil {
		return func() {}, err
	}
	if sc != nil && sc.Closed() {
		return func() {}, nil
	}

	now := s.now()
	next := sched.Next(now)
	if next.IsZero() {
		return func() {}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("cron spec %q has no upcoming run time", spec))
	}

	s.mu.Lock()
	s.nextID++
	id := s.nextID
	s.entries = append(s.entries, &cronEntry{
		id:      id,
		sched:   sched,
		nextRun: next,
		fn:      fn,
	})
	s.mu.Unlock()

	dispose := s.makeDispose(id)
	if sc != nil {
		return sc.Effect(dispose), nil
	}
	return dispose, nil
}

// After schedules a one-shot delayed callback bound to sc.
func (s *CoreScheduler) After(sc *scope.Scope, d time.Duration, fn func(context.Context)) scope.DisposeFunc {
	if fn == nil || (sc != nil && sc.Closed()) {
		return func() {}
	}
	if d < 0 {
		d = 0
	}
	runAt := s.now().Add(d)

	s.mu.Lock()
	s.nextID++
	id := s.nextID
	s.entries = append(s.entries, &cronEntry{
		id:      id,
		nextRun: runAt,
		fn:      fn,
		oneShot: true,
	})
	s.mu.Unlock()

	dispose := s.makeDispose(id)
	if sc != nil {
		return sc.Effect(dispose)
	}
	return dispose
}

func (s *CoreScheduler) makeDispose(id uint64) scope.DisposeFunc {
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			for i, e := range s.entries {
				if e.id == id {
					s.entries = slices.Delete(s.entries, i, i+1)
					return
				}
			}
		})
	}
}

// Start launches the background ticker loop. Calling Start on an already
// running scheduler is a safe no-op.
func (s *CoreScheduler) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.running = true
	s.stopped = false
	interval := s.tickInterval
	s.loopWG.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.loopWG.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				s.Tick(runCtx, s.now())
			}
		}
	}()
	return nil
}

// Tick evaluates all scheduled entries against now, launching any due callbacks
// asynchronously. Callers in unit tests can invoke Tick directly without Start
// for 100% deterministic execution.
func (s *CoreScheduler) Tick(ctx context.Context, now time.Time) int {
	if ctx == nil {
		ctx = context.Background()
	}
	var due []func(context.Context)

	s.mu.Lock()
	kept := s.entries[:0]
	for _, e := range s.entries {
		if !e.nextRun.After(now) {
			due = append(due, e.fn)
			if e.oneShot {
				continue
			}
			next := e.sched.Next(now)
			if next.IsZero() {
				continue
			}
			e.nextRun = next
		}
		kept = append(kept, e)
	}
	clear(s.entries[len(kept):])
	s.entries = kept
	s.mu.Unlock()

	for _, fn := range due {
		s.jobWG.Add(1)
		go func(cb func(context.Context)) {
			defer s.jobWG.Done()
			cb(ctx)
		}(fn)
	}
	return len(due)
}

// WaitJobs blocks until all currently running triggered callbacks finish.
func (s *CoreScheduler) WaitJobs() {
	s.jobWG.Wait()
}

// Stop cancels the background ticker loop and waits for in-flight jobs to drain
// (bounded by ctx).
func (s *CoreScheduler) Stop(ctx context.Context) error {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.running = false
	s.stopped = true
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		s.loopWG.Wait()
		s.jobWG.Wait()
		close(done)
	}()

	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
