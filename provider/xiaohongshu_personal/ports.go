package xiaohongshupersonal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 1. AuthPort
// -----------------------------------------------------------------------------

func (d *Driver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	switch strings.ToLower(strings.TrimSpace(req.Method)) {
	case "cookie":
		ch := domain.AuthChallenge{
			SessionID: "xhs-cookie-" + strconv.FormatInt(d.Now().UnixNano(), 10),
			AccountID: d.Config().AccountID,
			Kind:      domain.AuthStepKindCookie,
			Prompt:    "Submit a logged-in Xiaohongshu Cookie header (or fields[cookie]/fields[web_session])",
			ExpiresAt: d.Now().Add(10 * time.Minute),
		}
		d.authHub.Publish(ch)
		return ch, nil
	case "code", "sms":
		phone := ""
		if req.Params != nil {
			if p, ok := req.Params["phone"].(string); ok {
				phone = p
			}
		}
		if phone != "" {
			if err := d.transport.SendSMSCode(ctx, phone); err != nil {
				return domain.AuthChallenge{}, err
			}
		}
		ch := domain.AuthChallenge{
			SessionID:   "xhs-sms-" + strconv.FormatInt(d.Now().UnixNano(), 10),
			AccountID:   d.Config().AccountID,
			Kind:        domain.AuthStepKindSMSCode,
			Prompt:      "Enter the SMS verification code sent to your phone",
			ChallengeID: phone,
			ExpiresAt:   d.Now().Add(5 * time.Minute),
		}
		d.authHub.Publish(ch)
		return ch, nil
	default:
		qr, err := d.transport.CreateQRCode(ctx)
		if err != nil {
			return domain.AuthChallenge{}, err
		}
		ch := domain.AuthChallenge{
			SessionID:   qr.QRID,
			AccountID:   d.Config().AccountID,
			Kind:        domain.AuthStepKindQRCode,
			Prompt:      "Scan the QR code with the Xiaohongshu app to sign in",
			QRCodeURL:   qr.URL,
			ChallengeID: qr.Code,
			ExpiresAt:   qr.ExpiresAt,
		}
		d.mu.Lock()
		d.qrID = qr.QRID
		d.qrCode = qr.Code
		d.mu.Unlock()
		d.authHub.Publish(ch)
		return ch, nil
	}
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	if sub.Kind == domain.AuthStepKindSMSCode {
		phone := sub.ChallengeID
		if sub.Fields != nil && sub.Fields["phone"] != "" {
			phone = sub.Fields["phone"]
		}
		prof, err := d.transport.LoginSMSCode(ctx, phone, sub.Code)
		if err != nil {
			return domain.AuthChallenge{}, err
		}
		d.mu.Lock()
		d.authed = true
		d.selfID = prof.UserID
		d.mu.Unlock()
		d.refreshTier("authenticated")
		ch := domain.AuthChallenge{SessionID: sub.SessionID, AccountID: d.Config().AccountID, Kind: domain.AuthStepKindCompleted}
		d.authHub.Publish(ch)
		return ch, nil
	}

	hasCookieFields := sub.Fields != nil && (strings.TrimSpace(sub.Fields["cookie"]) != "" || strings.TrimSpace(sub.Fields["web_session"]) != "")
	if sub.Kind != domain.AuthStepKindQRCode && (sub.Kind == domain.AuthStepKindCookie || strings.TrimSpace(sub.Secret) != "" || hasCookieFields) {
		cookie := strings.TrimSpace(sub.Secret)
		if cookie == "" && sub.Fields != nil {
			cookie = strings.TrimSpace(sub.Fields["cookie"])
		}
		creds := Credentials{Cookie: cookie}
		if sub.Fields != nil {
			creds.WebSession = strings.TrimSpace(sub.Fields["web_session"])
			creds.A1 = strings.TrimSpace(sub.Fields["a1"])
			creds.B1 = strings.TrimSpace(sub.Fields["b1"])
		}
		if creds.Cookie == "" && creds.WebSession == "" {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "cookie or web_session is required")
		}
		if err := d.transport.SetCredentials(ctx, creds); err != nil {
			return domain.AuthChallenge{}, err
		}
		d.mu.Lock()
		if creds.Cookie != "" {
			d.xhsCfg.Cookie = creds.Cookie
		}
		if creds.WebSession != "" {
			d.xhsCfg.WebSession = creds.WebSession
		}
		if creds.A1 != "" {
			d.xhsCfg.A1 = creds.A1
		}
		if creds.B1 != "" {
			d.xhsCfg.B1 = creds.B1
		}
		d.selfID = ""
		d.authed = true
		d.mu.Unlock()
		d.refreshTier("authenticated")
		if st, err := d.SessionState(ctx); err == nil && len(st.Patch) > 0 {
			d.persistSession(ctx, st.Patch, nil)
		}
		ch := domain.AuthChallenge{
			SessionID: sub.SessionID,
			AccountID: d.Config().AccountID,
			Kind:      domain.AuthStepKindCompleted,
			Prompt:    "Xiaohongshu session credentials accepted",
		}
		d.authHub.Publish(ch)
		return ch, nil
	}

	qrID := sub.SessionID
	code := sub.ChallengeID
	d.mu.RLock()
	if qrID == "" {
		qrID = d.qrID
	}
	if code == "" {
		code = d.qrCode
	}
	d.mu.RUnlock()
	st, err := d.transport.CheckQRCode(ctx, qrID, code)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	kind := domain.AuthStepKindQRCode
	switch st.CodeStatus {
	case 2:
		kind = domain.AuthStepKindCompleted
	case 3:
		kind = domain.AuthStepKindFailed
	}
	ch := domain.AuthChallenge{
		SessionID:   qrID,
		AccountID:   d.Config().AccountID,
		Kind:        kind,
		ChallengeID: code,
	}
	if st.CodeStatus == 2 {
		d.mu.Lock()
		d.authed = true
		if st.UserID != "" {
			d.selfID = st.UserID
		}
		if st.Cookie != "" {
			d.xhsCfg.Cookie = st.Cookie
		}
		if st.WebSession != "" {
			d.xhsCfg.WebSession = st.WebSession
		}
		d.mu.Unlock()
		d.refreshTier("authenticated")
		if ss, err := d.SessionState(ctx); err == nil && len(ss.Patch) > 0 {
			d.persistSession(ctx, ss.Patch, nil)
		}
	}
	d.authHub.Publish(ch)
	return ch, nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return nil, err
	}
	return d.authHub.Watch(ctx, sessionID, d.Config().AccountID)
}

