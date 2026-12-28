package douyinpersonal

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
	if req.Method == "cookie" || req.Method == "code" {
		ch := domain.AuthChallenge{
			SessionID: "dy-cookie-" + strconv.FormatInt(d.now().UnixNano(), 10),
			AccountID: d.cfg.AccountID,
			Kind:      domain.AuthStepKindCookie,
			Prompt:    "Submit a logged-in Douyin Cookie header (or fields[cookie]/fields[ms_token])",
			ExpiresAt: d.now().Add(10 * time.Minute),
		}
		d.mu.Lock()
		d.activeAuth = ch
		d.mu.Unlock()
		return ch, nil
	}
	qr, err := d.transport.GetQRCode(ctx)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	ch := domain.AuthChallenge{
		SessionID:   qr.Token,
		AccountID:   d.cfg.AccountID,
		Kind:        domain.AuthStepKindQRCode,
		Prompt:      "Scan the QR code with the Douyin app to sign in",
		QRCodeURL:   qr.QRCodeURL,
		QRCodePNG:   qr.QRCodePNG,
		ChallengeID: qr.Token,
		ExpiresAt:   qr.ExpiresAt,
	}
	d.mu.Lock()
	d.activeQR = qr.Token
	d.activeAuth = ch
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	hasCookieFields := sub.Fields != nil && (strings.TrimSpace(sub.Fields["cookie"]) != "" || strings.TrimSpace(sub.Fields["ms_token"]) != "")
	if sub.Kind == domain.AuthStepKindCookie || strings.TrimSpace(sub.Secret) != "" || strings.TrimSpace(sub.Code) != "" || hasCookieFields {
		cookie := strings.TrimSpace(sub.Secret)
		if cookie == "" {
			cookie = strings.TrimSpace(sub.Code)
		}
		if cookie == "" && sub.Fields != nil {
			cookie = strings.TrimSpace(sub.Fields["cookie"])
		}
		creds := WebCredentials{Cookie: cookie}
		if sub.Fields != nil {
			creds.MSToken = strings.TrimSpace(sub.Fields["ms_token"])
			creds.TTWID = strings.TrimSpace(sub.Fields["ttwid"])
			creds.WebID = strings.TrimSpace(sub.Fields["web_id"])
			creds.SecUID = strings.TrimSpace(sub.Fields["sec_uid"])
			creds.BDTicketGuardClientData = strings.TrimSpace(sub.Fields["bd_ticket_guard_client_data"])
			creds.BDTicketGuardREEPublicKey = strings.TrimSpace(sub.Fields["bd_ticket_guard_ree_public_key"])
			creds.SessionDTrait = strings.TrimSpace(sub.Fields["session_dtrait"])
		}
		if creds.Cookie == "" && creds.MSToken == "" && creds.TTWID == "" {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "cookie or ms_token is required")
		}
		if err := d.transport.SetCredentials(ctx, creds); err != nil {
			return domain.AuthChallenge{}, err
		}
		ch := domain.AuthChallenge{
			SessionID: sub.SessionID,
			AccountID: d.cfg.AccountID,
			Kind:      domain.AuthStepKindCompleted,
			Prompt:    "Douyin session credentials accepted",
		}
		d.mu.Lock()
		if creds.Cookie != "" {
			d.webCfg.Cookie = creds.Cookie
		}
		if creds.MSToken != "" {
			d.webCfg.MSToken = creds.MSToken
		}
		if creds.TTWID != "" {
			d.webCfg.TTWID = creds.TTWID
		}
		if creds.WebID != "" {
			d.webCfg.WebID = creds.WebID
		}
		if creds.SecUID != "" {
			d.webCfg.SecUID = creds.SecUID
		}
		d.authed = true
		d.lastErr = ""
		d.activeAuth = ch
		d.ensurePollerLocked()
		d.mu.Unlock()
		return ch, nil
	}

	token := sub.SessionID
	if token == "" {
		token = sub.ChallengeID
	}
	if token == "" {
		d.mu.RLock()
		token = d.activeQR
		d.mu.RUnlock()
	}
	if token == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "missing QR session_id")
	}
	st, err := d.transport.CheckQRCode(ctx, token)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	kind := domain.AuthStepKindQRCode
	switch st.Status {
	case "confirmed":
		kind = domain.AuthStepKindCompleted
		d.mu.Lock()
		d.authed = true
		d.lastErr = ""
		if st.Cookie != "" {
			d.webCfg.Cookie = st.Cookie
		}
		if st.SecUID != "" {
			d.webCfg.SecUID = st.SecUID
		}
		d.ensurePollerLocked()
		d.mu.Unlock()
	case "expired":
		kind = domain.AuthStepKindFailed
	}
	ch := domain.AuthChallenge{
		SessionID:    token,
		AccountID:    d.cfg.AccountID,
		Kind:         kind,
		Prompt:       st.StatusDesc,
		ChallengeID:  token,
		ErrorMessage: st.StatusDesc,
	}
	d.mu.Lock()
	d.activeAuth = ch
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	ch := make(chan domain.AuthChallenge, 4)
	d.mu.RLock()
	initial := d.activeAuth
	d.mu.RUnlock()
	if initial.SessionID == "" {
		initial = domain.AuthChallenge{
			SessionID: sessionID,
			AccountID: d.cfg.AccountID,
			Kind:      domain.AuthStepKindQRCode,
		}
	}
	ch <- initial
	go func() {
		defer close(ch)
		<-ctx.Done()
	}()
	return ch, nil
}

