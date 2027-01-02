package dianpingpersonal

import (
	"context"
	"fmt"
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
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	method, err := provider.ResolveAuthMethod(d.Descriptor().AuthMethods, req.Method)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	ch := domain.AuthChallenge{
		SessionID: "dp-ticket-" + strconv.FormatInt(d.Now().UnixNano(), 10),
		AccountID: d.Config().AccountID,
		Method:    method,
		Kind:      domain.AuthStepKindTicket,
		Prompt:    "Submit a Dianping Cookie header (dper, ll, uamo, ctu)",
		ExpiresAt: d.Now().Add(10 * time.Minute),
	}
	return d.authMgr.StartInteractive(ch), nil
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
	if cookie == "" && sub.Fields != nil {
		cookie = strings.TrimSpace(sub.Fields["cookie"])
	}
	if cookie == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "cookie secret is required")
	}
	if !hasSessionCookie(cookie) {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, "cookie is missing Dianping session marker (dper/ll/uamo/ctu/lxsdk_s)")
	}
	if err := d.transport.SetCookie(ctx, cookie); err != nil {
		return domain.AuthChallenge{}, err
	}
	memberID := ""
	if sub.Fields != nil {
		memberID = strings.TrimSpace(sub.Fields["member_id"])
	}
	d.mu.Lock()
	d.cfg.Cookie = cookie
	if memberID != "" {
		d.cfg.MemberID = memberID
		d.transport.SetSelfMemberID(memberID)
	}
	d.mu.Unlock()
	d.refreshTier("authenticated")
	if ss, err := d.SessionState(ctx); err == nil && len(ss.Patch) > 0 {
		d.persistSession(ctx, ss.Patch, nil)
	}
	ch := domain.AuthChallenge{
		SessionID: sub.SessionID,
		AccountID: d.Config().AccountID,
		Method:    domain.AuthMethodTicket,
		Kind:      domain.AuthStepKindCompleted,
		Prompt:    "Dianping session cookie accepted",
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
	d.authMgr.Reset()
	if err := d.transport.ClearCookie(ctx); err != nil {
		return err
	}
	d.transport.SetSelfMemberID("")
	d.mu.Lock()
	d.cfg.Cookie = ""
	d.cfg.MemberID = ""
	d.mu.Unlock()
	d.persistSession(ctx, nil, []string{"cookie", "member_id"})
	d.refreshTier("")
	return nil
}

func (d *Driver) SessionState(_ context.Context) (provider.SessionState, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	patch := make(map[string]any)
	if d.transport.HasSession() && d.cfg.Cookie != "" {
		patch["cookie"] = d.cfg.Cookie
		if d.cfg.MemberID != "" {
			patch["member_id"] = d.cfg.MemberID
		}
	}
	return provider.SessionState{
		Patch:     patch,
		ClearKeys: []string{"cookie", "member_id"},
	}, nil
}

// -----------------------------------------------------------------------------
// 2. EntityPort (self, user, shop)
// -----------------------------------------------------------------------------

func (d *Driver) stampEntity(ent domain.Entity) domain.Entity {
	ent.AccountID = d.Config().AccountID
	if ent.Platform == "" {
		ent.Platform = Platform
	}
	if ent.UpdatedAt.IsZero() {
		ent.UpdatedAt = d.Now()
	}
	return ent
}

