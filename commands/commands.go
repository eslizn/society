package commands

import laravel "go.laravel.com"

var All = []laravel.Command{
	&TelegramWork{},
	&TelegramMTProto{},
	&TelegramPrune{},
	&TelegramSchedulesDispatch{},
	&TelegramWebhooksSync{},
	&AccountsTokensRefresh{},
	&AnalyticsSync{},
	&PlatformsPoll{},
	&ExecutorsReclaim{},
	&CreateUser{},
}
