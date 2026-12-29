package xiaohongshupersonal

import (
	"bytes"
	"context"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 1. AuthPort
// -----------------------------------------------------------------------------

func (d *Driver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.requireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	if req.Method == "cookie" {
		ch := domain.AuthChallenge{
			SessionID: "xhs-cookie-" + strconv.FormatInt(d.now().UnixNano(), 10),
			AccountID: d.cfg.AccountID,
			Kind:      domain.AuthStepKindCookie,
			Prompt:    "Submit a logged-in Xiaohongshu Cookie header (or fields[cookie]/fields[web_session])",
			ExpiresAt: d.now().Add(10 * time.Minute),
		}
		d.mu.Lock()
		d.activeAuth = ch
		d.mu.Unlock()
		return ch, nil
	}
	if req.Method == "code" || req.Method == "sms" {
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
			SessionID:   "xhs-sms-" + strconv.FormatInt(d.now().UnixNano(), 10),
			AccountID:   d.cfg.AccountID,
			Kind:        domain.AuthStepKindSMSCode,
			Prompt:      "Enter the SMS verification code sent to your phone",
			ChallengeID: phone,
			ExpiresAt:   d.now().Add(5 * time.Minute),
		}
		d.mu.Lock()
		d.activeAuth = ch
		d.mu.Unlock()
		return ch, nil
	}

	qr, err := d.transport.CreateQRCode(ctx)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	ch := domain.AuthChallenge{
		SessionID:   qr.QRID,
		AccountID:   d.cfg.AccountID,
		Kind:        domain.AuthStepKindQRCode,
		Prompt:      "Scan the QR code with the Xiaohongshu app to sign in",
		QRCodeURL:   qr.URL,
		ChallengeID: qr.Code,
		ExpiresAt:   qr.ExpiresAt,
	}
	d.mu.Lock()
	d.qrID = qr.QRID
	d.qrCode = qr.Code
	d.activeAuth = ch
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if err := d.requireStarted(); err != nil {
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
		d.lastErr = ""
		d.selfID = prof.UserID
		ch := domain.AuthChallenge{SessionID: sub.SessionID, AccountID: d.cfg.AccountID, Kind: domain.AuthStepKindCompleted}
		d.activeAuth = ch
		d.notifyAuthWatchersLocked(ch)
		d.ensurePollerLocked()
		d.mu.Unlock()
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
		ch := domain.AuthChallenge{
			SessionID: sub.SessionID,
			AccountID: d.cfg.AccountID,
			Kind:      domain.AuthStepKindCompleted,
			Prompt:    "Xiaohongshu session credentials accepted",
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
		d.lastErr = ""
		d.activeAuth = ch
		d.notifyAuthWatchersLocked(ch)
		d.ensurePollerLocked()
		d.mu.Unlock()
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
		AccountID:   d.cfg.AccountID,
		Kind:        kind,
		ChallengeID: code,
	}
	d.mu.Lock()
	if st.CodeStatus == 2 {
		d.authed = true
		d.lastErr = ""
		if st.UserID != "" {
			d.selfID = st.UserID
		}
		if st.Cookie != "" {
			d.xhsCfg.Cookie = st.Cookie
		}
		d.ensurePollerLocked()
	}
	d.activeAuth = ch
	d.notifyAuthWatchersLocked(ch)
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	d.mu.Lock()
	if !d.started || d.stopped {
		d.mu.Unlock()
		return nil, domain.WrapError(domain.ErrAccountNotReady, "xiaohongshu.personal_web driver is not started")
	}
	if d.activeAuth.SessionID != "" && sessionID != "" && sessionID != d.activeAuth.SessionID {
		d.mu.Unlock()
		return nil, domain.WrapError(domain.ErrNotFound, "xiaohongshu auth session not found")
	}
	initial := d.activeAuth
	if initial.SessionID == "" {
		initial = domain.AuthChallenge{SessionID: sessionID, AccountID: d.cfg.AccountID, Kind: domain.AuthStepKindQRCode}
	}
	w := &xhsAuthWatcher{ch: make(chan domain.AuthChallenge, 4)}
	w.ch <- initial
	if initial.Kind == domain.AuthStepKindCompleted || initial.Kind == domain.AuthStepKindFailed {
		w.closed = true
		close(w.ch)
		d.mu.Unlock()
		return w.ch, nil
	}
	d.authWatchers[w] = struct{}{}
	d.mu.Unlock()

	go func() {
		<-ctx.Done()
		d.mu.Lock()
		if !w.closed {
			w.closed = true
			close(w.ch)
		}
		delete(d.authWatchers, w)
		d.mu.Unlock()
	}()
	return w.ch, nil
}

func (d *Driver) Logout(ctx context.Context) error {
	if err := d.requireStarted(); err != nil {
		return err
	}
	if err := d.transport.Logout(ctx); err != nil {
		return err
	}
	d.mu.Lock()
	d.authed = false
	d.selfID = ""
	d.xhsCfg.WebSession = ""
	d.xhsCfg.Cookie = ""
	d.activeAuth = domain.AuthChallenge{}
	var cancel context.CancelFunc
	var done chan struct{}
	if !d.gatewayReady {
		cancel = d.pollCancel
		done = d.pollDone
		d.pollCancel = nil
		d.pollDone = nil
	}
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	return nil
}

// GetSessionConfigPatch returns cookie (or web_session) when authenticated for encrypted persistence.
func (d *Driver) GetSessionConfigPatch(_ context.Context) (map[string]any, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if !d.authed {
		return nil, nil
	}
	patch := make(map[string]any)
	if d.xhsCfg.Cookie != "" {
		patch["cookie"] = d.xhsCfg.Cookie
	} else if d.xhsCfg.WebSession != "" {
		patch["web_session"] = d.xhsCfg.WebSession
	}
	if len(patch) == 0 {
		return nil, nil
	}
	return patch, nil
}

// ClearSessionConfigKeys returns Xiaohongshu session keys to remove on Logout.
func (d *Driver) ClearSessionConfigKeys() []string {
	return []string{"cookie", "web_session"}
}

// -----------------------------------------------------------------------------
// 3. DirectoryPort
// -----------------------------------------------------------------------------

func (d *Driver) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListTargetsResult{}, err
	}
	users, next, err := d.transport.ListConnections(ctx, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListTargetsResult{}, err
	}
	out := make([]domain.Target, 0, len(users))
	for _, u := range users {
		out = append(out, domain.Target{
			TargetID:  u.UserID,
			AccountID: d.cfg.AccountID,
			Platform:  Platform,
			Kind:      domain.TargetKindUser,
			Name:      u.Nickname,
			AvatarURL: u.AvatarURL,
		})
	}
	return provider.ListTargetsResult{Targets: out, NextPageToken: next}, nil
}

