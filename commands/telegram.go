package commands

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/model"

	"app/actions"
	"app/models"
	"app/mtproto"
)

// TelegramWork delivers inbox updates until the process is stopped. A
// single sequential worker keeps send order and rate bounded.
type TelegramWork struct{}

func (*TelegramWork) Name() string        { return "telegram:work" }
func (*TelegramWork) Description() string { return "Deliver pending Telegram tasks" }

func (*TelegramWork) Run(ctx context.Context, c *console.Console) error {
	if err := actions.SweepStuckSending(ctx); err != nil {
		return err
	}

	c.Line("Processing Telegram tasks...")

	pacer := actions.NewPacer(actions.DefaultPrivateCooldown)

	for {
		processed, wait, err := actions.ProcessNextWithPacer(ctx, pacer)
		if err != nil {
			c.Line(fmt.Sprintf("telegram worker: %v", err))
		}

		delay := 500 * time.Millisecond
		if processed {
			delay = 100 * time.Millisecond
		} else if wait > 0 && wait < delay {
			delay = wait
		}

		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
	}
}

// TelegramPrune expires stale delivery tasks and relay fingerprints.
type TelegramPrune struct{}

func (*TelegramPrune) Name() string        { return "telegram:prune" }
func (*TelegramPrune) Description() string { return "Prune expired Telegram tasks and fingerprints" }

func (*TelegramPrune) Run(ctx context.Context, c *console.Console) error {
	if err := actions.Prune(ctx); err != nil {
		return err
	}

	c.Line("Pruned expired Telegram tasks.")

	return nil
}

// TelegramSchedulesDispatch enqueues due recurring plugin announcements.
type TelegramSchedulesDispatch struct{}

func (*TelegramSchedulesDispatch) Name() string { return "telegram:schedules:dispatch" }
func (*TelegramSchedulesDispatch) Description() string {
	return "Enqueue due scheduled plugin posts"
}

func (*TelegramSchedulesDispatch) Run(ctx context.Context, c *console.Console) error {
	count, err := actions.DispatchDueSchedules(ctx)
	if err != nil {
		return err
	}
	pubCount, err := actions.DispatchDuePublications(ctx)
	if err != nil {
		return err
	}
	if count > 0 || pubCount > 0 {
		c.Line(fmt.Sprintf("Dispatched %d scheduled posts and %d scheduled publications.", count, pubCount))
	}

	return nil
}

// TelegramWebhooksSync refreshes webhooks for enabled bots whose allowed_updates
// subscription is behind the current version.
type TelegramWebhooksSync struct{}

func (*TelegramWebhooksSync) Name() string { return "telegram:webhooks:sync" }
func (*TelegramWebhooksSync) Description() string {
	return "Re-register outdated Bot webhooks with current allowed_updates"
}

func (*TelegramWebhooksSync) Run(ctx context.Context, c *console.Console) error {
	base := strings.TrimRight(config.From(ctx).App.URL, "/")
	synced, failed, err := actions.SyncAllOutdatedWebhooks(ctx, base)
	if err != nil {
		return err
	}

	c.Line(fmt.Sprintf("Synced %d webhook(s), %d failed.", synced, failed))

	return nil
}

// AccountsTokensRefresh proactively rotates expiring OAuth2 tokens (X, Instagram).
type AccountsTokensRefresh struct{}

func (*AccountsTokensRefresh) Name() string { return "accounts:tokens:refresh" }
func (*AccountsTokensRefresh) Description() string {
	return "Refresh expiring OAuth2 access tokens across connected social accounts"
}

func (*AccountsTokensRefresh) Run(ctx context.Context, c *console.Console) error {
	refreshed, failed, err := actions.RefreshExpiringTokens(ctx)
	if err != nil {
		return err
	}
	if refreshed > 0 || failed > 0 {
		c.Line(fmt.Sprintf("Refreshed %d OAuth token(s), %d failed.", refreshed, failed))
	}

	return nil
}

// AnalyticsSync collects due account and post metric snapshots for accounts with
// the analytics_collector plugin enabled.
type AnalyticsSync struct{}

func (*AnalyticsSync) Name() string { return "analytics:sync" }
func (*AnalyticsSync) Description() string {
	return "Sync scheduled follower and engagement metric snapshots"
}

