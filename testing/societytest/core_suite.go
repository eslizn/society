package societytest

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

type memSeekCloser struct {
	data []byte
	r    *bytes.Reader
}

func (m *memSeekCloser) reader() *bytes.Reader {
	if m.r == nil {
		m.r = bytes.NewReader(m.data)
	}
	return m.r
}
func (m *memSeekCloser) Read(p []byte) (int, error)           { return m.reader().Read(p) }
func (m *memSeekCloser) Seek(off int64, w int) (int64, error) { return m.reader().Seek(off, w) }
func (m *memSeekCloser) Close() error                         { return nil }

// RunCoreSuite validates Descriptor metadata, lifecycle Start/Stop, Health, and
// ResolveCapabilities invariants.
func RunCoreSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	t.Run("DescriptorValidation", func(t *testing.T) {
		desc := opts.Factory.Descriptor()
		if err := provider.ValidateProviderType(desc.Type); err != nil {
			t.Fatalf("invalid provider type %q: %v", desc.Type, err)
		}
		if desc.Platform == "" || desc.DisplayName == "" {
			t.Fatalf("descriptor missing Platform or DisplayName: %+v", desc)
		}
		if !desc.AccessChannel.Valid() {
			t.Fatalf("descriptor invalid AccessChannel %q", desc.AccessChannel)
		}
		if !desc.AccountKind.Valid() {
			t.Fatalf("descriptor invalid AccountKind %q", desc.AccountKind)
		}
		if desc.StaticCaps.Len() == 0 {
			t.Fatalf("descriptor StaticCaps must not be empty")
		}
	})

	t.Run("LifecycleAndCapabilities", func(t *testing.T) {
		ctx := context.Background()
		drv, cleanup := opts.newDriver(t, ctx)
		defer cleanup()

		stoppedRep := drv.ResolveCapabilities(ctx)
		if stoppedRep.ActiveCaps.Len() != 0 {
			t.Fatalf("stopped driver must have 0 active caps, got %v", stoppedRep.ActiveCaps.Slice())
		}
		if err := drv.Start(ctx); err != nil {
			t.Fatalf("Start failed: %v", err)
		}
		h := drv.Health(ctx)
		if !h.Status.Valid() {
			t.Fatalf("Health returned invalid status %q", h.Status)
		}
		if h.SessionTier != domain.SessionTierUnspecified && !h.SessionTier.Valid() {
			t.Fatalf("Health returned invalid SessionTier %q", h.SessionTier)
		}
		rep := drv.ResolveCapabilities(ctx)
		for _, c := range rep.ActiveCaps.Slice() {
			if !rep.StaticCaps.Has(c) {
				t.Fatalf("active cap %q is missing from StaticCaps", c)
			}
		}
		if err := drv.Stop(ctx); err != nil {
			t.Fatalf("Stop failed: %v", err)
		}
		if drv.Health(ctx).Status != domain.AccountStatusStopped {
			t.Fatalf("expected stopped status after Stop, got %q", drv.Health(ctx).Status)
		}
	})
}

