package feature_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/actions"
	"app/database/factories"
	"app/models"
	"app/plugins"
	"app/telegram"
	"app/tests"
)

const webhookSecret = "test-webhook-secret"

func documentPayload(updateID, fromID int64, withSource bool) map[string]any {
	message := map[string]any{
		"message_id": 10,
		"from":       map[string]any{"id": fromID},
		"chat":       map[string]any{"id": fromID, "type": "private"},
		"document":   map[string]any{"file_id": "FILE123", "file_unique_id": "UNIQUE123"},
	}
	if withSource {
		message["forward_origin"] = map[string]any{
			"type":       "channel",
			"chat":       map[string]any{"id": -1001234567, "type": "channel", "username": "publicchan"},
			"message_id": 77,
		}
	}

	return map[string]any{"update_id": updateID, "message": message}
}

func TestWebhookStoresAuthorizedAttachmentOnceAndWorkerEchoesIt(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.PublicID = new("public-test-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = acc.ID
		member.TelegramUserID = 4242
	})
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document","photo","video","audio"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	hook := "/api/hooks/telegram/public-test-bot"
	payload := documentPayload(501, 4242, false)
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON(hook, payload).AssertOK()
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON(hook, payload).AssertOK()

	rows, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("task rows = %d, want exactly 1 after redelivery", len(rows))
	}
	if rows[0].Status != models.TaskPending || rows[0].Payload().FileID != "FILE123" {
		t.Fatalf("stored task = %+v, want pending with FILE123", rows[0])
	}

	processed, err := actions.ProcessNext(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !processed {
		t.Fatal("ProcessNext processed nothing, want the stored task")
	}

	sends := fake.callsFor("sendDocument")
	if len(sends) != 1 {
		t.Fatalf("sendDocument calls = %d, want 1", len(sends))
	}
	if sends[0].Body["document"] != "FILE123" {
		t.Fatalf("sendDocument document = %v, want FILE123", sends[0].Body["document"])
	}
	if sends[0].Body["chat_id"] != float64(4242) {
		t.Fatalf("sendDocument chat_id = %v, want 4242", sends[0].Body["chat_id"])
	}
	reply, _ := sends[0].Body["reply_parameters"].(map[string]any)
	if reply["message_id"] != float64(10) {
		t.Fatalf("reply_parameters = %v, want message_id 10", sends[0].Body["reply_parameters"])
	}
	if got := len(fake.callsFor("getFile")); got != 0 {
		t.Fatalf("getFile calls = %d, want 0: file bodies must not be downloaded", got)
	}

	stored, err := model.Find[models.DeliveryTask](client.Context(), rows[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != models.TaskDone || stored.Payload().FileID != "" {
		t.Fatalf("stored row = status %q payload %s, want done with payload cleared", stored.Status, stored.PayloadJSON)
	}
}

func TestWebhookRejectsBadSecretAndStrangers(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.PublicID = new("public-test-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	hook := "/api/hooks/telegram/public-test-bot"
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", "wrong-secret").
		PostJSON(hook, documentPayload(601, 4242, false)).AssertNotFound()

	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON(hook, documentPayload(602, 9999, false)).AssertOK()

	rows, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("task rows = %d, want 0 for bad secret and non-member", len(rows))
	}
}

func TestWorkerFallsBackToVerifiedSourceLink(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)
	fake.failAttachments = true

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.PublicID = new("public-test-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = acc.ID
		member.TelegramUserID = 4242
	})
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/public-test-bot", documentPayload(701, 4242, true)).AssertOK()

	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}

	if got := len(fake.callsFor("sendDocument")); got != 1 {
		t.Fatalf("sendDocument attempts = %d, want 1", got)
	}
	if got := len(fake.callsFor("getChat")); got != 1 {
		t.Fatalf("getChat calls = %d, want 1", got)
	}
	messages := fake.callsFor("sendMessage")
	if len(messages) != 1 {
		t.Fatalf("sendMessage calls = %d, want 1 fallback", len(messages))
	}
	if messages[0].Body["text"] != "https://t.me/publicchan/77" {
		t.Fatalf("fallback text = %v, want the public source link", messages[0].Body["text"])
	}

	rows, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != models.TaskDone || rows[0].ResultCode == nil || *rows[0].ResultCode != "source_link" {
		t.Fatalf("row = %+v, want done/source_link", rows)
	}
}