func (d *Driver) Logout(ctx context.Context) error {
	if err := d.RequireStarted(); err != nil {
		return err
	}
	if err := d.transport.Logout(ctx); err != nil {
		return err
	}
	d.mu.Lock()
	d.authed = false
	d.selfID = ""
	d.xhsCfg.Cookie = ""
	d.xhsCfg.WebSession = ""
	d.mu.Unlock()
	d.persistSession(ctx, nil, []string{"cookie", "web_session"})
	d.refreshTier("")
	return nil
}

func (d *Driver) SessionState(_ context.Context) (provider.SessionState, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	patch := make(map[string]any)
	if d.authed {
		if d.xhsCfg.Cookie != "" {
			patch["cookie"] = d.xhsCfg.Cookie
		} else if d.xhsCfg.WebSession != "" {
			patch["web_session"] = d.xhsCfg.WebSession
		}
	}
	return provider.SessionState{
		Patch:     patch,
		ClearKeys: []string{"cookie", "web_session"},
	}, nil
}

// -----------------------------------------------------------------------------
// 2. EntityPort
// -----------------------------------------------------------------------------

func (d *Driver) toEntity(u UserProfile, self bool) domain.Entity {
	subj := domain.UserSubject(u.UserID)
	if self {
		subj = domain.SelfSubject()
	}
	return domain.Entity{
		Subject:   subj,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Handle:    u.RedID,
		Name:      u.Nickname,
		AvatarURL: u.AvatarURL,
		Bio:       u.Desc,
		Relation:  &domain.RelationFacet{IsFollowing: u.IsFollowing},
		UpdatedAt: d.Now(),
		Extras: domain.Extras{
			"xiaohongshu.user_id":         u.UserID,
			"xiaohongshu.follower_count":  u.FollowerCount,
			"xiaohongshu.following_count": u.FollowingCount,
			"xiaohongshu.liked_count":     u.LikedCount,
			"xiaohongshu.collected_count": u.CollectedCount,
		},
	}
}

