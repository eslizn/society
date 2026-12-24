package mock

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// Minimal valid 1x1 transparent PNG used for simulated QR auth challenges.
var sampleQRPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

// -----------------------------------------------------------------------------
// 1. AuthPort
// -----------------------------------------------------------------------------

func (d *Driver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.AuthChallenge{}, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "mock driver is stopped")
	}

	sessionID := d.nextID("auth")
	challengeID := d.nextID("chg")
	now := d.now()

	ch := domain.AuthChallenge{
		SessionID:   sessionID,
		AccountID:   d.cfg.AccountID,
		ChallengeID: challengeID,
		ExpiresAt:   now.Add(5 * time.Minute),
	}

	switch strings.ToLower(strings.TrimSpace(req.Method)) {
	case "", "qr", "qr_code":
		ch.Kind = domain.AuthStepKindQRCode
		ch.Prompt = "Scan the mock QR code or submit any confirmation code"
		ch.QRCodeURL = fmt.Sprintf("https://mock.society.local/auth/qr/%s", sessionID)
		ch.QRCodePNG = slices.Clone(sampleQRPNG)
	case "code", "sms", "sms_code":
		ch.Kind = domain.AuthStepKindSMSCode
		ch.Prompt = "Enter the 6-digit mock verification code"
	case "totp":
		ch.Kind = domain.AuthStepKindTOTP
		ch.Prompt = "Enter the mock TOTP code"
	case "oauth", "oauth2", "oauth_url":
		ch.Kind = domain.AuthStepKindOAuthURL
		ch.Prompt = "Authorize via mock OAuth URL and submit callback code"
		ch.OAuthURL = fmt.Sprintf("https://mock.society.local/oauth/authorize?session=%s", sessionID)
	case "cookie":
		ch.Kind = domain.AuthStepKindCookie
		ch.Prompt = "Provide mock session cookie"
	default:
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported auth method %q", req.Method))
	}

	d.authSessions[sessionID] = &authSession{
		challenge: ch,
		watchers:  make(map[*authWatcher]struct{}),
	}
	return ch, nil
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.AuthChallenge{}, ctx.Err()
	}
	if sub.SessionID == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "session_id must not be empty")
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	sess, ok := d.authSessions[sub.SessionID]
	if !ok {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("auth session %q not found", sub.SessionID))
	}

	var updated domain.AuthChallenge
	if strings.EqualFold(sub.Code, "fail") || strings.EqualFold(sub.Secret, "fail") {
		updated = domain.AuthChallenge{
			SessionID:    sub.SessionID,
			AccountID:    d.cfg.AccountID,
			ChallengeID:  sess.challenge.ChallengeID,
			Kind:         domain.AuthStepKindFailed,
			ErrorMessage: "simulated authentication failure",
		}
	} else {
		d.status = domain.AccountStatusOnline
		d.statusMsg = "online"
		acc := domain.Account{
			AccountID:   d.cfg.AccountID,
			ProviderID:  d.desc.Type,
			Platform:    d.desc.Platform,
			DisplayName: d.cfg.DisplayName,
			Handle:      d.cfg.Handle,
			Status:      domain.AccountStatusOnline,
		}
		updated = domain.AuthChallenge{
			SessionID:   sub.SessionID,
			AccountID:   d.cfg.AccountID,
			ChallengeID: sess.challenge.ChallengeID,
			Kind:        domain.AuthStepKindCompleted,
			Prompt:      "Authentication completed",
			Account:     &acc,
		}
	}

	sess.challenge = updated
	for w := range sess.watchers {
		select {
		case w.ch <- updated:
		default:
		}
		w.close()
	}
	clear(sess.watchers)
	return updated, nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	sess, ok := d.authSessions[sessionID]
	if !ok {
		return nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("auth session %q not found", sessionID))
	}

	ch := make(chan domain.AuthChallenge, 4)
	ch <- sess.challenge
	if sess.challenge.Kind == domain.AuthStepKindCompleted || sess.challenge.Kind == domain.AuthStepKindFailed {
		close(ch)
		return ch, nil
	}

	w := &authWatcher{
		ch:   ch,
		done: make(chan struct{}),
	}
	sess.watchers[w] = struct{}{}

	if ctx != nil {
		go func() {
			select {
			case <-ctx.Done():
				d.mu.Lock()
				if cur, exists := d.authSessions[sessionID]; exists {
					delete(cur.watchers, w)
				}
				w.close()
				d.mu.Unlock()
			case <-w.done:
			}
		}()
	}
	return ch, nil
}

