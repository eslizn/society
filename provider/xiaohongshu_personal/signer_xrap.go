package xiaohongshupersonal

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"math/bits"
	"math/rand/v2"
	"time"

	"github.com/eslizn/society/core/domain"
)

var (
	xrapRoundKeys = [10][4]uint32{
		{0x6B714931, 0x44546377, 0x4B583930, 0x5A744179},
		{0x89314C98, 0xCD652FEF, 0x863D16DF, 0xDC4957A6},
		{0xC205330C, 0x0F601CE3, 0x895D0A3C, 0x55145D9A},
		{0xD205006E, 0xDD651C8D, 0x543816B1, 0x012C4B2B},
		{0x770C2B6F, 0xAA6937E2, 0xFE512153, 0xFF7D6A78},
		{0x7866FBF4, 0xD20FCC16, 0x2C5EED45, 0xD323873D},
		{0x90E9C67E, 0x42E60A68, 0x6EB8E72D, 0xBD9B6010},
		{0xE9C52BEE, 0xAB232186, 0xC59BC6AB, 0x7800A6BB},
		{0x13BA9A3E, 0xB899BBB8, 0x7D027D13, 0x0502DBA8},
		{0x50613270, 0xE8F889C8, 0x95FAF4DB, 0x90F82F73},
	}
	xrapLastRoundKeyBytes = [16]byte{
		0xF3, 0x96, 0xB4, 0x4F,
		0x1B, 0x6E, 0x3D, 0x87,
		0x8E, 0x94, 0xC9, 0x5C,
		0x1E, 0x6C, 0xE6, 0x2F,
	}
	xrapSBox = [256]byte{
		0x7A, 0x01, 0x58, 0xE0, 0x50, 0x4E, 0x02, 0x79, 0x1D, 0x4B, 0x53, 0xDA, 0x6B, 0x48, 0xD4, 0x52,
		0xED, 0x77, 0x12, 0x21, 0x14, 0x15, 0xEC, 0x10, 0x18, 0xE5, 0xB9, 0xF1, 0x0C, 0x08, 0xFC, 0x7D,
		0xF9, 0xCD, 0xB5, 0xC8, 0xE6, 0x37, 0x26, 0x87, 0x56, 0xBA, 0xB8, 0x2B, 0xAD, 0xF0, 0x68, 0xF7,
		0x8B, 0x8D, 0xD3, 0x5E, 0x36, 0x4D, 0x2E, 0x92, 0x31, 0x82, 0xF2, 0x29, 0x70, 0x3D, 0x2D, 0xD7,
		0xB6, 0x40, 0xB2, 0x43, 0x44, 0x80, 0x78, 0xD2, 0x0D, 0x49, 0x4A, 0x09, 0x63, 0x6C, 0x07, 0x3A,
		0x9E, 0xD5, 0x06, 0xC6, 0xE1, 0x62, 0xF4, 0x34, 0x24, 0x59, 0xA9, 0x57, 0x2A, 0x00, 0x3E, 0x17,
		0x2C, 0x0A, 0x1A, 0x42, 0xFA, 0x93, 0xBE, 0xDC, 0xF5, 0xB3, 0x6A, 0x13, 0xE8, 0x03, 0xC7, 0x97,
		0xBB, 0x73, 0x76, 0x86, 0xE3, 0x46, 0x72, 0x47, 0xD0, 0x05, 0x4C, 0x38, 0x7C, 0x1F, 0x81, 0xAB,
		0x75, 0x51, 0xEB, 0xF3, 0x32, 0x74, 0x11, 0x8F, 0x84, 0x89, 0x9C, 0x71, 0x22, 0x7E, 0x9D, 0xCF,
		0x3F, 0x91, 0x69, 0x65, 0x3C, 0x6D, 0x96, 0xA2, 0x98, 0x99, 0x33, 0x39, 0x9A, 0xCA, 0xC3, 0x9F,
		0xA0, 0xBC, 0xE4, 0xA3, 0xA4, 0x54, 0x7F, 0xA7, 0xA8, 0x04, 0x6F, 0x5D, 0xAC, 0xB7, 0x27, 0xAF,
		0xB0, 0x28, 0x41, 0xAE, 0xB4, 0x6E, 0x0B, 0x1B, 0xDF, 0x8E, 0x30, 0xB1, 0xFE, 0x90, 0x61, 0x60,
		0xC0, 0xCB, 0x5C, 0x0E, 0xEF, 0x16, 0x83, 0xEA, 0x20, 0xE9, 0xC9, 0x55, 0xC4, 0x45, 0x85, 0xCC,
		0x1E, 0xAA, 0x67, 0x8A, 0x7B, 0x35, 0xD6, 0x19, 0xD8, 0xD9, 0xC2, 0xDB, 0x94, 0xDD, 0x1C, 0xDE,
		0xA6, 0xFF, 0xF8, 0xBF, 0x5B, 0x5A, 0x0F, 0xE7, 0xC1, 0xBD, 0xD1, 0x66, 0xC5, 0x25, 0xEE, 0x8C,
		0xE2, 0x5F, 0x88, 0xA1, 0x3B, 0xA5, 0xF6, 0xCE, 0x95, 0x2F, 0x64, 0x23, 0xFB, 0xFD, 0x4F, 0x9B,
	}
	xrapLUT0, xrapLUT1, xrapLUT2, xrapLUT3 = buildXRapLUTs()

	xrapDefaultTrace, _ = hex.DecodeString(
		"0002000200004700000000000001ffd9ffa8005c23fff1ffff001501ff90fff9000022fff2ffff" +
			"001501ffb800770061a5ffe3ffff002a01fffcffe70000f0ffe4ffff002a01ffd30000003e01" +
			"ffd40000003e01ffc8ffff005301ffbdfffa006901ffbefffb006901ffb1fff4007d01ffa6ff" +
			"ee009301ffa8ffef009301ff9effe900a801ff96ffe600be01ff97ffe600be01ff93ffe500d3" +
			"01ff92ffe500ea01ff92ffe4010501ff92ffe3011b01ff92ffe402d101ff93ffe502f201ff94" +
			"ffe6040501",
	)
	xrapDefaultEnv, _ = hex.DecodeString(
		"000000010000000000000000fffeffff00000000000000390001ffff00bc00000000006e0002" +
			"0001013400000000012f00000002011a00000000016100000000019f000000000247000000000279" +
			"0000000002b1",
	)
)