func (d *Driver) GetEntity(ctx context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		if err := d.RequireAuthenticated(); err != nil {
			return domain.Entity{}, err
		}
		prof, err := d.transport.GetSelfInfo(ctx)
		if err != nil {
			return domain.Entity{}, err
		}
		if prof.UserID != "" {
			d.mu.Lock()
			d.selfID = prof.UserID
			d.mu.Unlock()
		}
		return d.toEntity(prof, true), nil
	case domain.SubjectUser:
		if err := d.requireReadable(); err != nil {
			return domain.Entity{}, err
		}
		prof, err := d.transport.GetUserInfo(ctx, req.Subject.ID)
		if err != nil {
			return domain.Entity{}, err
		}
		return d.toEntity(prof, false), nil
	default:
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web does not support entity kind "+string(req.Subject.Kind))
	}
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	if req.Kind != domain.SubjectUser && req.Kind != domain.SubjectUnspecified {
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web only lists user entities")
	}
	var (
		users []UserProfile
		next  string
		err   error
	)
	if strings.TrimSpace(req.Query) != "" {
		users, next, err = d.transport.SearchUsers(ctx, req.Query, req.PageSize, req.PageToken)
	} else {
		users, next, err = d.transport.ListConnections(ctx, req.PageSize, req.PageToken)
	}
	if err != nil {
		return provider.ListEntitiesResult{}, err
	}
	out := make([]domain.Entity, 0, len(users))
	for _, u := range users {
		out = append(out, d.toEntity(u, false))
	}
	return provider.ListEntitiesResult{Entities: out, NextPageToken: next}, nil
}

type selfProfileFieldUpdater interface {
	updateSelfProfileFields(ctx context.Context, displayName, bio *string, avatarURL string) (UserProfile, error)
}

func (d *Driver) UpdateEntity(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind != domain.SubjectSelf && req.Subject.Kind != domain.SubjectUnspecified {
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web only supports updating self entity")
	}
	var avatarURL string
	if req.Avatar != nil {
		switch req.Avatar.State() {
		case domain.MediaRefStateInline, domain.MediaRefStateBlob:
			uploaded, err := d.UploadMedia(ctx, provider.UploadMediaRequest{Ref: *req.Avatar, Purpose: "image"})
			if err != nil {
				return domain.Entity{}, err
			}
			avatarURL = uploaded.RemoteURL
		case domain.MediaRefStateRemoteURL:
			avatarURL = req.Avatar.RemoteURL
		}
	}
	var (
		prof UserProfile
		err  error
	)
	if u, ok := d.transport.(selfProfileFieldUpdater); ok {
		prof, err = u.updateSelfProfileFields(ctx, req.DisplayName, req.Bio, avatarURL)
	} else {
		var displayName, bio string
		if req.DisplayName != nil {
			displayName = *req.DisplayName
		}
		if req.Bio != nil {
			bio = *req.Bio
		}
		prof, err = d.transport.UpdateSelfProfile(ctx, displayName, bio, avatarURL)
	}
	if err != nil {
		return domain.Entity{}, err
	}
	return d.toEntity(prof, true), nil
}

func (d *Driver) SyncEntities(ctx context.Context, _ provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	users, _, err := d.transport.ListConnections(ctx, 50, "")
	if err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	return provider.SyncEntitiesResult{
		Counts:   map[domain.SubjectKind]int32{domain.SubjectUser: int32(len(users))},
		SyncedAt: d.Now(),
	}, nil
}

// -----------------------------------------------------------------------------
// 3. RelationPort
// -----------------------------------------------------------------------------

