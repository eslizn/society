package connectrpc

import (
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// -----------------------------------------------------------------------------
// Timestamps & Structs / Extras
// -----------------------------------------------------------------------------

func timeToProto(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func protoToTime(ts *timestamppb.Timestamp) time.Time {
	if ts == nil || !ts.IsValid() {
		return time.Time{}
	}
	return ts.AsTime()
}

func mapToStructPB(m map[string]any) *structpb.Struct {
	if len(m) == 0 {
		return nil
	}
	norm := normalizeMapForStructPB(m)
	st, err := structpb.NewStruct(norm)
	if err != nil {
		return nil
	}
	return st
}

func structPBToMap(st *structpb.Struct) map[string]any {
	if st == nil || len(st.Fields) == 0 {
		return nil
	}
	return st.AsMap()
}

func extrasToStructPB(e domain.Extras) *structpb.Struct {
	if len(e) == 0 {
		return nil
	}
	return mapToStructPB(map[string]any(e))
}

func structPBToExtras(st *structpb.Struct) domain.Extras {
	m := structPBToMap(st)
	if len(m) == 0 {
		return nil
	}
	return domain.Extras(m)
}

func rawJSONToStructPB(raw json.RawMessage) *structpb.Struct {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return mapToStructPB(m)
}

func normalizeMapForStructPB(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = normalizeValueForStructPB(v)
	}
	return out
}

func normalizeValueForStructPB(v any) any {
	switch x := v.(type) {
	case nil, bool, string, float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int8:
		return float64(x)
	case int16:
		return float64(x)
	case int32:
		return float64(x)
	case int64:
		return float64(x)
	case uint:
		return float64(x)
	case uint8:
		return float64(x)
	case uint16:
		return float64(x)
	case uint32:
		return float64(x)
	case uint64:
		return float64(x)
	case []string:
		arr := make([]any, len(x))
		for i, s := range x {
			arr[i] = s
		}
		return arr
	case []any:
		arr := make([]any, len(x))
		for i, item := range x {
			arr[i] = normalizeValueForStructPB(item)
		}
		return arr
	case map[string]string:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = val
		}
		return out
	case map[string]any:
		return normalizeMapForStructPB(x)
	case domain.Extras:
		return normalizeMapForStructPB(map[string]any(x))
	default:
		raw, err := json.Marshal(x)
		if err != nil {
			return nil
		}
		var generic any
		if err := json.Unmarshal(raw, &generic); err != nil {
			return nil
		}
		return generic
	}
}

// -----------------------------------------------------------------------------
// Enums
// -----------------------------------------------------------------------------

func accountStatusToProto(s domain.AccountStatus) societyv1.AccountStatus {
	switch s {
	case domain.AccountStatusStopped:
		return societyv1.AccountStatus_ACCOUNT_STATUS_STOPPED
	case domain.AccountStatusStarting:
		return societyv1.AccountStatus_ACCOUNT_STATUS_STARTING
	case domain.AccountStatusAuthRequired:
		return societyv1.AccountStatus_ACCOUNT_STATUS_AUTH_REQUIRED
	case domain.AccountStatusOnline:
		return societyv1.AccountStatus_ACCOUNT_STATUS_ONLINE
	case domain.AccountStatusDegraded:
		return societyv1.AccountStatus_ACCOUNT_STATUS_DEGRADED
	case domain.AccountStatusError:
		return societyv1.AccountStatus_ACCOUNT_STATUS_ERROR
	case domain.AccountStatusLoggedOut:
		return societyv1.AccountStatus_ACCOUNT_STATUS_LOGGED_OUT
	default:
		return societyv1.AccountStatus_ACCOUNT_STATUS_UNSPECIFIED
	}
}

func protoToAccountStatus(s societyv1.AccountStatus) domain.AccountStatus {
	switch s {
	case societyv1.AccountStatus_ACCOUNT_STATUS_STOPPED:
		return domain.AccountStatusStopped
	case societyv1.AccountStatus_ACCOUNT_STATUS_STARTING:
		return domain.AccountStatusStarting
	case societyv1.AccountStatus_ACCOUNT_STATUS_AUTH_REQUIRED:
		return domain.AccountStatusAuthRequired
	case societyv1.AccountStatus_ACCOUNT_STATUS_ONLINE:
		return domain.AccountStatusOnline
	case societyv1.AccountStatus_ACCOUNT_STATUS_DEGRADED:
		return domain.AccountStatusDegraded
	case societyv1.AccountStatus_ACCOUNT_STATUS_ERROR:
		return domain.AccountStatusError
	case societyv1.AccountStatus_ACCOUNT_STATUS_LOGGED_OUT:
		return domain.AccountStatusLoggedOut
	default:
		return domain.AccountStatusUnspecified
	}
}

func targetKindToProto(k domain.TargetKind) societyv1.TargetKind {
	switch k {
	case domain.TargetKindUser:
		return societyv1.TargetKind_TARGET_KIND_USER
	case domain.TargetKindRoom:
		return societyv1.TargetKind_TARGET_KIND_ROOM
	case domain.TargetKindChannel:
		return societyv1.TargetKind_TARGET_KIND_CHANNEL
	case domain.TargetKindThread:
		return societyv1.TargetKind_TARGET_KIND_THREAD
	case domain.TargetKindBroadcast:
		return societyv1.TargetKind_TARGET_KIND_BROADCAST
	default:
		return societyv1.TargetKind_TARGET_KIND_UNSPECIFIED
	}
}

func protoToTargetKind(k societyv1.TargetKind) domain.TargetKind {
	switch k {
	case societyv1.TargetKind_TARGET_KIND_USER:
		return domain.TargetKindUser
	case societyv1.TargetKind_TARGET_KIND_ROOM:
		return domain.TargetKindRoom
	case societyv1.TargetKind_TARGET_KIND_CHANNEL:
		return domain.TargetKindChannel
	case societyv1.TargetKind_TARGET_KIND_THREAD:
		return domain.TargetKindThread
	case societyv1.TargetKind_TARGET_KIND_BROADCAST:
		return domain.TargetKindBroadcast
	default:
		return domain.TargetKindUnspecified
	}
}

