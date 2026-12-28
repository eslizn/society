package dianpingpersonal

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
	ch := domain.AuthChallenge{
		SessionID: "dianping-cookie-" + strconv.FormatInt(d.now().UnixNano(), 10),
		AccountID: d.cfg.AccountID,
		Kind:      domain.AuthStepKindCookie,
		Prompt:    "Submit a logged-in Dianping browser Cookie header (containing dper)",
		ExpiresAt: d.now().Add(10 * time.Minute),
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
	d.dpCfg.Cookie = cookie
	d.cookieAuthed = d.transport.HasSession() || hasSessionCookie(cookie)
	d.lastErr = ""
	d.lastCheck = d.now()
	ch := domain.AuthChallenge{
		SessionID: sub.SessionID,
		AccountID: d.cfg.AccountID,
		Kind:      domain.AuthStepKindCompleted,
		Prompt:    "Dianping session cookie accepted",
	}
	d.activeAuth = ch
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
			Prompt:    "Submit a logged-in Dianping browser Cookie header",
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
	d.dpCfg.Cookie = ""
	d.cookieAuthed = false
	d.lastCheck = d.now()
	d.mu.Unlock()
	return nil
}

// -----------------------------------------------------------------------------
// 3. DirectoryPort
// -----------------------------------------------------------------------------

func (d *Driver) ListTargets(_ context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListTargetsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	d.mu.RLock()
	var targets []domain.Target
	for _, s := range d.watchMap {
		kind := domain.TargetKindUser
		if s.Kind == "shop" {
			kind = domain.TargetKindChannel
		}
		if req.Kind != "" && req.Kind != kind {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(s.SubscriptionID+" "+s.Name), q) {
			continue
		}
		targets = append(targets, domain.Target{
			TargetID:  s.SubscriptionID,
			AccountID: d.cfg.AccountID,
			Platform:  Platform,
			Kind:      kind,
			Name:      s.Name,
		})
	}
	d.mu.RUnlock()
	slices.SortFunc(targets, func(a, b domain.Target) int {
		return strings.Compare(a.TargetID, b.TargetID)
	})
	return provider.ListTargetsResult{Targets: targets}, nil
}

func (d *Driver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Contact{}, err
	}
	c, err := d.transport.GetMember(ctx, contactID)
	if err != nil {
		return domain.Contact{}, err
	}
	c.AccountID = d.cfg.AccountID
	return c, nil
}

func (d *Driver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SearchContactsResult{}, err
	}
	contacts, err := d.transport.SearchMembers(ctx, req.Query, maxInt32(req.PageSize, 20))
	if err != nil {
		return provider.SearchContactsResult{}, err
	}
	for i := range contacts {
		contacts[i].AccountID = d.cfg.AccountID
	}
	return provider.SearchContactsResult{Contacts: contacts}, nil
}

func (d *Driver) SetContactAlias(_ context.Context, _, _ string) (domain.Contact, error) {
	return domain.Contact{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web does not support SetContactAlias")
}

func (d *Driver) SyncDirectory(_ context.Context, _ provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SyncDirectoryResult{}, err
	}
	d.mu.RLock()
	n := int32(len(d.watchMap))
	d.mu.RUnlock()
	return provider.SyncDirectoryResult{
		ContactsSynced: n,
		TargetsSynced:  n,
		SyncedAt:       d.now(),
	}, nil
}

func (d *Driver) HandleFriendship(_ context.Context, _ provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return provider.HandleFriendshipResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web does not support HandleFriendship")
}

// -----------------------------------------------------------------------------
// 6. EngagementPort
// -----------------------------------------------------------------------------

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	comments, next, err := d.transport.ListShopReviews(ctx, req.ContentID, maxInt32(req.PageSize, 20), req.PageToken)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	for i := range comments {
		comments[i].AccountID = d.cfg.AccountID
	}
	return provider.ListCommentsResult{Comments: comments, NextPageToken: next}, nil
}

func (d *Driver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := d.requireCookieSession(); err != nil {
		return domain.Comment{}, err
	}
	cmt, err := d.transport.ReplyReview(ctx, req.ContentID, req.ParentCommentID, req.Text)
	if err != nil {
		return domain.Comment{}, err
	}
	cmt.AccountID = d.cfg.AccountID
	return cmt, nil
}

func (d *Driver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if err := d.requireCookieSession(); err != nil {
		return err
	}
	return d.transport.DeleteReviewComment(ctx, req.ContentID, req.CommentID)
}

