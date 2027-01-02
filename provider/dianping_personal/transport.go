package dianpingpersonal

import (
	"context"
	"io"

	"github.com/eslizn/society/core/domain"
)

// Transport abstracts Dianping C-side Web/H5 and optional gateway calls.
type Transport interface {
	SetCookie(ctx context.Context, cookie string) error
	ClearCookie(ctx context.Context) error
	SetSelfMemberID(memberID string)
	HasSession() bool
	SelfMemberID() string

	GetMember(ctx context.Context, memberID string) (domain.Entity, error)
	SearchMembers(ctx context.Context, query string, pageSize int32) ([]domain.Entity, error)
	SearchShops(ctx context.Context, query string, pageSize int32, pageToken string) ([]domain.Entity, string, error)
	GetOwnProfile(ctx context.Context) (domain.Entity, error)
	UpdateOwnProfile(ctx context.Context, displayName, bio, avatarURL string) (domain.Entity, error)

	ListUserFeeds(ctx context.Context, memberID string, feedKind string, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	GetFeedItem(ctx context.Context, itemID string) (domain.Publication, error)
	ReadArticle(ctx context.Context, itemID string) (domain.ArticleContent, error)
	FollowMember(ctx context.Context, targetID, kind string, follow bool) error
	ListShopReviews(ctx context.Context, shopID string, pageSize int32, pageToken string) ([]domain.Comment, string, error)
	ReplyReview(ctx context.Context, contentID, parentCommentID, text string) (domain.Comment, error)
	DeleteReviewComment(ctx context.Context, contentID, commentID string) error
	SetReaction(ctx context.Context, contentID, commentID, reaction string, active bool) (bool, error)

	ListCollections(ctx context.Context, pageSize int32, pageToken string) ([]domain.CollectionItem, string, error)
	GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error)
	SaveCollection(ctx context.Context, item domain.CollectionItem) (domain.CollectionItem, error)
	UpdateCollection(ctx context.Context, itemID string, text *string, addTags, removeTags []string) (domain.CollectionItem, error)
	DeleteCollection(ctx context.Context, itemID string) error
	ListCollectionTags(ctx context.Context) ([]domain.Tag, error)

	GetAccountMetrics(ctx context.Context) (domain.MetricSnapshot, error)
	GetShopMetrics(ctx context.Context, shopID string) (domain.MetricSnapshot, error)

	DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error)
	ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error)
}
