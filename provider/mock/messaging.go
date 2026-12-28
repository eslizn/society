package mock

import (
	"context"
	"fmt"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 2. MessagingPort
// -----------------------------------------------------------------------------

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Message{}, ctx.Err()
	}
	if req.TargetID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Message{}, err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Message{}, err
	}

	now := d.now()
	kind := req.Kind
	if kind == domain.MessageKindUnspecified {
		kind = domain.MessageKindText
	}
	tgtKind := req.TargetKind
	if tgt, ok := d.targets[req.TargetID]; ok {
		if tgtKind == domain.TargetKindUnspecified {
			tgtKind = tgt.Kind
		}
		tgt.LastActivityAt = now
		d.targets[req.TargetID] = tgt
	} else {
		if tgtKind == domain.TargetKindUnspecified {
			tgtKind = domain.TargetKindUser
		}
		d.targets[req.TargetID] = domain.Target{
			TargetID:       req.TargetID,
			AccountID:      d.cfg.AccountID,
			Platform:       d.desc.Platform,
			Kind:           tgtKind,
			Name:           req.TargetID,
			LastActivityAt: now,
		}
	}

	msg := domain.Message{
		MessageID:  d.nextID("msg"),
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		TargetID:   req.TargetID,
		TargetKind: tgtKind,
		SenderID:   d.cfg.AccountID,
		SenderName: d.cfg.DisplayName,
		Kind:       kind,
		Text:       req.Text,
		Media:      req.Media,
		MentionIDs: req.MentionIDs,
		IsOutgoing: true,
		Timestamp:  now,
		Extras:     req.Extras,
	}
	stored := cloneMsg(msg)
	d.messages[req.TargetID] = append(d.messages[req.TargetID], stored)
	return cloneMsg(stored), nil
}

func (d *Driver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Message{}, ctx.Err()
	}
	if req.TargetID == "" || req.ReplyToMessageID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id and reply_to_message_id must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Message{}, err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Message{}, err
	}

	found := false
	for _, m := range d.messages[req.TargetID] {
		if m.MessageID == req.ReplyToMessageID {
			found = true
			break
		}
	}
	if !found {
		return domain.Message{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("reply target message %q not found", req.ReplyToMessageID))
	}

	now := d.now()
	kind := req.Kind
	if kind == domain.MessageKindUnspecified {
		kind = domain.MessageKindText
	}
	tgtKind := req.TargetKind
	if tgt, ok := d.targets[req.TargetID]; ok && tgtKind == domain.TargetKindUnspecified {
		tgtKind = tgt.Kind
	}

	msg := cloneMsg(domain.Message{
		MessageID:        d.nextID("msg"),
		AccountID:        d.cfg.AccountID,
		Platform:         d.desc.Platform,
		TargetID:         req.TargetID,
		TargetKind:       tgtKind,
		SenderID:         d.cfg.AccountID,
		SenderName:       d.cfg.DisplayName,
		Kind:             kind,
		Text:             req.Text,
		Media:            req.Media,
		ReplyToMessageID: req.ReplyToMessageID,
		MentionIDs:       req.MentionIDs,
		IsOutgoing:       true,
		Timestamp:        now,
		Extras:           req.Extras,
	})
	d.messages[req.TargetID] = append(d.messages[req.TargetID], msg)
	return cloneMsg(msg), nil
}

func (d *Driver) RecallMessage(ctx context.Context, req provider.RecallMessageRequest) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if req.TargetID == "" || req.MessageID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "target_id and message_id must not be empty")
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return err
	}

	list := d.messages[req.TargetID]
	for i := range list {
		if list[i].MessageID == req.MessageID {
			list[i].IsRecalled = true
			list[i].Kind = domain.MessageKindRecalled
			list[i].Text = ""
			list[i].Media = nil
			return nil
		}
	}
	return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("message %q not found in target %q", req.MessageID, req.TargetID))
}

