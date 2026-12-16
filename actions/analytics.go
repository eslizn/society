package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/connectors"
	"app/models"
	"app/plugins"
)

// RecordInboundEvent stores a normalized, deduplicated audit record for an
// inbound DM, comment, mention, or follower event.
func RecordInboundEvent(ctx context.Context, account models.Account, evt plugins.Event) {
	excerpt := strings.TrimSpace(evt.ContentText())
	if excerpt == "" && len(evt.JoinedNames) > 0 {
		excerpt = "Subscribed: " + strings.Join(evt.JoinedNames, ", ")
	}
	if runes := []rune(excerpt); len(runes) > 300 {
		excerpt = string(runes[:299]) + "…"
	}

	platform := evt.Platform
	if platform == "" {
		platform = account.EffectivePlatform()
	}

	row := models.InboundEvent{
		AccountID:        account.ID,
		Platform:         platform,
		EventKind:        string(evt.Kind),
		ExternalEventID:  strings.TrimSpace(evt.ExternalMessageID),
		TargetExternalID: strings.TrimSpace(evt.ExternalChatID),
		SenderExternalID: strings.TrimSpace(evt.ExternalSenderID),
		SenderName:       strings.TrimSpace(evt.SenderName),
		BodyExcerpt:      excerpt,
		PayloadJSON:      "{}",
		OccurredAt:       date.Now(ctx),
	}
	if err := model.Create(ctx, &row); err != nil && !db.IsUniqueViolation(err) {
		return
	}
}

// SyncAccountMetrics calls the account's MetricsDriver and upserts daily
// MetricSnapshot records for account-level and post-level metrics.
func SyncAccountMetrics(ctx context.Context, account *models.Account) (int, error) {
	if account == nil {
		return 0, errors.New("account is required")
	}
	driver, ok := connectors.Lookup(account.EffectivePlatform())
	if !ok {
		return 0, fmt.Errorf("platform driver %s is not registered", account.EffectivePlatform())
	}
	metricsDriver, ok := driver.(connectors.MetricsDriver)
	if !ok {
		return 0, fmt.Errorf("platform %s does not support analytics sync", account.EffectivePlatform())
	}

	points, err := metricsDriver.FetchMetrics(ctx, *account)
	if err != nil {
		if _, authErr := connectors.IsAuthExpired(err); authErr {
			markAccountAuthExpired(ctx, account.ID, err.Error())
		}

		return 0, err
	}

	return SaveMetricPoints(ctx, account, points, true)
}

// SaveMetricPoints upserts daily MetricSnapshot records for account (from a
// MetricsDriver pull or a Remote Executor push) while honoring analytics_collector
// scope filters when configured.
func SaveMetricPoints(ctx context.Context, account *models.Account, points []connectors.MetricPoint, updateTimestamp bool) (int, error) {
	if account == nil {
		return 0, errors.New("account is required")
	}
	now := date.Now(ctx)
	snapshotDate := now.UTC().Format("2006-01-02")

	// Respect analytics_collector config if present (allow filtering account vs post points).
	collectAccount := true
	collectPost := true
	if plugin, ok := plugins.Lookup(plugins.AnalyticsCollectorKey); ok {
		if binding, _, err := ResolveEffectiveBinding(ctx, account.ID, nil, plugin); err == nil && binding != nil {
			cfg := plugins.DecodeAnalyticsCollectorConfig(json.RawMessage(binding.ConfigJSON))
			collectAccount = cfg.CollectAccountMetrics
			collectPost = cfg.CollectPostMetrics
		}
	}

	saved := 0
	for _, pt := range points {
		scope := strings.TrimSpace(pt.Scope)
		if scope != models.MetricScopePost {
			scope = models.MetricScopeAccount
		}
		if scope == models.MetricScopeAccount && !collectAccount {
			continue
		}
		if scope == models.MetricScopePost && !collectPost {
			continue
		}

		objID := strings.TrimSpace(pt.ExternalObjectID)
		if objID == "" {
			objID = account.EffectiveExternalID()
		}

		existing, err := model.Query[models.MetricSnapshot]().
			WhereEq("account_id", account.ID).
			WhereEq("scope", scope).
			WhereEq("external_object_id", objID).
			WhereEq("snapshot_date", snapshotDate).
			Get(ctx)
		if err != nil {
			return saved, err
		}

		if len(existing) > 0 {
			snap := existing[0]
			snap.ObjectTitle = pt.ObjectTitle
			snap.CapturedAt = now
			snap.Followers = pt.Followers
			snap.Following = pt.Following
			snap.PostsCount = pt.PostsCount
			snap.Views = pt.Views
			snap.Likes = pt.Likes
			snap.Comments = pt.Comments
			snap.Shares = pt.Shares
			snap.SetExtra(pt.Extra)
			if err := model.Save(ctx, &snap); err != nil {
				return saved, err
			}
		} else {
			snap := models.MetricSnapshot{
				AccountID:        account.ID,
				Platform:         account.EffectivePlatform(),
				Scope:            scope,
				ExternalObjectID: objID,
				ObjectTitle:      pt.ObjectTitle,
				SnapshotDate:     snapshotDate,
				CapturedAt:       now,
				Followers:        pt.Followers,
				Following:        pt.Following,
				PostsCount:       pt.PostsCount,
				Views:            pt.Views,
				Likes:            pt.Likes,
				Comments:         pt.Comments,
				Shares:           pt.Shares,
			}
			snap.SetExtra(pt.Extra)
			if err := model.Create(ctx, &snap); err != nil {
				return saved, err
			}
		}
		saved++
	}

	if updateTimestamp {
		meta := account.Meta()
		meta.MetricsSyncedAt = now.UTC().Format(time.RFC3339)
		account.SetMeta(meta)
		_ = model.Save(ctx, account)
	}

	return saved, nil
}

