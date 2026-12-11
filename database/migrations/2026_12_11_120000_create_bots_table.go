package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createBotsTable(ctx context.Context) error {
	return schema.Create(ctx, "bots", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("owner_user_id").References("users").CascadeOnDelete()
		table.BigInteger("telegram_bot_id").Unique()
		table.String("username")
		table.String("display_name")
		table.String("public_id").Unique()
		table.Text("token_encrypted")
		table.Text("webhook_secret_encrypted")
		table.Boolean("enabled").Default(false)
		table.String("webhook_status").Default("pending")
		table.String("webhook_error").Nullable()
		table.Timestamps()
	})
}
