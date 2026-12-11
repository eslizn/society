package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createBotMembersTable(ctx context.Context) error {
	return schema.Create(ctx, "bot_members", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("bot_id").Constrained().CascadeOnDelete()
		table.BigInteger("telegram_user_id")
		table.Timestamps()

		table.Unique("bot_id", "telegram_user_id")
	})
}
