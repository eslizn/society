package doubanpersonal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 1. AuthPort (7 methods)
// -----------------------------------------------------------------------------

func (d *Driver) applyAuthenticatedSnapshot(ctx context.Context, snap SessionSnapshot) {
	d.mu.Lock()
	d.authed = true
	if snap.Cookie != "" {
		d.dbCfg.Cookie = snap.Cookie
	}
	if snap.DBCL2 != "" {
		d.dbCfg.DBCL2 = snap.DBCL2
	}
	if snap.CK != "" {
		d.dbCfg.CK = snap.CK
	}
	if snap.BID != "" {
		d.dbCfg.BID = snap.BID
	}
	if snap.UID != "" {
		d.dbCfg.UID = snap.UID
	}
	d.mu.Unlock()
	d.refreshTier("authenticated")
	if ss, err := d.SessionState(ctx); err == nil && len(ss.Patch) > 0 {
		d.persistSession(ctx, ss.Patch, nil)
	}
}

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
			SessionID: "douban-ticket-" + strconv.FormatInt(d.Now().UnixNano(), 10),
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Kind:      domain.AuthStepKindTicket,
			Prompt:    "Submit a Douban Cookie header, db1_ compact ticket, or fields[dbcl2] with optional ck/bid/uid",
			ExpiresAt: d.Now().Add(10 * time.Minute),
		}
		return d.authMgr.StartInteractive(ch), nil
	}

	qr, err := d.transport.GetQRCode(ctx)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	sessionID := "douban-qr-" + strconv.FormatInt(d.Now().UnixNano(), 10)
	d.mu.Lock()
	d.qrCode = qr.Code
	d.mu.Unlock()

	interval, maxRefreshes := providerkit.ParseQRParams(d.dbCfg.AuthPollIntervalMS, d.dbCfg.MaxQRRefreshes, req.Params)
	initial := domain.AuthChallenge{
		SessionID:    sessionID,
		AccountID:    d.Config().AccountID,
		Method:       domain.AuthMethodQR,
		Kind:         domain.AuthStepKindQRCode,
		Prompt:       "Scan the QR code with the Douban mobile app to sign in",
		QRCodeURL:    qr.LoginURL,
		QRCodePNG:    qr.PNGBytes,
		ChallengeID:  qr.Code,
		PollInterval: interval,
		ExpiresAt:    qr.ExpiresAt,
	}
	return d.authMgr.StartPolled(initial, providerkit.AuthPollConfig{
		Interval:     interval,
		MaxRefreshes: maxRefreshes,
		PollFunc: func(pCtx context.Context, _ domain.AuthChallenge) (providerkit.AuthPollOutcome, error) {
			d.mu.RLock()
			code := d.qrCode
			d.mu.RUnlock()
			res, pollErr := d.transport.CheckQRCode(pCtx, code)
			if pollErr != nil {
				if errors.Is(pollErr, domain.ErrRateLimited) || errors.Is(pollErr, domain.ErrAuthRequired) {
					return providerkit.AuthPollOutcome{
						Challenge: domain.AuthChallenge{
							FallbackMethods: []domain.AuthMethod{domain.AuthMethodTicket},
						},
					}, pollErr
				}
				return providerkit.AuthPollOutcome{}, pollErr
			}
			switch res.Status {
			case "scan":
				return providerkit.AuthPollOutcome{
					Challenge: domain.AuthChallenge{
						Kind:        domain.AuthStepKindConfirmDevice,
						Prompt:      "QR code scanned; please confirm login in the Douban app",
						ChallengeID: code,
					},
				}, nil
			case "login":
				pSaveCtx, cancel := context.WithTimeout(context.WithoutCancel(pCtx), 5*time.Second)
				d.applyAuthenticatedSnapshot(pSaveCtx, res.Session)
				cancel()
				return providerkit.AuthPollOutcome{
					Challenge: domain.AuthChallenge{
						Kind:        domain.AuthStepKindCompleted,
						Prompt:      "Douban QR login completed",
						ChallengeID: code,
					},
				}, nil
			case "expired", "cancel":
				msg := "Douban QR code expired"
				if res.Status == "cancel" {
					msg = "Douban QR login was canceled in the app"
				}
				return providerkit.AuthPollOutcome{
					Expired: true,
					Challenge: domain.AuthChallenge{
						ErrorMessage:    msg,
						FallbackMethods: []domain.AuthMethod{domain.AuthMethodTicket},
					},
				}, nil
			default:
				return providerkit.AuthPollOutcome{
					Challenge: domain.AuthChallenge{
						Kind:        domain.AuthStepKindQRCode,
						Prompt:      "Scan the QR code with the Douban mobile app to sign in",
						ChallengeID: code,
					},
				}, nil
			}
		},
		RefreshFunc: func(rCtx context.Context, _ domain.AuthChallenge) (domain.AuthChallenge, error) {
			nextQR, refErr := d.transport.GetQRCode(rCtx)
			if refErr != nil {
				return domain.AuthChallenge{}, refErr
			}
			d.mu.Lock()
			d.qrCode = nextQR.Code
			d.mu.Unlock()
			return domain.AuthChallenge{
				Kind:        domain.AuthStepKindQRCode,
				Prompt:      "QR code refreshed; scan the new QR code with the Douban app",
				QRCodeURL:   nextQR.LoginURL,
				QRCodePNG:   nextQR.PNGBytes,
				ChallengeID: nextQR.Code,
				ExpiresAt:   nextQR.ExpiresAt,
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
	snap, err := parseTicketInput(sub.Secret, sub.Fields)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if snap.BID == "" {
		snap.BID = d.transport.SessionSnapshot().BID
	}
	prevSnap := d.transport.SessionSnapshot()
	d.mu.RLock()
	wasAuthed := d.authed
	d.mu.RUnlock()

	// Install candidate credentials and always validate via /mine/.
	d.transport.SetSession(snap)
	if err := d.transport.ensureCKAndSelf(ctx); err != nil {
		if wasAuthed {
			d.transport.SetSession(prevSnap)
		} else {
			d.transport.ClearSession()
		}
		return domain.AuthChallenge{}, err
	}
	d.applyAuthenticatedSnapshot(ctx, d.transport.SessionSnapshot())
	return d.authMgr.CompletePreempting(domain.AuthChallenge{
		SessionID: sub.SessionID,
		AccountID: d.Config().AccountID,
		Method:    domain.AuthMethodTicket,
		Prompt:    "Douban session ticket accepted",
	}), nil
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
	d.transport.ClearSession()
	d.mu.Lock()
	d.authed = false
	d.qrCode = ""
	d.dbCfg.Cookie = ""
	d.dbCfg.DBCL2 = ""
	d.dbCfg.CK = ""
	d.dbCfg.UID = ""
	d.mu.Unlock()
	d.persistSession(ctx, nil, []string{"cookie", "dbcl2", "ck", "uid"})
	d.refreshTier("")
	return nil
}

func (d *Driver) SessionState(_ context.Context) (provider.SessionState, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	patch := make(map[string]any)
	if d.authed {
		if d.dbCfg.Cookie != "" {
			patch["cookie"] = d.dbCfg.Cookie
		}
		if d.dbCfg.DBCL2 != "" {
			patch["dbcl2"] = d.dbCfg.DBCL2
		}
		if d.dbCfg.CK != "" {
			patch["ck"] = d.dbCfg.CK
		}
		if d.dbCfg.BID != "" {
			patch["bid"] = d.dbCfg.BID
		}
		if d.dbCfg.UID != "" {
			patch["uid"] = d.dbCfg.UID
		}
	}
	return provider.SessionState{
		Patch:     patch,
		ClearKeys: []string{"cookie", "dbcl2", "ck", "uid"},
	}, nil
}

// -----------------------------------------------------------------------------
// 2. EntityPort (4 methods)
// -----------------------------------------------------------------------------

type doubanUserJSON struct {
	ID          any    `json:"id"`
	UID         string `json:"uid"`
	Name        string `json:"name"`
	Intro       string `json:"intro"`
	Signature   string `json:"signature"`
	LargeAvatar string `json:"large_avatar"`
	Avatar      string `json:"avatar"`
	LocName     string `json:"loc_name"`
	Loc         struct {
		Name string `json:"name"`
	} `json:"loc"`
	Followed       bool  `json:"followed"`
	FollowersCount int64 `json:"followers_count"`
	FollowingCount int64 `json:"following_count"`
	StatusesCount  int64 `json:"statuses_count"`
}

func (d *Driver) userEntity(u doubanUserJSON, self bool) domain.Entity {
	id := flexString(u.ID)
	subj := domain.UserSubject(id)
	if self {
		subj = domain.SelfSubject()
	}
	city := defaultStr(u.LocName, u.Loc.Name)
	return domain.Entity{
		Subject:   subj,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Handle:    defaultStr(u.UID, id),
		Name:      u.Name,
		AvatarURL: defaultStr(u.LargeAvatar, u.Avatar),
		Bio:       defaultStr(u.Intro, u.Signature),
		Profile:   &domain.ProfileFacet{City: city},
		Relation:  &domain.RelationFacet{IsFollowing: u.Followed},
		UpdatedAt: d.Now(),
		Extras: domain.Extras{
			"douban.user_id":         id,
			"douban.followers_count": u.FollowersCount,
			"douban.following_count": u.FollowingCount,
			"douban.statuses_count":  u.StatusesCount,
		},
	}
}

type doubanGroupJSON struct {
	ID             any    `json:"id"`
	Name           string `json:"name"`
	Title          string `json:"title"`
	Desc           string `json:"desc"`
	Avatar         string `json:"avatar"`
	MemberCount    int32  `json:"member_count"`
	MemberCountAlt int32  `json:"members_count"`
	Owner          struct {
		ID   any    `json:"id"`
		Name string `json:"name"`
	} `json:"owner"`
}

func (d *Driver) groupEntity(g doubanGroupJSON) domain.Entity {
	id := flexString(g.ID)
	mc := g.MemberCount
	if mc == 0 {
		mc = g.MemberCountAlt
	}
	name := defaultStr(g.Name, g.Title)
	return domain.Entity{
		Subject:   domain.RoomSubject(id),
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Handle:    id,
		Name:      name,
		AvatarURL: g.Avatar,
		Bio:       g.Desc,
		Room: &domain.RoomFacet{
			Topic:        name,
			Announcement: g.Desc,
			OwnerID:      flexString(g.Owner.ID),
			MemberCount:  mc,
		},
		UpdatedAt: d.Now(),
	}
}

type doubanWorkJSON struct {
	ID         any      `json:"id"`
	Type       string   `json:"type"`
	TargetType string   `json:"target_type"`
	Title      string   `json:"title"`
	Subtitle   string   `json:"card_subtitle"`
	SubTitle   string   `json:"subtitle"`
	Intro      string   `json:"intro"`
	URL        string   `json:"url"`
	PubDate    []string `json:"pubdate"`
	Year       string   `json:"year"`
	ISBN       string   `json:"isbn"`
	IMDb       string   `json:"imdb"`
	Authors    []string `json:"author"`
	Publisher  []string `json:"press"`
	Directors  []struct {
		Name string `json:"name"`
	} `json:"directors"`
	Actors []struct {
		Name string `json:"name"`
	} `json:"actors"`
	Pic struct {
		Large  string `json:"large"`
		Normal string `json:"normal"`
	} `json:"pic"`
	CoverURL string `json:"cover_url"`
	Rating   struct {
		Value float64 `json:"value"`
		Count int64   `json:"count"`
	} `json:"rating"`
	Interest *struct {
		Status string `json:"status"`
		Rating *struct {
			Value int `json:"value"`
		} `json:"rating"`
	} `json:"interest"`
}

func (d *Driver) workEntity(w doubanWorkJSON, defaultCat string) domain.Entity {
	id := flexString(w.ID)
	cat := defaultStr(w.Type, defaultStr(w.TargetType, defaultCat))
	cat = normalizeWorkCategory(cat)
	var creators []string
	for _, a := range w.Authors {
		if strings.TrimSpace(a) != "" {
			creators = append(creators, strings.TrimSpace(a))
		}
	}
	for _, dir := range w.Directors {
		if strings.TrimSpace(dir.Name) != "" {
			creators = append(creators, strings.TrimSpace(dir.Name))
		}
	}
	relDate := strings.TrimSpace(w.Year)
	if relDate == "" && len(w.PubDate) > 0 {
		relDate = strings.TrimSpace(w.PubDate[0])
	}
	publisher := ""
	if len(w.Publisher) > 0 {
		publisher = strings.TrimSpace(w.Publisher[0])
	}
	markState := ""
	userRating := 0
	if w.Interest != nil {
		switch strings.ToLower(strings.TrimSpace(w.Interest.Status)) {
		case "mark", "wish":
			markState = "wish"
		case "doing", "do":
			markState = "do"
		case "done", "collect":
			markState = "collect"
		}
		if w.Interest.Rating != nil {
			userRating = w.Interest.Rating.Value
		}
	}
	return domain.Entity{
		Subject:   domain.WorkSubject(cat + ":" + id),
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Handle:    id,
		Name:      w.Title,
		CoverURL:  defaultStr(w.Pic.Large, defaultStr(w.Pic.Normal, w.CoverURL)),
		Bio:       w.Intro,
		Work: &domain.WorkFacet{
			Category:      cat,
			Subtitle:      defaultStr(w.Subtitle, w.SubTitle),
			Creators:      creators,
			Publisher:     publisher,
			ReleaseDate:   relDate,
			ExternalID:    defaultStr(w.ISBN, w.IMDb),
			Rating:        w.Rating.Value,
			RatingCount:   w.Rating.Count,
			UserMarkState: markState,
			UserRating:    userRating,
		},
		UpdatedAt: d.Now(),
		Extras: domain.Extras{
			"douban.work_category": cat,
			"douban.url":           w.URL,
		},
	}
}

func (d *Driver) GetEntity(ctx context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	switch req.Subject.Kind {
	case domain.SubjectSelf:
		if err := d.requireAuthed(); err != nil {
			return domain.Entity{}, err
		}
		uid := d.transport.currentUID()
		if uid == "" {
			if err := d.transport.ensureCKAndSelf(ctx); err != nil {
				return domain.Entity{}, err
			}
			uid = d.transport.currentUID()
		}
		var u doubanUserJSON
		if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/user/"+url.PathEscape(uid), "mine/", nil, nil, nil, true, &u); err != nil {
			return domain.Entity{}, err
		}
		return d.userEntity(u, true), nil

	case domain.SubjectUser:
		if err := d.requireReadable(); err != nil {
			return domain.Entity{}, err
		}
		var u doubanUserJSON
		if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/user/"+url.PathEscape(req.Subject.ID), "people/"+req.Subject.ID+"/", nil, nil, nil, false, &u); err != nil {
			return domain.Entity{}, err
		}
		return d.userEntity(u, false), nil

	case domain.SubjectRoom:
		if err := d.requireReadable(); err != nil {
			return domain.Entity{}, err
		}
		gid := parseGroupID(req.Subject.ID)
		var g doubanGroupJSON
		err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/group/"+url.PathEscape(gid), "group/"+gid+"/", nil, nil, nil, false, &g)
		if shouldFallbackFrodo(err) {
			err = d.transport.doFrodoJSON(ctx, http.MethodGet, "/api/v2/group/"+url.PathEscape(gid), nil, &g)
		}
		if err != nil {
			return domain.Entity{}, err
		}
		if flexString(g.ID) == "" {
			g.ID = gid
		}
		return d.groupEntity(g), nil

	case domain.SubjectWork:
		if err := d.requireReadable(); err != nil {
			return domain.Entity{}, err
		}
		defaultCat := "movie"
		if c, _ := req.Extras.GetString("douban.work_category"); c != "" {
			defaultCat = c
		}
		cat, id := parseWorkRef(req.Subject.ID, defaultCat)
		var w doubanWorkJSON
		err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/"+cat+"/"+url.PathEscape(id), cat+"/subject/"+id+"/", nil, nil, nil, false, &w)
		if shouldFallbackFrodo(err) {
			err = d.transport.doFrodoJSON(ctx, http.MethodGet, "/api/v2/"+cat+"/"+url.PathEscape(id), nil, &w)
		}
		if err != nil {
			return domain.Entity{}, err
		}
		if flexString(w.ID) == "" {
			w.ID = id
		}
		return d.workEntity(w, cat), nil

	case domain.SubjectConversation:
		if err := d.requireAuthed(); err != nil {
			return domain.Entity{}, err
		}
		return domain.Entity{
			Subject:      req.Subject,
			AccountID:    d.Config().AccountID,
			Platform:     Platform,
			Name:         "Doumail " + req.Subject.ID,
			Conversation: &domain.ConversationFacet{},
			UpdatedAt:    d.Now(),
		}, nil

	default:
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Subject.Kind))
	}
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	count := int(req.PageSize)
	if count <= 0 || count > 50 {
		count = 20
	}
	start, _ := strconv.Atoi(strings.TrimSpace(req.PageToken))

	switch req.Kind {
	case domain.SubjectSelf:
		if err := d.requireAuthed(); err != nil {
			return provider.ListEntitiesResult{}, err
		}
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
	case domain.SubjectUser:
		if err := d.requireReadable(); err != nil {
			return provider.ListEntitiesResult{}, err
		}
		if strings.TrimSpace(req.Query) != "" {
			q := url.Values{"q": {req.Query}, "start": {strconv.Itoa(start)}, "count": {strconv.Itoa(count)}}
			var resp struct {
				Users []doubanUserJSON `json:"users"`
				Items []doubanUserJSON `json:"items"`
				Total int              `json:"total"`
			}
			if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/search/user_complete", "search/", q, nil, nil, false, &resp); err != nil {
				return provider.ListEntitiesResult{}, err
			}
			list := resp.Users
			if len(list) == 0 {
				list = resp.Items
			}
			out := make([]domain.Entity, 0, len(list))
			for _, u := range list {
				out = append(out, d.userEntity(u, false))
			}
			next := ""
			if start+len(out) < resp.Total && len(out) > 0 {
				next = strconv.Itoa(start + len(out))
			}
			return provider.ListEntitiesResult{Entities: out, NextPageToken: next}, nil
		}
		if d.SessionTier() != domain.SessionTierAuthenticated {
			return provider.ListEntitiesResult{}, nil
		}
		uid := d.transport.currentUID()
		q := url.Values{"start": {strconv.Itoa(start)}, "count": {strconv.Itoa(count)}}
		var resp struct {
			Users []doubanUserJSON `json:"users"`
			Total int              `json:"total"`
		}
		if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/user/"+url.PathEscape(uid)+"/following", "mine/", q, nil, nil, true, &resp); err != nil {
			return provider.ListEntitiesResult{}, err
		}
		out := make([]domain.Entity, 0, len(resp.Users))
		for _, u := range resp.Users {
			out = append(out, d.userEntity(u, false))
		}
		next := ""
		if start+len(out) < resp.Total && len(out) > 0 {
			next = strconv.Itoa(start + len(out))
		}
		return provider.ListEntitiesResult{Entities: out, NextPageToken: next}, nil

	case domain.SubjectRoom:
		if err := d.requireReadable(); err != nil {
			return provider.ListEntitiesResult{}, err
		}
		q := url.Values{"start": {strconv.Itoa(start)}, "count": {strconv.Itoa(count)}}
		var resp struct {
			Groups []doubanGroupJSON `json:"groups"`
			Items  []doubanGroupJSON `json:"items"`
			Total  int               `json:"total"`
		}
		var err error
		if strings.TrimSpace(req.Query) != "" {
			q.Set("q", req.Query)
			err = d.transport.doRexxarJSON(ctx, http.MethodGet, "/search/groups", "group/search/", q, nil, nil, false, &resp)
		} else {
			if d.SessionTier() != domain.SessionTierAuthenticated {
				return provider.ListEntitiesResult{}, nil
			}
			uid := d.transport.currentUID()
			if uid == "" {
				return provider.ListEntitiesResult{}, nil
			}
			err = d.transport.doRexxarJSON(ctx, http.MethodGet, "/user/"+url.PathEscape(uid)+"/joined_groups", "group/", q, nil, nil, true, &resp)
			if shouldFallbackFrodo(err) {
				err = d.transport.doFrodoJSON(ctx, http.MethodGet, "/api/v2/group/user/"+url.PathEscape(uid)+"/joined_groups", q, &resp)
			}
		}
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		list := resp.Groups
		if len(list) == 0 {
			list = resp.Items
		}
		out := make([]domain.Entity, 0, len(list))
		for _, g := range list {
			out = append(out, d.groupEntity(g))
		}
		next := ""
		if start+len(out) < resp.Total && len(out) > 0 {
			next = strconv.Itoa(start + len(out))
		}
		return provider.ListEntitiesResult{Entities: out, NextPageToken: next}, nil

	case domain.SubjectWork:
		if err := d.requireReadable(); err != nil {
			return provider.ListEntitiesResult{}, err
		}
		defaultCat := "movie"
		if c, _ := req.Extras.GetString("douban.work_category"); c != "" {
			defaultCat = normalizeWorkCategory(c)
		}
		if strings.TrimSpace(req.Query) != "" {
			q := url.Values{"q": {req.Query}, "type": {defaultCat}, "start": {strconv.Itoa(start)}, "count": {strconv.Itoa(count)}}
			var resp struct {
				Subjects struct {
					Items []struct {
						Target doubanWorkJSON `json:"target"`
						doubanWorkJSON
					} `json:"items"`
					Total int `json:"total"`
				} `json:"subjects"`
				Items []struct {
					Target doubanWorkJSON `json:"target"`
					doubanWorkJSON
				} `json:"items"`
				Total int `json:"total"`
			}
			err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/search/subjects", "search/", q, nil, nil, false, &resp)
			if shouldFallbackFrodo(err) {
				err = d.transport.doFrodoJSON(ctx, http.MethodGet, "/api/v2/search/subjects", q, &resp)
			}
			if err != nil {
				return provider.ListEntitiesResult{}, err
			}
			items := resp.Subjects.Items
			total := resp.Subjects.Total
			if len(items) == 0 {
				items = resp.Items
				total = resp.Total
			}
			out := make([]domain.Entity, 0, len(items))
			for _, it := range items {
				w := it.doubanWorkJSON
				if flexString(it.Target.ID) != "" {
					w = it.Target
				}
				out = append(out, d.workEntity(w, defaultCat))
			}
			next := ""
			if start+len(out) < total && len(out) > 0 {
				next = strconv.Itoa(start + len(out))
			}
			return provider.ListEntitiesResult{Entities: out, NextPageToken: next}, nil
		}
		q := url.Values{"start": {strconv.Itoa(start)}, "count": {strconv.Itoa(count)}}
		var resp struct {
			SubjectCollectionItems []doubanWorkJSON `json:"subject_collection_items"`
			Total                  int              `json:"total"`
		}
		if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/subject_collection/movie_showing/items", "movie/", q, nil, nil, false, &resp); err != nil {
			return provider.ListEntitiesResult{}, err
		}
		out := make([]domain.Entity, 0, len(resp.SubjectCollectionItems))
		for _, w := range resp.SubjectCollectionItems {
			out = append(out, d.workEntity(w, defaultCat))
		}
		next := ""
		if start+len(out) < resp.Total && len(out) > 0 {
			next = strconv.Itoa(start + len(out))
		}
		return provider.ListEntitiesResult{Entities: out, NextPageToken: next}, nil

	case domain.SubjectConversation:
		if err := d.requireAuthed(); err != nil {
			return provider.ListEntitiesResult{}, err
		}
		_, data, err := d.transport.doWebGet(ctx, fmt.Sprintf("%s/doumail/?start=%d", d.transport.cfg.WebBaseURL, start), d.transport.cfg.WebBaseURL+"/doumail/", true)
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		trimmed := bytes.TrimSpace(data)
		var out []domain.Entity
		if len(trimmed) > 0 && trimmed[0] == '{' {
			var resp struct {
				Conversations []struct {
					ID   any    `json:"id"`
					Name string `json:"name"`
				} `json:"conversations"`
			}
			if err := decodeJSONBytes(trimmed, &resp); err == nil {
				for _, c := range resp.Conversations {
					id := flexString(c.ID)
					out = append(out, domain.Entity{
						Subject:      domain.ConversationSubject(id),
						AccountID:    d.Config().AccountID,
						Platform:     Platform,
						Name:         c.Name,
						Conversation: &domain.ConversationFacet{},
						UpdatedAt:    d.Now(),
					})
				}
			}
		} else {
			for _, m := range reDoumailItem.FindAllStringSubmatch(string(data), count) {
				out = append(out, domain.Entity{
					Subject:      domain.ConversationSubject(m[1]),
					AccountID:    d.Config().AccountID,
					Platform:     Platform,
					Name:         m[2],
					Conversation: &domain.ConversationFacet{},
					UpdatedAt:    d.Now(),
				})
			}
		}
		return provider.ListEntitiesResult{Entities: out}, nil

	default:
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity list kind: "+string(req.Kind))
	}
}

