package executors

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/web"

	"app/actions"
	"app/models"
)

const maxExecutorBodyBytes = 4 << 20

func authenticateNode(r *web.Request) (*models.ExecutorNode, *web.Response) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	token := ""
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		token = strings.TrimSpace(auth[7:])
	}
	if token == "" {
		token = strings.TrimSpace(r.Header.Get("X-Executor-Token"))
	}
	if token == "" {
		return nil, web.JSON(map[string]any{"ok": false, "error": "missing executor bearer token"}).WithStatus(http.StatusUnauthorized)
	}

	node, err := actions.AuthenticateExecutorNode(r, token)
	if err != nil {
		return nil, web.JSON(map[string]any{"ok": false, "error": "authentication lookup failed"}).WithStatus(http.StatusInternalServerError)
	}
	if node == nil {
		return nil, web.JSON(map[string]any{"ok": false, "error": "invalid executor token"}).WithStatus(http.StatusUnauthorized)
	}

	return node, nil
}

func decodeJSONBody(r *web.Request, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxExecutorBodyBytes))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}

	return json.Unmarshal(raw, dst)
}

// Heartbeat updates node telemetry, reclaims expired leases on this node, and
// returns pending interactive QR auth sessions waiting for worker startup.
// POST /api/executors/heartbeat
func Heartbeat(r *web.Request) *web.Response {
	node, denied := authenticateNode(r)
	if denied != nil {
		return denied
	}

	var body struct {
		Status         string         `json:"status"`
		Platforms      []string       `json:"platforms"`
		Capabilities   map[string]any `json:"capabilities"`
		RegionTag      string         `json:"region_tag"`
		MaxConcurrency int            `json:"max_concurrency"`
		WorkerVersion  string         `json:"worker_version"`
		Browser        string         `json:"browser"`
		ActiveJobs     int            `json:"active_jobs"`
		Host           string         `json:"host"`
		LastError      string         `json:"last_error"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		return web.JSON(map[string]any{"ok": false, "error": "invalid JSON body"}).WithStatus(http.StatusBadRequest)
	}

	pendingAuth, err := actions.RecordExecutorHeartbeat(r, node, actions.HeartbeatInput{
		Status:         body.Status,
		Platforms:      body.Platforms,
		Capabilities:   body.Capabilities,
		RegionTag:      body.RegionTag,
		MaxConcurrency: body.MaxConcurrency,
		WorkerVersion:  body.WorkerVersion,
		Browser:        body.Browser,
		ActiveJobs:     body.ActiveJobs,
		Host:           body.Host,
		LastError:      body.LastError,
	})
	if err != nil {
		return web.JSON(map[string]any{"ok": false, "error": err.Error()}).WithStatus(http.StatusInternalServerError)
	}

	return web.JSON(map[string]any{
		"ok":                    true,
		"node_id":               node.ID,
		"status":                node.Status,
		"platforms":             node.Platforms(),
		"pending_auth_sessions": pendingAuth,
	})
}

// ClaimTask leases the oldest pending remote delivery task for this node.
// POST /api/executors/tasks/claim
func ClaimTask(r *web.Request) *web.Response {
	node, denied := authenticateNode(r)
	if denied != nil {
		return denied
	}

	var body struct {
		Platforms    []string `json:"platforms"`
		LeaseSeconds int      `json:"lease_seconds"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		return web.JSON(map[string]any{"ok": false, "error": "invalid JSON body"}).WithStatus(http.StatusBadRequest)
	}

	leaseTTL := time.Duration(body.LeaseSeconds) * time.Second
	if leaseTTL <= 0 {
		leaseTTL = 3 * time.Minute
	}

	claim, err := actions.ClaimRemoteTask(r, node, body.Platforms, leaseTTL)
	if err != nil {
		return web.JSON(map[string]any{"ok": false, "error": err.Error()}).WithStatus(http.StatusInternalServerError)
	}

	return web.JSON(map[string]any{
		"ok":   true,
		"task": claim,
	})
}

