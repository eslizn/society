package xueqiupersonal

import (
	"context"
	"errors"
	"io"
	"sort"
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

func (d *Driver) StartAuth(_ context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	method, err := provider.ResolveAuthMethod(d.Descriptor().AuthMethods, req.Method)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	ch := domain.AuthChallenge{
		SessionID: "xq-ticket-" + strconv.FormatInt(d.Now().UnixNano(), 10),
		AccountID: d.Config().AccountID,
		Method:    method,
		Kind:      domain.AuthStepKindTicket,
		Prompt:    "Submit a logged-in Xueqiu Cookie header containing xq_a_token and xq_is_login=1 (or xq_id_token)",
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
	if !hasLoginCookie(cookie) {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, "cookie is missing login markers (xq_a_token + xq_is_login=1 or xq_id_token)")
	}

	d.mu.RLock()
	prevCookie := d.cfg.Cookie
	prevUserID := d.cfg.UserID
	d.mu.RUnlock()
	prevHealth := d.Health(ctx)
	var (
		hasTrSnap         bool
		prevTrCookie      string
		prevAnonToken     string
		prevLastAnonFetch time.Time
		prevTrSelfID      string
	)
	if ht, ok := d.transport.(*HTTPTransport); ok {
		ht.mu.Lock()
		prevTrCookie = ht.cookie
		prevAnonToken = ht.anonToken
		prevLastAnonFetch = ht.lastAnonFetch
		prevTrSelfID = ht.selfID
		ht.mu.Unlock()
		hasTrSnap = true
	}

	if err := d.transport.SetCookie(ctx, cookie); err != nil {
		return domain.AuthChallenge{}, err
	}
	d.mu.Lock()
	d.cfg.Cookie = cookie
	if uid := extractCookieValue(cookie, "u"); uid != "" {
		d.cfg.UserID = uid
	} else {
		d.cfg.UserID = ""
	}
	d.mu.Unlock()

	if ent, err := d.transport.GetOwnProfile(ctx); err != nil {
		if prevCookie != "" {
			_ = d.transport.SetCookie(ctx, prevCookie)
		} else {
			_ = d.transport.ClearCookie(ctx)
		}
		if hasTrSnap {
			ht := d.transport.(*HTTPTransport)
			ht.mu.Lock()
			ht.cookie = prevTrCookie
			ht.anonToken = prevAnonToken
			ht.lastAnonFetch = prevLastAnonFetch
			ht.selfID = prevTrSelfID
			ht.mu.Unlock()
		}
		d.mu.Lock()
		d.cfg.Cookie = prevCookie
		d.cfg.UserID = prevUserID
		d.mu.Unlock()
		d.SetState(prevHealth.Status, prevHealth.SessionTier, prevHealth.Message)
		return domain.AuthChallenge{}, err
	} else {
		if uid, ok := ent.Extras.GetString("xueqiu.user_id"); ok && strings.TrimSpace(uid) != "" {
			d.mu.Lock()
			if d.cfg.UserID == "" {
				d.cfg.UserID = strings.TrimSpace(uid)
			}
			d.mu.Unlock()
		}
	}

	d.refreshTier("authenticated")
	if ss, err := d.SessionState(ctx); err == nil && len(ss.Patch) > 0 {
		d.persistSession(ctx, ss.Patch, nil)
	}
	ch := domain.AuthChallenge{
		SessionID: sub.SessionID,
		AccountID: d.Config().AccountID,
		Method:    domain.AuthMethodTicket,
		Kind:      domain.AuthStepKindCompleted,
		Prompt:    "Xueqiu session cookie accepted",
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
	d.mu.Lock()
	d.cfg.Cookie = ""
	d.cfg.UserID = ""
	d.mu.Unlock()
	d.persistSession(ctx, nil, []string{"cookie", "user_id"})
	d.refreshTier("")
	return nil
}

func (d *Driver) SessionState(_ context.Context) (provider.SessionState, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	patch := make(map[string]any)
	if d.transport.HasLoginSession() && d.cfg.Cookie != "" {
		patch["cookie"] = d.cfg.Cookie
		if d.cfg.UserID != "" {
			patch["user_id"] = d.cfg.UserID
		}
	}
	return provider.SessionState{
		Patch:     patch,
		ClearKeys: []string{"cookie", "user_id"},
	}, nil
}

// -----------------------------------------------------------------------------
// 2. EntityPort (self, user, symbol)
// -----------------------------------------------------------------------------

func inferSymbolFacet(sym string) *domain.SymbolFacet {
	u := strings.ToUpper(strings.TrimSpace(sym))
	facet := &domain.SymbolFacet{}
	switch {
	case isCubeSymbol(u):
		facet.Market = "CUBE"
		facet.Exchange = "XUEQIU_CUBE"
		facet.Currency = "CNY"
	case strings.HasPrefix(u, "SH"):
		facet.Market = "CN"
		facet.Exchange = "SSE"
		facet.Currency = "CNY"
	case strings.HasPrefix(u, "SZ"):
		facet.Market = "CN"
		facet.Exchange = "SZSE"
		facet.Currency = "CNY"
	case strings.HasPrefix(u, "BJ"):
		facet.Market = "CN"
		facet.Exchange = "BSE"
		facet.Currency = "CNY"
	case strings.HasPrefix(u, "HK"):
		facet.Market = "HK"
		facet.Exchange = "HKEX"
		facet.Currency = "HKD"
	default:
		facet.Market = "US"
		facet.Currency = "USD"
	}
	return facet
}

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
		if err := d.RequireAuthenticated(); err != nil {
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
		ent, err := d.transport.GetUser(ctx, req.Subject.ID)
		if err != nil {
			return domain.Entity{}, err
		}
		return d.stampEntity(ent), nil
	case domain.SubjectSymbol:
		if err := d.requireReadable(); err != nil {
			return domain.Entity{}, err
		}
		sym := strings.ToUpper(strings.TrimSpace(req.Subject.ID))
		if sym == "" {
			return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "symbol id is required")
		}
		if isCubeSymbol(sym) {
			ent, err := d.transport.GetCube(ctx, sym)
			if err != nil {
				return domain.Entity{}, err
			}
			return d.stampEntity(ent), nil
		}
		ent, err := d.transport.GetStock(ctx, sym)
		if err == nil {
			return d.stampEntity(ent), nil
		}
		if errors.Is(err, domain.ErrAuthRequired) || errors.Is(err, domain.ErrRateLimited) {
			return domain.Entity{}, err
		}
		items, _, tlErr := d.transport.ListStockTimeline(ctx, sym, 1, "")
		if tlErr != nil {
			return domain.Entity{}, tlErr
		}
		name := sym
		extras := domain.Extras{"xueqiu.symbol": sym}
		if len(items) > 0 {
			if sn, ok := items[0].Extras.GetString("xueqiu.symbol_name"); ok && strings.TrimSpace(sn) != "" {
				name = strings.TrimSpace(sn)
				extras["xueqiu.symbol_name"] = name
			}
		}
		return d.stampEntity(domain.Entity{
			Subject: domain.SymbolSubject(sym),
			Handle:  sym,
			Name:    name,
			Symbol:  inferSymbolFacet(sym),
			Extras:  extras,
		}), nil
	default:
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web does not support entity kind "+string(req.Subject.Kind))
	}
}