func (d *Driver) Logout(ctx context.Context) error {
	if err := d.transport.Logout(ctx); err != nil {
		return err
	}
	d.stopPoller()
	d.mu.Lock()
	d.authed = false
	d.webCfg.Cookie = ""
	d.webCfg.MSToken = ""
	d.webCfg.TTWID = ""
	d.activeQR = ""
	d.mu.Unlock()
	return nil
}

// -----------------------------------------------------------------------------
// 2. MessagingPort
// -----------------------------------------------------------------------------

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	shareID := extraString(req.Extras, "douyin.share_aweme_id")
	msg, err := d.transport.SendMessage(ctx, req.TargetID, req.Text, "", shareID)
	if err != nil {
		return domain.Message{}, err
	}
	return d.toDomainMessage(msg), nil
}

func (d *Driver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	shareID := extraString(req.Extras, "douyin.share_aweme_id")
	msg, err := d.transport.SendMessage(ctx, req.TargetID, req.Text, req.ReplyToMessageID, shareID)
	if err != nil {
		return domain.Message{}, err
	}
	out := d.toDomainMessage(msg)
	out.ReplyToMessageID = req.ReplyToMessageID
	return out, nil
}

func (d *Driver) RecallMessage(_ context.Context, _ provider.RecallMessageRequest) error {
	return domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web does not support RecallMessage")
}

func (d *Driver) EditMessage(_ context.Context, _ provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web does not support EditMessage")
}

func (d *Driver) ForwardMessage(_ context.Context, _ provider.ForwardMessageRequest) ([]domain.Message, error) {
	return nil, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web does not support ForwardMessage")
}

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	msgs, next, err := d.transport.ListMessages(ctx, req.TargetID, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	out := make([]domain.Message, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, d.toDomainMessage(m))
	}
	return provider.ListMessagesResult{Messages: out, NextPageToken: next}, nil
}

func (d *Driver) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	return d.transport.MarkRead(ctx, req.TargetID, req.UpToMessageID)
}

func (d *Driver) toDomainMessage(m WebIMMessage) domain.Message {
	var extras domain.Extras
	if m.ShareAwemeID != "" {
		extras = domain.Extras{"douyin.share_aweme_id": m.ShareAwemeID}
	}
	return domain.Message{
		MessageID:        m.MessageID,
		AccountID:        d.cfg.AccountID,
		Platform:         Platform,
		TargetID:         m.ConversationID,
		TargetKind:       domain.TargetKindUser,
		SenderID:         m.SenderID,
		SenderName:       m.SenderName,
		Kind:             domain.MessageKindText,
		Text:             m.Text,
		ReplyToMessageID: m.ReplyToID,
		IsOutgoing:       m.IsOutgoing,
		Timestamp:        m.Timestamp,
		Extras:           extras,
	}
}

