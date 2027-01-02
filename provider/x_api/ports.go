package xapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 1. AuthPort (OAuth 2.0 PKCE S256)
// -----------------------------------------------------------------------------

func (d *Driver) storeRedirectURI(state, uri string, expiresAt time.Time) {
	now := d.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, e := range d.redirectMap {
		if !now.Before(e.expiresAt) {
			delete(d.redirectMap, k)
		}
	}
	for len(d.redirectMap) >= maxPendingRedirects {
		var oldestKey string
		var oldestExp time.Time
		for k, e := range d.redirectMap {
			if oldestKey == "" || e.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = e.expiresAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(d.redirectMap, oldestKey)
	}
	d.redirectMap[state] = redirectEntry{uri: uri, expiresAt: expiresAt}
}

func (d *Driver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.AuthChallenge{}, wrapTransportError(ctx.Err())
	}
	if err := d.RequireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	method, err := provider.ResolveAuthMethod(d.Descriptor().AuthMethods, req.Method)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if method == domain.AuthMethodTicket {
		ch := domain.AuthChallenge{
			SessionID: fmt.Sprintf("xapi-ticket-%d", d.Now().UnixNano()),
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Kind:      domain.AuthStepKindTicket,
			Prompt:    "Submit a pre-obtained X OAuth 2.0 access_token (and optional refresh_token)",
			ExpiresAt: d.Now().Add(10 * time.Minute),
		}
		return d.authMgr.StartInteractive(ch), nil
	}
	if d.clientID == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "x.api_v2 client_id is required for OAuth 2.0 PKCE")
	}
	u, err := url.Parse(d.authorizeURL)
	if err != nil {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid authorize_url %q: %v", d.authorizeURL, err))
	}
	state, challenge, _, err := d.oauth.BeginPKCE(10 * time.Minute)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	redirectURI := d.redirectURI
	if r := configString(req.Params, "redirect_uri"); r != "" {
		redirectURI = r
	}
	if redirectURI == "" {
		redirectURI = "https://localhost/oauth/callback/x"
	}
	scopes := d.scopes
	if s := configString(req.Params, "scopes"); s != "" {
		scopes = s
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", d.clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", scopes)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()

	expiresAt := d.Now().Add(10 * time.Minute)
	d.storeRedirectURI(state, redirectURI, expiresAt)

	ch := domain.AuthChallenge{
		SessionID:   state,
		AccountID:   d.Config().AccountID,
		Method:      domain.AuthMethodOAuth,
		Kind:        domain.AuthStepKindOAuthURL,
		Prompt:      "Authorize X account via OAuth 2.0 PKCE and submit the returned authorization code or callback URL",
		OAuthURL:    u.String(),
		ChallengeID: state,
		ExpiresAt:   expiresAt,
		Extras: domain.Extras{
			"x.code_challenge":        challenge,
			"x.code_challenge_method": "S256",
			"x.state":                 state,
		},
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
	if sub.Kind == domain.AuthStepKindTicket || (sub.Fields != nil && strings.TrimSpace(sub.Fields["access_token"]) != "") || (strings.TrimSpace(sub.Secret) != "" && sub.SessionID == "") {
		accessToken := strings.TrimSpace(sub.Secret)
		refreshToken := ""
		if sub.Fields != nil {
			if t := strings.TrimSpace(sub.Fields["access_token"]); t != "" {
				accessToken = t
			}
			refreshToken = strings.TrimSpace(sub.Fields["refresh_token"])
		}
		if accessToken == "" {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "access_token is required for X API ticket auth")
		}
		gen := d.Generation()
		me, err := d.fetchMeWithToken(ctx, accessToken)
		if err != nil {
			return domain.AuthChallenge{}, err
		}
		if !d.IsActiveGen(gen) {
			return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "x.api_v2 driver stopped during SubmitAuth")
		}
		d.oauth.CancelPKCE("")
		cand := providerkit.OAuthTokens{AccessToken: accessToken, RefreshToken: refreshToken}
		patch := map[string]any{"access_token": accessToken}
		var clearKeys []string
		if refreshToken != "" {
			patch["refresh_token"] = refreshToken
		} else {
			clearKeys = append(clearKeys, "refresh_token")
		}
		_ = d.oauth.SetTokensAndClear(ctx, cand, patch, clearKeys)
		d.mu.Lock()
		clear(d.redirectMap)
		d.me = &me
		d.mu.Unlock()
		d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, fmt.Sprintf("online as @%s", me.Username))
		acc := domain.Account{
			AccountID:   d.Config().AccountID,
			ProviderID:  d.Descriptor().Type,
			Platform:    Platform,
			DisplayName: me.Name,
			Handle:      "@" + me.Username,
			AvatarURL:   me.ProfileImageURL,
			Status:      domain.AccountStatusOnline,
			SessionTier: domain.SessionTierAuthenticated,
			UpdatedAt:   d.Now(),
		}
		return d.authMgr.CompletePreempting(domain.AuthChallenge{
			SessionID: sub.SessionID,
			AccountID: d.Config().AccountID,
			Method:    domain.AuthMethodTicket,
			Prompt:    "X OAuth 2.0 token ticket accepted",
			Account:   &acc,
		}), nil
	}

	rawInput := strings.TrimSpace(sub.Fields["callback_url"])
	if rawInput == "" {
		rawInput = strings.TrimSpace(sub.Code)
	}
	if rawInput == "" {
		rawInput = strings.TrimSpace(sub.Fields["code"])
	}
	code, state, err := providerkit.ParseOAuthCallbackInput(rawInput, sub.Fields["state"], sub.SessionID)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	verifier, err := d.oauth.ConsumePKCE(state)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	d.mu.Lock()
	entry := d.redirectMap[state]
	delete(d.redirectMap, state)
	d.mu.Unlock()
	redirectURI := entry.uri
	if redirectURI == "" {
		redirectURI = d.redirectURI
	}
	gen := d.Generation()
	tokResp, err := d.exchangeTokenForm(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {d.clientID},
		"code_verifier": {verifier},
	})
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if !d.IsActiveGen(gen) {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "x.api_v2 driver stopped during SubmitAuth")
	}
	me, err := d.fetchMeWithToken(ctx, tokResp.AccessToken)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	if !d.IsActiveGen(gen) {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "x.api_v2 driver stopped during SubmitAuth")
	}
	var exp time.Time
	if tokResp.ExpiresIn > 0 {
		exp = d.Now().Add(time.Duration(tokResp.ExpiresIn) * time.Second)
	}
	patch := map[string]any{"access_token": tokResp.AccessToken}
	var clearKeys []string
	if tokResp.RefreshToken != "" {
		patch["refresh_token"] = tokResp.RefreshToken
	} else {
		clearKeys = append(clearKeys, "refresh_token")
	}
	_ = d.oauth.SetTokensAndClear(ctx, providerkit.OAuthTokens{
		AccessToken:  tokResp.AccessToken,
		RefreshToken: tokResp.RefreshToken,
		ExpiresAt:    exp,
		Scope:        tokResp.Scope,
	}, patch, clearKeys)
	d.mu.Lock()
	d.me = &me
	d.mu.Unlock()
	d.SetState(domain.AccountStatusOnline, domain.SessionTierAuthenticated, fmt.Sprintf("online as @%s", me.Username))

	acc := domain.Account{
		AccountID:   d.Config().AccountID,
		ProviderID:  d.Descriptor().Type,
		Platform:    Platform,
		DisplayName: me.Name,
		Handle:      "@" + me.Username,
		AvatarURL:   me.ProfileImageURL,
		Status:      domain.AccountStatusOnline,
		SessionTier: domain.SessionTierAuthenticated,
		UpdatedAt:   d.Now(),
	}
	ch := domain.AuthChallenge{
		SessionID: sub.SessionID,
		AccountID: d.Config().AccountID,
		Method:    domain.AuthMethodOAuth,
		Kind:      domain.AuthStepKindCompleted,
		Prompt:    "X OAuth 2.0 PKCE authentication completed",
		Account:   &acc,
	}
	return d.authMgr.Advance(ch), nil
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
	d.oauth.CancelPKCE(sessionID)
	d.mu.Lock()
	delete(d.redirectMap, sessionID)
	d.mu.Unlock()
	return d.authMgr.Cancel(sessionID)
}

