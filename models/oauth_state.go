package models

import (
	"encoding/json"
	"strings"
	"time"
)

// OAuthState stores short-lived CSRF state and PKCE verifier parameters across
// OAuth2 authorization redirects.
type OAuthState struct {
	ID                 int64     `json:"id"`
	State              string    `json:"state"`
	OwnerUserID        int64     `json:"owner_user_id"`
	Platform           string    `json:"platform"`
	AccountType        string    `json:"account_type" db:",default"`
	ReconnectAccountID *int64    `json:"reconnect_account_id"`
	CodeVerifier       string    `json:"-" db:",default"`
	ExtraJSON          string    `json:"extra_json" db:"extra_json,default"`
	ExpiresAt          time.Time `json:"expires_at"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

func (OAuthState) TableName() string {
	return "oauth_states"
}

func (s *OAuthState) Extra() map[string]string {
	if strings.TrimSpace(s.ExtraJSON) == "" {
		return map[string]string{}
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(s.ExtraJSON), &out); err != nil || out == nil {
		return map[string]string{}
	}

	return out
}

func (s *OAuthState) SetExtra(extra map[string]string) {
	if len(extra) == 0 {
		s.ExtraJSON = "{}"
		return
	}
	raw, err := json.Marshal(extra)
	if err != nil {
		return
	}
	s.ExtraJSON = string(raw)
}