func (d *Driver) Logout(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		return domain.WrapError(domain.ErrAccountNotReady, "mock driver is stopped")
	}
	d.status = domain.AccountStatusLoggedOut
	d.statusMsg = "logged out"
	for _, sess := range d.authSessions {
		for w := range sess.watchers {
			w.close()
		}
		clear(sess.watchers)
	}
	return nil
}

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

// -----------------------------------------------------------------------------
// 3. DirectoryPort
// -----------------------------------------------------------------------------

func (d *Driver) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListTargetsResult{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListTargetsResult{}, err
	}

	q := strings.ToLower(strings.TrimSpace(req.Query))
	out := make([]domain.Target, 0, len(d.targets))
	for _, tgt := range d.targets {
		if req.Kind != "" && tgt.Kind != req.Kind {
			continue
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(tgt.Name), q) &&
				!strings.Contains(strings.ToLower(tgt.Alias), q) &&
				!strings.Contains(strings.ToLower(tgt.TargetID), q) {
				continue
			}
		}
		cp := tgt
		cp.Extras = tgt.Extras.Clone()
		out = append(out, cp)
	}
	slices.SortFunc(out, func(a, b domain.Target) int {
		return strings.Compare(a.TargetID, b.TargetID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListTargetsResult{}, err
	}
	return provider.ListTargetsResult{Targets: page, NextPageToken: next}, nil
}

func (d *Driver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Contact{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Contact{}, err
	}
	c, ok := d.contacts[contactID]
	if !ok {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("contact %q not found", contactID))
	}
	return cloneContact(c), nil
}

func (d *Driver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.SearchContactsResult{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.SearchContactsResult{}, err
	}

	q := strings.ToLower(strings.TrimSpace(req.Query))
	out := make([]domain.Contact, 0, len(d.contacts))
	for _, c := range d.contacts {
		if q != "" {
			if !strings.Contains(strings.ToLower(c.Name), q) &&
				!strings.Contains(strings.ToLower(c.Alias), q) &&
				!strings.Contains(strings.ToLower(c.Handle), q) &&
				!strings.Contains(strings.ToLower(c.ContactID), q) {
				continue
			}
		}
		out = append(out, cloneContact(c))
	}
	slices.SortFunc(out, func(a, b domain.Contact) int {
		return strings.Compare(a.ContactID, b.ContactID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.SearchContactsResult{}, err
	}
	return provider.SearchContactsResult{Contacts: page, NextPageToken: next}, nil
}

func (d *Driver) SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Contact{}, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Contact{}, err
	}
	c, ok := d.contacts[contactID]
	if !ok {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("contact %q not found", contactID))
	}
	c.Alias = alias
	c.UpdatedAt = d.now()
	d.contacts[contactID] = c
	return cloneContact(c), nil
}

func (d *Driver) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.SyncDirectoryResult{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	return provider.SyncDirectoryResult{
		ContactsSynced: int32(len(d.contacts)),
		TargetsSynced:  int32(len(d.targets)),
		SyncedAt:       d.now(),
	}, nil
}

func (d *Driver) HandleFriendship(ctx context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.HandleFriendshipResult{}, ctx.Err()
	}
	if !req.Action.Valid() {
		return provider.HandleFriendshipResult{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid friendship action %q", req.Action))
	}
	if req.ContactID == "" && req.RequestID == "" {
		return provider.HandleFriendshipResult{}, domain.WrapError(domain.ErrInvalidArgument, "contact_id or request_id is required")
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.HandleFriendshipResult{}, err
	}

	cid := req.ContactID
	if cid == "" {
		cid = req.RequestID
	}
	c, exists := d.contacts[cid]
	if !exists {
		c = domain.Contact{
			ContactID: cid,
			AccountID: d.cfg.AccountID,
			Platform:  d.desc.Platform,
			Name:      cid,
		}
	}
	switch req.Action {
	case domain.FriendshipActionAccept, domain.FriendshipActionRequest:
		c.IsFriend = true
	case domain.FriendshipActionReject, domain.FriendshipActionRemove:
		c.IsFriend = false
	}
	c.UpdatedAt = d.now()
	d.contacts[cid] = c
	cp := cloneContact(c)
	return provider.HandleFriendshipResult{Handled: true, Contact: &cp}, nil
}

// -----------------------------------------------------------------------------
// 4. RoomModerationPort
// -----------------------------------------------------------------------------

