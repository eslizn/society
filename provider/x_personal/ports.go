package xpersonal

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 1. AuthPort
// -----------------------------------------------------------------------------

func (d *Driver) StartAuth(_ context.Context, _ provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.requireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	ch := domain.AuthChallenge{
		SessionID: "x-personal-cookie-" + strconv.FormatInt(d.now().UnixNano(), 10),
		AccountID: d.cfg.AccountID,
		Kind:      domain.AuthStepKindCookie,
		Prompt:    "Submit an X browser Cookie header (containing auth_token and ct0) or fields[auth_token] + fields[ct0]",
		ExpiresAt: d.now().Add(10 * time.Minute),
	}
	d.mu.Lock()
	d.activeAuth = ch
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if err := d.requireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	creds := Credentials{
		Cookie: strings.TrimSpace(defaultStr(sub.Secret, sub.Code)),
	}
	if sub.Fields != nil {
		if v := strings.TrimSpace(sub.Fields["cookie"]); v != "" {
			creds.Cookie = v
		}
		creds.AuthToken = strings.TrimSpace(sub.Fields["auth_token"])
		creds.CT0 = strings.TrimSpace(sub.Fields["ct0"])
		creds.TWID = strings.TrimSpace(defaultStr(sub.Fields["twid"], sub.Fields["user_id"]))
	}
	norm, _ := normalizeCredentials(creds)
	if !hasAuthTicket(norm) {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "auth_token and ct0 are required via cookie, secret, code, or fields")
	}
	if err := d.transport.SetCredentials(ctx, norm); err != nil {
		return domain.AuthChallenge{}, err
	}
	d.mu.Lock()
	d.xCfg.Cookie = norm.Cookie
	d.xCfg.AuthToken = norm.AuthToken
	d.xCfg.CT0 = norm.CT0
	d.xCfg.TWID = norm.TWID
	d.authed = d.transport.HasAuthTicket() || hasAuthTicket(norm)
	d.lastErr = ""
	d.lastCheck = d.now()
	ch := domain.AuthChallenge{
		SessionID: sub.SessionID,
		AccountID: d.cfg.AccountID,
		Kind:      domain.AuthStepKindCompleted,
		Prompt:    "X session ticket accepted; all authenticated capabilities enabled",
	}
	d.activeAuth = ch
	d.notifyAuthWatchersLocked(ch)
	d.ensurePollerLocked()
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	d.mu.Lock()
	if !d.started || d.stopped {
		d.mu.Unlock()
		return nil, domain.WrapError(domain.ErrAccountNotReady, "x.personal_web driver is not started")
	}
	if d.activeAuth.SessionID != "" && sessionID != "" && sessionID != d.activeAuth.SessionID {
		d.mu.Unlock()
		return nil, domain.WrapError(domain.ErrNotFound, "x.personal_web auth session not found")
	}
	active := d.activeAuth
	if active.SessionID == "" {
		active = domain.AuthChallenge{
			SessionID: sessionID,
			AccountID: d.cfg.AccountID,
			Kind:      domain.AuthStepKindCookie,
			Prompt:    "Submit an X browser Cookie header (containing auth_token and ct0)",
		}
	}
	w := &xpAuthWatcher{ch: make(chan domain.AuthChallenge, 4)}
	w.ch <- active
	if active.Kind == domain.AuthStepKindCompleted || active.Kind == domain.AuthStepKindFailed {
		w.closed = true
		close(w.ch)
		d.mu.Unlock()
		return w.ch, nil
	}
	d.authWatchers[w] = struct{}{}
	d.mu.Unlock()

	go func() {
		if ctx != nil {
			<-ctx.Done()
		}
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
	if err := d.transport.ClearCredentials(ctx); err != nil {
		return err
	}
	d.mu.Lock()
	d.xCfg.Cookie = ""
	d.xCfg.AuthToken = ""
	d.xCfg.CT0 = ""
	d.xCfg.TWID = ""
	d.authed = false
	d.activeAuth = domain.AuthChallenge{}
	d.lastErr = ""
	d.lastCheck = d.now()
	var cancel context.CancelFunc
	var done chan struct{}
	if !d.xCfg.AllowGuestFallback {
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

// GetSessionConfigPatch returns non-empty cookie, auth_token, and ct0 when authenticated.
func (d *Driver) GetSessionConfigPatch(_ context.Context) (map[string]any, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if !d.authed {
		return nil, nil
	}
	patch := make(map[string]any)
	if d.xCfg.Cookie != "" {
		patch["cookie"] = d.xCfg.Cookie
	}
	if d.xCfg.AuthToken != "" {
		patch["auth_token"] = d.xCfg.AuthToken
	}
	if d.xCfg.CT0 != "" {
		patch["ct0"] = d.xCfg.CT0
	}
	if len(patch) == 0 {
		return nil, nil
	}
	return patch, nil
}

// ClearSessionConfigKeys returns X personal session keys to remove on Logout.
func (d *Driver) ClearSessionConfigKeys() []string {
	return []string{"cookie", "auth_token", "ct0"}
}

func (d *Driver) prepareMediaSlice(ctx context.Context, media []domain.MediaRef) ([]domain.MediaRef, error) {
	if len(media) == 0 || d.host.ResolveBlob == nil {
		return media, nil
	}
	out := make([]domain.MediaRef, len(media))
	for i, ref := range media {
		if len(ref.InlineBytes) == 0 && ref.BlobSHA256 != "" && extraString(ref.Extras, "x.media_id") == "" {
			resolved, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
			if err != nil {
				return nil, domain.NormalizeError(err)
			}
			ref.InlineBytes = resolved
			ref.BlobSHA256 = ""
			if ref.MimeType == "" {
				ref.MimeType = meta.MimeType
			}
			if ref.Filename == "" {
				ref.Filename = meta.Filename
			}
			ref.SizeBytes = int64(len(resolved))
		}
		out[i] = ref
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 2. MessagingPort (Direct Messages)
// -----------------------------------------------------------------------------

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.Message{}, err
	}
	media, err := d.prepareMediaSlice(ctx, req.Media)
	if err != nil {
		return domain.Message{}, err
	}
	msg, err := d.transport.SendDM(ctx, req.TargetID, req.Text, "", media)
	if err != nil {
		return domain.Message{}, err
	}
	msg.AccountID = d.cfg.AccountID
	return msg, nil
}

func (d *Driver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.Message{}, err
	}
	media, err := d.prepareMediaSlice(ctx, req.Media)
	if err != nil {
		return domain.Message{}, err
	}
	msg, err := d.transport.SendDM(ctx, req.TargetID, req.Text, req.ReplyToMessageID, media)
	if err != nil {
		return domain.Message{}, err
	}
	msg.AccountID = d.cfg.AccountID
	msg.ReplyToMessageID = req.ReplyToMessageID
	return msg, nil
}

func (d *Driver) RecallMessage(_ context.Context, _ provider.RecallMessageRequest) error {
	return domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web does not support RecallMessage")
}

func (d *Driver) EditMessage(_ context.Context, _ provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web does not support EditMessage")
}

func (d *Driver) ForwardMessage(_ context.Context, _ provider.ForwardMessageRequest) ([]domain.Message, error) {
	return nil, domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web does not support ForwardMessage")
}

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.requireAuthTicket(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	msgs, next, err := d.transport.ListDMMessages(ctx, req.TargetID, maxInt32(req.PageSize, 20), req.PageToken)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	for i := range msgs {
		msgs[i].AccountID = d.cfg.AccountID
	}
	return provider.ListMessagesResult{Messages: msgs, NextPageToken: next}, nil
}

func (d *Driver) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	if err := d.requireAuthTicket(); err != nil {
		return err
	}
	return d.transport.MarkDMRead(ctx, req.TargetID, req.UpToMessageID)
}

