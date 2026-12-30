package domain

import "github.com/eslizn/society/core/capability"

// AccountStatus represents the lifecycle state of a managed social/messaging account.
type AccountStatus string

const (
	AccountStatusUnspecified  AccountStatus = ""
	AccountStatusStopped      AccountStatus = "stopped"
	AccountStatusStarting     AccountStatus = "starting"
	AccountStatusAuthRequired AccountStatus = "auth_required"
	AccountStatusOnline       AccountStatus = "online"
	AccountStatusDegraded     AccountStatus = "degraded"
	AccountStatusError        AccountStatus = "error"
	AccountStatusLoggedOut    AccountStatus = "logged_out"
)

func (s AccountStatus) String() string { return string(s) }

func (s AccountStatus) Valid() bool {
	switch s {
	case AccountStatusStopped, AccountStatusStarting, AccountStatusAuthRequired,
		AccountStatusOnline, AccountStatusDegraded, AccountStatusError, AccountStatusLoggedOut:
		return true
	default:
		return false
	}
}

// SessionTier captures live authentication depth independent of online reachability.
// Fallback-capable web providers stay AccountStatusOnline in SessionTierGuestReadOnly.
type SessionTier string

const (
	SessionTierUnspecified   SessionTier = ""
	SessionTierAuthenticated SessionTier = "authenticated"
	SessionTierGuestReadOnly SessionTier = "guest_readonly"
	SessionTierAuthRequired  SessionTier = "auth_required"
)

func (t SessionTier) String() string { return string(t) }

func (t SessionTier) Valid() bool {
	switch t {
	case SessionTierAuthenticated, SessionTierGuestReadOnly, SessionTierAuthRequired:
		return true
	default:
		return false
	}
}

// MessageKind classifies the primary payload type of a chat message.
type MessageKind string

const (
	MessageKindUnspecified MessageKind = ""
	MessageKindText        MessageKind = "text"
	MessageKindImage       MessageKind = "image"
	MessageKindVideo       MessageKind = "video"
	MessageKindAudio       MessageKind = "audio"
	MessageKindFile        MessageKind = "file"
	MessageKindLocation    MessageKind = "location"
	MessageKindLink        MessageKind = "link"
	MessageKindSticker     MessageKind = "sticker"
	MessageKindContact     MessageKind = "contact"
	MessageKindSystem      MessageKind = "system"
	MessageKindRecalled    MessageKind = "recalled"
	MessageKindCustom      MessageKind = "custom"
	MessageKindPat         MessageKind = "pat"
	MessageKindGroupNote   MessageKind = "group_note"
	MessageKindMiniProgram MessageKind = "mini_program"
	MessageKindChatHistory MessageKind = "chat_history"
)

func (k MessageKind) String() string { return string(k) }

func (k MessageKind) Valid() bool {
	switch k {
	case MessageKindText, MessageKindImage, MessageKindVideo, MessageKindAudio,
		MessageKindFile, MessageKindLocation, MessageKindLink, MessageKindSticker,
		MessageKindContact, MessageKindSystem, MessageKindRecalled, MessageKindCustom,
		MessageKindPat, MessageKindGroupNote, MessageKindMiniProgram, MessageKindChatHistory:
		return true
	default:
		return false
	}
}

// ContentKind classifies a published or drafted social content item.
type ContentKind string

const (
	ContentKindUnspecified  ContentKind = ""
	ContentKindPost         ContentKind = "post"
	ContentKindArticle      ContentKind = "article"
	ContentKindShortVideo   ContentKind = "short_video"
	ContentKindVideo        ContentKind = "video"
	ContentKindImageGallery ContentKind = "image_gallery"
	ContentKindThread       ContentKind = "thread"
	ContentKindStory        ContentKind = "story"
	ContentKindMoment       ContentKind = "moment"
	ContentKindReview       ContentKind = "review"
)

func (k ContentKind) String() string { return string(k) }

func (k ContentKind) Valid() bool {
	switch k {
	case ContentKindPost, ContentKindArticle, ContentKindShortVideo, ContentKindVideo,
		ContentKindImageGallery, ContentKindThread, ContentKindStory, ContentKindMoment, ContentKindReview:
		return true
	default:
		return false
	}
}

// PublishStatus tracks the publication lifecycle of a content item.
type PublishStatus string

const (
	PublishStatusUnspecified PublishStatus = ""
	PublishStatusDraft       PublishStatus = "draft"
	PublishStatusScheduled   PublishStatus = "scheduled"
	PublishStatusPublishing  PublishStatus = "publishing"
	PublishStatusPublished   PublishStatus = "published"
	PublishStatusFailed      PublishStatus = "failed"
	PublishStatusDeleted     PublishStatus = "deleted"
)

func (s PublishStatus) String() string { return string(s) }

