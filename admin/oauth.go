package admin

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/eslizn/telegram/panel"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/i18n"
	"app/models"
)

func flashRedirect(r *web.Request, target, title string) *web.Response {
	panel.FlashNotification(r, panel.Notification{
		Status: "success",
		Title:  title,
	})

	return web.Redirect(target)
}

func startOAuth(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	platform := strings.TrimSpace(r.PathValue("platform"))
	accountType := strings.TrimSpace(r.URL.Query().Get("account_type"))
	apiTier := strings.TrimSpace(r.URL.Query().Get("api_tier"))

	var reconnectID *int64
	fallback := "/accounts"
	if rawAcc := strings.TrimSpace(r.URL.Query().Get("account_id")); rawAcc != "" {
		if id, err := strconv.ParseInt(rawAcc, 10, 64); err == nil && id > 0 {
			acc, err := lookupOwnedAccount(r, user.ID, id)
			if err != nil {
				return web.Fail(err)
			}
			if acc == nil || acc.EffectivePlatform() != platform {
				return web.Abort(http.StatusNotFound)
			}
			reconnectID = &acc.ID
			fallback = accountPageURL("account_settings", acc.ID)
			if apiTier == "" {
				apiTier = acc.EffectiveAPITier()
			}
			if accountType == "" {
				accountType = acc.EffectiveAccountType()
			}
		}
	}

	extra := map[string]string{}
	if apiTier != "" {
		extra["api_tier"] = apiTier
	}

	redirectURI := actions.OAuthCallbackURL(webhookBaseOf(r), platform)
	authURL, err := actions.StartOAuth(r, user.ID, platform, accountType, redirectURI, reconnectID, extra)
	if err != nil {
		return backError(r, fallback, i18n.Text(r, "OAuth authorization could not start"), err.Error())
	}

	return web.Redirect(authURL)
}

func oauthCallback(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	platform := strings.TrimSpace(r.PathValue("platform"))

	if providerErr := strings.TrimSpace(r.URL.Query().Get("error")); providerErr != "" {
		desc := strings.TrimSpace(r.URL.Query().Get("error_description"))
		if desc == "" {
			desc = providerErr
		}

		return backError(r, "/accounts", i18n.Text(r, "OAuth authorization cancelled"), desc)
	}

	state := strings.TrimSpace(r.URL.Query().Get("state"))
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	redirectURI := actions.OAuthCallbackURL(webhookBaseOf(r), platform)

	acc, err := actions.CompleteOAuth(r, user.ID, platform, state, code, redirectURI)
	if err != nil {
		return backError(r, "/accounts", i18n.Text(r, "OAuth connection failed"), err.Error())
	}

	return flashRedirect(r, accountPageURL("account_overview", acc.ID), i18n.Format(r, "Connected %s", acc.Label()))
}

type connectXTokenForm struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	APITier      string `json:"api_tier"`
}

func (f *connectXTokenForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.AccessToken, rule.Required, rule.Max(2048)),
	)
}

func connectXToken(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	form, err := r.Validate[connectXTokenForm]()
	if err != nil {
		return web.Fail(err)
	}

	acc, err := actions.ConnectSocialToken(r, user.ID, models.PlatformX, map[string]string{
		"access_token":  form.AccessToken,
		"refresh_token": form.RefreshToken,
		"api_tier":      form.APITier,
	})
	if errors.Is(err, actions.ErrAccountAlreadyRegistered) {
		return backError(r, "/accounts", i18n.Text(r, "X connection failed"), i18n.Text(r, "This account is already registered by another user."))
	}
	if err != nil {
		return backError(r, "/accounts", i18n.Text(r, "X connection failed"), err.Error())
	}

	return flashRedirect(r, accountPageURL("account_overview", acc.ID), i18n.Format(r, "Connected %s", acc.Label()))
}

type connectInstagramTokenForm struct {
	AccessToken  string `json:"access_token"`
	IGUserID     string `json:"ig_user_id"`
	AccountType  string `json:"account_type"`
	WebhookToken string `json:"webhook_token"`
}

func (f *connectInstagramTokenForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.AccessToken, rule.Required, rule.Max(2048)),
	)
}

func connectInstagramToken(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}
	form, err := r.Validate[connectInstagramTokenForm]()
	if err != nil {
		return web.Fail(err)
	}

	acc, err := actions.ConnectSocialToken(r, user.ID, models.PlatformInstagram, map[string]string{
		"access_token":  form.AccessToken,
		"ig_user_id":    form.IGUserID,
		"account_type":  form.AccountType,
		"webhook_token": form.WebhookToken,
	})
	if errors.Is(err, actions.ErrAccountAlreadyRegistered) {
		return backError(r, "/accounts", i18n.Text(r, "Instagram connection failed"), i18n.Text(r, "This account is already registered by another user."))
	}
	if err != nil {
		return backError(r, "/accounts", i18n.Text(r, "Instagram connection failed"), err.Error())
	}

	return flashRedirect(r, accountPageURL("account_overview", acc.ID), i18n.Format(r, "Connected %s", acc.Label()))
}

type updateXForm struct {
	DisplayName  string `json:"display_name"`
	APITier      string `json:"api_tier"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

func updateXAccount(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	if !acc.IsX() {
		return web.Abort(http.StatusNotFound)
	}
	form, err := r.Bind[updateXForm]()
	if err != nil {
		return web.Fail(err)
	}

	fallback := accountPageURL("account_settings", acc.ID)
	if _, err := actions.UpdateXAccount(r, acc.OwnerUserID, acc.ID, actions.UpdateXAccountInput{
		DisplayName:  form.DisplayName,
		APITier:      form.APITier,
		AccessToken:  form.AccessToken,
		RefreshToken: form.RefreshToken,
	}); err != nil {
		return backError(r, fallback, i18n.Text(r, "Settings not saved"), err.Error())
	}

	return backWith(r, fallback, i18n.Text(r, "X settings updated"))
}

type updateInstagramForm struct {
	DisplayName  string `json:"display_name"`
	AccountType  string `json:"account_type"`
	WebhookToken string `json:"webhook_token"`
	AccessToken  string `json:"access_token"`
}

func updateInstagramAccount(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	if !acc.IsInstagram() {
		return web.Abort(http.StatusNotFound)
	}
	form, err := r.Bind[updateInstagramForm]()
	if err != nil {
		return web.Fail(err)
	}

	fallback := accountPageURL("account_settings", acc.ID)
	if _, err := actions.UpdateInstagramAccount(r, acc.OwnerUserID, acc.ID, actions.UpdateInstagramAccountInput{
		DisplayName:  form.DisplayName,
		AccountType:  form.AccountType,
		WebhookToken: form.WebhookToken,
		AccessToken:  form.AccessToken,
	}); err != nil {
		return backError(r, fallback, i18n.Text(r, "Settings not saved"), err.Error())
	}

	return backWith(r, fallback, i18n.Text(r, "Instagram settings updated"))
}

func refreshAccountToken(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	fallback := accountPageURL("account_settings", acc.ID)
	if _, err := actions.RefreshAccountToken(r, acc.ID); err != nil {
		return backError(r, fallback, i18n.Text(r, "Token refresh failed"), err.Error())
	}

	return backWith(r, fallback, i18n.Text(r, "OAuth token refreshed"))
}
