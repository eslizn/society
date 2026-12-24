package security

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSecretBoxRoundTripAndTamperDetection(t *testing.T) {
	if _, err := NewSecretBox(nil); !errors.Is(err, ErrEmptyKey) {
		t.Fatalf("expected ErrEmptyKey for nil key, got %v", err)
	}

	box, err := NewSecretBox([]byte("super-secret-master-key-32-bytes!"))
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	if box.IsPlaintext() {
		t.Fatalf("expected encrypted box, got plaintext")
	}
	if len(box.Warnings()) != 0 {
		t.Fatalf("expected no warnings, got %v", box.Warnings())
	}

	c1, err := box.Encrypt("bot123456:ABC-DEF")
	if err != nil {
		t.Fatalf("Encrypt #1: %v", err)
	}
	c2, err := box.Encrypt("bot123456:ABC-DEF")
	if err != nil {
		t.Fatalf("Encrypt #2: %v", err)
	}
	if c1 == c2 {
		t.Fatalf("expected unique random nonces across encryptions")
	}
	if !IsEncrypted(c1) {
		t.Fatalf("expected IsEncrypted true for %q", c1)
	}

	got, err := box.Decrypt(c1)
	if err != nil || got != "bot123456:ABC-DEF" {
		t.Fatalf("Decrypt mismatch: got %q, err=%v", got, err)
	}

	// Tampered ciphertext must fail authentication.
	tampered := c1[:len(c1)-1] + string(c1[len(c1)-1]^0x01)
	if _, err := box.Decrypt(tampered); err == nil {
		t.Fatalf("expected error on tampered ciphertext")
	}

	// Different key must fail decryption.
	otherBox, err := NewSecretBox([]byte("another-master-key-entirely-diff!"))
	if err != nil {
		t.Fatalf("NewSecretBox other: %v", err)
	}
	if _, err := otherBox.Decrypt(c1); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed with wrong key, got %v", err)
	}

	// Context isolation: ciphertext for account-1 cannot decrypt under account-2.
	scoped, err := box.EncryptWithContext("account-secret", "acc-1", "oauth-token")
	if err != nil {
		t.Fatalf("EncryptWithContext: %v", err)
	}
	if got, err := box.DecryptWithContext("account-secret", "acc-1", scoped); err != nil || got != "oauth-token" {
		t.Fatalf("DecryptWithContext acc-1 failed: got=%q err=%v", got, err)
	}
	if _, err := box.DecryptWithContext("account-secret", "acc-2", scoped); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed across contexts, got %v", err)
	}
}

func TestLoadSecretBoxFromFilePermissions(t *testing.T) {
	dir := t.TempDir()

	strictPath := filepath.Join(dir, "strict.key")
	if err := os.WriteFile(strictPath, []byte("my-key-material\n"), 0o600); err != nil {
		t.Fatalf("write strict key: %v", err)
	}
	strictBox, err := LoadSecretBoxFromFile(strictPath)
	if err != nil {
		t.Fatalf("LoadSecretBoxFromFile strict: %v", err)
	}
	if strictBox.PermissionWarning() != "" || len(strictBox.Warnings()) != 0 {
		t.Fatalf("expected no warning for 0600 file, got %q", strictBox.PermissionWarning())
	}
	if strictBox.SourcePath() != strictPath {
		t.Fatalf("unexpected source path %q", strictBox.SourcePath())
	}

	widePath := filepath.Join(dir, "wide.key")
	if err := os.WriteFile(widePath, []byte("my-key-material\n"), 0o644); err != nil {
		t.Fatalf("write wide key: %v", err)
	}
	if err := os.Chmod(widePath, 0o644); err != nil {
		t.Fatalf("chmod wide key: %v", err)
	}
	wideBox, err := LoadSecretBoxFromFile(widePath)
	if err != nil {
		t.Fatalf("LoadSecretBoxFromFile wide: %v", err)
	}
	if wideBox.PermissionWarning() == "" {
		t.Fatalf("expected permission warning for 0644 key file")
	}

	// Both files contained the same trimmed key, so they decrypt each other.
	ct, err := strictBox.Encrypt("hello")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	pt, err := wideBox.Decrypt(ct)
	if err != nil || pt != "hello" {
		t.Fatalf("expected identical key derivation after trailing newline trim, got %q err=%v", pt, err)
	}

	// Empty key file must fail.
	emptyPath := filepath.Join(dir, "empty.key")
	if err := os.WriteFile(emptyPath, []byte("\n"), 0o600); err != nil {
		t.Fatalf("write empty key: %v", err)
	}
	if _, err := LoadSecretBoxFromFile(emptyPath); !errors.Is(err, ErrEmptyKey) {
		t.Fatalf("expected ErrEmptyKey for empty file, got %v", err)
	}
}