func TestWorkerSkipsSendAfterMemberRevoked(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.PublicID = new("public-test-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = acc.ID
		member.TelegramUserID = 4242
	})
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/public-test-bot", documentPayload(801, 4242, false)).AssertOK()

	accountID := strconv.FormatInt(acc.ID, 10)
	client.ActingAs(&owner).Post("/accounts/"+accountID+"/members/remove", url.Values{
		"telegram_user_id": {"4242"},
	}).AssertRedirect("/account_members?account=" + accountID)

	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}
	if got := len(fake.callsFor("sendDocument")); got != 0 {
		t.Fatalf("sendDocument calls = %d, want 0 after revocation", got)
	}

	rows, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != models.TaskCancelled {
		t.Fatalf("row = %+v, want cancelled", rows)
	}
}

func TestWorkerMarksUnconfirmedSendUnknownAndNeverResends(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)
	fake.dropSends = true

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.PublicID = new("public-test-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = acc.ID
		member.TelegramUserID = 4242
	})
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/public-test-bot", documentPayload(901, 4242, false)).AssertOK()

	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}

	rows, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != models.TaskDeliveryUnknown {
		t.Fatalf("row = %+v, want delivery_unknown", rows)
	}

	processed, err := actions.ProcessNext(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if processed {
		t.Fatal("second ProcessNext claimed a row, want none")
	}
	if got := len(fake.callsFor("sendDocument")); got != 1 {
		t.Fatalf("sendDocument attempts = %d, want exactly 1 (no automatic resend)", got)
	}
}

func TestWorkerDefersOnRateLimit(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)
	fake.rateLimitSends = true

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.PublicID = new("public-test-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = acc.ID
		member.TelegramUserID = 4242
	})
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/public-test-bot", documentPayload(1001, 4242, false)).AssertOK()

	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}

	rows, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != models.TaskPending || rows[0].NextAttemptAt == nil {
		t.Fatalf("row = %+v, want pending with a deferred next attempt", rows)
	}

	processed, err := actions.ProcessNext(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if processed {
		t.Fatal("ProcessNext claimed a rate-limited row before its retry time")
	}

	fake.rateLimitSends = false
	client.Travel(31 * time.Second)
	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}

	stored, err := model.Find[models.DeliveryTask](client.Context(), rows[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != models.TaskDone {
		t.Fatalf("stored status = %q, want done after retry delay", stored.Status)
	}
}

func TestWorkerRefusesProtectedChannelSourceLink(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)
	fake.failAttachments = true
	fake.chatProtected = true

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.PublicID = new("public-test-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = acc.ID
		member.TelegramUserID = 4242
	})
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/public-test-bot", documentPayload(1101, 4242, true)).AssertOK()

	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}

	if got := len(fake.callsFor("getChat")); got != 1 {
		t.Fatalf("getChat calls = %d, want 1", got)
	}
	messages := fake.callsFor("sendMessage")
	if len(messages) != 1 {
		t.Fatalf("sendMessage calls = %d, want 1 undeliverable notice", len(messages))
	}
	text, _ := messages[0].Body["text"].(string)
	if text != actions.UndeliverableNotice || strings.Contains(text, "t.me") {
		t.Fatalf("fallback message = %q, want undeliverable notice without t.me link", text)
	}

	rows, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != models.TaskFailed || rows[0].ResultCode == nil || *rows[0].ResultCode != "source_unavailable" {
		t.Fatalf("row = %+v, want failed/source_unavailable", rows)
	}
}

func TestWorkerSendsUndeliverableNoticeWithoutSourceLink(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)
	fake.failAttachments = true

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.PublicID = new("public-test-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = acc.ID
		member.TelegramUserID = 4242
	})
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/public-test-bot", documentPayload(1150, 4242, false)).AssertOK()

	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}

	messages := fake.callsFor("sendMessage")
	if len(messages) != 1 || messages[0].Body["text"] != actions.UndeliverableNotice {
		t.Fatalf("sendMessage calls = %+v, want 1 undeliverable notice", messages)
	}

	rows, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != models.TaskFailed || rows[0].ResultCode == nil || *rows[0].ResultCode != "undeliverable" {
		t.Fatalf("row = %+v, want failed/undeliverable", rows)
	}
}

