package mock

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 9. WebhookInboundPort
// -----------------------------------------------------------------------------

func (d *Driver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{
		Methods:       []string{http.MethodGet, http.MethodPost},
		VerifyHeader:  "X-Mock-Signature",
		MaxBodyBytes:  1 << 20,
		AcceptSubpath: false,
	}
}

type mockWebhookPayload struct {
	TargetID   string             `json:"target_id"`
	SenderID   string             `json:"sender_id"`
	SenderName string             `json:"sender_name"`
	Text       string             `json:"text"`
	Kind       domain.MessageKind `json:"kind"`
	TraceID    string             `json:"trace_id"`
}

func (d *Driver) HandleWebhook(ctx context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.WebhookResponse{}, ctx.Err()
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		return provider.WebhookResponse{}, domain.WrapError(domain.ErrAccountNotReady, "mock driver is stopped")
	}

	// Verify signature header when webhook_secret is configured.
	if d.webhookSecret != "" {
		got := ""
		if req.Headers != nil {
			got = req.Headers.Get("X-Mock-Signature")
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(d.webhookSecret)) != 1 {
			return provider.WebhookResponse{
				StatusCode:  http.StatusUnauthorized,
				ContentType: "application/json",
				Body:        []byte(`{"error":"invalid webhook signature"}`),
			}, domain.WrapError(domain.ErrPermissionDenied, "invalid X-Mock-Signature header")
		}
	}

	if strings.EqualFold(req.Method, http.MethodGet) {
		challenge := ""
		if vals := req.Query["challenge"]; len(vals) > 0 {
			challenge = vals[0]
		}
		return provider.WebhookResponse{
			StatusCode:  http.StatusOK,
			ContentType: "text/plain; charset=utf-8",
			Body:        []byte(challenge),
		}, nil
	}
	if !strings.EqualFold(req.Method, http.MethodPost) {
		return provider.WebhookResponse{StatusCode: http.StatusMethodNotAllowed}, domain.WrapError(domain.ErrInvalidArgument, "unsupported webhook method "+req.Method)
	}

	var payload mockWebhookPayload
	if len(req.Body) > 0 {
		if err := json.Unmarshal(req.Body, &payload); err != nil {
			payload.Text = string(req.Body)
		}
	}
	if payload.TargetID == "" {
		payload.TargetID = "target-alice"
	}
	if payload.SenderID == "" {
		payload.SenderID = "webhook-sender"
	}
	if payload.SenderName == "" {
		payload.SenderName = payload.SenderID
	}
	if payload.Kind == domain.MessageKindUnspecified {
		payload.Kind = domain.MessageKindText
	}

	now := d.now()
	tgt, ok := d.targets[payload.TargetID]
	if !ok {
		tgt = domain.Target{
			TargetID:  payload.TargetID,
			AccountID: d.cfg.AccountID,
			Platform:  d.desc.Platform,
			Kind:      domain.TargetKindUser,
			Name:      payload.SenderName,
		}
	}
	tgt.UnreadCount++
	tgt.LastActivityAt = now
	d.targets[payload.TargetID] = tgt

	var extras domain.Extras
	if payload.TraceID != "" {
		extras = domain.Extras{"mock.trace_id": payload.TraceID}
	}
	msg := domain.Message{
		MessageID:  d.nextID("msg"),
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		TargetID:   payload.TargetID,
		TargetKind: tgt.Kind,
		SenderID:   payload.SenderID,
		SenderName: payload.SenderName,
		Kind:       payload.Kind,
		Text:       payload.Text,
		IsOutgoing: false,
		Timestamp:  now,
		Extras:     extras,
	}
	d.messages[payload.TargetID] = append(d.messages[payload.TargetID], msg)

	msgCopy := cloneMsg(msg)
	d.emitEventLocked(domain.EventEnvelope{
		Topic:    "event.inbound.message",
		TargetID: payload.TargetID,
		Message:  &msgCopy,
		Extras:   extras.Clone(),
	})

	respBody, _ := json.Marshal(map[string]any{
		"ok":         true,
		"message_id": msg.MessageID,
	})
	return provider.WebhookResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        respBody,
	}, nil
}
