package xpersonal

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
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

type gqlUser struct {
	RestID string `json:"rest_id"`
	Core   *struct {
		Name       string `json:"name"`
		ScreenName string `json:"screen_name"`
	} `json:"core"`
	Avatar *struct {
		ImageURL string `json:"image_url"`
	} `json:"avatar"`
	ProfileBio *struct {
		Description string `json:"description"`
	} `json:"profile_bio"`
	Legacy *struct {
		Name            string `json:"name"`
		ScreenName      string `json:"screen_name"`
		Description     string `json:"description"`
		ProfileImageURL string `json:"profile_image_url_https"`
		FollowersCount  int64  `json:"followers_count"`
		FriendsCount    int64  `json:"friends_count"`
		StatusesCount   int64  `json:"statuses_count"`
		FavouritesCount int64  `json:"favourites_count"`
		ListedCount     int64  `json:"listed_count"`
		Verified        bool   `json:"verified"`
		Following       bool   `json:"following"`
	} `json:"legacy"`
	IsBlueVerified bool `json:"is_blue_verified"`
}

func (u gqlUser) toContact(now time.Time) domain.Contact {
	name, handle, avatar, bio := "", "", "", ""
	var followers, friends, statuses int64
	verified := u.IsBlueVerified
	isFriend := false
	if u.Core != nil {
		name = u.Core.Name
		handle = u.Core.ScreenName
	}
	if u.Avatar != nil {
		avatar = u.Avatar.ImageURL
	}
	if u.ProfileBio != nil {
		bio = u.ProfileBio.Description
	}
	if u.Legacy != nil {
		if name == "" {
			name = u.Legacy.Name
		}
		if handle == "" {
			handle = u.Legacy.ScreenName
		}
		if avatar == "" {
			avatar = u.Legacy.ProfileImageURL
		}
		if bio == "" {
			bio = u.Legacy.Description
		}
		followers = u.Legacy.FollowersCount
		friends = u.Legacy.FriendsCount
		statuses = u.Legacy.StatusesCount
		isFriend = u.Legacy.Following
		if u.Legacy.Verified {
			verified = true
		}
	}
	return domain.Contact{
		ContactID: u.RestID,
		Platform:  Platform,
		Name:      name,
		Handle:    handle,
		AvatarURL: avatar,
		Bio:       bio,
		IsFriend:  isFriend,
		UpdatedAt: now,
		Extras: domain.Extras{
			"x.rest_id":         u.RestID,
			"x.followers_count": followers,
			"x.friends_count":   friends,
			"x.statuses_count":  statuses,
			"x.verified":        verified,
		},
	}
}

func (t *HTTPTransport) cacheContact(c domain.Contact) {
	if c.ContactID == "" {
		return
	}
	t.mu.Lock()
	t.userCache[c.ContactID] = c
	if c.Handle != "" {
		t.userCache[strings.ToLower(c.Handle)] = c
		t.handleToID[strings.ToLower(c.Handle)] = c.ContactID
	}
	t.mu.Unlock()
}

