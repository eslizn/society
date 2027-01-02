package xweb

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

func (d *Driver) requireReadable() error { return d.RequireReadable() }
func (d *Driver) requireAuthed() error {
	if d.cfg.GuestOnly {
		return domain.WrapError(domain.ErrPermissionDenied, "x.web account is locked to guest_only read-only mode")
	}
	return d.RequireAuthenticated()
}

// -----------------------------------------------------------------------------
// 1. AuthPort (Cookie / Ticket Hot-Upgrade)
// -----------------------------------------------------------------------------

func (d *Driver) StartAuth(_ context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	if d.cfg.GuestOnly {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrPermissionDenied, "x.web guest_only mode disables authentication")
	}
	method, err := provider.ResolveAuthMethod(d.Descriptor().AuthMethods, req.Method)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	sessionID := fmt.Sprintf("xweb-auth-%d", d.Now().UnixNano())
	ch := domain.AuthChallenge{
		SessionID: sessionID,
		AccountID: d.Config().AccountID,
		Method:    method,
		Kind:      domain.AuthStepKindTicket,
		Prompt:    "Submit X browser cookie (containing auth_token and ct0) or auth_token/ct0 fields",
		ExpiresAt: d.Now().Add(15 * time.Minute),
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
	if ctx == nil {
		ctx = context.Background()
	}
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	if d.cfg.GuestOnly {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrPermissionDenied, "x.web guest_only mode disables authentication")
	}
	creds := Credentials{
		Cookie:    defaultStr(sub.Fields["cookie"], sub.Secret),
		AuthToken: sub.Fields["auth_token"],
		CT0:       defaultStr(sub.Fields["ct0"], sub.Code),
		TWID:      defaultStr(sub.Fields["twid"], sub.Fields["user_id"]),
	}
	if !hasAuthTicket(creds) {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "X authentication requires auth_token and ct0 (in cookie or fields)")
	}
	explicitNorm, _ := normalizeCredentials(creds)
	prevCreds := d.tr.CredentialsSnapshot()
	prevStatus := d.Status()
	prevTier := d.SessionTier()
	prevMsg := d.Health(ctx).Message

	if err := d.tr.SetCredentials(ctx, creds); err != nil {
		return domain.AuthChallenge{}, err
	}
	me, err := d.getOwnProfile(ctx)
	if err != nil {
		_ = d.tr.SetCredentials(ctx, prevCreds)
		d.SetState(prevStatus, prevTier, prevMsg)
		return domain.AuthChallenge{}, err
	}
	norm := d.tr.CredentialsSnapshot()
	desiredTWID := explicitNorm.TWID
	if desiredTWID == "" {
		desiredTWID = extraString(me.Extras, "x.rest_id")
	}
	if desiredTWID == "" {
		desiredTWID = norm.TWID
	}
	if desiredTWID != "" && (norm.TWID != desiredTWID || !strings.Contains(norm.Cookie, "twid=")) {
		norm.TWID = desiredTWID
		_ = d.tr.SetCredentials(ctx, norm)
		norm = d.tr.CredentialsSnapshot()
	}
	patch := map[string]any{"cookie": norm.Cookie, "auth_token": norm.AuthToken, "ct0": norm.CT0}
	var clearKeys []string
	if norm.TWID != "" {
		patch["twid"] = norm.TWID
	} else {
		clearKeys = []string{"twid"}
	}
	d.persistSession(ctx, patch, clearKeys)
	d.refreshTier("authenticated")
	done := domain.AuthChallenge{
		SessionID: sub.SessionID,
		AccountID: d.Config().AccountID,
		Method:    domain.AuthMethodTicket,
		Kind:      domain.AuthStepKindCompleted,
		Prompt:    "X Web session authenticated",
	}
	return d.authMgr.CompletePreempting(done), nil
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
	d.clearMediaCache()
	_ = d.tr.ClearCredentials(ctx)
	d.persistSession(ctx, nil, []string{"cookie", "auth_token", "ct0", "twid"})
	d.refreshTier("logged out")
	return nil
}

func (d *Driver) SessionState(_ context.Context) (provider.SessionState, error) {
	c := d.tr.CredentialsSnapshot()
	patch := map[string]any{}
	if c.Cookie != "" {
		patch["cookie"] = c.Cookie
	}
	if c.AuthToken != "" {
		patch["auth_token"] = c.AuthToken
	}
	if c.CT0 != "" {
		patch["ct0"] = c.CT0
	}
	if c.TWID != "" {
		patch["twid"] = c.TWID
	}
	return provider.SessionState{
		Patch:     patch,
		ClearKeys: []string{"cookie", "auth_token", "ct0", "twid"},
	}, nil
}

// -----------------------------------------------------------------------------
// 2. EntityPort (self, user, DM conversation)
// -----------------------------------------------------------------------------

func (d *Driver) cacheEntity(e domain.Entity) {
	if e.Subject.ID == "" {
		return
	}
	d.tr.mu.Lock()
	d.tr.userCache[e.Subject.ID] = e
	if e.Handle != "" {
		d.tr.userCache[strings.ToLower(e.Handle)] = e
		d.tr.handleToID[strings.ToLower(e.Handle)] = e.Subject.ID
	}
	d.tr.mu.Unlock()
}

func (d *Driver) getUserByScreenName(ctx context.Context, handle string) (domain.Entity, error) {
	clean := normalizeHandle(handle)
	if clean == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "screen_name is required")
	}
	vars, _ := json.Marshal(map[string]any{"screen_name": clean})
	body, err := d.tr.doGraphQLGET(ctx, "UserByScreenName", string(vars), userFeaturesJSON, userFieldToggles, false)
	if err != nil {
		return domain.Entity{}, err
	}
	var resp struct {
		Data struct {
			User struct {
				Result *gqlUser `json:"result"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.Entity{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode UserByScreenName", domain.WithRetryable(true, 0))
	}
	u := resp.Data.User.Result
	if u == nil || u.RestID == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x user @%s not found", clean))
	}
	ent := u.toEntity(d.Config().AccountID, d.Now())
	d.cacheEntity(ent)
	return ent, nil
}

func (d *Driver) getUserByRestID(ctx context.Context, restID string) (domain.Entity, error) {
	id := strings.TrimSpace(restID)
	vars, _ := json.Marshal(map[string]any{"userId": id})
	body, err := d.tr.doGraphQLGET(ctx, "UserByRestId", string(vars), userFeaturesJSON, userFieldToggles, false)
	if err != nil {
		return domain.Entity{}, err
	}
	var resp struct {
		Data struct {
			User struct {
				Result *gqlUser `json:"result"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.Entity{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode UserByRestId", domain.WithRetryable(true, 0))
	}
	u := resp.Data.User.Result
	if u == nil || u.RestID == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x user %q not found", id))
	}
	ent := u.toEntity(d.Config().AccountID, d.Now())
	d.cacheEntity(ent)
	return ent, nil
}

func (d *Driver) resolveRestID(ctx context.Context, userRef string) (string, error) {
	ref := normalizeHandle(userRef)
	if ref == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "user handle or rest_id is required")
	}
	if _, isNum := parseUint64ID(ref); isNum {
		return ref, nil
	}
	d.tr.mu.RLock()
	id, ok := d.tr.handleToID[strings.ToLower(ref)]
	d.tr.mu.RUnlock()
	if ok && id != "" {
		return id, nil
	}
	ent, err := d.getUserByScreenName(ctx, ref)
	if err != nil {
		return "", err
	}
	return ent.Subject.ID, nil
}

type flexibleID string

func (f *flexibleID) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*f = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*f = flexibleID(strings.TrimSpace(s))
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(trimmed, &n); err != nil {
		return err
	}
	if _, err := strconv.ParseUint(n.String(), 10, 64); err != nil {
		*f = ""
		return nil
	}
	*f = flexibleID(n.String())
	return nil
}

var (
	reHTMLScreenName  = regexp.MustCompile(`\\?"screen_name\\?"\s*:\s*\\?"([A-Za-z0-9_]{1,32})\\?"`)
	reHTMLUserID      = regexp.MustCompile(`\\?"(?:user_id|id_str)\\?"\s*:\s*\\?"(\d{1,30})\\?"`)
	reHTMLUserIDHref  = regexp.MustCompile(`user_id=(\d{1,30})`)
	reHTMLNamePlain   = regexp.MustCompile(`"name"\s*:\s*"([^"\\]{1,128}(?:\\.[^"\\]{0,128})*)"`)
	reHTMLNameEscaped = regexp.MustCompile(`\\"name\\"\s*:\s*\\"([^"\\]{1,128}(?:\\\\.[^"\\]{0,128})*)\\"`)
)

func (d *Driver) recordSelfTWID(restID string) {
	restID = strings.TrimSpace(restID)
	if restID == "" {
		return
	}
	d.tr.mu.Lock()
	if d.tr.creds.TWID == "" {
		d.tr.creds.TWID = restID
	}
	d.tr.mu.Unlock()
}

