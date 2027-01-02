package weibopersonal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

func (d *Driver) toEntity(u WebUser, self bool) domain.Entity {
	subj := domain.UserSubject(u.UID)
	if self {
		subj = domain.SelfSubject()
	}
	return domain.Entity{
		Subject:   subj,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Name:      u.ScreenName,
		AvatarURL: u.AvatarURL,
		Bio:       u.Bio,
		Verified:  u.Verified,
		Relation: &domain.RelationFacet{
			IsFollowing: u.Following,
			IsFriend:    u.Following && u.FollowMe,
		},
		UpdatedAt: d.Now(),
		Extras: domain.Extras{
			"weibo.uid":             u.UID,
			"weibo.followers_count": u.FollowersCount,
			"weibo.friends_count":   u.FriendsCount,
			"weibo.statuses_count":  u.StatusesCount,
			"weibo.verified":        u.Verified,
		},
	}
}

func (d *Driver) toPublication(p WebPost) domain.Publication {
	kind := domain.ContentKindPost
	media := make([]domain.MediaRef, 0, len(p.PicURLs))
	for _, u := range p.PicURLs {
		media = append(media, domain.MediaRef{RemoteURL: u, MimeType: "image/jpeg"})
	}
	if len(media) > 0 {
		kind = domain.ContentKindImageGallery
	}
	return domain.Publication{
		Subject:       domain.PublicationSubject(p.ID, ""),
		PublicationID: p.ID,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          kind,
		Status:        domain.PublishStatusPublished,
		RemoteID:      p.ID,
		RemoteURL:     p.RemoteURL,
		AuthorID:      p.AuthorID,
		AuthorName:    p.AuthorName,
		Body:          p.Text,
		Media:         media,
		PublishedAt:   p.CreatedAt,
		CreatedAt:     p.CreatedAt,
		UpdatedAt:     p.CreatedAt,
		Extras: domain.Extras{
			"weibo.like_count":    p.LikesCount,
			"weibo.comment_count": p.CommentsCount,
			"weibo.repost_count":  p.RepostsCount,
			"weibo.mblogid":       p.MblogID,
		},
	}
}

func (d *Driver) toComment(c WebComment) domain.Comment {
	return domain.Comment{
		Subject:         domain.CommentSubject(c.PostID, c.ID),
		CommentID:       c.ID,
		AccountID:       d.Config().AccountID,
		Platform:        Platform,
		Target:          domain.PublicationSubject(c.PostID, ""),
		ParentCommentID: c.ParentCommentID,
		AuthorID:        c.AuthorID,
		AuthorName:      c.AuthorName,
		AuthorAvatarURL: c.AuthorAvatarURL,
		Text:            c.Text,
		LikeCount:       c.LikeCount,
		ReplyCount:      c.ReplyCount,
		CreatedAt:       c.CreatedAt,
	}
}

func (d *Driver) toMessage(m WebDirectMessage, target domain.SubjectRef) domain.Message {
	media := make([]domain.MediaRef, 0, len(m.MediaURLs))
	for _, u := range m.MediaURLs {
		media = append(media, domain.MediaRef{RemoteURL: u})
	}
	kind := domain.MessageKindText
	if m.Text == "" && len(media) > 0 {
		kind = domain.MessageKindImage
	}
	ts := m.CreatedAt
	if ts.IsZero() {
		ts = d.Now()
	}
	return domain.Message{
		Subject:    domain.MessageSubject(target.ID, m.ID),
		MessageID:  m.ID,
		AccountID:  d.Config().AccountID,
		Platform:   Platform,
		Target:     target,
		SenderID:   m.SenderID,
		SenderName: m.SenderName,
		Kind:       kind,
		Text:       m.Text,
		Media:      media,
		IsOutgoing: m.IsOutgoing,
		Timestamp:  ts,
	}
}

// -----------------------------------------------------------------------------
// 1. AuthPort
// -----------------------------------------------------------------------------

