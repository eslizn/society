// Package bridge provides the optional Argos MCP Streamable HTTP bridge for
// Society v2. It projects Society Unary operations as MCP Tools with strict
// read-only / destructive side-effect annotations, live enable/disable toggling,
// optional ApprovalHook enforcement for PrincipalAgent destructive calls, and
// unbypassable Engine capability / write / cooldown guardrails.
package bridge

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/argos-io/argos/core/contract"
	argoserr "github.com/argos-io/argos/core/errors"
	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/pipeline"
	argossec "github.com/argos-io/argos/core/security"
	"github.com/argos-io/argos/core/server"
	"github.com/argos-io/argos/core/transport"
	"github.com/argos-io/argos/plugin/codec/mcp"
	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/plugin/builtin"
)

const (
	// ServiceName is the Canonical IR service name under which Society MCP tools
	// are registered on an Argos *server.Server.
	ServiceName = "society.v1.MCPTools"

	bridgeFilterName = "society-mcp-bridge-gate"
)

// ApprovalHook inspects an incoming destructive tool call made by a
// security.PrincipalAgent caller and returns a non-nil error to reject it.
type ApprovalHook func(ctx context.Context, toolName string, args map[string]any) error

// Options configures a Society MCP Streamable HTTP Bridge.
type Options struct {
	// Engine is the Society v2 orchestration runtime (required).
	Engine *engine.Engine
	// BuiltinRegistry optionally supplies built-in plugin states to list_plugins.
	BuiltinRegistry *builtin.Registry
	// Server optionally attaches the MCP bridge onto an existing Argos *server.Server
	// (e.g. sharing a listener with ConnectRPC/HTTP-JSON). When nil, NewBridge
	// constructs a dedicated *server.Server configured with the MCP protocol.
	Server *server.Server
	// Transports optionally configures ServerTransports when Server is nil.
	Transports []transport.ServerTransport
	// ExtraFilters optionally installs additional Argos server filters when Server is nil.
	ExtraFilters []pipeline.FilterSpec
	// ServerName announced in MCP initialize (default "society-mcp").
	ServerName string
	// ServerVersion announced in MCP initialize (default "2.0.0").
	ServerVersion string
	// AllowedOrigins configures Streamable HTTP Origin allow-list (forwarded to Argos MCP).
	AllowedOrigins []string
	// RequireSession enforces Mcp-Session-Id on non-initialize requests when true.
	RequireSession bool
	// StartDisabled creates the bridge in disabled state (default false = enabled).
	StartDisabled bool
	// DefaultPrincipal sets the fallback PrincipalType when no security.Identity
	// is attached to ctx (defaults to argossec.PrincipalAgent for fail-safe enforcement).
	DefaultPrincipal argossec.PrincipalType
	// ApprovalHook optionally gates destructive tools when invoked by PrincipalAgent.
	ApprovalHook ApprovalHook
}

// Bridge exposes Society v2 Unary operations over Argos MCP Streamable HTTP.
type Bridge struct {
	engine           *engine.Engine
	builtins         *builtin.Registry
	proto            *mcp.Protocol
	server           *server.Server
	defaultPrincipal argossec.PrincipalType

	enabled atomic.Bool

	hookMu sync.RWMutex
	hook   ApprovalHook
}

// NewBridge constructs a Bridge, registers Society Unary operations as MCP tools,
// binds Argos MCP Streamable HTTP system handlers, and installs the live
// enable/disable gate filter.
func NewBridge(opts Options) (*Bridge, error) {
	if opts.Engine == nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "mcp bridge requires a non-nil engine")
	}

	serverName := strings.TrimSpace(opts.ServerName)
	if serverName == "" {
		serverName = "society-mcp"
	}
	serverVersion := strings.TrimSpace(opts.ServerVersion)
	if serverVersion == "" {
		serverVersion = "2.0.0"
	}
	defaultPrincipal := opts.DefaultPrincipal
	if defaultPrincipal == "" {
		defaultPrincipal = argossec.PrincipalAgent
	}

	protoOpts := []mcp.Option{
		mcp.WithServerInfo(serverName, serverVersion),
	}
	if len(opts.AllowedOrigins) > 0 {
		protoOpts = append(protoOpts, mcp.WithAllowedOrigins(opts.AllowedOrigins...))
	}
	if opts.RequireSession {
		protoOpts = append(protoOpts, mcp.WithRequireSession(true))
	}

	b := &Bridge{
		engine:           opts.Engine,
		builtins:         opts.BuiltinRegistry,
		proto:            mcp.NewStreamableHTTPProtocol(protoOpts...),
		defaultPrincipal: defaultPrincipal,
		hook:             opts.ApprovalHook,
	}
	b.enabled.Store(!opts.StartDisabled)

	srv := opts.Server
	if srv == nil {
		filters := make([]pipeline.FilterSpec, 0, len(opts.ExtraFilters)+1)
		filters = append(filters, opts.ExtraFilters...)
		filters = append(filters, b.FilterSpec())

		srvOpts := []server.Option{
			server.WithProtocols(b.proto),
			server.WithFilters(filters...),
		}
		if len(opts.Transports) > 0 {
			srvOpts = append(srvOpts, server.WithTransports(opts.Transports...))
		}
		srv = server.New(srvOpts...)
	}
	b.server = srv

	if err := b.Attach(srv); err != nil {
		return nil, err
	}
	return b, nil
}

