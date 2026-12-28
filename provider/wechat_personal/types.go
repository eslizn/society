package wechatpersonal

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// FlexibleTags decodes either []string or []{id,name} tag/label references from JSON.
type FlexibleTags []string

func (f *FlexibleTags) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = nil
		return nil
	}
	var strs []string
	if err := json.Unmarshal(trimmed, &strs); err == nil {
		*f = strs
		return nil
	}
	var refs []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(trimmed, &refs); err != nil {
		return err
	}
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		if r.Name != "" {
			out = append(out, r.Name)
		} else if r.ID > 0 {
			out = append(out, strconv.FormatInt(r.ID, 10))
		}
	}
	*f = out
	return nil
}

func (f FlexibleTags) MarshalJSON() ([]byte, error) {
	if f == nil {
		return []byte("null"), nil
	}
	return json.Marshal([]string(f))
}

// FlexibleTimestamp decodes either an RFC3339 string or Unix seconds integer into RFC3339 string.
type FlexibleTimestamp string

func (ft *FlexibleTimestamp) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*ft = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*ft = FlexibleTimestamp(s)
		return nil
	}
	var secs int64
	if err := json.Unmarshal(trimmed, &secs); err == nil {
		if secs > 0 {
			*ft = FlexibleTimestamp(time.Unix(secs, 0).UTC().Format(time.RFC3339))
		} else {
			*ft = ""
		}
		return nil
	}
	var fsecs float64
	if err := json.Unmarshal(trimmed, &fsecs); err == nil && fsecs > 0 {
		*ft = FlexibleTimestamp(time.Unix(int64(fsecs), 0).UTC().Format(time.RFC3339))
		return nil
	}
	return nil
}

// AccountSummary represents daemon account info returned by GET /v1/accounts/{a}.
type AccountSummary struct {
	ID          string `json:"id"`
	Username    string `json:"username,omitempty"`
	Alias       string `json:"alias,omitempty"`
	Nickname    string `json:"nickname,omitempty"`
	Status      string `json:"status,omitempty"`
	LoggedIn    bool   `json:"loggedIn,omitempty"`
	Connected   bool   `json:"connected,omitempty"`
	AvatarURL   string `json:"avatarUrl,omitempty"`
	StatusError string `json:"statusError,omitempty"`
}

// AccountCapabilities represents GET /v1/accounts/{a}/capabilities.
type AccountCapabilities struct {
	AccountID    string            `json:"accountId,omitempty"`
	Capabilities map[string]bool   `json:"capabilities,omitempty"`
	Features     []string          `json:"features,omitempty"`
	Disabled     map[string]string `json:"disabled,omitempty"`
}

// LoginRequest represents POST /v1/accounts/{a}/auth/login.
type LoginRequest struct {
	Strategy string         `json:"strategy,omitempty"`
	Params   map[string]any `json:"params,omitempty"`
}

// NativeOperation represents an async operation returned by 202 endpoints and
// GET /v1/accounts/{a}/account-operations/{id}.
type NativeOperation struct {
	ID        string          `json:"id"`
	AccountID string          `json:"accountId,omitempty"`
	Kind      string          `json:"kind,omitempty"`
	State     string          `json:"state"`
	Code      string          `json:"code,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Message   string          `json:"message,omitempty"`
	QRURL     string          `json:"qrUrl,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	CreatedAt string          `json:"createdAt,omitempty"`
	UpdatedAt string          `json:"updatedAt,omitempty"`
}

// StreamEvent represents one frame delivered by GET /v1/accounts/{a}/events/stream.
type StreamEvent struct {
	ID        string          `json:"id,omitempty"`
	Cursor    string          `json:"cursor,omitempty"`
	Kind      string          `json:"kind"`
	AccountID string          `json:"accountId,omitempty"`
	ThreadID  string          `json:"threadId,omitempty"`
	Timestamp string          `json:"timestamp,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
}

// NativePage is a generic cursor-paginated response from agent-wechat.
type NativePage[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"nextCursor,omitempty"`
	HasMore    bool   `json:"hasMore,omitempty"`
}

// NativeThread represents a conversation thread in GET /v1/accounts/{a}/threads.
type NativeThread struct {
	ID               string `json:"id"`
	PeerID           string `json:"peerId,omitempty"`
	Kind             string `json:"kind,omitempty"`
	DisplayName      string `json:"displayName,omitempty"`
	Remark           string `json:"remark,omitempty"`
	AvatarURL        string `json:"avatarUrl,omitempty"`
	MemberCount      int32  `json:"memberCount,omitempty"`
	Muted            bool   `json:"muted,omitempty"`
	Pinned           bool   `json:"pinned,omitempty"`
	Folded           bool   `json:"folded,omitempty"`
	UnreadCount      int32  `json:"unreadCount,omitempty"`
	MarkedUnread     bool   `json:"markedUnread,omitempty"`
	ReadStateVersion string `json:"readStateVersion,omitempty"`
	LastActivityAt   string `json:"lastActivityAt,omitempty"`
}