func isFatalSelfProfileErr(err error) bool {
	return errors.Is(err, domain.ErrAuthRequired) ||
		errors.Is(err, domain.ErrRateLimited) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

func (d *Driver) finalizeSelfEntity(ctx context.Context, screenName, restID, displayName, avatarURL string, verified bool) domain.Entity {
	screenName = normalizeHandle(screenName)
	restID = strings.TrimSpace(restID)
	displayName = strings.TrimSpace(displayName)
	avatarURL = strings.TrimSpace(avatarURL)

	var enriched domain.Entity
	var enrichErr error
	if screenName != "" {
		enriched, enrichErr = d.getUserByScreenName(ctx, screenName)
	} else if restID != "" {
		enriched, enrichErr = d.getUserByRestID(ctx, restID)
	} else {
		enrichErr = errors.New("missing self identifier")
	}

	if enrichErr == nil {
		finalID := defaultStr(extraString(enriched.Extras, "x.rest_id"), defaultStr(enriched.Subject.ID, restID))
		d.recordSelfTWID(finalID)
		extras := enriched.Extras.Clone()
		if extras == nil {
			extras = domain.Extras{}
		}
		extras["x.rest_id"] = finalID
		return domain.Entity{
			Subject:   domain.SelfSubject(),
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Handle:    defaultStr(enriched.Handle, screenName),
			Name:      defaultStr(enriched.Name, defaultStr(displayName, screenName)),
			Bio:       enriched.Bio,
			AvatarURL: defaultStr(enriched.AvatarURL, avatarURL),
			Verified:  enriched.Verified || verified,
			UpdatedAt: d.Now(),
			Extras:    extras,
		}
	}

	restID = defaultStr(restID, d.tr.SelfUserID())
	d.recordSelfTWID(restID)
	return domain.Entity{
		Subject:   domain.SelfSubject(),
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Handle:    screenName,
		Name:      defaultStr(displayName, screenName),
		AvatarURL: avatarURL,
		Verified:  verified,
		UpdatedAt: d.Now(),
		Extras: domain.Extras{
			"x.rest_id": restID,
		},
	}
}

func (d *Driver) getOwnProfile(ctx context.Context) (domain.Entity, error) {
	var lastErr error
	sawEmptyAuthPayload := false

	// Strategy 1: GET /1.1/account/multi/list.json
	if ent, emptyAuth, err := d.getOwnProfileViaMultiList(ctx); err == nil && !emptyAuth {
		return ent, nil
	} else if err != nil {
		if isFatalSelfProfileErr(err) {
			return domain.Entity{}, err
		}
		lastErr = err
	} else if emptyAuth {
		sawEmptyAuthPayload = true
	}

	// Strategy 2: GraphQL Viewer
	if ent, emptyAuth, err := d.getOwnProfileViaViewer(ctx); err == nil && !emptyAuth {
		return ent, nil
	} else if err != nil {
		if isFatalSelfProfileErr(err) {
			return domain.Entity{}, err
		}
		lastErr = err
	} else if emptyAuth {
		sawEmptyAuthPayload = true
	}

	// Strategy 3: GET /1.1/account/settings.json
	if ent, err := d.getOwnProfileViaSettings(ctx); err == nil {
		return ent, nil
	} else {
		if isFatalSelfProfileErr(err) {
			return domain.Entity{}, err
		}
		lastErr = err
	}

	// Strategy 4: GET /1.1/account/verify_credentials.json?skip_status=true
	if ent, err := d.getOwnProfileViaVerifyCredentials(ctx); err == nil {
		return ent, nil
	} else {
		if isFatalSelfProfileErr(err) {
			return domain.Entity{}, err
		}
		lastErr = err
	}

	// Strategy 5: GET <webBaseURL>/settings/account (navigation headers only)
	if ent, err := d.getOwnProfileViaSettingsPage(ctx); err == nil {
		return ent, nil
	} else {
		if isFatalSelfProfileErr(err) {
			return domain.Entity{}, err
		}
		if lastErr == nil {
			lastErr = err
		}
	}

	if sawEmptyAuthPayload {
		return domain.Entity{}, domain.WrapError(domain.ErrAuthRequired, "X session cookie is not authenticated",
			domain.WithRemediation("provide valid auth_token and ct0 cookies from a logged-in x.com browser session"))
	}
	if lastErr != nil {
		return domain.Entity{}, lastErr
	}
	return domain.Entity{}, domain.WrapError(domain.ErrNotFound, "unable to resolve authenticated X profile")
}

func (d *Driver) getOwnProfileViaMultiList(ctx context.Context) (domain.Entity, bool, error) {
	body, err := d.tr.doREST(ctx, d.tr.apiBaseURL, http.MethodGet, "/1.1/account/multi/list.json", nil, nil, nil)
	if err != nil {
		return domain.Entity{}, false, err
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return domain.Entity{}, false, domain.WrapError(domain.ErrUpstreamTemporary, "empty multi/list response", domain.WithRetryable(true, 0))
	}

	if trimmed[0] == '[' {
		var legacyList []struct {
			User *struct {
				IDStr          string `json:"id_str"`
				ScreenName     string `json:"screen_name"`
				Name           string `json:"name"`
				Description    string `json:"description"`
				AvatarURL      string `json:"profile_image_url_https"`
				FollowersCount *int64 `json:"followers_count"`
				FriendsCount   int64  `json:"friends_count"`
				StatusesCount  int64  `json:"statuses_count"`
				Favourites     int64  `json:"favourites_count"`
				ListedCount    int64  `json:"listed_count"`
				Verified       bool   `json:"verified"`
			} `json:"user"`
		}
		if err := json.Unmarshal(trimmed, &legacyList); err != nil {
			return domain.Entity{}, false, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode legacy multi/list", domain.WithRetryable(true, 0))
		}
		if len(legacyList) == 0 {
			return domain.Entity{}, true, nil
		}
		for _, item := range legacyList {
			u := item.User
			if u == nil {
				continue
			}
			screenName := normalizeHandle(u.ScreenName)
			restID := strings.TrimSpace(u.IDStr)
			if screenName == "" && restID == "" {
				continue
			}
			if u.FollowersCount != nil {
				d.recordSelfTWID(restID)
				return domain.Entity{
					Subject:   domain.SelfSubject(),
					AccountID: d.Config().AccountID,
					Platform:  Platform,
					Handle:    screenName,
					Name:      defaultStr(u.Name, screenName),
					Bio:       u.Description,
					AvatarURL: u.AvatarURL,
					Verified:  u.Verified,
					UpdatedAt: d.Now(),
					Extras: domain.Extras{
						"x.rest_id":         restID,
						"x.followers_count": *u.FollowersCount,
						"x.friends_count":   u.FriendsCount,
						"x.statuses_count":  u.StatusesCount,
						"x.likes_count":     u.Favourites,
						"x.listed_count":    u.ListedCount,
					},
				}, false, nil
			}
			return d.finalizeSelfEntity(ctx, screenName, restID, u.Name, u.AvatarURL, u.Verified), false, nil
		}
		return domain.Entity{}, true, nil
	}

	var errCheck struct {
		Users  json.RawMessage `json:"users"`
		Errors []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(trimmed, &errCheck); err != nil {
		return domain.Entity{}, false, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode account/multi/list", domain.WithRetryable(true, 0))
	}
	usersRaw := bytes.TrimSpace(errCheck.Users)
	hasUsersField := len(usersRaw) > 0 && string(usersRaw) != "null"
	if len(errCheck.Errors) > 0 && !hasUsersField {
		first := errCheck.Errors[0]
		_, gqlErr := classifyGraphQLError(first.Code, first.Message, "account/multi/list", nil, d.Now().UTC(), true)
		return domain.Entity{}, false, gqlErr
	}
	if !hasUsersField {
		return domain.Entity{}, false, domain.WrapError(domain.ErrNotFound, "account/multi/list response missing users")
	}

	type multiListUser struct {
		UserID      flexibleID `json:"user_id"`
		UserIDStr   string     `json:"user_id_str"`
		IDStr       string     `json:"id_str"`
		ScreenName  string     `json:"screen_name"`
		Name        string     `json:"name"`
		AvatarURL   string     `json:"avatar_image_url"`
		IsVerified  bool       `json:"is_verified"`
		IsAuthValid *bool      `json:"is_auth_valid"`
		IsSuspended bool       `json:"is_suspended"`
	}
	var users []multiListUser
	if err := json.Unmarshal(usersRaw, &users); err != nil {
		return domain.Entity{}, false, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode multi/list users", domain.WithRetryable(true, 0))
	}
	if len(users) == 0 {
		return domain.Entity{}, true, nil
	}

	selfID := d.tr.SelfUserID()
	sawInvalidAuth := false
	var chosen *multiListUser
	for i := range users {
		u := &users[i]
		if u.IsAuthValid != nil && !*u.IsAuthValid {
			sawInvalidAuth = true
			continue
		}
		uid := defaultStr(strings.TrimSpace(u.UserIDStr), defaultStr(strings.TrimSpace(u.IDStr), string(u.UserID)))
		if chosen == nil {
			chosen = u
		}
		if selfID != "" && uid == selfID {
			chosen = u
			break
		}
	}
	if chosen == nil {
		if sawInvalidAuth {
			return domain.Entity{}, false, domain.WrapError(domain.ErrAuthRequired, "X session cookie is not authenticated (multi/list is_auth_valid=false)",
				domain.WithRemediation("submit fresh auth_token and ct0 cookies via SubmitAuth"))
		}
		return domain.Entity{}, true, nil
	}
	if chosen.IsSuspended {
		return domain.Entity{}, false, domain.WrapError(domain.ErrAuthRequired, "X account is suspended",
			domain.WithRemediation("verify account status on x.com"))
	}
	restID := defaultStr(strings.TrimSpace(chosen.UserIDStr), defaultStr(strings.TrimSpace(chosen.IDStr), string(chosen.UserID)))
	screenName := normalizeHandle(chosen.ScreenName)
	if screenName == "" && restID == "" {
		return domain.Entity{}, true, nil
	}
	return d.finalizeSelfEntity(ctx, screenName, restID, chosen.Name, chosen.AvatarURL, chosen.IsVerified), false, nil
}

func (d *Driver) getOwnProfileViaViewer(ctx context.Context) (domain.Entity, bool, error) {
	body, err := d.tr.doGraphQLGET(ctx, "Viewer", "{}", viewerFeaturesJSON, viewerFieldToggles, true)
	if err != nil {
		return domain.Entity{}, false, err
	}
	var resp struct {
		Data struct {
			Viewer struct {
				UserResults struct {
					Result *gqlUser `json:"result"`
				} `json:"user_results"`
			} `json:"viewer"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.Entity{}, false, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode Viewer", domain.WithRetryable(true, 0))
	}
	u := resp.Data.Viewer.UserResults.Result
	if u == nil {
		return domain.Entity{}, true, nil
	}
	ent := u.toEntity(d.Config().AccountID, d.Now())
	if ent.Subject.ID == "" && ent.Handle == "" {
		return domain.Entity{}, true, nil
	}
	d.cacheEntity(ent)
	restID := defaultStr(extraString(ent.Extras, "x.rest_id"), ent.Subject.ID)
	d.recordSelfTWID(restID)
	extras := ent.Extras.Clone()
	if extras == nil {
		extras = domain.Extras{}
	}
	extras["x.rest_id"] = restID
	ent.Subject = domain.SelfSubject()
	ent.Extras = extras
	return ent, false, nil
}

func (d *Driver) getOwnProfileViaSettings(ctx context.Context) (domain.Entity, error) {
	body, err := d.tr.doREST(ctx, d.tr.apiBaseURL, http.MethodGet, "/1.1/account/settings.json", nil, nil, nil)
	if err != nil {
		return domain.Entity{}, err
	}
	var settings struct {
		ScreenName string `json:"screen_name"`
	}
	if err := json.Unmarshal(body, &settings); err != nil {
		return domain.Entity{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode account/settings", domain.WithRetryable(true, 0))
	}
	screenName := normalizeHandle(settings.ScreenName)
	if screenName == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrNotFound, "account/settings missing screen_name")
	}
	return d.finalizeSelfEntity(ctx, screenName, d.tr.SelfUserID(), screenName, "", false), nil
}

func (d *Driver) getOwnProfileViaVerifyCredentials(ctx context.Context) (domain.Entity, error) {
	body, err := d.tr.doREST(ctx, d.tr.apiBaseURL, http.MethodGet, "/1.1/account/verify_credentials.json", url.Values{"skip_status": {"true"}}, nil, nil)
	if err != nil {
		return domain.Entity{}, err
	}
	var resp struct {
		IDStr          string `json:"id_str"`
		ScreenName     string `json:"screen_name"`
		Name           string `json:"name"`
		Description    string `json:"description"`
		AvatarURL      string `json:"profile_image_url_https"`
		FollowersCount int64  `json:"followers_count"`
		FriendsCount   int64  `json:"friends_count"`
		StatusesCount  int64  `json:"statuses_count"`
		Favourites     int64  `json:"favourites_count"`
		ListedCount    int64  `json:"listed_count"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.Entity{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode verify_credentials", domain.WithRetryable(true, 0))
	}
	d.recordSelfTWID(resp.IDStr)
	return domain.Entity{
		Subject:   domain.SelfSubject(),
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Handle:    resp.ScreenName,
		Name:      resp.Name,
		Bio:       resp.Description,
		AvatarURL: resp.AvatarURL,
		UpdatedAt: d.Now(),
		Extras: domain.Extras{
			"x.rest_id":         resp.IDStr,
			"x.followers_count": resp.FollowersCount,
			"x.friends_count":   resp.FriendsCount,
			"x.statuses_count":  resp.StatusesCount,
			"x.likes_count":     resp.Favourites,
			"x.listed_count":    resp.ListedCount,
		},
	}, nil
}

func (d *Driver) getOwnProfileViaSettingsPage(ctx context.Context) (domain.Entity, error) {
	body, err := d.tr.doWebPageGET(ctx, "/settings/account")
	if err != nil {
		return domain.Entity{}, err
	}
	html := string(body)
	var screenName string
	if m := reHTMLScreenName.FindStringSubmatch(html); len(m) > 1 {
		screenName = normalizeHandle(m[1])
	}
	if screenName == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrNotFound, "settings/account HTML missing screen_name")
	}
	var restID string
	if m := reHTMLUserID.FindStringSubmatch(html); len(m) > 1 {
		restID = m[1]
	} else if m := reHTMLUserIDHref.FindStringSubmatch(html); len(m) > 1 {
		restID = m[1]
	} else {
		restID = d.tr.SelfUserID()
	}
	var displayName string
	if m := reHTMLNameEscaped.FindStringSubmatch(html); len(m) > 1 {
		raw := strings.ReplaceAll(strings.ReplaceAll(m[1], `\"`, `"`), `\\`, `\`)
		displayName = strings.TrimSpace(raw)
	} else if m := reHTMLNamePlain.FindStringSubmatch(html); len(m) > 1 {
		raw := strings.ReplaceAll(strings.ReplaceAll(m[1], `\"`, `"`), `\\`, `\`)
		displayName = strings.TrimSpace(raw)
	}
	return d.finalizeSelfEntity(ctx, screenName, restID, displayName, "", false), nil
}

func (d *Driver) ensureSelfUserID(ctx context.Context) (string, error) {
	if id := d.tr.SelfUserID(); id != "" {
		return id, nil
	}
	ent, err := d.getOwnProfile(ctx)
	if err != nil {
		return "", err
	}
	id, _ := ent.Extras.GetString("x.rest_id")
	if id == "" {
		return "", domain.WrapError(domain.ErrAuthRequired, "unable to resolve authenticated X user ID")
	}
	return id, nil
}

func (d *Driver) listDMConversations(ctx context.Context) ([]domain.Entity, error) {
	body, err := d.tr.doREST(ctx, d.tr.apiBaseURL, http.MethodGet, "/1.1/dm/inbox_initial_state.json", url.Values{"include_profile_interstitial_type": {"1"}}, nil, nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		InboxInitialState struct {
			Conversations map[string]struct {
				ConversationID string `json:"conversation_id"`
				Type           string `json:"type"`
				Name           string `json:"name"`
				SortTimestamp  string `json:"sort_timestamp"`
			} `json:"conversations"`
		} `json:"inbox_initial_state"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode dm inbox", domain.WithRetryable(true, 0))
	}
	out := make([]domain.Entity, 0, len(resp.InboxInitialState.Conversations))
	for cid, conv := range resp.InboxInitialState.Conversations {
		id := defaultStr(conv.ConversationID, cid)
		var lastAct time.Time
		if ms, err := strconv.ParseInt(conv.SortTimestamp, 10, 64); err == nil && ms > 0 {
			lastAct = time.UnixMilli(ms).UTC()
		}
		out = append(out, domain.Entity{
			Subject:      domain.ConversationSubject(id),
			AccountID:    d.Config().AccountID,
			Platform:     Platform,
			Name:         defaultStr(conv.Name, id),
			Conversation: &domain.ConversationFacet{LastActivityAt: lastAct},
		})
	}
	slices.SortFunc(out, func(a, b domain.Entity) int { return strings.Compare(a.Subject.ID, b.Subject.ID) })
	return out, nil
}

func (d *Driver) GetEntity(ctx context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	switch req.Subject.Kind {
	case domain.SubjectSelf:
		if err := d.requireAuthed(); err != nil {
			return domain.Entity{}, err
		}
		return d.getOwnProfile(ctx)
	case domain.SubjectConversation:
		if err := d.requireAuthed(); err != nil {
			return domain.Entity{}, err
		}
		if strings.TrimSpace(req.Subject.ID) == "" {
			return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "conversation id is required")
		}
		convs, err := d.listDMConversations(ctx)
		if err != nil {
			return domain.Entity{}, err
		}
		for _, c := range convs {
			if c.Subject.ID == req.Subject.ID {
				return c, nil
			}
		}
		return domain.Entity{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("conversation %q not found", req.Subject.ID))
	case domain.SubjectUser:
		if err := d.requireReadable(); err != nil {
			return domain.Entity{}, err
		}
		if _, isNum := parseUint64ID(req.Subject.ID); isNum {
			return d.getUserByRestID(ctx, req.Subject.ID)
		}
		return d.getUserByScreenName(ctx, req.Subject.ID)
	default:
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Subject.Kind))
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
	case domain.SubjectConversation:
		if err := d.requireAuthed(); err != nil {
			return provider.ListEntitiesResult{}, err
		}
		out, err := d.listDMConversations(ctx)
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		if req.PageSize > 0 && int(req.PageSize) < len(out) {
			out = out[:req.PageSize]
		}
		return provider.ListEntitiesResult{Entities: out}, nil
	case domain.SubjectUser, domain.SubjectUnspecified:
		if err := d.requireReadable(); err != nil {
			return provider.ListEntitiesResult{}, err
		}
		if strings.TrimSpace(req.Query) != "" && d.tr.HasAuthTicket() {
			varsMap := map[string]any{"rawQuery": req.Query, "count": int(maxInt32(req.PageSize, 20)), "product": "People"}
			if tok := strings.TrimSpace(req.PageToken); tok != "" {
				varsMap["cursor"] = tok
			}
			vars, _ := json.Marshal(varsMap)
			body, err := d.tr.doGraphQLGET(ctx, "SearchTimeline", string(vars), feedFeaturesJSON, "", true)
			if err != nil {
				return provider.ListEntitiesResult{}, err
			}
			users := d.tr.parseUserResults(body, d.Config().AccountID)
			for _, u := range users {
				d.cacheEntity(u)
			}
			return provider.ListEntitiesResult{Entities: users, NextPageToken: guardCursor(extractBottomCursor(body), req.PageToken, len(users))}, nil
		}
		if strings.TrimSpace(req.Query) != "" {
			ent, err := d.getUserByScreenName(ctx, req.Query)
			if err != nil {
				return provider.ListEntitiesResult{}, err
			}
			return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
		}
		d.tr.mu.RLock()
		seen := make(map[string]struct{})
		var out []domain.Entity
		for _, e := range d.tr.userCache {
			if _, ok := seen[e.Subject.ID]; ok {
				continue
			}
			seen[e.Subject.ID] = struct{}{}
			out = append(out, e)
		}
		d.tr.mu.RUnlock()
		slices.SortFunc(out, func(a, b domain.Entity) int { return strings.Compare(a.Handle, b.Handle) })
		if req.PageSize > 0 && int(req.PageSize) < len(out) {
			out = out[:req.PageSize]
		}
		return provider.ListEntitiesResult{Entities: out}, nil
	default:
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Kind))
	}
}

