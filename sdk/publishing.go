package sdk

import (
	"context"
	"io"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// PublishingClient exposes content publishing, drafting, scheduling, and deletion.
type PublishingClient struct {
	b         Backend
	accountID string
}

func (p *PublishingClient) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	return p.b.PublishContent(ctx, p.accountID, req)
}

func (p *PublishingClient) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return p.b.SaveDraft(ctx, p.accountID, req)
}

func (p *PublishingClient) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	return p.b.SchedulePublish(ctx, p.accountID, req)
}

func (p *PublishingClient) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	return p.b.GetPublishStatus(ctx, p.accountID, publicationID)
}

func (p *PublishingClient) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	return p.b.DeletePublication(ctx, p.accountID, req)
}

// EngagementClient exposes comment listing/reply/pin/delete and reaction operations.
type EngagementClient struct {
	b         Backend
	accountID string
}

func (e *EngagementClient) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	return e.b.ListComments(ctx, e.accountID, req)
}

func (e *EngagementClient) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	return e.b.ReplyComment(ctx, e.accountID, req)
}

func (e *EngagementClient) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	return e.b.DeleteComment(ctx, e.accountID, req)
}

func (e *EngagementClient) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	return e.b.PinComment(ctx, e.accountID, req)
}

func (e *EngagementClient) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	return e.b.SetReaction(ctx, e.accountID, req)
}

// AccountMediaClient scopes hub media blob operations to an account.
type AccountMediaClient struct {
	b         Backend
	accountID string
}

func (m *AccountMediaClient) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	return m.b.UploadMedia(ctx, m.accountID, req)
}

func (m *AccountMediaClient) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	return m.b.DownloadMedia(ctx, m.accountID, ref)
}

func (m *AccountMediaClient) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	return m.b.ResolveMediaRef(ctx, m.accountID, ref)
}

func (m *AccountMediaClient) UploadBlob(ctx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, bool, error) {
	if meta.AccountID == "" {
		meta.AccountID = m.accountID
	}
	return m.b.UploadBlob(ctx, meta, r)
}

func (m *AccountMediaClient) DownloadBlob(ctx context.Context, sha256 string) (io.ReadCloser, domain.BlobMeta, error) {
	return m.b.DownloadBlob(ctx, sha256)
}

func (m *AccountMediaClient) GetBlobMeta(ctx context.Context, sha256 string) (domain.BlobMeta, error) {
	return m.b.GetBlobMeta(ctx, sha256)
}

func (m *AccountMediaClient) CreateSignedURL(ctx context.Context, sha256 string, ttl time.Duration) (string, time.Time, error) {
	return m.b.CreateSignedURL(ctx, sha256, ttl)
}

// AnalyticsClient fetches account-level and content-level metric snapshots.
type AnalyticsClient struct {
	b         Backend
	accountID string
}

func (a *AnalyticsClient) GetAccountMetrics(ctx context.Context, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	return a.b.GetAccountMetrics(ctx, a.accountID, req)
}

func (a *AnalyticsClient) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	return a.b.GetContentMetrics(ctx, a.accountID, req)
}

// AuthClient manages interactive account authentication flows and logout.
type AuthClient struct {
	b         Backend
	accountID string
	handle    *AccountHandle
}

func (a *AuthClient) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	return a.b.StartAuth(ctx, a.accountID, req)
}

func (a *AuthClient) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	ch, err := a.b.SubmitAuth(ctx, a.accountID, sub)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if a.handle != nil {
		_ = a.handle.Refresh(ctx)
	}
	return ch, nil
}

func (a *AuthClient) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	src, err := a.b.WatchAuth(ctx, a.accountID, sessionID)
	if err != nil || a.handle == nil {
		return src, err
	}
	out := make(chan domain.AuthChallenge, 8)
	go func() {
		defer close(out)
		for ch := range src {
			if ch.Kind == domain.AuthStepKindCompleted || ch.Kind == domain.AuthStepKindFailed {
				_ = a.handle.Refresh(ctx)
			}
			select {
			case out <- ch:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

func (a *AuthClient) Logout(ctx context.Context) (domain.Account, error) {
	acc, err := a.b.LogoutAccount(ctx, a.accountID)
	if err != nil {
		return domain.Account{}, err
	}
	if a.handle != nil {
		a.handle.mu.Lock()
		a.handle.acc = acc.Clone()
		a.handle.mu.Unlock()
	}
	return acc, nil
}
