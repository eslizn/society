package actions

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/connectors"
	"app/models"
	"app/plugins"
	"app/services"
)

var (
	ErrExecutorNotFound       = errors.New("executor node not found")
	ErrRemoteTaskNotClaimed   = errors.New("delivery task is not leased to this executor node")
	ErrRemoteAuthNotFound     = errors.New("remote auth session not found")
	ErrRemoteAccountOwnership = errors.New("account does not belong to this executor node owner")
)

type CreateExecutorNodeInput struct {
	Name           string
	Platforms      []string
	RegionTag      string
	MaxConcurrency int
}

type HeartbeatInput struct {
	Status         string
	Platforms      []string
	Capabilities   map[string]any
	RegionTag      string
	MaxConcurrency int
	WorkerVersion  string
	Browser        string
	ActiveJobs     int
	Host           string
	LastError      string
}

type PendingRemoteAuthView struct {
	SessionID   string `json:"session_id"`
	Platform    string `json:"platform"`
	AccountType string `json:"account_type"`
	DisplayName string `json:"display_name,omitempty"`
	AccountID   *int64 `json:"account_id,omitempty"`
	ExpiresAt   string `json:"expires_at"`
}

type RemoteClaimedMedia struct {
	ID           int64  `json:"id"`
	OriginalName string `json:"original_name"`
	MimeType     string `json:"mime_type"`
	MediaKind    string `json:"media_kind"`
	SizeBytes    int64  `json:"size_bytes"`
	SignedURL    string `json:"signed_url"`
	IsCover      bool   `json:"is_cover,omitempty"`
}

type RemoteClaimedAccount struct {
	ID          int64          `json:"id"`
	Platform    string         `json:"platform"`
	AccountType string         `json:"account_type"`
	ExternalID  string         `json:"external_id"`
	Username    string         `json:"username"`
	DisplayName string         `json:"display_name"`
	Credentials map[string]any `json:"credentials"`
}

type RemoteTaskClaim struct {
	TaskID         int64                `json:"id"`
	Platform       string               `json:"platform"`
	ActionType     string               `json:"action_type"`
	PluginKey      string               `json:"plugin_key"`
	DestExternalID string               `json:"dest_external_id"`
	DestKind       string               `json:"dest_kind"`
	Attempts       int                  `json:"attempts"`
	LeaseExpiresAt string               `json:"lease_expires_at"`
	Payload        models.TaskPayload   `json:"payload"`
	Account        RemoteClaimedAccount `json:"account"`
	Media          []RemoteClaimedMedia `json:"media"`
}

type RemoteTaskReportInput struct {
	Outcome            string
	RemotePostID       string
	RemoteURL          string
	ErrorMessage       string
	RetryAfterSeconds  int
	CooldownSeconds    int
	UpdatedCookies     string
	UpdatedCredentials map[string]any
}

type RemoteInboundEventInput struct {
	ExternalMessageID string `json:"external_message_id"`
	EventKind         string `json:"event_kind"`
	ExternalTargetID  string `json:"external_target_id"`
	ExternalReplyTo   string `json:"external_reply_to"`
	SenderID          string `json:"sender_id"`
	SenderName        string `json:"sender_name"`
	Text              string `json:"text"`
}

type RemoteMetricInput struct {
	Scope            string         `json:"scope"`
	ExternalObjectID string         `json:"external_object_id"`
	ObjectTitle      string         `json:"object_title"`
	Followers        int64          `json:"followers"`
	Following        int64          `json:"following"`
	PostsCount       int64          `json:"posts_count"`
	Views            int64          `json:"views"`
	Likes            int64          `json:"likes"`
	Comments         int64          `json:"comments"`
	Shares           int64          `json:"shares"`
	Extra            map[string]any `json:"extra"`
}

type RemoteEventsInput struct {
	AccountID   int64
	Events      []RemoteInboundEventInput
	Metrics     []RemoteMetricInput
	AuthExpired string
}