func (d *Driver) Logout(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := d.RequireStarted(); err != nil {
		return err
	}
	d.authMgr.Reset()
	d.oauth.CancelPKCE("")
	if tok := d.oauth.Tokens().AccessToken; tok != "" {
		form := url.Values{"token": {tok}, "token_type_hint": {"access_token"}, "client_id": {d.clientID}}
		if req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.apiBaseURL+"/2/oauth2/revoke", strings.NewReader(form.Encode())); err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if d.clientSecret != "" {
				req.SetBasicAuth(d.clientID, d.clientSecret)
			}
			if resp, err := d.httpClient.Do(req); err == nil {
				_ = resp.Body.Close()
			}
		}
	}
	_ = d.oauth.Clear(ctx, []string{"access_token", "refresh_token"})
	d.mu.Lock()
	d.me = nil
	clear(d.redirectMap)
	d.mu.Unlock()
	d.SetState(domain.AccountStatusAuthRequired, domain.SessionTierAuthRequired, "logged out")
	return nil
}

func (d *Driver) SessionState(_ context.Context) (provider.SessionState, error) {
	tok := d.oauth.Tokens()
	patch := make(map[string]any)
	if tok.AccessToken != "" {
		patch["access_token"] = tok.AccessToken
	}
	if tok.RefreshToken != "" {
		patch["refresh_token"] = tok.RefreshToken
	}
	return provider.SessionState{Patch: patch, ClearKeys: []string{"access_token", "refresh_token"}}, nil
}

// -----------------------------------------------------------------------------
// 2. EntityPort
// -----------------------------------------------------------------------------

func (d *Driver) userToEntity(u xUser, self bool) domain.Entity {
	subj := domain.UserSubject(u.ID)
	if self {
		subj = domain.SelfSubject()
	}
	handle := ""
	if u.Username != "" {
		handle = "@" + u.Username
	}
	ent := domain.Entity{
		Subject:   subj,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Name:      u.Name,
		Handle:    handle,
		AvatarURL: u.ProfileImageURL,
		Bio:       u.Description,
		UpdatedAt: d.Now(),
	}
	if u.PublicMetrics != nil {
		ent.Extras = domain.Extras{
			"x.user_id":         u.ID,
			"x.followers_count": u.PublicMetrics.FollowersCount,
			"x.following_count": u.PublicMetrics.FollowingCount,
			"x.tweet_count":     u.PublicMetrics.TweetCount,
		}
	}
	return ent
}

func (d *Driver) GetEntity(ctx context.Context, req provider.GetEntityRequest) (domain.Entity, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Entity{}, err
	}
	if req.Subject.Kind == domain.SubjectSelf {
		me, err := d.fetchMe(ctx)
		if err != nil {
			return domain.Entity{}, err
		}
		d.mu.Lock()
		d.me = &me
		d.mu.Unlock()
		return d.userToEntity(me, true), nil
	}
	if req.Subject.Kind == domain.SubjectConversation {
		d.mu.RLock()
		ent, ok := d.convos[req.Subject.ID]
		d.mu.RUnlock()
		if !ok {
			return domain.Entity{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("conversation %q not found", req.Subject.ID))
		}
		return ent, nil
	}
	if req.Subject.Kind != domain.SubjectUser {
		return domain.Entity{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Subject.Kind))
	}
	id := req.Subject.ID
	if id == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrInvalidArgument, "user id or username must not be empty")
	}
	var apiPath string
	switch {
	case id == "me":
		apiPath = "/2/users/me"
	case strings.HasPrefix(id, "@"):
		apiPath = "/2/users/by/username/" + url.PathEscape(strings.TrimPrefix(id, "@"))
	case isAllDigits(id):
		apiPath = "/2/users/" + url.PathEscape(id)
	default:
		apiPath = "/2/users/by/username/" + url.PathEscape(id)
	}
	var resp struct {
		Data xUser `json:"data"`
	}
	if err := d.callAPI(ctx, http.MethodGet, apiPath, url.Values{"user.fields": {"id,name,username,description,profile_image_url,public_metrics"}}, nil, &resp); err != nil {
		return domain.Entity{}, err
	}
	if resp.Data.ID == "" {
		return domain.Entity{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x user %q not found", id))
	}
	ent := d.userToEntity(resp.Data, false)
	d.mu.Lock()
	d.users[resp.Data.ID] = ent
	d.mu.Unlock()
	return ent, nil
}

