package feature_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gotd/td/tg"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/actions"
	"app/capabilities"
	"app/database/factories"
	"app/models"
	"app/mtproto"
	"app/plugins"
	"app/services"
	"app/tests"
)

type fakeLoginDriver struct {
	mu           sync.Mutex
	qrURL        string
	require2FA   bool
	result       mtproto.AuthenticatedUser
	closedBefore bool
	gotCode      string
	gotPassword  string
	blockUntil   chan struct{}
}

func (d *fakeLoginDriver) Run(ctx context.Context, _ int, _, method, phone string, cb mtproto.LoginCallbacks) (mtproto.AuthenticatedUser, error) {
	if method == mtproto.LoginMethodQR && d.qrURL != "" {
		cb.SetQR(d.qrURL, time.Now().Add(30*time.Second))
	}
	if method == mtproto.LoginMethodPhone {
		code, err := cb.WaitCode(ctx)
		if err != nil {
			return mtproto.AuthenticatedUser{}, err
		}
		d.mu.Lock()
		d.gotCode = code
		d.mu.Unlock()
	}
	if d.blockUntil != nil {
		select {
		case <-d.blockUntil:
		case <-ctx.Done():
			return mtproto.AuthenticatedUser{}, ctx.Err()
		}
	}
	if d.require2FA {
		pass, err := cb.WaitPassword(ctx)
		if err != nil {
			return mtproto.AuthenticatedUser{}, err
		}
		d.mu.Lock()
		d.gotPassword = pass
		d.mu.Unlock()
	}
	d.mu.Lock()
	d.closedBefore = true
	res := d.result
	if res.PhoneHint == "" && phone != "" {
		res.PhoneHint = mtproto.MaskPhoneHint(phone)
	}
	d.mu.Unlock()

	return res, nil
}

func waitLoginState(t *testing.T, mgr *mtproto.LoginManager, ownerID int64, sessID string, want string) mtproto.LoginSessionView {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		view, err := mgr.Status(ownerID, sessID)
		if err == nil && view.State == want {
			return view
		}
		time.Sleep(15 * time.Millisecond)
	}
	view, err := mgr.Status(ownerID, sessID)
	t.Fatalf("timed out waiting for state %q (got state=%q err=%v viewErr=%q)", want, view.State, err, view.Error)
	return view
}

