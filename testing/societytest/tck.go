// Package societytest provides the reusable Technology Compatibility Kit (TCK)
// verifying Society AccountDrivers across CoreSuite, CapabilityParitySuite, and
// all 13 polymorphic domain PortSuites.
package societytest

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/storage/memory"
)

// TCKOptions configures RunProviderTCK for any Society ProviderFactory.
type TCKOptions struct {
	Factory       provider.ProviderFactory
	AccountConfig provider.AccountConfig
	Now           func() time.Time

	TargetSubject domain.SubjectRef
	RoomSubject   domain.SubjectRef
	UserSubject   domain.SubjectRef
	ContentSubj   domain.SubjectRef
	ShopSubject   domain.SubjectRef
	SymbolSubject domain.SubjectRef
	WorkSubject   domain.SubjectRef
	MessageID     string

	AuthMethod            domain.AuthMethod
	AuthCode              string
	SkipLogout            bool
	SkipDeleteRemoteDraft bool

	WebhookSecret      string
	WebhookRequest     *provider.WebhookRequest
	ExpectWebhookEvent bool

	SkipPortSuites []string
}

func (o TCKOptions) normalized() TCKOptions {
	out := o
	if out.Now == nil {
		out.Now = time.Now
	}
	if out.Factory != nil {
		desc := out.Factory.Descriptor()
		if out.AccountConfig.AccountID == "" {
			out.AccountConfig.AccountID = "tck-account-1"
		}
		if out.AccountConfig.ProviderType == "" {
			out.AccountConfig.ProviderType = desc.Type
		}
		if out.AccountConfig.Platform == "" {
			out.AccountConfig.Platform = desc.Platform
		}
		if out.AccountConfig.DisplayName == "" {
			out.AccountConfig.DisplayName = "TCK Account"
		}
		out.AccountConfig.WriteEnabled = true
	}
	if out.AuthCode == "" {
		out.AuthCode = "123456"
	}
	return out
}

func (o TCKOptions) shouldSkipSuite(name string) bool {
	return slices.Contains(o.SkipPortSuites, name)
}

func (o TCKOptions) newDriver(t *testing.T, _ context.Context) (provider.AccountDriver, func()) {
	t.Helper()
	sc := scope.NewRoot("tck:" + o.AccountConfig.AccountID)
	store := memory.New(memory.WithClock(o.Now))
	desc := o.Factory.Descriptor()
	host := provider.HostServices{
		Scope:  sc,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:    o.Now,
		EmitEvent: func(context.Context, domain.EventEnvelope) error {
			return nil
		},
		OpenMedia: func(mCtx context.Context, ref domain.MediaRef) (domain.ReadSeekCloser, domain.BlobMeta, error) {
			if ref.State() == domain.MediaRefStateBlob {
				return store.OpenBlob(mCtx, ref.BlobSHA256)
			}
			if ref.State() == domain.MediaRefStateInline {
				return &memSeekCloser{data: ref.InlineBytes}, domain.BlobMeta{MimeType: ref.MimeType, Filename: ref.Filename, SizeBytes: int64(len(ref.InlineBytes))}, nil
			}
			data, meta, err := providerkit.FetchSafeURL(mCtx, nil, ref.RemoteURL, desc.MediaPolicy.MaxUploadBytes)
			if err != nil {
				return nil, domain.BlobMeta{}, err
			}
			return &memSeekCloser{data: data}, meta, nil
		},
		StoreBlobStream: func(bCtx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, error) {
			stored, _, err := store.PutBlobStream(bCtx, meta, r)
			return stored, err
		},
		PersistSessionConfig:      func(context.Context, map[string]any, []string) error { return nil },
		NotifyCapabilitiesChanged: func() {},
	}
	drv, err := o.Factory.NewDriver(context.Background(), o.AccountConfig, host)
	if err != nil {
		sc.Close()
		t.Fatalf("Factory.NewDriver failed: %v", err)
	}
	cleanup := func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = drv.Stop(stopCtx)
		sc.Close()
	}
	return drv, cleanup
}

// RunProviderTCK executes CoreSuite, CapabilityParitySuite, and every optional
// domain PortSuite supported by opts.Factory.
func RunProviderTCK(t *testing.T, opts TCKOptions) {
	t.Helper()
	if opts.Factory == nil {
		t.Fatal("societytest.RunProviderTCK requires non-nil opts.Factory")
	}
	opts = opts.normalized()

	t.Run("CoreSuite", func(t *testing.T) { RunCoreSuite(t, opts) })
	t.Run("CapabilityParitySuite", func(t *testing.T) { RunCapabilityParitySuite(t, opts) })

	probe, cleanup := opts.newDriver(t, context.Background())
	_, hasAuth := provider.As[provider.AuthPort](probe)
	_, hasEntity := provider.As[provider.EntityPort](probe)
	_, hasRelation := provider.As[provider.RelationPort](probe)
	_, hasRoom := provider.As[provider.RoomPort](probe)
	_, hasMessaging := provider.As[provider.MessagingPort](probe)
	_, hasContent := provider.As[provider.ContentPort](probe)
	_, hasRemoteDraft := provider.As[provider.RemoteDraftPort](probe)
	_, hasInteraction := provider.As[provider.InteractionPort](probe)
	_, hasCollection := provider.As[provider.CollectionPort](probe)
	_, hasTaxonomy := provider.As[provider.TaxonomyPort](probe)
	_, hasMedia := provider.As[provider.MediaPort](probe)
	_, hasInsight := provider.As[provider.InsightPort](probe)
	_, hasWebhook := provider.As[provider.WebhookInboundPort](probe)
	cleanup()

	suites := []struct {
		name      string
		supported bool
		run       func(*testing.T, TCKOptions)
	}{
		{"AuthSuite", hasAuth, RunAuthSuite},
		{"EntitySuite", hasEntity, RunEntitySuite},
		{"RelationSuite", hasRelation, RunRelationSuite},
		{"RoomSuite", hasRoom, RunRoomSuite},
		{"MessagingSuite", hasMessaging, RunMessagingSuite},
		{"ContentSuite", hasContent, RunContentSuite},
		{"RemoteDraftSuite", hasRemoteDraft, RunRemoteDraftSuite},
		{"InteractionSuite", hasInteraction, RunInteractionSuite},
		{"CollectionSuite", hasCollection, RunCollectionSuite},
		{"TaxonomySuite", hasTaxonomy, RunTaxonomySuite},
		{"MediaSuite", hasMedia, RunMediaSuite},
		{"InsightSuite", hasInsight, RunInsightSuite},
		{"WebhookInboundSuite", hasWebhook, RunWebhookInboundSuite},
	}
	for _, s := range suites {
		if !s.supported || opts.shouldSkipSuite(s.name) {
			continue
		}
		t.Run(s.name, func(t *testing.T) { s.run(t, opts) })
	}
}
