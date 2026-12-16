package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createExecutorNodesAndRemoteSessions(ctx context.Context) error {
	if err := schema.Create(ctx, "executor_nodes", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("owner_user_id").References("users").CascadeOnDelete()
		table.String("name").Length(120)
		table.String("token_hash").Length(128).Unique()
		table.String("token_prefix").Length(24).Default("")
		table.Text("platforms_json").Default("[]")
		table.Text("capabilities_json").Default("{}")
		table.String("region_tag").Length(64).Default("")
		table.Integer("max_concurrency").Default(1)
		table.String("status").Length(32).Default("offline")
		table.Timestamp("last_heartbeat_at").Nullable()
		table.Text("meta_json").Default("{}")
		table.Timestamps()

		table.Index("owner_user_id", "status")
		table.Index("last_heartbeat_at")
	}); err != nil {
		return err
	}

	if err := schema.Create(ctx, "remote_auth_sessions", func(table *schema.Blueprint) {
		table.ID()
		table.String("session_id").Length(64).Unique()
		table.ForeignID("owner_user_id").References("users").CascadeOnDelete()
		table.ForeignID("executor_node_id").References("executor_nodes").CascadeOnDelete()
		table.ForeignID("account_id").Nullable().References("accounts").NullOnDelete()
		table.String("platform").Length(32)
		table.String("account_type").Length(32).Default("creator")
		table.String("display_name").Length(128).Default("")
		table.String("status").Length(32).Default("pending")
		table.Text("qr_image_data_url").Default("")
		table.String("qr_text").Length(512).Default("")
		table.String("external_id").Length(128).Default("")
		table.String("username").Length(128).Default("")
		table.Text("auth_meta_json").Default("{}")
		table.Text("error_message").Nullable()
		table.Timestamp("expires_at")
		table.Timestamps()

		table.Index("executor_node_id", "status", "expires_at")
		table.Index("owner_user_id", "created_at")
	}); err != nil {
		return err
	}

	return schema.Alter(ctx, "delivery_tasks", func(table *schema.Blueprint) {
		table.Index("executor_kind", "executor_node_id", "status")
		table.Index("executor_kind", "status", "lease_expires_at")
	})
}