func (d *Driver) ListEntities(ctx context.Context, req provider.ListEntitiesRequest) (provider.ListEntitiesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListEntitiesResult{}, err
	}
	if req.Kind == domain.SubjectSelf {
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
	}
	if req.Kind == domain.SubjectConversation {
		d.mu.RLock()
		out := make([]domain.Entity, 0, len(d.convos))
		q := strings.ToLower(strings.TrimSpace(req.Query))
		for _, e := range d.convos {
			if q != "" && !strings.Contains(strings.ToLower(e.Name), q) && !strings.Contains(strings.ToLower(e.Subject.ID), q) {
				continue
			}
			out = append(out, e)
		}
		d.mu.RUnlock()
		slices.SortFunc(out, func(a, b domain.Entity) int { return strings.Compare(a.Subject.ID, b.Subject.ID) })
		return provider.ListEntitiesResult{Entities: out}, nil
	}
	if req.Kind != domain.SubjectUser && req.Kind != domain.SubjectUnspecified {
		return provider.ListEntitiesResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported entity kind: "+string(req.Kind))
	}
	query := strings.TrimSpace(strings.TrimPrefix(req.Query, "@"))
	if query != "" {
		ent, err := d.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.UserSubject("@" + query)})
		if err != nil {
			return provider.ListEntitiesResult{}, err
		}
		return provider.ListEntitiesResult{Entities: []domain.Entity{ent}}, nil
	}
	me, err := d.fetchMe(ctx)
	if err != nil {
		return provider.ListEntitiesResult{}, err
	}
	return provider.ListEntitiesResult{Entities: []domain.Entity{d.userToEntity(me, false)}}, nil
}

// -----------------------------------------------------------------------------
// 3. RelationPort (follow/unfollow, block/unblock)
// -----------------------------------------------------------------------------

func (d *Driver) ListRelations(ctx context.Context, req provider.ListRelationsRequest) (provider.ListRelationsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListRelationsResult{}, err
	}
	meID, err := d.ensureMeID(ctx)
	if err != nil {
		return provider.ListRelationsResult{}, err
	}
	var path string
	kind := req.Kind
	switch kind {
	case domain.RelationKindFollower:
		path = fmt.Sprintf("/2/users/%s/followers", url.PathEscape(meID))
	case domain.RelationKindFollowing, "":
		kind = domain.RelationKindFollowing
		path = fmt.Sprintf("/2/users/%s/following", url.PathEscape(meID))
	default:
		return provider.ListRelationsResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported relation kind: "+string(req.Kind))
	}
	q := url.Values{"user.fields": {"id,name,username,profile_image_url"}}
	if req.PageSize > 0 {
		q.Set("max_results", strconv.Itoa(int(req.PageSize)))
	}
	if req.PageToken != "" {
		q.Set("pagination_token", req.PageToken)
	}
	var resp struct {
		Data []xUser `json:"data"`
		Meta struct {
			NextToken string `json:"next_token"`
		} `json:"meta"`
	}
	if err := d.callAPI(ctx, http.MethodGet, path, q, nil, &resp); err != nil {
		return provider.ListRelationsResult{}, err
	}
	edges := make([]domain.RelationEdge, 0, len(resp.Data))
	for _, u := range resp.Data {
		ent := d.userToEntity(u, false)
		edges = append(edges, domain.RelationEdge{
			EdgeID:    u.ID,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Kind:      kind,
			Target:    domain.UserSubject(u.ID),
			State:     "active",
			Entity:    &ent,
			UpdatedAt: d.Now(),
		})
	}
	return provider.ListRelationsResult{Edges: edges, NextPageToken: resp.Meta.NextToken}, nil
}

func (d *Driver) ActRelation(ctx context.Context, req provider.ActRelationRequest) (provider.ActRelationResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ActRelationResult{}, err
	}
	if req.Target.ID == "" {
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrInvalidArgument, "target user id is required")
	}
	meID, err := d.ensureMeID(ctx)
	if err != nil {
		return provider.ActRelationResult{}, err
	}
	switch req.Action {
	case domain.RelationActionFollow:
		err = d.callAPI(ctx, http.MethodPost, fmt.Sprintf("/2/users/%s/following", url.PathEscape(meID)), nil, map[string]string{"target_user_id": req.Target.ID}, nil)
	case domain.RelationActionUnfollow:
		err = d.callAPI(ctx, http.MethodDelete, fmt.Sprintf("/2/users/%s/following/%s", url.PathEscape(meID), url.PathEscape(req.Target.ID)), nil, nil, nil)
	case domain.RelationActionBlock:
		err = d.callAPI(ctx, http.MethodPost, fmt.Sprintf("/2/users/%s/blocking", url.PathEscape(meID)), nil, map[string]string{"target_user_id": req.Target.ID}, nil)
	case domain.RelationActionUnblock:
		err = d.callAPI(ctx, http.MethodDelete, fmt.Sprintf("/2/users/%s/blocking/%s", url.PathEscape(meID), url.PathEscape(req.Target.ID)), nil, nil, nil)
	default:
		return provider.ActRelationResult{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported relation action: "+string(req.Action))
	}
	if err != nil {
		return provider.ActRelationResult{}, err
	}
	return provider.ActRelationResult{Handled: true}, nil
}

// -----------------------------------------------------------------------------
// 4. MessagingPort (X Direct Messages v2)
// -----------------------------------------------------------------------------

func (d *Driver) resolveXMediaID(ctx context.Context, m domain.MediaRef, purpose string) (string, domain.MediaRef, error) {
	if m.ProviderMediaID != "" {
		return m.ProviderMediaID, m, nil
	}
	if mid, ok := m.Extras.GetString("x.media_id"); ok && mid != "" {
		return mid, m, nil
	}
	uploaded, err := d.UploadMedia(ctx, provider.UploadMediaRequest{Ref: m, Purpose: purpose})
	if err != nil {
		return "", domain.MediaRef{}, err
	}
	mid := uploaded.ProviderMediaID
	if mid == "" {
		mid, _ = uploaded.Extras.GetString("x.media_id")
	}
	if mid == "" {
		return "", domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "x UploadMedia returned empty media id")
	}
	return mid, uploaded, nil
}