// -----------------------------------------------------------------------------
// 3. DirectoryPort
// -----------------------------------------------------------------------------

func (d *Driver) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListTargetsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	seen := make(map[string]struct{})
	var targets []domain.Target

	d.mu.RLock()
	authed := d.authed
	for _, s := range d.watchMap {
		if req.Kind != "" && req.Kind != domain.TargetKindUser {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(s.SubscriptionID+" "+s.Name+" "+s.Handle), q) {
			continue
		}
		seen[s.SubscriptionID] = struct{}{}
		targets = append(targets, domain.Target{
			TargetID:  s.SubscriptionID,
			AccountID: d.cfg.AccountID,
			Platform:  Platform,
			Kind:      domain.TargetKindUser,
			Name:      s.Name,
		})
	}
	d.mu.RUnlock()

	var next string
	if authed {
		convs, tok, err := d.transport.ListDMConversations(ctx, maxInt32(req.PageSize, 20), req.PageToken)
		if err != nil {
			return provider.ListTargetsResult{}, err
		}
		next = tok
		for _, t := range convs {
			if req.Kind != "" && req.Kind != t.Kind {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(t.TargetID+" "+t.Name), q) {
				continue
			}
			if _, ok := seen[t.TargetID]; ok {
				continue
			}
			seen[t.TargetID] = struct{}{}
			t.AccountID = d.cfg.AccountID
			targets = append(targets, t)
		}
	}

	slices.SortFunc(targets, func(a, b domain.Target) int {
		return strings.Compare(a.TargetID, b.TargetID)
	})
	return provider.ListTargetsResult{Targets: targets, NextPageToken: next}, nil
}

