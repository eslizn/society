package migrations

import (
	"context"

	"go.laravel.com/db"
	"go.laravel.com/schema"
	"go.laravel.com/workflow"
)

func createOAuthAnalyticsAndWorkflowTables(ctx context.Context) error {
	if err := workflow.CreateTables(ctx); err != nil {
		return err
	}

	if err := schema.Create(ctx, "oauth_states", func(table *schema.Blueprint) {
		table.ID()
		table.String("state").Length(128).Unique()
		table.ForeignID("owner_user_id").References("users").CascadeOnDelete()
		table.String("platform").Length(32)
		table.String("account_type").Length(32).Default("")
		table.ForeignID("reconnect_account_id").Nullable().References("accounts").NullOnDelete()
		table.String("code_verifier").Length(255).Default("")
		table.Text("extra_json").Default("{}")
		table.Timestamp("expires_at")
		table.Timestamps()

		table.Index("expires_at")
		table.Index("owner_user_id", "platform")
	}); err != nil {
		return err
	}

	if err := schema.Create(ctx, "inbound_events", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("account_id").References("accounts").CascadeOnDelete()
		table.String("platform").Length(32)
		table.String("event_kind").Length(32)
		table.String("external_event_id").Length(191).Default("")
		table.String("target_external_id").Length(191).Default("")
		table.String("sender_external_id").Length(191).Default("")
		table.String("sender_name").Length(191).Default("")
		table.Text("body_excerpt").Default("")
		table.Text("payload_json").Default("{}")
		table.Timestamp("occurred_at")
		table.Timestamps()

		table.Index("account_id", "occurred_at")
		table.Index("platform", "occurred_at")
	}); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS inbound_events_account_external_unique ON inbound_events(account_id, external_event_id) WHERE external_event_id != ''`); err != nil {
		return err
	}

	return schema.Create(ctx, "metric_snapshots", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("account_id").References("accounts").CascadeOnDelete()
		table.String("platform").Length(32)
		table.String("scope").Length(32).Default("account")
		table.String("external_object_id").Length(191).Default("")
		table.String("object_title").Length(255).Default("")
		table.String("snapshot_date").Length(16)
		table.Timestamp("captured_at")
		table.BigInteger("followers").Default(0)
		table.BigInteger("following").Default(0)
		table.BigInteger("posts_count").Default(0)
		table.BigInteger("views").Default(0)
		table.BigInteger("likes").Default(0)
		table.BigInteger("comments").Default(0)
		table.BigInteger("shares").Default(0)
		table.Text("extra_json").Default("{}")
		table.Timestamps()

		table.Unique("account_id", "scope", "external_object_id", "snapshot_date")
		table.Index("account_id", "scope", "snapshot_date")
		table.Index("platform", "snapshot_date")
	})
}
