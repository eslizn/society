package xiaohongshupersonal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"

	"github.com/eslizn/society/core/domain"
)

// SignXYW generates an XYW_ signature using AES-128-CBC + PKCS#7 padding
// matching Cloxl/xhshow/src/xhshow/core/xyw_crypto.py.
func (s *XhshowSigner) SignXYW(method, rawURI, a1Value, _ string, params map[string]any, payload any, tsMS int64) (string, error) {
	uri, err := ExtractURI(rawURI)
	if err != nil {
		return "", err
	}
	if a1Value == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "missing 'a1' cookie for XYW_ signing")
	}
	contentStr, err := BuildContentString(method, uri, params, payload)
	if err != nil {
		return "", err
	}
	x1Sum := md5.Sum([]byte("url=" + contentStr))
	x1 := hex.EncodeToString(x1Sum[:])
	msg := fmt.Sprintf("x1=%s;x2=%s;x3=%s;x4=%s;", x1, s.cfg.XYWEnvFlag, a1Value, strconv.FormatInt(tsMS, 10))
	b64Msg := []byte(base64.StdEncoding.EncodeToString([]byte(msg)))
	padded := pkcs7Pad(b64Msg, aes.BlockSize)

	block, err := aes.NewCipher(s.cfg.XYWAESKey[:])
	if err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to initialize AES-128 cipher")
	}
	ct := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, s.cfg.XYWAESIV[:]).CryptBlocks(ct, padded)
	return s.cfg.XYWPrefix + hex.EncodeToString(ct), nil
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	padLen := blockSize - (len(data) % blockSize)
	out := make([]byte, len(data)+padLen)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(padLen)
	}
	return out
}
