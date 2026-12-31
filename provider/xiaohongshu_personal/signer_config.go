package xiaohongshupersonal

const xhsB1SDKVersion = "3.5.6"

// MNSProfile specifies the tier and environment fingerprint constants for a
// specific Xiaohongshu Web cold-start or login signing step.
type MNSProfile struct {
	Tier         string
	EnvConst     int
	EnvFpTailHex string
}

// CryptoConfig holds the cryptographic constants and signing templates mirrored
// from Cloxl/xhshow/src/xhshow/config/config.py and Spider_XHS 2026 PC web login.
type CryptoConfig struct {
	StandardBase64Alphabet string
	CustomBase64Alphabet   string
	X3Base64Alphabet       string
	HexKey                 string

	MNS0101Alphabet     string
	MNS0101KeystreamB64 string
	MNS0201Key          string
	LoginMNSProfiles    map[string]MNSProfile

	VersionBytes [4]byte
	PayloadLen   int
	A1Len        int
	AppIDLen     int
	MD5XORLen    int
	A3Prefix     [4]byte
	HashIV       [4]uint32

	EnvTable         [15]byte
	EnvChecksDefault [15]byte

	SeqMin            int
	SeqMax            int
	WindowPropsMin    int
	WindowPropsMax    int
	SessionSeqInitMin int
	SessionSeqInitMax int
	SessionSeqStepMin int
	SessionSeqStepMax int
	SessionWinInitMin int
	SessionWinInitMax int
	SessionWinStepMin int
	SessionWinStepMax int
	EnvTimeOffsetMin  int
	EnvTimeOffsetMax  int

	X3Prefix   string
	XYSPrefix  string
	XYWPrefix  string
	XYWAESKey  [16]byte
	XYWAESIV   [16]byte
	XYWEnvFlag string

	B1SecretKey      string
	XRapSDKVersion   uint32
	DefaultUserAgent string
	SDKVersion       string
	WebBuild         string
}

// DefaultCryptoConfig returns the default Cloxl/xhshow and 2026 login signing configuration.
func DefaultCryptoConfig() CryptoConfig {
	return CryptoConfig{
		StandardBase64Alphabet: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/",
		CustomBase64Alphabet:   "ZmserbBoHQtNP+wOcza/LpngG8yJq42KWYj0DSfdikx3VT16IlUAFM97hECvuRX5",
		X3Base64Alphabet:       "MfgqrsbcyzPQRStuvC7mn501HIJBo2DEFTKdeNOwxWXYZap89+/A4UVLhijkl63G",
		HexKey:                 "71a302257793271ddd273bcee3e4b98d9d7935e1da33f5765e2ea8afb6dc77a51a499d23b67c20660025860cbf13d4540d92497f58686c574e508f46e1956344f39139bf4faf22a3eef120b79258145b2feb5193b6478669961298e79bedca646e1a693a926154a5a7a1bd1cf0dedb742f917a747a1e388b234f2277516db7116035439730fa61e9822a0eca7bff72d8ba2c83ccd026ecaedbd0cf0f13eab119c7ed71d1e4112d611a84cc7aa20ee4838af5b01dc99f546bcea991060c76ed9c2a29242520818fafc6cdde338dc7b5f6ceb2bd7f033e3e7123ebd003807d61eace9d839f297c32c57935bd1fa9651724e60d7b341fee9aae5651d4f46eb737d9",

		MNS0101Alphabet:     "NOPQRStuvwxWXYZabcyz012DEFTKLMdefghijkl4563GHIJBC7mnop89+/",
		MNS0101KeystreamB64: "r1crlcplstnsdrtdLpfLZTKZzGYzmcxmM5nM5nM5nM5nMxkMBgMBAAAAAACAQCCQSCQSicTicTgcDgcDAYBAoFAoFIrFYjEYDAaDwWAwmEwmk8lkslmsVqvV6vX6/X4/n08nk0mk0ul0Op1OJ5NJpNLp9Ho9Ho9HI5FIpNJpNBqNRiMRCIRCIZDIZDKZTKbT6XS63e53Ox2OR6NRKBSKxQ==",
		MNS0201Key:          "e6483ca2a1eed5e3",
		LoginMNSProfiles: map[string]MNSProfile{
			"security_initial":  {Tier: "0201", EnvConst: 1322, EnvFpTailHex: "f8536767c9b581635e0744fa8415"},
			"security_callback": {Tier: "0101", EnvConst: 1332, EnvFpTailHex: "f9526767c9b581635e0744fa8415"},
			"activate":          {Tier: "0101", EnvConst: 1335, EnvFpTailHex: "f9526767c9b581635e0744fa8415"},
			"qrcode_create":     {Tier: "0301", EnvConst: 1350, EnvFpTailHex: "f9416767c9b581635e0744fa8415"},
			"qrcode_poll":       {Tier: "0301", EnvConst: 1351, EnvFpTailHex: "f9416767c9b581635e0744fa8415"},
			"webprofile":        {Tier: "0301", EnvConst: 1358, EnvFpTailHex: "f9416767c9b581635e0744fa8415"},
			"steadyContent":     {Tier: "0301", EnvConst: 1352, EnvFpTailHex: "f9416767c9b581635e0744fa8415"},
		},

		VersionBytes:     [4]byte{121, 104, 96, 41},
		PayloadLen:       144,
		A1Len:            52,
		AppIDLen:         10,
		MD5XORLen:        8,
		A3Prefix:         [4]byte{2, 97, 51, 16},
		HashIV:           [4]uint32{1831565813, 461845907, 2246822507, 3266489909},
		EnvTable:         [15]byte{115, 248, 83, 102, 103, 201, 181, 131, 99, 94, 4, 68, 250, 132, 21},
		EnvChecksDefault: [15]byte{0, 1, 18, 1, 0, 0, 0, 0, 0, 0, 3, 0, 0, 0, 0},

		SeqMin:            15,
		SeqMax:            50,
		WindowPropsMin:    1000,
		WindowPropsMax:    1200,
		SessionSeqInitMin: 15,
		SessionSeqInitMax: 17,
		SessionSeqStepMin: 0,
		SessionSeqStepMax: 1,
		SessionWinInitMin: 1000,
		SessionWinInitMax: 2000,
		SessionWinStepMin: 1,
		SessionWinStepMax: 10,
		EnvTimeOffsetMin:  10,
		EnvTimeOffsetMax:  50,

		X3Prefix:         "mns0301_",
		XYSPrefix:        "XYS_",
		XYWPrefix:        "XYW_",
		XYWAESKey:        [16]byte{'7', 'c', 'c', '4', 'a', 'd', 'l', 'a', '5', 'a', 'y', '0', '7', '0', '1', 'v'},
		XYWAESIV:         [16]byte{'4', 'u', 'z', 'j', 'r', '7', 'm', 'b', 's', 'i', 'b', 'c', 'a', 'l', 'd', 'p'},
		XYWEnvFlag:       "0|0|0|1|0|0|1|0|0|0|1|0|0|0|0|1|0|0|1",
		B1SecretKey:      "xhswebmplfbt",
		XRapSDKVersion:   10300,
		DefaultUserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/155.0.0.0 Safari/537.36",
		SDKVersion:       "4.4.3",
		WebBuild:         "6.57.6",
	}
}
