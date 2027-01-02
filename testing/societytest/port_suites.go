package societytest

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

func startTCKDriver(t *testing.T, opts TCKOptions) (provider.AccountDriver, capability.Report, func()) {
	t.Helper()
	ctx := context.Background()
	drv, cleanup := opts.newDriver(t, ctx)
	if err := drv.Start(ctx); err != nil {
		cleanup()
		t.Fatalf("Start failed: %v", err)
	}
	return drv, drv.ResolveCapabilities(ctx), cleanup
}

func assertNotUnsupported(t *testing.T, capKey capability.Cap, op string, err error) {
	t.Helper()
	if err != nil && errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("capability %q is active, but %s returned ErrUnsupportedCapability: %v", capKey, op, err)
	}
}

func RunAuthSuite(t *testing.T, opts TCKOptions) {
	drv, rep, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.AuthPort](drv)
	if !rep.HasAny(capability.AuthQR, capability.AuthCode, capability.AuthOAuth, capability.AuthTicket) {
		return
	}
	ctx := context.Background()
	if _, err := port.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethod("unsupported_method")}); err == nil {
		t.Fatal("StartAuth accepted unsupported auth method")
	} else if !errors.Is(err, domain.ErrUnsupportedCapability) && !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("StartAuth(unsupported_method) unexpected error: %v", err)
	}
	ch, err := port.StartAuth(ctx, provider.StartAuthRequest{Method: opts.AuthMethod})
	if err != nil {
		if opts.AuthMethod != domain.AuthMethodAuto {
			if capKey, ok := provider.CapForAuthMethod(opts.AuthMethod); ok {
				assertNotUnsupported(t, capKey, "StartAuth", err)
			}
		} else {
			assertNotUnsupported(t, capability.AuthQR, "StartAuth", err)
		}
		return
	}
	if ch.SessionID == "" {
		t.Fatal("StartAuth returned empty SessionID")
	}
	if !ch.Method.Valid() {
		t.Fatalf("StartAuth returned invalid Method %q", ch.Method)
	}
	if ch.Kind == domain.AuthStepKindQRCode {
		if len(ch.QRCodePNG) < 8 || string(ch.QRCodePNG[:8]) != "\x89PNG\r\n\x1a\n" {
			t.Fatalf("StartAuth QR challenge missing valid PNG image (len=%d)", len(ch.QRCodePNG))
		}
	}
	if _, err := port.GetAuth(ctx, ch.SessionID); err != nil {
		t.Fatalf("GetAuth(%q) failed: %v", ch.SessionID, err)
	}
	wCtx, wCancel := context.WithCancel(ctx)
	wCh, err := port.WatchAuth(wCtx, ch.SessionID)
	if err != nil {
		wCancel()
		t.Fatalf("WatchAuth(%q) failed: %v", ch.SessionID, err)
	}
	wCancel()
	for range wCh {
	}
	if !ch.Kind.IsTerminal() {
		if err := port.CancelAuth(ctx, ch.SessionID); err != nil {
			t.Fatalf("CancelAuth(%q) failed: %v", ch.SessionID, err)
		}
	}
	if !opts.SkipLogout {
		if err := port.Logout(ctx); err != nil && !errors.Is(err, domain.ErrAuthRequired) {
			t.Fatalf("Logout unexpected error: %v", err)
		}
	}
}