type RemoteEventsResult struct {
	EventsIngested int  `json:"events_ingested"`
	MetricsSaved   int  `json:"metrics_saved"`
	AuthMarked     bool `json:"auth_marked"`
}

type RemoteAuthWorkerUpdateInput struct {
	Status         string
	QRImageDataURL string
	QRText         string
	ExternalID     string
	Username       string
	DisplayName    string
	AccountType    string
	CookiesOrState string
	Credentials    map[string]any
	ErrorMessage   string
}

func GenerateExecutorToken() (raw string, hashHex string, prefix string, err error) {
	buf := make([]byte, 24)
	if _, err = rand.Read(buf); err != nil {
		return "", "", "", fmt.Errorf("generate executor token: %w", err)
	}
	raw = "exec_" + base64.RawURLEncoding.EncodeToString(buf)
	hashHex = HashExecutorToken(raw)
	prefix = raw
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}

	return raw, hashHex, prefix, nil
}

func HashExecutorToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

// AuthenticateExecutorNode resolves a raw bearer token from a worker request.
func AuthenticateExecutorNode(ctx context.Context, rawToken string) (*models.ExecutorNode, error) {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return nil, nil
	}
	hashHex := HashExecutorToken(trimmed)
	rows, err := model.Query[models.ExecutorNode]().
		WhereEq("token_hash", hashHex).
		Limit(1).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}

	return &rows[0], nil
}

func FindOwnedExecutorNode(ctx context.Context, ownerID, nodeID int64) (*models.ExecutorNode, error) {
	if nodeID <= 0 {
		return nil, nil
	}
	rows, err := model.Query[models.ExecutorNode]().
		WhereEq("id", nodeID).
		WhereEq("owner_user_id", ownerID).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}

	return &rows[0], nil
}

func normalizeExecutorPlatforms(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		p = strings.TrimSpace(strings.ToLower(p))
		if models.IsRemotePlatform(p) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		out = []string{models.PlatformXiaohongshu}
	}

	return out
}

// CreateExecutorNode provisions a new external RPA executor node and returns its
// one-time plaintext bearer token alongside the persisted row.
func CreateExecutorNode(ctx context.Context, ownerID int64, input CreateExecutorNodeInput) (*models.ExecutorNode, string, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, "", errors.New("executor node name is required")
	}
	maxConc := input.MaxConcurrency
	if maxConc <= 0 {
		maxConc = 1
	}
	if maxConc > 10 {
		maxConc = 10
	}

	rawTok, hashHex, prefix, err := GenerateExecutorToken()
	if err != nil {
		return nil, "", err
	}

	node := models.ExecutorNode{
		OwnerUserID:    ownerID,
		Name:           name,
		TokenHash:      hashHex,
		TokenPrefix:    prefix,
		RegionTag:      strings.TrimSpace(input.RegionTag),
		MaxConcurrency: maxConc,
		Status:         models.ExecutorStatusOffline,
	}
	node.SetPlatforms(normalizeExecutorPlatforms(input.Platforms))
	node.SetCapabilitiesMap(map[string]any{"qr_login": true, "media_pull": true})
	node.SetMeta(models.ExecutorMeta{})

	if err := model.Create(ctx, &node); err != nil {
		return nil, "", err
	}

	return &node, rawTok, nil
}

// RotateExecutorNodeToken replaces an executor node's bearer token hash and
// returns the new one-time plaintext token.
func RotateExecutorNodeToken(ctx context.Context, node *models.ExecutorNode) (string, error) {
	if node == nil {
		return "", ErrExecutorNotFound
	}
	rawTok, hashHex, prefix, err := GenerateExecutorToken()
	if err != nil {
		return "", err
	}
	node.TokenHash = hashHex
	node.TokenPrefix = prefix
	if err := model.Save(ctx, node); err != nil {
		return "", err
	}

	return rawTok, nil
}