func (d *Driver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	method, err := provider.ResolveAuthMethod(d.Descriptor().AuthMethods, req.Method)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if method == domain.AuthMethodTicket {
		ch := domain.AuthChallenge{
			SessionID: "wb-ticket-" + strconv.FormatInt(d.Now().UnixNano(), 10),
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Kind:      domain.AuthStepKindTicket,
			Prompt:    "Submit a logged-in weibo.com Cookie header containing SUB (and recommended SUBP, XSRF-TOKEN)",
			ExpiresAt: d.Now().Add(10 * time.Minute),
		}
		return d.authMgr.StartInteractive(ch), nil
	}

	qr, err := d.tr.GetQRCode(ctx)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	sessionID := "wb-qr-" + strconv.FormatInt(d.Now().UnixNano(), 10)
	d.mu.Lock()
	d.activeQR = qr.QRID
	pollMS := d.cfg.AuthPollIntervalMS
	maxRef := d.cfg.MaxQRRefreshes
	d.mu.Unlock()

	interval, maxRefreshes := providerkit.ParseQRParams(pollMS, maxRef, req.Params)
	initial := domain.AuthChallenge{
		SessionID:    sessionID,
		AccountID:    d.Config().AccountID,
		Method:       domain.AuthMethodQR,
		Kind:         domain.AuthStepKindQRCode,
		Prompt:       "Scan QR code with the Weibo app to sign in",
		QRCodeURL:    qr.ScanURL,
		QRCodePNG:    qr.PNGBytes,
		ChallengeID:  qr.QRID,
		PollInterval: interval,
		ExpiresAt:    qr.ExpiresAt,
	}
	return d.authMgr.StartPolled(initial, providerkit.AuthPollConfig{
		Interval:     interval,
		MaxRefreshes: maxRefreshes,
		PollFunc: func(pCtx context.Context, _ domain.AuthChallenge) (providerkit.AuthPollOutcome, error) {
			d.mu.RLock()
			qrid := d.activeQR
			d.mu.RUnlock()
			st, pollErr := d.tr.CheckQRCode(pCtx, qrid)
			if pollErr != nil {
				if errors.Is(pollErr, domain.ErrRateLimited) || isVisitorRedirect(pollErr.Error()) {
					return providerkit.AuthPollOutcome{
						Challenge: domain.AuthChallenge{
							FallbackMethods: []domain.AuthMethod{domain.AuthMethodTicket},
						},
					}, pollErr
				}
				return providerkit.AuthPollOutcome{}, pollErr
			}
			switch st.Status {
			case "scanned":
				return providerkit.AuthPollOutcome{
					Challenge: domain.AuthChallenge{
						Kind:        domain.AuthStepKindConfirmDevice,
						Prompt:      defaultStr(st.StatusDesc, "QR code scanned; confirm login in the Weibo app"),
						ChallengeID: qrid,
					},
				}, nil
			case "confirmed":
				d.mu.Lock()
				if st.Cookie != "" {
					d.cfg.Cookie = st.Cookie
				}
				if st.UID != "" {
					d.cfg.UID = st.UID
				}
				if st.XSRFToken != "" {
					d.cfg.XSRFToken = st.XSRFToken
				}
				patch := d.sessionPatchLocked()
				d.mu.Unlock()
				if len(patch) > 0 {
					pSaveCtx, cancel := context.WithTimeout(context.WithoutCancel(pCtx), 5*time.Second)
					d.persistSession(pSaveCtx, patch, nil)
					cancel()
				}
				d.stopIMLoop()
				d.resetPollBaseline()
				d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated")
				d.ensureIMLoop()
				return providerkit.AuthPollOutcome{
					Challenge: domain.AuthChallenge{
						Kind:        domain.AuthStepKindCompleted,
						Prompt:      "Weibo QR login completed",
						ChallengeID: qrid,
					},
				}, nil
			case "expired":
				return providerkit.AuthPollOutcome{
					Expired: true,
					Challenge: domain.AuthChallenge{
						ErrorMessage:    defaultStr(st.StatusDesc, "Weibo QR code expired"),
						FallbackMethods: []domain.AuthMethod{domain.AuthMethodTicket},
					},
				}, nil
			default:
				return providerkit.AuthPollOutcome{}, nil
			}
		},
		RefreshFunc: func(rCtx context.Context, cur domain.AuthChallenge) (domain.AuthChallenge, error) {
			nextQR, rerr := d.tr.GetQRCode(rCtx)
			if rerr != nil {
				return domain.AuthChallenge{}, rerr
			}
			d.mu.Lock()
			d.activeQR = nextQR.QRID
			d.mu.Unlock()
			return domain.AuthChallenge{
				SessionID:    cur.SessionID,
				AccountID:    cur.AccountID,
				Method:       domain.AuthMethodQR,
				Kind:         domain.AuthStepKindQRCode,
				Prompt:       "QR code refreshed; scan with the Weibo app to sign in",
				QRCodeURL:    nextQR.ScanURL,
				QRCodePNG:    nextQR.PNGBytes,
				ChallengeID:  nextQR.QRID,
				PollInterval: interval,
				ExpiresAt:    nextQR.ExpiresAt,
			}, nil
		},
	}), nil
}