// NativeQuoteReference describes a quoted message attached to NativeMessage.
type NativeQuoteReference struct {
	MessageID string `json:"messageId,omitempty"`
	ServerID  string `json:"serverId,omitempty"`
}

// NativeMessage supports both real agent-wechat NativeMessage fields and
// simulator convenience fields.
type NativeMessage struct {
	ID               string                `json:"id"`
	AccountID        string                `json:"accountId,omitempty"`
	ThreadID         string                `json:"threadId"`
	ServerID         *string               `json:"serverId,omitempty"`
	ThreadKind       string                `json:"threadKind,omitempty"`
	SenderID         string                `json:"senderId,omitempty"`
	SenderName       string                `json:"senderName,omitempty"`
	Type             int                   `json:"type,omitempty"`
	AppMessageType   *int                  `json:"appMessageType,omitempty"`
	Kind             string                `json:"kind,omitempty"`
	Body             *string               `json:"body,omitempty"`
	Text             string                `json:"text,omitempty"`
	Direction        *string               `json:"direction,omitempty"`
	Quote            *NativeQuoteReference `json:"quote,omitempty"`
	Recall           any                   `json:"recall,omitempty"`
	MediaID          string                `json:"mediaId,omitempty"`
	MediaURL         string                `json:"mediaUrl,omitempty"`
	MimeType         string                `json:"mimeType,omitempty"`
	Filename         string                `json:"filename,omitempty"`
	SizeBytes        int64                 `json:"sizeBytes,omitempty"`
	ReplyToMessageID string                `json:"replyToMessageId,omitempty"`
	Mentions         json.RawMessage       `json:"mentions,omitempty"`
	IsOutgoing       bool                  `json:"isOutgoing,omitempty"`
	Recalled         bool                  `json:"recalled,omitempty"`
	CreatedAt        *string               `json:"createdAt,omitempty"`
	Timestamp        string                `json:"timestamp,omitempty"`
	Extras           map[string]any        `json:"extras,omitempty"`
}

// QuoteSendReference references a message being replied to on POST /sends.
type QuoteSendReference struct {
	MessageID string `json:"messageId,omitempty"`
	ServerID  string `json:"serverId,omitempty"`
}

// TextMentions specifies group mentions on POST /sends.
type TextMentions struct {
	UserIDs []string `json:"userIds,omitempty"`
	All     bool     `json:"all,omitempty"`
}

// SendIntent aligns with agent-wechat POST /v1/accounts/{a}/sends request variants.
type SendIntent struct {
	ThreadID           string              `json:"threadId"`
	Kind               string              `json:"kind,omitempty"`
	Text               string              `json:"text,omitempty"`
	SourceID           string              `json:"sourceId,omitempty"`
	Quote              *QuoteSendReference `json:"quote,omitempty"`
	Mentions           *TextMentions       `json:"mentions,omitempty"`
	UserID             string              `json:"userId,omitempty"`
	ReferenceMessageID string              `json:"referenceMessageId,omitempty"`
	JoinMessageID      string              `json:"joinMessageId,omitempty"`
	Title              string              `json:"title,omitempty"`
	URL                string              `json:"url,omitempty"`
	Description        string              `json:"description,omitempty"`
	ThumbnailURL       string              `json:"thumbnailUrl,omitempty"`
	ContactID          string              `json:"contactId,omitempty"`
	Latitude           float64             `json:"latitude,omitempty"`
	Longitude          float64             `json:"longitude,omitempty"`
	Name               string              `json:"name,omitempty"`
	Address            string              `json:"address,omitempty"`
	LocationScale      int32               `json:"locationScale,omitempty"`
	PlaySeconds        uint32              `json:"playSeconds,omitempty"`
	DurationMS         uint32              `json:"durationMs,omitempty"`
	Extras             map[string]any      `json:"extras,omitempty"`
}

// SendOperation represents NativeSendIntent returned by POST /sends (202) and GET /sends/{id}.
type SendOperation struct {
	ID             string         `json:"id"`
	AccountID      string         `json:"accountId,omitempty"`
	Destination    string         `json:"destination,omitempty"`
	State          string         `json:"state"`
	ClientID       *string        `json:"clientId,omitempty"`
	ServerID       *string        `json:"serverId,omitempty"`
	ErrorCode      *string        `json:"errorCode,omitempty"`
	ServiceCode    *int           `json:"serviceCode,omitempty"`
	LocalMessageID *string        `json:"localMessageId,omitempty"`
	CreatedAt      string         `json:"createdAt,omitempty"`
	Code           string         `json:"code,omitempty"`
	Reason         string         `json:"reason,omitempty"`
	MessageID      string         `json:"messageId,omitempty"`
	Message        *NativeMessage `json:"message,omitempty"`
}