func TestPersonalLoginQRWith2FAIsolationAndSafeHandoff(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User)
	stranger := client.Create(factories.User)

	// Unconfigured credentials return 503 cleanly.
	client.ActingAs(&owner).PostJSON("/accounts/personal/login", map[string]any{
		"method": "qr",
	}).AssertStatus(http.StatusServiceUnavailable)

	mgr := services.From(client.Context()).MTProto
	mgr.SetCredentials(12345, "test-api-hash")

	gate := make(chan struct{})
	driver := &fakeLoginDriver{
		qrURL:      "tg://login?token=demo-qr-token-123",
		require2FA: true,
		blockUntil: gate,
		result: mtproto.AuthenticatedUser{
			TelegramID:   555111222,
			Username:     "alice_tg",
			DisplayName:  "Alice",
			SessionBytes: []byte(`{"Version":1,"Data":{"DC":2,"AuthKey":"secret-bytes"}}`),
		},
	}
	mgr.SetDriver(driver)

	resp := client.ActingAs(&owner).PostJSON("/accounts/personal/login", map[string]any{
		"method": "qr",
	}).AssertOK()

	var started mtproto.LoginSessionView
	if err := json.Unmarshal([]byte(resp.Body), &started); err != nil {
		t.Fatal(err)
	}
	if started.ID == "" {
		t.Fatal("expected non-empty login session ID")
	}

	// Poll until QR SVG is generated.
	qrView := waitLoginState(t, mgr, owner.ID, started.ID, mtproto.LoginStateQRReady)
	if !strings.Contains(qrView.QRSVG, "<svg") || qrView.QRURL != "tg://login?token=demo-qr-token-123" {
		t.Fatalf("unexpected QR view: %+v", qrView)
	}

	// Another user cannot poll or cancel someone else's login session.
	client.ActingAs(&stranger).GetJSON("/accounts/personal/login/" + started.ID).AssertNotFound()
	client.ActingAs(&stranger).PostJSON("/accounts/personal/login/"+started.ID+"/cancel", map[string]any{}).AssertNotFound()

	// Unblock scan -> transitions to password_required.
	close(gate)
	waitLoginState(t, mgr, owner.ID, started.ID, mtproto.LoginStatePasswordRequired)

	// Submit 2FA password via HTTP endpoint.
	client.ActingAs(&owner).PostJSON("/accounts/personal/login/"+started.ID+"/password", map[string]any{
		"password": "my-cloud-2fa-password",
	}).AssertOK()

	completed := waitLoginState(t, mgr, owner.ID, started.ID, mtproto.LoginStateCompleted)
	if completed.AccountID <= 0 {
		t.Fatalf("expected persisted account_id, got %+v", completed)
	}

	acc, err := model.Find[models.Account](client.Context(), completed.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if acc.Kind != models.AccountKindPersonal || acc.TelegramID != 555111222 || acc.Username != "alice_tg" {
		t.Fatalf("persisted personal account = %+v", acc)
	}
	if acc.WriteEnabled {
		t.Fatal("new Personal account MUST start in Read-only Safe Mode (write_enabled=false)")
	}
	if acc.Status != models.AccountStatusReady {
		t.Fatalf("status = %q, want ready after clean temporary connection close", acc.Status)
	}
	rawSess, err := acc.SessionBytes()
	if err != nil || string(rawSess) != string(driver.result.SessionBytes) {
		t.Fatalf("decrypted session mismatch: err=%v got=%q", err, string(rawSess))
	}
	// Session must be stored encrypted, never plaintext.
	client.AssertDatabaseMissing("accounts", db.Values{"session_encrypted": string(driver.result.SessionBytes)})

	// Another user attempting to connect the same Telegram Personal account is rejected.
	mgr.SetDriver(&fakeLoginDriver{
		result: driver.result,
	})
	resp2 := client.ActingAs(&stranger).PostJSON("/accounts/personal/login", map[string]any{
		"method": "qr",
	}).AssertOK()
	var takeover mtproto.LoginSessionView
	_ = json.Unmarshal([]byte(resp2.Body), &takeover)
	failedView := waitLoginState(t, mgr, stranger.ID, takeover.ID, mtproto.LoginStateFailed)
	if !strings.Contains(failedView.Error, "already registered") {
		t.Fatalf("expected ownership conflict error, got %q", failedView.Error)
	}
}

func TestPersonalLoginPhoneFlowMasksPhoneAndRespectsTTL(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User)

	mgr := services.From(client.Context()).MTProto
	mgr.SetCredentials(12345, "test-api-hash")
	driver := &fakeLoginDriver{
		result: mtproto.AuthenticatedUser{
			TelegramID:   666222333,
			Username:     "bob_personal",
			DisplayName:  "Bob",
			SessionBytes: []byte(`{"Version":1,"Data":{"DC":5}}`),
		},
	}
	mgr.SetDriver(driver)

	// Missing phone rejected.
	client.ActingAs(&owner).PostJSON("/accounts/personal/login", map[string]any{
		"method": "phone",
	}).AssertStatus(http.StatusUnprocessableEntity)

	resp := client.ActingAs(&owner).PostJSON("/accounts/personal/login", map[string]any{
		"method": "phone",
		"phone":  "+15551234567",
	}).AssertOK()
	var sess mtproto.LoginSessionView
	_ = json.Unmarshal([]byte(resp.Body), &sess)

	waitLoginState(t, mgr, owner.ID, sess.ID, mtproto.LoginStateCodeRequired)

	client.ActingAs(&owner).PostJSON("/accounts/personal/login/"+sess.ID+"/code", map[string]any{
		"code": "54321",
	}).AssertOK()

	done := waitLoginState(t, mgr, owner.ID, sess.ID, mtproto.LoginStateCompleted)
	acc, err := model.Find[models.Account](client.Context(), done.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(acc.MetaJSON, "555123") || acc.Meta().PhoneHint != "+15••••4567" {
		t.Fatalf("phone hint = %q meta=%s, want masked +15••••4567 without raw phone", acc.Meta().PhoneHint, acc.MetaJSON)
	}

	// Short TTL expires unanswered session cleanly.
	mgr.SetTTL(50 * time.Millisecond)
	mgr.SetDriver(&fakeLoginDriver{blockUntil: make(chan struct{})})
	respExp := client.ActingAs(&owner).PostJSON("/accounts/personal/login", map[string]any{
		"method": "qr",
	}).AssertOK()
	var expSess mtproto.LoginSessionView
	_ = json.Unmarshal([]byte(respExp.Body), &expSess)
	waitLoginState(t, mgr, owner.ID, expSess.ID, mtproto.LoginStateExpired)
}

