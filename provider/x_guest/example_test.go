package xguest_test

import (
	"context"
	"fmt"
	"github.com/eslizn/society/core/security"

	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/storage/memory"
	xguest "github.com/eslizn/society/provider/x_guest"
)

func ExampleNewFactory() {
	ctx := context.Background()
	box, err := security.NewEphemeralSecretBox()
	if err != nil {
		panic(err)
	}
	eng, err := engine.New(engine.Options{SecretBox: box, Store: memory.New()})
	if err != nil {
		panic(err)
	}
	defer func() { _ = eng.Shutdown(ctx) }()

	if _, err := eng.RegisterProvider(eng.RootScope(), xguest.NewFactory()); err != nil {
		panic(err)
	}
	if _, err := eng.CreateAccount(ctx, engine.CreateAccountRequest{
		AccountID:    "watch-nasa",
		ProviderID:   xguest.ProviderType,
		WriteEnabled: false,
		Config: map[string]any{
			"watch_users":             []string{"NASA"},
			"use_in_memory_transport": true,
		},
	}); err != nil {
		panic(err)
	}
	if _, err := eng.StartAccount(ctx, "watch-nasa"); err != nil {
		panic(err)
	}
	feed, err := eng.ListFeed(ctx, "watch-nasa", provider.ListFeedRequest{
		AuthorID: "NASA",
		PageSize: 5,
	})
	if err != nil {
		panic(err)
	}
	fmt.Printf("loaded: %d posts from @%s\n", len(feed.Items), feed.Items[0].AuthorHandle)
	// Output:
	// loaded: 2 posts from @NASA
}
