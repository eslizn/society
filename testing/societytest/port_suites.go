package societytest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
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

// -----------------------------------------------------------------------------
// 3. DirectorySuite
// -----------------------------------------------------------------------------

func RunDirectorySuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx := context.Background()
	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.DirectoryPort](drv)
	if !ok {
		t.Fatalf("driver does not implement DirectoryPort")
	}
	rep := drv.ResolveCapabilities(ctx)

	if rep.Has(capability.DirectoryTargets) {
		res, err := port.ListTargets(ctx, provider.ListTargetsRequest{PageSize: 20})
		if err != nil {
			t.Fatalf("ListTargets: %v", err)
		}
		for _, tgt := range res.Targets {
			if tgt.TargetID == "" {
				t.Fatalf("ListTargets returned target with empty TargetID: %+v", tgt)
			}
		}
	}

	contactID := opts.ContactID
	if rep.Has(capability.DirectoryContacts) {
		search, err := port.SearchContacts(ctx, provider.SearchContactsRequest{Query: "", PageSize: 20})
		if err != nil {
			t.Fatalf("SearchContacts: %v", err)
		}
		if contactID == "" && len(search.Contacts) > 0 {
			contactID = search.Contacts[0].ContactID
		}
		if contactID != "" {
			c, err := port.GetContact(ctx, contactID)
			if err != nil {
				t.Fatalf("GetContact(%q): %v", contactID, err)
			}
			if c.ContactID != contactID {
				t.Fatalf("GetContact returned %q, want %q", c.ContactID, contactID)
			}
		}
		if _, err := port.GetContact(ctx, "tck-nonexistent-contact-id"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("GetContact(nonexistent) = %v, want domain.ErrNotFound", err)
		}
	}

	if rep.Has(capability.DirectoryAlias) && contactID != "" {
		c, err := port.SetContactAlias(ctx, contactID, "TCK Alias")
		if err != nil {
			t.Fatalf("SetContactAlias: %v", err)
		}
		if c.Alias != "TCK Alias" {
			t.Fatalf("SetContactAlias alias = %q, want %q", c.Alias, "TCK Alias")
		}
	}

	if rep.Has(capability.DirectorySync) {
		syncRes, err := port.SyncDirectory(ctx, provider.SyncDirectoryRequest{
			IncludeContacts: true,
			IncludeRooms:    true,
		})
		if err != nil {
			t.Fatalf("SyncDirectory: %v", err)
		}
		if syncRes.SyncedAt.IsZero() {
			t.Fatalf("SyncDirectory returned zero SyncedAt")
		}
	}

	if rep.Has(capability.RoomFriendship) {
		res, err := port.HandleFriendship(ctx, provider.HandleFriendshipRequest{
			ContactID: "contact-tck-friend",
			Action:    domain.FriendshipActionRequest,
			Greeting:  "hello",
		})
		if err != nil {
			t.Fatalf("HandleFriendship: %v", err)
		}
		if !res.Handled {
			t.Fatalf("HandleFriendship expected Handled=true")
		}
	}
}

// -----------------------------------------------------------------------------
// 4. RoomModerationSuite
// -----------------------------------------------------------------------------

func RunRoomModerationSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx := context.Background()
	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.RoomModerationPort](drv)
	if !ok {
		t.Fatalf("driver does not implement RoomModerationPort")
	}
	rep := drv.ResolveCapabilities(ctx)

	roomID := opts.RoomID
	if roomID == "" {
		if dir, hasDir := provider.As[provider.DirectoryPort](drv); hasDir {
			if res, err := dir.ListTargets(ctx, provider.ListTargetsRequest{Kind: domain.TargetKindRoom, PageSize: 5}); err == nil && len(res.Targets) > 0 {
				roomID = res.Targets[0].TargetID
			}
		}
	}
	if roomID == "" {
		roomID = "room-general"
	}

	var firstMemberID string
	if rep.Has(capability.RoomRead) {
		room, err := port.GetRoom(ctx, roomID)
		if err != nil {
			t.Fatalf("GetRoom(%q): %v", roomID, err)
		}
		if room.RoomID != roomID {
			t.Fatalf("GetRoom returned %q, want %q", room.RoomID, roomID)
		}
		members, err := port.ListRoomMembers(ctx, provider.ListRoomMembersRequest{RoomID: roomID, PageSize: 20})
		if err != nil {
			t.Fatalf("ListRoomMembers: %v", err)
		}
		if len(members.Members) > 0 {
			firstMemberID = members.Members[0].MemberID
		}
	}

	if rep.Has(capability.RoomTopic) {
		room, err := port.SetRoomTopic(ctx, roomID, "TCK Topic")
		if err != nil {
			t.Fatalf("SetRoomTopic: %v", err)
		}
		if room.Topic != "TCK Topic" {
			t.Fatalf("SetRoomTopic topic = %q, want TCK Topic", room.Topic)
		}
	}

	if rep.Has(capability.RoomAnnounce) {
		room, err := port.SetRoomAnnounce(ctx, roomID, "TCK Announcement")
		if err != nil {
			t.Fatalf("SetRoomAnnounce: %v", err)
		}
		if room.Announcement != "TCK Announcement" {
			t.Fatalf("SetRoomAnnounce = %q, want TCK Announcement", room.Announcement)
		}
	}

	if rep.Has(capability.RoomMembers) {
		added, err := port.AddRoomMembers(ctx, provider.AddRoomMembersRequest{
			RoomID:    roomID,
			MemberIDs: []string{"member-tck-temp"},
		})
		if err != nil {
			t.Fatalf("AddRoomMembers: %v", err)
		}
		if len(added.SucceededIDs) == 0 {
			t.Fatalf("AddRoomMembers succeeded_ids empty")
		}
		removed, err := port.RemoveRoomMembers(ctx, provider.RemoveRoomMembersRequest{
			RoomID:    roomID,
			MemberIDs: []string{"member-tck-temp"},
		})
		if err != nil {
			t.Fatalf("RemoveRoomMembers: %v", err)
		}
		if len(removed.SucceededIDs) == 0 {
			t.Fatalf("RemoveRoomMembers succeeded_ids empty")
		}
	}

	if rep.Has(capability.RoomModerate) && firstMemberID != "" {
		res, err := port.RestrictMember(ctx, provider.RestrictMemberRequest{
			RoomID:      roomID,
			MemberID:    firstMemberID,
			Restriction: domain.MemberRestrictionKindMute,
			Duration:    time.Minute,
		})
		if err != nil || !res.Applied {
			t.Fatalf("RestrictMember(mute) = %+v, %v", res, err)
		}
		res, err = port.RestrictMember(ctx, provider.RestrictMemberRequest{
			RoomID:      roomID,
			MemberID:    firstMemberID,
			Restriction: domain.MemberRestrictionKindUnmute,
		})
		if err != nil || !res.Applied {
			t.Fatalf("RestrictMember(unmute) = %+v, %v", res, err)
		}
	}

	if rep.Has(capability.RoomPin) {
		if msgPort, hasMsg := provider.As[provider.MessagingPort](drv); hasMsg && rep.Has(capability.MessagingSend) {
			sent, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{
				TargetID: roomID,
				Kind:     domain.MessageKindText,
				Text:     "message to pin",
			})
			if err != nil {
				t.Fatalf("SendMessage for pin test: %v", err)
			}
			pinned, err := port.PinMessage(ctx, provider.PinMessageRequest{
				TargetID:  roomID,
				MessageID: sent.MessageID,
				Pinned:    true,
			})
			if err != nil || !pinned {
				t.Fatalf("PinMessage(true) = %v, %v", pinned, err)
			}
			pinned, err = port.PinMessage(ctx, provider.PinMessageRequest{
				TargetID:  roomID,
				MessageID: sent.MessageID,
				Pinned:    false,
			})
			if err != nil || pinned {
				t.Fatalf("PinMessage(false) = %v, %v", pinned, err)
			}
		}
	}
}

// -----------------------------------------------------------------------------
// 5. PublishingSuite
// -----------------------------------------------------------------------------

func RunPublishingSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx := context.Background()
	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.PublishingPort](drv)
	if !ok {
		t.Fatalf("driver does not implement PublishingPort")
	}
	rep := drv.ResolveCapabilities(ctx)

	var draftID string
	if rep.Has(capability.PublishDraft) {
		draft, err := port.SaveDraft(ctx, provider.SaveDraftRequest{
			Kind:  domain.ContentKindPost,
			Title: "TCK Draft",
			Body:  "Draft body",
		})
		if err != nil {
			t.Fatalf("SaveDraft: %v", err)
		}
		if draft.DraftID == "" {
			t.Fatalf("SaveDraft returned empty DraftID")
		}
		draftID = draft.DraftID
	}

	var pubID string
	if rep.Has(capability.PublishText) {
		pub, err := port.PublishContent(ctx, provider.PublishContentRequest{
			DraftID: draftID,
			Kind:    domain.ContentKindPost,
			Title:   "TCK Post",
			Body:    "Hello published world",
		})
		if err != nil {
			t.Fatalf("PublishContent: %v", err)
		}
		if pub.PublicationID == "" || !pub.Status.Valid() {
			t.Fatalf("PublishContent invalid result: %+v", pub)
		}
		pubID = pub.PublicationID

		status, err := port.GetPublishStatus(ctx, pubID)
		if err != nil {
			t.Fatalf("GetPublishStatus: %v", err)
		}
		if status.PublicationID != pubID {
			t.Fatalf("GetPublishStatus returned %q, want %q", status.PublicationID, pubID)
		}
	}

	if rep.Has(capability.PublishSchedule) {
		sched, err := port.SchedulePublish(ctx, provider.SchedulePublishRequest{
			Kind:        domain.ContentKindPost,
			Title:       "TCK Scheduled",
			Body:        "Later",
			ScheduledAt: opts.Now().Add(time.Hour),
		})
		if err != nil {
			t.Fatalf("SchedulePublish: %v", err)
		}
		if sched.PublicationID == "" || sched.Status != domain.PublishStatusScheduled {
			t.Fatalf("SchedulePublish invalid result: %+v", sched)
		}
	}

	if rep.Has(capability.PublishDelete) && pubID != "" {
		if err := port.DeletePublication(ctx, provider.DeletePublicationRequest{PublicationID: pubID}); err != nil {
			t.Fatalf("DeletePublication: %v", err)
		}
	}
}

// -----------------------------------------------------------------------------
// 6. EngagementSuite
// -----------------------------------------------------------------------------

func RunEngagementSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx := context.Background()
	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.EngagementPort](drv)
	if !ok {
		t.Fatalf("driver does not implement EngagementPort")
	}
	rep := drv.ResolveCapabilities(ctx)

	contentID := opts.ContentID
	if contentID == "" {
		if pubPort, hasPub := provider.As[provider.PublishingPort](drv); hasPub && rep.Has(capability.PublishText) {
			if pub, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{
				Kind: domain.ContentKindPost,
				Body: "engagement target",
			}); err == nil {
				contentID = pub.PublicationID
			}
		}
	}
	if contentID == "" {
		contentID = "content-tck-1"
	}

	var commentID string
	if rep.Has(capability.EngageCommentsReply) {
		c, err := port.ReplyComment(ctx, provider.ReplyCommentRequest{
			ContentID: contentID,
			Text:      "TCK comment",
		})
		if err != nil {
			t.Fatalf("ReplyComment: %v", err)
		}
		if c.CommentID == "" || c.ContentID != contentID {
			t.Fatalf("ReplyComment invalid result: %+v", c)
		}
		commentID = c.CommentID
	}

	if rep.Has(capability.EngageCommentsRead) {
		res, err := port.ListComments(ctx, provider.ListCommentsRequest{
			ContentID: contentID,
			PageSize:  20,
		})
		if err != nil {
			t.Fatalf("ListComments: %v", err)
		}
		if commentID != "" && len(res.Comments) == 0 {
			t.Fatalf("ListComments expected at least 1 comment after ReplyComment")
		}
	}

	if rep.Has(capability.EngageCommentsPin) && commentID != "" {
		c, err := port.PinComment(ctx, provider.PinCommentRequest{
			ContentID: contentID,
			CommentID: commentID,
			Pinned:    true,
		})
		if err != nil || !c.Pinned {
			t.Fatalf("PinComment(true) = %+v, %v", c, err)
		}
	}

	if rep.Has(capability.EngageReaction) {
		subject := commentID
		kind := "comment"
		if subject == "" {
			subject = contentID
			kind = "content"
		}
		active, err := port.SetReaction(ctx, provider.SetReactionRequest{
			SubjectID:   subject,
			SubjectKind: kind,
			Reaction:    "like",
			Active:      true,
		})
		if err != nil || !active {
			t.Fatalf("SetReaction(true) = %v, %v", active, err)
		}
		active, err = port.SetReaction(ctx, provider.SetReactionRequest{
			SubjectID:   subject,
			SubjectKind: kind,
			Reaction:    "like",
			Active:      false,
		})
		if err != nil || active {
			t.Fatalf("SetReaction(false) = %v, %v", active, err)
		}
	}

	if rep.Has(capability.EngageCommentsDelete) && commentID != "" {
		if err := port.DeleteComment(ctx, provider.DeleteCommentRequest{
			ContentID: contentID,
			CommentID: commentID,
		}); err != nil {
			t.Fatalf("DeleteComment: %v", err)
		}
	}
}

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
