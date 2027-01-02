package xiaohongshupersonal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

func (d *Driver) safeMediaClient() *http.Client {
	if ht, ok := d.transport.(*HTTPTransport); ok {
		return ht.safeMediaClient()
	}
	return nil
}

// -----------------------------------------------------------------------------
// 1. AuthPort
// -----------------------------------------------------------------------------

func isRiskControlError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, domain.ErrRateLimited) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "461") ||
		strings.Contains(msg, "471") ||
		strings.Contains(msg, "300011") ||
		strings.Contains(msg, "300012") ||
		strings.Contains(msg, "300015") ||
		strings.Contains(msg, "captcha") ||
		strings.Contains(msg, "security verification")
}

func (d *Driver) mergeSelfProfileLocked(prof UserProfile) {
	if uid := strings.TrimSpace(prof.UserID); uid != "" {
		d.selfID = uid
		d.xhsCfg.UserID = uid
		d.selfProfile.UserID = uid
	} else if d.selfID != "" && d.selfProfile.UserID == "" {
		d.selfProfile.UserID = d.selfID
	}
	if red := strings.TrimSpace(prof.RedID); red != "" {
		d.selfProfile.RedID = red
	}
	if nick := strings.TrimSpace(prof.Nickname); nick != "" {
		d.selfProfile.Nickname = nick
	}
	if desc := strings.TrimSpace(prof.Desc); desc != "" {
		d.selfProfile.Desc = desc
	}
	if av := strings.TrimSpace(prof.AvatarURL); av != "" {
		d.selfProfile.AvatarURL = av
	}
	if prof.FollowerCount > 0 {
		d.selfProfile.FollowerCount = prof.FollowerCount
	}
	if prof.FollowingCount > 0 {
		d.selfProfile.FollowingCount = prof.FollowingCount
	}
	if prof.LikedCount > 0 {
		d.selfProfile.LikedCount = prof.LikedCount
	}
	if prof.CollectedCount > 0 {
		d.selfProfile.CollectedCount = prof.CollectedCount
	}
}

