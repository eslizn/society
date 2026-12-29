//go:build ignore

// Pure zero-environment Go SDK demo using the root society facade and mock.memory.
//
// Run from repo root:
//
//	go run ./examples/sdk-demo/main.go
//	make demo
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/eslizn/society"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/provider/mock"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	client, err := society.New(society.WithProvider(mock.NewFactory()))
	if err != nil {
		log.Fatalf("society.New: %v", err)
	}
	defer func() {
		if closeErr := client.Close(context.Background()); closeErr != nil {
			log.Printf("client.Close: %v", closeErr)
		}
	}()

	provs, err := client.Providers().List(ctx, engine.ProviderFilter{})
	if err != nil {
		log.Fatalf("Providers.List: %v", err)
	}
	fmt.Printf("Registered providers (%d):\n", len(provs))
	for _, p := range provs {
		fmt.Printf("  - %s (%s)\n", p.Type, p.DisplayName)
	}

	gotCh := make(chan domain.Message, 1)
	stop, err := client.OnMessage(storage.EventFilter{AccountIDs: []string{"demo-mock-1"}}, func(_ context.Context, msg domain.Message, _ domain.EventEnvelope) {
		gotCh <- msg
	})
	if err != nil {
		log.Fatalf("OnMessage: %v", err)
	}
	defer stop()

	if _, err := client.Accounts().Create(ctx, engine.CreateAccountRequest{
		AccountID:    "demo-mock-1",
		ProviderID:   "mock.memory",
		DisplayName:  "Local Demo Bot",
		WriteEnabled: true,
	}); err != nil {
		log.Fatalf("Accounts.Create: %v", err)
	}

	acc, err := client.Account(ctx, "demo-mock-1")
	if err != nil {
		log.Fatalf("Account: %v", err)
	}
	if err := acc.Start(ctx); err != nil {
		log.Fatalf("acc.Start: %v", err)
	}

	messaging := acc.Messaging()
	msg, err := messaging.SendText(ctx, domain.ConversationSubject("demo-room"), "hello from Society v2 pure Go SDK", "demo-msg-1")
	if err != nil {
		log.Fatalf("SendText: %v", err)
	}
	fmt.Printf("Sent message: id=%s text=%q\n", msg.MessageID, msg.Text)

	if _, err := client.Engine().IngestEvent(ctx, domain.EventEnvelope{
		AccountID: "demo-mock-1",
		Platform:  "mock",
		Message: &domain.Message{
			Subject:   domain.MessageSubject("demo-room", "demo-in-1"),
			MessageID: "demo-in-1",
			AccountID: "demo-mock-1",
			Target:    domain.ConversationSubject("demo-room"),
			Kind:      domain.MessageKindText,
			Text:      "inbound echo event",
		},
	}); err != nil {
		log.Fatalf("IngestEvent: %v", err)
	}

	select {
	case in := <-gotCh:
		fmt.Printf("Received event: id=%s text=%q\n", in.MessageID, in.Text)
	case <-ctx.Done():
		log.Fatalf("timed out waiting for inbound event: %v", ctx.Err())
	}
}