func messageKindToProto(k domain.MessageKind) societyv1.MessageKind {
	switch k {
	case domain.MessageKindText:
		return societyv1.MessageKind_MESSAGE_KIND_TEXT
	case domain.MessageKindImage:
		return societyv1.MessageKind_MESSAGE_KIND_IMAGE
	case domain.MessageKindVideo:
		return societyv1.MessageKind_MESSAGE_KIND_VIDEO
	case domain.MessageKindAudio:
		return societyv1.MessageKind_MESSAGE_KIND_AUDIO
	case domain.MessageKindFile:
		return societyv1.MessageKind_MESSAGE_KIND_FILE
	case domain.MessageKindLocation:
		return societyv1.MessageKind_MESSAGE_KIND_LOCATION
	case domain.MessageKindLink:
		return societyv1.MessageKind_MESSAGE_KIND_LINK
	case domain.MessageKindSticker:
		return societyv1.MessageKind_MESSAGE_KIND_STICKER
	case domain.MessageKindContact:
		return societyv1.MessageKind_MESSAGE_KIND_CONTACT
	case domain.MessageKindSystem:
		return societyv1.MessageKind_MESSAGE_KIND_SYSTEM
	case domain.MessageKindRecalled:
		return societyv1.MessageKind_MESSAGE_KIND_RECALLED
	case domain.MessageKindCustom:
		return societyv1.MessageKind_MESSAGE_KIND_CUSTOM
	default:
		return societyv1.MessageKind_MESSAGE_KIND_UNSPECIFIED
	}
}

func protoToMessageKind(k societyv1.MessageKind) domain.MessageKind {
	switch k {
	case societyv1.MessageKind_MESSAGE_KIND_TEXT:
		return domain.MessageKindText
	case societyv1.MessageKind_MESSAGE_KIND_IMAGE:
		return domain.MessageKindImage
	case societyv1.MessageKind_MESSAGE_KIND_VIDEO:
		return domain.MessageKindVideo
	case societyv1.MessageKind_MESSAGE_KIND_AUDIO:
		return domain.MessageKindAudio
	case societyv1.MessageKind_MESSAGE_KIND_FILE:
		return domain.MessageKindFile
	case societyv1.MessageKind_MESSAGE_KIND_LOCATION:
		return domain.MessageKindLocation
	case societyv1.MessageKind_MESSAGE_KIND_LINK:
		return domain.MessageKindLink
	case societyv1.MessageKind_MESSAGE_KIND_STICKER:
		return domain.MessageKindSticker
	case societyv1.MessageKind_MESSAGE_KIND_CONTACT:
		return domain.MessageKindContact
	case societyv1.MessageKind_MESSAGE_KIND_SYSTEM:
		return domain.MessageKindSystem
	case societyv1.MessageKind_MESSAGE_KIND_RECALLED:
		return domain.MessageKindRecalled
	case societyv1.MessageKind_MESSAGE_KIND_CUSTOM:
		return domain.MessageKindCustom
	default:
		return domain.MessageKindUnspecified
	}
}

func contentKindToProto(k domain.ContentKind) societyv1.ContentKind {
	switch k {
	case domain.ContentKindPost:
		return societyv1.ContentKind_CONTENT_KIND_POST
	case domain.ContentKindArticle:
		return societyv1.ContentKind_CONTENT_KIND_ARTICLE
	case domain.ContentKindShortVideo:
		return societyv1.ContentKind_CONTENT_KIND_SHORT_VIDEO
	case domain.ContentKindVideo:
		return societyv1.ContentKind_CONTENT_KIND_VIDEO
	case domain.ContentKindImageGallery:
		return societyv1.ContentKind_CONTENT_KIND_IMAGE_GALLERY
	case domain.ContentKindThread:
		return societyv1.ContentKind_CONTENT_KIND_THREAD
	case domain.ContentKindStory:
		return societyv1.ContentKind_CONTENT_KIND_STORY
	case domain.ContentKindMoment:
		return societyv1.ContentKind_CONTENT_KIND_MOMENT
	default:
		return societyv1.ContentKind_CONTENT_KIND_UNSPECIFIED
	}
}

func protoToContentKind(k societyv1.ContentKind) domain.ContentKind {
	switch k {
	case societyv1.ContentKind_CONTENT_KIND_POST:
		return domain.ContentKindPost
	case societyv1.ContentKind_CONTENT_KIND_ARTICLE:
		return domain.ContentKindArticle
	case societyv1.ContentKind_CONTENT_KIND_SHORT_VIDEO:
		return domain.ContentKindShortVideo
	case societyv1.ContentKind_CONTENT_KIND_VIDEO:
		return domain.ContentKindVideo
	case societyv1.ContentKind_CONTENT_KIND_IMAGE_GALLERY:
		return domain.ContentKindImageGallery
	case societyv1.ContentKind_CONTENT_KIND_THREAD:
		return domain.ContentKindThread
	case societyv1.ContentKind_CONTENT_KIND_STORY:
		return domain.ContentKindStory
	case societyv1.ContentKind_CONTENT_KIND_MOMENT:
		return domain.ContentKindMoment
	default:
		return domain.ContentKindUnspecified
	}
}

func publishStatusToProto(s domain.PublishStatus) societyv1.PublishStatus {
	switch s {
	case domain.PublishStatusDraft:
		return societyv1.PublishStatus_PUBLISH_STATUS_DRAFT
	case domain.PublishStatusScheduled:
		return societyv1.PublishStatus_PUBLISH_STATUS_SCHEDULED
	case domain.PublishStatusPublishing:
		return societyv1.PublishStatus_PUBLISH_STATUS_PUBLISHING
	case domain.PublishStatusPublished:
		return societyv1.PublishStatus_PUBLISH_STATUS_PUBLISHED
	case domain.PublishStatusFailed:
		return societyv1.PublishStatus_PUBLISH_STATUS_FAILED
	case domain.PublishStatusDeleted:
		return societyv1.PublishStatus_PUBLISH_STATUS_DELETED
	default:
		return societyv1.PublishStatus_PUBLISH_STATUS_UNSPECIFIED
	}
}