func (d *Driver) GetEntity(ctx context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		if err := d.requireReadable(); err != nil {
			return domain.Entity{}, err
		}
		ent, err := d.transport.GetOwnProfile(ctx)
		if err != nil {
			return domain.Entity{}, err
		}
		return d.stampEntity(ent), nil
	case domain.SubjectUser:
		if err := d.requireReadable(); err != nil {
			return domain.Entity{}, err
		}
		ent, err := d.transport.GetMember(ctx, req.Subject.ID)
		if err != nil {
			return domain.Entity{}, err
		}
		return d.stampEntity(ent), nil
	case domain.SubjectShop:
		if err := d.requireReadable(); err != nil {
			return domain.Entity{}, err
		}
		snap, err := d.transport.GetShopMetrics(ctx, req.Subject.ID)
		if err != nil {
			return domain.Entity{}, err
		}
		shopName, _ := snap.Extras.GetString("dianping.shop_name")
		obf, _ := snap.Extras.GetBool("dianping.text_obfuscated")
		var priceText string
		if p := snap.Counters["avg_price"]; p > 0 {
			priceText = fmt.Sprintf("%.0f", p)
		}
		return d.stampEntity(domain.Entity{
			Subject: domain.ShopSubject(req.Subject.ID),
			Handle:  req.Subject.ID,
			Name:    defaultStr(shopName, req.Subject.ID),
			Shop: &domain.ShopFacet{
				Rating:      snap.Counters["star"],
				ReviewCount: int64(snap.Counters["review_count"]),
				PriceText:   priceText,
				Obfuscated:  obf || containsPUA(shopName),
			},
			Extras: snap.Extras,
		}), nil
	default:
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web does not support entity kind "+string(req.Subject.Kind))
	}
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	switch req.Kind {
	case domain.SubjectSelf:
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
	case domain.SubjectShop:
		ents, next, err := d.transport.SearchShops(ctx, req.Query, req.PageSize, req.PageToken)
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		for i := range ents {
			ents[i] = d.stampEntity(ents[i])
		}
		return provider.ListEntitiesResult{Entities: ents, NextPageToken: next}, nil
	case domain.SubjectUser, domain.SubjectUnspecified:
		ents, err := d.transport.SearchMembers(ctx, req.Query, req.PageSize)
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		for i := range ents {
			ents[i] = d.stampEntity(ents[i])
		}
		return provider.ListEntitiesResult{Entities: ents}, nil
	default:
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web only lists self, user, and shop entities")
	}
}

func (d *Driver) UpdateEntity(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind != domain.SubjectSelf && req.Subject.Kind != domain.SubjectUnspecified {
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web only supports updating self entity")
	}
	var dn, bio, avatar string
	if req.DisplayName != nil {
		dn = *req.DisplayName
	}
	if req.Bio != nil {
		bio = *req.Bio
	}
	if req.Avatar != nil {
		avatar = req.Avatar.RemoteURL
	}
	ent, err := d.transport.UpdateOwnProfile(ctx, dn, bio, avatar)
	if err != nil {
		return domain.Entity{}, err
	}
	return d.stampEntity(ent), nil
}

func (d *Driver) SyncEntities(_ context.Context, _ provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	return provider.SyncEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web does not support SyncEntities")
}

// -----------------------------------------------------------------------------
// 3. RelationPort (ActRelation only: user & shop)
// -----------------------------------------------------------------------------

func (d *Driver) ActRelation(ctx context.Context, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ActRelationResult{}, err
	}
	kind := "user"
	switch req.Target.Kind {
	case domain.SubjectUser, domain.SubjectUnspecified:
		kind = "user"
	case domain.SubjectShop:
		kind = "shop"
	default:
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web only follows users and shops")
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
	if err := d.transport.FollowMember(ctx, req.Target.ID, kind, follow); err != nil {
		return provider.ActRelationResult{}, err
	}
	state := "removed"
	if follow {
		state = "active"
	}
	edge := domain.RelationEdge{
		EdgeID:    req.Target.ID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Target:    req.Target,
		Kind:      domain.RelationKindFollowing,
		Direction: "outgoing",
		State:     state,
		UpdatedAt: d.Now(),
	}
	return provider.ActRelationResult{Handled: true, Edge: &edge}, nil
}

// -----------------------------------------------------------------------------
// 4. ContentPort (GetContent, ListContent, ListComments, PostComment)
// -----------------------------------------------------------------------------

func (d *Driver) stampPub(p domain.Publication) domain.Publication {
	p.AccountID = d.Config().AccountID
	if p.Subject.IsZero() && p.PublicationID != "" {
		p.Subject = domain.PublicationSubject(p.PublicationID, "")
	}
	return p
}

func (d *Driver) stampComment(c domain.Comment) domain.Comment {
	c.AccountID = d.Config().AccountID
	if c.Subject.IsZero() && c.CommentID != "" {
		c.Subject = domain.CommentSubject(c.Target.ID, c.CommentID)
	}
	return c
}