func (d *Driver) ListRelations(ctx context.Context, req provider.ListRelationsRequest) (provider.ListRelationsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListRelationsResult{}, err
	}
	if req.Kind != domain.RelationKindFollowing && req.Kind != domain.RelationKindUnspecified {
		return provider.ListRelationsResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web only supports following relations")
	}
	users, next, err := d.transport.ListConnections(ctx, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListRelationsResult{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(req.Query))
	out := make([]domain.RelationEdge, 0, len(users))
	for _, u := range users {
		if needle != "" && !strings.Contains(strings.ToLower(u.UserID+" "+u.Nickname+" "+u.RedID), needle) {
			continue
		}
		ent := d.toEntity(u, false)
		out = append(out, domain.RelationEdge{
			EdgeID:    u.UserID,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Target:    domain.UserSubject(u.UserID),
			Kind:      domain.RelationKindFollowing,
			Direction: "outgoing",
			State:     "active",
			Entity:    &ent,
			UpdatedAt: d.Now(),
		})
	}
	return provider.ListRelationsResult{Edges: out, NextPageToken: next}, nil
}

func (d *Driver) ActRelation(ctx context.Context, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ActRelationResult{}, err
	}
	if req.Target.Kind != domain.SubjectUser && req.Target.Kind != domain.SubjectUnspecified {
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web only supports following user subjects")
	}
	if strings.TrimSpace(req.Target.ID) == "" {
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrInvalidArgument, "target.id is required")
	}
	var follow bool
	switch req.Action {
	case domain.RelationActionFollow:
		follow = true
	case domain.RelationActionUnfollow:
		follow = false
	default:
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported relation action: "+string(req.Action))
	}
	u, err := d.transport.SetFollow(ctx, req.Target.ID, follow)
	if err != nil {
		return provider.ActRelationResult{}, err
	}
	ent := d.toEntity(u, false)
	state := "removed"
	if follow {
		state = "active"
	}
	edge := domain.RelationEdge{
		EdgeID:    u.UserID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Target:    domain.UserSubject(defaultStr(u.UserID, req.Target.ID)),
		Kind:      domain.RelationKindFollowing,
		Direction: "outgoing",
		State:     state,
		Entity:    &ent,
		UpdatedAt: d.Now(),
	}
	return provider.ActRelationResult{Handled: true, Edge: &edge, Entity: &ent}, nil
}

// -----------------------------------------------------------------------------
// 4. ContentPort & 5. RemoteDraftPort
// -----------------------------------------------------------------------------

func (d *Driver) toPublication(n Note) domain.Publication {
	status := domain.PublishStatusPublished
	switch n.Status {
	case "draft":
		status = domain.PublishStatusDraft
	case "scheduled":
		status = domain.PublishStatusScheduled
	case "deleted":
		status = domain.PublishStatusDeleted
	}
	kind := domain.ContentKindPost
	if n.Kind == "video" {
		kind = domain.ContentKindVideo
	}
	media := make([]domain.MediaRef, 0, len(n.MediaURLs))
	for _, u := range n.MediaURLs {
		media = append(media, domain.MediaRef{RemoteURL: u})
	}
	var cover *domain.MediaRef
	if n.CoverURL != "" {
		c := domain.MediaRef{RemoteURL: n.CoverURL}
		cover = &c
	}
	extras := domain.Extras{
		"xiaohongshu.note_type": n.Kind,
	}
	if n.XSecToken != "" {
		extras["xiaohongshu.xsec_token"] = n.XSecToken
	}
	if n.XSecSource != "" {
		extras["xiaohongshu.xsec_source"] = n.XSecSource
	}
	return domain.Publication{
		Subject:       domain.PublicationSubject(n.NoteID, n.XSecToken),
		PublicationID: n.NoteID,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          kind,
		Status:        status,
		RemoteID:      n.NoteID,
		RemoteURL:     n.ShareURL,
		AuthorID:      n.AuthorID,
		AuthorName:    n.AuthorName,
		Title:         n.Title,
		Body:          n.Desc,
		Media:         media,
		Cover:         cover,
		Tags:          n.Tags,
		Pinned:        n.Pinned,
		ScheduledAt:   n.ScheduledAt,
		PublishedAt:   n.CreatedAt,
		CreatedAt:     n.CreatedAt,
		UpdatedAt:     n.CreatedAt,
		Extras:        extras,
	}
}