func (t *HTTPTransport) GetUserByScreenName(ctx context.Context, handle string) (domain.Contact, error) {
	clean := normalizeHandle(handle)
	if clean == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrInvalidArgument, "screen_name is required")
	}
	vars, _ := json.Marshal(map[string]any{"screen_name": clean})
	body, err := t.doGraphQLGET(ctx, "UserByScreenName", string(vars), userFeaturesJSON, userFieldToggles, false)
	if err != nil {
		return domain.Contact{}, err
	}
	var resp struct {
		Data struct {
			User struct {
				Result *gqlUser `json:"result"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.Contact{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode UserByScreenName", domain.WithRetryable(true, 0))
	}
	u := resp.Data.User.Result
	if u == nil || u.RestID == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x user @%s not found", clean))
	}
	c := u.toContact(t.now().UTC())
	t.cacheContact(c)
	return c, nil
}

func (t *HTTPTransport) GetUserByRestID(ctx context.Context, restID string) (domain.Contact, error) {
	id := strings.TrimSpace(restID)
	if id == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrInvalidArgument, "rest_id is required")
	}
	vars, _ := json.Marshal(map[string]any{"userId": id})
	body, err := t.doGraphQLGET(ctx, "UserByRestId", string(vars), userFeaturesJSON, userFieldToggles, false)
	if err != nil {
		return domain.Contact{}, err
	}
	var resp struct {
		Data struct {
			User struct {
				Result *gqlUser `json:"result"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.Contact{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode UserByRestId", domain.WithRetryable(true, 0))
	}
	u := resp.Data.User.Result
	if u == nil || u.RestID == "" {
		return domain.Contact{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x user %q not found", id))
	}
	c := u.toContact(t.now().UTC())
	t.cacheContact(c)
	return c, nil
}

func (t *HTTPTransport) resolveRestID(ctx context.Context, userRef string) (string, error) {
	ref := normalizeHandle(userRef)
	if ref == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "user handle or rest_id is required")
	}
	if _, isNum := parseUint64ID(ref); isNum {
		return ref, nil
	}
	t.mu.RLock()
	id, ok := t.handleToID[strings.ToLower(ref)]
	t.mu.RUnlock()
	if ok && id != "" {
		return id, nil
	}
	c, err := t.GetUserByScreenName(ctx, ref)
	if err != nil {
		return "", err
	}
	return c.ContactID, nil
}

func (t *HTTPTransport) SearchUsers(ctx context.Context, query string, pageSize int32, pageToken string) ([]domain.Contact, string, error) {
	varsMap := map[string]any{
		"rawQuery": query,
		"count":    int(maxInt32(pageSize, 20)),
		"product":  "People",
	}
	if tok := strings.TrimSpace(pageToken); tok != "" {
		varsMap["cursor"] = tok
	}
	vars, _ := json.Marshal(varsMap)
	body, err := t.doGraphQLGET(ctx, "SearchTimeline", string(vars), feedFeaturesJSON, "", true)
	if err != nil {
		return nil, "", err
	}
	users := t.parseUserResults(body)
	for _, u := range users {
		t.cacheContact(u)
	}
	return users, guardCursor(extractBottomCursor(body), pageToken, len(users)), nil
}

func (t *HTTPTransport) ListCachedUsers(_ context.Context, query string, pageSize int32) ([]domain.Contact, error) {
	t.mu.RLock()
	seen := make(map[string]struct{})
	var out []domain.Contact
	q := strings.ToLower(strings.TrimSpace(query))
	for _, c := range t.userCache {
		if _, ok := seen[c.ContactID]; ok {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(c.Name+" "+c.Handle+" "+c.ContactID), q) {
			continue
		}
		seen[c.ContactID] = struct{}{}
		out = append(out, c)
	}
	t.mu.RUnlock()
	slices.SortFunc(out, func(a, b domain.Contact) int {
		return strings.Compare(a.Handle, b.Handle)
	})
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, nil
}

func (t *HTTPTransport) GetOwnProfile(ctx context.Context) (domain.OwnProfile, error) {
	body, err := t.doREST(ctx, t.apiBaseURL, http.MethodGet, "/1.1/account/verify_credentials.json", url.Values{"skip_status": {"true"}}, nil, nil)
	if err != nil {
		return domain.OwnProfile{}, err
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
		return domain.OwnProfile{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode verify_credentials", domain.WithRetryable(true, 0))
	}
	if resp.IDStr != "" {
		t.mu.Lock()
		if t.creds.TWID == "" {
			t.creds.TWID = resp.IDStr
		}
		t.mu.Unlock()
	}
	return domain.OwnProfile{
		UserID:      resp.IDStr,
		Platform:    Platform,
		Handle:      resp.ScreenName,
		DisplayName: resp.Name,
		Bio:         resp.Description,
		AvatarURL:   resp.AvatarURL,
		SyncedAt:    t.now().UTC(),
		Extras: domain.Extras{
			"x.followers_count": resp.FollowersCount,
			"x.friends_count":   resp.FriendsCount,
			"x.statuses_count":  resp.StatusesCount,
			"x.likes_count":     resp.Favourites,
			"x.listed_count":    resp.ListedCount,
		},
	}, nil
}

func (t *HTTPTransport) UpdateOwnProfile(ctx context.Context, req provider.UpdateOwnProfileRequest) (domain.OwnProfile, error) {
	var avatarBody []byte
	if req.Avatar != nil && len(req.Avatar.InlineBytes) > 0 {
		imgForm := url.Values{
			"image": {base64.StdEncoding.EncodeToString(req.Avatar.InlineBytes)},
		}
		var err error
		avatarBody, err = t.doREST(ctx, t.apiBaseURL, http.MethodPost, "/1.1/account/update_profile_image.json", nil, imgForm, nil)
		if err != nil {
			return domain.OwnProfile{}, err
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
			return t.GetOwnProfile(ctx)
		}
		body = avatarBody
	} else {
		var err error
		body, err = t.doREST(ctx, t.apiBaseURL, http.MethodPost, "/1.1/account/update_profile.json", nil, form, nil)
		if err != nil {
			return domain.OwnProfile{}, err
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
		return domain.OwnProfile{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode update_profile", domain.WithRetryable(true, 0))
	}
	return domain.OwnProfile{
		UserID:      resp.IDStr,
		Platform:    Platform,
		Handle:      resp.ScreenName,
		DisplayName: resp.Name,
		Bio:         resp.Description,
		AvatarURL:   resp.AvatarURL,
		SyncedAt:    t.now().UTC(),
	}, nil
}

func (t *HTTPTransport) ListDMConversations(ctx context.Context, pageSize int32, _ string) ([]domain.Target, string, error) {
	q := url.Values{"include_profile_interstitial_type": {"1"}}
	body, err := t.doREST(ctx, t.apiBaseURL, http.MethodGet, "/1.1/dm/inbox_initial_state.json", q, nil, nil)
	if err != nil {
		return nil, "", err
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
		return nil, "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode dm inbox", domain.WithRetryable(true, 0))
	}
	var targets []domain.Target
	for cid, conv := range resp.InboxInitialState.Conversations {
		id := defaultStr(conv.ConversationID, cid)
		kind := domain.TargetKindUser
		if strings.EqualFold(conv.Type, "GROUP_DM") {
			kind = domain.TargetKindRoom
		}
		var lastAct time.Time
		if ms, err := strconv.ParseInt(conv.SortTimestamp, 10, 64); err == nil && ms > 0 {
			lastAct = time.UnixMilli(ms).UTC()
		}
		targets = append(targets, domain.Target{
			TargetID:       id,
			Platform:       Platform,
			Kind:           kind,
			Name:           defaultStr(conv.Name, id),
			LastActivityAt: lastAct,
		})
	}
	slices.SortFunc(targets, func(a, b domain.Target) int {
		return strings.Compare(a.TargetID, b.TargetID)
	})
	if pageSize > 0 && int(pageSize) < len(targets) {
		targets = targets[:pageSize]
	}
	return targets, "", nil
}

func (t *HTTPTransport) resolveDMConversationID(ctx context.Context, targetID string) (string, error) {
	convID := strings.TrimSpace(targetID)
	if convID == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "target_id is required")
	}
	if strings.Contains(convID, "-") {
		return convID, nil
	}
	peerID, err := t.resolveRestID(ctx, convID)
	if err != nil {
		return "", err
	}
	selfID, err := t.ensureSelfUserID(ctx)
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

func (t *HTTPTransport) SendDM(ctx context.Context, targetID, text, replyToID string, media []domain.MediaRef) (domain.Message, error) {
	convID, err := t.resolveDMConversationID(ctx, targetID)
	if err != nil {
		return domain.Message{}, err
	}
	payload := map[string]any{
		"conversation_id": convID,
		"request_id":      fmt.Sprintf("dm-%d", t.now().UnixNano()),
		"text":            text,
		"cards_platform":  "Web-12",
		"include_cards":   1,
	}
	if strings.TrimSpace(replyToID) != "" {
		payload["reply_to_dm_id"] = strings.TrimSpace(replyToID)
	}
	if len(media) > 0 {
		m := media[0]
		if len(m.InlineBytes) > 0 {
			up, err := t.UploadMedia(ctx, m.Filename, m.MimeType, m.InlineBytes, "")
			if err != nil {
				return domain.Message{}, err
			}
			if id, ok := up.Extras["x.media_id"].(string); ok && id != "" {
				payload["media_id"] = id
			}
		} else if mid := extraString(m.Extras, "x.media_id"); mid != "" {
			payload["media_id"] = mid
		} else if _, isNum := parseUint64ID(m.RemoteURL); isNum {
			payload["media_id"] = strings.TrimSpace(m.RemoteURL)
		}
	}
	body, err := t.doREST(ctx, t.apiBaseURL, http.MethodPost, "/1.1/dm/new2.json", nil, nil, payload)
	if err != nil {
		return domain.Message{}, err
	}
	var resp struct {
		Entries []struct {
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
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.Message{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode dm send response", domain.WithRetryable(true, 0))
	}
	msgID := "dm-" + strconv.FormatInt(t.now().UnixNano(), 10)
	senderID := t.SelfUserID()
	ts := t.now().UTC()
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
		MessageID:        msgID,
		Platform:         Platform,
		TargetID:         convID,
		TargetKind:       domain.TargetKindUser,
		SenderID:         senderID,
		Kind:             domain.MessageKindText,
		Text:             text,
		ReplyToMessageID: replyToID,
		IsOutgoing:       true,
		Timestamp:        ts,
	}, nil
}

func (t *HTTPTransport) ListDMMessages(ctx context.Context, targetID string, pageSize int32, pageToken string) ([]domain.Message, string, error) {
	convID, err := t.resolveDMConversationID(ctx, targetID)
	if err != nil {
		return nil, "", err
	}
	q := url.Values{}
	if tok := strings.TrimSpace(pageToken); tok != "" {
		q.Set("max_id", tok)
	}
	path := fmt.Sprintf("/1.1/dm/conversation/%s.json", url.PathEscape(convID))
	body, err := t.doREST(ctx, t.apiBaseURL, http.MethodGet, path, q, nil, nil)
	if err != nil {
		return nil, "", err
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
		return nil, "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode dm conversation", domain.WithRetryable(true, 0))
	}
	selfID := t.SelfUserID()
	var out []domain.Message
	for _, entry := range resp.ConversationTimeline.Entries {
		m := entry.Message
		if m.ID == "" {
			continue
		}
		ts := t.now().UTC()
		if ms, err := strconv.ParseInt(m.Time, 10, 64); err == nil && ms > 0 {
			ts = time.UnixMilli(ms).UTC()
		}
		out = append(out, domain.Message{
			MessageID:  m.ID,
			Platform:   Platform,
			TargetID:   defaultStr(m.ConversationID, convID),
			TargetKind: domain.TargetKindUser,
			SenderID:   m.MessageData.SenderID,
			Kind:       domain.MessageKindText,
			Text:       m.MessageData.Text,
			IsOutgoing: selfID != "" && m.MessageData.SenderID == selfID,
			Timestamp:  ts,
		})
	}
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	next := strings.TrimSpace(resp.ConversationTimeline.MinEntryID)
	if len(out) == 0 || strings.EqualFold(resp.ConversationTimeline.Status, "AT_END") || next == strings.TrimSpace(pageToken) {
		next = ""
	}
	return out, next, nil
}

func (t *HTTPTransport) MarkDMRead(ctx context.Context, targetID, upToMessageID string) error {
	convID, err := t.resolveDMConversationID(ctx, targetID)
	if err != nil {
		return err
	}
	form := url.Values{
		"conversation_id":    {convID},
		"last_read_event_id": {upToMessageID},
	}
	path := fmt.Sprintf("/1.1/dm/conversation/%s/mark_read.json", url.PathEscape(convID))
	_, err = t.doREST(ctx, t.apiBaseURL, http.MethodPost, path, nil, form, nil)
	return err
}

func (t *HTTPTransport) ListUserTweets(ctx context.Context, userRef string, feedMode string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	restID, err := t.resolveRestID(ctx, userRef)
	if err != nil {
		return nil, "", err
	}
	varsMap := map[string]any{
		"userId":                                 restID,
		"count":                                  int(maxInt32(pageSize, 20)),
		"includePromotedContent":                 false,
		"withQuickPromoteEligibilityTweetFields": false,
		"withVoice":                              true,
		"withV2Timeline":                         true,
	}
	if strings.TrimSpace(pageToken) != "" {
		varsMap["cursor"] = strings.TrimSpace(pageToken)
	}
	vars, _ := json.Marshal(varsMap)
	mode := strings.ToLower(strings.TrimSpace(feedMode))
	if mode == "highlights" {
		body, err := t.doGraphQLGET(ctx, "UserOriginalsTimeline", string(vars), feedFeaturesJSON, feedFieldToggles, false)
		if err != nil {
			return nil, "", err
		}
		rawItems := t.parseTimelineResponse(body)
		items := filterAuthorTweets(filterRetweets(rawItems), restID)
		return items, guardCursor(extractBottomCursor(body), pageToken, len(rawItems)), nil
	}
	body, err := t.doGraphQLGET(ctx, "UserTweets", string(vars), feedFeaturesJSON, feedFieldToggles, false)
	if err != nil {
		if mode != "all" && errors.Is(err, domain.ErrRateLimited) && strings.TrimSpace(pageToken) == "" {
			fbBody, fbErr := t.doGraphQLGET(ctx, "UserOriginalsTimeline", string(vars), feedFeaturesJSON, feedFieldToggles, false)
			if fbErr == nil {
				rawItems := t.parseTimelineResponse(fbBody)
				items := filterAuthorTweets(filterRetweets(rawItems), restID)
				return items, guardCursor(extractBottomCursor(fbBody), pageToken, len(rawItems)), nil
			}
		}
		return nil, "", err
	}
	rawItems := t.parseTimelineResponse(body)
	items := filterAuthorTweets(rawItems, restID)
	if mode != "all" {
		items = filterRetweets(items)
	}
	return items, guardCursor(extractBottomCursor(body), pageToken, len(rawItems)), nil
}

func (t *HTTPTransport) ListHomeTimeline(ctx context.Context, feedKind string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	op := "HomeTimeline"
	if strings.EqualFold(feedKind, "following") {
		op = "HomeLatestTimeline"
	}
	varsMap := map[string]any{
		"count":                  int(maxInt32(pageSize, 20)),
		"includePromotedContent": false,
		"latestControlAvailable": true,
	}
	if tok := strings.TrimSpace(pageToken); tok != "" {
		varsMap["cursor"] = tok
	}
	vars, _ := json.Marshal(varsMap)
	body, err := t.doGraphQLGET(ctx, op, string(vars), feedFeaturesJSON, feedFieldToggles, true)
	if err != nil {
		return nil, "", err
	}
	items := t.parseTimelineResponse(body)
	return items, guardCursor(extractBottomCursor(body), pageToken, len(items)), nil
}

func (t *HTTPTransport) SearchTweets(ctx context.Context, query, product string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	varsMap := map[string]any{
		"rawQuery": query,
		"count":    int(maxInt32(pageSize, 20)),
		"product":  defaultStr(product, "Latest"),
	}
	if tok := strings.TrimSpace(pageToken); tok != "" {
		varsMap["cursor"] = tok
	}
	vars, _ := json.Marshal(varsMap)
	body, err := t.doGraphQLGET(ctx, "SearchTimeline", string(vars), feedFeaturesJSON, feedFieldToggles, true)
	if err != nil {
		return nil, "", err
	}
	items := t.parseTimelineResponse(body)
	return items, guardCursor(extractBottomCursor(body), pageToken, len(items)), nil
}

func (t *HTTPTransport) ListUserLikes(ctx context.Context, userRef string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	ref := strings.TrimSpace(userRef)
	if ref == "" {
		var err error
		ref, err = t.ensureSelfUserID(ctx)
		if err != nil {
			return nil, "", err
		}
	}
	restID, err := t.resolveRestID(ctx, ref)
	if err != nil {
		return nil, "", err
	}
	varsMap := map[string]any{
		"userId":                 restID,
		"count":                  int(maxInt32(pageSize, 20)),
		"includePromotedContent": false,
	}
	if tok := strings.TrimSpace(pageToken); tok != "" {
		varsMap["cursor"] = tok
	}
	vars, _ := json.Marshal(varsMap)
	body, err := t.doGraphQLGET(ctx, "Likes", string(vars), feedFeaturesJSON, feedFieldToggles, true)
	if err != nil {
		return nil, "", err
	}
	items := t.parseTimelineResponse(body)
	return items, guardCursor(extractBottomCursor(body), pageToken, len(items)), nil
}

func (t *HTTPTransport) ListListTimeline(ctx context.Context, listID string, pageSize int32, pageToken string) ([]domain.Publication, string, error) {
	varsMap := map[string]any{
		"listId": strings.TrimSpace(listID),
		"count":  int(maxInt32(pageSize, 20)),
	}
	if tok := strings.TrimSpace(pageToken); tok != "" {
		varsMap["cursor"] = tok
	}
	vars, _ := json.Marshal(varsMap)
	body, err := t.doGraphQLGET(ctx, "ListLatestTweetsTimeline", string(vars), feedFeaturesJSON, feedFieldToggles, true)
	if err != nil {
		return nil, "", err
	}
	items := t.parseTimelineResponse(body)
	return items, guardCursor(extractBottomCursor(body), pageToken, len(items)), nil
}

func (t *HTTPTransport) fetchTweetDetailRaw(ctx context.Context, tweetID, cursor string) ([]byte, error) {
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
	return t.doGraphQLGET(ctx, "TweetDetail", string(vars), feedFeaturesJSON, feedFieldToggles, false)
}

func (t *HTTPTransport) GetTweetDetail(ctx context.Context, tweetID string) (domain.Publication, error) {
	id := strings.TrimSpace(tweetID)
	body, err := t.fetchTweetDetailRaw(ctx, id, "")
	if err != nil {
		return domain.Publication{}, err
	}
	items := t.parseTimelineResponse(body)
	for _, it := range items {
		if it.PublicationID == id {
			return it, nil
		}
	}
	return domain.Publication{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x tweet %q not found", id))
}

func (t *HTTPTransport) ReadArticle(ctx context.Context, tweetID string) (domain.ArticleContent, error) {
	id := strings.TrimSpace(tweetID)
	body, err := t.fetchTweetDetailRaw(ctx, id, "")
	if err != nil {
		return domain.ArticleContent{}, err
	}
	if title, md := extractArticleFromRaw(body, id); md != "" {
		return domain.ArticleContent{
			Title:    title,
			Markdown: md,
			URL:      fmt.Sprintf("%s/i/status/%s", t.webBaseURL, id),
		}, nil
	}
	items := t.parseTimelineResponse(body)
	for _, it := range items {
		if it.PublicationID == id {
			return domain.ArticleContent{
				Title:    defaultStr(it.Title, "@"+it.AuthorHandle),
				Author:   it.AuthorName,
				URL:      it.RemoteURL,
				Markdown: it.Body,
			}, nil
		}
	}
	return domain.ArticleContent{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x tweet or article %q not found", id))
}

func (t *HTTPTransport) PinTweet(ctx context.Context, tweetID string, pinned bool) (domain.Publication, error) {
	id := strings.TrimSpace(tweetID)
	if id == "" {
		return domain.Publication{}, domain.WrapError(domain.ErrInvalidArgument, "item_id is required")
	}
	path := "/1.1/account/pin_tweet.json"
	if !pinned {
		path = "/1.1/account/unpin_tweet.json"
	}
	if _, err := t.doREST(ctx, t.apiBaseURL, http.MethodPost, path, nil, url.Values{"id": {id}}, nil); err != nil {
		return domain.Publication{}, err
	}
	pub, err := t.GetTweetDetail(ctx, id)
	if err != nil {
		pub = domain.Publication{PublicationID: id, RemoteID: id, Platform: Platform, Status: domain.PublishStatusPublished}
	}
	if pub.Extras == nil {
		pub.Extras = domain.Extras{}
	}
	pub.Extras["x.pinned"] = pinned
	return pub, nil
}

func (t *HTTPTransport) ListFollowing(ctx context.Context, userRef string, pageSize int32, pageToken string) ([]domain.Subscription, string, error) {
	ref := strings.TrimSpace(userRef)
	if ref == "" {
		var err error
		ref, err = t.ensureSelfUserID(ctx)
		if err != nil {
			return nil, "", err
		}
	}
	restID, err := t.resolveRestID(ctx, ref)
	if err != nil {
		return nil, "", err
	}
	varsMap := map[string]any{
		"userId":                 restID,
		"count":                  int(maxInt32(pageSize, 20)),
		"includePromotedContent": false,
	}
	if tok := strings.TrimSpace(pageToken); tok != "" {
		varsMap["cursor"] = tok
	}
	vars, _ := json.Marshal(varsMap)
	body, err := t.doGraphQLGET(ctx, "Following", string(vars), userFeaturesJSON, "", true)
	if err != nil {
		return nil, "", err
	}
	users := t.parseUserResults(body)
	out := make([]domain.Subscription, 0, len(users))
	for _, u := range users {
		t.cacheContact(u)
		out = append(out, domain.Subscription{
			SubscriptionID: defaultStr(u.Handle, u.ContactID),
			Platform:       Platform,
			Name:           defaultStr(u.Name, "@"+u.Handle),
			Handle:         u.Handle,
			AvatarURL:      u.AvatarURL,
			Description:    u.Bio,
			Kind:           "user",
			Extras:         domain.Extras{"x.rest_id": u.ContactID},
		})
	}
	return out, guardCursor(extractBottomCursor(body), pageToken, len(out)), nil
}

func (t *HTTPTransport) FollowUser(ctx context.Context, userRef string) (domain.Subscription, error) {
	restID, err := t.resolveRestID(ctx, userRef)
	if err != nil {
		return domain.Subscription{}, err
	}
	body, err := t.doREST(ctx, t.apiBaseURL, http.MethodPost, "/1.1/friendships/create.json", nil, url.Values{"user_id": {restID}}, nil)
	if err != nil {
		return domain.Subscription{}, err
	}
	var resp struct {
		IDStr      string `json:"id_str"`
		ScreenName string `json:"screen_name"`
		Name       string `json:"name"`
		AvatarURL  string `json:"profile_image_url_https"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.Subscription{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode follow response", domain.WithRetryable(true, 0))
	}
	handle := defaultStr(resp.ScreenName, normalizeHandle(userRef))
	return domain.Subscription{
		SubscriptionID: handle,
		Platform:       Platform,
		Name:           defaultStr(resp.Name, "@"+handle),
		Handle:         handle,
		AvatarURL:      resp.AvatarURL,
		Kind:           "user",
		Extras:         domain.Extras{"x.rest_id": defaultStr(resp.IDStr, restID)},
	}, nil
}

func (t *HTTPTransport) UnfollowUser(ctx context.Context, userRef string) error {
	restID, err := t.resolveRestID(ctx, userRef)
	if err != nil {
		return err
	}
	_, err = t.doREST(ctx, t.apiBaseURL, http.MethodPost, "/1.1/friendships/destroy.json", nil, url.Values{"user_id": {restID}}, nil)
	return err
}

func (t *HTTPTransport) createSingleTweet(ctx context.Context, text string, mediaIDs []string, replyToID, quoteID, replySettings string) (domain.Publication, error) {
	vars := map[string]any{
		"tweet_text":              text,
		"dark_request":            false,
		"semantic_annotation_ids": []any{},
	}
	if len(mediaIDs) > 0 {
		entities := make([]map[string]any, 0, len(mediaIDs))
		for _, mid := range mediaIDs {
			entities = append(entities, map[string]any{
				"media_id":     mid,
				"tagged_users": []string{},
			})
		}
		vars["media"] = map[string]any{
			"media_entities":     entities,
			"possibly_sensitive": false,
		}
	}
	if replyToID != "" {
		vars["reply"] = map[string]any{
			"in_reply_to_tweet_id":   replyToID,
			"exclude_reply_user_ids": []string{},
		}
	}
	if quoteID != "" {
		vars["attachment_url"] = fmt.Sprintf("%s/i/status/%s", t.webBaseURL, quoteID)
	}
	if replySettings != "" && replySettings != "everyone" {
		vars["conversation_control"] = map[string]any{"mode": replySettings}
	}
	op := "CreateTweet"
	features := feedFeaturesJSON
	if utf8.RuneCountInString(text) > 280 {
		op = "CreateNoteTweet"
		features = noteFeaturesJSON
	}
	body, err := t.doGraphQLPOST(ctx, op, vars, features)
	if err != nil {
		return domain.Publication{}, err
	}
	pubs := t.parseTimelineResponse(body)
	if len(pubs) > 0 {
		return pubs[0], nil
	}
	if id := extractCreatedTweetID(body); id != "" {
		return domain.Publication{
			PublicationID: id,
			RemoteID:      id,
			RemoteURL:     fmt.Sprintf("%s/i/status/%s", t.webBaseURL, id),
			Platform:      Platform,
			Kind:          domain.ContentKindPost,
			Status:        domain.PublishStatusPublished,
			Body:          text,
			PublishedAt:   t.now().UTC(),
			CreatedAt:     t.now().UTC(),
			UpdatedAt:     t.now().UTC(),
		}, nil
	}
	return domain.Publication{}, domain.WrapError(domain.ErrUpstreamTemporary, "x "+op+" returned no tweet id", domain.WithRetryable(true, 0))
}

func (t *HTTPTransport) resolveTweetMediaIDs(ctx context.Context, media []domain.MediaRef, alts []string) ([]string, error) {
	mediaIDs := make([]string, 0, len(media))
	for i, m := range media {
		if len(m.InlineBytes) > 0 {
			alt := ""
			if i < len(alts) {
				alt = alts[i]
			}
			up, err := t.UploadMedia(ctx, m.Filename, m.MimeType, m.InlineBytes, alt)
			if err != nil {
				return nil, err
			}
			if id, ok := up.Extras["x.media_id"].(string); ok && id != "" {
				mediaIDs = append(mediaIDs, id)
			}
		} else if mid := extraString(m.Extras, "x.media_id"); mid != "" {
			mediaIDs = append(mediaIDs, mid)
		} else if id := strings.TrimSpace(m.RemoteURL); id != "" {
			if _, isNum := parseUint64ID(id); isNum {
				mediaIDs = append(mediaIDs, id)
			}
		}
	}
	return mediaIDs, nil
}

func (t *HTTPTransport) CreateTweet(ctx context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	alts := extraStringSlice(req.Extras, "x.media_alt_texts")
	mediaIDs, err := t.resolveTweetMediaIDs(ctx, req.Media, alts)
	if err != nil {
		return domain.Publication{}, err
	}
	quoteID := extraString(req.Extras, "x.quote_tweet_id")
	replySettings := extraString(req.Extras, "x.reply_settings")
	first, err := t.createSingleTweet(ctx, req.Body, mediaIDs, "", quoteID, replySettings)
	if err != nil {
		return domain.Publication{}, err
	}
	threadPosts := extraStringSlice(req.Extras, "x.thread_posts")
	if len(threadPosts) > 0 {
		prevID := first.PublicationID
		threadIDs := []string{prevID}
		for _, part := range threadPosts {
			if strings.TrimSpace(part) == "" {
				continue
			}
			next, err := t.createSingleTweet(ctx, part, nil, prevID, "", replySettings)
			if err != nil {
				return first, err
			}
			prevID = next.PublicationID
			threadIDs = append(threadIDs, prevID)
		}
		if first.Extras == nil {
			first.Extras = domain.Extras{}
		}
		first.Extras["x.thread_ids"] = threadIDs
	}
	return first, nil
}

func (t *HTTPTransport) ScheduleTweet(ctx context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	alts := extraStringSlice(req.Extras, "x.media_alt_texts")
	mediaIDs, err := t.resolveTweetMediaIDs(ctx, req.Media, alts)
	if err != nil {
		return domain.Publication{}, err
	}
	vars := map[string]any{
		"post_tweet_request": map[string]any{
			"auto_populate_reply_metadata": false,
			"status":                       req.Body,
			"exclude_reply_user_ids":       []string{},
			"media_ids":                    mediaIDs,
		},
		"execute_at": req.ScheduledAt.UTC().Unix(),
	}
	body, err := t.doGraphQLPOST(ctx, "CreateScheduledTweet", vars, "")
	if err != nil {
		return domain.Publication{}, err
	}
	var resp struct {
		Data struct {
			Tweet struct {
				RestID string `json:"rest_id"`
			} `json:"tweet"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.Publication{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode scheduled tweet response", domain.WithRetryable(true, 0))
	}
	id := defaultStr(resp.Data.Tweet.RestID, extractCreatedTweetID(body))
	if id == "" {
		id = "sched-" + strconv.FormatInt(t.now().UnixNano(), 10)
	}
	return domain.Publication{
		PublicationID: id,
		RemoteID:      id,
		Platform:      Platform,
		Kind:          req.Kind,
		Status:        domain.PublishStatusScheduled,
		Body:          req.Body,
		Media:         req.Media,
		ScheduledAt:   req.ScheduledAt.UTC(),
		CreatedAt:     t.now().UTC(),
		UpdatedAt:     t.now().UTC(),
		Extras:        domain.Extras{"x.scheduled": true},
	}, nil
}

func (t *HTTPTransport) deleteScheduledTweet(ctx context.Context, scheduledID string) error {
	id := strings.TrimSpace(scheduledID)
	if id == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "scheduled_tweet_id is required")
	}
	_, err := t.doGraphQLPOST(ctx, "DeleteScheduledTweet", map[string]any{"scheduled_tweet_id": id}, "")
	return err
}

func (t *HTTPTransport) DeleteTweet(ctx context.Context, tweetID string) error {
	id := strings.TrimSpace(tweetID)
	if id == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "tweet_id is required")
	}
	if strings.HasPrefix(id, "sched-") {
		return t.deleteScheduledTweet(ctx, strings.TrimPrefix(id, "sched-"))
	}
	_, err := t.doGraphQLPOST(ctx, "DeleteTweet", map[string]any{"tweet_id": id, "dark_request": false}, "")
	return err
}

func (t *HTTPTransport) ListReplies(ctx context.Context, tweetID string, pageSize int32, pageToken string) ([]domain.Comment, string, error) {
	id := strings.TrimSpace(tweetID)
	body, err := t.fetchTweetDetailRaw(ctx, id, pageToken)
	if err != nil {
		return nil, "", err
	}
	pubs := t.parseTimelineResponse(body)
	startIdx := 0
	if strings.TrimSpace(pageToken) == "" {
		for i, p := range pubs {
			if p.PublicationID == id {
				startIdx = i + 1
				break
			}
		}
	}
	var out []domain.Comment
	for _, p := range pubs[startIdx:] {
		if p.PublicationID == id {
			continue
		}
		out = append(out, domain.Comment{
			CommentID:       p.PublicationID,
			Platform:        Platform,
			ContentID:       id,
			AuthorID:        p.AuthorID,
			AuthorName:      p.AuthorName,
			AuthorAvatarURL: p.AuthorAvatarURL,
			Text:            p.Body,
			LikeCount:       extraInt64(p.Extras, "x.favorite_count"),
			ReplyCount:      extraInt64(p.Extras, "x.reply_count"),
			CreatedAt:       p.PublishedAt,
		})
	}
	if pageSize > 0 && int(pageSize) < len(out) {
		out = out[:pageSize]
	}
	return out, guardCursor(extractBottomCursor(body), pageToken, len(out)), nil
}

func (t *HTTPTransport) ReplyTweet(ctx context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	replyTarget := defaultStr(req.ParentCommentID, req.ContentID)
	pub, err := t.createSingleTweet(ctx, req.Text, nil, replyTarget, "", "")
	if err != nil {
		return domain.Comment{}, err
	}
	return domain.Comment{
		CommentID:       pub.PublicationID,
		Platform:        Platform,
		ContentID:       req.ContentID,
		ParentCommentID: req.ParentCommentID,
		AuthorID:        pub.AuthorID,
		AuthorName:      pub.AuthorName,
		Text:            req.Text,
		CreatedAt:       pub.PublishedAt,
	}, nil
}

func (t *HTTPTransport) DeleteReply(ctx context.Context, commentID string) error {
	return t.DeleteTweet(ctx, commentID)
}

func (t *HTTPTransport) SetReaction(ctx context.Context, subjectID, reaction string, active bool) (bool, error) {
	id := strings.TrimSpace(subjectID)
	if id == "" {
		return false, domain.WrapError(domain.ErrInvalidArgument, "subject_id is required")
	}
	op := ""
	vars := map[string]any{"tweet_id": id}
	switch strings.ToLower(reaction) {
	case "like", "favorite", "":
		if active {
			op = "FavoriteTweet"
		} else {
			op = "UnfavoriteTweet"
		}
	case "retweet", "repost":
		if active {
			op = "CreateRetweet"
		} else {
			op = "DeleteRetweet"
			vars = map[string]any{"source_tweet_id": id, "dark_request": false}
		}
	default:
		return false, domain.WrapError(domain.ErrUnsupportedCapability, "unsupported reaction")
	}
	if _, err := t.doGraphQLPOST(ctx, op, vars, ""); err != nil {
		return false, err
	}
	return active, nil
}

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
		Code    int    `json:"code"`
		Name    string `json:"name"`
		Message string `json:"message"`
	} `json:"error"`
}