func (d *Driver) GetAuth(ctx context.Context, sessionID string) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	return d.authMgr.Get(ctx, sessionID)
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	cookie := strings.TrimSpace(sub.Secret)
	uid := ""
	xsrf := ""
	if sub.Fields != nil {
		if cookie == "" {
			cookie = strings.TrimSpace(sub.Fields["cookie"])
		}
		uid = strings.TrimSpace(sub.Fields["uid"])
		xsrf = strings.TrimSpace(sub.Fields["xsrf_token"])
	}
	if cookie == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "cookie secret is required")
	}
	if !hasLoginCookie(cookie) {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, "weibo cookie is missing required SUB field")
	}

	prevSnap := d.tr.SessionSnapshot()
	d.mu.RLock()
	prevCookie := d.cfg.Cookie
	prevUID := d.cfg.UID
	prevXSRF := d.cfg.XSRFToken
	d.mu.RUnlock()
	prevHealth := d.Health(ctx)
	wasOnline := prevHealth.Status == domain.AccountStatusOnline && prevHealth.SessionTier == domain.SessionTierAuthenticated

	d.tr.SetSession(cookie, uid, xsrf)
	u, ok, err := d.tr.CheckSession(ctx)
	if err != nil || !ok {
		if wasOnline || prevSnap.Cookie != "" {
			d.tr.SetSession(prevSnap.Cookie, prevSnap.UID, prevSnap.XSRFToken)
		} else {
			d.tr.ClearSession()
		}
		d.mu.Lock()
		d.cfg.Cookie = prevCookie
		d.cfg.UID = prevUID
		d.cfg.XSRFToken = prevXSRF
		d.mu.Unlock()
		d.SetState(prevHealth.Status, prevHealth.SessionTier, prevHealth.Message)
		if err != nil {
			return domain.AuthChallenge{}, err
		}
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, "weibo session cookie rejected by CheckSession")
	}
	if u.UID != "" {
		uid = u.UID
	}
	snap := d.tr.SessionSnapshot()
	d.mu.Lock()
	d.cfg.Cookie = snap.Cookie
	if uid != "" {
		d.cfg.UID = uid
	} else {
		d.cfg.UID = snap.UID
	}
	d.cfg.XSRFToken = snap.XSRFToken
	patch := d.sessionPatchLocked()
	d.mu.Unlock()
	if len(patch) > 0 {
		d.persistSession(ctx, patch, nil)
	}
	d.stopIMLoop()
	d.resetPollBaseline()
	d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated")
	d.ensureIMLoop()
	ch := domain.AuthChallenge{
		SessionID: sub.SessionID,
		AccountID: d.Config().AccountID,
		Method:    domain.AuthMethodTicket,
		Kind:      domain.AuthStepKindCompleted,
		Prompt:    "Weibo session cookie accepted",
	}
	return d.authMgr.CompletePreempting(ch), nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return nil, err
	}
	return d.authMgr.Watch(ctx, sessionID)
}

func (d *Driver) CancelAuth(_ context.Context, sessionID string) error {
	if err := d.RequireStarted(); err != nil {
		return err
	}
	return d.authMgr.Cancel(sessionID)
}