func isCubeEntity(ent domain.Entity) bool {
	if isCubeSymbol(ent.Subject.ID) {
		return true
	}
	if ent.Symbol != nil && strings.EqualFold(ent.Symbol.Market, "CUBE") {
		return true
	}
	if ent.Extras != nil {
		if v, ok := ent.Extras["xueqiu.is_cube"].(bool); ok && v {
			return true
		}
	}
	return false
}

func entityHasFriendlyName(ent domain.Entity) bool {
	name := strings.TrimSpace(ent.Name)
	return name != "" && !strings.EqualFold(name, strings.TrimSpace(ent.Subject.ID))
}

func mergeSymbolEntity(dst, src domain.Entity) domain.Entity {
	if !entityHasFriendlyName(dst) && entityHasFriendlyName(src) {
		dst.Name = src.Name
	}
	if dst.Symbol == nil && src.Symbol != nil {
		dst.Symbol = src.Symbol
	} else if dst.Symbol != nil && src.Symbol != nil {
		if dst.Symbol.Price <= 0 && src.Symbol.Price > 0 {
			dst.Symbol.Price = src.Symbol.Price
		}
		if dst.Symbol.Pct == 0 && src.Symbol.Pct != 0 {
			dst.Symbol.Pct = src.Symbol.Pct
		}
	}
	if dst.Bio == "" && src.Bio != "" {
		dst.Bio = src.Bio
	}
	if dst.Extras == nil && len(src.Extras) > 0 {
		dst.Extras = make(domain.Extras, len(src.Extras))
	}
	for k, v := range src.Extras {
		if _, exists := dst.Extras[k]; !exists {
			dst.Extras[k] = v
		}
	}
	return dst
}