func (d *Driver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if err := d.requireReadable(); err != nil {
		return domain.Contact{}, err
	}
	clean := normalizeHandle(contactID)
	if _, isNum := parseUint64ID(clean); isNum {
		c, err := d.transport.GetUserByRestID(ctx, clean)
		if err != nil {
			return domain.Contact{}, err
		}
		c.AccountID = d.cfg.AccountID
		return c, nil
	}
	c, err := d.transport.GetUserByScreenName(ctx, clean)
	if err != nil {
		return domain.Contact{}, err
	}
	c.AccountID = d.cfg.AccountID
	return c, nil
}

func (d *Driver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.SearchContactsResult{}, err
	}
	size := maxInt32(req.PageSize, 20)
	d.mu.RLock()
	authed := d.authed
	d.mu.RUnlock()

	if authed && req.IncludeRemote && strings.TrimSpace(req.Query) != "" {
		contacts, next, err := d.transport.SearchUsers(ctx, req.Query, size, req.PageToken)
		if err == nil {
			for i := range contacts {
				contacts[i].AccountID = d.cfg.AccountID
			}
			return provider.SearchContactsResult{Contacts: contacts, NextPageToken: next}, nil
		}
	}
	if q := normalizeHandle(req.Query); q != "" && req.IncludeRemote {
		if _, isNum := parseUint64ID(q); isNum {
			if c, err := d.transport.GetUserByRestID(ctx, q); err == nil {
				c.AccountID = d.cfg.AccountID
				return provider.SearchContactsResult{Contacts: []domain.Contact{c}}, nil
			}
		} else if c, err := d.transport.GetUserByScreenName(ctx, q); err == nil {
			c.AccountID = d.cfg.AccountID
			return provider.SearchContactsResult{Contacts: []domain.Contact{c}}, nil
		}
	}
	contacts, err := d.transport.ListCachedUsers(ctx, req.Query, size)
	if err != nil {
		return provider.SearchContactsResult{}, err
	}
	for i := range contacts {
		contacts[i].AccountID = d.cfg.AccountID
	}
	return provider.SearchContactsResult{Contacts: contacts}, nil
}