func (d *Driver) GetRoom(ctx context.Context, roomID string) (domain.Room, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Room{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Room{}, err
	}
	r, ok := d.rooms[roomID]
	if !ok {
		return domain.Room{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", roomID))
	}
	r.Extras = r.Extras.Clone()
	return r, nil
}

func (d *Driver) ListRoomMembers(ctx context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListRoomMembersResult{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	if _, ok := d.rooms[req.RoomID]; !ok {
		return provider.ListRoomMembersResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", req.RoomID))
	}

	members := d.roomMembers[req.RoomID]
	out := make([]domain.RoomMember, 0, len(members))
	for _, m := range members {
		cp := m
		cp.Extras = m.Extras.Clone()
		out = append(out, cp)
	}
	slices.SortFunc(out, func(a, b domain.RoomMember) int {
		return strings.Compare(a.MemberID, b.MemberID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListRoomMembersResult{}, err
	}
	return provider.ListRoomMembersResult{Members: page, NextPageToken: next}, nil
}

func (d *Driver) AddRoomMembers(ctx context.Context, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.RoomMembersMutationResult{}, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	room, ok := d.rooms[req.RoomID]
	if !ok {
		return provider.RoomMembersMutationResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", req.RoomID))
	}
	if d.roomMembers[req.RoomID] == nil {
		d.roomMembers[req.RoomID] = make(map[string]domain.RoomMember)
	}

	var res provider.RoomMembersMutationResult
	now := d.now()
	for _, id := range req.MemberIDs {
		if id == "" || d.roomBanned[req.RoomID][id] {
			res.FailedIDs = append(res.FailedIDs, id)
			continue
		}
		name := id
		if c, exists := d.contacts[id]; exists && c.Name != "" {
			name = c.Name
		}
		d.roomMembers[req.RoomID][id] = domain.RoomMember{
			MemberID: id,
			RoomID:   req.RoomID,
			Name:     name,
			Role:     "member",
			JoinedAt: now,
		}
		res.SucceededIDs = append(res.SucceededIDs, id)
	}
	room.MemberCount = int32(len(d.roomMembers[req.RoomID]))
	d.rooms[req.RoomID] = room
	if tgt, ok := d.targets[req.RoomID]; ok {
		tgt.MemberCount = room.MemberCount
		d.targets[req.RoomID] = tgt
	}
	return res, nil
}

func (d *Driver) RemoveRoomMembers(ctx context.Context, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.RoomMembersMutationResult{}, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.RoomMembersMutationResult{}, err
	}
	room, ok := d.rooms[req.RoomID]
	if !ok {
		return provider.RoomMembersMutationResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", req.RoomID))
	}

	var res provider.RoomMembersMutationResult
	members := d.roomMembers[req.RoomID]
	for _, id := range req.MemberIDs {
		if _, exists := members[id]; !exists {
			res.FailedIDs = append(res.FailedIDs, id)
			continue
		}
		delete(members, id)
		res.SucceededIDs = append(res.SucceededIDs, id)
	}
	room.MemberCount = int32(len(members))
	d.rooms[req.RoomID] = room
	if tgt, ok := d.targets[req.RoomID]; ok {
		tgt.MemberCount = room.MemberCount
		d.targets[req.RoomID] = tgt
	}
	return res, nil
}

func (d *Driver) SetRoomTopic(ctx context.Context, roomID, topic string) (domain.Room, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Room{}, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Room{}, err
	}
	room, ok := d.rooms[roomID]
	if !ok {
		return domain.Room{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", roomID))
	}
	room.Topic = topic
	d.rooms[roomID] = room
	if tgt, ok := d.targets[roomID]; ok {
		tgt.Name = topic
		d.targets[roomID] = tgt
	}
	room.Extras = room.Extras.Clone()
	return room, nil
}

func (d *Driver) SetRoomAnnounce(ctx context.Context, roomID, announcement string) (domain.Room, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Room{}, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Room{}, err
	}
	room, ok := d.rooms[roomID]
	if !ok {
		return domain.Room{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", roomID))
	}
	room.Announcement = announcement
	d.rooms[roomID] = room
	room.Extras = room.Extras.Clone()
	return room, nil
}

func (d *Driver) RestrictMember(ctx context.Context, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.RestrictMemberResult{}, ctx.Err()
	}
	if !req.Restriction.Valid() {
		return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid restriction %q", req.Restriction))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.RestrictMemberResult{}, err
	}
	room, ok := d.rooms[req.RoomID]
	if !ok {
		return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("room %q not found", req.RoomID))
	}
	if d.roomBanned[req.RoomID] == nil {
		d.roomBanned[req.RoomID] = make(map[string]bool)
	}

	members := d.roomMembers[req.RoomID]
	var expiresAt time.Time
	if req.Duration > 0 {
		expiresAt = d.now().Add(req.Duration)
	}

	switch req.Restriction {
	case domain.MemberRestrictionKindMute:
		m, exists := members[req.MemberID]
		if !exists {
			return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("member %q not in room %q", req.MemberID, req.RoomID))
		}
		m.Muted = true
		members[req.MemberID] = m
	case domain.MemberRestrictionKindUnmute:
		m, exists := members[req.MemberID]
		if !exists {
			return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("member %q not in room %q", req.MemberID, req.RoomID))
		}
		m.Muted = false
		members[req.MemberID] = m
	case domain.MemberRestrictionKindKick:
		if _, exists := members[req.MemberID]; !exists {
			return provider.RestrictMemberResult{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("member %q not in room %q", req.MemberID, req.RoomID))
		}
		delete(members, req.MemberID)
		room.MemberCount = int32(len(members))
		d.rooms[req.RoomID] = room
	case domain.MemberRestrictionKindBan:
		delete(members, req.MemberID)
		d.roomBanned[req.RoomID][req.MemberID] = true
		room.MemberCount = int32(len(members))
		d.rooms[req.RoomID] = room
	case domain.MemberRestrictionKindUnban:
		delete(d.roomBanned[req.RoomID], req.MemberID)
	}
	return provider.RestrictMemberResult{Applied: true, ExpiresAt: expiresAt}, nil
}