// SyncDueAnalytics runs scheduled metric collection for all enabled accounts
// that have the analytics_collector plugin enabled and whose interval has elapsed.
func SyncDueAnalytics(ctx context.Context) (syncedAccounts int, failedAccounts int, err error) {
	bindings, err := model.Query[models.PluginBinding]().
		WhereEq("plugin_key", plugins.AnalyticsCollectorKey).
		WhereEq("target_key", 0).
		WhereEq("enabled", true).
		Get(ctx)
	if err != nil {
		return 0, 0, err
	}

	now := date.Now(ctx)
	for _, b := range bindings {
		acc, err := model.Find[models.Account](ctx, b.AccountID)
		if err != nil || !acc.Enabled {
			continue
		}
		cfg := plugins.DecodeAnalyticsCollectorConfig(json.RawMessage(b.ConfigJSON))
		if lastRaw := strings.TrimSpace(acc.Meta().MetricsSyncedAt); lastRaw != "" {
			if last, parseErr := time.Parse(time.RFC3339, lastRaw); parseErr == nil {
				if now.Sub(last) < time.Duration(cfg.IntervalHours)*time.Hour {
					continue
				}
			}
		}

		if _, syncErr := SyncAccountMetrics(ctx, &acc); syncErr != nil {
			failedAccounts++
			continue
		}
		syncedAccounts++

		cutoffDate := now.UTC().AddDate(0, 0, -cfg.RetentionDays).Format("2006-01-02")
		_, _ = model.Query[models.MetricSnapshot]().
			WhereEq("account_id", acc.ID).
			Where("snapshot_date", "<", cutoffDate).
			Delete(ctx)
		_, _ = model.Query[models.InboundEvent]().
			WhereEq("account_id", acc.ID).
			Where("occurred_at", "<", now.AddDate(0, 0, -cfg.RetentionDays)).
			Delete(ctx)
	}

	return syncedAccounts, failedAccounts, nil
}

// PollPlatformEvents polls mentions/comments/DMs for enabled accounts whose
// platform driver implements connectors.PollingDriver (such as X Basic/Pro).
func PollPlatformEvents(ctx context.Context) (ingested int, err error) {
	accounts, err := model.Query[models.Account]().
		WhereEq("enabled", true).
		Get(ctx)
	if err != nil {
		return 0, err
	}

	now := date.Now(ctx)
	for i := range accounts {
		acc := accounts[i]
		driver, ok := connectors.Lookup(acc.EffectivePlatform())
		if !ok {
			continue
		}
		poller, ok := driver.(connectors.PollingDriver)
		if !ok {
			continue
		}

		meta := acc.Meta()
		if lastRaw := strings.TrimSpace(meta.LastPolledAt); lastRaw != "" {
			if last, parseErr := time.Parse(time.RFC3339, lastRaw); parseErr == nil {
				if now.Sub(last) < poller.PollInterval() {
					continue
				}
			}
		}

		events, nextCursor, pollErr := poller.PollEvents(ctx, acc, meta.PollCursor)
		if pollErr != nil {
			if _, authErr := connectors.IsAuthExpired(pollErr); authErr {
				markAccountAuthExpired(ctx, acc.ID, pollErr.Error())
			}
			continue
		}

		meta.LastPolledAt = now.UTC().Format(time.RFC3339)
		if nextCursor != "" {
			meta.PollCursor = nextCursor
		}
		acc.SetMeta(meta)
		_ = model.Save(ctx, &acc)

		if len(events) > 0 {
			dedupePrefix := fmt.Sprintf("poll:%s:%d", acc.EffectivePlatform(), acc.ID)
			if _, ingestErr := IngestPlatformEvents(ctx, &acc, dedupePrefix, events); ingestErr == nil {
				ingested += len(events)
			}
		}
	}

	return ingested, nil
}
