package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func alignDemoResourceColumns(ctx context.Context) error {
	alters := []struct {
		table string
		run   func(*schema.Blueprint)
	}{
		{"shop_customers", func(table *schema.Blueprint) { table.String("country").Nullable() }},
		{"shop_brands", func(table *schema.Blueprint) { table.Boolean("is_visible").Default(true) }},
		{"hr_departments", func(table *schema.Blueprint) {
			table.BigInteger("budget").Default(0)
			table.Boolean("is_active").Default(true)
		}},
		{"hr_employees", func(table *schema.Blueprint) {
			table.BigInteger("salary").Default(0)
			table.String("hire_date").Nullable()
		}},
		{"hr_projects", func(table *schema.Blueprint) {
			table.String("department").Nullable()
			table.BigInteger("spent").Default(0)
			table.String("start_date").Nullable()
			table.String("end_date").Nullable()
		}},
		{"hr_tasks", func(table *schema.Blueprint) {
			table.String("priority").Default("medium")
			table.BigInteger("estimated_hours").Default(0)
			table.String("due_date").Nullable()
		}},
		{"hr_timesheets", func(table *schema.Blueprint) { table.BigInteger("hourly_rate").Default(0) }},
		{"hr_expenses", func(table *schema.Blueprint) { table.String("submitted_at").Nullable() }},
	}
	for _, alter := range alters {
		if err := schema.Alter(ctx, alter.table, alter.run); err != nil {
			return err
		}
	}

	return nil
}
