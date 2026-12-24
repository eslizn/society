package connectsdk

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/argos-io/argos/core/client"
	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/pipeline"
	"github.com/argos-io/argos/core/transport"
	connectcodec "github.com/argos-io/argos/plugin/codec/connect"
	protocodec "github.com/argos-io/argos/plugin/codec/proto"
	httptransport "github.com/argos-io/argos/plugin/transport/http"
	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
	"github.com/eslizn/society/sdk"
)

// Dial connects to a remote Society v2 ConnectRPC server using Argos native
// ConnectRPC (protocodec.NewConnectProtocol + httptransport) and returns a
// unified *sdk.Client isomorphic to sdk.NewLocal.
func Dial(ctx context.Context, endpoint string, opts ...Option) (*sdk.Client, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	targetHost, scheme, err := parseEndpoint(endpoint)
	if err != nil {
		return nil, err
	}

	cfg := dialConfig{
		uploadChunkSize: defaultUploadChunkSize,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	var tr transport.ClientTransport
	if cfg.httpClient != nil {
		tr = &customHTTPClientTransport{
			hc:     cfg.httpClient,
			scheme: scheme,
		}
	} else {
		var trOpts []httptransport.ClientOption
		if scheme == "https" {
			tlsCfg := cfg.tlsConfig
			if tlsCfg == nil {
				tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
			}
			trOpts = append(trOpts, httptransport.WithClientTLS(tlsCfg))
		}
		if cfg.forceH2C && scheme == "http" {
			trOpts = append(trOpts, httptransport.WithForceH2C(true))
		}
		tr = httptransport.NewClientTransport(trOpts...)
	}

	var protoOpts []connectcodec.Option
	if cfg.forceH2C && scheme == "http" {
		protoOpts = append(protoOpts, connectcodec.WithForceH2C(true))
	}

	interceptor := buildClientInterceptor(cfg)

	argosCli := client.New(
		client.WithTarget(targetHost),
		client.WithTransport(tr),
		client.WithProtocol(protocodec.NewConnectProtocol(protoOpts...)),
		client.WithLogicalInterceptors(interceptor),
	)

	b := &connectBackend{
		cli:             argosCli,
		uploadChunkSize: cfg.uploadChunkSize,
		providers:       societyv1.NewProviderServiceClient(argosCli),
		accounts:        societyv1.NewAccountServiceClient(argosCli),
		messaging:       societyv1.NewMessagingServiceClient(argosCli),
		publishing:      societyv1.NewPublishingServiceClient(argosCli),
		engagement:      societyv1.NewEngagementServiceClient(argosCli),
		media:           societyv1.NewMediaServiceClient(argosCli),
		events:          societyv1.NewEventServiceClient(argosCli),
		plugins:         societyv1.NewPluginServiceClient(argosCli),
	}
	return sdk.NewFromBackend(b), nil
}

func parseEndpoint(raw string) (host string, scheme string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", domain.WrapError(domain.ErrInvalidArgument, "endpoint must not be empty")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", "", domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid endpoint %q", raw))
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host, strings.ToLower(u.Scheme), nil
	default:
		return "", "", domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported endpoint scheme %q", u.Scheme))
	}
}

func buildClientInterceptor(cfg dialConfig) pipeline.Interceptor {
	applyHeaders := func(meta message.Metadata) message.Metadata {
		meta = message.EnsureMetadata(meta)
		for k, v := range cfg.headers {
			if k != "" {
				meta.Set(strings.ToLower(k), v)
			}
		}
		if cfg.apiKey != "" {
			meta.Set("authorization", "Bearer "+cfg.apiKey)
		}
		return meta
	}

	return pipeline.FuncInterceptor{
		Unary: func(next pipeline.Handler) pipeline.Handler {
			return func(ctx context.Context, req *message.Envelope) (*message.Envelope, error) {
				if cfg.timeout > 0 {
					if _, hasDeadline := ctx.Deadline(); !hasDeadline {
						var cancel context.CancelFunc
						ctx, cancel = context.WithTimeout(ctx, cfg.timeout)
						defer cancel()
					}
				}
				if req != nil {
					req.Meta = applyHeaders(req.Meta)
				}
				return next(ctx, req)
			}
		},
		Stream: func(next pipeline.StreamHandler) pipeline.StreamHandler {
			return func(ctx context.Context, s pipeline.Stream) error {
				if s != nil {
					meta := s.Meta()
					for k, v := range cfg.headers {
						if k != "" {
							meta.Set(strings.ToLower(k), v)
						}
					}
					if cfg.apiKey != "" {
						meta.Set("authorization", "Bearer "+cfg.apiKey)
					}
				}
				return next(ctx, s)
			}
		},
	}
}

type connectBackend struct {
	cli             *client.Client
	uploadChunkSize int

	providers  *societyv1.ProviderServiceClient
	accounts   *societyv1.AccountServiceClient
	messaging  *societyv1.MessagingServiceClient
	publishing *societyv1.PublishingServiceClient
	engagement *societyv1.EngagementServiceClient
	media      *societyv1.MediaServiceClient
	events     *societyv1.EventServiceClient
	plugins    *societyv1.PluginServiceClient
}

var _ sdk.Backend = (*connectBackend)(nil)

func (b *connectBackend) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return b.cli.Close(ctx)
}

// -----------------------------------------------------------------------------
// Providers & Remote Nodes
// -----------------------------------------------------------------------------

func (b *connectBackend) ListProviders(ctx context.Context, filter engine.ProviderFilter) ([]provider.ProviderDescriptor, error) {
	resp, err := b.providers.ListProviders(ctx, &societyv1.ListProvidersRequest{
		Platform:   filter.Platform,
		NodeId:     filter.NodeID,
		RemoteOnly: filter.RemoteOnly,
	})
	if err != nil {
		return nil, fromRPCError(err)
	}
	out := make([]provider.ProviderDescriptor, len(resp.Providers))
	for i, p := range resp.Providers {
		out[i] = protoToProviderDescriptor(p)
	}
	return out, nil
}