func (d *Driver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if err := d.requireReadable(); err != nil {
		return domain.Contact{}, err
	}
	u, err := d.transport.GetUserInfo(ctx, contactID)
	if err != nil {
		return domain.Contact{}, err
	}
	return d.toDomainContact(u), nil
}

func (d *Driver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.SearchContactsResult{}, err
	}
	users, next, err := d.transport.SearchUsers(ctx, req.Query, req.PageSize, req.PageToken)
	if err != nil {
		return provider.SearchContactsResult{}, err
	}
	out := make([]domain.Contact, 0, len(users))
	for _, u := range users {
		out = append(out, d.toDomainContact(u))
	}
	return provider.SearchContactsResult{Contacts: out, NextPageToken: next}, nil
}

func (d *Driver) SetContactAlias(_ context.Context, _, _ string) (domain.Contact, error) {
	return domain.Contact{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web does not support SetContactAlias")
}

func (d *Driver) SyncDirectory(ctx context.Context, _ provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	users, _, err := d.transport.ListConnections(ctx, 50, "")
	if err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	return provider.SyncDirectoryResult{
		ContactsSynced: int32(len(users)),
		TargetsSynced:  int32(len(users)),
		SyncedAt:       d.now(),
	}, nil
}

func (d *Driver) HandleFriendship(_ context.Context, _ provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return provider.HandleFriendshipResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web does not support HandleFriendship")
}

func (d *Driver) toDomainContact(u UserProfile) domain.Contact {
	return domain.Contact{
		ContactID: u.UserID,
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		Name:      u.Nickname,
		Handle:    u.RedID,
		AvatarURL: u.AvatarURL,
		Bio:       u.Desc,
		IsFriend:  u.IsFollowing,
		UpdatedAt: d.now(),
	}
}

// -----------------------------------------------------------------------------
// 5. PublishingPort
// -----------------------------------------------------------------------------

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	isPrivate := extraBool(req.Extras, "xiaohongshu.is_private") || req.Visibility == "private"
	pub, err := d.createNoteInternal(ctx, req.Kind, req.Title, req.Body, req.Media, req.Tags, isPrivate, time.Time{}, req.DraftID, false)
	if err != nil {
		return domain.Publication{}, err
	}
	return pub, nil
}

