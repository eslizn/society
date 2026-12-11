package feature_test

import (
	"net/url"
	"strconv"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/actions"
	"app/database/factories"
	"app/models"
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
	bot := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.PublicID = "public-test-bot"
		bot.Enabled = true
		bot.WebhookStatus = models.WebhookOK
	})
	client.Create(factories.BotMember, func(member *models.BotMember) {
		member.BotID = bot.ID
		member.TelegramUserID = 4242
	})
	moduleRow := models.BotModule{
		BotID:         bot.ID,
		ModuleKey:     "file_reply",
		SchemaVersion: 1,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document","photo","video","audio"],"silent":false}`,
	}
	if err := model.Create(client.Context(), &moduleRow); err != nil {
		t.Fatal(err)
	}

	hook := "/api/hooks/telegram/public-test-bot"
	payload := documentPayload(501, 4242, false)
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON(hook, payload).AssertOK()
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON(hook, payload).AssertOK()

	client.AssertDatabaseHas("telegram_updates", db.Values{
		"bot_id": bot.ID, "update_id": 501, "status": models.UpdatePending, "file_id": "FILE123",
	})
	rows, err := model.Query[models.TelegramUpdate]().WhereEq("bot_id", bot.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("inbox rows = %d, want exactly 1 after redelivery", len(rows))
	}

	processed, err := actions.ProcessNext(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !processed {
		t.Fatal("ProcessNext processed nothing, want the stored update")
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

	stored, err := model.Find[models.TelegramUpdate](client.Context(), rows[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != models.UpdateDone || stored.FileID != "" {
		t.Fatalf("stored row = status %q file_id %q, want done with payload cleared", stored.Status, stored.FileID)
	}
}

func TestWebhookRejectsBadSecretAndStrangers(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	bot := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.PublicID = "public-test-bot"
		bot.Enabled = true
		bot.WebhookStatus = models.WebhookOK
	})
	moduleRow := models.BotModule{
		BotID:         bot.ID,
		ModuleKey:     "file_reply",
		SchemaVersion: 1,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false}`,
	}
	if err := model.Create(client.Context(), &moduleRow); err != nil {
		t.Fatal(err)
	}

	hook := "/api/hooks/telegram/public-test-bot"
	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", "wrong-secret").
		PostJSON(hook, documentPayload(601, 4242, false)).AssertNotFound()

	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON(hook, documentPayload(602, 9999, false)).AssertOK()

	rows, err := model.Query[models.TelegramUpdate]().WhereEq("bot_id", bot.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("inbox rows = %d, want 0 for bad secret and non-member", len(rows))
	}
}

func TestWorkerFallsBackToVerifiedSourceLink(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)
	fake.failAttachments = true

	owner := client.Create(factories.User)
	bot := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.PublicID = "public-test-bot"
		bot.Enabled = true
		bot.WebhookStatus = models.WebhookOK
	})
	client.Create(factories.BotMember, func(member *models.BotMember) {
		member.BotID = bot.ID
		member.TelegramUserID = 4242
	})
	moduleRow := models.BotModule{
		BotID:         bot.ID,
		ModuleKey:     "file_reply",
		SchemaVersion: 1,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false}`,
	}
	if err := model.Create(client.Context(), &moduleRow); err != nil {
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

	rows, err := model.Query[models.TelegramUpdate]().WhereEq("bot_id", bot.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != models.UpdateDone || rows[0].ResultCode == nil || *rows[0].ResultCode != "source_link" {
		t.Fatalf("row = %+v, want done/source_link", rows)
	}
}

func TestWorkerSkipsSendAfterMemberRevoked(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)

	owner := client.Create(factories.User)
	bot := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.PublicID = "public-test-bot"
		bot.Enabled = true
		bot.WebhookStatus = models.WebhookOK
	})
	client.Create(factories.BotMember, func(member *models.BotMember) {
		member.BotID = bot.ID
		member.TelegramUserID = 4242
	})
	moduleRow := models.BotModule{
		BotID:         bot.ID,
		ModuleKey:     "file_reply",
		SchemaVersion: 1,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false}`,
	}
	if err := model.Create(client.Context(), &moduleRow); err != nil {
		t.Fatal(err)
	}

	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/public-test-bot", documentPayload(801, 4242, false)).AssertOK()

	botID := strconv.FormatInt(bot.ID, 10)
	client.ActingAs(&owner).Post("/bots/"+botID+"/members/remove", url.Values{
		"telegram_user_id": {"4242"},
	}).AssertRedirect("/bot_members?bot=" + botID)

	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}
	if got := len(fake.callsFor("sendDocument")); got != 0 {
		t.Fatalf("sendDocument calls = %d, want 0 after revocation", got)
	}

	rows, err := model.Query[models.TelegramUpdate]().WhereEq("bot_id", bot.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != models.UpdateCancelled {
		t.Fatalf("row = %+v, want cancelled", rows)
	}
}

func TestWorkerMarksUnconfirmedSendUnknownAndNeverResends(t *testing.T) {
	client := tests.New(t)
	fake := newTelegramFake(t)
	fake.install(client)
	fake.dropSends = true

	owner := client.Create(factories.User)
	bot := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.PublicID = "public-test-bot"
		bot.Enabled = true
		bot.WebhookStatus = models.WebhookOK
	})
	client.Create(factories.BotMember, func(member *models.BotMember) {
		member.BotID = bot.ID
		member.TelegramUserID = 4242
	})
	moduleRow := models.BotModule{
		BotID:         bot.ID,
		ModuleKey:     "file_reply",
		SchemaVersion: 1,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false}`,
	}
	if err := model.Create(client.Context(), &moduleRow); err != nil {
		t.Fatal(err)
	}

	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/public-test-bot", documentPayload(901, 4242, false)).AssertOK()

	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}

	rows, err := model.Query[models.TelegramUpdate]().WhereEq("bot_id", bot.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != models.UpdateDeliveryUnknown {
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
	bot := client.Create(factories.Bot, func(bot *models.Bot) {
		bot.OwnerUserID = owner.ID
		bot.PublicID = "public-test-bot"
		bot.Enabled = true
		bot.WebhookStatus = models.WebhookOK
	})
	client.Create(factories.BotMember, func(member *models.BotMember) {
		member.BotID = bot.ID
		member.TelegramUserID = 4242
	})
	moduleRow := models.BotModule{
		BotID:         bot.ID,
		ModuleKey:     "file_reply",
		SchemaVersion: 1,
		Enabled:       true,
		ConfigJSON:    `{"kinds":["document"],"silent":false}`,
	}
	if err := model.Create(client.Context(), &moduleRow); err != nil {
		t.Fatal(err)
	}

	client.WithHeader("X-Telegram-Bot-Api-Secret-Token", webhookSecret).
		PostJSON("/api/hooks/telegram/public-test-bot", documentPayload(1001, 4242, false)).AssertOK()

	if _, err := actions.ProcessNext(client.Context()); err != nil {
		t.Fatal(err)
	}

	rows, err := model.Query[models.TelegramUpdate]().WhereEq("bot_id", bot.ID).Get(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != models.UpdatePending || rows[0].NextAttemptAt == nil {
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

	stored, err := model.Find[models.TelegramUpdate](client.Context(), rows[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != models.UpdateDone {
		t.Fatalf("stored status = %q, want done after retry delay", stored.Status)
	}
}
