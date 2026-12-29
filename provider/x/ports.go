package x

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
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
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// AuthPort (OAuth 2.0 PKCE S256)
// -----------------------------------------------------------------------------

func randomBase64URL(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("generate random bytes: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func computePKCES256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (d *Driver) broadcastAuthLocked(sess *xAuthSession, ch domain.AuthChallenge) {
	sess.challenge = ch
	for w := range sess.watchers {
		select {
		case w.ch <- ch:
		default:
		}
		if ch.Kind == domain.AuthStepKindCompleted || ch.Kind == domain.AuthStepKindFailed {
			w.close()
			delete(sess.watchers, w)
		}
	}
}

func (d *Driver) StartAuth(ctx context.Context, req provider.StartAuthRequest) (domain.AuthChallenge, error) {
	d.mu.RLock()
	started := d.started
	clientID := d.clientID
	redirectURI := d.redirectURI
	scopes := d.scopes
	authBase := d.authorizeURL
	d.mu.RUnlock()

	if !started {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "x.api_v2 driver must be started before StartAuth")
	}
	if clientID == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "x.api_v2 client_id is required for OAuth 2.0 PKCE")
	}
	if r := configString(req.Params, "redirect_uri"); r != "" {
		redirectURI = r
	}
	if redirectURI == "" {
		redirectURI = "http://localhost/oauth/callback/x"
	}
	if s := configString(req.Params, "scopes"); s != "" {
		scopes = s
	}

	verifier, err := randomBase64URL(32)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	state, err := randomBase64URL(18)
	if err != nil {
		return domain.AuthChallenge{}, err
	}
	challenge := computePKCES256(verifier)

	u, err := url.Parse(authBase)
	if err != nil {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid authorize_url %q: %v", authBase, err))
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", scopes)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "x.api_v2 driver must be started before StartAuth")
	}
	sessID := d.nextIDLocked("x-oauth")
	ch := domain.AuthChallenge{
		SessionID:   sessID,
		AccountID:   d.cfg.AccountID,
		Kind:        domain.AuthStepKindOAuthURL,
		Prompt:      "Authorize X account via OAuth 2.0 PKCE and submit the returned authorization code",
		OAuthURL:    u.String(),
		ChallengeID: state,
		ExpiresAt:   d.now().Add(10 * time.Minute),
		Extras: domain.Extras{
			"x.code_challenge":        challenge,
			"x.code_challenge_method": "S256",
			"x.state":                 state,
		},
	}
	d.authSessions[sessID] = &xAuthSession{
		state:        state,
		codeVerifier: verifier,
		redirectURI:  redirectURI,
		challenge:    ch,
		watchers:     make(map[*xAuthWatcher]struct{}),
	}
	return ch, nil
}

func (d *Driver) SubmitAuth(ctx context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	if err := d.requireStarted(); err != nil {
		return domain.AuthChallenge{}, err
	}
	d.mu.RLock()
	gen := d.lifeGen
	sess, ok := d.authSessions[sub.SessionID]
	if !ok {
		d.mu.RUnlock()
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("auth session %q not found", sub.SessionID))
	}
	expectedState := sess.state
	verifier := sess.codeVerifier
	redirectURI := sess.redirectURI
	clientID := d.clientID
	d.mu.RUnlock()

	if state := strings.TrimSpace(sub.Fields["state"]); state != "" && state != expectedState {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrPermissionDenied, "OAuth 2.0 state mismatch")
	}
	code := strings.TrimSpace(sub.Code)
	if code == "" {
		code = strings.TrimSpace(sub.Fields["code"])
	}
	if code == "" {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrInvalidArgument, "authorization code must not be empty")
	}

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	}
	tokResp, err := d.exchangeTokenForm(ctx, form)
	if err != nil {
		return domain.AuthChallenge{}, err
	}

	d.mu.Lock()
	if !d.started || d.lifeGen != gen {
		d.mu.Unlock()
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "x.api_v2 driver stopped during SubmitAuth")
	}
	d.accessToken = tokResp.AccessToken
	if tokResp.RefreshToken != "" {
		d.refreshToken = tokResp.RefreshToken
	}
	if tokResp.ExpiresIn > 0 {
		d.tokenExpiry = d.now().Add(time.Duration(tokResp.ExpiresIn)*time.Second - 30*time.Second)
	}
	d.mu.Unlock()

	me, err := d.fetchMe(ctx)
	if err != nil {
		return domain.AuthChallenge{}, err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started || d.lifeGen != gen {
		return domain.AuthChallenge{}, domain.WrapError(domain.ErrAccountNotReady, "x.api_v2 driver stopped during SubmitAuth")
	}
	d.me = &me
	d.status = domain.AccountStatusOnline
	d.statusMsg = fmt.Sprintf("online as @%s", me.Username)

	acc := domain.Account{
		AccountID:   d.cfg.AccountID,
		ProviderID:  d.desc.Type,
		Platform:    Platform,
		DisplayName: me.Name,
		Handle:      "@" + me.Username,
		AvatarURL:   me.ProfileImageURL,
		Status:      d.status,
		UpdatedAt:   d.now(),
	}
	ch := domain.AuthChallenge{
		SessionID: sub.SessionID,
		AccountID: d.cfg.AccountID,
		Kind:      domain.AuthStepKindCompleted,
		Prompt:    "X OAuth 2.0 PKCE authentication completed",
		Account:   &acc,
		Extras: domain.Extras{
			"x.access_token":  d.accessToken,
			"x.refresh_token": d.refreshToken,
			"x.user_id":       me.ID,
		},
	}
	d.broadcastAuthLocked(sess, ch)
	d.emitEventLocked(domain.EventEnvelope{
		Topic:   "event.account.status",
		Account: &acc,
	})
	return ch, nil
}