// DeleteExecutorNode unbinds accounts, cancels/clears remote task references,
// and deletes the executor node.
func DeleteExecutorNode(ctx context.Context, node *models.ExecutorNode) error {
	if node == nil {
		return ErrExecutorNotFound
	}

	return db.Transaction(ctx, func(ctx context.Context) error {
		if _, err := model.Query[models.Account]().
			WhereEq("executor_node_id", node.ID).
			Update(ctx, db.Values{"executor_node_id": nil}); err != nil {
			return err
		}
		if _, err := model.Query[models.DeliveryTask]().
			WhereEq("executor_node_id", node.ID).
			WhereEq("status", models.TaskPending).
			Update(ctx, db.Values{"executor_node_id": nil}); err != nil {
			return err
		}
		return model.Delete(ctx, node)
	})
}

// RecordExecutorHeartbeat refreshes a worker's live health telemetry, frees any
// expired leases held by the node, and returns pending QR login sessions queued
// on that node.
func RecordExecutorHeartbeat(ctx context.Context, node *models.ExecutorNode, in HeartbeatInput) ([]PendingRemoteAuthView, error) {
	if node == nil {
		return nil, ErrExecutorNotFound
	}
	now := date.Now(ctx)

	status := strings.TrimSpace(strings.ToLower(in.Status))
	if status != models.ExecutorStatusDegraded {
		status = models.ExecutorStatusOnline
	}
	node.Status = status
	node.LastHeartbeatAt = &now
	if len(in.Platforms) > 0 {
		node.SetPlatforms(normalizeExecutorPlatforms(in.Platforms))
	}
	if len(in.Capabilities) > 0 {
		node.SetCapabilitiesMap(in.Capabilities)
	}
	if tag := strings.TrimSpace(in.RegionTag); tag != "" {
		node.RegionTag = tag
	}
	if in.MaxConcurrency > 0 && in.MaxConcurrency <= 20 {
		node.MaxConcurrency = in.MaxConcurrency
	}
	meta := node.Meta()
	if v := strings.TrimSpace(in.WorkerVersion); v != "" {
		meta.WorkerVersion = v
	}
	if b := strings.TrimSpace(in.Browser); b != "" {
		meta.Browser = b
	}
	if h := strings.TrimSpace(in.Host); h != "" {
		meta.Host = h
	}
	meta.ActiveJobs = in.ActiveJobs
	meta.LastError = strings.TrimSpace(in.LastError)
	node.SetMeta(meta)

	if err := model.Save(ctx, node); err != nil {
		return nil, err
	}

	_, _ = reclaimExpiredLeasesForNode(ctx, node.ID, now)

	pendingSessions, err := model.Query[models.RemoteAuthSession]().
		WhereEq("executor_node_id", node.ID).
		WhereEq("status", models.RemoteAuthPending).
		Where("expires_at", ">", now).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil, err
	}

	views := make([]PendingRemoteAuthView, 0, len(pendingSessions))
	for _, s := range pendingSessions {
		views = append(views, PendingRemoteAuthView{
			SessionID:   s.SessionID,
			Platform:    s.Platform,
			AccountType: s.AccountType,
			DisplayName: s.DisplayName,
			AccountID:   s.AccountID,
			ExpiresAt:   s.ExpiresAt.UTC().Format(time.RFC3339),
		})
	}

	return views, nil
}