func RunEntitySuite(t *testing.T, opts TCKOptions) {
	drv, rep, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.EntityPort](drv)
	ctx := context.Background()
	if rep.Has(capability.EntityReadSelf) {
		_, err := port.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject(), IncludeQRCode: rep.Has(capability.EntityQRSelf)})
		assertNotUnsupported(t, capability.EntityReadSelf, "GetEntity(self)", err)
		_, err = port.ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSelf, PageSize: 5})
		assertNotUnsupported(t, capability.EntityReadSelf, "ListEntities(self)", err)
	}
	if rep.Has(capability.EntityReadUser) {
		_, err := port.ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectUser, PageSize: 5})
		assertNotUnsupported(t, capability.EntityReadUser, "ListEntities(user)", err)
	}
	if rep.Has(capability.EntityReadConversation) {
		_, err := port.ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectConversation, PageSize: 5})
		assertNotUnsupported(t, capability.EntityReadConversation, "ListEntities(conversation)", err)
		if !opts.TargetSubject.IsZero() {
			_, err = port.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.ConversationSubject(opts.TargetSubject.ID)})
			assertNotUnsupported(t, capability.EntityReadConversation, "GetEntity(conversation)", err)
		}
	}
	if rep.Has(capability.EntityReadRoom) && !opts.RoomSubject.IsZero() {
		_, err := port.GetEntity(ctx, provider.GetEntityRequest{Subject: opts.RoomSubject})
		assertNotUnsupported(t, capability.EntityReadRoom, "GetEntity(room)", err)
		_, err = port.ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectRoom, PageSize: 5})
		assertNotUnsupported(t, capability.EntityReadRoom, "ListEntities(room)", err)
	}
	if rep.Has(capability.EntityReadShop) && !opts.ShopSubject.IsZero() {
		_, err := port.GetEntity(ctx, provider.GetEntityRequest{Subject: opts.ShopSubject})
		assertNotUnsupported(t, capability.EntityReadShop, "GetEntity(shop)", err)
		_, err = port.ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectShop, Query: "shop", PageSize: 5})
		assertNotUnsupported(t, capability.EntityReadShop, "ListEntities(shop)", err)
	}
	if rep.Has(capability.EntityReadSymbol) && !opts.SymbolSubject.IsZero() {
		_, err := port.GetEntity(ctx, provider.GetEntityRequest{Subject: opts.SymbolSubject})
		assertNotUnsupported(t, capability.EntityReadSymbol, "GetEntity(symbol)", err)
		_, err = port.ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSymbol, Query: opts.SymbolSubject.ID, PageSize: 5})
		assertNotUnsupported(t, capability.EntityReadSymbol, "ListEntities(symbol)", err)
	}
	if rep.Has(capability.EntityReadWork) && !opts.WorkSubject.IsZero() {
		_, err := port.GetEntity(ctx, provider.GetEntityRequest{Subject: opts.WorkSubject})
		assertNotUnsupported(t, capability.EntityReadWork, "GetEntity(work)", err)
		_, err = port.ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectWork, PageSize: 5})
		assertNotUnsupported(t, capability.EntityReadWork, "ListEntities(work)", err)
	}
	if rep.Has(capability.EntitySync) {
		_, err := port.SyncEntities(ctx, provider.SyncEntitiesRequest{})
		assertNotUnsupported(t, capability.EntitySync, "SyncEntities", err)
	}
}

func RunRelationSuite(t *testing.T, opts TCKOptions) {
	drv, rep, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.RelationPort](drv)
	if rep.Has(capability.RelationReadFollow) {
		_, err := port.ListRelations(context.Background(), provider.ListRelationsRequest{Kind: domain.RelationKindFollowing, PageSize: 5})
		assertNotUnsupported(t, capability.RelationReadFollow, "ListRelations(following)", err)
	}
	if rep.Has(capability.RelationReadFriend) {
		_, err := port.ListRelations(context.Background(), provider.ListRelationsRequest{Kind: domain.RelationKindFriendRequest, PageSize: 5})
		assertNotUnsupported(t, capability.RelationReadFriend, "ListRelations(friend_request)", err)
	}
}

func RunRoomSuite(t *testing.T, opts TCKOptions) {
	drv, rep, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.RoomPort](drv)
	if rep.Has(capability.RoomMembersRead) && !opts.RoomSubject.IsZero() {
		_, err := port.ListRoomMembers(context.Background(), provider.ListRoomMembersRequest{Room: opts.RoomSubject, PageSize: 5})
		assertNotUnsupported(t, capability.RoomMembersRead, "ListRoomMembers", err)
	}
	if rep.Has(capability.RoomModerate) && !opts.RoomSubject.IsZero() && !opts.UserSubject.IsZero() {
		_, err := port.MutateRoomMembers(context.Background(), provider.MutateRoomMembersRequest{
			Room:      opts.RoomSubject,
			Action:    domain.MemberMutationSetAdmin,
			MemberIDs: []string{opts.UserSubject.ID},
		})
		assertNotUnsupported(t, capability.RoomModerate, "MutateRoomMembers(set_admin)", err)
	}
}

func RunMessagingSuite(t *testing.T, opts TCKOptions) {
	drv, rep, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.MessagingPort](drv)
	if rep.Has(capability.MessagingHistory) && !opts.TargetSubject.IsZero() {
		_, err := port.ListMessages(context.Background(), provider.ListMessagesRequest{Target: opts.TargetSubject, PageSize: 5})
		assertNotUnsupported(t, capability.MessagingHistory, "ListMessages", err)
	}
}

func RunContentSuite(t *testing.T, opts TCKOptions) {
	drv, rep, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.ContentPort](drv)
	if rep.Has(capability.ContentRead) {
		_, err := port.ListContent(context.Background(), provider.ListContentRequest{Target: domain.FeedSubject("home"), PageSize: 5})
		assertNotUnsupported(t, capability.ContentRead, "ListContent", err)
	}
	if rep.Has(capability.CommentRead) && !opts.ContentSubj.IsZero() {
		_, err := port.ListComments(context.Background(), provider.ListCommentsRequest{Target: opts.ContentSubj, PageSize: 5})
		assertNotUnsupported(t, capability.CommentRead, "ListComments", err)
	}
}