func (d *Driver) resolveMediaBytes(ctx context.Context, ref domain.MediaRef) ([]byte, error) {
	if len(ref.InlineBytes) > 0 {
		return ref.InlineBytes, nil
	}
	if ref.ProviderMediaID != "" {
		if b, ok := d.cachedMediaBytes(ref.ProviderMediaID); ok {
			return b, nil
		}
	}
	if mid := extraString(ref.Extras, "x.media_id"); mid != "" {
		if b, ok := d.cachedMediaBytes(mid); ok {
			return b, nil
		}
	}
	if ref.BlobSHA256 != "" && d.Host().OpenMedia != nil {
		rc, _, err := d.Host().OpenMedia(ctx, ref)
		if err != nil {
			return nil, domain.NormalizeError(err)
		}
		defer func() { _ = rc.Close() }()
		return providerkit.ReadBounded(rc, maxMediaBytes)
	}
	if ref.RemoteURL != "" {
		data, _, err := providerkit.FetchSafeURL(ctx, d.safeMediaClient(), ref.RemoteURL, maxMediaBytes)
		if err != nil {
			return nil, err
		}
		return data, nil
	}
	return nil, domain.WrapError(domain.ErrInvalidArgument, "avatar media bytes unavailable")
}

func (d *Driver) UpdateEntity(ctx context.Context, req provider.UpdateEntityRequest) (domain.Entity, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind != domain.SubjectSelf {
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "x.web only supports updating self profile")
	}
	var avatarBody []byte
	if req.Avatar != nil {
		rawAvatar, err := d.resolveMediaBytes(ctx, *req.Avatar)
		if err != nil {
			return domain.Entity{}, err
		}
		avatarBody, err = d.tr.doREST(ctx, d.tr.apiBaseURL, http.MethodPost, "/1.1/account/update_profile_image.json", nil, url.Values{"image": {base64.StdEncoding.EncodeToString(rawAvatar)}}, nil)
		if err != nil {
			return domain.Entity{}, err
		}
	}
	form := url.Values{}
	if req.DisplayName != nil {
		form.Set("name", *req.DisplayName)
	}
	if req.Bio != nil {
		form.Set("description", *req.Bio)
	}
	if req.City != nil {
		form.Set("location", *req.City)
	}
	var body []byte
	if len(form) == 0 {
		if len(avatarBody) == 0 {
			return d.getOwnProfile(ctx)
		}
		body = avatarBody
	} else {
		var err error
		body, err = d.tr.doREST(ctx, d.tr.apiBaseURL, http.MethodPost, "/1.1/account/update_profile.json", nil, form, nil)
		if err != nil {
			return domain.Entity{}, err
		}
	}
	var resp struct {
		IDStr       string `json:"id_str"`
		ScreenName  string `json:"screen_name"`
		Name        string `json:"name"`
		Description string `json:"description"`
		AvatarURL   string `json:"profile_image_url_https"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.Entity{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode update_profile", domain.WithRetryable(true, 0))
	}
	return domain.Entity{
		Subject:   domain.SelfSubject(),
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Handle:    resp.ScreenName,
		Name:      resp.Name,
		Bio:       resp.Description,
		AvatarURL: resp.AvatarURL,
		UpdatedAt: d.Now(),
		Extras:    domain.Extras{"x.rest_id": resp.IDStr},
	}, nil
}

// -----------------------------------------------------------------------------
// 3. RelationPort
// -----------------------------------------------------------------------------

func (d *Driver) ListRelations(ctx context.Context, req provider.ListRelationsRequest) (provider.ListRelationsResult, error) {
	if err := d.requireAuthed(); err != nil {
		return provider.ListRelationsResult{}, err
	}
	kind := req.Kind
	op := "Following"
	switch kind {
	case domain.RelationKindFollower:
		op = "Followers"
	case domain.RelationKindFollowing, "":
		kind = domain.RelationKindFollowing
		op = "Following"
	default:
		return provider.ListRelationsResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported relation kind: "+string(req.Kind))
	}
	restID, err := d.ensureSelfUserID(ctx)
	if err != nil {
		return provider.ListRelationsResult{}, err
	}
	varsMap := map[string]any{"userId": restID, "count": int(maxInt32(req.PageSize, 20)), "includePromotedContent": false}
	if tok := strings.TrimSpace(req.PageToken); tok != "" {
		varsMap["cursor"] = tok
	}
	vars, _ := json.Marshal(varsMap)
	body, err := d.tr.doGraphQLGET(ctx, op, string(vars), feedFeaturesJSON, "", true)
	if err != nil {
		return provider.ListRelationsResult{}, err
	}
	users := d.tr.parseUserResults(body, d.Config().AccountID)
	edges := make([]domain.RelationEdge, 0, len(users))
	for _, u := range users {
		d.cacheEntity(u)
		uc := u
		edges = append(edges, domain.RelationEdge{
			EdgeID:    u.Subject.ID,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Kind:      kind,
			Target:    u.Subject,
			State:     "active",
			Entity:    &uc,
			UpdatedAt: d.Now(),
		})
	}
	return provider.ListRelationsResult{Edges: edges, NextPageToken: guardCursor(extractBottomCursor(body), req.PageToken, len(edges))}, nil
}

func (d *Driver) ActRelation(ctx context.Context, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	if err := d.requireAuthed(); err != nil {
		return provider.ActRelationResult{}, err
	}
	restID, err := d.resolveRestID(ctx, req.Target.ID)
	if err != nil {
		return provider.ActRelationResult{}, err
	}
	var path string
	switch req.Action {
	case domain.RelationActionFollow:
		path = "/1.1/friendships/create.json"
	case domain.RelationActionUnfollow:
		path = "/1.1/friendships/destroy.json"
	default:
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported relation action: "+string(req.Action))
	}
	if _, err := d.tr.doREST(ctx, d.tr.apiBaseURL, http.MethodPost, path, nil, url.Values{"user_id": {restID}}, nil); err != nil {
		return provider.ActRelationResult{}, err
	}
	return provider.ActRelationResult{Handled: true}, nil
}

// -----------------------------------------------------------------------------
// 4. MessagingPort (Direct Messages)
// -----------------------------------------------------------------------------

func (d *Driver) resolveDMConversationID(ctx context.Context, targetID string) (string, error) {
	convID := strings.TrimSpace(targetID)
	if convID == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "target id is required")
	}
	if strings.Contains(convID, "-") {
		return convID, nil
	}
	peerID, err := d.resolveRestID(ctx, convID)
	if err != nil {
		return "", err
	}
	selfID, err := d.ensureSelfUserID(ctx)
	if err != nil {
		return "", err
	}
	a, okA := parseUint64ID(selfID)
	b, okB := parseUint64ID(peerID)
	if okA && okB {
		if a > b {
			a, b = b, a
		}
		return strconv.FormatUint(a, 10) + "-" + strconv.FormatUint(b, 10), nil
	}
	return selfID + "-" + peerID, nil
}

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.Message{}, err
	}
	convID, err := d.resolveDMConversationID(ctx, req.Target.ID)
	if err != nil {
		return domain.Message{}, err
	}
	payload := map[string]any{
		"conversation_id": convID,
		"request_id":      fmt.Sprintf("dm-%d", d.Now().UnixNano()),
		"text":            req.Text,
		"cards_platform":  "Web-12",
		"include_cards":   1,
	}
	if strings.TrimSpace(req.ReplyToMessageID) != "" {
		payload["reply_to_dm_id"] = strings.TrimSpace(req.ReplyToMessageID)
	}
	if len(req.Media) > 0 {
		m := req.Media[0]
		mid := m.ProviderMediaID
		if mid == "" {
			mid = extraString(m.Extras, "x.media_id")
		}
		if mid == "" && len(m.InlineBytes) > 0 {
			up, err := d.uploadMediaBytes(ctx, m.Filename, m.MimeType, m.InlineBytes, "")
			if err != nil {
				return domain.Message{}, err
			}
			mid = up.ProviderMediaID
		}
		if mid != "" {
			payload["media_id"] = mid
		}
	}
	body, err := d.tr.doREST(ctx, d.tr.apiBaseURL, http.MethodPost, "/1.1/dm/new2.json", nil, nil, payload)
	if err != nil {
		return domain.Message{}, err
	}
	var resp struct {
		Entries []struct {
			Message struct {
				ID          string `json:"id"`
				Time        string `json:"time"`
				MessageData struct {
					SenderID string `json:"sender_id"`
				} `json:"message_data"`
			} `json:"message"`
		} `json:"entries"`
	}
	_ = json.Unmarshal(body, &resp)
	msgID := "dm-" + strconv.FormatInt(d.Now().UnixNano(), 10)
	senderID := d.tr.SelfUserID()
	ts := d.Now()
	if len(resp.Entries) > 0 && resp.Entries[0].Message.ID != "" {
		msgID = resp.Entries[0].Message.ID
		if resp.Entries[0].Message.MessageData.SenderID != "" {
			senderID = resp.Entries[0].Message.MessageData.SenderID
		}
		if ms, err := strconv.ParseInt(resp.Entries[0].Message.Time, 10, 64); err == nil && ms > 0 {
			ts = time.UnixMilli(ms).UTC()
		}
	}
	return domain.Message{
		Subject:          domain.MessageSubject(convID, msgID),
		MessageID:        msgID,
		AccountID:        d.Config().AccountID,
		Platform:         Platform,
		Target:           domain.ConversationSubject(convID),
		SenderID:         senderID,
		Kind:             domain.MessageKindText,
		Text:             req.Text,
		ReplyToMessageID: req.ReplyToMessageID,
		IsOutgoing:       true,
		Timestamp:        ts,
	}, nil
}

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.requireAuthed(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	convID, err := d.resolveDMConversationID(ctx, req.Target.ID)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	q := url.Values{}
	if tok := strings.TrimSpace(req.PageToken); tok != "" {
		q.Set("max_id", tok)
	}
	body, err := d.tr.doREST(ctx, d.tr.apiBaseURL, http.MethodGet, fmt.Sprintf("/1.1/dm/conversation/%s.json", url.PathEscape(convID)), q, nil, nil)
	if err != nil {
		return provider.ListMessagesResult{}, err
	}
	var resp struct {
		ConversationTimeline struct {
			Status     string `json:"status"`
			MinEntryID string `json:"min_entry_id"`
			Entries    []struct {
				Message struct {
					ID             string `json:"id"`
					ConversationID string `json:"conversation_id"`
					Time           string `json:"time"`
					MessageData    struct {
						Text     string `json:"text"`
						SenderID string `json:"sender_id"`
					} `json:"message_data"`
				} `json:"message"`
			} `json:"entries"`
		} `json:"conversation_timeline"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return provider.ListMessagesResult{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode dm conversation", domain.WithRetryable(true, 0))
	}
	selfID := d.tr.SelfUserID()
	var out []domain.Message
	for _, entry := range resp.ConversationTimeline.Entries {
		m := entry.Message
		if m.ID == "" {
			continue
		}
		ts := d.Now()
		if ms, err := strconv.ParseInt(m.Time, 10, 64); err == nil && ms > 0 {
			ts = time.UnixMilli(ms).UTC()
		}
		cid := defaultStr(m.ConversationID, convID)
		out = append(out, domain.Message{
			Subject:    domain.MessageSubject(cid, m.ID),
			MessageID:  m.ID,
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			Target:     domain.ConversationSubject(cid),
			SenderID:   m.MessageData.SenderID,
			Kind:       domain.MessageKindText,
			Text:       m.MessageData.Text,
			IsOutgoing: selfID != "" && m.MessageData.SenderID == selfID,
			Timestamp:  ts,
		})
	}
	if req.PageSize > 0 && int(req.PageSize) < len(out) {
		out = out[:req.PageSize]
	}
	next := strings.TrimSpace(resp.ConversationTimeline.MinEntryID)
	if len(out) == 0 || strings.EqualFold(resp.ConversationTimeline.Status, "AT_END") || next == strings.TrimSpace(req.PageToken) {
		next = ""
	}
	return provider.ListMessagesResult{Messages: out, NextPageToken: next}, nil
}