func (d *Driver) PinMessage(ctx context.Context, req provider.PinMessageRequest) (bool, error) {
	if ctx != nil && ctx.Err() != nil {
		return false, ctx.Err()
	}
	if req.TargetID == "" || req.MessageID == "" {
		return false, domain.WrapError(domain.ErrInvalidArgument, "target_id and message_id must not be empty")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return false, err
	}
	found := false
	for _, m := range d.messages[req.TargetID] {
		if m.MessageID == req.MessageID {
			found = true
			break
		}
	}
	if !found {
		return false, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("message %q not found in target %q", req.MessageID, req.TargetID))
	}
	key := pinKey{targetID: req.TargetID, messageID: req.MessageID}
	if req.Pinned {
		d.pinnedMsgs[key] = true
	} else {
		delete(d.pinnedMsgs, key)
	}
	return req.Pinned, nil
}

// -----------------------------------------------------------------------------
// 5. PublishingPort
// -----------------------------------------------------------------------------

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Publication{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Publication{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Publication{}, err
	}

	now := d.now()
	kind := req.Kind
	if kind == domain.ContentKindUnspecified {
		kind = domain.ContentKindPost
	}
	pubID := d.nextID("pub")
	remoteID := "mock-" + pubID
	pub := clonePub(domain.Publication{
		PublicationID: pubID,
		DraftID:       req.DraftID,
		AccountID:     d.cfg.AccountID,
		Platform:      d.desc.Platform,
		Kind:          kind,
		Status:        domain.PublishStatusPublished,
		RemoteID:      remoteID,
		RemoteURL:     fmt.Sprintf("https://mock.society.local/posts/%s", remoteID),
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		Cover:         req.Cover,
		Tags:          req.Tags,
		PublishedAt:   now,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        req.Extras,
	})
	d.publications[pubID] = pub
	return clonePub(pub), nil
}

func (d *Driver) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.ContentDraft{}, ctx.Err()
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.ContentDraft{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.ContentDraft{}, err
	}

	now := d.now()
	draftID := req.DraftID
	createdAt := now
	if draftID == "" {
		draftID = d.nextID("draft")
	} else if existing, ok := d.drafts[draftID]; ok {
		createdAt = existing.CreatedAt
	}
	kind := req.Kind
	if kind == domain.ContentKindUnspecified {
		kind = domain.ContentKindPost
	}

	draft := cloneDraftVal(domain.ContentDraft{
		DraftID:    draftID,
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		Kind:       kind,
		Title:      req.Title,
		Body:       req.Body,
		Media:      req.Media,
		Cover:      req.Cover,
		Tags:       req.Tags,
		Visibility: req.Visibility,
		Location:   req.Location,
		CreatedAt:  createdAt,
		UpdatedAt:  now,
		Extras:     req.Extras,
	})
	d.drafts[draftID] = draft
	return cloneDraftVal(draft), nil
}