func RunRemoteDraftSuite(t *testing.T, opts TCKOptions) {
	drv, rep, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.RemoteDraftPort](drv)
	if rep.Has(capability.PublishRemoteDraft) {
		d, err := port.SaveRemoteDraft(context.Background(), provider.SaveRemoteDraftRequest{DraftID: "tck-draft", Kind: domain.ContentKindPost, Title: "tck", Body: "body"})
		assertNotUnsupported(t, capability.PublishRemoteDraft, "SaveRemoteDraft", err)
		if err == nil && d.RemoteDraftID != "" && !opts.SkipDeleteRemoteDraft {
			err = port.DeleteRemoteDraft(context.Background(), provider.DeleteRemoteDraftRequest{RemoteDraftID: d.RemoteDraftID})
			assertNotUnsupported(t, capability.PublishRemoteDraft, "DeleteRemoteDraft", err)
		}
	}
}

func RunInteractionSuite(t *testing.T, opts TCKOptions) {
	drv, rep, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.InteractionPort](drv)
	if rep.Has(capability.ReactPublication) && !opts.ContentSubj.IsZero() {
		_, err := port.SetReaction(context.Background(), provider.SetReactionRequest{Subject: opts.ContentSubj, Reaction: "like", Active: true})
		assertNotUnsupported(t, capability.ReactPublication, "SetReaction(publication)", err)
	}
}

func RunCollectionSuite(t *testing.T, opts TCKOptions) {
	drv, rep, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.CollectionPort](drv)
	if rep.Has(capability.CollectionRead) {
		res, err := port.ListCollections(context.Background(), provider.ListCollectionsRequest{PageSize: 5})
		assertNotUnsupported(t, capability.CollectionRead, "ListCollections", err)
		if err == nil && len(res.Items) > 0 && !res.Items[0].Subject.IsZero() {
			_, gErr := port.GetCollection(context.Background(), res.Items[0].Subject)
			assertNotUnsupported(t, capability.CollectionRead, "GetCollection", gErr)
		}
	}
}

func RunTaxonomySuite(t *testing.T, opts TCKOptions) {
	drv, rep, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.TaxonomyPort](drv)
	if rep.Has(capability.TagRead) {
		_, err := port.ListTags(context.Background(), domain.TagScopeUnspecified)
		assertNotUnsupported(t, capability.TagRead, "ListTags", err)
	}
}

func RunMediaSuite(t *testing.T, opts TCKOptions) {
	drv, rep, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.MediaPort](drv)
	if rep.Has(capability.MediaUpload) {
		payload := []byte("society-tck-media")
		uploaded, err := port.UploadMedia(context.Background(), provider.UploadMediaRequest{
			Reader:  bytes.NewReader(payload),
			Meta:    domain.BlobMeta{Filename: "tck.txt", MimeType: "text/plain", SizeBytes: int64(len(payload))},
			Purpose: "message",
		})
		assertNotUnsupported(t, capability.MediaUpload, "UploadMedia", err)
		if err == nil {
			if vErr := uploaded.Validate(); vErr != nil {
				t.Fatalf("UploadMedia returned invalid MediaRef %+v: %v", uploaded, vErr)
			}
			if rep.Has(capability.MediaDownload) {
				resolved, rErr := port.ResolveMediaRef(context.Background(), uploaded)
				assertNotUnsupported(t, capability.MediaDownload, "ResolveMediaRef", rErr)
				if rErr == nil {
					if vErr := resolved.Validate(); vErr != nil {
						t.Fatalf("ResolveMediaRef returned invalid MediaRef %+v: %v", resolved, vErr)
					}
				}
			}
		}
	}
}

func RunInsightSuite(t *testing.T, opts TCKOptions) {
	drv, rep, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.InsightPort](drv)
	if rep.Has(capability.InsightMetricsAccount) {
		_, err := port.GetMetrics(context.Background(), provider.GetMetricsRequest{Subject: domain.SelfSubject()})
		assertNotUnsupported(t, capability.InsightMetricsAccount, "GetMetrics(self)", err)
	}
	if rep.Has(capability.InsightArticleExtract) && !opts.ContentSubj.IsZero() {
		_, err := port.ExtractArticle(context.Background(), provider.ExtractArticleRequest{Subject: opts.ContentSubj})
		assertNotUnsupported(t, capability.InsightArticleExtract, "ExtractArticle", err)
	}
}

func RunWebhookInboundSuite(t *testing.T, opts TCKOptions) {
	drv, _, cleanup := startTCKDriver(t, opts)
	defer cleanup()
	port, _ := provider.As[provider.WebhookInboundPort](drv)
	_ = port.WebhookSpec()
	if opts.WebhookRequest != nil {
		if _, err := port.HandleWebhook(context.Background(), *opts.WebhookRequest); err != nil {
			t.Fatalf("HandleWebhook failed: %v", err)
		}
	}
}
