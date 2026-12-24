package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
)

// ScheduleDispatcherID is the canonical plugin identifier for ScheduleDispatcherPlugin.
const ScheduleDispatcherID = "builtin.schedule_dispatcher"

const (
	defaultDispatchCronSpec  = "@every 10s"
	defaultDispatchBatchSize = 20
)

var scheduleDispatcherSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "cron_spec": { "type": "string", "default": "@every 10s", "description": "Cron expression or @every duration used to poll due scheduled publications." },
    "batch_size": { "type": "integer", "minimum": 1, "default": 20, "description": "Maximum number of due schedule records processed per tick." }
  }
}`)

type scheduleDispatcherConfig struct {
	CronSpec  string `json:"cron_spec"`
	BatchSize int    `json:"batch_size"`
}

// ScheduleDispatcherPlugin polls storage.ScheduleStore via core/seam/scheduler
// to pick up due scheduled publications and dispatch them through
// Engine.PublishContent, updating each record's status to "published" or "failed".
type ScheduleDispatcherPlugin struct{}

// NewScheduleDispatcherPlugin constructs a ScheduleDispatcherPlugin.
func NewScheduleDispatcherPlugin() *ScheduleDispatcherPlugin { return &ScheduleDispatcherPlugin{} }

func (p *ScheduleDispatcherPlugin) ID() string   { return ScheduleDispatcherID }
func (p *ScheduleDispatcherPlugin) Name() string { return "Scheduled Publication Dispatcher" }
func (p *ScheduleDispatcherPlugin) Description() string {
	return "Periodically polls due scheduled publications from ScheduleStore and dispatches them via Engine.PublishContent."
}
func (p *ScheduleDispatcherPlugin) Version() string               { return "1.0.0" }
func (p *ScheduleDispatcherPlugin) ConfigSchema() json.RawMessage { return scheduleDispatcherSchema }

func (p *ScheduleDispatcherPlugin) Mount(sc *scope.Scope, eng *engine.Engine, cfg map[string]any) error {
	if sc == nil || eng == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "schedule_dispatcher requires non-nil scope and engine")
	}
	if eng.Scheduler() == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "schedule_dispatcher requires a non-nil engine scheduler")
	}

	var parsed scheduleDispatcherConfig
	if err := decodeConfig(cfg, &parsed); err != nil {
		return err
	}

	spec := strings.TrimSpace(parsed.CronSpec)
	if spec == "" {
		spec = defaultDispatchCronSpec
	}
	batchSize := parsed.BatchSize
	if batchSize == 0 {
		batchSize = defaultDispatchBatchSize
	}
	if batchSize < 0 {
		return domain.WrapError(domain.ErrInvalidArgument, "schedule_dispatcher batch_size must be >= 1")
	}

	var running atomic.Bool
	_, err := eng.Scheduler().AddCron(sc, spec, func(ctx context.Context) {
		if !running.CompareAndSwap(false, true) {
			return
		}
		defer running.Store(false)
		_, _ = DispatchDueSchedules(ctx, eng, batchSize)
	})
	return err
}

// DispatchDueSchedules fetches up to limit due publish schedules from eng.Store()
// and dispatches each through eng.PublishContent, updating schedule statuses to
// "published" or "failed". It returns the number of processed schedule records.
func DispatchDueSchedules(ctx context.Context, eng *engine.Engine, limit int) (int, error) {
	if eng == nil || eng.Store() == nil {
		return 0, domain.WrapError(domain.ErrInvalidArgument, "engine and store must not be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = defaultDispatchBatchSize
	}

	now := eng.Now()
	due, err := eng.Store().ListDueSchedules(ctx, now, limit)
	if err != nil {
		return 0, err
	}

	callCtx := event.WithPluginOrigin(ctx, ScheduleDispatcherID)
	processed := 0
	for _, rec := range due {
		if rec.Kind != "" && rec.Kind != "publish" {
			continue
		}
		if rec.Status != "" && rec.Status != "pending" && rec.Status != "scheduled" {
			continue
		}
		processed++

		rec.Status = "running"
		rec.UpdatedAt = eng.Now()
		if err := eng.Store().SaveSchedule(callCtx, rec); err != nil {
			return processed, err
		}

		failRec := func(reason string) {
			rec.Status = "failed"
			rec.LastError = reason
			rec.UpdatedAt = eng.Now()
			_ = eng.Store().SaveSchedule(callCtx, rec)
		}

		if strings.TrimSpace(rec.AccountID) == "" {
			failRec("schedule record missing account_id")
			continue
		}

		var pubReq provider.PublishContentRequest
		if strings.TrimSpace(rec.PayloadJSON) != "" {
			if err := json.Unmarshal([]byte(rec.PayloadJSON), &pubReq); err != nil {
				failRec(fmt.Sprintf("invalid publish payload_json: %v", err))
				continue
			}
		}
		if pubReq.Kind == domain.ContentKindUnspecified {
			pubReq.Kind = domain.ContentKindPost
		}
		if pubReq.IdempotencyKey == "" {
			pubReq.IdempotencyKey = "schedule:" + rec.ScheduleID
		}

		pub, err := eng.PublishContent(callCtx, rec.AccountID, pubReq)
		if err != nil {
			failRec(err.Error())
			continue
		}

		rec.Status = "published"
		rec.LastError = ""
		rec.UpdatedAt = eng.Now()
		_ = rec.Extras.Set("builtin.publication_id", pub.PublicationID)
		_ = eng.Store().SaveSchedule(callCtx, rec)
	}
	return processed, nil
}
