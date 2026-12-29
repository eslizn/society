package societytest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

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
		targetMember := "member-tck-temp"
		added, err := port.AddRoomMembers(ctx, provider.AddRoomMembersRequest{
			RoomID:    roomID,
			MemberIDs: []string{targetMember},
		})
		if err != nil {
			if !errors.Is(err, domain.ErrUnsupportedCapability) {
				t.Fatalf("AddRoomMembers: %v", err)
			}
			if firstMemberID != "" {
				targetMember = firstMemberID
			}
		} else if len(added.SucceededIDs) == 0 {
			t.Fatalf("AddRoomMembers succeeded_ids empty")
		}
		removed, err := port.RemoveRoomMembers(ctx, provider.RemoveRoomMembersRequest{
			RoomID:    roomID,
			MemberIDs: []string{targetMember},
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
