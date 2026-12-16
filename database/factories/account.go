package factories

import (
	"strconv"

	"go.laravel.com/crypt"
	"go.laravel.com/factory"

	"app/models"
)

var Account = factory.New(func(fake *factory.Faker) models.Account {
	publicID := randomPublicID()
	tgID := randomTelegramBotID()

	return models.Account{
		Platform:      models.PlatformTelegram,
		Kind:          models.AccountKindBot,
		ExternalID:    strconv.FormatInt(tgID, 10),
		TelegramID:    tgID,
		Username:      "test_bot",
		DisplayName:   "Test Bot",
		PublicID:      &publicID,
		Token:         new(crypt.NewEncrypted("test-token")),
		WebhookSecret: new(crypt.NewEncrypted("test-webhook-secret")),
		WriteEnabled:  true,
		Status:        models.AccountStatusOK,
		MetaJSON:      `{"webhook_updates_version":2}`,
	}
})

var AccountMember = factory.New(func(fake *factory.Faker) models.AccountMember {
	return models.AccountMember{TelegramUserID: 100000001}
})

var AccountTarget = factory.New(func(fake *factory.Faker) models.AccountTarget {
	return models.AccountTarget{
		Platform:        models.PlatformTelegram,
		TelegramChatID:  -1001234567890,
		ChatType:        models.ChatTypeSupergroup,
		Title:           "Test Group",
		Managed:         true,
		Role:            models.RoleAdministrator,
		PermissionsJSON: `{"can_post_messages":true,"can_send_messages":true,"can_send_media":true,"can_delete_messages":true}`,
	}
})