// Protocol returns the underlying Argos MCP Streamable HTTP *mcp.Protocol.
func (b *Bridge) Protocol() *mcp.Protocol {
	if b == nil {
		return nil
	}
	return b.proto
}

// Server returns the bound Argos *server.Server.
func (b *Bridge) Server() *server.Server {
	if b == nil {
		return nil
	}
	return b.server
}

// Enabled reports whether the MCP bridge is currently accepting requests.
func (b *Bridge) Enabled() bool {
	if b == nil {
		return false
	}
	return b.enabled.Load()
}

// SetEnabled toggles live MCP bridge availability without restarting the server.
func (b *Bridge) SetEnabled(enabled bool) {
	if b == nil {
		return
	}
	b.enabled.Store(enabled)
}

// SetApprovalHook updates the destructive-tool approval hook live.
func (b *Bridge) SetApprovalHook(hook ApprovalHook) {
	if b == nil {
		return
	}
	b.hookMu.Lock()
	b.hook = hook
	b.hookMu.Unlock()
}

func (b *Bridge) getApprovalHook() ApprovalHook {
	b.hookMu.RLock()
	h := b.hook
	b.hookMu.RUnlock()
	return h
}

func (b *Bridge) callerPrincipal(ctx context.Context) argossec.PrincipalType {
	if id, ok := argossec.IdentityFromContext(ctx); ok && id != nil && id.Type != "" {
		return id.Type
	}
	return b.defaultPrincipal
}

// FilterSpec returns the Argos server filter enforcing live SetEnabled gating
// on MCP protocol and society.v1.MCPTools operations without interfering with
// other protocols sharing the same Argos server.
func (b *Bridge) FilterSpec() pipeline.FilterSpec {
	return pipeline.FilterSpec{
		Name:     bridgeFilterName,
		Priority: pipeline.PriorityBusiness,
		Stages:   []pipeline.Stage{pipeline.StageServer},
		Interceptor: pipeline.FuncInterceptor{
			Unary: func(next pipeline.Handler) pipeline.Handler {
				return func(ctx context.Context, req *message.Envelope) (*message.Envelope, error) {
					if !b.Enabled() && isBridgeRequest(ctx, req) {
						if req != nil && req.Service == mcp.InternalService {
							return nil, argoserr.New(argoserr.CodeUnavailable, "MCP bridge is disabled").
								WithDomain(argoserr.DomainProtocol).
								WithRemediation("Enable the Society MCP bridge via SetEnabled(true) before issuing MCP requests.").
								WithDetails(argoserr.Detail{Type: "argos.mcp/http-status", Value: []byte("503")})
						}
						return nil, argoserr.New(argoserr.CodeFailedPrecondition, "MCP bridge is disabled").
							WithDomain(argoserr.DomainBusiness).
							WithRemediation("Enable the Society MCP bridge via SetEnabled(true) before issuing MCP requests.")
					}
					return next(ctx, req)
				}
			},
			Stream: func(next pipeline.StreamHandler) pipeline.StreamHandler {
				return func(ctx context.Context, st pipeline.Stream) error {
					if !b.Enabled() {
						if ci, ok := pipeline.CallInfoFromContext(ctx); ok &&
							(ci.Protocol == "mcp-http" || ci.Protocol == "mcp-stdio" || ci.Service == mcp.InternalService || ci.Service == ServiceName) {
							return argoserr.New(argoserr.CodeFailedPrecondition, "MCP bridge is disabled").
								WithDomain(argoserr.DomainBusiness).
								WithRemediation("Enable the Society MCP bridge via SetEnabled(true) before issuing MCP requests.")
						}
					}
					return next(ctx, st)
				}
			},
		},
	}
}

