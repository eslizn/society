package models

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	MediaKindImage    = "image"
	MediaKindVideo    = "video"
	MediaKindAudio    = "audio"
	MediaKindDocument = "document"
)

// PlatformMediaRef caches a platform-native media identifier (e.g. WeChat
// permanent media_id, WeChat article image URL, or Telegram file_id) so the
// same asset is not re-uploaded on repeated publications.
type PlatformMediaRef struct {
	MediaID   string     `json:"media_id,omitempty"`
	URL       string     `json:"url,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// MediaAsset stores metadata and cached remote references for a file persisted
// through go.laravel.com/storage.
type MediaAsset struct {
	ID               int64     `json:"id"`
	OwnerUserID      int64     `json:"owner_user_id"`
	Disk             string    `json:"disk" db:",default"`
	Path             string    `json:"path"`
	OriginalName     string    `json:"original_name"`
	MimeType         string    `json:"mime_type" db:",default"`
	MediaKind        string    `json:"media_kind" db:",default"`
	SizeBytes        int64     `json:"size_bytes" db:",default"`
	SHA256           string    `json:"sha256" db:",default"`
	PlatformRefsJSON string    `json:"platform_refs_json" db:"platform_refs_json,default"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// MediaKindForMIME maps a detected MIME type to one of the normalized media kinds.
func MediaKindForMIME(mimeType string) string {
	lower := strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.HasPrefix(lower, "image/"):
		return MediaKindImage
	case strings.HasPrefix(lower, "video/"):
		return MediaKindVideo
	case strings.HasPrefix(lower, "audio/"):
		return MediaKindAudio
	default:
		return MediaKindDocument
	}
}

func (m *MediaAsset) PlatformRefs() map[string]PlatformMediaRef {
	if strings.TrimSpace(m.PlatformRefsJSON) == "" {
		return map[string]PlatformMediaRef{}
	}
	var refs map[string]PlatformMediaRef
	if err := json.Unmarshal([]byte(m.PlatformRefsJSON), &refs); err != nil || refs == nil {
		return map[string]PlatformMediaRef{}
	}

	return refs
}

func (m *MediaAsset) SetPlatformRef(key string, ref PlatformMediaRef) {
	refs := m.PlatformRefs()
	refs[key] = ref
	raw, err := json.Marshal(refs)
	if err != nil {
		return
	}
	m.PlatformRefsJSON = string(raw)
}

func (m *MediaAsset) IsImage() bool {
	return m.MediaKind == MediaKindImage
}
