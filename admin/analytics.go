package admin

import (
	"cmp"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/eslizn/telegram/panel"
	"go.laravel.com/date"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/actions"
	"app/capabilities"
	"app/connectors"
	"app/i18n"
	"app/models"
	"app/services"
)

type analyticsSummaryView struct {
	TotalFollowers  int64 `json:"total_followers"`
	FollowersDelta  int64 `json:"followers_delta"`
	TotalViews      int64 `json:"total_views"`
	TotalLikes      int64 `json:"total_likes"`
	TotalComments   int64 `json:"total_comments"`
	TotalShares     int64 `json:"total_shares"`
	InboundEvents7d int   `json:"inbound_events_7d"`
	SyncedAccounts  int   `json:"synced_accounts"`
	EligibleCount   int   `json:"eligible_count"`
}

type analyticsTrendPointView struct {
	Date      string `json:"date"`
	Platform  string `json:"platform"`
	Followers int64  `json:"followers"`
	Views     int64  `json:"views"`
	Likes     int64  `json:"likes"`
	Comments  int64  `json:"comments"`
	Shares    int64  `json:"shares"`
}

type analyticsAccountRowView struct {
	ID              int64  `json:"id"`
	Platform        string `json:"platform"`
	PlatformLabel   string `json:"platform_label"`
	Label           string `json:"label"`
	AccountType     string `json:"account_type"`
	APITier         string `json:"api_tier,omitempty"`
	Status          string `json:"status"`
	Enabled         bool   `json:"enabled"`
	CanSync         bool   `json:"can_sync"`
	MetricsSyncedAt string `json:"metrics_synced_at,omitempty"`
	Followers       int64  `json:"followers"`
	FollowersDelta  int64  `json:"followers_delta"`
	Following       int64  `json:"following"`
	PostsCount      int64  `json:"posts_count"`
	Views           int64  `json:"views"`
	Likes           int64  `json:"likes"`
	Comments        int64  `json:"comments"`
	Shares          int64  `json:"shares"`
}

type analyticsPostRowView struct {
	AccountID        int64  `json:"account_id"`
	AccountLabel     string `json:"account_label"`
	Platform         string `json:"platform"`
	PlatformLabel    string `json:"platform_label"`
	ExternalObjectID string `json:"external_object_id"`
	ObjectTitle      string `json:"object_title"`
	SnapshotDate     string `json:"snapshot_date"`
	Views            int64  `json:"views"`
	Likes            int64  `json:"likes"`
	Comments         int64  `json:"comments"`
	Shares           int64  `json:"shares"`
	Permalink        string `json:"permalink,omitempty"`
}

type inboundEventView struct {
	ID            int64  `json:"id"`
	AccountID     int64  `json:"account_id"`
	AccountLabel  string `json:"account_label"`
	Platform      string `json:"platform"`
	PlatformLabel string `json:"platform_label"`
	EventKind     string `json:"event_kind"`
	SenderName    string `json:"sender_name"`
	BodyExcerpt   string `json:"body_excerpt"`
	OccurredAt    string `json:"occurred_at"`
}

func accountHasAnalytics(r *web.Request) bool {
	user := models.CurrentUser(r)
	if user == nil {
		return false
	}
	id, ok := requestedAccountID(r)
	if !ok {
		return false
	}
	acc, err := lookupOwnedAccount(r, user.ID, id)
	if err != nil || acc == nil {
		return false
	}
	capCtx, err := capabilities.LoadContext(r, *acc, nil)
	if err != nil {
		return false
	}

	return capCtx.HasAny(capabilities.AnalyticsAccount, capabilities.AnalyticsPost)
}

func analyticsProps(r *web.Request) (string, inertia.Props, error) {
	user := models.CurrentUser(r)
	if user == nil {
		return "", nil, errors.New("unauthenticated")
	}

	accounts, err := model.Query[models.Account]().
		WhereEq("owner_user_id", user.ID).
		OrderBy("id").
		Get(r)
	if err != nil {
		return "", nil, err
	}

	props, err := buildAnalyticsProps(r, accounts, nil)
	if err != nil {
		return "", nil, err
	}

	return "Panel/Analytics", props, nil
}

func accountAnalyticsPage(p *panel.Panel, r *web.Request) *web.Response {
	acc, denied := currentAccount(r)
	if denied != nil {
		return denied
	}
	capCtx, err := capabilities.LoadContext(r, *acc, nil)
	if err != nil {
		return web.Fail(err)
	}
	accView := accountContextOf(*acc, webhookBaseOf(r), capCtx)

	props, err := buildAnalyticsProps(r, []models.Account{*acc}, &accView)
	if err != nil {
		return web.Fail(err)
	}

	return p.Render(r, "Panel/Analytics", "Analytics", props)
}

