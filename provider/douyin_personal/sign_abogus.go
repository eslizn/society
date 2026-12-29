package douyinpersonal

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	abogusSalt            = "dhzx"
	abogusDefaultHost     = "www.douyin.com"
	abogusSDKVersionCode  = 1
	abogusSDKMinorDefault = 12
	abogusFortnightEpoch  = int64(1721836800000)
	abogusDumpClosureTime = int64(1720000000000)
	abogusDumpCounterInit = 2
	abogusDumpBrowserName = "Firefox"
	abogusRC4KeyByte      = 211
	abogusFixedNowMS      = int64(1720000000000)
	abogusFixedRand       = 0.4142135623730951

	abogusAlphabetS3 = "ckdp1h4ZKsUB80/Mfvw36XIgR25+WQAlEi7NLboqYTOPuzmFjJnryx9HVGDaStCe"
	abogusAlphabetS4 = "Dkdpgh2ZmsQB80/MfvV36XI1R45-WUAlEixNLwoqYTOPuzKFjJnry79HbGcaStCe"

	abogusDefaultChromeUA  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0.0.0 Safari/537.36"
	abogusDefaultFirefoxUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:109.0) Gecko/20100101 Firefox/117.0"
	abogusGeoPlatform      = "Win32"
)

var (
	abogusDefaultGeo = [8]int{2560, 1215, 2560, 1392, 2560, 1392, 2560, 1440}

	abogusHostAppIDs = map[string][2]int{
		"www.douyin.com":     {6383, 11881},
		"live.douyin.com":    {6383, 7571},
		"creator.douyin.com": {2906, 33638},
		"login.douyin.com":   {6383, 6241},
	}

	abogusHostConfigs = map[string]hostABogusConfig{
		"www.douyin.com":   {sdkVersion: abogusSDKVersionCode, sdkMinor: 8, l40: 132, l41: 1, l42: 1},
		"login.douyin.com": {sdkVersion: abogusSDKVersionCode, sdkMinor: 14, l40: 0, l41: 0, l42: 0},
	}

	abogusA98Perm = [...]int{
		34, 44, 56, 61, 73, 29, 70, 45, 35, 49, 38, 66, 51, 68, 28, 48, 64, 47,
		30, 71, 26, 55, 31, 69, 59, 40, 62, 63, 27, 72, 41, 74, 57, 52, 42, 39,
		33, 67, 53, 43, 65, 46, 36, 24, 60, 32, 79, 80, 84, 85,
	}

	abogusBrowserOffsets = map[string]int{
		"Chrome":  0,
		"Firefox": 40,
		"Safari":  81,
		"Edge":    125,
		"Huawei":  170,
	}

	abogusBrowserPatterns = []struct {
		name string
		re   []*regexp.Regexp
	}{
		{"Huawei", []*regexp.Regexp{regexp.MustCompile(`(?i)\bhuawei\b`)}},
		{"Chrome", []*regexp.Regexp{regexp.MustCompile(`(?i)(chrome)\/([\w.]+)`)}},
		{"Edge", []*regexp.Regexp{regexp.MustCompile(`(?i)(edg|edge)\/([\w.]+)`)}},
		{"Firefox", []*regexp.Regexp{
			regexp.MustCompile(`(?i)\bfocus\/([\w.]+)`),
			regexp.MustCompile(`(?i)fxios\/([-\w.]+)`),
			regexp.MustCompile(`(?i)mobile vr; rv:([\w.]+)\).+firefox`),
			regexp.MustCompile(`(?i)(firefox)\/([\w.]+)`),
		}},
		{"IE", []*regexp.Regexp{regexp.MustCompile(`(?i)(msie |trident.*rv:)([\w.]+)`)}},
		{"Opera", []*regexp.Regexp{regexp.MustCompile(`(?i)(opera|opr)\/([\w.]+)`)}},
		{"Safari", []*regexp.Regexp{regexp.MustCompile(`(?i)(safari)\/([\w.]+)`)}},
	}
)

type hostABogusConfig struct {
	sdkVersion int
	sdkMinor   int
	l40        int
	l41        int
	l42        int
}