func (d *Driver) Logout(ctx context.Context) error {
	if err := d.RequireStarted(); err != nil {
		return err
	}
	d.stopIMLoop()
	d.authMgr.Reset()
	d.tr.ClearSession()
	d.resetPollBaseline()
	d.mu.Lock()
	d.cfg.Cookie = ""
	d.cfg.UID = ""
	d.cfg.XSRFToken = ""
	d.activeQR = ""
	d.mu.Unlock()
	d.persistSession(ctx, nil, []string{"cookie", "uid", "xsrf_token"})
	d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "logged out")
	return nil
}

func (d *Driver) SessionState(_ context.Context) (provider.SessionState, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	var patch map[string]any
	if d.tr.HasLoginSession() {
		patch = d.sessionPatchLocked()
	}
	return provider.SessionState{
		Patch:     patch,
		ClearKeys: []string{"cookie", "uid", "xsrf_token"},
	}, nil
}

// -----------------------------------------------------------------------------
// 2. EntityPort
// -----------------------------------------------------------------------------

func (d *Driver) GetEntity(ctx context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Entity{}, err
	}
	switch req.Subject.Kind {
	case domain.SubjectSelf:
		u, _, err := d.tr.CheckSession(ctx)
		if err != nil {
			return domain.Entity{}, err
		}
		return d.toEntity(u, true), nil
	case domain.SubjectUser:
		u, err := d.tr.GetUserProfile(ctx, req.Subject.ID)
		if err != nil {
			return domain.Entity{}, err
		}
		return d.toEntity(u, false), nil
	case domain.SubjectConversation, domain.SubjectRoom:
		convs, err := d.tr.ListConversations(ctx, 50)
		if err != nil {
			return domain.Entity{}, err
		}
		targetRaw := stripGroupPrefix(req.Subject.ID)
		for _, c := range convs {
			if req.Subject.Kind == domain.SubjectRoom && !c.IsGroup {
				continue
			}
			if req.Subject.Kind == domain.SubjectConversation && c.IsGroup {
				continue
			}
			if c.ID != targetRaw && formatGroupTargetID(c.ID) != req.Subject.ID {
				continue
			}
			if c.IsGroup {
				return domain.Entity{
					Subject:   domain.RoomSubject(formatGroupTargetID(c.ID)),
					AccountID: d.Config().AccountID,
					Platform:  Platform,
					Name:      c.Name,
					AvatarURL: c.AvatarURL,
					Room:      &domain.RoomFacet{},
					UpdatedAt: d.Now(),
					Extras: domain.Extras{
						"weibo.is_group":     true,
						"weibo.unread_count": c.UnreadCount,
					},
				}, nil
			}
			return domain.Entity{
				Subject:   domain.ConversationSubject(c.ID),
				AccountID: d.Config().AccountID,
				Platform:  Platform,
				Name:      c.Name,
				AvatarURL: c.AvatarURL,
				Conversation: &domain.ConversationFacet{
					UnreadCount:    int32(c.UnreadCount),
					LastActivityAt: c.LastTime,
				},
				UpdatedAt: d.Now(),
				Extras: domain.Extras{
					"weibo.is_group":     false,
					"weibo.unread_count": c.UnreadCount,
				},
			}, nil
		}
		return domain.Entity{}, domain.WrapError(domain.ErrNotFound, "weibo conversation/room not found")
	default:
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "entity kind not supported by weibo.personal_web")
	}
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	pageSize := int(req.PageSize)
	if pageSize <= 0 {
		pageSize = 30
	}
	switch req.Kind {
	case domain.SubjectSelf:
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
	case domain.SubjectConversation, domain.SubjectRoom:
		convs, err := d.tr.ListConversations(ctx, pageSize)
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		out := make([]domain.Entity, 0, len(convs))
		for _, c := range convs {
			if req.Kind == domain.SubjectRoom && !c.IsGroup {
				continue
			}
			if req.Kind == domain.SubjectConversation && c.IsGroup {
				continue
			}
			ent := domain.Entity{
				AccountID: d.Config().AccountID,
				Platform:  Platform,
				Name:      c.Name,
				AvatarURL: c.AvatarURL,
				UpdatedAt: d.Now(),
				Extras: domain.Extras{
					"weibo.is_group":     c.IsGroup,
					"weibo.unread_count": c.UnreadCount,
				},
			}
			if c.IsGroup {
				ent.Subject = domain.RoomSubject(formatGroupTargetID(c.ID))
				ent.Room = &domain.RoomFacet{}
			} else {
				ent.Subject = domain.ConversationSubject(c.ID)
				ent.Conversation = &domain.ConversationFacet{
					UnreadCount:    int32(c.UnreadCount),
					LastActivityAt: c.LastTime,
				}
			}
			out = append(out, ent)
		}
		return provider.ListEntitiesResult{Entities: out}, nil
	case domain.SubjectUser:
		if strings.TrimSpace(req.Query) != "" {
			users, err := d.tr.SearchUsers(ctx, req.Query)
			if err != nil {
				return provider.ListEntitiesResult{}, err
			}
			out := make([]domain.Entity, 0, len(users))
			for _, u := range users {
				out = append(out, d.toEntity(u, false))
			}
			return provider.ListEntitiesResult{Entities: out}, nil
		}
		page := 1
		if p, err := strconv.Atoi(strings.TrimSpace(req.PageToken)); err == nil && p > 0 {
			page = p
		}
		users, next, err := d.tr.ListFriends(ctx, d.tr.SelfUID(), "following", page)
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		out := make([]domain.Entity, 0, len(users))
		for _, u := range users {
			out = append(out, d.toEntity(u, false))
		}
		return provider.ListEntitiesResult{Entities: out, NextPageToken: next}, nil
	default:
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "entity kind not supported by weibo.personal_web")
	}
}

