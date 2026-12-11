package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createFilamentDemoTables(ctx context.Context) error {
	tables := []func(context.Context) error{
		func(ctx context.Context) error {
			return schema.Create(ctx, "shop_customers", func(table *schema.Blueprint) {
				table.ID()
				table.String("name")
				table.String("email")
				table.String("phone").Nullable()
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "shop_brands", func(table *schema.Blueprint) {
				table.ID()
				table.String("name")
				table.String("website").Nullable()
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "shop_categories", func(table *schema.Blueprint) {
				table.ID()
				table.String("name")
				table.String("slug")
				table.Boolean("is_visible").Default(false)
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "shop_products", func(table *schema.Blueprint) {
				table.ID()
				table.String("name")
				table.String("brand")
				table.String("sku")
				table.BigInteger("price").Default(0)
				table.BigInteger("qty").Default(0)
				table.Boolean("is_visible").Default(false)
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "shop_orders", func(table *schema.Blueprint) {
				table.ID()
				table.String("number")
				table.String("customer")
				table.String("status")
				table.BigInteger("total_price").Default(0)
				table.BigInteger("shipping_price").Default(0)
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "blog_authors", func(table *schema.Blueprint) {
				table.ID()
				table.String("name")
				table.String("email")
				table.String("github_handle").Nullable()
				table.String("twitter_handle").Nullable()
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "blog_categories", func(table *schema.Blueprint) {
				table.ID()
				table.String("name")
				table.String("slug")
				table.Boolean("is_visible").Default(false)
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "blog_posts", func(table *schema.Blueprint) {
				table.ID()
				table.String("title")
				table.String("slug")
				table.String("author")
				table.String("category")
				table.String("status")
				table.String("published_at").Nullable()
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "hr_departments", func(table *schema.Blueprint) {
				table.ID()
				table.String("name")
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "hr_employees", func(table *schema.Blueprint) {
				table.ID()
				table.String("name")
				table.String("email")
				table.String("phone").Nullable()
				table.String("department")
				table.String("job_title")
				table.String("employment_type")
				table.Boolean("is_active").Default(true)
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "hr_leave_requests", func(table *schema.Blueprint) {
				table.ID()
				table.String("employee")
				table.String("type")
				table.String("start_date")
				table.String("end_date")
				table.BigInteger("days_requested")
				table.String("status")
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "hr_expenses", func(table *schema.Blueprint) {
				table.ID()
				table.String("expense_number")
				table.String("employee")
				table.String("category")
				table.String("project")
				table.String("status")
				table.BigInteger("total_amount").Default(0)
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "hr_projects", func(table *schema.Blueprint) {
				table.ID()
				table.String("name")
				table.String("status")
				table.String("priority")
				table.BigInteger("budget").Default(0)
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "hr_tasks", func(table *schema.Blueprint) {
				table.ID()
				table.String("title")
				table.String("project")
				table.String("assignee")
				table.String("status")
				table.Timestamps()
			})
		},
		func(ctx context.Context) error {
			return schema.Create(ctx, "hr_timesheets", func(table *schema.Blueprint) {
				table.ID()
				table.String("employee")
				table.String("project")
				table.String("work_date")
				table.BigInteger("hours")
				table.Boolean("is_billable").Default(false)
				table.Timestamps()
			})
		},
	}
	for _, create := range tables {
		if err := create(ctx); err != nil {
			return err
		}
	}

	return nil
}
