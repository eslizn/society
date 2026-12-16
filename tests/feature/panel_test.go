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