func (d *Driver) applyAuthenticatedSnapshot(ctx context.Context, userID string, fallbackCreds Credentials) {
	exp := d.transport.ExportCredentials()
	var htProf UserProfile
	if ht, okHT := d.transport.(*HTTPTransport); okHT {
		htProf = ht.lastSelfProfile()
	}
	uid := defaultStr(strings.TrimSpace(userID), defaultStr(strings.TrimSpace(exp.UserID), defaultStr(strings.TrimSpace(fallbackCreds.UserID), strings.TrimSpace(htProf.UserID))))
	d.mu.Lock()
	d.authed = true
	if uid != "" {
		htProf.UserID = defaultStr(strings.TrimSpace(htProf.UserID), uid)
	}
	d.mergeSelfProfileLocked(htProf)
	if exp.Cookie != "" {
		d.xhsCfg.Cookie = exp.Cookie
	} else if fallbackCreds.Cookie != "" {
		d.xhsCfg.Cookie = fallbackCreds.Cookie
	}
	if exp.WebSession != "" {
		d.xhsCfg.WebSession = exp.WebSession
	} else if fallbackCreds.WebSession != "" {
		d.xhsCfg.WebSession = fallbackCreds.WebSession
	}
	if exp.A1 != "" {
		d.xhsCfg.A1 = exp.A1
	} else if fallbackCreds.A1 != "" {
		d.xhsCfg.A1 = fallbackCreds.A1
	}
	if exp.B1 != "" {
		d.xhsCfg.B1 = exp.B1
	} else if fallbackCreds.B1 != "" {
		d.xhsCfg.B1 = fallbackCreds.B1
	}
	if exp.WebSSK != "" {
		d.xhsCfg.WebSSK = exp.WebSSK
	} else if fallbackCreds.WebSSK != "" {
		d.xhsCfg.WebSSK = fallbackCreds.WebSSK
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
	switch method {
	case domain.AuthMethodTicket:
		ch := domain.AuthChallenge{
			SessionID: "xhs-ticket-" + strconv.FormatInt(d.Now().UnixNano(), 10),
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Kind:      domain.AuthStepKindTicket,
			Prompt:    "Submit a logged-in Xiaohongshu Cookie header (or fields[cookie]/fields[web_session] with optional a1/b1/web_ssk)",
			ExpiresAt: d.Now().Add(10 * time.Minute),
		}
		return d.authMgr.StartInteractive(ch), nil
	case domain.AuthMethodCode:
		phone := ""
		if req.Params != nil {
			if p, ok := req.Params["phone"].(string); ok {
				phone = strings.TrimSpace(p)
			}
		}
		if phone == "" {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "phone number is required for SMS authentication")
		}
		if err := d.transport.SendSMSCode(ctx, phone); err != nil {
			if isRiskControlError(err) {
				return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, err.Error(),
					domain.WithRemediation("SMS login hit risk control; fall back to ticket authentication with browser cookies and b1"))
			}
			return domain.AuthChallenge{}, err
		}
		ch := domain.AuthChallenge{
			SessionID:   "xhs-sms-" + strconv.FormatInt(d.Now().UnixNano(), 10),
			AccountID:   d.Config().AccountID,
			Method:      domain.AuthMethodCode,
			Kind:        domain.AuthStepKindSMSCode,
			Prompt:      "Enter the SMS verification code sent to your phone",
			ChallengeID: phone,
			ExpiresAt:   d.Now().Add(5 * time.Minute),
		}
		return d.authMgr.StartInteractive(ch), nil
	default:
		qr, err := d.transport.CreateQRCode(ctx)
		if err != nil {
			return domain.AuthChallenge{}, err
		}
		sessionID := "xhs-qr-" + strconv.FormatInt(d.Now().UnixNano(), 10)
		d.mu.Lock()
		d.qrID = qr.QRID
		d.qrCode = qr.Code
		d.mu.Unlock()

		interval, maxRefreshes := providerkit.ParseQRParams(d.xhsCfg.AuthPollIntervalMS, d.xhsCfg.MaxQRRefreshes, req.Params)
		initial := domain.AuthChallenge{
			SessionID:    sessionID,
			AccountID:    d.Config().AccountID,
			Method:       domain.AuthMethodQR,
			Kind:         domain.AuthStepKindQRCode,
			Prompt:       "Scan the QR code with the Xiaohongshu app to sign in",
			QRCodeURL:    qr.URL,
			ChallengeID:  qr.Code,
			PollInterval: interval,
			ExpiresAt:    qr.ExpiresAt,
		}
		return d.authMgr.StartPolled(initial, providerkit.AuthPollConfig{
			Interval:     interval,
			MaxRefreshes: maxRefreshes,
			PollFunc: func(pCtx context.Context, cur domain.AuthChallenge) (providerkit.AuthPollOutcome, error) {
				d.mu.RLock()
				qrID, qrCode := d.qrID, d.qrCode
				d.mu.RUnlock()
				st, pollErr := d.transport.CheckQRCode(pCtx, qrID, qrCode)
				if pollErr != nil {
					if isRiskControlError(pollErr) {
						return providerkit.AuthPollOutcome{
							Challenge: domain.AuthChallenge{
								FallbackMethods: []domain.AuthMethod{domain.AuthMethodTicket},
							},
						}, pollErr
					}
					return providerkit.AuthPollOutcome{}, pollErr
				}
				switch st.CodeStatus {
				case 1:
					return providerkit.AuthPollOutcome{
						Challenge: domain.AuthChallenge{
							Kind:        domain.AuthStepKindConfirmDevice,
							Prompt:      "QR code scanned; please confirm login in the Xiaohongshu app",
							ChallengeID: qrCode,
						},
					}, nil
				case 2:
					if strings.TrimSpace(st.Nickname) != "" {
						d.mu.Lock()
						d.mergeSelfProfileLocked(UserProfile{UserID: st.UserID, Nickname: st.Nickname})
						d.mu.Unlock()
					}
					pSaveCtx, cancel := context.WithTimeout(context.WithoutCancel(pCtx), 5*time.Second)
					d.applyAuthenticatedSnapshot(pSaveCtx, st.UserID, Credentials{
						Cookie:     st.Cookie,
						WebSession: st.WebSession,
						A1:         st.A1,
						B1:         st.B1,
						WebSSK:     st.WebSSK,
						UserID:     st.UserID,
					})
					cancel()
					return providerkit.AuthPollOutcome{
						Challenge: domain.AuthChallenge{
							Kind:        domain.AuthStepKindCompleted,
							Prompt:      "Xiaohongshu QR login completed",
							ChallengeID: qrCode,
						},
					}, nil
				case 3:
					return providerkit.AuthPollOutcome{
						Expired: true,
						Challenge: domain.AuthChallenge{
							ErrorMessage:    "Xiaohongshu QR code expired",
							FallbackMethods: []domain.AuthMethod{domain.AuthMethodTicket},
						},
					}, nil
				default:
					return providerkit.AuthPollOutcome{
						Challenge: domain.AuthChallenge{
							Kind:        domain.AuthStepKindQRCode,
							Prompt:      "Scan the QR code with the Xiaohongshu app to sign in",
							ChallengeID: qrCode,
						},
					}, nil
				}
			},
			RefreshFunc: func(rCtx context.Context, _ domain.AuthChallenge) (domain.AuthChallenge, error) {
				nextQR, refErr := d.transport.CreateQRCode(rCtx)
				if refErr != nil {
					return domain.AuthChallenge{}, refErr
				}
				d.mu.Lock()
				d.qrID = nextQR.QRID
				d.qrCode = nextQR.Code
				d.mu.Unlock()
				return domain.AuthChallenge{
					Kind:        domain.AuthStepKindQRCode,
					Prompt:      "QR code refreshed; scan the new QR code with the Xiaohongshu app",
					QRCodeURL:   nextQR.URL,
					ChallengeID: nextQR.Code,
					ExpiresAt:   nextQR.ExpiresAt,
				}, nil
			},
		}), nil
	}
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
	if sub.Kind == domain.AuthStepKindSMSCode {
		phone := sub.ChallengeID
		if sub.Fields != nil && strings.TrimSpace(sub.Fields["phone"]) != "" {
			phone = strings.TrimSpace(sub.Fields["phone"])
		}
		prof, err := d.transport.LoginSMSCode(ctx, phone, strings.TrimSpace(sub.Code))
		if err != nil {
			if isRiskControlError(err) {
				return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, err.Error(),
					domain.WithRemediation("SMS login hit risk control; fall back to ticket authentication with browser cookies and b1"))
			}
			return domain.AuthChallenge{}, err
		}
		d.applyAuthenticatedSnapshot(ctx, prof.UserID, Credentials{})
		return d.authMgr.Advance(domain.AuthChallenge{
			SessionID: sub.SessionID,
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodCode,
			Kind:      domain.AuthStepKindCompleted,
			Prompt:    "Xiaohongshu SMS login completed",
		}), nil
	}

	hasTicketFields := sub.Fields != nil && (strings.TrimSpace(sub.Fields["cookie"]) != "" || strings.TrimSpace(sub.Fields["web_session"]) != "")
	if sub.Kind == domain.AuthStepKindTicket || strings.TrimSpace(sub.Secret) != "" || hasTicketFields {
		cookie := strings.TrimSpace(sub.Secret)
		if cookie == "" && sub.Fields != nil {
			cookie = strings.TrimSpace(sub.Fields["cookie"])
		}
		creds := Credentials{Cookie: cookie}
		if sub.Fields != nil {
			creds.WebSession = strings.TrimSpace(sub.Fields["web_session"])
			creds.A1 = strings.TrimSpace(sub.Fields["a1"])
			creds.B1 = strings.TrimSpace(sub.Fields["b1"])
			creds.WebSSK = strings.TrimSpace(sub.Fields["web_ssk"])
		}
		// Validate ticket BEFORE mutating transport cookies or preempting any active QR session.
		parsed := parseCookieHeader(creds.Cookie)
		ws := creds.WebSession
		if ws == "" {
			ws = strings.TrimSpace(parsed["web_session"])
		}
		if ws == "" {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "Xiaohongshu ticket requires a non-empty web_session (in cookie header or fields[web_session])")
		}
		var (
			prevState  *transportStateSnapshot
			prevExport Credentials
		)
		if ht, ok := d.transport.(*HTTPTransport); ok {
			s := ht.snapshotState()
			prevState = &s
		} else {
			prevExport = d.transport.ExportCredentials()
		}
		rollback := func() {
			if prevState != nil {
				d.transport.(*HTTPTransport).restoreState(*prevState)
			} else {
				_ = d.transport.SetCredentials(ctx, prevExport)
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
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrAuthRequired, "Xiaohongshu ticket validation failed")
		}
		if !d.IsActiveGen(gen) {
			rollback()
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "xiaohongshu.personal_web stopped during SubmitAuth")
		}
		var resolvedSelfID string
		if ht, okHT := d.transport.(*HTTPTransport); okHT {
			resolvedSelfID = ht.selfUserID()
		}
		d.mu.Lock()
		d.selfID = resolvedSelfID
		d.mu.Unlock()
		d.applyAuthenticatedSnapshot(ctx, resolvedSelfID, creds)
		return d.authMgr.CompletePreempting(domain.AuthChallenge{
			SessionID: sub.SessionID,
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Prompt:    "Xiaohongshu session ticket accepted",
		}), nil
	}

	return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "use GetAuth to poll QR status or submit SMS/ticket credentials")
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
	if err := d.transport.Logout(ctx); err != nil {
		return err
	}
	d.mu.Lock()
	d.authed = false
	d.selfID = ""
	d.selfProfile = UserProfile{}
	d.qrID = ""
	d.qrCode = ""
	d.xhsCfg.Cookie = ""
	d.xhsCfg.WebSession = ""
	d.xhsCfg.WebSSK = ""
	d.xhsCfg.UserID = ""
	d.mu.Unlock()
	d.persistSession(ctx, nil, []string{"cookie", "web_session", "web_ssk", "user_id"})
	d.refreshTier("")
	return nil
}

