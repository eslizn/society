package weibopersonal

import (
	"context"
	"io"

	"github.com/eslizn/society/core/domain"
)

// Transport abstracts Sina SSO QR auth, Weibo PC Web AJAX, and WebIM HTTP calls.
type Transport interface {
	HasLoginSession() bool
	SelfUID() string
	SessionSnapshot() SessionSnapshot
	SetSession(cookie, uid, xsrf string)
	ClearSession()

	// Auth & session maintenance
	GetQRCode(ctx context.Context) (QRSession, error)
	CheckQRCode(ctx context.Context, qrid string) (QRCheckResult, error)
	CheckSession(ctx context.Context) (WebUser, bool, error)
	Keepalive(ctx context.Context) (SessionSnapshot, bool, error)

	// Entity & relation
	GetUserProfile(ctx context.Context, uid string) (WebUser, error)
	SearchUsers(ctx context.Context, query string) ([]WebUser, error)
	ListFriends(ctx context.Context, uid, kind string, page int) ([]WebUser, string, error)
	FollowUser(ctx context.Context, uid string, follow bool) error

	// Content & comments
	GetPost(ctx context.Context, id string) (WebPost, error)
	GetLongText(ctx context.Context, mblogID string) (string, error)
	ListUserPosts(ctx context.Context, uid string, page int) ([]WebPost, string, error)
	ListHomeTimeline(ctx context.Context, maxID string) ([]WebPost, string, error)
	ListHotBand(ctx context.Context) ([]WebPost, error)
	SearchPosts(ctx context.Context, query string, page int) ([]WebPost, string, error)
	PublishPost(ctx context.Context, text string, picIDs []string, visible int) (WebPost, error)
	DeletePost(ctx context.Context, id string) error
	ListComments(ctx context.Context, postID, maxID string, count int) ([]WebComment, string, error)
	PostComment(ctx context.Context, postID, parentCID, text string) (WebComment, error)
	DeleteComment(ctx context.Context, cid string) error

	// Interaction & collections
	SetLike(ctx context.Context, postID string, active bool) error
	ListCollections(ctx context.Context, page int) ([]WebCollection, string, error)
	SetFavorite(ctx context.Context, postID string, active bool) error

	// Media
	UploadImage(ctx context.Context, filename, mimeType string, data []byte, purpose string) (UploadedMedia, error)
	DownloadMedia(ctx context.Context, remoteURL string) (io.ReadCloser, domain.BlobMeta, error)

	// WebIM (1-on-1 DMs & group chats)
	ListConversations(ctx context.Context, count int) ([]WebConversation, error)
	ListDirectMessages(ctx context.Context, targetID string, isGroup bool, maxID string, count int) ([]WebDirectMessage, string, error)
	SendDirectMessage(ctx context.Context, targetID string, isGroup bool, text, mediaFID string) (WebDirectMessage, error)
	MarkRead(ctx context.Context, targetID string, isGroup bool) error
}