// ForwardRequest aligns with agent-wechat MessageForwardRequest (POST /forwards).
type ForwardRequest struct {
	Destination    string   `json:"destination"`
	MessageIDs     []string `json:"messageIds"`
	SourceThreadID string   `json:"sourceThreadId,omitempty"`
	Mode           string   `json:"mode"` // "separate"|"combine"
	Title          string   `json:"title,omitempty"`
	Note           string   `json:"note,omitempty"`
}

// ThreadReadStateRequest represents POST /v1/accounts/{a}/threads/{thread}/read-state.
type ThreadReadStateRequest struct {
	ExpectedVersion string `json:"expectedVersion,omitempty"`
	UpToMessageID   string `json:"upToMessageId,omitempty"`
}

// ThreadUnreadMarkRequest represents PUT /v1/accounts/{a}/threads/{thread}/unread-mark.
type ThreadUnreadMarkRequest struct {
	MarkedUnread bool `json:"markedUnread"`
}

// ThreadNotificationsRequest represents PUT /v1/accounts/{a}/threads/{id}/notifications.
type ThreadNotificationsRequest struct {
	Muted bool `json:"muted"`
}

// ThreadPinRequest represents PUT /v1/accounts/{a}/threads/{id}/pin.
type ThreadPinRequest struct {
	Pinned bool `json:"pinned"`
}

// ThreadFoldRequest represents PUT /v1/accounts/{a}/threads/{id}/fold.
type ThreadFoldRequest struct {
	Folded bool `json:"folded"`
}

// MessageTranslationRequest represents POST /v1/accounts/{a}/messages/{id}/translation.
type MessageTranslationRequest struct {
	To string `json:"to"`
}

// MessageTranslation represents the daemon translation result.
type MessageTranslation struct {
	MessageID string `json:"messageId,omitempty"`
	Provider  string `json:"provider,omitempty"`
	To        string `json:"to,omitempty"`
	Text      string `json:"text,omitempty"`
}

// MessageTranscript represents the daemon voice-to-text transcript.
type MessageTranscript struct {
	MessageID string `json:"messageId,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Status    string `json:"status,omitempty"`
	Text      string `json:"text,omitempty"`
}

// NativeContactPrivacySettings aligns with agent-wechat contact privacy flags.
type NativeContactPrivacySettings struct {
	ChatsOnly      bool `json:"chatsOnly"`
	HideMyPosts    bool `json:"hideMyPosts"`
	HideTheirPosts bool `json:"hideTheirPosts"`
}

// NativeContact represents a contact returned by agent-wechat.
type NativeContact struct {
	ID             string                        `json:"id"`
	Username       string                        `json:"username,omitempty"`
	DisplayName    string                        `json:"displayName,omitempty"`
	Nickname       string                        `json:"nickname,omitempty"`
	Remark         string                        `json:"remark,omitempty"`
	Alias          string                        `json:"alias,omitempty"`
	AvatarURL      string                        `json:"avatarUrl,omitempty"`
	Signature      string                        `json:"signature,omitempty"`
	Description    string                        `json:"description,omitempty"`
	Relation       string                        `json:"relation,omitempty"`
	IsFriend       bool                          `json:"isFriend,omitempty"`
	Privacy        *NativeContactPrivacySettings `json:"privacy,omitempty"`
	PrivacyVersion string                        `json:"privacyVersion,omitempty"`
	Blocked        bool                          `json:"blocked,omitempty"`
	Starred        bool                          `json:"starred,omitempty"`
	ChatsOnly      bool                          `json:"chatsOnly,omitempty"`
	HideMyFeed     bool                          `json:"hideMyMoments,omitempty"`
	HideTheirFeed  bool                          `json:"hideTheirMoments,omitempty"`
	Labels         FlexibleTags                  `json:"labels,omitempty"`
	LabelIDs       []int64                       `json:"labelIds,omitempty"`
	UpdatedAt      string                        `json:"updatedAt,omitempty"`
	Version        string                        `json:"version,omitempty"`
}

// ContactPatchRequest aligns with agent-wechat NativeContactUpdate (PATCH /contacts/{id}).
type ContactPatchRequest struct {
	Privacy         *NativeContactPrivacySettings `json:"privacy,omitempty"`
	Remark          *string                       `json:"remark,omitempty"`
	Description     *string                       `json:"description,omitempty"`
	LabelIDs        []int64                       `json:"labelIds,omitempty"`
	Starred         *bool                         `json:"starred,omitempty"`
	Blocked         *bool                         `json:"blocked,omitempty"`
	ExpectedVersion string                        `json:"expectedVersion,omitempty"`
}

// ContactSearchRequest represents POST /v1/accounts/{a}/search/contacts.
type ContactSearchRequest struct {
	Query   string `json:"query"`
	GroupID string `json:"groupId,omitempty"`
	Limit   int32  `json:"limit,omitempty"`
	Cursor  string `json:"cursor,omitempty"`
}

// NativeContactLabel represents an entry in GET /v1/accounts/{a}/contact-labels.
type NativeContactLabel struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	SortOrder int64  `json:"sortOrder,omitempty"`
}

// NativeContactLabelList represents GET /v1/accounts/{a}/contact-labels.
type NativeContactLabelList struct {
	Items          []NativeContactLabel `json:"items"`
	RefreshPending bool                 `json:"refreshPending,omitempty"`
}

// NativeContactRequest represents a friend request row.
type NativeContactRequest struct {
	ID          string `json:"id"`
	PeerID      string `json:"peerId"`
	DisplayName string `json:"displayName,omitempty"`
	Direction   string `json:"direction"`
	Greeting    string `json:"greeting,omitempty"`
	State       string `json:"state,omitempty"`
	Actionable  bool   `json:"actionable,omitempty"`
	Version     string `json:"version,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
}

