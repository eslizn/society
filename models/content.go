package models

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	ContentStatusDraft         = "draft"
	ContentStatusScheduled     = "scheduled"
	ContentStatusPublishing    = "publishing"
	ContentStatusPublished     = "published"
	ContentStatusPartialFailed = "partial_failed"
	ContentStatusFailed        = "failed"

	PublishModePublish = "publish"
	PublishModeDraft   = "draft"

	PublicationStatusPending    = "pending"
	PublicationStatusScheduled  = "scheduled"
	PublicationStatusQueued     = "queued"
	PublicationStatusPublishing = "publishing"
	PublicationStatusPublished  = "published"
	PublicationStatusDraftSaved = "draft_saved"
	PublicationStatusFailed     = "failed"
	PublicationStatusCancelled  = "cancelled"
)

// PublicationOverride stores optional per-account overrides for one publication.
type PublicationOverride struct {
	Title   string   `json:"title,omitempty"`
	Summary string   `json:"summary,omitempty"`
	Body    string   `json:"body,omitempty"`
	Author  string   `json:"author,omitempty"`
	Tags    []string `json:"tags,omitempty"`
}

// ContentItem is one authored or curated content master draft that can be
// distributed to multiple hosted accounts and platforms.
type ContentItem struct {
	ID                int64     `json:"id"`
	OwnerUserID       int64     `json:"owner_user_id"`
	Title             string    `json:"title"`
	Summary           string    `json:"summary" db:",default"`
	BodyMarkdown      string    `json:"body_markdown" db:",default"`
	BodyHTML          string    `json:"body_html" db:",default"`
	TagsJSON          string    `json:"tags_json" db:"tags_json,default"`
	MediaAssetIDsJSON string    `json:"media_asset_ids_json" db:"media_asset_ids_json,default"`
	CoverAssetID      *int64    `json:"cover_asset_id"`
	Status            string    `json:"status" db:",default"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

func (c *ContentItem) Tags() []string {
	if strings.TrimSpace(c.TagsJSON) == "" {
		return []string{}
	}
	var tags []string
	if err := json.Unmarshal([]byte(c.TagsJSON), &tags); err != nil || tags == nil {
		return []string{}
	}

	return tags
}

func (c *ContentItem) SetTags(tags []string) {
	cleaned := make([]string, 0, len(tags))
	seen := map[string]bool{}
	for _, tag := range tags {
		tag = strings.TrimSpace(strings.TrimPrefix(tag, "#"))
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		cleaned = append(cleaned, tag)
	}
	raw, err := json.Marshal(cleaned)
	if err != nil {
		return
	}
	c.TagsJSON = string(raw)
}

func (c *ContentItem) MediaAssetIDs() []int64 {
	if strings.TrimSpace(c.MediaAssetIDsJSON) == "" {
		return []int64{}
	}
	var ids []int64
	if err := json.Unmarshal([]byte(c.MediaAssetIDsJSON), &ids); err != nil || ids == nil {
		return []int64{}
	}

	return ids
}

func (c *ContentItem) SetMediaAssetIDs(ids []int64) {
	cleaned := make([]int64, 0, len(ids))
	seen := map[int64]bool{}
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		cleaned = append(cleaned, id)
	}
	raw, err := json.Marshal(cleaned)
	if err != nil {
		return
	}
	c.MediaAssetIDsJSON = string(raw)
}

// ContentPublication tracks the distribution of one ContentItem to a specific
// hosted account and optional target container (channel, group, draft box, feed).
type ContentPublication struct {
	ID             int64      `json:"id"`
	ContentItemID  int64      `json:"content_item_id"`
	AccountID      int64      `json:"account_id"`
	TargetID       *int64     `json:"target_id"`
	Platform       string     `json:"platform" db:",default"`
	PublishMode    string     `json:"publish_mode" db:",default"`
	ScheduledAt    *time.Time `json:"scheduled_at"`
	OverrideJSON   string     `json:"override_json" db:"override_json,default"`
	Status         string     `json:"status" db:",default"`
	DeliveryTaskID *int64     `json:"delivery_task_id"`
	RemotePostID   string     `json:"remote_post_id" db:",default"`
	RemoteURL      string     `json:"remote_url" db:",default"`
	ErrorMessage   *string    `json:"error_message"`
	PublishedAt    *time.Time `json:"published_at"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func (p *ContentPublication) Override() PublicationOverride {
	if strings.TrimSpace(p.OverrideJSON) == "" {
		return PublicationOverride{}
	}
	var out PublicationOverride
	if err := json.Unmarshal([]byte(p.OverrideJSON), &out); err != nil {
		return PublicationOverride{}
	}

	return out
}

func (p *ContentPublication) SetOverride(ov PublicationOverride) {
	raw, err := json.Marshal(ov)
	if err != nil {
		return
	}
	p.OverrideJSON = string(raw)
}