func (d *Driver) SetContactAlias(_ context.Context, _, _ string) (domain.Contact, error) {
	return domain.Contact{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web does not support SetContactAlias")
}

func (d *Driver) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if err := d.requireAuthTicket(); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	var contactsSynced, targetsSynced int32
	if req.IncludeContacts {
		subs, _, err := d.transport.ListFollowing(ctx, "", 50, "")
		if err != nil {
			return provider.SyncDirectoryResult{}, err
		}
		contactsSynced = int32(len(subs))
	}
	if req.IncludeRooms {
		convs, _, err := d.transport.ListDMConversations(ctx, 50, "")
		if err != nil {
			return provider.SyncDirectoryResult{}, err
		}
		targetsSynced = int32(len(convs))
	}
	targetsSynced += int32(len(d.watchHandles()))
	return provider.SyncDirectoryResult{
		ContactsSynced: contactsSynced,
		TargetsSynced:  targetsSynced,
		SyncedAt:       d.now(),
	}, nil
}

func (d *Driver) HandleFriendship(_ context.Context, _ provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return provider.HandleFriendshipResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web does not support HandleFriendship; use FeedPort.HandleSubscription")
}

// -----------------------------------------------------------------------------
// 5. PublishingPort
// -----------------------------------------------------------------------------

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.Publication{}, err
	}
	if strings.TrimSpace(req.Body) == "" && len(req.Media) == 0 {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "body or media is required to publish on X")
	}
	media, err := d.prepareMediaSlice(ctx, req.Media)
	if err != nil {
		return domain.Publication{}, err
	}
	req.Media = media
	pub, err := d.transport.CreateTweet(ctx, req)
	if err != nil {
		return domain.Publication{}, err
	}
	pub.AccountID = d.cfg.AccountID
	return pub, nil
}

func (d *Driver) SaveDraft(_ context.Context, _ provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web does not support SaveDraft")
}

func (d *Driver) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.Publication{}, err
	}
	if strings.TrimSpace(req.Body) == "" && len(req.Media) == 0 {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "body or media is required to schedule on X")
	}
	if req.ScheduledAt.IsZero() {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "scheduled_at is required")
	}
	media, err := d.prepareMediaSlice(ctx, req.Media)
	if err != nil {
		return domain.Publication{}, err
	}
	req.Media = media
	pub, err := d.transport.ScheduleTweet(ctx, req)
	if err != nil {
		return domain.Publication{}, err
	}
	pub.AccountID = d.cfg.AccountID
	return pub, nil
}

func (d *Driver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.Publication{}, err
	}
	pub, err := d.transport.GetTweetDetail(ctx, publicationID)
	if err != nil {
		return domain.Publication{}, err
	}
	pub.AccountID = d.cfg.AccountID
	return pub, nil
}

func (d *Driver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if err := d.requireAuthTicket(); err != nil {
		return err
	}
	id := defaultStr(req.RemoteID, req.PublicationID)
	if b, ok := req.Extras["x.scheduled"].(bool); ok && b {
		if ht, okHT := d.transport.(*HTTPTransport); okHT {
			return ht.deleteScheduledTweet(ctx, strings.TrimPrefix(id, "sched-"))
		}
	}
	return d.transport.DeleteTweet(ctx, id)
}

// -----------------------------------------------------------------------------
// 6. EngagementPort
// -----------------------------------------------------------------------------

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	comments, next, err := d.transport.ListReplies(ctx, req.ContentID, maxInt32(req.PageSize, 20), req.PageToken)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	for i := range comments {
		comments[i].AccountID = d.cfg.AccountID
	}
	return provider.ListCommentsResult{Comments: comments, NextPageToken: next}, nil
}

func (d *Driver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.Comment{}, err
	}
	c, err := d.transport.ReplyTweet(ctx, req)
	if err != nil {
		return domain.Comment{}, err
	}
	c.AccountID = d.cfg.AccountID
	return c, nil
}

func (d *Driver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if err := d.requireAuthTicket(); err != nil {
		return err
	}
	return d.transport.DeleteReply(ctx, req.CommentID)
}