func (d *Driver) UpdateEntity(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind != domain.SubjectSelf {
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "only self profile updates are supported on Douban")
	}
	uid := d.transport.currentUID()
	if uid == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrAuthRequired, "missing Douban self UID")
	}
	intro := ""
	if req.Bio != nil {
		intro = *req.Bio
	}
	form := url.Values{"intro": {intro}}
	if _, err := d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/people/"+url.PathEscape(uid)+"/edit_intro", d.transport.cfg.WebBaseURL+"/people/"+uid+"/", form, nil); err != nil {
		return domain.Entity{}, err
	}
	return domain.Entity{
		Subject:   domain.SelfSubject(),
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Bio:       intro,
		UpdatedAt: d.Now(),
	}, nil
}

func (d *Driver) SyncEntities(context.Context, provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	return provider.SyncEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "SyncEntities is not supported by douban.personal_web")
}

// -----------------------------------------------------------------------------
// 3. RelationPort (2 methods)
// -----------------------------------------------------------------------------

func (d *Driver) ListRelations(ctx context.Context, req provider.ListRelationsRequest) (provider.ListRelationsResult, error) {
	if err := d.requireAuthed(); err != nil {
		return provider.ListRelationsResult{}, err
	}
	count := int(req.PageSize)
	if count <= 0 || count > 50 {
		count = 20
	}
	start, _ := strconv.Atoi(strings.TrimSpace(req.PageToken))

	if req.Kind == domain.RelationKindBlocked {
		_, data, err := d.transport.doWebGet(ctx, d.transport.cfg.WebBaseURL+"/contacts/blacklist", d.transport.cfg.WebBaseURL+"/contacts/list", true)
		if err != nil {
			return provider.ListRelationsResult{}, err
		}
		var edges []domain.RelationEdge
		trimmed := bytes.TrimSpace(data)
		if len(trimmed) > 0 && trimmed[0] == '{' {
			var resp struct {
				Users []doubanUserJSON `json:"users"`
			}
			if err := decodeJSONBytes(trimmed, &resp); err == nil {
				for _, u := range resp.Users {
					ent := d.userEntity(u, false)
					edges = append(edges, domain.RelationEdge{
						AccountID: d.Config().AccountID,
						Platform:  Platform,
						Target:    ent.Subject,
						Kind:      domain.RelationKindBlocked,
						Entity:    &ent,
						UpdatedAt: d.Now(),
					})
				}
			}
		} else {
			seen := make(map[string]bool)
			for _, m := range reBlacklistPeople.FindAllStringSubmatch(string(data), -1) {
				id := m[1]
				if seen[id] {
					continue
				}
				seen[id] = true
				edges = append(edges, domain.RelationEdge{
					AccountID: d.Config().AccountID,
					Platform:  Platform,
					Target:    domain.UserSubject(id),
					Kind:      domain.RelationKindBlocked,
					UpdatedAt: d.Now(),
				})
			}
		}
		return provider.ListRelationsResult{Edges: edges}, nil
	}

	uid := d.transport.currentUID()
	edgePath := "following"
	if req.Kind == domain.RelationKindFollower {
		edgePath = "followers"
	}
	q := url.Values{"start": {strconv.Itoa(start)}, "count": {strconv.Itoa(count)}}
	var resp struct {
		Users []doubanUserJSON `json:"users"`
		Total int              `json:"total"`
	}
	if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/user/"+url.PathEscape(uid)+"/"+edgePath, "mine/", q, nil, nil, true, &resp); err != nil {
		return provider.ListRelationsResult{}, err
	}
	edges := make([]domain.RelationEdge, 0, len(resp.Users))
	for _, u := range resp.Users {
		ent := d.userEntity(u, false)
		edges = append(edges, domain.RelationEdge{
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Target:    ent.Subject,
			Kind:      req.Kind,
			Entity:    &ent,
			UpdatedAt: d.Now(),
		})
	}
	next := ""
	if start+len(edges) < resp.Total && len(edges) > 0 {
		next = strconv.Itoa(start + len(edges))
	}
	return provider.ListRelationsResult{Edges: edges, NextPageToken: next}, nil
}