func (d *Driver) SessionState(_ context.Context) (provider.SessionState, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	patch := make(map[string]any)
	if d.authed {
		if d.xhsCfg.Cookie != "" {
			patch["cookie"] = d.xhsCfg.Cookie
		} else if d.xhsCfg.WebSession != "" {
			patch["web_session"] = d.xhsCfg.WebSession
		}
		if d.xhsCfg.A1 != "" {
			patch["a1"] = d.xhsCfg.A1
		}
		if d.xhsCfg.B1 != "" {
			patch["b1"] = d.xhsCfg.B1
		}
		if d.xhsCfg.WebSSK != "" {
			patch["web_ssk"] = d.xhsCfg.WebSSK
		}
		if uid := defaultStr(strings.TrimSpace(d.selfID), strings.TrimSpace(d.xhsCfg.UserID)); uid != "" {
			patch["user_id"] = uid
		}
	}
	return provider.SessionState{
		Patch:     patch,
		ClearKeys: []string{"cookie", "web_session", "web_ssk", "user_id"},
	}, nil
}

// -----------------------------------------------------------------------------
// 2. EntityPort
// -----------------------------------------------------------------------------

func (d *Driver) toEntity(u UserProfile, self bool) domain.Entity {
	subj := domain.UserSubject(u.UserID)
	if self {
		subj = domain.SelfSubject()
	}
	return domain.Entity{
		Subject:   subj,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Handle:    u.RedID,
		Name:      u.Nickname,
		AvatarURL: u.AvatarURL,
		Bio:       u.Desc,
		Relation:  &domain.RelationFacet{IsFollowing: u.IsFollowing},
		UpdatedAt: d.Now(),
		Extras: domain.Extras{
			"xiaohongshu.user_id":         u.UserID,
			"xiaohongshu.follower_count":  u.FollowerCount,
			"xiaohongshu.following_count": u.FollowingCount,
			"xiaohongshu.liked_count":     u.LikedCount,
			"xiaohongshu.collected_count": u.CollectedCount,
		},
	}
}