// ClaimRemoteTask atomically leases the oldest due pending remote DeliveryTask
// eligible for node, returning the resolved payload, account credentials, and
// short-lived signed URLs for attached media assets.
func ClaimRemoteTask(ctx context.Context, node *models.ExecutorNode, requestedPlatforms []string, leaseTTL time.Duration) (*RemoteTaskClaim, error) {
	if node == nil {
		return nil, ErrExecutorNotFound
	}
	if leaseTTL < 30*time.Second {
		leaseTTL = 30 * time.Second
	}
	if leaseTTL > 15*time.Minute {
		leaseTTL = 15 * time.Minute
	}

	allowedPlatforms := node.Platforms()
	if len(requestedPlatforms) > 0 {
		var intersected []string
		for _, p := range normalizeExecutorPlatforms(requestedPlatforms) {
			if slices.Contains(allowedPlatforms, p) {
				intersected = append(intersected, p)
			}
		}
		allowedPlatforms = intersected
	}
	if len(allowedPlatforms) == 0 {
		return nil, nil
	}

	now := date.Now(ctx)
	_, _ = reclaimExpiredLeasesForNode(ctx, node.ID, now)

	// Re-check loop skips tasks that PrepareAndClaimTask cancels immediately
	// (e.g. account disabled or read-only safe mode) so valid tasks aren't blocked.
	for attempt := 0; attempt < 10; attempt++ {
		candidates, err := model.Query[models.DeliveryTask]().
			WhereEq("executor_kind", models.ExecutorKindRemote).
			WhereEq("status", models.TaskPending).
			WhereIn("platform", allowedPlatforms).
			WhereRaw(
				"(executor_node_id = ? OR executor_account_id IN (SELECT id FROM accounts WHERE owner_user_id = ? AND executor_node_id = ?))",
				node.ID, node.OwnerUserID, node.ID,
			).
			WhereRaw(
				"executor_account_id IN (SELECT id FROM accounts WHERE owner_user_id = ? AND enabled = 1 AND write_enabled = 1 AND (risk_cooldown_until IS NULL OR risk_cooldown_until <= ?))",
				node.OwnerUserID, now,
			).
			WhereGroup(func(q *model.Builder[models.DeliveryTask]) *model.Builder[models.DeliveryTask] {
				return q.WhereNull("next_attempt_at").OrWhere("next_attempt_at", "<=", now)
			}).
			OrderBy("id").
			Limit(1).
			Get(ctx)
		if err != nil {
			return nil, err
		}
		if len(candidates) == 0 {
			return nil, nil
		}

		ct, err := PrepareAndClaimTask(ctx, candidates[0])
		if err != nil {
			return nil, err
		}
		if ct == nil {
			continue
		}

		leaseOwner := fmt.Sprintf("node:%d", node.ID)
		leaseExpires := date.Now(ctx).Add(leaseTTL)
		ct.Task.ExecutorNodeID = new(node.ID)
		ct.Task.LeaseOwner = new(leaseOwner)
		ct.Task.LeaseExpiresAt = &leaseExpires
		if err := model.Save(ctx, &ct.Task); err != nil {
			return nil, err
		}

		media, err := resolveClaimMedia(ctx, ct.Payload, leaseTTL+10*time.Minute)
		if err != nil {
			return nil, err
		}

		return &RemoteTaskClaim{
			TaskID:         ct.Task.ID,
			Platform:       ct.Task.EffectivePlatform(),
			ActionType:     ct.Task.ActionType,
			PluginKey:      ct.Task.PluginKey,
			DestExternalID: ct.Task.EffectiveDestExternalID(),
			DestKind:       ct.Task.EffectiveDestKind(),
			Attempts:       ct.Task.Attempts,
			LeaseExpiresAt: leaseExpires.UTC().Format(time.RFC3339),
			Payload:        ct.Payload,
			Account: RemoteClaimedAccount{
				ID:          ct.Executor.ID,
				Platform:    ct.Executor.EffectivePlatform(),
				AccountType: ct.Executor.EffectiveAccountType(),
				ExternalID:  ct.Executor.EffectiveExternalID(),
				Username:    ct.Executor.Username,
				DisplayName: ct.Executor.DisplayName,
				Credentials: ct.Executor.CredentialsMap(),
			},
			Media: media,
		}, nil
	}

	return nil, nil
}