func (d *Driver) ActRelation(ctx context.Context, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	if err := d.requireAuthed(); err != nil {
		return provider.ActRelationResult{}, err
	}
	uid := req.Target.ID
	var err error
	switch req.Action {
	case domain.RelationActionFollow:
		_, err = d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/contact/addcontact", d.transport.cfg.WebBaseURL+"/people/"+uid+"/", url.Values{"people": {uid}}, nil)
	case domain.RelationActionUnfollow:
		_, err = d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/contact/removecontact", d.transport.cfg.WebBaseURL+"/people/"+uid+"/", url.Values{"people": {uid}}, nil)
	case domain.RelationActionBlock:
		_, err = d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/contact/addtoblacklist", d.transport.cfg.WebBaseURL+"/contacts/list", url.Values{"people": {uid}}, nil)
	case domain.RelationActionUnblock:
		q := url.Values{"remove": {uid}, "ck": {d.transport.currentCK()}}
		_, _, err = d.transport.doWebGet(ctx, d.transport.cfg.WebBaseURL+"/contacts/blacklist?"+q.Encode(), d.transport.cfg.WebBaseURL+"/contacts/blacklist", true)
	default:
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported relation action: "+string(req.Action))
	}
	if err != nil {
		return provider.ActRelationResult{}, err
	}
	return provider.ActRelationResult{Handled: true}, nil
}

// -----------------------------------------------------------------------------
// 4. RoomPort (LeaveRoom)
// -----------------------------------------------------------------------------

func (d *Driver) LeaveRoom(ctx context.Context, req provider.LeaveRoomRequest) error {
	if err := d.requireAuthed(); err != nil {
		return err
	}
	gid := parseGroupID(req.Room.ID)
	q := url.Values{"action": {"quit"}, "ck": {d.transport.currentCK()}}
	_, err := d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/group/"+url.PathEscape(gid)+"/?"+q.Encode(), d.transport.cfg.WebBaseURL+"/group/"+gid+"/", url.Values{}, nil)
	return err
}

