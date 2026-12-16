package commands

import (
	"context"
	"fmt"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/model"

	"app/actions"
	"app/models"
)

// TelegramWork delivers inbox updates until the process is stopped. A
// single sequential worker keeps send order and rate bounded.
type TelegramWork struct{}

func (*TelegramWork) Name() string        { return "telegram:work" }
func (*TelegramWork) Description() string { return "Deliver pending Telegram updates" }

func (*TelegramWork) Run(ctx context.Context, c *console.Console) error {
	if err := actions.SweepStuckSending(ctx); err != nil {
		return err
	}

	c.Line("Processing Telegram updates...")

	pacer := actions.NewPacer(actions.DefaultChatCooldown)

	for {
		processed, wait, err := actions.ProcessNextWithPacer(ctx, pacer)
		if err != nil {
			c.Line(fmt.Sprintf("telegram worker: %v", err))
		}

		delay := 500 * time.Millisecond
		if processed {
			delay = 100 * time.Millisecond
		} else if wait > 0 && wait < delay {
			delay = wait
		}

		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
	}
}

// TelegramPrune expires stale inbox rows.
type TelegramPrune struct{}

func (*TelegramPrune) Name() string        { return "telegram:prune" }
func (*TelegramPrune) Description() string { return "Prune expired Telegram updates" }

func (*TelegramPrune) Run(ctx context.Context, c *console.Console) error {
	if err := actions.Prune(ctx); err != nil {
		return err
	}

	c.Line("Pruned expired Telegram updates.")

	return nil
}

// CreateUser provisions a web login account for the deployment operator.
type CreateUser struct{}

func (*CreateUser) Name() string        { return "user:create" }
func (*CreateUser) Description() string { return "Create a web user account" }

func (*CreateUser) Arguments() []laravel.Argument {
	return []laravel.Argument{
		{Name: "email", Description: "The user's email address", Required: true},
		{Name: "password", Description: "The user's password", Required: true},
		{Name: "name", Description: "The user's display name"},
	}
}

func (*CreateUser) Run(ctx context.Context, c *console.Console) error {
	if len(c.Args) < 2 {
		return fmt.Errorf("usage: user:create <email> <password> [name]")
	}
	email := strings.ToLower(strings.TrimSpace(c.Args[0]))
	if email == "" || !strings.Contains(email, "@") {
		return fmt.Errorf("email must be a valid address")
	}
	if c.Args[1] == "" {
		return fmt.Errorf("password cannot be empty")
	}

	name := ""
	if len(c.Args) > 2 {
		name = strings.TrimSpace(c.Args[2])
	}
	if name == "" {
		name = email
		if at := strings.Index(email, "@"); at > 0 {
			name = email[:at]
		}
	}

	existing, err := model.Query[models.User]().WhereEq("email", email).Count(ctx)
	if err != nil {
		return err
	}
	if existing > 0 {
		return fmt.Errorf("user %s already exists", email)
	}

	password, err := hash.Make(ctx, c.Args[1])
	if err != nil {
		return err
	}

	user := models.User{Name: name, Email: email, Password: password}
	if err := model.Create(ctx, &user); err != nil {
		if db.IsUniqueViolation(err) {
			return fmt.Errorf("user %s already exists", email)
		}

		return err
	}

	c.Line(fmt.Sprintf("Created user %s.", email))

	return nil
}