func symbolSearchMatchRank(ent domain.Entity, query, normStock string) int {
	idL := strings.ToLower(strings.TrimSpace(ent.Subject.ID))
	nameL := strings.ToLower(strings.TrimSpace(ent.Name))
	qL := strings.ToLower(strings.TrimSpace(query))
	normL := strings.ToLower(strings.TrimSpace(normStock))
	if (normL != "" && idL == normL) || (qL != "" && (idL == qL || nameL == qL)) {
		return 0
	}
	if qL != "" && (strings.HasPrefix(idL, qL) || strings.HasPrefix(nameL, qL)) {
		return 1
	}
	if normL != "" && strings.HasPrefix(idL, normL) {
		return 1
	}
	if qL != "" && (strings.Contains(idL, qL) || strings.Contains(nameL, qL)) {
		return 2
	}
	return 3
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	if req.Kind == domain.SubjectSelf {
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
	}
	if req.Kind == domain.SubjectSymbol {
		q := strings.TrimSpace(req.Query)
		if q == "" {
			if d.SessionTier() == domain.SessionTierGuestReadOnly {
				return provider.ListEntitiesResult{}, nil
			}
			if err := d.RequireAuthenticated(); err != nil {
				return provider.ListEntitiesResult{}, err
			}
			ents, err := d.transport.ListFollowedSymbols(ctx, "")
			if err != nil {
				return provider.ListEntitiesResult{}, err
			}
			out := make([]domain.Entity, 0, len(ents))
			for _, ent := range ents {
				out = append(out, d.stampEntity(ent))
			}
			return provider.ListEntitiesResult{Entities: out}, nil
		}
		page, _ := strconv.Atoi(req.PageToken)
		upperQ := strings.ToUpper(q)
		normStock := normalizeStockQuery(q)

		byKey := make(map[string]int)
		var merged []domain.Entity
		add := func(ent domain.Entity) {
			key := strings.ToUpper(strings.TrimSpace(ent.Subject.ID))
			if key == "" {
				return
			}
			ent = d.stampEntity(ent)
			if idx, exists := byKey[key]; exists {
				merged[idx] = mergeSymbolEntity(merged[idx], ent)
				return
			}
			byKey[key] = len(merged)
			merged = append(merged, ent)
		}

		stockEnts, stockNext, stockErr := d.transport.SearchStocks(ctx, q, int32(page), req.PageSize)
		if stockErr == nil {
			for _, ent := range stockEnts {
				add(ent)
			}
		}
		cubeEnts, cubeNext, cubeErr := d.transport.SearchCubes(ctx, q, int32(page), req.PageSize)
		if cubeErr == nil {
			for _, ent := range cubeEnts {
				add(ent)
			}
		}
		if isCubeSymbol(upperQ) {
			if idx, ok := byKey[upperQ]; !ok || !entityHasFriendlyName(merged[idx]) {
				if exact, gerr := d.transport.GetCube(ctx, upperQ); gerr == nil {
					add(exact)
				} else if len(merged) == 0 && cubeErr == nil {
					cubeErr = gerr
				}
			}
		}
		if normStock != "" {
			if idx, ok := byKey[normStock]; !ok || !entityHasFriendlyName(merged[idx]) {
				if exact, gerr := d.transport.GetStock(ctx, normStock); gerr == nil {
					add(exact)
				} else if len(merged) == 0 && stockErr == nil {
					stockErr = gerr
				}
			}
		}

		if len(merged) == 0 && stockErr != nil && cubeErr != nil {
			if errors.Is(stockErr, domain.ErrAuthRequired) || errors.Is(stockErr, domain.ErrRateLimited) {
				return provider.ListEntitiesResult{}, stockErr
			}
			if errors.Is(cubeErr, domain.ErrAuthRequired) || errors.Is(cubeErr, domain.ErrRateLimited) {
				return provider.ListEntitiesResult{}, cubeErr
			}
			if !errors.Is(stockErr, domain.ErrNotFound) {
				return provider.ListEntitiesResult{}, stockErr
			}
			return provider.ListEntitiesResult{}, cubeErr
		}

		preferCube := isCubeSymbol(upperQ) || strings.HasPrefix(upperQ, "ZH") || strings.HasPrefix(upperQ, "SP")
		preferStock := isStockLikeQuery(q)
		sort.SliceStable(merged, func(i, j int) bool {
			ei, ej := merged[i], merged[j]
			if preferCube {
				ci, cj := isCubeEntity(ei), isCubeEntity(ej)
				if ci != cj {
					return ci
				}
			} else if preferStock {
				ri := symbolSearchMatchRank(ei, q, normStock)
				rj := symbolSearchMatchRank(ej, q, normStock)
				if (ri == 0) != (rj == 0) {
					return ri == 0
				}
				si, sj := !isCubeEntity(ei), !isCubeEntity(ej)
				if si != sj {
					return si
				}
				if ri != rj {
					return ri < rj
				}
			}
			ri := symbolSearchMatchRank(ei, q, normStock)
			rj := symbolSearchMatchRank(ej, q, normStock)
			if ri != rj {
				return ri < rj
			}
			fi, fj := entityHasFriendlyName(ei), entityHasFriendlyName(ej)
			if fi != fj {
				return fi
			}
			return strings.ToUpper(ei.Subject.ID) < strings.ToUpper(ej.Subject.ID)
		})

		next := cubeNext
		if next == "" {
			next = stockNext
		}
		return provider.ListEntitiesResult{Entities: merged, NextPageToken: next}, nil
	}
	if req.Kind != domain.SubjectUser && req.Kind != domain.SubjectUnspecified {
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web only lists user and symbol entities")
	}
	if strings.TrimSpace(req.Query) == "" {
		if d.SessionTier() == domain.SessionTierGuestReadOnly {
			return provider.ListEntitiesResult{}, nil
		}
		if err := d.RequireAuthenticated(); err != nil {
			return provider.ListEntitiesResult{}, err
		}
		edges, err := d.transport.ListSubscriptions(ctx, "")
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		out := make([]domain.Entity, 0, len(edges))
		for _, e := range edges {
			if e.Entity != nil {
				out = append(out, d.stampEntity(*e.Entity))
			}
		}
		return provider.ListEntitiesResult{Entities: out}, nil
	}
	page, _ := strconv.Atoi(req.PageToken)
	ents, next, err := d.transport.SearchUsers(ctx, req.Query, int32(page), req.PageSize)
	if err != nil {
		return provider.ListEntitiesResult{}, err
	}
	out := make([]domain.Entity, 0, len(ents))
	for _, ent := range ents {
		out = append(out, d.stampEntity(ent))
	}
	return provider.ListEntitiesResult{Entities: out, NextPageToken: next}, nil
}