func (d *Driver) WatchAuth(ctx context.Context, sessionID string) (<-chan domain.AuthChallenge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := d.requireStarted(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	sess, ok := d.authSessions[sessionID]
	if !ok {
		d.mu.Unlock()
		return nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("auth session %q not found", sessionID))
	}
	w := &xAuthWatcher{
		ch:   make(chan domain.AuthChallenge, 8),
		done: make(chan struct{}),
	}
	cur := sess.challenge
	w.ch <- cur
	if cur.Kind == domain.AuthStepKindCompleted || cur.Kind == domain.AuthStepKindFailed {
		w.close()
		d.mu.Unlock()
		return w.ch, nil
	}
	sess.watchers[w] = struct{}{}
	d.mu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
			d.mu.Lock()
			delete(sess.watchers, w)
			d.mu.Unlock()
			w.close()
		case <-w.done:
		}
	}()
	return w.ch, nil
}

func (d *Driver) Logout(ctx context.Context) error {
	if err := d.requireStarted(); err != nil {
		return err
	}
	d.mu.RLock()
	tok := d.accessToken
	clientID := d.clientID
	clientSecret := d.clientSecret
	d.mu.RUnlock()

	if tok != "" {
		form := url.Values{
			"token":           {tok},
			"token_type_hint": {"access_token"},
			"client_id":       {clientID},
		}
		if req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.apiBaseURL+"/2/oauth2/revoke", strings.NewReader(form.Encode())); err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if clientSecret != "" {
				req.SetBasicAuth(clientID, clientSecret)
			}
			if resp, err := d.httpClient.Do(req); err == nil {
				resp.Body.Close()
			}
		}
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.accessToken = ""
	d.refreshToken = ""
	d.tokenExpiry = time.Time{}
	d.me = nil
	if d.started {
		d.status = domain.AccountStatusLoggedOut
		d.statusMsg = "logged out"
		acc := domain.Account{
			AccountID:  d.cfg.AccountID,
			ProviderID: d.desc.Type,
			Platform:   Platform,
			Status:     d.status,
			UpdatedAt:  d.now(),
		}
		d.emitEventLocked(domain.EventEnvelope{
			Topic:   "event.account.status",
			Account: &acc,
		})
	}
	return nil
}

// -----------------------------------------------------------------------------
// MessagingPort (X Direct Messages v2)
// -----------------------------------------------------------------------------

func (d *Driver) SendMessage(ctx context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Message{}, err
	}
	if req.TargetID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id (participant_id) must not be empty")
	}
	return d.sendDM(ctx, req.TargetID, req.Text, req.Media, "")
}

func (d *Driver) ReplyMessage(_ context.Context, _ provider.ReplyMessageRequest) (domain.Message, error) {
	return domain.Message{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"x.api_v2 DM API does not support native message reply quoting; use SendMessage",
	)
}