func gfDouble(x byte) byte {
	v := uint16(x) << 1
	if v&0x100 != 0 {
		v ^= 0x11B
	}
	return byte(v)
}

func buildXRapLUTs() (l0, l1, l2, l3 [256]uint32) {
	for i, s := range xrapSBox {
		a := uint32(gfDouble(s))
		d := uint32(gfDouble(s) ^ s)
		su := uint32(s)
		l0[i] = (a << 24) | (su << 16) | (su << 8) | d
		l1[i] = (d << 24) | (a << 16) | (su << 8) | su
		l2[i] = (su << 24) | (d << 16) | (a << 8) | su
		l3[i] = (su << 24) | (su << 16) | (d << 8) | a
	}
	return
}

// XXH32 computes pure-Go xxHash32 matching Cloxl/xhshow/utils/hash.py.
func XXH32(data []byte, seed uint32) uint32 {
	const (
		prime1 uint32 = 0x9E3779B1
		prime2 uint32 = 0x85EBCA77
		prime3 uint32 = 0xC2B2AE3D
		prime4 uint32 = 0x27D4EB2F
		prime5 uint32 = 0x165667B1
	)
	length := len(data)
	pos := 0
	var digest uint32
	if length >= 16 {
		acc1 := seed + prime1 + prime2
		acc2 := seed + prime2
		acc3 := seed
		acc4 := seed - prime1
		end := length - 16
		for pos <= end {
			acc1 = bits.RotateLeft32(acc1+binary.LittleEndian.Uint32(data[pos:pos+4])*prime2, 13) * prime1
			pos += 4
			acc2 = bits.RotateLeft32(acc2+binary.LittleEndian.Uint32(data[pos:pos+4])*prime2, 13) * prime1
			pos += 4
			acc3 = bits.RotateLeft32(acc3+binary.LittleEndian.Uint32(data[pos:pos+4])*prime2, 13) * prime1
			pos += 4
			acc4 = bits.RotateLeft32(acc4+binary.LittleEndian.Uint32(data[pos:pos+4])*prime2, 13) * prime1
			pos += 4
		}
		digest = bits.RotateLeft32(acc1, 1) + bits.RotateLeft32(acc2, 7) + bits.RotateLeft32(acc3, 12) + bits.RotateLeft32(acc4, 18)
	} else {
		digest = seed + prime5
	}
	digest += uint32(length)
	for pos+4 <= length {
		digest = bits.RotateLeft32(digest+binary.LittleEndian.Uint32(data[pos:pos+4])*prime3, 17) * prime4
		pos += 4
	}
	for pos < length {
		digest = bits.RotateLeft32(digest+uint32(data[pos])*prime5, 11) * prime1
		pos++
	}
	digest ^= digest >> 15
	digest *= prime2
	digest ^= digest >> 13
	digest *= prime3
	digest ^= digest >> 16
	return digest
}

