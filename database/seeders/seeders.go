package seeders

import (
	"context"

	laravel "go.laravel.com"
	"go.laravel.com/model"

	"app/database/factories"
	"app/models"
)

var All = []laravel.Seeder{
	{Name: "database", Run: database},
}

func database(ctx context.Context) error {
	count, err := model.Query[models.User]().WhereEq("email", "test@example.com").Count(ctx)
	if err != nil {
		return err
	}
	if count == 0 {
		if _, err := factories.User.Create(ctx, func(user *models.User) {
			user.Name = "Test User"
			user.Email = "test@example.com"
		}); err != nil {
			return err
		}
	}

	return nil
}
