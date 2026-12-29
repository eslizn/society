package engine

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
)

type extTestDriver struct {
	testDriver
	paymentCalls atomic.Int32
	typingCalls  atomic.Int32
	statusCalls  atomic.Int32
}

func (d *extTestDriver) GetOwnProfile(_ context.Context, _ provider.GetOwnProfileRequest) (domain.OwnProfile, error) {
	return domain.OwnProfile{AccountID: "acc-ext", DisplayName: "Me"}, nil
}
func (d *extTestDriver) UpdateOwnProfile(_ context.Context, _ provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	return domain.OwnProfile{AccountID: "acc-ext", DisplayName: "Updated"}, nil
}
func (d *extTestDriver) GetTextStatus(_ context.Context) (domain.TextStatus, error) {
	return domain.TextStatus{AccountID: "acc-ext", Active: true, Text: "Coffee"}, nil
}
func (d *extTestDriver) SetTextStatus(_ context.Context, req provider.SetTextStatusRequest) (domain.TextStatus, error) {
	d.statusCalls.Add(1)
	return domain.TextStatus{AccountID: "acc-ext", StatusID: "st-1", Active: true, Text: req.Text}, nil
}
func (d *extTestDriver) ClearTextStatus(_ context.Context) error { return nil }
func (d *extTestDriver) SetTyping(_ context.Context, req provider.SetTypingRequest) (provider.SetTypingResult, error) {
	d.typingCalls.Add(1)
	return provider.SetTypingResult{TargetID: req.TargetID, Active: req.Active, Mode: req.Mode, Delivered: true, Status: "sent"}, nil
}

func (d *extTestDriver) ListPayments(_ context.Context, _ provider.ListPaymentsRequest) (provider.ListPaymentsResult, error) {
	return provider.ListPaymentsResult{Items: []domain.PaymentItem{{PaymentID: "p-1", Kind: "transfer", Direction: "received"}}}, nil
}
func (d *extTestDriver) GetPayment(_ context.Context, req provider.GetPaymentRequest) (domain.PaymentItem, error) {
	return domain.PaymentItem{PaymentID: req.PaymentID, MessageID: req.MessageID, Kind: "transfer", Status: "pending"}, nil
}
func (d *extTestDriver) HandlePayment(_ context.Context, req provider.HandlePaymentRequest) (domain.PaymentActionResult, error) {
	d.paymentCalls.Add(1)
	return domain.PaymentActionResult{PaymentID: req.PaymentID, MessageID: req.MessageID, Action: req.Action, Outcome: "accepted", Status: "accepted"}, nil
}

type extTestFactory struct {
	desc   provider.ProviderDescriptor
	driver *extTestDriver
}

func (f *extTestFactory) Descriptor() provider.ProviderDescriptor { return f.desc }
func (f *extTestFactory) NewDriver(_ context.Context, _ provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	return f.driver, nil
}

