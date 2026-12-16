package actions

import (
	"context"
	"encoding/json"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/connectors"
	"app/models"
	"app/plugins"
)

const (
	maxAttempts = 5

	DefaultPrivateCooldown  = time.Second
	DefaultGroupCooldown    = 3 * time.Second
	DefaultPersonalCooldown = 2 * time.Second
	DefaultChatCooldown     = DefaultPrivateCooldown
	DefaultPersonalPerMin   = 15

	UndeliverableNotice = "Unable to deliver this file, and no public source link is available."
)

type chatKey struct {
	accountID int64
	chatID    int64
}

// Pacer enforces chat-type-aware cooldown windows (1s Bot private, 3s Bot
// group/channel, 2s Personal) and optional per-account minute budgets for
// Personal accounts without head-of-line blocking other ready chats.
type Pacer struct {
	privateCooldown  time.Duration
	groupCooldown    time.Duration
	personalCooldown time.Duration
	personalPerMin   int
	until            map[chatKey]time.Time
	personalWindow   map[int64][]time.Time
}

func NewPacer(privateCooldown time.Duration) *Pacer {
	groupCooldown := DefaultGroupCooldown
	if privateCooldown > groupCooldown {
		groupCooldown = privateCooldown
	}

	return &Pacer{
		privateCooldown:  privateCooldown,
		groupCooldown:    groupCooldown,
		personalCooldown: DefaultPersonalCooldown,
		personalPerMin:   DefaultPersonalPerMin,
		until:            map[chatKey]time.Time{},
		personalWindow:   map[int64][]time.Time{},
	}
}

func (p *Pacer) prune(now time.Time) {
	for key, readyAt := range p.until {
		if !readyAt.After(now) {
			delete(p.until, key)
		}
	}
	cutoff := now.Add(-time.Minute)
	for accID, stamps := range p.personalWindow {
		kept := stamps[:0]
		for _, ts := range stamps {
			if ts.After(cutoff) {
				kept = append(kept, ts)
			}
		}
		if len(kept) == 0 {
			delete(p.personalWindow, accID)
		} else {
			p.personalWindow[accID] = kept
		}
	}
}

// CooldownFor returns the proactive cooldown interval for one delivery target.
func (p *Pacer) CooldownFor(accountKind, chatType string) time.Duration {
	if p == nil {
		return 0
	}
	if accountKind == models.AccountKindPersonal {
		return p.personalCooldown
	}
	if chatType == models.ChatTypeGroup || chatType == models.ChatTypeSupergroup || chatType == models.ChatTypeChannel {
		return p.groupCooldown
	}

	return p.privateCooldown
}

func (p *Pacer) Record(accountID, chatID int64, now time.Time) {
	p.RecordFor(accountID, models.AccountKindBot, chatID, models.ChatTypePrivate, now)
}

func (p *Pacer) RecordFor(accountID int64, accountKind string, chatID int64, chatType string, now time.Time) {
	if p == nil {
		return
	}
	cd := p.CooldownFor(accountKind, chatType)
	if cd > 0 {
		p.until[chatKey{accountID: accountID, chatID: chatID}] = now.Add(cd)
	}
	if accountKind == models.AccountKindPersonal && p.personalPerMin > 0 {
		p.personalWindow[accountID] = append(p.personalWindow[accountID], now)
	}
}

func (p *Pacer) throttledPersonalAccounts() []int64 {
	if p == nil || p.personalPerMin <= 0 {
		return nil
	}
	var ids []int64
	for accID, stamps := range p.personalWindow {
		if len(stamps) >= p.personalPerMin {
			ids = append(ids, accID)
		}
	}

	return ids
}

func (p *Pacer) nextWait(now time.Time) time.Duration {
	if p == nil {
		return 0
	}
	var earliest time.Duration
	for _, readyAt := range p.until {
		if !readyAt.After(now) {
			continue
		}
		remaining := readyAt.Sub(now)
		if earliest == 0 || remaining < earliest {
			earliest = remaining
		}
	}
	for _, stamps := range p.personalWindow {
		if len(stamps) >= p.personalPerMin {
			remaining := stamps[0].Add(time.Minute).Sub(now)
			if remaining > 0 && (earliest == 0 || remaining < earliest) {
				earliest = remaining
			}
		}
	}

	return earliest
}