func (t *HTTPTransport) UploadMedia(ctx context.Context, filename, mimeType string, data []byte, altText string) (domain.MediaRef, error) {
	if !t.HasAuthTicket() {
		return domain.MediaRef{}, domain.WrapError(domain.ErrAuthRequired, "media upload requires authenticated X session credentials")
	}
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
	initBody, err := t.doREST(ctx, t.uploadBaseURL, http.MethodPost, "/i/media/upload.json", nil, initForm, nil)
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

	chunkSize := t.uploadChunkBytes
	if chunkSize <= 0 {
		chunkSize = defaultUploadChunkBytes
	}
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
			return domain.MediaRef{}, wrapTransportError("create media form part", err)
		}
		_, _ = part.Write(data[offset:end])
		_ = mw.Close()

		path := "/i/media/upload.json"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.uploadBaseURL+path, &buf)
		if err != nil {
			return domain.MediaRef{}, wrapTransportError("build media APPEND request", err)
		}
		if err := t.applyAuthHeaders(ctx, req, http.MethodPost, path); err != nil {
			return domain.MediaRef{}, err
		}
		req.Header.Set("content-type", mw.FormDataContentType())
		resp, err := t.client.Do(req)
		if err != nil {
			return domain.MediaRef{}, wrapTransportError("x media APPEND", err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
		_ = resp.Body.Close()
		if resp.StatusCode >= 400 {
			return domain.MediaRef{}, mapHTTPError(resp.StatusCode, "x media APPEND failed", resp.Header, t.now().UTC(), true)
		}
	}

	finForm := url.Values{
		"command":  {"FINALIZE"},
		"media_id": {mediaID},
	}
	finBody, err := t.doREST(ctx, t.uploadBaseURL, http.MethodPost, "/i/media/upload.json", nil, finForm, nil)
	if err != nil {
		return domain.MediaRef{}, err
	}
	var finResp struct {
		ProcessingInfo *mediaProcessingInfo `json:"processing_info"`
	}
	if len(bytes.TrimSpace(finBody)) > 0 {
		_ = json.Unmarshal(finBody, &finResp)
	}
	if err := t.awaitMediaProcessing(ctx, mediaID, finResp.ProcessingInfo); err != nil {
		return domain.MediaRef{}, err
	}

	if strings.TrimSpace(altText) != "" {
		metaPayload := map[string]any{
			"media_id": mediaID,
			"alt_text": map[string]string{"text": strings.TrimSpace(altText)},
		}
		_, _ = t.doREST(ctx, t.uploadBaseURL, http.MethodPost, "/1.1/media/metadata/create.json", nil, nil, metaPayload)
	}

	return domain.MediaRef{
		RemoteURL: fmt.Sprintf("https://pbs.twimg.com/media/%s", mediaID),
		MimeType:  mimeType,
		Filename:  filename,
		SizeBytes: int64(len(data)),
		Extras:    domain.Extras{"x.media_id": mediaID},
	}, nil
}