func protoToPublishStatus(s societyv1.PublishStatus) domain.PublishStatus {
	switch s {
	case societyv1.PublishStatus_PUBLISH_STATUS_DRAFT:
		return domain.PublishStatusDraft
	case societyv1.PublishStatus_PUBLISH_STATUS_SCHEDULED:
		return domain.PublishStatusScheduled
	case societyv1.PublishStatus_PUBLISH_STATUS_PUBLISHING:
		return domain.PublishStatusPublishing
	case societyv1.PublishStatus_PUBLISH_STATUS_PUBLISHED:
		return domain.PublishStatusPublished
	case societyv1.PublishStatus_PUBLISH_STATUS_FAILED:
		return domain.PublishStatusFailed
	case societyv1.PublishStatus_PUBLISH_STATUS_DELETED:
		return domain.PublishStatusDeleted
	default:
		return domain.PublishStatusUnspecified
	}
}

func authStepKindToProto(k domain.AuthStepKind) societyv1.AuthStepKind {
	switch k {
	case domain.AuthStepKindQRCode:
		return societyv1.AuthStepKind_AUTH_STEP_KIND_QR_CODE
	case domain.AuthStepKindSMSCode:
		return societyv1.AuthStepKind_AUTH_STEP_KIND_SMS_CODE
	case domain.AuthStepKindPassword:
		return societyv1.AuthStepKind_AUTH_STEP_KIND_PASSWORD
	case domain.AuthStepKindTOTP:
		return societyv1.AuthStepKind_AUTH_STEP_KIND_TOTP
	case domain.AuthStepKindCaptcha:
		return societyv1.AuthStepKind_AUTH_STEP_KIND_CAPTCHA
	case domain.AuthStepKindOAuthURL:
		return societyv1.AuthStepKind_AUTH_STEP_KIND_OAUTH_URL
	case domain.AuthStepKindCookie:
		return societyv1.AuthStepKind_AUTH_STEP_KIND_COOKIE
	case domain.AuthStepKindConfirmDevice:
		return societyv1.AuthStepKind_AUTH_STEP_KIND_CONFIRM_DEVICE
	case domain.AuthStepKindCompleted:
		return societyv1.AuthStepKind_AUTH_STEP_KIND_COMPLETED
	case domain.AuthStepKindFailed:
		return societyv1.AuthStepKind_AUTH_STEP_KIND_FAILED
	default:
		return societyv1.AuthStepKind_AUTH_STEP_KIND_UNSPECIFIED
	}
}

func protoToAuthStepKind(k societyv1.AuthStepKind) domain.AuthStepKind {
	switch k {
	case societyv1.AuthStepKind_AUTH_STEP_KIND_QR_CODE:
		return domain.AuthStepKindQRCode
	case societyv1.AuthStepKind_AUTH_STEP_KIND_SMS_CODE:
		return domain.AuthStepKindSMSCode
	case societyv1.AuthStepKind_AUTH_STEP_KIND_PASSWORD:
		return domain.AuthStepKindPassword
	case societyv1.AuthStepKind_AUTH_STEP_KIND_TOTP:
		return domain.AuthStepKindTOTP
	case societyv1.AuthStepKind_AUTH_STEP_KIND_CAPTCHA:
		return domain.AuthStepKindCaptcha
	case societyv1.AuthStepKind_AUTH_STEP_KIND_OAUTH_URL:
		return domain.AuthStepKindOAuthURL
	case societyv1.AuthStepKind_AUTH_STEP_KIND_COOKIE:
		return domain.AuthStepKindCookie
	case societyv1.AuthStepKind_AUTH_STEP_KIND_CONFIRM_DEVICE:
		return domain.AuthStepKindConfirmDevice
	case societyv1.AuthStepKind_AUTH_STEP_KIND_COMPLETED:
		return domain.AuthStepKindCompleted
	case societyv1.AuthStepKind_AUTH_STEP_KIND_FAILED:
		return domain.AuthStepKindFailed
	default:
		return domain.AuthStepKindUnspecified
	}
}

func eventControlKindToProto(k domain.EventControlKind) societyv1.EventControlKind {
	switch k {
	case domain.EventControlKindHeartbeat:
		return societyv1.EventControlKind_EVENT_CONTROL_KIND_HEARTBEAT
	case domain.EventControlKindCursorExpired:
		return societyv1.EventControlKind_EVENT_CONTROL_KIND_CURSOR_EXPIRED
	case domain.EventControlKindBackpressure:
		return societyv1.EventControlKind_EVENT_CONTROL_KIND_BACKPRESSURE
	case domain.EventControlKindReplayComplete:
		return societyv1.EventControlKind_EVENT_CONTROL_KIND_REPLAY_COMPLETE
	default:
		return societyv1.EventControlKind_EVENT_CONTROL_KIND_UNSPECIFIED
	}
}

func protoToEventControlKind(k societyv1.EventControlKind) domain.EventControlKind {
	switch k {
	case societyv1.EventControlKind_EVENT_CONTROL_KIND_HEARTBEAT:
		return domain.EventControlKindHeartbeat
	case societyv1.EventControlKind_EVENT_CONTROL_KIND_CURSOR_EXPIRED:
		return domain.EventControlKindCursorExpired
	case societyv1.EventControlKind_EVENT_CONTROL_KIND_BACKPRESSURE:
		return domain.EventControlKindBackpressure
	case societyv1.EventControlKind_EVENT_CONTROL_KIND_REPLAY_COMPLETE:
		return domain.EventControlKindReplayComplete
	default:
		return domain.EventControlKindUnspecified
	}
}