func TestPlaintextBoxAndMaskHelpers(t *testing.T) {
	pbox := NewPlaintextBox()
	if !pbox.IsPlaintext() {
		t.Fatalf("expected IsPlaintext true")
	}
	if len(pbox.Warnings()) == 0 {
		t.Fatalf("expected warning in plaintext mode")
	}
	enc, err := pbox.Encrypt("dev-token")
	if err != nil {
		t.Fatalf("plaintext Encrypt: %v", err)
	}
	dec, err := pbox.Decrypt(enc)
	if err != nil || dec != "dev-token" {
		t.Fatalf("plaintext Decrypt: got %q err=%v", dec, err)
	}

	realBox, _ := NewSecretBox([]byte("real-key"))
	realCT, _ := realBox.Encrypt("secret")
	if _, err := pbox.Decrypt(realCT); !errors.Is(err, ErrPlaintextCannotDecrypt) {
		t.Fatalf("expected ErrPlaintextCannotDecrypt, got %v", err)
	}

	if !IsMaskedOrEmpty("") || !IsMaskedOrEmpty(MaskSecret) || IsMaskedOrEmpty("new-val") {
		t.Fatalf("IsMaskedOrEmpty mismatch")
	}
	if MaskValue("") != "" || MaskValue("abc") != MaskSecret {
		t.Fatalf("MaskValue mismatch")
	}
}

func TestMediaSignerSignVerifyAndExpiry(t *testing.T) {
	if _, err := NewMediaSigner(nil); !errors.Is(err, ErrEmptyKey) {
		t.Fatalf("expected ErrEmptyKey, got %v", err)
	}

	box, err := NewSecretBox([]byte("media-master-secret"))
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	signer, err := NewMediaSignerFromBox(box)
	if err != nil {
		t.Fatalf("NewMediaSignerFromBox: %v", err)
	}

	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	digest := strings.Repeat("ab", 32)
	token := signer.Sign(digest, 30*time.Second, now)

	// Token must be URL-path safe (no '/', '+', '=').
	if strings.ContainsAny(token, "/+=") {
		t.Fatalf("token contains non-URL-safe characters: %q", token)
	}

	got, err := signer.Verify(token, now.Add(29*time.Second+999*time.Millisecond))
	if err != nil || got != digest {
		t.Fatalf("Verify before expiry failed: got=%q err=%v", got, err)
	}

	// Exact expiry boundary must reject with ErrExpiredMediaToken.
	if _, err := signer.Verify(token, now.Add(30*time.Second)); !errors.Is(err, ErrExpiredMediaToken) {
		t.Fatalf("expected ErrExpiredMediaToken at boundary, got %v", err)
	}

	// Tampered token must fail with ErrInvalidMediaToken.
	tampered := token[:len(token)-2] + "AA"
	if tampered == token {
		tampered = token[:len(token)-2] + "BB"
	}
	if _, err := signer.Verify(tampered, now); !errors.Is(err, ErrInvalidMediaToken) {
		t.Fatalf("expected ErrInvalidMediaToken for tampered token, got %v", err)
	}

	// Different key must reject.
	otherSigner, _ := NewMediaSigner([]byte("different-secret"))
	if _, err := otherSigner.Verify(token, now); !errors.Is(err, ErrInvalidMediaToken) {
		t.Fatalf("expected ErrInvalidMediaToken for different key, got %v", err)
	}
}

func TestSecurityConcurrency(t *testing.T) {
	box, err := NewSecretBox([]byte("concurrent-secret-key"))
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	signer, err := NewMediaSignerFromBox(box)
	if err != nil {
		t.Fatalf("NewMediaSignerFromBox: %v", err)
	}

	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	const workers = 16
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			ct, err := box.Encrypt("secret-payload")
			if err != nil {
				t.Errorf("Encrypt: %v", err)
				return
			}
			pt, err := box.Decrypt(ct)
			if err != nil || pt != "secret-payload" {
				t.Errorf("Decrypt: got=%q err=%v", pt, err)
				return
			}
			tok := signer.Sign("deadbeef", time.Minute, now)
			got, err := signer.Verify(tok, now.Add(10*time.Second))
			if err != nil || got != "deadbeef" {
				t.Errorf("Verify: got=%q err=%v", got, err)
			}
		}()
	}
	wg.Wait()
}
