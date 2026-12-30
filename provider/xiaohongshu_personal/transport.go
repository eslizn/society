package xiaohongshupersonal

import (
	"context"
	"time"
)

// Transport abstracts Xiaohongshu Web/Creator/Data-Gateway operations so the
// driver can run against either live signed HTTP endpoints or the deterministic
// in-memory transport used by TCK and unit tests.
type Transport interface {
	// Auth
	CreateQRCode(ctx context.Context) (QRChallenge, error)
	CheckQRCode(ctx context.Context, qrID, code string) (QRStatus, error)
	SendSMSCode(ctx context.Context, phone string) error
	LoginSMSCode(ctx context.Context, phone, code string) (UserProfile, error)
	SetCredentials(ctx context.Context, creds Credentials) error
	ExportCredentials() Credentials
	CheckSession(ctx context.Context) (bool, error)
	Logout(ctx context.Context) error

	// Profile & Analytics
	GetSelfInfo(ctx context.Context) (UserProfile, error)
	UpdateSelfProfile(ctx context.Context, displayName, bio, avatarURL string) (UserProfile, error)
	GetAccountStats(ctx context.Context) (AccountStats, error)

	// Directory
	GetUserInfo(ctx context.Context, userID string) (UserProfile, error)
	SearchUsers(ctx context.Context, query string, pageSize int32, pageToken string) ([]UserProfile, string, error)
	ListConnections(ctx context.Context, pageSize int32, pageToken string) ([]UserProfile, string, error)

	// Feed & Subscriptions
	ListHomeFeed(ctx context.Context, category string, pageSize int32, pageToken string) ([]Note, string, error)
	ListUserPosted(ctx context.Context, userID string, pageSize int32, pageToken string) ([]Note, string, error)
	SearchNotes(ctx context.Context, query, sort, noteType string, useGateway bool, pageSize int32, pageToken string) ([]Note, string, error)
	GetNoteDetail(ctx context.Context, noteID, xsecToken, xsecSource string) (Note, error)
	PinNote(ctx context.Context, noteID string, pinned bool) (Note, error)
	SetFollow(ctx context.Context, userID string, follow bool) (UserProfile, error)

	// Publishing & Media
	UploadMedia(ctx context.Context, filename, mimeType string, data []byte, purpose string) (MediaObject, error)
	DownloadMedia(ctx context.Context, fileIDOrURL string) (MediaObject, error)
	CreateNote(ctx context.Context, kind, title, desc string, mediaIDs, tags []string, isPrivate bool, scheduledAt time.Time) (Note, error)
	DeleteNote(ctx context.Context, noteID string) error

	// Engagement
	ListComments(ctx context.Context, noteID, parentCommentID, xsecToken string, pageSize int32, pageToken string) ([]Comment, string, error)
	PostComment(ctx context.Context, noteID, parentCommentID, content string) (Comment, error)
	DeleteComment(ctx context.Context, noteID, commentID string) error
	PinComment(ctx context.Context, noteID, commentID string, pinned bool) (Comment, error)
	SetNoteLike(ctx context.Context, noteID string, like bool) (bool, error)
	SetCommentLike(ctx context.Context, noteID, commentID string, like bool) (bool, error)

	// Collections
	ListCollectedNotes(ctx context.Context, userID string, pageSize int32, pageToken string) ([]Note, string, error)
	SetCollectNote(ctx context.Context, noteID string, collect bool) (Note, error)
	ListBoards(ctx context.Context) ([]string, error)
}