func TestExtendedPortsGuardrailsTypingAndPayments(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	eng, _, _ := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	caps := capability.NewSet(
		capability.RuntimeNativeProtocol,
		capability.MessagingSend,
		capability.ProfileRead, capability.ProfileWrite, capability.ProfileStatus, capability.PresenceTyping,
		capability.PaymentRead, capability.PaymentAct,
	)
	drv := &extTestDriver{
		testDriver: testDriver{
			desc: provider.ProviderDescriptor{
				Type:       "wechat.exttest",
				Platform:   "wechat",
				StaticCaps: caps,
			},
			events: make(chan domain.EventEnvelope, 8),
		},
	}
	sc := scope.NewRoot("ext-test")
	defer sc.Close()
	if _, err := eng.RegisterProvider(sc, &extTestFactory{desc: drv.desc, driver: drv}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	ctx := context.Background()
	if _, err := eng.CreateAccount(ctx, CreateAccountRequest{
		AccountID:    "acc-ext",
		ProviderID:   "wechat.exttest",
		WriteEnabled: false,
		Cooldown:     10 * time.Second,
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := eng.StartAccount(ctx, "acc-ext"); err != nil {
		t.Fatalf("StartAccount: %v", err)
	}

	// Read-only operations succeed even when WriteEnabled=false.
	if _, err := eng.GetOwnProfile(ctx, "acc-ext", provider.GetOwnProfileRequest{}); err != nil {
		t.Fatalf("GetOwnProfile while read-only: %v", err)
	}
	if _, err := eng.ListPayments(ctx, "acc-ext", provider.ListPaymentsRequest{}); err != nil {
		t.Fatalf("ListPayments while read-only: %v", err)
	}

	// Write operations blocked when WriteEnabled=false.
	if _, err := eng.SetTyping(ctx, "acc-ext", provider.SetTypingRequest{TargetID: "u1", Active: true}); !errors.Is(err, domain.ErrWriteDisabled) {
		t.Fatalf("expected ErrWriteDisabled for SetTyping, got %v", err)
	}
	if _, err := eng.SetTextStatus(ctx, "acc-ext", provider.SetTextStatusRequest{Text: "hi"}); !errors.Is(err, domain.ErrWriteDisabled) {
		t.Fatalf("expected ErrWriteDisabled for SetTextStatus, got %v", err)
	}
	if _, err := eng.HandlePayment(ctx, "acc-ext", provider.HandlePaymentRequest{
		MessageID: "m1", Action: domain.PaymentActionAcceptTransfer, Confirm: true,
	}); !errors.Is(err, domain.ErrWriteDisabled) {
		t.Fatalf("expected ErrWriteDisabled for HandlePayment, got %v", err)
	}

	// Enable writes.
	if _, err := eng.SetWriteEnabled(ctx, "acc-ext", true, "test"); err != nil {
		t.Fatalf("SetWriteEnabled: %v", err)
	}

	// SetTyping MUST NOT start a cooldown window.
	if _, err := eng.SetTyping(ctx, "acc-ext", provider.SetTypingRequest{TargetID: "u1", Active: true, Mode: domain.TypingModeTyping}); err != nil {
		t.Fatalf("SetTyping: %v", err)
	}
	if _, err := eng.SendMessage(ctx, "acc-ext", provider.SendMessageRequest{TargetID: "u1", Kind: domain.MessageKindText, Text: "hi"}); err != nil {
		t.Fatalf("SendMessage immediately after SetTyping must not hit cooldown: %v", err)
	}

	// Active cooldown after SendMessage DOES block SetTyping until elapsed.
	if _, err := eng.SetTyping(ctx, "acc-ext", provider.SetTypingRequest{TargetID: "u1", Active: false}); !errors.Is(err, domain.ErrCooldownActive) {
		t.Fatalf("expected ErrCooldownActive for SetTyping during cooldown, got %v", err)
	}
	now = now.Add(11 * time.Second)

	// HandlePayment rejects missing Confirm or invalid Action.
	if _, err := eng.HandlePayment(ctx, "acc-ext", provider.HandlePaymentRequest{
		MessageID: "m1", Action: domain.PaymentActionAcceptTransfer, Confirm: false,
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument when Confirm=false, got %v", err)
	}
	if _, err := eng.HandlePayment(ctx, "acc-ext", provider.HandlePaymentRequest{
		MessageID: "m1", Action: domain.PaymentAction("bogus"), Confirm: true,
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for invalid action, got %v", err)
	}

	// HandlePayment idempotency replay & conflict.
	req := provider.HandlePaymentRequest{
		IdempotencyKey: "pay-key-1",
		MessageID:      "m1",
		Action:         domain.PaymentActionAcceptTransfer,
		Confirm:        true,
	}
	if _, err := eng.HandlePayment(ctx, "acc-ext", req); err != nil {
		t.Fatalf("HandlePayment first call: %v", err)
	}
	// Advance past cooldown and replay same key -> must NOT invoke driver a second time.
	now = now.Add(11 * time.Second)
	if _, err := eng.HandlePayment(ctx, "acc-ext", req); err != nil {
		t.Fatalf("HandlePayment replay: %v", err)
	}
	if got := drv.paymentCalls.Load(); got != 1 {
		t.Fatalf("expected HandlePayment driver called once due to idempotency, got %d", got)
	}
	conflictReq := req
	conflictReq.Action = domain.PaymentActionRefuseTransfer
	if _, err := eng.HandlePayment(ctx, "acc-ext", conflictReq); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", err)
	}
}

type convLabelTestDriver struct {
	testDriver
	createLabelCalls atomic.Int32
	deleteLabelCalls atomic.Int32
}

func (d *convLabelTestDriver) SearchMessages(context.Context, provider.SearchMessagesRequest) (provider.ListMessagesResult, error) {
	return provider.ListMessagesResult{}, nil
}
func (d *convLabelTestDriver) TranslateMessage(context.Context, provider.TranslateMessageRequest) (domain.MessageTranslation, error) {
	return domain.MessageTranslation{}, domain.ErrUnsupportedCapability
}
func (d *convLabelTestDriver) TranscribeMessage(context.Context, provider.TranscribeMessageRequest) (domain.MessageTranscript, error) {
	return domain.MessageTranscript{}, domain.ErrUnsupportedCapability
}
func (d *convLabelTestDriver) SetTargetSettings(context.Context, provider.SetTargetSettingsRequest) (domain.Target, error) {
	return domain.Target{}, domain.ErrUnsupportedCapability
}
func (d *convLabelTestDriver) CreateRoom(context.Context, provider.CreateRoomRequest) (domain.Room, error) {
	return domain.Room{}, domain.ErrUnsupportedCapability
}
func (d *convLabelTestDriver) LeaveRoom(context.Context, provider.LeaveRoomRequest) error {
	return domain.ErrUnsupportedCapability
}
func (d *convLabelTestDriver) UpdateRoomSettings(context.Context, provider.UpdateRoomSettingsRequest) (domain.Room, error) {
	return domain.Room{}, domain.ErrUnsupportedCapability
}
func (d *convLabelTestDriver) GetRoomQRCode(_ context.Context, roomID string) (domain.RoomQRCode, error) {
	return domain.RoomQRCode{RoomID: roomID, AccountID: "acc-conv", Platform: "wechat", QRCodeURL: "https://weixin.qq.com/g/" + roomID}, nil
}
func (d *convLabelTestDriver) UpdateContact(context.Context, provider.UpdateContactRequest) (domain.Contact, error) {
	return domain.Contact{}, domain.ErrUnsupportedCapability
}
func (d *convLabelTestDriver) ListContactLabels(context.Context) ([]domain.ContactLabel, error) {
	return nil, nil
}
func (d *convLabelTestDriver) CreateContactLabel(_ context.Context, req provider.CreateContactLabelRequest) (domain.ContactLabel, error) {
	d.createLabelCalls.Add(1)
	return domain.ContactLabel{LabelID: "1", Name: req.Name}, nil
}
func (d *convLabelTestDriver) DeleteContactLabel(_ context.Context, _ provider.DeleteContactLabelRequest) error {
	d.deleteLabelCalls.Add(1)
	return nil
}
func (d *convLabelTestDriver) ListFriendRequests(context.Context, provider.ListFriendRequestsRequest) (provider.ListFriendRequestsResult, error) {
	return provider.ListFriendRequestsResult{}, nil
}

type convLabelTestFactory struct {
	desc   provider.ProviderDescriptor
	driver *convLabelTestDriver
}

func (f *convLabelTestFactory) Descriptor() provider.ProviderDescriptor { return f.desc }
func (f *convLabelTestFactory) NewDriver(context.Context, provider.AccountConfig, provider.HostServices) (provider.AccountDriver, error) {
	return f.driver, nil
}

func TestConversationRoomQRAndLabelGuardrails(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	eng, _, _ := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())

	caps := capability.NewSet(
		capability.RuntimeNativeProtocol,
		capability.RoomRead,
		capability.RoomQRCode,
		capability.DirectoryLabelsRead,
		capability.RoomFriendshipRead,
		capability.DirectoryContactManage,
	)
	drv := &convLabelTestDriver{
		testDriver: testDriver{
			desc: provider.ProviderDescriptor{
				Type:       "wechat.convtest",
				Platform:   "wechat",
				StaticCaps: caps,
			},
			events: make(chan domain.EventEnvelope, 4),
		},
	}
	sc := scope.NewRoot("conv-test")
	defer sc.Close()
	if _, err := eng.RegisterProvider(sc, &convLabelTestFactory{desc: drv.desc, driver: drv}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	ctx := context.Background()
	if _, err := eng.CreateAccount(ctx, CreateAccountRequest{
		AccountID:    "acc-conv",
		ProviderID:   "wechat.convtest",
		WriteEnabled: false,
		Cooldown:     10 * time.Second,
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := eng.StartAccount(ctx, "acc-conv"); err != nil {
		t.Fatalf("StartAccount: %v", err)
	}

	// GetRoomQRCode is read-only and works when WriteEnabled=false.
	qr, err := eng.GetRoomQRCode(ctx, "acc-conv", "123@chatroom")
	if err != nil || qr.QRCodeURL != "https://weixin.qq.com/g/123@chatroom" {
		t.Fatalf("GetRoomQRCode while read-only failed: qr=%+v err=%v", qr, err)
	}

	// CreateContactLabel & DeleteContactLabel blocked while read-only.
	if _, err := eng.CreateContactLabel(ctx, "acc-conv", provider.CreateContactLabelRequest{Name: "VIP"}); !errors.Is(err, domain.ErrWriteDisabled) {
		t.Fatalf("expected ErrWriteDisabled for CreateContactLabel, got %v", err)
	}
	if err := eng.DeleteContactLabel(ctx, "acc-conv", provider.DeleteContactLabelRequest{LabelID: "1"}); !errors.Is(err, domain.ErrWriteDisabled) {
		t.Fatalf("expected ErrWriteDisabled for DeleteContactLabel, got %v", err)
	}

	if _, err := eng.SetWriteEnabled(ctx, "acc-conv", true, "test"); err != nil {
		t.Fatalf("SetWriteEnabled: %v", err)
	}

	// CreateContactLabel is idempotent and starts cooldown.
	createReq := provider.CreateContactLabelRequest{IdempotencyKey: "lbl-key-1", Name: "VIP"}
	lbl, err := eng.CreateContactLabel(ctx, "acc-conv", createReq)
	if err != nil || lbl.LabelID != "1" || lbl.Name != "VIP" {
		t.Fatalf("CreateContactLabel: lbl=%+v err=%v", lbl, err)
	}
	if err := eng.DeleteContactLabel(ctx, "acc-conv", provider.DeleteContactLabelRequest{LabelID: "1"}); !errors.Is(err, domain.ErrCooldownActive) {
		t.Fatalf("expected ErrCooldownActive for DeleteContactLabel, got %v", err)
	}

	now = now.Add(11 * time.Second)
	if _, err := eng.CreateContactLabel(ctx, "acc-conv", createReq); err != nil {
		t.Fatalf("CreateContactLabel idempotent replay: %v", err)
	}
	if got := drv.createLabelCalls.Load(); got != 1 {
		t.Fatalf("expected CreateContactLabel called once due to idempotency, got %d", got)
	}

	if err := eng.DeleteContactLabel(ctx, "acc-conv", provider.DeleteContactLabelRequest{LabelID: "1"}); err != nil {
		t.Fatalf("DeleteContactLabel: %v", err)
	}
	if got := drv.deleteLabelCalls.Load(); got != 1 {
		t.Fatalf("expected DeleteContactLabel called once, got %d", got)
	}
}
