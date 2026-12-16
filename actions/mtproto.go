package actions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/model"

	"app/models"
	"app/mtproto"
	"app/plugins"
	"app/services"
	"app/telegram"
)

// RequestPersonalDialogSync marks a Personal account so the running
// telegram:mtproto supervisor triggers an on-demand dialog sync on its next
// reconcile tick (≤ 5s).
func RequestPersonalDialogSync(ctx context.Context, acc *models.Account) error {
	if acc == nil || !acc.IsPersonal() {
		return errors.New("dialog sync is only available for personal accounts")
	}
	meta := acc.Meta()
	meta.SyncRequestedAt = date.Now(ctx).UTC().Format(time.RFC3339)
	acc.SetMeta(meta)

	return model.Save(ctx, acc)
}

// ProcessNextMTProtoTask executes at most one pending delivery task that
// requires personalAccountID's live MTProto connection: either a bounded
// reupload_media bridge (Personal read -> Bot write) or a Personal-executor
// direct write (only when write_enabled=true).
func ProcessNextMTProtoTask(
	ctx context.Context,
	personalAccountID int64,
	pacer *Pacer,
	bridge *mtproto.Bridge,
	fetcher mtproto.MediaFetcher,
	writer mtproto.PersonalWriter,
) (bool, time.Duration, error) {
	row, wait, err := NextPendingMTProtoTask(ctx, personalAccountID, pacer)
	if err != nil || row == nil {
		return false, wait, err
	}

	ct, err := PrepareAndClaimTask(ctx, *row)
	if err != nil || ct == nil {
		return false, 0, err
	}

	task := ct.Task
	executor := ct.Executor
	payload := ct.Payload

	switch task.ActionType {
	case models.TaskActionReuploadMedia:
		if !executor.IsBot() {
			return false, 0, FinishTask(ctx, &task, models.TaskFailed, "invalid_executor")
		}
		if bridge == nil {
			bridge = mtproto.NewBridge()
		}
		svc := services.From(ctx)
		sentID, err := bridge.ExecuteReuploadMedia(
			ctx,
			svc.Telegram,
			svc.MediaBridgeMaxMB,
			fetcher,
			executor.TokenValue(),
			task.DestChatID,
			ct.Target,
			payload.MessageID,
			payload.Text,
			payload.Silent,
		)
		if err == nil {
			pacer.RecordFor(executor.ID, executor.Kind, task.DestChatID, task.DestChatType, date.Now(ctx))
			if payload.RecordRelayLoop && sentID > 0 {
				RecordRelayFingerprint(ctx, executor.ID, task.DestChatID, sentID)
			}

			return true, 0, FinishTask(ctx, &task, models.TaskDone, "reuploaded")
		}

		if errors.Is(err, mtproto.ErrMediaBridgeDisabled) {
			return false, 0, FinishTask(ctx, &task, models.TaskCancelled, "media_bridge_disabled")
		}
		if errors.Is(err, mtproto.ErrProtectedContent) {
			return false, 0, FinishTask(ctx, &task, models.TaskFailed, "protected_content")
		}
		if errors.Is(err, mtproto.ErrMediaTooLarge) {
			return false, 0, FinishTask(ctx, &task, models.TaskFailed, "media_too_large")
		}
		if errors.Is(err, mtproto.ErrMediaMissing) {
			return false, 0, FinishTask(ctx, &task, models.TaskFailed, "media_missing")
		}
		if telegram.IsRateLimit(err) {
			pacer.RecordFor(executor.ID, executor.Kind, task.DestChatID, task.DestChatType, date.Now(ctx))
			return true, 0, DeferTask(ctx, &task, telegram.RetryAfter(err))
		}
		if d, ok := mtproto.FloodWaitDuration(err); ok {
			return true, 0, DeferTask(ctx, &task, d)
		}
		if telegram.IsExplicit(err) || mtproto.IsExplicitRPCError(err) {
			pacer.RecordFor(executor.ID, executor.Kind, task.DestChatID, task.DestChatType, date.Now(ctx))
			return true, 0, FinishTask(ctx, &task, models.TaskFailed, "reupload_rejected")
		}

		pacer.RecordFor(executor.ID, executor.Kind, task.DestChatID, task.DestChatType, date.Now(ctx))
		return true, 0, FinishTask(ctx, &task, models.TaskDeliveryUnknown, "delivery_unknown")

	default:
		if !executor.IsPersonal() || writer == nil {
			return false, 0, FinishTask(ctx, &task, models.TaskFailed, "mtproto_unavailable")
		}

		contacted, execErr := executePersonalWrite(ctx, &task, executor, ct.Target, payload, writer)
		if contacted {
			pacer.RecordFor(executor.ID, executor.Kind, task.DestChatID, task.DestChatType, date.Now(ctx))
		}

		return contacted, 0, execErr
	}
}