// CreateContactRequestInput aligns with NativeContactRequestSend (POST /contact-requests).
type CreateContactRequestInput struct {
	RecipientRef string `json:"recipientRef"`
	Message      string `json:"message,omitempty"`
}

// ContactRequestVersionInput aligns with NativeContactRequestAccept / NativeContactRequestVersion.
type ContactRequestVersionInput struct {
	ExpectedVersion string `json:"expectedVersion,omitempty"`
}

// NativeGroup represents a WeChat group room.
type NativeGroup struct {
	ID                      string   `json:"id"`
	RoomID                  string   `json:"roomId,omitempty"`
	DisplayName             string   `json:"displayName,omitempty"`
	Name                    string   `json:"name,omitempty"`
	Topic                   string   `json:"topic,omitempty"`
	Announcement            string   `json:"announcement,omitempty"`
	OwnerID                 string   `json:"ownerId,omitempty"`
	AvatarURL               string   `json:"avatarUrl,omitempty"`
	MemberCount             int32    `json:"memberCount,omitempty"`
	JoinApproval            bool     `json:"joinApproval,omitempty"`
	MyDisplayName           string   `json:"myDisplayName,omitempty"`
	Remark                  string   `json:"remark,omitempty"`
	SavedToContacts         bool     `json:"savedToContacts,omitempty"`
	AdminIDs                []string `json:"adminIds,omitempty"`
	AnnouncementEditor      string   `json:"announcementEditor,omitempty"`
	AnnouncementPublishedAt string   `json:"announcementPublishedAt,omitempty"`
	CreatedAt               string   `json:"createdAt,omitempty"`
}

// GroupQRCodeResult holds raw PNG bytes and/or decoded invite URL for a group QR code.
type GroupQRCodeResult struct {
	Image []byte `json:"image,omitempty"`
	URL   string `json:"url,omitempty"`
}

// NativeGroupMember represents a member inside a WeChat group.
type NativeGroupMember struct {
	ID              string `json:"id"`
	Username        string `json:"username,omitempty"`
	DisplayName     string `json:"displayName,omitempty"`
	Nickname        string `json:"nickname,omitempty"`
	RoomDisplayName string `json:"roomDisplayName,omitempty"`
	GroupAlias      string `json:"groupAlias,omitempty"`
	AvatarURL       string `json:"avatarUrl,omitempty"`
	Role            string `json:"role,omitempty"`
	JoinedAt        string `json:"joinedAt,omitempty"`
}

// CreateGroupRequest aligns with NativeGroupCreateRequest (POST /groups).
type CreateGroupRequest struct {
	Members []string `json:"members"`
	Name    string   `json:"name,omitempty"`
}

// UpdateGroupRequest aligns with NativeGroupUpdate (PATCH /groups/{id}).
type UpdateGroupRequest struct {
	Name            *string `json:"name,omitempty"`
	Remark          *string `json:"remark,omitempty"`
	SavedToContacts *bool   `json:"savedToContacts,omitempty"`
}

// GroupMembersRequest aligns with NativeGroupMembersRequest (POST/DELETE /groups/{room}/members).
type GroupMembersRequest struct {
	Members []string `json:"members"`
}

// GroupAnnouncementRequest aligns with NativeGroupAnnouncementRequest.
type GroupAnnouncementRequest struct {
	Text string `json:"text"`
}

// GroupMyNameRequest aligns with NativeGroupMyNameRequest.
type GroupMyNameRequest struct {
	DisplayName string `json:"displayName"`
}

// GroupJoinApprovalRequest aligns with GroupJoinApproval.
type GroupJoinApprovalRequest struct {
	Required bool `json:"required"`
}

// GroupPinRequest represents POST /v1/accounts/{a}/groups/{id}/pins.
type GroupPinRequest struct {
	MessageID string `json:"messageId"`
}

// OwnProfileRegion represents region fields on OwnProfileView and OwnProfilePatchInput.
type OwnProfileRegion struct {
	Country  string `json:"country"`
	Province string `json:"province"`
	City     string `json:"city"`
}