func (d *Driver) isDMConversationID(target domain.SubjectRef) bool {
	if target.Kind == domain.SubjectUser {
		return false
	}
	if target.Kind == domain.SubjectRoom || target.Kind == domain.SubjectChannel {
		return true
	}
	targetID := target.ID
	if strings.HasPrefix(targetID, "conv-") {
		return true
	}
	if left, right, ok := strings.Cut(targetID, "-"); ok && isAllDigits(left) && isAllDigits(right) {
		return true
	}
	d.mu.RLock()
	ent, ok := d.convos[targetID]
	d.mu.RUnlock()
	if ok {
		if cid, has := ent.Extras.GetString("x.dm_conversation_id"); has && cid == targetID {
			return true
		}
	}
	return false
}

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Message{}, err
	}
	targetID := req.Target.ID
	if targetID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target id must not be empty")
	}
	payload := map[string]any{}
	if req.Text != "" {
		payload["text"] = req.Text
	}
	var outMedia []domain.MediaRef
	if len(req.Media) > 0 {
		attachments := make([]map[string]string, 0, len(req.Media))
		for _, m := range req.Media {
			mid, resolvedRef, err := d.resolveXMediaID(ctx, m, "dm")
			if err != nil {
				return domain.Message{}, err
			}
			attachments = append(attachments, map[string]string{"media_id": mid})
			outMedia = append(outMedia, resolvedRef)
		}
		payload["attachments"] = attachments
	}
	if len(payload) == 0 {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "DM requires non-empty text or media attachment")
	}
	isConv := d.isDMConversationID(req.Target)
	apiPath := fmt.Sprintf("/2/dm_conversations/with/%s/messages", url.PathEscape(targetID))
	if isConv {
		apiPath = fmt.Sprintf("/2/dm_conversations/%s/messages", url.PathEscape(targetID))
	}
	var resp struct {
		Data struct {
			DMConversationID string `json:"dm_conversation_id"`
			DMEventID        string `json:"dm_event_id"`
		} `json:"data"`
	}
	if err := d.callAPI(ctx, http.MethodPost, apiPath, nil, payload, &resp); err != nil {
		return domain.Message{}, err
	}
	meID, _ := d.ensureMeID(ctx)
	now := d.Now()
	convID := resp.Data.DMConversationID
	if convID == "" {
		convID = targetID
	}
	if resp.Data.DMConversationID != "" || isConv {
		d.mu.Lock()
		d.convos[convID] = domain.Entity{
			Subject:   domain.ConversationSubject(convID),
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Name:      convID,
			UpdatedAt: now,
			Extras:    domain.Extras{"x.dm_conversation_id": convID},
		}
		d.mu.Unlock()
	}
	msgKind := req.Kind
	if msgKind == "" {
		msgKind = domain.MessageKindText
	}
	return domain.Message{
		Subject:    domain.MessageSubject(convID, resp.Data.DMEventID),
		MessageID:  resp.Data.DMEventID,
		AccountID:  d.Config().AccountID,
		Platform:   Platform,
		Target:     domain.ConversationSubject(convID),
		SenderID:   meID,
		Kind:       msgKind,
		Text:       req.Text,
		Media:      outMedia,
		IsOutgoing: true,
		Timestamp:  now,
		Extras:     domain.Extras{"x.dm_conversation_id": convID},
	}, nil
}

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	q := url.Values{"dm_event.fields": {"id,text,sender_id,dm_conversation_id,created_at,event_type"}}
	if req.PageSize > 0 {
		q.Set("max_results", strconv.Itoa(int(req.PageSize)))
	}
	if req.PageToken != "" {
		q.Set("pagination_token", req.PageToken)
	}
	var resp struct {
		Data []struct {
			ID               string `json:"id"`
			Text             string `json:"text"`
			SenderID         string `json:"sender_id"`
			DMConversationID string `json:"dm_conversation_id"`
			CreatedAt        string `json:"created_at"`
		} `json:"data"`
		Meta struct {
			NextToken string `json:"next_token"`
		} `json:"meta"`
	}
	if err := d.callAPI(ctx, http.MethodGet, "/2/dm_events", q, nil, &resp); err != nil {
		return provider.ListMessagesResult{}, err
	}
	meID, _ := d.ensureMeID(ctx)
	now := d.Now()
	matchedConvIDs := make(map[string]bool)
	d.mu.Lock()
	for _, ev := range resp.Data {
		ts, _ := time.Parse(time.RFC3339, ev.CreatedAt)
		if ev.DMConversationID != "" {
			updatedAt := ts
			if updatedAt.IsZero() {
				updatedAt = now
			}
			if existing, ok := d.convos[ev.DMConversationID]; !ok || !updatedAt.Before(existing.UpdatedAt) {
				d.convos[ev.DMConversationID] = domain.Entity{
					Subject:   domain.ConversationSubject(ev.DMConversationID),
					AccountID: d.Config().AccountID,
					Platform:  Platform,
					Name:      ev.DMConversationID,
					UpdatedAt: updatedAt,
					Extras:    domain.Extras{"x.dm_conversation_id": ev.DMConversationID},
				}
			}
		}
		if req.Target.ID != "" && ev.SenderID == req.Target.ID && ev.DMConversationID != "" {
			matchedConvIDs[ev.DMConversationID] = true
		}
	}
	d.mu.Unlock()
	out := make([]domain.Message, 0, len(resp.Data))
	for _, ev := range resp.Data {
		if req.Target.ID != "" &&
			ev.DMConversationID != req.Target.ID &&
			ev.SenderID != req.Target.ID &&
			!(meID != "" && (ev.DMConversationID == meID+"-"+req.Target.ID || ev.DMConversationID == req.Target.ID+"-"+meID)) &&
			!(meID != "" && ev.SenderID == meID && matchedConvIDs[ev.DMConversationID]) {
			continue
		}
		ts, _ := time.Parse(time.RFC3339, ev.CreatedAt)
		out = append(out, domain.Message{
			Subject:    domain.MessageSubject(ev.DMConversationID, ev.ID),
			MessageID:  ev.ID,
			AccountID:  d.Config().AccountID,
			Platform:   Platform,
			Target:     domain.ConversationSubject(ev.DMConversationID),
			SenderID:   ev.SenderID,
			Kind:       domain.MessageKindText,
			Text:       ev.Text,
			IsOutgoing: meID != "" && ev.SenderID == meID,
			Timestamp:  ts,
			Extras:     domain.Extras{"x.dm_conversation_id": ev.DMConversationID},
		})
	}
	return provider.ListMessagesResult{Messages: out, NextPageToken: resp.Meta.NextToken}, nil
}

// -----------------------------------------------------------------------------
// 5. ContentPort
// -----------------------------------------------------------------------------

func (d *Driver) postSingleTweet(ctx context.Context, text, replyToID string, mediaIDs []string, extras domain.Extras) (string, error) {
	payload := map[string]any{}
	if text != "" || len(mediaIDs) == 0 {
		payload["text"] = text
	}
	if replyToID != "" {
		payload["reply"] = map[string]string{"in_reply_to_tweet_id": replyToID}
	}
	if rs, ok := extras.GetString("x.reply_settings"); ok && rs != "" {
		payload["reply_settings"] = rs
	}
	if qt, ok := extras.GetString("x.quote_tweet_id"); ok && qt != "" && replyToID == "" {
		payload["quote_tweet_id"] = qt
	}
	if len(mediaIDs) > 0 {
		payload["media"] = map[string]any{"media_ids": mediaIDs}
	}
	if opts, ok := extras.GetStringSlice("x.poll_options"); ok && len(opts) >= 2 && replyToID == "" {
		dur, _ := extras.GetInt64("x.poll_duration_minutes")
		if dur <= 0 {
			dur = 1440
		}
		payload["poll"] = map[string]any{"options": opts, "duration_minutes": dur}
	}
	var resp struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := d.callAPI(ctx, http.MethodPost, "/2/tweets", nil, payload, &resp); err != nil {
		return "", err
	}
	return resp.Data.ID, nil
}