// RunCapabilityParitySuite checks that every capability declared in StaticCaps
// is backed by the corresponding Go domain port interface.
func RunCapabilityParitySuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	ctx := context.Background()
	drv, cleanup := opts.newDriver(t, ctx)
	defer cleanup()

	desc := drv.Descriptor()
	check := func(capKey capability.Cap, ok bool, portName string) {
		if desc.StaticCaps.Has(capKey) && !ok {
			t.Errorf("StaticCaps declares %q but driver does not implement %s", capKey, portName)
		}
	}

	_, hasAuth := provider.As[provider.AuthPort](drv)
	_, hasEntity := provider.As[provider.EntityPort](drv)
	_, hasRelation := provider.As[provider.RelationPort](drv)
	_, hasRoom := provider.As[provider.RoomPort](drv)
	_, hasMessaging := provider.As[provider.MessagingPort](drv)
	_, hasContent := provider.As[provider.ContentPort](drv)
	_, hasRemoteDraft := provider.As[provider.RemoteDraftPort](drv)
	_, hasInteraction := provider.As[provider.InteractionPort](drv)
	_, hasCollection := provider.As[provider.CollectionPort](drv)
	_, hasTaxonomy := provider.As[provider.TaxonomyPort](drv)
	_, hasMedia := provider.As[provider.MediaPort](drv)
	_, hasInsight := provider.As[provider.InsightPort](drv)
	_, hasWebhook := provider.As[provider.WebhookInboundPort](drv)

	for _, c := range []capability.Cap{capability.AuthQR, capability.AuthCode, capability.AuthOAuth, capability.AuthTicket} {
		check(c, hasAuth, "AuthPort")
	}
	if !hasAuth && len(desc.AuthMethods) > 0 {
		t.Errorf("Descriptor.AuthMethods declared %d entries but driver does not implement AuthPort", len(desc.AuthMethods))
	}
	if hasAuth {
		if len(desc.AuthMethods) == 0 {
			t.Errorf("driver implements AuthPort but Descriptor.AuthMethods is empty")
		}
		seen := make(map[domain.AuthMethod]bool, len(desc.AuthMethods))
		defaults := 0
		for _, spec := range desc.AuthMethods {
			if !spec.Method.Valid() {
				t.Errorf("Descriptor.AuthMethods contains invalid method %q", spec.Method)
				continue
			}
			if seen[spec.Method] {
				t.Errorf("Descriptor.AuthMethods contains duplicate method %q", spec.Method)
				continue
			}
			seen[spec.Method] = true
			if spec.Default {
				defaults++
			}
			capKey, ok := provider.CapForAuthMethod(spec.Method)
			if !ok || !desc.StaticCaps.Has(capKey) {
				t.Errorf("Descriptor.AuthMethods declares %q but StaticCaps is missing %q", spec.Method, capKey)
			}
		}
		for _, c := range []capability.Cap{capability.AuthQR, capability.AuthCode, capability.AuthOAuth, capability.AuthTicket} {
			if desc.StaticCaps.Has(c) {
				found := false
				for m := range seen {
					if m.Capability() == c {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("StaticCaps declares %q but Descriptor.AuthMethods omits corresponding method", c)
				}
			}
		}
		if len(desc.AuthMethods) > 0 && defaults != 1 {
			t.Errorf("Descriptor.AuthMethods must mark exactly one Default=true entry, got %d", defaults)
		}
	}
	for _, c := range []capability.Cap{
		capability.EntityReadSelf, capability.EntityReadUser, capability.EntityReadConversation,
		capability.EntityReadRoom, capability.EntityReadOfficialAccount, capability.EntityReadShop,
		capability.EntityReadSymbol, capability.EntityReadWork, capability.EntityQRSelf, capability.EntityQRRoom, capability.EntitySync,
		capability.EntityWriteSelf, capability.EntityWriteUser, capability.EntityWriteConversation, capability.EntityWriteRoom,
	} {
		check(c, hasEntity, "EntityPort")
	}
	for _, c := range []capability.Cap{
		capability.RelationReadFollow, capability.RelationReadFriend, capability.RelationReadBlock,
		capability.RelationActUser, capability.RelationActOfficialAccount, capability.RelationActShop,
		capability.RelationActSymbol, capability.RelationActFriend,
	} {
		check(c, hasRelation, "RelationPort")
	}
	for _, c := range []capability.Cap{
		capability.RoomMembersRead, capability.RoomCreate, capability.RoomLeave,
		capability.RoomMembersAdd, capability.RoomMembersRemove, capability.RoomModerate,
	} {
		check(c, hasRoom, "RoomPort")
	}
	for _, c := range []capability.Cap{
		capability.MessagingHistory, capability.MessagingSearch, capability.MessagingMarkRead,
		capability.MessagingTyping, capability.MessagingSend, capability.MessagingEdit, capability.MessagingForward,
	} {
		check(c, hasMessaging, "MessagingPort")
	}
	for _, c := range []capability.Cap{
		capability.ContentRead, capability.ContentSearch, capability.CommentRead,
		capability.PublishText, capability.PublishImage, capability.PublishGallery, capability.PublishVideo,
		capability.PublishArticleHTML, capability.PublishReviewShop, capability.PublishRemoteSchedule, capability.CommentWrite,
	} {
		check(c, hasContent, "ContentPort")
	}
	check(capability.PublishRemoteDraft, hasRemoteDraft, "RemoteDraftPort")
	for _, c := range []capability.Cap{
		capability.ReactMessage, capability.ReactPublication, capability.ReactComment,
		capability.PinConversation, capability.PinMessage, capability.PinPublication, capability.PinComment,
		capability.DeleteMessage, capability.DeletePublication, capability.DeleteComment, capability.DeleteCollection,
	} {
		check(c, hasInteraction, "InteractionPort")
	}
	for _, c := range []capability.Cap{capability.CollectionRead, capability.CollectionBookmark, capability.CollectionNote} {
		check(c, hasCollection, "CollectionPort")
	}
	for _, c := range []capability.Cap{capability.TagRead, capability.TagManage, capability.TagAssign} {
		check(c, hasTaxonomy, "TaxonomyPort")
	}
	for _, c := range []capability.Cap{capability.MediaUpload, capability.MediaDownload} {
		check(c, hasMedia, "MediaPort")
	}
	for _, c := range []capability.Cap{capability.InsightMetricsAccount, capability.InsightMetricsContent, capability.InsightMetricsEntity, capability.InsightArticleExtract} {
		check(c, hasInsight, "InsightPort")
	}
	check(capability.WebhookInbound, hasWebhook, "WebhookInboundPort")
	_ = io.EOF
}
