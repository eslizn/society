package xiaohongshupersonal

import (
	"bytes"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/bits"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
)

// SignState represents an immutable snapshot of stateful session counters.
type SignState struct {
	PageLoadTimestampMS int64
	SequenceValue       int
	WindowPropsLength   int
	URILength           int
}

// SessionManager tracks stateful signing parameters across sequential requests
// belonging to one account (mirroring Cloxl/xhshow SessionManager).
type SessionManager struct {
	mu                sync.Mutex
	cfg               CryptoConfig
	pageLoadTimestamp int64
	sequenceValue     int
	windowPropsLength int
	signCount         int
	randIntn          func(int) int
}

// NewSessionManager creates a SessionManager initialized at now.
func NewSessionManager(cfg CryptoConfig, now time.Time) *SessionManager {
	if now.IsZero() {
		now = time.Now()
	}
	return &SessionManager{
		cfg:               cfg,
		pageLoadTimestamp: now.UnixMilli(),
		sequenceValue:     cfg.SessionSeqInitMin + rand.IntN(cfg.SessionSeqInitMax-cfg.SessionSeqInitMin+1),
		windowPropsLength: cfg.SessionWinInitMin + rand.IntN(cfg.SessionWinInitMax-cfg.SessionWinInitMin+1),
		randIntn:          rand.IntN,
	}
}

// NextState advances session counters and returns the next SignState for uri.
func (sm *SessionManager) NextState(uri string) SignState {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.sequenceValue += sm.cfg.SessionSeqStepMin + sm.randIntn(sm.cfg.SessionSeqStepMax-sm.cfg.SessionSeqStepMin+1)
	sm.windowPropsLength += sm.cfg.SessionWinStepMin + sm.randIntn(sm.cfg.SessionWinStepMax-sm.cfg.SessionWinStepMin+1)
	return SignState{
		PageLoadTimestampMS: sm.pageLoadTimestamp,
		SequenceValue:       sm.sequenceValue,
		WindowPropsLength:   sm.windowPropsLength,
		URILength:           len(uri),
	}
}

// NextSignCount increments and returns the monotonic x-s-common x10 counter.
func (sm *SessionManager) NextSignCount() int {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.signCount++
	return sm.signCount
}

// SignHeadersRequest describes inputs for signing a Xiaohongshu Web request.
type SignHeadersRequest struct {
	Method     string
	Host       string
	URI        string
	Cookies    map[string]string
	XSecAppID  string
	Params     map[string]any
	Payload    any
	Timestamp  time.Time
	Session    *SessionManager
	SignFormat string // "xys" | "xyw"
	UserID     string
	XRap       bool
	ExplicitB1 string
	Tier       string // "0101" | "0201" | "0301" (defaults to profile or "0301")
	MNSProfile string // key in CryptoConfig.LoginMNSProfiles
	DeviceTag  string // optional x5 device tag in XYS_ envelope
	WebSSK     string // optional decrypted webSsk secret for x6/x7
	DSLPair    string // optional "<dsllt>;<_dsl>" for x-s-common x12
	OmitB1     bool   // emit x8: null and x9: CRC32JSInt("null")
	OmitTrace  bool   // omit x-b3-traceid and x-xray-traceid
}

// RequestSigner produces complete Xiaohongshu Web signature headers.
type RequestSigner interface {
	SignHeaders(req SignHeadersRequest) (http.Header, error)
}

// XhshowSigner is a pure-Go port of Cloxl/xhshow's Xhshow client.
type XhshowSigner struct {
	cfg              CryptoConfig
	customEnc        *base64.Encoding
	x3Enc            *base64.Encoding
	hexKeyBytes      []byte
	mns0101Keystream []byte
	now              func() time.Time
	randUint32       func() uint32
	randIntRange     func(minVal, maxVal int) int
}