// OwnProfileCover represents cover metadata on OwnProfileView.
type OwnProfileCover struct {
	Available bool    `json:"available"`
	ObjectID  *string `json:"objectId,omitempty"`
	Offset    int32   `json:"offset,omitempty"`
	Revision  *string `json:"revision,omitempty"`
}

// OwnProfileView represents GET/PATCH /v1/accounts/{a}/profile.
type OwnProfileView struct {
	AccountID        string           `json:"accountId"`
	Username         string           `json:"username"`
	Alias            *string          `json:"alias,omitempty"`
	Nickname         string           `json:"nickname"`
	Gender           string           `json:"gender,omitempty"`
	Region           OwnProfileRegion `json:"region"`
	Signature        string           `json:"signature"`
	PatSuffix        string           `json:"patSuffix"`
	PatSuffixVersion int32            `json:"patSuffixVersion,omitempty"`
	AvatarAvailable  bool             `json:"avatarAvailable,omitempty"`
	AvatarRevision   *string          `json:"avatarRevision,omitempty"`
	Cover            *OwnProfileCover `json:"cover,omitempty"`
	SyncedAt         string           `json:"syncedAt,omitempty"`
}

// OwnProfilePatchInput aligns with PATCH /v1/accounts/{a}/profile.
type OwnProfilePatchInput struct {
	Nickname  *string           `json:"nickname,omitempty"`
	Gender    *string           `json:"gender,omitempty"`
	Region    *OwnProfileRegion `json:"region,omitempty"`
	Signature *string           `json:"signature,omitempty"`
	PatSuffix *string           `json:"patSuffix,omitempty"`
}

// TextStatusVisibility aligns with agent-wechat discriminated TextStatusVisibility.
type TextStatusVisibility struct {
	Kind     string   `json:"kind"` // "everyone"|"only_me"|"visible_to"|"hidden_from"
	Users    []string `json:"users,omitempty"`
	LabelIDs []int64  `json:"labelIds,omitempty"`
}

// OwnTextStatus represents an active personal text status payload.
type OwnTextStatus struct {
	AccountID  string               `json:"accountId,omitempty"`
	StatusID   string               `json:"statusId,omitempty"`
	IconID     string               `json:"iconId,omitempty"`
	IconLabel  string               `json:"iconLabel,omitempty"`
	Text       string               `json:"text,omitempty"`
	Visibility TextStatusVisibility `json:"visibility,omitempty"`
	CreatedAt  string               `json:"createdAt,omitempty"`
	ExpiresAt  string               `json:"expiresAt,omitempty"`
}

// OwnTextStatusView represents GET /v1/accounts/{a}/profile/status.
type OwnTextStatusView struct {
	AccountID string         `json:"accountId"`
	Status    *OwnTextStatus `json:"status"`
}

// SetOwnTextStatusInput aligns with PUT /v1/accounts/{a}/profile/status.
type SetOwnTextStatusInput struct {
	IconID     string               `json:"iconId"`
	IconLabel  string               `json:"iconLabel,omitempty"`
	Text       string               `json:"text,omitempty"`
	Visibility TextStatusVisibility `json:"visibility"`
}

// OwnTextStatusClearResult represents DELETE /v1/accounts/{a}/profile/status.
type OwnTextStatusClearResult struct {
	AccountID       string  `json:"accountId"`
	Cleared         bool    `json:"cleared"`
	ClearedStatusID *string `json:"clearedStatusId,omitempty"`
}

// TypingSendRequest represents PUT /v1/accounts/{a}/threads/{id}/typing.
type TypingSendRequest struct {
	Active bool   `json:"active"`
	Mode   string `json:"mode,omitempty"`
}

// TypingUpdate represents the daemon response from PUT /threads/{id}/typing.
type TypingUpdate struct {
	ThreadID  string `json:"threadId"`
	Active    bool   `json:"active"`
	Mode      string `json:"mode,omitempty"`
	Delivered bool   `json:"delivered"`
	Status    string `json:"status,omitempty"`
}

