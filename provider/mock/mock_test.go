package mock

import (
	"net/http"
	"testing"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/testing/societytest"
)

func TestMockProviderTCK(t *testing.T) {
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory:       NewFactory(),
		TargetSubject: domain.ConversationSubject("conv-1"),
		RoomSubject:   domain.RoomSubject("room-1"),
		UserSubject:   domain.UserSubject("user-1"),
		ContentSubj:   domain.PublicationSubject("post-1", "tok-1"),
		ShopSubject:   domain.ShopSubject("shop-1"),
		SymbolSubject: domain.SymbolSubject("SH600519"),
		WorkSubject:   domain.WorkSubject("movie:1292052"),
		AccountConfig: provider.AccountConfig{
			Config: map[string]any{"webhook_secret": "s1"},
		},
		WebhookRequest: &provider.WebhookRequest{
			Method:  http.MethodPost,
			Headers: http.Header{"X-Mock-Secret": {"s1"}},
			Body:    []byte(`{"hello":"world"}`),
		},
	})
}
