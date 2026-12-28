package xueqiupersonal

import (
	"bytes"
	"context"
	"errors"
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

func (d *Driver) StartAuth(_ context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	ch := domain.AuthChallenge{
		SessionID: "xueqiu-cookie-" + strconv.FormatInt(d.now().UnixNano(), 10),
		AccountID: d.cfg.AccountID,
		Kind:      domain.AuthStepKindCookie,
		Prompt:    "Submit a logged-in Xueqiu browser Cookie header (containing xq_a_token, xq_id_token, and u)",
		ExpiresAt: d.now().Add(10 * time.Minute),
	}
	if req.Method != "" && req.Method != "code" && req.Method != "cookie" {
		ch.Prompt = "Submit a logged-in Xueqiu browser Cookie header"
	}
	d.mu.Lock()
	d.activeAuth = ch
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	cookie := strings.TrimSpace(sub.Secret)
	if cookie == "" {
		cookie = strings.TrimSpace(sub.Code)
	}
	if cookie == "" && sub.Fields != nil {
		cookie = strings.TrimSpace(sub.Fields["cookie"])
	}
	if cookie == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "cookie value is required in SubmitAuth secret, code, or fields[cookie]")
	}
	if err := d.transport.SetCookie(ctx, cookie); err != nil {
		return domain.AuthChallenge{}, err
	}
	d.mu.Lock()
	d.xqCfg.Cookie = cookie
	d.authed = d.transport.HasLoginSession() || hasLoginCookie(cookie)
	d.lastErr = ""
	d.lastCheck = d.now()
	ch := domain.AuthChallenge{
		SessionID: sub.SessionID,
		AccountID: d.cfg.AccountID,
		Kind:      domain.AuthStepKindCompleted,
		Prompt:    "Xueqiu session cookie accepted",
	}
	if !d.authed {
		ch.Prompt = "Anonymous Xueqiu cookie accepted; read-only mode remains active"
	}
	d.activeAuth = ch
	d.ensurePollerLocked()
	d.mu.Unlock()
	return ch, nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	ch := make(chan domain.AuthChallenge, 1)
	d.mu.RLock()
	active := d.activeAuth
	d.mu.RUnlock()
	if active.SessionID == "" {
		active = domain.AuthChallenge{
			SessionID: sessionID,
			AccountID: d.cfg.AccountID,
			Kind:      domain.AuthStepKindCookie,
			Prompt:    "Submit a logged-in Xueqiu browser Cookie header",
		}
	} else if sessionID != "" {
		active.SessionID = sessionID
	}
	ch <- active
	go func() {
		defer close(ch)
		if ctx != nil {
			<-ctx.Done()
		}
	}()
	return ch, nil
}

func (d *Driver) Logout(ctx context.Context) error {
	if err := d.transport.ClearCookie(ctx); err != nil {
		return err
	}
	d.mu.Lock()
	d.xqCfg.Cookie = ""
	d.authed = false
	d.lastErr = ""
	d.lastCheck = d.now()
	d.mu.Unlock()
	return nil
}

// -----------------------------------------------------------------------------
// 3. DirectoryPort
// -----------------------------------------------------------------------------

func (d *Driver) ListTargets(_ context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListTargetsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	var targets []domain.Target
	if uid := d.transport.SelfUserID(); uid != "" {
		targets = append(targets, domain.Target{
			TargetID:  uid,
			AccountID: d.cfg.AccountID,
			Platform:  Platform,
			Kind:      domain.TargetKindUser,
			Name:      "Self (" + uid + ")",
		})
	}
	for _, wt := range d.watchTargets() {
		kind := domain.TargetKindUser
		name := "User " + wt.ref
		if wt.kind == "symbol" {
			kind = domain.TargetKindChannel
			name = "Stock " + wt.ref
		}
		if req.Kind != "" && req.Kind != kind {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(wt.ref+" "+name), q) {
			continue
		}
		targets = append(targets, domain.Target{
			TargetID:  wt.ref,
			AccountID: d.cfg.AccountID,
			Platform:  Platform,
			Kind:      kind,
			Name:      name,
		})
	}
	return provider.ListTargetsResult{Targets: targets}, nil
}