func isBridgeRequest(ctx context.Context, req *message.Envelope) bool {
	if req != nil && (req.Service == mcp.InternalService || req.Service == ServiceName) {
		return true
	}
	if ci, ok := pipeline.CallInfoFromContext(ctx); ok {
		if ci.Protocol == "mcp-http" || ci.Protocol == "mcp-stdio" {
			return true
		}
		if ci.Service == mcp.InternalService || ci.Service == ServiceName {
			return true
		}
	}
	return false
}

func hasFilterSpec(specs []pipeline.FilterSpec, name string) bool {
	for _, sp := range specs {
		if sp.Name == name {
			return true
		}
	}
	return false
}

// Attach registers all projected Society Unary MCP tools onto srv, binds Argos
// MCP system handlers via Protocol.BindServer(srv), and installs FilterSpec()
// if not already present.
func (b *Bridge) Attach(srv *server.Server) error {
	if b == nil || srv == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "bridge and server must not be nil")
	}

	if err := b.registerTools(srv); err != nil {
		return err
	}
	b.proto.BindServer(srv)

	if !hasFilterSpec(srv.LocalFilters(), bridgeFilterName) {
		if fc := srv.FilterChain(); fc != nil && !hasFilterSpec(fc.Specs(), bridgeFilterName) {
			fc.Append(b.FilterSpec())
		}
	}
	return nil
}

// Serve runs the bound Argos *server.Server until ctx is cancelled.
func (b *Bridge) Serve(ctx context.Context) error {
	if b == nil || b.server == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "mcp bridge server is nil")
	}
	return b.server.Serve(ctx)
}

// Drain gracefully drains the bound Argos *server.Server.
func (b *Bridge) Drain(ctx context.Context) error {
	if b == nil || b.server == nil {
		return nil
	}
	return b.server.Drain(ctx)
}

// -----------------------------------------------------------------------------
// Tool registration helper
// -----------------------------------------------------------------------------

func registerTool[Req, Resp any](
	b *Bridge,
	srv *server.Server,
	methodName string,
	toolName string,
	title string,
	description string,
	sideEffect contract.SideEffect,
	idempotent bool,
	inputSchema string,
	fn func(ctx context.Context, req *Req) (*Resp, error),
) error {
	op := &contract.Operation{
		Service:     ServiceName,
		Name:        methodName,
		Description: description,
		Pattern:     contract.PatternUnary,
		SideEffect:  sideEffect,
		Idempotent:  idempotent,
		Tool: contract.ToolAnnotations{
			Name:  toolName,
			Title: title,
		},
		InputSchema: json.RawMessage(inputSchema),
	}
	spec := &contract.OperationSpec{
		Operation:   op,
		NewRequest:  func() any { return new(Req) },
		NewResponse: func() any { return new(Resp) },
	}
	return srv.RegisterUnary(spec, func(ctx context.Context, env *message.Envelope) (*message.Envelope, error) {
		meta := message.EnsureMetadata(nil)
		if env != nil {
			if id := env.Meta.Get(mcp.HeaderJSONRPCID); id != "" {
				meta.Set(mcp.HeaderJSONRPCID, id)
			}
			if kind := env.Meta.Get(mcp.HeaderMCPKind); kind != "" {
				meta.Set(mcp.HeaderMCPKind, kind)
			}
			if sid := env.Meta.Get(mcp.HeaderMCPSessionID); sid != "" {
				meta.Set(mcp.HeaderMCPSessionID, sid)
			}
		}
		errEnv := &message.Envelope{
			Service: op.Service,
			Method:  op.Name,
			Pattern: message.PatternUnary,
			Meta:    meta,
		}

		if !b.Enabled() {
			return errEnv, argoserr.New(argoserr.CodeFailedPrecondition, "MCP bridge is disabled").
				WithDomain(argoserr.DomainBusiness).
				WithRemediation("Enable the Society MCP bridge via SetEnabled(true) before invoking tools.")
		}

		var typedReq *Req
		if env != nil {
			switch v := env.Body.(type) {
			case *Req:
				typedReq = v
			case Req:
				typedReq = &v
			case nil:
				typedReq = new(Req)
			default:
				return errEnv, argoserr.Newf(argoserr.CodeInvalidArgument, "unexpected request body type %T for %s", env.Body, toolName)
			}
		} else {
			typedReq = new(Req)
		}

		// Enforce ApprovalHook for PrincipalAgent calls on destructive operations.
		if sideEffect == contract.SideEffectDestructive && b.callerPrincipal(ctx) == argossec.PrincipalAgent {
			if hook := b.getApprovalHook(); hook != nil {
				argsMap := decodeArgsMap(env, typedReq)
				if err := hook(ctx, toolName, argsMap); err != nil {
					return errEnv, mapApprovalError(toolName, err)
				}
			}
		}

		resp, err := fn(ctx, typedReq)
		if err != nil {
			return errEnv, mapDomainError(err)
		}

		return &message.Envelope{
			Service: op.Service,
			Method:  op.Name,
			Pattern: message.PatternUnary,
			Meta:    meta,
			Body:    resp,
		}, nil
	})
}

