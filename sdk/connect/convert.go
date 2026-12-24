package connectsdk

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

const (
	extraKeyPluginAllowedHosts = "goja.allowed_hosts"
	extraKeyPluginExtraPerms   = "goja.extra_permissions"
)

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
	st, err := structpb.NewStruct(normalizeMap(m))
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

func structPBToRawJSON(st *structpb.Struct) json.RawMessage {
	if st == nil || len(st.Fields) == 0 {
		return nil
	}
	raw, err := json.Marshal(st.AsMap())
	if err != nil {
		return nil
	}
	return raw
}

func normalizeMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = normalizeVal(v)
	}
	return out
}

func normalizeVal(v any) any {
	switch x := v.(type) {
	case nil, bool, string, float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int32:
		return float64(x)
	case int64:
		return float64(x)
	case uint:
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
			arr[i] = normalizeVal(item)
		}
		return arr
	case map[string]string:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = val
		}
		return out
	case map[string]any:
		return normalizeMap(x)
	case domain.Extras:
		return normalizeMap(map[string]any(x))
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
// Enum converters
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

// -----------------------------------------------------------------------------
// Entity converters
// -----------------------------------------------------------------------------

func protoToCapabilityReport(pb *societyv1.CapabilityReport) *capability.Report {
	if pb == nil {
		return nil
	}
	st := make([]capability.Cap, len(pb.StaticCaps))
	for i, s := range pb.StaticCaps {
		st[i] = capability.Cap(s)
	}
	act := make([]capability.Cap, len(pb.ActiveCaps))
	for i, s := range pb.ActiveCaps {
		act[i] = capability.Cap(s)
	}
	rep := &capability.Report{
		StaticCaps: capability.NewSet(st...),
		ActiveCaps: capability.NewSet(act...),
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

func protoToProviderDescriptor(pb *societyv1.ProviderInfo) provider.ProviderDescriptor {
	if pb == nil {
		return provider.ProviderDescriptor{}
	}
	var staticCaps capability.Set
	if rep := protoToCapabilityReport(pb.Capabilities); rep != nil {
		staticCaps = rep.StaticCaps
	}
	return provider.ProviderDescriptor{
		Type:         pb.ProviderId,
		Platform:     pb.Platform,
		DisplayName:  pb.DisplayName,
		Description:  pb.Description,
		Version:      pb.Version,
		Remote:       pb.Remote,
		NodeID:       pb.NodeId,
		StaticCaps:   staticCaps,
		ConfigSchema: structPBToRawJSON(pb.ConfigSchema),
		Extras:       structPBToExtras(pb.Extras),
	}
}

func protoToRemoteNode(pb *societyv1.RemoteNodeInfo) domain.RemoteNodeInfo {
	if pb == nil {
		return domain.RemoteNodeInfo{}
	}
	return domain.RemoteNodeInfo{
		NodeID:          pb.NodeId,
		Name:            pb.Name,
		Version:         pb.Version,
		Status:          protoToBridgeNodeStatus(pb.Status),
		Platforms:       slices.Clone(pb.Platforms),
		ProviderIDs:     slices.Clone(pb.ProviderIds),
		Labels:          maps.Clone(pb.Labels),
		ConnectedAt:     protoToTime(pb.ConnectedAt),
		LastHeartbeatAt: protoToTime(pb.LastHeartbeatAt),
		Extras:          structPBToExtras(pb.Extras),
	}
}

func protoToAccount(pb *societyv1.Account) domain.Account {
	if pb == nil {
		return domain.Account{}
	}
	return domain.Account{
		AccountID:     pb.AccountId,
		ProviderID:    pb.ProviderId,
		Platform:      pb.Platform,
		DisplayName:   pb.DisplayName,
		Handle:        pb.Handle,
		AvatarURL:     pb.AvatarUrl,
		Status:        protoToAccountStatus(pb.Status),
		StatusMessage: pb.StatusMessage,
		WriteEnabled:  pb.WriteEnabled,
		Cooldown:      time.Duration(pb.CooldownMs) * time.Millisecond,
		NodeID:        pb.NodeId,
		Labels:        maps.Clone(pb.Labels),
		Config:        structPBToMap(pb.Config),
		Capabilities:  protoToCapabilityReport(pb.Capabilities),
		CreatedAt:     protoToTime(pb.CreatedAt),
		UpdatedAt:     protoToTime(pb.UpdatedAt),
		LastSeenAt:    protoToTime(pb.LastSeenAt),
		Extras:        structPBToExtras(pb.Extras),
	}
}

func protoToAuthChallenge(pb *societyv1.AuthStep) domain.AuthChallenge {
	if pb == nil {
		return domain.AuthChallenge{}
	}
	out := domain.AuthChallenge{
		SessionID:    pb.SessionId,
		AccountID:    pb.AccountId,
		Kind:         protoToAuthStepKind(pb.Kind),
		Prompt:       pb.Prompt,
		QRCodeURL:    pb.QrCodeUrl,
		QRCodePNG:    slices.Clone(pb.QrCodePng),
		OAuthURL:     pb.OauthUrl,
		ChallengeID:  pb.ChallengeId,
		ExpiresAt:    protoToTime(pb.ExpiresAt),
		ErrorMessage: pb.ErrorMessage,
		Extras:       structPBToExtras(pb.Extras),
	}
	if pb.Account != nil {
		acc := protoToAccount(pb.Account)
		out.Account = &acc
	}
	return out
}

func protoToTarget(pb *societyv1.Target) domain.Target {
	if pb == nil {
		return domain.Target{}
	}
	return domain.Target{
		TargetID:       pb.TargetId,
		AccountID:      pb.AccountId,
		Platform:       pb.Platform,
		Kind:           protoToTargetKind(pb.Kind),
		Name:           pb.Name,
		Alias:          pb.Alias,
		AvatarURL:      pb.AvatarUrl,
		MemberCount:    pb.MemberCount,
		Muted:          pb.Muted,
		Pinned:         pb.Pinned,
		UnreadCount:    pb.UnreadCount,
		LastActivityAt: protoToTime(pb.LastActivityAt),
		Extras:         structPBToExtras(pb.Extras),
	}
}

func protoToContact(pb *societyv1.Contact) domain.Contact {
	if pb == nil {
		return domain.Contact{}
	}
	return domain.Contact{
		ContactID: pb.ContactId,
		AccountID: pb.AccountId,
		Platform:  pb.Platform,
		Name:      pb.Name,
		Alias:     pb.Alias,
		Handle:    pb.Handle,
		AvatarURL: pb.AvatarUrl,
		Bio:       pb.Bio,
		IsFriend:  pb.IsFriend,
		IsBlocked: pb.IsBlocked,
		Tags:      slices.Clone(pb.Tags),
		UpdatedAt: protoToTime(pb.UpdatedAt),
		Extras:    structPBToExtras(pb.Extras),
	}
}

func protoToRoom(pb *societyv1.Room) domain.Room {
	if pb == nil {
		return domain.Room{}
	}
	return domain.Room{
		RoomID:       pb.RoomId,
		AccountID:    pb.AccountId,
		Platform:     pb.Platform,
		Topic:        pb.Topic,
		Announcement: pb.Announcement,
		AvatarURL:    pb.AvatarUrl,
		OwnerID:      pb.OwnerId,
		MemberCount:  pb.MemberCount,
		CreatedAt:    protoToTime(pb.CreatedAt),
		Extras:       structPBToExtras(pb.Extras),
	}
}

func protoToRoomMember(pb *societyv1.RoomMember) domain.RoomMember {
	if pb == nil {
		return domain.RoomMember{}
	}
	return domain.RoomMember{
		MemberID:  pb.MemberId,
		RoomID:    pb.RoomId,
		Name:      pb.Name,
		RoomAlias: pb.RoomAlias,
		AvatarURL: pb.AvatarUrl,
		Role:      pb.Role,
		Muted:     pb.Muted,
		JoinedAt:  protoToTime(pb.JoinedAt),
		Extras:    structPBToExtras(pb.Extras),
	}
}

func protoToMessage(pb *societyv1.Message) domain.Message {
	if pb == nil {
		return domain.Message{}
	}
	return domain.Message{
		MessageID:        pb.MessageId,
		AccountID:        pb.AccountId,
		Platform:         pb.Platform,
		TargetID:         pb.TargetId,
		TargetKind:       protoToTargetKind(pb.TargetKind),
		SenderID:         pb.SenderId,
		SenderName:       pb.SenderName,
		Kind:             protoToMessageKind(pb.Kind),
		Text:             pb.Text,
		Media:            protoToMediaRefs(pb.Media),
		ReplyToMessageID: pb.ReplyToMessageId,
		MentionIDs:       slices.Clone(pb.MentionIds),
		IsOutgoing:       pb.IsOutgoing,
		IsRecalled:       pb.IsRecalled,
		IsEdited:         pb.IsEdited,
		Timestamp:        protoToTime(pb.Timestamp),
		EditedAt:         protoToTime(pb.EditedAt),
		Extras:           structPBToExtras(pb.Extras),
	}
}

func protoToContentDraft(pb *societyv1.ContentDraft) domain.ContentDraft {
	if pb == nil {
		return domain.ContentDraft{}
	}
	out := domain.ContentDraft{
		DraftID:    pb.DraftId,
		AccountID:  pb.AccountId,
		Platform:   pb.Platform,
		Kind:       protoToContentKind(pb.Kind),
		Title:      pb.Title,
		Body:       pb.Body,
		Media:      protoToMediaRefs(pb.Media),
		Tags:       slices.Clone(pb.Tags),
		Visibility: pb.Visibility,
		Location:   pb.Location,
		CreatedAt:  protoToTime(pb.CreatedAt),
		UpdatedAt:  protoToTime(pb.UpdatedAt),
		Extras:     structPBToExtras(pb.Extras),
	}
	if pb.Cover != nil {
		c := protoToMediaRef(pb.Cover)
		out.Cover = &c
	}
	return out
}

func protoToPublication(pb *societyv1.Publication) domain.Publication {
	if pb == nil {
		return domain.Publication{}
	}
	out := domain.Publication{
		PublicationID: pb.PublicationId,
		DraftID:       pb.DraftId,
		AccountID:     pb.AccountId,
		Platform:      pb.Platform,
		Kind:          protoToContentKind(pb.Kind),
		Status:        protoToPublishStatus(pb.Status),
		RemoteID:      pb.RemoteId,
		RemoteURL:     pb.RemoteUrl,
		Title:         pb.Title,
		Body:          pb.Body,
		Media:         protoToMediaRefs(pb.Media),
		Tags:          slices.Clone(pb.Tags),
		ErrorMessage:  pb.ErrorMessage,
		ScheduledAt:   protoToTime(pb.ScheduledAt),
		PublishedAt:   protoToTime(pb.PublishedAt),
		CreatedAt:     protoToTime(pb.CreatedAt),
		UpdatedAt:     protoToTime(pb.UpdatedAt),
		Extras:        structPBToExtras(pb.Extras),
	}
	if pb.Cover != nil {
		c := protoToMediaRef(pb.Cover)
		out.Cover = &c
	}
	return out
}

func protoToComment(pb *societyv1.Comment) domain.Comment {
	if pb == nil {
		return domain.Comment{}
	}
	return domain.Comment{
		CommentID:       pb.CommentId,
		AccountID:       pb.AccountId,
		Platform:        pb.Platform,
		ContentID:       pb.ContentId,
		ParentCommentID: pb.ParentCommentId,
		AuthorID:        pb.AuthorId,
		AuthorName:      pb.AuthorName,
		AuthorAvatarURL: pb.AuthorAvatarUrl,
		Text:            pb.Text,
		Media:           protoToMediaRefs(pb.Media),
		LikeCount:       pb.LikeCount,
		ReplyCount:      pb.ReplyCount,
		Pinned:          pb.Pinned,
		CreatedAt:       protoToTime(pb.CreatedAt),
		Extras:          structPBToExtras(pb.Extras),
	}
}

func protoToMetricSnapshot(pb *societyv1.MetricSnapshot) domain.MetricSnapshot {
	if pb == nil {
		return domain.MetricSnapshot{}
	}
	out := domain.MetricSnapshot{
		SubjectID:  pb.SubjectId,
		AccountID:  pb.AccountId,
		Platform:   pb.Platform,
		CapturedAt: protoToTime(pb.CapturedAt),
		Counters:   maps.Clone(pb.Counters),
		Extras:     structPBToExtras(pb.Extras),
	}
	if len(pb.Series) > 0 {
		out.Series = make([]domain.MetricSeries, len(pb.Series))
		for i, ser := range pb.Series {
			if ser == nil {
				continue
			}
			pts := make([]domain.MetricPoint, len(ser.Points))
			for j, pt := range ser.Points {
				if pt == nil {
					continue
				}
				pts[j] = domain.MetricPoint{
					Timestamp: protoToTime(pt.Timestamp),
					Value:     pt.Value,
					Labels:    maps.Clone(pt.Labels),
				}
			}
			out.Series[i] = domain.MetricSeries{
				Name:   ser.Name,
				Unit:   ser.Unit,
				Points: pts,
			}
		}
	}
	return out
}

func protoToEventEnvelope(pb *societyv1.EventEnvelope) domain.EventEnvelope {
	if pb == nil {
		return domain.EventEnvelope{}
	}
	out := domain.EventEnvelope{
		Cursor:      pb.Cursor,
		EventID:     pb.EventId,
		Topic:       pb.Topic,
		AccountID:   pb.AccountId,
		Platform:    pb.Platform,
		TargetID:    pb.TargetId,
		Timestamp:   protoToTime(pb.Timestamp),
		PayloadJSON: pb.PayloadJson,
		Extras:      structPBToExtras(pb.Extras),
	}
	if pb.Message != nil {
		m := protoToMessage(pb.Message)
		out.Message = &m
	}
	if pb.Comment != nil {
		c := protoToComment(pb.Comment)
		out.Comment = &c
	}
	if pb.Publication != nil {
		p := protoToPublication(pb.Publication)
		out.Publication = &p
	}
	if pb.Account != nil {
		a := protoToAccount(pb.Account)
		out.Account = &a
	}
	return out
}

func protoToControlFrame(pb *societyv1.ControlFrame) domain.ControlFrame {
	if pb == nil {
		return domain.ControlFrame{}
	}
	return domain.ControlFrame{
		Kind:           protoToEventControlKind(pb.Kind),
		EarliestCursor: pb.EarliestCursor,
		LatestCursor:   pb.LatestCursor,
		Message:        pb.Message,
		Timestamp:      protoToTime(pb.Timestamp),
	}
}

func protoToBlobMeta(pb *societyv1.BlobMeta) domain.BlobMeta {
	if pb == nil {
		return domain.BlobMeta{}
	}
	return domain.BlobMeta{
		BlobSHA256: pb.BlobSha256,
		MimeType:   pb.MimeType,
		Filename:   pb.Filename,
		SizeBytes:  pb.SizeBytes,
		AccountID:  pb.AccountId,
		CreatedAt:  protoToTime(pb.CreatedAt),
		Extras:     structPBToExtras(pb.Extras),
	}
}

func protoToPluginRecord(pb *societyv1.PluginInfo) domain.PluginRecord {
	if pb == nil {
		return domain.PluginRecord{}
	}
	extras := structPBToExtras(pb.Extras)
	perms := make([]domain.PluginPermission, 0, len(pb.Permissions))
	for _, pp := range pb.Permissions {
		if dp := protoToPluginPermission(pp); dp != "" {
			perms = append(perms, dp)
		}
	}
	var allowedHosts []string
	if len(extras) > 0 {
		if hosts, ok := extras.GetStringSlice(extraKeyPluginAllowedHosts); ok {
			allowedHosts = hosts
		}
		if extraPerms, ok := extras.GetStringSlice(extraKeyPluginExtraPerms); ok {
			for _, ep := range extraPerms {
				perms = append(perms, domain.PluginPermission(ep))
			}
		}
	}
	return domain.PluginRecord{
		PluginID:         pb.PluginId,
		Name:             pb.Name,
		Description:      pb.Description,
		Version:          pb.Version,
		Kind:             protoToPluginKind(pb.Kind),
		Enabled:          pb.Enabled,
		SubscribedTopics: slices.Clone(pb.SubscribedTopics),
		Permissions:      perms,
		AllowedHosts:     allowedHosts,
		SourceCode:       pb.SourceCode,
		LastError:        pb.LastError,
		CreatedAt:        protoToTime(pb.CreatedAt),
		UpdatedAt:        protoToTime(pb.UpdatedAt),
		Extras:           extras,
	}
}

func encodePluginPermissionsAndExtras(perms []domain.PluginPermission, allowedHosts []string, base domain.Extras) ([]societyv1.PluginPermission, *structpb.Struct) {
	extras := base.Clone()
	var protoPerms []societyv1.PluginPermission
	var extraPerms []string
	for _, p := range perms {
		if pp, ok := pluginPermissionToProto(p); ok {
			protoPerms = append(protoPerms, pp)
		} else if p != "" {
			extraPerms = append(extraPerms, string(p))
		}
	}
	if len(allowedHosts) > 0 {
		if extras == nil {
			extras = make(domain.Extras)
		}
		extras[extraKeyPluginAllowedHosts] = slices.Clone(allowedHosts)
	}
	if len(extraPerms) > 0 {
		if extras == nil {
			extras = make(domain.Extras)
		}
		extras[extraKeyPluginExtraPerms] = extraPerms
	}
	return protoPerms, extrasToStructPB(extras)
}

func protoToLogEntry(pb *societyv1.PluginLogEntry) script.LogEntry {
	if pb == nil {
		return script.LogEntry{}
	}
	return script.LogEntry{
		Seq:       pb.Seq,
		PluginID:  pb.PluginId,
		Level:     pb.Level,
		Message:   pb.Message,
		EventID:   pb.EventId,
		Timestamp: protoToTime(pb.Timestamp),
		Fields:    structPBToMap(pb.Fields),
	}
}

func protoToPluginKV(pluginID string, pb *societyv1.PluginKVEntry) storage.PluginKVEntry {
	if pb == nil {
		return storage.PluginKVEntry{}
	}
	return storage.PluginKVEntry{
		PluginID:  pluginID,
		Key:       pb.Key,
		ValueJSON: pb.ValueJson,
		UpdatedAt: protoToTime(pb.UpdatedAt),
	}
}