func (d *Driver) GetEntity(ctx context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		if err := d.RequireAuthenticated(); err != nil {
			return domain.Entity{}, err
		}
		prof, err := d.transport.GetSelfInfo(ctx)
		if err == nil && (strings.TrimSpace(prof.UserID) != "" || strings.TrimSpace(prof.Nickname) != "") {
			d.mu.Lock()
			prevUID := strings.TrimSpace(d.xhsCfg.UserID)
			prof.UserID = defaultStr(strings.TrimSpace(prof.UserID), defaultStr(strings.TrimSpace(d.selfID), prevUID))
			d.mergeSelfProfileLocked(prof)
			merged := d.selfProfile
			needPersistUID := merged.UserID != "" && prevUID != merged.UserID
			d.mu.Unlock()
			if needPersistUID {
				d.persistSession(ctx, map[string]any{"user_id": merged.UserID}, nil)
			}
			return d.toEntity(merged, true), nil
		}
		d.mu.RLock()
		knownID := defaultStr(strings.TrimSpace(d.selfID), strings.TrimSpace(d.xhsCfg.UserID))
		cached := d.selfProfile
		d.mu.RUnlock()
		if knownID == "" {
			if ht, okHT := d.transport.(*HTTPTransport); okHT {
				knownID = strings.TrimSpace(ht.selfUserID())
			}
		}
		if knownID != "" {
			if !errors.Is(err, domain.ErrAuthRequired) {
				if uProf, uErr := d.transport.GetUserInfo(ctx, knownID); uErr == nil &&
					(strings.TrimSpace(uProf.Nickname) != "" || strings.TrimSpace(uProf.RedID) != "" || strings.TrimSpace(uProf.AvatarURL) != "") {
					uProf.UserID = defaultStr(strings.TrimSpace(uProf.UserID), knownID)
					d.mu.Lock()
					prevUID := strings.TrimSpace(d.xhsCfg.UserID)
					d.mergeSelfProfileLocked(uProf)
					merged := d.selfProfile
					needPersistUID := merged.UserID != "" && prevUID != merged.UserID
					d.mu.Unlock()
					if needPersistUID {
						d.persistSession(ctx, map[string]any{"user_id": merged.UserID}, nil)
					}
					return d.toEntity(merged, true), nil
				}
			}
			cached.UserID = defaultStr(strings.TrimSpace(cached.UserID), knownID)
			return d.toEntity(cached, true), nil
		}
		if err != nil {
			return domain.Entity{}, err
		}
		return d.toEntity(prof, true), nil
	case domain.SubjectUser:
		if err := d.requireReadable(); err != nil {
			return domain.Entity{}, err
		}
		prof, err := d.transport.GetUserInfo(ctx, req.Subject.ID)
		if err != nil {
			return domain.Entity{}, err
		}
		return d.toEntity(prof, false), nil
	default:
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web does not support entity kind "+string(req.Subject.Kind))
	}
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	switch req.Kind {
	case domain.SubjectSelf:
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
	case domain.SubjectUser, domain.SubjectUnspecified:
		if err := d.requireReadable(); err != nil {
			return provider.ListEntitiesResult{}, err
		}
		if d.SessionTier() == domain.SessionTierGuestReadOnly {
			if strings.TrimSpace(req.Query) == "" {
				return provider.ListEntitiesResult{Entities: []domain.Entity{}}, nil
			}
			res, err := d.ListContent(ctx, provider.ListContentRequest{
				Query:     req.Query,
				PageSize:  req.PageSize,
				PageToken: req.PageToken,
			})
			if err != nil {
				return provider.ListEntitiesResult{}, err
			}
			seen := make(map[string]struct{}, len(res.Items))
			out := make([]domain.Entity, 0, len(res.Items))
			for _, n := range res.Items {
				if n.AuthorID == "" {
					continue
				}
				if _, dup := seen[n.AuthorID]; dup {
					continue
				}
				seen[n.AuthorID] = struct{}{}
				out = append(out, d.toEntity(UserProfile{
					UserID:   n.AuthorID,
					Nickname: n.AuthorName,
				}, false))
			}
			return provider.ListEntitiesResult{Entities: out, NextPageToken: res.NextPageToken}, nil
		}
		var (
			users []UserProfile
			next  string
			err   error
		)
		if strings.TrimSpace(req.Query) != "" {
			users, next, err = d.transport.SearchUsers(ctx, req.Query, req.PageSize, req.PageToken)
		} else {
			users, next, err = d.transport.ListConnections(ctx, req.PageSize, req.PageToken)
		}
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		out := make([]domain.Entity, 0, len(users))
		for _, u := range users {
			out = append(out, d.toEntity(u, false))
		}
		return provider.ListEntitiesResult{Entities: out, NextPageToken: next}, nil
	default:
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web only lists self and user entities")
	}
}