func executePersonalWrite(
	ctx context.Context,
	task *models.DeliveryTask,
	executor models.Account,
	sourceTarget *models.AccountTarget,
	payload models.TaskPayload,
	writer mtproto.PersonalWriter,
) (bool, error) {
	destTarget, err := mtproto.LookupTargetByChat(ctx, executor.ID, task.DestChatID)
	if err != nil {
		return false, err
	}
	if destTarget == nil {
		return false, FinishTask(ctx, task, models.TaskFailed, "dest_target_missing")
	}

	var sentID int64
	switch task.ActionType {
	case models.TaskActionSendText:
		sentID, err = writer.SendText(ctx, destTarget, payload.Text, payload.ReplyToID, payload.Silent)
	case models.TaskActionCopyMessage, models.TaskActionForwardMessage:
		fromTarget := sourceTarget
		if fromTarget == nil && payload.FromChatID != 0 {
			fromTarget, err = mtproto.LookupTargetByChat(ctx, executor.ID, payload.FromChatID)
			if err != nil {
				return false, err
			}
		}
		if fromTarget == nil {
			return false, FinishTask(ctx, task, models.TaskFailed, "source_target_missing")
		}
		if fromTarget.Permissions().HasProtectedContent {
			return false, FinishTask(ctx, task, models.TaskFailed, "protected_content")
		}
		sentID, err = writer.ForwardMessage(ctx, fromTarget, destTarget, payload.MessageID, task.ActionType == models.TaskActionCopyMessage, payload.Silent)
	case models.TaskActionDeleteMessage:
		err = writer.DeleteMessage(ctx, destTarget, payload.MessageID)
	default:
		return false, FinishTask(ctx, task, models.TaskFailed, "unsupported_personal_action")
	}

	if err == nil {
		if payload.RecordRelayLoop && sentID > 0 {
			RecordRelayFingerprint(ctx, executor.ID, task.DestChatID, sentID)
		}

		return true, FinishTask(ctx, task, models.TaskDone, "delivered")
	}
	if d, ok := mtproto.FloodWaitDuration(err); ok {
		return true, DeferTask(ctx, task, d)
	}
	if mtproto.IsExplicitRPCError(err) {
		return true, FinishTask(ctx, task, models.TaskFailed, "rejected")
	}

	return true, FinishTask(ctx, task, models.TaskDeliveryUnknown, "delivery_unknown")
}

// DefaultMTProtoLockPath resolves the single-instance lock file next to the
// SQLite database (or inside /tmp if DATABASE_URL isn't a local sqlite path).
func DefaultMTProtoLockPath(databaseURL string) string {
	trimmed := strings.TrimSpace(databaseURL)
	if strings.HasPrefix(trimmed, "sqlite:") {
		dbPath := strings.TrimPrefix(trimmed, "sqlite:")
		dbPath = strings.SplitN(dbPath, "?", 2)[0]
		if dbPath != "" && dbPath != ":memory:" {
			return filepath.Join(filepath.Dir(dbPath), "telegram-mtproto.lock")
		}
	}

	return filepath.Join(os.TempDir(), "telegram-mtproto.lock")
}

// NewMTProtoRunner wires the long-running gotd supervisor with the application's
// event ingestion pipeline, conservative Personal Pacer, and single-concurrency
// bounded media bridge.
func NewMTProtoRunner(ctx context.Context, logf func(string, ...any)) *mtproto.Runner {
	svc := services.From(ctx)
	pacer := NewPacer(DefaultPrivateCooldown)
	bridge := mtproto.NewBridge()

	return mtproto.NewRunner(svc.TelegramAPIID, svc.TelegramAPIHash, mtproto.RuntimeHooks{
		OnEvent: func(eCtx context.Context, account *models.Account, evt mtproto.IncomingEvent) error {
			return IngestPersonalEvent(eCtx, account, pluginEventFromMTProto(evt))
		},
		ProcessOneTask: func(tCtx context.Context, accountID int64, fetcher mtproto.MediaFetcher, writer mtproto.PersonalWriter) (bool, time.Duration, error) {
			return ProcessNextMTProtoTask(tCtx, accountID, pacer, bridge, fetcher, writer)
		},
		Log: logf,
	})
}

func pluginEventFromMTProto(evt mtproto.IncomingEvent) plugins.Event {
	kind := plugins.EventMessage
	switch evt.Kind {
	case mtproto.EventKindChannelPost:
		kind = plugins.EventChannelPost
	case mtproto.EventKindMemberJoined:
		kind = plugins.EventMemberJoined
	}

	return plugins.Event{
		Kind:                kind,
		AccountID:           evt.AccountID,
		ChatID:              evt.ChatID,
		ChatType:            evt.ChatType,
		MessageID:           evt.MessageID,
		SenderID:            evt.SenderID,
		SenderName:          evt.SenderName,
		Text:                evt.Text,
		Caption:             evt.Caption,
		MediaKind:           evt.MediaKind,
		HasProtectedContent: evt.HasProtectedContent,
		SourceChatID:        evt.SourceChatID,
		SourceUsername:      evt.SourceUsername,
		SourceMessageID:     evt.SourceMessageID,
		JoinedNames:         evt.JoinedNames,
	}
}