// SaveDraft persists content as a self-only private note on Xiaohongshu Web
// and annotates Extras["xiaohongshu.draft_mode"] = "private_note".
func (d *Driver) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	if err := d.requireOnline(); err != nil {
		return domain.ContentDraft{}, err
	}
	n, err := d.createNoteInternal(ctx, req.Kind, req.Title, req.Body, req.Media, req.Tags, true, time.Time{}, req.DraftID, true)
	if err != nil {
		return domain.ContentDraft{}, err
	}
	return domain.ContentDraft{
		DraftID:    n.PublicationID,
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		Kind:       req.Kind,
		Title:      req.Title,
		Body:       req.Body,
		Media:      req.Media,
		Cover:      req.Cover,
		Tags:       req.Tags,
		Visibility: "private",
		CreatedAt:  n.CreatedAt,
		UpdatedAt:  n.UpdatedAt,
		Extras:     domain.Extras{"xiaohongshu.draft_mode": "private_note"},
	}, nil
}

func (d *Driver) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	return d.createNoteInternal(ctx, req.Kind, req.Title, req.Body, req.Media, req.Tags, false, req.ScheduledAt, req.DraftID, false)
}

func (d *Driver) resolveMediaBytes(ctx context.Context, ref domain.MediaRef) ([]byte, string, string, error) {
	data := ref.InlineBytes
	filename := ref.Filename
	mimeType := ref.MimeType
	if len(data) == 0 && ref.BlobSHA256 != "" && d.host.ResolveBlob != nil {
		resolved, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
		if err != nil {
			return nil, "", "", domain.NormalizeError(err)
		}
		data = resolved
		if filename == "" {
			filename = meta.Filename
		}
		if mimeType == "" {
			mimeType = meta.MimeType
		}
	}
	return data, filename, mimeType, nil
}

func (d *Driver) createNoteInternal(ctx context.Context, kind domain.ContentKind, title, body string, media []domain.MediaRef, tags []string, isPrivate bool, scheduledAt time.Time, draftID string, isDraft bool) (domain.Publication, error) {
	noteKind := "normal"
	if kind == domain.ContentKindVideo || kind == domain.ContentKindShortVideo {
		noteKind = "video"
	}
	mediaIDs := make([]string, 0, len(media))
	for _, ref := range media {
		if len(ref.InlineBytes) > 0 || (ref.BlobSHA256 != "" && d.host.ResolveBlob != nil) {
			data, filename, mimeType, err := d.resolveMediaBytes(ctx, ref)
			if err != nil {
				return domain.Publication{}, err
			}
			obj, err := d.transport.UploadMedia(ctx, filename, mimeType, data, noteKind)
			if err != nil {
				return domain.Publication{}, err
			}
			mediaIDs = append(mediaIDs, obj.FileID)
		} else if ref.RemoteURL != "" {
			mediaIDs = append(mediaIDs, ref.RemoteURL)
		} else if ref.BlobSHA256 != "" {
			mediaIDs = append(mediaIDs, ref.BlobSHA256)
		}
	}
	n, err := d.transport.CreateNote(ctx, noteKind, title, body, mediaIDs, tags, isPrivate, scheduledAt)
	if err != nil {
		return domain.Publication{}, err
	}
	if !isDraft && n.Status == "draft" {
		n.Status = "published"
	}
	pub := d.toDomainPublication(n)
	pub.DraftID = draftID
	pub.Kind = kind
	return pub, nil
}