func (d *Driver) GetContent(ctx context.Context, req provider.GetContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	if req.Subject.ID == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "tweet id must not be empty")
	}
	var resp struct {
		Data struct {
			ID        string `json:"id"`
			Text      string `json:"text"`
			AuthorID  string `json:"author_id"`
			CreatedAt string `json:"created_at"`
		} `json:"data"`
	}
	if err := d.callAPI(ctx, http.MethodGet, "/2/tweets/"+url.PathEscape(req.Subject.ID), url.Values{"tweet.fields": {"id,text,author_id,created_at,public_metrics"}}, nil, &resp); err != nil {
		return domain.Publication{}, err
	}
	if resp.Data.ID == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("tweet %q not found", req.Subject.ID))
	}
	ts, _ := time.Parse(time.RFC3339, resp.Data.CreatedAt)
	return domain.Publication{
		Subject:       domain.PublicationSubject(resp.Data.ID, ""),
		PublicationID: resp.Data.ID,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		AuthorID:      resp.Data.AuthorID,
		Kind:          domain.ContentKindPost,
		Status:        domain.PublishStatusPublished,
		RemoteID:      resp.Data.ID,
		RemoteURL:     "https://x.com/i/status/" + resp.Data.ID,
		Body:          resp.Data.Text,
		PublishedAt:   ts,
		CreatedAt:     ts,
		UpdatedAt:     d.Now(),
	}, nil
}

func (d *Driver) ListContent(ctx context.Context, req provider.ListContentRequest) (provider.ListContentResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListContentResult{}, err
	}
	q := url.Values{"tweet.fields": {"id,text,author_id,created_at,public_metrics"}}
	if req.PageSize > 0 {
		q.Set("max_results", strconv.Itoa(int(req.PageSize)))
	}
	var path string
	if strings.TrimSpace(req.Query) != "" {
		q.Set("query", req.Query)
		path = "/2/tweets/search/recent"
	} else {
		userID := req.Target.ID
		if req.Target.Kind != domain.SubjectUser || userID == "" || userID == "me" || userID == "home" {
			id, err := d.ensureMeID(ctx)
			if err != nil {
				return provider.ListContentResult{}, err
			}
			userID = id
		}
		path = fmt.Sprintf("/2/users/%s/tweets", url.PathEscape(userID))
	}
	if req.PageToken != "" {
		if path == "/2/tweets/search/recent" {
			q.Set("next_token", req.PageToken)
		} else {
			q.Set("pagination_token", req.PageToken)
		}
	}
	var resp struct {
		Data []struct {
			ID        string `json:"id"`
			Text      string `json:"text"`
			AuthorID  string `json:"author_id"`
			CreatedAt string `json:"created_at"`
		} `json:"data"`
		Meta struct {
			NextToken string `json:"next_token"`
		} `json:"meta"`
	}
	if err := d.callAPI(ctx, http.MethodGet, path, q, nil, &resp); err != nil {
		return provider.ListContentResult{}, err
	}
	items := make([]domain.Publication, 0, len(resp.Data))
	for _, tw := range resp.Data {
		ts, _ := time.Parse(time.RFC3339, tw.CreatedAt)
		items = append(items, domain.Publication{
			Subject:       domain.PublicationSubject(tw.ID, ""),
			PublicationID: tw.ID,
			AccountID:     d.Config().AccountID,
			Platform:      Platform,
			AuthorID:      tw.AuthorID,
			Kind:          domain.ContentKindPost,
			Status:        domain.PublishStatusPublished,
			RemoteID:      tw.ID,
			RemoteURL:     "https://x.com/i/status/" + tw.ID,
			Body:          tw.Text,
			PublishedAt:   ts,
			CreatedAt:     ts,
		})
	}
	return provider.ListContentResult{Items: items, NextPageToken: resp.Meta.NextToken}, nil
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Publication{}, err
	}
	var mediaIDs []string
	var resolvedMedia []domain.MediaRef
	for _, m := range req.Media {
		mid, resolvedRef, err := d.resolveXMediaID(ctx, m, "tweet")
		if err != nil {
			return domain.Publication{}, err
		}
		mediaIDs = append(mediaIDs, mid)
		resolvedMedia = append(resolvedMedia, resolvedRef)
	}
	var posts []string
	if tp, ok := req.Extras.GetStringSlice("x.thread_posts"); ok && len(tp) > 0 {
		posts = tp
	} else if req.Kind == domain.ContentKindThread && strings.Contains(req.Body, "\n---\n") {
		for _, part := range strings.Split(req.Body, "\n---\n") {
			if part = strings.TrimSpace(part); part != "" {
				posts = append(posts, part)
			}
		}
	} else {
		body := strings.TrimSpace(req.Body)
		if req.Title != "" && body != "" {
			body = req.Title + "\n\n" + body
		} else if req.Title != "" {
			body = req.Title
		}
		if body != "" {
			posts = []string{body}
		}
	}
	if len(posts) == 0 {
		if len(mediaIDs) > 0 {
			posts = []string{""}
		} else {
			return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "tweet text or media must not be empty")
		}
	}
	threadIDs := make([]string, 0, len(posts))
	prevID := ""
	if req.ReplyTo != nil {
		prevID = req.ReplyTo.ID
	}
	for i, text := range posts {
		var mids []string
		if i == 0 {
			mids = mediaIDs
		}
		id, err := d.postSingleTweet(ctx, text, prevID, mids, req.Extras)
		if err != nil {
			return domain.Publication{}, err
		}
		threadIDs = append(threadIDs, id)
		prevID = id
	}
	rootID := threadIDs[0]
	now := d.Now()
	pubExtras := domain.Extras{"x.tweet_id": rootID}
	if len(threadIDs) > 1 {
		pubExtras["x.thread_ids"] = threadIDs
	}
	return domain.Publication{
		Subject:       domain.PublicationSubject(rootID, ""),
		PublicationID: rootID,
		DraftID:       req.DraftID,
		AccountID:     d.Config().AccountID,
		Platform:      Platform,
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		RemoteID:      rootID,
		RemoteURL:     "https://x.com/i/status/" + rootID,
		Title:         req.Title,
		Body:          req.Body,
		Media:         resolvedMedia,
		Tags:          req.Tags,
		PublishedAt:   now,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        pubExtras,
	}, nil
}

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	if req.Target.ID == "" {
		return provider.ListCommentsResult{}, domain.WrapError(domain.ErrInvalidArgument, "target id (conversation tweet_id) must not be empty")
	}
	q := url.Values{
		"query":        {"conversation_id:" + req.Target.ID},
		"tweet.fields": {"id,text,author_id,created_at,public_metrics"},
	}
	if req.PageSize > 0 {
		q.Set("max_results", strconv.Itoa(int(req.PageSize)))
	}
	if req.PageToken != "" {
		q.Set("next_token", req.PageToken)
	}
	var resp struct {
		Data []struct {
			ID            string `json:"id"`
			Text          string `json:"text"`
			AuthorID      string `json:"author_id"`
			CreatedAt     string `json:"created_at"`
			PublicMetrics *struct {
				LikeCount  int64 `json:"like_count"`
				ReplyCount int64 `json:"reply_count"`
			} `json:"public_metrics,omitempty"`
		} `json:"data"`
		Meta struct {
			NextToken string `json:"next_token"`
		} `json:"meta"`
	}
	if err := d.callAPI(ctx, http.MethodGet, "/2/tweets/search/recent", q, nil, &resp); err != nil {
		return provider.ListCommentsResult{}, err
	}
	out := make([]domain.Comment, 0, len(resp.Data))
	for _, tw := range resp.Data {
		ts, _ := time.Parse(time.RFC3339, tw.CreatedAt)
		c := domain.Comment{
			Subject:   domain.CommentSubject(req.Target.ID, tw.ID),
			CommentID: tw.ID,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Target:    req.Target,
			AuthorID:  tw.AuthorID,
			Text:      tw.Text,
			CreatedAt: ts,
		}
		if tw.PublicMetrics != nil {
			c.LikeCount = tw.PublicMetrics.LikeCount
			c.ReplyCount = tw.PublicMetrics.ReplyCount
		}
		out = append(out, c)
	}
	return provider.ListCommentsResult{Comments: out, NextPageToken: resp.Meta.NextToken}, nil
}

