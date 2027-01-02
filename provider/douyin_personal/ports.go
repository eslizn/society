package douyinpersonal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

var douyinSessionKeys = []string{
	"cookie",
	"sec_uid",
	"ms_token",
	"ttwid",
	"web_id",
	"bd_ticket_guard_client_data",
	"bd_ticket_guard_ree_public_key",
	"session_dtrait",
}

type credentialSnapshotter interface {
	getCredentials() WebCredentials
	replaceCredentials(creds WebCredentials)
}

type selfProfileFieldUpdater interface {
	updateSelfProfileFields(ctx context.Context, displayName, bio *string, avatarURL string) (WebUserProfile, error)
}

func credsFromWebConfig(cfg WebConfig) WebCredentials {
	return WebCredentials{
		Cookie:                    cfg.Cookie,
		MSToken:                   cfg.MSToken,
		TTWID:                     cfg.TTWID,
		WebID:                     cfg.WebID,
		SecUID:                    cfg.SecUID,
		BDTicketGuardClientData:   cfg.BDTicketGuardClientData,
		BDTicketGuardREEPublicKey: cfg.BDTicketGuardREEPublicKey,
		SessionDTrait:             cfg.SessionDTrait,
	}
}

func applyCredsToWebConfig(cfg *WebConfig, c WebCredentials) {
	cfg.Cookie = c.Cookie
	cfg.MSToken = c.MSToken
	cfg.TTWID = c.TTWID
	cfg.WebID = c.WebID
	cfg.SecUID = c.SecUID
	cfg.BDTicketGuardClientData = c.BDTicketGuardClientData
	cfg.BDTicketGuardREEPublicKey = c.BDTicketGuardREEPublicKey
	cfg.SessionDTrait = c.SessionDTrait
}

func credsToPatch(c WebCredentials) map[string]any {
	patch := make(map[string]any)
	if c.Cookie != "" {
		patch["cookie"] = c.Cookie
	}
	if c.SecUID != "" {
		patch["sec_uid"] = c.SecUID
	}
	if c.MSToken != "" {
		patch["ms_token"] = c.MSToken
	}
	if c.TTWID != "" {
		patch["ttwid"] = c.TTWID
	}
	if c.WebID != "" {
		patch["web_id"] = c.WebID
	}
	if c.BDTicketGuardClientData != "" {
		patch["bd_ticket_guard_client_data"] = c.BDTicketGuardClientData
	}
	if c.BDTicketGuardREEPublicKey != "" {
		patch["bd_ticket_guard_ree_public_key"] = c.BDTicketGuardREEPublicKey
	}
	if c.SessionDTrait != "" {
		patch["session_dtrait"] = c.SessionDTrait
	}
	return patch
}

func (d *Driver) safeMediaClient() *http.Client {
	if ht, ok := d.transport.(*HTTPWebTransport); ok {
		return ht.safeMediaClient()
	}
	return nil
}

func (d *Driver) toEntity(u WebUserProfile, self bool) domain.Entity {
	subj := domain.UserSubject(defaultStr(u.SecUID, u.UID))
	if self {
		subj = domain.SelfSubject()
	}
	return domain.Entity{
		Subject:   subj,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Name:      u.Nickname,
		Handle:    defaultStr(u.ShortID, u.SecUID),
		AvatarURL: u.AvatarURL,
		Bio:       u.Signature,
		Verified:  u.Verified,
		Relation:  &domain.RelationFacet{IsFollowing: u.IsFollowing},
		UpdatedAt: d.Now(),
		Extras: domain.Extras{
			"douyin.uid":             u.UID,
			"douyin.sec_uid":         u.SecUID,
			"douyin.follower_count":  u.FollowerCount,
			"douyin.following_count": u.FollowingCount,
			"douyin.total_favorited": u.TotalFavorited,
			"douyin.aweme_count":     u.AwemeCount,
		},
	}
}