func (d *Driver) resolveXMediaID(ctx context.Context, m domain.MediaRef, purpose string) (string, domain.MediaRef, error) {
	if mid, ok := m.Extras.GetString("x.media_id"); ok && mid != "" {
		return mid, m, nil
	}
	uploaded, err := d.UploadMedia(ctx, provider.UploadMediaRequest{Ref: m, Purpose: purpose})
	if err != nil {
		return "", domain.MediaRef{}, err
	}
	mid, _ := uploaded.Extras.GetString("x.media_id")
	if mid == "" {
		return "", domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "x UploadMedia returned empty x.media_id")
	}
	return mid, uploaded, nil
}

func (d *Driver) sendDM(ctx context.Context, participantID, text string, media []domain.MediaRef, replyToID string) (domain.Message, error) {
	payload := map[string]any{}
	if text != "" {
		payload["text"] = text
	}
	var outMedia []domain.MediaRef
	if len(media) > 0 {
		attachments := make([]map[string]string, 0, len(media))
		outMedia = make([]domain.MediaRef, 0, len(media))
		for _, m := range media {
			mid, resolvedRef, err := d.resolveXMediaID(ctx, m, "dm")
			if err != nil {
				return domain.Message{}, err
			}
			attachments = append(attachments, map[string]string{"media_id": mid})
			outMedia = append(outMedia, resolvedRef)
		}
		if len(attachments) > 0 {
			payload["attachments"] = attachments
		}
	}
	if len(payload) == 0 {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "DM requires non-empty text or media attachment")
	}

	var resp struct {
		Data struct {
			DMConversationID string `json:"dm_conversation_id"`
			DMEventID        string `json:"dm_event_id"`
		} `json:"data"`
	}
	apiPath := fmt.Sprintf("/2/dm_conversations/with/%s/messages", url.PathEscape(participantID))
	if err := d.callAPI(ctx, http.MethodPost, apiPath, nil, payload, &resp); err != nil {
		return domain.Message{}, err
	}

	meID, _ := d.ensureMeID(ctx)
	now := d.now()
	d.mu.Lock()
	d.targets[participantID] = domain.Target{
		TargetID:       participantID,
		AccountID:      d.cfg.AccountID,
		Platform:       Platform,
		Kind:           domain.TargetKindUser,
		Name:           participantID,
		LastActivityAt: now,
		Extras:         domain.Extras{"x.dm_conversation_id": resp.Data.DMConversationID},
	}
	d.mu.Unlock()

	msgKind := domain.MessageKindText
	if len(outMedia) > 0 {
		if strings.HasPrefix(outMedia[0].MimeType, "video/") {
			msgKind = domain.MessageKindVideo
		} else if strings.HasPrefix(outMedia[0].MimeType, "image/") {
			msgKind = domain.MessageKindImage
		} else {
			msgKind = domain.MessageKindFile
		}
	}

	return domain.Message{
		MessageID:        resp.Data.DMEventID,
		AccountID:        d.cfg.AccountID,
		Platform:         Platform,
		TargetID:         participantID,
		TargetKind:       domain.TargetKindUser,
		SenderID:         meID,
		Kind:             msgKind,
		Text:             text,
		Media:            outMedia,
		ReplyToMessageID: replyToID,
		IsOutgoing:       true,
		Timestamp:        now,
		Extras:           domain.Extras{"x.dm_conversation_id": resp.Data.DMConversationID},
	}, nil
}

func (d *Driver) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListMessagesResult{}, err
	}
	q := url.Values{
		"dm_event.fields": {"id,text,sender_id,dm_conversation_id,created_at,event_type"},
	}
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
	out := make([]domain.Message, 0, len(resp.Data))
	for _, ev := range resp.Data {
		if req.TargetID != "" && ev.DMConversationID != req.TargetID && ev.SenderID != req.TargetID {
			continue
		}
		ts, _ := time.Parse(time.RFC3339, ev.CreatedAt)
		out = append(out, domain.Message{
			MessageID:  ev.ID,
			AccountID:  d.cfg.AccountID,
			Platform:   Platform,
			TargetID:   ev.DMConversationID,
			TargetKind: domain.TargetKindUser,
			SenderID:   ev.SenderID,
			Kind:       domain.MessageKindText,
			Text:       ev.Text,
			IsOutgoing: meID != "" && ev.SenderID == meID,
			Timestamp:  ts,
			Extras:     domain.Extras{"x.dm_conversation_id": ev.DMConversationID},
		})
	}
	return provider.ListMessagesResult{
		Messages:      out,
		NextPageToken: resp.Meta.NextToken,
	}, nil
}