func (d *Driver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	n, err := d.transport.GetNoteDetail(ctx, publicationID, "", "pc_feed")
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toDomainPublication(n), nil
}

func (d *Driver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	id := defaultStr(req.RemoteID, req.PublicationID)
	return d.transport.DeleteNote(ctx, id)
}

func (d *Driver) toDomainPublication(n Note) domain.Publication {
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
		cover = &domain.MediaRef{RemoteURL: n.CoverURL}
	}
	var extras domain.Extras
	if n.XSecToken != "" || n.XSecSource != "" || n.Pinned {
		extras = domain.Extras{}
		if n.XSecToken != "" {
			extras["xiaohongshu.xsec_token"] = n.XSecToken
		}
		if n.XSecSource != "" {
			extras["xiaohongshu.xsec_source"] = n.XSecSource
		}
		if n.Pinned {
			extras["xiaohongshu.pinned"] = true
		}
	}
	return domain.Publication{
		PublicationID: n.NoteID,
		AccountID:     d.cfg.AccountID,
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
		ScheduledAt:   n.ScheduledAt,
		PublishedAt:   n.CreatedAt,
		CreatedAt:     n.CreatedAt,
		UpdatedAt:     n.CreatedAt,
		Extras:        extras,
	}
}

// -----------------------------------------------------------------------------
// 6. EngagementPort
// -----------------------------------------------------------------------------

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	list, next, err := d.transport.ListComments(ctx, req.ContentID, req.ParentCommentID, "", req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	out := make([]domain.Comment, 0, len(list))
	for _, c := range list {
		out = append(out, d.toDomainComment(c))
	}
	return provider.ListCommentsResult{Comments: out, NextPageToken: next}, nil
}

func (d *Driver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Comment{}, err
	}
	c, err := d.transport.PostComment(ctx, req.ContentID, req.ParentCommentID, req.Text)
	if err != nil {
		return domain.Comment{}, err
	}
	return d.toDomainComment(c), nil
}

func (d *Driver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	return d.transport.DeleteComment(ctx, req.ContentID, req.CommentID)
}

func (d *Driver) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Comment{}, err
	}
	c, err := d.transport.PinComment(ctx, req.ContentID, req.CommentID, req.Pinned)
	if err != nil {
		return domain.Comment{}, err
	}
	return d.toDomainComment(c), nil
}

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(req.SubjectKind)) {
	case "message":
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web does not support message reactions")
	case "comment":
		noteID := defaultStr(req.TargetID, extraString(req.Extras, "xiaohongshu.note_id"))
		if noteID == "" {
			if mem, ok := d.transport.(*MemoryTransport); ok {
				noteID = mem.findCommentNoteID(req.SubjectID)
			}
		}
		if noteID == "" {
			return false, domain.WrapError(domain.ErrInvalidArgument, "target_id or extras[xiaohongshu.note_id] is required for comment reactions")
		}
		return d.transport.SetCommentLike(ctx, noteID, req.SubjectID, req.Active)
	case "", "publication", "post", "note":
		return d.transport.SetNoteLike(ctx, req.SubjectID, req.Active)
	default:
		return false, domain.WrapError(domain.ErrInvalidArgument, "unsupported subject_kind for xiaohongshu.personal_web reaction")
	}
}