func (d *Driver) toPublication(aw WebAweme) domain.Publication {
	kind := domain.ContentKindVideo
	switch aw.Kind {
	case "image", "gallery":
		kind = domain.ContentKindImageGallery
	}
	status := domain.PublishStatusPublished
	switch aw.Status {
	case "draft":
		status = domain.PublishStatusDraft
	case "scheduled":
		status = domain.PublishStatusScheduled
	case "deleted":
		status = domain.PublishStatusDeleted
	}
	media := make([]domain.MediaRef, 0, len(aw.MediaURLs))
	for _, u := range aw.MediaURLs {
		media = append(media, domain.MediaRef{RemoteURL: u})
	}
	var cover *domain.MediaRef
	if aw.CoverURL != "" {
		c := domain.MediaRef{RemoteURL: aw.CoverURL, MimeType: "image/jpeg"}
		cover = &c
	}
	return domain.Publication{
		Subject:       domain.PublicationSubject(aw.AwemeID, ""),
		PublicationID: aw.AwemeID,
		AccountID:     d.Config().AccountID,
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
		Pinned:        aw.Pinned,
		ScheduledAt:   aw.ScheduledAt,
		PublishedAt:   aw.CreatedAt,
		CreatedAt:     aw.CreatedAt,
		UpdatedAt:     aw.CreatedAt,
		Extras: domain.Extras{
			"douyin.digg_count":    aw.DiggCount,
			"douyin.comment_count": aw.CommentCount,
			"douyin.share_count":   aw.ShareCount,
			"douyin.collect_count": aw.CollectCount,
			"douyin.play_count":    aw.PlayCount,
			"douyin.liked":         aw.Liked,
			"douyin.collected":     aw.Collected,
		},
	}
}