// RequestSigner signs Douyin Web query parameters and request bodies.
type RequestSigner interface {
	SignQuery(host, query, body string) (aBogus string, xBogus string, err error)
}

// ABogusOption configures an ABogusSigner without reading environment variables.
type ABogusOption func(*ABogusSigner)

// WithABogusUserAgent sets the User-Agent string folded into the a_bogus digest.
func WithABogusUserAgent(ua string) ABogusOption {
	return func(s *ABogusSigner) {
		if strings.TrimSpace(ua) != "" {
			s.userAgent = ua
		}
	}
}

// WithABogusClock injects a millisecond Unix clock for deterministic tests.
func WithABogusClock(nowMS func() int64) ABogusOption {
	return func(s *ABogusSigner) {
		if nowMS != nil {
			s.nowMS = nowMS
		}
	}
}

// WithABogusRand injects a [0,1) pseudo-random generator for deterministic tests.
func WithABogusRand(fn func() float64) ABogusOption {
	return func(s *ABogusSigner) {
		if fn != nil {
			s.randFloat = fn
		}
	}
}

// WithABogusGeo overrides the 8 viewport/screen geometry integers.
func WithABogusGeo(geo [8]int) ABogusOption {
	return func(s *ABogusSigner) {
		s.geo = geo
	}
}

// WithABogusFixed enables the fixed fixture mode matching DouYin_Spider's ABogusPureSigner(fixed=True).
func WithABogusFixed(fixed bool) ABogusOption {
	return func(s *ABogusSigner) {
		s.fixed = fixed
	}
}

// WithABogusCounter sets the initial signing counter.
func WithABogusCounter(counter int) ABogusOption {
	return func(s *ABogusSigner) {
		s.counter = counter
	}
}

// WithABogusHostConfig overrides the per-host SDK constants explicitly.
func WithABogusHostConfig(host string, sdkVersion, sdkMinor, l40, l41, l42 int) ABogusOption {
	return func(s *ABogusSigner) {
		if s.hostOverrides == nil {
			s.hostOverrides = make(map[string]hostABogusConfig)
		}
		s.hostOverrides[host] = hostABogusConfig{
			sdkVersion: sdkVersion,
			sdkMinor:   sdkMinor,
			l40:        l40,
			l41:        l41,
			l42:        l42,
		}
	}
}

// ABogusSigner is a pure-Go, thread-safe port of DouYin_Spider/utils/ab_pure.py.
type ABogusSigner struct {
	mu            sync.Mutex
	fixed         bool
	userAgent     string
	geo           [8]int
	counter       int
	offsetName    string
	nowMS         func() int64
	randFloat     func() float64
	hostOverrides map[string]hostABogusConfig
}