// MomentMediaItem represents a photo/video item on a Moment.
type MomentMediaItem struct {
	ID       string `json:"id,omitempty"`
	Kind     string `json:"kind,omitempty"`
	URL      string `json:"url,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Poster   string `json:"posterUrl,omitempty"`
}

// MomentComment represents a comment on a Moment.
type MomentComment struct {
	ID              string `json:"id"`
	MomentID        string `json:"momentId,omitempty"`
	ParentCommentID string `json:"replyTo,omitempty"`
	AuthorID        string `json:"authorId,omitempty"`
	AuthorName      string `json:"authorName,omitempty"`
	Text            string `json:"text"`
	CreatedAt       string `json:"createdAt,omitempty"`
}

// Moment represents a WeChat Moments post.
type Moment struct {
	ID         string            `json:"id"`
	AuthorID   string            `json:"authorId,omitempty"`
	AuthorName string            `json:"authorName,omitempty"`
	Kind       string            `json:"kind,omitempty"`
	Title      string            `json:"title,omitempty"`
	Text       string            `json:"text,omitempty"`
	URL        string            `json:"url,omitempty"`
	Pinned     bool              `json:"pinned,omitempty"`
	Media      []MomentMediaItem `json:"media,omitempty"`
	Comments   []MomentComment   `json:"comments,omitempty"`
	CreatedAt  string            `json:"createdAt,omitempty"`
}

// MomentContent represents the discriminated union inside MomentPostRequest.
type MomentContent struct {
	Kind    string   `json:"kind"`
	Text    string   `json:"text,omitempty"`
	Sources []string `json:"sources,omitempty"`
	Source  string   `json:"source,omitempty"`
	Title   string   `json:"title,omitempty"`
	URL     string   `json:"url,omitempty"`
}

// MomentPostRequest represents POST /v1/accounts/{a}/moments.
type MomentPostRequest struct {
	Content    MomentContent `json:"content"`
	Visibility string        `json:"visibility,omitempty"`
	Mentions   []string      `json:"mentions,omitempty"`
}

// MomentPostJob represents the 202 response for POST /v1/accounts/{a}/moments.
type MomentPostJob struct {
	ID        string           `json:"id"`
	AccountID string           `json:"accountId,omitempty"`
	Kind      string           `json:"kind,omitempty"`
	State     string           `json:"state"`
	Result    MomentPostResult `json:"result"`
	CreatedAt string           `json:"createdAt,omitempty"`
	UpdatedAt string           `json:"updatedAt,omitempty"`
}

// MomentPostResult holds detail fields inside MomentPostJob.
type MomentPostResult struct {
	Phase         string `json:"phase,omitempty"`
	MomentID      string `json:"momentId,omitempty"`
	RemoteOutcome string `json:"remoteOutcome,omitempty"`
	Code          string `json:"code,omitempty"`
	ServiceCode   *int   `json:"serviceCode,omitempty"`
}

// MomentUpdate represents PATCH /v1/accounts/{a}/moments/{id}.
type MomentUpdate struct {
	Pinned bool `json:"pinned"`
}

// MomentCommentBody represents POST /v1/accounts/{a}/moments/{id}/comments.
type MomentCommentBody struct {
	Text    string `json:"text"`
	ReplyTo string `json:"replyTo,omitempty"`
}

// ArticleMedia represents media items inside MessageArticle.
type ArticleMedia struct {
	Kind       string `json:"kind"`
	SourceKind string `json:"sourceKind,omitempty"`
	URL        string `json:"url,omitempty"`
	Format     string `json:"format,omitempty"`
	PosterURL  string `json:"posterUrl,omitempty"`
	Title      string `json:"title,omitempty"`
	MediaID    string `json:"mediaId,omitempty"`
}

// MessageArticle represents GET /{messages,moments,favorites}/{id}/article.
type MessageArticle struct {
	URL         string         `json:"url"`
	Title       string         `json:"title"`
	Author      string         `json:"author,omitempty"`
	AccountName string         `json:"accountName,omitempty"`
	PublishedAt string         `json:"publishedAt,omitempty"`
	Markdown    string         `json:"markdown"`
	Media       []ArticleMedia `json:"media,omitempty"`
}

// OfficialAccount represents a WeChat Official Account.
type OfficialAccount struct {
	ID          string          `json:"id"`
	Name        string          `json:"name,omitempty"`
	Alias       string          `json:"alias,omitempty"`
	Description string          `json:"description,omitempty"`
	AvatarURL   string          `json:"avatarUrl,omitempty"`
	Kind        string          `json:"kind,omitempty"`
	Starred     bool            `json:"starred,omitempty"`
	Verified    bool            `json:"verified,omitempty"`
	TargetRef   string          `json:"targetRef,omitempty"`
	Menu        json.RawMessage `json:"menu,omitempty"`
}

// OfficialAccountFeedItem represents an article push in /official-accounts/feed.
type OfficialAccountFeedItem struct {
	ID          string `json:"id"`
	AccountID   string `json:"accountId,omitempty"`
	AccountName string `json:"accountName,omitempty"`
	Title       string `json:"title,omitempty"`
	Digest      string `json:"digest,omitempty"`
	URL         string `json:"url,omitempty"`
	CoverURL    string `json:"coverUrl,omitempty"`
	PublishedAt string `json:"publishedAt,omitempty"`
}

// OfficialAccountSearchRequest represents POST /official-accounts/search.
type OfficialAccountSearchRequest struct {
	Query  string `json:"query"`
	Limit  int32  `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

// FollowOfficialAccountRequest represents POST /official-accounts.
type FollowOfficialAccountRequest struct {
	ID        string `json:"id,omitempty"`
	TargetRef string `json:"targetRef,omitempty"`
}

// OfficialAccountStarRequest represents PUT /official-accounts/{id}/star.
type OfficialAccountStarRequest struct {
	Starred bool `json:"starred"`
}

// OfficialAccountMenuClickRequest aligns with POST /official-accounts/{id}/menu-clicks.
type OfficialAccountMenuClickRequest struct {
	ButtonID int    `json:"buttonId,omitempty"`
	Key      string `json:"key"`
}

// FavoriteSource describes where a saved Favorite originated.
type FavoriteSource struct {
	SourceID   string `json:"sourceId,omitempty"`
	FromUser   string `json:"fromUser,omitempty"`
	SourceName string `json:"sourceName,omitempty"`
	Link       string `json:"link,omitempty"`
}

// Favorite supports both real agent-wechat Favorite fields and simulator convenience fields.
type Favorite struct {
	ID          int64             `json:"id"`
	Type        string            `json:"type,omitempty"`
	Kind        string            `json:"kind,omitempty"`
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	Text        string            `json:"text,omitempty"`
	Source      *FavoriteSource   `json:"source,omitempty"`
	SourceID    string            `json:"sourceId,omitempty"`
	SourceName  string            `json:"sourceName,omitempty"`
	URL         string            `json:"url,omitempty"`
	Tags        FlexibleTags      `json:"tags,omitempty"`
	Starred     *bool             `json:"starred,omitempty"`
	CreatedAt   FlexibleTimestamp `json:"createdAt,omitempty"`
	UpdatedAt   FlexibleTimestamp `json:"updatedAt,omitempty"`
}

// FavoriteAdd aligns with POST /v1/accounts/{a}/favorites response.
type FavoriteAdd struct {
	ID           *int64    `json:"id,omitempty"`
	Outcome      string    `json:"outcome,omitempty"`
	ServiceCode  *int      `json:"serviceCode,omitempty"`
	Favorite     *Favorite `json:"favorite,omitempty"`
	ProfileError *string   `json:"profileError,omitempty"`
}

// FavoriteCreateRequest represents POST /v1/accounts/{a}/favorites.
type FavoriteCreateRequest struct {
	Kind            string   `json:"kind,omitempty"`
	SourceMessageID string   `json:"sourceMessageId,omitempty"`
	Title           string   `json:"title,omitempty"`
	Text            string   `json:"text,omitempty"`
	Tags            []string `json:"tags,omitempty"`
}

// FavoriteTagEdit represents an add/remove tag operation in PATCH /favorites/{id}.
type FavoriteTagEdit struct {
	Name   string `json:"name"`
	Action string `json:"action"` // "add"|"remove"
}

// FavoritePatchRequest represents PATCH /v1/accounts/{a}/favorites/{id}.
type FavoritePatchRequest struct {
	TagEdits []FavoriteTagEdit `json:"tagEdits,omitempty"`
	Starred  *bool             `json:"starred,omitempty"`
}

// FavoriteNoteRequest represents PUT /v1/accounts/{a}/favorites/{id}/note.
type FavoriteNoteRequest struct {
	Text string `json:"text"`
}

// FavoriteNoteChange represents the response of PUT /v1/accounts/{a}/favorites/{id}/note.
type FavoriteNoteChange struct {
	ID             int64   `json:"id"`
	Outcome        string  `json:"outcome"`
	ConflictCopyID *int64  `json:"conflictCopyId,omitempty"`
	ServiceCode    *int    `json:"serviceCode,omitempty"`
	ProfileError   *string `json:"profileError,omitempty"`
}

// FavoriteTag represents a tag in GET /v1/accounts/{a}/favorite-tags.
type FavoriteTag struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	ItemCount int64  `json:"itemCount,omitempty"`
	Count     int64  `json:"count,omitempty"`
}