func (d *Driver) RecallMessage(ctx context.Context, req provider.RecallMessageRequest) error {
	return domain.WrapError(
		domain.ErrUnsupportedCapability,
		"x.api_v2 does not support deleting sent direct messages via standard v2 DM API",
		domain.WithRemediation("X Direct Messages cannot be recalled after delivery."),
	)
}

func (d *Driver) EditMessage(ctx context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"x.api_v2 does not support editing direct messages",
		domain.WithRemediation("Send a follow-up DM via SendMessage."),
	)
}

func (d *Driver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	return nil, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"x.api_v2 does not support native DM forwarding",
		domain.WithRemediation("Invoke SendMessage for each destination participant."),
	)
}

func (d *Driver) MarkRead(ctx context.Context, req provider.MarkReadRequest) error {
	return domain.WrapError(
		domain.ErrUnsupportedCapability,
		"x.api_v2 does not expose DM mark-read endpoints",
		domain.WithRemediation("Track read watermarks in Society's EventStore."),
	)
}

// -----------------------------------------------------------------------------
// DirectoryPort (/2/users/me, /2/users/by/username/:username, /2/users/:id)
// -----------------------------------------------------------------------------

func (d *Driver) userToContact(u xUser) domain.Contact {
	handle := ""
	if u.Username != "" {
		handle = "@" + u.Username
	}
	return domain.Contact{
		ContactID: u.ID,
		AccountID: d.cfg.AccountID,
		Platform:  Platform,
		Name:      u.Name,
		Handle:    handle,
		AvatarURL: u.ProfileImageURL,
		Bio:       u.Description,
		UpdatedAt: d.now(),
	}
}

func (d *Driver) ListTargets(ctx context.Context, req provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListTargetsResult{}, err
	}
	d.mu.RLock()
	targets := make([]domain.Target, 0, len(d.targets))
	q := strings.ToLower(strings.TrimSpace(req.Query))
	for _, tgt := range d.targets {
		if req.Kind != "" && tgt.Kind != req.Kind {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(tgt.Name), q) && !strings.Contains(strings.ToLower(tgt.TargetID), q) {
			continue
		}
		targets = append(targets, tgt)
	}
	d.mu.RUnlock()

	slices.SortFunc(targets, func(a, b domain.Target) int { return strings.Compare(a.TargetID, b.TargetID) })
	if req.PageSize > 0 && int32(len(targets)) > req.PageSize {
		targets = targets[:req.PageSize]
	}
	return provider.ListTargetsResult{Targets: targets}, nil
}

func (d *Driver) GetContact(ctx context.Context, contactID string) (domain.Contact, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Contact{}, err
	}
	if contactID == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrInvalidArgument, "contact_id must not be empty")
	}

	q := url.Values{"user.fields": {"id,name,username,description,profile_image_url"}}
	var apiPath string
	switch {
	case contactID == "me":
		apiPath = "/2/users/me"
	case strings.HasPrefix(contactID, "@"):
		apiPath = "/2/users/by/username/" + url.PathEscape(strings.TrimPrefix(contactID, "@"))
	case isAllDigits(contactID):
		apiPath = "/2/users/" + url.PathEscape(contactID)
	default:
		apiPath = "/2/users/by/username/" + url.PathEscape(contactID)
	}

	var resp struct {
		Data xUser `json:"data"`
	}
	if err := d.callAPI(ctx, http.MethodGet, apiPath, q, nil, &resp); err != nil {
		return domain.Contact{}, err
	}
	if resp.Data.ID == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x user %q not found", contactID))
	}
	c := d.userToContact(resp.Data)
	d.mu.Lock()
	d.contacts[c.ContactID] = c
	d.mu.Unlock()
	return c, nil
}