// -----------------------------------------------------------------------------
// 3. DirectoryPort
// -----------------------------------------------------------------------------

func (d *Driver) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListTargetsResult{}, err
	}
	convs, next, err := d.transport.ListConversations(ctx, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListTargetsResult{}, err
	}
	out := make([]domain.Target, 0, len(convs))
	for _, c := range convs {
		out = append(out, domain.Target{
			TargetID:       c.ConversationID,
			AccountID:      d.cfg.AccountID,
			Platform:       Platform,
			Kind:           domain.TargetKindUser,
			Name:           c.Name,
			AvatarURL:      c.AvatarURL,
			UnreadCount:    c.UnreadCount,
			LastActivityAt: c.UpdatedAt,
		})
	}
	return provider.ListTargetsResult{Targets: out, NextPageToken: next}, nil
}

func (d *Driver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Contact{}, err
	}
	u, err := d.transport.GetUserProfile(ctx, contactID)
	if err != nil {
		return domain.Contact{}, err
	}
	return d.toDomainContact(u), nil
}

func (d *Driver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if err := d.requireOnline(); err != nil {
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
	return domain.Contact{}, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web does not support SetContactAlias")
}

func (d *Driver) SyncDirectory(ctx context.Context, _ provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	convs, _, err := d.transport.ListConversations(ctx, 50, "")
	if err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	followings, _, _ := d.transport.ListFollowing(ctx, d.webCfg.SecUID, 50, "")
	return provider.SyncDirectoryResult{
		ContactsSynced: int32(len(followings)),
		TargetsSynced:  int32(len(convs)),
		SyncedAt:       d.now(),
	}, nil
}

func (d *Driver) HandleFriendship(_ context.Context, _ provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return provider.HandleFriendshipResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web does not support HandleFriendship")
}

func (d *Driver) toDomainContact(u WebUserProfile) domain.Contact {
	id := u.SecUID
	if id == "" {
		id = u.UID
	}
	return domain.Contact{
		ContactID: id,
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		Name:      u.Nickname,
		Handle:    u.ShortID,
		AvatarURL: u.AvatarURL,
		Bio:       u.Signature,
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
	return d.publishInternal(ctx, req.Kind, req.Title, req.Body, req.Media, req.Tags, req.Visibility, time.Time{}, req.DraftID)
}

func (d *Driver) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	if err := d.requireOnline(); err != nil {
		return domain.ContentDraft{}, err
	}
	mediaURIs, err := d.prepareMediaURIs(ctx, req.Kind, req.Media)
	if err != nil {
		return domain.ContentDraft{}, err
	}
	vis := visibilityToInt(req.Visibility)
	awKind := awemeKindFor(req.Kind, len(mediaURIs))
	aw, err := d.transport.SaveDraft(ctx, awKind, req.Title, req.Body, mediaURIs, req.Tags, vis)
	if err != nil {
		return domain.ContentDraft{}, err
	}
	return domain.ContentDraft{
		DraftID:    defaultStr(aw.AwemeID, "draft-"+strconv.FormatInt(d.now().UnixNano(), 10)),
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		Kind:       req.Kind,
		Title:      req.Title,
		Body:       req.Body,
		Media:      req.Media,
		Tags:       req.Tags,
		Visibility: req.Visibility,
		CreatedAt:  aw.CreatedAt,
		UpdatedAt:  aw.CreatedAt,
	}, nil
}

func (d *Driver) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	return d.publishInternal(ctx, req.Kind, req.Title, req.Body, req.Media, req.Tags, req.Visibility, req.ScheduledAt, req.DraftID)
}