func (d *Driver) UpdateEntity(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind != domain.SubjectSelf && req.Subject.Kind != domain.SubjectUnspecified {
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web only supports updating self entity")
	}
	ent, err := d.transport.UpdateOwnProfile(ctx, req.DisplayName, req.Bio)
	if err != nil {
		return domain.Entity{}, err
	}
	return d.stampEntity(ent), nil
}

func (d *Driver) SyncEntities(ctx context.Context, _ provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	edges, err := d.transport.ListSubscriptions(ctx, "")
	if err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	return provider.SyncEntitiesResult{
		Counts:   map[domain.SubjectKind]int32{domain.SubjectUser: int32(len(edges))},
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
	var (
		edges []domain.RelationEdge
		err   error
	)
	switch req.Kind {
	case domain.RelationKindFollowing, domain.RelationKindUnspecified:
		edges, err = d.transport.ListSubscriptions(ctx, req.Query)
	case domain.RelationKindFollower:
		edges, err = d.transport.ListFollowers(ctx, req.Query)
	default:
		return provider.ListRelationsResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web only supports following and follower relations")
	}
	if err != nil {
		return provider.ListRelationsResult{}, err
	}
	for i := range edges {
		edges[i].AccountID = d.Config().AccountID
		if edges[i].Entity != nil {
			ent := d.stampEntity(*edges[i].Entity)
			edges[i].Entity = &ent
		}
	}
	return provider.ListRelationsResult{Edges: edges}, nil
}

func (d *Driver) ActRelation(ctx context.Context, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ActRelationResult{}, err
	}
	if req.Target.Kind != domain.SubjectUser && req.Target.Kind != domain.SubjectUnspecified {
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web only supports following user subjects")
	}
	if strings.TrimSpace(req.Target.ID) == "" {
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrInvalidArgument, "target.id is required")
	}
	switch req.Action {
	case domain.RelationActionFollow:
		edge, err := d.transport.FollowUser(ctx, req.Target.ID)
		if err != nil {
			return provider.ActRelationResult{}, err
		}
		edge.AccountID = d.Config().AccountID
		return provider.ActRelationResult{Handled: true, Edge: &edge}, nil
	case domain.RelationActionUnfollow:
		if err := d.transport.UnfollowUser(ctx, req.Target.ID); err != nil {
			return provider.ActRelationResult{}, err
		}
		edge := domain.RelationEdge{
			EdgeID:    req.Target.ID,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Target:    domain.UserSubject(req.Target.ID),
			Kind:      domain.RelationKindFollowing,
			Direction: "outgoing",
			State:     "removed",
			UpdatedAt: d.Now(),
		}
		return provider.ActRelationResult{Handled: true, Edge: &edge}, nil
	default:
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported relation action: "+string(req.Action))
	}
}

