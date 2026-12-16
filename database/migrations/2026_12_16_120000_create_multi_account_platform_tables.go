package migrations

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

func createMultiAccountPlatformTables(ctx context.Context) error {
	if err := schema.Create(ctx, "accounts", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("owner_user_id").References("users").CascadeOnDelete()
		table.String("kind")
		table.BigInteger("telegram_id")
		table.String("username").Default("")
		table.String("display_name").Default("")
		table.String("public_id").Nullable().Unique()
		table.Text("token_encrypted").Nullable()
		table.Text("webhook_secret_encrypted").Nullable()
		table.Text("session_encrypted").Nullable()
		table.Boolean("enabled").Default(false)
		table.Boolean("write_enabled").Default(false)
		table.String("status").Default("pending")
		table.String("status_error").Nullable()
		table.Text("meta_json").Default("{}")
		table.Timestamps()

		table.Unique("kind", "telegram_id")
		table.Index("owner_user_id")
	}); err != nil {
		return err
	}

	if err := schema.Create(ctx, "account_members", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("account_id").References("accounts").CascadeOnDelete()
		table.BigInteger("telegram_user_id")
		table.Timestamps()

		table.Unique("account_id", "telegram_user_id")
	}); err != nil {
		return err
	}

	if err := schema.Create(ctx, "account_targets", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("account_id").References("accounts").CascadeOnDelete()
		table.BigInteger("telegram_chat_id")
		table.String("chat_type")
		table.String("title").Default("")
		table.String("username").Default("")
		table.Boolean("managed").Default(false)
		table.String("role").Default("member")
		table.Text("permissions_json").Default("{}")
		table.BigInteger("access_hash").Nullable()
		table.Timestamp("last_synced_at").Nullable()
		table.Timestamps()

		table.Unique("account_id", "telegram_chat_id")
		table.Index("account_id", "chat_type")
		table.Index("account_id", "managed")
	}); err != nil {
		return err
	}

	if err := schema.Create(ctx, "plugin_bindings", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("account_id").References("accounts").CascadeOnDelete()
		table.ForeignID("target_id").Nullable().References("account_targets").CascadeOnDelete()
		table.BigInteger("target_key").Default(0)
		table.String("plugin_key")
		table.String("mode").Default("override")
		table.Boolean("enabled").Default(false)
		table.Integer("schema_version").Default(1)
		table.Text("config_json").Default("{}")
		table.Timestamps()

		table.Unique("account_id", "target_key", "plugin_key")
		table.Index("account_id", "plugin_key")
	}); err != nil {
		return err
	}

	if err := schema.Create(ctx, "delivery_tasks", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("account_id").References("accounts").CascadeOnDelete()
		table.ForeignID("executor_account_id").References("accounts").CascadeOnDelete()
		table.ForeignID("target_id").Nullable().References("account_targets").NullOnDelete()
		table.String("plugin_key")
		table.String("dedupe_key")
		table.BigInteger("telegram_user_id").Default(0)
		table.BigInteger("dest_chat_id")
		table.String("dest_chat_type").Default("private")
		table.String("action_type")
		table.Text("payload_json").Default("{}")
		table.String("status").Default("pending")
		table.Integer("attempts").Default(0)
		table.Timestamp("next_attempt_at").Nullable()
		table.String("result_code").Nullable()
		table.Timestamps()

		table.Unique("account_id", "plugin_key", "dedupe_key")
		table.Index("status", "next_attempt_at")
		table.Index("account_id", "status")
		table.Index("executor_account_id", "status")
		table.Index("status", "created_at")
	}); err != nil {
		return err
	}

	if err := schema.Create(ctx, "plugin_schedules", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("binding_id").References("plugin_bindings").CascadeOnDelete()
		table.String("rule_id")
		table.String("cron_expr")
		table.String("timezone").Default("UTC")
		table.Timestamp("next_run_at")
		table.Timestamp("last_run_at").Nullable()
		table.Boolean("enabled").Default(true)
		table.Timestamps()

		table.Unique("binding_id", "rule_id")
		table.Index("enabled", "next_run_at")
	}); err != nil {
		return err
	}

	if err := schema.Create(ctx, "relay_fingerprints", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("account_id").References("accounts").CascadeOnDelete()
		table.BigInteger("chat_id")
		table.BigInteger("message_id")
		table.Timestamp("expires_at")
		table.Timestamps()

		table.Index("account_id", "chat_id", "message_id")
		table.Index("expires_at")
	}); err != nil {
		return err
	}

	return MigrateLegacyBotData(ctx)
}