func (d *Driver) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Publication{}, ctx.Err()
	}
	if req.ScheduledAt.IsZero() {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "scheduled_at must not be zero")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Publication{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Publication{}, err
	}

	now := d.now()
	kind := req.Kind
	if kind == domain.ContentKindUnspecified {
		kind = domain.ContentKindPost
	}
	pubID := d.nextID("pub")
	pub := clonePub(domain.Publication{
		PublicationID: pubID,
		DraftID:       req.DraftID,
		AccountID:     d.cfg.AccountID,
		Platform:      d.desc.Platform,
		Kind:          kind,
		Status:        domain.PublishStatusScheduled,
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		Cover:         req.Cover,
		Tags:          req.Tags,
		ScheduledAt:   req.ScheduledAt,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        req.Extras,
	})
	d.publications[pubID] = pub
	return clonePub(pub), nil
}

func (d *Driver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Publication{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Publication{}, err
	}
	pub, ok := d.publications[publicationID]
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("publication %q not found", publicationID))
	}
	return clonePub(pub), nil
}

func (d *Driver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if req.PublicationID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "publication_id must not be empty")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return err
	}
	pub, ok := d.publications[req.PublicationID]
	if !ok {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("publication %q not found", req.PublicationID))
	}
	pub.Status = domain.PublishStatusDeleted
	pub.UpdatedAt = d.now()
	d.publications[req.PublicationID] = pub
	return nil
}

// -----------------------------------------------------------------------------
// 6. EngagementPort
// -----------------------------------------------------------------------------

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.ListCommentsResult{}, ctx.Err()
	}
	if req.ContentID == "" {
		return provider.ListCommentsResult{}, domain.WrapError(domain.ErrInvalidArgument, "content_id must not be empty")
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return provider.ListCommentsResult{}, err
	}

	var out []domain.Comment
	for _, c := range d.comments {
		if c.ContentID != req.ContentID {
			continue
		}
		if req.ParentCommentID != "" && c.ParentCommentID != req.ParentCommentID {
			continue
		}
		out = append(out, cloneCmt(c))
	}
	slices.SortFunc(out, func(a, b domain.Comment) int {
		if cmp := a.CreatedAt.Compare(b.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.CommentID, b.CommentID)
	})
	page, next, err := paginate(out, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	return provider.ListCommentsResult{Comments: page, NextPageToken: next}, nil
}

func (d *Driver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Comment{}, ctx.Err()
	}
	if req.ContentID == "" || req.Text == "" {
		return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, "content_id and text must not be empty")
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.Comment{}, err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Comment{}, err
	}
	if req.ParentCommentID != "" {
		parent, ok := d.comments[req.ParentCommentID]
		if !ok {
			return domain.Comment{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("parent comment %q not found", req.ParentCommentID))
		}
		parent.ReplyCount++
		d.comments[req.ParentCommentID] = parent
	}

	c := cloneCmt(domain.Comment{
		CommentID:       d.nextID("cmt"),
		AccountID:       d.cfg.AccountID,
		Platform:        d.desc.Platform,
		ContentID:       req.ContentID,
		ParentCommentID: req.ParentCommentID,
		AuthorID:        d.cfg.AccountID,
		AuthorName:      d.cfg.DisplayName,
		Text:            req.Text,
		Media:           req.Media,
		CreatedAt:       d.now(),
		Extras:          req.Extras,
	})
	d.comments[c.CommentID] = c
	return cloneCmt(c), nil
}

func (d *Driver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if req.CommentID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "comment_id must not be empty")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return err
	}
	if _, ok := d.comments[req.CommentID]; !ok {
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("comment %q not found", req.CommentID))
	}
	delete(d.comments, req.CommentID)
	return nil
}