func resolveClaimMedia(ctx context.Context, payload models.TaskPayload, ttl time.Duration) ([]RemoteClaimedMedia, error) {
	var ordered []int64
	seen := map[int64]bool{}
	if payload.CoverAssetID > 0 {
		seen[payload.CoverAssetID] = true
		ordered = append(ordered, payload.CoverAssetID)
	}
	for _, id := range payload.MediaAssetIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			ordered = append(ordered, id)
		}
	}
	if len(ordered) == 0 {
		return []RemoteClaimedMedia{}, nil
	}

	assets, err := model.Query[models.MediaAsset]().
		WhereIn("id", ordered).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]models.MediaAsset, len(assets))
	for _, a := range assets {
		byID[a.ID] = a
	}

	svc := services.From(ctx)
	out := make([]RemoteClaimedMedia, 0, len(ordered))
	for _, id := range ordered {
		asset, ok := byID[id]
		if !ok {
			continue
		}
		signedURL := ""
		if svc != nil {
			signedURL, _ = svc.SignedMediaURL(ctx, asset.ID, ttl)
		}
		out = append(out, RemoteClaimedMedia{
			ID:           asset.ID,
			OriginalName: asset.OriginalName,
			MimeType:     asset.MimeType,
			MediaKind:    asset.MediaKind,
			SizeBytes:    asset.SizeBytes,
			SignedURL:    signedURL,
			IsCover:      payload.CoverAssetID == asset.ID,
		})
	}

	return out, nil
}

// ReportRemoteTask records the execution outcome reported by an external RPA
// worker node, updates publication status, syncs refreshed cookies if returned,
// and triggers auth_required / risk_cooldown guardrails on failure.
func ReportRemoteTask(ctx context.Context, node *models.ExecutorNode, taskID int64, report RemoteTaskReportInput) error {
	if node == nil {
		return ErrExecutorNotFound
	}

	task, err := model.Find[models.DeliveryTask](ctx, taskID)
	if err != nil {
		return ErrRemoteTaskNotClaimed
	}
	expectedLease := fmt.Sprintf("node:%d", node.ID)
	ownedByNode := (task.ExecutorNodeID != nil && *task.ExecutorNodeID == node.ID) ||
		(task.LeaseOwner != nil && *task.LeaseOwner == expectedLease)
	if task.EffectiveExecutorKind() != models.ExecutorKindRemote || task.Status != models.TaskSending || !ownedByNode {
		return ErrRemoteTaskNotClaimed
	}

	payload := task.Payload()
	pubID := payload.PublicationID
	task.LeaseOwner = nil
	task.LeaseExpiresAt = nil

	// Persist refreshed session cookies/credentials if the worker sent them back.
	if acc, findErr := model.Find[models.Account](ctx, task.ExecutorAccountID); findErr == nil {
		var updated map[string]any
		if strings.TrimSpace(report.UpdatedCookies) != "" {
			if parsed, parseErr := ParseCookieOrStorageState(report.UpdatedCookies); parseErr == nil {
				updated = parsed
			}
		}
		for k, v := range report.UpdatedCredentials {
			if updated == nil {
				updated = map[string]any{}
			}
			updated[k] = v
		}
		if len(updated) > 0 {
			merged := acc.CredentialsMap()
			for k, v := range updated {
				merged[k] = v
			}
			acc.SetCredentialsMap(merged)
			_ = model.Save(ctx, &acc)
		}
	}

	outcome := strings.TrimSpace(strings.ToLower(report.Outcome))
	errMsg := strings.TrimSpace(report.ErrorMessage)

	switch outcome {
	case "done", "draft_saved":
		code := "delivered"
		if outcome == "draft_saved" || task.ActionType == models.TaskActionSaveDraft {
			code = "draft_saved"
		}
		res := &connectors.ExecResult{
			Contacted:    true,
			ResultCode:   code,
			RemotePostID: strings.TrimSpace(report.RemotePostID),
			RemoteURL:    strings.TrimSpace(report.RemoteURL),
		}
		return finishTaskWithOutcome(ctx, &task, pubID, models.TaskDone, code, res, "")

	case "rate_limited":
		delay := time.Duration(report.RetryAfterSeconds) * time.Second
		if delay <= 0 {
			delay = 60 * time.Second
		}
		return deferTask(ctx, &task, delay)

	case "retry_later":
		delay := time.Duration(report.RetryAfterSeconds) * time.Second
		if delay <= 0 {
			delay = 30 * time.Second
		}
		next := date.Now(ctx).Add(delay)
		task.Status = models.TaskPending
		task.NextAttemptAt = &next
		return model.Save(ctx, &task)

	case "auth_expired":
		if errMsg == "" {
			errMsg = "remote RPA session or cookies expired"
		}
		markAccountAuthExpired(ctx, task.ExecutorAccountID, errMsg)
		return finishTaskWithOutcome(ctx, &task, pubID, models.TaskFailed, "auth_expired", nil, errMsg)

	case "risk_challenge":
		if errMsg == "" {
			errMsg = "platform risk challenge / captcha triggered on RPA node"
		}
		cooldown := time.Duration(report.CooldownSeconds) * time.Second
		if cooldown <= 0 {
			cooldown = 30 * time.Minute
		}
		markAccountRiskCooldown(ctx, task.ExecutorAccountID, cooldown, errMsg)
		return finishTaskWithOutcome(ctx, &task, pubID, models.TaskFailed, "risk_challenge", nil, errMsg)

	default:
		if errMsg == "" {
			errMsg = "remote execution failed"
		}
		return finishTaskWithOutcome(ctx, &task, pubID, models.TaskFailed, "remote_failed", nil, errMsg)
	}
}

