package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createBotModulesTable(ctx context.Context) error {
	return schema.Create(ctx, "bot_modules", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("bot_id").Constrained().CascadeOnDelete()
		table.String("module_key")
		table.Integer("schema_version").Default(1)
		table.Boolean("enabled").Default(false)
		table.Text("config_json")
		table.Timestamps()

		table.Unique("bot_id", "module_key")
	})
}