// -----------------------------------------------------------------------------
// 4. ContentPort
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
	pub, err := d.transport.GetPost(ctx, req.Subject.ID)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.stampPub(pub), nil
}

func (d *Driver) ListContent(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListContentResult{}, err
	}
	var (
		pubs []domain.Publication
		next string
		err  error
	)
	sym, _ := req.Extras.GetString("xueqiu.symbol")
	if strings.TrimSpace(sym) == "" {
		sym, _ = req.Extras.GetString("symbol")
	}
	sym = strings.TrimSpace(sym)
	fetchSymbol := func(code string) ([]domain.Publication, string, error) {
		if isCubeSymbol(code) && !strings.EqualFold(req.FeedKind, "comments") && !strings.EqualFold(req.FeedKind, "timeline") {
			return d.transport.ListCubeRebalancings(ctx, code, req.PageSize, req.PageToken)
		}
		return d.transport.ListStockTimeline(ctx, code, req.PageSize, req.PageToken)
	}
	switch {
	case req.Query != "":
		pubs, next, err = d.transport.SearchPosts(ctx, req.Query, sym, req.PageSize, req.PageToken)
	case req.Target.Kind == domain.SubjectSymbol:
		pubs, next, err = fetchSymbol(req.Target.ID)
	case req.Target.Kind == domain.SubjectUser:
		pubs, next, err = d.transport.ListUserTimeline(ctx, req.Target.ID, req.FeedKind, req.PageSize, req.PageToken)
	case req.Target.Kind == domain.SubjectFeed:
		tid := strings.TrimSpace(req.Target.ID)
		upperTID := strings.ToUpper(tid)
		switch {
		case strings.EqualFold(tid, "home") || strings.EqualFold(tid, "following"):
			if d.SessionTier() == domain.SessionTierGuestReadOnly {
				pubs, next, err = d.transport.ListHotFeed(ctx, req.PageSize, req.PageToken)
			} else {
				pubs, next, err = d.transport.ListHomeTimeline(ctx, req.PageSize, req.PageToken)
			}
		case isCubeSymbol(upperTID) || stockPrefixedRe.MatchString(upperTID):
			pubs, next, err = fetchSymbol(upperTID)
		case strings.EqualFold(req.FeedKind, "home") || strings.EqualFold(req.FeedKind, "following"):
			if d.SessionTier() == domain.SessionTierGuestReadOnly {
				pubs, next, err = d.transport.ListHotFeed(ctx, req.PageSize, req.PageToken)
			} else {
				pubs, next, err = d.transport.ListHomeTimeline(ctx, req.PageSize, req.PageToken)
			}
		default:
			pubs, next, err = d.transport.ListHotFeed(ctx, req.PageSize, req.PageToken)
		}
	case sym != "":
		pubs, next, err = fetchSymbol(sym)
	case strings.EqualFold(req.FeedKind, "home") || strings.EqualFold(req.FeedKind, "following"):
		if d.SessionTier() == domain.SessionTierGuestReadOnly {
			pubs, next, err = d.transport.ListHotFeed(ctx, req.PageSize, req.PageToken)
		} else {
			pubs, next, err = d.transport.ListHomeTimeline(ctx, req.PageSize, req.PageToken)
		}
	default:
		pubs, next, err = d.transport.ListHotFeed(ctx, req.PageSize, req.PageToken)
	}
	if err != nil {
		return provider.ListContentResult{}, err
	}
	for i := range pubs {
		pubs[i] = d.stampPub(pubs[i])
	}
	return provider.ListContentResult{Items: pubs, NextPageToken: next}, nil
}

