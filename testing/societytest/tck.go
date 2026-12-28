package societytest

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
)

// TCKOptions configures RunProviderTCK for any Society v2 ProviderFactory.
type TCKOptions struct {
	// Factory is the required ProviderFactory under test.
	Factory provider.ProviderFactory

	// AccountConfig supplies decrypted account settings for constructing test
	// drivers. Missing fields (AccountID, ProviderType, Platform) are defaulted
	// from Factory.Descriptor().
	AccountConfig provider.AccountConfig

	// Now overrides the clock injected into HostServices and core/engine (defaults to time.Now).
	Now func() time.Time

	// Optional fixture IDs for port suites (sensible defaults / auto-discovery apply).
	TargetID       string
	SecondTargetID string
	ContactID      string
	RoomID         string
	ContentID      string

	// Optional AuthSuite overrides.
	AuthMethod string
	AuthCode   string
	SkipLogout bool

	// Optional WebhookInboundSuite overrides.
	WebhookSecret      string
	WebhookRequest     *provider.WebhookRequest
	ExpectWebhookEvent bool

	// SkipPortSuites lists optional suite names to skip (e.g. "AuthSuite").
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

func (o TCKOptions) newDriver(t *testing.T, ctx context.Context) (provider.AccountDriver, func()) {
	t.Helper()
	sc := scope.NewRoot("tck:" + o.AccountConfig.AccountID)
	store := newTCKStore()
	host := provider.HostServices{
		Scope:  sc,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:    o.Now,
		EmitEvent: func(context.Context, domain.EventEnvelope) error {
			return nil
		},
		ResolveBlob: func(bCtx context.Context, sha256 string) ([]byte, domain.BlobMeta, error) {
			rc, meta, err := store.GetBlob(bCtx, sha256)
			if err != nil {
				return nil, domain.BlobMeta{}, err
			}
			defer rc.Close()
			data, err := io.ReadAll(rc)
			return data, meta, err
		},
		StoreBlob: func(bCtx context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, error) {
			stored, _, err := store.PutBlob(bCtx, meta, data)
			return stored, err
		},
	}

	drv, err := o.Factory.NewDriver(ctx, o.AccountConfig, host)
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

// RunProviderTCK executes the mandatory CoreSuite and automatically discovers
// and executes every matching optional PortSuite supported by opts.Factory.
func RunProviderTCK(t *testing.T, opts TCKOptions) {
	t.Helper()
	if opts.Factory == nil {
		t.Fatal("societytest.RunProviderTCK requires non-nil opts.Factory")
	}
	opts = opts.normalized()

	t.Run("CoreSuite", func(t *testing.T) {
		RunCoreSuite(t, opts)
	})

	// Probe driver once to discover which of the 14 optional ports are implemented.
	probeCtx := context.Background()
	probe, cleanupProbe := opts.newDriver(t, probeCtx)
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

	type suiteEntry struct {
		name      string
		supported bool
		run       func(*testing.T, TCKOptions)
	}
	suites := []suiteEntry{
		{"AuthSuite", hasAuth, RunAuthSuite},
		{"MessagingSuite", hasMessaging, RunMessagingSuite},
		{"DirectorySuite", hasDirectory, RunDirectorySuite},
		{"RoomModerationSuite", hasRoomMod, RunRoomModerationSuite},
		{"PublishingSuite", hasPublishing, RunPublishingSuite},
		{"EngagementSuite", hasEngagement, RunEngagementSuite},
		{"MediaSuite", hasMedia, RunMediaSuite},
		{"AnalyticsSuite", hasAnalytics, RunAnalyticsSuite},
		{"WebhookInboundSuite", hasWebhook, RunWebhookInboundSuite},
		{"ProfileSuite", hasProfile, RunProfileSuite},
		{"ConversationSuite", hasConversation, RunConversationSuite},
		{"FeedSuite", hasFeed, RunFeedSuite},
		{"CollectionSuite", hasCollection, RunCollectionSuite},
		{"PaymentSuite", hasPayment, RunPaymentSuite},
	}

	for _, s := range suites {
		if !s.supported || opts.shouldSkipSuite(s.name) {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			s.run(t, opts)
		})
	}
}