func (d *Driver) GetContent(ctx context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.requireReadable(); err != nil {
		return domain.Publication{}, err
	}
	pub, err := d.transport.GetFeedItem(ctx, req.Subject.ID)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.stampPub(pub), nil
}

func (d *Driver) ListContent(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListContentResult{}, err
	}
	if req.Target.Kind == domain.SubjectShop {
		reviews, next, err := d.transport.ListShopReviews(ctx, req.Target.ID, req.PageSize, req.PageToken)
		if err != nil {
			return provider.ListContentResult{}, err
		}
		items := make([]domain.Publication, 0, len(reviews))
		for _, r := range reviews {
			container := req.Target
			items = append(items, domain.Publication{
				Subject:         domain.PublicationSubject(r.CommentID, ""),
				PublicationID:   r.CommentID,
				AccountID:       d.Config().AccountID,
				Platform:        Platform,
				Container:       &container,
				Kind:            domain.ContentKindReview,
				Status:          domain.PublishStatusPublished,
				RemoteID:        r.CommentID,
				AuthorID:        r.AuthorID,
				AuthorName:      r.AuthorName,
				AuthorAvatarURL: r.AuthorAvatarURL,
				Body:            r.Text,
				PublishedAt:     r.CreatedAt,
				CreatedAt:       r.CreatedAt,
				UpdatedAt:       r.CreatedAt,
				Extras:          r.Extras,
			})
		}
		return provider.ListContentResult{Items: items, NextPageToken: next}, nil
	}
	memberID := ""
	if req.Target.Kind == domain.SubjectUser {
		memberID = req.Target.ID
	}
	if memberID == "" {
		memberID = d.transport.SelfMemberID()
	}
	if memberID == "" && d.SessionTier() == domain.SessionTierGuestReadOnly {
		if req.Target.IsZero() || (req.Target.Kind == domain.SubjectFeed && (strings.EqualFold(req.Target.ID, "home") || strings.EqualFold(req.Target.ID, "following"))) {
			return provider.ListContentResult{}, nil
		}
	}
	pubs, next, err := d.transport.ListUserFeeds(ctx, memberID, req.FeedKind, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListContentResult{}, err
	}
	for i := range pubs {
		pubs[i] = d.stampPub(pubs[i])
	}
	return provider.ListContentResult{Items: pubs, NextPageToken: next}, nil
}

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	list, next, err := d.transport.ListShopReviews(ctx, req.Target.ID, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	for i := range list {
		list[i] = d.stampComment(list[i])
	}
	return provider.ListCommentsResult{Comments: list, NextPageToken: next}, nil
}

func (d *Driver) PostComment(ctx context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Comment{}, err
	}
	c, err := d.transport.ReplyReview(ctx, req.Target.ID, req.ParentCommentID, req.Text)
	if err != nil {
		return domain.Comment{}, err
	}
	return d.stampComment(c), nil
}

