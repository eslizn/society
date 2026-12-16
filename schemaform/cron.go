package schemaform

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"app/i18n"
)

// CronSchedule represents a parsed standard 5-field crontab expression:
// minute (0-59), hour (0-23), day-of-month (1-31), month (1-12), day-of-week (0-6, 0=Sun).
type CronSchedule struct {
	minutes  [60]bool
	hours    [24]bool
	days     [32]bool
	months   [13]bool
	weekdays [7]bool
	domWild  bool
	dowWild  bool
}

// ParseCron parses a standard 5-field crontab expression.
func ParseCron(expr string) (CronSchedule, error) {
	return ParseCronForLocale(i18n.LocaleEN, expr)
}

// ParseCronForLocale parses a standard 5-field crontab expression with localized errors.
func ParseCronForLocale(locale i18n.Locale, expr string) (CronSchedule, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return CronSchedule{}, errors.New(i18n.TextL(locale, "cron expression must have 5 fields (minute hour day month weekday)"))
	}

	var sched CronSchedule
	if err := parseCronField(locale, fields[0], 0, 59, sched.minutes[:]); err != nil {
		return CronSchedule{}, errors.New(i18n.FormatL(locale, "cron minute: %v", err))
	}
	if err := parseCronField(locale, fields[1], 0, 23, sched.hours[:]); err != nil {
		return CronSchedule{}, errors.New(i18n.FormatL(locale, "cron hour: %v", err))
	}
	sched.domWild = fields[2] == "*"
	if err := parseCronField(locale, fields[2], 1, 31, sched.days[:]); err != nil {
		return CronSchedule{}, errors.New(i18n.FormatL(locale, "cron day-of-month: %v", err))
	}
	if err := parseCronField(locale, fields[3], 1, 12, sched.months[:]); err != nil {
		return CronSchedule{}, errors.New(i18n.FormatL(locale, "cron month: %v", err))
	}
	sched.dowWild = fields[4] == "*"
	if err := parseCronDOW(locale, fields[4], sched.weekdays[:]); err != nil {
		return CronSchedule{}, errors.New(i18n.FormatL(locale, "cron weekday: %v", err))
	}

	return sched, nil
}

// ValidateMinInterval verifies that expr is valid and consecutive fires are at
// least minGap apart (e.g. 15 minutes) to prevent accidental spam schedules.
func ValidateMinInterval(expr string, minGap time.Duration) error {
	return ValidateMinIntervalForLocale(i18n.LocaleEN, expr, minGap)
}

// ValidateMinIntervalForLocale verifies cron interval with localized errors.
func ValidateMinIntervalForLocale(locale i18n.Locale, expr string, minGap time.Duration) error {
	sched, err := ParseCronForLocale(locale, expr)
	if err != nil {
		return err
	}

	cursor := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	first, ok := sched.NextAfter(cursor, time.UTC)
	if !ok {
		return errors.New(i18n.TextL(locale, "cron expression never matches a valid date"))
	}

	horizon := first.Add(48 * time.Hour)
	prev := first
	for range 256 {
		next, ok := sched.NextAfter(prev, time.UTC)
		if !ok || next.After(horizon) {
			break
		}
		if next.Sub(prev) < minGap {
			return errors.New(i18n.FormatL(locale, "schedule must run at most once every %d minutes", int(minGap/time.Minute)))
		}
		prev = next
	}

	return nil
}

// NextAfter returns the earliest firing time strictly after from, evaluated in
// loc and returned in UTC.
func (s CronSchedule) NextAfter(from time.Time, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	t := from.In(loc).Truncate(time.Minute).Add(time.Minute)
	limit := t.Add(400 * 24 * time.Hour)

	for !t.After(limit) {
		if !s.months[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc)
			continue
		}
		if !s.matchesDay(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
			continue
		}
		if !s.hours[t.Hour()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, loc)
			continue
		}
		if !s.minutes[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}

		return t.UTC(), true
	}

	return time.Time{}, false
}

func (s CronSchedule) matchesDay(t time.Time) bool {
	domMatch := s.days[t.Day()]
	dowMatch := s.weekdays[int(t.Weekday())]
	if s.domWild && s.dowWild {
		return true
	}
	if s.domWild {
		return dowMatch
	}
	if s.dowWild {
		return domMatch
	}

	return domMatch || dowMatch
}

func parseCronDOW(locale i18n.Locale, raw string, dst []bool) error {
	var tmp [8]bool
	if err := parseCronField(locale, raw, 0, 7, tmp[:]); err != nil {
		return err
	}
	for i := range 7 {
		dst[i] = tmp[i]
	}
	if tmp[7] {
		dst[0] = true
	}

	return nil
}

func parseCronField(locale i18n.Locale, raw string, min, max int, dst []bool) error {
	for part := range strings.SplitSeq(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return errors.New(i18n.TextL(locale, "empty segment"))
		}

		step := 1
		rangePart := part
		if base, stepStr, hasStep := strings.Cut(part, "/"); hasStep {
			n, err := strconv.Atoi(stepStr)
			if err != nil || n <= 0 {
				return errors.New(i18n.FormatL(locale, "invalid step %q", stepStr))
			}
			step = n
			rangePart = base
		}

		start, end := min, max
		if rangePart != "*" {
			if left, right, isRange := strings.Cut(rangePart, "-"); isRange {
				a, err := strconv.Atoi(left)
				if err != nil {
					return errors.New(i18n.FormatL(locale, "invalid range start %q", left))
				}
				b, err := strconv.Atoi(right)
				if err != nil {
					return errors.New(i18n.FormatL(locale, "invalid range end %q", right))
				}
				if a < min || b > max || a > b {
					return errors.New(i18n.FormatL(locale, "range %d-%d out of bounds [%d,%d]", a, b, min, max))
				}
				start, end = a, b
			} else {
				v, err := strconv.Atoi(rangePart)
				if err != nil {
					return errors.New(i18n.FormatL(locale, "invalid value %q", rangePart))
				}
				if v < min || v > max {
					return errors.New(i18n.FormatL(locale, "value %d out of bounds [%d,%d]", v, min, max))
				}
				start = v
				if !strings.Contains(part, "/") {
					end = v
				}
			}
		}

		for i := start; i <= end; i += step {
			dst[i] = true
		}
	}

	return nil
}