func (d *Driver) toComment(c WebComment) domain.Comment {
	return domain.Comment{
		Subject:         domain.CommentSubject(c.AwemeID, c.CommentID),
		CommentID:       c.CommentID,
		AccountID:       d.Config().AccountID,
		Platform:        Platform,
		Target:          domain.PublicationSubject(c.AwemeID, ""),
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
// 1. AuthPort
// -----------------------------------------------------------------------------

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
			SessionID: "dy-ticket-" + strconv.FormatInt(d.Now().UnixNano(), 10),
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Kind:      domain.AuthStepKindTicket,
			Prompt:    "Submit a logged-in Douyin Cookie header (or fields[cookie])",
			ExpiresAt: d.Now().Add(10 * time.Minute),
		}
		return d.authMgr.StartInteractive(ch), nil
	}
	qr, err := d.transport.GetQRCode(ctx)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	sessionID := "dy-qr-" + strconv.FormatInt(d.Now().UnixNano(), 10)
	d.mu.Lock()
	d.activeQR = qr.Token
	d.mu.Unlock()

	interval, maxRefreshes := providerkit.ParseQRParams(d.webCfg.AuthPollIntervalMS, d.webCfg.MaxQRRefreshes, req.Params)
	initial := domain.AuthChallenge{
		SessionID:    sessionID,
		AccountID:    d.Config().AccountID,
		Method:       domain.AuthMethodQR,
		Kind:         domain.AuthStepKindQRCode,
		Prompt:       "Scan QR code with Douyin app to log in",
		QRCodeURL:    qr.QRCodeURL,
		QRCodePNG:    qr.QRCodePNG,
		ChallengeID:  qr.Token,
		PollInterval: interval,
		ExpiresAt:    qr.ExpiresAt,
	}
	return d.authMgr.StartPolled(initial, providerkit.AuthPollConfig{
		Interval:     interval,
		MaxRefreshes: maxRefreshes,
		PollFunc: func(pCtx context.Context, _ domain.AuthChallenge) (providerkit.AuthPollOutcome, error) {
			d.mu.RLock()
			token := d.activeQR
			d.mu.RUnlock()
			st, pollErr := d.transport.CheckQRCode(pCtx, token)
			if pollErr != nil {
				if errors.Is(pollErr, domain.ErrRateLimited) || strings.Contains(strings.ToLower(pollErr.Error()), "captcha") || strings.Contains(strings.ToLower(pollErr.Error()), "verify") {
					return providerkit.AuthPollOutcome{
						Challenge: domain.AuthChallenge{
							FallbackMethods: []domain.AuthMethod{domain.AuthMethodTicket},
						},
					}, pollErr
				}
				return providerkit.AuthPollOutcome{}, pollErr
			}
			switch st.Status {
			case "scanned":
				return providerkit.AuthPollOutcome{
					Challenge: domain.AuthChallenge{
						Kind:        domain.AuthStepKindConfirmDevice,
						Prompt:      defaultStr(st.StatusDesc, "QR code scanned; confirm login in the Douyin app"),
						ChallengeID: token,
					},
				}, nil
			case "confirmed":
				d.mu.Lock()
				if st.Cookie != "" {
					d.webCfg.Cookie = st.Cookie
				}
				if st.SecUID != "" {
					d.webCfg.SecUID = st.SecUID
				}
				d.mu.Unlock()
				patch := map[string]any{}
				if st.Cookie != "" {
					patch["cookie"] = st.Cookie
				}
				if st.SecUID != "" {
					patch["sec_uid"] = st.SecUID
				}
				if len(patch) > 0 {
					pSaveCtx, cancel := context.WithTimeout(context.WithoutCancel(pCtx), 5*time.Second)
					d.persistSession(pSaveCtx, patch, nil)
					cancel()
				}
				d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated")
				return providerkit.AuthPollOutcome{
					Challenge: domain.AuthChallenge{
						Kind:        domain.AuthStepKindCompleted,
						Prompt:      "Douyin QR login completed",
						ChallengeID: token,
					},
				}, nil
			case "expired":
				return providerkit.AuthPollOutcome{
					Expired: true,
					Challenge: domain.AuthChallenge{
						ErrorMessage:    defaultStr(st.StatusDesc, "Douyin QR code expired"),
						FallbackMethods: []domain.AuthMethod{domain.AuthMethodTicket},
					},
				}, nil
			default:
				return providerkit.AuthPollOutcome{
					Challenge: domain.AuthChallenge{
						Kind:        domain.AuthStepKindQRCode,
						Prompt:      defaultStr(st.StatusDesc, "Scan QR code with Douyin app to log in"),
						ChallengeID: token,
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
			d.activeQR = nextQR.Token
			d.mu.Unlock()
			return domain.AuthChallenge{
				Kind:        domain.AuthStepKindQRCode,
				Prompt:      "QR code refreshed; scan the new QR code with the Douyin app",
				QRCodeURL:   nextQR.QRCodeURL,
				QRCodePNG:   nextQR.QRCodePNG,
				ChallengeID: nextQR.Token,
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
	hasTicket := strings.TrimSpace(sub.Secret) != "" || (sub.Fields != nil && strings.TrimSpace(sub.Fields["cookie"]) != "")
	if sub.Kind == domain.AuthStepKindTicket || hasTicket {
		cookie := strings.TrimSpace(sub.Secret)
		if cookie == "" && sub.Fields != nil {
			cookie = strings.TrimSpace(sub.Fields["cookie"])
		}
		if cookie == "" {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "Douyin cookie ticket must not be empty")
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

		snap, hasSnap := d.transport.(credentialSnapshotter)
		var prevCreds WebCredentials
		if hasSnap {
			prevCreds = snap.getCredentials()
		} else {
			d.mu.RLock()
			prevCreds = credsFromWebConfig(d.webCfg)
			d.mu.RUnlock()
		}
		rollback := func() {
			if hasSnap {
				snap.replaceCredentials(prevCreds)
			} else {
				_ = d.transport.SetCredentials(ctx, prevCreds)
			}
		}

		gen := d.Generation()
		if err := d.transport.SetCredentials(ctx, creds); err != nil {
			rollback()
			return domain.AuthChallenge{}, err
		}
		ok, err := d.transport.CheckSession(ctx)
		if err != nil {
			rollback()
			return domain.AuthChallenge{}, err
		}
		if !ok {
			rollback()
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, "Douyin session ticket validation failed")
		}
		if !d.IsActiveGen(gen) {
			rollback()
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "douyin.personal_web stopped during SubmitAuth")
		}

		effective := creds
		if hasSnap {
			effective = snap.getCredentials()
		}
		d.mu.Lock()
		applyCredsToWebConfig(&d.webCfg, effective)
		d.mu.Unlock()
		d.persistSession(ctx, credsToPatch(effective), nil)
		d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "authenticated")
		return d.authMgr.CompletePreempting(domain.AuthChallenge{
			SessionID: sub.SessionID,
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Prompt:    "Douyin session ticket accepted",
		}), nil
	}
	return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "use GetAuth to poll QR status or submit ticket credentials")
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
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
	_ = d.transport.Logout(ctx)
	d.mu.Lock()
	applyCredsToWebConfig(&d.webCfg, WebCredentials{})
	d.activeQR = ""
	d.mu.Unlock()
	d.persistSession(ctx, nil, slices.Clone(douyinSessionKeys))
	d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "logged out")
	return nil
}

func (d *Driver) SessionState(_ context.Context) (provider.SessionState, error) {
	d.mu.RLock()
	creds := credsFromWebConfig(d.webCfg)
	d.mu.RUnlock()
	return provider.SessionState{
		Patch:     credsToPatch(creds),
		ClearKeys: slices.Clone(douyinSessionKeys),
	}, nil
}

// -----------------------------------------------------------------------------
// 2. EntityPort
// -----------------------------------------------------------------------------

func (d *Driver) GetEntity(ctx context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Entity{}, err
	}
	switch req.Subject.Kind {
	case domain.SubjectSelf:
		u, err := d.transport.GetSelfProfile(ctx)
		if err != nil {
			return domain.Entity{}, err
		}
		return d.toEntity(u, true), nil
	case domain.SubjectUser:
		u, err := d.transport.GetUserProfile(ctx, req.Subject.ID)
		if err != nil {
			return domain.Entity{}, err
		}
		return d.toEntity(u, false), nil
	case domain.SubjectConversation:
		if strings.TrimSpace(req.Subject.ID) == "" {
			return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "conversation id is required")
		}
		convs, _, err := d.transport.ListConversations(ctx, 50, "")
		if err != nil {
			return domain.Entity{}, err
		}
		for _, c := range convs {
			if c.ConversationID == req.Subject.ID || c.ConversationShortID == req.Subject.ID {
				return domain.Entity{
					Subject:      domain.ConversationSubject(c.ConversationID),
					AccountID:    d.Config().AccountID,
					Platform:     Platform,
					Name:         c.Name,
					AvatarURL:    c.AvatarURL,
					Conversation: &domain.ConversationFacet{UnreadCount: c.UnreadCount, LastActivityAt: c.UpdatedAt},
					UpdatedAt:    d.Now(),
				}, nil
			}
		}
		return domain.Entity{
			Subject:      domain.ConversationSubject(req.Subject.ID),
			AccountID:    d.Config().AccountID,
			Platform:     Platform,
			Conversation: &domain.ConversationFacet{},
			UpdatedAt:    d.Now(),
		}, nil
	default:
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Subject.Kind))
	}
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	switch req.Kind {
	case domain.SubjectSelf:
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
	case domain.SubjectConversation:
		convs, next, err := d.transport.ListConversations(ctx, req.PageSize, req.PageToken)
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		out := make([]domain.Entity, 0, len(convs))
		for _, c := range convs {
			out = append(out, domain.Entity{
				Subject:      domain.ConversationSubject(c.ConversationID),
				AccountID:    d.Config().AccountID,
				Platform:     Platform,
				Name:         c.Name,
				AvatarURL:    c.AvatarURL,
				Conversation: &domain.ConversationFacet{UnreadCount: c.UnreadCount, LastActivityAt: c.UpdatedAt},
			})
		}
		return provider.ListEntitiesResult{Entities: out, NextPageToken: next}, nil
	case domain.SubjectUser, domain.SubjectUnspecified:
		if strings.TrimSpace(req.Query) != "" {
			users, next, err := d.transport.SearchUsers(ctx, req.Query, req.PageSize, req.PageToken)
			if err != nil {
				return provider.ListEntitiesResult{}, err
			}
			out := make([]domain.Entity, 0, len(users))
			for _, u := range users {
				out = append(out, d.toEntity(u, false))
			}
			return provider.ListEntitiesResult{Entities: out, NextPageToken: next}, nil
		}
		d.mu.RLock()
		secUID := d.webCfg.SecUID
		d.mu.RUnlock()
		users, next, err := d.transport.ListFollowing(ctx, secUID, req.PageSize, req.PageToken)
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		out := make([]domain.Entity, 0, len(users))
		for _, u := range users {
			out = append(out, d.toEntity(u, false))
		}
		return provider.ListEntitiesResult{Entities: out, NextPageToken: next}, nil
	default:
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Kind))
	}
}

