package admin

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/telegram/panel"
	"go.laravel.com/date"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/connectors"
	"app/i18n"
	"app/models"
)

type executorNodeView struct {
	ID              int64    `json:"id"`
	Name            string   `json:"name"`
	TokenPrefix     string   `json:"token_prefix"`
	Platforms       []string `json:"platforms"`
	RegionTag       string   `json:"region_tag"`
	MaxConcurrency  int      `json:"max_concurrency"`
	Status          string   `json:"status"`
	Live            bool     `json:"live"`
	LastHeartbeatAt string   `json:"last_heartbeat_at"`
	WorkerVersion   string   `json:"worker_version"`
	Browser         string   `json:"browser"`
	ActiveJobs      int      `json:"active_jobs"`
	Host            string   `json:"host"`
	LastError       string   `json:"last_error"`
	AccountCount    int      `json:"account_count"`
	PendingTasks    int      `json:"pending_tasks"`
	CreatedAt       string   `json:"created_at"`
}

type remoteTaskView struct {
	ID             int64  `json:"id"`
	Platform       string `json:"platform"`
	PlatformLabel  string `json:"platform_label"`
	AccountID      int64  `json:"account_id"`
	AccountLabel   string `json:"account_label"`
	ExecutorNodeID *int64 `json:"executor_node_id"`
	NodeName       string `json:"node_name"`
	ActionType     string `json:"action_type"`
	Status         string `json:"status"`
	Attempts       int    `json:"attempts"`
	LeaseExpiresAt string `json:"lease_expires_at"`
	ResultCode     string `json:"result_code"`
	CreatedAt      string `json:"created_at"`
}

type issuedExecutorTokenView struct {
	NodeID   int64  `json:"node_id"`
	NodeName string `json:"node_name"`
	Token    string `json:"token"`
}

type remoteAuthSessionView struct {
	SessionID      string  `json:"session_id"`
	Platform       string  `json:"platform"`
	AccountType    string  `json:"account_type"`
	Status         string  `json:"status"`
	QRImageDataURL string  `json:"qr_image_data_url,omitempty"`
	QRText         string  `json:"qr_text,omitempty"`
	AccountID      *int64  `json:"account_id,omitempty"`
	Username       string  `json:"username,omitempty"`
	DisplayName    string  `json:"display_name,omitempty"`
	ErrorMessage   *string `json:"error_message,omitempty"`
	ExpiresAt      string  `json:"expires_at"`
}

func executorNodeSummaries(r *web.Request, ownerID int64) ([]executorNodeView, map[int64]models.ExecutorNode, error) {
	nodes, err := model.Query[models.ExecutorNode]().
		WhereEq("owner_user_id", ownerID).
		OrderBy("id").
		Get(r)
	if err != nil {
		return nil, nil, err
	}

	byID := make(map[int64]models.ExecutorNode, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}

	accCounts := map[int64]int{}
	taskCounts := map[int64]int{}

	accounts, err := model.Query[models.Account]().
		WhereEq("owner_user_id", ownerID).
		Get(r)
	if err == nil {
		for _, acc := range accounts {
			if acc.ExecutorNodeID != nil && *acc.ExecutorNodeID > 0 {
				accCounts[*acc.ExecutorNodeID]++
			}
		}
	}

	if len(nodes) > 0 {
		nodeIDs := make([]int64, 0, len(nodes))
		for _, n := range nodes {
			nodeIDs = append(nodeIDs, n.ID)
		}
		tasks, tErr := model.Query[models.DeliveryTask]().
			WhereEq("executor_kind", models.ExecutorKindRemote).
			WhereIn("executor_node_id", nodeIDs).
			WhereIn("status", []any{models.TaskPending, models.TaskSending}).
			Get(r)
		if tErr == nil {
			for _, t := range tasks {
				if t.ExecutorNodeID != nil {
					taskCounts[*t.ExecutorNodeID]++
				}
			}
		}
	}

	now := date.Now(r)
	out := make([]executorNodeView, 0, len(nodes))
	for _, n := range nodes {
		meta := n.Meta()
		hb := ""
		if n.LastHeartbeatAt != nil {
			hb = n.LastHeartbeatAt.UTC().Format(time.RFC3339)
		}
		out = append(out, executorNodeView{
			ID:              n.ID,
			Name:            n.Name,
			TokenPrefix:     n.TokenPrefix,
			Platforms:       n.Platforms(),
			RegionTag:       n.RegionTag,
			MaxConcurrency:  n.MaxConcurrency,
			Status:          n.Status,
			Live:            n.IsLive(now),
			LastHeartbeatAt: hb,
			WorkerVersion:   meta.WorkerVersion,
			Browser:         meta.Browser,
			ActiveJobs:      meta.ActiveJobs,
			Host:            meta.Host,
			LastError:       meta.LastError,
			AccountCount:    accCounts[n.ID],
			PendingTasks:    taskCounts[n.ID],
			CreatedAt:       n.CreatedAt.UTC().Format("2006-01-02 15:04"),
		})
	}

	return out, byID, nil
}