func (d *Driver) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Comment{}, ctx.Err()
	}
	if req.CommentID == "" {
		return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, "comment_id must not be empty")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.Comment{}, err
	}
	c, ok := d.comments[req.CommentID]
	if !ok {
		return domain.Comment{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("comment %q not found", req.CommentID))
	}
	c.Pinned = req.Pinned
	d.comments[req.CommentID] = c
	return cloneCmt(c), nil
}

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if ctx != nil && ctx.Err() != nil {
		return false, ctx.Err()
	}
	if req.SubjectID == "" || req.Reaction == "" {
		return false, domain.WrapError(domain.ErrInvalidArgument, "subject_id and reaction must not be empty")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOnlineLocked(); err != nil {
		return false, err
	}
	kind := req.SubjectKind
	if kind == "" {
		kind = "message"
	}
	key := reactionKey{subjectKind: kind, subjectID: req.SubjectID, reaction: req.Reaction}
	prev := d.reactions[key]
	if req.Active {
		d.reactions[key] = true
	} else {
		delete(d.reactions, key)
	}
	if kind == "comment" && prev != req.Active {
		if c, ok := d.comments[req.SubjectID]; ok {
			if req.Active {
				c.LikeCount++
			} else if c.LikeCount > 0 {
				c.LikeCount--
			}
			d.comments[req.SubjectID] = c
		}
	}
	return req.Active, nil
}

// -----------------------------------------------------------------------------
// 7. MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.MediaRef{}, ctx.Err()
	}
	if err := req.Ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.MediaRef{}, err
	}

	d.mu.Lock()
	if err := d.requireOnlineLocked(); err != nil {
		d.mu.Unlock()
		return domain.MediaRef{}, err
	}
	d.mu.Unlock()

	var data []byte
	meta := domain.BlobMeta{
		MimeType:  req.Ref.MimeType,
		Filename:  req.Ref.Filename,
		AccountID: d.cfg.AccountID,
		CreatedAt: d.now(),
	}

	switch req.Ref.State() {
	case domain.MediaRefStateInline:
		data = slices.Clone(req.Ref.InlineBytes)
	case domain.MediaRefStateBlob:
		d.mu.RLock()
		it, ok := d.media[req.Ref.BlobSHA256]
		d.mu.RUnlock()
		if ok {
			data = slices.Clone(it.data)
			meta = it.meta
		} else if d.host.ResolveBlob != nil {
			resolvedData, resolvedMeta, err := d.host.ResolveBlob(ctx, req.Ref.BlobSHA256)
			if err != nil {
				return domain.MediaRef{}, err
			}
			data = resolvedData
			meta = resolvedMeta
		} else {
			return domain.MediaRef{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("blob %q not found", req.Ref.BlobSHA256))
		}
	case domain.MediaRefStateRemoteURL:
		data = []byte("remote:" + req.Ref.RemoteURL)
		if meta.MimeType == "" {
			meta.MimeType = "application/octet-stream"
		}
	}

	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	meta.BlobSHA256 = digest
	meta.SizeBytes = int64(len(data))

	if d.host.StoreBlob != nil {
		if stored, err := d.host.StoreBlob(ctx, meta, data); err == nil {
			meta = stored
		}
	}

	d.mu.Lock()
	mediaID := d.nextID("media")
	d.media[digest] = mediaItem{meta: meta, data: data}
	d.mu.Unlock()

	extras := req.Ref.Extras.Merge(req.Extras)
	if extras == nil {
		extras = make(domain.Extras)
	}
	extras["mock.media_id"] = mediaID
	if req.Purpose != "" {
		extras["mock.purpose"] = req.Purpose
	}

	return domain.MediaRef{
		BlobSHA256: digest,
		MimeType:   meta.MimeType,
		Filename:   meta.Filename,
		SizeBytes:  meta.SizeBytes,
		Width:      req.Ref.Width,
		Height:     req.Ref.Height,
		DurationMs: req.Ref.DurationMs,
		Extras:     extras,
	}, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, domain.BlobMeta{}, ctx.Err()
	}
	if err := ref.Validate(); err != nil {
		return nil, domain.BlobMeta{}, err
	}

	d.mu.RLock()
	if err := d.requireOnlineLocked(); err != nil {
		d.mu.RUnlock()
		return nil, domain.BlobMeta{}, err
	}
	switch ref.State() {
	case domain.MediaRefStateBlob:
		it, ok := d.media[strings.ToLower(ref.BlobSHA256)]
		d.mu.RUnlock()
		if ok {
			return io.NopCloser(bytes.NewReader(it.data)), it.meta, nil
		}
		if d.host.ResolveBlob != nil {
			data, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
			if err != nil {
				return nil, domain.BlobMeta{}, err
			}
			return io.NopCloser(bytes.NewReader(data)), meta, nil
		}
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("media blob %q not found", ref.BlobSHA256))
	case domain.MediaRefStateInline:
		d.mu.RUnlock()
		sum := sha256.Sum256(ref.InlineBytes)
		meta := domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			MimeType:   ref.MimeType,
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
			AccountID:  d.cfg.AccountID,
			CreatedAt:  d.now(),
		}
		return io.NopCloser(bytes.NewReader(slices.Clone(ref.InlineBytes))), meta, nil
	case domain.MediaRefStateRemoteURL:
		d.mu.RUnlock()
		data := []byte("remote:" + ref.RemoteURL)
		sum := sha256.Sum256(data)
		meta := domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			MimeType:   ref.MimeType,
			Filename:   ref.Filename,
			SizeBytes:  int64(len(data)),
			AccountID:  d.cfg.AccountID,
			CreatedAt:  d.now(),
		}
		return io.NopCloser(bytes.NewReader(data)), meta, nil
	default:
		d.mu.RUnlock()
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "empty media_ref")
	}
}

