package societytest

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/security"
)

// RunCoreSuite executes all mandatory conformance assertions required of every
// Society v2 ProviderFactory and AccountDriver.
func RunCoreSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()

	t.Run("DescriptorValidation", func(t *testing.T) {
		desc := opts.Factory.Descriptor()
		if err := provider.ValidateProviderType(desc.Type); err != nil {
			t.Fatalf("invalid Descriptor().Type %q: %v", desc.Type, err)
		}
		if desc.Platform == "" {
			t.Fatalf("Descriptor().Platform must not be empty")
		}
		if !strings.HasPrefix(desc.Type, desc.Platform+".") {
			t.Fatalf("Descriptor().Type %q must start with platform prefix %q", desc.Type, desc.Platform+".")
		}
		if !desc.AccessChannel.Valid() {
			t.Fatalf("Descriptor().AccessChannel %q must be explicitly declared and valid", desc.AccessChannel)
		}
		if !desc.AccountKind.Valid() {
			t.Fatalf("Descriptor().AccountKind %q must be explicitly declared and valid", desc.AccountKind)
		}
		if desc.DisplayName == "" {
			t.Fatalf("Descriptor().DisplayName must not be empty")
		}
		if len(desc.ConfigSchema) > 0 {
			var obj map[string]any
			if err := json.Unmarshal(desc.ConfigSchema, &obj); err != nil {
				t.Fatalf("Descriptor().ConfigSchema is not a valid JSON object: %v", err)
			}
		}
		for _, es := range desc.ExtraSchemas {
			if err := domain.ValidateExtraKey(es.Key); err != nil {
				t.Fatalf("ExtraSchema key %q invalid: %v", es.Key, err)
			}
			if es.Scope == "" || es.Type == "" {
				t.Fatalf("ExtraSchema %q must specify non-empty Scope and Type", es.Key)
			}
		}
	})

	t.Run("StartStopIdempotency", func(t *testing.T) {
		ctx := context.Background()
		drv, cleanup := opts.newDriver(t, ctx)
		defer cleanup()

		if err := drv.Start(ctx); err != nil {
			t.Fatalf("first Start: %v", err)
		}
		if err := drv.Start(ctx); err != nil {
			t.Fatalf("second Start must be idempotent, got: %v", err)
		}
		if err := drv.Stop(ctx); err != nil {
			t.Fatalf("first Stop: %v", err)
		}
		if err := drv.Stop(ctx); err != nil {
			t.Fatalf("second Stop must be idempotent, got: %v", err)
		}
	})

	t.Run("HealthTransitions", func(t *testing.T) {
		ctx := context.Background()
		drv, cleanup := opts.newDriver(t, ctx)
		defer cleanup()

		before := drv.Health(ctx)
		if before.Status != domain.AccountStatusStopped && before.Status != domain.AccountStatusUnspecified {
			t.Fatalf("Health before Start = %q, want stopped or unspecified", before.Status)
		}

		if err := drv.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		afterStart := drv.Health(ctx)
		if !afterStart.Status.Valid() || afterStart.Status == domain.AccountStatusStopped {
			t.Fatalf("Health after Start = %q, want valid non-stopped status", afterStart.Status)
		}

		if err := drv.Stop(ctx); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		afterStop := drv.Health(ctx)
		if afterStop.Status != domain.AccountStatusStopped {
			t.Fatalf("Health after Stop = %q, want stopped", afterStop.Status)
		}
	})

	t.Run("ResolveCapabilitiesConsistency", func(t *testing.T) {
		ctx := context.Background()
		desc := opts.Factory.Descriptor()
		drv, cleanup := opts.newDriver(t, ctx)
		defer cleanup()

		if err := drv.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		rep := drv.ResolveCapabilities(ctx)

		if desc.StaticCaps.Len() > 0 {
			for _, c := range desc.StaticCaps.Slice() {
				if !rep.StaticCaps.Has(c) {
					t.Errorf("ResolveCapabilities().StaticCaps missing descriptor static cap %q", c)
				}
			}
		}
		// ActiveCaps must always be a subset of StaticCaps.
		for _, c := range rep.ActiveCaps.Slice() {
			if !rep.StaticCaps.Has(c) {
				t.Errorf("ActiveCaps contains %q which is not declared in StaticCaps", c)
			}
		}
		// Any disabled static cap must explain why in DisabledReasons.
		for _, c := range rep.StaticCaps.Slice() {
			if !rep.ActiveCaps.Has(c) {
				reason, ok := rep.Reason(c)
				if !ok || reason.IsZero() {
					t.Errorf("inactive static cap %q missing DisabledReasons entry", c)
				}
			}
		}

		if err := drv.Stop(ctx); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		stoppedRep := drv.ResolveCapabilities(ctx)
		if stoppedRep.ActiveCaps.Len() != 0 {
			t.Errorf("expected ActiveCaps empty after Stop, got %v", stoppedRep.ActiveCaps.Strings())
		}
	})

	t.Run("UnsupportedOptionalPorts", func(t *testing.T) {
		ctx := context.Background()
		desc := opts.Factory.Descriptor()

		// Probe which ports are absent.
		probe, cleanupProbe := opts.newDriver(t, ctx)
		_, hasAuth := provider.As[provider.AuthPort](probe)
		_, hasMessaging := provider.As[provider.MessagingPort](probe)
		_, hasDirectory := provider.As[provider.DirectoryPort](probe)
		_, hasRoomMod := provider.As[provider.RoomModerationPort](probe)
		_, hasPublishing := provider.As[provider.PublishingPort](probe)
		_, hasEngagement := provider.As[provider.EngagementPort](probe)
		_, hasMedia := provider.As[provider.MediaPort](probe)
		_, hasAnalytics := provider.As[provider.AnalyticsPort](probe)
		_, hasWebhook := provider.As[provider.WebhookInboundPort](probe)
		_, hasProfile := provider.As[provider.ProfilePort](probe)
		_, hasConversation := provider.As[provider.ConversationPort](probe)
		_, hasFeed := provider.As[provider.FeedPort](probe)
		_, hasCollection := provider.As[provider.CollectionPort](probe)
		_, hasPayment := provider.As[provider.PaymentPort](probe)
		cleanupProbe()

		eng, err := engine.New(engine.Options{SecretBox: security.NewPlaintextBox(),
			Store: newTCKStore(),
			Now:   opts.Now,
		})
		if err != nil {
			t.Fatalf("engine.New: %v", err)
		}
		defer func() {
			shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = eng.Shutdown(shutCtx)
		}()

		if _, err := eng.RegisterProvider(nil, opts.Factory); err != nil {
			t.Fatalf("RegisterProvider: %v", err)
		}

		acc, err := eng.CreateAccount(ctx, engine.CreateAccountRequest{
			AccountID:    opts.AccountConfig.AccountID,
			ProviderID:   desc.Type,
			DisplayName:  opts.AccountConfig.DisplayName,
			WriteEnabled: true,
			Config:       opts.AccountConfig.Config,
		})
		if err != nil {
			t.Fatalf("CreateAccount: %v", err)
		}
		acc, err = eng.StartAccount(ctx, acc.AccountID)
		if err != nil {
			t.Fatalf("StartAccount: %v", err)
		}

		// If the provider starts in auth_required and implements AuthPort, complete auth first
		// so engine dispatches reach requirePort rather than returning ErrAuthRequired.
		if acc.Status == domain.AccountStatusAuthRequired && hasAuth {
			if ch, err := eng.StartAuth(ctx, acc.AccountID, provider.StartAuthRequest{Method: opts.AuthMethod}); err == nil {
				_, _ = eng.SubmitAuth(ctx, acc.AccountID, domain.AuthSubmission{
					SessionID: ch.SessionID,
					Kind:      ch.Kind,
					Code:      opts.AuthCode,
				})
			}
		}

		assertUnsupported := func(portName string, callErr error) {
			t.Helper()
			if !errors.Is(callErr, domain.ErrUnsupportedCapability) {
				t.Errorf("unimplemented %s returned %v, want domain.ErrUnsupportedCapability", portName, callErr)
				return
			}
			de, ok := domain.AsDomainError(callErr)
			if !ok || strings.TrimSpace(de.Remediation) == "" {
				t.Errorf("unimplemented %s ErrUnsupportedCapability must include non-empty Remediation, got %+v", portName, de)
			}
		}

		if !hasAuth {
			_, err := eng.StartAuth(ctx, acc.AccountID, provider.StartAuthRequest{})
			assertUnsupported("AuthPort", err)
		}
		if !hasMessaging {
			_, err := eng.SendMessage(ctx, acc.AccountID, provider.SendMessageRequest{
				TargetID: "target-tck",
				Kind:     domain.MessageKindText,
				Text:     "hello",
			})
			assertUnsupported("MessagingPort", err)
		}
		if !hasDirectory {
			_, err := eng.ListTargets(ctx, acc.AccountID, provider.ListTargetsRequest{})
			assertUnsupported("DirectoryPort", err)
		}
		if !hasRoomMod {
			_, err := eng.GetRoom(ctx, acc.AccountID, "room-tck")
			assertUnsupported("RoomModerationPort", err)
		}
		if !hasPublishing {
			_, err := eng.PublishContent(ctx, acc.AccountID, provider.PublishContentRequest{
				Kind: domain.ContentKindPost,
				Body: "hello",
			})
			assertUnsupported("PublishingPort", err)
		}
		if !hasEngagement {
			_, err := eng.ListComments(ctx, acc.AccountID, provider.ListCommentsRequest{ContentID: "c1"})
			assertUnsupported("EngagementPort", err)
		}
		if !hasMedia {
			_, err := eng.UploadMedia(ctx, acc.AccountID, provider.UploadMediaRequest{
				Ref: domain.MediaRef{InlineBytes: []byte("abc"), MimeType: "text/plain"},
			})
			assertUnsupported("MediaPort", err)
		}
		if !hasAnalytics {
			_, err := eng.GetAccountMetrics(ctx, acc.AccountID, provider.GetAccountMetricsRequest{})
			assertUnsupported("AnalyticsPort", err)
		}
		if !hasWebhook {
			if _, mounted := eng.Webhooks().Lookup(desc.Type, acc.AccountID); mounted {
				t.Errorf("provider without WebhookInboundPort must not mount a webhook route")
			}
		}
		if !hasProfile {
			_, err := eng.GetOwnProfile(ctx, acc.AccountID, provider.GetOwnProfileRequest{})
			assertUnsupported("ProfilePort", err)
		}
		if !hasConversation {
			_, err := eng.SearchMessages(ctx, acc.AccountID, provider.SearchMessagesRequest{Query: "hello"})
			assertUnsupported("ConversationPort", err)
		}
		if !hasFeed {
			_, err := eng.ListFeed(ctx, acc.AccountID, provider.ListFeedRequest{})
			assertUnsupported("FeedPort", err)
		}
		if !hasCollection {
			_, err := eng.ListCollections(ctx, acc.AccountID, provider.ListCollectionsRequest{})
			assertUnsupported("CollectionPort", err)
		}
		if !hasPayment {
			_, err := eng.ListPayments(ctx, acc.AccountID, provider.ListPaymentsRequest{})
			assertUnsupported("PaymentPort", err)
		}
	})

	t.Run("GracefulStopDrain", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		eng, err := engine.New(engine.Options{SecretBox: security.NewPlaintextBox(),
			Store:        newTCKStore(),
			Now:          opts.Now,
			DrainTimeout: 2 * time.Second,
		})
		if err != nil {
			t.Fatalf("engine.New: %v", err)
		}
		if _, err := eng.RegisterProvider(nil, opts.Factory); err != nil {
			t.Fatalf("RegisterProvider: %v", err)
		}
		acc, err := eng.CreateAccount(ctx, engine.CreateAccountRequest{
			AccountID:    opts.AccountConfig.AccountID + "-drain",
			ProviderID:   opts.Factory.Descriptor().Type,
			WriteEnabled: true,
			Config:       opts.AccountConfig.Config,
		})
		if err != nil {
			t.Fatalf("CreateAccount: %v", err)
		}
		if _, err := eng.StartAccount(ctx, acc.AccountID); err != nil {
			t.Fatalf("StartAccount: %v", err)
		}
		stopped, err := eng.StopAccount(ctx, acc.AccountID)
		if err != nil {
			t.Fatalf("StopAccount: %v", err)
		}
		if stopped.Status != domain.AccountStatusStopped {
			t.Fatalf("status after StopAccount = %q, want stopped", stopped.Status)
		}
		if err := eng.Shutdown(ctx); err != nil {
			t.Fatalf("engine.Shutdown: %v", err)
		}
	})

	t.Run("NoGoroutineLeaks", func(t *testing.T) {
		// Warm up one cycle so one-time runtime/reflect caches settle before baseline.
		{
			ctx := context.Background()
			drv, cleanup := opts.newDriver(t, ctx)
			_ = drv.Start(ctx)
			cleanup()
		}
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
		baseline := runtime.NumGoroutine()

		for i := 0; i < 3; i++ {
			ctx := context.Background()
			drv, cleanup := opts.newDriver(t, ctx)
			if err := drv.Start(ctx); err != nil {
				cleanup()
				t.Fatalf("Start iteration %d: %v", i, err)
			}
			_ = drv.Health(ctx)
			_ = drv.ResolveCapabilities(ctx)

			if authPort, ok := provider.As[provider.AuthPort](drv); ok {
				if ch, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: opts.AuthMethod}); err == nil {
					wCtx, wCancel := context.WithCancel(ctx)
					if stream, err := authPort.WatchAuth(wCtx, ch.SessionID); err == nil {
						select {
						case <-stream:
						case <-time.After(100 * time.Millisecond):
						}
					}
					wCancel()
				}
			}
			cleanup()
		}

		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			runtime.Gosched()
			if runtime.NumGoroutine() <= baseline {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		after := runtime.NumGoroutine()
		if after > baseline+1 {
			t.Fatalf("goroutine leak detected: baseline=%d after=%d", baseline, after)
		}
	})
}