type selfProfileFieldUpdater interface {
	updateSelfProfileFields(ctx context.Context, displayName, bio *string, avatarURL string) (UserProfile, error)
}

func (d *Driver) resolveMediaURL(ref domain.MediaRef) string {
	if u := strings.TrimSpace(ref.RemoteURL); u != "" {
		return u
	}
	if u := strings.TrimSpace(extraString(ref.Extras, "xiaohongshu.media_url")); u != "" {
		return u
	}
	id := strings.TrimSpace(ref.ProviderMediaID)
	if id == "" {
		return ""
	}
	if strings.HasPrefix(id, "http://") || strings.HasPrefix(id, "https://") {
		return id
	}
	d.mu.RLock()
	uploadBase := d.xhsCfg.UploadBaseURL
	d.mu.RUnlock()
	if strings.TrimSpace(uploadBase) == "" {
		return id
	}
	return strings.TrimRight(uploadBase, "/") + "/" + strings.TrimLeft(id, "/")
}

func (d *Driver) UpdateEntity(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind != domain.SubjectSelf && req.Subject.Kind != domain.SubjectUnspecified {
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web only supports updating self entity")
	}
	var avatarURL string
	if req.Avatar != nil {
		switch req.Avatar.State() {
		case domain.MediaRefStateInline, domain.MediaRefStateBlob:
			uploaded, err := d.UploadMedia(ctx, provider.UploadMediaRequest{Ref: *req.Avatar, Purpose: "image"})
			if err != nil {
				return domain.Entity{}, err
			}
			avatarURL = d.resolveMediaURL(uploaded)
		case domain.MediaRefStateProviderID, domain.MediaRefStateRemoteURL:
			avatarURL = d.resolveMediaURL(*req.Avatar)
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
		return domain.Entity{}, err
	}
	return d.toEntity(prof, true), nil
}

func (d *Driver) SyncEntities(ctx context.Context, _ provider.SyncEntitiesRequest) (provider.SyncEntitiesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	users, _, err := d.transport.ListConnections(ctx, 50, "")
	if err != nil {
		return provider.SyncEntitiesResult{}, err
	}
	return provider.SyncEntitiesResult{
		Counts:   map[domain.SubjectKind]int32{domain.SubjectUser: int32(len(users))},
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
	kind := req.Kind
	direction := "outgoing"
	switch kind {
	case domain.RelationKindUnspecified, domain.RelationKindFollowing:
		kind = domain.RelationKindFollowing
	case domain.RelationKindFollower:
		direction = "incoming"
	default:
		return provider.ListRelationsResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web only supports following and follower relations")
	}
	users, next, err := d.transport.ListConnections(ctx, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListRelationsResult{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(req.Query))
	out := make([]domain.RelationEdge, 0, len(users))
	for _, u := range users {
		if needle != "" && !strings.Contains(strings.ToLower(u.UserID+" "+u.Nickname+" "+u.RedID), needle) {
			continue
		}
		ent := d.toEntity(u, false)
		out = append(out, domain.RelationEdge{
			EdgeID:    u.UserID,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Target:    domain.UserSubject(u.UserID),
			Kind:      kind,
			Direction: direction,
			State:     "active",
			Entity:    &ent,
			UpdatedAt: d.Now(),
		})
	}
	return provider.ListRelationsResult{Edges: out, NextPageToken: next}, nil
}

func (d *Driver) ActRelation(ctx context.Context, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ActRelationResult{}, err
	}
	if req.Target.Kind != domain.SubjectUser && req.Target.Kind != domain.SubjectUnspecified {
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "xiaohongshu.personal_web only supports following user subjects")
	}
	if strings.TrimSpace(req.Target.ID) == "" {
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrInvalidArgument, "target.id is required")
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
	u, err := d.transport.SetFollow(ctx, req.Target.ID, follow)
	if err != nil {
		return provider.ActRelationResult{}, err
	}
	ent := d.toEntity(u, false)
	state := "removed"
	if follow {
		state = "active"
	}
	edge := domain.RelationEdge{
		EdgeID:    u.UserID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Target:    domain.UserSubject(defaultStr(u.UserID, req.Target.ID)),
		Kind:      domain.RelationKindFollowing,
		Direction: "outgoing",
		State:     state,
		Entity:    &ent,
		UpdatedAt: d.Now(),
	}
	return provider.ActRelationResult{Handled: true, Edge: &edge, Entity: &ent}, nil
}

// -----------------------------------------------------------------------------
// 4. ContentPort & 5. RemoteDraftPort
// -----------------------------------------------------------------------------

func (d *Driver) toPublication(n Note) domain.Publication {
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
		c := domain.MediaRef{RemoteURL: n.CoverURL}
		cover = &c
	}
	extras := domain.Extras{
		"xiaohongshu.note_type": n.Kind,
	}
	if n.XSecToken != "" {
		extras["xiaohongshu.xsec_token"] = n.XSecToken
	}
	if n.XSecSource != "" {
		extras["xiaohongshu.xsec_source"] = n.XSecSource
	}
	return domain.Publication{
		Subject:       domain.PublicationSubject(n.NoteID, n.XSecToken),
		PublicationID: n.NoteID,
		AccountID:     d.Config().AccountID,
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
		Pinned:        n.Pinned,
		ScheduledAt:   n.ScheduledAt,
		PublishedAt:   n.CreatedAt,
		CreatedAt:     n.CreatedAt,
		UpdatedAt:     n.CreatedAt,
		Extras:        extras,
	}
}