func executorsProps(r *web.Request) (string, inertia.Props, error) {
	user := models.CurrentUser(r)
	if user == nil {
		return "", nil, errors.New("unauthenticated")
	}

	nodeViews, nodeByID, err := executorNodeSummaries(r, user.ID)
	if err != nil {
		return "", nil, err
	}

	accounts, err := model.Query[models.Account]().
		WhereEq("owner_user_id", user.ID).
		OrderBy("id").
		Get(r)
	if err != nil {
		return "", nil, err
	}
	accMap := make(map[int64]models.Account, len(accounts))
	accIDs := make([]int64, 0, len(accounts))
	for _, a := range accounts {
		accMap[a.ID] = a
		accIDs = append(accIDs, a.ID)
	}

	var recentTasks []remoteTaskView
	if len(accIDs) > 0 {
		rows, tErr := model.Query[models.DeliveryTask]().
			WhereEq("executor_kind", models.ExecutorKindRemote).
			WhereIn("executor_account_id", accIDs).
			OrderByDesc("id").
			Limit(20).
			Get(r)
		if tErr == nil {
			for _, t := range rows {
				accLabel := "#" + strconv.FormatInt(t.ExecutorAccountID, 10)
				if a, ok := accMap[t.ExecutorAccountID]; ok {
					accLabel = a.Label()
				}
				nodeName := ""
				if t.ExecutorNodeID != nil {
					if n, ok := nodeByID[*t.ExecutorNodeID]; ok {
						nodeName = n.Name
					}
				}
				leaseExp := ""
				if t.LeaseExpiresAt != nil {
					leaseExp = t.LeaseExpiresAt.UTC().Format(time.RFC3339)
				}
				resCode := ""
				if t.ResultCode != nil {
					resCode = *t.ResultCode
				}
				recentTasks = append(recentTasks, remoteTaskView{
					ID:             t.ID,
					Platform:       t.EffectivePlatform(),
					PlatformLabel:  i18n.Text(r, connectors.PlatformLabel(t.EffectivePlatform())),
					AccountID:      t.ExecutorAccountID,
					AccountLabel:   accLabel,
					ExecutorNodeID: t.ExecutorNodeID,
					NodeName:       nodeName,
					ActionType:     t.ActionType,
					Status:         t.Status,
					Attempts:       t.Attempts,
					LeaseExpiresAt: leaseExp,
					ResultCode:     resCode,
					CreatedAt:      t.CreatedAt.UTC().Format("2006-01-02 15:04"),
				})
			}
		}
	}
	if recentTasks == nil {
		recentTasks = []remoteTaskView{}
	}

	var issuedToken *issuedExecutorTokenView
	if raw := r.Session().Get("issued_executor_token"); raw != nil {
		if m, ok := raw.(map[string]any); ok {
			nodeID, _ := m["node_id"].(int64)
			if nodeID == 0 {
				if f, ok := m["node_id"].(float64); ok {
					nodeID = int64(f)
				}
			}
			nodeName, _ := m["node_name"].(string)
			tok, _ := m["token"].(string)
			if tok != "" {
				issuedToken = &issuedExecutorTokenView{
					NodeID:   nodeID,
					NodeName: nodeName,
					Token:    tok,
				}
			}
		}
	}

	return "Panel/Executors", inertia.Props{
		"nodes":        nodeViews,
		"recent_tasks": recentTasks,
		"issued_token": issuedToken,
		"server_url":   webhookBaseOf(r),
		"rpa_platforms": []map[string]string{
			{"key": models.PlatformXiaohongshu, "label": i18n.Text(r, connectors.PlatformLabel(models.PlatformXiaohongshu))},
			{"key": models.PlatformDouyin, "label": i18n.Text(r, connectors.PlatformLabel(models.PlatformDouyin))},
			{"key": models.PlatformWeChatChannels, "label": i18n.Text(r, connectors.PlatformLabel(models.PlatformWeChatChannels))},
		},
	}, nil
}