// MigrateLegacyBotData copies existing rows from the legacy single-bot tables
// into the unified multi-account tables idempotently using raw ciphertext
// copies so migration never depends on re-encrypting credentials.
func MigrateLegacyBotData(ctx context.Context) error {
	if _, err := db.Exec(ctx, `
		INSERT OR IGNORE INTO accounts (
			id, owner_user_id, kind, telegram_id, username, display_name,
			public_id, token_encrypted, webhook_secret_encrypted,
			enabled, write_enabled, status, status_error, meta_json,
			created_at, updated_at
		)
		SELECT
			id, owner_user_id, 'bot', telegram_bot_id, username, display_name,
			public_id, token_encrypted, webhook_secret_encrypted,
			enabled, 1, webhook_status, webhook_error, '{"webhook_updates_version":1}',
			created_at, updated_at
		FROM bots
	`); err != nil {
		return err
	}

	if _, err := db.Exec(ctx, `
		INSERT OR IGNORE INTO account_members (
			id, account_id, telegram_user_id, created_at, updated_at
		)
		SELECT id, bot_id, telegram_user_id, created_at, updated_at
		FROM bot_members
	`); err != nil {
		return err
	}

	if _, err := db.Exec(ctx, `
		INSERT OR IGNORE INTO plugin_bindings (
			id, account_id, target_id, target_key, plugin_key, mode,
			enabled, schema_version, config_json, created_at, updated_at
		)
		SELECT
			id, bot_id, NULL, 0, module_key, 'override',
			enabled, schema_version, config_json, created_at, updated_at
		FROM bot_modules
	`); err != nil {
		return err
	}

	type legacyUpdate struct {
		ID              int64
		BotID           int64
		UpdateID        int64
		ModuleKey       string
		TelegramUserID  int64
		ChatID          int64
		MessageID       int64
		MediaKind       string
		FileID          string
		SourceChatID    *int64
		SourceUsername  *string
		SourceMessageID *int64
		Action          string
		Status          string
		Attempts        int
		NextAttemptAt   *time.Time
		ResultCode      *string
		CreatedAt       time.Time
		UpdatedAt       time.Time
	}

	pending, err := db.Select[legacyUpdate](ctx, `
		SELECT
			id, bot_id, update_id, module_key, telegram_user_id, chat_id, message_id,
			media_kind, file_id, source_chat_id, source_username, source_message_id,
			action, status, attempts, next_attempt_at, result_code, created_at, updated_at
		FROM telegram_updates
		WHERE status = 'pending'
	`)
	if err != nil {
		return err
	}

	for _, row := range pending {
		payload, err := json.Marshal(map[string]any{
			"message_id":        row.MessageID,
			"media_kind":        row.MediaKind,
			"file_id":           row.FileID,
			"source_chat_id":    row.SourceChatID,
			"source_username":   row.SourceUsername,
			"source_message_id": row.SourceMessageID,
		})
		if err != nil {
			return err
		}

		if _, err := db.Exec(ctx, `
			INSERT OR IGNORE INTO delivery_tasks (
				account_id, executor_account_id, target_id, plugin_key, dedupe_key,
				telegram_user_id, dest_chat_id, dest_chat_type, action_type, payload_json,
				status, attempts, next_attempt_at, result_code, created_at, updated_at
			) VALUES (?, ?, NULL, ?, ?, ?, ?, 'private', ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			row.BotID,
			row.BotID,
			row.ModuleKey,
			fmt.Sprintf("bot_update:%d", row.UpdateID),
			row.TelegramUserID,
			row.ChatID,
			row.Action,
			string(payload),
			row.Status,
			row.Attempts,
			row.NextAttemptAt,
			row.ResultCode,
			row.CreatedAt,
			row.UpdatedAt,
		); err != nil {
			return err
		}
	}

	return nil
}
