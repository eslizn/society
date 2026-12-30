package xiaohongshupersonal

// CryptoConfig holds the cryptographic constants and signing templates mirrored
// from Cloxl/xhshow/src/xhshow/config/config.py.
type CryptoConfig struct {
	StandardBase64Alphabet string
	CustomBase64Alphabet   string
	X3Base64Alphabet       string
	HexKey                 string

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

// DefaultCryptoConfig returns the default Cloxl/xhshow signing configuration.
func DefaultCryptoConfig() CryptoConfig {
	return CryptoConfig{
		StandardBase64Alphabet: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/",
		CustomBase64Alphabet:   "ZmserbBoHQtNP+wOcza/LpngG8yJq42KWYj0DSfdikx3VT16IlUAFM97hECvuRX5",
		X3Base64Alphabet:       "MfgqrsbcyzPQRStuvC7mn501HIJBo2DEFTKdeNOwxWXYZap89+/A4UVLhijkl63G",
		HexKey:                 "71a302257793271ddd273bcee3e4b98d9d7935e1da33f5765e2ea8afb6dc77a51a499d23b67c20660025860cbf13d4540d92497f58686c574e508f46e1956344f39139bf4faf22a3eef120b79258145b2feb5193b6478669961298e79bedca646e1a693a926154a5a7a1bd1cf0dedb742f917a747a1e388b234f2277516db7116035439730fa61e9822a0eca7bff72d8",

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
		DefaultUserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36 Edg/142.0.0.0",
		SDKVersion:       "4.4.3",
		WebBuild:         "6.56.3",
	}
}