// NewXhshowSigner constructs a pure-Go XhshowSigner.
func NewXhshowSigner(cfg CryptoConfig) *XhshowSigner {
	if cfg.CustomBase64Alphabet == "" {
		cfg = DefaultCryptoConfig()
	}
	hexKey, _ := hex.DecodeString(cfg.HexKey)
	var mns0101KS []byte
	if cfg.MNS0101KeystreamB64 != "" {
		mns0101KS, _ = base64.StdEncoding.DecodeString(cfg.MNS0101KeystreamB64)
	}
	return &XhshowSigner{
		cfg:              cfg,
		customEnc:        base64.NewEncoding(cfg.CustomBase64Alphabet).WithPadding('='),
		x3Enc:            base64.NewEncoding(cfg.X3Base64Alphabet).WithPadding('='),
		hexKeyBytes:      hexKey,
		mns0101Keystream: mns0101KS,
		now:              time.Now,
		randUint32:       rand.Uint32,
		randIntRange:     func(lo, hi int) int { return lo + rand.IntN(hi-lo+1) },
	}
}

// EncodeCustomB64 encodes data with Xiaohongshu's custom base64 alphabet.
func (s *XhshowSigner) EncodeCustomB64(data []byte) string {
	return s.customEnc.EncodeToString(data)
}

// DecodeCustomB64 decodes a string encoded with Xiaohongshu's custom base64 alphabet.
func (s *XhshowSigner) DecodeCustomB64(encoded string) ([]byte, error) {
	out, err := s.customEnc.DecodeString(encoded)
	if err != nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "invalid custom base64 input")
	}
	return out, nil
}

// EncodeX3 encodes bytes using the x3 custom base64 alphabet.
func (s *XhshowSigner) EncodeX3(data []byte) string {
	return s.x3Enc.EncodeToString(data)
}

// DecodeX3 decodes an x3 custom base64 string.
func (s *XhshowSigner) DecodeX3(encoded string) ([]byte, error) {
	out, err := s.x3Enc.DecodeString(encoded)
	if err != nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "invalid x3 base64 input")
	}
	return out, nil
}

// ExtractURI extracts the URL path without scheme, host, or query parameters.
func ExtractURI(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "URI must not be empty")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", domain.WrapError(domain.ErrInvalidArgument, "invalid URI")
	}
	if parsed.Path == "" || parsed.Path == "/" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "cannot extract valid URI path")
	}
	return parsed.Path, nil
}

// BuildContentString constructs the canonical string signed by XYS_ and XYW_.
// For POST requests it uses compact JSON with HTML escaping disabled.
func BuildContentString(method, uri string, params map[string]any, payload any) (string, error) {
	upper := strings.ToUpper(strings.TrimSpace(method))
	if upper == http.MethodPost {
		if payload == nil {
			return uri + "{}", nil
		}
		if s, ok := payload.(string); ok {
			return uri + s, nil
		}
		if b, ok := payload.([]byte); ok {
			return uri + string(b), nil
		}
		compact, err := marshalCompactNoEscape(payload)
		if err != nil {
			return "", domain.WrapError(domain.ErrInvalidArgument, "failed to marshal POST payload")
		}
		return uri + compact, nil
	}
	if len(params) == 0 {
		return uri, nil
	}
	return uri + "?" + encodeSortedParams(params), nil
}

// BuildURL builds a deterministic Xiaohongshu query URL whose parameter order
// and value encoding match BuildContentString exactly.
func BuildURL(baseURL string, params map[string]any) (string, error) {
	if strings.TrimSpace(baseURL) == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "baseURL must not be empty")
	}
	if len(params) == 0 {
		return baseURL, nil
	}
	qs := encodeSortedParams(params)
	sep := "?"
	if strings.Contains(baseURL, "?") {
		if strings.HasSuffix(baseURL, "?") || strings.HasSuffix(baseURL, "&") {
			sep = ""
		} else {
			sep = "&"
		}
	}
	return baseURL + sep + qs, nil
}

func encodeSortedParams(params map[string]any) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		valStr := formatParamValue(params[k])
		encodedVal := quoteKeepComma(valStr)
		parts = append(parts, k+"="+encodedVal)
	}
	return strings.Join(parts, "&")
}

func formatParamValue(v any) string {
	switch tv := v.(type) {
	case nil:
		return ""
	case string:
		return tv
	case []string:
		return strings.Join(tv, ",")
	case []any:
		ss := make([]string, len(tv))
		for i, e := range tv {
			ss[i] = fmt.Sprint(e)
		}
		return strings.Join(ss, ",")
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		return strconv.FormatBool(tv)
	default:
		return fmt.Sprint(tv)
	}
}