func (d *Driver) PinComment(_ context.Context, _ provider.PinCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web does not support PinComment")
}

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireCookieSession(); err != nil {
		return false, err
	}
	if req.Reaction != "" && !strings.EqualFold(req.Reaction, "like") {
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web only supports like/flower reaction")
	}
	contentID, commentID := req.TargetID, req.SubjectID
	if strings.EqualFold(req.SubjectKind, "content") || strings.EqualFold(req.SubjectKind, "message") {
		contentID, commentID = req.SubjectID, ""
	}
	return d.transport.SetReaction(ctx, contentID, commentID, req.Reaction, req.Active)
}

// -----------------------------------------------------------------------------
// 7. MediaPort (download-only)
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(_ context.Context, _ provider.UploadMediaRequest) (domain.MediaRef, error) {
	return domain.MediaRef{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web does not support UploadMedia")
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireOnline(); err != nil {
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
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	return d.transport.ResolveMediaRef(ctx, ref)
}

// -----------------------------------------------------------------------------
// 8. AnalyticsPort
// -----------------------------------------------------------------------------

func (d *Driver) GetAccountMetrics(ctx context.Context, _ provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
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
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	snap, err := d.transport.GetShopMetrics(ctx, req.ContentID)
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
	if err := d.requireOnline(); err != nil {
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
	if err := d.requireCookieSession(); err != nil {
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
	prof, err := d.transport.UpdateOwnProfile(ctx, displayName, bio, avatarURL)
	if err != nil {
		return domain.OwnProfile{}, err
	}
	prof.AccountID = d.cfg.AccountID
	return prof, nil
}

func (d *Driver) GetTextStatus(_ context.Context) (domain.TextStatus, error) {
	return domain.TextStatus{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web does not support GetTextStatus")
}

func (d *Driver) SetTextStatus(_ context.Context, _ provider.SetTextStatusRequest) (domain.TextStatus, error) {
	return domain.TextStatus{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web does not support SetTextStatus")
}

func (d *Driver) ClearTextStatus(_ context.Context) error {
	return domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web does not support ClearTextStatus")
}

func (d *Driver) SetTyping(_ context.Context, _ provider.SetTypingRequest) (provider.SetTypingResult, error) {
	return provider.SetTypingResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web does not support SetTyping")
}

// -----------------------------------------------------------------------------
// 12. FeedPort
// -----------------------------------------------------------------------------

func (d *Driver) ListFeed(ctx context.Context, req provider.ListFeedRequest) (provider.ListFeedResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListFeedResult{}, err
	}
	size := maxInt32(req.PageSize, 20)
	if strings.TrimSpace(req.AuthorID) == "" && d.transport.SelfMemberID() == "" {
		targets := d.watchTargets()
		handles := make([]string, 0, len(targets))
		kindByRef := make(map[string]string, len(targets))
		for _, wt := range targets {
			handles = append(handles, wt.ref)
			kindByRef[wt.ref] = wt.kind
		}
		return provider.AggregateFeed(ctx, d.cfg.AccountID, handles, size, func(ctx context.Context, target string) ([]domain.Publication, error) {
			if kindByRef[target] == "shop" {
				return d.fetchWatched(ctx, watchTarget{kind: "shop", ref: target})
			}
			items, _, err := d.transport.ListUserFeeds(ctx, target, req.FeedKind, size, "")
			return items, err
		})
	}
	items, next, err := d.transport.ListUserFeeds(ctx, req.AuthorID, req.FeedKind, size, req.PageToken)
	if err != nil {
		return provider.ListFeedResult{}, err
	}
	for i := range items {
		items[i].AccountID = d.cfg.AccountID
	}
	return provider.ListFeedResult{Items: items, NextPageToken: next}, nil
}

func (d *Driver) GetFeedItem(ctx context.Context, req provider.GetFeedItemRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	pub, err := d.transport.GetFeedItem(ctx, req.ItemID)
	if err != nil {
		return domain.Publication{}, err
	}
	pub.AccountID = d.cfg.AccountID
	return pub, nil
}

func (d *Driver) PinFeedItem(_ context.Context, _ provider.PinFeedItemRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web does not support PinFeedItem")
}

func (d *Driver) ReadArticle(ctx context.Context, req provider.ReadArticleRequest) (domain.ArticleContent, error) {
	if err := d.requireOnline(); err != nil {
		return domain.ArticleContent{}, err
	}
	return d.transport.ReadArticle(ctx, req.SourceID)
}

func (d *Driver) ListSubscriptions(_ context.Context, req provider.ListSubscriptionsRequest) (provider.ListSubscriptionsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	d.mu.RLock()
	out := make([]domain.Subscription, 0, len(d.watchMap))
	for _, s := range d.watchMap {
		if req.Kind != "" && req.Kind != s.Kind {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(s.SubscriptionID+" "+s.Name), q) {
			continue
		}
		out = append(out, s)
	}
	d.mu.RUnlock()
	slices.SortFunc(out, func(a, b domain.Subscription) int {
		return strings.Compare(a.SubscriptionID, b.SubscriptionID)
	})
	return provider.ListSubscriptionsResult{Subscriptions: out}, nil
}

func (d *Driver) HandleSubscription(ctx context.Context, req provider.HandleSubscriptionRequest) (provider.HandleSubscriptionResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	id := defaultStr(req.SubscriptionID, req.TargetRef)
	if strings.TrimSpace(id) == "" {
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrInvalidArgument, "subscription_id or target_ref is required")
	}
	d.mu.RLock()
	cookieAuthed := d.cookieAuthed
	d.mu.RUnlock()
	switch req.Action {
	case domain.SubscriptionActionFollow:
		kind := "user"
		if strings.HasPrefix(strings.ToUpper(id), "G") || strings.HasPrefix(id, "shop:") {
			kind = "shop"
			id = strings.TrimPrefix(id, "shop:")
		}
		id = strings.TrimPrefix(id, "user:")
		if cookieAuthed {
			if err := d.transport.FollowMember(ctx, id, kind, true); err != nil {
				return provider.HandleSubscriptionResult{}, err
			}
		}
		sub := domain.Subscription{
			SubscriptionID: id,
			AccountID:      d.cfg.AccountID,
			Platform:       Platform,
			Name:           id,
			Handle:         id,
			Kind:           kind,
		}
		d.mu.Lock()
		if existing, ok := d.watchMap[id]; ok {
			sub = existing
		} else {
			d.watchMap[id] = sub
		}
		d.ensurePollerLocked()
		d.mu.Unlock()
		return provider.HandleSubscriptionResult{Handled: true, Subscription: &sub}, nil
	case domain.SubscriptionActionUnfollow:
		clean := strings.TrimPrefix(strings.TrimPrefix(id, "user:"), "shop:")
		kind := "user"
		if strings.HasPrefix(strings.ToUpper(clean), "G") || strings.HasPrefix(id, "shop:") {
			kind = "shop"
		}
		if cookieAuthed {
			if err := d.transport.FollowMember(ctx, clean, kind, false); err != nil {
				return provider.HandleSubscriptionResult{}, err
			}
		}
		d.mu.Lock()
		delete(d.watchMap, clean)
		d.mu.Unlock()
		return provider.HandleSubscriptionResult{Handled: true}, nil
	default:
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web only supports follow/unfollow subscription actions")
	}
}

// -----------------------------------------------------------------------------
// 13. CollectionPort
// -----------------------------------------------------------------------------

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	items, next, err := d.transport.ListCollections(ctx, maxInt32(req.PageSize, 20), req.PageToken)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	for i := range items {
		items[i].AccountID = d.cfg.AccountID
	}
	return provider.ListCollectionsResult{Items: items, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, itemID string) (domain.CollectionItem, error) {
	if err := d.requireOnline(); err != nil {
		return domain.CollectionItem{}, err
	}
	it, err := d.transport.GetCollection(ctx, itemID)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	it.AccountID = d.cfg.AccountID
	return it, nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireCookieSession(); err != nil {
		return domain.CollectionItem{}, err
	}
	it, err := d.transport.SaveCollection(ctx, domain.CollectionItem{
		ItemID:    req.SourceMessageID,
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		Kind:      defaultStr(req.Kind, "shop"),
		Title:     req.Title,
		Text:      req.Text,
		SourceID:  req.SourceMessageID,
		Tags:      req.Tags,
		Media:     req.Media,
		Extras:    req.Extras,
	})
	if err != nil {
		return domain.CollectionItem{}, err
	}
	it.AccountID = d.cfg.AccountID
	return it, nil
}

func (d *Driver) UpdateCollection(ctx context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireCookieSession(); err != nil {
		return domain.CollectionItem{}, err
	}
	it, err := d.transport.UpdateCollection(ctx, req.ItemID, req.Text, req.AddTags, req.RemoveTags)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	it.AccountID = d.cfg.AccountID
	return it, nil
}

func (d *Driver) DeleteCollection(ctx context.Context, itemID string) error {
	if err := d.requireCookieSession(); err != nil {
		return err
	}
	return d.transport.DeleteCollection(ctx, itemID)
}

func (d *Driver) ListCollectionTags(ctx context.Context) ([]domain.CollectionTag, error) {
	if err := d.requireOnline(); err != nil {
		return nil, err
	}
	return d.transport.ListCollectionTags(ctx)
}
