package connectrpc

import (
	"context"
	"io"
	"time"

	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/pipeline"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
)

var (
	_ societyv1.ProviderServiceServer = (*handlers)(nil)
	_ societyv1.AccountServiceServer  = (*handlers)(nil)
)

// -----------------------------------------------------------------------------
// ProviderService
// -----------------------------------------------------------------------------

func (h *handlers) ListProviders(_ context.Context, req *societyv1.ListProvidersRequest) (*societyv1.ListProvidersResponse, error) {
	descs := h.eng.ListProviders(engine.ProviderFilter{
		Platform:   req.Platform,
		NodeID:     req.NodeId,
		RemoteOnly: req.RemoteOnly,
	})
	page, nextToken, err := paginateSlice(descs, req.PageSize, req.PageToken)
	if err != nil {
		return nil, err
	}
	out := make([]*societyv1.ProviderInfo, len(page))
	for i, d := range page {
		out[i] = providerDescriptorToProto(d)
	}
	return &societyv1.ListProvidersResponse{
		Providers:     out,
		NextPageToken: nextToken,
	}, nil
}

func (h *handlers) GetProvider(_ context.Context, req *societyv1.GetProviderRequest) (*societyv1.GetProviderResponse, error) {
	desc, err := h.eng.GetProvider(req.ProviderId)
	if err != nil {
		return nil, err
	}
	return &societyv1.GetProviderResponse{
		Provider: providerDescriptorToProto(desc),
	}, nil
}

func (h *handlers) ListRemoteNodes(ctx context.Context, req *societyv1.ListRemoteNodesRequest) (*societyv1.ListRemoteNodesResponse, error) {
	nodes, err := h.eng.Store().ListRemoteNodes(ctx, storage.RemoteNodeFilter{
		Status:   protoToBridgeNodeStatus(req.Status),
		Platform: req.Platform,
	})
	if err != nil {
		return nil, err
	}
	page, nextToken, err := paginateSlice(nodes, req.PageSize, req.PageToken)
	if err != nil {
		return nil, err
	}
	out := make([]*societyv1.RemoteNodeInfo, len(page))
	for i, n := range page {
		out[i] = remoteNodeToProto(n)
	}
	return &societyv1.ListRemoteNodesResponse{
		Nodes:         out,
		NextPageToken: nextToken,
	}, nil
}

func (h *handlers) GetRemoteNode(ctx context.Context, req *societyv1.GetRemoteNodeRequest) (*societyv1.GetRemoteNodeResponse, error) {
	node, err := h.eng.Store().GetRemoteNode(ctx, req.NodeId)
	if err != nil {
		return nil, err
	}
	return &societyv1.GetRemoteNodeResponse{
		Node: remoteNodeToProto(node),
	}, nil
}

// -----------------------------------------------------------------------------
// AccountService
// -----------------------------------------------------------------------------

func (h *handlers) ListAccounts(ctx context.Context, req *societyv1.ListAccountsRequest) (*societyv1.ListAccountsResponse, error) {
	accs, err := h.eng.ListAccounts(ctx, storage.AccountFilter{
		Platform:   req.Platform,
		ProviderID: req.ProviderId,
		Status:     protoToAccountStatus(req.Status),
		NodeID:     req.NodeId,
	})
	if err != nil {
		return nil, err
	}
	page, nextToken, err := paginateSlice(accs, req.PageSize, req.PageToken)
	if err != nil {
		return nil, err
	}
	out := make([]*societyv1.Account, len(page))
	for i, a := range page {
		out[i] = accountToProto(a, h.eng.Catalog(), h.locale)
	}
	return &societyv1.ListAccountsResponse{
		Accounts:      out,
		NextPageToken: nextToken,
	}, nil
}

func (h *handlers) GetAccount(ctx context.Context, req *societyv1.GetAccountRequest) (*societyv1.GetAccountResponse, error) {
	acc, err := h.eng.GetAccount(ctx, req.AccountId)
	if err != nil {
		return nil, err
	}
	return &societyv1.GetAccountResponse{
		Account: accountToProto(acc, h.eng.Catalog(), h.locale),
	}, nil
}