func (b *connectBackend) GetProvider(ctx context.Context, providerID string) (provider.ProviderDescriptor, error) {
	resp, err := b.providers.GetProvider(ctx, &societyv1.GetProviderRequest{ProviderId: providerID})
	if err != nil {
		return provider.ProviderDescriptor{}, fromRPCError(err)
	}
	return protoToProviderDescriptor(resp.Provider), nil
}

func (b *connectBackend) ListRemoteNodes(ctx context.Context, filter storage.RemoteNodeFilter) ([]domain.RemoteNodeInfo, error) {
	resp, err := b.providers.ListRemoteNodes(ctx, &societyv1.ListRemoteNodesRequest{
		Status:   bridgeNodeStatusToProto(filter.Status),
		Platform: filter.Platform,
	})
	if err != nil {
		return nil, fromRPCError(err)
	}
	out := make([]domain.RemoteNodeInfo, len(resp.Nodes))
	for i, n := range resp.Nodes {
		out[i] = protoToRemoteNode(n)
	}
	return out, nil
}

func (b *connectBackend) GetRemoteNode(ctx context.Context, nodeID string) (domain.RemoteNodeInfo, error) {
	resp, err := b.providers.GetRemoteNode(ctx, &societyv1.GetRemoteNodeRequest{NodeId: nodeID})
	if err != nil {
		return domain.RemoteNodeInfo{}, fromRPCError(err)
	}
	return protoToRemoteNode(resp.Node), nil
}

// -----------------------------------------------------------------------------
// Accounts & Auth
// -----------------------------------------------------------------------------

func (b *connectBackend) ListAccounts(ctx context.Context, filter storage.AccountFilter) ([]domain.Account, error) {
	resp, err := b.accounts.ListAccounts(ctx, &societyv1.ListAccountsRequest{
		Platform:   filter.Platform,
		ProviderId: filter.ProviderID,
		Status:     accountStatusToProto(filter.Status),
		NodeId:     filter.NodeID,
	})
	if err != nil {
		return nil, fromRPCError(err)
	}
	out := make([]domain.Account, len(resp.Accounts))
	for i, a := range resp.Accounts {
		out[i] = protoToAccount(a)
	}
	return out, nil
}

func (b *connectBackend) GetAccount(ctx context.Context, accountID string) (domain.Account, error) {
	resp, err := b.accounts.GetAccount(ctx, &societyv1.GetAccountRequest{AccountId: accountID})
	if err != nil {
		return domain.Account{}, fromRPCError(err)
	}
	return protoToAccount(resp.Account), nil
}

func (b *connectBackend) CreateAccount(ctx context.Context, req engine.CreateAccountRequest) (domain.Account, error) {
	resp, err := b.accounts.CreateAccount(ctx, &societyv1.CreateAccountRequest{
		IdempotencyKey: req.IdempotencyKey,
		AccountId:      req.AccountID,
		ProviderId:     req.ProviderID,
		DisplayName:    req.DisplayName,
		Handle:         req.Handle,
		WriteEnabled:   req.WriteEnabled,
		CooldownMs:     req.Cooldown.Milliseconds(),
		Labels:         req.Labels,
		Config:         mapToStructPB(req.Config),
		Extras:         extrasToStructPB(req.Extras),
	})
	if err != nil {
		return domain.Account{}, fromRPCError(err)
	}
	return protoToAccount(resp.Account), nil
}

func (b *connectBackend) UpdateAccount(ctx context.Context, req engine.UpdateAccountRequest) (domain.Account, error) {
	resp, err := b.accounts.UpdateAccount(ctx, &societyv1.UpdateAccountRequest{
		AccountId:     req.AccountID,
		DisplayName:   req.DisplayName,
		Handle:        req.Handle,
		Labels:        req.Labels,
		ReplaceLabels: req.ReplaceLabels,
		Config:        mapToStructPB(req.Config),
		Extras:        extrasToStructPB(req.Extras),
	})
	if err != nil {
		return domain.Account{}, fromRPCError(err)
	}
	return protoToAccount(resp.Account), nil
}

func (b *connectBackend) DeleteAccount(ctx context.Context, accountID string, force bool) error {
	_, err := b.accounts.DeleteAccount(ctx, &societyv1.DeleteAccountRequest{
		AccountId: accountID,
		Force:     force,
	})
	return fromRPCError(err)
}

func (b *connectBackend) StartAccount(ctx context.Context, accountID string) (domain.Account, error) {
	resp, err := b.accounts.StartAccount(ctx, &societyv1.StartAccountRequest{AccountId: accountID})
	if err != nil {
		return domain.Account{}, fromRPCError(err)
	}
	return protoToAccount(resp.Account), nil
}

func (b *connectBackend) StopAccount(ctx context.Context, accountID string) (domain.Account, error) {
	resp, err := b.accounts.StopAccount(ctx, &societyv1.StopAccountRequest{AccountId: accountID})
	if err != nil {
		return domain.Account{}, fromRPCError(err)
	}
	return protoToAccount(resp.Account), nil
}

func (b *connectBackend) SetWriteEnabled(ctx context.Context, accountID string, enabled bool, reason string) (domain.Account, error) {
	resp, err := b.accounts.SetWriteEnabled(ctx, &societyv1.SetWriteEnabledRequest{
		AccountId:    accountID,
		WriteEnabled: enabled,
		Reason:       reason,
	})
	if err != nil {
		return domain.Account{}, fromRPCError(err)
	}
	return protoToAccount(resp.Account), nil
}

func (b *connectBackend) SetCooldown(ctx context.Context, accountID string, cooldown time.Duration) (domain.Account, error) {
	resp, err := b.accounts.SetCooldown(ctx, &societyv1.SetCooldownRequest{
		AccountId:  accountID,
		CooldownMs: cooldown.Milliseconds(),
	})
	if err != nil {
		return domain.Account{}, fromRPCError(err)
	}
	return protoToAccount(resp.Account), nil
}

func (b *connectBackend) GetCapabilities(ctx context.Context, accountID string) (capability.Report, error) {
	resp, err := b.accounts.GetCapabilities(ctx, &societyv1.GetCapabilitiesRequest{AccountId: accountID})
	if err != nil {
		return capability.Report{}, fromRPCError(err)
	}
	if rep := protoToCapabilityReport(resp.Capabilities); rep != nil {
		return *rep, nil
	}
	return capability.Report{}, nil
}