func quoteKeepComma(s string) string {
	escaped := url.QueryEscape(s)
	escaped = strings.ReplaceAll(escaped, "+", "%20")
	escaped = strings.ReplaceAll(escaped, "%2C", ",")
	escaped = strings.ReplaceAll(escaped, "%2c", ",")
	return escaped
}

func marshalCompactNoEscape(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func (s *XhshowSigner) customHashV2(in []byte) [16]byte {
	s0, s1, s2, s3 := s.cfg.HashIV[0], s.cfg.HashIV[1], s.cfg.HashIV[2], s.cfg.HashIV[3]
	length := uint32(len(in))

	s0 ^= length
	s1 ^= length << 8
	s2 ^= length << 16
	s3 ^= length << 24

	for i := 0; i+8 <= len(in); i += 8 {
		v0 := binary.LittleEndian.Uint32(in[i : i+4])
		v1 := binary.LittleEndian.Uint32(in[i+4 : i+8])

		s0 = bits.RotateLeft32((s0+v0)^s2, 7)
		s1 = bits.RotateLeft32((v0^s1)+s3, 11)
		s2 = bits.RotateLeft32((s2+v1)^s0, 13)
		s3 = bits.RotateLeft32((s3^v1)+s1, 17)
	}

	t0 := s0 ^ length
	t1 := s1 ^ t0
	t2 := s2 + t1
	t3 := s3 ^ t2

	rotT0 := bits.RotateLeft32(t0, 9)
	rotT1 := bits.RotateLeft32(t1, 13)
	rotT2 := bits.RotateLeft32(t2, 17)
	rotT3 := bits.RotateLeft32(t3, 19)

	s0 = rotT0 + rotT2
	s1 = rotT1 ^ rotT3
	s2 = rotT2 + s0
	s3 = rotT3 ^ s1

	var out [16]byte
	binary.LittleEndian.PutUint32(out[0:4], s0)
	binary.LittleEndian.PutUint32(out[4:8], s1)
	binary.LittleEndian.PutUint32(out[8:12], s2)
	binary.LittleEndian.PutUint32(out[12:16], s3)
	return out
}

func (s *XhshowSigner) buildPayloadArray(hexParam, hexMD5Path, a1Value, appID, stringParam string, tsSec float64, state *SignState, profile *MNSProfile) []byte {
	seed := s.randUint32()
	seedByte := byte(seed & 0xFF)

	payload := make([]byte, 0, s.cfg.PayloadLen)
	payload = append(payload, s.cfg.VersionBytes[:]...)
	var b4 [4]byte
	binary.LittleEndian.PutUint32(b4[:], seed)
	payload = append(payload, b4[:]...)

	var tsBytes [8]byte
	binary.LittleEndian.PutUint64(tsBytes[:], uint64(int64(tsSec*1000)))
	payload = append(payload, tsBytes[:]...)

	var b8 [8]byte
	if state != nil {
		winProps := state.WindowPropsLength
		if profile != nil && profile.EnvConst > 0 {
			winProps = profile.EnvConst
		}
		binary.LittleEndian.PutUint64(b8[:], uint64(state.PageLoadTimestampMS))
		payload = append(payload, b8[:]...)
		binary.LittleEndian.PutUint32(b4[:], uint32(state.SequenceValue))
		payload = append(payload, b4[:]...)
		binary.LittleEndian.PutUint32(b4[:], uint32(winProps))
		payload = append(payload, b4[:]...)
		binary.LittleEndian.PutUint32(b4[:], uint32(state.URILength))
		payload = append(payload, b4[:]...)
	} else {
		offset := s.randIntRange(s.cfg.EnvTimeOffsetMin, s.cfg.EnvTimeOffsetMax)
		effectiveMS := int64((tsSec - float64(offset)) * 1000)
		winProps := s.randIntRange(s.cfg.WindowPropsMin, s.cfg.WindowPropsMax)
		if profile != nil && profile.EnvConst > 0 {
			winProps = profile.EnvConst
		}
		binary.LittleEndian.PutUint64(b8[:], uint64(effectiveMS))
		payload = append(payload, b8[:]...)
		binary.LittleEndian.PutUint32(b4[:], uint32(s.randIntRange(s.cfg.SeqMin, s.cfg.SeqMax)))
		payload = append(payload, b4[:]...)
		binary.LittleEndian.PutUint32(b4[:], uint32(winProps))
		payload = append(payload, b4[:]...)
		binary.LittleEndian.PutUint32(b4[:], uint32(len(stringParam)))
		payload = append(payload, b4[:]...)
	}

	md5Bytes, _ := hex.DecodeString(hexParam)
	for i := range s.cfg.MD5XORLen {
		payload = append(payload, md5Bytes[i]^seedByte)
	}

	a1Padded := make([]byte, s.cfg.A1Len)
	copy(a1Padded, a1Value)
	payload = append(payload, byte(len(a1Padded)))
	payload = append(payload, a1Padded...)

	appPadded := make([]byte, s.cfg.AppIDLen)
	copy(appPadded, appID)
	payload = append(payload, byte(len(appPadded)))
	payload = append(payload, appPadded...)

	envTable := s.cfg.EnvTable
	if profile != nil && profile.EnvFpTailHex != "" {
		if tail, err := hex.DecodeString(profile.EnvFpTailHex); err == nil && len(tail) == len(envTable)-1 {
			copy(envTable[1:], tail)
		}
	}
	payload = append(payload, 1, seedByte^envTable[0])
	for i := 1; i < len(envTable); i++ {
		payload = append(payload, envTable[i]^s.cfg.EnvChecksDefault[i])
	}

	md5PathBytes, _ := hex.DecodeString(hexMD5Path)
	hashInput := make([]byte, 0, len(tsBytes)+len(md5PathBytes))
	hashInput = append(hashInput, tsBytes[:]...)
	hashInput = append(hashInput, md5PathBytes...)
	h2 := s.customHashV2(hashInput)

	payload = append(payload, s.cfg.A3Prefix[:]...)
	for _, b := range h2 {
		payload = append(payload, b^seedByte)
	}
	return payload
}

func (s *XhshowSigner) xorTransform(src []byte) []byte {
	out := make([]byte, len(src))
	for i, b := range src {
		if i < len(s.hexKeyBytes) {
			out[i] = b ^ s.hexKeyBytes[i]
		} else {
			out[i] = b
		}
	}
	return out
}

func (s *XhshowSigner) encodeMNS0101(raw []byte) string {
	xored := make([]byte, len(raw))
	for i, b := range raw {
		if i < len(s.mns0101Keystream) {
			xored[i] = b ^ s.mns0101Keystream[i]
		} else {
			xored[i] = b
		}
	}
	alpha := s.cfg.MNS0101Alphabet
	if len(alpha) != 58 {
		alpha = DefaultCryptoConfig().MNS0101Alphabet
	}
	return "mns0101_" + base58EncodeCustom(xored, alpha)
}

func base58EncodeCustom(src []byte, alphabet string) string {
	if len(src) == 0 {
		return ""
	}
	zeros := 0
	for zeros < len(src) && src[zeros] == 0 {
		zeros++
	}
	digits := make([]byte, 0, len(src)*138/100+1)
	for _, b := range src[zeros:] {
		carry := int(b)
		for j := range digits {
			carry += int(digits[j]) << 8
			digits[j] = byte(carry % 58)
			carry /= 58
		}
		for carry > 0 {
			digits = append(digits, byte(carry%58))
			carry /= 58
		}
	}
	var out strings.Builder
	out.Grow(zeros + len(digits))
	for range zeros {
		out.WriteByte('1')
	}
	for i := len(digits) - 1; i >= 0; i-- {
		out.WriteByte(alphabet[digits[i]])
	}
	return out.String()
}

func (s *XhshowSigner) encodeMNS0201(raw []byte) string {
	keyStr := s.cfg.MNS0201Key
	if len(keyStr) < 16 {
		keyStr = DefaultCryptoConfig().MNS0201Key
	}
	var key [4]uint32
	for i := range 4 {
		key[i] = binary.LittleEndian.Uint32([]byte(keyStr[i*4 : i*4+4]))
	}
	words := bytesToWordsLE(raw, true)
	xxteaEncryptWords(words, key, 0x3C6EF373)
	cipherBytes := wordsToBytesLE(words)
	return "mns0201_" + s.EncodeX3(cipherBytes)
}

func bytesToWordsLE(data []byte, includeLength bool) []uint32 {
	n := len(data)
	wordLen := (n + 3) / 4
	total := wordLen
	if includeLength {
		total++
	}
	words := make([]uint32, total)
	for i := range n {
		words[i>>2] |= uint32(data[i]) << ((i & 3) << 3)
	}
	if includeLength {
		words[wordLen] = uint32(n)
	}
	return words
}

func wordsToBytesLE(words []uint32) []byte {
	out := make([]byte, len(words)*4)
	for i, w := range words {
		binary.LittleEndian.PutUint32(out[i*4:i*4+4], w)
	}
	return out
}

func xxteaEncryptWords(v []uint32, key [4]uint32, delta uint32) {
	n := len(v)
	if n < 2 {
		return
	}
	rounds := 6 + 52/n
	var sum uint32
	z := v[n-1]
	for range rounds {
		sum += delta
		e := (sum >> 2) & 3
		for p := range n {
			var y uint32
			if p == n-1 {
				y = v[0]
			} else {
				y = v[p+1]
			}
			mx := ((z>>5 ^ y<<2) + (y>>3 ^ z<<4)) ^ ((sum ^ y) + (key[(uint32(p)&3)^e] ^ z))
			v[p] += mx
			z = v[p]
		}
	}
}

type xsEnvelopeOptions struct {
	tier       string
	mnsProfile string
	deviceTag  string
	webSSK     string
}

// SignXS generates an XYS_ x-s header matching Cloxl/xhshow/client.py:sign_xs.
func (s *XhshowSigner) SignXS(method, rawURI, a1Value, appID string, params map[string]any, payload any, tsSec float64, session *SessionManager) (string, error) {
	return s.signXSWithOptions(method, rawURI, a1Value, appID, params, payload, tsSec, session, xsEnvelopeOptions{})
}

func (s *XhshowSigner) signXSWithOptions(method, rawURI, a1Value, appID string, params map[string]any, payload any, tsSec float64, session *SessionManager, opts xsEnvelopeOptions) (string, error) {
	uri, err := ExtractURI(rawURI)
	if err != nil {
		return "", err
	}
	if appID == "" {
		appID = "xhs-pc-web"
	}
	if a1Value == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "missing 'a1' cookie for XYS_ signing")
	}
	contentStr, err := BuildContentString(method, uri, params, payload)
	if err != nil {
		return "", err
	}
	dSum := md5.Sum([]byte(contentStr))
	dVal := hex.EncodeToString(dSum[:])
	mVal := dVal
	if strings.ToUpper(strings.TrimSpace(method)) == http.MethodPost {
		mSum := md5.Sum([]byte(uri))
		mVal = hex.EncodeToString(mSum[:])
	}
	var (
		state   *SignState
		profile *MNSProfile
	)
	if opts.mnsProfile != "" && s.cfg.LoginMNSProfiles != nil {
		if p, ok := s.cfg.LoginMNSProfiles[opts.mnsProfile]; ok {
			cp := p
			profile = &cp
		}
	}
	if session != nil {
		st := session.NextState(contentStr)
		state = &st
	}
	rawPayload := s.buildPayloadArray(dVal, mVal, a1Value, appID, contentStr, tsSec, state, profile)
	if len(rawPayload) > s.cfg.PayloadLen {
		rawPayload = rawPayload[:s.cfg.PayloadLen]
	}

	tier := strings.TrimSpace(opts.tier)
	if tier == "" && profile != nil {
		tier = profile.Tier
	}
	if tier == "" {
		tier = "0301"
	}
	var x3 string
	switch tier {
	case "0101":
		x3 = s.encodeMNS0101(rawPayload)
	case "0201":
		x3 = s.encodeMNS0201(rawPayload)
	case "0301":
		xored := s.xorTransform(rawPayload)
		x3 = s.cfg.X3Prefix + s.EncodeX3(xored)
	default:
		return "", domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported MNS tier %q", tier))
	}

	var x6, x7 map[string]string
	if strings.TrimSpace(opts.webSSK) != "" {
		x6, x7, err = BuildEncSSKFields(appID, opts.webSSK, dSum[:], int64(tsSec*1000), s.randUint32())
		if err != nil {
			return "", err
		}
	}

	sigObj := struct {
		X0 string            `json:"x0"`
		X1 string            `json:"x1"`
		X2 string            `json:"x2"`
		X3 string            `json:"x3"`
		X4 string            `json:"x4"`
		X5 string            `json:"x5,omitempty"`
		X6 map[string]string `json:"x6,omitempty"`
		X7 map[string]string `json:"x7,omitempty"`
	}{
		X0: s.cfg.SDKVersion,
		X1: appID,
		X2: "Windows",
		X3: x3,
		X4: "object",
		X5: strings.TrimSpace(opts.deviceTag),
		X6: x6,
		X7: x7,
	}
	sigJSON, err := marshalCompactNoEscape(sigObj)
	if err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to marshal XYS_ envelope")
	}
	return s.cfg.XYSPrefix + s.EncodeCustomB64([]byte(sigJSON)), nil
}