func (d *Driver) toDomainComment(c Comment) domain.Comment {
	return domain.Comment{
		CommentID:       c.CommentID,
		AccountID:       d.cfg.AccountID,
		Platform:        Platform,
		ContentID:       c.NoteID,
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

// -----------------------------------------------------------------------------
// 7. MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	if len(req.Ref.InlineBytes) == 0 && req.Ref.BlobSHA256 == "" && req.Ref.RemoteURL != "" {
		if err := req.Ref.Validate(); err != nil {
			return domain.MediaRef{}, err
		}
		return req.Ref, nil
	}
	data, filename, mimeType, err := d.resolveMediaBytes(ctx, req.Ref)
	if err != nil {
		return domain.MediaRef{}, err
	}
	if len(data) == 0 {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "inline_bytes or resolvable blob_sha256 is required for UploadMedia")
	}
	obj, err := d.transport.UploadMedia(ctx, filename, mimeType, data, req.Purpose)
	if err != nil {
		return domain.MediaRef{}, err
	}
	return domain.MediaRef{
		RemoteURL: obj.URL,
		MimeType:  defaultStr(obj.MimeType, mimeType),
		Filename:  defaultStr(obj.Filename, filename),
		SizeBytes: int64(len(data)),
	}, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireReadable(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if len(ref.InlineBytes) > 0 {
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			MimeType:  ref.MimeType,
			Filename:  ref.Filename,
			SizeBytes: int64(len(ref.InlineBytes)),
			AccountID: d.cfg.AccountID,
			CreatedAt: d.now(),
		}, nil
	}
	if ref.BlobSHA256 != "" && d.host.ResolveBlob != nil {
		data, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
		if err != nil {
			return nil, domain.BlobMeta{}, domain.NormalizeError(err)
		}
		if meta.MimeType == "" {
			meta.MimeType = ref.MimeType
		}
		if meta.Filename == "" {
			meta.Filename = ref.Filename
		}
		if meta.SizeBytes == 0 {
			meta.SizeBytes = int64(len(data))
		}
		if meta.AccountID == "" {
			meta.AccountID = d.cfg.AccountID
		}
		return io.NopCloser(bytes.NewReader(data)), meta, nil
	}
	target := ref.RemoteURL
	if target == "" {
		target = ref.BlobSHA256
	}
	obj, err := d.transport.DownloadMedia(ctx, target)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	return io.NopCloser(bytes.NewReader(obj.Data)), domain.BlobMeta{
		MimeType:  defaultStr(obj.MimeType, ref.MimeType),
		Filename:  defaultStr(obj.Filename, ref.Filename),
		SizeBytes: int64(len(obj.Data)),
		AccountID: d.cfg.AccountID,
		CreatedAt: d.now(),
	}, nil
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireReadable(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref, nil
}

// -----------------------------------------------------------------------------
// 8. AnalyticsPort
// -----------------------------------------------------------------------------

func (d *Driver) GetAccountMetrics(ctx context.Context, _ provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	stats, err := d.transport.GetAccountStats(ctx)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	d.mu.RLock()
	selfID := d.selfID
	d.mu.RUnlock()
	return domain.MetricSnapshot{
		SubjectID:  defaultStr(selfID, d.cfg.AccountID),
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		CapturedAt: d.now(),
		Counters: map[string]float64{
			"followers":  float64(stats.FollowerCount),
			"following":  float64(stats.FollowingCount),
			"likes":      float64(stats.TotalLikes),
			"collects":   float64(stats.TotalCollects),
			"views":      float64(stats.TotalViews),
			"note_count": float64(stats.NoteCount),
		},
	}, nil
}

