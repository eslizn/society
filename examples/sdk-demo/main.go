//go:build ignore

// Zero-environment SDK demo illustrating both in-process local mode
// (sdk.NewLocal) and remote ConnectRPC mode (connectsdk.Dial).
//
// Run from repo root:
//
//	go run ./examples/sdk-demo/main.go --mode=local
//	go run ./examples/sdk-demo/main.go --mode=connect --endpoint=http://127.0.0.1:8080 --api-key=soc_xxx
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/plugin/storage/memory"
	"github.com/eslizn/society/provider/mock"
	"github.com/eslizn/society/sdk"
	connectsdk "github.com/eslizn/society/sdk/connect"
)

func main() {
	mode := flag.String("mode", "local", "SDK mode: local | connect")
	endpoint := flag.String("endpoint", "http://127.0.0.1:8080", "Society server URL for connect mode")
	apiKey := flag.String("api-key", "", "Optional Bearer API key for connect mode")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var (
		client *sdk.Client
		err    error
	)

	switch *mode {
	case "local":
		st := memory.New()
		defer func() { _ = st.Close() }()

		eng, engErr := engine.New(engine.Options{Store: st})
		if engErr != nil {
			log.Fatalf("engine.New: %v", engErr)
		}
		defer func() { _ = eng.Shutdown(context.Background()) }()

		if _, regErr := eng.RegisterProvider(eng.RootScope(), mock.NewFactory()); regErr != nil {
			log.Fatalf("RegisterProvider: %v", regErr)
		}
		client = sdk.NewLocal(eng)
	case "connect":
		var opts []connectsdk.Option
		opts = append(opts, connectsdk.WithTimeout(10*time.Second))
		if *apiKey != "" {
			opts = append(opts, connectsdk.WithAPIKey(*apiKey))
		}
		client, err = connectsdk.Dial(ctx, *endpoint, opts...)
		if err != nil {
			log.Fatalf("connectsdk.Dial: %v", err)
		}
		defer func() { _ = client.Close(context.Background()) }()
	default:
		log.Fatalf("unsupported --mode=%q (expected local or connect)", *mode)
	}

	provs, err := client.Providers().List(ctx, engine.ProviderFilter{})
	if err != nil {
		log.Fatalf("Providers.List: %v", err)
	}
	fmt.Printf("Registered providers (%d):\n", len(provs))
	for _, p := range provs {
		fmt.Printf("  - %s (%s)\n", p.Type, p.DisplayName)
	}

	if *mode == "local" {
		acc, err := client.Accounts().Create(ctx, engine.CreateAccountRequest{
			AccountID:    "demo-mock-1",
			ProviderID:   "mock.memory",
			DisplayName:  "Local Demo Bot",
			WriteEnabled: true,
		})
		if err != nil {
			log.Fatalf("Accounts.Create: %v", err)
		}
		if _, err := client.Accounts().Start(ctx, acc.AccountID); err != nil {
			log.Fatalf("Accounts.Start: %v", err)
		}
		msg, err := client.Backend().SendMessage(ctx, acc.AccountID, provider.SendMessageRequest{
			TargetID: "demo-room",
			Kind:     domain.MessageKindText,
			Text:     "hello from Society v2 zero-env SDK demo",
		})
		if err != nil {
			log.Fatalf("SendMessage: %v", err)
		}
		fmt.Printf("Sent message: id=%s text=%q\n", msg.MessageID, msg.Text)
	}
}