func (d *Driver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if err := d.requireReadable(); err != nil {
		return domain.Contact{}, err
	}
	c, err := d.transport.GetUser(ctx, contactID)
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
	page, _ := strconv.Atoi(req.PageToken)
	if page <= 0 {
		page = 1
	}
	size := maxInt32(req.PageSize, 20)
	contacts, next, err := d.transport.SearchUsers(ctx, req.Query, int32(page), size)
	if err != nil {
		return provider.SearchContactsResult{}, err
	}
	for i := range contacts {
		contacts[i].AccountID = d.cfg.AccountID
	}
	return provider.SearchContactsResult{Contacts: contacts, NextPageToken: next}, nil
}

func (d *Driver) SetContactAlias(_ context.Context, _, _ string) (domain.Contact, error) {
	return domain.Contact{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web does not support SetContactAlias")
}

func (d *Driver) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	var contactsSynced int32
	if req.IncludeContacts {
		if subs, err := d.transport.ListSubscriptions(ctx, ""); err == nil {
			contactsSynced = int32(len(subs))
		}
	}
	targetsSynced := int32(len(d.watchTargets()))
	return provider.SyncDirectoryResult{
		ContactsSynced: contactsSynced,
		TargetsSynced:  targetsSynced,
		SyncedAt:       d.now(),
	}, nil
}

func (d *Driver) HandleFriendship(_ context.Context, _ provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return provider.HandleFriendshipResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web does not support HandleFriendship; use FeedPort.HandleSubscription")
}

// -----------------------------------------------------------------------------
// 5. PublishingPort
// -----------------------------------------------------------------------------

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireLogin(); err != nil {
		return domain.Publication{}, err
	}
	if strings.TrimSpace(req.Body) == "" && len(req.Media) == 0 {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "body or media is required to publish on Xueqiu")
	}
	if len(req.Media) > 0 {
		media := make([]domain.MediaRef, len(req.Media))
		copy(media, req.Media)
		for i, m := range media {
			if m.RemoteURL == "" && (len(m.InlineBytes) > 0 || m.BlobSHA256 != "") {
				up, err := d.UploadMedia(ctx, provider.UploadMediaRequest{Ref: m, Purpose: "post"})
				if err != nil {
					return domain.Publication{}, err
				}
				media[i] = up
			}
		}
		req.Media = media
	}
	pub, err := d.transport.PublishPost(ctx, req)
	if err != nil {
		return domain.Publication{}, err
	}
	pub.AccountID = d.cfg.AccountID
	return pub, nil
}

func (d *Driver) SaveDraft(_ context.Context, _ provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web does not support SaveDraft")
}

func (d *Driver) SchedulePublish(_ context.Context, _ provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web does not support SchedulePublish")
}

func (d *Driver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.requireLogin(); err != nil {
		return domain.Publication{}, err
	}
	pub, err := d.transport.GetPostStatus(ctx, publicationID)
	if err != nil {
		return domain.Publication{}, err
	}
	pub.AccountID = d.cfg.AccountID
	return pub, nil
}

func (d *Driver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if err := d.requireLogin(); err != nil {
		return err
	}
	id := defaultStr(req.PublicationID, req.RemoteID)
	return d.transport.DeletePost(ctx, id)
}

// -----------------------------------------------------------------------------
// 6. EngagementPort
// -----------------------------------------------------------------------------

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	comments, next, err := d.transport.ListComments(ctx, req.ContentID, maxInt32(req.PageSize, 20), req.PageToken)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	for i := range comments {
		comments[i].AccountID = d.cfg.AccountID
	}
	return provider.ListCommentsResult{Comments: comments, NextPageToken: next}, nil
}

func (d *Driver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := d.requireLogin(); err != nil {
		return domain.Comment{}, err
	}
	c, err := d.transport.ReplyComment(ctx, req)
	if err != nil {
		return domain.Comment{}, err
	}
	c.AccountID = d.cfg.AccountID
	return c, nil
}