func (d *Driver) PostComment(ctx context.Context, req provider.PostCommentRequest) (domain.Comment, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.Comment{}, err
	}
	targetTweet := req.ParentCommentID
	if targetTweet == "" {
		targetTweet = req.Target.ID
	}
	if targetTweet == "" || (strings.TrimSpace(req.Text) == "" && len(req.Media) == 0) {
		return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, "target id and text or media must not be empty")
	}
	var mediaIDs []string
	var resolvedMedia []domain.MediaRef
	for _, m := range req.Media {
		mid, resolvedRef, err := d.resolveXMediaID(ctx, m, "tweet")
		if err != nil {
			return domain.Comment{}, err
		}
		mediaIDs = append(mediaIDs, mid)
		resolvedMedia = append(resolvedMedia, resolvedRef)
	}
	replyID, err := d.postSingleTweet(ctx, req.Text, targetTweet, mediaIDs, req.Extras)
	if err != nil {
		return domain.Comment{}, err
	}
	meID, _ := d.ensureMeID(ctx)
	return domain.Comment{
		Subject:         domain.CommentSubject(req.Target.ID, replyID),
		CommentID:       replyID,
		AccountID:       d.Config().AccountID,
		Platform:        Platform,
		Target:          req.Target,
		ParentCommentID: targetTweet,
		AuthorID:        meID,
		Text:            req.Text,
		Media:           resolvedMedia,
		CreatedAt:       d.Now(),
	}, nil
}

// -----------------------------------------------------------------------------
// 6. InteractionPort (likes/retweets, delete tweet/reply/bookmark)
// -----------------------------------------------------------------------------

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return false, err
	}
	if req.Subject.ID == "" {
		return false, domain.WrapError(domain.ErrInvalidArgument, "tweet id must not be empty")
	}
	meID, err := d.ensureMeID(ctx)
	if err != nil {
		return false, err
	}
	kind := strings.ToLower(strings.TrimSpace(req.Reaction))
	isRetweet := kind == "retweet" || kind == "repost"
	if isRetweet {
		if req.Active {
			if err := d.callAPI(ctx, http.MethodPost, fmt.Sprintf("/2/users/%s/retweets", url.PathEscape(meID)), nil, map[string]string{"tweet_id": req.Subject.ID}, nil); err != nil {
				return false, err
			}
			return true, nil
		}
		if err := d.callAPI(ctx, http.MethodDelete, fmt.Sprintf("/2/users/%s/retweets/%s", url.PathEscape(meID), url.PathEscape(req.Subject.ID)), nil, nil, nil); err != nil {
			return false, err
		}
		return false, nil
	}
	if req.Active {
		if err := d.callAPI(ctx, http.MethodPost, fmt.Sprintf("/2/users/%s/likes", url.PathEscape(meID)), nil, map[string]string{"tweet_id": req.Subject.ID}, nil); err != nil {
			return false, err
		}
		return true, nil
	}
	if err := d.callAPI(ctx, http.MethodDelete, fmt.Sprintf("/2/users/%s/likes/%s", url.PathEscape(meID), url.PathEscape(req.Subject.ID)), nil, nil, nil); err != nil {
		return false, err
	}
	return false, nil
}

func (d *Driver) DeleteSubject(ctx context.Context, req provider.DeleteSubjectRequest) error {
	if err := d.RequireAuthenticated(); err != nil {
		return err
	}
	switch req.Subject.Kind {
	case domain.SubjectPublication, domain.SubjectComment:
		return d.callAPI(ctx, http.MethodDelete, "/2/tweets/"+url.PathEscape(req.Subject.ID), nil, nil, nil)
	case domain.SubjectCollection:
		meID, err := d.ensureMeID(ctx)
		if err != nil {
			return err
		}
		return d.callAPI(ctx, http.MethodDelete, fmt.Sprintf("/2/users/%s/bookmarks/%s", url.PathEscape(meID), url.PathEscape(req.Subject.ID)), nil, nil, nil)
	default:
		return domain.WrapError(domain.ErrUnsupportedCapability, "unsupported delete kind: "+string(req.Subject.Kind))
	}
}

// -----------------------------------------------------------------------------
// 7. CollectionPort (bookmarks)
// -----------------------------------------------------------------------------