// OwnedMediaSource represents the 201 response from POST /v1/accounts/{a}/uploads.
type OwnedMediaSource struct {
	ID        string `json:"id"`
	MimeType  string `json:"mimeType,omitempty"`
	Filename  string `json:"filename,omitempty"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
	URL       string `json:"url,omitempty"`
}

// MediaJob represents GET /media-jobs/{id} or /downloads/{id}.
type MediaJob struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	Code      string `json:"code,omitempty"`
	Reason    string `json:"reason,omitempty"`
	MediaID   string `json:"mediaId,omitempty"`
	MimeType  string `json:"mimeType,omitempty"`
	Filename  string `json:"filename,omitempty"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
}

// DownloadRequest represents POST /v1/accounts/{a}/downloads.
type DownloadRequest struct {
	MediaID string `json:"mediaId,omitempty"`
	URL     string `json:"url,omitempty"`
}

// NativeTransfer supports both agent-wechat NativeTransfer ({direction, expiresAt, message})
// and flat simulator fields.
type NativeTransfer struct {
	ID         string         `json:"id,omitempty"`
	MessageID  string         `json:"messageId,omitempty"`
	ThreadID   string         `json:"threadId,omitempty"`
	Direction  string         `json:"direction"`
	Status     string         `json:"status,omitempty"`
	AmountText string         `json:"amountText,omitempty"`
	Currency   string         `json:"currency,omitempty"`
	Memo       string         `json:"memo,omitempty"`
	SenderID   string         `json:"senderId,omitempty"`
	ReceiverID string         `json:"receiverId,omitempty"`
	ExpiresAt  *string        `json:"expiresAt,omitempty"`
	CreatedAt  string         `json:"createdAt,omitempty"`
	Message    *NativeMessage `json:"message,omitempty"`
}