func (d *Driver) toComment(c Comment) domain.Comment {
	return domain.Comment{
		Subject:         domain.CommentSubject(c.NoteID, c.CommentID),
		CommentID:       c.CommentID,
		AccountID:       d.Config().AccountID,
		Platform:        Platform,
		Target:          domain.PublicationSubject(c.NoteID, ""),
		ParentCommentID: c.ParentCommentID,
		AuthorID:        c.AuthorID,
		AuthorName:      c.AuthorName,
		AuthorAvatarURL: c.AuthorAvatarURL,
		Text:            c.Content,
		LikeCount:       c.LikeCount,
		ReplyCount:      c.SubCount,
		Pinned:          c.Pinned,
		CreatedAt:       c.CreatedAt,
	}
}

func xsecTokenFrom(subj domain.SubjectRef, extras domain.Extras) string {
	if strings.TrimSpace(subj.Token) != "" {
		return strings.TrimSpace(subj.Token)
	}
	return extraString(extras, "xiaohongshu.xsec_token")
}

func (d *Driver) GetContent(ctx context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.requireReadable(); err != nil {
		return domain.Publication{}, err
	}
	xsecToken := xsecTokenFrom(req.Subject, req.Extras)
	xsecSource := defaultStr(extraString(req.Extras, "xiaohongshu.xsec_source"), "pc_feed")
	n, err := d.transport.GetNoteDetail(ctx, req.Subject.ID, xsecToken, xsecSource)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toPublication(n), nil
}

func (d *Driver) ListContent(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListContentResult{}, err
	}
	var (
		notes []Note
		next  string
		err   error
	)
	switch {
	case req.Query != "":
		sort := extraString(req.Extras, "xiaohongshu.search_sort")
		nt := extraString(req.Extras, "xiaohongshu.search_note_type")
		useGW := extraBool(req.Extras, "xiaohongshu.use_data_gateway")
		notes, next, err = d.transport.SearchNotes(ctx, req.Query, sort, nt, useGW, req.PageSize, req.PageToken)
	case req.Target.Kind == domain.SubjectUser && req.Target.ID != "":
		notes, next, err = d.transport.ListUserPosted(ctx, req.Target.ID, req.PageSize, req.PageToken)
	default:
		if d.SessionTier() == domain.SessionTierGuestReadOnly {
			return provider.ListContentResult{}, domain.WrapError(domain.ErrAuthRequired, "home feed requires an authenticated Xiaohongshu session; pass a query or user target in gateway read-only mode")
		}
		cat := extraString(req.Extras, "xiaohongshu.feed_category")
		notes, next, err = d.transport.ListHomeFeed(ctx, cat, req.PageSize, req.PageToken)
	}
	if err != nil {
		return provider.ListContentResult{}, err
	}
	out := make([]domain.Publication, 0, len(notes))
	for _, n := range notes {
		out = append(out, d.toPublication(n))
	}
	return provider.ListContentResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) resolveUploadBytes(ctx context.Context, ref domain.MediaRef) ([]byte, string, string, error) {
	filename := ref.Filename
	mimeType := ref.MimeType
	switch ref.State() {
	case domain.MediaRefStateInline:
		return ref.InlineBytes, filename, mimeType, nil
	case domain.MediaRefStateBlob:
		rc, meta, err := d.Host().OpenMedia(ctx, ref)
		if err != nil {
			return nil, "", "", domain.NormalizeError(err)
		}
		defer func() { _ = rc.Close() }()
		data, err := providerkit.ReadBounded(rc, maxXiaohongshuMediaBytes)
		if err != nil {
			return nil, "", "", err
		}
		if filename == "" {
			filename = meta.Filename
		}
		if mimeType == "" {
			mimeType = meta.MimeType
		}
		return data, filename, mimeType, nil
	case domain.MediaRefStateRemoteURL:
		data, meta, err := providerkit.FetchSafeURL(ctx, nil, ref.RemoteURL, maxXiaohongshuMediaBytes)
		if err != nil {
			return nil, "", "", err
		}
		if mimeType == "" {
			mimeType = meta.MimeType
		}
		return data, filename, mimeType, nil
	default:
		return nil, filename, mimeType, nil
	}
}

