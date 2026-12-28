package societytest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 7. MediaSuite
// -----------------------------------------------------------------------------

func RunMediaSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx := context.Background()
	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.MediaPort](drv)
	if !ok {
		t.Fatalf("driver does not implement MediaPort")
	}
	rep := drv.ResolveCapabilities(ctx)

	payload := []byte("society-v2-tck-media-payload")
	var uploaded domain.MediaRef
	if rep.Has(capability.MediaUpload) {
		var err error
		uploaded, err = port.UploadMedia(ctx, provider.UploadMediaRequest{
			Ref: domain.MediaRef{
				InlineBytes: payload,
				MimeType:    "text/plain",
				Filename:    "tck.txt",
			},
			Purpose: "message",
		})
		if err != nil {
			t.Fatalf("UploadMedia: %v", err)
		}
		if err := uploaded.Validate(); err != nil {
			t.Fatalf("UploadMedia returned invalid MediaRef: %v", err)
		}
	}

	if rep.Has(capability.MediaDownload) && uploaded.State() != domain.MediaRefStateEmpty {
		resolved, err := port.ResolveMediaRef(ctx, uploaded)
		if err != nil {
			t.Fatalf("ResolveMediaRef: %v", err)
		}
		if err := resolved.Validate(); err != nil {
			t.Fatalf("ResolveMediaRef invalid ref: %v", err)
		}

		rc, meta, err := port.DownloadMedia(ctx, uploaded)
		if err != nil {
			t.Fatalf("DownloadMedia: %v", err)
		}
		defer rc.Close()
		got, err := io.ReadAll(rc)
		if err != nil {
			t.Fatalf("read DownloadMedia stream: %v", err)
		}
		if string(got) != string(payload) {
			t.Fatalf("DownloadMedia payload = %q, want %q", got, payload)
		}
		if meta.SizeBytes != int64(len(payload)) {
			t.Fatalf("DownloadMedia meta.SizeBytes = %d, want %d", meta.SizeBytes, len(payload))
		}
	}
}

// -----------------------------------------------------------------------------
// 8. AnalyticsSuite
// -----------------------------------------------------------------------------

func RunAnalyticsSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx := context.Background()
	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.AnalyticsPort](drv)
	if !ok {
		t.Fatalf("driver does not implement AnalyticsPort")
	}
	rep := drv.ResolveCapabilities(ctx)

	if rep.Has(capability.AnalyticsAccount) {
		snap, err := port.GetAccountMetrics(ctx, provider.GetAccountMetricsRequest{})
		if err != nil {
			t.Fatalf("GetAccountMetrics: %v", err)
		}
		if snap.AccountID == "" || (len(snap.Counters) == 0 && len(snap.Series) == 0) {
			t.Fatalf("GetAccountMetrics returned empty snapshot: %+v", snap)
		}
	}

	if rep.Has(capability.AnalyticsContent) {
		contentID := opts.ContentID
		if contentID == "" {
			contentID = "content-tck-1"
		}
		snap, err := port.GetContentMetrics(ctx, provider.GetContentMetricsRequest{ContentID: contentID})
		if err != nil {
			t.Fatalf("GetContentMetrics: %v", err)
		}
		if snap.SubjectID != contentID {
			t.Fatalf("GetContentMetrics SubjectID = %q, want %q", snap.SubjectID, contentID)
		}
	}
}

// -----------------------------------------------------------------------------
// 9. WebhookInboundSuite
// -----------------------------------------------------------------------------

func RunWebhookInboundSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx := context.Background()
	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.WebhookInboundPort](drv)
	if !ok {
		t.Fatalf("driver does not implement WebhookInboundPort")
	}

	spec := port.WebhookSpec()
	if len(spec.Methods) == 0 {
		t.Fatalf("WebhookSpec().Methods must not be empty")
	}

	var req provider.WebhookRequest
	if opts.WebhookRequest != nil {
		req = *opts.WebhookRequest
	} else {
		body, _ := json.Marshal(map[string]any{
			"target_id":   "target-alice",
			"sender_id":   "webhook-tck",
			"sender_name": "TCK Webhook",
			"text":        "hello via webhook",
		})
		headers := make(http.Header)
		headers.Set("Content-Type", "application/json")
		if spec.VerifyHeader != "" && opts.WebhookSecret != "" {
			headers.Set(spec.VerifyHeader, opts.WebhookSecret)
		}
		req = provider.WebhookRequest{
			Method:  http.MethodPost,
			Path:    "/webhooks/" + opts.Factory.Descriptor().Type + "/" + opts.AccountConfig.AccountID,
			Headers: headers,
			Body:    body,
		}
	}

	resp, err := port.HandleWebhook(ctx, req)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Fatalf("HandleWebhook status = %d, want 2xx", resp.StatusCode)
	}

	if opts.ExpectWebhookEvent {
		evCh := drv.Events()
		if evCh == nil {
			t.Fatalf("driver Events() channel is nil when ExpectWebhookEvent is true")
		}
		select {
		case ev := <-evCh:
			if ev.Topic == "" {
				t.Fatalf("webhook emitted EventEnvelope with empty Topic: %+v", ev)
			}
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for inbound event emitted by HandleWebhook")
		}
	}
}
