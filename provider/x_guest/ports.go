package xguest

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 3. DirectoryPort (DirectoryTargets, DirectoryContacts)
// -----------------------------------------------------------------------------

func (d *Driver) ListTargets(_ context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListTargetsResult{}, err
	}
	if req.Kind != "" && req.Kind != domain.TargetKindUser {
		return provider.ListTargetsResult{Targets: []domain.Target{}}, nil
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	d.mu.RLock()
	targets := make([]domain.Target, 0, len(d.watchMap))
	for _, s := range d.watchMap {
		if q != "" && !strings.Contains(strings.ToLower(s.SubscriptionID+" "+s.Name+" "+s.Handle), q) {
			continue
		}
		targets = append(targets, domain.Target{
			TargetID:  s.SubscriptionID,
			AccountID: d.cfg.AccountID,
			Platform:  Platform,
			Kind:      domain.TargetKindUser,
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
	if err := d.requireOnline(); err != nil {
		return provider.SearchContactsResult{}, err
	}
	size := maxInt32(req.PageSize, 20)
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
	return domain.Contact{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.guest_web does not support SetContactAlias")
}

func (d *Driver) SyncDirectory(_ context.Context, _ provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	return provider.SyncDirectoryResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.guest_web does not support SyncDirectory")
}

func (d *Driver) HandleFriendship(_ context.Context, _ provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return provider.HandleFriendshipResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.guest_web does not support HandleFriendship")
}

// -----------------------------------------------------------------------------
// 6. EngagementPort (read-only replies)
// -----------------------------------------------------------------------------

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireOnline(); err != nil {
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

func (d *Driver) ReplyComment(_ context.Context, _ provider.ReplyCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.guest_web is read-only; use x.personal_web or x.api_v2 to reply")
}

func (d *Driver) DeleteComment(_ context.Context, _ provider.DeleteCommentRequest) error {
	return domain.WrapError(domain.ErrUnsupportedCapability, "x.guest_web is read-only and does not support DeleteComment")
}

func (d *Driver) PinComment(_ context.Context, _ provider.PinCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.guest_web does not support PinComment")
}

func (d *Driver) SetReaction(_ context.Context, _ provider.SetReactionRequest) (bool, error) {
	return false, domain.WrapError(domain.ErrUnsupportedCapability, "x.guest_web is read-only; use x.personal_web or x.api_v2 to react")
}

// -----------------------------------------------------------------------------
// 7. MediaPort (download-only)
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(_ context.Context, _ provider.UploadMediaRequest) (domain.MediaRef, error) {
	return domain.MediaRef{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.guest_web does not support UploadMedia")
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
	if ref.BlobSHA256 != "" && d.host.ResolveBlob != nil {
		data, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
		if err != nil {
			return nil, domain.BlobMeta{}, domain.NormalizeError(err)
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
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	return d.transport.ResolveMediaRef(ctx, ref)
}

// -----------------------------------------------------------------------------
// 8. AnalyticsPort (AnalyticsContent only)
// -----------------------------------------------------------------------------

func (d *Driver) GetAccountMetrics(_ context.Context, _ provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.guest_web has no authenticated account metrics")
}

func (d *Driver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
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
// 12. FeedPort
// -----------------------------------------------------------------------------

func (d *Driver) ListFeed(ctx context.Context, req provider.ListFeedRequest) (provider.ListFeedResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListFeedResult{}, err
	}
	mode := d.xCfg.FeedMode
	if strings.EqualFold(req.FeedKind, "all") || strings.EqualFold(req.FeedKind, "originals") || strings.EqualFold(req.FeedKind, "highlights") {
		mode = strings.ToLower(req.FeedKind)
	}
	size := maxInt32(req.PageSize, 20)

	if strings.TrimSpace(req.AuthorID) != "" {
		items, next, err := d.transport.ListUserTweets(ctx, req.AuthorID, mode, size, req.PageToken)
		if err != nil {
			return provider.ListFeedResult{}, err
		}
		for i := range items {
			items[i].AccountID = d.cfg.AccountID
		}
		return provider.ListFeedResult{Items: items, NextPageToken: next}, nil
	}

	// Empty AuthorID aggregates latest items across watched users (newest first).
	handles := d.watchHandles()
	return provider.AggregateFeed(ctx, d.cfg.AccountID, handles, size, func(ctx context.Context, target string) ([]domain.Publication, error) {
		items, _, err := d.transport.ListUserTweets(ctx, target, mode, size, "")
		return items, err
	})
}

func (d *Driver) GetFeedItem(ctx context.Context, req provider.GetFeedItemRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	pub, err := d.transport.GetTweetDetail(ctx, req.ItemID)
	if err != nil {
		return domain.Publication{}, err
	}
	pub.AccountID = d.cfg.AccountID
	return pub, nil
}

func (d *Driver) PinFeedItem(_ context.Context, _ provider.PinFeedItemRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.guest_web is read-only and does not support PinFeedItem")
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

func (d *Driver) HandleSubscription(_ context.Context, req provider.HandleSubscriptionRequest) (provider.HandleSubscriptionResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	handle := normalizeHandle(defaultStr(req.SubscriptionID, req.TargetRef))
	if handle == "" {
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrInvalidArgument, "subscription_id or target_ref is required")
	}
	key := strings.ToLower(handle)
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
		d.mu.Lock()
		if existing, ok := d.watchMap[key]; ok {
			sub = existing
		} else {
			d.watchMap[key] = sub
		}
		d.ensurePollerLocked()
		d.mu.Unlock()
		return provider.HandleSubscriptionResult{Handled: true, Subscription: &sub}, nil
	case domain.SubscriptionActionUnfollow:
		d.mu.Lock()
		delete(d.watchMap, key)
		d.mu.Unlock()
		if d.poller != nil {
			d.poller.forget(key)
		}
		return provider.HandleSubscriptionResult{Handled: true}, nil
	default:
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.guest_web only supports follow/unfollow subscription actions")
	}
}