func (d *Driver) SyncEntities(ctx context.Context, _ provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	counts := make(map[domain.SubjectKind]int32)
	if _, ok, err := d.tr.CheckSession(ctx); err == nil && ok {
		counts[domain.SubjectSelf] = 1
	}
	if users, _, err := d.tr.ListFriends(ctx, d.tr.SelfUID(), "following", 1); err == nil {
		counts[domain.SubjectUser] = int32(len(users))
	}
	if convs, err := d.tr.ListConversations(ctx, 50); err == nil {
		for _, c := range convs {
			if c.IsGroup {
				counts[domain.SubjectRoom]++
			} else {
				counts[domain.SubjectConversation]++
			}
		}
	}
	return provider.SyncEntitiesResult{Counts: counts, SyncedAt: d.Now()}, nil
}

// -----------------------------------------------------------------------------
// 3. RelationPort
// -----------------------------------------------------------------------------

func (d *Driver) ListRelations(ctx context.Context, req provider.ListRelationsRequest) (provider.ListRelationsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListRelationsResult{}, err
	}
	if req.Kind == domain.RelationKindFriendRequest {
		return provider.ListRelationsResult{Edges: []domain.RelationEdge{}}, nil
	}
	page := 1
	if p, err := strconv.Atoi(strings.TrimSpace(req.PageToken)); err == nil && p > 0 {
		page = p
	}
	kind := "following"
	if req.Kind == domain.RelationKindFollower {
		kind = "follower"
	}
	users, next, err := d.tr.ListFriends(ctx, d.tr.SelfUID(), kind, page)
	if err != nil {
		return provider.ListRelationsResult{}, err
	}
	edges := make([]domain.RelationEdge, 0, len(users))
	for _, u := range users {
		if req.Kind == domain.RelationKindFriend && !u.FollowMe {
			continue
		}
		ent := d.toEntity(u, false)
		edges = append(edges, domain.RelationEdge{
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Kind:      req.Kind,
			Target:    ent.Subject,
			State:     "active",
			Entity:    &ent,
			UpdatedAt: d.Now(),
		})
	}
	return provider.ListRelationsResult{Edges: edges, NextPageToken: next}, nil
}

