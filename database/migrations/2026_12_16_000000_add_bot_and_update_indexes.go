package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func addBotAndUpdateIndexes(ctx context.Context) error {
	if err := schema.Alter(ctx, "bots", func(table *schema.Blueprint) {
		table.Index("owner_user_id")
	}); err != nil {
		return err
	}

	return schema.Alter(ctx, "telegram_updates", func(table *schema.Blueprint) {
		table.Index("bot_id", "status")
		table.Index("status", "created_at")
	})
}
