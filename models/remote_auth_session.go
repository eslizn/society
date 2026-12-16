package models

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	RemoteAuthPending    = "pending"
	RemoteAuthQRReady    = "qr_ready"
	RemoteAuthScanned    = "scanned"
	RemoteAuthAuthorized = "authorized"
	RemoteAuthExpired    = "expired"
	RemoteAuthFailed     = "failed"
	RemoteAuthCancelled  = "cancelled"
)

// RemoteAuthSession tracks an interactive QR / cookie authorization handshake
// bridged through a bound remote RPA executor node.
type RemoteAuthSession struct {
	ID             int64     `json:"id"`
	SessionID      string    `json:"session_id"`
	OwnerUserID    int64     `json:"owner_user_id"`
	ExecutorNodeID int64     `json:"executor_node_id"`
	AccountID      *int64    `json:"account_id"`
	Platform       string    `json:"platform"`
	AccountType    string    `json:"account_type" db:",default"`
	DisplayName    string    `json:"display_name" db:",default"`
	Status         string    `json:"status" db:",default"`
	QRImageDataURL string    `json:"qr_image_data_url" db:"qr_image_data_url,default"`
	QRText         string    `json:"qr_text" db:",default"`
	ExternalID     string    `json:"external_id" db:",default"`
	Username       string    `json:"username" db:",default"`
	AuthMetaJSON   string    `json:"auth_meta_json" db:"auth_meta_json,default"`
	ErrorMessage   *string   `json:"error_message"`
	ExpiresAt      time.Time `json:"expires_at"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (RemoteAuthSession) TableName() string {
	return "remote_auth_sessions"
}

func (s *RemoteAuthSession) AuthMeta() map[string]any {
	if strings.TrimSpace(s.AuthMetaJSON) == "" {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(s.AuthMetaJSON), &out); err != nil || out == nil {
		return map[string]any{}
	}

	return out
}

func (s *RemoteAuthSession) SetAuthMeta(meta map[string]any) {
	if len(meta) == 0 {
		s.AuthMetaJSON = "{}"
		return
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return
	}
	s.AuthMetaJSON = string(raw)
}