func (d *Driver) SetConversationState(ctx context.Context, req provider.SetConversationStateRequest) error {
	if err := d.requireAuthed(); err != nil {
		return err
	}
	convID, err := d.resolveDMConversationID(ctx, req.Target.ID)
	if err != nil {
		return err
	}
	form := url.Values{"conversation_id": {convID}, "last_read_event_id": {req.UpToMessageID}}
	_, err = d.tr.doREST(ctx, d.tr.apiBaseURL, http.MethodPost, fmt.Sprintf("/1.1/dm/conversation/%s/mark_read.json", url.PathEscape(convID)), nil, form, nil)
	return err
}

// -----------------------------------------------------------------------------
// 5. ContentPort
// -----------------------------------------------------------------------------

func (d *Driver) fetchTweetDetailRaw(ctx context.Context, tweetID, cursor string) ([]byte, error) {
	id := strings.TrimSpace(tweetID)
	if id == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "tweet_id is required")
	}
	varsMap := map[string]any{
		"focalTweetId":                           id,
		"with_rux_injections":                    false,
		"includePromotedContent":                 false,
		"withCommunity":                          true,
		"withQuickPromoteEligibilityTweetFields": false,
		"withBirdwatchNotes":                     true,
		"withVoice":                              true,
	}
	if tok := strings.TrimSpace(cursor); tok != "" {
		varsMap["cursor"] = tok
	}
	vars, _ := json.Marshal(varsMap)
	return d.tr.doGraphQLGET(ctx, "TweetDetail", string(vars), feedFeaturesJSON, feedFieldToggles, false)
}

