package domain

import (
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"slices"
)

// MaxInlineMediaBytes is the strict upper bound (2 MiB) on MediaRef.InlineBytes.
// Larger attachments must be stored in BlobStore and referenced by BlobSHA256.
const MaxInlineMediaBytes = 2 << 20

// ReadSeekCloser combines io.ReadSeeker and io.Closer for streaming media access.
type ReadSeekCloser interface {
	io.ReadSeeker
	io.Closer
}

// MediaRefState identifies which of the 4 mutually exclusive payload states
// a MediaRef carries.
type MediaRefState string

const (
	MediaRefStateEmpty      MediaRefState = ""
	MediaRefStateBlob       MediaRefState = "blob"
	MediaRefStateRemoteURL  MediaRefState = "remote_url"
	MediaRefStateInline     MediaRefState = "inline"
	MediaRefStateProviderID MediaRefState = "provider_id"
)

// MediaRef points to a media attachment by content-addressed blob digest,
// remote HTTP(S) URL, small inline byte slice (<= 2 MiB), or platform-issued
// opaque ProviderMediaID.
type MediaRef struct {
	BlobSHA256      string `json:"blob_sha256,omitempty"`
	RemoteURL       string `json:"remote_url,omitempty"`
	InlineBytes     []byte `json:"inline_bytes,omitempty"`
	ProviderMediaID string `json:"provider_media_id,omitempty"`
	MimeType        string `json:"mime_type,omitempty"`
	Filename        string `json:"filename,omitempty"`
	SizeBytes       int64  `json:"size_bytes,omitempty"`
	Width           int32  `json:"width,omitempty"`
	Height          int32  `json:"height,omitempty"`
	DurationMs      int64  `json:"duration_ms,omitempty"`
	Extras          Extras `json:"extras,omitempty"`
}

// State reports the active MediaRefState. Use Validate() to enforce exclusivity.
func (m MediaRef) State() MediaRefState {
	switch {
	case m.BlobSHA256 != "":
		return MediaRefStateBlob
	case m.RemoteURL != "":
		return MediaRefStateRemoteURL
	case len(m.InlineBytes) > 0:
		return MediaRefStateInline
	case m.ProviderMediaID != "":
		return MediaRefStateProviderID
	default:
		return MediaRefStateEmpty
	}
}

// NeedsUpload reports whether m carries local bytes/digest requiring upstream upload.
func (m MediaRef) NeedsUpload() bool {
	st := m.State()
	return st == MediaRefStateBlob || st == MediaRefStateInline
}

// Validate checks that m specifies exactly one of BlobSHA256, RemoteURL,
// InlineBytes, or ProviderMediaID, enforces the 2 MiB inline ceiling, validates
// SHA-256 / URL syntax, and validates Extras keys.
func (m MediaRef) Validate() error {
	setCount := 0
	if m.BlobSHA256 != "" {
		setCount++
	}
	if m.RemoteURL != "" {
		setCount++
	}
	if len(m.InlineBytes) > 0 {
		setCount++
	}
	if m.ProviderMediaID != "" {
		setCount++
	}
	if setCount == 0 {
		return WrapError(ErrInvalidArgument, "media_ref must specify one of blob_sha256, remote_url, inline_bytes, or provider_media_id")
	}
	if setCount > 1 {
		return WrapError(ErrInvalidArgument, "media_ref must specify exactly one of blob_sha256, remote_url, inline_bytes, or provider_media_id")
	}

	if m.BlobSHA256 != "" {
		if len(m.BlobSHA256) != 64 {
			return WrapError(ErrInvalidArgument, fmt.Sprintf("invalid blob_sha256 length %d (want 64 hex chars)", len(m.BlobSHA256)))
		}
		if _, err := hex.DecodeString(m.BlobSHA256); err != nil {
			return WrapError(ErrInvalidArgument, fmt.Sprintf("invalid blob_sha256 hex: %v", err))
		}
	}

	if m.RemoteURL != "" {
		u, err := url.Parse(m.RemoteURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return WrapError(ErrInvalidArgument, fmt.Sprintf("invalid remote_url %q: must be an absolute http(s) URL", m.RemoteURL))
		}
	}

	if len(m.InlineBytes) > MaxInlineMediaBytes {
		return WrapError(
			ErrPayloadTooLarge,
			fmt.Sprintf("inline_bytes size %d exceeds maximum %d bytes (2 MiB); store in BlobStore and reference blob_sha256", len(m.InlineBytes), MaxInlineMediaBytes),
			WithDetail("size_bytes", len(m.InlineBytes)),
			WithDetail("max_bytes", MaxInlineMediaBytes),
		)
	}

	if err := m.Extras.Validate(); err != nil {
		return err
	}
	return nil
}

// Clone returns a copy of m with independent InlineBytes and Extras.
func (m MediaRef) Clone() MediaRef {
	out := m
	if len(m.InlineBytes) > 0 {
		out.InlineBytes = slices.Clone(m.InlineBytes)
	}
	out.Extras = m.Extras.Clone()
	return out
}