// -----------------------------------------------------------------------------
// 5. MessagingPort (Doumail history & send)
// -----------------------------------------------------------------------------

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.requireAuthed(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	targetID := strings.TrimSpace(req.Target.ID)
	start, _ := strconv.Atoi(strings.TrimSpace(req.PageToken))
	form := url.Values{"target_id": {targetID}, "start": {strconv.Itoa(start)}}
	var resp struct {
		HTML     string `json:"html"`
		More     bool   `json:"more"`
		Messages []struct {
			ID       any    `json:"id"`
			SenderID any    `json:"sender_id"`
			Text     string `json:"text"`
			Time     string `json:"time"`
		} `json:"messages"`
	}
	if _, err := d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/doumail/loadmore", d.transport.cfg.WebBaseURL+"/doumail/"+targetID, form, &resp); err != nil {
		return provider.ListMessagesResult{}, err
	}
	var msgs []domain.Message
	if len(resp.Messages) > 0 {
		for _, m := range resp.Messages {
			id := flexString(m.ID)
			senderID := flexString(m.SenderID)
			msgs = append(msgs, domain.Message{
				Subject:    domain.MessageSubject(targetID, id),
				MessageID:  id,
				AccountID:  d.Config().AccountID,
				Platform:   Platform,
				Target:     domain.ConversationSubject(targetID),
				SenderID:   senderID,
				Kind:       domain.MessageKindText,
				Text:       m.Text,
				IsOutgoing: senderID != "" && senderID == d.transport.currentUID(),
				Timestamp:  parseDoubanTime(m.Time, d.Now()),
			})
		}
	} else if resp.HTML != "" {
		for _, m := range reDoumailChat.FindAllStringSubmatch(resp.HTML, -1) {
			mid := m[1]
			chunk := m[2]
			timeStr := ""
			if tm := reDoumailTime.FindStringSubmatch(chunk); len(tm) == 2 {
				timeStr = tm[1]
			}
			body := ""
			if pm := reDoumailContent.FindStringSubmatch(chunk); len(pm) == 2 {
				body = htmlToMarkdown(pm[1])
			}
			msgs = append(msgs, domain.Message{
				Subject:   domain.MessageSubject(targetID, mid),
				MessageID: mid,
				AccountID: d.Config().AccountID,
				Platform:  Platform,
				Target:    domain.ConversationSubject(targetID),
				Kind:      domain.MessageKindText,
				Text:      body,
				Timestamp: parseDoubanTime(timeStr, d.Now()),
			})
		}
	}
	next := ""
	if resp.More && len(msgs) > 0 {
		next = strconv.Itoa(start + len(msgs))
	}
	return provider.ListMessagesResult{Messages: msgs, NextPageToken: next}, nil
}

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.Message{}, err
	}
	targetID := strings.TrimSpace(req.Target.ID)
	form := url.Values{
		"to":     {targetID},
		"m_text": {req.Text},
	}
	var resp struct {
		ID   any    `json:"id"`
		Data string `json:"data"`
	}
	if _, err := d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/doumail/send", d.transport.cfg.WebBaseURL+"/doumail/"+targetID, form, &resp); err != nil {
		return domain.Message{}, err
	}
	mid := defaultStr(flexString(resp.ID), strconv.FormatInt(d.Now().UnixNano(), 10))
	return domain.Message{
		Subject:    domain.MessageSubject(targetID, mid),
		MessageID:  mid,
		AccountID:  d.Config().AccountID,
		Platform:   Platform,
		Target:     domain.ConversationSubject(targetID),
		SenderID:   d.transport.currentUID(),
		Kind:       domain.MessageKindText,
		Text:       req.Text,
		IsOutgoing: true,
		Timestamp:  d.Now(),
	}, nil
}

// -----------------------------------------------------------------------------
// 6. ContentPort (5 methods)
// -----------------------------------------------------------------------------

type doubanStatusJSON struct {
	ID         any    `json:"id"`
	Text       string `json:"text"`
	CreateTime string `json:"create_time"`
	URL        string `json:"url"`
	Author     struct {
		ID     any    `json:"id"`
		UID    string `json:"uid"`
		Name   string `json:"name"`
		Avatar string `json:"avatar"`
	} `json:"author"`
	LikeCount     int64 `json:"like_count"`
	CommentsCount int64 `json:"comments_count"`
	ResharesCount int64 `json:"reshares_count"`
	Images        []struct {
		Large struct {
			URL string `json:"url"`
		} `json:"large"`
		Normal struct {
			URL string `json:"url"`
		} `json:"normal"`
	} `json:"images"`
}

func (d *Driver) statusPub(s doubanStatusJSON) domain.Publication {
	id := flexString(s.ID)
	pubID := "status:" + id
	var media []domain.MediaRef
	for _, img := range s.Images {
		u := defaultStr(img.Large.URL, img.Normal.URL)
		if u != "" {
			media = append(media, domain.MediaRef{RemoteURL: u})
		}
	}
	ts := parseDoubanTime(s.CreateTime, d.Now())
	kind := domain.ContentKindMoment
	if len(media) > 1 {
		kind = domain.ContentKindImageGallery
	}
	return domain.Publication{
		Subject:         domain.PublicationSubject(pubID, ""),
		PublicationID:   pubID,
		AccountID:       d.Config().AccountID,
		Platform:        Platform,
		Kind:            kind,
		Status:          domain.PublishStatusPublished,
		RemoteID:        id,
		RemoteURL:       defaultStr(s.URL, d.transport.cfg.MobileBaseURL+"/status/"+id+"/"),
		AuthorID:        flexString(s.Author.ID),
		AuthorName:      s.Author.Name,
		AuthorHandle:    s.Author.UID,
		AuthorAvatarURL: s.Author.Avatar,
		Body:            s.Text,
		Media:           media,
		PublishedAt:     ts,
		CreatedAt:       ts,
		UpdatedAt:       ts,
		Extras: domain.Extras{
			"douban.like_count":    s.LikeCount,
			"douban.comment_count": s.CommentsCount,
			"douban.reshare_count": s.ResharesCount,
		},
	}
}

type doubanTopicJSON struct {
	ID         any    `json:"id"`
	Title      string `json:"title"`
	Content    string `json:"content"`
	Abstract   string `json:"abstract"`
	CreateTime string `json:"create_time"`
	URL        string `json:"url"`
	IsAd       bool   `json:"is_ad"`
	Author     struct {
		ID     any    `json:"id"`
		UID    string `json:"uid"`
		Name   string `json:"name"`
		Avatar string `json:"avatar"`
	} `json:"author"`
	CommentsCount int64 `json:"comments_count"`
	LikeCount     int64 `json:"like_count"`
	VotesCount    int64 `json:"vote_count"`
}

func (d *Driver) topicPub(prefix string, t doubanTopicJSON) domain.Publication {
	id := flexString(t.ID)
	pubID := prefix + ":" + id
	ts := parseDoubanTime(t.CreateTime, d.Now())
	likes := t.LikeCount
	if likes == 0 {
		likes = t.VotesCount
	}
	return domain.Publication{
		Subject:         domain.PublicationSubject(pubID, ""),
		PublicationID:   pubID,
		AccountID:       d.Config().AccountID,
		Platform:        Platform,
		Kind:            domain.ContentKindPost,
		Status:          domain.PublishStatusPublished,
		RemoteID:        id,
		RemoteURL:       defaultStr(t.URL, d.transport.cfg.WebBaseURL+"/group/topic/"+id+"/"),
		AuthorID:        flexString(t.Author.ID),
		AuthorName:      t.Author.Name,
		AuthorHandle:    t.Author.UID,
		AuthorAvatarURL: t.Author.Avatar,
		Title:           t.Title,
		Body:            htmlToMarkdown(defaultStr(t.Content, t.Abstract)),
		PublishedAt:     ts,
		CreatedAt:       ts,
		UpdatedAt:       ts,
		Extras: domain.Extras{
			"douban.like_count":    likes,
			"douban.comment_count": t.CommentsCount,
		},
	}
}

func (d *Driver) GetContent(ctx context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.requireReadable(); err != nil {
		return domain.Publication{}, err
	}
	kind, id := parsePubRef(req.Subject.ID)
	switch kind {
	case "group-topic", "topic":
		var topic doubanTopicJSON
		err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/group/topic/"+url.PathEscape(id), "group/topic/"+id+"/", nil, nil, nil, false, &topic)
		if shouldFallbackFrodo(err) {
			err = d.transport.doFrodoJSON(ctx, http.MethodGet, "/api/v2/group/topic/"+url.PathEscape(id), nil, &topic)
		}
		if err != nil {
			return domain.Publication{}, err
		}
		if flexString(topic.ID) == "" {
			topic.ID = id
		}
		return d.topicPub(kind, topic), nil
	case "note", "review":
		var doc doubanTopicJSON
		if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/"+kind+"/"+url.PathEscape(id), kind+"/"+id+"/", nil, nil, nil, false, &doc); err != nil {
			return domain.Publication{}, err
		}
		if flexString(doc.ID) == "" {
			doc.ID = id
		}
		pub := d.topicPub(kind, doc)
		if kind == "note" {
			pub.Kind = domain.ContentKindArticle
		} else {
			pub.Kind = domain.ContentKindReview
		}
		return pub, nil
	default:
		var env struct {
			Status *doubanStatusJSON `json:"status"`
			doubanStatusJSON
		}
		if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/status/"+url.PathEscape(id), "status/"+id+"/", nil, nil, nil, false, &env); err != nil {
			return domain.Publication{}, err
		}
		st := env.doubanStatusJSON
		if env.Status != nil {
			st = *env.Status
		}
		if flexString(st.ID) == "" {
			st.ID = id
		}
		return d.statusPub(st), nil
	}
}