type createExecutorNodeForm struct {
	Name           string   `json:"name"`
	Platforms      []string `json:"platforms"`
	RegionTag      string   `json:"region_tag"`
	MaxConcurrency int      `json:"max_concurrency"`
}

func (f *createExecutorNodeForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(120)),
		rule.Field(&f.RegionTag, rule.Max(64)),
	)
}

func createExecutorNode(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}
	form, err := r.Validate[createExecutorNodeForm]()
	if err != nil {
		return web.Fail(err)
	}

	node, rawToken, err := actions.CreateExecutorNode(r, user.ID, actions.CreateExecutorNodeInput{
		Name:           form.Name,
		Platforms:      form.Platforms,
		RegionTag:      form.RegionTag,
		MaxConcurrency: form.MaxConcurrency,
	})
	if err != nil {
		return backError(r, "/executors", i18n.Text(r, "Could not register executor node"), err.Error())
	}

	r.Session().Flash("issued_executor_token", map[string]any{
		"node_id":   node.ID,
		"node_name": node.Name,
		"token":     rawToken,
	})

	return flashRedirect(r, "/executors", i18n.Format(r, "Registered executor node %s", node.Name))
}

func rotateExecutorToken(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}
	nodeID, err := strconv.ParseInt(r.PathValue("node"), 10, 64)
	if err != nil || nodeID <= 0 {
		return web.Abort(http.StatusNotFound)
	}
	node, err := actions.FindOwnedExecutorNode(r, user.ID, nodeID)
	if err != nil {
		return web.Fail(err)
	}
	if node == nil {
		return web.Abort(http.StatusNotFound)
	}

	rawToken, err := actions.RotateExecutorNodeToken(r, node)
	if err != nil {
		return backError(r, "/executors", i18n.Text(r, "Could not rotate token"), err.Error())
	}

	r.Session().Flash("issued_executor_token", map[string]any{
		"node_id":   node.ID,
		"node_name": node.Name,
		"token":     rawToken,
	})

	return flashRedirect(r, "/executors", i18n.Format(r, "Rotated token for %s", node.Name))
}

func deleteExecutorNode(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}
	nodeID, err := strconv.ParseInt(r.PathValue("node"), 10, 64)
	if err != nil || nodeID <= 0 {
		return web.Abort(http.StatusNotFound)
	}
	node, err := actions.FindOwnedExecutorNode(r, user.ID, nodeID)
	if err != nil {
		return web.Fail(err)
	}
	if node == nil {
		return web.Abort(http.StatusNotFound)
	}

	if err := actions.DeleteExecutorNode(r, node); err != nil {
		return backError(r, "/executors", i18n.Text(r, "Could not delete executor node"), err.Error())
	}

	return flashRedirect(r, "/executors", i18n.Format(r, "Deleted executor node %s", node.Name))
}

type connectRemoteCookieForm struct {
	Platform       string `json:"platform"`
	AccountType    string `json:"account_type"`
	DisplayName    string `json:"display_name"`
	Username       string `json:"username"`
	ExternalID     string `json:"external_id"`
	Cookies        string `json:"cookies"`
	ExecutorNodeID int64  `json:"executor_node_id"`
}

func (f *connectRemoteCookieForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Platform, rule.Required),
		rule.Field(&f.Cookies, rule.Required),
	)
}