func TestIngestEnforcesPerAccountPendingCap(t *testing.T) {
	previousCap := actions.MaxPendingPerBot
	actions.MaxPendingPerBot = 2
	t.Cleanup(func() { actions.MaxPendingPerBot = previousCap })

	client := tests.New(t)
	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.PublicID = new("public-test-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = acc.ID
		member.TelegramUserID = 4242
	})
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	for _, updateID := range []int64{1501, 1502, 1503} {
		client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
			PostJSON("/api/hooks/telegram/public-test-bot", documentPayload(updateID, 4242, false)).AssertOK()
	}

	count, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Count(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("stored pending rows = %d, want cap of 2", count)
	}
}

func TestWorkerPacerSpacesSameChatWithoutBlockingOtherChats(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.PublicID = new("public-test-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	for _, userID := range []int64{4242, 5555} {
		client.Create(factories.AccountMember, func(member *models.AccountMember) {
			member.AccountID = acc.ID
			member.TelegramUserID = userID
		})
	}
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	hook := "/api/hooks/telegram/public-test-bot"
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON(hook, documentPayload(1601, 4242, false)).AssertOK()
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON(hook, documentPayload(1602, 4242, false)).AssertOK()
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON(hook, documentPayload(1603, 5555, false)).AssertOK()

	pacer := actions.NewPacer(actions.DefaultChatCooldown)

	// 1st call delivers chat 4242's first update.
	processed, _, err := actions.ProcessNextWithPacer(client.Context(), pacer)
	if err != nil || !processed {
		t.Fatalf("first paced call = (%t, %v), want (true, nil)", processed, err)
	}

	// 2nd call skips cooling-down chat 4242 and immediately delivers chat 5555.
	processed, _, err = actions.ProcessNextWithPacer(client.Context(), pacer)
	if err != nil || !processed {
		t.Fatalf("second paced call = (%t, %v), want (true, nil)", processed, err)
	}
	sends := fake.callsFor("sendDocument")
	if len(sends) != 2 || sends[0].Body["chat_id"] != float64(4242) || sends[1].Body["chat_id"] != float64(5555) {
		t.Fatalf("send order = %+v, want 4242 then 5555", sends)
	}

	// 3rd call waits because chat 4242's remaining update is still cooling down.
	processed, wait, err := actions.ProcessNextWithPacer(client.Context(), pacer)
	if err != nil || processed || wait <= 0 {
		t.Fatalf("third paced call = (processed:%t, wait:%v, err:%v), want (false, >0, nil)", processed, wait, err)
	}

	// Advancing past the cooldown delivers chat 4242's second update.
	client.Travel(actions.DefaultChatCooldown + 100*time.Millisecond)
	processed, _, err = actions.ProcessNextWithPacer(client.Context(), pacer)
	if err != nil || !processed {
		t.Fatalf("fourth paced call = (%t, %v), want (true, nil)", processed, err)
	}
	if got := len(fake.callsFor("sendDocument")); got != 3 {
		t.Fatalf("sendDocument calls = %d, want 3", got)
	}
}