func (d *Driver) SearchContacts(ctx context.Context, req provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.SearchContactsResult{}, err
	}
	query := strings.TrimSpace(strings.TrimPrefix(req.Query, "@"))
	if query != "" {
		c, err := d.GetContact(ctx, "@"+query)
		if err != nil {
			return provider.SearchContactsResult{}, err
		}
		return provider.SearchContactsResult{Contacts: []domain.Contact{c}}, nil
	}

	me, err := d.fetchMe(ctx)
	if err != nil {
		return provider.SearchContactsResult{}, err
	}
	return provider.SearchContactsResult{Contacts: []domain.Contact{d.userToContact(me)}}, nil
}

func (d *Driver) SetContactAlias(ctx context.Context, contactID, alias string) (domain.Contact, error) {
	return domain.Contact{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"x.api_v2 does not support custom contact aliases",
		domain.WithRemediation("Store display aliases in Society local metadata."),
	)
}

func (d *Driver) SyncDirectory(ctx context.Context, req provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	return provider.SyncDirectoryResult{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"x.api_v2 does not support bulk contact directory sync",
		domain.WithRemediation("Look up specific users with GetContact by username or ID."),
	)
}

func (d *Driver) HandleFriendship(ctx context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return provider.HandleFriendshipResult{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"x.api_v2 HandleFriendship is not enabled",
		domain.WithRemediation("X uses asymmetric follow relationships rather than friend approvals."),
	)
}

// -----------------------------------------------------------------------------
// PublishingPort (/2/tweets single tweet & multi-tweet Thread + delete)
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
		payload["poll"] = map[string]any{
			"options":          opts,
			"duration_minutes": dur,
		}
	}

	var resp struct {
		Data struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		} `json:"data"`
	}
	if err := d.callAPI(ctx, http.MethodPost, "/2/tweets", nil, payload, &resp); err != nil {
		return "", err
	}
	return resp.Data.ID, nil
}

func (d *Driver) PublishContent(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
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

	// Build ordered posts (1 post for single tweet, N posts for Thread).
	var posts []string
	if tp, ok := req.Extras.GetStringSlice("x.thread_posts"); ok && len(tp) > 0 {
		posts = tp
	} else if req.Kind == domain.ContentKindThread && strings.Contains(req.Body, "\n---\n") {
		for _, part := range strings.Split(req.Body, "\n---\n") {
			part = strings.TrimSpace(part)
			if part != "" {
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
	now := d.now()
	pubExtras := domain.Extras{"x.tweet_id": rootID}
	if len(threadIDs) > 1 {
		pubExtras["x.thread_ids"] = threadIDs
	}

	return domain.Publication{
		PublicationID: rootID,
		DraftID:       req.DraftID,
		AccountID:     d.cfg.AccountID,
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

func (d *Driver) SaveDraft(ctx context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"x.api_v2 does not support server-side tweet drafts",
		domain.WithRemediation("Store drafts locally in Society before calling PublishContent."),
	)
}

func (d *Driver) SchedulePublish(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"x.api_v2 does not expose scheduled tweet creation via public v2 endpoints",
		domain.WithRemediation("Use Society's scheduler seam to trigger PublishContent at ScheduledAt."),
	)
}

func (d *Driver) GetPublishStatus(ctx context.Context, publicationID string) (domain.Publication, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Publication{}, err
	}
	if publicationID == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "publication_id (tweet_id) must not be empty")
	}
	q := url.Values{"tweet.fields": {"id,text,created_at,public_metrics"}}
	var resp struct {
		Data struct {
			ID        string `json:"id"`
			Text      string `json:"text"`
			CreatedAt string `json:"created_at"`
		} `json:"data"`
	}
	if err := d.callAPI(ctx, http.MethodGet, "/2/tweets/"+url.PathEscape(publicationID), q, nil, &resp); err != nil {
		return domain.Publication{}, err
	}
	if resp.Data.ID == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("tweet %q not found", publicationID))
	}
	ts, _ := time.Parse(time.RFC3339, resp.Data.CreatedAt)
	return domain.Publication{
		PublicationID: resp.Data.ID,
		AccountID:     d.cfg.AccountID,
		Platform:      Platform,
		Kind:          domain.ContentKindPost,
		Status:        domain.PublishStatusPublished,
		RemoteID:      resp.Data.ID,
		RemoteURL:     "https://x.com/i/status/" + resp.Data.ID,
		Body:          resp.Data.Text,
		PublishedAt:   ts,
		CreatedAt:     ts,
		UpdatedAt:     d.now(),
	}, nil
}