func (d *Driver) ListContent(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListContentResult{}, err
	}
	count := int(req.PageSize)
	if count <= 0 || count > 50 {
		count = 20
	}
	start, _ := strconv.Atoi(strings.TrimSpace(req.PageToken))
	q := url.Values{"start": {strconv.Itoa(start)}, "count": {strconv.Itoa(count)}}

	// Search across subjects/content.
	if strings.TrimSpace(req.Query) != "" {
		q.Set("q", req.Query)
		var resp struct {
			Subjects struct {
				Items []struct {
					Target doubanWorkJSON `json:"target"`
					doubanWorkJSON
				} `json:"items"`
				Total int `json:"total"`
			} `json:"subjects"`
			Items []struct {
				Target doubanWorkJSON `json:"target"`
				doubanWorkJSON
			} `json:"items"`
			Total int `json:"total"`
		}
		err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/search/subjects", "search/", q, nil, nil, false, &resp)
		if shouldFallbackFrodo(err) {
			err = d.transport.doFrodoJSON(ctx, http.MethodGet, "/api/v2/search/subjects", q, &resp)
		}
		if err != nil {
			return provider.ListContentResult{}, err
		}
		items := resp.Subjects.Items
		total := resp.Subjects.Total
		if len(items) == 0 {
			items = resp.Items
			total = resp.Total
		}
		pubs := make([]domain.Publication, 0, len(items))
		for _, it := range items {
			w := it.doubanWorkJSON
			if flexString(it.Target.ID) != "" {
				w = it.Target
			}
			cat := normalizeWorkCategory(defaultStr(w.Type, w.TargetType))
			id := flexString(w.ID)
			pubs = append(pubs, domain.Publication{
				Subject:       domain.PublicationSubject(cat+":"+id, ""),
				PublicationID: cat + ":" + id,
				AccountID:     d.Config().AccountID,
				Platform:      Platform,
				Kind:          domain.ContentKindPost,
				Status:        domain.PublishStatusPublished,
				RemoteID:      id,
				RemoteURL:     w.URL,
				Title:         w.Title,
				Body:          defaultStr(w.Subtitle, w.Intro),
				Extras: domain.Extras{
					"douban.work_category": cat,
					"douban.rating":        w.Rating.Value,
				},
			})
		}
		next := ""
		if start+len(pubs) < total && len(pubs) > 0 {
			next = strconv.Itoa(start + len(pubs))
		}
		return provider.ListContentResult{Items: pubs, NextPageToken: next}, nil
	}

	switch req.Target.Kind {
	case domain.SubjectRoom:
		gid := parseGroupID(req.Target.ID)
		var resp struct {
			Topics []doubanTopicJSON `json:"topics"`
			Total  int               `json:"total"`
		}
		err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/group/"+url.PathEscape(gid)+"/topics", "group/"+gid+"/", q, nil, nil, false, &resp)
		if shouldFallbackFrodo(err) {
			err = d.transport.doFrodoJSON(ctx, http.MethodGet, "/api/v2/group/"+url.PathEscape(gid)+"/topics", q, &resp)
		}
		if err != nil {
			return provider.ListContentResult{}, err
		}
		pubs := make([]domain.Publication, 0, len(resp.Topics))
		for _, t := range resp.Topics {
			if t.IsAd {
				continue
			}
			pubs = append(pubs, d.topicPub("group-topic", t))
		}
		next := ""
		if start+len(resp.Topics) < resp.Total && len(resp.Topics) > 0 {
			next = strconv.Itoa(start + len(resp.Topics))
		}
		return provider.ListContentResult{Items: pubs, NextPageToken: next}, nil

	case domain.SubjectWork:
		defaultCat := "movie"
		if c, _ := req.Extras.GetString("douban.work_category"); c != "" {
			defaultCat = c
		}
		cat, id := parseWorkRef(req.Target.ID, defaultCat)
		sub := "reviews"
		if req.FeedKind == "interests" {
			sub = "interests"
		}
		var resp struct {
			Reviews   []doubanTopicJSON `json:"reviews"`
			Interests []struct {
				ID         any    `json:"id"`
				Comment    string `json:"comment"`
				CreateTime string `json:"create_time"`
				User       struct {
					ID   any    `json:"id"`
					Name string `json:"name"`
				} `json:"user"`
			} `json:"interests"`
			Total int `json:"total"`
		}
		path := "/" + cat + "/" + url.PathEscape(id) + "/" + sub
		err := d.transport.doRexxarJSON(ctx, http.MethodGet, path, cat+"/subject/"+id+"/", q, nil, nil, false, &resp)
		if shouldFallbackFrodo(err) {
			err = d.transport.doFrodoJSON(ctx, http.MethodGet, "/api/v2"+path, q, &resp)
		}
		if err != nil {
			return provider.ListContentResult{}, err
		}
		var pubs []domain.Publication
		if sub == "interests" {
			for _, it := range resp.Interests {
				iid := flexString(it.ID)
				ts := parseDoubanTime(it.CreateTime, d.Now())
				pubs = append(pubs, domain.Publication{
					Subject:       domain.PublicationSubject("interest:"+iid, ""),
					PublicationID: "interest:" + iid,
					AccountID:     d.Config().AccountID,
					Platform:      Platform,
					Kind:          domain.ContentKindReview,
					Status:        domain.PublishStatusPublished,
					RemoteID:      iid,
					AuthorID:      flexString(it.User.ID),
					AuthorName:    it.User.Name,
					Body:          it.Comment,
					PublishedAt:   ts,
					CreatedAt:     ts,
				})
			}
		} else {
			for _, r := range resp.Reviews {
				pub := d.topicPub("review", r)
				pub.Kind = domain.ContentKindReview
				pubs = append(pubs, pub)
			}
		}
		next := ""
		if start+len(pubs) < resp.Total && len(pubs) > 0 {
			next = strconv.Itoa(start + len(pubs))
		}
		return provider.ListContentResult{Items: pubs, NextPageToken: next}, nil

	case domain.SubjectUser, domain.SubjectSelf:
		uid := req.Target.ID
		if req.Target.Kind == domain.SubjectSelf || uid == "" {
			uid = d.transport.currentUID()
		}
		switch req.FeedKind {
		case "notes", "reviews":
			var resp struct {
				Notes   []doubanTopicJSON `json:"notes"`
				Reviews []doubanTopicJSON `json:"reviews"`
				Total   int               `json:"total"`
			}
			if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/user/"+url.PathEscape(uid)+"/"+req.FeedKind, "people/"+uid+"/", q, nil, nil, false, &resp); err != nil {
				return provider.ListContentResult{}, err
			}
			list := resp.Notes
			prefix := "note"
			kind := domain.ContentKindArticle
			if req.FeedKind == "reviews" {
				list = resp.Reviews
				prefix = "review"
				kind = domain.ContentKindReview
			}
			pubs := make([]domain.Publication, 0, len(list))
			for _, item := range list {
				p := d.topicPub(prefix, item)
				p.Kind = kind
				pubs = append(pubs, p)
			}
			return provider.ListContentResult{Items: pubs}, nil
		default:
			var resp struct {
				Items []struct {
					Deleted bool              `json:"deleted"`
					Status  *doubanStatusJSON `json:"status"`
				} `json:"items"`
				Total int `json:"total"`
			}
			if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/status/user_timeline/"+url.PathEscape(uid), "people/"+uid+"/", q, nil, nil, false, &resp); err != nil {
				return provider.ListContentResult{}, err
			}
			var pubs []domain.Publication
			for _, it := range resp.Items {
				if it.Deleted || it.Status == nil {
					continue
				}
				pubs = append(pubs, d.statusPub(*it.Status))
			}
			next := ""
			if start+len(resp.Items) < resp.Total && len(resp.Items) > 0 {
				next = strconv.Itoa(start + len(resp.Items))
			}
			return provider.ListContentResult{Items: pubs, NextPageToken: next}, nil
		}

	default:
		feedID := strings.TrimSpace(req.FeedKind)
		if feedID == "" {
			feedID = strings.TrimSpace(req.Target.ID)
		}
		if feedID == "top250" {
			feedID = "movie_top250"
		}
		if feedID == "posts" && (req.Target.IsZero() || (req.Target.Kind == domain.SubjectFeed && (req.Target.ID == "home" || req.Target.ID == "following"))) {
			feedID = "home"
		}
		if feedID != "" && feedID != "home" && feedID != "following" {
			var resp struct {
				SubjectCollectionItems []doubanWorkJSON `json:"subject_collection_items"`
				Total                  int              `json:"total"`
			}
			if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/subject_collection/"+url.PathEscape(feedID)+"/items", "movie/", q, nil, nil, false, &resp); err != nil {
				return provider.ListContentResult{}, err
			}
			pubs := make([]domain.Publication, 0, len(resp.SubjectCollectionItems))
			for _, w := range resp.SubjectCollectionItems {
				cat := normalizeWorkCategory(defaultStr(w.Type, w.TargetType))
				id := flexString(w.ID)
				pubs = append(pubs, domain.Publication{
					Subject:       domain.PublicationSubject(cat+":"+id, ""),
					PublicationID: cat + ":" + id,
					AccountID:     d.Config().AccountID,
					Platform:      Platform,
					Kind:          domain.ContentKindPost,
					Status:        domain.PublishStatusPublished,
					RemoteID:      id,
					RemoteURL:     w.URL,
					Title:         w.Title,
					Body:          defaultStr(w.Subtitle, w.Intro),
					Extras: domain.Extras{
						"douban.work_category": cat,
						"douban.rating":        w.Rating.Value,
					},
				})
			}
			next := ""
			if start+len(pubs) < resp.Total && len(pubs) > 0 {
				next = strconv.Itoa(start + len(pubs))
			}
			return provider.ListContentResult{Items: pubs, NextPageToken: next}, nil
		}
		if d.SessionTier() != domain.SessionTierAuthenticated {
			// Anonymous home feed falls back to movie_showing chart.
			var resp struct {
				SubjectCollectionItems []doubanWorkJSON `json:"subject_collection_items"`
			}
			if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/subject_collection/movie_showing/items", "movie/", q, nil, nil, false, &resp); err != nil {
				return provider.ListContentResult{}, err
			}
			pubs := make([]domain.Publication, 0, len(resp.SubjectCollectionItems))
			for _, w := range resp.SubjectCollectionItems {
				id := flexString(w.ID)
				pubs = append(pubs, domain.Publication{
					Subject:       domain.PublicationSubject("movie:"+id, ""),
					PublicationID: "movie:" + id,
					AccountID:     d.Config().AccountID,
					Platform:      Platform,
					Kind:          domain.ContentKindPost,
					Status:        domain.PublishStatusPublished,
					RemoteID:      id,
					Title:         w.Title,
					Body:          w.Subtitle,
				})
			}
			return provider.ListContentResult{Items: pubs}, nil
		}
		var resp struct {
			Items []struct {
				Deleted bool              `json:"deleted"`
				Status  *doubanStatusJSON `json:"status"`
			} `json:"items"`
			Total int `json:"total"`
		}
		if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/status/home_timeline", "", q, nil, nil, true, &resp); err != nil {
			return provider.ListContentResult{}, err
		}
		var pubs []domain.Publication
		for _, it := range resp.Items {
			if it.Deleted || it.Status == nil {
				continue
			}
			pubs = append(pubs, d.statusPub(*it.Status))
		}
		return provider.ListContentResult{Items: pubs}, nil
	}
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.Publication{}, err
	}

	// 1. Long review on a WorkSubject.
	if req.Destination.Kind == domain.SubjectWork {
		cat, workID := parseWorkRef(req.Destination.ID, "movie")
		form := url.Values{
			"subject_id": {workID},
			"title":      {req.Title},
			"text":       {req.Body},
		}
		if r, ok := req.Extras.GetInt64("douban.rating"); ok && r >= 1 && r <= 5 {
			form.Set("rating", strconv.FormatInt(r, 10))
		}
		var resp struct {
			ID  any    `json:"id"`
			URL string `json:"url"`
		}
		base := d.transport.workBaseURL(cat)
		if _, err := d.transport.doWebForm(ctx, base, "/j/review/create", base+"/subject/"+workID+"/new_review", form, &resp); err != nil {
			return domain.Publication{}, err
		}
		rid := flexString(resp.ID)
		pubID := "review:" + rid
		return domain.Publication{
			Subject:       domain.PublicationSubject(pubID, ""),
			PublicationID: pubID,
			AccountID:     d.Config().AccountID,
			Platform:      Platform,
			Kind:          domain.ContentKindReview,
			Status:        domain.PublishStatusPublished,
			RemoteID:      rid,
			RemoteURL:     defaultStr(resp.URL, base+"/review/"+rid+"/"),
			Title:         req.Title,
			Body:          req.Body,
			PublishedAt:   d.Now(),
			CreatedAt:     d.Now(),
		}, nil
	}

	// 2. Personal note (long article).
	if req.Kind == domain.ContentKindArticle && (req.Destination.IsZero() || req.Destination.Kind == domain.SubjectSelf) {
		form := url.Values{
			"note_title":   {req.Title},
			"note_text":    {req.Body},
			"note_privacy": {defaultStr(req.Visibility, "P")},
		}
		var resp struct {
			ID     any    `json:"id"`
			NoteID any    `json:"note_id"`
			URL    string `json:"url"`
		}
		if _, err := d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/note/publish", d.transport.cfg.WebBaseURL+"/note/create", form, &resp); err != nil {
			return domain.Publication{}, err
		}
		nid := defaultStr(flexString(resp.ID), flexString(resp.NoteID))
		pubID := "note:" + nid
		return domain.Publication{
			Subject:       domain.PublicationSubject(pubID, ""),
			PublicationID: pubID,
			AccountID:     d.Config().AccountID,
			Platform:      Platform,
			Kind:          domain.ContentKindArticle,
			Status:        domain.PublishStatusPublished,
			RemoteID:      nid,
			RemoteURL:     defaultStr(resp.URL, d.transport.cfg.WebBaseURL+"/note/"+nid+"/"),
			Title:         req.Title,
			Body:          req.Body,
			PublishedAt:   d.Now(),
			CreatedAt:     d.Now(),
		}, nil
	}

	// 3. Group topic or personal broadcast via Rexxar /topic/post.
	alsoBC, _ := req.Extras.GetBool("douban.also_broadcast")
	payload := map[string]any{
		"title":       req.Title,
		"content":     buildDraftJSBlocks(req.Body),
		"accessible":  "public",
		"send_status": true,
		"subtype":     "personal",
	}
	prefix := "status"
	if req.Destination.Kind == domain.SubjectRoom {
		gid := parseGroupID(req.Destination.ID)
		payload["subtype"] = "group"
		payload["group_id"] = gid
		payload["send_status"] = alsoBC
		if tagID, _ := req.Extras.GetString("douban.topic_tag_id"); tagID != "" {
			payload["topic_tag_ids"] = tagID
		}
		prefix = "group-topic"
	}
	if len(req.Media) > 0 {
		var imgs []string
		for _, m := range req.Media {
			if u, ok := m.Extras.GetString("douban.media_url"); ok && strings.TrimSpace(u) != "" {
				imgs = append(imgs, strings.TrimSpace(u))
			} else if m.RemoteURL != "" {
				imgs = append(imgs, m.RemoteURL)
			} else if m.ProviderMediaID != "" {
				imgs = append(imgs, m.ProviderMediaID)
			}
		}
		if len(imgs) > 0 {
			payload["images"] = imgs
		}
	}
	var resp struct {
		ID  any    `json:"id"`
		URL string `json:"url"`
	}
	err := d.transport.doRexxarJSON(ctx, http.MethodPost, "/topic/post", "", nil, nil, payload, true, &resp)
	if err != nil && prefix == "status" && (errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrUnsupportedCapability)) {
		form := url.Values{"comment": {req.Body}}
		if len(req.Media) > 0 {
			u, _ := req.Media[0].Extras.GetString("douban.media_url")
			form.Set("uploaded", defaultStr(u, defaultStr(req.Media[0].RemoteURL, req.Media[0].ProviderMediaID)))
		}
		_, err = d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/", d.transport.cfg.WebBaseURL+"/", form, &resp)
	}
	if err != nil {
		return domain.Publication{}, err
	}
	id := defaultStr(flexString(resp.ID), strconv.FormatInt(d.Now().UnixNano(), 10))
	pubID := prefix + ":" + id
	var container *domain.SubjectRef
	if req.Destination.Kind == domain.SubjectRoom {
		c := req.Destination
		container = &c
	}
	return domain.Publication{
		Subject:       domain.PublicationSubject(pubID, ""),
		PublicationID: pubID,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Container:     container,
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		RemoteID:      id,
		RemoteURL:     resp.URL,
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		PublishedAt:   d.Now(),
		CreatedAt:     d.Now(),
	}, nil
}

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	count := int(req.PageSize)
	if count <= 0 || count > 50 {
		count = 20
	}
	start, _ := strconv.Atoi(strings.TrimSpace(req.PageToken))
	q := url.Values{"start": {strconv.Itoa(start)}, "count": {strconv.Itoa(count)}}

	var apiPath string
	var useFrodoFallback bool
	if req.Target.Kind == domain.SubjectWork {
		cat, id := parseWorkRef(req.Target.ID, "movie")
		apiPath = "/" + cat + "/" + url.PathEscape(id) + "/interests"
		useFrodoFallback = true
	} else {
		kind, id := parsePubRef(req.Target.ID)
		switch kind {
		case "group-topic", "topic":
			apiPath = "/group/topic/" + url.PathEscape(id) + "/comments"
			useFrodoFallback = true
		case "note", "review":
			apiPath = "/" + kind + "/" + url.PathEscape(id) + "/comments"
		default:
			apiPath = "/status/" + url.PathEscape(id) + "/comments"
		}
	}

	var resp struct {
		Comments []struct {
			ID         any    `json:"id"`
			Text       string `json:"text"`
			CreateTime string `json:"create_time"`
			VoteCount  int64  `json:"vote_count"`
			LikeCount  int64  `json:"like_count"`
			Author     struct {
				ID     any    `json:"id"`
				Name   string `json:"name"`
				Avatar string `json:"avatar"`
			} `json:"author"`
		} `json:"comments"`
		Interests []struct {
			ID         any    `json:"id"`
			Comment    string `json:"comment"`
			CreateTime string `json:"create_time"`
			VoteCount  int64  `json:"vote_count"`
			User       struct {
				ID     any    `json:"id"`
				Name   string `json:"name"`
				Avatar string `json:"avatar"`
			} `json:"user"`
		} `json:"interests"`
		Total int `json:"total"`
	}
	err := d.transport.doRexxarJSON(ctx, http.MethodGet, apiPath, "", q, nil, nil, false, &resp)
	if useFrodoFallback && shouldFallbackFrodo(err) {
		err = d.transport.doFrodoJSON(ctx, http.MethodGet, "/api/v2"+apiPath, q, &resp)
	}
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	var out []domain.Comment
	for _, c := range resp.Comments {
		cid := flexString(c.ID)
		likes := c.LikeCount
		if likes == 0 {
			likes = c.VoteCount
		}
		out = append(out, domain.Comment{
			Subject:         domain.CommentSubject(req.Target.ID, cid),
			CommentID:       cid,
			AccountID:       d.Config().AccountID,
			Platform:        Platform,
			Target:          req.Target,
			AuthorID:        flexString(c.Author.ID),
			AuthorName:      c.Author.Name,
			AuthorAvatarURL: c.Author.Avatar,
			Text:            c.Text,
			LikeCount:       likes,
			CreatedAt:       parseDoubanTime(c.CreateTime, d.Now()),
		})
	}
	for _, it := range resp.Interests {
		cid := flexString(it.ID)
		out = append(out, domain.Comment{
			Subject:         domain.CommentSubject(req.Target.ID, cid),
			CommentID:       cid,
			AccountID:       d.Config().AccountID,
			Platform:        Platform,
			Target:          req.Target,
			AuthorID:        flexString(it.User.ID),
			AuthorName:      it.User.Name,
			AuthorAvatarURL: it.User.Avatar,
			Text:            it.Comment,
			LikeCount:       it.VoteCount,
			CreatedAt:       parseDoubanTime(it.CreateTime, d.Now()),
		})
	}
	next := ""
	if start+len(out) < resp.Total && len(out) > 0 {
		next = strconv.Itoa(start + len(out))
	}
	return provider.ListCommentsResult{Comments: out, NextPageToken: next}, nil
}