// EncryptBlock16 encrypts a single <=16-byte block with the x-rap SM4-variant cipher.
func EncryptBlock16(src []byte) ([16]byte, error) {
	var out [16]byte
	if len(src) > 16 {
		return out, domain.WrapError(domain.ErrInvalidArgument, "x-rap block length must be <= 16")
	}
	var padded [16]byte
	copy(padded[:], src)
	s0 := binary.BigEndian.Uint32(padded[0:4]) ^ xrapRoundKeys[0][0]
	s1 := binary.BigEndian.Uint32(padded[4:8]) ^ xrapRoundKeys[0][1]
	s2 := binary.BigEndian.Uint32(padded[8:12]) ^ xrapRoundKeys[0][2]
	s3 := binary.BigEndian.Uint32(padded[12:16]) ^ xrapRoundKeys[0][3]

	for rnd := 1; rnd < 10; rnd++ {
		rk := xrapRoundKeys[rnd]
		n0 := xrapLUT0[(s0>>24)&0xFF] ^ xrapLUT1[(s1>>16)&0xFF] ^ xrapLUT2[(s2>>8)&0xFF] ^ xrapLUT3[s3&0xFF] ^ rk[0]
		n1 := xrapLUT0[(s1>>24)&0xFF] ^ xrapLUT1[(s2>>16)&0xFF] ^ xrapLUT2[(s3>>8)&0xFF] ^ xrapLUT3[s0&0xFF] ^ rk[1]
		n2 := xrapLUT0[(s2>>24)&0xFF] ^ xrapLUT1[(s3>>16)&0xFF] ^ xrapLUT2[(s0>>8)&0xFF] ^ xrapLUT3[s1&0xFF] ^ rk[2]
		n3 := xrapLUT0[(s3>>24)&0xFF] ^ xrapLUT1[(s0>>16)&0xFF] ^ xrapLUT2[(s1>>8)&0xFF] ^ xrapLUT3[s2&0xFF] ^ rk[3]
		s0, s1, s2, s3 = n0, n1, n2, n3
	}

	state := [4]uint32{s0, s1, s2, s3}
	for row := range 4 {
		for col := range 4 {
			idx := byte((state[(row+col)&3] >> uint(24-8*col)) & 0xFF)
			out[4*row+col] = xrapSBox[idx] ^ xrapLastRoundKeyBytes[4*row+col]
		}
	}
	return out, nil
}

// EncryptSessionKey encrypts the 16-byte session key and appends its length (16).
func EncryptSessionKey(key []byte) ([]byte, error) {
	if len(key) != 16 {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "session key must be 16 bytes")
	}
	blk, err := EncryptBlock16(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 20)
	copy(out[:16], blk[:])
	binary.BigEndian.PutUint32(out[16:20], 16)
	return out, nil
}

type xrapConfig struct {
	aesKey         string
	salt           string
	innerKey       string
	hasTimestampMS bool
	timestampMS    int64
	hasNonce       bool
	nonce          uint32
	hasMask        bool
	mask           byte
	hasGzipMtime   bool
	gzipMtime      int64
	hasEncTime     bool
	encTime        uint32
	sdkVersion     uint32
	tracePayload   []byte
	envPayload     []byte
}

// XRapOption supplies deterministic overrides for BuildXRapParam.
type XRapOption func(*xrapConfig)