func (d *Driver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if err := d.requireLogin(); err != nil {
		return err
	}
	return d.transport.DeleteComment(ctx, req.CommentID)
}

func (d *Driver) PinComment(_ context.Context, _ provider.PinCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web does not support PinComment")
}

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireLogin(); err != nil {
		return false, err
	}
	if req.Reaction != "" && !strings.EqualFold(req.Reaction, "like") {
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web only supports like reaction")
	}
	return d.transport.SetLike(ctx, req.SubjectID, req.Active)
}

// -----------------------------------------------------------------------------
// 7. MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireLogin(); err != nil {
		return domain.MediaRef{}, err
	}
	data := req.Ref.InlineBytes
	mime := req.Ref.MimeType
	filename := req.Ref.Filename
	if len(data) == 0 && req.Ref.BlobSHA256 != "" && d.host.ResolveBlob != nil {
		resolved, meta, err := d.host.ResolveBlob(ctx, req.Ref.BlobSHA256)
		if err != nil {
			return domain.MediaRef{}, err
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
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "inline_bytes or blob_sha256 is required for UploadMedia")
	}
	return d.transport.UploadPhoto(ctx, filename, mime, data)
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
	if err := d.requireLogin(); err != nil {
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
	snap, err := d.transport.GetContentMetrics(ctx, req.ContentID)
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
	if err := d.requireLogin(); err != nil {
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
	if err := d.requireLogin(); err != nil {
		return domain.OwnProfile{}, err
	}
	prof, err := d.transport.UpdateOwnProfile(ctx, req)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	prof.AccountID = d.cfg.AccountID
	return prof, nil
}

func (d *Driver) GetTextStatus(_ context.Context) (domain.TextStatus, error) {
	return domain.TextStatus{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web does not support GetTextStatus")
}

func (d *Driver) SetTextStatus(_ context.Context, _ provider.SetTextStatusRequest) (domain.TextStatus, error) {
	return domain.TextStatus{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web does not support SetTextStatus")
}

func (d *Driver) ClearTextStatus(_ context.Context) error {
	return domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web does not support ClearTextStatus")
}

func (d *Driver) SetTyping(_ context.Context, _ provider.SetTypingRequest) (provider.SetTypingResult, error) {
	return provider.SetTypingResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web does not support SetTyping")
}

// -----------------------------------------------------------------------------
// 12. FeedPort
// -----------------------------------------------------------------------------

func (d *Driver) ListFeed(ctx context.Context, req provider.ListFeedRequest) (provider.ListFeedResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListFeedResult{}, err
	}
	size := maxInt32(req.PageSize, 20)
	symbol := extraString(req.Extras, "xueqiu.symbol")
	feedKind := strings.ToLower(strings.TrimSpace(req.FeedKind))

	var (
		items []domain.Publication
		next  string
		err   error
	)
	switch {
	case strings.TrimSpace(req.Query) != "":
		items, next, err = d.transport.SearchPosts(ctx, req.Query, symbol, size, req.PageToken)
	case symbol != "":
		items, next, err = d.transport.ListStockTimeline(ctx, symbol, size, req.PageToken)
	case feedKind == "following" || feedKind == "home":
		if err := d.requireLogin(); err != nil {
			return provider.ListFeedResult{}, err
		}
		items, next, err = d.transport.ListHomeTimeline(ctx, size, req.PageToken)
	case strings.TrimSpace(req.AuthorID) != "":
		items, next, err = d.transport.ListUserTimeline(ctx, req.AuthorID, req.FeedKind, size, req.PageToken)
	default:
		items, next, err = d.transport.ListHotFeed(ctx, size, req.PageToken)
	}
	if err != nil {
		return provider.ListFeedResult{}, err
	}
	for i := range items {
		items[i].AccountID = d.cfg.AccountID
	}
	return provider.ListFeedResult{Items: items, NextPageToken: next}, nil
}

func (d *Driver) GetFeedItem(ctx context.Context, req provider.GetFeedItemRequest) (domain.Publication, error) {
	if err := d.requireReadable(); err != nil {
		return domain.Publication{}, err
	}
	pub, err := d.transport.GetPost(ctx, req.ItemID)
	if err != nil {
		return domain.Publication{}, err
	}
	pub.AccountID = d.cfg.AccountID
	return pub, nil
}

func (d *Driver) PinFeedItem(ctx context.Context, req provider.PinFeedItemRequest) (domain.Publication, error) {
	if err := d.requireLogin(); err != nil {
		return domain.Publication{}, err
	}
	pub, err := d.transport.PinPost(ctx, req.ItemID, req.Pinned)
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
	seen := make(map[string]struct{})
	var out []domain.Subscription
	needle := strings.ToLower(strings.TrimSpace(req.Query))

	// Always include declarative watch targets so read-only / anonymous callers can inspect them.
	for _, wt := range d.watchTargets() {
		if req.Kind != "" && req.Kind != wt.kind {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(wt.ref), needle) {
			continue
		}
		if _, ok := seen[wt.ref]; ok {
			continue
		}
		seen[wt.ref] = struct{}{}
		out = append(out, domain.Subscription{
			SubscriptionID: wt.ref,
			AccountID:      d.cfg.AccountID,
			Platform:       Platform,
			Name:           wt.ref,
			Handle:         wt.ref,
			Kind:           wt.kind,
		})
	}

	d.mu.RLock()
	authed := d.authed
	d.mu.RUnlock()
	if authed {
		subs, err := d.transport.ListSubscriptions(ctx, req.Query)
		if err != nil && !errors.Is(err, domain.ErrAuthRequired) {
			return provider.ListSubscriptionsResult{}, err
		}
		for _, s := range subs {
			if req.Kind != "" && req.Kind != s.Kind {
				continue
			}
			if _, ok := seen[s.SubscriptionID]; ok {
				continue
			}
			seen[s.SubscriptionID] = struct{}{}
			s.AccountID = d.cfg.AccountID
			out = append(out, s)
		}
	}
	return provider.ListSubscriptionsResult{Subscriptions: out}, nil
}

func parseSubscriptionTarget(raw string, watchedSymbols []string) (kind, clean string) {
	s := strings.TrimSpace(raw)
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "symbol:") {
		return "symbol", strings.ToUpper(strings.TrimSpace(s[7:]))
	}
	if strings.HasPrefix(low, "user:") {
		return "user", strings.TrimSpace(s[5:])
	}
	for _, sym := range watchedSymbols {
		if strings.EqualFold(strings.TrimSpace(sym), s) {
			return "symbol", strings.ToUpper(s)
		}
	}
	return "user", s
}

func appendUniqueFold(list []string, val string) []string {
	for _, existing := range list {
		if strings.EqualFold(existing, val) {
			return list
		}
	}
	return append(list, val)
}

func removeFold(list []string, val string) []string {
	out := list[:0]
	for _, existing := range list {
		if strings.EqualFold(existing, val) {
			continue
		}
		out = append(out, existing)
	}
	return out
}

func (d *Driver) HandleSubscription(ctx context.Context, req provider.HandleSubscriptionRequest) (provider.HandleSubscriptionResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	targetID := defaultStr(req.SubscriptionID, req.TargetRef)
	if strings.TrimSpace(targetID) == "" {
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrInvalidArgument, "subscription_id or target_ref is required")
	}
	d.mu.RLock()
	watchedSyms := append([]string(nil), d.xqCfg.WatchSymbols...)
	authed := d.authed
	d.mu.RUnlock()
	kind, clean := parseSubscriptionTarget(targetID, watchedSyms)
	if clean == "" {
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrInvalidArgument, "subscription_id or target_ref is required")
	}
	switch req.Action {
	case domain.SubscriptionActionFollow:
		if kind == "symbol" || !authed {
			sub := domain.Subscription{
				SubscriptionID: clean,
				AccountID:      d.cfg.AccountID,
				Platform:       Platform,
				Name:           clean,
				Handle:         clean,
				Kind:           kind,
			}
			d.mu.Lock()
			if kind == "symbol" {
				d.xqCfg.WatchSymbols = appendUniqueFold(d.xqCfg.WatchSymbols, clean)
			} else {
				d.xqCfg.WatchUsers = appendUniqueFold(d.xqCfg.WatchUsers, clean)
			}
			d.ensurePollerLocked()
			d.mu.Unlock()
			return provider.HandleSubscriptionResult{Handled: true, Subscription: &sub}, nil
		}
		sub, err := d.transport.FollowUser(ctx, clean)
		if err != nil {
			return provider.HandleSubscriptionResult{}, err
		}
		sub.AccountID = d.cfg.AccountID
		d.mu.Lock()
		d.xqCfg.WatchUsers = appendUniqueFold(d.xqCfg.WatchUsers, clean)
		d.ensurePollerLocked()
		d.mu.Unlock()
		return provider.HandleSubscriptionResult{Handled: true, Subscription: &sub}, nil
	case domain.SubscriptionActionUnfollow:
		if kind == "symbol" || !authed {
			d.mu.Lock()
			if kind == "symbol" {
				d.xqCfg.WatchSymbols = removeFold(d.xqCfg.WatchSymbols, clean)
			} else {
				d.xqCfg.WatchUsers = removeFold(d.xqCfg.WatchUsers, clean)
			}
			d.mu.Unlock()
			return provider.HandleSubscriptionResult{Handled: true}, nil
		}
		if err := d.transport.UnfollowUser(ctx, clean); err != nil {
			return provider.HandleSubscriptionResult{}, err
		}
		d.mu.Lock()
		d.xqCfg.WatchUsers = removeFold(d.xqCfg.WatchUsers, clean)
		d.mu.Unlock()
		return provider.HandleSubscriptionResult{Handled: true}, nil
	default:
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web only supports follow/unfollow subscription actions")
	}
}