func (d *Driver) PinComment(_ context.Context, _ provider.PinCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web does not support PinComment")
}

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireAuthTicket(); err != nil {
		return false, err
	}
	if strings.EqualFold(strings.TrimSpace(req.SubjectKind), "message") {
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web does not support DM message reactions")
	}
	reaction := strings.ToLower(strings.TrimSpace(req.Reaction))
	if reaction == "" {
		reaction = "like"
	}
	switch reaction {
	case "like", "favorite", "retweet", "repost":
		return d.transport.SetReaction(ctx, req.SubjectID, reaction, req.Active)
	default:
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web only supports like and retweet reactions")
	}
}

// -----------------------------------------------------------------------------
// 7. MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.MediaRef{}, err
	}
	data := req.Ref.InlineBytes
	mime := req.Ref.MimeType
	filename := req.Ref.Filename
	if len(data) == 0 && req.Ref.BlobSHA256 != "" && d.host.ResolveBlob != nil {
		resolved, meta, err := d.host.ResolveBlob(ctx, req.Ref.BlobSHA256)
		if err != nil {
			return domain.MediaRef{}, domain.NormalizeError(err)
		}
		data = resolved
		if mime == "" {
			mime = meta.MimeType
		}
		if filename == "" {
			filename = meta.Filename
		}
	}
	if len(data) == 0 {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "inline_bytes or resolvable blob_sha256 is required for UploadMedia")
	}
	alt := ""
	if alts := extraStringSlice(req.Extras, "x.media_alt_texts"); len(alts) > 0 {
		alt = alts[0]
	}
	return d.transport.UploadMedia(ctx, filename, mime, data, alt)
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireReadable(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if len(ref.InlineBytes) > 0 {
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: sha256Hex(ref.InlineBytes),
			MimeType:   defaultStr(ref.MimeType, "application/octet-stream"),
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
			AccountID:  d.cfg.AccountID,
			CreatedAt:  d.now(),
		}, nil
	}
	if ref.BlobSHA256 != "" && d.host.ResolveBlob != nil {
		data, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
		if err != nil {
			return nil, domain.BlobMeta{}, domain.NormalizeError(err)
		}
		if meta.BlobSHA256 == "" {
			meta.BlobSHA256 = ref.BlobSHA256
		}
		if meta.MimeType == "" {
			meta.MimeType = defaultStr(ref.MimeType, "application/octet-stream")
		}
		if meta.Filename == "" {
			meta.Filename = ref.Filename
		}
		if meta.SizeBytes == 0 {
			meta.SizeBytes = int64(len(data))
		}
		meta.AccountID = d.cfg.AccountID
		return io.NopCloser(bytes.NewReader(data)), meta, nil
	}
	rc, meta, err := d.transport.DownloadMedia(ctx, ref)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	meta.AccountID = d.cfg.AccountID
	return rc, meta, nil
}

func (d *Driver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireReadable(); err != nil {
		return domain.MediaRef{}, err
	}
	return d.transport.ResolveMediaRef(ctx, ref)
}

// -----------------------------------------------------------------------------
// 8. AnalyticsPort
// -----------------------------------------------------------------------------

func (d *Driver) GetAccountMetrics(ctx context.Context, _ provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	snap, err := d.transport.GetAccountMetrics(ctx)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	snap.AccountID = d.cfg.AccountID
	return snap, nil
}

func (d *Driver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireReadable(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	snap, err := d.transport.GetTweetMetrics(ctx, req.ContentID)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	snap.AccountID = d.cfg.AccountID
	return snap, nil
}

// -----------------------------------------------------------------------------
// 10. ProfilePort
// -----------------------------------------------------------------------------

func (d *Driver) GetOwnProfile(ctx context.Context, _ provider.GetOwnProfileRequest) (domain.OwnProfile, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.OwnProfile{}, err
	}
	prof, err := d.transport.GetOwnProfile(ctx)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	prof.AccountID = d.cfg.AccountID
	return prof, nil
}

