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

type errWebhookPort struct {
	resp provider.WebhookResponse
	err  error
}

func (p *errWebhookPort) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{Methods: []string{http.MethodPost}}
}
func (p *errWebhookPort) HandleWebhook(context.Context, provider.WebhookRequest) (provider.WebhookResponse, error) {
	return p.resp, p.err
}

func TestAdaptProviderErrorSanitizationAndStatusMapping(t *testing.T) {
	cases := []struct {
		name     string
		resp     provider.WebhookResponse
		err      error
		wantCode int
	}{
		{"permission-denied", provider.WebhookResponse{}, domain.WrapError(domain.ErrPermissionDenied, "secret-token-leak"), http.StatusForbidden},
		{"invalid-arg", provider.WebhookResponse{}, domain.WrapError(domain.ErrInvalidArgument, "secret-token-leak"), http.StatusBadRequest},
		{"rate-limited", provider.WebhookResponse{}, domain.WrapError(domain.ErrRateLimited, "secret-token-leak"), http.StatusTooManyRequests},
		{"not-found", provider.WebhookResponse{}, domain.WrapError(domain.ErrNotFound, "secret-token-leak"), http.StatusNotFound},
		{"account-not-ready", provider.WebhookResponse{}, domain.WrapError(domain.ErrAccountNotReady, "secret-token-leak"), http.StatusServiceUnavailable},
		{"generic-upstream", provider.WebhookResponse{}, errors.New("secret-token-leak"), http.StatusBadGateway},
		{"explicit-status", provider.WebhookResponse{StatusCode: http.StatusTeapot}, domain.WrapError(domain.ErrPermissionDenied, "secret-token-leak"), http.StatusTeapot},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := AdaptProvider(&errWebhookPort{resp: tc.resp, err: tc.err}, "/webhooks/p/a")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhooks/p/a", nil))
			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantCode)
			}
			if strings.Contains(rec.Body.String(), "secret-token-leak") {
				t.Fatalf("response leaked raw error message: %q", rec.Body.String())
			}
		})
	}
}