func (d *Driver) createNoteInternal(ctx context.Context, kind domain.ContentKind, title, body string, media []domain.MediaRef, tags []string, isPrivate bool, scheduledAt time.Time, draftID string, isDraft bool) (domain.Publication, error) {
	noteKind := "normal"
	if kind == domain.ContentKindVideo || kind == domain.ContentKindShortVideo {
		noteKind = "video"
	}
	mediaIDs := make([]string, 0, len(media))
	for _, ref := range media {
		if ref.ProviderMediaID != "" {
			mediaIDs = append(mediaIDs, ref.ProviderMediaID)
			continue
		}
		data, filename, mimeType, err := d.resolveUploadBytes(ctx, ref)
		if err != nil {
			return domain.Publication{}, err
		}
		if len(data) > 0 {
			obj, err := d.transport.UploadMedia(ctx, filename, mimeType, data, noteKind)
			if err != nil {
				return domain.Publication{}, err
			}
			mediaIDs = append(mediaIDs, obj.FileID)
		} else if ref.RemoteURL != "" {
			mediaIDs = append(mediaIDs, ref.RemoteURL)
		}
	}
	n, err := d.transport.CreateNote(ctx, noteKind, title, body, mediaIDs, tags, isPrivate, scheduledAt)
	if err != nil {
		return domain.Publication{}, err
	}
	if !isDraft && n.Status == "draft" {
		n.Status = "published"
	}
	pub := d.toPublication(n)
	pub.DraftID = draftID
	pub.Kind = kind
	return pub, nil
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	isPrivate := extraBool(req.Extras, "xiaohongshu.is_private") || strings.EqualFold(req.Visibility, "private")
	return d.createNoteInternal(ctx, req.Kind, req.Title, req.Body, req.Media, req.Tags, isPrivate, req.ScheduledAt, req.DraftID, false)
}

func (d *Driver) SaveRemoteDraft(ctx context.Context, req provider.SaveRemoteDraftRequest) (domain.ContentDraft, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.ContentDraft{}, err
	}
	n, err := d.createNoteInternal(ctx, req.Kind, req.Title, req.Body, req.Media, req.Tags, true, time.Time{}, req.DraftID, true)
	if err != nil {
		return domain.ContentDraft{}, err
	}
	now := d.Now()
	return domain.ContentDraft{
		Subject:       domain.DraftSubject(n.PublicationID),
		DraftID:       defaultStr(req.DraftID, n.PublicationID),
		RemoteDraftID: n.PublicationID,
		Mode:          domain.DraftModeRemote,
		State:         domain.DraftStateDraft,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          req.Kind,
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		Cover:         req.Cover,
		Tags:          req.Tags,
		Visibility:    "private",
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        domain.Extras{"xiaohongshu.draft_mode": "private_note"},
	}, nil
}

func (d *Driver) DeleteRemoteDraft(ctx context.Context, req provider.DeleteRemoteDraftRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	return d.transport.DeleteNote(ctx, req.RemoteDraftID)
}

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	xsecToken := xsecTokenFrom(req.Target, req.Extras)
	list, next, err := d.transport.ListComments(ctx, req.Target.ID, req.ParentCommentID, xsecToken, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	out := make([]domain.Comment, 0, len(list))
	for _, c := range list {
		out = append(out, d.toComment(c))
	}
	return provider.ListCommentsResult{Comments: out, NextPageToken: next}, nil
}