func pluginKindToProto(k domain.PluginKind) societyv1.PluginKind {
	switch k {
	case domain.PluginKindJS:
		return societyv1.PluginKind_PLUGIN_KIND_JS
	case domain.PluginKindBuiltin:
		return societyv1.PluginKind_PLUGIN_KIND_BUILTIN
	case domain.PluginKindWebhook:
		return societyv1.PluginKind_PLUGIN_KIND_WEBHOOK
	default:
		return societyv1.PluginKind_PLUGIN_KIND_UNSPECIFIED
	}
}

func protoToPluginKind(k societyv1.PluginKind) domain.PluginKind {
	switch k {
	case societyv1.PluginKind_PLUGIN_KIND_JS:
		return domain.PluginKindJS
	case societyv1.PluginKind_PLUGIN_KIND_BUILTIN:
		return domain.PluginKindBuiltin
	case societyv1.PluginKind_PLUGIN_KIND_WEBHOOK:
		return domain.PluginKindWebhook
	default:
		return domain.PluginKindUnspecified
	}
}

func pluginPermissionToProto(p domain.PluginPermission) (societyv1.PluginPermission, bool) {
	switch p {
	case domain.PluginPermissionReadEvents:
		return societyv1.PluginPermission_PLUGIN_PERMISSION_READ_EVENTS, true
	case domain.PluginPermissionSendMessages:
		return societyv1.PluginPermission_PLUGIN_PERMISSION_SEND_MESSAGES, true
	case domain.PluginPermissionPublishContent:
		return societyv1.PluginPermission_PLUGIN_PERMISSION_PUBLISH_CONTENT, true
	case domain.PluginPermissionEngage:
		return societyv1.PluginPermission_PLUGIN_PERMISSION_ENGAGE, true
	case domain.PluginPermissionManageAccounts:
		return societyv1.PluginPermission_PLUGIN_PERMISSION_MANAGE_ACCOUNTS, true
	case domain.PluginPermissionAccessMedia:
		return societyv1.PluginPermission_PLUGIN_PERMISSION_ACCESS_MEDIA, true
	case domain.PluginPermissionKVStorage:
		return societyv1.PluginPermission_PLUGIN_PERMISSION_KV_STORAGE, true
	case domain.PluginPermissionHTTPOutbound:
		return societyv1.PluginPermission_PLUGIN_PERMISSION_HTTP_OUTBOUND, true
	default:
		return societyv1.PluginPermission_PLUGIN_PERMISSION_UNSPECIFIED, false
	}
}

func protoToPluginPermission(p societyv1.PluginPermission) domain.PluginPermission {
	switch p {
	case societyv1.PluginPermission_PLUGIN_PERMISSION_READ_EVENTS:
		return domain.PluginPermissionReadEvents
	case societyv1.PluginPermission_PLUGIN_PERMISSION_SEND_MESSAGES:
		return domain.PluginPermissionSendMessages
	case societyv1.PluginPermission_PLUGIN_PERMISSION_PUBLISH_CONTENT:
		return domain.PluginPermissionPublishContent
	case societyv1.PluginPermission_PLUGIN_PERMISSION_ENGAGE:
		return domain.PluginPermissionEngage
	case societyv1.PluginPermission_PLUGIN_PERMISSION_MANAGE_ACCOUNTS:
		return domain.PluginPermissionManageAccounts
	case societyv1.PluginPermission_PLUGIN_PERMISSION_ACCESS_MEDIA:
		return domain.PluginPermissionAccessMedia
	case societyv1.PluginPermission_PLUGIN_PERMISSION_KV_STORAGE:
		return domain.PluginPermissionKVStorage
	case societyv1.PluginPermission_PLUGIN_PERMISSION_HTTP_OUTBOUND:
		return domain.PluginPermissionHTTPOutbound
	default:
		return domain.PluginPermissionUnspecified
	}
}

func bridgeNodeStatusToProto(s domain.BridgeNodeStatus) societyv1.BridgeNodeStatus {
	switch s {
	case domain.BridgeNodeStatusOnline:
		return societyv1.BridgeNodeStatus_BRIDGE_NODE_STATUS_ONLINE
	case domain.BridgeNodeStatusDegraded:
		return societyv1.BridgeNodeStatus_BRIDGE_NODE_STATUS_DEGRADED
	case domain.BridgeNodeStatusOffline:
		return societyv1.BridgeNodeStatus_BRIDGE_NODE_STATUS_OFFLINE
	case domain.BridgeNodeStatusDraining:
		return societyv1.BridgeNodeStatus_BRIDGE_NODE_STATUS_DRAINING
	default:
		return societyv1.BridgeNodeStatus_BRIDGE_NODE_STATUS_UNSPECIFIED
	}
}

func protoToBridgeNodeStatus(s societyv1.BridgeNodeStatus) domain.BridgeNodeStatus {
	switch s {
	case societyv1.BridgeNodeStatus_BRIDGE_NODE_STATUS_ONLINE:
		return domain.BridgeNodeStatusOnline
	case societyv1.BridgeNodeStatus_BRIDGE_NODE_STATUS_DEGRADED:
		return domain.BridgeNodeStatusDegraded
	case societyv1.BridgeNodeStatus_BRIDGE_NODE_STATUS_OFFLINE:
		return domain.BridgeNodeStatusOffline
	case societyv1.BridgeNodeStatus_BRIDGE_NODE_STATUS_DRAINING:
		return domain.BridgeNodeStatusDraining
	default:
		return domain.BridgeNodeStatusUnspecified
	}
}

func memberRestrictionToProto(k domain.MemberRestrictionKind) societyv1.MemberRestrictionKind {
	switch k {
	case domain.MemberRestrictionKindMute:
		return societyv1.MemberRestrictionKind_MEMBER_RESTRICTION_KIND_MUTE
	case domain.MemberRestrictionKindUnmute:
		return societyv1.MemberRestrictionKind_MEMBER_RESTRICTION_KIND_UNMUTE
	case domain.MemberRestrictionKindBan:
		return societyv1.MemberRestrictionKind_MEMBER_RESTRICTION_KIND_BAN
	case domain.MemberRestrictionKindUnban:
		return societyv1.MemberRestrictionKind_MEMBER_RESTRICTION_KIND_UNBAN
	case domain.MemberRestrictionKindKick:
		return societyv1.MemberRestrictionKind_MEMBER_RESTRICTION_KIND_KICK
	default:
		return societyv1.MemberRestrictionKind_MEMBER_RESTRICTION_KIND_UNSPECIFIED
	}
}