func (h *handlers) CreateAccount(ctx context.Context, req *societyv1.CreateAccountRequest) (*societyv1.CreateAccountResponse, error) {
	acc, err := h.eng.CreateAccount(ctx, engine.CreateAccountRequest{
		IdempotencyKey: req.IdempotencyKey,
		AccountID:      req.AccountId,
		ProviderID:     req.ProviderId,
		DisplayName:    req.DisplayName,
		Handle:         req.Handle,
		WriteEnabled:   req.WriteEnabled,
		Cooldown:       time.Duration(req.CooldownMs) * time.Millisecond,
		Labels:         req.Labels,
		Config:         structPBToMap(req.Config),
		Extras:         structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.CreateAccountResponse{
		Account: accountToProto(acc, h.eng.Catalog(), h.locale),
	}, nil
}

func (h *handlers) UpdateAccount(ctx context.Context, req *societyv1.UpdateAccountRequest) (*societyv1.UpdateAccountResponse, error) {
	acc, err := h.eng.UpdateAccount(ctx, engine.UpdateAccountRequest{
		AccountID:     req.AccountId,
		DisplayName:   req.DisplayName,
		Handle:        req.Handle,
		Labels:        req.Labels,
		ReplaceLabels: req.ReplaceLabels,
		Config:        structPBToMap(req.Config),
		Extras:        structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.UpdateAccountResponse{
		Account: accountToProto(acc, h.eng.Catalog(), h.locale),
	}, nil
}

func (h *handlers) DeleteAccount(ctx context.Context, req *societyv1.DeleteAccountRequest) (*societyv1.DeleteAccountResponse, error) {
	if err := h.eng.DeleteAccount(ctx, req.AccountId, req.Force); err != nil {
		return nil, err
	}
	return &societyv1.DeleteAccountResponse{Deleted: true}, nil
}

func (h *handlers) StartAccount(ctx context.Context, req *societyv1.StartAccountRequest) (*societyv1.StartAccountResponse, error) {
	acc, err := h.eng.StartAccount(ctx, req.AccountId)
	if err != nil {
		return nil, err
	}
	return &societyv1.StartAccountResponse{
		Account: accountToProto(acc, h.eng.Catalog(), h.locale),
	}, nil
}

func (h *handlers) StopAccount(ctx context.Context, req *societyv1.StopAccountRequest) (*societyv1.StopAccountResponse, error) {
	acc, err := h.eng.StopAccount(ctx, req.AccountId)
	if err != nil {
		return nil, err
	}
	return &societyv1.StopAccountResponse{
		Account: accountToProto(acc, h.eng.Catalog(), h.locale),
	}, nil
}

func (h *handlers) SetWriteEnabled(ctx context.Context, req *societyv1.SetWriteEnabledRequest) (*societyv1.SetWriteEnabledResponse, error) {
	acc, err := h.eng.SetWriteEnabled(ctx, req.AccountId, req.WriteEnabled, req.Reason)
	if err != nil {
		return nil, err
	}
	return &societyv1.SetWriteEnabledResponse{
		Account: accountToProto(acc, h.eng.Catalog(), h.locale),
	}, nil
}

func (h *handlers) SetCooldown(ctx context.Context, req *societyv1.SetCooldownRequest) (*societyv1.SetCooldownResponse, error) {
	acc, err := h.eng.SetCooldown(ctx, req.AccountId, time.Duration(req.CooldownMs)*time.Millisecond)
	if err != nil {
		return nil, err
	}
	return &societyv1.SetCooldownResponse{
		Account: accountToProto(acc, h.eng.Catalog(), h.locale),
	}, nil
}

func (h *handlers) GetCapabilities(ctx context.Context, req *societyv1.GetCapabilitiesRequest) (*societyv1.GetCapabilitiesResponse, error) {
	rep, err := h.eng.GetCapabilities(ctx, req.AccountId)
	if err != nil {
		return nil, err
	}
	return &societyv1.GetCapabilitiesResponse{
		Capabilities: capabilityReportToProto(&rep, h.eng.Catalog(), h.locale),
	}, nil
}

func (h *handlers) StartAuth(ctx context.Context, req *societyv1.StartAuthRequest) (*societyv1.StartAuthResponse, error) {
	ch, err := h.eng.StartAuth(ctx, req.AccountId, provider.StartAuthRequest{
		Method: req.Method,
		Params: structPBToMap(req.Params),
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.StartAuthResponse{
		Step: authChallengeToProto(ch, h.eng.Catalog(), h.locale),
	}, nil
}

func (h *handlers) SubmitAuth(ctx context.Context, req *societyv1.SubmitAuthRequest) (*societyv1.SubmitAuthResponse, error) {
	ch, err := h.eng.SubmitAuth(ctx, req.AccountId, domain.AuthSubmission{
		AccountID:   req.AccountId,
		SessionID:   req.SessionId,
		ChallengeID: req.ChallengeId,
		Kind:        protoToAuthStepKind(req.Kind),
		Code:        req.Code,
		Secret:      req.Secret,
		Fields:      req.Fields,
		Extras:      structPBToExtras(req.Extras),
	})
	if err != nil {
		return nil, err
	}
	return &societyv1.SubmitAuthResponse{
		Step: authChallengeToProto(ch, h.eng.Catalog(), h.locale),
	}, nil
}

func (h *handlers) WatchAuth(ctx context.Context, stream pipeline.Stream) error {
	env, err := stream.Recv()
	if err != nil {
		if err == io.EOF {
			return domain.WrapError(domain.ErrInvalidArgument, "missing WatchAuthRequest")
		}
		return err
	}
	req, ok := env.Body.(*societyv1.WatchAuthRequest)
	if !ok || req == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "invalid WatchAuthRequest")
	}

	ch, err := h.eng.WatchAuth(ctx, req.AccountId, req.SessionId)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case step, ok := <-ch:
			if !ok {
				return nil
			}
			if err := stream.Send(&message.Envelope{
				Body: &societyv1.WatchAuthResponse{
					Step: authChallengeToProto(step, h.eng.Catalog(), h.locale),
				},
			}); err != nil {
				return err
			}
		}
	}
}

func (h *handlers) LogoutAccount(ctx context.Context, req *societyv1.LogoutAccountRequest) (*societyv1.LogoutAccountResponse, error) {
	acc, err := h.eng.LogoutAccount(ctx, req.AccountId)
	if err != nil {
		return nil, err
	}
	return &societyv1.LogoutAccountResponse{
		Account: accountToProto(acc, h.eng.Catalog(), h.locale),
	}, nil
}