func (d *Driver) PostComment(ctx context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.Comment{}, err
	}
	kind, id := parsePubRef(req.Target.ID)
	form := url.Values{"text": {req.Text}}
	if req.ParentCommentID != "" {
		form.Set("ref_comment_id", req.ParentCommentID)
	}
	var path string
	switch kind {
	case "group-topic", "topic":
		path = "/group/topic/" + url.PathEscape(id) + "/create_comment"
	case "note":
		path = "/note/" + url.PathEscape(id) + "/create_comment"
	case "review":
		path = "/review/" + url.PathEscape(id) + "/create_comment"
	default:
		path = "/status/" + url.PathEscape(id) + "/create_comment"
	}
	var resp struct {
		ID any `json:"id"`
	}
	err := d.transport.doRexxarJSON(ctx, http.MethodPost, path, "", nil, form, nil, true, &resp)
	if err != nil && (kind == "group-topic" || kind == "topic") && errors.Is(err, domain.ErrNotFound) {
		webForm := url.Values{"rv_comment": {req.Text}, "start": {"0"}}
		_, err = d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/group/topic/"+url.PathEscape(id)+"/add_comment", d.transport.cfg.WebBaseURL+"/group/topic/"+id+"/", webForm, &resp)
	}
	if err != nil {
		return domain.Comment{}, err
	}
	cid := defaultStr(flexString(resp.ID), strconv.FormatInt(d.Now().UnixNano(), 10))
	return domain.Comment{
		Subject:         domain.CommentSubject(req.Target.ID, cid),
		CommentID:       cid,
		AccountID:       d.Config().AccountID,
		Platform:        Platform,
		Target:          req.Target,
		ParentCommentID: req.ParentCommentID,
		AuthorID:        d.transport.currentUID(),
		Text:            req.Text,
		CreatedAt:       d.Now(),
	}, nil
}