func (d *Driver) toComment(c Comment) domain.Comment {
	return domain.Comment{
		Subject:         domain.CommentSubject(c.NoteID, c.CommentID),
		CommentID:       c.CommentID,
		AccountID:       d.Config().AccountID,
		Platform:        Platform,
		Target:          domain.PublicationSubject(c.NoteID, ""),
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

func xsecTokenFrom(subj domain.SubjectRef, extras domain.Extras) string {
	if strings.TrimSpace(subj.Token) != "" {
		return strings.TrimSpace(subj.Token)
	}
	return extraString(extras, "xiaohongshu.xsec_token")
}

func (d *Driver) GetContent(ctx context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.requireReadable(); err != nil {
		return domain.Publication{}, err
	}
	xsecToken := xsecTokenFrom(req.Subject, req.Extras)
	xsecSource := defaultStr(extraString(req.Extras, "xiaohongshu.xsec_source"), "pc_feed")
	n, err := d.transport.GetNoteDetail(ctx, req.Subject.ID, xsecToken, xsecSource)
	if err != nil {
		return domain.Publication{}, err
	}
	return d.toPublication(n), nil
}

func (d *Driver) ListContent(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListContentResult{}, err
	}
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
	case req.Target.Kind == domain.SubjectUser && req.Target.ID != "":
		notes, next, err = d.transport.ListUserPosted(ctx, req.Target.ID, req.PageSize, req.PageToken)
	default:
		if d.SessionTier() == domain.SessionTierGuestReadOnly {
			return provider.ListContentResult{}, domain.WrapError(domain.ErrAuthRequired, "home feed requires an authenticated Xiaohongshu session; pass a query or user target in gateway read-only mode")
		}
		cat := extraString(req.Extras, "xiaohongshu.feed_category")
		notes, next, err = d.transport.ListHomeFeed(ctx, cat, req.PageSize, req.PageToken)
	}
	if err != nil {
		return provider.ListContentResult{}, err
	}
	out := make([]domain.Publication, 0, len(notes))
	for _, n := range notes {
		out = append(out, d.toPublication(n))
	}
	return provider.ListContentResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) resolveUploadBytes(ctx context.Context, ref domain.MediaRef) ([]byte, string, string, error) {
	filename := ref.Filename
	mimeType := ref.MimeType
	switch ref.State() {
	case domain.MediaRefStateInline:
		return ref.InlineBytes, filename, mimeType, nil
	case domain.MediaRefStateBlob:
		if d.Host().OpenMedia == nil {
			return nil, "", "", domain.WrapError(domain.ErrInvalidArgument, "host OpenMedia unavailable")
		}
		rc, meta, err := d.Host().OpenMedia(ctx, ref)
		if err != nil {
			return nil, "", "", domain.NormalizeError(err)
		}
		defer func() { _ = rc.Close() }()
		data, err := providerkit.ReadBounded(rc, maxXiaohongshuMediaBytes)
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
		data, meta, err := providerkit.FetchSafeURL(ctx, d.safeMediaClient(), ref.RemoteURL, maxXiaohongshuMediaBytes)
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

func isVideoMediaRef(ref domain.MediaRef) bool {
	lower := strings.ToLower(strings.TrimSpace(ref.MimeType))
	if strings.HasPrefix(lower, "video/") {
		return true
	}
	return lower == "" && isVideoFilename(ref.Filename)
}

func (d *Driver) createNoteInternal(ctx context.Context, kind domain.ContentKind, noteType, title, body string, media []domain.MediaRef, tags []string, isPrivate bool, scheduledAt time.Time, draftID string, isDraft bool) (domain.Publication, error) {
	noteKind := "normal"
	if strings.EqualFold(strings.TrimSpace(noteType), "video") || kind == domain.ContentKindVideo || kind == domain.ContentKindShortVideo {
		noteKind = "video"
	} else if (kind == domain.ContentKindPost || kind == domain.ContentKindUnspecified) && len(media) == 1 && isVideoMediaRef(media[0]) {
		noteKind = "video"
	}
	mediaIDs := make([]string, 0, len(media))
	for _, ref := range media {
		if ref.ProviderMediaID != "" {
			mediaIDs = append(mediaIDs, ref.ProviderMediaID)
			continue
		}
		data, filename, mimeType, err := d.resolveUploadBytes(ctx, ref)
		if err != nil {
			return domain.Publication{}, err
		}
		if len(data) > 0 {
			obj, err := d.transport.UploadMedia(ctx, filename, mimeType, data, noteKind)
			if err != nil {
				return domain.Publication{}, err
			}
			mediaIDs = append(mediaIDs, obj.FileID)
		} else if ref.RemoteURL != "" {
			mediaIDs = append(mediaIDs, ref.RemoteURL)
		}
	}
	n, err := d.transport.CreateNote(ctx, noteKind, title, body, mediaIDs, tags, isPrivate, scheduledAt)
	if err != nil {
		return domain.Publication{}, err
	}
	if !isDraft && n.Status == "draft" {
		n.Status = "published"
	}
	pub := d.toPublication(n)
	pub.DraftID = draftID
	pub.Kind = kind
	return pub, nil
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	isPrivate := extraBool(req.Extras, "xiaohongshu.is_private") || strings.EqualFold(req.Visibility, "private")
	noteType := extraString(req.Extras, "xiaohongshu.note_type")
	return d.createNoteInternal(ctx, req.Kind, noteType, req.Title, req.Body, req.Media, req.Tags, isPrivate, req.ScheduledAt, req.DraftID, false)
}

func (d *Driver) SaveRemoteDraft(ctx context.Context, req provider.SaveRemoteDraftRequest) (domain.ContentDraft, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.ContentDraft{}, err
	}
	noteType := extraString(req.Extras, "xiaohongshu.note_type")
	n, err := d.createNoteInternal(ctx, req.Kind, noteType, req.Title, req.Body, req.Media, req.Tags, true, time.Time{}, req.DraftID, true)
	if err != nil {
		return domain.ContentDraft{}, err
	}
	now := d.Now()
	return domain.ContentDraft{
		Subject:       domain.DraftSubject(n.PublicationID),
		DraftID:       defaultStr(req.DraftID, n.PublicationID),
		RemoteDraftID: n.PublicationID,
		Mode:          domain.DraftModeRemote,
		State:         domain.DraftStateDraft,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          req.Kind,
		Title:         req.Title,
		Body:          req.Body,
		Media:         req.Media,
		Cover:         req.Cover,
		Tags:          req.Tags,
		Visibility:    "private",
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        domain.Extras{"xiaohongshu.draft_mode": "private_note"},
	}, nil
}

func (d *Driver) DeleteRemoteDraft(ctx context.Context, req provider.DeleteRemoteDraftRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	return d.transport.DeleteNote(ctx, req.RemoteDraftID)
}

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	xsecToken := xsecTokenFrom(req.Target, req.Extras)
	list, next, err := d.transport.ListComments(ctx, req.Target.ID, req.ParentCommentID, xsecToken, req.PageSize, req.PageToken)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	out := make([]domain.Comment, 0, len(list))
	for _, c := range list {
		out = append(out, d.toComment(c))
	}
	return provider.ListCommentsResult{Comments: out, NextPageToken: next}, nil
}