func terminalValues(status, code string) db.Values {
	return db.Values{
		"status":           status,
		"result_code":      code,
		"next_attempt_at":  nil,
		"lease_owner":      nil,
		"lease_expires_at": nil,
		"payload_json":     "{}",
	}
}

func persistContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

func finishTask(ctx context.Context, task *models.DeliveryTask, status, code string) error {
	pctx, cancel := persistContext(ctx)
	defer cancel()

	task.Status = status
	task.ResultCode = new(code)
	task.NextAttemptAt = nil
	task.LeaseOwner = nil
	task.LeaseExpiresAt = nil
	task.ClearPayload()

	return model.Save(pctx, task)
}

func finishTaskWithOutcome(
	ctx context.Context,
	task *models.DeliveryTask,
	publicationID int64,
	status, code string,
	res *connectors.ExecResult,
	errMsg string,
) error {
	actionType := task.ActionType
	err := finishTask(ctx, task, status, code)
	if publicationID > 0 {
		SyncPublicationOutcome(ctx, publicationID, actionType, status, res, code, errMsg)
	}

	return err
}

func deferTask(ctx context.Context, task *models.DeliveryTask, retryAfter time.Duration) error {
	if task.Attempts >= maxAttempts {
		pubID := task.Payload().PublicationID
		return finishTaskWithOutcome(ctx, task, pubID, models.TaskFailed, "rate_limited", nil, "rate_limited")
	}

	pctx, cancel := persistContext(ctx)
	defer cancel()

	next := date.Now(pctx).Add(retryAfter)
	task.Status = models.TaskPending
	task.NextAttemptAt = &next

	return model.Save(pctx, task)
}

func cancelPending(ctx context.Context, scope func(*model.Builder[models.DeliveryTask]) *model.Builder[models.DeliveryTask], code string) error {
	q := scope(model.Query[models.DeliveryTask]()).WhereEq("status", models.TaskPending)
	_, err := q.Update(ctx, terminalValues(models.TaskCancelled, code))

	return err
}

func CancelPendingForAccount(ctx context.Context, accountID int64) error {
	if err := cancelPending(ctx, func(q *model.Builder[models.DeliveryTask]) *model.Builder[models.DeliveryTask] {
		return q.WhereEq("account_id", accountID)
	}, "account_disabled"); err != nil {
		return err
	}

	return cancelPending(ctx, func(q *model.Builder[models.DeliveryTask]) *model.Builder[models.DeliveryTask] {
		return q.WhereEq("executor_account_id", accountID)
	}, "executor_disabled")
}

func CancelPendingExecutedByAccount(ctx context.Context, executorID int64, code string) error {
	return cancelPending(ctx, func(q *model.Builder[models.DeliveryTask]) *model.Builder[models.DeliveryTask] {
		return q.WhereEq("executor_account_id", executorID)
	}, code)
}

// CancelPendingForBot is kept as a concise alias for CancelPendingForAccount.
func CancelPendingForBot(ctx context.Context, accountID int64) error {
	return CancelPendingForAccount(ctx, accountID)
}

func CancelPendingForMember(ctx context.Context, accountID, telegramUserID int64) error {
	return cancelPending(ctx, func(q *model.Builder[models.DeliveryTask]) *model.Builder[models.DeliveryTask] {
		return q.WhereEq("account_id", accountID).WhereEq("telegram_user_id", telegramUserID)
	}, "member_revoked")
}

func CancelPendingForTarget(ctx context.Context, targetID int64, code string) error {
	return cancelPending(ctx, func(q *model.Builder[models.DeliveryTask]) *model.Builder[models.DeliveryTask] {
		return q.WhereEq("target_id", targetID)
	}, code)
}

func CancelPendingForPlugin(ctx context.Context, accountID int64, targetID *int64, pluginKey string) error {
	return cancelPending(ctx, func(q *model.Builder[models.DeliveryTask]) *model.Builder[models.DeliveryTask] {
		q = q.WhereEq("account_id", accountID).WhereEq("plugin_key", pluginKey)
		if targetID != nil {
			q = q.WhereEq("target_id", *targetID)
		}

		return q
	}, "plugin_disabled")
}