func (d *Driver) UpdateOwnProfile(ctx context.Context, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.OwnProfile{}, err
	}
	if req.Avatar != nil && len(req.Avatar.InlineBytes) == 0 && req.Avatar.BlobSHA256 != "" && d.host.ResolveBlob != nil {
		resolved, meta, err := d.host.ResolveBlob(ctx, req.Avatar.BlobSHA256)
		if err != nil {
			return domain.OwnProfile{}, domain.NormalizeError(err)
		}
		av := *req.Avatar
		av.InlineBytes = resolved
		av.BlobSHA256 = ""
		if av.MimeType == "" {
			av.MimeType = meta.MimeType
		}
		if av.Filename == "" {
			av.Filename = meta.Filename
		}
		req.Avatar = &av
	}
	prof, err := d.transport.UpdateOwnProfile(ctx, req)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	prof.AccountID = d.cfg.AccountID
	return prof, nil
}

func (d *Driver) GetTextStatus(_ context.Context) (domain.TextStatus, error) {
	return domain.TextStatus{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web does not support GetTextStatus")
}

func (d *Driver) SetTextStatus(_ context.Context, _ provider.SetTextStatusRequest) (domain.TextStatus, error) {
	return domain.TextStatus{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web does not support SetTextStatus")
}

func (d *Driver) ClearTextStatus(_ context.Context) error {
	return domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web does not support ClearTextStatus")
}

func (d *Driver) SetTyping(_ context.Context, _ provider.SetTypingRequest) (provider.SetTypingResult, error) {
	return provider.SetTypingResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web does not support SetTyping")
}

// -----------------------------------------------------------------------------
// 12. FeedPort
// -----------------------------------------------------------------------------

func (d *Driver) ListFeed(ctx context.Context, req provider.ListFeedRequest) (provider.ListFeedResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListFeedResult{}, err
	}
	size := maxInt32(req.PageSize, 20)
	kind := strings.ToLower(strings.TrimSpace(req.FeedKind))
	listID := extraString(req.Extras, "x.list_id")

	switch {
	case strings.TrimSpace(req.Query) != "":
		if err := d.requireAuthTicket(); err != nil {
			return provider.ListFeedResult{}, err
		}
		product := defaultStr(extraString(req.Extras, "x.search_product"), "Latest")
		items, next, err := d.transport.SearchTweets(ctx, req.Query, product, size, req.PageToken)
		if err != nil {
			return provider.ListFeedResult{}, err
		}
		for i := range items {
			items[i].AccountID = d.cfg.AccountID
		}
		return provider.ListFeedResult{Items: items, NextPageToken: next}, nil

	case listID != "":
		if err := d.requireAuthTicket(); err != nil {
			return provider.ListFeedResult{}, err
		}
		items, next, err := d.transport.ListListTimeline(ctx, listID, size, req.PageToken)
		if err != nil {
			return provider.ListFeedResult{}, err
		}
		for i := range items {
			items[i].AccountID = d.cfg.AccountID
		}
		return provider.ListFeedResult{Items: items, NextPageToken: next}, nil

	case kind == "likes":
		if err := d.requireAuthTicket(); err != nil {
			return provider.ListFeedResult{}, err
		}
		items, next, err := d.transport.ListUserLikes(ctx, req.AuthorID, size, req.PageToken)
		if err != nil {
			return provider.ListFeedResult{}, err
		}
		for i := range items {
			items[i].AccountID = d.cfg.AccountID
		}
		return provider.ListFeedResult{Items: items, NextPageToken: next}, nil

	case kind == "for_you" || kind == "following" || kind == "home":
		if err := d.requireAuthTicket(); err != nil {
			return provider.ListFeedResult{}, err
		}
		items, next, err := d.transport.ListHomeTimeline(ctx, kind, size, req.PageToken)
		if err != nil {
			return provider.ListFeedResult{}, err
		}
		for i := range items {
			items[i].AccountID = d.cfg.AccountID
		}
		return provider.ListFeedResult{Items: items, NextPageToken: next}, nil

	case kind == "watch" || kind == "subscriptions":
		return d.aggregateWatchFeed(ctx, size, kind)

	case strings.TrimSpace(req.AuthorID) != "":
		mode := d.xCfg.FeedMode
		if kind == "all" || kind == "originals" || kind == "highlights" {
			mode = kind
		}
		items, next, err := d.transport.ListUserTweets(ctx, req.AuthorID, mode, size, req.PageToken)
		if err != nil {
			return provider.ListFeedResult{}, err
		}
		for i := range items {
			items[i].AccountID = d.cfg.AccountID
		}
		return provider.ListFeedResult{Items: items, NextPageToken: next}, nil
	}

	d.mu.RLock()
	authed := d.authed
	d.mu.RUnlock()
	if authed {
		items, next, err := d.transport.ListHomeTimeline(ctx, "for_you", size, req.PageToken)
		if err != nil {
			return provider.ListFeedResult{}, err
		}
		for i := range items {
			items[i].AccountID = d.cfg.AccountID
		}
		return provider.ListFeedResult{Items: items, NextPageToken: next}, nil
	}
	if len(d.watchHandles()) > 0 {
		return d.aggregateWatchFeed(ctx, size, kind)
	}
	return provider.ListFeedResult{Items: []domain.Publication{}}, nil
}

func (d *Driver) aggregateWatchFeed(ctx context.Context, size int32, kind string) (provider.ListFeedResult, error) {
	handles := d.watchHandles()
	mode := d.xCfg.FeedMode
	if kind == "all" || kind == "originals" || kind == "highlights" {
		mode = kind
	}
	return provider.AggregateFeed(ctx, d.cfg.AccountID, handles, size, func(ctx context.Context, target string) ([]domain.Publication, error) {
		items, _, err := d.transport.ListUserTweets(ctx, target, mode, size, "")
		return items, err
	})
}

func (d *Driver) GetFeedItem(ctx context.Context, req provider.GetFeedItemRequest) (domain.Publication, error) {
	if err := d.requireReadable(); err != nil {
		return domain.Publication{}, err
	}
	pub, err := d.transport.GetTweetDetail(ctx, req.ItemID)
	if err != nil {
		return domain.Publication{}, err
	}
	pub.AccountID = d.cfg.AccountID
	return pub, nil
}

func (d *Driver) PinFeedItem(ctx context.Context, req provider.PinFeedItemRequest) (domain.Publication, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.Publication{}, err
	}
	pub, err := d.transport.PinTweet(ctx, req.ItemID, req.Pinned)
	if err != nil {
		return domain.Publication{}, err
	}
	pub.AccountID = d.cfg.AccountID
	return pub, nil
}