// ReportTask records completion, rate-limit backoff, session expiry, or risk
// challenge outcome for a currently leased remote task.
// POST /api/executors/tasks/{id}/report
func ReportTask(r *web.Request) *web.Response {
	node, denied := authenticateNode(r)
	if denied != nil {
		return denied
	}

	taskID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || taskID <= 0 {
		return web.JSON(map[string]any{"ok": false, "error": "invalid task id"}).WithStatus(http.StatusBadRequest)
	}

	var body struct {
		Outcome            string         `json:"outcome"`
		RemotePostID       string         `json:"remote_post_id"`
		RemoteURL          string         `json:"remote_url"`
		ErrorMessage       string         `json:"error_message"`
		RetryAfterSeconds  int            `json:"retry_after_seconds"`
		CooldownSeconds    int            `json:"cooldown_seconds"`
		UpdatedCookies     string         `json:"updated_cookies"`
		UpdatedCredentials map[string]any `json:"updated_credentials"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		return web.JSON(map[string]any{"ok": false, "error": "invalid JSON body"}).WithStatus(http.StatusBadRequest)
	}

	err = actions.ReportRemoteTask(r, node, taskID, actions.RemoteTaskReportInput{
		Outcome:            body.Outcome,
		RemotePostID:       body.RemotePostID,
		RemoteURL:          body.RemoteURL,
		ErrorMessage:       body.ErrorMessage,
		RetryAfterSeconds:  body.RetryAfterSeconds,
		CooldownSeconds:    body.CooldownSeconds,
		UpdatedCookies:     body.UpdatedCookies,
		UpdatedCredentials: body.UpdatedCredentials,
	})
	if errors.Is(err, actions.ErrRemoteTaskNotClaimed) {
		return web.JSON(map[string]any{"ok": false, "error": err.Error()}).WithStatus(http.StatusConflict)
	}
	if err != nil {
		return web.JSON(map[string]any{"ok": false, "error": err.Error()}).WithStatus(http.StatusInternalServerError)
	}

	return web.JSON(map[string]any{"ok": true})
}

// PushEvents ingests scraped inbound comments/DMs/metrics and session expiry
// signals from a Playwright worker node for a hosted RPA account.
// POST /api/executors/events
func PushEvents(r *web.Request) *web.Response {
	node, denied := authenticateNode(r)
	if denied != nil {
		return denied
	}

	var body struct {
		AccountID   int64                             `json:"account_id"`
		Events      []actions.RemoteInboundEventInput `json:"events"`
		Metrics     []actions.RemoteMetricInput       `json:"metrics"`
		AuthExpired string                            `json:"auth_expired"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		return web.JSON(map[string]any{"ok": false, "error": "invalid JSON body"}).WithStatus(http.StatusBadRequest)
	}
	if body.AccountID <= 0 {
		return web.JSON(map[string]any{"ok": false, "error": "account_id is required"}).WithStatus(http.StatusBadRequest)
	}

	res, err := actions.IngestRemoteExecutorEvents(r, node, actions.RemoteEventsInput{
		AccountID:   body.AccountID,
		Events:      body.Events,
		Metrics:     body.Metrics,
		AuthExpired: body.AuthExpired,
	})
	if errors.Is(err, actions.ErrRemoteAccountOwnership) {
		return web.JSON(map[string]any{"ok": false, "error": err.Error()}).WithStatus(http.StatusForbidden)
	}
	if err != nil {
		return web.JSON(map[string]any{"ok": false, "error": err.Error()}).WithStatus(http.StatusInternalServerError)
	}

	return web.JSON(map[string]any{
		"ok":              true,
		"events_ingested": res.EventsIngested,
		"metrics_saved":   res.MetricsSaved,
		"auth_marked":     res.AuthMarked,
	})
}

// UpdateAuth updates a QR login handshake from the assigned worker node.
// POST /api/executors/auth/{session}/update
func UpdateAuth(r *web.Request) *web.Response {
	node, denied := authenticateNode(r)
	if denied != nil {
		return denied
	}

	sessionID := r.PathValue("session")
	if strings.TrimSpace(sessionID) == "" {
		return web.JSON(map[string]any{"ok": false, "error": "session id is required"}).WithStatus(http.StatusBadRequest)
	}

	var body struct {
		Status         string         `json:"status"`
		QRImageDataURL string         `json:"qr_image_data_url"`
		QRText         string         `json:"qr_text"`
		ExternalID     string         `json:"external_id"`
		Username       string         `json:"username"`
		DisplayName    string         `json:"display_name"`
		AccountType    string         `json:"account_type"`
		CookiesOrState string         `json:"cookies"`
		Credentials    map[string]any `json:"credentials"`
		ErrorMessage   string         `json:"error_message"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		return web.JSON(map[string]any{"ok": false, "error": "invalid JSON body"}).WithStatus(http.StatusBadRequest)
	}

	sess, err := actions.UpdateRemoteAuthFromWorker(r, node, sessionID, actions.RemoteAuthWorkerUpdateInput{
		Status:         body.Status,
		QRImageDataURL: body.QRImageDataURL,
		QRText:         body.QRText,
		ExternalID:     body.ExternalID,
		Username:       body.Username,
		DisplayName:    body.DisplayName,
		AccountType:    body.AccountType,
		CookiesOrState: body.CookiesOrState,
		Credentials:    body.Credentials,
		ErrorMessage:   body.ErrorMessage,
	})
	if errors.Is(err, actions.ErrRemoteAuthNotFound) {
		return web.JSON(map[string]any{"ok": false, "error": err.Error()}).WithStatus(http.StatusNotFound)
	}
	if err != nil {
		return web.JSON(map[string]any{"ok": false, "error": err.Error()}).WithStatus(http.StatusBadRequest)
	}

	return web.JSON(map[string]any{
		"ok":         true,
		"session_id": sess.SessionID,
		"status":     sess.Status,
		"account_id": sess.AccountID,
	})
}
