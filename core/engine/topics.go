// Package engine implements the central Society v2 orchestration runtime:
// provider registration, account lifecycle, unbypassable write/cooldown
// guardrails, 24h idempotency deduplication, Waterfall interception hooks,
// cursor-resumable event streaming, media relay, and graceful drain shutdown.
package engine

import (
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/seam/provider"
)

// InboundMessageHook is threaded through TopicHookInboundMessage Waterfall handlers.
// Handlers may mutate Envelope (e.g. redact/annotate) or set Drop = true to suppress
// downstream delivery, or return an error to abort ingestion.
type InboundMessageHook struct {
	AccountID string
	Envelope  domain.EventEnvelope
	Drop      bool
}

// OutboundSendMessageHook is threaded through TopicHookOutboundSendMessage Waterfall
// handlers before MessagingPort.SendMessage / ReplyMessage executes.
type OutboundSendMessageHook struct {
	AccountID string
	Request   provider.SendMessageRequest
}

// OutboundPublishHook is threaded through TopicHookOutboundPublish Waterfall
// handlers before PublishingPort.PublishContent executes.
type OutboundPublishHook struct {
	AccountID string
	Request   provider.PublishContentRequest
}

// OutboundReplyCommentHook is threaded through TopicHookOutboundReplyComment Waterfall
// handlers before EngagementPort.ReplyComment executes.
type OutboundReplyCommentHook struct {
	AccountID string
	Request   provider.ReplyCommentRequest
}

// Canonical Waterfall interception hook topics.
var (
	TopicHookInboundMessage       = event.NewTopic[InboundMessageHook]("hook.inbound.message")
	TopicHookOutboundSendMessage  = event.NewTopic[OutboundSendMessageHook]("hook.outbound.send_message")
	TopicHookOutboundPublish      = event.NewTopic[OutboundPublishHook]("hook.outbound.publish")
	TopicHookOutboundReplyComment = event.NewTopic[OutboundReplyCommentHook]("hook.outbound.reply_comment")
)

// Canonical domain event broadcast topics.
var (
	TopicInboundMessage     = event.NewTopic[domain.EventEnvelope]("event.inbound.message")
	TopicInboundPublication = event.NewTopic[domain.EventEnvelope](domain.EventTopicInboundPublication)
	TopicAccountStatus      = event.NewTopic[domain.EventEnvelope]("event.account.status")
	TopicAuthChallenge      = event.NewTopic[domain.EventEnvelope]("event.auth.challenge")
	TopicEngagement         = event.NewTopic[domain.EventEnvelope]("event.engagement")
	TopicPublication        = event.NewTopic[domain.EventEnvelope]("event.publication")
	TopicSystem             = event.NewTopic[domain.EventEnvelope]("event.system")
)
