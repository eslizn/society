package models

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

const (
	ExecutorStatusOnline   = "online"
	ExecutorStatusOffline  = "offline"
	ExecutorStatusDegraded = "degraded"

	// ExecutorHeartbeatTTL defines how long an executor node stays considered
	// live without sending a fresh heartbeat.
	ExecutorHeartbeatTTL = 2 * time.Minute
)

// ExecutorMeta carries worker diagnostics and slot telemetry in MetaJSON.
type ExecutorMeta struct {
	WorkerVersion string `json:"worker_version,omitempty"`
	Browser       string `json:"browser,omitempty"`
	ActiveJobs    int    `json:"active_jobs,omitempty"`
	Host          string `json:"host,omitempty"`
	LastError     string `json:"last_error,omitempty"`
}

// ExecutorNode represents a remotely running Playwright / Agent RPA worker
// owned by an operator and authenticated via a per-node bearer token.
type ExecutorNode struct {
	ID               int64      `json:"id"`
	OwnerUserID      int64      `json:"owner_user_id"`
	Name             string     `json:"name"`
	TokenHash        string     `json:"-"`
	TokenPrefix      string     `json:"token_prefix" db:",default"`
	PlatformsJSON    string     `json:"platforms_json" db:"platforms_json,default"`
	CapabilitiesJSON string     `json:"capabilities_json" db:"capabilities_json,default"`
	RegionTag        string     `json:"region_tag" db:",default"`
	MaxConcurrency   int        `json:"max_concurrency" db:",default"`
	Status           string     `json:"status" db:",default"`
	LastHeartbeatAt  *time.Time `json:"last_heartbeat_at"`
	MetaJSON         string     `json:"meta_json" db:"meta_json,default"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

func (ExecutorNode) TableName() string {
	return "executor_nodes"
}

func (n *ExecutorNode) Platforms() []string {
	if strings.TrimSpace(n.PlatformsJSON) == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(n.PlatformsJSON), &out); err != nil {
		return nil
	}

	return out
}

func (n *ExecutorNode) SetPlatforms(platforms []string) {
	cleaned := make([]string, 0, len(platforms))
	for _, p := range platforms {
		trimmed := strings.TrimSpace(strings.ToLower(p))
		if trimmed != "" && !slices.Contains(cleaned, trimmed) {
			cleaned = append(cleaned, trimmed)
		}
	}
	raw, err := json.Marshal(cleaned)
	if err != nil {
		return
	}
	n.PlatformsJSON = string(raw)
}

func (n *ExecutorNode) SupportsPlatform(platform string) bool {
	return slices.Contains(n.Platforms(), strings.TrimSpace(strings.ToLower(platform)))
}

func (n *ExecutorNode) CapabilitiesMap() map[string]any {
	if strings.TrimSpace(n.CapabilitiesJSON) == "" {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(n.CapabilitiesJSON), &out); err != nil || out == nil {
		return map[string]any{}
	}

	return out
}

func (n *ExecutorNode) SetCapabilitiesMap(caps map[string]any) {
	if len(caps) == 0 {
		n.CapabilitiesJSON = "{}"
		return
	}
	raw, err := json.Marshal(caps)
	if err != nil {
		return
	}
	n.CapabilitiesJSON = string(raw)
}

func (n *ExecutorNode) Meta() ExecutorMeta {
	if strings.TrimSpace(n.MetaJSON) == "" {
		return ExecutorMeta{}
	}
	var out ExecutorMeta
	if err := json.Unmarshal([]byte(n.MetaJSON), &out); err != nil {
		return ExecutorMeta{}
	}

	return out
}

func (n *ExecutorNode) SetMeta(meta ExecutorMeta) {
	raw, err := json.Marshal(meta)
	if err != nil {
		return
	}
	n.MetaJSON = string(raw)
}

// IsLive reports whether the node has an online/degraded state and a recent
// heartbeat within ExecutorHeartbeatTTL.
func (n *ExecutorNode) IsLive(now time.Time) bool {
	if n == nil || n.LastHeartbeatAt == nil {
		return false
	}
	if n.Status != ExecutorStatusOnline && n.Status != ExecutorStatusDegraded {
		return false
	}

	return now.Sub(*n.LastHeartbeatAt) <= ExecutorHeartbeatTTL
}