func decodeArgsMap(env *message.Envelope, typedReq any) map[string]any {
	out := make(map[string]any)
	if env != nil && len(env.Raw) > 0 {
		if err := json.Unmarshal(env.Raw, &out); err == nil && out != nil {
			return out
		}
	}
	if typedReq != nil {
		if raw, err := json.Marshal(typedReq); err == nil {
			_ = json.Unmarshal(raw, &out)
		}
	}
	return out
}

// -----------------------------------------------------------------------------
// Projected Society Unary MCP Tool DTOs and registrations
// -----------------------------------------------------------------------------

type listProvidersArgs struct {
	Platform   string `json:"platform,omitempty"`
	NodeID     string `json:"node_id,omitempty"`
	RemoteOnly bool   `json:"remote_only,omitempty"`
}

type listProvidersResp struct {
	Providers []provider.ProviderDescriptor `json:"providers"`
}

type listAccountsArgs struct {
	Platform   string               `json:"platform,omitempty"`
	ProviderID string               `json:"provider_id,omitempty"`
	Status     domain.AccountStatus `json:"status,omitempty"`
	NodeID     string               `json:"node_id,omitempty"`
}

type listAccountsResp struct {
	Accounts []domain.Account `json:"accounts"`
}

type getCapabilitiesArgs struct {
	AccountID string `json:"account_id"`
}

type getCapabilitiesResp struct {
	AccountID       string                     `json:"account_id"`
	StaticCaps      capability.Set             `json:"static_caps"`
	ActiveCaps      capability.Set             `json:"active_caps"`
	DisabledReasons map[string]string          `json:"disabled_reasons,omitempty"`
	SummaryChips    []capability.SummaryChip   `json:"summary_chips,omitempty"`
}

type listTargetsArgs struct {
	AccountID string            `json:"account_id"`
	Kind      domain.TargetKind `json:"kind,omitempty"`
	Query     string            `json:"query,omitempty"`
	PageSize  int32             `json:"page_size,omitempty"`
	PageToken string            `json:"page_token,omitempty"`
}

type listMessagesArgs struct {
	AccountID       string `json:"account_id"`
	TargetID        string `json:"target_id"`
	BeforeMessageID string `json:"before_message_id,omitempty"`
	AfterMessageID  string `json:"after_message_id,omitempty"`
	PageSize        int32  `json:"page_size,omitempty"`
	PageToken       string `json:"page_token,omitempty"`
}

type sendMessageArgs struct {
	AccountID      string             `json:"account_id"`
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	TargetID       string             `json:"target_id"`
	TargetKind     domain.TargetKind  `json:"target_kind,omitempty"`
	Kind           domain.MessageKind `json:"kind,omitempty"`
	Text           string             `json:"text,omitempty"`
	Media          []domain.MediaRef  `json:"media,omitempty"`
	MentionIDs     []string           `json:"mention_ids,omitempty"`
	Extras         domain.Extras      `json:"extras,omitempty"`
}

type sendMessageResp struct {
	Message domain.Message `json:"message"`
}

type publishContentArgs struct {
	AccountID      string             `json:"account_id"`
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	DraftID        string             `json:"draft_id,omitempty"`
	Kind           domain.ContentKind `json:"kind,omitempty"`
	Title          string             `json:"title,omitempty"`
	Body           string             `json:"body,omitempty"`
	Media          []domain.MediaRef  `json:"media,omitempty"`
	Cover          *domain.MediaRef   `json:"cover,omitempty"`
	Tags           []string           `json:"tags,omitempty"`
	Visibility     string             `json:"visibility,omitempty"`
	Location       string             `json:"location,omitempty"`
	Extras         domain.Extras      `json:"extras,omitempty"`
}

