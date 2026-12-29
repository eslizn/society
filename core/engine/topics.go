// Package engine implements the central Society orchestration runtime:
// provider registration, account lifecycle, unbypassable write & bucketed
// cooldown guardrails, 24h idempotency-first command pipeline, universal
// Waterfall interception hooks, streaming media policy pre-upload, local drafts
// & bounded scheduled publishing, pinned-post-safe watch polling, cursor-resumable
// event streaming, and graceful drain shutdown.
package engine

import (
	"context"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/scope"
)

// InboundEventHook is threaded through TopicHookInboundEvent Waterfall handlers
// for every inbound EventEnvelope before persistence and fan-out.
type InboundEventHook struct {
	AccountID string
	Envelope  domain.EventEnvelope
	Drop      bool
}

// OutboundCommandHook is threaded through TopicHookOutboundCommand Waterfall
// handlers for every outbound write command after idempotency admission and
// ExtraSchema.Default injection, before MediaPolicy pre-upload and driver dispatch.
// Request holds a pointer to the concrete command request struct.
type OutboundCommandHook struct {
	AccountID string
	Command   string
	Cap       capability.Cap
	Request   any
}

// OnOutboundCommand registers a compile-time type-safe Waterfall interceptor
// targeting outbound commands whose Request payload has type *Req.
func OnOutboundCommand[Req any](sc *scope.Scope, bus *event.Bus, fn func(ctx context.Context, accountID string, req *Req) error) scope.DisposeFunc {
	if fn == nil {
		return func() {}
	}
	return event.OnWaterfall(bus, sc, TopicHookOutboundCommand, func(ctx context.Context, h OutboundCommandHook) (OutboundCommandHook, error) {
		if req, ok := h.Request.(*Req); ok && req != nil {
			if err := fn(ctx, h.AccountID, req); err != nil {
				return h, err
			}
		}
		return h, nil
	})
}

// Canonical Waterfall interception hook topics.
var (
	TopicHookInboundEvent    = event.NewTopic[InboundEventHook]("hook.inbound.event")
	TopicHookOutboundCommand = event.NewTopic[OutboundCommandHook]("hook.outbound.command")
)

// Canonical domain event broadcast topics.
var (
	TopicInboundMessage     = event.NewTopic[domain.EventEnvelope](domain.EventTopicInboundMessage)
	TopicInboundPublication = event.NewTopic[domain.EventEnvelope](domain.EventTopicInboundPublication)
	TopicAccountStatus      = event.NewTopic[domain.EventEnvelope](domain.EventTopicAccountStatus)
	TopicAuthChallenge      = event.NewTopic[domain.EventEnvelope](domain.EventTopicAuthChallenge)
	TopicEngagement         = event.NewTopic[domain.EventEnvelope](domain.EventTopicEngagement)
	TopicPublication        = event.NewTopic[domain.EventEnvelope](domain.EventTopicPublication)
	TopicRelation           = event.NewTopic[domain.EventEnvelope](domain.EventTopicRelation)
	TopicMutation           = event.NewTopic[domain.EventEnvelope](domain.EventTopicMutation)
	TopicScheduleFailed     = event.NewTopic[domain.EventEnvelope](domain.EventTopicScheduleFailed)
	TopicSystem             = event.NewTopic[domain.EventEnvelope](domain.EventTopicSystem)
)