func (d *Driver) GetContent(ctx context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.requireReadable(); err != nil {
		return domain.Publication{}, err
	}
	body, err := d.fetchTweetDetailRaw(ctx, req.Subject.ID, "")
	if err != nil {
		return domain.Publication{}, err
	}
	for _, it := range d.tr.parseTimelineResponse(body, d.Config().AccountID) {
		if it.PublicationID == req.Subject.ID {
			return it, nil
		}
	}
	return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x tweet %q not found", req.Subject.ID))
}

func (d *Driver) ListContent(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListContentResult{}, err
	}
	if strings.TrimSpace(req.Query) != "" {
		varsMap := map[string]any{"rawQuery": req.Query, "count": int(maxInt32(req.PageSize, 20)), "product": defaultStr(extraString(req.Extras, "x.search_product"), "Latest")}
		if tok := strings.TrimSpace(req.PageToken); tok != "" {
			varsMap["cursor"] = tok
		}
		vars, _ := json.Marshal(varsMap)
		body, err := d.tr.doGraphQLGET(ctx, "SearchTimeline", string(vars), feedFeaturesJSON, feedFieldToggles, false)
		if err != nil {
			return provider.ListContentResult{}, err
		}
		items := d.tr.parseTimelineResponse(body, d.Config().AccountID)
		return provider.ListContentResult{Items: items, NextPageToken: guardCursor(extractBottomCursor(body), req.PageToken, len(items))}, nil
	}
	if listID := extraString(req.Extras, "x.list_id"); listID != "" {
		varsMap := map[string]any{"listId": listID, "count": int(maxInt32(req.PageSize, 20))}
		if tok := strings.TrimSpace(req.PageToken); tok != "" {
			varsMap["cursor"] = tok
		}
		vars, _ := json.Marshal(varsMap)
		body, err := d.tr.doGraphQLGET(ctx, "ListLatestTweetsTimeline", string(vars), feedFeaturesJSON, feedFieldToggles, true)
		if err != nil {
			return provider.ListContentResult{}, err
		}
		items := d.tr.parseTimelineResponse(body, d.Config().AccountID)
		return provider.ListContentResult{Items: items, NextPageToken: guardCursor(extractBottomCursor(body), req.PageToken, len(items))}, nil
	}
	if req.Target.Kind == domain.SubjectUser && req.Target.ID != "" {
		restID, err := d.resolveRestID(ctx, req.Target.ID)
		if err != nil {
			return provider.ListContentResult{}, err
		}
		if strings.EqualFold(req.FeedKind, "likes") {
			varsMap := map[string]any{"userId": restID, "count": int(maxInt32(req.PageSize, 20)), "includePromotedContent": false}
			if tok := strings.TrimSpace(req.PageToken); tok != "" {
				varsMap["cursor"] = tok
			}
			vars, _ := json.Marshal(varsMap)
			body, err := d.tr.doGraphQLGET(ctx, "Likes", string(vars), feedFeaturesJSON, feedFieldToggles, true)
			if err != nil {
				return provider.ListContentResult{}, err
			}
			items := d.tr.parseTimelineResponse(body, d.Config().AccountID)
			return provider.ListContentResult{Items: items, NextPageToken: guardCursor(extractBottomCursor(body), req.PageToken, len(items))}, nil
		}
		varsMap := map[string]any{"userId": restID, "count": int(maxInt32(req.PageSize, 20)), "includePromotedContent": false, "withQuickPromoteEligibilityTweetFields": false, "withVoice": true, "withV2Timeline": true}
		if tok := strings.TrimSpace(req.PageToken); tok != "" {
			varsMap["cursor"] = tok
		}
		vars, _ := json.Marshal(varsMap)
		mode := strings.ToLower(defaultStr(req.FeedKind, d.cfg.FeedMode))
		if mode == "highlights" {
			body, err := d.tr.doGraphQLGET(ctx, "UserOriginalsTimeline", string(vars), feedFeaturesJSON, feedFieldToggles, false)
			if err != nil {
				return provider.ListContentResult{}, err
			}
			rawItems := d.tr.parseTimelineResponse(body, d.Config().AccountID)
			return provider.ListContentResult{Items: filterAuthorTweets(filterRetweets(rawItems), restID), NextPageToken: guardCursor(extractBottomCursor(body), req.PageToken, len(rawItems))}, nil
		}
		body, err := d.tr.doGraphQLGET(ctx, "UserTweets", string(vars), feedFeaturesJSON, feedFieldToggles, false)
		if err != nil {
			if mode != "all" && errors.Is(err, domain.ErrRateLimited) && strings.TrimSpace(req.PageToken) == "" {
				if fbBody, fbErr := d.tr.doGraphQLGET(ctx, "UserOriginalsTimeline", string(vars), feedFeaturesJSON, feedFieldToggles, false); fbErr == nil {
					rawItems := d.tr.parseTimelineResponse(fbBody, d.Config().AccountID)
					return provider.ListContentResult{Items: filterAuthorTweets(filterRetweets(rawItems), restID), NextPageToken: guardCursor(extractBottomCursor(fbBody), req.PageToken, len(rawItems))}, nil
				}
			}
			return provider.ListContentResult{}, err
		}
		rawItems := d.tr.parseTimelineResponse(body, d.Config().AccountID)
		items := filterAuthorTweets(rawItems, restID)
		if mode != "all" {
			items = filterRetweets(items)
		}
		return provider.ListContentResult{Items: items, NextPageToken: guardCursor(extractBottomCursor(body), req.PageToken, len(rawItems))}, nil
	}
	// Home timeline (authenticated) or guest fallback on Search/empty
	if d.tr.HasAuthTicket() {
		op := "HomeTimeline"
		if strings.EqualFold(req.FeedKind, "following") {
			op = "HomeLatestTimeline"
		}
		varsMap := map[string]any{"count": int(maxInt32(req.PageSize, 20)), "includePromotedContent": false, "latestControlAvailable": true}
		if tok := strings.TrimSpace(req.PageToken); tok != "" {
			varsMap["cursor"] = tok
		}
		vars, _ := json.Marshal(varsMap)
		body, err := d.tr.doGraphQLGET(ctx, op, string(vars), feedFeaturesJSON, feedFieldToggles, true)
		if err != nil {
			return provider.ListContentResult{}, err
		}
		items := d.tr.parseTimelineResponse(body, d.Config().AccountID)
		return provider.ListContentResult{Items: items, NextPageToken: guardCursor(extractBottomCursor(body), req.PageToken, len(items))}, nil
	}
	vars, _ := json.Marshal(map[string]any{"rawQuery": defaultStr(req.Target.ID, "home"), "count": int(maxInt32(req.PageSize, 20)), "product": "Latest"})
	body, err := d.tr.doGraphQLGET(ctx, "SearchTimeline", string(vars), feedFeaturesJSON, feedFieldToggles, false)
	if err != nil {
		return provider.ListContentResult{}, err
	}
	items := d.tr.parseTimelineResponse(body, d.Config().AccountID)
	return provider.ListContentResult{Items: items, NextPageToken: guardCursor(extractBottomCursor(body), req.PageToken, len(items))}, nil
}