func (d *Driver) DeletePublication(ctx context.Context, req provider.DeletePublicationRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	tweetID := req.RemoteID
	if tweetID == "" {
		tweetID = req.PublicationID
	}
	if tweetID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "tweet_id (remote_id or publication_id) must not be empty")
	}
	return d.callAPI(ctx, http.MethodDelete, "/2/tweets/"+url.PathEscape(tweetID), nil, nil, nil)
}

// -----------------------------------------------------------------------------
// EngagementPort (Replies, Likes /2/users/:id/likes, Retweets)
// -----------------------------------------------------------------------------

func (d *Driver) ListComments(ctx context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	if err := d.requireOnline(); err != nil {
		return provider.ListCommentsResult{}, err
	}
	if req.ContentID == "" {
		return provider.ListCommentsResult{}, domain.WrapError(domain.ErrInvalidArgument, "content_id (conversation tweet_id) must not be empty")
	}
	q := url.Values{
		"query":        {"conversation_id:" + req.ContentID},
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
			CommentID: tw.ID,
			AccountID: d.cfg.AccountID,
			Platform:  Platform,
			ContentID: req.ContentID,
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
	return provider.ListCommentsResult{
		Comments:      out,
		NextPageToken: resp.Meta.NextToken,
	}, nil
}

func (d *Driver) ReplyComment(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	if err := d.requireOnline(); err != nil {
		return domain.Comment{}, err
	}
	targetTweet := req.ParentCommentID
	if targetTweet == "" {
		targetTweet = req.ContentID
	}
	if targetTweet == "" || req.Text == "" {
		return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, "content_id and text must not be empty")
	}
	replyID, err := d.postSingleTweet(ctx, req.Text, targetTweet, nil, req.Extras)
	if err != nil {
		return domain.Comment{}, err
	}
	meID, _ := d.ensureMeID(ctx)
	return domain.Comment{
		CommentID:       replyID,
		AccountID:       d.cfg.AccountID,
		Platform:        Platform,
		ContentID:       req.ContentID,
		ParentCommentID: targetTweet,
		AuthorID:        meID,
		Text:            req.Text,
		CreatedAt:       d.now(),
	}, nil
}

func (d *Driver) DeleteComment(ctx context.Context, req provider.DeleteCommentRequest) error {
	if err := d.requireOnline(); err != nil {
		return err
	}
	if req.CommentID == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "comment_id (tweet_id) must not be empty")
	}
	return d.callAPI(ctx, http.MethodDelete, "/2/tweets/"+url.PathEscape(req.CommentID), nil, nil, nil)
}

func (d *Driver) PinComment(ctx context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, domain.WrapError(
		domain.ErrUnsupportedCapability,
		"x.api_v2 does not support pinning replies via API",
		domain.WithRemediation("Use X web/mobile UI to pin a reply."),
	)
}

func (d *Driver) SetReaction(ctx context.Context, req provider.SetReactionRequest) (bool, error) {
	if err := d.requireOnline(); err != nil {
		return false, err
	}
	if req.SubjectID == "" {
		return false, domain.WrapError(domain.ErrInvalidArgument, "subject_id (tweet_id) must not be empty")
	}
	meID, err := d.ensureMeID(ctx)
	if err != nil {
		return false, err
	}

	kind := strings.ToLower(strings.TrimSpace(req.Reaction))
	isRetweet := kind == "retweet" || kind == "repost" || kind == "🔁"
	if isRetweet {
		if req.Active {
			if err := d.callAPI(ctx, http.MethodPost, fmt.Sprintf("/2/users/%s/retweets", url.PathEscape(meID)), nil, map[string]string{
				"tweet_id": req.SubjectID,
			}, nil); err != nil {
				return false, err
			}
			return true, nil
		}
		if err := d.callAPI(ctx, http.MethodDelete, fmt.Sprintf("/2/users/%s/retweets/%s", url.PathEscape(meID), url.PathEscape(req.SubjectID)), nil, nil, nil); err != nil {
			return false, err
		}
		return false, nil
	}

	// Default reaction: Like / Unlike via /2/users/:id/likes
	if req.Active {
		if err := d.callAPI(ctx, http.MethodPost, fmt.Sprintf("/2/users/%s/likes", url.PathEscape(meID)), nil, map[string]string{
			"tweet_id": req.SubjectID,
		}, nil); err != nil {
			return false, err
		}
		return true, nil
	}
	if err := d.callAPI(ctx, http.MethodDelete, fmt.Sprintf("/2/users/%s/likes/%s", url.PathEscape(meID), url.PathEscape(req.SubjectID)), nil, nil, nil); err != nil {
		return false, err
	}
	return false, nil
}

