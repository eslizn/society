package feature_test

import (
	"net/url"
	"testing"

	"app/database/factories"
	"app/models"
	"app/tests"
)

func TestGuestsAreSentToThePanelLogin(t *testing.T) {
	client := tests.New(t)

	client.Get("/").AssertRedirect("/login")
	client.Get("/login").AssertOK().AssertInertia("Panel/Login")
	client.Get("/bots").AssertRedirect("/login")
}

func TestASignedInUserReachesTheDashboard(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User, func(user *models.User) {
		user.Name = "Taylor"
		user.Email = "taylor@example.com"
	})

	client.ActingAs(&user).Get("/").AssertOK().AssertInertia("Panel/Dashboard").
		AssertProp("panel.user.email", "taylor@example.com").
		AssertPropMissing("panel.user.password")
	client.ActingAs(&user).Get("/login").AssertRedirect("/")
}

func TestUsersCanSignInAndOut(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User, func(user *models.User) {
		user.Email = "taylor@example.com"
	})

	client.Post("/login", url.Values{
		"email":    {user.Email},
		"password": {"password"},
	}).AssertRedirect("/")

	client.Post("/logout", url.Values{}).AssertRedirect("/login")
}

func TestFaviconDoesNotHijackLoginRedirect(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User, func(user *models.User) {
		user.Email = "taylor@example.com"
	})

	client.Get("/login").AssertOK()
	client.Get("/favicon.ico").AssertOK()

	client.Post("/login", url.Values{
		"email":    {user.Email},
		"password": {"password"},
	}).AssertRedirect("/")
}

func TestCreateUserNormalizesEmailForLogin(t *testing.T) {
	client := tests.New(t)

	client.Command("user:create Operator@Example.COM strong-secret").
		AssertSuccessful()

	client.Post("/login", url.Values{
		"email":    {"Operator@Example.COM"},
		"password": {"strong-secret"},
	}).AssertRedirect("/")
}

func TestSuccessfulLoginClearsThrottleCounter(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User, func(user *models.User) {
		user.Email = "taylor@example.com"
	})

	for range 4 {
		client.From("/login").Post("/login", url.Values{
			"email":    {user.Email},
			"password": {"wrong-password"},
		}).AssertRedirect("/login")
	}

	client.From("/login").Post("/login", url.Values{
		"email":    {user.Email},
		"password": {"password"},
	}).AssertRedirect("/")

	client.Post("/logout", url.Values{}).AssertRedirect("/login")

	// Clearing the rate limiter on success means a subsequent mistyped
	// password does not immediately hit the 5-attempt lockout.
	client.From("/login").Post("/login", url.Values{
		"email":    {user.Email},
		"password": {"wrong-password"},
	}).AssertRedirect("/login")
	client.From("/login").Post("/login", url.Values{
		"email":    {user.Email},
		"password": {"password"},
	}).AssertRedirect("/")
}

func TestTrustedProxiesResolveClientIPForLoginThrottling(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "172.16.0.0/12")

	client := tests.New(t)
	user := client.Create(factories.User, func(user *models.User) {
		user.Email = "taylor@example.com"
	})

	for range 5 {
		client.WithIP("172.16.0.10").
			WithHeader("X-Forwarded-For", "203.0.113.10").
			From("/login").
			Post("/login", url.Values{
				"email":    {user.Email},
				"password": {"wrong-password"},
			}).AssertRedirect("/login")
	}

	// Spoofing a leading XFF address cannot bypass the throttle for 203.0.113.10.
	client.WithIP("172.16.0.10").
		WithHeader("X-Forwarded-For", "198.51.100.99, 203.0.113.10").
		From("/login").
		Post("/login", url.Values{
			"email":    {user.Email},
			"password": {"password"},
		}).AssertRedirect("/login")

	// A different real client behind the same Fly proxy is unaffected.
	client.WithIP("172.16.0.10").
		WithHeader("X-Forwarded-For", "198.51.100.20").
		From("/login").
		Post("/login", url.Values{
			"email":    {user.Email},
			"password": {"password"},
		}).AssertRedirect("/")
}

func TestAPIVersionEndpointIsRemoved(t *testing.T) {
	client := tests.New(t)
	client.Get("/api/version").AssertNotFound()
}
