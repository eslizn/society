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
// 10. ProfileSuite
// -----------------------------------------------------------------------------

// RunProfileSuite validates ProfilePort operations gated by active capabilities.
func RunProfileSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.ProfilePort](drv)
	if !ok {
		t.Fatalf("driver does not implement ProfilePort")
	}
	caps := drv.ResolveCapabilities(ctx)

	if caps.Has(capability.ProfileRead) {
		prof, err := port.GetOwnProfile(ctx, provider.GetOwnProfileRequest{IncludeQRCode: true})
		if err != nil {
			t.Fatalf("GetOwnProfile: %v", err)
		}
		if prof.AccountID == "" && prof.DisplayName == "" {
			t.Fatalf("GetOwnProfile returned empty profile: %+v", prof)
		}
	}
	if caps.Has(capability.ProfileWrite) {
		newBio := "TCK updated bio"
		prof, err := port.UpdateOwnProfile(ctx, provider.UpdateOwnProfileRequest{Bio: &newBio})
		if err != nil {
			t.Fatalf("UpdateOwnProfile: %v", err)
		}
		if prof.AccountID == "" {
			t.Fatalf("UpdateOwnProfile returned empty AccountID: %+v", prof)
		}
	}
	if caps.Has(capability.ProfileStatus) {
		st, err := port.SetTextStatus(ctx, provider.SetTextStatusRequest{
			IdempotencyKey: "tck-status-1",
			IconID:         "101",
			Text:           "TCK status",
			Visibility:     "all",
		})
		if err != nil {
			t.Fatalf("SetTextStatus: %v", err)
		}
		if !st.Active {
			t.Fatalf("expected active status after SetTextStatus, got %+v", st)
		}
		if _, err := port.GetTextStatus(ctx); err != nil {
			t.Fatalf("GetTextStatus: %v", err)
		}
		if err := port.ClearTextStatus(ctx); err != nil {
			t.Fatalf("ClearTextStatus: %v", err)
		}
	}
	if caps.Has(capability.PresenceTyping) {
		targetID := opts.TargetID
		if targetID == "" {
			if dir, ok := provider.As[provider.DirectoryPort](drv); ok && caps.Has(capability.DirectoryTargets) {
				if res, err := dir.ListTargets(ctx, provider.ListTargetsRequest{PageSize: 1}); err == nil && len(res.Targets) > 0 {
					targetID = res.Targets[0].TargetID
				}
			}
		}
		if targetID == "" {
			targetID = "target-alice"
		}
		res, err := port.SetTyping(ctx, provider.SetTypingRequest{
			TargetID: targetID,
			Active:   true,
			Mode:     domain.TypingModeTyping,
		})
		if err != nil {
			t.Fatalf("SetTyping: %v", err)
		}
		if res.TargetID == "" {
			t.Fatalf("SetTyping returned empty TargetID: %+v", res)
		}
	}
}

// -----------------------------------------------------------------------------
// 11. ConversationSuite
// -----------------------------------------------------------------------------