// -----------------------------------------------------------------------------
// MediaPort (Chunked INIT / APPEND / FINALIZE upload)
// -----------------------------------------------------------------------------

const maxXUploadMediaBytes = 50 << 20

func normalizeResolveBlobErr(err error) error {
	return domain.NormalizeError(err)
}

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := req.Ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	if _, err := d.currentToken(ctx); err != nil {
		return domain.MediaRef{}, err
	}

	var data []byte
	mimeType := req.Ref.MimeType
	filename := req.Ref.Filename
	switch req.Ref.State() {
	case domain.MediaRefStateInline:
		data = req.Ref.InlineBytes
	case domain.MediaRefStateBlob:
		if d.host.ResolveBlob == nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "host ResolveBlob unavailable")
		}
		var meta domain.BlobMeta
		var err error
		data, meta, err = d.host.ResolveBlob(ctx, req.Ref.BlobSHA256)
		if err != nil {
			return domain.MediaRef{}, normalizeResolveBlobErr(err)
		}
		if mimeType == "" {
			mimeType = meta.MimeType
		}
		if filename == "" {
			filename = meta.Filename
		}
	case domain.MediaRefStateRemoteURL:
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.Ref.RemoteURL, nil)
		if err != nil {
			return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid remote_url: %v", err))
		}
		resp, err := d.httpClient.Do(httpReq)
		if err != nil {
			return domain.MediaRef{}, wrapTransportError("fetch remote media", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return domain.MediaRef{}, mapXError(resp.StatusCode, resp.Header, nil, d.now())
		}
		data, err = io.ReadAll(io.LimitReader(resp.Body, maxXUploadMediaBytes+1))
		if err != nil {
			return domain.MediaRef{}, wrapTransportError("read remote media", err)
		}
	}
	if int64(len(data)) > maxXUploadMediaBytes {
		return domain.MediaRef{}, domain.WrapError(domain.ErrPayloadTooLarge, "x media payload exceeds 50 MiB limit")
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	uploadURL := d.uploadBaseURL + "/1.1/media/upload.json"
	category := "tweet_image"
	if strings.EqualFold(req.Purpose, "dm") {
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

	// Step 1: INIT
	initForm := url.Values{
		"command":        {"INIT"},
		"total_bytes":    {strconv.Itoa(len(data))},
		"media_type":     {mimeType},
		"media_category": {category},
	}
	var initResp struct {
		MediaIDString string `json:"media_id_string"`
	}
	if err := d.postUploadForm(ctx, uploadURL, initForm, &initResp); err != nil {
		return domain.MediaRef{}, err
	}
	if initResp.MediaIDString == "" {
		return domain.MediaRef{}, domain.WrapError(domain.ErrUpstreamTemporary, "x media INIT returned empty media_id_string", domain.WithRetryable(true, 0))
	}

	// Step 2: APPEND chunks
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

	// Step 3: FINALIZE
	finForm := url.Values{
		"command":  {"FINALIZE"},
		"media_id": {initResp.MediaIDString},
	}
	var finResp struct {
		MediaIDString  string `json:"media_id_string"`
		ProcessingInfo *struct {
			State string `json:"state"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error,omitempty"`
		} `json:"processing_info,omitempty"`
	}
	if err := d.postUploadForm(ctx, uploadURL, finForm, &finResp); err != nil {
		return domain.MediaRef{}, err
	}
	if finResp.ProcessingInfo != nil && finResp.ProcessingInfo.State == "failed" {
		errMsg := "x media processing failed"
		if finResp.ProcessingInfo.Error != nil && finResp.ProcessingInfo.Error.Message != "" {
			errMsg = finResp.ProcessingInfo.Error.Message
		}
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, errMsg)
	}

	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])
	if d.host.StoreBlob != nil {
		_, _ = d.host.StoreBlob(ctx, domain.BlobMeta{
			BlobSHA256: shaHex,
			MimeType:   mimeType,
			Filename:   filename,
			SizeBytes:  int64(len(data)),
			AccountID:  d.cfg.AccountID,
			CreatedAt:  d.now(),
		}, data)
	}
	return domain.MediaRef{
		BlobSHA256: shaHex,
		MimeType:   mimeType,
		Filename:   filename,
		SizeBytes:  int64(len(data)),
		Extras:     req.Ref.Extras.Merge(domain.Extras{"x.media_id": initResp.MediaIDString}),
	}, nil
}