// DecodeXS decodes an XYS_ x-s header back into its JSON fields.
func (s *XhshowSigner) DecodeXS(xs string) (map[string]any, error) {
	if !strings.HasPrefix(xs, s.cfg.XYSPrefix) {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "signature does not start with XYS_")
	}
	raw, err := s.DecodeCustomB64(strings.TrimPrefix(xs, s.cfg.XYSPrefix))
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "decoded XYS_ payload is not valid JSON")
	}
	return out, nil
}

// SignHeaders generates the full Xiaohongshu Web request signing header set.
func (s *XhshowSigner) SignHeaders(req SignHeadersRequest) (http.Header, error) {
	ts := req.Timestamp
	if ts.IsZero() {
		ts = s.now()
	}
	tsSec := float64(ts.UnixNano()) / 1e9
	tsMS := ts.UnixMilli()

	a1 := req.Cookies["a1"]
	if a1 == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "missing 'a1' in cookies")
	}
	appID := req.XSecAppID
	if appID == "" {
		appID = "xhs-pc-web"
	}
	format := strings.ToLower(strings.TrimSpace(req.SignFormat))
	if format == "" {
		format = "xys"
	}

	var (
		xs  string
		err error
	)
	switch format {
	case "xyw":
		xs, err = s.SignXYW(req.Method, req.URI, a1, appID, req.Params, req.Payload, tsMS)
	case "xys":
		xs, err = s.signXSWithOptions(req.Method, req.URI, a1, appID, req.Params, req.Payload, tsSec, req.Session, xsEnvelopeOptions{
			tier:       req.Tier,
			mnsProfile: req.MNSProfile,
			deviceTag:  req.DeviceTag,
			webSSK:     req.WebSSK,
		})
	default:
		return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported sign_format %q", format))
	}
	if err != nil {
		return nil, err
	}

	signCount := 0
	if req.Session != nil {
		signCount = req.Session.NextSignCount()
	}
	xsc, err := s.signXSCommonWithOptions(req.Cookies, req.ExplicitB1, ts, req.OmitB1, signCount, req.DSLPair)
	if err != nil {
		return nil, err
	}

	hdr := make(http.Header)
	hdr.Set("x-s", xs)
	hdr.Set("x-s-common", xsc)
	hdr.Set("x-t", strconv.FormatInt(tsMS, 10))
	if !req.OmitTrace {
		hdr.Set("x-b3-traceid", GenerateB3TraceID())
		hdr.Set("x-xray-traceid", GenerateXRayTraceID(tsMS, uint32(rand.IntN(8388608))))
	}
	hdr.Set("x-mns", "unload")
	hdr.Set("xy-direction", strconv.Itoa(GetShardingKey(req.UserID)))

	if req.XRap {
		uri, err := ExtractURI(req.URI)
		if err != nil {
			return nil, err
		}
		var rapData any = req.Payload
		if rapData == nil {
			rapData = map[string]any{}
		}
		host := strings.TrimSpace(req.Host)
		if host == "" {
			host = "edith.xiaohongshu.com"
		}
		rap, err := BuildXRapParam("//"+host+uri, rapData, WithXRapTimestampMS(tsMS), WithXRapGzipMtime(ts.Unix()))
		if err != nil {
			return nil, err
		}
		hdr.Set("x-rap-param", rap)
	}
	return hdr, nil
}