func buildAnalyticsProps(r *web.Request, accounts []models.Account, scoped *accountContextView) (inertia.Props, error) {
	locale := i18n.From(r)
	now := date.Now(r)
	cutoff30 := now.UTC().AddDate(0, 0, -30).Format("2006-01-02")
	cutoff7 := now.AddDate(0, 0, -7)

	maxMB := services.DefaultMediaBridgeMaxMB
	if svc := services.From(r); svc != nil {
		maxMB = svc.MediaBridgeMaxMB
	}

	accountMap := make(map[int64]models.Account, len(accounts))
	accountIDs := make([]int64, 0, len(accounts))
	for _, acc := range accounts {
		accountMap[acc.ID] = acc
		accountIDs = append(accountIDs, acc.ID)
	}

	var snapshots []models.MetricSnapshot
	var events []models.InboundEvent
	if len(accountIDs) > 0 {
		var err error
		snapshots, err = model.Query[models.MetricSnapshot]().
			WhereIn("account_id", accountIDs).
			Where("snapshot_date", ">=", cutoff30).
			OrderBy("snapshot_date").
			Get(r)
		if err != nil {
			return nil, err
		}

		events, err = model.Query[models.InboundEvent]().
			WhereIn("account_id", accountIDs).
			OrderByDesc("occurred_at").
			Limit(25).
			Get(r)
		if err != nil {
			return nil, err
		}
	}

	// Group account snapshots by account_id (sorted ascending by date) and latest post snapshots.
	accSnaps := map[int64][]models.MetricSnapshot{}
	latestPosts := map[string]models.MetricSnapshot{}
	type trendKey struct {
		date     string
		platform string
	}
	trendAgg := map[trendKey]*analyticsTrendPointView{}

	for _, s := range snapshots {
		if s.Scope == models.MetricScopePost {
			key := s.Platform + ":" + s.ExternalObjectID
			if prev, ok := latestPosts[key]; !ok || s.SnapshotDate >= prev.SnapshotDate {
				latestPosts[key] = s
			}
			continue
		}

		accSnaps[s.AccountID] = append(accSnaps[s.AccountID], s)
		tk := trendKey{date: s.SnapshotDate, platform: s.Platform}
		pt, ok := trendAgg[tk]
		if !ok {
			pt = &analyticsTrendPointView{Date: s.SnapshotDate, Platform: s.Platform}
			trendAgg[tk] = pt
		}
		pt.Followers += s.Followers
		pt.Views += s.Views
		pt.Likes += s.Likes
		pt.Comments += s.Comments
		pt.Shares += s.Shares
	}

	summary := analyticsSummaryView{}
	accountRows := make([]analyticsAccountRowView, 0, len(accounts))
	for _, acc := range accounts {
		platform := acc.EffectivePlatform()
		capCtx := capabilities.ResolveForLocale(locale, acc, nil, accounts, nil, maxMB)
		canSync := capCtx.HasAny(capabilities.AnalyticsAccount, capabilities.AnalyticsPost)
		if canSync {
			summary.EligibleCount++
		}

		snaps := accSnaps[acc.ID]
		row := analyticsAccountRowView{
			ID:              acc.ID,
			Platform:        platform,
			PlatformLabel:   i18n.TextL(locale, connectors.PlatformLabel(platform)),
			Label:           acc.Label(),
			AccountType:     acc.EffectiveAccountType(),
			Status:          acc.Status,
			Enabled:         acc.Enabled,
			CanSync:         canSync,
			MetricsSyncedAt: acc.Meta().MetricsSyncedAt,
		}
		if acc.IsX() {
			row.APITier = acc.EffectiveAPITier()
		}
		if len(snaps) > 0 {
			latest := snaps[len(snaps)-1]
			first := snaps[0]
			row.Followers = latest.Followers
			row.FollowersDelta = latest.Followers - first.Followers
			row.Following = latest.Following
			row.PostsCount = latest.PostsCount
			row.Views = latest.Views
			row.Likes = latest.Likes
			row.Comments = latest.Comments
			row.Shares = latest.Shares

			summary.SyncedAccounts++
			summary.TotalFollowers += row.Followers
			summary.FollowersDelta += row.FollowersDelta
			summary.TotalViews += row.Views
			summary.TotalLikes += row.Likes
			summary.TotalComments += row.Comments
			summary.TotalShares += row.Shares
		}
		accountRows = append(accountRows, row)
	}

	trend := make([]analyticsTrendPointView, 0, len(trendAgg))
	for _, pt := range trendAgg {
		trend = append(trend, *pt)
	}
	slices.SortFunc(trend, func(a, b analyticsTrendPointView) int {
		if c := cmp.Compare(a.Date, b.Date); c != 0 {
			return c
		}

		return cmp.Compare(a.Platform, b.Platform)
	})

	topPosts := make([]analyticsPostRowView, 0, len(latestPosts))
	for _, s := range latestPosts {
		acc := accountMap[s.AccountID]
		permalink, _ := s.Extra()["permalink"].(string)
		topPosts = append(topPosts, analyticsPostRowView{
			AccountID:        s.AccountID,
			AccountLabel:     acc.Label(),
			Platform:         s.Platform,
			PlatformLabel:    i18n.TextL(locale, connectors.PlatformLabel(s.Platform)),
			ExternalObjectID: s.ExternalObjectID,
			ObjectTitle:      s.ObjectTitle,
			SnapshotDate:     s.SnapshotDate,
			Views:            s.Views,
			Likes:            s.Likes,
			Comments:         s.Comments,
			Shares:           s.Shares,
			Permalink:        permalink,
		})
	}
	slices.SortFunc(topPosts, func(a, b analyticsPostRowView) int {
		scoreA := a.Likes*3 + a.Comments*5 + a.Shares*4 + a.Views
		scoreB := b.Likes*3 + b.Comments*5 + b.Shares*4 + b.Views
		if scoreA != scoreB {
			return cmp.Compare(scoreB, scoreA)
		}

		return cmp.Compare(b.SnapshotDate, a.SnapshotDate)
	})
	if len(topPosts) > 20 {
		topPosts = topPosts[:20]
	}

	eventViews := make([]inboundEventView, 0, len(events))
	for _, e := range events {
		if !e.OccurredAt.Before(cutoff7) {
			summary.InboundEvents7d++
		}
		acc := accountMap[e.AccountID]
		sender := e.SenderName
		if sender == "" {
			sender = e.SenderExternalID
		}
		eventViews = append(eventViews, inboundEventView{
			ID:            e.ID,
			AccountID:     e.AccountID,
			AccountLabel:  acc.Label(),
			Platform:      e.Platform,
			PlatformLabel: i18n.TextL(locale, connectors.PlatformLabel(e.Platform)),
			EventKind:     e.EventKind,
			SenderName:    sender,
			BodyExcerpt:   e.BodyExcerpt,
			OccurredAt:    e.OccurredAt.UTC().Format("2006-01-02 15:04"),
		})
	}

	return inertia.Props{
		"account":        scoped,
		"summary":        summary,
		"trend":          trend,
		"accounts":       accountRows,
		"top_posts":      topPosts,
		"inbound_events": eventViews,
	}, nil
}

