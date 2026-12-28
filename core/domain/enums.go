package domain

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

// TargetKind classifies a messaging destination.
type TargetKind string

const (
	TargetKindUnspecified TargetKind = ""
	TargetKindUser        TargetKind = "user"
	TargetKindRoom        TargetKind = "room"
	TargetKindChannel     TargetKind = "channel"
	TargetKindThread      TargetKind = "thread"
	TargetKindBroadcast   TargetKind = "broadcast"
)

func (k TargetKind) String() string { return string(k) }

func (k TargetKind) Valid() bool {
	switch k {
	case TargetKindUser, TargetKindRoom, TargetKindChannel, TargetKindThread, TargetKindBroadcast:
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
	MessageKindPayment     MessageKind = "payment"
)

func (k MessageKind) String() string { return string(k) }

func (k MessageKind) Valid() bool {
	switch k {
	case MessageKindText, MessageKindImage, MessageKindVideo, MessageKindAudio,
		MessageKindFile, MessageKindLocation, MessageKindLink, MessageKindSticker,
		MessageKindContact, MessageKindSystem, MessageKindRecalled, MessageKindCustom,
		MessageKindPat, MessageKindGroupNote, MessageKindMiniProgram,
		MessageKindChatHistory, MessageKindPayment:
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
)

func (k ContentKind) String() string { return string(k) }

func (k ContentKind) Valid() bool {
	switch k {
	case ContentKindPost, ContentKindArticle, ContentKindShortVideo, ContentKindVideo,
		ContentKindImageGallery, ContentKindThread, ContentKindStory, ContentKindMoment:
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
	AuthStepKindCookie        AuthStepKind = "cookie"
	AuthStepKindConfirmDevice AuthStepKind = "confirm_device"
	AuthStepKindCompleted     AuthStepKind = "completed"
	AuthStepKindFailed        AuthStepKind = "failed"
)

func (k AuthStepKind) String() string { return string(k) }

func (k AuthStepKind) Valid() bool {
	switch k {
	case AuthStepKindQRCode, AuthStepKindSMSCode, AuthStepKindPassword, AuthStepKindTOTP,
		AuthStepKindCaptcha, AuthStepKindOAuthURL, AuthStepKindCookie,
		AuthStepKindConfirmDevice, AuthStepKindCompleted, AuthStepKindFailed:
		return true
	default:
		return false
	}
}

// EventControlKind identifies non-domain control frames on event and command streams.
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

// FriendshipAction specifies the action to take on a contact friendship request or relationship.
type FriendshipAction string

const (
	FriendshipActionUnspecified FriendshipAction = ""
	FriendshipActionAccept      FriendshipAction = "accept"
	FriendshipActionReject      FriendshipAction = "reject"
	FriendshipActionRequest     FriendshipAction = "request"
	FriendshipActionRemove      FriendshipAction = "remove"
)

func (a FriendshipAction) String() string { return string(a) }

func (a FriendshipAction) Valid() bool {
	switch a {
	case FriendshipActionAccept, FriendshipActionReject, FriendshipActionRequest, FriendshipActionRemove:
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

// SubscriptionAction specifies an operation on a followed or searchable subscription/official account.
type SubscriptionAction string

const (
	SubscriptionActionUnspecified SubscriptionAction = ""
	SubscriptionActionFollow      SubscriptionAction = "follow"
	SubscriptionActionUnfollow    SubscriptionAction = "unfollow"
	SubscriptionActionStar        SubscriptionAction = "star"
	SubscriptionActionUnstar      SubscriptionAction = "unstar"
	SubscriptionActionMenuClick   SubscriptionAction = "menu_click"
)

func (a SubscriptionAction) String() string { return string(a) }

func (a SubscriptionAction) Valid() bool {
	switch a {
	case SubscriptionActionFollow, SubscriptionActionUnfollow,
		SubscriptionActionStar, SubscriptionActionUnstar, SubscriptionActionMenuClick:
		return true
	default:
		return false
	}
}

// PaymentAction specifies a financial action on a transfer or red-packet message.
type PaymentAction string

const (
	PaymentActionUnspecified    PaymentAction = ""
	PaymentActionAcceptTransfer PaymentAction = "accept_transfer"
	PaymentActionRefuseTransfer PaymentAction = "refuse_transfer"
	PaymentActionOpenRedPacket  PaymentAction = "open_red_packet"
)

func (a PaymentAction) String() string { return string(a) }

func (a PaymentAction) Valid() bool {
	switch a {
	case PaymentActionAcceptTransfer, PaymentActionRefuseTransfer, PaymentActionOpenRedPacket:
		return true
	default:
		return false
	}
}