// ProcessNext claims the oldest due pending delivery task, if any.
func ProcessNext(ctx context.Context) (bool, error) {
	processed, _, err := ProcessNextWithPacer(ctx, nil)

	return processed, err
}

// ProcessNextWithPacer claims the oldest due pending native task whose
// executor target is not currently cooling down. Tasks requiring an active
// Personal MTProto session (reupload_media or Personal-executor writes) are
// handled exclusively by telegram:mtproto, and remote tasks by executor nodes.
func ProcessNextWithPacer(ctx context.Context, pacer *Pacer) (bool, time.Duration, error) {
	now := date.Now(ctx)
	q := model.Query[models.DeliveryTask]().
		WhereEq("status", models.TaskPending).
		WhereRaw("COALESCE(executor_kind, 'native') = ?", models.ExecutorKindNative).
		Where("action_type", "!=", models.TaskActionReuploadMedia).
		WhereRaw(
			"executor_account_id IN (SELECT id FROM accounts WHERE NOT (COALESCE(platform, 'telegram') = 'telegram' AND kind = ?) AND (risk_cooldown_until IS NULL OR risk_cooldown_until <= ?))",
			models.AccountKindPersonal,
			now,
		).
		WhereGroup(func(q *model.Builder[models.DeliveryTask]) *model.Builder[models.DeliveryTask] {
			return q.WhereNull("next_attempt_at").OrWhere("next_attempt_at", "<=", now)
		})

	if pacer != nil {
		pacer.prune(now)
		for key := range pacer.until {
			q = q.WhereRaw("NOT (executor_account_id = ? AND dest_chat_id = ?)", key.accountID, key.chatID)
		}
	}

	rows, err := q.OrderBy("id").Limit(1).Get(ctx)
	if err != nil {
		return false, 0, err
	}
	if len(rows) == 0 {
		return false, pacer.nextWait(now), nil
	}

	contacted, executorKind, err := processTask(ctx, rows[0])
	if contacted {
		pacer.RecordFor(rows[0].ExecutorAccountID, executorKind, rows[0].DestChatID, rows[0].DestChatType, date.Now(ctx))
	}
	if err != nil {
		return true, 0, err
	}

	return true, 0, nil
}

// NextPendingMTProtoTask returns the next due delivery task that requires
// personalAccountID's live MTProto connection: either a cross-account
// reupload_media bridge originating from personalAccountID, or a direct write
// task whose executor_account_id == personalAccountID.
func NextPendingMTProtoTask(ctx context.Context, personalAccountID int64, pacer *Pacer) (*models.DeliveryTask, time.Duration, error) {
	now := date.Now(ctx)
	q := model.Query[models.DeliveryTask]().
		WhereEq("status", models.TaskPending).
		WhereGroup(func(q *model.Builder[models.DeliveryTask]) *model.Builder[models.DeliveryTask] {
			return q.WhereNull("next_attempt_at").OrWhere("next_attempt_at", "<=", now)
		}).
		WhereGroup(func(q *model.Builder[models.DeliveryTask]) *model.Builder[models.DeliveryTask] {
			return q.WhereRaw("(account_id = ? AND action_type = ?)", personalAccountID, models.TaskActionReuploadMedia).
				OrWhere("executor_account_id", "=", personalAccountID)
		})

	if pacer != nil {
		pacer.prune(now)
		for key := range pacer.until {
			q = q.WhereRaw("NOT (executor_account_id = ? AND dest_chat_id = ?)", key.accountID, key.chatID)
		}
		if throttled := pacer.throttledPersonalAccounts(); len(throttled) > 0 {
			q = q.WhereNotIn("executor_account_id", throttled)
		}
	}

	rows, err := q.OrderBy("id").Limit(1).Get(ctx)
	if err != nil {
		return nil, 0, err
	}
	if len(rows) == 0 {
		return nil, pacer.nextWait(now), nil
	}

	return &rows[0], 0, nil
}

// ClaimedTask carries the validated accounts, target, and atomically claimed
// delivery task ready for transport execution.
type ClaimedTask struct {
	Task          models.DeliveryTask
	SourceAccount models.Account
	Executor      models.Account
	Target        *models.AccountTarget
	Payload       models.TaskPayload
}