func (d *Driver) UpdateEntity(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind != domain.SubjectSelf {
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web only supports updating self profile")
	}
	avatarURL := ""
	if req.Avatar != nil {
		if req.Avatar.ProviderMediaID != "" {
			avatarURL = req.Avatar.ProviderMediaID
		} else if uri, ok := req.Avatar.Extras.GetString("douyin.media_uri"); ok && uri != "" {
			avatarURL = uri
		} else {
			avatarURL = req.Avatar.RemoteURL
		}
	}
	var (
		u   WebUserProfile
		err error
	)
	if upd, ok := d.transport.(selfProfileFieldUpdater); ok {
		u, err = upd.updateSelfProfileFields(ctx, req.DisplayName, req.Bio, avatarURL)
	} else {
		name, bio := "", ""
		if req.DisplayName != nil {
			name = *req.DisplayName
		}
		if req.Bio != nil {
			bio = *req.Bio
		}
		u, err = d.transport.UpdateSelfProfile(ctx, name, bio, avatarURL)
	}
	if err != nil {
		return domain.Entity{}, err
	}
	return d.toEntity(u, true), nil
}

func (d *Driver) SyncEntities(ctx context.Context, _ provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	convs, _, err := d.transport.ListConversations(ctx, 20, "")
	if err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	d.mu.RLock()
	secUID := d.webCfg.SecUID
	d.mu.RUnlock()
	users, _, err := d.transport.ListFollowing(ctx, secUID, 20, "")
	if err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	return provider.SyncEntitiesResult{
		Counts: map[domain.SubjectKind]int32{
			domain.SubjectConversation: int32(len(convs)),
			domain.SubjectUser:         int32(len(users)),
		},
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
	d.mu.RLock()
	secUID := d.webCfg.SecUID
	d.mu.RUnlock()
	var (
		users []WebUserProfile
		next  string
		err   error
	)
	if req.Kind == domain.RelationKindFollower {
		users, next, err = d.transport.ListFollowers(ctx, secUID, req.PageSize, req.PageToken)
	} else {
		users, next, err = d.transport.ListFollowing(ctx, secUID, req.PageSize, req.PageToken)
	}
	if err != nil {
		return provider.ListRelationsResult{}, err
	}
	edges := make([]domain.RelationEdge, 0, len(users))
	for _, u := range users {
		ent := d.toEntity(u, false)
		edges = append(edges, domain.RelationEdge{
			EdgeID:    ent.Subject.ID,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Kind:      req.Kind,
			Target:    ent.Subject,
			State:     "active",
			Entity:    &ent,
			UpdatedAt: d.Now(),
		})
	}
	return provider.ListRelationsResult{Edges: edges, NextPageToken: next}, nil
}

func (d *Driver) ActRelation(ctx context.Context, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ActRelationResult{}, err
	}
	follow := req.Action == domain.RelationActionFollow
	if req.Action != domain.RelationActionFollow && req.Action != domain.RelationActionUnfollow {
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported relation action: "+string(req.Action))
	}
	u, err := d.transport.SetFollow(ctx, req.Target.ID, follow)
	if err != nil {
		return provider.ActRelationResult{}, err
	}
	ent := d.toEntity(u, false)
	return provider.ActRelationResult{Handled: true, Entity: &ent}, nil
}