func protoToMemberRestriction(k societyv1.MemberRestrictionKind) domain.MemberRestrictionKind {
	switch k {
	case societyv1.MemberRestrictionKind_MEMBER_RESTRICTION_KIND_MUTE:
		return domain.MemberRestrictionKindMute
	case societyv1.MemberRestrictionKind_MEMBER_RESTRICTION_KIND_UNMUTE:
		return domain.MemberRestrictionKindUnmute
	case societyv1.MemberRestrictionKind_MEMBER_RESTRICTION_KIND_BAN:
		return domain.MemberRestrictionKindBan
	case societyv1.MemberRestrictionKind_MEMBER_RESTRICTION_KIND_UNBAN:
		return domain.MemberRestrictionKindUnban
	case societyv1.MemberRestrictionKind_MEMBER_RESTRICTION_KIND_KICK:
		return domain.MemberRestrictionKindKick
	default:
		return domain.MemberRestrictionKindUnspecified
	}
}

func friendshipActionToProto(a domain.FriendshipAction) societyv1.FriendshipAction {
	switch a {
	case domain.FriendshipActionAccept:
		return societyv1.FriendshipAction_FRIENDSHIP_ACTION_ACCEPT
	case domain.FriendshipActionReject:
		return societyv1.FriendshipAction_FRIENDSHIP_ACTION_REJECT
	case domain.FriendshipActionRequest:
		return societyv1.FriendshipAction_FRIENDSHIP_ACTION_REQUEST
	case domain.FriendshipActionRemove:
		return societyv1.FriendshipAction_FRIENDSHIP_ACTION_REMOVE
	default:
		return societyv1.FriendshipAction_FRIENDSHIP_ACTION_UNSPECIFIED
	}
}

func protoToFriendshipAction(a societyv1.FriendshipAction) domain.FriendshipAction {
	switch a {
	case societyv1.FriendshipAction_FRIENDSHIP_ACTION_ACCEPT:
		return domain.FriendshipActionAccept
	case societyv1.FriendshipAction_FRIENDSHIP_ACTION_REJECT:
		return domain.FriendshipActionReject
	case societyv1.FriendshipAction_FRIENDSHIP_ACTION_REQUEST:
		return domain.FriendshipActionRequest
	case societyv1.FriendshipAction_FRIENDSHIP_ACTION_REMOVE:
		return domain.FriendshipActionRemove
	default:
		return domain.FriendshipActionUnspecified
	}
}

// -----------------------------------------------------------------------------
// Capabilities
// -----------------------------------------------------------------------------

func capabilityReportToProto(rep *capability.Report, cat *i18n.Catalog, locale string) *societyv1.CapabilityReport {
	if rep == nil {
		return nil
	}
	if locale == "" {
		locale = i18n.DefaultLocale
	}
	out := &societyv1.CapabilityReport{
		StaticCaps: rep.StaticCaps.Strings(),
		ActiveCaps: rep.ActiveCaps.Strings(),
	}
	if len(rep.DisabledReasons) > 0 {
		out.DisabledReasons = make(map[string]string, len(rep.DisabledReasons))
		for k, v := range rep.DisabledReasons {
			out.DisabledReasons[string(k)] = v.Resolve(cat, locale)
		}
	}
	if len(rep.Notes) > 0 {
		out.Notes = make([]string, len(rep.Notes))
		for i, n := range rep.Notes {
			out.Notes[i] = n.Resolve(cat, locale)
		}
	}
	if len(rep.SummaryChips) > 0 {
		out.SummaryChips = make([]*societyv1.CapabilityChip, len(rep.SummaryChips))
		for i, ch := range rep.SummaryChips {
			out.SummaryChips[i] = &societyv1.CapabilityChip{
				Key:      ch.Key,
				Label:    ch.Label.Resolve(cat, locale),
				Enabled:  ch.Enabled,
				Reason:   ch.Reason.Resolve(cat, locale),
				Category: ch.Category,
			}
		}
	}
	return out
}

func protoToCapabilityReport(pb *societyv1.CapabilityReport) *capability.Report {
	if pb == nil {
		return nil
	}
	staticCaps := make([]capability.Cap, len(pb.StaticCaps))
	for i, s := range pb.StaticCaps {
		staticCaps[i] = capability.Cap(s)
	}
	activeCaps := make([]capability.Cap, len(pb.ActiveCaps))
	for i, s := range pb.ActiveCaps {
		activeCaps[i] = capability.Cap(s)
	}
	rep := &capability.Report{
		StaticCaps: capability.NewSet(staticCaps...),
		ActiveCaps: capability.NewSet(activeCaps...),
	}
	if len(pb.DisabledReasons) > 0 {
		rep.DisabledReasons = make(map[capability.Cap]i18n.Text, len(pb.DisabledReasons))
		for k, v := range pb.DisabledReasons {
			rep.DisabledReasons[capability.Cap(k)] = i18n.S(v)
		}
	}
	if len(pb.Notes) > 0 {
		rep.Notes = make([]i18n.Text, len(pb.Notes))
		for i, n := range pb.Notes {
			rep.Notes[i] = i18n.S(n)
		}
	}
	if len(pb.SummaryChips) > 0 {
		rep.SummaryChips = make([]capability.SummaryChip, len(pb.SummaryChips))
		for i, ch := range pb.SummaryChips {
			if ch == nil {
				continue
			}
			rep.SummaryChips[i] = capability.SummaryChip{
				Key:      ch.Key,
				Label:    i18n.S(ch.Label),
				Enabled:  ch.Enabled,
				Reason:   i18n.S(ch.Reason),
				Category: ch.Category,
			}
		}
	}
	return rep
}