func (s PublishStatus) Valid() bool {
	switch s {
	case PublishStatusDraft, PublishStatusScheduled, PublishStatusPublishing,
		PublishStatusPublished, PublishStatusFailed, PublishStatusDeleted:
		return true
	default:
		return false
	}
}

// DraftMode controls whether a draft stays local in Engine DraftStore or syncs remotely.
type DraftMode string

const (
	DraftModeUnspecified DraftMode = ""
	DraftModeLocal       DraftMode = "local"
	DraftModeRemote      DraftMode = "remote"
)

func (m DraftMode) String() string { return string(m) }

func (m DraftMode) Valid() bool {
	switch m {
	case DraftModeLocal, DraftModeRemote:
		return true
	default:
		return false
	}
}

// DraftState tracks the lifecycle of a ContentDraft including bounded scheduled retries.
type DraftState string

const (
	DraftStateUnspecified DraftState = ""
	DraftStateDraft       DraftState = "draft"
	DraftStateScheduled   DraftState = "scheduled"
	DraftStatePublishing  DraftState = "publishing"
	DraftStatePublished   DraftState = "published"
	DraftStateFailed      DraftState = "failed"
	DraftStateCanceled    DraftState = "canceled"
)

func (s DraftState) String() string { return string(s) }

func (s DraftState) Valid() bool {
	switch s {
	case DraftStateDraft, DraftStateScheduled, DraftStatePublishing,
		DraftStatePublished, DraftStateFailed, DraftStateCanceled:
		return true
	default:
		return false
	}
}

// AuthMethod identifies a high-level authentication pathway supported by an account driver.
type AuthMethod string

const (
	AuthMethodAuto   AuthMethod = ""
	AuthMethodQR     AuthMethod = "qr"
	AuthMethodCode   AuthMethod = "code"
	AuthMethodOAuth  AuthMethod = "oauth"
	AuthMethodTicket AuthMethod = "ticket"
)

func (m AuthMethod) String() string { return string(m) }

func (m AuthMethod) Valid() bool {
	switch m {
	case AuthMethodQR, AuthMethodCode, AuthMethodOAuth, AuthMethodTicket:
		return true
	default:
		return false
	}
}

// Capability maps an explicit AuthMethod to its canonical capability key.
func (m AuthMethod) Capability() capability.Cap {
	switch m {
	case AuthMethodQR:
		return capability.AuthQR
	case AuthMethodCode:
		return capability.AuthCode
	case AuthMethodOAuth:
		return capability.AuthOAuth
	case AuthMethodTicket:
		return capability.AuthTicket
	default:
		return ""
	}
}

// AuthStepKind identifies the interactive step required during account authentication.
type AuthStepKind string

const (
	AuthStepKindUnspecified   AuthStepKind = ""
	AuthStepKindQRCode        AuthStepKind = "qr_code"
	AuthStepKindSMSCode       AuthStepKind = "sms_code"
	AuthStepKindPassword      AuthStepKind = "password"
	AuthStepKindTOTP          AuthStepKind = "totp"
	AuthStepKindCaptcha       AuthStepKind = "captcha"
	AuthStepKindOAuthURL      AuthStepKind = "oauth_url"
	AuthStepKindTicket        AuthStepKind = "ticket"
	AuthStepKindConfirmDevice AuthStepKind = "confirm_device"
	AuthStepKindCompleted     AuthStepKind = "completed"
	AuthStepKindFailed        AuthStepKind = "failed"
	AuthStepKindCanceled      AuthStepKind = "canceled"
)

func (k AuthStepKind) String() string { return string(k) }

func (k AuthStepKind) Valid() bool {
	switch k {
	case AuthStepKindQRCode, AuthStepKindSMSCode, AuthStepKindPassword, AuthStepKindTOTP,
		AuthStepKindCaptcha, AuthStepKindOAuthURL, AuthStepKindTicket,
		AuthStepKindConfirmDevice, AuthStepKindCompleted, AuthStepKindFailed, AuthStepKindCanceled:
		return true
	default:
		return false
	}
}

// IsTerminal reports whether k represents a final authentication session state.
func (k AuthStepKind) IsTerminal() bool {
	return k == AuthStepKindCompleted || k == AuthStepKindFailed || k == AuthStepKindCanceled
}

// EventControlKind identifies non-domain control frames on event streams.
type EventControlKind string

const (
	EventControlKindUnspecified    EventControlKind = ""
	EventControlKindHeartbeat      EventControlKind = "heartbeat"
	EventControlKindCursorExpired  EventControlKind = "cursor_expired"
	EventControlKindBackpressure   EventControlKind = "backpressure"
	EventControlKindReplayComplete EventControlKind = "replay_complete"
)

func (k EventControlKind) String() string { return string(k) }

