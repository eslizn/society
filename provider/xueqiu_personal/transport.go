package xueqiupersonal

import (
	"context"
	"io"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// Transport abstracts Xueqiu Web/App API calls.
type Transport interface {
	// Session & Cookie management
	SetCookie(ctx context.Context, cookie string) error
	ClearCookie(ctx context.Context) error
	HasLoginSession() bool
	SelfUserID() string

	// Entity & Profile
	GetUser(ctx context.Context, userID string) (domain.Entity, error)
	SearchUsers(ctx context.Context, query string, page, size int32) ([]domain.Entity, string, error)
	GetOwnProfile(ctx context.Context) (domain.Entity, error)
	UpdateOwnProfile(ctx context.Context, displayName, bio *string) (domain.Entity, error)
	GetCube(ctx context.Context, symbol string) (domain.Entity, error)
	SearchCubes(ctx context.Context, query string, page, size int32) ([]domain.Entity, string, error)
	GetStock(ctx context.Context, symbol string) (domain.Entity, error)
	SearchStocks(ctx context.Context, query string, page, size int32) ([]domain.Entity, string, error)
	ListFollowedSymbols(ctx context.Context, query string) ([]domain.Entity, error)

	// Feed & Articles
	ListHotFeed(ctx context.Context, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	ListHomeTimeline(ctx context.Context, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	ListUserTimeline(ctx context.Context, userID string, feedKind string, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	ListStockTimeline(ctx context.Context, symbol string, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	ListCubeRebalancings(ctx context.Context, symbol string, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	SearchPosts(ctx context.Context, query string, symbol string, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	GetPost(ctx context.Context, postID string) (domain.Publication, error)
	PinPost(ctx context.Context, postID string, pinned bool) (domain.Publication, error)
	ReadArticle(ctx context.Context, postID string) (domain.ArticleContent, error)

	// Analytics
	GetAccountMetrics(ctx context.Context) (domain.MetricSnapshot, error)
	GetContentMetrics(ctx context.Context, postID string) (domain.MetricSnapshot, error)

	// Relations
	ListSubscriptions(ctx context.Context, query string) ([]domain.RelationEdge, error)
	ListFollowers(ctx context.Context, query string) ([]domain.RelationEdge, error)
	FollowUser(ctx context.Context, userID string) (domain.RelationEdge, error)
	UnfollowUser(ctx context.Context, userID string) error

	// Publishing
	PublishPost(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error)
	GetPostStatus(ctx context.Context, postID string) (domain.Publication, error)
	DeletePost(ctx context.Context, postID string) error

	// Engagement
	ListComments(ctx context.Context, postID string, pageSize int32, pageToken string) ([]domain.Comment, string, error)
	ReplyComment(ctx context.Context, postID, parentCommentID, text string) (domain.Comment, error)
	DeleteComment(ctx context.Context, commentID string) error
	SetLike(ctx context.Context, postID string, active bool) (bool, error)

	// Collections (Favorites)
	ListFavorites(ctx context.Context, pageSize int32, pageToken string) ([]domain.CollectionItem, string, error)
	GetFavorite(ctx context.Context, itemID string) (domain.CollectionItem, error)
	AddFavorite(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error)
	DeleteFavorite(ctx context.Context, itemID string) error

	// Media
	UploadPhoto(ctx context.Context, filename, mimeType string, data []byte) (domain.MediaRef, error)
	DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error)
	ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error)
}