func (d *Driver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.MediaRef{}, ctx.Err()
	}
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}

	d.mu.RLock()
	if err := d.requireOnlineLocked(); err != nil {
		d.mu.RUnlock()
		return domain.MediaRef{}, err
	}
	if ref.State() == domain.MediaRefStateBlob {
		it, ok := d.media[strings.ToLower(ref.BlobSHA256)]
		d.mu.RUnlock()
		if ok {
			out := ref.Clone()
			out.BlobSHA256 = it.meta.BlobSHA256
			out.SizeBytes = it.meta.SizeBytes
			if out.MimeType == "" {
				out.MimeType = it.meta.MimeType
			}
			if out.Filename == "" {
				out.Filename = it.meta.Filename
			}
			return out, nil
		}
		if d.host.ResolveBlob != nil {
			_, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
			if err != nil {
				return domain.MediaRef{}, err
			}
			out := ref.Clone()
			out.SizeBytes = meta.SizeBytes
			if out.MimeType == "" {
				out.MimeType = meta.MimeType
			}
			if out.Filename == "" {
				out.Filename = meta.Filename
			}
			return out, nil
		}
		return domain.MediaRef{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("media blob %q not found", ref.BlobSHA256))
	}
	d.mu.RUnlock()
	return ref.Clone(), nil
}

// -----------------------------------------------------------------------------
// 8. AnalyticsPort
// -----------------------------------------------------------------------------

func (d *Driver) GetAccountMetrics(ctx context.Context, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.MetricSnapshot{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.MetricSnapshot{}, err
	}

	var totalMessages float64
	for _, list := range d.messages {
		totalMessages += float64(len(list))
	}
	allCounters := map[string]float64{
		"messages_total":     totalMessages,
		"targets_total":      float64(len(d.targets)),
		"contacts_total":     float64(len(d.contacts)),
		"publications_total": float64(len(d.publications)),
		"comments_total":     float64(len(d.comments)),
		"followers_total":    100 + float64(len(d.contacts)),
	}
	counters := filterCounters(allCounters, req.MetricNames)
	now := d.now()
	series := make([]domain.MetricSeries, 0, len(counters))
	keys := make([]string, 0, len(counters))
	for k := range counters {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		series = append(series, domain.MetricSeries{
			Name: k,
			Unit: "count",
			Points: []domain.MetricPoint{
				{Timestamp: now, Value: counters[k]},
			},
		})
	}
	return domain.MetricSnapshot{
		SubjectID:  d.cfg.AccountID,
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		CapturedAt: now,
		Counters:   counters,
		Series:     series,
	}, nil
}

func (d *Driver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.MetricSnapshot{}, ctx.Err()
	}
	if req.ContentID == "" {
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrInvalidArgument, "content_id must not be empty")
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.MetricSnapshot{}, err
	}

	var commentsCount float64
	for _, c := range d.comments {
		if c.ContentID == req.ContentID {
			commentsCount++
		}
	}
	var reactionsCount float64
	for rk, active := range d.reactions {
		if active && rk.subjectID == req.ContentID {
			reactionsCount++
		}
	}
	allCounters := map[string]float64{
		"impressions": 250,
		"views":       120,
		"comments":    commentsCount,
		"reactions":   reactionsCount,
	}
	counters := filterCounters(allCounters, req.MetricNames)
	now := d.now()
	return domain.MetricSnapshot{
		SubjectID:  req.ContentID,
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		CapturedAt: now,
		Counters:   counters,
		Series: []domain.MetricSeries{
			{
				Name: "views",
				Unit: "count",
				Points: []domain.MetricPoint{
					{Timestamp: now, Value: allCounters["views"]},
				},
			},
		},
	}, nil
}