// -----------------------------------------------------------------------------
// 13. CollectionPort
// -----------------------------------------------------------------------------

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.requireLogin(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	items, next, err := d.transport.ListFavorites(ctx, maxInt32(req.PageSize, 20), req.PageToken)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	for i := range items {
		items[i].AccountID = d.cfg.AccountID
	}
	return provider.ListCollectionsResult{Items: items, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error) {
	if err := d.requireLogin(); err != nil {
		return domain.CollectionItem{}, err
	}
	it, err := d.transport.GetFavorite(ctx, itemID)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	it.AccountID = d.cfg.AccountID
	return it, nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireLogin(); err != nil {
		return domain.CollectionItem{}, err
	}
	it, err := d.transport.AddFavorite(ctx, req)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	it.AccountID = d.cfg.AccountID
	return it, nil
}

func (d *Driver) UpdateCollection(ctx context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireLogin(); err != nil {
		return domain.CollectionItem{}, err
	}
	it, err := d.transport.GetFavorite(ctx, req.ItemID)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	it.AccountID = d.cfg.AccountID
	if req.Text != nil {
		it.Text = *req.Text
	}
	if len(req.AddTags) > 0 {
		it.Tags = append(it.Tags, req.AddTags...)
	}
	if req.Starred != nil {
		it.Starred = *req.Starred
	}
	it.UpdatedAt = d.now()
	return it, nil
}

func (d *Driver) DeleteCollection(ctx context.Context, itemID string) error {
	if err := d.requireLogin(); err != nil {
		return err
	}
	return d.transport.DeleteFavorite(ctx, itemID)
}

func (d *Driver) ListCollectionTags(_ context.Context) ([]domain.CollectionTag, error) {
	if err := d.requireLogin(); err != nil {
		return nil, err
	}
	return []domain.CollectionTag{}, nil
}

func extraString(extras domain.Extras, key string) string {
	if len(extras) == 0 {
		return ""
	}
	if v, ok := extras[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}