func (t *HTTPTransport) awaitMediaProcessing(ctx context.Context, mediaID string, info *mediaProcessingInfo) error {
	for checks := 0; info != nil && checks < 30; checks++ {
		switch strings.ToLower(strings.TrimSpace(info.State)) {
		case "", "succeeded":
			return nil
		case "failed":
			msg := "x async media processing failed"
			if info.Error != nil && strings.TrimSpace(info.Error.Message) != "" {
				msg = "x async media processing failed: " + strings.TrimSpace(info.Error.Message)
			}
			return domain.WrapError(domain.ErrInvalidArgument, msg)
		case "pending", "in_progress":
			wait := time.Duration(info.CheckAfterSecs) * time.Second
			if wait <= 0 {
				wait = 500 * time.Millisecond
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return wrapTransportError("await x media STATUS", ctx.Err())
			case <-timer.C:
			}
			stBody, err := t.doREST(ctx, t.uploadBaseURL, http.MethodGet, "/i/media/upload.json", url.Values{
				"command":  {"STATUS"},
				"media_id": {mediaID},
			}, nil, nil)
			if err != nil {
				return err
			}
			var stResp struct {
				ProcessingInfo *mediaProcessingInfo `json:"processing_info"`
			}
			if err := json.Unmarshal(stBody, &stResp); err != nil {
				return domain.WrapError(domain.ErrUpstreamTemporary, "failed to decode x media STATUS", domain.WithRetryable(true, 0))
			}
			info = stResp.ProcessingInfo
		default:
			return nil
		}
	}
	return nil
}