func (d *Driver) postUploadForm(ctx context.Context, uploadURL string, form url.Values, out any) error {
	encoded := form.Encode()
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := d.currentToken(ctx)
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
			return wrapTransportError("upload", err)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if err != nil {
			return wrapTransportError("read upload", err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			d.mu.RLock()
			hasRefresh := d.refreshToken != ""
			d.mu.RUnlock()
			if hasRefresh && d.refreshAccessToken(ctx, tok) == nil {
				continue
			}
		}
		if resp.StatusCode >= 400 {
			return mapXError(resp.StatusCode, resp.Header, raw, d.now())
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
		tok, err := d.currentToken(ctx)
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
			return wrapTransportError("append", err)
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			d.mu.RLock()
			hasRefresh := d.refreshToken != ""
			d.mu.RUnlock()
			if hasRefresh && d.refreshAccessToken(ctx, tok) == nil {
				continue
			}
		}
		if resp.StatusCode >= 400 {
			return mapXError(resp.StatusCode, resp.Header, raw, d.now())
		}
		return nil
	}
	return domain.WrapError(domain.ErrAuthRequired, "x.api_v2 append OAuth token refresh retry exhausted")
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := d.requireOnline(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	if len(ref.InlineBytes) > 0 {
		sum := sha256.Sum256(ref.InlineBytes)
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			AccountID:  d.cfg.AccountID,
			MimeType:   ref.MimeType,
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
		}, nil
	}
	if ref.BlobSHA256 != "" && d.host.ResolveBlob != nil {
		data, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
		if err != nil {
			return nil, domain.BlobMeta{}, normalizeResolveBlobErr(err)
		}
		if meta.SizeBytes == 0 {
			meta.SizeBytes = int64(len(data))
		}
		return io.NopCloser(bytes.NewReader(data)), meta, nil
	}
	if ref.RemoteURL == "" {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "DownloadMedia on x.api_v2 requires remote_url, inline_bytes, or stored blob_sha256")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.RemoteURL, nil)
	if err != nil {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid media remote_url: %v", err))
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return nil, domain.BlobMeta{}, wrapTransportError("download media", err)
	}
	if resp.StatusCode >= 400 {
		resp.Body.Close()
		return nil, domain.BlobMeta{}, mapXError(resp.StatusCode, resp.Header, nil, d.now())
	}
	return resp.Body, domain.BlobMeta{
		AccountID: d.cfg.AccountID,
		MimeType:  resp.Header.Get("Content-Type"),
		Filename:  ref.Filename,
		SizeBytes: resp.ContentLength,
	}, nil
}

func (d *Driver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MediaRef{}, err
	}
	return ref.Clone(), nil
}

// -----------------------------------------------------------------------------
// AnalyticsPort (User & Tweet public_metrics)
// -----------------------------------------------------------------------------

func (d *Driver) GetAccountMetrics(ctx context.Context, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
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
	return domain.MetricSnapshot{
		SubjectID:  me.ID,
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		CapturedAt: d.now(),
		Counters:   counters,
	}, nil
}

func (d *Driver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if err := d.requireOnline(); err != nil {
		return domain.MetricSnapshot{}, err
	}
	if req.ContentID == "" {
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrInvalidArgument, "content_id (tweet_id) must not be empty")
	}
	q := url.Values{"tweet.fields": {"public_metrics"}}
	var resp struct {
		Data struct {
			ID            string `json:"id"`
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
	if err := d.callAPI(ctx, http.MethodGet, "/2/tweets/"+url.PathEscape(req.ContentID), q, nil, &resp); err != nil {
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
	return domain.MetricSnapshot{
		SubjectID:  req.ContentID,
		AccountID:  d.cfg.AccountID,
		Platform:   Platform,
		CapturedAt: d.now(),
		Counters:   counters,
	}, nil
}