func (d *Driver) createSingleTweet(ctx context.Context, text string, mediaIDs []string, replyToID, quoteID, replySettings string) (domain.Publication, error) {
	vars := map[string]any{"tweet_text": text, "dark_request": false, "semantic_annotation_ids": []any{}}
	if len(mediaIDs) > 0 {
		entities := make([]map[string]any, 0, len(mediaIDs))
		for _, mid := range mediaIDs {
			entities = append(entities, map[string]any{"media_id": mid, "tagged_users": []string{}})
		}
		vars["media"] = map[string]any{"media_entities": entities, "possibly_sensitive": false}
	}
	if replyToID != "" {
		vars["reply"] = map[string]any{"in_reply_to_tweet_id": replyToID, "exclude_reply_user_ids": []string{}}
	}
	if quoteID != "" {
		vars["attachment_url"] = fmt.Sprintf("%s/i/status/%s", d.tr.webBaseURL, quoteID)
	}
	if replySettings != "" && replySettings != "everyone" {
		vars["conversation_control"] = map[string]any{"mode": replySettings}
	}
	op, features := "CreateTweet", feedFeaturesJSON
	if utf8.RuneCountInString(text) > 280 {
		op, features = "CreateNoteTweet", noteFeaturesJSON
	}
	body, err := d.tr.doGraphQLPOST(ctx, op, vars, features)
	if err != nil {
		return domain.Publication{}, err
	}
	if pubs := d.tr.parseTimelineResponse(body, d.Config().AccountID); len(pubs) > 0 {
		return pubs[0], nil
	}
	if id := extractCreatedTweetID(body); id != "" {
		return domain.Publication{
			Subject:       domain.PublicationSubject(id, ""),
			PublicationID: id,
			AccountID:     d.Config().AccountID,
			RemoteID:      id,
			RemoteURL:     fmt.Sprintf("%s/i/status/%s", d.tr.webBaseURL, id),
			Platform:      Platform,
			Kind:          domain.ContentKindPost,
			Status:        domain.PublishStatusPublished,
			Body:          text,
			PublishedAt:   d.Now(),
			CreatedAt:     d.Now(),
			UpdatedAt:     d.Now(),
		}, nil
	}
	return domain.Publication{}, domain.WrapError(domain.ErrUpstreamTemporary, "x "+op+" returned no tweet id", domain.WithRetryable(true, 0))
}

func (d *Driver) resolveTweetMediaIDs(ctx context.Context, media []domain.MediaRef, alts []string) ([]string, error) {
	mediaIDs := make([]string, 0, len(media))
	for i, m := range media {
		alt := ""
		if i < len(alts) {
			alt = strings.TrimSpace(alts[i])
		}
		if m.ProviderMediaID != "" {
			if alt != "" {
				_, _ = d.tr.doREST(ctx, d.tr.uploadBaseURL, http.MethodPost, "/1.1/media/metadata/create.json", nil, nil, map[string]any{
					"media_id": m.ProviderMediaID,
					"alt_text": map[string]string{"text": alt},
				})
			}
			mediaIDs = append(mediaIDs, m.ProviderMediaID)
			continue
		}
		if mid := extraString(m.Extras, "x.media_id"); mid != "" {
			if alt != "" {
				_, _ = d.tr.doREST(ctx, d.tr.uploadBaseURL, http.MethodPost, "/1.1/media/metadata/create.json", nil, nil, map[string]any{
					"media_id": mid,
					"alt_text": map[string]string{"text": alt},
				})
			}
			mediaIDs = append(mediaIDs, mid)
			continue
		}
		if len(m.InlineBytes) > 0 {
			up, err := d.uploadMediaBytes(ctx, m.Filename, m.MimeType, m.InlineBytes, alt)
			if err != nil {
				return nil, err
			}
			if up.ProviderMediaID != "" {
				mediaIDs = append(mediaIDs, up.ProviderMediaID)
			}
		} else if _, isNum := parseUint64ID(m.RemoteURL); isNum {
			mediaIDs = append(mediaIDs, strings.TrimSpace(m.RemoteURL))
		}
	}
	return mediaIDs, nil
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.Publication{}, err
	}
	alts := extraStringSlice(req.Extras, "x.media_alt_texts")
	mediaIDs, err := d.resolveTweetMediaIDs(ctx, req.Media, alts)
	if err != nil {
		return domain.Publication{}, err
	}
	if !req.ScheduledAt.IsZero() {
		vars := map[string]any{
			"post_tweet_request": map[string]any{
				"auto_populate_reply_metadata": false,
				"status":                       req.Body,
				"exclude_reply_user_ids":       []string{},
				"media_ids":                    mediaIDs,
			},
			"execute_at": req.ScheduledAt.UTC().Unix(),
		}
		body, err := d.tr.doGraphQLPOST(ctx, "CreateScheduledTweet", vars, "")
		if err != nil {
			return domain.Publication{}, err
		}
		id := defaultStr(extractCreatedTweetID(body), fmt.Sprintf("%d", d.Now().UnixNano()))
		if !strings.HasPrefix(id, "sched-") {
			id = "sched-" + id
		}
		return domain.Publication{
			Subject:       domain.PublicationSubject(id, ""),
			PublicationID: id,
			AccountID:     d.Config().AccountID,
			RemoteID:      id,
			Platform:      Platform,
			Kind:          req.Kind,
			Status:        domain.PublishStatusScheduled,
			Body:          req.Body,
			Media:         req.Media,
			ScheduledAt:   req.ScheduledAt.UTC(),
			CreatedAt:     d.Now(),
			UpdatedAt:     d.Now(),
			Extras:        domain.Extras{"x.scheduled": true},
		}, nil
	}
	quoteID := extraString(req.Extras, "x.quote_tweet_id")
	replySettings := extraString(req.Extras, "x.reply_settings")
	replyID := ""
	if req.ReplyTo != nil {
		replyID = req.ReplyTo.ID
	}
	first, err := d.createSingleTweet(ctx, req.Body, mediaIDs, replyID, quoteID, replySettings)
	if err != nil {
		return domain.Publication{}, err
	}
	if threadPosts := extraStringSlice(req.Extras, "x.thread_posts"); len(threadPosts) > 0 {
		prevID := first.PublicationID
		threadIDs := []string{prevID}
		for _, part := range threadPosts {
			if strings.TrimSpace(part) == "" {
				continue
			}
			next, err := d.createSingleTweet(ctx, part, nil, prevID, "", replySettings)
			if err != nil {
				return first, err
			}
			prevID = next.PublicationID
			threadIDs = append(threadIDs, prevID)
		}
		first.Extras = first.Extras.Merge(domain.Extras{"x.thread_ids": threadIDs})
	}
	return first, nil
}

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireReadable(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	body, err := d.fetchTweetDetailRaw(ctx, req.Target.ID, req.PageToken)
	if err != nil {
		return provider.ListCommentsResult{}, err
	}
	pubs := d.tr.parseTimelineResponse(body, d.Config().AccountID)
	startIdx := 0
	if strings.TrimSpace(req.PageToken) == "" {
		for i, p := range pubs {
			if p.PublicationID == req.Target.ID {
				startIdx = i + 1
				break
			}
		}
	}
	var out []domain.Comment
	for _, p := range pubs[startIdx:] {
		if p.PublicationID == req.Target.ID {
			continue
		}
		out = append(out, domain.Comment{
			Subject:         domain.CommentSubject(req.Target.ID, p.PublicationID),
			CommentID:       p.PublicationID,
			AccountID:       d.Config().AccountID,
			Platform:        Platform,
			Target:          req.Target,
			AuthorID:        p.AuthorID,
			AuthorName:      p.AuthorName,
			AuthorAvatarURL: p.AuthorAvatarURL,
			Text:            p.Body,
			LikeCount:       extraInt64(p.Extras, "x.favorite_count"),
			ReplyCount:      extraInt64(p.Extras, "x.reply_count"),
			CreatedAt:       p.PublishedAt,
		})
	}
	if req.PageSize > 0 && int(req.PageSize) < len(out) {
		out = out[:req.PageSize]
	}
	return provider.ListCommentsResult{Comments: out, NextPageToken: guardCursor(extractBottomCursor(body), req.PageToken, len(out))}, nil
}