// -----------------------------------------------------------------------------
// 4. MessagingPort
// -----------------------------------------------------------------------------

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Message{}, err
	}
	shareID, _ := req.Extras.GetString("douyin.share_aweme_id")
	m, err := d.transport.SendMessage(ctx, req.Target.ID, req.Text, req.ReplyToMessageID, shareID)
	if err != nil {
		return domain.Message{}, err
	}
	return domain.Message{
		Subject:          domain.MessageSubject(m.ConversationID, m.MessageID),
		MessageID:        m.MessageID,
		AccountID:        d.Config().AccountID,
		Platform:         Platform,
		Target:           domain.ConversationSubject(m.ConversationID),
		SenderID:         m.SenderID,
		SenderName:       m.SenderName,
		Kind:             domain.MessageKindText,
		Text:             m.Text,
		ReplyToMessageID: m.ReplyToID,
		IsOutgoing:       true,
		Timestamp:        m.Timestamp,
	}, nil
}

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	msgs, next, err := d.transport.ListMessages(ctx, req.Target.ID, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	out := make([]domain.Message, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, domain.Message{
			Subject:          domain.MessageSubject(m.ConversationID, m.MessageID),
			MessageID:        m.MessageID,
			AccountID:        d.Config().AccountID,
			Platform:         Platform,
			Target:           domain.ConversationSubject(m.ConversationID),
			SenderID:         m.SenderID,
			SenderName:       m.SenderName,
			Kind:             domain.MessageKindText,
			Text:             m.Text,
			ReplyToMessageID: m.ReplyToID,
			IsOutgoing:       m.IsOutgoing,
			Timestamp:        m.Timestamp,
		})
	}
	return provider.ListMessagesResult{Messages: out, NextPageToken: next}, nil
}

func (d *Driver) SetConversationState(ctx context.Context, req provider.SetConversationStateRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	return d.transport.MarkRead(ctx, req.Target.ID, req.UpToMessageID)
}

// -----------------------------------------------------------------------------
// 5. ContentPort & 6. RemoteDraftPort
// -----------------------------------------------------------------------------

func (d *Driver) GetContent(ctx context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	aw, err := d.transport.GetAwemeDetail(ctx, req.Subject.ID)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toPublication(aw), nil
}

