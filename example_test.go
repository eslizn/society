package society_test

import (
	"context"
	"fmt"

	"github.com/eslizn/society"
	"github.com/eslizn/society/core/engine"
)

func ExampleNew() {
	ctx := context.Background()
	client, err := society.New(society.WithDisableBackgroundSchedulers(true))
	if err != nil {
		panic(err)
	}
	defer func() { _ = client.Close(ctx) }()

	provs, err := client.Providers().List(ctx, engine.ProviderFilter{})
	if err != nil {
		panic(err)
	}
	fmt.Println(len(provs))
	// Output: 0
}