func WithXRapAESKey(k string) XRapOption   { return func(c *xrapConfig) { c.aesKey = k } }
func WithXRapSalt(s string) XRapOption     { return func(c *xrapConfig) { c.salt = s } }
func WithXRapInnerKey(k string) XRapOption { return func(c *xrapConfig) { c.innerKey = k } }
func WithXRapTimestampMS(ms int64) XRapOption {
	return func(c *xrapConfig) { c.hasTimestampMS = true; c.timestampMS = ms }
}
func WithXRapNonce(n uint32) XRapOption {
	return func(c *xrapConfig) { c.hasNonce = true; c.nonce = n }
}
func WithXRapMask(m byte) XRapOption { return func(c *xrapConfig) { c.hasMask = true; c.mask = m } }
func WithXRapGzipMtime(sec int64) XRapOption {
	return func(c *xrapConfig) { c.hasGzipMtime = true; c.gzipMtime = sec }
}
func WithXRapEncTime(t uint32) XRapOption {
	return func(c *xrapConfig) { c.hasEncTime = true; c.encTime = t }
}
func WithXRapSDKVersion(v uint32) XRapOption { return func(c *xrapConfig) { c.sdkVersion = v } }
func WithXRapTrace(b []byte) XRapOption      { return func(c *xrapConfig) { c.tracePayload = b } }
func WithXRapEnv(b []byte) XRapOption        { return func(c *xrapConfig) { c.envPayload = b } }