// TransferActionResult aligns with agent-wechat TransferActionResult.
type TransferActionResult struct {
	MessageID      string          `json:"messageId,omitempty"`
	Outcome        string          `json:"outcome,omitempty"`
	Sent           bool            `json:"sent,omitempty"`
	TransferStatus string          `json:"transferStatus,omitempty"`
	Refusal        string          `json:"refusal,omitempty"`
	ServiceCode    *int            `json:"serviceCode,omitempty"`
	Retcode        string          `json:"retcode,omitempty"`
	ErrorMessage   string          `json:"errorMessage,omitempty"`
	Status         string          `json:"status,omitempty"`
	Message        string          `json:"message,omitempty"`
	Transfer       *NativeTransfer `json:"transfer,omitempty"`
}

// RedPacketDetail holds claim totals returned by agent-wechat red-packet endpoints.
type RedPacketDetail struct {
	AmountCents         int64  `json:"amountCents,omitempty"`
	ReceivedCount       int32  `json:"receivedCount,omitempty"`
	ReceivedAmountCents int64  `json:"receivedAmountCents,omitempty"`
	TotalCount          int32  `json:"totalCount,omitempty"`
	TotalAmountCents    int64  `json:"totalAmountCents,omitempty"`
	HeadTitle           string `json:"headTitle,omitempty"`
	ChangeWording       string `json:"changeWording,omitempty"`
}

// RedPacketView aligns with agent-wechat GET /messages/{id}/red-packet.
type RedPacketView struct {
	ID              string           `json:"id,omitempty"`
	MessageID       string           `json:"messageId,omitempty"`
	ThreadID        string           `json:"threadId,omitempty"`
	Kind            string           `json:"kind,omitempty"`
	RedPacketStatus string           `json:"redPacketStatus,omitempty"`
	Status          string           `json:"status,omitempty"`
	CanOpen         bool             `json:"canOpen,omitempty"`
	CanViewDetails  bool             `json:"canViewDetails,omitempty"`
	IsSender        bool             `json:"isSender,omitempty"`
	SenderName      string           `json:"senderName,omitempty"`
	SenderUsername  string           `json:"senderUsername,omitempty"`
	SenderID        string           `json:"senderId,omitempty"`
	Wishing         string           `json:"wishing,omitempty"`
	Greeting        string           `json:"greeting,omitempty"`
	StatusMessage   string           `json:"statusMessage,omitempty"`
	ExtraMessage    string           `json:"extraMessage,omitempty"`
	AmountText      string           `json:"amountText,omitempty"`
	Currency        string           `json:"currency,omitempty"`
	Detail          *RedPacketDetail `json:"detail,omitempty"`
	ExpiresAt       string           `json:"expiresAt,omitempty"`
	CreatedAt       string           `json:"createdAt,omitempty"`
}

// RedPacketOpenResult aligns with agent-wechat POST /messages/{id}/red-packet/open.
type RedPacketOpenResult struct {
	MessageID       string           `json:"messageId,omitempty"`
	Outcome         string           `json:"outcome,omitempty"`
	Sent            bool             `json:"sent,omitempty"`
	Kind            string           `json:"kind,omitempty"`
	RedPacketStatus string           `json:"redPacketStatus,omitempty"`
	SenderName      string           `json:"senderName,omitempty"`
	SenderUsername  string           `json:"senderUsername,omitempty"`
	Wishing         string           `json:"wishing,omitempty"`
	StatusMessage   string           `json:"statusMessage,omitempty"`
	SystemMessage   string           `json:"systemMessage,omitempty"`
	Detail          *RedPacketDetail `json:"detail,omitempty"`
	Refusal         string           `json:"refusal,omitempty"`
	ServiceCode     *int             `json:"serviceCode,omitempty"`
	Retcode         *int             `json:"retcode,omitempty"`
	ErrorMessage    string           `json:"errorMessage,omitempty"`
	Status          string           `json:"status,omitempty"`
	Message         string           `json:"message,omitempty"`
	RedPacket       *RedPacketView   `json:"redPacket,omitempty"`
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func formatCents(cents int64) string {
	if cents == 0 {
		return ""
	}
	neg := cents < 0
	if neg {
		cents = -cents
	}
	whole := cents / 100
	frac := cents % 100
	s := strconv.FormatInt(whole, 10) + "."
	if frac < 10 {
		s += "0"
	}
	s += strconv.FormatInt(frac, 10)
	if neg {
		return "-" + s
	}
	return s
}

func boolPtr(b bool) *bool { return &b }