func (d *Driver) ListContent(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListContentResult{}, err
	}
	feedSource, _ := req.Extras.GetString("douyin.feed_source")
	feedSource = strings.ToLower(strings.TrimSpace(feedSource))
	authorID := ""
	query := req.Query
	switch feedSource {
	case "recommend":
		authorID = ""
		query = ""
	case "search":
		authorID = ""
	case "user_post":
		query = ""
		if req.Target.Kind == domain.SubjectUser && req.Target.ID != "" {
			authorID = req.Target.ID
		} else {
			d.mu.RLock()
			authorID = d.webCfg.SecUID
			d.mu.RUnlock()
			if authorID == "" {
				me, err := d.transport.GetSelfProfile(ctx)
				if err != nil {
					return provider.ListContentResult{}, err
				}
				authorID = defaultStr(me.SecUID, me.UID)
			}
		}
	default:
		if req.Target.Kind == domain.SubjectUser {
			authorID = req.Target.ID
		} else if req.Target.Kind == domain.SubjectSelf {
			d.mu.RLock()
			authorID = d.webCfg.SecUID
			d.mu.RUnlock()
			if authorID == "" {
				me, err := d.transport.GetSelfProfile(ctx)
				if err != nil {
					return provider.ListContentResult{}, err
				}
				authorID = defaultStr(me.SecUID, me.UID)
			}
		}
	}
	sortType, _ := req.Extras.GetString("douyin.search_sort")
	pubTime, _ := req.Extras.GetString("douyin.publish_time")
	items, next, err := d.transport.ListFeed(ctx, authorID, query, sortType, pubTime, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListContentResult{}, err
	}
	out := make([]domain.Publication, 0, len(items))
	for _, aw := range items {
		out = append(out, d.toPublication(aw))
	}
	return provider.ListContentResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) resolveMediaURIs(ctx context.Context, refs []domain.MediaRef) ([]string, error) {
	uris := make([]string, 0, len(refs))
	for _, m := range refs {
		if m.ProviderMediaID != "" {
			uris = append(uris, m.ProviderMediaID)
			continue
		}
		if uri, ok := m.Extras.GetString("douyin.media_uri"); ok && uri != "" {
			uris = append(uris, uri)
			continue
		}
		if m.RemoteURL != "" {
			uris = append(uris, m.RemoteURL)
			continue
		}
		if len(m.InlineBytes) > 0 {
			obj, err := d.transport.UploadMedia(ctx, m.Filename, m.MimeType, m.InlineBytes, "publication")
			if err != nil {
				return nil, err
			}
			uris = append(uris, obj.URI)
		}
	}
	return uris, nil
}

func visibilityCode(vis string) int {
	switch strings.ToLower(vis) {
	case "private":
		return 1
	case "friends":
		return 2
	default:
		return 0
	}
}

func isVideoMediaRef(ref domain.MediaRef) bool {
	lower := strings.ToLower(strings.TrimSpace(ref.MimeType))
	if strings.HasPrefix(lower, "video/") {
		return true
	}
	if lower == "" && isVideoFilename(ref.Filename) {
		return true
	}
	return false
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	uris, err := d.resolveMediaURIs(ctx, req.Media)
	if err != nil {
		return domain.Publication{}, err
	}
	kind := "image"
	if req.Kind == domain.ContentKindVideo || req.Kind == domain.ContentKindShortVideo {
		kind = "video"
	} else if (req.Kind == domain.ContentKindPost || req.Kind == domain.ContentKindUnspecified) && len(req.Media) == 1 && isVideoMediaRef(req.Media[0]) {
		kind = "video"
	} else if req.Kind == domain.ContentKindImageGallery {
		kind = "gallery"
	}
	visStr := req.Visibility
	if visStr == "" {
		visStr, _ = req.Extras.GetString("douyin.visibility")
	}
	aw, err := d.transport.CreateAweme(ctx, kind, req.Title, req.Body, uris, req.Tags, visibilityCode(visStr), req.ScheduledAt)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toPublication(aw), nil
}

func (d *Driver) SaveRemoteDraft(ctx context.Context, req provider.SaveRemoteDraftRequest) (domain.ContentDraft, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.ContentDraft{}, err
	}
	uris, err := d.resolveMediaURIs(ctx, req.Media)
	if err != nil {
		return domain.ContentDraft{}, err
	}
	kind := "image"
	if req.Kind == domain.ContentKindVideo || req.Kind == domain.ContentKindShortVideo {
		kind = "video"
	} else if (req.Kind == domain.ContentKindPost || req.Kind == domain.ContentKindUnspecified) && len(req.Media) == 1 && isVideoMediaRef(req.Media[0]) {
		kind = "video"
	}
	visStr := req.Visibility
	if visStr == "" {
		visStr, _ = req.Extras.GetString("douyin.visibility")
	}
	aw, err := d.transport.SaveDraft(ctx, kind, req.Title, req.Body, uris, req.Tags, visibilityCode(visStr))
	if err != nil {
		return domain.ContentDraft{}, err
	}
	now := d.Now()
	return domain.ContentDraft{
		Subject:       domain.DraftSubject(aw.AwemeID),
		DraftID:       defaultStr(req.DraftID, aw.AwemeID),
		RemoteDraftID: aw.AwemeID,
		Mode:          domain.DraftModeRemote,
		State:         domain.DraftStateDraft,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          req.Kind,
		Title:         aw.Title,
		Body:          aw.Desc,
		Media:         req.Media,
		Tags:          req.Tags,
		CreatedAt:     now,
		UpdatedAt:     now,
	}, nil
}

