// Package security provides zero-dependency cryptographic primitives for Society v2:
//   - SecretBox: AES-256-GCM authenticated encryption with HKDF-SHA256 subkey
//     derivation, explicit file-based key loading (zero env vars), and an
//     explicit development plaintext fallback mode.
//   - MediaSigner: HMAC-SHA256 time-bounded signed tokens for /media/signed/{token}.
package security

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

const (
	// MaskSecret is the UI/API placeholder returned for non-empty secret fields.
	// Submitting "" or MaskSecret on updates preserves the previously stored ciphertext.
	MaskSecret = "***"

	ciphertextPrefixV1 = "enc:v1:"
	plaintextPrefixV1  = "plain:v1:"

	defaultPurpose = "society-secret"
	defaultEntity  = "default"
	hkdfSalt       = "society.v2.secretbox.salt.v1"
)

var (
	// ErrEmptyKey is returned when constructing a SecretBox or MediaSigner with an empty key.
	ErrEmptyKey = errors.New("security: secret key must not be empty")
	// ErrInvalidCiphertext is returned when a ciphertext string has an unrecognized format or encoding.
	ErrInvalidCiphertext = errors.New("security: invalid ciphertext format")
	// ErrDecryptFailed is returned when AES-GCM authentication or decryption fails.
	ErrDecryptFailed = errors.New("security: decryption or authentication failed")
	// ErrPlaintextCannotDecrypt is returned when a plaintext-mode SecretBox encounters real ciphertext.
	ErrPlaintextCannotDecrypt = errors.New("security: plaintext SecretBox cannot decrypt encrypted payload")
)

// SecretBox encrypts and decrypts sensitive account credentials and configuration values.
type SecretBox struct {
	masterKey   []byte
	plaintext   bool
	sourcePath  string
	fileMode    fs.FileMode
	permWarning string
}

// NewSecretBox constructs an AES-256-GCM SecretBox backed by an HKDF-SHA256
// master key derived from key.
func NewSecretBox(key []byte) (*SecretBox, error) {
	if len(key) == 0 {
		return nil, ErrEmptyKey
	}
	derived, err := hkdf.Key(sha256.New, key, []byte(hkdfSalt), "master", 32)
	if err != nil {
		return nil, fmt.Errorf("security: derive master key: %w", err)
	}
	return &SecretBox{
		masterKey: derived,
	}, nil
}

// NewEphemeralSecretBox generates a fresh key for a single disposable store.
// Never use it for data that must survive a restart.
func NewEphemeralSecretBox() (*SecretBox, error) {
	var key [32]byte
	defer clear(key[:])
	rand.Read(key[:])
	return NewSecretBox(key[:])
}

// LoadSecretBoxFromFile loads a master secret key from path without reading
// any environment variables. If the file permissions are wider than 0600
// (i.e. group or world bits are set), the box still loads and records a
// human-readable warning accessible via PermissionWarning() and Warnings().
func LoadSecretBoxFromFile(path string) (*SecretBox, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, ErrEmptyKey
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("security: stat secret key file %q: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("security: secret key path %q is a directory", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("security: read secret key file %q: %w", path, err)
	}
	key := bytes.TrimRight(raw, "\r\n")
	if len(key) == 0 {
		return nil, fmt.Errorf("security: secret key file %q is empty: %w", path, ErrEmptyKey)
	}
	box, err := NewSecretBox(key)
	if err != nil {
		return nil, err
	}
	box.sourcePath = path
	box.fileMode = info.Mode().Perm()
	if box.fileMode&0o077 != 0 {
		box.permWarning = fmt.Sprintf(
			"secret key file %q has permissions %04o wider than recommended 0600",
			path, box.fileMode,
		)
	}
	return box, nil
}

// NewPlaintextBox creates an explicit development-mode SecretBox that does not
// encrypt payloads. IsPlaintext() returns true and Warnings() emits a prominent
// warning for startup logs and host diagnostics.
func NewPlaintextBox() *SecretBox {
	return &SecretBox{plaintext: true}
}

// IsPlaintext reports whether b is operating in development plaintext mode.
func (b *SecretBox) IsPlaintext() bool {
	if b == nil {
		return true
	}
	return b.plaintext
}

// SourcePath returns the file path b was loaded from, or empty if constructed in memory.
func (b *SecretBox) SourcePath() string {
	if b == nil {
		return ""
	}
	return b.sourcePath
}

// FileMode returns the permission bits observed when loading from a key file.
func (b *SecretBox) FileMode() fs.FileMode {
	if b == nil {
		return 0
	}
	return b.fileMode
}

