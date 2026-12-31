package xiaohongshupersonal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"strings"

	"github.com/eslizn/society/core/domain"
)

// DefaultSSKServerPublicKeyHex is Xiaohongshu's X25519 server public key used
// during login/activate and login/qrcode/status SSK key exchange.
const DefaultSSKServerPublicKeyHex = "2abd22ca0b02bb78a760935708be24e09bb369843669f235c5bc1cec11fab26f"

// SSKKeyPair holds an ephemeral X25519 key pair generated for one login flow.
type SSKKeyPair struct {
	privateKey *ecdh.PrivateKey
	PublicB64  string
}

// GenerateSSKKeyPair creates a fresh X25519 key pair for Xiaohongshu webSsk exchange.
func GenerateSSKKeyPair() (*SSKKeyPair, error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, "failed to generate X25519 key pair")
	}
	return &SSKKeyPair{
		privateKey: priv,
		PublicB64:  base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()),
	}, nil
}

// DecryptSSK decrypts the 60-byte (80-char base64) AES-256-GCM SSK envelope
// returned by login/activate or login/qrcode/status using raw X25519 shared secret
// (no KDF, no AAD): nonce[0:12] || ciphertext[12:len-16] || tag[len-16:].
func (kp *SSKKeyPair) DecryptSSK(encB64, serverPubHex string) (string, error) {
	if kp == nil || kp.privateKey == nil {
		return "", domain.WrapError(domain.ErrInvalidArgument, "missing X25519 private key for SSK decryption")
	}
	encB64 = strings.TrimSpace(encB64)
	if encB64 == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "empty encrypted SSK payload")
	}
	if strings.TrimSpace(serverPubHex) == "" {
		serverPubHex = DefaultSSKServerPublicKeyHex
	}
	serverPubBytes, err := hex.DecodeString(strings.TrimSpace(serverPubHex))
	if err != nil {
		return "", domain.WrapError(domain.ErrInvalidArgument, "invalid SSK server public key hex")
	}
	serverPub, err := ecdh.X25519().NewPublicKey(serverPubBytes)
	if err != nil {
		return "", domain.WrapError(domain.ErrInvalidArgument, "invalid X25519 server public key")
	}
	shared, err := kp.privateKey.ECDH(serverPub)
	if err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "X25519 ECDH key agreement failed")
	}
	raw, err := base64.StdEncoding.DecodeString(encB64)
	if err != nil {
		return "", domain.WrapError(domain.ErrInvalidArgument, "invalid base64 encrypted SSK")
	}
	if len(raw) < 12+16 {
		return "", domain.WrapError(domain.ErrInvalidArgument, "encrypted SSK payload too short")
	}
	block, err := aes.NewCipher(shared)
	if err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to initialize AES-256 cipher for SSK")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to initialize AES-256-GCM for SSK")
	}
	nonce := raw[:12]
	ctAndTag := raw[12:]
	plain, err := gcm.Open(nil, nonce, ctAndTag, nil)
	if err != nil {
		return "", domain.WrapError(domain.ErrAuthRequired, "failed to decrypt Xiaohongshu webSsk")
	}
	return base64.StdEncoding.EncodeToString(plain), nil
}

// BuildEncSSKFields derives the x6 and x7 envelope maps for an x-s signature
// from a decrypted base64 (or raw UTF-8) webSsk secret and full 16-byte MD5 digest.
func BuildEncSSKFields(appID, webSSK string, md5FullBytes []byte, tsMS int64, randU32 uint32) (map[string]string, map[string]string, error) {
	webSSK = strings.TrimSpace(webSSK)
	if webSSK == "" {
		return nil, nil, nil
	}
	if appID == "" {
		appID = "xhs-pc-web"
	}
	secret, err := decodeSSKSecret(webSSK)
	if err != nil {
		return nil, nil, err
	}
	var nonce [4]byte
	binary.LittleEndian.PutUint32(nonce[:], uint32(tsMS)+randU32)

	h1 := sha1.New()
	h1.Write(secret)
	h1.Write(nonce[:])
	digest := h1.Sum(nil)

	encSSK := make([]byte, 0, len(nonce)+len(digest)+max(0, len(secret)-32))
	encSSK = append(encSSK, nonce[:]...)
	encSSK = append(encSSK, digest...)
	if len(secret) > 32 {
		encSSK = append(encSSK, secret[32:]...)
	}

	h2 := sha1.New()
	h2.Write(md5FullBytes)
	h2.Write(encSSK)
	x6Sum := h2.Sum(nil)

	x6 := map[string]string{appID: base64.StdEncoding.EncodeToString(x6Sum)}
	x7 := map[string]string{appID: base64.StdEncoding.EncodeToString(encSSK)}
	return x6, x7, nil
}

func decodeSSKSecret(webSSK string) ([]byte, error) {
	if raw, err := base64.StdEncoding.DecodeString(webSSK); err == nil && len(raw) > 0 {
		return raw, nil
	}
	if raw, err := hex.DecodeString(webSSK); err == nil && len(raw) > 0 {
		return raw, nil
	}
	if len(webSSK) == 0 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "empty webSsk")
	}
	return []byte(webSSK), nil
}