// BuildXRapParam generates the base64-encoded x-rap-param header matching Cloxl/xhshow/core/xrap.py.
func BuildXRapParam(api string, data any, opts ...XRapOption) (string, error) {
	c := xrapConfig{
		sdkVersion: 10300,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&c)
		}
	}

	var bodyStr string
	switch tv := data.(type) {
	case string:
		bodyStr = tv
	case []byte:
		bodyStr = string(tv)
	default:
		var err error
		bodyStr, err = marshalCompactNoEscape(data)
		if err != nil {
			return "", domain.WrapError(domain.ErrInvalidArgument, "failed to serialize x-rap payload")
		}
	}

	tsMS := time.Now().UnixMilli()
	if c.hasTimestampMS {
		tsMS = c.timestampMS
	}
	innerKey := []byte(c.innerKey)
	if len(innerKey) == 0 {
		innerKey = []byte(randomASCII(16))
	}
	if len(innerKey) != 16 {
		return "", domain.WrapError(domain.ErrInvalidArgument, "innerKey must be 16 bytes")
	}
	aesKey := []byte(c.aesKey)
	if len(aesKey) == 0 {
		aesKey = []byte(randomASCII(16))
	}
	if len(aesKey) != 16 {
		return "", domain.WrapError(domain.ErrInvalidArgument, "aesKey must be 16 bytes")
	}
	salt := c.salt
	if salt == "" {
		saltLens := [...]int{4, 5, 6}
		salt = randomASCII(saltLens[rand.IntN(len(saltLens))])
	}
	mask := byte(1 + rand.IntN(255))
	if c.hasMask {
		mask = c.mask
	}
	nonce := rand.Uint32()
	if c.hasNonce {
		nonce = c.nonce
	}
	trace := c.tracePayload
	if trace == nil {
		trace = xrapDefaultTrace
	}
	env := c.envPayload
	if env == nil {
		env = xrapDefaultEnv
	}

	raw := make([]byte, 0, 512)
	raw = appendU64(raw, 0x03E8, uint64(tsMS))
	raw = appendU32(raw, 0x03E9, nonce)
	raw = appendBlob(raw, 0x03EA, innerKey)
	raw = appendU32(raw, 0x03EB, XXH32([]byte(api+bodyStr), 0))

	for tag := uint16(1051); tag < 1066; tag++ {
		raw = appendByte(raw, tag, 0)
	}
	raw = appendByte(raw, 1070, 0)
	for tag := uint16(1066); tag < 1070; tag++ {
		raw = appendByte(raw, tag, 0)
	}
	raw = appendU32(raw, 1100, 0)
	for tag := uint16(1071); tag < 1074; tag++ {
		raw = appendByte(raw, tag, 0)
	}

	raw = appendU32(raw, 1075, 0x564)
	raw = appendU32(raw, 1076, 0x2C)
	raw = appendU64(raw, 1077, uint64(max(0, tsMS-0x434)))
	raw = appendBlob(raw, 1078, trace)

	raw = appendU32(raw, 1082, 0)
	raw = appendU32(raw, 1084, 0)
	raw = appendU32(raw, 1085, 0)
	raw = appendU32(raw, 1086, 100)
	raw = appendU64(raw, 1087, uint64(max(0, tsMS-0x2D7)))
	raw = appendBlob(raw, 1088, env)

	raw = appendU32(raw, 1090, 0)
	raw = appendU32(raw, 1097, 0)
	raw = appendU32(raw, 1092, 0x566)
	raw = appendU32(raw, 1094, 0x519)
	raw = appendU64(raw, 1095, uint64(max(0, tsMS-0x218C)))
	raw = appendU32(raw, 1093, 0)
	raw = appendByte(raw, 1096, 0)
	raw = appendBlob(raw, 1091, []byte{0x00, 0x00, 0xFF, 0xFF})
	for tag := uint16(1151); tag < 1157; tag++ {
		raw = appendByte(raw, tag, 0)
	}

	for i := 16; i < len(raw); i++ {
		raw[i] ^= mask
	}

	mtime := time.Now().Unix()
	if c.hasGzipMtime {
		mtime = c.gzipMtime
	}
	var gzBuf bytes.Buffer
	gzw, err := gzip.NewWriterLevel(&gzBuf, 6)
	if err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to create gzip writer")
	}
	gzw.ModTime = time.Unix(mtime, 0).UTC()
	if _, err := gzw.Write(raw); err != nil {
		_ = gzw.Close()
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to gzip x-rap payload")
	}
	if err := gzw.Close(); err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to finalize gzip x-rap payload")
	}
	gzBytes := gzBuf.Bytes()
	if len(gzBytes) >= 10 {
		gzBytes[9] = 0x03
	}

	xored := make([]byte, len(gzBytes))
	for i, b := range gzBytes {
		xored[i] = b ^ aesKey[i%len(aesKey)]
	}
	cipherBody := make([]byte, 0, len(xored)+20)
	for i := 0; i < len(xored); i += 16 {
		end := min(len(xored), i+16)
		blk, err := EncryptBlock16(xored[i:end])
		if err != nil {
			return "", err
		}
		cipherBody = append(cipherBody, blk[:]...)
	}
	var gzLen [4]byte
	binary.BigEndian.PutUint32(gzLen[:], uint32(len(gzBytes)))
	cipherBody = append(cipherBody, gzLen[:]...)

	encKey, err := EncryptSessionKey(aesKey)
	if err != nil {
		return "", err
	}
	content := make([]byte, 0, len(salt)+len(encKey)+len(cipherBody))
	content = append(content, []byte(salt)...)
	content = append(content, encKey...)
	content = append(content, cipherBody...)

	contentHash := XXH32(content, 0)
	encTime := uint32(60 + rand.IntN(181))
	if c.hasEncTime {
		encTime = c.encTime
	}

	header := make([]byte, 36)
	header[0], header[1], header[2], header[3] = 0x07, 0x24, 0x01, byte(len(salt))
	binary.BigEndian.PutUint32(header[4:8], 1)
	binary.BigEndian.PutUint32(header[8:12], 20)
	binary.BigEndian.PutUint32(header[12:16], uint32(len(cipherBody)))
	binary.BigEndian.PutUint32(header[16:20], contentHash)
	binary.BigEndian.PutUint32(header[20:24], c.sdkVersion)
	binary.BigEndian.PutUint32(header[24:28], encTime)

	out := make([]byte, 0, len(header)+len(content))
	out = append(out, header...)
	out = append(out, content...)
	return base64.StdEncoding.EncodeToString(out), nil
}

func appendByte(dst []byte, tag uint16, v byte) []byte {
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], tag)
	return append(dst, hdr[0], hdr[1], v)
}

func appendU32(dst []byte, tag uint16, v uint32) []byte {
	var b [6]byte
	binary.BigEndian.PutUint16(b[0:2], tag)
	binary.BigEndian.PutUint32(b[2:6], v)
	return append(dst, b[:]...)
}

func appendU64(dst []byte, tag uint16, v uint64) []byte {
	var b [10]byte
	binary.BigEndian.PutUint16(b[0:2], tag)
	binary.BigEndian.PutUint64(b[2:10], v)
	return append(dst, b[:]...)
}

func appendBlob(dst []byte, tag uint16, data []byte) []byte {
	var hdr [6]byte
	binary.BigEndian.PutUint16(hdr[0:2], tag)
	binary.BigEndian.PutUint32(hdr[2:6], uint32(len(data)))
	dst = append(dst, hdr[:]...)
	return append(dst, data...)
}

func randomASCII(n int) string {
	const chars = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, n)
	for i := range n {
		b[i] = chars[rand.IntN(len(chars))]
	}
	return string(b)
}