func (d *Driver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireReadable(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	n, err := d.transport.GetNoteDetail(ctx, req.ContentID, "", "pc_feed")
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	return domain.MetricSnapshot{
		SubjectID:  n.NoteID,
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		CapturedAt: d.now(),
		Counters: map[string]float64{
			"likes":    float64(n.LikedCount),
			"collects": float64(n.CollectCount),
			"comments": float64(n.CommentCount),
			"shares":   float64(n.ShareCount),
		},
	}, nil
}

// -----------------------------------------------------------------------------
// 10. ProfilePort
// -----------------------------------------------------------------------------

type selfProfileFieldUpdater interface {
	updateSelfProfileFields(ctx context.Context, displayName, bio *string, avatarURL string) (UserProfile, error)
}

func (d *Driver) GetOwnProfile(ctx context.Context, _ provider.GetOwnProfileRequest) (domain.OwnProfile, error) {
	if err := d.requireOnline(); err != nil {
		return domain.OwnProfile{}, err
	}
	prof, err := d.transport.GetSelfInfo(ctx)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	if prof.UserID != "" {
		d.mu.Lock()
		d.selfID = prof.UserID
		d.mu.Unlock()
	}
	return domain.OwnProfile{
		AccountID:   d.cfg.AccountID,
		UserID:      prof.UserID,
		Handle:      prof.RedID,
		DisplayName: prof.Nickname,
		Bio:         prof.Desc,
		AvatarURL:   prof.AvatarURL,
	}, nil
}

func (d *Driver) UpdateOwnProfile(ctx context.Context, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	if err := d.requireOnline(); err != nil {
		return domain.OwnProfile{}, err
	}
	var avatarURL string
	if req.Avatar != nil {
		if len(req.Avatar.InlineBytes) > 0 || req.Avatar.BlobSHA256 != "" {
			uploaded, err := d.UploadMedia(ctx, provider.UploadMediaRequest{Ref: *req.Avatar, Purpose: "image"})
			if err != nil {
				return domain.OwnProfile{}, err
			}
			avatarURL = uploaded.RemoteURL
		} else {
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
		return domain.OwnProfile{}, err
	}
	return domain.OwnProfile{
		AccountID:   d.cfg.AccountID,
		UserID:      prof.UserID,
		Handle:      prof.RedID,
		DisplayName: prof.Nickname,
		Bio:         prof.Desc,
		AvatarURL:   prof.AvatarURL,
		SyncedAt:    d.now(),
	}, nil
}

func (d *Driver) GetTextStatus(_ context.Context) (domain.TextStatus, error) {
	return domain.TextStatus{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web does not support GetTextStatus")
}

func (d *Driver) SetTextStatus(_ context.Context, _ provider.SetTextStatusRequest) (domain.TextStatus, error) {
	return domain.TextStatus{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web does not support SetTextStatus")
}

func (d *Driver) ClearTextStatus(_ context.Context) error {
	return domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web does not support ClearTextStatus")
}

func (d *Driver) SetTyping(_ context.Context, _ provider.SetTypingRequest) (provider.SetTypingResult, error) {
	return provider.SetTypingResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web does not support SetTyping")
}

// -----------------------------------------------------------------------------
// 12. FeedPort (FeedRead, FeedPin, SubscriptionRead, SubscriptionWrite)
// -----------------------------------------------------------------------------

func (d *Driver) ListFeed(ctx context.Context, req provider.ListFeedRequest) (provider.ListFeedResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListFeedResult{}, err
	}
	d.mu.RLock()
	authed := d.authed
	gatewayReady := d.gatewayReady
	d.mu.RUnlock()

	feedKind := strings.ToLower(strings.TrimSpace(req.FeedKind))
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
	case req.AuthorID != "":
		notes, next, err = d.transport.ListUserPosted(ctx, req.AuthorID, req.PageSize, req.PageToken)
	case feedKind == "watch" || feedKind == "subscriptions" || (!authed && gatewayReady):
		size := maxInt32(req.PageSize, 20)
		targets := d.watchTargets()
		return provider.AggregateFeed(ctx, d.cfg.AccountID, targets, size, func(ctx context.Context, uid string) ([]domain.Publication, error) {
			userNotes, _, uErr := d.transport.ListUserPosted(ctx, uid, size, "")
			if uErr != nil {
				return nil, uErr
			}
			pubs := make([]domain.Publication, 0, len(userNotes))
			for _, n := range userNotes {
				if req.PinnedOnly && !n.Pinned {
					continue
				}
				pubs = append(pubs, d.toDomainPublication(n))
			}
			return pubs, nil
		})
	default:
		cat := extraString(req.Extras, "xiaohongshu.feed_category")
		notes, next, err = d.transport.ListHomeFeed(ctx, cat, req.PageSize, req.PageToken)
	}
	if err != nil {
		return provider.ListFeedResult{}, err
	}
	out := make([]domain.Publication, 0, len(notes))
	for _, n := range notes {
		if req.PinnedOnly && !n.Pinned {
			continue
		}
		out = append(out, d.toDomainPublication(n))
	}
	return provider.ListFeedResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) GetFeedItem(ctx context.Context, req provider.GetFeedItemRequest) (domain.Publication, error) {
	if err := d.requireReadable(); err != nil {
		return domain.Publication{}, err
	}
	xsecToken := extraString(req.Extras, "xiaohongshu.xsec_token")
	xsecSource := extraString(req.Extras, "xiaohongshu.xsec_source")
	n, err := d.transport.GetNoteDetail(ctx, req.ItemID, xsecToken, xsecSource)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toDomainPublication(n), nil
}

func (d *Driver) PinFeedItem(ctx context.Context, req provider.PinFeedItemRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	n, err := d.transport.PinNote(ctx, req.ItemID, req.Pinned)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toDomainPublication(n), nil
}

func (d *Driver) ReadArticle(_ context.Context, _ provider.ReadArticleRequest) (domain.ArticleContent, error) {
	return domain.ArticleContent{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web does not support ReadArticle")
}

func (d *Driver) ListSubscriptions(ctx context.Context, req provider.ListSubscriptionsRequest) (provider.ListSubscriptionsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	seen := make(map[string]struct{})
	var out []domain.Subscription
	needle := strings.ToLower(strings.TrimSpace(req.Query))
	for _, uid := range d.watchTargets() {
		if needle != "" && !strings.Contains(strings.ToLower(uid), needle) {
			continue
		}
		seen[uid] = struct{}{}
		out = append(out, domain.Subscription{
			SubscriptionID: uid,
			AccountID:      d.cfg.AccountID,
			Platform:       Platform,
			Name:           uid,
			Handle:         uid,
			Kind:           "creator",
		})
	}
	d.mu.RLock()
	authed := d.authed
	d.mu.RUnlock()
	if !authed {
		return provider.ListSubscriptionsResult{Subscriptions: out}, nil
	}
	users, next, err := d.transport.ListConnections(ctx, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	for _, u := range users {
		if _, ok := seen[u.UserID]; ok {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(u.UserID+" "+u.Nickname+" "+u.RedID), needle) {
			continue
		}
		seen[u.UserID] = struct{}{}
		out = append(out, d.toDomainSubscription(u))
	}
	return provider.ListSubscriptionsResult{Subscriptions: out, NextPageToken: next}, nil
}

func (d *Driver) HandleSubscription(ctx context.Context, req provider.HandleSubscriptionRequest) (provider.HandleSubscriptionResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	target := defaultStr(req.SubscriptionID, req.TargetRef)
	if target == "" {
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrInvalidArgument, "subscription_id or target_ref is required")
	}
	d.mu.RLock()
	authed := d.authed
	d.mu.RUnlock()
	switch req.Action {
	case domain.SubscriptionActionFollow:
		sub := domain.Subscription{
			SubscriptionID: target,
			AccountID:      d.cfg.AccountID,
			Platform:       Platform,
			Name:           target,
			Handle:         target,
			Kind:           "creator",
		}
		if authed {
			u, err := d.transport.SetFollow(ctx, target, true)
			if err != nil {
				return provider.HandleSubscriptionResult{}, err
			}
			sub = d.toDomainSubscription(u)
		}
		d.mu.Lock()
		d.watchMap[target] = struct{}{}
		d.ensurePollerLocked()
		d.mu.Unlock()
		return provider.HandleSubscriptionResult{Handled: true, Subscription: &sub}, nil
	case domain.SubscriptionActionUnfollow:
		sub := domain.Subscription{
			SubscriptionID: target,
			AccountID:      d.cfg.AccountID,
			Platform:       Platform,
			Name:           target,
			Handle:         target,
			Kind:           "creator",
		}
		if authed {
			u, err := d.transport.SetFollow(ctx, target, false)
			if err != nil {
				return provider.HandleSubscriptionResult{}, err
			}
			sub = d.toDomainSubscription(u)
		}
		d.mu.Lock()
		delete(d.watchMap, target)
		d.mu.Unlock()
		d.poller.forget(target)
		return provider.HandleSubscriptionResult{Handled: true, Subscription: &sub}, nil
	default:
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web only supports follow/unfollow subscription actions")
	}
}

func (d *Driver) toDomainSubscription(u UserProfile) domain.Subscription {
	return domain.Subscription{
		SubscriptionID: u.UserID,
		AccountID:      d.cfg.AccountID,
		Platform:       Platform,
		Name:           defaultStr(u.Nickname, u.UserID),
		Handle:         u.RedID,
		AvatarURL:      u.AvatarURL,
		Description:    u.Desc,
		Kind:           "creator",
		Extras:         domain.Extras{"xiaohongshu.followed": u.IsFollowing},
	}
}

// -----------------------------------------------------------------------------
// 13. CollectionPort
// -----------------------------------------------------------------------------

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.requireOnline(); err != nil {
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
		out = append(out, d.toDomainCollection(n))
	}
	return provider.ListCollectionsResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error) {
	if err := d.requireOnline(); err != nil {
		return domain.CollectionItem{}, err
	}
	n, err := d.transport.GetNoteDetail(ctx, itemID, "", "pc_feed")
	if err != nil {
		return domain.CollectionItem{}, err
	}
	return d.toDomainCollection(n), nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireOnline(); err != nil {
		return domain.CollectionItem{}, err
	}
	id := defaultStr(req.SourceMessageID, extraString(req.Extras, "xiaohongshu.note_id"))
	if id == "" {
		if !d.memMode {
			return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "source_message_id or extras[xiaohongshu.note_id] is required")
		}
		id = "note-" + strconv.FormatInt(d.now().UnixNano(), 10)
	}
	n, err := d.transport.SetCollectNote(ctx, id, true)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	if len(req.Tags) > 0 {
		if mem, ok := d.transport.(*MemoryTransport); ok {
			if updated, uErr := mem.updateNoteTags(n.NoteID, req.Tags, nil); uErr == nil {
				n = updated
			}
		} else {
			n.Tags = append(n.Tags, req.Tags...)
		}
	}
	return d.toDomainCollection(n), nil
}

func (d *Driver) UpdateCollection(ctx context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireOnline(); err != nil {
		return domain.CollectionItem{}, err
	}
	if mem, ok := d.transport.(*MemoryTransport); ok {
		n, err := mem.updateNoteTags(req.ItemID, req.AddTags, req.RemoveTags)
		if err != nil {
			return domain.CollectionItem{}, err
		}
		return d.toDomainCollection(n), nil
	}
	return domain.CollectionItem{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"xiaohongshu.personal_web note collections do not support updating remote metadata or tags; use CreateCollection or DeleteCollection",
	)
}

func mergeAndRemoveTags(existing, add, remove []string) []string {
	rm := make(map[string]struct{}, len(remove))
	for _, r := range remove {
		rm[r] = struct{}{}
	}
	seen := make(map[string]struct{}, len(existing)+len(add))
	var out []string
	for _, t := range existing {
		if _, drop := rm[t]; drop {
			continue
		}
		if _, dup := seen[t]; !dup {
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	for _, t := range add {
		if _, drop := rm[t]; drop {
			continue
		}
		if _, dup := seen[t]; !dup {
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	return out
}

func (d *Driver) DeleteCollection(ctx context.Context, itemID string) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	_, err := d.transport.SetCollectNote(ctx, itemID, false)
	return err
}

func (d *Driver) ListCollectionTags(ctx context.Context) ([]domain.CollectionTag, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	boards, err := d.transport.ListBoards(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.CollectionTag, 0, len(boards))
	for _, b := range boards {
		out = append(out, domain.CollectionTag{TagID: b, Name: b})
	}
	return out, nil
}

func (d *Driver) toDomainCollection(n Note) domain.CollectionItem {
	return domain.CollectionItem{
		ItemID:    n.NoteID,
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		Kind:      n.Kind,
		Title:     n.Title,
		Text:      n.Desc,
		SourceID:  n.NoteID,
		Tags:      n.Tags,
		CreatedAt: n.CreatedAt,
		UpdatedAt: n.CreatedAt,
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
