package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createTelegramUpdatesTable(ctx context.Context) error {
	return schema.Create(ctx, "telegram_updates", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("bot_id").Constrained().CascadeOnDelete()
		table.BigInteger("update_id")
		table.String("module_key")
		table.BigInteger("telegram_user_id")
		table.BigInteger("chat_id")
		table.BigInteger("message_id")
		table.String("media_kind")
		table.String("file_id")
		table.BigInteger("source_chat_id").Nullable()
		table.String("source_username").Nullable()
		table.BigInteger("source_message_id").Nullable()
		table.String("action").Default("send_attachment")
		table.String("status").Default("pending")
		table.Integer("attempts").Default(0)
		table.Timestamp("next_attempt_at").Nullable()
		table.String("result_code").Nullable()
		table.Timestamps()

		table.Unique("bot_id", "update_id")
		table.Index("status", "next_attempt_at")
	})
}