func (d *Driver) PostComment(ctx context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Comment{}, err
	}
	c, err := d.transport.PostComment(ctx, req.Target.ID, req.ParentCommentID, req.Text)
	if err != nil {
		return domain.Comment{}, err
	}
	return d.toComment(c), nil
}

// -----------------------------------------------------------------------------
// 6. InteractionPort
// -----------------------------------------------------------------------------

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	switch req.Subject.Kind {
	case domain.SubjectComment:
		noteID := defaultStr(req.Subject.ContainerID, extraString(req.Extras, "xiaohongshu.note_id"))
		if noteID == "" {
			return false, domain.WrapError(domain.ErrInvalidArgument, "subject.container_id or extras[xiaohongshu.note_id] is required for comment reactions")
		}
		return d.transport.SetCommentLike(ctx, noteID, req.Subject.ID, req.Active)
	case domain.SubjectPublication, domain.SubjectUnspecified:
		return d.transport.SetNoteLike(ctx, req.Subject.ID, req.Active)
	default:
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported reaction subject kind: "+string(req.Subject.Kind))
	}
}

func (d *Driver) SetPinned(ctx context.Context, req provider.SetPinnedRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	switch req.Subject.Kind {
	case domain.SubjectPublication:
		_, err := d.transport.PinNote(ctx, req.Subject.ID, req.Pinned)
		return req.Pinned, err
	case domain.SubjectComment:
		noteID := defaultStr(req.Subject.ContainerID, extraString(req.Extras, "xiaohongshu.note_id"))
		if noteID == "" {
			return false, domain.WrapError(domain.ErrInvalidArgument, "subject.container_id or extras[xiaohongshu.note_id] is required to pin a comment")
		}
		_, err := d.transport.PinComment(ctx, noteID, req.Subject.ID, req.Pinned)
		return req.Pinned, err
	default:
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported pin subject kind: "+string(req.Subject.Kind))
	}
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	switch req.Subject.Kind {
	case domain.SubjectPublication:
		return d.transport.DeleteNote(ctx, req.Subject.ID)
	case domain.SubjectComment:
		noteID := defaultStr(req.Subject.ContainerID, extraString(req.Extras, "xiaohongshu.note_id"))
		if noteID == "" {
			return domain.WrapError(domain.ErrInvalidArgument, "subject.container_id or extras[xiaohongshu.note_id] is required to delete a comment")
		}
		return d.transport.DeleteComment(ctx, noteID, req.Subject.ID)
	case domain.SubjectCollection:
		_, err := d.transport.SetCollectNote(ctx, req.Subject.ID, false)
		return err
	default:
		return domain.WrapError(domain.ErrUnsupportedCapability, "unsupported delete subject kind: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 7. CollectionPort
// -----------------------------------------------------------------------------

func (d *Driver) toCollection(n Note) domain.CollectionItem {
	src := domain.PublicationSubject(n.NoteID, n.XSecToken)
	var extras domain.Extras
	if n.XSecToken != "" {
		extras = domain.Extras{"xiaohongshu.xsec_token": n.XSecToken}
	}
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(n.NoteID),
		ItemID:    n.NoteID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Kind:      n.Kind,
		Title:     n.Title,
		Text:      n.Desc,
		Source:    &src,
		URL:       n.ShareURL,
		Tags:      n.Tags,
		CreatedAt: n.CreatedAt,
		UpdatedAt: n.CreatedAt,
		Extras:    extras,
	}
}

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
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
		out = append(out, d.toCollection(n))
	}
	return provider.ListCollectionsResult{Items: out, NextPageToken: next}, nil
}