func (d *Driver) PostComment(ctx context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Comment{}, err
	}
	c, err := d.transport.PostComment(ctx, req.Target.ID, req.ParentCommentID, req.Text)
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
	switch req.Subject.Kind {
	case domain.SubjectComment:
		noteID := defaultStr(req.Subject.ContainerID, extraString(req.Extras, "xiaohongshu.note_id"))
		if noteID == "" {
			return false, domain.WrapError(domain.ErrInvalidArgument, "subject.container_id or extras[xiaohongshu.note_id] is required for comment reactions")
		}
		return d.transport.SetCommentLike(ctx, noteID, req.Subject.ID, req.Active)
	case domain.SubjectPublication, domain.SubjectUnspecified:
		return d.transport.SetNoteLike(ctx, req.Subject.ID, req.Active)
	default:
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported reaction subject kind: "+string(req.Subject.Kind))
	}
}

func (d *Driver) SetPinned(ctx context.Context, req provider.SetPinnedRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	switch req.Subject.Kind {
	case domain.SubjectPublication:
		_, err := d.transport.PinNote(ctx, req.Subject.ID, req.Pinned)
		return req.Pinned, err
	case domain.SubjectComment:
		noteID := defaultStr(req.Subject.ContainerID, extraString(req.Extras, "xiaohongshu.note_id"))
		if noteID == "" {
			return false, domain.WrapError(domain.ErrInvalidArgument, "subject.container_id or extras[xiaohongshu.note_id] is required to pin a comment")
		}
		_, err := d.transport.PinComment(ctx, noteID, req.Subject.ID, req.Pinned)
		return req.Pinned, err
	default:
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported pin subject kind: "+string(req.Subject.Kind))
	}
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	switch req.Subject.Kind {
	case domain.SubjectPublication:
		return d.transport.DeleteNote(ctx, req.Subject.ID)
	case domain.SubjectComment:
		noteID := defaultStr(req.Subject.ContainerID, extraString(req.Extras, "xiaohongshu.note_id"))
		if noteID == "" {
			return domain.WrapError(domain.ErrInvalidArgument, "subject.container_id or extras[xiaohongshu.note_id] is required to delete a comment")
		}
		return d.transport.DeleteComment(ctx, noteID, req.Subject.ID)
	case domain.SubjectCollection:
		_, err := d.transport.SetCollectNote(ctx, req.Subject.ID, false)
		return err
	default:
		return domain.WrapError(domain.ErrUnsupportedCapability, "unsupported delete subject kind: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 7. CollectionPort
// -----------------------------------------------------------------------------

func (d *Driver) toCollection(n Note) domain.CollectionItem {
	src := domain.PublicationSubject(n.NoteID, n.XSecToken)
	var extras domain.Extras
	if n.XSecToken != "" {
		extras = domain.Extras{"xiaohongshu.xsec_token": n.XSecToken}
	}
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(n.NoteID),
		ItemID:    n.NoteID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Kind:      n.Kind,
		Title:     n.Title,
		Text:      n.Desc,
		Source:    &src,
		URL:       n.ShareURL,
		Tags:      n.Tags,
		CreatedAt: n.CreatedAt,
		UpdatedAt: n.CreatedAt,
		Extras:    extras,
	}
}

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	d.mu.RLock()
	uid := d.selfID
	d.mu.RUnlock()
	notes, next, err := d.transport.ListCollectedNotes(ctx, uid, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	out := make([]domain.CollectionItem, 0, len(notes))
	for _, n := range notes {
		out = append(out, d.toCollection(n))
	}
	return provider.ListCollectionsResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, subject domain.SubjectRef) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	n, err := d.transport.GetNoteDetail(ctx, subject.ID, subject.Token, "pc_feed")
	if err != nil {
		return domain.CollectionItem{}, err
	}
	return d.toCollection(n), nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	var id string
	if req.Source != nil {
		id = strings.TrimSpace(req.Source.ID)
	}
	if id == "" {
		id = extraString(req.Extras, "xiaohongshu.note_id")
	}
	if id == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "source.id or extras[xiaohongshu.note_id] is required")
	}
	n, err := d.transport.SetCollectNote(ctx, id, true)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	return d.toCollection(n), nil
}

