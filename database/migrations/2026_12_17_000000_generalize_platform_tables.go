package migrations

import (
	"context"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

func generalizePlatformTables(ctx context.Context) error {
	if err := schema.Alter(ctx, "accounts", func(table *schema.Blueprint) {
		table.String("platform").Length(32).Default("telegram")
		table.String("account_type").Length(32).Default("")
		table.String("auth_type").Length(32).Default("")
		table.String("external_id").Length(128).Default("")
		table.Text("credentials_encrypted").Nullable()
		table.Timestamp("token_expires_at").Nullable()
		table.BigInteger("executor_node_id").Nullable()
		table.Timestamp("risk_cooldown_until").Nullable()

		table.Index("platform", "external_id")
		table.Index("owner_user_id", "platform")
	}); err != nil {
		return err
	}

	if err := schema.Alter(ctx, "account_targets", func(table *schema.Blueprint) {
		table.String("platform").Length(32).Default("telegram")
		table.String("external_id").Length(128).Default("")
		table.String("target_kind").Length(32).Default("")

		table.Index("account_id", "platform", "external_id")
	}); err != nil {
		return err
	}

	if err := schema.Alter(ctx, "delivery_tasks", func(table *schema.Blueprint) {
		table.String("platform").Length(32).Default("telegram")
		table.String("executor_kind").Length(16).Default("native")
		table.BigInteger("executor_node_id").Nullable()
		table.String("dest_external_id").Length(128).Default("")
		table.String("dest_kind").Length(32).Default("")
		table.String("lease_owner").Length(128).Nullable()
		table.Timestamp("lease_expires_at").Nullable()

		table.Index("executor_kind", "status", "next_attempt_at")
	}); err != nil {
		return err
	}

	return BackfillMultiPlatformColumns(ctx)
}

// BackfillMultiPlatformColumns idempotently populates the generalized
// multi-platform columns for any existing Telegram rows without touching
// encrypted credential blobs.
func BackfillMultiPlatformColumns(ctx context.Context) error {
	if _, err := db.Exec(ctx, `
		UPDATE accounts
		SET
			platform = CASE WHEN COALESCE(platform, '') = '' THEN 'telegram' ELSE platform END,
			account_type = CASE WHEN COALESCE(account_type, '') = '' THEN kind ELSE account_type END,
			auth_type = CASE
				WHEN COALESCE(auth_type, '') != '' THEN auth_type
				WHEN kind = 'personal' THEN 'qr_session'
				ELSE 'token'
			END,
			external_id = CASE
				WHEN COALESCE(external_id, '') = '' AND telegram_id != 0 THEN CAST(telegram_id AS TEXT)
				ELSE external_id
			END
	`); err != nil {
		return err
	}

	if _, err := db.Exec(ctx, `
		UPDATE account_targets
		SET
			platform = CASE
				WHEN COALESCE(platform, '') = '' THEN COALESCE((SELECT a.platform FROM accounts a WHERE a.id = account_targets.account_id), 'telegram')
				ELSE platform
			END,
			external_id = CASE
				WHEN COALESCE(external_id, '') = '' AND telegram_chat_id != 0 THEN CAST(telegram_chat_id AS TEXT)
				ELSE external_id
			END,
			target_kind = CASE
				WHEN COALESCE(target_kind, '') != '' THEN target_kind
				WHEN chat_type = 'private' THEN 'chat_private'
				WHEN chat_type = 'group' THEN 'chat_group'
				WHEN chat_type = 'supergroup' THEN 'chat_supergroup'
				WHEN chat_type = 'channel' THEN 'chat_channel'
				ELSE chat_type
			END
	`); err != nil {
		return err
	}

	if _, err := db.Exec(ctx, `
		UPDATE delivery_tasks
		SET
			platform = CASE
				WHEN COALESCE(platform, '') = '' THEN COALESCE((SELECT a.platform FROM accounts a WHERE a.id = delivery_tasks.executor_account_id), 'telegram')
				ELSE platform
			END,
			executor_kind = CASE
				WHEN COALESCE(executor_kind, '') = '' THEN 'native'
				ELSE executor_kind
			END,
			dest_external_id = CASE
				WHEN COALESCE(dest_external_id, '') = '' AND dest_chat_id != 0 THEN CAST(dest_chat_id AS TEXT)
				ELSE dest_external_id
			END,
			dest_kind = CASE
				WHEN COALESCE(dest_kind, '') != '' THEN dest_kind
				WHEN dest_chat_type = 'private' THEN 'chat_private'
				WHEN dest_chat_type = 'group' THEN 'chat_group'
				WHEN dest_chat_type = 'supergroup' THEN 'chat_supergroup'
				WHEN dest_chat_type = 'channel' THEN 'chat_channel'
				ELSE dest_chat_type
			END
	`); err != nil {
		return err
	}

	return nil
}
