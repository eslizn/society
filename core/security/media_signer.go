package security

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	mediaTokenVersion = "v1"
	mediaSignerInfo   = "society.v2.media-signer.hmac-sha256.v1"
)

var (
	// ErrInvalidMediaToken is returned when a signed media token is malformed or fails HMAC verification.
	ErrInvalidMediaToken = errors.New("security: invalid media token")
	// ErrExpiredMediaToken is returned when a signed media token is valid but past its expiration time.
	ErrExpiredMediaToken = errors.New("security: expired media token")
)

// MediaSigner mints and verifies short-lived HMAC-SHA256 URL tokens binding a
// content-addressed blob SHA-256 digest to an explicit expiration timestamp.
type MediaSigner struct {
	key []byte
}

// NewMediaSigner constructs a MediaSigner with an HKDF-SHA256 derived HMAC key.
func NewMediaSigner(secret []byte) (*MediaSigner, error) {
	if len(secret) == 0 {
		return nil, ErrEmptyKey
	}
	key, err := hkdf.Key(sha256.New, secret, []byte(hkdfSalt), mediaSignerInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("security: derive media signer key: %w", err)
	}
	return &MediaSigner{key: key}, nil
}

// NewMediaSignerFromBox derives a MediaSigner subkey from an encrypted SecretBox.
func NewMediaSignerFromBox(box *SecretBox) (*MediaSigner, error) {
	if box == nil || box.IsPlaintext() {
		return nil, ErrEmptyKey
	}
	key, err := box.DeriveKey("media-signer", mediaTokenVersion, 32)
	if err != nil {
		return nil, err
	}
	return &MediaSigner{key: key}, nil
}

// Sign mints a URL-safe base64 token of the form "<payload>.<signature>" valid
// until now.Add(ttl). Millisecond precision is preserved so sub-second TTLs
// behave deterministically in tests.
func (s *MediaSigner) Sign(blobSHA256 string, ttl time.Duration, now time.Time) string {
	if s == nil || len(s.key) == 0 {
		return ""
	}
	digest := strings.ToLower(strings.TrimSpace(blobSHA256))
	expMs := now.Add(ttl).UnixMilli()
	payload := mediaTokenVersion + "|" + digest + "|" + strconv.FormatInt(expMs, 10)
	encodedPayload := base64.RawURLEncoding.EncodeToString([]byte(payload))
	mac := s.computeMAC(encodedPayload)
	encodedMAC := base64.RawURLEncoding.EncodeToString(mac)
	return encodedPayload + "." + encodedMAC
}

// Verify validates token's HMAC-SHA256 signature in constant time and checks
// that now is strictly before the token's expiration timestamp.
func (s *MediaSigner) Verify(token string, now time.Time) (string, error) {
	if s == nil || len(s.key) == 0 || token == "" {
		return "", ErrInvalidMediaToken
	}
	encodedPayload, encodedMAC, ok := strings.Cut(token, ".")
	if !ok || encodedPayload == "" || encodedMAC == "" || strings.Contains(encodedMAC, ".") {
		return "", ErrInvalidMediaToken
	}

	providedMAC, err := base64.RawURLEncoding.DecodeString(encodedMAC)
	if err != nil {
		return "", ErrInvalidMediaToken
	}
	expectedMAC := s.computeMAC(encodedPayload)
	if !hmac.Equal(providedMAC, expectedMAC) {
		return "", ErrInvalidMediaToken
	}

	rawPayload, err := base64.RawURLEncoding.DecodeString(encodedPayload)
	if err != nil {
		return "", ErrInvalidMediaToken
	}
	parts := strings.Split(string(rawPayload), "|")
	if len(parts) != 3 || parts[0] != mediaTokenVersion || parts[1] == "" {
		return "", ErrInvalidMediaToken
	}
	expMs, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return "", ErrInvalidMediaToken
	}
	if now.UnixMilli() >= expMs {
		return "", ErrExpiredMediaToken
	}
	return parts[1], nil
}

func (s *MediaSigner) computeMAC(encodedPayload string) []byte {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(encodedPayload))
	return mac.Sum(nil)
}
