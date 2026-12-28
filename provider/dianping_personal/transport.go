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
	HasSession() bool
	SelfMemberID() string

	GetMember(ctx context.Context, memberID string) (domain.Contact, error)
	SearchMembers(ctx context.Context, query string, pageSize int32) ([]domain.Contact, error)
	GetOwnProfile(ctx context.Context) (domain.OwnProfile, error)

	ListUserFeeds(ctx context.Context, memberID string, feedKind string, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	GetFeedItem(ctx context.Context, itemID string) (domain.Publication, error)
	ListShopReviews(ctx context.Context, shopID string, pageSize int32, pageToken string) ([]domain.Comment, string, error)
	ListCollections(ctx context.Context, pageSize int32, pageToken string) ([]domain.CollectionItem, string, error)
	GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error)

	GetAccountMetrics(ctx context.Context) (domain.MetricSnapshot, error)
	GetShopMetrics(ctx context.Context, shopID string) (domain.MetricSnapshot, error)

	DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error)
	ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error)
}