func TestMTProtoDialogSyncUpsertAndOnDemandSyncRequest(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User)
	stranger := client.Create(factories.User)

	personal := client.Create(factories.Account, func(p *models.Account) {
		p.OwnerUserID = owner.ID
		p.Kind = models.AccountKindPersonal
		p.Username = "sync_user"
		p.PublicID = nil
		p.Enabled = true
		p.WriteEnabled = false
		p.Status = models.AccountStatusConnected
	})

	var adminRights tg.ChatAdminRights
	adminRights.SetDeleteMessages(true)
	adminRights.SetPinMessages(true)

	ch := &tg.Channel{
		ID:         123456,
		AccessHash: 999888777,
		Title:      "Protected Broadcast",
		Username:   "prot_chan",
		Broadcast:  true,
		Noforwards: true,
	}
	mg := &tg.Channel{
		ID:         654321,
		AccessHash: 111222333,
		Title:      "Ops Supergroup",
		Megagroup:  true,
	}
	mg.SetAdminRights(adminRights)

	grp := &tg.Chat{
		ID:      77788,
		Title:   "Small Team",
		Creator: true,
	}

	resp := &tg.MessagesDialogs{
		Dialogs: []tg.DialogClass{
			&tg.Dialog{Peer: &tg.PeerChannel{ChannelID: ch.ID}, TopMessage: 10},
			&tg.Dialog{Peer: &tg.PeerChannel{ChannelID: mg.ID}, TopMessage: 20},
			&tg.Dialog{Peer: &tg.PeerChat{ChatID: grp.ID}, TopMessage: 30},
		},
		Chats: []tg.ChatClass{ch, mg, grp},
	}

	discovered, _, _, _ := mtproto.ExtractDialogs(resp)
	if len(discovered) != 3 {
		t.Fatalf("discovered = %d, want 3", len(discovered))
	}

	n, err := mtproto.UpsertTargets(client.Context(), personal.ID, discovered)
	if err != nil || n != 3 {
		t.Fatalf("UpsertTargets = (%d, %v), want (3, nil)", n, err)
	}

	chanTarget, err := mtproto.LookupTargetByChat(client.Context(), personal.ID, mtproto.BotAPIChannelID(ch.ID))
	if err != nil || chanTarget == nil {
		t.Fatalf("channel target missing: %v", err)
	}
	if chanTarget.Managed || chanTarget.ChatType != models.ChatTypeChannel || !chanTarget.Permissions().HasProtectedContent || chanTarget.AccessHash == nil || *chanTarget.AccessHash != 999888777 {
		t.Fatalf("channel target = %+v perms=%+v", chanTarget, chanTarget.Permissions())
	}

	// Opt-in to manage the channel, then re-sync with renamed title: Managed must stay true.
	chanTarget.Managed = true
	if err := model.Save(client.Context(), chanTarget); err != nil {
		t.Fatal(err)
	}
	ch.Title = "Protected Broadcast v2"
	discovered2, _, _, _ := mtproto.ExtractDialogs(resp)
	if _, err := mtproto.UpsertTargets(client.Context(), personal.ID, discovered2); err != nil {
		t.Fatal(err)
	}
	reloaded, err := model.Find[models.AccountTarget](client.Context(), chanTarget.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.Managed || reloaded.Title != "Protected Broadcast v2" {
		t.Fatalf("reloaded target = managed:%t title:%q, want managed:true title:Protected Broadcast v2", reloaded.Managed, reloaded.Title)
	}

	// Admin supergroup has CanDeleteMessages=true & CanPinMessages=true.
	mgTarget, err := mtproto.LookupTargetByChat(client.Context(), personal.ID, mtproto.BotAPIChannelID(mg.ID))
	if err != nil || mgTarget == nil || mgTarget.Role != models.RoleAdministrator || !mgTarget.Permissions().CanDeleteMessages {
		t.Fatalf("megagroup target = %+v", mgTarget)
	}

	// On-demand dialog sync request endpoint sets meta.SyncRequestedAt and enforces ownership.
	id := strconv.FormatInt(personal.ID, 10)
	client.ActingAs(&stranger).Post("/accounts/"+id+"/dialogs/sync", url.Values{}).AssertNotFound()
	client.ActingAs(&owner).From("/account_targets?account="+id).
		Post("/accounts/"+id+"/dialogs/sync", url.Values{}).
		AssertRedirect("/account_targets?account="+id).
		AssertFlash("notification.status", "success")

	freshAcc, err := model.Find[models.Account](client.Context(), personal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if freshAcc.Meta().SyncRequestedAt == "" {
		t.Fatal("expected sync_requested_at to be set after POST /dialogs/sync")
	}
}

type fakeMediaFetcher struct {
	mediaKind string
	filename  string
	content   string
	err       error
}

func (f *fakeMediaFetcher) FetchMedia(_ context.Context, _ *models.AccountTarget, _ int64, _ int64, dst io.Writer) (mtproto.FetchedMedia, error) {
	if f.err != nil {
		return mtproto.FetchedMedia{}, f.err
	}
	n, err := io.WriteString(dst, f.content)
	if err != nil {
		return mtproto.FetchedMedia{}, err
	}

	return mtproto.FetchedMedia{
		MediaKind: f.mediaKind,
		Filename:  f.filename,
		Size:      int64(n),
	}, nil
}

func TestPersonalReadPlusBotWriteBoundedMediaBridgeAndGuardrails(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	relayBot := client.Create(factories.Account, func(b *models.Account) {
		b.OwnerUserID = owner.ID
		b.TelegramID = fake.botID
		b.Username = "bridge_bot"
		b.PublicID = new("bridge-bot")
		b.Enabled = true
		b.WriteEnabled = true
		b.Status = models.AccountStatusOK
	})
	destChan := client.Create(factories.AccountTarget, func(target *models.AccountTarget) {
		target.AccountID = relayBot.ID
		target.TelegramChatID = -100900111
		target.ChatType = models.ChatTypeChannel
		target.Title = "Mirror Dest"
		target.Managed = true
		target.Role = models.RoleAdministrator
		target.SetPermissions(models.TargetPermissions{CanPostMessages: true})
	})

	personal := client.Create(factories.Account, func(p *models.Account) {
		p.OwnerUserID = owner.ID
		p.Kind = models.AccountKindPersonal
		p.TelegramID = 777888999
		p.Username = "watcher_personal"
		p.PublicID = nil
		p.Enabled = true
		p.WriteEnabled = false // Read-only safe mode!
		p.Status = models.AccountStatusConnected
	})
	srcHash := int64(555666777)
	srcChan := client.Create(factories.AccountTarget, func(target *models.AccountTarget) {
		target.AccountID = personal.ID
		target.TelegramChatID = -100800111
		target.ChatType = models.ChatTypeChannel
		target.Title = "Watched Source"
		target.Username = "watched_src"
		target.Managed = true
		target.Role = models.RoleMember
		target.AccessHash = &srcHash
	})
	// Also make Personal watch destChan to prove cross-account anti-loop!
	watchedDest := client.Create(factories.AccountTarget, func(target *models.AccountTarget) {
		target.AccountID = personal.ID
		target.TelegramChatID = destChan.TelegramChatID
		target.ChatType = models.ChatTypeChannel
		target.Title = "Mirror Dest"
		target.Managed = true
		target.Role = models.RoleMember
	})

	// Configure reupload_media relay on srcChan -> destChan via relayBot.
	binding := models.PluginBinding{
		AccountID:     personal.ID,
		TargetID:      new(srcChan.ID),
		TargetKey:     srcChan.ID,
		PluginKey:     plugins.MessageRelayKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 1,
		Enabled:       true,
		ConfigJSON:    `{"routes":[{"name":"Photo Bridge","delivery_mode":"relay_bot","relay_bot_id":"` + strconv.FormatInt(relayBot.ID, 10) + `","dest_target_id":"` + strconv.FormatInt(destChan.ID, 10) + `","media_strategy":"reupload_media","kinds":[],"include_keywords":[],"silent":false}]}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}
	// Reverse route on watchedDest -> srcChan to confirm anti-loop blocks bouncing.
	revBinding := models.PluginBinding{
		AccountID:     personal.ID,
		TargetID:      new(watchedDest.ID),
		TargetKey:     watchedDest.ID,
		PluginKey:     plugins.MessageRelayKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 1,
		Enabled:       true,
		ConfigJSON:    `{"routes":[{"name":"Reverse","delivery_mode":"relay_bot","relay_bot_id":"` + strconv.FormatInt(relayBot.ID, 10) + `","dest_target_id":"` + strconv.FormatInt(destChan.ID, 10) + `","media_strategy":"text_and_link","kinds":[],"include_keywords":[],"silent":false}]}`,
	}
	if err := model.Create(client.Context(), &revBinding); err != nil {
		t.Fatal(err)
	}

	// 1. Ingest MTProto photo message from Personal channel.
	if err := actions.IngestPersonalEvent(client.Context(), &personal, plugins.Event{
		Kind:      plugins.EventChannelPost,
		AccountID: personal.ID,
		ChatID:    srcChan.TelegramChatID,
		ChatType:  models.ChatTypeChannel,
		MessageID: 501,
		Caption:   "Photo caption!",
		MediaKind: "photo",
	}); err != nil {
		t.Fatal(err)
	}

	// Bot worker ProcessNext MUST NOT steal reupload_media tasks!
	botProcessed, err := actions.ProcessNext(client.Context())
	if err != nil || botProcessed {
		t.Fatalf("Bot ProcessNext claimed reupload_media task: (%t, %v)", botProcessed, err)
	}

	// MTProto bridge streams photo to Bot API sendPhoto.
	pacer := actions.NewPacer(actions.DefaultPrivateCooldown)
	bridge := mtproto.NewBridge()
	fetcher := &fakeMediaFetcher{
		mediaKind: "photo",
		filename:  "photo_501.jpg",
		content:   "fake-jpeg-binary-payload",
	}
	processed, _, err := actions.ProcessNextMTProtoTask(client.Context(), personal.ID, pacer, bridge, fetcher, nil)
	if err != nil || !processed {
		t.Fatalf("ProcessNextMTProtoTask = (%t, %v), want (true, nil)", processed, err)
	}

	photos := fake.callsFor("sendPhoto")
	if len(photos) != 1 {
		t.Fatalf("sendPhoto calls = %d, want 1", len(photos))
	}
	if photos[0].Body["chat_id"] != strconv.FormatInt(destChan.TelegramChatID, 10) ||
		photos[0].Body["caption"] != "Photo caption!" ||
		photos[0].Body["filename"] != "photo_501.jpg" ||
		photos[0].Body["file_content"] != "fake-jpeg-binary-payload" {
		t.Fatalf("multipart sendPhoto body = %+v", photos[0].Body)
	}

	// Cross-account anti-loop: Bot sent message_id 99 into destChan; Personal
	// seeing message_id 99 in destChan must NOT re-enqueue a bounce task!
	if err := actions.IngestPersonalEvent(client.Context(), &personal, plugins.Event{
		Kind:      plugins.EventChannelPost,
		AccountID: personal.ID,
		ChatID:    destChan.TelegramChatID,
		ChatType:  models.ChatTypeChannel,
		MessageID: 99,
		Text:      "Photo caption!",
	}); err != nil {
		t.Fatal(err)
	}
	pendingBounce, err := model.Query[models.DeliveryTask]().
		WhereEq("account_id", personal.ID).
		WhereEq("status", models.TaskPending).
		Count(client.Context())
	if err != nil || pendingBounce != 0 {
		t.Fatalf("cross-account anti-loop failed: pendingBounce=%d err=%v", pendingBounce, err)
	}

	// 2. Oversized media (> MEDIA_BRIDGE_MAX_MB) fails cleanly without calling Bot API.
	services.From(client.Context()).MediaBridgeMaxMB = 1
	oversized := models.DeliveryTask{
		AccountID:         personal.ID,
		ExecutorAccountID: relayBot.ID,
		TargetID:          new(srcChan.ID),
		PluginKey:         plugins.MessageRelayKey,
		DedupeKey:         "oversized-test",
		DestChatID:        destChan.TelegramChatID,
		DestChatType:      models.ChatTypeChannel,
		ActionType:        models.TaskActionReuploadMedia,
		Status:            models.TaskPending,
	}
	oversized.SetPayload(models.TaskPayload{FromChatID: srcChan.TelegramChatID, MessageID: 502, MediaKind: "document"})
	if err := model.Create(client.Context(), &oversized); err != nil {
		t.Fatal(err)
	}
	hugeFetcher := &fakeMediaFetcher{
		mediaKind: "document",
		filename:  "huge.bin",
		content:   strings.Repeat("A", (1<<20)+1024),
	}
	client.Travel(4 * time.Second)
	if _, _, err := actions.ProcessNextMTProtoTask(client.Context(), personal.ID, pacer, bridge, hugeFetcher, nil); err != nil {
		t.Fatal(err)
	}
	gotOver, _ := model.Find[models.DeliveryTask](client.Context(), oversized.ID)
	if gotOver.Status != models.TaskFailed || gotOver.ResultCode == nil || *gotOver.ResultCode != "media_too_large" {
		t.Fatalf("oversized task = %+v, want failed/media_too_large", gotOver)
	}
	if len(fake.callsFor("sendDocument")) != 0 {
		t.Fatal("oversized media must not call Bot API sendDocument")
	}

	// 3. Protected content (has_protected_content=true) is hard-rejected.
	srcChan.SetPermissions(models.TargetPermissions{HasProtectedContent: true})
	if err := model.Save(client.Context(), &srcChan); err != nil {
		t.Fatal(err)
	}
	protTask := models.DeliveryTask{
		AccountID:         personal.ID,
		ExecutorAccountID: relayBot.ID,
		TargetID:          new(srcChan.ID),
		PluginKey:         plugins.MessageRelayKey,
		DedupeKey:         "protected-test",
		DestChatID:        destChan.TelegramChatID,
		DestChatType:      models.ChatTypeChannel,
		ActionType:        models.TaskActionReuploadMedia,
		Status:            models.TaskPending,
	}
	protTask.SetPayload(models.TaskPayload{FromChatID: srcChan.TelegramChatID, MessageID: 503, MediaKind: "photo"})
	if err := model.Create(client.Context(), &protTask); err != nil {
		t.Fatal(err)
	}
	if _, _, err := actions.ProcessNextMTProtoTask(client.Context(), personal.ID, pacer, bridge, fetcher, nil); err != nil {
		t.Fatal(err)
	}
	gotProt, _ := model.Find[models.DeliveryTask](client.Context(), protTask.ID)
	if gotProt.Status != models.TaskFailed || gotProt.ResultCode == nil || *gotProt.ResultCode != "protected_content" {
		t.Fatalf("protected task = %+v, want failed/protected_content", gotProt)
	}

	// 4. MEDIA_BRIDGE_MAX_MB=0 cancels pending reupload tasks with media_bridge_disabled.
	srcChan.SetPermissions(models.TargetPermissions{HasProtectedContent: false})
	_ = model.Save(client.Context(), &srcChan)
	services.From(client.Context()).MediaBridgeMaxMB = 0
	offTask := models.DeliveryTask{
		AccountID:         personal.ID,
		ExecutorAccountID: relayBot.ID,
		TargetID:          new(srcChan.ID),
		PluginKey:         plugins.MessageRelayKey,
		DedupeKey:         "bridge-off-test",
		DestChatID:        destChan.TelegramChatID,
		DestChatType:      models.ChatTypeChannel,
		ActionType:        models.TaskActionReuploadMedia,
		Status:            models.TaskPending,
	}
	offTask.SetPayload(models.TaskPayload{FromChatID: srcChan.TelegramChatID, MessageID: 504, MediaKind: "photo"})
	_ = model.Create(client.Context(), &offTask)
	if _, _, err := actions.ProcessNextMTProtoTask(client.Context(), personal.ID, pacer, bridge, fetcher, nil); err != nil {
		t.Fatal(err)
	}
	gotOff, _ := model.Find[models.DeliveryTask](client.Context(), offTask.ID)
	if gotOff.Status != models.TaskCancelled || gotOff.ResultCode == nil || *gotOff.ResultCode != "media_bridge_disabled" {
		t.Fatalf("bridge-off task = %+v, want cancelled/media_bridge_disabled", gotOff)
	}
}

type fakePersonalWriter struct {
	sentTexts []string
	forwards  int
	deletes   int
}

func (w *fakePersonalWriter) SendText(_ context.Context, _ *models.AccountTarget, text string, _ int64, _ bool) (int64, error) {
	w.sentTexts = append(w.sentTexts, text)
	return int64(300 + len(w.sentTexts)), nil
}

func (w *fakePersonalWriter) ForwardMessage(_ context.Context, _, _ *models.AccountTarget, _ int64, _, _ bool) (int64, error) {
	w.forwards++
	return int64(400 + w.forwards), nil
}

func (w *fakePersonalWriter) DeleteMessage(_ context.Context, _ *models.AccountTarget, _ int64) error {
	w.deletes++
	return nil
}

func TestPersonalWriteGuardrailDirectDeliveryAndSingleInstanceLock(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User)

	personal := client.Create(factories.Account, func(p *models.Account) {
		p.OwnerUserID = owner.ID
		p.Kind = models.AccountKindPersonal
		p.Username = "writer_personal"
		p.PublicID = nil
		p.Enabled = true
		p.WriteEnabled = false
		p.Status = models.AccountStatusConnected
	})
	group := client.Create(factories.AccountTarget, func(target *models.AccountTarget) {
		target.AccountID = personal.ID
		target.TelegramChatID = -100777555
		target.ChatType = models.ChatTypeSupergroup
		target.Title = "Personal Group"
		target.Managed = true
		target.Role = models.RoleAdministrator
		target.SetPermissions(models.TargetPermissions{CanSendMessages: true, CanDeleteMessages: true})
	})

	// While write_enabled=false, chat_guard is unsupported.
	capCtxRO, err := capabilities.LoadContext(client.Context(), personal, &group)
	if err != nil {
		t.Fatal(err)
	}
	guard, _ := plugins.Lookup(plugins.ChatGuardKey)
	if rep := guard.Evaluate(capCtxRO); rep.Level != plugins.SupportUnsupported {
		t.Fatalf("read-only personal chat_guard = %q, want unsupported", rep.Level)
	}

	// Unlock write_enabled=true via Settings endpoint -> unlocks full support!
	id := strconv.FormatInt(personal.ID, 10)
	client.ActingAs(&owner).From("/account_settings?account="+id).
		PostJSON("/accounts/"+id+"/write-enabled", map[string]any{"write_enabled": true}).
		AssertRedirect("/account_settings?account="+id).
		AssertFlash("notification.status", "success")

	unlocked, _ := model.Find[models.Account](client.Context(), personal.ID)
	capCtxRW, _ := capabilities.LoadContext(client.Context(), unlocked, &group)
	if rep := guard.Evaluate(capCtxRW); rep.Level != plugins.SupportFull {
		t.Fatalf("write-enabled personal admin chat_guard = %q, want full", rep.Level)
	}

	binding := models.PluginBinding{
		AccountID:     personal.ID,
		TargetID:      new(group.ID),
		TargetKey:     group.ID,
		PluginKey:     plugins.ChatGuardKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 1,
		Enabled:       true,
		ConfigJSON:    `{"welcome_enabled":false,"keyword_rules":[{"keywords":["ping"],"match_mode":"contains","reply_text":"pong","delete_trigger":true,"silent":false}],"schedules":[]}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	// Ingest keyword event -> enqueues send_text + delete_message executed by personal.
	if err := actions.IngestPersonalEvent(client.Context(), &unlocked, plugins.Event{
		Kind:      plugins.EventMessage,
		AccountID: personal.ID,
		ChatID:    group.TelegramChatID,
		ChatType:  models.ChatTypeSupergroup,
		MessageID: 44,
		Text:      "ping please",
	}); err != nil {
		t.Fatal(err)
	}

	writer := &fakePersonalWriter{}
	pacer := actions.NewPacer(actions.DefaultPrivateCooldown)

	// 1st call delivers send_text; 2nd call waits for 2s Personal cooldown!
	processed, _, err := actions.ProcessNextMTProtoTask(client.Context(), personal.ID, pacer, nil, nil, writer)
	if err != nil || !processed {
		t.Fatalf("first personal write = (%t, %v)", processed, err)
	}
	processed, wait, err := actions.ProcessNextMTProtoTask(client.Context(), personal.ID, pacer, nil, nil, writer)
	if err != nil || processed || wait <= 0 {
		t.Fatalf("expected 2s personal cooldown wait, got (%t, %v, %v)", processed, wait, err)
	}

	// Travel past 2s cooldown -> executes delete_message!
	client.Travel(actions.DefaultPersonalCooldown + 100*time.Millisecond)
	processed, _, err = actions.ProcessNextMTProtoTask(client.Context(), personal.ID, pacer, nil, nil, writer)
	if err != nil || !processed {
		t.Fatalf("second personal write = (%t, %v)", processed, err)
	}
	if len(writer.sentTexts) != 1 || writer.sentTexts[0] != "pong" || writer.deletes != 1 {
		t.Fatalf("writer calls = texts:%v deletes:%d, want [pong], 1", writer.sentTexts, writer.deletes)
	}

	// Switching back to Read-only Safe Mode cancels queued Personal writes immediately.
	pendingWrite := models.DeliveryTask{
		AccountID:         personal.ID,
		ExecutorAccountID: personal.ID,
		TargetID:          new(group.ID),
		PluginKey:         plugins.ChatGuardKey,
		DedupeKey:         "cancel-on-readonly",
		DestChatID:        group.TelegramChatID,
		DestChatType:      models.ChatTypeSupergroup,
		ActionType:        models.TaskActionSendText,
		Status:            models.TaskPending,
	}
	pendingWrite.SetPayload(models.TaskPayload{Text: "should cancel"})
	_ = model.Create(client.Context(), &pendingWrite)

	client.ActingAs(&owner).From("/account_settings?account="+id).
		PostJSON("/accounts/"+id+"/write-enabled", map[string]any{"write_enabled": false}).
		AssertRedirect("/account_settings?account=" + id)

	cancelled, _ := model.Find[models.DeliveryTask](client.Context(), pendingWrite.ID)
	if cancelled.Status != models.TaskCancelled {
		t.Fatalf("pending write after disabling write_enabled = %q, want cancelled", cancelled.Status)
	}

	// Single-instance flock test.
	lockPath := filepath.Join(t.TempDir(), "telegram-mtproto.lock")
	release, err := mtproto.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("first AcquireLock failed: %v", err)
	}
	if _, err := mtproto.AcquireLock(lockPath); !errors.Is(err, mtproto.ErrRuntimeAlreadyLocked) {
		t.Fatalf("second AcquireLock err = %v, want ErrRuntimeAlreadyLocked", err)
	}
	release()
	release2, err := mtproto.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("re-acquire after release failed: %v", err)
	}
	release2()
}
