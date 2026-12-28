package douyinpersonal

import (
	"crypto/md5"
	"encoding/hex"
	"math/rand/v2"
	"sync"

	"github.com/eslizn/society/core/domain"
)

const xbogusAlphabet = "Dkdpgh4ZKsQB80/Mfvw36XI1R25+WUAlEi7NLboqYTOPuzmFjJnryx9HVGcaStCe"

// XBogusSigner is a pure-Go, thread-safe port of DouYin_Spider/utils/xbogus_pure.py.
type XBogusSigner struct {
	mu       sync.Mutex
	counter  int
	envFlags byte
	v14      byte
	randFn   func() float64
}

// NewXBogusSigner constructs a pure-Go X-Bogus signer.
func NewXBogusSigner(browser string, topLevel, geometrySane bool) *XBogusSigner {
	return &XBogusSigner{
		envFlags: computeXBogusEnvFlags(browser, topLevel, geometrySane),
		v14:      4 | 8,
		randFn:   rand.Float64,
	}
}

// Sign computes the next X-Bogus parameter for stubHex and payload.
func (s *XBogusSigner) Sign(stubHex, payload string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	xb, err := GenerateXBogus(stubHex, s.counter, s.randFn(), s.randFn(), s.randFn(), payload, s.envFlags, s.v14)
	if err != nil {
		return "", err
	}
	s.counter++
	return xb, nil
}

// GenerateXBogus deterministically generates an X-Bogus token matching DouYin_Spider/utils/xbogus_pure.py.
func GenerateXBogus(stubHex string, counter int, r1, r2, r3 float64, payload string, envFlags, v14 byte) (string, error) {
	stubBytes, err := hex.DecodeString(stubHex)
	if err != nil {
		return "", domain.WrapError(domain.ErrInvalidArgument, "invalid X-Bogus stub hex")
	}
	h1First := md5.Sum([]byte(payload))
	h1 := md5.Sum(h1First[:])
	h2 := md5.Sum(stubBytes)

	counter++
	plain := [10]byte{
		byte(counter & 0x3F),
		byte((counter >> 8) & 0xFF),
		envFlags,
		v14,
		h1[14], h1[15],
		h2[14], h2[15],
		byte(int(255*r2) & 0xFF),
	}
	var chk byte
	for _, b := range plain[:9] {
		chk ^= b
	}
	plain[9] = chk

	keyByte := byte(int(255*r3) & 0xFF)
	cipher := rc4Standard([]byte{keyByte}, plain[:])
	eef := byte((1 << 6) | ((int(100*r1) & 1) << 4))

	buf := make([]byte, 0, 2+len(cipher))
	buf = append(buf, eef, keyByte)
	buf = append(buf, cipher...)
	return encodeCustomBase64(buf, xbogusAlphabet), nil
}

func computeXBogusEnvFlags(browser string, topLevel, geometrySane bool) byte {
	var flags byte = 1 | (1 << 3)
	if browser == "Firefox" {
		flags |= 1 << 5
	}
	if !topLevel {
		flags |= 1 << 6
	}
	if !geometrySane {
		flags |= 1 << 7
	}
	return flags
}

func rc4Standard(key, data []byte) []byte {
	var sbox [256]byte
	for i := range 256 {
		sbox[i] = byte(i)
	}
	var j byte
	for i := range 256 {
		j = j + sbox[i] + key[i%len(key)]
		sbox[i], sbox[j] = sbox[j], sbox[i]
	}
	out := make([]byte, len(data))
	var i byte
	j = 0
	for idx, b := range data {
		i++
		j += sbox[i]
		sbox[i], sbox[j] = sbox[j], sbox[i]
		out[idx] = b ^ sbox[sbox[i]+sbox[j]]
	}
	return out
}

func md5Hex(data []byte) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:])
}