// -----------------------------------------------------------------------------
// Domain Entities
// -----------------------------------------------------------------------------

func mediaRefToProto(m domain.MediaRef) *societyv1.MediaRef {
	return &societyv1.MediaRef{
		BlobSha256:  m.BlobSHA256,
		RemoteUrl:   m.RemoteURL,
		InlineBytes: slices.Clone(m.InlineBytes),
		MimeType:    m.MimeType,
		Filename:    m.Filename,
		SizeBytes:   m.SizeBytes,
		Width:       m.Width,
		Height:      m.Height,
		DurationMs:  m.DurationMs,
		Extras:      extrasToStructPB(m.Extras),
	}
}

func protoToMediaRef(pb *societyv1.MediaRef) domain.MediaRef {
	if pb == nil {
		return domain.MediaRef{}
	}
	return domain.MediaRef{
		BlobSHA256:  pb.BlobSha256,
		RemoteURL:   pb.RemoteUrl,
		InlineBytes: slices.Clone(pb.InlineBytes),
		MimeType:    pb.MimeType,
		Filename:    pb.Filename,
		SizeBytes:   pb.SizeBytes,
		Width:       pb.Width,
		Height:      pb.Height,
		DurationMs:  pb.DurationMs,
		Extras:      structPBToExtras(pb.Extras),
	}
}

func mediaRefsToProto(list []domain.MediaRef) []*societyv1.MediaRef {
	if len(list) == 0 {
		return nil
	}
	out := make([]*societyv1.MediaRef, len(list))
	for i, m := range list {
		out[i] = mediaRefToProto(m)
	}
	return out
}

func protoToMediaRefs(list []*societyv1.MediaRef) []domain.MediaRef {
	if len(list) == 0 {
		return nil
	}
	out := make([]domain.MediaRef, len(list))
	for i, m := range list {
		out[i] = protoToMediaRef(m)
	}
	return out
}

func providerDescriptorToProto(d provider.ProviderDescriptor) *societyv1.ProviderInfo {
	rep := capability.Report{
		StaticCaps: d.StaticCaps.Clone(),
		ActiveCaps: d.StaticCaps.Clone(),
	}
	return &societyv1.ProviderInfo{
		ProviderId:   d.Type,
		Platform:     d.Platform,
		DisplayName:  d.DisplayName,
		Description:  d.Description,
		Version:      d.Version,
		Remote:       d.Remote,
		NodeId:       d.NodeID,
		Capabilities: capabilityReportToProto(&rep, nil, i18n.DefaultLocale),
		ConfigSchema: rawJSONToStructPB(d.ConfigSchema),
		Extras:       extrasToStructPB(d.Extras),
	}
}

func remoteNodeToProto(n domain.RemoteNodeInfo) *societyv1.RemoteNodeInfo {
	return &societyv1.RemoteNodeInfo{
		NodeId:          n.NodeID,
		Name:            n.Name,
		Version:         n.Version,
		Status:          bridgeNodeStatusToProto(n.Status),
		Platforms:       slices.Clone(n.Platforms),
		ProviderIds:     slices.Clone(n.ProviderIDs),
		Labels:          maps.Clone(n.Labels),
		ConnectedAt:     timeToProto(n.ConnectedAt),
		LastHeartbeatAt: timeToProto(n.LastHeartbeatAt),
		Extras:          extrasToStructPB(n.Extras),
	}
}

func accountToProto(a domain.Account, cat *i18n.Catalog, locale string) *societyv1.Account {
	return &societyv1.Account{
		AccountId:     a.AccountID,
		ProviderId:    a.ProviderID,
		Platform:      a.Platform,
		DisplayName:   a.DisplayName,
		Handle:        a.Handle,
		AvatarUrl:     a.AvatarURL,
		Status:        accountStatusToProto(a.Status),
		StatusMessage: a.StatusMessage,
		WriteEnabled:  a.WriteEnabled,
		CooldownMs:    a.Cooldown.Milliseconds(),
		NodeId:        a.NodeID,
		Labels:        maps.Clone(a.Labels),
		Config:        mapToStructPB(a.Config),
		Capabilities:  capabilityReportToProto(a.Capabilities, cat, locale),
		CreatedAt:     timeToProto(a.CreatedAt),
		UpdatedAt:     timeToProto(a.UpdatedAt),
		LastSeenAt:    timeToProto(a.LastSeenAt),
		Extras:        extrasToStructPB(a.Extras),
	}
}

func authChallengeToProto(ch domain.AuthChallenge, cat *i18n.Catalog, locale string) *societyv1.AuthStep {
	out := &societyv1.AuthStep{
		SessionId:    ch.SessionID,
		AccountId:    ch.AccountID,
		Kind:         authStepKindToProto(ch.Kind),
		Prompt:       ch.Prompt,
		QrCodeUrl:    ch.QRCodeURL,
		QrCodePng:    slices.Clone(ch.QRCodePNG),
		OauthUrl:     ch.OAuthURL,
		ChallengeId:  ch.ChallengeID,
		ExpiresAt:    timeToProto(ch.ExpiresAt),
		ErrorMessage: ch.ErrorMessage,
		Extras:       extrasToStructPB(ch.Extras),
	}
	if ch.Account != nil {
		out.Account = accountToProto(*ch.Account, cat, locale)
	}
	return out
}

func targetToProto(t domain.Target) *societyv1.Target {
	return &societyv1.Target{
		TargetId:       t.TargetID,
		AccountId:      t.AccountID,
		Platform:       t.Platform,
		Kind:           targetKindToProto(t.Kind),
		Name:           t.Name,
		Alias:          t.Alias,
		AvatarUrl:      t.AvatarURL,
		MemberCount:    t.MemberCount,
		Muted:          t.Muted,
		Pinned:         t.Pinned,
		UnreadCount:    t.UnreadCount,
		LastActivityAt: timeToProto(t.LastActivityAt),
		Extras:         extrasToStructPB(t.Extras),
	}
}