// -----------------------------------------------------------------------------
// 7. InteractionPort (3 methods)
// -----------------------------------------------------------------------------

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireAuthed(); err != nil {
		return false, err
	}
	rt := "0"
	if req.Active {
		rt = "1"
	}
	if req.Subject.Kind == domain.SubjectComment {
		parentKind, _ := parsePubRef(req.Subject.ContainerID)
		base := "status"
		if parentKind == "group-topic" || parentKind == "topic" {
			base = "group/topic"
		}
		err := d.transport.doRexxarJSON(ctx, http.MethodPost, "/"+base+"/comment/"+url.PathEscape(req.Subject.ID)+"/react", "", nil, url.Values{"reaction_type": {rt}}, nil, true, nil)
		if err != nil {
			return false, err
		}
		return req.Active, nil
	}

	kind, id := parsePubRef(req.Subject.ID)
	var err error
	switch kind {
	case "group-topic", "topic":
		err = d.transport.doRexxarJSON(ctx, http.MethodPost, "/group/topic/"+url.PathEscape(id)+"/react", "group/topic/"+id+"/", nil, url.Values{"reaction_type": {rt}}, nil, true, nil)
	case "note":
		op := "unlike"
		if req.Active {
			op = "like"
		}
		_, err = d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/note/"+op, d.transport.cfg.WebBaseURL+"/note/"+id+"/", url.Values{"note_id": {id}}, nil)
	case "review":
		vote := "cancel"
		if req.Active {
			vote = "useful"
		}
		_, err = d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/review/"+url.PathEscape(id)+"/useful", d.transport.cfg.WebBaseURL+"/review/"+id+"/", url.Values{"vote": {vote}}, nil)
	default:
		op := "unlike"
		if req.Active {
			op = "like"
		}
		_, err = d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/status/"+op, d.transport.cfg.WebBaseURL+"/", url.Values{"sid": {id}}, nil)
	}
	if err != nil {
		return false, err
	}
	return req.Active, nil
}

func (d *Driver) SetPinned(context.Context, provider.SetPinnedRequest) (bool, error) {
	return false, domain.WrapError(domain.ErrUnsupportedCapability, "pinning is not supported by douban.personal_web")
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.requireAuthed(); err != nil {
		return err
	}
	switch req.Subject.Kind {
	case domain.SubjectPublication:
		kind, id := parsePubRef(req.Subject.ID)
		switch kind {
		case "group-topic", "topic":
			_, err := d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/group/topic/"+url.PathEscape(id)+"/remove", d.transport.cfg.WebBaseURL+"/group/topic/"+id+"/", url.Values{}, nil)
			return err
		case "note":
			_, err := d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/note/delete", d.transport.cfg.WebBaseURL+"/note/"+id+"/", url.Values{"note_id": {id}}, nil)
			return err
		case "review":
			_, err := d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/review/"+url.PathEscape(id)+"/delete", d.transport.cfg.WebBaseURL+"/review/"+id+"/", url.Values{"rid": {id}}, nil)
			return err
		default:
			_, err := d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/status/delete", d.transport.cfg.WebBaseURL+"/", url.Values{"sid": {id}}, nil)
			return err
		}
	case domain.SubjectComment:
		parentKind, parentID := parsePubRef(req.Subject.ContainerID)
		if parentKind == "group-topic" || parentKind == "topic" {
			_, err := d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/group/topic/"+url.PathEscape(parentID)+"/remove_comment", d.transport.cfg.WebBaseURL+"/group/topic/"+parentID+"/", url.Values{"cid": {req.Subject.ID}}, nil)
			return err
		}
		return d.transport.doRexxarJSON(ctx, http.MethodPost, "/status/"+url.PathEscape(parentID)+"/comment/"+url.PathEscape(req.Subject.ID)+"/delete", "", nil, url.Values{}, nil, true, nil)
	case domain.SubjectCollection:
		if strings.HasPrefix(req.Subject.ID, "doulist:") {
			parts := strings.Split(req.Subject.ID, ":")
			if len(parts) == 3 {
				_, err := d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/doulist/"+url.PathEscape(parts[1])+"/removeitem", d.transport.cfg.WebBaseURL+"/doulist/"+parts[1]+"/", url.Values{"sid": {parts[2]}}, nil)
				return err
			}
		}
		cat, workID := parseWorkRef(req.Subject.ID, "movie")
		return d.transport.doRexxarJSON(ctx, http.MethodPost, "/"+cat+"/"+url.PathEscape(workID)+"/unmark", cat+"/subject/"+workID+"/", nil, url.Values{}, nil, true, nil)
	default:
		return domain.WrapError(domain.ErrUnsupportedCapability, "unsupported delete subject kind: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 8. CollectionPort (Work Marks + Doulists)
// -----------------------------------------------------------------------------

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.requireAuthed(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	count := int(req.PageSize)
	if count <= 0 || count > 50 {
		count = 20
	}
	start, _ := strconv.Atoi(strings.TrimSpace(req.PageToken))
	dlID := strings.TrimSpace(req.Tag)
	if dlID == "" {
		dlID, _ = req.Extras.GetString("douban.doulist_id")
	}
	q := url.Values{"start": {strconv.Itoa(start)}, "count": {strconv.Itoa(count)}}
	if dlID != "" {
		dlID = parseDoulistID(dlID)
		var resp struct {
			Items []struct {
				ID       any    `json:"id"`
				TargetID any    `json:"target_id"`
				Type     string `json:"type"`
				Title    string `json:"title"`
				Comment  string `json:"comment"`
				URL      string `json:"url"`
			} `json:"items"`
			Total int `json:"total"`
		}
		if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/doulist/"+url.PathEscape(dlID)+"/items", "doulist/"+dlID+"/", q, nil, nil, true, &resp); err != nil {
			return provider.ListCollectionsResult{}, err
		}
		items := make([]domain.CollectionItem, 0, len(resp.Items))
		for _, it := range resp.Items {
			sid := flexString(it.TargetID)
			cat := normalizeWorkCategory(it.Type)
			src := domain.WorkSubject(cat + ":" + sid)
			cid := "doulist:" + dlID + ":" + sid
			items = append(items, domain.CollectionItem{
				Subject:   domain.CollectionSubject(cid),
				ItemID:    cid,
				AccountID: d.Config().AccountID,
				Platform:  Platform,
				Kind:      "doulist_item",
				Title:     it.Title,
				Text:      it.Comment,
				Source:    &src,
				URL:       it.URL,
				Extras:    domain.Extras{"douban.doulist_id": dlID},
			})
		}
		next := ""
		if start+len(items) < resp.Total && len(items) > 0 {
			next = strconv.Itoa(start + len(items))
		}
		return provider.ListCollectionsResult{Items: items, NextPageToken: next}, nil
	}

	cat := "movie"
	if c, _ := req.Extras.GetString("douban.work_category"); c != "" {
		cat = normalizeWorkCategory(c)
	}
	status := "done"
	if s, _ := req.Extras.GetString("douban.mark_status"); s != "" {
		status = mapMarkStatusToRexxar(s)
	}
	q.Set("type", cat)
	q.Set("status", status)
	uid := d.transport.currentUID()
	var resp struct {
		Interests []struct {
			ID         any            `json:"id"`
			Status     string         `json:"status"`
			Comment    string         `json:"comment"`
			Tags       []string       `json:"tags"`
			CreateTime string         `json:"create_time"`
			Subject    doubanWorkJSON `json:"subject"`
			Rating     *struct {
				Value int `json:"value"`
			} `json:"rating"`
		} `json:"interests"`
		Total int `json:"total"`
	}
	if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/user/"+url.PathEscape(uid)+"/interests", "mine/", q, nil, nil, true, &resp); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	items := make([]domain.CollectionItem, 0, len(resp.Interests))
	for _, it := range resp.Interests {
		sid := flexString(it.Subject.ID)
		wCat := normalizeWorkCategory(defaultStr(it.Subject.Type, cat))
		cid := wCat + ":" + sid
		src := domain.WorkSubject(cid)
		rating := 0
		if it.Rating != nil {
			rating = it.Rating.Value
		}
		items = append(items, domain.CollectionItem{
			Subject:   domain.CollectionSubject(cid),
			ItemID:    cid,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Kind:      mapMarkStatusToWeb(it.Status),
			Title:     it.Subject.Title,
			Text:      it.Comment,
			Source:    &src,
			Tags:      it.Tags,
			CreatedAt: parseDoubanTime(it.CreateTime, d.Now()),
			Extras: domain.Extras{
				"douban.work_category": wCat,
				"douban.mark_status":   mapMarkStatusToWeb(it.Status),
				"douban.rating":        rating,
			},
		})
	}
	next := ""
	if start+len(items) < resp.Total && len(items) > 0 {
		next = strconv.Itoa(start + len(items))
	}
	return provider.ListCollectionsResult{Items: items, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, subject domain.SubjectRef) (domain.CollectionItem, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.CollectionItem{}, err
	}
	cat, workID := parseWorkRef(subject.ID, "movie")
	var w doubanWorkJSON
	if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/"+cat+"/"+url.PathEscape(workID), cat+"/subject/"+workID+"/", nil, nil, nil, true, &w); err != nil {
		return domain.CollectionItem{}, err
	}
	src := domain.WorkSubject(cat + ":" + workID)
	markStatus := ""
	rating := 0
	if w.Interest != nil {
		markStatus = mapMarkStatusToWeb(w.Interest.Status)
		if w.Interest.Rating != nil {
			rating = w.Interest.Rating.Value
		}
	}
	return domain.CollectionItem{
		Subject:   subject,
		ItemID:    subject.ID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Kind:      markStatus,
		Title:     w.Title,
		Source:    &src,
		Extras: domain.Extras{
			"douban.work_category": cat,
			"douban.mark_status":   markStatus,
			"douban.rating":        rating,
		},
	}, nil
}

func (d *Driver) saveWorkOrDoulist(ctx context.Context, source *domain.SubjectRef, fallbackID, text string, tags []string, extras domain.Extras) (domain.CollectionItem, error) {
	rawTarget := fallbackID
	if source != nil && !source.IsZero() {
		rawTarget = source.ID
	}
	if strings.TrimSpace(rawTarget) == "" {
		rawTarget, _ = extras.GetString("douban.work_id")
	}
	defaultCat := "movie"
	if c, _ := extras.GetString("douban.work_category"); c != "" {
		defaultCat = normalizeWorkCategory(c)
	}
	cat, workID := parseWorkRef(rawTarget, defaultCat)
	if strings.TrimSpace(workID) == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "work_id or source subject is required")
	}

	if dlID, _ := extras.GetString("douban.doulist_id"); strings.TrimSpace(dlID) != "" {
		dlID = parseDoulistID(dlID)
		form := url.Values{
			"sid":     {workID},
			"skind":   {cat},
			"comment": {text},
		}
		if _, err := d.transport.doWebForm(ctx, d.transport.cfg.WebBaseURL, "/j/doulist/"+url.PathEscape(dlID)+"/additem", d.transport.cfg.WebBaseURL+"/doulist/"+dlID+"/", form, nil); err != nil {
			return domain.CollectionItem{}, err
		}
		cid := "doulist:" + dlID + ":" + workID
		src := domain.WorkSubject(cat + ":" + workID)
		return domain.CollectionItem{
			Subject:   domain.CollectionSubject(cid),
			ItemID:    cid,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Kind:      "doulist_item",
			Text:      text,
			Source:    &src,
			Tags:      tags,
			UpdatedAt: d.Now(),
			Extras:    domain.Extras{"douban.doulist_id": dlID},
		}, nil
	}

	markStatus, _ := extras.GetString("douban.mark_status")
	rexxarStatus := mapMarkStatusToRexxar(markStatus)
	webStatus := mapMarkStatusToWeb(markStatus)
	isPrivate, _ := extras.GetBool("douban.is_private")
	tagsJoined := strings.Join(tags, " ")

	form := url.Values{
		"comment":     {text},
		"tags":        {tagsJoined},
		"is_private":  {"0"},
		"sync_douban": {"0"},
	}
	if isPrivate {
		form.Set("is_private", "1")
	}
	ratingVal := int64(0)
	if r, ok := extras.GetInt64("douban.rating"); ok && r >= 1 && r <= 5 {
		ratingVal = r
		form.Set("rating", strconv.FormatInt(r, 10))
	}

	err := d.transport.doRexxarJSON(ctx, http.MethodPost, "/"+cat+"/"+url.PathEscape(workID)+"/"+rexxarStatus, cat+"/subject/"+workID+"/", nil, form, nil, true, nil)
	if errors.Is(err, domain.ErrNotFound) || (err != nil && strings.Contains(err.Error(), "405")) {
		webForm := url.Values{
			"interest":    {webStatus},
			"foldcollect": {"U"},
			"tags":        {tagsJoined},
			"comment":     {text},
		}
		if ratingVal > 0 {
			webForm.Set("rating", strconv.FormatInt(ratingVal, 10))
		}
		if isPrivate {
			webForm.Set("private", "on")
		}
		base := d.transport.workBaseURL(cat)
		_, err = d.transport.doWebForm(ctx, base, "/j/subject/"+url.PathEscape(workID)+"/interest", base+"/subject/"+workID+"/", webForm, nil)
	}
	if err != nil {
		return domain.CollectionItem{}, err
	}
	cid := cat + ":" + workID
	src := domain.WorkSubject(cid)
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(cid),
		ItemID:    cid,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Kind:      webStatus,
		Text:      text,
		Source:    &src,
		Tags:      tags,
		UpdatedAt: d.Now(),
		Extras: domain.Extras{
			"douban.work_category": cat,
			"douban.mark_status":   webStatus,
			"douban.rating":        ratingVal,
		},
	}, nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.CollectionItem{}, err
	}
	return d.saveWorkOrDoulist(ctx, req.Source, "", req.Text, req.Tags, req.Extras)
}