func (d *Driver) GetCollection(ctx context.Context, subject domain.SubjectRef) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	n, err := d.transport.GetNoteDetail(ctx, subject.ID, subject.Token, "pc_feed")
	if err != nil {
		return domain.CollectionItem{}, err
	}
	return d.toCollection(n), nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	var id string
	if req.Source != nil {
		id = strings.TrimSpace(req.Source.ID)
	}
	if id == "" {
		id = extraString(req.Extras, "xiaohongshu.note_id")
	}
	if id == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "source.id or extras[xiaohongshu.note_id] is required")
	}
	n, err := d.transport.SetCollectNote(ctx, id, true)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	return d.toCollection(n), nil
}

// -----------------------------------------------------------------------------
// 8. MediaPort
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
		data, err = providerkit.ReadBounded(req.Reader, maxXiaohongshuMediaBytes)
		filename = req.Meta.Filename
		mimeType = req.Meta.MimeType
	} else {
		data, filename, mimeType, err = d.resolveUploadBytes(ctx, req.Ref)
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
	ref := domain.MediaRef{
		MimeType:  defaultStr(obj.MimeType, mimeType),
		Filename:  defaultStr(obj.Filename, filename),
		SizeBytes: int64(len(data)),
	}
	if obj.FileID != "" {
		ref.ProviderMediaID = obj.FileID
		if obj.URL != "" {
			ref.Extras = domain.Extras{"xiaohongshu.media_url": obj.URL}
		}
	} else {
		ref.RemoteURL = obj.URL
	}
	return ref, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireReadable(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if ref.State() == domain.MediaRefStateInline {
		sum := sha256.Sum256(ref.InlineBytes)
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			MimeType:   ref.MimeType,
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
			AccountID:  d.Config().AccountID,
			CreatedAt:  d.Now(),
		}, nil
	}
	if ref.State() == domain.MediaRefStateBlob {
		if d.Host().OpenMedia == nil {
			return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "host OpenMedia unavailable")
		}
		return d.Host().OpenMedia(ctx, ref)
	}
	target := d.resolveMediaURL(ref)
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
		AccountID:  d.Config().AccountID,
		CreatedAt:  d.Now(),
	}, nil
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireReadable(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	resolved := ref.Clone()
	if resolved.State() == domain.MediaRefStateProviderID {
		u := d.resolveMediaURL(resolved)
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			resolved.ProviderMediaID = ""
			resolved.RemoteURL = u
		}
	}
	return resolved, nil
}

// -----------------------------------------------------------------------------
// 9. InsightPort
// -----------------------------------------------------------------------------

func (d *Driver) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		if err := d.RequireAuthenticated(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		stats, err := d.transport.GetAccountStats(ctx)
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		return domain.MetricSnapshot{
			Subject:    domain.SelfSubject(),
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			CapturedAt: d.Now(),
			Counters: map[string]float64{
				"followers":  float64(stats.FollowerCount),
				"following":  float64(stats.FollowingCount),
				"likes":      float64(stats.TotalLikes),
				"collects":   float64(stats.TotalCollects),
				"views":      float64(stats.TotalViews),
				"note_count": float64(stats.NoteCount),
			},
		}, nil
	case domain.SubjectPublication:
		if err := d.requireReadable(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		xsecToken := xsecTokenFrom(req.Subject, req.Extras)
		n, err := d.transport.GetNoteDetail(ctx, req.Subject.ID, xsecToken, "pc_feed")
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		return domain.MetricSnapshot{
			Subject:    req.Subject,
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			CapturedAt: d.Now(),
			Counters: map[string]float64{
				"likes":    float64(n.LikedCount),
				"collects": float64(n.CollectCount),
				"comments": float64(n.CommentCount),
				"shares":   float64(n.ShareCount),
			},
		}, nil
	default:
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported metrics subject kind: "+string(req.Subject.Kind))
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