func TestWorkerSourceLinkRateLimitResumesWithoutResendingAttachment(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)
	fake.failAttachments = true
	fake.rateLimitSendMessage = true

	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.PublicID = new("public-test-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})
	client.Create(factories.AccountMember, func(member *models.AccountMember) {
		member.AccountID = acc.ID
		member.TelegramUserID = 4242
	})
	binding := models.PluginBinding{
		AccountID:     acc.ID,
		TargetKey:     0,
		PluginKey:     plugins.FileReplyKey,
		Mode:          models.BindingModeOverride,
		SchemaVersion: 2,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false,"group_trigger":"authorized_members"}`,
	}
	if err := model.Create(client.Context(), &binding); err != nil {
		t.Fatal(err)
	}

	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/public-test-bot", documentPayload(1201, 4242, true)).AssertOK()

	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}

	rows, err := model.Query[models.DeliveryTask]().WhereEq("account_id", acc.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != models.TaskPending || rows[0].ActionType != models.TaskActionSendSourceLink || rows[0].Payload().FileID != "" {
		t.Fatalf("row = %+v, want pending send_source_link with cleared file_id", rows)
	}

	fake.rateLimitSendMessage = false
	client.Travel(31 * time.Second)
	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}

	if got := len(fake.callsFor("sendDocument")); got != 1 {
		t.Fatalf("sendDocument calls = %d, want 1 (retry must resume at source_link)", got)
	}
	if got := len(fake.callsFor("sendMessage")); got != 2 {
		t.Fatalf("sendMessage calls = %d, want 2", got)
	}

	stored, err := model.Find[models.DeliveryTask](client.Context(), rows[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != models.TaskDone || stored.ResultCode == nil || *stored.ResultCode != "source_link" {
		t.Fatalf("stored = %+v, want done/source_link", stored)
	}
}

func TestWebhookRejectsOversizedPayload(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.PublicID = new("public-test-bot")
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})

	oversized := map[string]any{
		"update_id": 1301,
		"padding":   strings.Repeat("x", (1<<20)+1024),
	}
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/public-test-bot", oversized).
		AssertStatus(http.StatusRequestEntityTooLarge)

	client.AssertDatabaseMissing("delivery_tasks", db.Values{"account_id": acc.ID})
}

func TestTelegramClientDoesNotFollowRedirects(t *testing.T) {
	followed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/leaked" {
			followed = true
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/leaked", http.StatusFound)
	}))
	defer server.Close()

	tg := telegram.New()
	tg.BaseURL = server.URL
	if _, err := tg.GetMe(t.Context(), "secret-token"); err == nil {
		t.Fatal("GetMe succeeded across redirect, want error")
	}
	if followed {
		t.Fatal("Telegram client followed HTTP redirect")
	}
}

func TestCancelPendingLeavesTerminalTasksUntouched(t *testing.T) {
	client := tests.New(t)
	owner := client.Create(factories.User)
	acc := client.Create(factories.Account, func(acc *models.Account) {
		acc.OwnerUserID = owner.ID
		acc.Enabled = true
		acc.Status = models.AccountStatusOK
	})

	doneRow := models.DeliveryTask{
		AccountID:         acc.ID,
		ExecutorAccountID: acc.ID,
		PluginKey:         plugins.FileReplyKey,
		DedupeKey:         "cancel-test-done",
		DestChatID:        4242,
		DestChatType:      models.ChatTypePrivate,
		ActionType:        models.TaskActionSendAttachment,
		Status:            models.TaskDone,
		ResultCode:        new("delivered"),
	}
	pendingRow := models.DeliveryTask{
		AccountID:         acc.ID,
		ExecutorAccountID: acc.ID,
		PluginKey:         plugins.FileReplyKey,
		DedupeKey:         "cancel-test-pending",
		DestChatID:        4242,
		DestChatType:      models.ChatTypePrivate,
		ActionType:        models.TaskActionSendAttachment,
		Status:            models.TaskPending,
	}
	pendingRow.SetPayload(models.TaskPayload{MediaKind: "document", FileID: "PENDING_FILE"})
	if err := model.Create(client.Context(), &doneRow); err != nil {
		t.Fatal(err)
	}
	if err := model.Create(client.Context(), &pendingRow); err != nil {
		t.Fatal(err)
	}

	if err := actions.CancelPendingForAccount(client.Context(), acc.ID); err != nil {
		t.Fatal(err)
	}

	gotDone, err := model.Find[models.DeliveryTask](client.Context(), doneRow.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotDone.Status != models.TaskDone || gotDone.ResultCode == nil || *gotDone.ResultCode != "delivered" {
		t.Fatalf("done row changed to %+v, want unchanged done/delivered", gotDone)
	}

	gotPending, err := model.Find[models.DeliveryTask](client.Context(), pendingRow.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotPending.Status != models.TaskCancelled || gotPending.Payload().FileID != "" || gotPending.ResultCode == nil || *gotPending.ResultCode != "account_disabled" {
		t.Fatalf("pending row = %+v, want cancelled/account_disabled with empty payload", gotPending)
	}
}
