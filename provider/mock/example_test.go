package mock_test

import (
	"context"
	"fmt"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/security"
	"github.com/eslizn/society/core/storage/memory"
	"github.com/eslizn/society/provider/mock"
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

	if _, err := eng.RegisterProvider(eng.RootScope(), mock.NewFactory()); err != nil {
		panic(err)
	}
	if _, err := eng.CreateAccount(ctx, engine.CreateAccountRequest{
		AccountID:    "demo",
		ProviderID:   "mock.memory",
		WriteEnabled: true,
	}); err != nil {
		panic(err)
	}
	if _, err := eng.StartAccount(ctx, "demo"); err != nil {
		panic(err)
	}
	msg, err := eng.SendMessage(ctx, "demo", provider.SendMessageRequest{
		TargetID: "room-1",
		Kind:     domain.MessageKindText,
		Text:     "Hello Society",
	})
	if err != nil {
		panic(err)
	}
	fmt.Printf("sent: %s\n", msg.Text)
	// Output:
	// sent: Hello Society
}