func filterCounters(all map[string]float64, names []string) map[string]float64 {
	if len(names) == 0 {
		out := make(map[string]float64, len(all))
		for k, v := range all {
			out[k] = v
		}
		return out
	}
	out := make(map[string]float64, len(names))
	for _, n := range names {
		if v, ok := all[n]; ok {
			out[n] = v
		}
	}
	return out
}

// -----------------------------------------------------------------------------
// 9. WebhookInboundPort
// -----------------------------------------------------------------------------

func (d *Driver) WebhookSpec() provider.WebhookSpec {
	return provider.WebhookSpec{
		Methods:       []string{http.MethodGet, http.MethodPost},
		VerifyHeader:  "X-Mock-Signature",
		MaxBodyBytes:  1 << 20,
		AcceptSubpath: false,
	}
}

type mockWebhookPayload struct {
	TargetID   string             `json:"target_id"`
	SenderID   string             `json:"sender_id"`
	SenderName string             `json:"sender_name"`
	Text       string             `json:"text"`
	Kind       domain.MessageKind `json:"kind"`
	TraceID    string             `json:"trace_id"`
}

func (d *Driver) HandleWebhook(ctx context.Context, req provider.WebhookRequest) (provider.WebhookResponse, error) {
	if ctx != nil && ctx.Err() != nil {
		return provider.WebhookResponse{}, ctx.Err()
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		return provider.WebhookResponse{}, domain.WrapError(domain.ErrAccountNotReady, "mock driver is stopped")
	}

	// Verify signature header when webhook_secret is configured.
	if d.webhookSecret != "" {
		got := ""
		if req.Headers != nil {
			got = req.Headers.Get("X-Mock-Signature")
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(d.webhookSecret)) != 1 {
			return provider.WebhookResponse{
				StatusCode:  http.StatusUnauthorized,
				ContentType: "application/json",
				Body:        []byte(`{"error":"invalid webhook signature"}`),
			}, domain.WrapError(domain.ErrPermissionDenied, "invalid X-Mock-Signature header")
		}
	}

	if strings.EqualFold(req.Method, http.MethodGet) {
		challenge := ""
		if vals := req.Query["challenge"]; len(vals) > 0 {
			challenge = vals[0]
		}
		return provider.WebhookResponse{
			StatusCode:  http.StatusOK,
			ContentType: "text/plain; charset=utf-8",
			Body:        []byte(challenge),
		}, nil
	}

	var payload mockWebhookPayload
	if len(req.Body) > 0 {
		if err := json.Unmarshal(req.Body, &payload); err != nil {
			payload.Text = string(req.Body)
		}
	}
	if payload.TargetID == "" {
		payload.TargetID = "target-alice"
	}
	if payload.SenderID == "" {
		payload.SenderID = "webhook-sender"
	}
	if payload.SenderName == "" {
		payload.SenderName = payload.SenderID
	}
	if payload.Kind == domain.MessageKindUnspecified {
		payload.Kind = domain.MessageKindText
	}

	now := d.now()
	tgt, ok := d.targets[payload.TargetID]
	if !ok {
		tgt = domain.Target{
			TargetID:  payload.TargetID,
			AccountID: d.cfg.AccountID,
			Platform:  d.desc.Platform,
			Kind:      domain.TargetKindUser,
			Name:      payload.SenderName,
		}
	}
	tgt.UnreadCount++
	tgt.LastActivityAt = now
	d.targets[payload.TargetID] = tgt

	var extras domain.Extras
	if payload.TraceID != "" {
		extras = domain.Extras{"mock.trace_id": payload.TraceID}
	}
	msg := domain.Message{
		MessageID:  d.nextID("msg"),
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		TargetID:   payload.TargetID,
		TargetKind: tgt.Kind,
		SenderID:   payload.SenderID,
		SenderName: payload.SenderName,
		Kind:       payload.Kind,
		Text:       payload.Text,
		IsOutgoing: false,
		Timestamp:  now,
		Extras:     extras,
	}
	d.messages[payload.TargetID] = append(d.messages[payload.TargetID], msg)

	msgCopy := cloneMsg(msg)
	d.emitEventLocked(domain.EventEnvelope{
		Topic:    "event.inbound.message",
		TargetID: payload.TargetID,
		Message:  &msgCopy,
		Extras:   extras.Clone(),
	})

	respBody, _ := json.Marshal(map[string]any{
		"ok":         true,
		"message_id": msg.MessageID,
	})
	return provider.WebhookResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        respBody,
	}, nil
}