type publishContentResp struct {
	Publication domain.Publication `json:"publication"`
}

type deletePublicationArgs struct {
	AccountID     string        `json:"account_id"`
	PublicationID string        `json:"publication_id"`
	RemoteID      string        `json:"remote_id,omitempty"`
	Extras        domain.Extras `json:"extras,omitempty"`
}

type deleteResp struct {
	Deleted bool `json:"deleted"`
}

type listCommentsArgs struct {
	AccountID       string `json:"account_id"`
	ContentID       string `json:"content_id"`
	ParentCommentID string `json:"parent_comment_id,omitempty"`
	SortBy          string `json:"sort_by,omitempty"`
	PageSize        int32  `json:"page_size,omitempty"`
	PageToken       string `json:"page_token,omitempty"`
}

type replyCommentArgs struct {
	AccountID       string            `json:"account_id"`
	IdempotencyKey  string            `json:"idempotency_key,omitempty"`
	ContentID       string            `json:"content_id"`
	ParentCommentID string            `json:"parent_comment_id,omitempty"`
	Text            string            `json:"text"`
	Media           []domain.MediaRef `json:"media,omitempty"`
	Extras          domain.Extras     `json:"extras,omitempty"`
}

type replyCommentResp struct {
	Comment domain.Comment `json:"comment"`
}

type deleteCommentArgs struct {
	AccountID string        `json:"account_id"`
	ContentID string        `json:"content_id"`
	CommentID string        `json:"comment_id"`
	Extras    domain.Extras `json:"extras,omitempty"`
}

type getAccountMetricsArgs struct {
	AccountID   string   `json:"account_id"`
	StartTime   string   `json:"start_time,omitempty"`
	EndTime     string   `json:"end_time,omitempty"`
	MetricNames []string `json:"metric_names,omitempty"`
}

type getAccountMetricsResp struct {
	Metrics domain.MetricSnapshot `json:"metrics"`
}

type listPluginsArgs struct {
	Kind    domain.PluginKind `json:"kind,omitempty"`
	Enabled *bool             `json:"enabled,omitempty"`
}

type listPluginsResp struct {
	Plugins []domain.PluginSummary `json:"plugins"`
}

