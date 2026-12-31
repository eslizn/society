package xiaohongshupersonal

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"math"
	"math/bits"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
)

const (
	a1Charset   = "abcdefghijklmnopqrstuvwxyz1234567890"
	hexChars    = "abcdef0123456789"
	base36Chars = "0123456789abcdefghijklmnopqrstuvwxyz"
)

// CRC32JSInt computes the JavaScript-style signed 32-bit CRC32 used in x-s-common (x9):
// (-1 ^ c ^ 0xEDB88320) >>> 0, matching Cloxl/xhshow/core/crc32_encrypt.py.
func CRC32JSInt(data string) int32 {
	const poly uint32 = 0xEDB88320
	tbl := crc32.MakeTable(poly)
	c := ^uint32(0)
	for _, r := range data {
		b := byte(r & 0xFF)
		c = tbl[byte(c)^b] ^ (c >> 8)
	}
	u := (^c) ^ poly
	return int32(u)
}

// GenerateB1 constructs a deterministic 19-field SDK 3.5.6 RC4+UTF-8+custom-base64
// b1 fingerprint payload when no real browser b1 value is supplied.
func (s *XhshowSigner) GenerateB1(cookies map[string]string, userAgent string, tsMS int64) string {
	_ = cookies
	_ = userAgent
	fp := []struct {
		k string
		v string
	}{
		{"x33", "0"},
		{"x34", "0"},
		{"x35", "0"},
		{"x36", "2"},
		{"x37", "0|0|0|0|0|0|0|0|0|1|0|0|1|0|0|0|0|1|1|0|0|0|0|0"},
		{"x38", "0|0|1|0|1|0|0|0|0|0|1|0|1|0|1|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0"},
		{"x39", "22"},
		{"x42", xhsB1SDKVersion},
		{"x43", "Canvas not supported"},
		{"x44", strconv.FormatInt(tsMS, 10)},
		{"x45", "__SEC_CAV__1-1-1-1-1|"},
		{"x46", "false"},
		{"x48", ""},
		{"x49", "{list:[],type:}"},
		{"x50", "131,88,103"},
		{"x51", ""},
		{"x52", ""},
		{"x82", "1|_BHjFmfUMEtxhI|_AUuXfEG27Xa3x|__xhsPendingNotePoint25300ReportMap|__xhsReportedNotePoint25300RecordMap|setImDebugMode|anti_hp_sign_config|__rap_app_id__|__rap_report__|__rap_last_sign_cost__|__rap_last_transform_cost__|__rap_hijack_installed__|__ed1a7dddf7c818e4bd|__hp_xhs_search_input_state__|__h"},
		{"x84", ""},
	}
	var sb strings.Builder
	sb.WriteByte('{')
	for i, kv := range fp {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteByte('"')
		sb.WriteString(kv.k)
		sb.WriteString(`":"`)
		sb.WriteString(kv.v)
		sb.WriteByte('"')
	}
	sb.WriteByte('}')
	ct := rc4Bytes([]byte(s.cfg.B1SecretKey), []byte(sb.String()))
	return s.EncodeCustomB64(latin1ToUTF8(ct))
}

func latin1ToUTF8(raw []byte) []byte {
	out := make([]byte, 0, len(raw)*2)
	for _, b := range raw {
		if b < 0x80 {
			out = append(out, b)
		} else {
			out = append(out, 0xC0|(b>>6), 0x80|(b&0x3F))
		}
	}
	return out
}

// SignXSCommon generates the x-s-common header matching Cloxl/xhshow/core/common_sign.py.
// If explicitB1 (or cookies["b1"]) is provided, that real browser fingerprint is preserved.
func (s *XhshowSigner) SignXSCommon(cookies map[string]string, explicitB1 string) (string, error) {
	return s.signXSCommonWithOptions(cookies, explicitB1, s.now(), false, 0, "")
}

func (s *XhshowSigner) signXSCommonAt(cookies map[string]string, explicitB1 string, ts time.Time) (string, error) {
	return s.signXSCommonWithOptions(cookies, explicitB1, ts, false, 0, "")
}

func (s *XhshowSigner) signXSCommonWithOptions(cookies map[string]string, explicitB1 string, ts time.Time, omitB1 bool, signCount int, dslPair string) (string, error) {
	if ts.IsZero() {
		ts = s.now()
	}
	a1 := cookies["a1"]
	if a1 == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "missing 'a1' in cookies for x-s-common")
	}
	var (
		x8 *string
		x9 int32
	)
	if omitB1 {
		x9 = CRC32JSInt("null")
	} else {
		b1 := strings.TrimSpace(explicitB1)
		if b1 == "" {
			b1 = strings.TrimSpace(cookies["b1"])
		}
		if b1 == "" {
			b1 = s.GenerateB1(cookies, s.cfg.DefaultUserAgent, ts.UnixMilli())
		}
		x8 = &b1
		x9 = CRC32JSInt(b1)
	}
	webBuild := s.cfg.WebBuild
	if wb := strings.TrimSpace(cookies["webBuild"]); wb != "" {
		webBuild = wb
	}
	payload := struct {
		S0  int     `json:"s0"`
		S1  string  `json:"s1"`
		X0  string  `json:"x0"`
		X1  string  `json:"x1"`
		X2  string  `json:"x2"`
		X3  string  `json:"x3"`
		X4  string  `json:"x4"`
		X5  string  `json:"x5"`
		X6  string  `json:"x6"`
		X7  string  `json:"x7"`
		X8  *string `json:"x8"`
		X9  int32   `json:"x9"`
		X10 int     `json:"x10"`
		X11 string  `json:"x11"`
		X12 string  `json:"x12,omitempty"`
	}{
		S0: 5, S1: "", X0: "1", X1: s.cfg.SDKVersion, X2: "Windows", X3: "xhs-pc-web",
		X4: webBuild, X5: a1, X6: "", X7: "", X8: x8, X9: x9, X10: signCount, X11: "normal", X12: strings.TrimSpace(dslPair),
	}
	raw, err := marshalCompactNoEscape(payload)
	if err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to marshal x-s-common")
	}
	return s.EncodeCustomB64([]byte(raw)), nil
}

