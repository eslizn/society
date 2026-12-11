package factories

import (
	"crypto/rand"
	"encoding/hex"
	"math/big"

	"go.laravel.com/crypt"
	"go.laravel.com/factory"

	"app/models"
)

func randomPublicID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "public-test-bot"
	}

	return hex.EncodeToString(b)
}

func randomTelegramBotID() int64 {
	n, err := rand.Int(rand.Reader, big.NewInt(900000000000))
	if err != nil {
		return 100000001
	}

	return 100000000000 + n.Int64()
}

var Bot = factory.New(func(fake *factory.Faker) models.Bot {
	return models.Bot{
		TelegramBotID: randomTelegramBotID(),
		Username:      "test_bot",
		DisplayName:   "Test Bot",
		PublicID:      randomPublicID(),
		Token:         new(crypt.NewEncrypted("test-token")),
		WebhookSecret: new(crypt.NewEncrypted("test-webhook-secret")),
	}
})

var BotMember = factory.New(func(fake *factory.Faker) models.BotMember {
	return models.BotMember{TelegramUserID: 100000001}
})

var TelegramUpdate = factory.New(func(fake *factory.Faker) models.TelegramUpdate {
	return models.TelegramUpdate{
		UpdateID:       1,
		ModuleKey:      "file_reply",
		TelegramUserID: 100000001,
		ChatID:         100000001,
		MessageID:      10,
		MediaKind:      "document",
		FileID:         "test-file-id",
		Action:         models.ActionSendAttachment,
		Status:         models.UpdatePending,
	}
})