func (d *Driver) ActRelation(ctx context.Context, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ActRelationResult{}, err
	}
	if req.Target.Kind != domain.SubjectUser {
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "weibo.personal_web only supports relation actions on users")
	}
	follow := req.Action == domain.RelationActionFollow
	if req.Action != domain.RelationActionFollow && req.Action != domain.RelationActionUnfollow {
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "relation action not supported by weibo.personal_web")
	}
	if err := d.tr.FollowUser(ctx, req.Target.ID, follow); err != nil {
		return provider.ActRelationResult{}, err
	}
	return provider.ActRelationResult{Handled: true}, nil
}

// -----------------------------------------------------------------------------
// 4. MessagingPort (WebIM 1-on-1 DMs & Group Chats)
// -----------------------------------------------------------------------------

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Message{}, err
	}
	isGroup := req.Target.Kind == domain.SubjectRoom || isGroupTargetID(req.Target.ID)
	rawID := stripGroupPrefix(req.Target.ID)
	if rawID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target id is required")
	}
	mediaFID := ""
	if len(req.Media) > 0 {
		m := req.Media[0]
		mediaFID = strings.TrimSpace(m.ProviderMediaID)
		if mediaFID == "" && len(m.InlineBytes) > 0 {
			up, err := d.tr.UploadImage(ctx, m.Filename, m.MimeType, m.InlineBytes, "message")
			if err != nil {
				return domain.Message{}, err
			}
			mediaFID = up.ID
		}
	}
	sent, err := d.tr.SendDirectMessage(ctx, rawID, isGroup, req.Text, mediaFID)
	if err != nil {
		return domain.Message{}, err
	}
	target := domain.ConversationSubject(rawID)
	if isGroup {
		target = domain.RoomSubject(formatGroupTargetID(rawID))
	}
	return d.toMessage(sent, target), nil
}

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	isGroup := req.Target.Kind == domain.SubjectRoom || isGroupTargetID(req.Target.ID)
	rawID := stripGroupPrefix(req.Target.ID)
	maxID := firstNonEmpty(req.PageToken, req.BeforeMessageID)
	count := int(req.PageSize)
	if count <= 0 {
		count = 20
	}
	msgs, next, err := d.tr.ListDirectMessages(ctx, rawID, isGroup, maxID, count)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	target := domain.ConversationSubject(rawID)
	if isGroup {
		target = domain.RoomSubject(formatGroupTargetID(rawID))
	}
	out := make([]domain.Message, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, d.toMessage(m, target))
	}
	return provider.ListMessagesResult{Messages: out, NextPageToken: next}, nil
}

func (d *Driver) SetConversationState(ctx context.Context, req provider.SetConversationStateRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	if req.Typing != nil {
		return domain.WrapError(domain.ErrUnsupportedCapability, "typing indicators are not supported by weibo.personal_web")
	}
	isGroup := req.Target.Kind == domain.SubjectRoom || isGroupTargetID(req.Target.ID)
	return d.tr.MarkRead(ctx, req.Target.ID, isGroup)
}

// -----------------------------------------------------------------------------
// 5. ContentPort
// -----------------------------------------------------------------------------

func (d *Driver) GetContent(ctx context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	p, err := d.tr.GetPost(ctx, req.Subject.ID)
	if err != nil {
		return domain.Publication{}, err
	}
	if p.IsLongText && p.MblogID != "" {
		if full, lerr := d.tr.GetLongText(ctx, p.MblogID); lerr == nil && full != "" {
			p.Text = full
		}
	}
	return d.toPublication(p), nil
}

