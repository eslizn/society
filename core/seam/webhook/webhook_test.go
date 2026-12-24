package webhook

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
)

type stubWebhookPort struct {
	spec provider.WebhookSpec
	last provider.WebhookRequest
}

func (p *stubWebhookPort) WebhookSpec() provider.WebhookSpec { return p.spec }
func (p *stubWebhookPort) HandleWebhook(_ context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	p.last = req
	return provider.WebhookResponse{
		StatusCode:  http.StatusAccepted,
		ContentType: "text/plain",
		Body:        []byte("ok:" + string(req.Body)),
	}, nil
}

func TestRouterScopeLifecycleAnd404(t *testing.T) {
	router := NewRouter("/webhooks")
	root := scope.NewRoot("root")
	accScope := root.Child("acc-1")

	port := &stubWebhookPort{spec: provider.WebhookSpec{Methods: []string{http.MethodPost}}}
	handler := AdaptProvider(port, "/webhooks/telegram.bot/acc-1")

	// Before registration -> 404.
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhooks/telegram.bot/acc-1", strings.NewReader("hi")))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 before register, got %d", rec.Code)
	}

	if _, err := router.Register(accScope, "telegram.bot", "acc-1", handler); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if len(router.Routes()) != 1 {
		t.Fatalf("expected 1 route, got %+v", router.Routes())
	}

	// Duplicate registration fails with ErrAlreadyExists.
	if _, err := router.Register(accScope, "telegram.bot", "acc-1", handler); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("expected ErrAlreadyExists on duplicate, got %v", err)
	}

	// Active POST -> 202.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhooks/telegram.bot/acc-1", strings.NewReader("hello")))
	if rec.Code != http.StatusAccepted || rec.Body.String() != "ok:hello" {
		t.Fatalf("unexpected response: status=%d body=%q", rec.Code, rec.Body.String())
	}

	// Wrong method -> 405.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/webhooks/telegram.bot/acc-1", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET, got %d", rec.Code)
	}

	// Closing account Scope immediately removes the route -> 404.
	accScope.Close()
	if len(router.Routes()) != 0 {
		t.Fatalf("expected 0 routes after scope close, got %+v", router.Routes())
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhooks/telegram.bot/acc-1", strings.NewReader("hello")))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after scope close, got %d", rec.Code)
	}
}
