package migrations

import (
	"context"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

func createPublishingAndMediaTables(ctx context.Context) error {
	// Replace legacy Telegram-only unique indexes with partial unique indexes so
	// multiple non-Telegram accounts (telegram_id=0) and social containers
	// (telegram_chat_id=0) coexist cleanly while keeping Telegram uniqueness intact.
	if err := schema.Alter(ctx, "accounts", func(table *schema.Blueprint) {
		table.DropUnique("accounts_kind_telegram_id_unique")
	}); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS accounts_telegram_kind_id_unique ON accounts(kind, telegram_id) WHERE telegram_id != 0`); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS accounts_platform_kind_external_unique ON accounts(platform, kind, external_id) WHERE external_id != ''`); err != nil {
		return err
	}

	if err := schema.Alter(ctx, "account_targets", func(table *schema.Blueprint) {
		table.DropUnique("account_targets_account_id_telegram_chat_id_unique")
	}); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS account_targets_telegram_chat_unique ON account_targets(account_id, telegram_chat_id) WHERE telegram_chat_id != 0`); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS account_targets_platform_external_unique ON account_targets(account_id, platform, external_id) WHERE external_id != ''`); err != nil {
		return err
	}

	if err := schema.Create(ctx, "media_assets", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("owner_user_id").References("users").CascadeOnDelete()
		table.String("disk").Length(32).Default("local")
		table.String("path").Length(512)
		table.String("original_name").Length(255)
		table.String("mime_type").Length(128).Default("application/octet-stream")
		table.String("media_kind").Length(32).Default("document")
		table.BigInteger("size_bytes").Default(0)
		table.String("sha256").Length(64).Default("")
		table.Text("platform_refs_json").Default("{}")
		table.Timestamps()

		table.Index("owner_user_id", "created_at")
		table.Index("owner_user_id", "sha256")
	}); err != nil {
		return err
	}

	if err := schema.Create(ctx, "content_items", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("owner_user_id").References("users").CascadeOnDelete()
		table.String("title").Length(255)
		table.Text("summary").Default("")
		table.Text("body_markdown").Default("")
		table.Text("body_html").Default("")
		table.Text("tags_json").Default("[]")
		table.Text("media_asset_ids_json").Default("[]")
		table.ForeignID("cover_asset_id").Nullable().References("media_assets").NullOnDelete()
		table.String("status").Length(32).Default("draft")
		table.Timestamps()

		table.Index("owner_user_id", "status")
		table.Index("owner_user_id", "created_at")
	}); err != nil {
		return err
	}

	return schema.Create(ctx, "content_publications", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("content_item_id").References("content_items").CascadeOnDelete()
		table.ForeignID("account_id").References("accounts").CascadeOnDelete()
		table.ForeignID("target_id").Nullable().References("account_targets").NullOnDelete()
		table.String("platform").Length(32).Default("telegram")
		table.String("publish_mode").Length(32).Default("publish")
		table.Timestamp("scheduled_at").Nullable()
		table.Text("override_json").Default("{}")
		table.String("status").Length(32).Default("pending")
		table.ForeignID("delivery_task_id").Nullable().References("delivery_tasks").NullOnDelete()
		table.String("remote_post_id").Length(255).Default("")
		table.String("remote_url").Length(512).Default("")
		table.Text("error_message").Nullable()
		table.Timestamp("published_at").Nullable()
		table.Timestamps()

		table.Index("content_item_id", "account_id")
		table.Index("status", "scheduled_at")
		table.Index("delivery_task_id")
	})
}