func (d *Driver) ListContent(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListContentResult{}, err
	}
	page := 1
	if p, err := strconv.Atoi(strings.TrimSpace(req.PageToken)); err == nil && p > 0 {
		page = p
	}
	var (
		posts []WebPost
		next  string
		err   error
	)
	switch {
	case strings.TrimSpace(req.Query) != "":
		posts, next, err = d.tr.SearchPosts(ctx, req.Query, page)
	case req.Target.Kind == domain.SubjectUser:
		posts, next, err = d.tr.ListUserPosts(ctx, req.Target.ID, page)
	case req.FeedKind == "explore" || req.FeedKind == "hot":
		posts, err = d.tr.ListHotBand(ctx)
	default:
		posts, next, err = d.tr.ListHomeTimeline(ctx, req.PageToken)
	}
	if err != nil {
		return provider.ListContentResult{}, err
	}
	items := make([]domain.Publication, 0, len(posts))
	for _, p := range posts {
		items = append(items, d.toPublication(p))
	}
	return provider.ListContentResult{Items: items, NextPageToken: next}, nil
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	text := strings.TrimSpace(req.Body)
	if text == "" {
		text = strings.TrimSpace(req.Title)
	}
	var picIDs []string
	for _, m := range req.Media {
		if mid := strings.TrimSpace(m.ProviderMediaID); mid != "" {
			picIDs = append(picIDs, mid)
			continue
		}
		if len(m.InlineBytes) > 0 {
			up, err := d.tr.UploadImage(ctx, m.Filename, m.MimeType, m.InlineBytes, "post")
			if err != nil {
				return domain.Publication{}, err
			}
			picIDs = append(picIDs, up.ID)
		}
	}
	visible := 0
	if req.Extras != nil {
		switch v := req.Extras["weibo.visibility"].(type) {
		case int:
			visible = v
		case int64:
			visible = int(v)
		case float64:
			visible = int(v)
		case json.Number:
			if n, err := v.Int64(); err == nil {
				visible = int(n)
			}
		}
	}
	p, err := d.tr.PublishPost(ctx, text, picIDs, visible)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toPublication(p), nil
}

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	count := int(req.PageSize)
	if count <= 0 {
		count = 20
	}
	cmts, next, err := d.tr.ListComments(ctx, req.Target.ID, req.PageToken, count)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	out := make([]domain.Comment, 0, len(cmts))
	for _, c := range cmts {
		out = append(out, d.toComment(c))
	}
	return provider.ListCommentsResult{Comments: out, NextPageToken: next}, nil
}

func (d *Driver) PostComment(ctx context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Comment{}, err
	}
	c, err := d.tr.PostComment(ctx, req.Target.ID, req.ParentCommentID, req.Text)
	if err != nil {
		return domain.Comment{}, err
	}
	return d.toComment(c), nil
}

// -----------------------------------------------------------------------------
// 6. InteractionPort
// -----------------------------------------------------------------------------

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	if req.Subject.Kind != domain.SubjectPublication {
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "reaction target not supported by weibo.personal_web")
	}
	if err := d.tr.SetLike(ctx, req.Subject.ID, req.Active); err != nil {
		return false, err
	}
	return req.Active, nil
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	switch req.Subject.Kind {
	case domain.SubjectPublication:
		return d.tr.DeletePost(ctx, req.Subject.ID)
	case domain.SubjectComment:
		return d.tr.DeleteComment(ctx, req.Subject.ID)
	case domain.SubjectCollection:
		return d.tr.SetFavorite(ctx, req.Subject.ID, false)
	default:
		return domain.WrapError(domain.ErrUnsupportedCapability, "delete target not supported by weibo.personal_web")
	}
}

// -----------------------------------------------------------------------------
// 7. CollectionPort
// -----------------------------------------------------------------------------

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	page := 1
	if p, err := strconv.Atoi(strings.TrimSpace(req.PageToken)); err == nil && p > 0 {
		page = p
	}
	items, next, err := d.tr.ListCollections(ctx, page)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	out := make([]domain.CollectionItem, 0, len(items))
	for _, it := range items {
		src := domain.PublicationSubject(it.PostID, "")
		out = append(out, domain.CollectionItem{
			Subject:   domain.CollectionSubject(it.PostID),
			ItemID:    it.PostID,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Source:    &src,
			Kind:      "bookmark",
			Text:      it.Post.Text,
			URL:       it.Post.RemoteURL,
			CreatedAt: it.CreatedAt,
		})
	}
	return provider.ListCollectionsResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, subject domain.SubjectRef) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	id := strings.TrimSpace(subject.ID)
	if id == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "collection id is required")
	}
	p, err := d.tr.GetPost(ctx, id)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	src := domain.PublicationSubject(p.ID, "")
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(p.ID),
		ItemID:    p.ID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Source:    &src,
		Kind:      "bookmark",
		Text:      p.Text,
		URL:       p.RemoteURL,
		CreatedAt: p.CreatedAt,
	}, nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	if req.Source == nil || req.Source.ID == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "collection source subject is required")
	}
	if err := d.tr.SetFavorite(ctx, req.Source.ID, true); err != nil {
		return domain.CollectionItem{}, err
	}
	src := *req.Source
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(src.ID),
		ItemID:    src.ID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Source:    &src,
		Kind:      "bookmark",
		Title:     req.Title,
		Text:      req.Text,
		CreatedAt: d.Now(),
	}, nil
}