func (d *Driver) PostComment(ctx context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.Comment{}, err
	}
	replyTarget := defaultStr(req.ParentCommentID, req.Target.ID)
	alts := extraStringSlice(req.Extras, "x.media_alt_texts")
	mediaIDs, err := d.resolveTweetMediaIDs(ctx, req.Media, alts)
	if err != nil {
		return domain.Comment{}, err
	}
	pub, err := d.createSingleTweet(ctx, req.Text, mediaIDs, replyTarget, "", "")
	if err != nil {
		return domain.Comment{}, err
	}
	return domain.Comment{
		Subject:         domain.CommentSubject(req.Target.ID, pub.PublicationID),
		CommentID:       pub.PublicationID,
		AccountID:       d.Config().AccountID,
		Platform:        Platform,
		Target:          req.Target,
		ParentCommentID: req.ParentCommentID,
		AuthorID:        pub.AuthorID,
		AuthorName:      pub.AuthorName,
		Text:            req.Text,
		Media:           req.Media,
		CreatedAt:       pub.PublishedAt,
	}, nil
}

// -----------------------------------------------------------------------------
// 6. InteractionPort
// -----------------------------------------------------------------------------

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireAuthed(); err != nil {
		return false, err
	}
	id := strings.TrimSpace(req.Subject.ID)
	op := ""
	vars := map[string]any{"tweet_id": id}
	switch strings.ToLower(req.Reaction) {
	case "like", "favorite", "":
		op = "FavoriteTweet"
		if !req.Active {
			op = "UnfavoriteTweet"
		}
	case "retweet", "repost":
		op = "CreateRetweet"
		if !req.Active {
			op = "DeleteRetweet"
			vars = map[string]any{"source_tweet_id": id, "dark_request": false}
		}
	default:
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported reaction")
	}
	if _, err := d.tr.doGraphQLPOST(ctx, op, vars, ""); err != nil {
		return false, err
	}
	return req.Active, nil
}

func (d *Driver) SetPinned(ctx context.Context, req provider.SetPinnedRequest) (bool, error) {
	if err := d.requireAuthed(); err != nil {
		return false, err
	}
	if req.Subject.Kind != domain.SubjectPublication {
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "x.web only supports pinning publications")
	}
	path := "/1.1/account/pin_tweet.json"
	if !req.Pinned {
		path = "/1.1/account/unpin_tweet.json"
	}
	if _, err := d.tr.doREST(ctx, d.tr.apiBaseURL, http.MethodPost, path, nil, url.Values{"id": {req.Subject.ID}}, nil); err != nil {
		return false, err
	}
	return req.Pinned, nil
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.requireAuthed(); err != nil {
		return err
	}
	switch req.Subject.Kind {
	case domain.SubjectPublication, domain.SubjectComment:
		id := req.Subject.ID
		if strings.HasPrefix(id, "sched-") {
			_, err := d.tr.doGraphQLPOST(ctx, "DeleteScheduledTweet", map[string]any{"scheduled_tweet_id": strings.TrimPrefix(id, "sched-")}, "")
			return err
		}
		_, err := d.tr.doGraphQLPOST(ctx, "DeleteTweet", map[string]any{"tweet_id": id, "dark_request": false}, "")
		return err
	case domain.SubjectCollection:
		_, err := d.tr.doGraphQLPOST(ctx, "DeleteBookmark", map[string]any{"tweet_id": req.Subject.ID}, "")
		return err
	default:
		return domain.WrapError(domain.ErrUnsupportedCapability, "unsupported delete kind: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 7. CollectionPort & 8. TaxonomyPort (Bookmarks & Folders)
// -----------------------------------------------------------------------------

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.requireAuthed(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	op := "Bookmarks"
	varsMap := map[string]any{"count": int(maxInt32(req.PageSize, 20)), "includePromotedContent": false}
	if folderID := defaultStr(req.Tag, extraString(req.Extras, "x.bookmark_folder_id")); folderID != "" {
		op = "BookmarkFolderTimeline"
		varsMap["bookmark_collection_id"] = folderID
	}
	if tok := strings.TrimSpace(req.PageToken); tok != "" {
		varsMap["cursor"] = tok
	}
	vars, _ := json.Marshal(varsMap)
	body, err := d.tr.doGraphQLGET(ctx, op, string(vars), feedFeaturesJSON, feedFieldToggles, true)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	pubs := d.tr.parseTimelineResponse(body, d.Config().AccountID)
	items := make([]domain.CollectionItem, 0, len(pubs))
	for _, p := range pubs {
		src := p.Subject
		items = append(items, domain.CollectionItem{
			Subject:   domain.CollectionSubject(p.PublicationID),
			ItemID:    p.PublicationID,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Kind:      "bookmark",
			Title:     defaultStr(p.Title, "@"+p.AuthorHandle),
			Text:      p.Body,
			Source:    &src,
			URL:       p.RemoteURL,
			Media:     p.Media,
			CreatedAt: p.PublishedAt,
			UpdatedAt: p.UpdatedAt,
		})
	}
	return provider.ListCollectionsResult{Items: items, NextPageToken: guardCursor(extractBottomCursor(body), req.PageToken, len(items))}, nil
}

func (d *Driver) GetCollection(ctx context.Context, subject domain.SubjectRef) (domain.CollectionItem, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.CollectionItem{}, err
	}
	if strings.TrimSpace(subject.ID) == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "bookmark id is required")
	}
	p, err := d.GetContent(ctx, provider.GetContentRequest{Subject: domain.PublicationSubject(subject.ID, "")})
	if err != nil {
		return domain.CollectionItem{}, err
	}
	src := p.Subject
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(p.PublicationID),
		ItemID:    p.PublicationID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Kind:      "bookmark",
		Title:     defaultStr(p.Title, "@"+p.AuthorHandle),
		Text:      p.Body,
		Source:    &src,
		URL:       p.RemoteURL,
		Media:     p.Media,
		CreatedAt: p.PublishedAt,
		UpdatedAt: p.UpdatedAt,
	}, nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.CollectionItem{}, err
	}
	tweetID := extraString(req.Extras, "x.tweet_id")
	if tweetID == "" && req.Source != nil {
		tweetID = req.Source.ID
	}
	if tweetID == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "source publication subject or extras[x.tweet_id] is required")
	}
	if _, err := d.tr.doGraphQLPOST(ctx, "CreateBookmark", map[string]any{"tweet_id": tweetID}, ""); err != nil {
		return domain.CollectionItem{}, err
	}
	src := domain.PublicationSubject(tweetID, "")
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(tweetID),
		ItemID:    tweetID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Kind:      "bookmark",
		Title:     req.Title,
		Text:      req.Text,
		Source:    &src,
		URL:       fmt.Sprintf("%s/i/status/%s", d.tr.webBaseURL, tweetID),
		Tags:      req.Tags,
		CreatedAt: d.Now(),
		UpdatedAt: d.Now(),
	}, nil
}

