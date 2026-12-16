package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/capabilities"
	"app/models"
	"app/plugins"
	"app/schemaform"
)

// SyncBindingSchedules reconciles plugin_schedules rows for a PluginBinding
// inside the caller's transaction. Only enabled target-scoped chat_guard
// bindings retain active schedule rows.
func SyncBindingSchedules(ctx context.Context, binding models.PluginBinding) error {
	if _, err := model.Query[models.PluginSchedule]().
		WhereEq("binding_id", binding.ID).
		Delete(ctx); err != nil {
		return err
	}

	if binding.PluginKey != plugins.ChatGuardKey || !binding.Enabled ||
		binding.Mode != models.BindingModeOverride || binding.TargetID == nil {
		return nil
	}

	cfg := plugins.DecodeChatGuardConfig(json.RawMessage(binding.ConfigJSON))
	now := date.Now(ctx)

	for idx, rule := range cfg.Schedules {
		loc, err := time.LoadLocation(rule.Timezone)
		if err != nil {
			return err
		}
		sched, err := schemaform.ParseCron(rule.Cron)
		if err != nil {
			return err
		}
		nextRun, ok := sched.NextAfter(now, loc)
		if !ok {
			return fmt.Errorf("schedule %q has no upcoming run time", rule.Name)
		}

		row := models.PluginSchedule{
			BindingID: binding.ID,
			RuleID:    plugins.ScheduleRuleID(idx),
			CronExpr:  rule.Cron,
			Timezone:  rule.Timezone,
			NextRunAt: nextRun,
			Enabled:   true,
		}
		if err := model.Create(ctx, &row); err != nil {
			return err
		}
	}

	return nil
}

// DispatchDueSchedules scans enabled plugin_schedules due at or before now,
// enqueues idempotent delivery_tasks, and advances each schedule's next_run_at.
func DispatchDueSchedules(ctx context.Context) (int, error) {
	now := date.Now(ctx)
	due, err := model.Query[models.PluginSchedule]().
		WhereEq("enabled", true).
		Where("next_run_at", "<=", now).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return 0, err
	}

	dispatched := 0
	for _, item := range due {
		binding, err := model.Find[models.PluginBinding](ctx, item.BindingID)
		if err != nil || !binding.Enabled || binding.Mode != models.BindingModeOverride || binding.TargetID == nil {
			continue
		}

		account, err := model.Find[models.Account](ctx, binding.AccountID)
		if err != nil || !account.Enabled {
			continue
		}
		target, err := model.Find[models.AccountTarget](ctx, *binding.TargetID)
		if err != nil || !target.Managed || !target.IsActiveMembership() {
			continue
		}

		plugin, ok := plugins.Lookup(binding.PluginKey)
		if !ok {
			continue
		}

		capCtx, err := capabilities.LoadContext(ctx, account, &target)
		if err != nil {
			return dispatched, err
		}

		evt := plugins.Event{
			Kind:           plugins.EventScheduledTick,
			AccountID:      account.ID,
			Target:         &target,
			ChatID:         target.TelegramChatID,
			ChatType:       target.ChatType,
			ScheduleRuleID: item.RuleID,
		}
		planned, err := plugin.Plan(ctx, evt, json.RawMessage(binding.ConfigJSON), capCtx)
		if err != nil {
			return dispatched, err
		}

		loc, err := time.LoadLocation(item.Timezone)
		if err != nil {
			loc = time.UTC
		}
		sched, err := schemaform.ParseCron(item.CronExpr)
		if err != nil {
			continue
		}
		nextRun, hasNext := sched.NextAfter(now, loc)

		bucket := item.NextRunAt.UTC().Format("200601021504")
		if err := db.Transaction(ctx, func(ctx context.Context) error {
			for _, action := range planned {
				dedupe := fmt.Sprintf("schedule:%d:%s", item.ID, bucket)
				if action.DedupeSuffix != "" {
					dedupe += ":" + action.DedupeSuffix
				}
				if err := enqueuePlannedAction(ctx, account.ID, &target.ID, plugin.Key(), dedupe, 0, action); err != nil {
					return err
				}
				dispatched++
			}

			item.LastRunAt = &now
			if hasNext {
				item.NextRunAt = nextRun
			} else {
				item.Enabled = false
			}

			return model.Save(ctx, &item)
		}); err != nil {
			return dispatched, err
		}
	}

	return dispatched, nil
}
