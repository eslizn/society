package xpersonal

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
)

func filterRetweets(items []domain.Publication) []domain.Publication {
	out := make([]domain.Publication, 0, len(items))
	for _, it := range items {
		if isRT, ok := it.Extras["x.is_retweet"].(bool); ok && isRT {
			continue
		}
		out = append(out, it)
	}
	return out
}

func filterAuthorTweets(items []domain.Publication, authorRestID string) []domain.Publication {
	if authorRestID == "" {
		return items
	}
	out := make([]domain.Publication, 0, len(items))
	for _, it := range items {
		if it.AuthorID == "" || it.AuthorID == authorRestID {
			out = append(out, it)
		}
	}
	return out
}

func guardCursor(next, prev string, count int) string {
	next = strings.TrimSpace(next)
	if count == 0 || next == "" || next == strings.TrimSpace(prev) {
		return ""
	}
	return next
}

func (t *HTTPTransport) parseUserResults(raw []byte) []domain.Contact {
	var root any
	if json.Unmarshal(raw, &root) != nil {
		return nil
	}
	var out []domain.Contact
	seen := make(map[string]struct{})
	var walk func(v any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			if ur, ok := node["user_results"].(map[string]any); ok {
				if uRaw, ok := ur["result"].(map[string]any); ok {
					b, _ := json.Marshal(uRaw)
					var u gqlUser
					if json.Unmarshal(b, &u) == nil && u.RestID != "" {
						if _, dup := seen[u.RestID]; !dup {
							seen[u.RestID] = struct{}{}
							out = append(out, u.toContact(t.now().UTC()))
						}
						return
					}
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, item := range node {
				walk(item)
			}
		}
	}
	walk(root)
	return out
}

func (t *HTTPTransport) parseTimelineResponse(raw []byte) []domain.Publication {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil
	}
	var out []domain.Publication
	seen := make(map[string]struct{})
	var walk func(v any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			if tr, ok := node["tweet_results"].(map[string]any); ok {
				if pub, ok := t.parseTweetResult(tr["result"]); ok {
					if _, dup := seen[pub.PublicationID]; !dup {
						seen[pub.PublicationID] = struct{}{}
						out = append(out, pub)
					}
					return
				}
			}
			if tr, ok := node["tweet"].(map[string]any); ok && stringField(tr, "rest_id") != "" {
				if pub, ok := t.parseTweetResult(tr); ok {
					if _, dup := seen[pub.PublicationID]; !dup {
						seen[pub.PublicationID] = struct{}{}
						out = append(out, pub)
					}
					return
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, item := range node {
				walk(item)
			}
		}
	}
	walk(root)
	return out
}

func (t *HTTPTransport) parseTweetResult(res any) (domain.Publication, bool) {
	m, ok := res.(map[string]any)
	if !ok {
		return domain.Publication{}, false
	}
	if typ, _ := m["__typename"].(string); typ == "TweetWithVisibilityResults" {
		if inner, ok := m["tweet"].(map[string]any); ok {
			m = inner
		}
	}
	restID, _ := m["rest_id"].(string)
	if restID == "" {
		return domain.Publication{}, false
	}
	legacy, _ := m["legacy"].(map[string]any)
	text := stringField(legacy, "full_text")
	if nt, ok := m["note_tweet"].(map[string]any); ok {
		if ntr, ok := nt["note_tweet_results"].(map[string]any); ok {
			if r, ok := ntr["result"].(map[string]any); ok {
				if longText := stringField(r, "text"); longText != "" {
					text = longText
				}
			}
		}
	}
	var pubTime time.Time
	if created := stringField(legacy, "created_at"); created != "" {
		if parsed, err := time.Parse(time.RubyDate, created); err == nil {
			pubTime = parsed.UTC()
		}
	}
	authorID, authorName, authorHandle, authorAvatar := "", "", "", ""
	if core, ok := m["core"].(map[string]any); ok {
		if ur, ok := core["user_results"].(map[string]any); ok {
			if uRaw, ok := ur["result"].(map[string]any); ok {
				b, _ := json.Marshal(uRaw)
				var u gqlUser
				if json.Unmarshal(b, &u) == nil {
					c := u.toContact(t.now().UTC())
					authorID = c.ContactID
					authorName = c.Name
					authorHandle = c.Handle
					authorAvatar = c.AvatarURL
				}
			}
		}
	}
	var media []domain.MediaRef
	if ext, ok := legacy["extended_entities"].(map[string]any); ok {
		if list, ok := ext["media"].([]any); ok {
			for _, rawItem := range list {
				item, ok := rawItem.(map[string]any)
				if !ok {
					continue
				}
				mediaType := stringField(item, "type")
				if mediaType == "video" || mediaType == "animated_gif" {
					if best := pickBestVideoMP4(item); best != "" {
						media = append(media, domain.MediaRef{RemoteURL: best, MimeType: "video/mp4"})
						continue
					}
				}
				if img := stringField(item, "media_url_https"); isValidHTTPURL(img) {
					media = append(media, domain.MediaRef{RemoteURL: img, MimeType: "image/jpeg"})
				}
			}
		}
	}
	var viewCount int64
	if views, ok := m["views"].(map[string]any); ok {
		if vc, err := strconv.ParseInt(stringField(views, "count"), 10, 64); err == nil {
			viewCount = vc
		}
	}
	_, isRetweet := legacy["retweeted_status_result"]
	remoteURL := ""
	if authorHandle != "" {
		remoteURL = fmt.Sprintf("%s/%s/status/%s", t.webBaseURL, authorHandle, restID)
	}
	return domain.Publication{
		PublicationID:   restID,
		RemoteID:        restID,
		RemoteURL:       remoteURL,
		Platform:        Platform,
		Kind:            domain.ContentKindPost,
		Status:          domain.PublishStatusPublished,
		AuthorID:        authorID,
		AuthorName:      authorName,
		AuthorHandle:    authorHandle,
		AuthorAvatarURL: authorAvatar,
		Body:            text,
		Media:           media,
		PublishedAt:     pubTime,
		CreatedAt:       pubTime,
		UpdatedAt:       pubTime,
		Extras: domain.Extras{
			"x.rest_id":        restID,
			"x.favorite_count": int64Field(legacy, "favorite_count"),
			"x.retweet_count":  int64Field(legacy, "retweet_count"),
			"x.reply_count":    int64Field(legacy, "reply_count"),
			"x.bookmark_count": int64Field(legacy, "bookmark_count"),
			"x.quote_count":    int64Field(legacy, "quote_count"),
			"x.view_count":     viewCount,
			"x.is_retweet":     isRetweet,
		},
	}, true
}

func extractArticleFromRaw(raw []byte, targetID string) (title, markdown string) {
	var root any
	if json.Unmarshal(raw, &root) != nil {
		return "", ""
	}
	targetID = strings.TrimSpace(targetID)
	var walk func(v any)
	walk = func(v any) {
		if markdown != "" {
			return
		}
		switch node := v.(type) {
		case map[string]any:
			m := node
			if typ, _ := m["__typename"].(string); typ == "TweetWithVisibilityResults" {
				if inner, ok := m["tweet"].(map[string]any); ok {
					m = inner
				}
			}
			restID := stringField(m, "rest_id")
			if art, ok := m["article"].(map[string]any); ok && (targetID == "" || restID == "" || restID == targetID) {
				if ar, ok := art["article_results"].(map[string]any); ok {
					if r, ok := ar["result"].(map[string]any); ok {
						title = stringField(r, "title")
						if pt := stringField(r, "plain_text"); pt != "" {
							markdown = pt
							return
						}
						if prev := stringField(r, "preview_text"); prev != "" {
							markdown = prev
							return
						}
					}
				}
			}
			for k, child := range node {
				if k == "article" && targetID != "" && restID != "" && restID != targetID {
					continue
				}
				walk(child)
			}
		case []any:
			for _, item := range node {
				walk(item)
			}
		}
	}
	walk(root)
	return title, markdown
}

func extractCreatedTweetID(raw []byte) string {
	var root any
	if json.Unmarshal(raw, &root) != nil {
		return ""
	}
	var found string
	var walk func(v any)
	walk = func(v any) {
		if found != "" {
			return
		}
		switch node := v.(type) {
		case map[string]any:
			if id := stringField(node, "rest_id"); id != "" {
				found = id
				return
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, item := range node {
				walk(item)
			}
		}
	}
	walk(root)
	return found
}

func pickBestVideoMP4(item map[string]any) string {
	vi, ok := item["video_info"].(map[string]any)
	if !ok {
		return ""
	}
	variants, ok := vi["variants"].([]any)
	if !ok {
		return ""
	}
	bestURL := ""
	bestBitrate := int64(-1)
	for _, rawV := range variants {
		v, ok := rawV.(map[string]any)
		if !ok || stringField(v, "content_type") != "video/mp4" {
			continue
		}
		u := stringField(v, "url")
		br := int64Field(v, "bitrate")
		if isValidHTTPURL(u) && br >= bestBitrate {
			bestBitrate = br
			bestURL = u
		}
	}
	return bestURL
}

func extractBottomCursor(raw []byte) string {
	var root any
	if json.Unmarshal(raw, &root) != nil {
		return ""
	}
	var cursor string
	var walk func(v any)
	walk = func(v any) {
		if cursor != "" {
			return
		}
		switch node := v.(type) {
		case map[string]any:
			if ct, _ := node["cursorType"].(string); ct == "Bottom" {
				if val, _ := node["value"].(string); val != "" {
					cursor = val
					return
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, item := range node {
				walk(item)
			}
		}
	}
	walk(root)
	return cursor
}

func stringField(m map[string]any, key string) string {
	if len(m) == 0 {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func int64Field(m map[string]any, key string) int64 {
	if len(m) == 0 {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	default:
		return 0
	}
}

func extraInt64(extras domain.Extras, key string) int64 {
	if len(extras) == 0 {
		return 0
	}
	return int64Field(map[string]any(extras), key)
}