func (b *connectBackend) StartAuth(ctx context.Context, accountID string, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	resp, err := b.accounts.StartAuth(ctx, &societyv1.StartAuthRequest{
		AccountId: accountID,
		Method:    req.Method,
		Params:    mapToStructPB(req.Params),
	})
	if err != nil {
		return domain.AuthChallenge{}, fromRPCError(err)
	}
	return protoToAuthChallenge(resp.Step), nil
}

func (b *connectBackend) SubmitAuth(ctx context.Context, accountID string, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	resp, err := b.accounts.SubmitAuth(ctx, &societyv1.SubmitAuthRequest{
		AccountId:   accountID,
		SessionId:   sub.SessionID,
		ChallengeId: sub.ChallengeID,
		Kind:        authStepKindToProto(sub.Kind),
		Code:        sub.Code,
		Secret:      sub.Secret,
		Fields:      sub.Fields,
		Extras:      extrasToStructPB(sub.Extras),
	})
	if err != nil {
		return domain.AuthChallenge{}, fromRPCError(err)
	}
	return protoToAuthChallenge(resp.Step), nil
}

func (b *connectBackend) WatchAuth(ctx context.Context, accountID, sessionID string) (<-chan domain.AuthChallenge, error) {
	st, err := b.accounts.WatchAuth(ctx)
	if err != nil {
		return nil, fromRPCError(err)
	}
	if err := st.Send(&message.Envelope{
		Body: &societyv1.WatchAuthRequest{
			AccountId: accountID,
			SessionId: sessionID,
		},
	}); err != nil {
		_ = client.CloseStream(st)
		return nil, fromRPCError(err)
	}
	if err := st.CloseSend(); err != nil {
		_ = client.CloseStream(st)
		return nil, fromRPCError(err)
	}

	out := make(chan domain.AuthChallenge, 8)
	stopWatch := context.AfterFunc(ctx, func() {
		_ = client.CloseStream(st)
	})
	go func() {
		defer close(out)
		defer stopWatch()
		defer func() { _ = client.CloseStream(st) }()
		for {
			env, rErr := st.Recv()
			if rErr != nil {
				return
			}
			resp, ok := env.Body.(*societyv1.WatchAuthResponse)
			if !ok || resp == nil || resp.Step == nil {
				continue
			}
			select {
			case out <- protoToAuthChallenge(resp.Step):
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

func (b *connectBackend) LogoutAccount(ctx context.Context, accountID string) (domain.Account, error) {
	resp, err := b.accounts.LogoutAccount(ctx, &societyv1.LogoutAccountRequest{AccountId: accountID})
	if err != nil {
		return domain.Account{}, fromRPCError(err)
	}
	return protoToAccount(resp.Account), nil
}

// -----------------------------------------------------------------------------
// Messaging
// -----------------------------------------------------------------------------

func (b *connectBackend) SendMessage(ctx context.Context, accountID string, req provider.SendMessageRequest) (domain.Message, error) {
	resp, err := b.messaging.SendMessage(ctx, &societyv1.SendMessageRequest{
		IdempotencyKey: req.IdempotencyKey,
		AccountId:      accountID,
		TargetId:       req.TargetID,
		TargetKind:     targetKindToProto(req.TargetKind),
		Kind:           messageKindToProto(req.Kind),
		Text:           req.Text,
		Media:          mediaRefsToProto(req.Media),
		MentionIds:     req.MentionIDs,
		Extras:         extrasToStructPB(req.Extras),
	})
	if err != nil {
		return domain.Message{}, fromRPCError(err)
	}
	return protoToMessage(resp.Message), nil
}

func (b *connectBackend) ReplyMessage(ctx context.Context, accountID string, req provider.ReplyMessageRequest) (domain.Message, error) {
	resp, err := b.messaging.ReplyMessage(ctx, &societyv1.ReplyMessageRequest{
		IdempotencyKey:   req.IdempotencyKey,
		AccountId:        accountID,
		TargetId:         req.TargetID,
		TargetKind:       targetKindToProto(req.TargetKind),
		ReplyToMessageId: req.ReplyToMessageID,
		Kind:             messageKindToProto(req.Kind),
		Text:             req.Text,
		Media:            mediaRefsToProto(req.Media),
		MentionIds:       req.MentionIDs,
		Extras:           extrasToStructPB(req.Extras),
	})
	if err != nil {
		return domain.Message{}, fromRPCError(err)
	}
	return protoToMessage(resp.Message), nil
}

func (b *connectBackend) RecallMessage(ctx context.Context, accountID string, req provider.RecallMessageRequest) error {
	_, err := b.messaging.RecallMessage(ctx, &societyv1.RecallMessageRequest{
		AccountId: accountID,
		TargetId:  req.TargetID,
		MessageId: req.MessageID,
	})
	return fromRPCError(err)
}

func (b *connectBackend) EditMessage(ctx context.Context, accountID string, req provider.EditMessageRequest) (domain.Message, error) {
	resp, err := b.messaging.EditMessage(ctx, &societyv1.EditMessageRequest{
		AccountId: accountID,
		TargetId:  req.TargetID,
		MessageId: req.MessageID,
		Text:      req.Text,
		Media:     mediaRefsToProto(req.Media),
		Extras:    extrasToStructPB(req.Extras),
	})
	if err != nil {
		return domain.Message{}, fromRPCError(err)
	}
	return protoToMessage(resp.Message), nil
}

func (b *connectBackend) ForwardMessage(ctx context.Context, accountID string, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	resp, err := b.messaging.ForwardMessage(ctx, &societyv1.ForwardMessageRequest{
		IdempotencyKey:       req.IdempotencyKey,
		AccountId:            accountID,
		SourceTargetId:       req.SourceTargetID,
		MessageId:            req.MessageID,
		DestinationTargetIds: req.DestinationTargetIDs,
		Comment:              req.Comment,
		Extras:               extrasToStructPB(req.Extras),
	})
	if err != nil {
		return nil, fromRPCError(err)
	}
	out := make([]domain.Message, len(resp.Messages))
	for i, m := range resp.Messages {
		out[i] = protoToMessage(m)
	}
	return out, nil
}

func (b *connectBackend) ListMessages(ctx context.Context, accountID string, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	resp, err := b.messaging.ListMessages(ctx, &societyv1.ListMessagesRequest{
		AccountId:       accountID,
		TargetId:        req.TargetID,
		BeforeMessageId: req.BeforeMessageID,
		AfterMessageId:  req.AfterMessageID,
		PageSize:        req.PageSize,
		PageToken:       req.PageToken,
	})
	if err != nil {
		return provider.ListMessagesResult{}, fromRPCError(err)
	}
	out := make([]domain.Message, len(resp.Messages))
	for i, m := range resp.Messages {
		out[i] = protoToMessage(m)
	}
	return provider.ListMessagesResult{Messages: out, NextPageToken: resp.NextPageToken}, nil
}

func (b *connectBackend) MarkRead(ctx context.Context, accountID string, req provider.MarkReadRequest) error {
	_, err := b.messaging.MarkRead(ctx, &societyv1.MarkReadRequest{
		AccountId:     accountID,
		TargetId:      req.TargetID,
		UpToMessageId: req.UpToMessageID,
	})
	return fromRPCError(err)
}

// -----------------------------------------------------------------------------
// Directory & Room Moderation
// -----------------------------------------------------------------------------

func (b *connectBackend) ListTargets(ctx context.Context, accountID string, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	resp, err := b.messaging.ListTargets(ctx, &societyv1.ListTargetsRequest{
		AccountId: accountID,
		Kind:      targetKindToProto(req.Kind),
		Query:     req.Query,
		PageSize:  req.PageSize,
		PageToken: req.PageToken,
	})
	if err != nil {
		return provider.ListTargetsResult{}, fromRPCError(err)
	}
	out := make([]domain.Target, len(resp.Targets))
	for i, t := range resp.Targets {
		out[i] = protoToTarget(t)
	}
	return provider.ListTargetsResult{Targets: out, NextPageToken: resp.NextPageToken}, nil
}

func (b *connectBackend) GetContact(ctx context.Context, accountID, contactID string) (domain.Contact, error) {
	resp, err := b.messaging.GetContact(ctx, &societyv1.GetContactRequest{AccountId: accountID, ContactId: contactID})
	if err != nil {
		return domain.Contact{}, fromRPCError(err)
	}
	return protoToContact(resp.Contact), nil
}

func (b *connectBackend) SearchContacts(ctx context.Context, accountID string, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	resp, err := b.messaging.SearchContacts(ctx, &societyv1.SearchContactsRequest{
		AccountId:     accountID,
		Query:         req.Query,
		IncludeRemote: req.IncludeRemote,
		PageSize:      req.PageSize,
		PageToken:     req.PageToken,
	})
	if err != nil {
		return provider.SearchContactsResult{}, fromRPCError(err)
	}
	out := make([]domain.Contact, len(resp.Contacts))
	for i, c := range resp.Contacts {
		out[i] = protoToContact(c)
	}
	return provider.SearchContactsResult{Contacts: out, NextPageToken: resp.NextPageToken}, nil
}

func (b *connectBackend) SetContactAlias(ctx context.Context, accountID, contactID, alias string) (domain.Contact, error) {
	resp, err := b.messaging.SetContactAlias(ctx, &societyv1.SetContactAliasRequest{
		AccountId: accountID,
		ContactId: contactID,
		Alias:     alias,
	})
	if err != nil {
		return domain.Contact{}, fromRPCError(err)
	}
	return protoToContact(resp.Contact), nil
}

func (b *connectBackend) SyncDirectory(ctx context.Context, accountID string, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	resp, err := b.messaging.SyncDirectory(ctx, &societyv1.SyncDirectoryRequest{
		AccountId:       accountID,
		IncludeContacts: req.IncludeContacts,
		IncludeRooms:    req.IncludeRooms,
	})
	if err != nil {
		return provider.SyncDirectoryResult{}, fromRPCError(err)
	}
	return provider.SyncDirectoryResult{
		ContactsSynced: resp.ContactsSynced,
		TargetsSynced:  resp.TargetsSynced,
		SyncedAt:       protoToTime(resp.SyncedAt),
	}, nil
}

func (b *connectBackend) HandleFriendship(ctx context.Context, accountID string, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	resp, err := b.messaging.HandleFriendship(ctx, &societyv1.HandleFriendshipRequest{
		AccountId: accountID,
		ContactId: req.ContactID,
		RequestId: req.RequestID,
		Action:    friendshipActionToProto(req.Action),
		Greeting:  req.Greeting,
		Extras:    extrasToStructPB(req.Extras),
	})
	if err != nil {
		return provider.HandleFriendshipResult{}, fromRPCError(err)
	}
	out := provider.HandleFriendshipResult{Handled: resp.Handled}
	if resp.Contact != nil {
		c := protoToContact(resp.Contact)
		out.Contact = &c
	}
	return out, nil
}

func (b *connectBackend) GetRoom(ctx context.Context, accountID, roomID string) (domain.Room, error) {
	resp, err := b.messaging.GetRoom(ctx, &societyv1.GetRoomRequest{AccountId: accountID, RoomId: roomID})
	if err != nil {
		return domain.Room{}, fromRPCError(err)
	}
	return protoToRoom(resp.Room), nil
}

func (b *connectBackend) ListRoomMembers(ctx context.Context, accountID string, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	resp, err := b.messaging.ListRoomMembers(ctx, &societyv1.ListRoomMembersRequest{
		AccountId: accountID,
		RoomId:    req.RoomID,
		PageSize:  req.PageSize,
		PageToken: req.PageToken,
	})
	if err != nil {
		return provider.ListRoomMembersResult{}, fromRPCError(err)
	}
	out := make([]domain.RoomMember, len(resp.Members))
	for i, m := range resp.Members {
		out[i] = protoToRoomMember(m)
	}
	return provider.ListRoomMembersResult{Members: out, NextPageToken: resp.NextPageToken}, nil
}

func (b *connectBackend) AddRoomMembers(ctx context.Context, accountID string, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	resp, err := b.messaging.AddRoomMembers(ctx, &societyv1.AddRoomMembersRequest{
		AccountId:     accountID,
		RoomId:        req.RoomID,
		MemberIds:     req.MemberIDs,
		InviteMessage: req.InviteMessage,
	})
	if err != nil {
		return provider.RoomMembersMutationResult{}, fromRPCError(err)
	}
	return provider.RoomMembersMutationResult{
		SucceededIDs: resp.AddedMemberIds,
		FailedIDs:    resp.FailedMemberIds,
	}, nil
}

func (b *connectBackend) RemoveRoomMembers(ctx context.Context, accountID string, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	resp, err := b.messaging.RemoveRoomMembers(ctx, &societyv1.RemoveRoomMembersRequest{
		AccountId: accountID,
		RoomId:    req.RoomID,
		MemberIds: req.MemberIDs,
		Reason:    req.Reason,
	})
	if err != nil {
		return provider.RoomMembersMutationResult{}, fromRPCError(err)
	}
	return provider.RoomMembersMutationResult{
		SucceededIDs: resp.RemovedMemberIds,
		FailedIDs:    resp.FailedMemberIds,
	}, nil
}

func (b *connectBackend) SetRoomTopic(ctx context.Context, accountID, roomID, topic string) (domain.Room, error) {
	resp, err := b.messaging.SetRoomTopic(ctx, &societyv1.SetRoomTopicRequest{
		AccountId: accountID,
		RoomId:    roomID,
		Topic:     topic,
	})
	if err != nil {
		return domain.Room{}, fromRPCError(err)
	}
	return protoToRoom(resp.Room), nil
}

func (b *connectBackend) SetRoomAnnounce(ctx context.Context, accountID, roomID, announcement string) (domain.Room, error) {
	resp, err := b.messaging.SetRoomAnnounce(ctx, &societyv1.SetRoomAnnounceRequest{
		AccountId:    accountID,
		RoomId:       roomID,
		Announcement: announcement,
	})
	if err != nil {
		return domain.Room{}, fromRPCError(err)
	}
	return protoToRoom(resp.Room), nil
}

func (b *connectBackend) RestrictMember(ctx context.Context, accountID string, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	resp, err := b.messaging.RestrictMember(ctx, &societyv1.RestrictMemberRequest{
		AccountId:       accountID,
		RoomId:          req.RoomID,
		MemberId:        req.MemberID,
		Restriction:     memberRestrictionToProto(req.Restriction),
		DurationSeconds: int64(req.Duration / time.Second),
		Reason:          req.Reason,
	})
	if err != nil {
		return provider.RestrictMemberResult{}, fromRPCError(err)
	}
	return provider.RestrictMemberResult{Applied: resp.Applied, ExpiresAt: protoToTime(resp.ExpiresAt)}, nil
}

func (b *connectBackend) PinMessage(ctx context.Context, accountID string, req provider.PinMessageRequest) (bool, error) {
	resp, err := b.messaging.PinMessage(ctx, &societyv1.PinMessageRequest{
		AccountId: accountID,
		TargetId:  req.TargetID,
		MessageId: req.MessageID,
		Pinned:    req.Pinned,
	})
	if err != nil {
		return false, fromRPCError(err)
	}
	return resp.Pinned, nil
}

// -----------------------------------------------------------------------------
// Publishing & Engagement & Analytics
// -----------------------------------------------------------------------------

func (b *connectBackend) PublishContent(ctx context.Context, accountID string, req provider.PublishContentRequest) (domain.Publication, error) {
	var cover *societyv1.MediaRef
	if req.Cover != nil {
		cover = mediaRefToProto(*req.Cover)
	}
	resp, err := b.publishing.PublishContent(ctx, &societyv1.PublishContentRequest{
		IdempotencyKey: req.IdempotencyKey,
		AccountId:      accountID,
		DraftId:        req.DraftID,
		Kind:           contentKindToProto(req.Kind),
		Title:          req.Title,
		Body:           req.Body,
		Media:          mediaRefsToProto(req.Media),
		Cover:          cover,
		Tags:           req.Tags,
		Visibility:     req.Visibility,
		Location:       req.Location,
		Extras:         extrasToStructPB(req.Extras),
	})
	if err != nil {
		return domain.Publication{}, fromRPCError(err)
	}
	return protoToPublication(resp.Publication), nil
}

func (b *connectBackend) SaveDraft(ctx context.Context, accountID string, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	var cover *societyv1.MediaRef
	if req.Cover != nil {
		cover = mediaRefToProto(*req.Cover)
	}
	resp, err := b.publishing.SaveDraft(ctx, &societyv1.SaveDraftRequest{
		AccountId:  accountID,
		DraftId:    req.DraftID,
		Kind:       contentKindToProto(req.Kind),
		Title:      req.Title,
		Body:       req.Body,
		Media:      mediaRefsToProto(req.Media),
		Cover:      cover,
		Tags:       req.Tags,
		Visibility: req.Visibility,
		Location:   req.Location,
		Extras:     extrasToStructPB(req.Extras),
	})
	if err != nil {
		return domain.ContentDraft{}, fromRPCError(err)
	}
	return protoToContentDraft(resp.Draft), nil
}

func (b *connectBackend) SchedulePublish(ctx context.Context, accountID string, req provider.SchedulePublishRequest) (domain.Publication, error) {
	var cover *societyv1.MediaRef
	if req.Cover != nil {
		cover = mediaRefToProto(*req.Cover)
	}
	resp, err := b.publishing.SchedulePublish(ctx, &societyv1.SchedulePublishRequest{
		IdempotencyKey: req.IdempotencyKey,
		AccountId:      accountID,
		DraftId:        req.DraftID,
		Kind:           contentKindToProto(req.Kind),
		Title:          req.Title,
		Body:           req.Body,
		Media:          mediaRefsToProto(req.Media),
		Cover:          cover,
		Tags:           req.Tags,
		Visibility:     req.Visibility,
		Location:       req.Location,
		ScheduledAt:    timeToProto(req.ScheduledAt),
		Extras:         extrasToStructPB(req.Extras),
	})
	if err != nil {
		return domain.Publication{}, fromRPCError(err)
	}
	return protoToPublication(resp.Publication), nil
}

func (b *connectBackend) GetPublishStatus(ctx context.Context, accountID, publicationID string) (domain.Publication, error) {
	resp, err := b.publishing.GetPublishStatus(ctx, &societyv1.GetPublishStatusRequest{
		AccountId:     accountID,
		PublicationId: publicationID,
	})
	if err != nil {
		return domain.Publication{}, fromRPCError(err)
	}
	return protoToPublication(resp.Publication), nil
}

func (b *connectBackend) DeletePublication(ctx context.Context, accountID string, req provider.DeletePublicationRequest) error {
	_, err := b.publishing.DeletePublication(ctx, &societyv1.DeletePublicationRequest{
		AccountId:     accountID,
		PublicationId: req.PublicationID,
		RemoteId:      req.RemoteID,
	})
	return fromRPCError(err)
}

func (b *connectBackend) ListComments(ctx context.Context, accountID string, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	resp, err := b.engagement.ListComments(ctx, &societyv1.ListCommentsRequest{
		AccountId:       accountID,
		ContentId:       req.ContentID,
		ParentCommentId: req.ParentCommentID,
		SortBy:          req.SortBy,
		PageSize:        req.PageSize,
		PageToken:       req.PageToken,
	})
	if err != nil {
		return provider.ListCommentsResult{}, fromRPCError(err)
	}
	out := make([]domain.Comment, len(resp.Comments))
	for i, c := range resp.Comments {
		out[i] = protoToComment(c)
	}
	return provider.ListCommentsResult{Comments: out, NextPageToken: resp.NextPageToken}, nil
}

func (b *connectBackend) ReplyComment(ctx context.Context, accountID string, req provider.ReplyCommentRequest) (domain.Comment, error) {
	resp, err := b.engagement.ReplyComment(ctx, &societyv1.ReplyCommentRequest{
		IdempotencyKey:  req.IdempotencyKey,
		AccountId:       accountID,
		ContentId:       req.ContentID,
		ParentCommentId: req.ParentCommentID,
		Text:            req.Text,
		Media:           mediaRefsToProto(req.Media),
		Extras:          extrasToStructPB(req.Extras),
	})
	if err != nil {
		return domain.Comment{}, fromRPCError(err)
	}
	return protoToComment(resp.Comment), nil
}

func (b *connectBackend) DeleteComment(ctx context.Context, accountID string, req provider.DeleteCommentRequest) error {
	_, err := b.engagement.DeleteComment(ctx, &societyv1.DeleteCommentRequest{
		AccountId: accountID,
		ContentId: req.ContentID,
		CommentId: req.CommentID,
	})
	return fromRPCError(err)
}

func (b *connectBackend) PinComment(ctx context.Context, accountID string, req provider.PinCommentRequest) (domain.Comment, error) {
	resp, err := b.engagement.PinComment(ctx, &societyv1.PinCommentRequest{
		AccountId: accountID,
		ContentId: req.ContentID,
		CommentId: req.CommentID,
		Pinned:    req.Pinned,
	})
	if err != nil {
		return domain.Comment{}, fromRPCError(err)
	}
	return protoToComment(resp.Comment), nil
}

func (b *connectBackend) SetReaction(ctx context.Context, accountID string, req provider.SetReactionRequest) (bool, error) {
	resp, err := b.engagement.SetReaction(ctx, &societyv1.SetReactionRequest{
		AccountId:   accountID,
		TargetId:    req.TargetID,
		SubjectId:   req.SubjectID,
		SubjectKind: req.SubjectKind,
		Reaction:    req.Reaction,
		Active:      req.Active,
		Extras:      extrasToStructPB(req.Extras),
	})
	if err != nil {
		return false, fromRPCError(err)
	}
	return resp.Active, nil
}

func (b *connectBackend) GetAccountMetrics(ctx context.Context, accountID string, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	resp, err := b.engagement.GetAccountMetrics(ctx, &societyv1.GetAccountMetricsRequest{
		AccountId:   accountID,
		StartTime:   timeToProto(req.StartTime),
		EndTime:     timeToProto(req.EndTime),
		MetricNames: req.MetricNames,
	})
	if err != nil {
		return domain.MetricSnapshot{}, fromRPCError(err)
	}
	return protoToMetricSnapshot(resp.Snapshot), nil
}

func (b *connectBackend) GetContentMetrics(ctx context.Context, accountID string, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	resp, err := b.engagement.GetContentMetrics(ctx, &societyv1.GetContentMetricsRequest{
		AccountId:   accountID,
		ContentId:   req.ContentID,
		StartTime:   timeToProto(req.StartTime),
		EndTime:     timeToProto(req.EndTime),
		MetricNames: req.MetricNames,
	})
	if err != nil {
		return domain.MetricSnapshot{}, fromRPCError(err)
	}
	return protoToMetricSnapshot(resp.Snapshot), nil
}

// -----------------------------------------------------------------------------
// Media Blobs (ClientStream UploadBlob & ServerStream DownloadBlob)
// -----------------------------------------------------------------------------

func (b *connectBackend) UploadBlob(ctx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, bool, error) {
	if r == nil {
		return domain.BlobMeta{}, false, domain.WrapError(domain.ErrInvalidArgument, "upload reader must not be nil")
	}
	st, err := b.media.UploadBlob(ctx)
	if err != nil {
		return domain.BlobMeta{}, false, fromRPCError(err)
	}
	defer func() { _ = client.CloseStream(st) }()

	if err := st.Send(&message.Envelope{
		Body: &societyv1.UploadBlobRequest{
			Payload: &societyv1.UploadBlobRequest_Header{
				Header: &societyv1.UploadBlobHeader{
					Filename:          meta.Filename,
					MimeType:          meta.MimeType,
					ExpectedSha256:    meta.BlobSHA256,
					ExpectedSizeBytes: meta.SizeBytes,
					AccountId:         meta.AccountID,
					Extras:            extrasToStructPB(meta.Extras),
				},
			},
		},
	}); err != nil {
		return domain.BlobMeta{}, false, fromRPCError(err)
	}

	chunkSize := b.uploadChunkSize
	if chunkSize <= 0 {
		chunkSize = defaultUploadChunkSize
	}
	buf := make([]byte, chunkSize)
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			if sendErr := st.Send(&message.Envelope{
				Body: &societyv1.UploadBlobRequest{
					Payload: &societyv1.UploadBlobRequest_Chunk{Chunk: chunk},
				},
			}); sendErr != nil {
				// Read server response/error if peer aborted early (e.g. PayloadTooLarge).
				if _, recvErr := st.Recv(); recvErr != nil && recvErr != io.EOF {
					return domain.BlobMeta{}, false, fromRPCError(recvErr)
				}
				return domain.BlobMeta{}, false, fromRPCError(sendErr)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return domain.BlobMeta{}, false, readErr
		}
	}

	if err := st.CloseSend(); err != nil {
		return domain.BlobMeta{}, false, fromRPCError(err)
	}
	respEnv, err := st.Recv()
	if err != nil {
		return domain.BlobMeta{}, false, fromRPCError(err)
	}
	resp, ok := respEnv.Body.(*societyv1.UploadBlobResponse)
	if !ok || resp == nil {
		return domain.BlobMeta{}, false, domain.WrapError(domain.ErrUpstreamTemporary, "invalid UploadBlobResponse")
	}
	return protoToBlobMeta(resp.Meta), resp.Deduplicated, nil
}

func (b *connectBackend) DownloadBlob(ctx context.Context, sha256 string) (io.ReadCloser, domain.BlobMeta, error) {
	st, err := b.media.DownloadBlob(ctx)
	if err != nil {
		return nil, domain.BlobMeta{}, fromRPCError(err)
	}
	if err := st.Send(&message.Envelope{
		Body: &societyv1.DownloadBlobRequest{
			BlobSha256: sha256,
		},
	}); err != nil {
		_ = client.CloseStream(st)
		return nil, domain.BlobMeta{}, fromRPCError(err)
	}
	if err := st.CloseSend(); err != nil {
		_ = client.CloseStream(st)
		return nil, domain.BlobMeta{}, fromRPCError(err)
	}

	// Read initial frame to capture BlobMeta (or surface NotFound immediately).
	firstEnv, err := st.Recv()
	if err != nil {
		_ = client.CloseStream(st)
		if err == io.EOF {
			return io.NopCloser(strings.NewReader("")), domain.BlobMeta{BlobSHA256: sha256}, nil
		}
		return nil, domain.BlobMeta{}, fromRPCError(err)
	}
	var meta domain.BlobMeta
	var pending []byte
	if resp, ok := firstEnv.Body.(*societyv1.DownloadBlobResponse); ok && resp != nil {
		switch p := resp.Payload.(type) {
		case *societyv1.DownloadBlobResponse_Meta:
			meta = protoToBlobMeta(p.Meta)
		case *societyv1.DownloadBlobResponse_Chunk:
			pending = p.Chunk
		}
	}
	return &blobStreamReader{st: st, buf: pending}, meta, nil
}

type blobStreamReader struct {
	st     pipeline.Stream
	buf    []byte
	eof    bool
	mu     sync.Mutex
	closed bool
}

func (r *blobStreamReader) Read(p []byte) (int, error) {
	for len(r.buf) == 0 {
		if r.eof {
			return 0, io.EOF
		}
		env, err := r.st.Recv()
		if err == io.EOF {
			r.eof = true
			return 0, io.EOF
		}
		if err != nil {
			return 0, fromRPCError(err)
		}
		resp, ok := env.Body.(*societyv1.DownloadBlobResponse)
		if !ok || resp == nil {
			continue
		}
		if chunk, ok := resp.Payload.(*societyv1.DownloadBlobResponse_Chunk); ok {
			r.buf = chunk.Chunk
		}
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

func (r *blobStreamReader) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	r.mu.Unlock()
	return client.CloseStream(r.st)
}

func (b *connectBackend) GetBlobMeta(ctx context.Context, sha256 string) (domain.BlobMeta, error) {
	resp, err := b.media.GetBlobMeta(ctx, &societyv1.GetBlobMetaRequest{BlobSha256: sha256})
	if err != nil {
		return domain.BlobMeta{}, fromRPCError(err)
	}
	return protoToBlobMeta(resp.Meta), nil
}

func (b *connectBackend) CreateSignedURL(ctx context.Context, sha256 string, ttl time.Duration) (string, time.Time, error) {
	resp, err := b.media.CreateSignedURL(ctx, &societyv1.CreateSignedURLRequest{
		BlobSha256: sha256,
		TtlSeconds: int64(ttl / time.Second),
	})
	if err != nil {
		return "", time.Time{}, fromRPCError(err)
	}
	return resp.Url, protoToTime(resp.ExpiresAt), nil
}

// -----------------------------------------------------------------------------
// Events (ServerStream SubscribeEvents)
// -----------------------------------------------------------------------------

func (b *connectBackend) SubscribeEvents(ctx context.Context, opts engine.SubscribeOptions) (<-chan engine.EventFrame, error) {
	st, err := b.events.SubscribeEvents(ctx)
	if err != nil {
		return nil, fromRPCError(err)
	}
	if err := st.Send(&message.Envelope{
		Body: &societyv1.SubscribeEventsRequest{
			Cursor:              opts.Cursor,
			AccountIds:          opts.Filter.AccountIDs,
			Platforms:           opts.Filter.Platforms,
			Topics:              opts.Filter.Topics,
			HeartbeatIntervalMs: int32(opts.HeartbeatInterval.Milliseconds()),
			IncludeBackfill:     opts.IncludeBackfill,
		},
	}); err != nil {
		_ = client.CloseStream(st)
		return nil, fromRPCError(err)
	}
	if err := st.CloseSend(); err != nil {
		_ = client.CloseStream(st)
		return nil, fromRPCError(err)
	}

	out := make(chan engine.EventFrame, 64)
	stopWatch := context.AfterFunc(ctx, func() {
		_ = client.CloseStream(st)
	})
	go func() {
		defer close(out)
		defer stopWatch()
		defer func() { _ = client.CloseStream(st) }()
		for {
			env, rErr := st.Recv()
			if rErr != nil {
				return
			}
			resp, ok := env.Body.(*societyv1.SubscribeEventsResponse)
			if !ok || resp == nil {
				continue
			}
			var frame engine.EventFrame
			switch f := resp.Frame.(type) {
			case *societyv1.SubscribeEventsResponse_Event:
				if f.Event != nil {
					ev := protoToEventEnvelope(f.Event)
					frame.Event = &ev
				}
			case *societyv1.SubscribeEventsResponse_Control:
				if f.Control != nil {
					cf := protoToControlFrame(f.Control)
					frame.Control = &cf
				}
			default:
				continue
			}
			select {
			case out <- frame:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// -----------------------------------------------------------------------------
// Plugins
// -----------------------------------------------------------------------------

func (b *connectBackend) ListPlugins(ctx context.Context, filter storage.PluginFilter) ([]domain.PluginRecord, error) {
	resp, err := b.plugins.ListPlugins(ctx, &societyv1.ListPluginsRequest{
		Kind:    pluginKindToProto(filter.Kind),
		Enabled: filter.Enabled,
	})
	if err != nil {
		return nil, fromRPCError(err)
	}
	out := make([]domain.PluginRecord, len(resp.Plugins))
	for i, p := range resp.Plugins {
		out[i] = protoToPluginRecord(p)
	}
	return out, nil
}

func (b *connectBackend) GetPlugin(ctx context.Context, pluginID string) (domain.PluginRecord, error) {
	resp, err := b.plugins.GetPlugin(ctx, &societyv1.GetPluginRequest{PluginId: pluginID})
	if err != nil {
		return domain.PluginRecord{}, fromRPCError(err)
	}
	return protoToPluginRecord(resp.Plugin), nil
}

func (b *connectBackend) ValidatePlugin(ctx context.Context, rec domain.PluginRecord) (script.ValidationResult, error) {
	perms, extras := encodePluginPermissionsAndExtras(rec.Permissions, rec.AllowedHosts, rec.Extras)
	resp, err := b.plugins.ValidatePlugin(ctx, &societyv1.ValidatePluginRequest{
		Name:             rec.Name,
		Kind:             pluginKindToProto(rec.Kind),
		SourceCode:       rec.SourceCode,
		SubscribedTopics: rec.SubscribedTopics,
		Permissions:      perms,
		Extras:           extras,
	})
	if err != nil {
		return script.ValidationResult{}, fromRPCError(err)
	}
	diags := make([]script.Diagnostic, len(resp.Diagnostics))
	for i, d := range resp.Diagnostics {
		if d == nil {
			continue
		}
		diags[i] = script.Diagnostic{
			Severity: d.Severity,
			Code:     d.Code,
			Message:  d.Message,
			Line:     d.Line,
			Column:   d.Column,
		}
	}
	return script.ValidationResult{Valid: resp.Valid, Diagnostics: diags}, nil
}

func (b *connectBackend) SavePlugin(ctx context.Context, rec domain.PluginRecord) (domain.PluginRecord, error) {
	perms, extras := encodePluginPermissionsAndExtras(rec.Permissions, rec.AllowedHosts, rec.Extras)
	resp, err := b.plugins.SavePlugin(ctx, &societyv1.SavePluginRequest{
		PluginId:         rec.PluginID,
		Name:             rec.Name,
		Description:      rec.Description,
		Version:          rec.Version,
		Kind:             pluginKindToProto(rec.Kind),
		Enabled:          rec.Enabled,
		SubscribedTopics: rec.SubscribedTopics,
		Permissions:      perms,
		SourceCode:       rec.SourceCode,
		Extras:           extras,
	})
	if err != nil {
		return domain.PluginRecord{}, fromRPCError(err)
	}
	return protoToPluginRecord(resp.Plugin), nil
}

func (b *connectBackend) SetPluginEnabled(ctx context.Context, pluginID string, enabled bool) (domain.PluginRecord, error) {
	resp, err := b.plugins.SetPluginEnabled(ctx, &societyv1.SetPluginEnabledRequest{
		PluginId: pluginID,
		Enabled:  enabled,
	})
	if err != nil {
		return domain.PluginRecord{}, fromRPCError(err)
	}
	return protoToPluginRecord(resp.Plugin), nil
}

func (b *connectBackend) DeletePlugin(ctx context.Context, pluginID string, purgeKV bool) error {
	_, err := b.plugins.DeletePlugin(ctx, &societyv1.DeletePluginRequest{
		PluginId: pluginID,
		PurgeKv:  purgeKV,
	})
	return fromRPCError(err)
}

func (b *connectBackend) GetPluginLogs(ctx context.Context, pluginID, level string, afterSeq int64, limit int) ([]script.LogEntry, error) {
	resp, err := b.plugins.GetPluginLogs(ctx, &societyv1.GetPluginLogsRequest{
		PluginId: pluginID,
		Level:    level,
		AfterSeq: afterSeq,
		PageSize: int32(limit),
	})
	if err != nil {
		return nil, fromRPCError(err)
	}
	out := make([]script.LogEntry, len(resp.Entries))
	for i, e := range resp.Entries {
		out[i] = protoToLogEntry(e)
	}
	return out, nil
}

func (b *connectBackend) ListPluginKV(ctx context.Context, pluginID, prefix string, limit int) ([]storage.PluginKVEntry, error) {
	resp, err := b.plugins.ListPluginKV(ctx, &societyv1.ListPluginKVRequest{
		PluginId: pluginID,
		Prefix:   prefix,
		PageSize: int32(limit),
	})
	if err != nil {
		return nil, fromRPCError(err)
	}
	out := make([]storage.PluginKVEntry, len(resp.Entries))
	for i, e := range resp.Entries {
		out[i] = protoToPluginKV(pluginID, e)
	}
	return out, nil
}

func (b *connectBackend) SetPluginKV(ctx context.Context, pluginID, key, valueJSON string) (storage.PluginKVEntry, error) {
	resp, err := b.plugins.SetPluginKV(ctx, &societyv1.SetPluginKVRequest{
		PluginId:  pluginID,
		Key:       key,
		ValueJson: valueJSON,
	})
	if err != nil {
		return storage.PluginKVEntry{}, fromRPCError(err)
	}
	return protoToPluginKV(pluginID, resp.Entry), nil
}

func (b *connectBackend) DeletePluginKV(ctx context.Context, pluginID, key string) error {
	_, err := b.plugins.DeletePluginKV(ctx, &societyv1.DeletePluginKVRequest{
		PluginId: pluginID,
		Key:      key,
	})
	return fromRPCError(err)
}