// -----------------------------------------------------------------------------
// 8. MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MediaRef{}, err
	}
	var data []byte
	var err error
	if req.Reader != nil {
		data, err = providerkit.ReadBounded(req.Reader, maxMediaBytes)
		if err != nil {
			return domain.MediaRef{}, err
		}
	} else if len(req.Ref.InlineBytes) > 0 {
		if int64(len(req.Ref.InlineBytes)) > maxMediaBytes {
			return domain.MediaRef{}, domain.WrapError(domain.ErrPayloadTooLarge, "media payload exceeds 20 MiB limit")
		}
		data = req.Ref.InlineBytes
	} else {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "media bytes are required")
	}
	filename := defaultStr(req.Meta.Filename, req.Ref.Filename)
	mimeType := defaultStr(req.Meta.MimeType, req.Ref.MimeType)
	up, err := d.tr.UploadImage(ctx, filename, mimeType, data, req.Purpose)
	if err != nil {
		return domain.MediaRef{}, err
	}
	ref := domain.MediaRef{
		MimeType:  up.MimeType,
		Filename:  filename,
		SizeBytes: up.SizeBytes,
	}
	if up.ID != "" {
		ref.ProviderMediaID = up.ID
		if up.RemoteURL != "" {
			ref.Extras = domain.Extras{"weibo.media_url": up.RemoteURL}
		}
	} else {
		ref.RemoteURL = up.RemoteURL
	}
	return ref, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	targetURL := strings.TrimSpace(ref.RemoteURL)
	if targetURL == "" {
		resolved, err := d.ResolveMediaRef(ctx, ref)
		if err != nil {
			return nil, domain.BlobMeta{}, err
		}
		targetURL = strings.TrimSpace(resolved.RemoteURL)
	}
	return d.tr.DownloadMedia(ctx, targetURL)
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	if ref.RemoteURL == "" && ref.ProviderMediaID != "" {
		if u, ok := ref.Extras.GetString("weibo.media_url"); ok && isValidHTTPURL(u) {
			ref.RemoteURL = u
			ref.ProviderMediaID = ""
		} else if !strings.HasPrefix(ref.ProviderMediaID, "wb-") {
			ref.RemoteURL = "https://wx1.sinaimg.cn/large/" + ref.ProviderMediaID + ".jpg"
			ref.ProviderMediaID = ""
		}
	}
	return ref, nil
}

// -----------------------------------------------------------------------------
// 9. InsightPort
// -----------------------------------------------------------------------------

func (d *Driver) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUser:
		uid := req.Subject.ID
		if req.Subject.Kind == domain.SubjectSelf {
			uid = d.tr.SelfUID()
		}
		u, err := d.tr.GetUserProfile(ctx, uid)
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		return domain.MetricSnapshot{
			Subject:   req.Subject,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Counters: map[string]float64{
				"followers": float64(u.FollowersCount),
				"following": float64(u.FriendsCount),
				"statuses":  float64(u.StatusesCount),
			},
			CapturedAt: d.Now(),
		}, nil
	case domain.SubjectPublication:
		p, err := d.tr.GetPost(ctx, req.Subject.ID)
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		return domain.MetricSnapshot{
			Subject:   req.Subject,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Counters: map[string]float64{
				"likes":    float64(p.LikesCount),
				"comments": float64(p.CommentsCount),
				"reposts":  float64(p.RepostsCount),
			},
			CapturedAt: d.Now(),
		}, nil
	default:
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "metrics target not supported by weibo.personal_web")
	}
}
