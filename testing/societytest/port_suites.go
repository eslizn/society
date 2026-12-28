package societytest

import (
	"context"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

func startDriverOnline(t *testing.T, ctx context.Context, opts TCKOptions) (provider.AccountDriver, func()) {
	t.Helper()
	drv, cleanup := opts.newDriver(t, ctx)
	if err := drv.Start(ctx); err != nil {
		cleanup()
		t.Fatalf("driver.Start: %v", err)
	}
	if drv.Health(ctx).Status == domain.AccountStatusAuthRequired {
		if authPort, ok := provider.As[provider.AuthPort](drv); ok {
			ch, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: opts.AuthMethod})
			if err != nil {
				cleanup()
				t.Fatalf("StartAuth to bring account online: %v", err)
			}
			if _, err := authPort.SubmitAuth(ctx, domain.AuthSubmission{
				SessionID: ch.SessionID,
				Kind:      ch.Kind,
				Code:      opts.AuthCode,
			}); err != nil {
				cleanup()
				t.Fatalf("SubmitAuth to bring account online: %v", err)
			}
		}
	}
	return drv, cleanup
}

// -----------------------------------------------------------------------------
// 1. AuthSuite
// -----------------------------------------------------------------------------

func RunAuthSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx := context.Background()
	drv, cleanup := opts.newDriver(t, ctx)
	defer cleanup()

	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	port, ok := provider.As[provider.AuthPort](drv)
	if !ok {
		t.Fatalf("driver does not implement AuthPort")
	}

	method := opts.AuthMethod
	if method == "" {
		rep := drv.ResolveCapabilities(ctx)
		switch {
		case rep.Has(capability.AuthQR):
			method = "qr"
		case rep.Has(capability.AuthCode):
			method = "code"
		case rep.Has(capability.AuthOAuth):
			method = "oauth"
		}
	}

	ch, err := port.StartAuth(ctx, provider.StartAuthRequest{Method: method})
	if err != nil {
		t.Fatalf("StartAuth(%q): %v", method, err)
	}
	if ch.SessionID == "" || !ch.Kind.Valid() {
		t.Fatalf("StartAuth returned invalid challenge: %+v", ch)
	}

	watchCtx, cancelWatch := context.WithTimeout(ctx, 2*time.Second)
	defer cancelWatch()
	stream, err := port.WatchAuth(watchCtx, ch.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	select {
	case initial, ok := <-stream:
		if !ok || initial.SessionID != ch.SessionID {
			t.Fatalf("WatchAuth initial frame = %+v, ok=%v", initial, ok)
		}
	case <-watchCtx.Done():
		t.Fatalf("timed out waiting for initial WatchAuth challenge")
	}

	submitted, err := port.SubmitAuth(ctx, domain.AuthSubmission{
		AccountID:   opts.AccountConfig.AccountID,
		SessionID:   ch.SessionID,
		ChallengeID: ch.ChallengeID,
		Kind:        ch.Kind,
		Code:        opts.AuthCode,
	})
	if err != nil {
		t.Fatalf("SubmitAuth: %v", err)
	}
	if !submitted.Kind.Valid() {
		t.Fatalf("SubmitAuth returned invalid kind: %+v", submitted)
	}

	if !opts.SkipLogout {
		if err := port.Logout(ctx); err != nil {
			t.Fatalf("Logout: %v", err)
		}
	}
}

// -----------------------------------------------------------------------------
// 2. MessagingSuite
// -----------------------------------------------------------------------------

func RunMessagingSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx := context.Background()
	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.MessagingPort](drv)
	if !ok {
		t.Fatalf("driver does not implement MessagingPort")
	}
	rep := drv.ResolveCapabilities(ctx)

	targetID := opts.TargetID
	secondTargetID := opts.SecondTargetID
	if targetID == "" {
		if dir, hasDir := provider.As[provider.DirectoryPort](drv); hasDir {
			if res, err := dir.ListTargets(ctx, provider.ListTargetsRequest{PageSize: 5}); err == nil && len(res.Targets) > 0 {
				targetID = res.Targets[0].TargetID
				if secondTargetID == "" && len(res.Targets) > 1 {
					secondTargetID = res.Targets[1].TargetID
				}
			}
		}
	}
	if targetID == "" {
		targetID = "target-tck-1"
	}
	if secondTargetID == "" {
		secondTargetID = "target-tck-2"
	}

	var sent domain.Message
	if rep.Has(capability.MessagingSend) {
		var err error
		sent, err = port.SendMessage(ctx, provider.SendMessageRequest{
			TargetID: targetID,
			Kind:     domain.MessageKindText,
			Text:     "hello from society TCK",
		})
		if err != nil {
			t.Fatalf("SendMessage: %v", err)
		}
		if sent.MessageID == "" || sent.TargetID != targetID {
			t.Fatalf("SendMessage invalid result: %+v", sent)
		}
	}

	if rep.Has(capability.MessagingReply) && sent.MessageID != "" {
		reply, err := port.ReplyMessage(ctx, provider.ReplyMessageRequest{
			TargetID:         targetID,
			ReplyToMessageID: sent.MessageID,
			Kind:             domain.MessageKindText,
			Text:             "tck reply",
		})
		if err != nil {
			t.Fatalf("ReplyMessage: %v", err)
		}
		if reply.MessageID == "" || reply.ReplyToMessageID != sent.MessageID {
			t.Fatalf("ReplyMessage invalid result: %+v", reply)
		}
	}

	if rep.Has(capability.MessagingEdit) && sent.MessageID != "" {
		edited, err := port.EditMessage(ctx, provider.EditMessageRequest{
			TargetID:  targetID,
			MessageID: sent.MessageID,
			Text:      "edited by society TCK",
		})
		if err != nil {
			t.Fatalf("EditMessage: %v", err)
		}
		if !edited.IsEdited || edited.Text != "edited by society TCK" {
			t.Fatalf("EditMessage invalid result: %+v", edited)
		}
	}

	if rep.Has(capability.MessagingHistory) {
		hist, err := port.ListMessages(ctx, provider.ListMessagesRequest{
			TargetID: targetID,
			PageSize: 20,
		})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		if sent.MessageID != "" && len(hist.Messages) == 0 {
			t.Fatalf("ListMessages expected at least 1 message after SendMessage")
		}
	}

	if rep.Has(capability.MessagingMarkRead) {
		if err := port.MarkRead(ctx, provider.MarkReadRequest{
			TargetID:      targetID,
			UpToMessageID: sent.MessageID,
		}); err != nil {
			t.Fatalf("MarkRead: %v", err)
		}
	}

	if rep.Has(capability.MessagingForward) && sent.MessageID != "" {
		fwds, err := port.ForwardMessage(ctx, provider.ForwardMessageRequest{
			SourceTargetID:       targetID,
			MessageID:            sent.MessageID,
			DestinationTargetIDs: []string{secondTargetID},
			Comment:              "fyi",
		})
		if err != nil {
			t.Fatalf("ForwardMessage: %v", err)
		}
		if len(fwds) != 1 || fwds[0].TargetID != secondTargetID {
			t.Fatalf("ForwardMessage invalid result: %+v", fwds)
		}
	}

	if rep.Has(capability.MessagingRecall) && sent.MessageID != "" {
		if err := port.RecallMessage(ctx, provider.RecallMessageRequest{
			TargetID:  targetID,
			MessageID: sent.MessageID,
		}); err != nil {
			t.Fatalf("RecallMessage: %v", err)
		}
	}
}