func (d *Driver) UpdateCollection(ctx context.Context, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.CollectionItem{}, err
	}
	text := ""
	if req.Text != nil {
		text = *req.Text
	}
	return d.saveWorkOrDoulist(ctx, nil, req.Subject.ID, text, req.Tags, req.Extras)
}

// -----------------------------------------------------------------------------
// 9. TaxonomyPort (Doulists as TagScopeCollection)
// -----------------------------------------------------------------------------

func (d *Driver) ListTags(ctx context.Context, _ domain.TagScope) ([]domain.Tag, error) {
	if err := d.requireAuthed(); err != nil {
		return nil, err
	}
	uid := d.transport.currentUID()
	q := url.Values{"start": {"0"}, "count": {"50"}}
	var resp struct {
		Doulists []struct {
			ID         any    `json:"id"`
			Title      string `json:"title"`
			ItemsCount int64  `json:"items_count"`
		} `json:"doulists"`
	}
	if err := d.transport.doRexxarJSON(ctx, http.MethodGet, "/user/"+url.PathEscape(uid)+"/doulists", "mine/", q, nil, nil, true, &resp); err != nil {
		return nil, err
	}
	tags := make([]domain.Tag, 0, len(resp.Doulists))
	for _, dl := range resp.Doulists {
		tags = append(tags, domain.Tag{
			Scope: domain.TagScopeCollection,
			TagID: flexString(dl.ID),
			Name:  dl.Title,
			Count: dl.ItemsCount,
		})
	}
	return tags, nil
}

// -----------------------------------------------------------------------------
// 10. MediaPort (3 methods)
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.MediaRef{}, err
	}
	var (
		data []byte
		err  error
	)
	if req.Reader != nil {
		data, err = providerkit.ReadBounded(req.Reader, maxDoubanMediaBytes)
		if err != nil {
			return domain.MediaRef{}, err
		}
	} else if len(req.Ref.InlineBytes) > 0 {
		data = req.Ref.InlineBytes
	} else {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "missing media bytes for Douban upload")
	}
	id, remoteURL, err := d.transport.uploadWebImage(ctx, req.Meta.Filename, req.Meta.MimeType, data)
	if err != nil {
		return domain.MediaRef{}, err
	}
	ref := domain.MediaRef{
		MimeType: req.Meta.MimeType,
		Filename: req.Meta.Filename,
	}
	if id != "" && id != remoteURL {
		ref.ProviderMediaID = id
		if remoteURL != "" {
			ref.Extras = domain.Extras{"douban.media_url": remoteURL}
		}
	} else {
		ref.RemoteURL = remoteURL
	}
	return ref, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireReadable(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	targetURL := strings.TrimSpace(ref.RemoteURL)
	if targetURL == "" {
		if u, ok := ref.Extras.GetString("douban.media_url"); ok {
			targetURL = strings.TrimSpace(u)
		}
	}
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "Douban media download requires an http/https RemoteURL")
	}
	headers := http.Header{}
	if d.transport.cfg.UserAgent != "" {
		headers.Set("User-Agent", d.transport.cfg.UserAgent)
	}
	if d.transport.cfg.WebBaseURL != "" {
		headers.Set("Referer", d.transport.cfg.WebBaseURL+"/")
	}
	data, meta, _, err := providerkit.FetchSafeURLWithHeaders(ctx, d.transport.safeMediaClient(), targetURL, maxDoubanMediaBytes, headers)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	meta.MimeType = defaultStr(meta.MimeType, ref.MimeType)
	if meta.Filename == "" {
		meta.Filename = ref.Filename
	}
	return io.NopCloser(bytes.NewReader(data)), meta, nil
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireReadable(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	if ref.RemoteURL == "" && ref.ProviderMediaID != "" {
		if u, ok := ref.Extras.GetString("douban.media_url"); ok && (strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) {
			ref.RemoteURL = u
			ref.ProviderMediaID = ""
		}
	}
	return ref, nil
}

// -----------------------------------------------------------------------------
// 11. InsightPort (2 methods)
// -----------------------------------------------------------------------------

func (d *Driver) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	counters := make(map[string]float64)
	switch req.Subject.Kind {
	case domain.SubjectSelf:
		if err := d.requireAuthed(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		if v, ok := ent.Extras.GetInt64("douban.followers_count"); ok {
			counters["followers"] = float64(v)
		}
		if v, ok := ent.Extras.GetInt64("douban.following_count"); ok {
			counters["following"] = float64(v)
		}
		if v, ok := ent.Extras.GetInt64("douban.statuses_count"); ok {
			counters["statuses"] = float64(v)
		}
	case domain.SubjectUser:
		if err := d.requireReadable(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: req.Subject})
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		if v, ok := ent.Extras.GetInt64("douban.followers_count"); ok {
			counters["followers"] = float64(v)
		}
		if v, ok := ent.Extras.GetInt64("douban.following_count"); ok {
			counters["following"] = float64(v)
		}
		if v, ok := ent.Extras.GetInt64("douban.statuses_count"); ok {
			counters["statuses"] = float64(v)
		}
	case domain.SubjectWork:
		if err := d.requireReadable(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		cat, id := parseWorkRef(req.Subject.ID, "movie")
		var rResp struct {
			Stats      []float64 `json:"stats"`
			WishCount  int64     `json:"wish_count"`
			DoingCount int64     `json:"doing_count"`
			DoneCount  int64     `json:"done_count"`
			Rating     struct {
				Value float64 `json:"value"`
				Count int64   `json:"count"`
			} `json:"rating"`
		}
		err := d.transport.doFrodoJSON(ctx, http.MethodGet, "/api/v2/"+cat+"/"+url.PathEscape(id)+"/rating", nil, &rResp)
		if err != nil {
			ent, entErr := d.GetEntity(ctx, provider.GetEntityRequest{Subject: req.Subject})
			if entErr != nil {
				return domain.MetricSnapshot{}, err
			}
			if ent.Work != nil {
				counters["rating"] = ent.Work.Rating
				counters["rating_count"] = float64(ent.Work.RatingCount)
			}
		} else {
			counters["rating"] = rResp.Rating.Value
			counters["rating_count"] = float64(rResp.Rating.Count)
			counters["wish_count"] = float64(rResp.WishCount)
			counters["doing_count"] = float64(rResp.DoingCount)
			counters["done_count"] = float64(rResp.DoneCount)
		}
	case domain.SubjectRoom:
		if err := d.requireReadable(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: req.Subject})
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		if ent.Room != nil {
			counters["members"] = float64(ent.Room.MemberCount)
		}
	case domain.SubjectPublication:
		if err := d.requireReadable(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		pub, err := d.GetContent(ctx, provider.GetContentRequest{Subject: req.Subject})
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		if v, ok := pub.Extras.GetInt64("douban.like_count"); ok {
			counters["likes"] = float64(v)
		}
		if v, ok := pub.Extras.GetInt64("douban.comment_count"); ok {
			counters["comments"] = float64(v)
		}
		if v, ok := pub.Extras.GetInt64("douban.reshare_count"); ok {
			counters["reshares"] = float64(v)
		}
	default:
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported metrics subject kind: "+string(req.Subject.Kind))
	}
	return domain.MetricSnapshot{
		Subject:    req.Subject,
		AccountID:  d.Config().AccountID,
		Platform:   Platform,
		CapturedAt: d.Now(),
		Counters:   counters,
	}, nil
}

func (d *Driver) ExtractArticle(ctx context.Context, req provider.ExtractArticleRequest) (domain.ArticleContent, error) {
	if err := d.requireReadable(); err != nil {
		return domain.ArticleContent{}, err
	}
	subj := req.Subject
	if subj.IsZero() && strings.TrimSpace(req.URL) != "" {
		kind, id := parsePubRef(req.URL)
		subj = domain.PublicationSubject(kind+":"+id, "")
	}
	pub, err := d.GetContent(ctx, provider.GetContentRequest{Subject: subj})
	if err != nil {
		return domain.ArticleContent{}, err
	}
	return domain.ArticleContent{
		Subject:     pub.Subject,
		Title:       pub.Title,
		Author:      pub.AuthorName,
		SourceName:  "Douban",
		URL:         defaultStr(pub.RemoteURL, req.URL),
		Markdown:    pub.Body,
		PublishedAt: pub.PublishedAt,
		Media:       pub.Media,
	}, nil
}

func decodeJSONBytes(raw []byte, out any) error {
	return json.Unmarshal(raw, out)
}