// IngestRemoteExecutorEvents handles batched comments, DMs, follower events,
// analytics snapshots, and auth expiration alerts pushed by an RPA worker node.
func IngestRemoteExecutorEvents(ctx context.Context, node *models.ExecutorNode, in RemoteEventsInput) (RemoteEventsResult, error) {
	if node == nil {
		return RemoteEventsResult{}, ErrExecutorNotFound
	}
	acc, err := model.Find[models.Account](ctx, in.AccountID)
	if err != nil || acc.OwnerUserID != node.OwnerUserID {
		return RemoteEventsResult{}, ErrRemoteAccountOwnership
	}
	if acc.ExecutorNodeID != nil && *acc.ExecutorNodeID != node.ID {
		return RemoteEventsResult{}, ErrRemoteAccountOwnership
	}

	var result RemoteEventsResult

	if strings.TrimSpace(in.AuthExpired) != "" {
		markAccountAuthExpired(ctx, acc.ID, strings.TrimSpace(in.AuthExpired))
		result.AuthMarked = true
	}

	if len(in.Events) > 0 {
		pluginEvents := make([]plugins.Event, 0, len(in.Events))
		for _, item := range in.Events {
			kind := plugins.EventKind(strings.TrimSpace(strings.ToLower(item.EventKind)))
			switch kind {
			case plugins.EventComment, plugins.EventDirectMessage, plugins.EventMention, plugins.EventMemberJoined, plugins.EventMessage:
			default:
				kind = plugins.EventComment
			}
			extMsgID := strings.TrimSpace(item.ExternalMessageID)
			if extMsgID == "" {
				extMsgID = fmt.Sprintf("rpa-%d-%d", acc.ID, date.Now(ctx).UnixNano())
			}
			text := strings.TrimSpace(item.Text)
			if item.ExternalReplyTo != "" {
				extMsgID = item.ExternalReplyTo
			}
			pluginEvents = append(pluginEvents, plugins.Event{
				Kind:              kind,
				Platform:          acc.EffectivePlatform(),
				AccountID:         acc.ID,
				ExternalChatID:    strings.TrimSpace(item.ExternalTargetID),
				ExternalMessageID: extMsgID,
				ExternalSenderID:  strings.TrimSpace(item.SenderID),
				SenderName:        strings.TrimSpace(item.SenderName),
				Text:              text,
			})
		}
		if len(pluginEvents) > 0 {
			prefix := fmt.Sprintf("rpa:%d:%d", node.ID, acc.ID)
			if _, ingestErr := IngestPlatformEvents(ctx, &acc, prefix, pluginEvents); ingestErr != nil {
				return result, ingestErr
			}
			result.EventsIngested = len(pluginEvents)
		}
	}

	if len(in.Metrics) > 0 {
		points := make([]connectors.MetricPoint, 0, len(in.Metrics))
		for _, m := range in.Metrics {
			points = append(points, connectors.MetricPoint{
				Scope:            m.Scope,
				ExternalObjectID: m.ExternalObjectID,
				ObjectTitle:      m.ObjectTitle,
				Followers:        m.Followers,
				Following:        m.Following,
				PostsCount:       m.PostsCount,
				Views:            m.Views,
				Likes:            m.Likes,
				Comments:         m.Comments,
				Shares:           m.Shares,
				Extra:            m.Extra,
			})
		}
		saved, saveErr := SaveMetricPoints(ctx, &acc, points, true)
		if saveErr != nil {
			return result, saveErr
		}
		result.MetricsSaved = saved
	}

	return result, nil
}