func (d *Driver) ReadArticle(ctx context.Context, req provider.ReadArticleRequest) (domain.ArticleContent, error) {
	if err := d.requireReadable(); err != nil {
		return domain.ArticleContent{}, err
	}
	return d.transport.ReadArticle(ctx, req.SourceID)
}

func (d *Driver) ListSubscriptions(ctx context.Context, req provider.ListSubscriptionsRequest) (provider.ListSubscriptionsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	seen := make(map[string]struct{})
	var out []domain.Subscription

	d.mu.RLock()
	authed := d.authed
	for _, s := range d.watchMap {
		if req.Kind != "" && req.Kind != s.Kind {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(s.SubscriptionID+" "+s.Name+" "+s.Handle), q) {
			continue
		}
		seen[strings.ToLower(s.SubscriptionID)] = struct{}{}
		out = append(out, s)
	}
	d.mu.RUnlock()

	var next string
	if authed {
		subs, tok, err := d.transport.ListFollowing(ctx, "", maxInt32(req.PageSize, 20), req.PageToken)
		if err != nil {
			return provider.ListSubscriptionsResult{}, err
		}
		next = tok
		for _, s := range subs {
			if req.Kind != "" && req.Kind != s.Kind {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(s.SubscriptionID+" "+s.Name+" "+s.Handle), q) {
				continue
			}
			if _, ok := seen[strings.ToLower(s.SubscriptionID)]; ok {
				continue
			}
			seen[strings.ToLower(s.SubscriptionID)] = struct{}{}
			s.AccountID = d.cfg.AccountID
			out = append(out, s)
		}
	}

	slices.SortFunc(out, func(a, b domain.Subscription) int {
		return strings.Compare(a.SubscriptionID, b.SubscriptionID)
	})
	return provider.ListSubscriptionsResult{Subscriptions: out, NextPageToken: next}, nil
}