func (d *Driver) ListCollections(ctx context.Context, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	meID, err := d.ensureMeID(ctx)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	q := url.Values{"tweet.fields": {"id,text,created_at,author_id"}}
	if req.PageSize > 0 {
		q.Set("max_results", strconv.Itoa(int(req.PageSize)))
	}
	if req.PageToken != "" {
		q.Set("pagination_token", req.PageToken)
	}
	var resp struct {
		Data []struct {
			ID        string `json:"id"`
			Text      string `json:"text"`
			CreatedAt string `json:"created_at"`
		} `json:"data"`
		Meta struct {
			NextToken string `json:"next_token"`
		} `json:"meta"`
	}
	if err := d.callAPI(ctx, http.MethodGet, fmt.Sprintf("/2/users/%s/bookmarks", url.PathEscape(meID)), q, nil, &resp); err != nil {
		return provider.ListCollectionsResult{}, err
	}
	items := make([]domain.CollectionItem, 0, len(resp.Data))
	for _, b := range resp.Data {
		ts, _ := time.Parse(time.RFC3339, b.CreatedAt)
		items = append(items, domain.CollectionItem{
			Subject:   domain.CollectionSubject(b.ID),
			ItemID:    b.ID,
			AccountID: d.Config().AccountID,
			Platform:  Platform,
			Kind:      "bookmark",
			Text:      b.Text,
			URL:       "https://x.com/i/status/" + b.ID,
			CreatedAt: ts,
		})
	}
	return provider.ListCollectionsResult{Items: items, NextPageToken: resp.Meta.NextToken}, nil
}

func (d *Driver) GetCollection(ctx context.Context, subject domain.SubjectRef) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	if subject.ID == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "bookmark tweet id must not be empty")
	}
	var resp struct {
		Data struct {
			ID        string `json:"id"`
			Text      string `json:"text"`
			CreatedAt string `json:"created_at"`
		} `json:"data"`
	}
	if err := d.callAPI(ctx, http.MethodGet, "/2/tweets/"+url.PathEscape(subject.ID), url.Values{"tweet.fields": {"id,text,created_at,author_id"}}, nil, &resp); err != nil {
		return domain.CollectionItem{}, err
	}
	if resp.Data.ID == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("bookmark tweet %q not found", subject.ID))
	}
	ts, _ := time.Parse(time.RFC3339, resp.Data.CreatedAt)
	src := domain.PublicationSubject(resp.Data.ID, "")
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(resp.Data.ID),
		ItemID:    resp.Data.ID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Kind:      "bookmark",
		Text:      resp.Data.Text,
		Source:    &src,
		URL:       "https://x.com/i/status/" + resp.Data.ID,
		CreatedAt: ts,
	}, nil
}

func (d *Driver) SaveCollection(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.CollectionItem{}, err
	}
	if req.Source == nil || req.Source.ID == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "bookmark requires source publication subject")
	}
	meID, err := d.ensureMeID(ctx)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	if err := d.callAPI(ctx, http.MethodPost, fmt.Sprintf("/2/users/%s/bookmarks", url.PathEscape(meID)), nil, map[string]string{"tweet_id": req.Source.ID}, nil); err != nil {
		return domain.CollectionItem{}, err
	}
	return domain.CollectionItem{
		Subject:   domain.CollectionSubject(req.Source.ID),
		ItemID:    req.Source.ID,
		AccountID: d.Config().AccountID,
		Platform:  Platform,
		Kind:      "bookmark",
		URL:       "https://x.com/i/status/" + req.Source.ID,
		CreatedAt: d.Now(),
	}, nil
}

// -----------------------------------------------------------------------------
// 8. MediaPort (Chunked INIT / APPEND / FINALIZE)
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MediaRef{}, err
	}
	var (
		data     []byte
		mimeType string
		filename string
		err      error
	)
	if req.Reader != nil {
		data, err = providerkit.ReadBounded(req.Reader, maxXUploadMediaBytes)
		mimeType = req.Meta.MimeType
		filename = req.Meta.Filename
	} else {
		if err := req.Ref.Validate(); err != nil {
			return domain.MediaRef{}, err
		}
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
			data, err = providerkit.ReadBounded(rc, maxXUploadMediaBytes)
			if mimeType == "" {
				mimeType = meta.MimeType
			}
			if filename == "" {
				filename = meta.Filename
			}
		case domain.MediaRefStateRemoteURL:
			var meta domain.BlobMeta
			data, meta, err = providerkit.FetchSafeURL(ctx, d.safeMediaClient(), req.Ref.RemoteURL, maxXUploadMediaBytes)
			if mimeType == "" {
				mimeType = meta.MimeType
			}
		}
	}
	if err != nil {
		return domain.MediaRef{}, err
	}
	if int64(len(data)) > maxXUploadMediaBytes {
		return domain.MediaRef{}, domain.WrapError(domain.ErrPayloadTooLarge, "x media payload exceeds 50 MiB limit")
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	uploadURL := d.uploadBaseURL + "/1.1/media/upload.json"
	category := "tweet_image"
	if strings.EqualFold(req.Purpose, "dm") || strings.EqualFold(req.Purpose, "message") {
		if strings.HasPrefix(mimeType, "video/") {
			category = "dm_video"
		} else if mimeType == "image/gif" {
			category = "dm_gif"
		} else {
			category = "dm_image"
		}
	} else if strings.HasPrefix(mimeType, "video/") {
		category = "tweet_video"
	} else if mimeType == "image/gif" {
		category = "tweet_gif"
	}
	var initResp struct {
		MediaIDString string `json:"media_id_string"`
	}
	if err := d.postUploadForm(ctx, uploadURL, url.Values{
		"command":        {"INIT"},
		"total_bytes":    {strconv.Itoa(len(data))},
		"media_type":     {mimeType},
		"media_category": {category},
	}, &initResp); err != nil {
		return domain.MediaRef{}, err
	}
	if initResp.MediaIDString == "" {
		return domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "x media INIT returned empty media_id_string", domain.WithRetryable(true, 0))
	}
	chunkSize := d.uploadChunkBytes
	for segIdx, offset := 0, 0; offset < len(data); segIdx, offset = segIdx+1, offset+chunkSize {
		end := offset + chunkSize
		if end > len(data) {
			end = len(data)
		}
		if err := d.postUploadAppend(ctx, uploadURL, initResp.MediaIDString, segIdx, filename, data[offset:end]); err != nil {
			return domain.MediaRef{}, err
		}
	}
	var finResp struct {
		ProcessingInfo *struct {
			State string `json:"state"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error,omitempty"`
		} `json:"processing_info,omitempty"`
	}
	if err := d.postUploadForm(ctx, uploadURL, url.Values{"command": {"FINALIZE"}, "media_id": {initResp.MediaIDString}}, &finResp); err != nil {
		return domain.MediaRef{}, err
	}
	if finResp.ProcessingInfo != nil && finResp.ProcessingInfo.State == "failed" {
		errMsg := "x media processing failed"
		if finResp.ProcessingInfo.Error != nil && finResp.ProcessingInfo.Error.Message != "" {
			errMsg = finResp.ProcessingInfo.Error.Message
		}
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, errMsg)
	}
	return domain.MediaRef{
		ProviderMediaID: initResp.MediaIDString,
		MimeType:        mimeType,
		Filename:        filename,
		SizeBytes:       int64(len(data)),
		Extras:          req.Ref.Extras.Merge(domain.Extras{"x.media_id": initResp.MediaIDString}),
	}, nil
}