// UpdateRemoteAuthFromWorker updates a QR login handshake from the assigned
// ExecutorNode and provisions or re-links the social account when authorized.
func UpdateRemoteAuthFromWorker(ctx context.Context, node *models.ExecutorNode, sessionID string, in RemoteAuthWorkerUpdateInput) (*models.RemoteAuthSession, error) {
	if node == nil {
		return nil, ErrExecutorNotFound
	}
	rows, err := model.Query[models.RemoteAuthSession]().
		WhereEq("session_id", strings.TrimSpace(sessionID)).
		WhereEq("executor_node_id", node.ID).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrRemoteAuthNotFound
	}
	sess := rows[0]

	status := strings.TrimSpace(strings.ToLower(in.Status))
	switch status {
	case models.RemoteAuthQRReady, models.RemoteAuthScanned, models.RemoteAuthAuthorized, models.RemoteAuthExpired, models.RemoteAuthFailed:
	default:
		return nil, fmt.Errorf("invalid auth session status: %s", status)
	}

	if sess.Status == models.RemoteAuthCancelled || sess.Status == models.RemoteAuthAuthorized {
		return &sess, nil
	}

	sess.Status = status
	if qr := strings.TrimSpace(in.QRImageDataURL); qr != "" {
		sess.QRImageDataURL = qr
	}
	if txt := strings.TrimSpace(in.QRText); txt != "" {
		sess.QRText = txt
	}
	if ext := strings.TrimSpace(in.ExternalID); ext != "" {
		sess.ExternalID = ext
	}
	if user := strings.TrimSpace(in.Username); user != "" {
		sess.Username = user
	}
	if name := strings.TrimSpace(in.DisplayName); name != "" {
		sess.DisplayName = name
	}
	if msg := strings.TrimSpace(in.ErrorMessage); msg != "" {
		sess.ErrorMessage = &msg
	}

	if status == models.RemoteAuthAuthorized {
		creds := map[string]any{}
		if strings.TrimSpace(in.CookiesOrState) != "" {
			if parsed, parseErr := ParseCookieOrStorageState(in.CookiesOrState); parseErr == nil {
				creds = parsed
			}
		}
		for k, v := range in.Credentials {
			creds[k] = v
		}
		if ss, ok := creds["storage_state"].(map[string]any); ok {
			if _, hasTop := creds["cookies"]; !hasTop && ss["cookies"] != nil {
				creds["cookies"] = ss["cookies"]
			}
		}
		if hdr, ok := creds["cookie_header"].(string); !ok || strings.TrimSpace(hdr) == "" {
			if hdr2 := cookieHeaderFromList(creds["cookies"]); hdr2 != "" {
				creds["cookie_header"] = hdr2
			}
		}

		accType := sess.AccountType
		if strings.TrimSpace(in.AccountType) != "" {
			accType = in.AccountType
		}
		acc, provErr := ProvisionRemoteAccount(
			ctx,
			sess.OwnerUserID,
			node.ID,
			sess.Platform,
			accType,
			models.AuthTypeQRSession,
			sess.ExternalID,
			sess.Username,
			sess.DisplayName,
			creds,
			sess.AccountID,
		)
		if provErr != nil {
			msg := provErr.Error()
			sess.Status = models.RemoteAuthFailed
			sess.ErrorMessage = &msg
			_ = model.Save(ctx, &sess)
			return &sess, provErr
		}
		sess.AccountID = new(acc.ID)
		if sess.ExternalID == "" {
			sess.ExternalID = acc.EffectiveExternalID()
		}
		if sess.Username == "" {
			sess.Username = acc.Username
		}
		if sess.DisplayName == "" {
			sess.DisplayName = acc.DisplayName
		}
		sess.ErrorMessage = nil
	}

	if err := model.Save(ctx, &sess); err != nil {
		return nil, err
	}

	return &sess, nil
}