func (t *HTTPTransport) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if len(ref.InlineBytes) > 0 {
		return io.NopCloser(bytes.NewReader(ref.InlineBytes)), domain.BlobMeta{
			BlobSHA256: sha256Hex(ref.InlineBytes),
			MimeType:   defaultStr(ref.MimeType, "application/octet-stream"),
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
			CreatedAt:  t.now().UTC(),
		}, nil
	}
	if !isValidHTTPURL(ref.RemoteURL) {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "valid remote_url or inline_bytes is required")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.RemoteURL, nil)
	if err != nil {
		return nil, domain.BlobMeta{}, wrapTransportError("build media download request", err)
	}
	req.Header.Set("user-agent", t.userAgent)
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, domain.BlobMeta{}, wrapTransportError("download x media", err)
	}
	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		return nil, domain.BlobMeta{}, mapHTTPError(resp.StatusCode, "x media download failed", resp.Header, t.now().UTC(), t.HasAuthTicket())
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMediaBytes+1))
	_ = resp.Body.Close()
	if err != nil {
		return nil, domain.BlobMeta{}, wrapTransportError("read x media", err)
	}
	if len(data) > maxMediaBytes {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrPayloadTooLarge, "x media exceeds 64 MiB limit")
	}
	mime := defaultStr(resp.Header.Get("Content-Type"), defaultStr(ref.MimeType, "application/octet-stream"))
	return io.NopCloser(bytes.NewReader(data)), domain.BlobMeta{
		BlobSHA256: sha256Hex(data),
		MimeType:   mime,
		Filename:   ref.Filename,
		SizeBytes:  int64(len(data)),
		CreatedAt:  t.now().UTC(),
	}, nil
}

