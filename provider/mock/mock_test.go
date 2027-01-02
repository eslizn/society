package mock

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/testing/societytest"
)

func TestMockProviderTCK(t *testing.T) {
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory:       NewFactory(),
		TargetSubject: domain.ConversationSubject("conv-1"),
		RoomSubject:   domain.RoomSubject("room-1"),
		UserSubject:   domain.UserSubject("user-1"),
		ContentSubj:   domain.PublicationSubject("post-1", "tok-1"),
		ShopSubject:   domain.ShopSubject("shop-1"),
		SymbolSubject: domain.SymbolSubject("SH600519"),
		WorkSubject:   domain.WorkSubject("movie:1292052"),
		AccountConfig: provider.AccountConfig{
			Config: map[string]any{"webhook_secret": "s1"},
		},
		WebhookRequest: &provider.WebhookRequest{
			Method:  http.MethodPost,
			Headers: http.Header{"X-Mock-Secret": {"s1"}},
			Body:    []byte(`{"hello":"world"}`),
		},
	})
}

func TestMockAuthAndFriendRequestLifecycle(t *testing.T) {
	ctx := context.Background()
	drv, err := NewFactory().NewDriver(ctx, provider.AccountConfig{AccountID: "mock-fix"}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	auth := drv.(provider.AuthPort)
	rel := drv.(provider.RelationPort)
	media := drv.(provider.MediaPort)

	// Invalid ticket / unknown session submissions must not preempt an active QR challenge.
	qr, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR})
	if err != nil || qr.Kind != domain.AuthStepKindQRCode {
		t.Fatalf("StartAuth(QR): %+v %v", qr, err)
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{Kind: domain.AuthStepKindTicket}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("empty ticket err = %v, want ErrInvalidArgument", err)
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("empty session submission err = %v, want ErrInvalidArgument", err)
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{SessionID: "missing-session", Code: "1234"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown session err = %v, want ErrNotFound", err)
	}
	stillQR, err := auth.GetAuth(ctx, qr.SessionID)
	if err != nil || stillQR.Kind != domain.AuthStepKindQRCode {
		t.Fatalf("QR challenge should remain active after invalid SubmitAuth: %+v %v", stillQR, err)
	}
	done, err := auth.SubmitAuth(ctx, domain.AuthSubmission{SessionID: qr.SessionID, Code: "ok"})
	if err != nil || done.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("SubmitAuth(QR): %+v %v", done, err)
	}

	// Friend request lifecycle: Request -> ListRelations(FriendRequest) -> Accept -> ListRelations(Friend).
	user := domain.UserSubject("user-1")
	if _, err := rel.ActRelation(ctx, provider.ActRelationRequest{Action: domain.RelationActionRequest, Target: user}); err != nil {
		t.Fatalf("ActRelation(Request): %v", err)
	}
	reqs, err := rel.ListRelations(ctx, provider.ListRelationsRequest{Kind: domain.RelationKindFriendRequest})
	if err != nil || len(reqs.Edges) != 1 || reqs.Edges[0].Kind != domain.RelationKindFriendRequest {
		t.Fatalf("expected 1 FriendRequest edge, got %+v %v", reqs, err)
	}
	friends, err := rel.ListRelations(ctx, provider.ListRelationsRequest{Kind: domain.RelationKindFriend})
	if err != nil || len(friends.Edges) != 0 {
		t.Fatalf("expected 0 Friend edges before accept, got %+v %v", friends, err)
	}
	if _, err := rel.ActRelation(ctx, provider.ActRelationRequest{Action: domain.RelationActionAccept, Target: user}); err != nil {
		t.Fatalf("ActRelation(Accept): %v", err)
	}
	reqs, err = rel.ListRelations(ctx, provider.ListRelationsRequest{Kind: domain.RelationKindFriendRequest})
	if err != nil || len(reqs.Edges) != 0 {
		t.Fatalf("expected 0 FriendRequest edges after accept, got %+v %v", reqs, err)
	}
	friends, err = rel.ListRelations(ctx, provider.ListRelationsRequest{Kind: domain.RelationKindFriend})
	if err != nil || len(friends.Edges) != 1 || friends.Edges[0].Kind != domain.RelationKindFriend {
		t.Fatalf("expected 1 Friend edge after accept, got %+v %v", friends, err)
	}

	// Inline UploadMedia when req.Reader == nil.
	ref, err := media.UploadMedia(ctx, provider.UploadMediaRequest{
		Ref: domain.MediaRef{InlineBytes: []byte("inline-data"), MimeType: "text/plain", Filename: "note.txt"},
	})
	if err != nil || ref.ProviderMediaID == "" || ref.Filename != "note.txt" || ref.MimeType != "text/plain" {
		t.Fatalf("UploadMedia(inline): %+v %v", ref, err)
	}
	rc, _, err := media.DownloadMedia(ctx, ref)
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "inline-data" {
		t.Fatalf("DownloadMedia got %q, want inline-data", got)
	}

	// Logout keeps auth.* and webhook.inbound active.
	if err := auth.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	rep := drv.ResolveCapabilities(ctx)
	for _, c := range []capability.Cap{
		capability.AuthQR,
		capability.AuthCode,
		capability.AuthOAuth,
		capability.AuthTicket,
		capability.WebhookInbound,
	} {
		if !rep.Has(c) {
			t.Fatalf("expected capability %s active after Logout", c)
		}
	}

	// Canceled session cannot be resurrected by SubmitAuth.
	canceled, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodQR})
	if err != nil {
		t.Fatalf("StartAuth(cancel): %v", err)
	}
	if err := auth.CancelAuth(ctx, canceled.SessionID); err != nil {
		t.Fatalf("CancelAuth: %v", err)
	}
	if _, err := auth.SubmitAuth(ctx, domain.AuthSubmission{SessionID: canceled.SessionID, Code: "ok"}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument resurrecting canceled session, got %v", err)
	}

	// Empty SessionID with active interactive session advances it cleanly.
	sms, err := auth.StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodCode})
	if err != nil {
		t.Fatalf("StartAuth(SMS): %v", err)
	}
	smsDone, err := auth.SubmitAuth(ctx, domain.AuthSubmission{Code: "1234"})
	if err != nil || smsDone.Kind != domain.AuthStepKindCompleted || smsDone.SessionID != sms.SessionID || smsDone.Method != domain.AuthMethodCode {
		t.Fatalf("expected active SMS completion with empty SessionID, got %+v %v", smsDone, err)
	}
}