func syncAllAnalytics(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	accounts, err := model.Query[models.Account]().
		WhereEq("owner_user_id", user.ID).
		WhereEq("enabled", true).
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	synced := 0
	var lastErr error
	for i := range accounts {
		acc := accounts[i]
		driver, ok := connectors.Lookup(acc.EffectivePlatform())
		if !ok {
			continue
		}
		if _, ok := driver.(connectors.MetricsDriver); !ok {
			continue
		}
		capCtx, err := capabilities.LoadContext(r, acc, nil)
		if err != nil || !capCtx.HasAny(capabilities.AnalyticsAccount, capabilities.AnalyticsPost) {
			continue
		}
		if n, syncErr := actions.SyncAccountMetrics(r, &acc); syncErr != nil {
			lastErr = syncErr
		} else if n > 0 {
			synced++
		}
	}

	if synced == 0 && lastErr != nil {
		return backError(r, "/analytics", i18n.Text(r, "Metrics sync failed"), lastErr.Error())
	}

	return backWith(r, "/analytics", i18n.Format(r, "Synced metrics for %d account(s)", synced))
}

func syncAccountAnalytics(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	fallback := accountPageURL("account_analytics", acc.ID)
	n, err := actions.SyncAccountMetrics(r, acc)
	if err != nil {
		return backError(r, fallback, i18n.Text(r, "Metrics sync failed"), err.Error())
	}

	return backWith(r, fallback, i18n.Format(r, "Synced %d metric snapshot(s)", n))
}

func formatTimeOptional(t *time.Time) string {
	if t == nil {
		return ""
	}

	return t.UTC().Format("2006-01-02 15:04 UTC")
}