func contactToProto(c domain.Contact) *societyv1.Contact {
	return &societyv1.Contact{
		ContactId: c.ContactID,
		AccountId: c.AccountID,
		Platform:  c.Platform,
		Name:      c.Name,
		Alias:     c.Alias,
		Handle:    c.Handle,
		AvatarUrl: c.AvatarURL,
		Bio:       c.Bio,
		IsFriend:  c.IsFriend,
		IsBlocked: c.IsBlocked,
		Tags:      slices.Clone(c.Tags),
		UpdatedAt: timeToProto(c.UpdatedAt),
		Extras:    extrasToStructPB(c.Extras),
	}
}

func roomToProto(r domain.Room) *societyv1.Room {
	return &societyv1.Room{
		RoomId:       r.RoomID,
		AccountId:    r.AccountID,
		Platform:     r.Platform,
		Topic:        r.Topic,
		Announcement: r.Announcement,
		AvatarUrl:    r.AvatarURL,
		OwnerId:      r.OwnerID,
		MemberCount:  r.MemberCount,
		CreatedAt:    timeToProto(r.CreatedAt),
		Extras:       extrasToStructPB(r.Extras),
	}
}

func roomMemberToProto(m domain.RoomMember) *societyv1.RoomMember {
	return &societyv1.RoomMember{
		MemberId:  m.MemberID,
		RoomId:    m.RoomID,
		Name:      m.Name,
		RoomAlias: m.RoomAlias,
		AvatarUrl: m.AvatarURL,
		Role:      m.Role,
		Muted:     m.Muted,
		JoinedAt:  timeToProto(m.JoinedAt),
		Extras:    extrasToStructPB(m.Extras),
	}
}

func messageToProto(m domain.Message) *societyv1.Message {
	return &societyv1.Message{
		MessageId:        m.MessageID,
		AccountId:        m.AccountID,
		Platform:         m.Platform,
		TargetId:         m.TargetID,
		TargetKind:       targetKindToProto(m.TargetKind),
		SenderId:         m.SenderID,
		SenderName:       m.SenderName,
		Kind:             messageKindToProto(m.Kind),
		Text:             m.Text,
		Media:            mediaRefsToProto(m.Media),
		ReplyToMessageId: m.ReplyToMessageID,
		MentionIds:       slices.Clone(m.MentionIDs),
		IsOutgoing:       m.IsOutgoing,
		IsRecalled:       m.IsRecalled,
		IsEdited:         m.IsEdited,
		Timestamp:        timeToProto(m.Timestamp),
		EditedAt:         timeToProto(m.EditedAt),
		Extras:           extrasToStructPB(m.Extras),
	}
}

func contentDraftToProto(d domain.ContentDraft) *societyv1.ContentDraft {
	out := &societyv1.ContentDraft{
		DraftId:    d.DraftID,
		AccountId:  d.AccountID,
		Platform:   d.Platform,
		Kind:       contentKindToProto(d.Kind),
		Title:      d.Title,
		Body:       d.Body,
		Media:      mediaRefsToProto(d.Media),
		Tags:       slices.Clone(d.Tags),
		Visibility: d.Visibility,
		Location:   d.Location,
		CreatedAt:  timeToProto(d.CreatedAt),
		UpdatedAt:  timeToProto(d.UpdatedAt),
		Extras:     extrasToStructPB(d.Extras),
	}
	if d.Cover != nil {
		out.Cover = mediaRefToProto(*d.Cover)
	}
	return out
}

func publicationToProto(p domain.Publication) *societyv1.Publication {
	out := &societyv1.Publication{
		PublicationId: p.PublicationID,
		DraftId:       p.DraftID,
		AccountId:     p.AccountID,
		Platform:      p.Platform,
		Kind:          contentKindToProto(p.Kind),
		Status:        publishStatusToProto(p.Status),
		RemoteId:      p.RemoteID,
		RemoteUrl:     p.RemoteURL,
		Title:         p.Title,
		Body:          p.Body,
		Media:         mediaRefsToProto(p.Media),
		Tags:          slices.Clone(p.Tags),
		ErrorMessage:  p.ErrorMessage,
		ScheduledAt:   timeToProto(p.ScheduledAt),
		PublishedAt:   timeToProto(p.PublishedAt),
		CreatedAt:     timeToProto(p.CreatedAt),
		UpdatedAt:     timeToProto(p.UpdatedAt),
		Extras:        extrasToStructPB(p.Extras),
	}
	if p.Cover != nil {
		out.Cover = mediaRefToProto(*p.Cover)
	}
	return out
}

func commentToProto(c domain.Comment) *societyv1.Comment {
	return &societyv1.Comment{
		CommentId:       c.CommentID,
		AccountId:       c.AccountID,
		Platform:        c.Platform,
		ContentId:       c.ContentID,
		ParentCommentId: c.ParentCommentID,
		AuthorId:        c.AuthorID,
		AuthorName:      c.AuthorName,
		AuthorAvatarUrl: c.AuthorAvatarURL,
		Text:            c.Text,
		Media:           mediaRefsToProto(c.Media),
		LikeCount:       c.LikeCount,
		ReplyCount:      c.ReplyCount,
		Pinned:          c.Pinned,
		CreatedAt:       timeToProto(c.CreatedAt),
		Extras:          extrasToStructPB(c.Extras),
	}
}