func (k EventControlKind) Valid() bool {
	switch k {
	case EventControlKindHeartbeat, EventControlKindCursorExpired,
		EventControlKindBackpressure, EventControlKindReplayComplete:
		return true
	default:
		return false
	}
}

// MemberRestrictionKind specifies a moderation action against a room member.
type MemberRestrictionKind string

const (
	MemberRestrictionKindUnspecified MemberRestrictionKind = ""
	MemberRestrictionKindMute        MemberRestrictionKind = "mute"
	MemberRestrictionKindUnmute      MemberRestrictionKind = "unmute"
	MemberRestrictionKindBan         MemberRestrictionKind = "ban"
	MemberRestrictionKindUnban       MemberRestrictionKind = "unban"
	MemberRestrictionKindKick        MemberRestrictionKind = "kick"
)

func (k MemberRestrictionKind) String() string { return string(k) }

func (k MemberRestrictionKind) Valid() bool {
	switch k {
	case MemberRestrictionKindMute, MemberRestrictionKindUnmute,
		MemberRestrictionKindBan, MemberRestrictionKindUnban, MemberRestrictionKindKick:
		return true
	default:
		return false
	}
}

// MemberMutationAction specifies a batch room membership/role mutation.
type MemberMutationAction string

const (
	MemberMutationUnspecified MemberMutationAction = ""
	MemberMutationAdd         MemberMutationAction = "add"
	MemberMutationRemove      MemberMutationAction = "remove"
	MemberMutationSetAdmin    MemberMutationAction = "set_admin"
	MemberMutationUnsetAdmin  MemberMutationAction = "unset_admin"
)

func (a MemberMutationAction) String() string { return string(a) }

func (a MemberMutationAction) Valid() bool {
	switch a {
	case MemberMutationAdd, MemberMutationRemove, MemberMutationSetAdmin, MemberMutationUnsetAdmin:
		return true
	default:
		return false
	}
}

// RelationKind classifies a social graph edge.
type RelationKind string

const (
	RelationKindUnspecified   RelationKind = ""
	RelationKindFollowing     RelationKind = "following"
	RelationKindFollower      RelationKind = "follower"
	RelationKindFriend        RelationKind = "friend"
	RelationKindFriendRequest RelationKind = "friend_request"
	RelationKindSubscription  RelationKind = "subscription"
	RelationKindBlocked       RelationKind = "blocked"
	RelationKindStarred       RelationKind = "starred"
)

func (k RelationKind) String() string { return string(k) }

func (k RelationKind) Valid() bool {
	switch k {
	case RelationKindFollowing, RelationKindFollower, RelationKindFriend,
		RelationKindFriendRequest, RelationKindSubscription, RelationKindBlocked, RelationKindStarred:
		return true
	default:
		return false
	}
}

// RelationAction specifies a mutation on a social graph edge or official account menu.
type RelationAction string

const (
	RelationActionUnspecified RelationAction = ""
	RelationActionFollow      RelationAction = "follow"
	RelationActionUnfollow    RelationAction = "unfollow"
	RelationActionRequest     RelationAction = "request"
	RelationActionAccept      RelationAction = "accept"
	RelationActionReject      RelationAction = "reject"
	RelationActionRemove      RelationAction = "remove"
	RelationActionBlock       RelationAction = "block"
	RelationActionUnblock     RelationAction = "unblock"
	RelationActionStar        RelationAction = "star"
	RelationActionUnstar      RelationAction = "unstar"
	RelationActionMenuClick   RelationAction = "menu_click"
)

func (a RelationAction) String() string { return string(a) }

func (a RelationAction) Valid() bool {
	switch a {
	case RelationActionFollow, RelationActionUnfollow, RelationActionRequest, RelationActionAccept,
		RelationActionReject, RelationActionRemove, RelationActionBlock, RelationActionUnblock,
		RelationActionStar, RelationActionUnstar, RelationActionMenuClick:
		return true
	default:
		return false
	}
}

// TagScope distinguishes taxonomy namespaces across contacts, collections, and subscribers.
type TagScope string

const (
	TagScopeUnspecified TagScope = ""
	TagScopeContact     TagScope = "contact"
	TagScopeCollection  TagScope = "collection"
	TagScopeSubscriber  TagScope = "subscriber"
)

func (s TagScope) String() string { return string(s) }

func (s TagScope) Valid() bool {
	switch s {
	case TagScopeContact, TagScopeCollection, TagScopeSubscriber:
		return true
	default:
		return false
	}
}

// TypingMode identifies the live indicator mode sent to a conversation.
type TypingMode string

const (
	TypingModeUnspecified TypingMode = ""
	TypingModeTyping      TypingMode = "typing"
	TypingModeRecording   TypingMode = "recording"
)

func (m TypingMode) String() string { return string(m) }

func (m TypingMode) Valid() bool {
	switch m {
	case TypingModeTyping, TypingModeRecording:
		return true
	default:
		return false
	}
}
