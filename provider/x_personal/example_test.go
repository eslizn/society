package xpersonal_test

import (
	"context"
	"fmt"

	"github.com/eslizn/society/core/seam/provider"
	xpersonal "github.com/eslizn/society/provider/x_personal"
)

func ExampleNewFactory() {
	ctx := context.Background()
	f := xpersonal.NewFactory()
	drv, err := f.NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xp-example",
		ProviderType: xpersonal.ProviderType,
		Platform:     xpersonal.Platform,
		Config: map[string]any{
			"use_in_memory_transport": true,
			"watch_users":             []string{"NASA"},
		},
	}, provider.HostServices{})
	if err != nil {
		panic(err)
	}
	_ = drv.Start(ctx)
	defer drv.Stop(ctx)

	rep := drv.ResolveCapabilities(ctx)
	fmt.Println(drv.Descriptor().Type, rep.ActiveCaps.Len())
	// Output: x.personal_web 11
}