func reclaimExpiredLeasesForNode(ctx context.Context, nodeID int64, now time.Time) (int, error) {
	q := model.Query[models.DeliveryTask]().
		WhereEq("executor_kind", models.ExecutorKindRemote).
		WhereEq("status", models.TaskSending).
		Where("lease_expires_at", "<=", now)
	if nodeID > 0 {
		q = q.WhereEq("executor_node_id", nodeID)
	}
	expired, err := q.Get(ctx)
	if err != nil {
		return 0, err
	}

	reclaimed := 0
	for i := range expired {
		task := expired[i]
		pubID := task.Payload().PublicationID
		task.LeaseOwner = nil
		task.LeaseExpiresAt = nil
		if task.Attempts >= maxAttempts {
			if err := finishTaskWithOutcome(ctx, &task, pubID, models.TaskDeliveryUnknown, "lease_expired", nil, "executor lease expired after max attempts"); err == nil {
				reclaimed++
			}
			continue
		}
		task.Status = models.TaskPending
		task.NextAttemptAt = &now
		if err := model.Save(ctx, &task); err == nil {
			reclaimed++
		}
	}

	return reclaimed, nil
}

// SweepExecutorNodesAndLeases marks stale executor nodes offline, expires
// timed-out QR handshakes, and reclaims expired remote task leases.
func SweepExecutorNodesAndLeases(ctx context.Context) (offlined int, reclaimed int, err error) {
	now := date.Now(ctx)
	cutoff := now.Add(-models.ExecutorHeartbeatTTL)

	nAffected, err := model.Query[models.ExecutorNode]().
		WhereIn("status", []any{models.ExecutorStatusOnline, models.ExecutorStatusDegraded}).
		WhereGroup(func(q *model.Builder[models.ExecutorNode]) *model.Builder[models.ExecutorNode] {
			return q.WhereNull("last_heartbeat_at").OrWhere("last_heartbeat_at", "<", cutoff)
		}).
		Update(ctx, db.Values{"status": models.ExecutorStatusOffline})
	if err != nil {
		return 0, 0, err
	}
	offlined = int(nAffected)

	_, _ = model.Query[models.RemoteAuthSession]().
		WhereIn("status", []any{models.RemoteAuthPending, models.RemoteAuthQRReady, models.RemoteAuthScanned}).
		Where("expires_at", "<=", now).
		Update(ctx, db.Values{"status": models.RemoteAuthExpired})

	reclaimed, err = reclaimExpiredLeasesForNode(ctx, 0, now)
	if err != nil {
		return offlined, reclaimed, err
	}

	return offlined, reclaimed, nil
}