// RunConversationSuite validates ConversationPort operations gated by active capabilities.
func RunConversationSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.ConversationPort](drv)
	if !ok {
		t.Fatalf("driver does not implement ConversationPort")
	}
	caps := drv.ResolveCapabilities(ctx)

	targetID := opts.TargetID
	contactID := opts.ContactID
	if dir, ok := provider.As[provider.DirectoryPort](drv); ok {
		if targetID == "" && caps.Has(capability.DirectoryTargets) {
			if res, err := dir.ListTargets(ctx, provider.ListTargetsRequest{PageSize: 1}); err == nil && len(res.Targets) > 0 {
				targetID = res.Targets[0].TargetID
			}
		}
		if contactID == "" && caps.Has(capability.DirectoryContacts) {
			if res, err := dir.SearchContacts(ctx, provider.SearchContactsRequest{PageSize: 1}); err == nil && len(res.Contacts) > 0 {
				contactID = res.Contacts[0].ContactID
			}
		}
	}
	if targetID == "" {
		targetID = "target-alice"
	}
	if contactID == "" {
		contactID = "contact-alice"
	}

	msgID := "msg-tck-1"
	if msgPort, ok := provider.As[provider.MessagingPort](drv); ok && caps.Has(capability.MessagingSend) {
		if sent, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{
			TargetID: targetID,
			Kind:     domain.MessageKindText,
			Text:     "TCK searchable message",
		}); err == nil && sent.MessageID != "" {
			msgID = sent.MessageID
		}
	}

	if caps.Has(capability.MessagingSearch) {
		if _, err := port.SearchMessages(ctx, provider.SearchMessagesRequest{Query: "TCK", PageSize: 10}); err != nil {
			t.Fatalf("SearchMessages: %v", err)
		}
	}
	if caps.Has(capability.MessagingTranslate) {
		if tr, err := port.TranslateMessage(ctx, provider.TranslateMessageRequest{TargetID: targetID, MessageID: msgID, TargetLanguage: "en"}); err != nil {
			t.Fatalf("TranslateMessage: %v", err)
		} else if tr.MessageID == "" {
			t.Fatalf("TranslateMessage returned empty MessageID: %+v", tr)
		}
	}
	if caps.Has(capability.MessagingTranscribe) {
		if ts, err := port.TranscribeMessage(ctx, provider.TranscribeMessageRequest{TargetID: targetID, MessageID: msgID}); err != nil {
			t.Fatalf("TranscribeMessage: %v", err)
		} else if ts.MessageID == "" {
			t.Fatalf("TranscribeMessage returned empty MessageID: %+v", ts)
		}
	}
	if caps.Has(capability.DirectoryTargetSettings) {
		muted := true
		if tgt, err := port.SetTargetSettings(ctx, provider.SetTargetSettingsRequest{TargetID: targetID, Muted: &muted}); err != nil {
			t.Fatalf("SetTargetSettings: %v", err)
		} else if tgt.TargetID == "" {
			t.Fatalf("SetTargetSettings returned empty TargetID: %+v", tgt)
		}
	}
	if caps.Has(capability.RoomCreate) {
		rm, err := port.CreateRoom(ctx, provider.CreateRoomRequest{Topic: "TCK Created Room", MemberIDs: []string{contactID}})
		if err != nil {
			t.Fatalf("CreateRoom: %v", err)
		}
		if rm.RoomID == "" {
			t.Fatalf("CreateRoom returned empty RoomID: %+v", rm)
		}
		if caps.Has(capability.RoomSettings) {
			approval := true
			if _, err := port.UpdateRoomSettings(ctx, provider.UpdateRoomSettingsRequest{RoomID: rm.RoomID, JoinApproval: &approval}); err != nil {
				t.Fatalf("UpdateRoomSettings: %v", err)
			}
		}
		if caps.Has(capability.RoomQRCode) {
			qr, err := port.GetRoomQRCode(ctx, rm.RoomID)
			if err != nil {
				t.Fatalf("GetRoomQRCode: %v", err)
			}
			if qr.RoomID == "" || (qr.QRCodeURL == "" && len(qr.QRCodePNG) == 0) {
				t.Fatalf("GetRoomQRCode returned invalid payload: %+v", qr)
			}
		}
		if caps.Has(capability.RoomLeave) {
			if err := port.LeaveRoom(ctx, provider.LeaveRoomRequest{RoomID: rm.RoomID}); err != nil {
				t.Fatalf("LeaveRoom: %v", err)
			}
		}
	} else if caps.Has(capability.RoomQRCode) {
		qrRoomID := opts.RoomID
		if qrRoomID == "" {
			qrRoomID = "room-1"
		}
		qr, err := port.GetRoomQRCode(ctx, qrRoomID)
		if err != nil {
			t.Fatalf("GetRoomQRCode: %v", err)
		}
		if qr.RoomID == "" || (qr.QRCodeURL == "" && len(qr.QRCodePNG) == 0) {
			t.Fatalf("GetRoomQRCode returned invalid payload: %+v", qr)
		}
	}
	if caps.Has(capability.DirectoryContactManage) {
		alias := "TCK Alias"
		if _, err := port.UpdateContact(ctx, provider.UpdateContactRequest{ContactID: contactID, Alias: &alias}); err != nil {
			t.Fatalf("UpdateContact: %v", err)
		}
		lbl, err := port.CreateContactLabel(ctx, provider.CreateContactLabelRequest{Name: "TCK Label"})
		if err != nil {
			if !errors.Is(err, domain.ErrUnsupportedCapability) {
				t.Fatalf("CreateContactLabel: %v", err)
			}
		} else {
			if lbl.LabelID == "" {
				t.Fatalf("CreateContactLabel returned empty LabelID: %+v", lbl)
			}
			if err := port.DeleteContactLabel(ctx, provider.DeleteContactLabelRequest{LabelID: lbl.LabelID}); err != nil {
				t.Fatalf("DeleteContactLabel: %v", err)
			}
		}
	}
	if caps.Has(capability.DirectoryLabelsRead) {
		if _, err := port.ListContactLabels(ctx); err != nil {
			t.Fatalf("ListContactLabels: %v", err)
		}
	}
	if caps.Has(capability.RoomFriendshipRead) {
		if _, err := port.ListFriendRequests(ctx, provider.ListFriendRequestsRequest{PageSize: 10}); err != nil {
			t.Fatalf("ListFriendRequests: %v", err)
		}
	}
}
