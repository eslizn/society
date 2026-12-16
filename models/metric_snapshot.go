package models

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	MetricScopeAccount = "account"
	MetricScopePost    = "post"
)

// MetricSnapshot captures one daily account-level or post-level analytics
// snapshot pulled from an integrated platform connector.
type MetricSnapshot struct {
	ID               int64     `json:"id"`
	AccountID        int64     `json:"account_id"`
	Platform         string    `json:"platform"`
	Scope            string    `json:"scope" db:",default"`
	ExternalObjectID string    `json:"external_object_id" db:",default"`
	ObjectTitle      string    `json:"object_title" db:",default"`
	SnapshotDate     string    `json:"snapshot_date"`
	CapturedAt       time.Time `json:"captured_at"`
	Followers        int64     `json:"followers" db:",default"`
	Following        int64     `json:"following" db:",default"`
	PostsCount       int64     `json:"posts_count" db:",default"`
	Views            int64     `json:"views" db:",default"`
	Likes            int64     `json:"likes" db:",default"`
	Comments         int64     `json:"comments" db:",default"`
	Shares           int64     `json:"shares" db:",default"`
	ExtraJSON        string    `json:"extra_json" db:"extra_json,default"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (m *MetricSnapshot) Extra() map[string]any {
	if strings.TrimSpace(m.ExtraJSON) == "" {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(m.ExtraJSON), &out); err != nil || out == nil {
		return map[string]any{}
	}

	return out
}

func (m *MetricSnapshot) SetExtra(extra map[string]any) {
	if len(extra) == 0 {
		m.ExtraJSON = "{}"
		return
	}
	raw, err := json.Marshal(extra)
	if err != nil {
		return
	}
	m.ExtraJSON = string(raw)
}
