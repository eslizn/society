package xguest

import (
	"context"
	"io"

	"github.com/eslizn/society/core/domain"
)

// Transport abstracts zero-account X Guest GraphQL operations.
type Transport interface {
	GetUserByScreenName(ctx context.Context, handle string) (domain.Contact, error)
	GetUserByRestID(ctx context.Context, restID string) (domain.Contact, error)
	ListCachedUsers(ctx context.Context, query string, pageSize int32) ([]domain.Contact, error)

	ListUserTweets(ctx context.Context, userRef string, feedMode string, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	GetTweetDetail(ctx context.Context, tweetID string) (domain.Publication, error)
	ListReplies(ctx context.Context, tweetID string, pageSize int32, pageToken string) ([]domain.Comment, string, error)
	ReadArticle(ctx context.Context, tweetID string) (domain.ArticleContent, error)
	GetTweetMetrics(ctx context.Context, tweetID string) (domain.MetricSnapshot, error)

	DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error)
	ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error)
}