func (*AnalyticsSync) Run(ctx context.Context, c *console.Console) error {
	synced, failed, err := actions.SyncDueAnalytics(ctx)
	if err != nil {
		return err
	}
	if synced > 0 || failed > 0 {
		c.Line(fmt.Sprintf("Synced analytics for %d account(s), %d failed.", synced, failed))
	}

	return nil
}

// PlatformsPoll pulls mentions and comments for polling-based platforms (e.g. X Basic/Pro).
type PlatformsPoll struct{}

func (*PlatformsPoll) Name() string { return "platforms:poll" }
func (*PlatformsPoll) Description() string {
	return "Poll inbound mentions and comments for polling-based platforms"
}

func (*PlatformsPoll) Run(ctx context.Context, c *console.Console) error {
	count, err := actions.PollPlatformEvents(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		c.Line(fmt.Sprintf("Polled and ingested %d inbound platform event(s).", count))
	}

	return nil
}

// ExecutorsReclaim marks stale RPA executor nodes offline and reclaims expired remote task leases.
type ExecutorsReclaim struct{}

func (*ExecutorsReclaim) Name() string { return "executors:reclaim" }
func (*ExecutorsReclaim) Description() string {
	return "Mark stale RPA executor nodes offline and reclaim expired remote task leases"
}

func (*ExecutorsReclaim) Run(ctx context.Context, c *console.Console) error {
	offlined, reclaimed, err := actions.SweepExecutorNodesAndLeases(ctx)
	if err != nil {
		return err
	}
	if offlined > 0 || reclaimed > 0 {
		c.Line(fmt.Sprintf("Marked %d stale executor node(s) offline and reclaimed %d lease(s).", offlined, reclaimed))
	}

	return nil
}

// TelegramMTProto supervises persistent MTProto sessions for enabled Personal
// accounts, syncs dialogs, ingests live updates, and executes bounded media
// re-uploads and Personal direct writes under a single-instance file lock.
type TelegramMTProto struct{}

func (*TelegramMTProto) Name() string { return "telegram:mtproto" }
func (*TelegramMTProto) Description() string {
	return "Run persistent Personal MTProto sessions and bounded media bridge"
}

func (*TelegramMTProto) Run(ctx context.Context, c *console.Console) error {
	lockPath := actions.DefaultMTProtoLockPath(os.Getenv("DATABASE_URL"))
	release, err := mtproto.AcquireLock(lockPath)
	if err != nil {
		return err
	}
	defer release()

	c.Line("Starting Telegram MTProto supervisor...")
	runner := actions.NewMTProtoRunner(ctx, func(format string, args ...any) {
		c.Line(fmt.Sprintf(format, args...))
	})

	return runner.Run(ctx)
}

// CreateUser provisions a web login account for the deployment operator.
type CreateUser struct{}

func (*CreateUser) Name() string        { return "user:create" }
func (*CreateUser) Description() string { return "Create a web user account" }

func (*CreateUser) Arguments() []laravel.Argument {
	return []laravel.Argument{
		{Name: "email", Description: "The user's email address", Required: true},
		{Name: "password", Description: "The user's password", Required: true},
		{Name: "name", Description: "The user's display name"},
	}
}

func (*CreateUser) Run(ctx context.Context, c *console.Console) error {
	if len(c.Args) < 2 {
		return fmt.Errorf("usage: user:create <email> <password> [name]")
	}
	email := strings.ToLower(strings.TrimSpace(c.Args[0]))
	if email == "" || !strings.Contains(email, "@") {
		return fmt.Errorf("email must be a valid address")
	}
	if c.Args[1] == "" {
		return fmt.Errorf("password cannot be empty")
	}

	name := ""
	if len(c.Args) > 2 {
		name = strings.TrimSpace(c.Args[2])
	}
	if name == "" {
		name = email
		if at := strings.Index(email, "@"); at > 0 {
			name = email[:at]
		}
	}

	existing, err := model.Query[models.User]().WhereEq("email", email).Count(ctx)
	if err != nil {
		return err
	}
	if existing > 0 {
		return fmt.Errorf("user %s already exists", email)
	}

	password, err := hash.Make(ctx, c.Args[1])
	if err != nil {
		return err
	}

	user := models.User{Name: name, Email: email, Password: password}
	if err := model.Create(ctx, &user); err != nil {
		if db.IsUniqueViolation(err) {
			return fmt.Errorf("user %s already exists", email)
		}

		return err
	}

	c.Line(fmt.Sprintf("Created user %s.", email))

	return nil
}