func metricSnapshotToProto(s domain.MetricSnapshot) *societyv1.MetricSnapshot {
	out := &societyv1.MetricSnapshot{
		SubjectId:  s.SubjectID,
		AccountId:  s.AccountID,
		Platform:   s.Platform,
		CapturedAt: timeToProto(s.CapturedAt),
		Counters:   maps.Clone(s.Counters),
		Extras:     extrasToStructPB(s.Extras),
	}
	if len(s.Series) > 0 {
		out.Series = make([]*societyv1.MetricSeries, len(s.Series))
		for i, ser := range s.Series {
			pts := make([]*societyv1.MetricPoint, len(ser.Points))
			for j, pt := range ser.Points {
				pts[j] = &societyv1.MetricPoint{
					Timestamp: timeToProto(pt.Timestamp),
					Value:     pt.Value,
					Labels:    maps.Clone(pt.Labels),
				}
			}
			out.Series[i] = &societyv1.MetricSeries{
				Name:   ser.Name,
				Unit:   ser.Unit,
				Points: pts,
			}
		}
	}
	return out
}

func eventEnvelopeToProto(ev domain.EventEnvelope, cat *i18n.Catalog, locale string) *societyv1.EventEnvelope {
	out := &societyv1.EventEnvelope{
		Cursor:      ev.Cursor,
		EventId:     ev.EventID,
		Topic:       ev.Topic,
		AccountId:   ev.AccountID,
		Platform:    ev.Platform,
		TargetId:    ev.TargetID,
		Timestamp:   timeToProto(ev.Timestamp),
		PayloadJson: ev.PayloadJSON,
		Extras:      extrasToStructPB(ev.Extras),
	}
	if ev.Message != nil {
		out.Message = messageToProto(*ev.Message)
	}
	if ev.Comment != nil {
		out.Comment = commentToProto(*ev.Comment)
	}
	if ev.Publication != nil {
		out.Publication = publicationToProto(*ev.Publication)
	}
	if ev.Account != nil {
		out.Account = accountToProto(*ev.Account, cat, locale)
	}
	return out
}

func controlFrameToProto(cf domain.ControlFrame) *societyv1.ControlFrame {
	return &societyv1.ControlFrame{
		Kind:           eventControlKindToProto(cf.Kind),
		EarliestCursor: cf.EarliestCursor,
		LatestCursor:   cf.LatestCursor,
		Message:        cf.Message,
		Timestamp:      timeToProto(cf.Timestamp),
	}
}

func blobMetaToProto(b domain.BlobMeta) *societyv1.BlobMeta {
	return &societyv1.BlobMeta{
		BlobSha256: b.BlobSHA256,
		MimeType:   b.MimeType,
		Filename:   b.Filename,
		SizeBytes:  b.SizeBytes,
		AccountId:  b.AccountID,
		CreatedAt:  timeToProto(b.CreatedAt),
		Extras:     extrasToStructPB(b.Extras),
	}
}

const (
	extraKeyPluginAllowedHosts = "goja.allowed_hosts"
	extraKeyPluginExtraPerms   = "goja.extra_permissions"
)

func pluginRecordToProto(p domain.PluginRecord) *societyv1.PluginInfo {
	extras := p.Extras.Clone()
	var protoPerms []societyv1.PluginPermission
	var extraPerms []string
	for _, perm := range p.Permissions {
		if pp, ok := pluginPermissionToProto(perm); ok {
			protoPerms = append(protoPerms, pp)
		} else if perm != "" {
			extraPerms = append(extraPerms, string(perm))
		}
	}
	if len(p.AllowedHosts) > 0 {
		if extras == nil {
			extras = make(domain.Extras)
		}
		extras[extraKeyPluginAllowedHosts] = slices.Clone(p.AllowedHosts)
	}
	if len(extraPerms) > 0 {
		if extras == nil {
			extras = make(domain.Extras)
		}
		extras[extraKeyPluginExtraPerms] = extraPerms
	}
	return &societyv1.PluginInfo{
		PluginId:         p.PluginID,
		Name:             p.Name,
		Description:      p.Description,
		Version:          p.Version,
		Kind:             pluginKindToProto(p.Kind),
		Enabled:          p.Enabled,
		SubscribedTopics: slices.Clone(p.SubscribedTopics),
		Permissions:      protoPerms,
		SourceCode:       p.SourceCode,
		LastError:        p.LastError,
		CreatedAt:        timeToProto(p.CreatedAt),
		UpdatedAt:        timeToProto(p.UpdatedAt),
		Extras:           extrasToStructPB(extras),
	}
}

func extractPluginPermissionsAndHosts(
	protoPerms []societyv1.PluginPermission,
	rawExtras *structpb.Struct,
) ([]domain.PluginPermission, []string, domain.Extras) {
	extras := structPBToExtras(rawExtras)
	perms := make([]domain.PluginPermission, 0, len(protoPerms))
	for _, pp := range protoPerms {
		if dp := protoToPluginPermission(pp); dp != "" {
			perms = append(perms, dp)
		}
	}
	var allowedHosts []string
	if len(extras) > 0 {
		if hosts, ok := extras.GetStringSlice(extraKeyPluginAllowedHosts); ok {
			allowedHosts = hosts
		}
		if extraPermStrs, ok := extras.GetStringSlice(extraKeyPluginExtraPerms); ok {
			for _, s := range extraPermStrs {
				perms = append(perms, domain.PluginPermission(s))
			}
		}
	}
	return perms, allowedHosts, extras
}

func diagnosticToProto(d script.Diagnostic) *societyv1.PluginDiagnostic {
	return &societyv1.PluginDiagnostic{
		Severity: d.Severity,
		Code:     d.Code,
		Message:  d.Message,
		Line:     d.Line,
		Column:   d.Column,
	}
}

func logEntryToProto(e script.LogEntry) *societyv1.PluginLogEntry {
	return &societyv1.PluginLogEntry{
		Seq:       e.Seq,
		PluginId:  e.PluginID,
		Level:     e.Level,
		Message:   e.Message,
		EventId:   e.EventID,
		Timestamp: timeToProto(e.Timestamp),
		Fields:    mapToStructPB(e.Fields),
	}
}

func pluginKVToProto(e storage.PluginKVEntry) *societyv1.PluginKVEntry {
	return &societyv1.PluginKVEntry{
		Key:       e.Key,
		ValueJson: e.ValueJSON,
		UpdatedAt: timeToProto(e.UpdatedAt),
	}
}