func (d *Driver) ListTags(ctx context.Context, scope domain.TagScope) ([]domain.Tag, error) {
	if err := d.requireAuthed(); err != nil {
		return nil, err
	}
	if scope != domain.TagScopeCollection && scope != domain.TagScopeUnspecified {
		return nil, domain.WrapError(domain.ErrUnsupportedCapability, "x.web only supports collection (bookmark folder) tags")
	}
	body, err := d.tr.doGraphQLGET(ctx, "BookmarkFoldersSlice", `{}`, feedFeaturesJSON, "", true)
	if err != nil {
		return nil, err
	}
	var root struct {
		Data struct {
			Viewer struct {
				UserResults struct {
					Result struct {
						BookmarkCollectionsSlice struct {
							Items []struct {
								ID   string `json:"id"`
								Name string `json:"name"`
							} `json:"items"`
						} `json:"bookmark_collections_slice"`
					} `json:"result"`
				} `json:"user_results"`
			} `json:"viewer"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode BookmarkFoldersSlice", domain.WithRetryable(true, 0))
	}
	raw := root.Data.Viewer.UserResults.Result.BookmarkCollectionsSlice.Items
	out := make([]domain.Tag, 0, len(raw))
	for _, f := range raw {
		if f.ID == "" && f.Name == "" {
			continue
		}
		out = append(out, domain.Tag{Scope: domain.TagScopeCollection, TagID: defaultStr(f.ID, f.Name), Name: defaultStr(f.Name, f.ID)})
	}
	return out, nil
}

// -----------------------------------------------------------------------------
// 9. MediaPort (Chunked INIT / APPEND / FINALIZE / STATUS)
// -----------------------------------------------------------------------------

func mediaCategoryForMime(mimeType string) string {
	low := strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.HasPrefix(low, "video/"):
		return "tweet_video"
	case low == "image/gif":
		return "tweet_gif"
	default:
		return "tweet_image"
	}
}

type mediaProcessingInfo struct {
	State          string `json:"state"`
	CheckAfterSecs int    `json:"check_after_secs"`
	Error          *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (d *Driver) uploadMediaBytes(ctx context.Context, filename, mimeType string, data []byte, altText string) (domain.MediaRef, error) {
	if len(data) == 0 {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "media data is empty")
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	if filename == "" {
		filename = "upload.bin"
	}
	initForm := url.Values{
		"command":        {"INIT"},
		"total_bytes":    {strconv.Itoa(len(data))},
		"media_type":     {mimeType},
		"media_category": {mediaCategoryForMime(mimeType)},
	}
	initBody, err := d.tr.doREST(ctx, d.tr.uploadBaseURL, http.MethodPost, "/i/media/upload.json", nil, initForm, nil)
	if err != nil {
		return domain.MediaRef{}, err
	}
	var initResp struct {
		MediaIDString string `json:"media_id_string"`
	}
	if err := json.Unmarshal(initBody, &initResp); err != nil || initResp.MediaIDString == "" {
		return domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "x media INIT returned no media_id_string", domain.WithRetryable(true, 0))
	}
	mediaID := initResp.MediaIDString
	chunkSize := d.tr.uploadChunkBytes
	for segIdx, offset := 0, 0; offset < len(data); segIdx, offset = segIdx+1, offset+chunkSize {
		end := offset + chunkSize
		if end > len(data) {
			end = len(data)
		}
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("command", "APPEND")
		_ = mw.WriteField("media_id", mediaID)
		_ = mw.WriteField("segment_index", strconv.Itoa(segIdx))
		part, err := mw.CreateFormFile("media", filename)
		if err != nil {
			return domain.MediaRef{}, wrapTransportError(err)
		}
		_, _ = part.Write(data[offset:end])
		_ = mw.Close()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.tr.uploadBaseURL+"/i/media/upload.json", &buf)
		if err != nil {
			return domain.MediaRef{}, wrapTransportError(err)
		}
		if err := d.tr.applyAuthHeaders(ctx, req, http.MethodPost, "/i/media/upload.json"); err != nil {
			return domain.MediaRef{}, err
		}
		req.Header.Set("content-type", mw.FormDataContentType())
		resp, err := d.tr.client.Do(req)
		if err != nil {
			return domain.MediaRef{}, wrapTransportError(err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
		_ = resp.Body.Close()
		if resp.StatusCode >= 400 {
			return domain.MediaRef{}, mapHTTPError(resp.StatusCode, "x media APPEND failed", resp.Header, d.Now(), true)
		}
	}
	finBody, err := d.tr.doREST(ctx, d.tr.uploadBaseURL, http.MethodPost, "/i/media/upload.json", nil, url.Values{"command": {"FINALIZE"}, "media_id": {mediaID}}, nil)
	if err != nil {
		return domain.MediaRef{}, err
	}
	var finResp struct {
		ProcessingInfo *mediaProcessingInfo `json:"processing_info"`
	}
	_ = json.Unmarshal(finBody, &finResp)
	info := finResp.ProcessingInfo
	for checks := 0; info != nil && checks < 30; checks++ {
		if info.State == "" || info.State == "succeeded" {
			break
		}
		if info.State == "failed" {
			msg := "x async media processing failed"
			if info.Error != nil && info.Error.Message != "" {
				msg += ": " + info.Error.Message
			}
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, msg)
		}
		wait := time.Duration(info.CheckAfterSecs) * time.Second
		if wait <= 0 {
			wait = 10 * time.Millisecond
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return domain.MediaRef{}, wrapTransportError(ctx.Err())
		case <-timer.C:
		}
		stBody, err := d.tr.doREST(ctx, d.tr.uploadBaseURL, http.MethodGet, "/i/media/upload.json", url.Values{"command": {"STATUS"}, "media_id": {mediaID}}, nil, nil)
		if err != nil {
			return domain.MediaRef{}, err
		}
		var stResp struct {
			ProcessingInfo *mediaProcessingInfo `json:"processing_info"`
		}
		if err := json.Unmarshal(stBody, &stResp); err != nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode x media STATUS", domain.WithRetryable(true, 0))
		}
		info = stResp.ProcessingInfo
	}
	if info != nil && info.State != "" && info.State != "succeeded" {
		return domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "x async media processing timed out", domain.WithRetryable(true, 0))
	}
	if strings.TrimSpace(altText) != "" {
		_, _ = d.tr.doREST(ctx, d.tr.uploadBaseURL, http.MethodPost, "/1.1/media/metadata/create.json", nil, nil, map[string]any{
			"media_id": mediaID,
			"alt_text": map[string]string{"text": strings.TrimSpace(altText)},
		})
	}
	if !strings.HasPrefix(strings.ToLower(mimeType), "video/") && len(data) <= 8<<20 {
		d.cacheMediaBytes(mediaID, data)
	}
	return domain.MediaRef{
		ProviderMediaID: mediaID,
		MimeType:        mimeType,
		Filename:        filename,
		SizeBytes:       int64(len(data)),
		Extras:          domain.Extras{"x.media_id": mediaID},
	}, nil
}

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireAuthed(); err != nil {
		return domain.MediaRef{}, err
	}
	var (
		data     []byte
		mimeType string
		filename string
		err      error
	)
	if req.Reader != nil {
		data, err = providerkit.ReadBounded(req.Reader, maxMediaBytes)
		mimeType = req.Meta.MimeType
		filename = req.Meta.Filename
	} else {
		mimeType = req.Ref.MimeType
		filename = req.Ref.Filename
		switch req.Ref.State() {
		case domain.MediaRefStateInline:
			data = req.Ref.InlineBytes
		case domain.MediaRefStateBlob:
			rc, meta, oErr := d.Host().OpenMedia(ctx, req.Ref)
			if oErr != nil {
				return domain.MediaRef{}, domain.NormalizeError(oErr)
			}
			defer func() { _ = rc.Close() }()
			data, err = providerkit.ReadBounded(rc, maxMediaBytes)
			if mimeType == "" {
				mimeType = meta.MimeType
			}
			if filename == "" {
				filename = meta.Filename
			}
		case domain.MediaRefStateRemoteURL:
			var meta domain.BlobMeta
			data, meta, err = providerkit.FetchSafeURL(ctx, d.safeMediaClient(), req.Ref.RemoteURL, maxMediaBytes)
			if mimeType == "" {
				mimeType = meta.MimeType
			}
		}
	}
	if err != nil {
		return domain.MediaRef{}, err
	}
	altText := extraString(req.Extras, "x.alt_text")
	return d.uploadMediaBytes(ctx, filename, mimeType, data, altText)
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireReadable(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if ref.State() == domain.MediaRefStateInline {
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: sha256Hex(ref.InlineBytes),
			MimeType:   defaultStr(ref.MimeType, "application/octet-stream"),
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
			CreatedAt:  d.Now(),
		}, nil
	}
	if ref.State() == domain.MediaRefStateBlob {
		return d.Host().OpenMedia(ctx, ref)
	}
	data, meta, err := providerkit.FetchSafeURL(ctx, d.safeMediaClient(), ref.RemoteURL, maxMediaBytes)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	meta.Filename = ref.Filename
	meta.BlobSHA256 = sha256Hex(data)
	return io.NopCloser(bytes.NewReader(data)), meta, nil
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireReadable(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref.Clone(), nil
}

// -----------------------------------------------------------------------------
// 10. InsightPort (GetMetrics, ExtractArticle)
// -----------------------------------------------------------------------------

func (d *Driver) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		if err := d.requireAuthed(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		ent, err := d.getOwnProfile(ctx)
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		counters := map[string]float64{}
		for src, dst := range map[string]string{
			"x.followers_count": "followers",
			"x.friends_count":   "following",
			"x.statuses_count":  "posts",
			"x.likes_count":     "likes",
			"x.listed_count":    "listed",
		} {
			if v, ok := ent.Extras[src].(int64); ok {
				counters[dst] = float64(v)
			}
		}
		return domain.MetricSnapshot{Subject: domain.SelfSubject(), AccountID: d.Config().AccountID, Platform: Platform, CapturedAt: d.Now(), Counters: counters}, nil
	case domain.SubjectPublication:
		if err := d.requireReadable(); err != nil {
			return domain.MetricSnapshot{}, err
		}
		pub, err := d.GetContent(ctx, provider.GetContentRequest{Subject: req.Subject})
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		counters := map[string]float64{}
		for src, dst := range map[string]string{
			"x.favorite_count": "likes",
			"x.retweet_count":  "retweets",
			"x.reply_count":    "replies",
			"x.view_count":     "views",
			"x.bookmark_count": "bookmarks",
			"x.quote_count":    "quotes",
		} {
			if v, ok := pub.Extras[src].(int64); ok {
				counters[dst] = float64(v)
			}
		}
		return domain.MetricSnapshot{Subject: req.Subject, AccountID: d.Config().AccountID, Platform: Platform, CapturedAt: d.Now(), Counters: counters}, nil
	default:
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported metrics subject: "+string(req.Subject.Kind))
	}
}

func (d *Driver) ExtractArticle(ctx context.Context, req provider.ExtractArticleRequest) (domain.ArticleContent, error) {
	if err := d.requireReadable(); err != nil {
		return domain.ArticleContent{}, err
	}
	id := req.Subject.ID
	if id == "" && req.URL != "" {
		if idx := strings.LastIndex(req.URL, "/status/"); idx >= 0 {
			id = strings.TrimSpace(strings.Split(req.URL[idx+len("/status/"):], "?")[0])
		}
	}
	body, err := d.fetchTweetDetailRaw(ctx, id, "")
	if err != nil {
		return domain.ArticleContent{}, err
	}
	if title, md := extractArticleFromRaw(body, id); md != "" {
		return domain.ArticleContent{
			Subject:  domain.PublicationSubject(id, ""),
			Title:    title,
			Markdown: md,
			URL:      fmt.Sprintf("%s/i/status/%s", d.tr.webBaseURL, id),
		}, nil
	}
	for _, it := range d.tr.parseTimelineResponse(body, d.Config().AccountID) {
		if it.PublicationID == id {
			return domain.ArticleContent{
				Subject:  it.Subject,
				Title:    defaultStr(it.Title, "@"+it.AuthorHandle),
				Author:   it.AuthorName,
				URL:      it.RemoteURL,
				Markdown: it.Body,
			}, nil
		}
	}
	return domain.ArticleContent{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x tweet or article %q not found", id))
}