// PrepareAndClaimTask rechecks account/target/plugin authorization and
// atomically transitions the task from pending -> sending. If nil is returned
// with nil error, the task was already claimed or cancelled cleanly.
func PrepareAndClaimTask(ctx context.Context, claimed models.DeliveryTask) (*ClaimedTask, error) {
	task, err := model.Find[models.DeliveryTask](ctx, claimed.ID)
	if err != nil {
		return nil, err
	}
	if task.Status != models.TaskPending {
		return nil, nil
	}

	payload := task.Payload()
	pubID := payload.PublicationID

	sourceAccount, err := model.Find[models.Account](ctx, task.AccountID)
	if err != nil {
		return nil, finishTaskWithOutcome(ctx, &task, pubID, models.TaskCancelled, "account_missing", nil, "account_missing")
	}
	if !sourceAccount.Enabled {
		return nil, finishTaskWithOutcome(ctx, &task, pubID, models.TaskCancelled, "account_disabled", nil, "account_disabled")
	}

	executor := sourceAccount
	if task.ExecutorAccountID != sourceAccount.ID {
		executor, err = model.Find[models.Account](ctx, task.ExecutorAccountID)
		if err != nil {
			return nil, finishTaskWithOutcome(ctx, &task, pubID, models.TaskCancelled, "executor_missing", nil, "executor_missing")
		}
		if !executor.Enabled {
			return nil, finishTaskWithOutcome(ctx, &task, pubID, models.TaskCancelled, "executor_disabled", nil, "executor_disabled")
		}
	}
	if !executor.WriteEnabled {
		return nil, finishTaskWithOutcome(ctx, &task, pubID, models.TaskCancelled, "write_disabled", nil, "write_disabled")
	}
	if executor.IsCoolingDown(date.Now(ctx)) {
		return nil, nil
	}

	var target *models.AccountTarget
	if task.TargetID != nil {
		found, err := model.Find[models.AccountTarget](ctx, *task.TargetID)
		if err != nil {
			return nil, finishTaskWithOutcome(ctx, &task, pubID, models.TaskCancelled, "target_missing", nil, "target_missing")
		}
		if !found.Managed || !found.IsActiveMembership() {
			return nil, finishTaskWithOutcome(ctx, &task, pubID, models.TaskCancelled, "target_unmanaged", nil, "target_unmanaged")
		}
		target = &found
	}

	plugin, ok := plugins.Lookup(task.PluginKey)
	if !ok {
		return nil, finishTaskWithOutcome(ctx, &task, pubID, models.TaskCancelled, "plugin_missing", nil, "plugin_missing")
	}

	var binding *models.PluginBinding
	if !(pubID > 0 && task.PluginKey == plugins.CrossPublisherKey) {
		var enabled bool
		binding, enabled, err = ResolveEffectiveBinding(ctx, sourceAccount.ID, target, plugin)
		if err != nil {
			return nil, err
		}
		if !enabled || binding == nil {
			return nil, finishTaskWithOutcome(ctx, &task, pubID, models.TaskCancelled, "plugin_disabled", nil, "plugin_disabled")
		}
	}

	// Re-check file_reply allowlist & media-kind config right before sending so
	// revocations or config edits take effect immediately for queued items.
	if task.PluginKey == plugins.FileReplyKey && binding != nil {
		cfg := plugins.DecodeFileReplyConfig(json.RawMessage(binding.ConfigJSON))
		if task.ActionType == models.TaskActionSendAttachment && payload.MediaKind != "" {
			allowed := false
			for _, kind := range cfg.Kinds {
				if kind == payload.MediaKind {
					allowed = true
					break
				}
			}
			if !allowed {
				return nil, finishTask(ctx, &task, models.TaskCancelled, "plugin_disabled")
			}
		}
		payload.Silent = cfg.Silent

		if task.DestChatType == models.ChatTypePrivate && task.TelegramUserID != 0 {
			member, err := memberExists(ctx, sourceAccount.ID, task.TelegramUserID)
			if err != nil {
				return nil, err
			}
			if !member {
				return nil, finishTask(ctx, &task, models.TaskCancelled, "member_revoked")
			}
		}
	}

	affected, err := model.Query[models.DeliveryTask]().
		WhereEq("id", task.ID).
		WhereEq("status", models.TaskPending).
		Update(ctx, db.Values{
			"status":   models.TaskSending,
			"attempts": task.Attempts + 1,
		})
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, nil
	}
	task.Attempts++
	task.Status = models.TaskSending

	return &ClaimedTask{
		Task:          task,
		SourceAccount: sourceAccount,
		Executor:      executor,
		Target:        target,
		Payload:       payload,
	}, nil
}