// PermissionWarning returns a non-empty warning if the key file had permissions
// wider than 0600.
func (b *SecretBox) PermissionWarning() string {
	if b == nil {
		return ""
	}
	return b.permWarning
}

// Warnings returns all active security warnings for this SecretBox (plaintext mode
// or overly permissive key file permissions).
func (b *SecretBox) Warnings() []string {
	if b == nil || b.plaintext {
		return []string{"SecretBox is running in development plaintext mode; inject a keyed SecretBox for production"}
	}
	if b.permWarning != "" {
		return []string{b.permWarning}
	}
	return nil
}

// DeriveKey derives a length-byte subkey using HKDF-SHA256 bound to purpose and info.
func (b *SecretBox) DeriveKey(purpose, info string, length int) ([]byte, error) {
	if b == nil || b.plaintext || len(b.masterKey) == 0 {
		return nil, ErrEmptyKey
	}
	if length <= 0 {
		return nil, fmt.Errorf("security: invalid derived key length %d", length)
	}
	ctxInfo := purpose + ":" + info
	return hkdf.Key(sha256.New, b.masterKey, []byte(hkdfSalt), ctxInfo, length)
}

// Encrypt encrypts plaintext using the default HKDF context.
func (b *SecretBox) Encrypt(plaintext string) (string, error) {
	return b.EncryptWithContext(defaultPurpose, defaultEntity, plaintext)
}

// Decrypt decrypts ciphertext using the default HKDF context.
func (b *SecretBox) Decrypt(ciphertext string) (string, error) {
	return b.DecryptWithContext(defaultPurpose, defaultEntity, ciphertext)
}

// EncryptWithContext encrypts plaintext with an AES-256-GCM DEK derived via
// HKDF-SHA256 for (purpose, entityID), binding the context as GCM AAD.
func (b *SecretBox) EncryptWithContext(purpose, entityID, plaintext string) (string, error) {
	if b == nil || b.plaintext {
		return plaintextPrefixV1 + plaintext, nil
	}
	aead, aad, err := b.newAEAD(purpose, entityID)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("security: generate nonce: %w", err)
	}
	sealed := aead.Seal(nonce, nonce, []byte(plaintext), aad)
	return ciphertextPrefixV1 + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// DecryptWithContext decrypts a ciphertext produced by EncryptWithContext for
// the same (purpose, entityID).
func (b *SecretBox) DecryptWithContext(purpose, entityID, ciphertext string) (string, error) {
	if b == nil || b.plaintext {
		if strings.HasPrefix(ciphertext, ciphertextPrefixV1) {
			return "", ErrPlaintextCannotDecrypt
		}
		return strings.TrimPrefix(ciphertext, plaintextPrefixV1), nil
	}
	if !strings.HasPrefix(ciphertext, ciphertextPrefixV1) {
		return "", ErrInvalidCiphertext
	}
	encoded := strings.TrimPrefix(ciphertext, ciphertextPrefixV1)
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidCiphertext, err)
	}
	aead, aad, err := b.newAEAD(purpose, entityID)
	if err != nil {
		return "", err
	}
	nonceSize := aead.NonceSize()
	if len(raw) < nonceSize+aead.Overhead() {
		return "", ErrInvalidCiphertext
	}
	nonce, body := raw[:nonceSize], raw[nonceSize:]
	plain, err := aead.Open(nil, nonce, body, aad)
	if err != nil {
		return "", ErrDecryptFailed
	}
	return string(plain), nil
}

func (b *SecretBox) newAEAD(purpose, entityID string) (cipher.AEAD, []byte, error) {
	if purpose == "" {
		purpose = defaultPurpose
	}
	if entityID == "" {
		entityID = defaultEntity
	}
	dek, err := b.DeriveKey("dek/"+purpose, entityID, 32)
	if err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, nil, fmt.Errorf("security: create AES cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, fmt.Errorf("security: create AES-GCM: %w", err)
	}
	aad := []byte(ciphertextPrefixV1 + purpose + ":" + entityID)
	return aead, aad, nil
}

// IsEncrypted reports whether value carries the SecretBox v1 ciphertext prefix.
func IsEncrypted(value string) bool {
	return strings.HasPrefix(value, ciphertextPrefixV1)
}

// IsMaskedOrEmpty reports whether a submitted secret field value should preserve
// the existing stored value rather than overwrite it.
func IsMaskedOrEmpty(value string) bool {
	return value == "" || value == MaskSecret
}

// MaskValue returns "" for an unset secret or MaskSecret ("***") for a set secret.
func MaskValue(value string) string {
	if value == "" {
		return ""
	}
	return MaskSecret
}
