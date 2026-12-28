package douyinpersonal

import (
	"context"
	"time"
)

// WebTransport abstracts Douyin Web/Creator/Passport/IM HTTP operations so
// drivers can run against either the live HTTP protocol or the deterministic
// in-memory transport used by TCK and unit tests.
type WebTransport interface {
	// Auth & Session
	GetQRCode(ctx context.Context) (WebQRChallenge, error)
	CheckQRCode(ctx context.Context, token string) (WebQRStatus, error)
	SetCredentials(ctx context.Context, creds WebCredentials) error
	CheckSession(ctx context.Context) (bool, error)
	Logout(ctx context.Context) error

	// Profile & Analytics
	GetSelfProfile(ctx context.Context) (WebUserProfile, error)
	UpdateSelfProfile(ctx context.Context, displayName, bio, avatarURL string) (WebUserProfile, error)
	GetUserProfile(ctx context.Context, secUID string) (WebUserProfile, error)

	// Directory
	ListConversations(ctx context.Context, pageSize int32, pageToken string) ([]WebConversation, string, error)
	SearchUsers(ctx context.Context, query string, pageSize int32, pageToken string) ([]WebUserProfile, string, error)
	ListFollowing(ctx context.Context, secUID string, pageSize int32, pageToken string) ([]WebUserProfile, string, error)
	ListFollowers(ctx context.Context, secUID string, pageSize int32, pageToken string) ([]WebUserProfile, string, error)

	// IM Messaging
	ListMessages(ctx context.Context, conversationID string, pageSize int32, pageToken string) ([]WebIMMessage, string, error)
	SendMessage(ctx context.Context, conversationID, text, replyToID, shareAwemeID string) (WebIMMessage, error)
	MarkRead(ctx context.Context, conversationID, upToMessageID string) error

	// Feed & Subscriptions
	ListFeed(ctx context.Context, authorID, query, sortType, publishTime string, pageSize int32, pageToken string) ([]WebAweme, string, error)
	GetAwemeDetail(ctx context.Context, awemeID string) (WebAweme, error)
	PinAweme(ctx context.Context, awemeID string, pinned bool) (WebAweme, error)
	SetFollow(ctx context.Context, targetSecUID string, follow bool) (WebUserProfile, error)

	// Engagement
	ListComments(ctx context.Context, awemeID, parentCommentID string, pageSize int32, pageToken string) ([]WebComment, string, error)
	PublishComment(ctx context.Context, awemeID, parentCommentID, text string) (WebComment, error)
	DeleteComment(ctx context.Context, awemeID, commentID string) error
	PinComment(ctx context.Context, awemeID, commentID string, pinned bool) (WebComment, error)
	SetAwemeDigg(ctx context.Context, awemeID string, like bool) (bool, error)
	SetCommentDigg(ctx context.Context, awemeID, commentID string, like bool) (bool, error)

	// Media & Publishing
	UploadMedia(ctx context.Context, filename, mimeType string, data []byte, purpose string) (WebMediaObject, error)
	DownloadMedia(ctx context.Context, uriOrURL string) (WebMediaObject, error)
	CreateAweme(ctx context.Context, kind, title, desc string, mediaURIs []string, tags []string, visibility int, scheduledAt time.Time) (WebAweme, error)
	SaveDraft(ctx context.Context, kind, title, desc string, mediaURIs []string, tags []string, visibility int) (WebAweme, error)
	DeleteAweme(ctx context.Context, awemeID string) error

	// Collections
	ListCollectionFolders(ctx context.Context) ([]WebCollectionFolder, error)
	ListFavorites(ctx context.Context, folderID string, pageSize int32, pageToken string) ([]WebAweme, string, error)
	SetCollectAweme(ctx context.Context, awemeID string, collect bool) (WebAweme, error)
	MoveCollectAweme(ctx context.Context, awemeID, folderID, folderName string, remove bool) (WebAweme, error)
}
