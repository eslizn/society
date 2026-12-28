package society_test

import (
	"context"
	"fmt"
	"time"

	"github.com/eslizn/society"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/storage"
)

func ExampleNew() {
	ctx := context.Background()
	client, err := society.New()
	if err != nil {
		panic(err)
	}
	defer func() { _ = client.Close(ctx) }()

	provs, err := client.Providers().List(ctx, engine.ProviderFilter{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("providers: %d\n", len(provs))
	// Output:
	// providers: 0
}

func ExampleClient_OnPublication() {
	ctx := context.Background()
	client, err := society.New()
	if err != nil {
		panic(err)
	}
	defer func() { _ = client.Close(ctx) }()

	got := make(chan domain.Publication, 1)
	stop, err := client.OnPublication(storage.EventFilter{Platforms: []string{"x"}}, func(_ context.Context, pub domain.Publication, _ domain.EventEnvelope) {
		got <- pub
	})
	if err != nil {
		panic(err)
	}
	defer stop()

	if _, err := client.Engine().IngestEvent(ctx, domain.EventEnvelope{
		Topic:     domain.EventTopicInboundPublication,
		AccountID: "watch-nasa",
		Platform:  "x",
		Publication: &domain.Publication{
			PublicationID: "post-1",
			AuthorHandle:  "NASA",
			Body:          "Hello from orbit",
		},
	}); err != nil {
		panic(err)
	}

	select {
	case pub := <-got:
		fmt.Printf("[@%s] %s\n", pub.AuthorHandle, pub.Body)
	case <-time.After(2 * time.Second):
		panic("timed out waiting for inbound publication")
	}
	// Output:
	// [@NASA] Hello from orbit
}