func (d *Driver) HandleSubscription(ctx context.Context, req provider.HandleSubscriptionRequest) (provider.HandleSubscriptionResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	handle := normalizeHandle(defaultStr(req.SubscriptionID, req.TargetRef))
	if handle == "" {
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrInvalidArgument, "subscription_id or target_ref is required")
	}
	key := strings.ToLower(handle)
	d.mu.RLock()
	authed := d.authed
	d.mu.RUnlock()

	switch req.Action {
	case domain.SubscriptionActionFollow:
		sub := domain.Subscription{
			SubscriptionID: handle,
			AccountID:      d.cfg.AccountID,
			Platform:       Platform,
			Name:           "@" + handle,
			Handle:         handle,
			Kind:           "user",
		}
		if authed {
			remoteSub, err := d.transport.FollowUser(ctx, handle)
			if err != nil {
				return provider.HandleSubscriptionResult{}, err
			}
			remoteSub.AccountID = d.cfg.AccountID
			sub = remoteSub
		}
		d.mu.Lock()
		d.watchMap[key] = sub
		d.ensurePollerLocked()
		d.mu.Unlock()
		return provider.HandleSubscriptionResult{Handled: true, Subscription: &sub}, nil

	case domain.SubscriptionActionUnfollow:
		if authed {
			if err := d.transport.UnfollowUser(ctx, handle); err != nil {
				return provider.HandleSubscriptionResult{}, err
			}
		}
		d.mu.Lock()
		delete(d.watchMap, key)
		d.mu.Unlock()
		d.poller.forget(key)
		return provider.HandleSubscriptionResult{Handled: true}, nil

	default:
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.personal_web only supports follow/unfollow subscription actions")
	}
}

// -----------------------------------------------------------------------------
// 13. CollectionPort (Bookmarks)
// -----------------------------------------------------------------------------

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.requireAuthTicket(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	folderID := strings.TrimSpace(req.Tag)
	items, next, err := d.transport.ListBookmarks(ctx, folderID, maxInt32(req.PageSize, 20), req.PageToken)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	var out []domain.CollectionItem
	for _, it := range items {
		if q != "" && !strings.Contains(strings.ToLower(it.Title+" "+it.Text), q) {
			continue
		}
		it.AccountID = d.cfg.AccountID
		out = append(out, it)
	}
	return provider.ListCollectionsResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.CollectionItem{}, err
	}
	it, err := d.transport.GetBookmark(ctx, itemID)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	it.AccountID = d.cfg.AccountID
	return it, nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.CollectionItem{}, err
	}
	it, err := d.transport.AddBookmark(ctx, req)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	it.AccountID = d.cfg.AccountID
	return it, nil
}

func (d *Driver) UpdateCollection(ctx context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireAuthTicket(); err != nil {
		return domain.CollectionItem{}, err
	}
	if mem, ok := d.transport.(*MemoryTransport); ok {
		it, err := mem.updateBookmark(req, d.now())
		if err != nil {
			return domain.CollectionItem{}, err
		}
		it.AccountID = d.cfg.AccountID
		return it, nil
	}
	return domain.CollectionItem{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"x.personal_web bookmarks do not support updating remote metadata or tags; use CreateCollection or DeleteCollection",
	)
}

func applyTagUpdates(existing, add, remove []string) []string {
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
	if err := d.requireAuthTicket(); err != nil {
		return err
	}
	return d.transport.DeleteBookmark(ctx, itemID)
}

func (d *Driver) ListCollectionTags(ctx context.Context) ([]domain.CollectionTag, error) {
	if err := d.requireAuthTicket(); err != nil {
		return nil, err
	}
	return d.transport.ListBookmarkFolders(ctx)
}