// -----------------------------------------------------------------------------
// 5. InteractionPort (SetReaction, DeleteSubject)
// -----------------------------------------------------------------------------

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	switch req.Subject.Kind {
	case domain.SubjectComment:
		return d.transport.SetReaction(ctx, req.Subject.ContainerID, req.Subject.ID, req.Reaction, req.Active)
	case domain.SubjectPublication, domain.SubjectUnspecified:
		return d.transport.SetReaction(ctx, req.Subject.ID, "", req.Reaction, req.Active)
	default:
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported reaction subject kind: "+string(req.Subject.Kind))
	}
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	switch req.Subject.Kind {
	case domain.SubjectComment:
		return d.transport.DeleteReviewComment(ctx, req.Subject.ContainerID, req.Subject.ID)
	case domain.SubjectCollection:
		return d.transport.DeleteCollection(ctx, req.Subject.ID)
	default:
		return domain.WrapError(domain.ErrUnsupportedCapability, "unsupported delete subject kind: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 6. CollectionPort & 7. TaxonomyPort
// -----------------------------------------------------------------------------

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	items, next, err := d.transport.ListCollections(ctx, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	for i := range items {
		items[i].AccountID = d.Config().AccountID
	}
	return provider.ListCollectionsResult{Items: items, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, subject domain.SubjectRef) (domain.CollectionItem, error) {
	if err := d.requireReadable(); err != nil {
		return domain.CollectionItem{}, err
	}
	it, err := d.transport.GetCollection(ctx, subject.ID)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	it.AccountID = d.Config().AccountID
	return it, nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	var shopID string
	if req.Source != nil {
		shopID = strings.TrimSpace(req.Source.ID)
	}
	if shopID == "" {
		shopID, _ = req.Extras.GetString("dianping.shop_id")
		shopID = strings.TrimSpace(shopID)
	}
	src := domain.ShopSubject(shopID)
	it, err := d.transport.SaveCollection(ctx, domain.CollectionItem{
		ItemID: shopID,
		Kind:   defaultStr(req.Kind, "shop"),
		Title:  req.Title,
		Text:   req.Text,
		Source: &src,
		Tags:   req.Tags,
	})
	if err != nil {
		return domain.CollectionItem{}, err
	}
	it.AccountID = d.Config().AccountID
	return it, nil
}

func (d *Driver) UpdateCollection(ctx context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	it, err := d.transport.UpdateCollection(ctx, req.Subject.ID, req.Text, req.Tags, nil)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	it.AccountID = d.Config().AccountID
	return it, nil
}

func (d *Driver) ListTags(ctx context.Context, scope domain.TagScope) ([]domain.Tag, error) {
	if err := d.requireReadable(); err != nil {
		return nil, err
	}
	if scope != domain.TagScopeCollection && scope != domain.TagScopeUnspecified {
		return nil, domain.WrapError(domain.ErrUnsupportedCapability, "dianping.personal_web only supports collection tags")
	}
	return d.transport.ListCollectionTags(ctx)
}

// -----------------------------------------------------------------------------
// 8. MediaPort (DownloadMedia, ResolveMediaRef)
// -----------------------------------------------------------------------------

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireReadable(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if ref.State() == domain.MediaRefStateBlob {
		return d.Host().OpenMedia(ctx, ref)
	}
	return d.transport.DownloadMedia(ctx, ref)
}

func (d *Driver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireReadable(); err != nil {
		return domain.MediaRef{}, err
	}
	return d.transport.ResolveMediaRef(ctx, ref)
}

// -----------------------------------------------------------------------------
// 9. InsightPort
// -----------------------------------------------------------------------------

func (d *Driver) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		if err := d.requireReadable(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		m, err := d.transport.GetAccountMetrics(ctx)
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		m.AccountID = d.Config().AccountID
		return m, nil
	case domain.SubjectUser:
		if err := d.requireReadable(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: req.Subject})
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		counters := map[string]float64{}
		if v, ok := ent.Extras["dianping.followers"].(int64); ok {
			counters["followers"] = float64(v)
		}
		if v, ok := ent.Extras["dianping.following"].(int64); ok {
			counters["following"] = float64(v)
		}
		if v, ok := ent.Extras["dianping.review_count"].(int64); ok {
			counters["reviews"] = float64(v)
		}
		return domain.MetricSnapshot{
			Subject:    req.Subject,
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			CapturedAt: d.Now(),
			Counters:   counters,
		}, nil
	case domain.SubjectShop:
		if err := d.requireReadable(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		m, err := d.transport.GetShopMetrics(ctx, req.Subject.ID)
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		m.AccountID = d.Config().AccountID
		return m, nil
	default:
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported metrics subject kind: "+string(req.Subject.Kind))
	}
}

func (d *Driver) ExtractArticle(ctx context.Context, req provider.ExtractArticleRequest) (domain.ArticleContent, error) {
	if err := d.requireReadable(); err != nil {
		return domain.ArticleContent{}, err
	}
	id := strings.TrimSpace(req.Subject.ID)
	if id == "" && req.URL != "" {
		parts := strings.Split(strings.TrimRight(req.URL, "/"), "/")
		id = parts[len(parts)-1]
	}
	if id == "" {
		return domain.ArticleContent{}, domain.WrapError(domain.ErrInvalidArgument, "subject.id or url is required for ExtractArticle")
	}
	return d.transport.ReadArticle(ctx, id)
}
