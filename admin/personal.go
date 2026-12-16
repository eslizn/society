package admin

import (
	"errors"
	"net/http"
	"strings"

	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/mtproto"
	"app/services"
)

type startPersonalLoginForm struct {
	Method string `json:"method"`
	Phone  string `json:"phone"`
}

type submitCodeForm struct {
	Code string `json:"code"`
}

type submitPasswordForm struct {
	Password string `json:"password"`
}

func jsonError(status int, message string) *web.Response {
	return web.JSON(map[string]string{"message": message}).WithStatus(status)
}

func startPersonalLogin(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}

	form, err := r.Bind[startPersonalLoginForm]()
	if err != nil {
		return jsonError(http.StatusBadRequest, "Invalid request body.")
	}

	view, err := services.From(r).MTProto.Start(r, user.ID, form.Method, form.Phone)
	if err != nil {
		switch {
		case errors.Is(err, mtproto.ErrMTProtoNotConfigured):
			return jsonError(http.StatusServiceUnavailable, err.Error())
		case errors.Is(err, mtproto.ErrTooManyLoginSessions):
			return jsonError(http.StatusTooManyRequests, err.Error())
		case errors.Is(err, mtproto.ErrInvalidLoginMethod), errors.Is(err, mtproto.ErrPhoneRequired):
			return jsonError(http.StatusUnprocessableEntity, err.Error())
		default:
			return jsonError(http.StatusInternalServerError, "Could not start personal login.")
		}
	}

	return web.JSON(view)
}

func personalLoginStatus(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}

	sessionID := strings.TrimSpace(r.PathValue("session"))
	view, err := services.From(r).MTProto.Status(user.ID, sessionID)
	if errors.Is(err, mtproto.ErrLoginSessionNotFound) {
		return jsonError(http.StatusNotFound, err.Error())
	}
	if err != nil {
		return jsonError(http.StatusInternalServerError, "Could not read login session.")
	}

	return web.JSON(view)
}

func submitPersonalCode(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}

	form, err := r.Bind[submitCodeForm]()
	if err != nil {
		return jsonError(http.StatusBadRequest, "Invalid verification code payload.")
	}

	sessionID := strings.TrimSpace(r.PathValue("session"))
	view, err := services.From(r).MTProto.SubmitCode(user.ID, sessionID, form.Code)
	if errors.Is(err, mtproto.ErrLoginSessionNotFound) {
		return jsonError(http.StatusNotFound, err.Error())
	}
	if errors.Is(err, mtproto.ErrLoginInvalidState) {
		return jsonError(http.StatusConflict, err.Error())
	}
	if err != nil {
		return jsonError(http.StatusUnprocessableEntity, err.Error())
	}

	return web.JSON(view)
}

func submitPersonalPassword(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}

	form, err := r.Bind[submitPasswordForm]()
	if err != nil {
		return jsonError(http.StatusBadRequest, "Invalid password payload.")
	}

	sessionID := strings.TrimSpace(r.PathValue("session"))
	view, err := services.From(r).MTProto.SubmitPassword(user.ID, sessionID, form.Password)
	if errors.Is(err, mtproto.ErrLoginSessionNotFound) {
		return jsonError(http.StatusNotFound, err.Error())
	}
	if errors.Is(err, mtproto.ErrLoginInvalidState) {
		return jsonError(http.StatusConflict, err.Error())
	}
	if err != nil {
		return jsonError(http.StatusUnprocessableEntity, err.Error())
	}

	return web.JSON(view)
}

func cancelPersonalLogin(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}

	sessionID := strings.TrimSpace(r.PathValue("session"))
	if err := services.From(r).MTProto.Cancel(user.ID, sessionID); errors.Is(err, mtproto.ErrLoginSessionNotFound) {
		return jsonError(http.StatusNotFound, err.Error())
	}

	return web.JSON(map[string]bool{"ok": true})
}

func requestPersonalDialogsSync(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	if !acc.IsPersonal() {
		return web.Abort(http.StatusNotFound)
	}
	fallback := accountPageURL("account_targets", acc.ID)

	if err := actions.RequestPersonalDialogSync(r, acc); err != nil {
		return backError(r, fallback, "Could not request dialog sync", err.Error())
	}

	return backWith(r, fallback, "Dialog sync requested")
}