// FinishTask marks a claimed task terminal and clears its minimized payload.
func FinishTask(ctx context.Context, task *models.DeliveryTask, status, code string) error {
	return finishTask(ctx, task, status, code)
}

// DeferTask reschedules a rate-limited task or fails it once maxAttempts is hit.
func DeferTask(ctx context.Context, task *models.DeliveryTask, retryAfter time.Duration) error {
	return deferTask(ctx, task, retryAfter)
}

// RecordRelayFingerprint stores a 24-hour anti-loop fingerprint for a sent relay message.
func RecordRelayFingerprint(ctx context.Context, accountID, chatID, messageID int64) {
	recordRelayFingerprint(ctx, accountID, chatID, messageID)
}

// ProcessTask delivers one native delivery_tasks row atomically via its platform driver.
func ProcessTask(ctx context.Context, claimed models.DeliveryTask) error {
	_, _, err := processTask(ctx, claimed)

	return err
}

func processTask(ctx context.Context, claimed models.DeliveryTask) (bool, string, error) {
	ct, err := PrepareAndClaimTask(ctx, claimed)
	if err != nil || ct == nil {
		return false, "", err
	}
	task := ct.Task
	executor := ct.Executor
	payload := ct.Payload
	pubID := payload.PublicationID

	driver, ok := connectors.Lookup(executor.EffectivePlatform())
	if !ok {
		return false, executor.EffectiveAccountType(), finishTaskWithOutcome(ctx, &task, pubID, models.TaskFailed, "driver_missing", nil, "driver_missing")
	}

	res, execErr := driver.Execute(ctx, connectors.ExecRequest{
		Task:          &task,
		SourceAccount: ct.SourceAccount,
		Executor:      executor,
		Target:        ct.Target,
		Payload:       payload,
		MaxAttempts:   maxAttempts,
	})

	if execErr == nil {
		if res.RecordRelayLoop && res.SentMessageID > 0 {
			recordRelayFingerprint(ctx, executor.ID, task.DestChatID, res.SentMessageID)
		}
		code := res.ResultCode
		if code == "" {
			code = "delivered"
		}
		if res.AsyncWorkflow {
			return res.Contacted, executor.EffectiveAccountType(), finishTask(ctx, &task, models.TaskDone, code)
		}

		return res.Contacted, executor.EffectiveAccountType(), finishTaskWithOutcome(ctx, &task, pubID, models.TaskDone, code, &res, "")
	}

	if retryAfter, ok := connectors.IsRateLimit(execErr); ok {
		return res.Contacted, executor.EffectiveAccountType(), deferTask(ctx, &task, retryAfter)
	}

	if delay, ok := connectors.IsRetryLater(execErr); ok {
		pctx, cancel := persistContext(ctx)
		defer cancel()

		next := date.Now(pctx).Add(delay)
		task.Status = models.TaskPending
		task.NextAttemptAt = &next

		return res.Contacted, executor.EffectiveAccountType(), model.Save(pctx, &task)
	}

	if code, ok := connectors.IsAuthExpired(execErr); ok {
		markAccountAuthExpired(ctx, executor.ID, execErr.Error())

		return res.Contacted, executor.EffectiveAccountType(), finishTaskWithOutcome(ctx, &task, pubID, models.TaskFailed, code, &res, execErr.Error())
	}

	if rc, ok := connectors.IsRiskChallenge(execErr); ok {
		cooldown := rc.Cooldown
		if cooldown <= 0 {
			cooldown = 15 * time.Minute
		}
		markAccountRiskCooldown(ctx, executor.ID, cooldown, execErr.Error())
		code := rc.Code
		if code == "" {
			code = "risk_challenge"
		}

		return res.Contacted, executor.EffectiveAccountType(), finishTaskWithOutcome(ctx, &task, pubID, models.TaskFailed, code, &res, execErr.Error())
	}

	if code, ok := connectors.IsPermanent(execErr); ok {
		return res.Contacted, executor.EffectiveAccountType(), finishTaskWithOutcome(ctx, &task, pubID, models.TaskFailed, code, &res, execErr.Error())
	}

	if code, ok := connectors.IsInconclusive(execErr); ok {
		return res.Contacted, executor.EffectiveAccountType(), finishTaskWithOutcome(ctx, &task, pubID, models.TaskDeliveryUnknown, code, &res, execErr.Error())
	}

	return res.Contacted, executor.EffectiveAccountType(), finishTaskWithOutcome(ctx, &task, pubID, models.TaskDeliveryUnknown, "delivery_unknown", &res, execErr.Error())
}