func (d *Driver) DeleteRemoteDraft(ctx context.Context, req provider.DeleteRemoteDraftRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	return d.transport.DeleteAweme(ctx, req.RemoteDraftID)
}

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	items, next, err := d.transport.ListComments(ctx, req.Target.ID, req.ParentCommentID, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	out := make([]domain.Comment, 0, len(items))
	for _, c := range items {
		out = append(out, d.toComment(c))
	}
	return provider.ListCommentsResult{Comments: out, NextPageToken: next}, nil
}

func (d *Driver) PostComment(ctx context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Comment{}, err
	}
	c, err := d.transport.PublishComment(ctx, req.Target.ID, req.ParentCommentID, req.Text)
	if err != nil {
		return domain.Comment{}, err
	}
	return d.toComment(c), nil
}

// -----------------------------------------------------------------------------
// 7. InteractionPort
// -----------------------------------------------------------------------------

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	if req.Subject.Kind == domain.SubjectComment {
		return d.transport.SetCommentDigg(ctx, req.Subject.ContainerID, req.Subject.ID, req.Active)
	}
	return d.transport.SetAwemeDigg(ctx, req.Subject.ID, req.Active)
}

func (d *Driver) SetPinned(ctx context.Context, req provider.SetPinnedRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	switch req.Subject.Kind {
	case domain.SubjectPublication:
		_, err := d.transport.PinAweme(ctx, req.Subject.ID, req.Pinned)
		return req.Pinned, err
	case domain.SubjectComment:
		_, err := d.transport.PinComment(ctx, req.Subject.ContainerID, req.Subject.ID, req.Pinned)
		return req.Pinned, err
	default:
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported pin kind: "+string(req.Subject.Kind))
	}
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	switch req.Subject.Kind {
	case domain.SubjectPublication:
		return d.transport.DeleteAweme(ctx, req.Subject.ID)
	case domain.SubjectComment:
		return d.transport.DeleteComment(ctx, req.Subject.ContainerID, req.Subject.ID)
	case domain.SubjectCollection:
		_, err := d.transport.SetCollectAweme(ctx, req.Subject.ID, false)
		return err
	default:
		return domain.WrapError(domain.ErrUnsupportedCapability, "unsupported delete kind: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 8. CollectionPort & 9. TaxonomyPort
// -----------------------------------------------------------------------------

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	folderID := req.Tag
	if folderID == "" {
		folderID, _ = req.Extras.GetString("douyin.collect_folder_id")
	}
	items, next, err := d.transport.ListFavorites(ctx, folderID, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	out := make([]domain.CollectionItem, 0, len(items))
	for _, aw := range items {
		src := domain.PublicationSubject(aw.AwemeID, "")
		out = append(out, domain.CollectionItem{
			Subject:   domain.CollectionSubject(aw.AwemeID),
			ItemID:    aw.AwemeID,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Kind:      aw.Kind,
			Title:     aw.Title,
			Text:      aw.Desc,
			Source:    &src,
			URL:       aw.ShareURL,
			CreatedAt: aw.CreatedAt,
		})
	}
	return provider.ListCollectionsResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, subject domain.SubjectRef) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	if strings.TrimSpace(subject.ID) == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "collection item id is required")
	}
	aw, err := d.transport.GetAwemeDetail(ctx, subject.ID)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	src := domain.PublicationSubject(aw.AwemeID, "")
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(aw.AwemeID),
		ItemID:    aw.AwemeID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Kind:      aw.Kind,
		Title:     aw.Title,
		Text:      aw.Desc,
		Source:    &src,
		URL:       aw.ShareURL,
		CreatedAt: aw.CreatedAt,
	}, nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	if req.Source == nil || req.Source.ID == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "bookmark requires source publication subject")
	}
	aw, err := d.transport.SetCollectAweme(ctx, req.Source.ID, true)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	if folderID, ok := req.Extras.GetString("douyin.collect_folder_id"); ok && folderID != "" {
		if _, err := d.transport.MoveCollectAweme(ctx, req.Source.ID, folderID, "", false); err != nil {
			return domain.CollectionItem{}, err
		}
	}
	src := domain.PublicationSubject(aw.AwemeID, "")
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(aw.AwemeID),
		ItemID:    aw.AwemeID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Kind:      aw.Kind,
		Title:     aw.Title,
		Text:      aw.Desc,
		Source:    &src,
		URL:       aw.ShareURL,
		CreatedAt: d.Now(),
	}, nil
}