func (t *HTTPTransport) ResolveMediaRef(_ context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, err.Error())
	}
	if ref.RemoteURL != "" && !isValidHTTPURL(ref.RemoteURL) {
		return domain.MediaRef{}, domain.WrapError(domain.ErrInvalidArgument, "invalid remote_url scheme")
	}
	return ref, nil
}

func (t *HTTPTransport) GetAccountMetrics(ctx context.Context) (domain.MetricSnapshot, error) {
	prof, err := t.GetOwnProfile(ctx)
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
		if v, ok := prof.Extras[src].(int64); ok {
			counters[dst] = float64(v)
		}
	}
	return domain.MetricSnapshot{
		SubjectID:  prof.UserID,
		Platform:   Platform,
		CapturedAt: t.now().UTC(),
		Counters:   counters,
	}, nil
}

func (t *HTTPTransport) GetTweetMetrics(ctx context.Context, tweetID string) (domain.MetricSnapshot, error) {
	pub, err := t.GetTweetDetail(ctx, tweetID)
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
	return domain.MetricSnapshot{
		SubjectID:  pub.PublicationID,
		Platform:   Platform,
		CapturedAt: t.now().UTC(),
		Counters:   counters,
	}, nil
}

func (t *HTTPTransport) ListBookmarks(ctx context.Context, folderID string, pageSize int32, pageToken string) ([]domain.CollectionItem, string, error) {
	op := "Bookmarks"
	varsMap := map[string]any{
		"count":                  int(maxInt32(pageSize, 20)),
		"includePromotedContent": false,
	}
	if strings.TrimSpace(folderID) != "" {
		op = "BookmarkFolderTimeline"
		varsMap["bookmark_collection_id"] = strings.TrimSpace(folderID)
	}
	if tok := strings.TrimSpace(pageToken); tok != "" {
		varsMap["cursor"] = tok
	}
	vars, _ := json.Marshal(varsMap)
	body, err := t.doGraphQLGET(ctx, op, string(vars), feedFeaturesJSON, feedFieldToggles, true)
	if err != nil {
		return nil, "", err
	}
	pubs := t.parseTimelineResponse(body)
	items := make([]domain.CollectionItem, 0, len(pubs))
	for _, p := range pubs {
		items = append(items, domain.CollectionItem{
			ItemID:     p.PublicationID,
			Platform:   Platform,
			Kind:       "bookmark",
			Title:      defaultStr(p.Title, "@"+p.AuthorHandle),
			Text:       p.Body,
			SourceID:   p.PublicationID,
			SourceName: p.AuthorName,
			URL:        p.RemoteURL,
			Media:      p.Media,
			CreatedAt:  p.PublishedAt,
			UpdatedAt:  p.UpdatedAt,
		})
	}
	return items, guardCursor(extractBottomCursor(body), pageToken, len(items)), nil
}