func connectRemoteCookie(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}
	form, err := r.Validate[connectRemoteCookieForm]()
	if err != nil {
		return web.Fail(err)
	}

	acc, err := actions.ConnectRemoteCookieAccount(r, user.ID, actions.ConnectRemoteCookieInput{
		Platform:       form.Platform,
		AccountType:    form.AccountType,
		DisplayName:    form.DisplayName,
		Username:       form.Username,
		ExternalID:     form.ExternalID,
		CookiesOrState: form.Cookies,
		ExecutorNodeID: form.ExecutorNodeID,
	})
	if err != nil {
		return backError(r, "/accounts", i18n.Text(r, "Could not connect RPA account"), err.Error())
	}

	panel.FlashNotification(r, panel.Notification{
		Status: "success",
		Title:  i18n.Format(r, "Connected %s", acc.Label()),
		Body:   i18n.Text(r, "Read-only safe mode is enabled by default; unlock active sending in Settings when ready."),
	})

	return web.Redirect(accountPageURL("account_overview", acc.ID))
}

type startRemoteQRForm struct {
	Platform       string `json:"platform"`
	AccountType    string `json:"account_type"`
	DisplayName    string `json:"display_name"`
	ExecutorNodeID int64  `json:"executor_node_id"`
	AccountID      *int64 `json:"account_id"`
}

func remoteAuthSessionToView(s *models.RemoteAuthSession) remoteAuthSessionView {
	return remoteAuthSessionView{
		SessionID:      s.SessionID,
		Platform:       s.Platform,
		AccountType:    s.AccountType,
		Status:         s.Status,
		QRImageDataURL: s.QRImageDataURL,
		QRText:         s.QRText,
		AccountID:      s.AccountID,
		Username:       s.Username,
		DisplayName:    s.DisplayName,
		ErrorMessage:   s.ErrorMessage,
		ExpiresAt:      s.ExpiresAt.UTC().Format(time.RFC3339),
	}
}

func startRemoteQRAuth(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}
	form, err := r.Bind[startRemoteQRForm]()
	if err != nil {
		return jsonError(r, http.StatusBadRequest, "Invalid request body.")
	}

	sess, err := actions.StartRemoteQRAuth(r, user.ID, actions.StartRemoteQRAuthInput{
		Platform:       form.Platform,
		AccountType:    form.AccountType,
		DisplayName:    form.DisplayName,
		ExecutorNodeID: form.ExecutorNodeID,
		AccountID:      form.AccountID,
	})
	if err != nil {
		return web.JSON(map[string]string{"message": err.Error()}).WithStatus(http.StatusUnprocessableEntity)
	}

	return web.JSON(remoteAuthSessionToView(sess))
}

func remoteQRAuthStatus(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}
	sessionID := strings.TrimSpace(r.PathValue("session"))
	sess, err := actions.GetRemoteQRAuthStatus(r, user.ID, sessionID)
	if err != nil {
		return jsonError(r, http.StatusInternalServerError, "Could not load QR auth session.")
	}
	if sess == nil {
		return jsonError(r, http.StatusNotFound, "QR auth session not found.")
	}

	return web.JSON(remoteAuthSessionToView(sess))
}

func cancelRemoteQRAuth(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusUnauthorized)
	}
	sessionID := strings.TrimSpace(r.PathValue("session"))
	if err := actions.CancelRemoteQRAuth(r, user.ID, sessionID); err != nil {
		return jsonError(r, http.StatusInternalServerError, "Could not cancel QR auth session.")
	}

	return web.JSON(map[string]bool{"ok": true})
}

type updateRemoteAccountForm struct {
	DisplayName    string `json:"display_name"`
	ExecutorNodeID *int64 `json:"executor_node_id"`
	Cookies        string `json:"cookies"`
	ClearCooldown  bool   `json:"clear_cooldown"`
}

func updateRemoteAccount(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	if !acc.IsRemoteRPA() {
		return web.Abort(http.StatusNotFound)
	}
	fallback := accountPageURL("account_settings", acc.ID)

	form, err := r.Bind[updateRemoteAccountForm]()
	if err != nil {
		return web.Fail(err)
	}

	if err := actions.UpdateRemoteAccountSettings(r, acc, actions.UpdateRemoteAccountInput{
		DisplayName:    form.DisplayName,
		ExecutorNodeID: form.ExecutorNodeID,
		CookiesOrState: form.Cookies,
		ClearCooldown:  form.ClearCooldown,
	}); err != nil {
		return backError(r, fallback, i18n.Text(r, "RPA settings not updated"), err.Error())
	}

	return backWith(r, fallback, i18n.Text(r, "RPA settings updated"))
}