func (d *Driver) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Message{}, ctx.Err()
	}
	if req.TargetID == "" || req.MessageID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id and message_id must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Message{}, err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Message{}, err
	}

	list := d.messages[req.TargetID]
	for i := range list {
		if list[i].MessageID == req.MessageID {
			if list[i].IsRecalled {
				return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "cannot edit a recalled message")
			}
			list[i].Text = req.Text
			if req.Media != nil {
				list[i].Media = make([]domain.MediaRef, len(req.Media))
				for j, ref := range req.Media {
					list[i].Media[j] = ref.Clone()
				}
			}
			if len(req.Extras) > 0 {
				list[i].Extras = list[i].Extras.Merge(req.Extras)
			}
			list[i].IsEdited = true
			list[i].EditedAt = d.now()
			return cloneMsg(list[i]), nil
		}
	}
	return domain.Message{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("message %q not found in target %q", req.MessageID, req.TargetID))
}

func (d *Driver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if req.SourceTargetID == "" || req.MessageID == "" || len(req.DestinationTargetIDs) == 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "source_target_id, message_id, and destination_target_ids are required")
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return nil, err
	}

	var src *domain.Message
	for i := range d.messages[req.SourceTargetID] {
		if d.messages[req.SourceTargetID][i].MessageID == req.MessageID {
			cp := cloneMsg(d.messages[req.SourceTargetID][i])
			src = &cp
			break
		}
	}
	if src == nil {
		return nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("source message %q not found", req.MessageID))
	}

	now := d.now()
	out := make([]domain.Message, 0, len(req.DestinationTargetIDs))
	for _, dstID := range req.DestinationTargetIDs {
		text := src.Text
		if req.Comment != "" {
			if text != "" {
				text = req.Comment + "\n" + text
			} else {
				text = req.Comment
			}
		}
		fwd := cloneMsg(domain.Message{
			MessageID:  d.nextID("msg"),
			AccountID:  d.cfg.AccountID,
			Platform:   d.desc.Platform,
			TargetID:   dstID,
			TargetKind: domain.TargetKindUser,
			SenderID:   d.cfg.AccountID,
			SenderName: d.cfg.DisplayName,
			Kind:       src.Kind,
			Text:       text,
			Media:      src.Media,
			IsOutgoing: true,
			Timestamp:  now,
			Extras:     req.Extras,
		})
		if tgt, ok := d.targets[dstID]; ok {
			fwd.TargetKind = tgt.Kind
			tgt.LastActivityAt = now
			d.targets[dstID] = tgt
		}
		d.messages[dstID] = append(d.messages[dstID], fwd)
		out = append(out, cloneMsg(fwd))
	}
	return out, nil
}

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListMessagesResult{}, ctx.Err()
	}
	if req.TargetID == "" {
		return provider.ListMessagesResult{}, domain.WrapError(domain.ErrInvalidArgument, "target_id must not be empty")
	}

	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListMessagesResult{}, err
	}

	all := d.messages[req.TargetID]
	start := 0
	end := len(all)
	if req.AfterMessageID != "" {
		for i, m := range all {
			if m.MessageID == req.AfterMessageID {
				start = i + 1
				break
			}
		}
	}
	if req.BeforeMessageID != "" {
		for i, m := range all {
			if m.MessageID == req.BeforeMessageID {
				end = i
				break
			}
		}
	}
	if start > end {
		return provider.ListMessagesResult{}, nil
	}

	filtered := make([]domain.Message, 0, end-start)
	for i := start; i < end; i++ {
		filtered = append(filtered, cloneMsg(all[i]))
	}
	page, next, err := paginate(filtered, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	return provider.ListMessagesResult{Messages: page, NextPageToken: next}, nil
}

func (d *Driver) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if req.TargetID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "target_id must not be empty")
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return err
	}
	if tgt, ok := d.targets[req.TargetID]; ok {
		tgt.UnreadCount = 0
		d.targets[req.TargetID] = tgt
	}
	d.lastRead[req.TargetID] = req.UpToMessageID
	return nil
}
