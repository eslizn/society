package xiaohongshupersonal

import (
	"crypto/des"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
)

//go:embed webprofile_template.json
var webProfileTemplateRaw []byte

const webProfileDESKey = "zbp30y86"

type webProfileTemplate struct {
	Algorithm          string         `json:"algorithm"`
	I12Seed            int            `json:"i12Seed"`
	I12DynamicIndexes  []int          `json:"i12DynamicIndexes"`
	TelemetryFi        int            `json:"telemetryFi"`
	TimeOriginOffsetMS float64        `json:"timeOriginOffsetMs"`
	TelemetryTemplate  string         `json:"telemetryTemplate"`
	Fields             map[string]any `json:"fields"`
}

var (
	webProfileOnce sync.Once
	webProfileTpl  webProfileTemplate
	webProfileErr  error
)

func loadWebProfileTemplate() (webProfileTemplate, error) {
	webProfileOnce.Do(func() {
		webProfileErr = json.Unmarshal(webProfileTemplateRaw, &webProfileTpl)
	})
	if webProfileErr != nil {
		return webProfileTemplate{}, domain.WrapError(domain.ErrUpstreamTemporary, "failed to parse embedded webprofile template")
	}
	return webProfileTpl, nil
}

// WebProfileRequest captures inputs used to synthesize a /api/sec/v1/shield/webprofile payload.
type WebProfileRequest struct {
	Cookies   map[string]string
	UserAgent string
	PageURL   string
	WebBuild  string
	Timestamp time.Time
	B1        string
}

// BuildWebProfilePayload builds the encrypted "profileData" hex string and metadata
// expected by POST https://as.xiaohongshu.com/api/sec/v1/shield/webprofile.
func BuildWebProfilePayload(req WebProfileRequest) (map[string]any, error) {
	tpl, err := loadWebProfileTemplate()
	if err != nil {
		return nil, err
	}
	ts := req.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}
	tsMS := ts.UnixMilli()

	fields := make(map[string]any, len(tpl.Fields))
	maps.Copy(fields, tpl.Fields)

	if ua := strings.TrimSpace(req.UserAgent); ua != "" {
		fields["x1"] = ua
	}
	fields["x42"] = xhsB1SDKVersion
	fields["x44"] = strconv.FormatInt(tsMS, 10)

	webBuild := strings.TrimSpace(req.WebBuild)
	if webBuild == "" {
		webBuild = strings.TrimSpace(req.Cookies["webBuild"])
	}
	if webBuild == "" {
		webBuild = DefaultCryptoConfig().WebBuild
	}
	fields["x57"] = buildWebProfileCookieSnapshot(req.Cookies, webBuild, tsMS)

	pageURL := strings.TrimSpace(req.PageURL)
	if pageURL == "" {
		pageURL = "https://www.xiaohongshu.com/explore"
	}
	fields["x66"] = map[string]any{
		"referer":  "",
		"location": pageURL,
		"frame":    0,
	}

	if tpl.TelemetryTemplate != "" {
		origin := fmt.Sprintf("%.1f", float64(tsMS)+tpl.TimeOriginOffsetMS)
		fields["x84"] = strings.ReplaceAll(tpl.TelemetryTemplate, "__TIME_ORIGIN__", origin)
	}

	plainJSON, err := marshalCompactNoEscape(fields)
	if err != nil {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, "failed to marshal webprofile fields")
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(plainJSON))
	cipherHex, err := desECBZeroPadEncryptHex([]byte(webProfileDESKey), []byte(b64))
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"platform":    "Windows",
		"profileData": cipherHex,
		"sdkVersion":  xhsB1SDKVersion,
		"svn":         "2",
	}, nil
}

func buildWebProfileCookieSnapshot(cookies map[string]string, webBuild string, tsMS int64) string {
	ordered := []string{
		"abRequestId",
		"ets",
		"webBuild",
		"xsecappid",
		"a1",
		"webId",
		"gid",
		"websectiga",
		"sec_poison_id",
		"loadts",
		"unread",
	}
	vals := make(map[string]string, len(cookies)+4)
	for k, v := range cookies {
		if v != "" {
			vals[k] = v
		}
	}
	if vals["webBuild"] == "" {
		vals["webBuild"] = webBuild
	}
	if vals["xsecappid"] == "" {
		vals["xsecappid"] = "xhs-pc-web"
	}
	if vals["loadts"] == "" {
		vals["loadts"] = strconv.FormatInt(tsMS, 10)
	}
	if vals["ets"] == "" {
		vals["ets"] = strconv.FormatInt(tsMS, 10)
	}
	parts := make([]string, 0, len(ordered))
	for _, k := range ordered {
		if v := vals[k]; v != "" {
			parts = append(parts, k+"="+v)
		}
	}
	return strings.Join(parts, "; ")
}

func desECBZeroPadEncryptHex(key, plain []byte) (string, error) {
	if len(key) != des.BlockSize {
		return "", domain.WrapError(domain.ErrInvalidArgument, "DES key must be 8 bytes")
	}
	block, err := des.NewCipher(key)
	if err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to initialize DES cipher")
	}
	bs := block.BlockSize()
	paddedLen := len(plain)
	if rem := paddedLen % bs; rem != 0 {
		paddedLen += bs - rem
	}
	if paddedLen == 0 {
		paddedLen = bs
	}
	buf := make([]byte, paddedLen)
	copy(buf, plain)
	out := make([]byte, paddedLen)
	for off := 0; off < paddedLen; off += bs {
		block.Encrypt(out[off:off+bs], buf[off:off+bs])
	}
	return hex.EncodeToString(out), nil
}