// NewABogusSigner constructs a pure-Go a_bogus signer.
func NewABogusSigner(opts ...ABogusOption) *ABogusSigner {
	s := &ABogusSigner{
		fixed:     false,
		userAgent: abogusDefaultChromeUA,
		geo:       abogusDefaultGeo,
		counter:   abogusDumpCounterInit,
		nowMS: func() int64 {
			return time.Now().UnixMilli()
		},
		randFloat: rand.Float64,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.fixed && s.userAgent == abogusDefaultChromeUA {
		s.userAgent = abogusDefaultFirefoxUA
	}
	if s.fixed {
		s.offsetName = abogusDumpBrowserName
		s.nowMS = func() int64 { return abogusFixedNowMS }
		s.randFloat = func() float64 { return abogusFixedRand }
	} else {
		s.offsetName = detectBrowserName(s.userAgent)
	}
	return s
}

func (s *ABogusSigner) hostConfig(host string) hostABogusConfig {
	if s.hostOverrides != nil {
		if cfg, ok := s.hostOverrides[host]; ok {
			return cfg
		}
	}
	if cfg, ok := abogusHostConfigs[host]; ok {
		return cfg
	}
	return hostABogusConfig{
		sdkVersion: abogusSDKVersionCode,
		sdkMinor:   abogusSDKMinorDefault,
		l40:        0,
		l41:        0,
		l42:        0,
	}
}

func appIDsForHost(host string) (aid, pageID int) {
	if pair, ok := abogusHostAppIDs[host]; ok {
		return pair[0], pair[1]
	}
	pair := abogusHostAppIDs[abogusDefaultHost]
	return pair[0], pair[1]
}

// Sign computes the a_bogus parameter for query, body, and target host.
func (s *ABogusSigner) Sign(query, body, host string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if strings.TrimSpace(host) == "" {
		host = abogusDefaultHost
	}
	aid, pageID := appIDsForHost(host)
	cfg := s.hostConfig(host)

	s.counter++
	t := s.nowMS()
	v129 := cfg.sdkVersion
	v14 := cfg.sdkMinor

	h1First := SM3Sum([]byte(query + abogusSalt))
	h1 := SM3Sum(h1First[:])
	h2First := SM3Sum([]byte(body + abogusSalt))
	h2 := SM3Sum(h2First[:])

	uaKey := []int{v129 / 256, v129 % 256, v14 % 256}
	trimmedUA := strings.TrimSpace(s.userAgent)
	uaBytes := make([]int, 0, len(trimmedUA))
	for _, r := range trimmedUA {
		uaBytes = append(uaBytes, int(r))
	}
	uaCipher := rc4Variant(uaKey, uaBytes)
	uaCipherBytes := make([]byte, len(uaCipher))
	for i, v := range uaCipher {
		uaCipherBytes[i] = byte(v & 0xFF)
	}
	hUA := SM3Sum([]byte(encodeCustomBase64(uaCipherBytes, abogusAlphabetS3)))

	var L [90]int
	L[12] = 3
	L[24] = 41
	l25 := [5]int{1, 0, 1, 0, 1}
	L[26] = int(float64(t-abogusFortnightEpoch) / 1000.0 / 60.0 / 60.0 / 24.0 / 14.0)
	L[27] = z149CounterBucket(s.counter)
	closureT := t
	if s.fixed {
		closureT = abogusDumpClosureTime
	}
	if closureT > 0 {
		L[28] = int((t - closureT + 3) & 0xFF)
	} else {
		L[28] = 2
	}
	copyLEBytes(L[:], 29, t, 6)
	copyLEBytes(L[:], 35, int64(v129), 2)
	flags := abogusEnvFlags(s.fixed, s.userAgent)
	copyLEBytes(L[:], 38, int64(flags), 2)
	L[40] = cfg.l40
	L[41] = cfg.l41
	L[42] = cfg.l42
	L[43] = 0
	copyLEBytes(L[:], 44, int64(v14), 4)
	L[48], L[49] = int(h1[9]), int(h1[18])
	L[51] = escapeDigest(h1[:], 3, 11, 12, flags&2 != 0)
	L[52], L[53] = int(h2[10]), int(h2[19])
	L[55] = escapeDigest(h2[:], 4, 8, 9, flags&4 != 0)
	L[56], L[57] = int(hUA[11]), int(hUA[21])
	L[59] = escapeDigest(hUA[:], 5, 12, 13, flags&8 != 0)
	copyLEBytes(L[:], 60, t-1, 6)
	L[66] = L[12]
	copyLEBytes(L[:], 67, int64(pageID), 4)
	copyLEBytes(L[:], 71, int64(aid), 4)

	geoParts := make([]string, 0, len(s.geo)+1)
	for _, g := range s.geo {
		geoParts = append(geoParts, fmt.Sprintf("%d", g))
	}
	geoParts = append(geoParts, abogusGeoPlatform)
	l77 := strToJSBytes(strings.Join(geoParts, "|"))
	L[78] = len(l77)
	copyLEBytes(L[:], 79, int64(L[78]), 2)

	l81 := fmt.Sprintf("%d,", (t+3)&0xFF)
	l82 := strToJSBytes(l81)
	L[83] = len(l82)
	copyLEBytes(L[:], 84, int64(L[83]), 2)

	v6 := int(s.randFloat() * 65535)
	a8 := z146Blend(l25[0], l25[1], v6&0xFF, (v6>>8)&0xFF)
	_ = s.randFloat()
	a8 = append(a8, z146Blend(l25[2], l25[3], z144Check(s.randFloat, flags), z145PermissionsBits(s.randFloat))...)

	chk := 0
	for _, b := range a8 {
		chk ^= b
	}
	chkSlots := [...]int{
		24, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 38, 39, 40, 41, 42, 43,
		44, 45, 46, 47, 48, 49, 51, 52, 53, 55, 56, 57, 59, 60, 61, 62, 63, 64,
		65, 66, 67, 68, 69, 70, 71, 72, 73, 74, 79, 80, 84, 85,
	}
	for _, slot := range chkSlots {
		chk ^= L[slot]
	}
	l87 := int(int32(uint32(chk)))

	a98 := make([]int, 0, len(abogusA98Perm)+len(l77)+len(l82)+1)
	for _, slot := range abogusA98Perm {
		a98 = append(a98, L[slot])
	}
	a98 = append(a98, l77...)
	a98 = append(a98, l82...)
	a98 = append(a98, l87)

	hr0 := int(s.randFloat()*65535) & 0xFF
	l89 := z146Blend(3, 82, hr0, z143RandOffset(s.randFloat, s.offsetName))

	expanded := z148Expand(a98, s.randFloat)
	plain := make([]int, 0, len(a8)+len(expanded))
	plain = append(plain, a8...)
	for _, v := range expanded {
		plain = append(plain, v&0xFFFF)
	}
	cipher := rc4Variant([]int{abogusRC4KeyByte}, plain)

	finalBytes := make([]byte, 0, len(l89)+len(cipher))
	for _, v := range l89 {
		finalBytes = append(finalBytes, byte(v&0xFF))
	}
	for _, v := range cipher {
		finalBytes = append(finalBytes, byte(v&0xFF))
	}
	return encodeCustomBase64(finalBytes, abogusAlphabetS4)
}

func encodeCustomBase64(data []byte, alphabet string) string {
	var out strings.Builder
	out.Grow(((len(data) + 2) / 3) * 4)
	for i := 0; i < len(data); i += 3 {
		n := min(3, len(data)-i)
		b0 := int(data[i])
		b1, b2 := 0, 0
		if n >= 2 {
			b1 = int(data[i+1])
		}
		if n == 3 {
			b2 = int(data[i+2])
		}
		v := (b0 << 16) | (b1 << 8) | b2
		out.WriteByte(alphabet[(v>>18)&63])
		out.WriteByte(alphabet[(v>>12)&63])
		if n == 1 {
			out.WriteString("==")
		} else if n == 2 {
			out.WriteByte(alphabet[(v>>6)&63])
			out.WriteByte('=')
		} else {
			out.WriteByte(alphabet[(v>>6)&63])
			out.WriteByte(alphabet[v&63])
		}
	}
	return out.String()
}

func rc4Variant(key []int, data []int) []int {
	var sbox [256]int
	for x := range 256 {
		sbox[x] = 255 - x
	}
	j := 0
	for i := range 256 {
		j = (j*sbox[i] + j + key[i%len(key)]) % 256
		if j < 0 {
			j += 256
		}
		sbox[i], sbox[j] = sbox[j], sbox[i]
	}
	out := make([]int, len(data))
	i := 0
	j = 0
	for idx, b := range data {
		i = (i + 1) % 256
		j = (j + sbox[i]) % 256
		sbox[i], sbox[j] = sbox[j], sbox[i]
		out[idx] = b ^ sbox[(sbox[i]+sbox[j])%256]
	}
	return out
}

func strToJSBytes(s string) []int {
	out := make([]int, 0, len(s))
	for _, r := range s {
		c := int(r)
		if c&65280 != 0 {
			out = append(out, c>>8, c&0xFF)
		} else {
			out = append(out, c)
		}
	}
	return out
}

func copyLEBytes(dst []int, offset int, value int64, count int) {
	u := uint64(value)
	for i := range count {
		dst[offset+i] = int((u >> (8 * i)) & 0xFF)
	}
}

func z146Blend(c0, c1, r0, r1 int) []int {
	const maskA = 170
	const maskB = 85
	return []int{
		(r0 & maskA) | (c0 & maskB),
		(r0 & maskB) | (c0 & maskA),
		(r1 & maskA) | (c1 & maskB),
		(r1 & maskB) | (c1 & maskA),
	}
}

func z148Expand(arr []int, randFn func() float64) []int {
	const (
		r0, r1, r2 = 145, 66, 44
		i0, i1, i2 = 110, 189, 211
	)
	out := make([]int, 0, (len(arr)/3+1)*4)
	n := len(arr)
	for idx := 0; idx < n; idx += 3 {
		if idx+2 < n {
			r := int(randFn()*1000) & 0xFF
			b0 := (r & r0) | (arr[idx] & i0)
			b1 := (r & r1) | (arr[idx+1] & i1)
			b2 := (r & r2) | (arr[idx+2] & i2)
			b3 := (arr[idx] & r0) | (arr[idx+1] & r1) | (arr[idx+2] & r2)
			out = append(out, b0, b1, b2, b3)
		} else {
			out = append(out, arr[idx])
			if idx+1 < n && arr[idx+1] != 0 {
				out = append(out, arr[idx+1])
			}
		}
	}
	return out
}

func escapeDigest(digest []byte, idx int, reserved int, fallback int, force bool) int {
	v := fallback
	if idx < len(digest) {
		v = int(digest[idx])
	}
	for v == reserved {
		idx++
		if idx < len(digest) {
			v = int(digest[idx])
		} else {
			v = fallback
		}
	}
	if force {
		return reserved
	}
	return v
}

func detectBrowserName(ua string) string {
	lower := strings.ToLower(ua)
	for _, entry := range abogusBrowserPatterns {
		if entry.name == "Chrome" && strings.Contains(lower, "chromium") {
			continue
		}
		if entry.name == "Safari" && strings.Contains(lower, "chrome") {
			continue
		}
		for _, re := range entry.re {
			if re.MatchString(ua) {
				return entry.name
			}
		}
	}
	return "Other"
}

func z143RandOffset(randFn func() float64, name string) int {
	offset, ok := abogusBrowserOffsets[name]
	if !ok {
		offset = 210
	}
	return int(randFn()*40) + offset
}

func z144Check(randFn func() float64, flagsByte int) int {
	if flagsByte&64 != 0 {
		r := int(randFn() * 109)
		return r + 110 + (r % 2)
	}
	r := int(randFn() * 240)
	if r > 109 {
		return r + (r % 2) + 1
	}
	return r
}

func z145PermissionsBits(randFn func() float64) int {
	base := int(randFn()*255) & 77
	return base | 2 | 16 | 32 | 128
}

func z149CounterBucket(counter int) int {
	if counter > 10745 {
		return 3
	}
	if counter > 1283 {
		return 4
	}
	if counter > 139 {
		return 5
	}
	return 6
}

func abogusEnvFlags(stackIsNode bool, ua string) int {
	flags := 1
	if stackIsNode {
		flags |= 1 << 2
	}
	if detectBrowserName(ua) == "Firefox" {
		flags |= 1 << 5
	}
	return flags
}

// defaultWebSigner wraps ABogusSigner and XBogusSigner to satisfy RequestSigner.
type defaultWebSigner struct {
	ab *ABogusSigner
	xb *XBogusSigner
}

func newDefaultWebSigner(ua string, now func() time.Time) *defaultWebSigner {
	opts := []ABogusOption{WithABogusUserAgent(ua)}
	if now != nil {
		opts = append(opts, WithABogusClock(func() int64 { return now().UnixMilli() }))
	}
	return &defaultWebSigner{
		ab: NewABogusSigner(opts...),
		xb: NewXBogusSigner("Chrome", true, true),
	}
}

func (d *defaultWebSigner) SignQuery(host, query, body string) (string, string, error) {
	ab := d.ab.Sign(query, body, host)
	stub := md5Hex([]byte(body))
	xb, err := d.xb.Sign(stub, query)
	if err != nil {
		return "", "", err
	}
	return ab, xb, nil
}