func (d *Driver) postUploadForm(ctx context.Context, uploadURL string, form url.Values, out any) error {
	encoded := form.Encode()
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := d.oauth.AccessToken(ctx)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, strings.NewReader(encoded))
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build upload request: %v", err))
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := d.httpClient.Do(req)
		if err != nil {
			return wrapTransportError(err)
		}
		raw, readErr := providerkit.ReadBounded(resp.Body, 4<<20)
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 && d.tryRefreshAfter401(ctx, tok) {
			continue
		}
		if resp.StatusCode >= 400 {
			return mapXError(resp.StatusCode, resp.Header, raw, d.Now())
		}
		if out != nil && len(raw) > 0 {
			if err := json.Unmarshal(raw, out); err != nil {
				return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("decode upload response: %v", err), domain.WithRetryable(true, 0))
			}
		}
		return nil
	}
	return domain.WrapError(domain.ErrAuthRequired, "x.api_v2 upload OAuth token refresh retry exhausted")
}

func (d *Driver) postUploadAppend(ctx context.Context, uploadURL, mediaID string, segmentIndex int, filename string, chunk []byte) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("command", "APPEND")
	_ = mw.WriteField("media_id", mediaID)
	_ = mw.WriteField("segment_index", strconv.Itoa(segmentIndex))
	if filename == "" {
		filename = "chunk.bin"
	}
	fw, err := mw.CreateFormFile("media", filename)
	if err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("create append multipart: %v", err))
	}
	if _, err := fw.Write(chunk); err != nil {
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("write append chunk: %v", err))
	}
	_ = mw.Close()
	payloadBytes := buf.Bytes()
	contentType := mw.FormDataContentType()
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := d.oauth.AccessToken(ctx)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, bytes.NewReader(payloadBytes))
		if err != nil {
			return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build append request: %v", err))
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", contentType)
		resp, err := d.httpClient.Do(req)
		if err != nil {
			return wrapTransportError(err)
		}
		raw, _ := providerkit.ReadBounded(resp.Body, 4<<20)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 && d.tryRefreshAfter401(ctx, tok) {
			continue
		}
		if resp.StatusCode >= 400 {
			return mapXError(resp.StatusCode, resp.Header, raw, d.Now())
		}
		return nil
	}
	return domain.WrapError(domain.ErrAuthRequired, "x.api_v2 append OAuth token refresh retry exhausted")
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if ref.State() == domain.MediaRefStateInline {
		sum := sha256.Sum256(ref.InlineBytes)
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			AccountID:  d.Config().AccountID,
			MimeType:   ref.MimeType,
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
		}, nil
	}
	if ref.State() == domain.MediaRefStateBlob {
		return d.Host().OpenMedia(ctx, ref)
	}
	if ref.RemoteURL == "" {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "DownloadMedia requires remote_url, inline_bytes, or stored blob_sha256")
	}
	data, meta, err := providerkit.FetchSafeURL(ctx, d.safeMediaClient(), ref.RemoteURL, maxXUploadMediaBytes)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	meta.AccountID = d.Config().AccountID
	meta.Filename = ref.Filename
	return io.NopCloser(bytes.NewReader(data)), meta, nil
}

func (d *Driver) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref.Clone(), nil
}

// -----------------------------------------------------------------------------
// 9. InsightPort
// -----------------------------------------------------------------------------

func (d *Driver) GetMetrics(ctx context.Context, req provider.GetMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.RequireAuthenticated(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	switch req.Subject.Kind {
	case domain.SubjectSelf, domain.SubjectUnspecified:
		me, err := d.fetchMe(ctx)
		if err != nil {
			return domain.MetricSnapshot{}, err
		}
		counters := map[string]float64{}
		if me.PublicMetrics != nil {
			counters["followers_count"] = me.PublicMetrics.FollowersCount
			counters["following_count"] = me.PublicMetrics.FollowingCount
			counters["tweet_count"] = me.PublicMetrics.TweetCount
			counters["listed_count"] = me.PublicMetrics.ListedCount
			counters["like_count"] = me.PublicMetrics.LikeCount
		}
		return domain.MetricSnapshot{Subject: domain.SelfSubject(), AccountID: d.Config().AccountID, Platform: Platform, CapturedAt: d.Now(), Counters: counters}, nil
	case domain.SubjectPublication:
		if req.Subject.ID == "" {
			return domain.MetricSnapshot{}, domain.WrapError(domain.ErrInvalidArgument, "tweet id must not be empty")
		}
		var resp struct {
			Data struct {
				PublicMetrics *struct {
					RetweetCount    float64 `json:"retweet_count"`
					ReplyCount      float64 `json:"reply_count"`
					LikeCount       float64 `json:"like_count"`
					QuoteCount      float64 `json:"quote_count"`
					BookmarkCount   float64 `json:"bookmark_count"`
					ImpressionCount float64 `json:"impression_count"`
				} `json:"public_metrics,omitempty"`
			} `json:"data"`
		}
		if err := d.callAPI(ctx, http.MethodGet, "/2/tweets/"+url.PathEscape(req.Subject.ID), url.Values{"tweet.fields": {"public_metrics"}}, nil, &resp); err != nil {
			return domain.MetricSnapshot{}, err
		}
		counters := map[string]float64{}
		if resp.Data.PublicMetrics != nil {
			counters["retweet_count"] = resp.Data.PublicMetrics.RetweetCount
			counters["reply_count"] = resp.Data.PublicMetrics.ReplyCount
			counters["like_count"] = resp.Data.PublicMetrics.LikeCount
			counters["quote_count"] = resp.Data.PublicMetrics.QuoteCount
			counters["bookmark_count"] = resp.Data.PublicMetrics.BookmarkCount
			counters["impression_count"] = resp.Data.PublicMetrics.ImpressionCount
		}
		return domain.MetricSnapshot{Subject: req.Subject, AccountID: d.Config().AccountID, Platform: Platform, CapturedAt: d.Now(), Counters: counters}, nil
	default:
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported metrics subject: "+string(req.Subject.Kind))
	}
}