func (d *Driver) resolveMediaBytes(ctx context.Context, ref domain.MediaRef) ([]byte, string, string, error) {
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
		data, err := providerkit.ReadBounded(rc, maxMediaBytes)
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
		data, meta, err := providerkit.FetchSafeURL(ctx, d.safeMediaClient(), ref.RemoteURL, maxMediaBytes)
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

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	if len(req.Media) > 0 {
		resolved := make([]domain.MediaRef, 0, len(req.Media))
		for _, m := range req.Media {
			if m.RemoteURL != "" && m.State() == domain.MediaRefStateRemoteURL {
				resolved = append(resolved, m)
				continue
			}
			data, fn, mt, err := d.resolveMediaBytes(ctx, m)
			if err != nil {
				return domain.Publication{}, err
			}
			if len(data) > 0 {
				up, err := d.transport.UploadPhoto(ctx, fn, mt, data)
				if err != nil {
					return domain.Publication{}, err
				}
				resolved = append(resolved, up)
			}
		}
		req.Media = resolved
	}
	pub, err := d.transport.PublishPost(ctx, req)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.stampPub(pub), nil
}

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	list, next, err := d.transport.ListComments(ctx, req.Target.ID, req.PageSize, req.PageToken)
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
	c, err := d.transport.ReplyComment(ctx, req.Target.ID, req.ParentCommentID, req.Text)
	if err != nil {
		return domain.Comment{}, err
	}
	return d.stampComment(c), nil
}

// -----------------------------------------------------------------------------
// 5. InteractionPort
// -----------------------------------------------------------------------------

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	if req.Subject.Kind != domain.SubjectPublication && req.Subject.Kind != domain.SubjectUnspecified {
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web only supports reactions on publications")
	}
	return d.transport.SetLike(ctx, req.Subject.ID, req.Active)
}

func (d *Driver) SetPinned(ctx context.Context, req provider.SetPinnedRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	if req.Subject.Kind != domain.SubjectPublication && req.Subject.Kind != domain.SubjectUnspecified {
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "xueqiu.personal_web only supports pinning publications")
	}
	_, err := d.transport.PinPost(ctx, req.Subject.ID, req.Pinned)
	return req.Pinned, err
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	switch req.Subject.Kind {
	case domain.SubjectPublication:
		return d.transport.DeletePost(ctx, req.Subject.ID)
	case domain.SubjectComment:
		return d.transport.DeleteComment(ctx, req.Subject.ID)
	case domain.SubjectCollection:
		return d.transport.DeleteFavorite(ctx, req.Subject.ID)
	default:
		return domain.WrapError(domain.ErrUnsupportedCapability, "unsupported delete subject kind: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 6. CollectionPort
// -----------------------------------------------------------------------------

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	items, next, err := d.transport.ListFavorites(ctx, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	for i := range items {
		items[i].AccountID = d.Config().AccountID
	}
	return provider.ListCollectionsResult{Items: items, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, subject domain.SubjectRef) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	it, err := d.transport.GetFavorite(ctx, subject.ID)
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
	it, err := d.transport.AddFavorite(ctx, req)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	it.AccountID = d.Config().AccountID
	return it, nil
}

// -----------------------------------------------------------------------------
// 7. MediaPort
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
		data, err = providerkit.ReadBounded(req.Reader, maxMediaBytes)
		filename = req.Meta.Filename
		mimeType = req.Meta.MimeType
	} else {
		data, filename, mimeType, err = d.resolveMediaBytes(ctx, req.Ref)
	}
	if err != nil {
		return domain.MediaRef{}, err
	}
	if len(data) == 0 {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "non-empty media content is required for UploadMedia")
	}
	return d.transport.UploadPhoto(ctx, filename, mimeType, data)
}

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
// 8. InsightPort
// -----------------------------------------------------------------------------

func (d *Driver) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		if err := d.RequireAuthenticated(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		m, err := d.transport.GetAccountMetrics(ctx)
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		m.AccountID = d.Config().AccountID
		return m, nil
	case domain.SubjectPublication:
		if err := d.requireReadable(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		m, err := d.transport.GetContentMetrics(ctx, req.Subject.ID)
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
	postID := strings.TrimSpace(req.Subject.ID)
	if postID == "" && req.URL != "" {
		parts := strings.Split(strings.TrimRight(req.URL, "/"), "/")
		postID = parts[len(parts)-1]
	}
	if postID == "" {
		return domain.ArticleContent{}, domain.WrapError(domain.ErrInvalidArgument, "subject.id or url is required for ExtractArticle")
	}
	return d.transport.ReadArticle(ctx, postID)
}