func (d *Driver) resolveMediaBytes(ctx context.Context, ref domain.MediaRef) ([]byte, string, string, error) {
	data := ref.InlineBytes
	filename := ref.Filename
	mimeType := ref.MimeType
	if len(data) == 0 && ref.BlobSHA256 != "" && d.host.ResolveBlob != nil {
		resolved, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
		if err != nil {
			return nil, "", "", err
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

func (d *Driver) prepareMediaURIs(ctx context.Context, kind domain.ContentKind, media []domain.MediaRef) ([]string, error) {
	mediaURIs := make([]string, 0, len(media))
	for _, ref := range media {
		if len(ref.InlineBytes) > 0 || (ref.BlobSHA256 != "" && d.host.ResolveBlob != nil) {
			data, filename, mimeType, err := d.resolveMediaBytes(ctx, ref)
			if err != nil {
				return nil, err
			}
			obj, err := d.transport.UploadMedia(ctx, filename, mimeType, data, string(kind))
			if err != nil {
				return nil, err
			}
			mediaURIs = append(mediaURIs, obj.URI)
		} else if ref.RemoteURL != "" {
			mediaURIs = append(mediaURIs, ref.RemoteURL)
		} else if ref.BlobSHA256 != "" {
			mediaURIs = append(mediaURIs, ref.BlobSHA256)
		}
	}
	return mediaURIs, nil
}

func visibilityToInt(visibility string) int {
	switch visibility {
	case "private":
		return 1
	case "friends":
		return 2
	default:
		return 0
	}
}

func awemeKindFor(kind domain.ContentKind, mediaCount int) string {
	if kind == domain.ContentKindVideo {
		return "video"
	}
	if mediaCount == 1 && kind == domain.ContentKindPost {
		return "image"
	}
	return "gallery"
}

func (d *Driver) publishInternal(ctx context.Context, kind domain.ContentKind, title, body string, media []domain.MediaRef, tags []string, visibility string, scheduledAt time.Time, draftID string) (domain.Publication, error) {
	mediaURIs, err := d.prepareMediaURIs(ctx, kind, media)
	if err != nil {
		return domain.Publication{}, err
	}
	vis := visibilityToInt(visibility)
	awKind := awemeKindFor(kind, len(mediaURIs))
	aw, err := d.transport.CreateAweme(ctx, awKind, title, body, mediaURIs, tags, vis, scheduledAt)
	if err != nil {
		return domain.Publication{}, err
	}
	pub := d.toDomainPublication(aw)
	pub.DraftID = draftID
	pub.Kind = kind
	return pub, nil
}

func (d *Driver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	aw, err := d.transport.GetAwemeDetail(ctx, publicationID)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toDomainPublication(aw), nil
}

func (d *Driver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	id := req.RemoteID
	if id == "" {
		id = req.PublicationID
	}
	return d.transport.DeleteAweme(ctx, id)
}

func (d *Driver) toDomainPublication(aw WebAweme) domain.Publication {
	status := domain.PublishStatusPublished
	switch aw.Status {
	case "draft":
		status = domain.PublishStatusDraft
	case "scheduled":
		status = domain.PublishStatusScheduled
	case "deleted":
		status = domain.PublishStatusDeleted
	}
	kind := domain.ContentKindPost
	if aw.Kind == "video" {
		kind = domain.ContentKindVideo
	}
	media := make([]domain.MediaRef, 0, len(aw.MediaURLs))
	for _, u := range aw.MediaURLs {
		media = append(media, domain.MediaRef{RemoteURL: u})
	}
	var cover *domain.MediaRef
	if aw.CoverURL != "" {
		cover = &domain.MediaRef{RemoteURL: aw.CoverURL}
	}
	var extras domain.Extras
	if aw.Pinned {
		extras = domain.Extras{"douyin.pinned": true}
	}
	return domain.Publication{
		PublicationID: aw.AwemeID,
		AccountID:     d.cfg.AccountID,
		Platform:      Platform,
		Kind:          kind,
		Status:        status,
		RemoteID:      aw.AwemeID,
		RemoteURL:     aw.ShareURL,
		AuthorID:      defaultStr(aw.AuthorSecUID, aw.AuthorID),
		AuthorName:    aw.AuthorName,
		Title:         aw.Title,
		Body:          aw.Desc,
		Media:         media,
		Cover:         cover,
		Tags:          aw.Tags,
		ScheduledAt:   aw.ScheduledAt,
		PublishedAt:   aw.CreatedAt,
		CreatedAt:     aw.CreatedAt,
		UpdatedAt:     aw.CreatedAt,
		Extras:        extras,
	}
}

// -----------------------------------------------------------------------------
// 6. EngagementPort
// -----------------------------------------------------------------------------

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	list, next, err := d.transport.ListComments(ctx, req.ContentID, req.ParentCommentID, req.PageSize, req.PageToken)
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
	c, err := d.transport.PublishComment(ctx, req.ContentID, req.ParentCommentID, req.Text)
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
	if req.SubjectKind == "comment" {
		return d.transport.SetCommentDigg(ctx, req.TargetID, req.SubjectID, req.Active)
	}
	return d.transport.SetAwemeDigg(ctx, req.SubjectID, req.Active)
}

func (d *Driver) toDomainComment(c WebComment) domain.Comment {
	return domain.Comment{
		CommentID:       c.CommentID,
		AccountID:       d.cfg.AccountID,
		Platform:        Platform,
		ContentID:       c.AwemeID,
		ParentCommentID: c.ParentCommentID,
		AuthorID:        c.AuthorID,
		AuthorName:      c.AuthorName,
		AuthorAvatarURL: c.AuthorAvatarURL,
		Text:            c.Text,
		LikeCount:       c.DiggCount,
		ReplyCount:      c.ReplyCount,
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
	data, filename, mimeType, err := d.resolveMediaBytes(ctx, req.Ref)
	if err != nil {
		return domain.MediaRef{}, err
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
	if err := d.requireOnline(); err != nil {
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
			return nil, domain.BlobMeta{}, err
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
	if err := d.requireOnline(); err != nil {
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
	prof, err := d.transport.GetSelfProfile(ctx)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	return domain.MetricSnapshot{
		SubjectID:  defaultStr(prof.SecUID, d.cfg.AccountID),
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		CapturedAt: d.now(),
		Counters: map[string]float64{
			"followers":  float64(prof.FollowerCount),
			"following":  float64(prof.FollowingCount),
			"likes":      float64(prof.TotalFavorited),
			"work_count": float64(prof.AwemeCount),
		},
	}, nil
}

func (d *Driver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	aw, err := d.transport.GetAwemeDetail(ctx, req.ContentID)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	return domain.MetricSnapshot{
		SubjectID:  aw.AwemeID,
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		CapturedAt: d.now(),
		Counters: map[string]float64{
			"plays":    float64(aw.PlayCount),
			"likes":    float64(aw.DiggCount),
			"comments": float64(aw.CommentCount),
			"shares":   float64(aw.ShareCount),
			"collects": float64(aw.CollectCount),
		},
	}, nil
}

// -----------------------------------------------------------------------------
// 10. ProfilePort
// -----------------------------------------------------------------------------

func (d *Driver) GetOwnProfile(ctx context.Context, _ provider.GetOwnProfileRequest) (domain.OwnProfile, error) {
	if err := d.requireOnline(); err != nil {
		return domain.OwnProfile{}, err
	}
	prof, err := d.transport.GetSelfProfile(ctx)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	return domain.OwnProfile{
		AccountID:   d.cfg.AccountID,
		UserID:      prof.UID,
		Handle:      prof.ShortID,
		DisplayName: prof.Nickname,
		Bio:         prof.Signature,
		AvatarURL:   prof.AvatarURL,
		Extras: domain.Extras{
			"douyin.sec_uid":         prof.SecUID,
			"douyin.follower_count":  prof.FollowerCount,
			"douyin.following_count": prof.FollowingCount,
			"douyin.aweme_count":     prof.AwemeCount,
		},
	}, nil
}

func (d *Driver) UpdateOwnProfile(ctx context.Context, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	if err := d.requireOnline(); err != nil {
		return domain.OwnProfile{}, err
	}
	var displayName, bio, avatarURL string
	if req.DisplayName != nil {
		displayName = *req.DisplayName
	}
	if req.Bio != nil {
		bio = *req.Bio
	}
	if req.Avatar != nil {
		avatarURL = req.Avatar.RemoteURL
	}
	prof, err := d.transport.UpdateSelfProfile(ctx, displayName, bio, avatarURL)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	return domain.OwnProfile{
		AccountID:   d.cfg.AccountID,
		UserID:      prof.UID,
		Handle:      prof.ShortID,
		DisplayName: prof.Nickname,
		Bio:         prof.Signature,
		AvatarURL:   prof.AvatarURL,
		SyncedAt:    d.now(),
		Extras:      domain.Extras{"douyin.sec_uid": prof.SecUID},
	}, nil
}

func (d *Driver) GetTextStatus(_ context.Context) (domain.TextStatus, error) {
	return domain.TextStatus{}, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web does not support GetTextStatus")
}

func (d *Driver) SetTextStatus(_ context.Context, _ provider.SetTextStatusRequest) (domain.TextStatus, error) {
	return domain.TextStatus{}, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web does not support SetTextStatus")
}

func (d *Driver) ClearTextStatus(_ context.Context) error {
	return domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web does not support ClearTextStatus")
}

func (d *Driver) SetTyping(_ context.Context, _ provider.SetTypingRequest) (provider.SetTypingResult, error) {
	return provider.SetTypingResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web does not support SetTyping")
}

// -----------------------------------------------------------------------------
// 12. FeedPort (FeedRead, FeedPin, SubscriptionRead, SubscriptionWrite)
// -----------------------------------------------------------------------------

func (d *Driver) ListFeed(ctx context.Context, req provider.ListFeedRequest) (provider.ListFeedResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListFeedResult{}, err
	}
	sortType := extraString(req.Extras, "douyin.search_sort")
	pubTime := extraString(req.Extras, "douyin.publish_time")
	items, next, err := d.transport.ListFeed(ctx, req.AuthorID, req.Query, sortType, pubTime, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListFeedResult{}, err
	}
	out := make([]domain.Publication, 0, len(items))
	for _, aw := range items {
		out = append(out, d.toDomainPublication(aw))
	}
	return provider.ListFeedResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) GetFeedItem(ctx context.Context, req provider.GetFeedItemRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	aw, err := d.transport.GetAwemeDetail(ctx, req.ItemID)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toDomainPublication(aw), nil
}

func (d *Driver) PinFeedItem(ctx context.Context, req provider.PinFeedItemRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	aw, err := d.transport.PinAweme(ctx, req.ItemID, req.Pinned)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toDomainPublication(aw), nil
}

func (d *Driver) ReadArticle(_ context.Context, _ provider.ReadArticleRequest) (domain.ArticleContent, error) {
	return domain.ArticleContent{}, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web does not support ReadArticle")
}

func (d *Driver) ListSubscriptions(ctx context.Context, req provider.ListSubscriptionsRequest) (provider.ListSubscriptionsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	users, next, err := d.transport.ListFollowing(ctx, d.webCfg.SecUID, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	out := make([]domain.Subscription, 0, len(users))
	for _, u := range users {
		out = append(out, d.toDomainSubscription(u))
	}
	return provider.ListSubscriptionsResult{Subscriptions: out, NextPageToken: next}, nil
}

func (d *Driver) HandleSubscription(ctx context.Context, req provider.HandleSubscriptionRequest) (provider.HandleSubscriptionResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	target := req.SubscriptionID
	if target == "" {
		target = req.TargetRef
	}
	if target == "" {
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrInvalidArgument, "subscription_id or target_ref is required")
	}
	switch req.Action {
	case domain.SubscriptionActionFollow:
		u, err := d.transport.SetFollow(ctx, target, true)
		if err != nil {
			return provider.HandleSubscriptionResult{}, err
		}
		d.mu.Lock()
		d.watchMap[target] = struct{}{}
		d.ensurePollerLocked()
		d.mu.Unlock()
		sub := d.toDomainSubscription(u)
		return provider.HandleSubscriptionResult{Handled: true, Subscription: &sub}, nil
	case domain.SubscriptionActionUnfollow:
		u, err := d.transport.SetFollow(ctx, target, false)
		if err != nil {
			return provider.HandleSubscriptionResult{}, err
		}
		d.mu.Lock()
		delete(d.watchMap, target)
		d.mu.Unlock()
		sub := d.toDomainSubscription(u)
		return provider.HandleSubscriptionResult{Handled: true, Subscription: &sub}, nil
	default:
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web only supports follow/unfollow subscription actions")
	}
}

func (d *Driver) toDomainSubscription(u WebUserProfile) domain.Subscription {
	id := defaultStr(u.SecUID, u.UID)
	return domain.Subscription{
		SubscriptionID: id,
		AccountID:      d.cfg.AccountID,
		Platform:       Platform,
		Name:           defaultStr(u.Nickname, id),
		Handle:         u.ShortID,
		AvatarURL:      u.AvatarURL,
		Description:    u.Signature,
		Kind:           "creator",
		Extras:         domain.Extras{"douyin.followed": u.IsFollowing},
	}
}

// -----------------------------------------------------------------------------
// 13. CollectionPort
// -----------------------------------------------------------------------------

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	items, next, err := d.transport.ListFavorites(ctx, req.Tag, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	out := make([]domain.CollectionItem, 0, len(items))
	for _, aw := range items {
		out = append(out, d.toDomainCollection(aw))
	}
	return provider.ListCollectionsResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error) {
	if err := d.requireOnline(); err != nil {
		return domain.CollectionItem{}, err
	}
	aw, err := d.transport.GetAwemeDetail(ctx, itemID)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	return d.toDomainCollection(aw), nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireOnline(); err != nil {
		return domain.CollectionItem{}, err
	}
	id := req.SourceMessageID
	if id == "" {
		id = extraString(req.Extras, "douyin.aweme_id")
	}
	if id == "" {
		id = "fav-" + strconv.FormatInt(d.now().UnixNano(), 10)
	}
	aw, err := d.transport.SetCollectAweme(ctx, id, true)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	folderID := extraString(req.Extras, "douyin.collect_folder_id")
	if folderID != "" {
		folderName := ""
		if len(req.Tags) > 0 {
			folderName = req.Tags[0]
		}
		_, _ = d.transport.MoveCollectAweme(ctx, id, folderID, folderName, false)
	}
	return d.toDomainCollection(aw), nil
}

func (d *Driver) UpdateCollection(ctx context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireOnline(); err != nil {
		return domain.CollectionItem{}, err
	}
	var aw WebAweme
	var err error
	for _, tag := range req.AddTags {
		aw, err = d.transport.MoveCollectAweme(ctx, req.ItemID, tag, tag, false)
		if err != nil {
			return domain.CollectionItem{}, err
		}
	}
	for _, tag := range req.RemoveTags {
		aw, err = d.transport.MoveCollectAweme(ctx, req.ItemID, tag, tag, true)
		if err != nil {
			return domain.CollectionItem{}, err
		}
	}
	if aw.AwemeID == "" {
		aw, err = d.transport.GetAwemeDetail(ctx, req.ItemID)
		if err != nil {
			return domain.CollectionItem{}, err
		}
	}
	return d.toDomainCollection(aw), nil
}

func (d *Driver) DeleteCollection(ctx context.Context, itemID string) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	_, err := d.transport.SetCollectAweme(ctx, itemID, false)
	return err
}

func (d *Driver) ListCollectionTags(ctx context.Context) ([]domain.CollectionTag, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	folders, err := d.transport.ListCollectionFolders(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.CollectionTag, 0, len(folders))
	for _, f := range folders {
		out = append(out, domain.CollectionTag{
			TagID: f.FolderID,
			Name:  f.Name,
			Count: f.ItemCount,
		})
	}
	return out, nil
}

func (d *Driver) toDomainCollection(aw WebAweme) domain.CollectionItem {
	return domain.CollectionItem{
		ItemID:    aw.AwemeID,
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		Kind:      aw.Kind,
		Title:     aw.Title,
		Text:      aw.Desc,
		SourceID:  aw.AwemeID,
		Tags:      aw.Tags,
		CreatedAt: aw.CreatedAt,
		UpdatedAt: aw.CreatedAt,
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
