package migrations

import (
	"context"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

func fillEmptyFormFields(ctx context.Context) error {
	columns := map[string][]string{
		"shop_customers":  {"birthday"},
		"shop_brands":     {"slug", "description"},
		"shop_categories": {"parent", "description"},
		"shop_products":   {"slug", "description", "barcode", "published_at"},
		"shop_orders":     {"notes"},
		"hr_departments":  {"parent"},
		"hr_employees":    {"date_of_birth", "skills", "team_color"},
	}
	for table, names := range columns {
		for _, name := range names {
			if _, err := db.Table(table).WhereNull(name).Update(ctx, db.Values{name: ""}); err != nil {
				return err
			}
		}
	}

	return nil
}

func addFormFields(ctx context.Context) error {
	alters := []struct {
		table string
		run   func(*schema.Blueprint)
	}{
		{"shop_customers", func(table *schema.Blueprint) { table.String("birthday").Nullable() }},
		{"shop_brands", func(table *schema.Blueprint) {
			table.String("slug").Nullable()
			table.Text("description").Nullable()
		}},
		{"shop_categories", func(table *schema.Blueprint) {
			table.String("parent").Nullable()
			table.Text("description").Nullable()
		}},
		{"shop_products", func(table *schema.Blueprint) {
			table.String("slug").Nullable()
			table.Text("description").Nullable()
			table.BigInteger("old_price").Default(0)
			table.String("barcode").Nullable()
			table.BigInteger("security_stock").Default(0)
			table.String("published_at").Nullable()
			table.Boolean("backorder").Default(false)
			table.Boolean("requires_shipping").Default(true)
		}},
		{"shop_orders", func(table *schema.Blueprint) { table.Text("notes").Nullable() }},
		{"hr_departments", func(table *schema.Blueprint) { table.String("parent").Nullable() }},
		{"hr_employees", func(table *schema.Blueprint) {
			table.String("date_of_birth").Nullable()
			table.Text("skills").Nullable()
			table.String("team_color").Nullable()
			table.BigInteger("hourly_rate").Default(0)
		}},
	}
	for _, alter := range alters {
		if err := schema.Alter(ctx, alter.table, alter.run); err != nil {
			return err
		}
	}

	return nil
}