func markAccountAuthExpired(ctx context.Context, accountID int64, msg string) {
	pctx, cancel := persistContext(ctx)
	defer cancel()

	_, _ = model.Query[models.Account]().
		WhereEq("id", accountID).
		Update(pctx, db.Values{
			"status":       models.AccountStatusAuthRequired,
			"status_error": msg,
		})
}

func markAccountRiskCooldown(ctx context.Context, accountID int64, cooldown time.Duration, msg string) {
	pctx, cancel := persistContext(ctx)
	defer cancel()

	until := date.Now(pctx).Add(cooldown)
	_, _ = model.Query[models.Account]().
		WhereEq("id", accountID).
		Update(pctx, db.Values{
			"status":              models.AccountStatusCooldown,
			"status_error":        msg,
			"risk_cooldown_until": until,
		})
}

func recordRelayFingerprint(ctx context.Context, accountID, chatID, messageID int64) {
	pctx, cancel := persistContext(ctx)
	defer cancel()

	row := models.RelayFingerprint{
		AccountID: accountID,
		ChatID:    chatID,
		MessageID: messageID,
		ExpiresAt: date.Now(pctx).Add(24 * time.Hour),
	}
	_ = model.Create(pctx, &row)
}

// SweepStuckSending marks native tasks left in sending state by a previous
// worker as delivery_unknown; their sends were never confirmed.
func SweepStuckSending(ctx context.Context) error {
	_, err := model.Query[models.DeliveryTask]().
		WhereEq("status", models.TaskSending).
		WhereRaw("COALESCE(executor_kind, 'native') = ?", models.ExecutorKindNative).
		Update(ctx, terminalValues(models.TaskDeliveryUnknown, "interrupted"))

	return err
}

// Prune expires unfinished work after 24 hours, deletes terminal tasks after
// 48 hours, and purges expired relay loop fingerprints and OAuth/remote leases.
func Prune(ctx context.Context) error {
	now := date.Now(ctx)

	if _, err := model.Query[models.DeliveryTask]().
		WhereEq("status", models.TaskPending).
		Where("created_at", "<", now.Add(-24*time.Hour)).
		Update(ctx, terminalValues(models.TaskCancelled, "expired")); err != nil {
		return err
	}

	if _, err := model.Query[models.DeliveryTask]().
		WhereEq("status", models.TaskSending).
		WhereRaw("COALESCE(executor_kind, 'native') = ?", models.ExecutorKindNative).
		Where("created_at", "<", now.Add(-24*time.Hour)).
		Update(ctx, terminalValues(models.TaskDeliveryUnknown, "interrupted")); err != nil {
		return err
	}

	if _, err := model.Query[models.DeliveryTask]().
		WhereIn("status", []any{
			models.TaskDone,
			models.TaskCancelled,
			models.TaskFailed,
			models.TaskDeliveryUnknown,
		}).
		Where("created_at", "<", now.Add(-48*time.Hour)).
		Delete(ctx); err != nil {
		return err
	}

	if _, err := model.Query[models.RelayFingerprint]().
		Where("expires_at", "<=", now).
		Delete(ctx); err != nil {
		return err
	}

	if _, _, err := SweepExecutorNodesAndLeases(ctx); err != nil {
		return err
	}

	return PruneOAuthStates(ctx)
}