func (t *HTTPTransport) GetBookmark(ctx context.Context, itemID string) (domain.CollectionItem, error) {
	items, _, err := t.ListBookmarks(ctx, "", 50, "")
	if err != nil {
		return domain.CollectionItem{}, err
	}
	for _, it := range items {
		if it.ItemID == strings.TrimSpace(itemID) {
			return it, nil
		}
	}
	return domain.CollectionItem{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("x bookmark %q not found", itemID))
}

func (t *HTTPTransport) AddBookmark(ctx context.Context, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	tweetID := defaultStr(extraString(req.Extras, "x.tweet_id"), req.SourceMessageID)
	if tweetID == "" {
		return domain.CollectionItem{}, domain.WrapError(domain.ErrInvalidArgument, "source_message_id or extras[x.tweet_id] is required to bookmark on X")
	}
	if _, err := t.doGraphQLPOST(ctx, "CreateBookmark", map[string]any{"tweet_id": tweetID}, ""); err != nil {
		return domain.CollectionItem{}, err
	}
	return domain.CollectionItem{
		ItemID:    tweetID,
		Platform:  Platform,
		Kind:      "bookmark",
		Title:     req.Title,
		Text:      req.Text,
		SourceID:  tweetID,
		URL:       fmt.Sprintf("%s/i/status/%s", t.webBaseURL, tweetID),
		Tags:      req.Tags,
		CreatedAt: t.now().UTC(),
		UpdatedAt: t.now().UTC(),
	}, nil
}

func (t *HTTPTransport) DeleteBookmark(ctx context.Context, itemID string) error {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "item_id is required")
	}
	_, err := t.doGraphQLPOST(ctx, "DeleteBookmark", map[string]any{"tweet_id": id}, "")
	return err
}

func (t *HTTPTransport) ListBookmarkFolders(ctx context.Context) ([]domain.CollectionTag, error) {
	body, err := t.doGraphQLGET(ctx, "BookmarkFoldersSlice", `{}`, feedFeaturesJSON, "", true)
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
	out := make([]domain.CollectionTag, 0, len(raw))
	for _, f := range raw {
		if f.ID == "" && f.Name == "" {
			continue
		}
		out = append(out, domain.CollectionTag{TagID: defaultStr(f.ID, f.Name), Name: defaultStr(f.Name, f.ID)})
	}
	return out, nil
}
