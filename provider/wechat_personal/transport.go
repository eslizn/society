package wechatpersonal

import (
	"context"
	"io"
)

// Transport abstracts the agent-wechat daemon wire protocol so drivers can run
// against either HTTPTransport (real daemon) or InMemoryTransport (simulator).
type Transport interface {
	// Health, account, capabilities, auth, events
	GetAccount(ctx context.Context) (AccountSummary, error)
	GetCapabilities(ctx context.Context) (AccountCapabilities, error)
	StartLogin(ctx context.Context, req LoginRequest) (NativeOperation, error)
	GetOperation(ctx context.Context, operationID string) (NativeOperation, error)
	GetOperationQR(ctx context.Context, operationID string) ([]byte, error)
	Logout(ctx context.Context, idempotencyKey string) error
	Sync(ctx context.Context) (NativeOperation, error)
	OpenEventStream(ctx context.Context, cursor string, newest bool) (<-chan StreamEvent, error)

	// Profile, status, typing
	GetOwnProfile(ctx context.Context, refresh bool) (OwnProfileView, error)
	UpdateOwnProfile(ctx context.Context, patch OwnProfilePatchInput) (OwnProfileView, error)
	UploadProfileAvatar(ctx context.Context, mimeType string, data []byte) error
	UploadProfileCover(ctx context.Context, mimeType string, data []byte) error
	GetProfileQRCode(ctx context.Context) ([]byte, error)
	GetTextStatus(ctx context.Context) (OwnTextStatusView, error)
	SetTextStatus(ctx context.Context, idempotencyKey string, req SetOwnTextStatusInput) (OwnTextStatus, error)
	ClearTextStatus(ctx context.Context) (OwnTextStatusClearResult, error)
	SetTyping(ctx context.Context, threadID string, req TypingSendRequest) (TypingUpdate, error)

	// Threads & messages
	ListThreads(ctx context.Context, query string, limit int32, cursor string) (NativePage[NativeThread], error)
	ListMessages(ctx context.Context, threadID, before, after string, limit int32, cursor string) (NativePage[NativeMessage], error)
	SearchMessages(ctx context.Context, threadID, query string, limit int32, cursor string) (NativePage[NativeMessage], error)
	GetMessage(ctx context.Context, messageID string) (NativeMessage, error)
	SendMessage(ctx context.Context, idempotencyKey string, intent SendIntent) (NativeMessage, error)
	RecallMessage(ctx context.Context, idempotencyKey, messageID string) error
	ForwardMessages(ctx context.Context, idempotencyKey string, req ForwardRequest) ([]NativeMessage, error)
	MarkRead(ctx context.Context, threadID string, req ThreadReadStateRequest) error
	SetThreadUnreadMark(ctx context.Context, threadID string, req ThreadUnreadMarkRequest) (NativeThread, error)
	SetThreadNotifications(ctx context.Context, threadID string, req ThreadNotificationsRequest) (NativeThread, error)
	SetThreadPin(ctx context.Context, threadID string, req ThreadPinRequest) (NativeThread, error)
	SetThreadFold(ctx context.Context, threadID string, req ThreadFoldRequest) (NativeThread, error)
	TranslateMessage(ctx context.Context, messageID string, req MessageTranslationRequest) (MessageTranslation, error)
	ClearMessageTranslation(ctx context.Context, messageID string) error
	TranscribeMessage(ctx context.Context, messageID string) (MessageTranscript, error)
	GetMessageArticle(ctx context.Context, messageID string, itemIndex int32) (MessageArticle, error)

	// Contacts, labels, friend requests
	ListContacts(ctx context.Context, query string, limit int32, cursor string) (NativePage[NativeContact], error)
	SearchContacts(ctx context.Context, req ContactSearchRequest) (NativePage[NativeContact], error)
	GetContact(ctx context.Context, contactID string) (NativeContact, error)
	UpdateContact(ctx context.Context, contactID string, patch ContactPatchRequest) (NativeContact, error)
	DeleteContact(ctx context.Context, contactID string) error
	ListContactLabels(ctx context.Context) (NativeContactLabelList, error)
	CreateContactLabel(ctx context.Context, name string) (NativeContactLabel, error)
	DeleteContactLabel(ctx context.Context, labelID int64) error
	ListContactRequests(ctx context.Context, direction string, actionableOnly bool, query string, limit int32, cursor string) (NativePage[NativeContactRequest], error)
	CreateContactRequest(ctx context.Context, idempotencyKey string, req CreateContactRequestInput) (NativeContactRequest, error)
	AcceptContactRequest(ctx context.Context, idempotencyKey, requestID string, req ContactRequestVersionInput) (NativeContact, error)
	RejectContactRequest(ctx context.Context, requestID string, req ContactRequestVersionInput) error

	// Groups
	GetGroup(ctx context.Context, groupID string) (NativeGroup, error)
	ListGroupMembers(ctx context.Context, groupID string, limit int32, cursor string) (NativePage[NativeGroupMember], error)
	CreateGroup(ctx context.Context, idempotencyKey string, req CreateGroupRequest) (NativeGroup, error)
	UpdateGroup(ctx context.Context, groupID string, req UpdateGroupRequest) (NativeGroup, error)
	AddGroupMembers(ctx context.Context, idempotencyKey, groupID string, req GroupMembersRequest) ([]string, []string, error)
	RemoveGroupMembers(ctx context.Context, idempotencyKey, groupID string, req GroupMembersRequest) ([]string, []string, error)
	SetGroupAnnouncement(ctx context.Context, idempotencyKey, groupID string, req GroupAnnouncementRequest) (NativeGroup, error)
	SetGroupMyName(ctx context.Context, groupID string, req GroupMyNameRequest) (NativeGroup, error)
	SetGroupJoinApproval(ctx context.Context, groupID string, req GroupJoinApprovalRequest) (NativeGroup, error)
	SetGroupAdmin(ctx context.Context, groupID, memberID string, admin bool) error
	LeaveGroup(ctx context.Context, idempotencyKey, groupID string) error
	PinGroupMessage(ctx context.Context, groupID, messageID string, pinned bool) (bool, error)
	GetGroupQRCode(ctx context.Context, groupID string) (GroupQRCodeResult, error)

	// Moments
	ListMoments(ctx context.Context, authorID, query string, pinnedOnly bool, limit int32, cursor string) (NativePage[Moment], error)
	GetMoment(ctx context.Context, momentID string, refresh bool) (Moment, error)
	PostMoment(ctx context.Context, idempotencyKey string, req MomentPostRequest) (Moment, error)
	UpdateMoment(ctx context.Context, momentID string, req MomentUpdate) (Moment, error)
	DeleteMoment(ctx context.Context, momentID string) error
	SetMomentLike(ctx context.Context, momentID string, liked bool) (bool, error)
	AddMomentComment(ctx context.Context, idempotencyKey, momentID string, req MomentCommentBody) (MomentComment, error)
	DeleteMomentComment(ctx context.Context, momentID, commentID string) error
	GetMomentArticle(ctx context.Context, momentID string, itemIndex int32) (MessageArticle, error)

	// Official accounts
	ListOfficialAccounts(ctx context.Context, kind string, starredOnly bool, limit int32, cursor string) (NativePage[OfficialAccount], error)
	ListOfficialAccountFeed(ctx context.Context, query string, limit int32, cursor string) (NativePage[OfficialAccountFeedItem], error)
	SearchOfficialAccounts(ctx context.Context, req OfficialAccountSearchRequest) (NativePage[OfficialAccount], error)
	FollowOfficialAccount(ctx context.Context, idempotencyKey string, req FollowOfficialAccountRequest) (OfficialAccount, error)
	UnfollowOfficialAccount(ctx context.Context, id string) error
	SetOfficialAccountStar(ctx context.Context, id string, req OfficialAccountStarRequest) (OfficialAccount, error)
	ClickOfficialAccountMenu(ctx context.Context, idempotencyKey, id string, req OfficialAccountMenuClickRequest) error

	// Favorites
	ListFavorites(ctx context.Context, kind, tag string, starredOnly bool, query string, limit int32, cursor string) (NativePage[Favorite], error)
	GetFavorite(ctx context.Context, id string) (Favorite, error)
	GetFavoriteArticle(ctx context.Context, id string, itemIndex int32) (MessageArticle, error)
	CreateFavorite(ctx context.Context, idempotencyKey string, req FavoriteCreateRequest) (Favorite, error)
	PatchFavorite(ctx context.Context, id string, req FavoritePatchRequest) (Favorite, error)
	SetFavoriteNote(ctx context.Context, id string, req FavoriteNoteRequest) (FavoriteNoteChange, error)
	DeleteFavorite(ctx context.Context, id string) error
	ListFavoriteTags(ctx context.Context) ([]FavoriteTag, error)

	// Media & uploads
	UploadMedia(ctx context.Context, filename, mimeType string, data []byte) (OwnedMediaSource, error)
	DownloadMedia(ctx context.Context, mediaID string) (io.ReadCloser, string, string, int64, error)
	CreateDownload(ctx context.Context, req DownloadRequest) (MediaJob, error)
	GetDownloadContent(ctx context.Context, jobID string) (io.ReadCloser, string, string, int64, error)

	// Payments
	ListTransfers(ctx context.Context, direction string, limit int32, cursor string) (NativePage[NativeTransfer], error)
	AcceptTransfer(ctx context.Context, idempotencyKey, messageID string) (TransferActionResult, error)
	RefuseTransfer(ctx context.Context, idempotencyKey, messageID string) (TransferActionResult, error)
	GetRedPacket(ctx context.Context, messageID string) (RedPacketView, error)
	OpenRedPacket(ctx context.Context, idempotencyKey, messageID string) (RedPacketOpenResult, error)
}

// lifecycleTransport is optionally implemented by transports (such as NativeTransport)
// that own background connections, sync loops, or encrypted state that must start/close
// with the owning AccountDriver.
type lifecycleTransport interface {
	Start(ctx context.Context) error
	Close() error
}