func (d *Driver) ListTags(ctx context.Context, scope domain.TagScope) ([]domain.Tag, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return nil, err
	}
	if scope != domain.TagScopeCollection && scope != domain.TagScopeUnspecified {
		return nil, domain.WrapError(domain.ErrUnsupportedCapability, "douyin.personal_web only supports collection folders")
	}
	folders, err := d.transport.ListCollectionFolders(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Tag, 0, len(folders))
	for _, f := range folders {
		out = append(out, domain.Tag{Scope: domain.TagScopeCollection, TagID: f.FolderID, Name: f.Name, Count: f.ItemCount})
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 10. MediaPort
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
		data, err = providerkit.ReadBounded(req.Reader, maxDouyinMediaBytes)
		filename = req.Meta.Filename
		mimeType = req.Meta.MimeType
	} else {
		filename = req.Ref.Filename
		mimeType = req.Ref.MimeType
		switch req.Ref.State() {
		case domain.MediaRefStateInline:
			data = req.Ref.InlineBytes
		case domain.MediaRefStateBlob:
			if d.Host().OpenMedia == nil {
				return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "host OpenMedia unavailable")
			}
			rc, meta, oErr := d.Host().OpenMedia(ctx, req.Ref)
			if oErr != nil {
				return domain.MediaRef{}, domain.NormalizeError(oErr)
			}
			defer func() { _ = rc.Close() }()
			data, err = providerkit.ReadBounded(rc, maxDouyinMediaBytes)
			if filename == "" {
				filename = meta.Filename
			}
			if mimeType == "" {
				mimeType = meta.MimeType
			}
		case domain.MediaRefStateRemoteURL:
			var meta domain.BlobMeta
			data, meta, err = providerkit.FetchSafeURL(ctx, d.safeMediaClient(), req.Ref.RemoteURL, maxDouyinMediaBytes)
			if mimeType == "" {
				mimeType = meta.MimeType
			}
		}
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
	extras := domain.Extras{"douyin.media_uri": obj.URI}
	if obj.URL != "" {
		extras["douyin.media_url"] = obj.URL
	}
	return domain.MediaRef{
		ProviderMediaID: obj.URI,
		MimeType:        defaultStr(obj.MimeType, mimeType),
		Filename:        defaultStr(obj.Filename, filename),
		SizeBytes:       int64(len(data)),
		Extras:          extras,
	}, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if ref.State() == domain.MediaRefStateInline {
		sum := sha256.Sum256(ref.InlineBytes)
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			MimeType:   ref.MimeType,
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
		}, nil
	}
	if ref.State() == domain.MediaRefStateBlob {
		if d.Host().OpenMedia == nil {
			return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "host OpenMedia unavailable")
		}
		return d.Host().OpenMedia(ctx, ref)
	}
	target := strings.TrimSpace(ref.RemoteURL)
	if target == "" {
		if u, ok := ref.Extras.GetString("douyin.media_url"); ok && strings.TrimSpace(u) != "" {
			target = strings.TrimSpace(u)
		}
	}
	if target == "" {
		target = ref.ProviderMediaID
	}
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
	}, nil
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	resolved := ref.Clone()
	if resolved.State() == domain.MediaRefStateProviderID {
		if u, ok := resolved.Extras.GetString("douyin.media_url"); ok {
			u = strings.TrimSpace(u)
			if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
				resolved.RemoteURL = u
				resolved.ProviderMediaID = ""
			}
		}
	}
	return resolved, nil
}

// -----------------------------------------------------------------------------
// 11. InsightPort
// -----------------------------------------------------------------------------

func (d *Driver) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		u, err := d.transport.GetSelfProfile(ctx)
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		return domain.MetricSnapshot{
			Subject:    domain.SelfSubject(),
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			CapturedAt: d.Now(),
			Counters: map[string]float64{
				"follower_count":  float64(u.FollowerCount),
				"following_count": float64(u.FollowingCount),
				"total_favorited": float64(u.TotalFavorited),
				"aweme_count":     float64(u.AwemeCount),
			},
		}, nil
	case domain.SubjectPublication:
		aw, err := d.transport.GetAwemeDetail(ctx, req.Subject.ID)
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		return domain.MetricSnapshot{
			Subject:    req.Subject,
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			CapturedAt: d.Now(),
			Counters: map[string]float64{
				"digg_count":    float64(aw.DiggCount),
				"comment_count": float64(aw.CommentCount),
				"share_count":   float64(aw.ShareCount),
				"collect_count": float64(aw.CollectCount),
				"play_count":    float64(aw.PlayCount),
			},
		}, nil
	default:
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported metrics subject: "+string(req.Subject.Kind))
	}
}
