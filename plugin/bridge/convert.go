package bridge

import (
	"encoding/json"
	"maps"
	"strings"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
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

func structPBToMap(st *structpb.Struct) map[string]any {
	if st == nil || len(st.Fields) == 0 {
		return nil
	}
	return st.AsMap()
}

func structPBToExtras(st *structpb.Struct) domain.Extras {
	m := structPBToMap(st)
	if len(m) == 0 {
		return nil
	}
	return domain.Extras(m)
}

func extrasToStructPB(e domain.Extras) *structpb.Struct {
	if len(e) == 0 {
		return nil
	}
	return mapToStructPB(map[string]any(e))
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

func structPBToRawJSON(st *structpb.Struct) json.RawMessage {
	if st == nil || len(st.Fields) == 0 {
		return nil
	}
	raw, err := json.Marshal(st.AsMap())
	if err != nil {
		return nil
	}
	return json.RawMessage(raw)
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

func providerDescriptorToProto(desc provider.ProviderDescriptor) *societyv1.ProviderInfo {
	return &societyv1.ProviderInfo{
		ProviderId:  desc.Type,
		Platform:    desc.Platform,
		DisplayName: desc.DisplayName,
		Description: desc.Description,
		Version:     desc.Version,
		Remote:      true,
		NodeId:      desc.NodeID,
		Capabilities: &societyv1.CapabilityReport{
			StaticCaps: desc.StaticCaps.Strings(),
			ActiveCaps: desc.StaticCaps.Strings(),
		},
		ConfigSchema: rawJSONToStructPB(desc.ConfigSchema),
		Extras:       extrasToStructPB(desc.Extras),
	}
}

func protoToProviderDescriptor(nodeID string, p *societyv1.ProviderInfo) provider.ProviderDescriptor {
	if p == nil {
		return provider.ProviderDescriptor{}
	}
	platform := p.Platform
	if platform == "" {
		platform, _, _ = strings.Cut(p.ProviderId, ".")
	}
	staticCaps := capability.NewSet(capability.RuntimeRemoteBridge)
	if p.Capabilities != nil {
		for _, s := range p.Capabilities.StaticCaps {
			if s != "" {
				staticCaps.Add(capability.Cap(s))
			}
		}
		for _, s := range p.Capabilities.ActiveCaps {
			if s != "" {
				staticCaps.Add(capability.Cap(s))
			}
		}
	}
	displayName := p.DisplayName
	if displayName == "" {
		displayName = p.ProviderId
	}
	return provider.ProviderDescriptor{
		Type:         p.ProviderId,
		Platform:     platform,
		DisplayName:  displayName,
		Description:  p.Description,
		Version:      p.Version,
		Remote:       true,
		NodeID:       nodeID,
		StaticCaps:   staticCaps,
		ConfigSchema: structPBToRawJSON(p.ConfigSchema),
		Extras:       structPBToExtras(p.Extras),
	}
}

func remoteNodeToProto(n domain.RemoteNodeInfo) *societyv1.RemoteNodeInfo {
	return &societyv1.RemoteNodeInfo{
		NodeId:          n.NodeID,
		Name:            n.Name,
		Version:         n.Version,
		Status:          bridgeNodeStatusToProto(n.Status),
		Platforms:       append([]string(nil), n.Platforms...),
		ProviderIds:     append([]string(nil), n.ProviderIDs...),
		Labels:          maps.Clone(n.Labels),
		ConnectedAt:     timeToProto(n.ConnectedAt),
		LastHeartbeatAt: timeToProto(n.LastHeartbeatAt),
		Extras:          extrasToStructPB(n.Extras),
	}
}

func mediaRefToProto(m domain.MediaRef) *societyv1.MediaRef {
	return &societyv1.MediaRef{
		BlobSha256:  m.BlobSHA256,
		RemoteUrl:   m.RemoteURL,
		InlineBytes: append([]byte(nil), m.InlineBytes...),
		MimeType:    m.MimeType,
		Filename:    m.Filename,
		SizeBytes:   m.SizeBytes,
		Width:       m.Width,
		Height:      m.Height,
		DurationMs:  m.DurationMs,
		Extras:      extrasToStructPB(m.Extras),
	}
}

func protoToMediaRef(m *societyv1.MediaRef) domain.MediaRef {
	if m == nil {
		return domain.MediaRef{}
	}
	return domain.MediaRef{
		BlobSHA256:  m.BlobSha256,
		RemoteURL:   m.RemoteUrl,
		InlineBytes: append([]byte(nil), m.InlineBytes...),
		MimeType:    m.MimeType,
		Filename:    m.Filename,
		SizeBytes:   m.SizeBytes,
		Width:       m.Width,
		Height:      m.Height,
		DurationMs:  m.DurationMs,
		Extras:      structPBToExtras(m.Extras),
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

func messageToProto(m *domain.Message) *societyv1.Message {
	if m == nil {
		return nil
	}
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
		MentionIds:       append([]string(nil), m.MentionIDs...),
		IsOutgoing:       m.IsOutgoing,
		IsRecalled:       m.IsRecalled,
		IsEdited:         m.IsEdited,
		Timestamp:        timeToProto(m.Timestamp),
		EditedAt:         timeToProto(m.EditedAt),
		Extras:           extrasToStructPB(m.Extras),
	}
}

func protoToMessage(m *societyv1.Message) *domain.Message {
	if m == nil {
		return nil
	}
	return &domain.Message{
		MessageID:        m.MessageId,
		AccountID:        m.AccountId,
		Platform:         m.Platform,
		TargetID:         m.TargetId,
		TargetKind:       protoToTargetKind(m.TargetKind),
		SenderID:         m.SenderId,
		SenderName:       m.SenderName,
		Kind:             protoToMessageKind(m.Kind),
		Text:             m.Text,
		Media:            protoToMediaRefs(m.Media),
		ReplyToMessageID: m.ReplyToMessageId,
		MentionIDs:       append([]string(nil), m.MentionIds...),
		IsOutgoing:       m.IsOutgoing,
		IsRecalled:       m.IsRecalled,
		IsEdited:         m.IsEdited,
		Timestamp:        protoToTime(m.Timestamp),
		EditedAt:         protoToTime(m.EditedAt),
		Extras:           structPBToExtras(m.Extras),
	}
}

func commentToProto(c *domain.Comment) *societyv1.Comment {
	if c == nil {
		return nil
	}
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

func protoToComment(c *societyv1.Comment) *domain.Comment {
	if c == nil {
		return nil
	}
	return &domain.Comment{
		CommentID:       c.CommentId,
		AccountID:       c.AccountId,
		Platform:        c.Platform,
		ContentID:       c.ContentId,
		ParentCommentID: c.ParentCommentId,
		AuthorID:        c.AuthorId,
		AuthorName:      c.AuthorName,
		AuthorAvatarURL: c.AuthorAvatarUrl,
		Text:            c.Text,
		Media:           protoToMediaRefs(c.Media),
		LikeCount:       c.LikeCount,
		ReplyCount:      c.ReplyCount,
		Pinned:          c.Pinned,
		CreatedAt:       protoToTime(c.CreatedAt),
		Extras:          structPBToExtras(c.Extras),
	}
}

func publicationToProto(p *domain.Publication) *societyv1.Publication {
	if p == nil {
		return nil
	}
	var cover *societyv1.MediaRef
	if p.Cover != nil {
		cover = mediaRefToProto(*p.Cover)
	}
	return &societyv1.Publication{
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
		Cover:         cover,
		Tags:          append([]string(nil), p.Tags...),
		ErrorMessage:  p.ErrorMessage,
		ScheduledAt:   timeToProto(p.ScheduledAt),
		PublishedAt:   timeToProto(p.PublishedAt),
		CreatedAt:     timeToProto(p.CreatedAt),
		UpdatedAt:     timeToProto(p.UpdatedAt),
		Extras:        extrasToStructPB(p.Extras),
	}
}

func protoToPublication(p *societyv1.Publication) *domain.Publication {
	if p == nil {
		return nil
	}
	var cover *domain.MediaRef
	if p.Cover != nil {
		c := protoToMediaRef(p.Cover)
		cover = &c
	}
	return &domain.Publication{
		PublicationID: p.PublicationId,
		DraftID:       p.DraftId,
		AccountID:     p.AccountId,
		Platform:      p.Platform,
		Kind:          protoToContentKind(p.Kind),
		Status:        protoToPublishStatus(p.Status),
		RemoteID:      p.RemoteId,
		RemoteURL:     p.RemoteUrl,
		Title:         p.Title,
		Body:          p.Body,
		Media:         protoToMediaRefs(p.Media),
		Cover:         cover,
		Tags:          append([]string(nil), p.Tags...),
		ErrorMessage:  p.ErrorMessage,
		ScheduledAt:   protoToTime(p.ScheduledAt),
		PublishedAt:   protoToTime(p.PublishedAt),
		CreatedAt:     protoToTime(p.CreatedAt),
		UpdatedAt:     protoToTime(p.UpdatedAt),
		Extras:        structPBToExtras(p.Extras),
	}
}

func accountToProto(a *domain.Account) *societyv1.Account {
	if a == nil {
		return nil
	}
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
		CreatedAt:     timeToProto(a.CreatedAt),
		UpdatedAt:     timeToProto(a.UpdatedAt),
		LastSeenAt:    timeToProto(a.LastSeenAt),
		Extras:        extrasToStructPB(a.Extras),
	}
}

func protoToAccount(a *societyv1.Account) *domain.Account {
	if a == nil {
		return nil
	}
	var capRep *capability.Report
	if a.Capabilities != nil {
		r := capability.Report{
			StaticCaps:      capability.NewSet(),
			ActiveCaps:      capability.NewSet(),
			DisabledReasons: make(map[capability.Cap]i18n.Text),
		}
		for _, s := range a.Capabilities.StaticCaps {
			r.StaticCaps.Add(capability.Cap(s))
		}
		for _, s := range a.Capabilities.ActiveCaps {
			r.ActiveCaps.Add(capability.Cap(s))
		}
		for k, v := range a.Capabilities.DisabledReasons {
			r.DisabledReasons[capability.Cap(k)] = i18n.Text{Literal: v}
		}
		capRep = &r
	}
	return &domain.Account{
		AccountID:     a.AccountId,
		ProviderID:    a.ProviderId,
		Platform:      a.Platform,
		DisplayName:   a.DisplayName,
		Handle:        a.Handle,
		AvatarURL:     a.AvatarUrl,
		Status:        protoToAccountStatus(a.Status),
		StatusMessage: a.StatusMessage,
		WriteEnabled:  a.WriteEnabled,
		Cooldown:      time.Duration(a.CooldownMs) * time.Millisecond,
		NodeID:        a.NodeId,
		Labels:        maps.Clone(a.Labels),
		Config:        structPBToMap(a.Config),
		Capabilities:  capRep,
		CreatedAt:     protoToTime(a.CreatedAt),
		UpdatedAt:     protoToTime(a.UpdatedAt),
		LastSeenAt:    protoToTime(a.LastSeenAt),
		Extras:        structPBToExtras(a.Extras),
	}
}

func eventEnvelopeToProto(ev domain.EventEnvelope) *societyv1.EventEnvelope {
	return &societyv1.EventEnvelope{
		Cursor:      ev.Cursor,
		EventId:     ev.EventID,
		Topic:       ev.Topic,
		AccountId:   ev.AccountID,
		Platform:    ev.Platform,
		TargetId:    ev.TargetID,
		Timestamp:   timeToProto(ev.Timestamp),
		PayloadJson: ev.PayloadJSON,
		Message:     messageToProto(ev.Message),
		Comment:     commentToProto(ev.Comment),
		Publication: publicationToProto(ev.Publication),
		Account:     accountToProto(ev.Account),
		Extras:      extrasToStructPB(ev.Extras),
	}
}

func protoToEventEnvelope(ev *societyv1.EventEnvelope) domain.EventEnvelope {
	if ev == nil {
		return domain.EventEnvelope{}
	}
	return domain.EventEnvelope{
		Cursor:      ev.Cursor,
		EventID:     ev.EventId,
		Topic:       ev.Topic,
		AccountID:   ev.AccountId,
		Platform:    ev.Platform,
		TargetID:    ev.TargetId,
		Timestamp:   protoToTime(ev.Timestamp),
		PayloadJSON: ev.PayloadJson,
		Message:     protoToMessage(ev.Message),
		Comment:     protoToComment(ev.Comment),
		Publication: protoToPublication(ev.Publication),
		Account:     protoToAccount(ev.Account),
		Extras:      structPBToExtras(ev.Extras),
	}
}
