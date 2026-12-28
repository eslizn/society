package xpersonal

import (
	"context"
	"io"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// Transport abstracts X Web private GraphQL, REST, DM, upload, and guest operations.
type Transport interface {
	// Session & credential management
	SetCredentials(ctx context.Context, creds Credentials) error
	ClearCredentials(ctx context.Context) error
	HasAuthTicket() bool
	SelfUserID() string

	// Directory & Profile
	GetUserByScreenName(ctx context.Context, handle string) (domain.Contact, error)
	GetUserByRestID(ctx context.Context, restID string) (domain.Contact, error)
	SearchUsers(ctx context.Context, query string, pageSize int32, pageToken string) ([]domain.Contact, string, error)
	ListCachedUsers(ctx context.Context, query string, pageSize int32) ([]domain.Contact, error)
	GetOwnProfile(ctx context.Context) (domain.OwnProfile, error)
	UpdateOwnProfile(ctx context.Context, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error)
	ListDMConversations(ctx context.Context, pageSize int32, pageToken string) ([]domain.Target, string, error)

	// Messaging (Direct Messages)
	SendDM(ctx context.Context, targetID, text, replyToID string, media []domain.MediaRef) (domain.Message, error)
	ListDMMessages(ctx context.Context, targetID string, pageSize int32, pageToken string) ([]domain.Message, string, error)
	MarkDMRead(ctx context.Context, targetID, upToMessageID string) error

	// Feed, Articles & Subscriptions
	ListUserTweets(ctx context.Context, userRef string, feedMode string, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	ListHomeTimeline(ctx context.Context, feedKind string, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	SearchTweets(ctx context.Context, query, product string, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	ListUserLikes(ctx context.Context, userRef string, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	ListListTimeline(ctx context.Context, listID string, pageSize int32, pageToken string) ([]domain.Publication, string, error)
	GetTweetDetail(ctx context.Context, tweetID string) (domain.Publication, error)
	ReadArticle(ctx context.Context, tweetID string) (domain.ArticleContent, error)
	PinTweet(ctx context.Context, tweetID string, pinned bool) (domain.Publication, error)
	ListFollowing(ctx context.Context, userRef string, pageSize int32, pageToken string) ([]domain.Subscription, string, error)
	FollowUser(ctx context.Context, userRef string) (domain.Subscription, error)
	UnfollowUser(ctx context.Context, userRef string) error

	// Publishing
	CreateTweet(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error)
	ScheduleTweet(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error)
	DeleteTweet(ctx context.Context, tweetID string) error

	// Engagement
	ListReplies(ctx context.Context, tweetID string, pageSize int32, pageToken string) ([]domain.Comment, string, error)
	ReplyTweet(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error)
	DeleteReply(ctx context.Context, commentID string) error
	SetReaction(ctx context.Context, subjectID, reaction string, active bool) (bool, error)

	// Media
	UploadMedia(ctx context.Context, filename, mimeType string, data []byte, altText string) (domain.MediaRef, error)
	DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error)
	ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error)

	// Analytics
	GetAccountMetrics(ctx context.Context) (domain.MetricSnapshot, error)
	GetTweetMetrics(ctx context.Context, tweetID string) (domain.MetricSnapshot, error)

	// Collections (Bookmarks)
	ListBookmarks(ctx context.Context, folderID string, pageSize int32, pageToken string) ([]domain.CollectionItem, string, error)
	GetBookmark(ctx context.Context, itemID string) (domain.CollectionItem, error)
	AddBookmark(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error)
	DeleteBookmark(ctx context.Context, itemID string) error
	ListBookmarkFolders(ctx context.Context) ([]domain.CollectionTag, error)
}