// GenerateA1 creates a 52-character Xiaohongshu a1 device cookie.
func GenerateA1(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	tsHex := strconv.FormatInt(now.UnixMilli(), 16)
	var sb strings.Builder
	sb.WriteString(tsHex)
	for range 30 {
		sb.WriteByte(a1Charset[rand.IntN(len(a1Charset))])
	}
	sb.WriteString("50000")
	aPart := sb.String()
	crc := crc32.ChecksumIEEE([]byte(aPart))
	full := aPart + strconv.FormatUint(uint64(crc), 10)
	if len(full) > 52 {
		return full[:52]
	}
	return full
}

// GenerateWebID derives the 32-hex web_id from an a1 cookie value.
func GenerateWebID(a1 string) string {
	sum := md5.Sum([]byte(a1))
	return hex.EncodeToString(sum[:])
}

// GenerateSearchID generates a base36 search_id matching Cloxl/xhshow/utils/random_gen.py.
func GenerateSearchID(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	tsMS := uint64(now.UnixMilli())
	r := uint64(math.Ceil(float64(0x7FFFFFFE) * rand.Float64()))
	// Compute (tsMS << 64) + r in base36 using uint64 chunks via big-endian math.
	hi := tsMS
	lo := r
	var digits []byte
	for hi > 0 || lo > 0 {
		// Divide 128-bit (hi, lo) by 36.
		qHi := hi / 36
		remHi := hi % 36
		// Next limb: (remHi << 64) + lo; compute safely using 32-bit steps.
		r0 := (remHi << 32) | (lo >> 32)
		qMid := r0 / 36
		remMid := r0 % 36
		r1 := (remMid << 32) | (lo & 0xFFFFFFFF)
		qLow := r1 / 36
		rem := r1 % 36
		digits = append(digits, base36Chars[rem])
		hi = qHi
		lo = (qMid << 32) | qLow
	}
	if len(digits) == 0 {
		return "0"
	}
	for i, j := 0, len(digits)-1; i < j; i, j = i+1, j-1 {
		digits[i], digits[j] = digits[j], digits[i]
	}
	return string(digits)
}

// GenerateSearchRequestID returns "{random}-{timestamp_ms}".
func GenerateSearchRequestID(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	r := int64(math.Ceil(float64(0x7FFFFFFE) * rand.Float64()))
	return fmt.Sprintf("%d-%d", r, now.UnixMilli())
}

// GenerateB3TraceID generates a 16-character lowercase hex x-b3-traceid.
func GenerateB3TraceID() string {
	var b strings.Builder
	b.Grow(16)
	for range 16 {
		b.WriteByte(hexChars[rand.IntN(len(hexChars))])
	}
	return b.String()
}

// GenerateXRayTraceID generates a 32-character lowercase hex x-xray-traceid.
func GenerateXRayTraceID(tsMS int64, seq uint32) string {
	part1 := (uint64(tsMS) << 23) | uint64(seq&0x7FFFFF)
	var b strings.Builder
	b.Grow(32)
	fmt.Fprintf(&b, "%016x", part1)
	for range 16 {
		b.WriteByte(hexChars[rand.IntN(len(hexChars))])
	}
	return b.String()
}

// GetShardingKey computes the MurmurHash3-32 xy-direction sharding key in [1..100],
// matching Cloxl/xhshow/utils/sharding.py.
func GetShardingKey(userID string) int {
	if userID == "" {
		return 10 + rand.IntN(91)
	}
	const (
		c1 uint32 = 0xCC9E2D51
		c2 uint32 = 0x1B873593
	)
	data := []byte(userID)
	length := len(data)
	r := uint32(151488)
	blocks := length / 4
	for o := range blocks {
		i := 4 * o
		u := uint32(data[i]) | uint32(data[i+1])<<8 | uint32(data[i+2])<<16 | uint32(data[i+3])<<24
		u *= c1
		u = bits.RotateLeft32(u, 15)
		u *= c2
		r ^= u
		r = bits.RotateLeft32(r, 13)
		r = r*5 + 0xE6546B64
	}
	s := 4 * blocks
	var c uint32
	switch length % 4 {
	case 3:
		c ^= uint32(data[s+2]) << 16
		fallthrough
	case 2:
		c ^= uint32(data[s+1]) << 8
		fallthrough
	case 1:
		c ^= uint32(data[s])
		c *= c1
		c = bits.RotateLeft32(c, 15)
		c *= c2
		r ^= c
	}
	r ^= uint32(length)
	r ^= r >> 16
	r *= 0x85EBCA6B
	r ^= r >> 13
	r *= 0xC2B2AE35
	r ^= r >> 16
	return int(r%100) + 1
}

func rc4Bytes(key, data []byte) []byte {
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