// -----------------------------------------------------------------------------
// 8. MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MediaRef{}, err
	}
	var (
		data     []byte
		filename string
		mimeType string
		err      error
	)
	if req.Reader != nil {
		data, err = providerkit.ReadBounded(req.Reader, maxXiaohongshuMediaBytes)
		filename = req.Meta.Filename
		mimeType = req.Meta.MimeType
	} else {
		data, filename, mimeType, err = d.resolveUploadBytes(ctx, req.Ref)
	}
	if err != nil {
		return domain.MediaRef{}, err
	}
	if len(data) == 0 {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "non-empty media content is required for UploadMedia")
	}
	obj, err := d.transport.UploadMedia(ctx, filename, mimeType, data, req.Purpose)
	if err != nil {
		return domain.MediaRef{}, err
	}
	return domain.MediaRef{
		ProviderMediaID: obj.FileID,
		RemoteURL:       obj.URL,
		MimeType:        defaultStr(obj.MimeType, mimeType),
		Filename:        defaultStr(obj.Filename, filename),
		SizeBytes:       int64(len(data)),
	}, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireReadable(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if ref.State() == domain.MediaRefStateInline {
		sum := sha256.Sum256(ref.InlineBytes)
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			MimeType:   ref.MimeType,
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
			AccountID:  d.Config().AccountID,
			CreatedAt:  d.Now(),
		}, nil
	}
	if ref.State() == domain.MediaRefStateBlob {
		return d.Host().OpenMedia(ctx, ref)
	}
	target := defaultStr(ref.RemoteURL, ref.ProviderMediaID)
	obj, err := d.transport.DownloadMedia(ctx, target)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	sum := sha256.Sum256(obj.Data)
	return io.NopCloser(bytes.NewReader(obj.Data)), domain.BlobMeta{
		BlobSHA256: hex.EncodeToString(sum[:]),
		MimeType:   defaultStr(obj.MimeType, ref.MimeType),
		Filename:   defaultStr(obj.Filename, ref.Filename),
		SizeBytes:  int64(len(obj.Data)),
		AccountID:  d.Config().AccountID,
		CreatedAt:  d.Now(),
	}, nil
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireReadable(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref.Clone(), nil
}

// -----------------------------------------------------------------------------
// 9. InsightPort
// -----------------------------------------------------------------------------

func (d *Driver) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		if err := d.RequireAuthenticated(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		stats, err := d.transport.GetAccountStats(ctx)
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		return domain.MetricSnapshot{
			Subject:    domain.SelfSubject(),
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			CapturedAt: d.Now(),
			Counters: map[string]float64{
				"followers":  float64(stats.FollowerCount),
				"following":  float64(stats.FollowingCount),
				"likes":      float64(stats.TotalLikes),
				"collects":   float64(stats.TotalCollects),
				"views":      float64(stats.TotalViews),
				"note_count": float64(stats.NoteCount),
			},
		}, nil
	case domain.SubjectPublication:
		if err := d.requireReadable(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		xsecToken := xsecTokenFrom(req.Subject, req.Extras)
		n, err := d.transport.GetNoteDetail(ctx, req.Subject.ID, xsecToken, "pc_feed")
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		return domain.MetricSnapshot{
			Subject:    req.Subject,
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			CapturedAt: d.Now(),
			Counters: map[string]float64{
				"likes":    float64(n.LikedCount),
				"collects": float64(n.CollectCount),
				"comments": float64(n.CommentCount),
				"shares":   float64(n.ShareCount),
			},
		}, nil
	default:
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported metrics subject kind: "+string(req.Subject.Kind))
	}
}

func extraString(extras domain.Extras, key string) string {
	if len(extras) == 0 {
		return ""
	}
	if v, ok := extras[key].(string); ok {
		return v
	}
	return ""
}

func extraBool(extras domain.Extras, key string) bool {
	if len(extras) == 0 {
		return false
	}
	if v, ok := extras[key].(bool); ok {
		return v
	}
	return false
}
