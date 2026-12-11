package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func addShopDashboardDetails(ctx context.Context) error {
	if err := schema.Alter(ctx, "shop_products", func(table *schema.Blueprint) {
		table.BigInteger("cost").Default(0)
		table.String("category").Nullable()
	}); err != nil {
		return err
	}

	return schema.Create(ctx, "shop_order_items", func(table *schema.Blueprint) {
		table.ID()
		table.String("order_number")
		table.String("product")
		table.String("category").Nullable()
		table.BigInteger("qty").Default(1)
		table.BigInteger("unit_price").Default(0)
		table.Timestamps()
	})
}