func (b *Bridge) registerTools(srv *server.Server) error {
	// 1. list_providers (read-only)
	if err := registerTool(
		b, srv, "ListProviders", "list_providers", "List Providers",
		"List registered Society platform providers and their static capabilities.",
		contract.SideEffectReadOnly, true,
		`{"type":"object","properties":{"platform":{"type":"string"},"node_id":{"type":"string"},"remote_only":{"type":"boolean"}}}`,
		func(_ context.Context, req *listProvidersArgs) (*listProvidersResp, error) {
			list := b.engine.ListProviders(engine.ProviderFilter{
				Platform:   req.Platform,
				NodeID:     req.NodeID,
				RemoteOnly: req.RemoteOnly,
			})
			if list == nil {
				list = []provider.ProviderDescriptor{}
			}
			return &listProvidersResp{Providers: list}, nil
		},
	); err != nil {
		return err
	}

	// 2. list_accounts (read-only)
	if err := registerTool(
		b, srv, "ListAccounts", "list_accounts", "List Accounts",
		"List configured social and messaging accounts with live status, guardrail flags, and masked credentials.",
		contract.SideEffectReadOnly, true,
		`{"type":"object","properties":{"platform":{"type":"string"},"provider_id":{"type":"string"},"status":{"type":"string"},"node_id":{"type":"string"}}}`,
		func(ctx context.Context, req *listAccountsArgs) (*listAccountsResp, error) {
			accs, err := b.engine.ListAccounts(ctx, storage.AccountFilter{
				Platform:   req.Platform,
				ProviderID: req.ProviderID,
				Status:     req.Status,
				NodeID:     req.NodeID,
			})
			if err != nil {
				return nil, err
			}
			if accs == nil {
				accs = []domain.Account{}
			}
			return &listAccountsResp{Accounts: accs}, nil
		},
	); err != nil {
		return err
	}

	// 3. get_capabilities (read-only)
	if err := registerTool(
		b, srv, "GetCapabilities", "get_capabilities", "Get Account Capabilities",
		"Inspect static and live active capabilities, disabled reasons, and guardrail chips for an account.",
		contract.SideEffectReadOnly, true,
		`{"type":"object","properties":{"account_id":{"type":"string"}},"required":["account_id"]}`,
		func(ctx context.Context, req *getCapabilitiesArgs) (*getCapabilitiesResp, error) {
			if strings.TrimSpace(req.AccountID) == "" {
				return nil, domain.WrapError(domain.ErrInvalidArgument, "account_id is required")
			}
			rep, err := b.engine.GetCapabilities(ctx, req.AccountID)
			if err != nil {
				return nil, err
			}
			reasons := make(map[string]string, len(rep.DisabledReasons))
			for capKey, txt := range rep.DisabledReasons {
				reasons[string(capKey)] = txt.Resolve(b.engine.Catalog(), "en-US")
			}
			return &getCapabilitiesResp{
				AccountID:       req.AccountID,
				StaticCaps:      rep.StaticCaps,
				ActiveCaps:      rep.ActiveCaps,
				DisabledReasons: reasons,
				SummaryChips:    rep.SummaryChips,
			}, nil
		},
	); err != nil {
		return err
	}

	// 4. list_targets (read-only)
	if err := registerTool(
		b, srv, "ListTargets", "list_targets", "List Conversation Targets",
		"List conversation targets (users, rooms, channels, threads) accessible to an account.",
		contract.SideEffectReadOnly, true,
		`{"type":"object","properties":{"account_id":{"type":"string"},"kind":{"type":"string"},"query":{"type":"string"},"page_size":{"type":"integer"},"page_token":{"type":"string"}},"required":["account_id"]}`,
		func(ctx context.Context, req *listTargetsArgs) (*provider.ListTargetsResult, error) {
			res, err := b.engine.ListTargets(ctx, req.AccountID, provider.ListTargetsRequest{
				Kind:      req.Kind,
				Query:     req.Query,
				PageSize:  req.PageSize,
				PageToken: req.PageToken,
			})
			if err != nil {
				return nil, err
			}
			if res.Targets == nil {
				res.Targets = []domain.Target{}
			}
			return &res, nil
		},
	); err != nil {
		return err
	}

	// 5. list_messages (read-only)
	if err := registerTool(
		b, srv, "ListMessages", "list_messages", "List Messages",
		"Fetch message history for a target conversation on an account.",
		contract.SideEffectReadOnly, true,
		`{"type":"object","properties":{"account_id":{"type":"string"},"target_id":{"type":"string"},"before_message_id":{"type":"string"},"after_message_id":{"type":"string"},"page_size":{"type":"integer"},"page_token":{"type":"string"}},"required":["account_id","target_id"]}`,
		func(ctx context.Context, req *listMessagesArgs) (*provider.ListMessagesResult, error) {
			res, err := b.engine.ListMessages(ctx, req.AccountID, provider.ListMessagesRequest{
				TargetID:        req.TargetID,
				BeforeMessageID: req.BeforeMessageID,
				AfterMessageID:  req.AfterMessageID,
				PageSize:        req.PageSize,
				PageToken:       req.PageToken,
			})
			if err != nil {
				return nil, err
			}
			if res.Messages == nil {
				res.Messages = []domain.Message{}
			}
			return &res, nil
		},
	); err != nil {
		return err
	}

	// 6. send_message (destructive)
	if err := registerTool(
		b, srv, "SendMessage", "send_message", "Send Message",
		"Send an outbound message through an account. Subject to account write_enabled, cooldown, and agent approval guardrails.",
		contract.SideEffectDestructive, false,
		`{"type":"object","properties":{"account_id":{"type":"string"},"target_id":{"type":"string"},"target_kind":{"type":"string"},"kind":{"type":"string","default":"text"},"text":{"type":"string"},"idempotency_key":{"type":"string"},"mention_ids":{"type":"array","items":{"type":"string"}}},"required":["account_id","target_id"]}`,
		func(ctx context.Context, req *sendMessageArgs) (*sendMessageResp, error) {
			kind := req.Kind
			if kind == domain.MessageKindUnspecified {
				kind = domain.MessageKindText
			}
			msg, err := b.engine.SendMessage(ctx, req.AccountID, provider.SendMessageRequest{
				IdempotencyKey: req.IdempotencyKey,
				TargetID:       req.TargetID,
				TargetKind:     req.TargetKind,
				Kind:           kind,
				Text:           req.Text,
				Media:          req.Media,
				MentionIDs:     req.MentionIDs,
				Extras:         req.Extras,
			})
			if err != nil {
				return nil, err
			}
			return &sendMessageResp{Message: msg}, nil
		},
	); err != nil {
		return err
	}

	// 7. publish_content (destructive)
	if err := registerTool(
		b, srv, "PublishContent", "publish_content", "Publish Content",
		"Publish social content (post, article, gallery, video) through an account. Subject to write_enabled, cooldown, and agent approval guardrails.",
		contract.SideEffectDestructive, false,
		`{"type":"object","properties":{"account_id":{"type":"string"},"kind":{"type":"string","default":"post"},"title":{"type":"string"},"body":{"type":"string"},"tags":{"type":"array","items":{"type":"string"}},"visibility":{"type":"string"},"idempotency_key":{"type":"string"}},"required":["account_id"]}`,
		func(ctx context.Context, req *publishContentArgs) (*publishContentResp, error) {
			kind := req.Kind
			if kind == domain.ContentKindUnspecified {
				kind = domain.ContentKindPost
			}
			pub, err := b.engine.PublishContent(ctx, req.AccountID, provider.PublishContentRequest{
				IdempotencyKey: req.IdempotencyKey,
				DraftID:        req.DraftID,
				Kind:           kind,
				Title:          req.Title,
				Body:           req.Body,
				Media:          req.Media,
				Cover:          req.Cover,
				Tags:           req.Tags,
				Visibility:     req.Visibility,
				Location:       req.Location,
				Extras:         req.Extras,
			})
			if err != nil {
				return nil, err
			}
			return &publishContentResp{Publication: pub}, nil
		},
	); err != nil {
		return err
	}

	// 8. delete_publication (destructive)
	if err := registerTool(
		b, srv, "DeletePublication", "delete_publication", "Delete Publication",
		"Delete a scheduled or published content item. Subject to write_enabled, cooldown, and agent approval guardrails.",
		contract.SideEffectDestructive, false,
		`{"type":"object","properties":{"account_id":{"type":"string"},"publication_id":{"type":"string"},"remote_id":{"type":"string"}},"required":["account_id","publication_id"]}`,
		func(ctx context.Context, req *deletePublicationArgs) (*deleteResp, error) {
			if err := b.engine.DeletePublication(ctx, req.AccountID, provider.DeletePublicationRequest{
				PublicationID: req.PublicationID,
				RemoteID:      req.RemoteID,
				Extras:        req.Extras,
			}); err != nil {
				return nil, err
			}
			return &deleteResp{Deleted: true}, nil
		},
	); err != nil {
		return err
	}

	// 9. list_comments (read-only)
	if err := registerTool(
		b, srv, "ListComments", "list_comments", "List Comments",
		"List comments on a published content item.",
		contract.SideEffectReadOnly, true,
		`{"type":"object","properties":{"account_id":{"type":"string"},"content_id":{"type":"string"},"parent_comment_id":{"type":"string"},"sort_by":{"type":"string"},"page_size":{"type":"integer"},"page_token":{"type":"string"}},"required":["account_id","content_id"]}`,
		func(ctx context.Context, req *listCommentsArgs) (*provider.ListCommentsResult, error) {
			res, err := b.engine.ListComments(ctx, req.AccountID, provider.ListCommentsRequest{
				ContentID:       req.ContentID,
				ParentCommentID: req.ParentCommentID,
				SortBy:          req.SortBy,
				PageSize:        req.PageSize,
				PageToken:       req.PageToken,
			})
			if err != nil {
				return nil, err
			}
			if res.Comments == nil {
				res.Comments = []domain.Comment{}
			}
			return &res, nil
		},
	); err != nil {
		return err
	}

	// 10. reply_comment (destructive)
	if err := registerTool(
		b, srv, "ReplyComment", "reply_comment", "Reply Comment",
		"Post a reply to a comment on a published content item. Subject to write_enabled, cooldown, and agent approval guardrails.",
		contract.SideEffectDestructive, false,
		`{"type":"object","properties":{"account_id":{"type":"string"},"content_id":{"type":"string"},"parent_comment_id":{"type":"string"},"text":{"type":"string"},"idempotency_key":{"type":"string"}},"required":["account_id","content_id","text"]}`,
		func(ctx context.Context, req *replyCommentArgs) (*replyCommentResp, error) {
			comment, err := b.engine.ReplyComment(ctx, req.AccountID, provider.ReplyCommentRequest{
				IdempotencyKey:  req.IdempotencyKey,
				ContentID:       req.ContentID,
				ParentCommentID: req.ParentCommentID,
				Text:            req.Text,
				Media:           req.Media,
				Extras:          req.Extras,
			})
			if err != nil {
				return nil, err
			}
			return &replyCommentResp{Comment: comment}, nil
		},
	); err != nil {
		return err
	}

	// 11. delete_comment (destructive)
	if err := registerTool(
		b, srv, "DeleteComment", "delete_comment", "Delete Comment",
		"Delete a comment on a published content item. Subject to write_enabled, cooldown, and agent approval guardrails.",
		contract.SideEffectDestructive, false,
		`{"type":"object","properties":{"account_id":{"type":"string"},"content_id":{"type":"string"},"comment_id":{"type":"string"}},"required":["account_id","content_id","comment_id"]}`,
		func(ctx context.Context, req *deleteCommentArgs) (*deleteResp, error) {
			if err := b.engine.DeleteComment(ctx, req.AccountID, provider.DeleteCommentRequest{
				ContentID: req.ContentID,
				CommentID: req.CommentID,
				Extras:    req.Extras,
			}); err != nil {
				return nil, err
			}
			return &deleteResp{Deleted: true}, nil
		},
	); err != nil {
		return err
	}

	// 12. get_account_metrics (read-only)
	if err := registerTool(
		b, srv, "GetAccountMetrics", "get_account_metrics", "Get Account Metrics",
		"Fetch follower, reach, and engagement analytics metrics for an account.",
		contract.SideEffectReadOnly, true,
		`{"type":"object","properties":{"account_id":{"type":"string"},"start_time":{"type":"string","format":"date-time"},"end_time":{"type":"string","format":"date-time"},"metric_names":{"type":"array","items":{"type":"string"}}},"required":["account_id"]}`,
		func(ctx context.Context, req *getAccountMetricsArgs) (*getAccountMetricsResp, error) {
			var startTime, endTime time.Time
			if s := strings.TrimSpace(req.StartTime); s != "" {
				parsed, err := time.Parse(time.RFC3339, s)
				if err != nil {
					return nil, domain.WrapError(domain.ErrInvalidArgument, "invalid start_time (expected RFC3339)")
				}
				startTime = parsed
			}
			if s := strings.TrimSpace(req.EndTime); s != "" {
				parsed, err := time.Parse(time.RFC3339, s)
				if err != nil {
					return nil, domain.WrapError(domain.ErrInvalidArgument, "invalid end_time (expected RFC3339)")
				}
				endTime = parsed
			}
			snap, err := b.engine.GetAccountMetrics(ctx, req.AccountID, provider.GetAccountMetricsRequest{
				StartTime:   startTime,
				EndTime:     endTime,
				MetricNames: req.MetricNames,
			})
			if err != nil {
				return nil, err
			}
			return &getAccountMetricsResp{Metrics: snap}, nil
		},
	); err != nil {
		return err
	}

	// 13. list_plugins (read-only)
	if err := registerTool(
		b, srv, "ListPlugins", "list_plugins", "List Plugins",
		"List installed Goja, webhook, and built-in automation plugins without exposing raw source code.",
		contract.SideEffectReadOnly, true,
		`{"type":"object","properties":{"kind":{"type":"string","enum":["js","builtin","webhook"]},"enabled":{"type":"boolean"}}}`,
		func(ctx context.Context, req *listPluginsArgs) (*listPluginsResp, error) {
			recs, err := b.engine.Store().ListPlugins(ctx, storage.PluginFilter{
				Kind:    req.Kind,
				Enabled: req.Enabled,
			})
			if err != nil {
				return nil, err
			}
			seen := make(map[string]bool, len(recs))
			summaries := make([]domain.PluginSummary, 0, len(recs))
			for _, rec := range recs {
				seen[rec.PluginID] = true
				summaries = append(summaries, rec.Summary())
			}
			if b.builtins != nil {
				for _, rec := range b.builtins.PluginRecords() {
					if seen[rec.PluginID] {
						continue
					}
					if req.Kind != "" && rec.Kind != req.Kind {
						continue
					}
					if req.Enabled != nil && rec.Enabled != *req.Enabled {
						continue
					}
					summaries = append(summaries, rec.Summary())
				}
			}
			slices.SortFunc(summaries, func(a, b domain.PluginSummary) int {
				return strings.Compare(a.PluginID, b.PluginID)
			})
			return &listPluginsResp{Plugins: summaries}, nil
		},
	); err != nil {
		return err
	}

	return nil
}
