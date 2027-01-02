package xiaohongshupersonal

import "time"

// Credentials holds hot-injectable cookie and fingerprint fields for xiaohongshu.personal_web.
type Credentials struct {
	Cookie     string
	WebSession string
	A1         string
	B1         string
	WebSSK     string
	UserID     string
}

// Config captures explicit settings for xiaohongshu.personal_web (zero env reads).
type Config struct {
	Cookie             string
	A1                 string
	WebSession         string
	B1                 string
	WebSSK             string
	UserID             string
	SignFormat         string // "auto" | "xys" | "xyw"
	UserAgent          string
	SDKVersion         string
	WebBuild           string
	AuthPollIntervalMS int
	MaxQRRefreshes     *int
	APIBaseURL         string
	WebBaseURL         string
	SecBaseURL         string
	CreatorBaseURL     string
	UploadBaseURL      string
	DataGatewayURL     string
	DataGatewayAPIKey  string
}

const (
	defaultAPIBaseURL     = "https://edith.xiaohongshu.com"
	defaultWebBaseURL     = "https://www.xiaohongshu.com"
	defaultSecBaseURL     = "https://as.xiaohongshu.com"
	defaultCreatorBaseURL = "https://creator.xiaohongshu.com"
	defaultUploadBaseURL  = "https://ros-upload.xiaohongshu.com"
)

func parseConfig(raw map[string]any) Config {
	cfg := Config{
		Cookie:             configString(raw, "cookie"),
		A1:                 configString(raw, "a1"),
		WebSession:         configString(raw, "web_session"),
		B1:                 configString(raw, "b1"),
		WebSSK:             configString(raw, "web_ssk"),
		UserID:             configString(raw, "user_id"),
		SignFormat:         configString(raw, "sign_format"),
		UserAgent:          configString(raw, "user_agent"),
		SDKVersion:         configString(raw, "sdk_version"),
		WebBuild:           configString(raw, "web_build"),
		AuthPollIntervalMS: configInt(raw, "auth_poll_interval_ms", 0),
		APIBaseURL:         configString(raw, "api_base_url"),
		WebBaseURL:         configString(raw, "web_base_url"),
		SecBaseURL:         configString(raw, "sec_base_url"),
		CreatorBaseURL:     configString(raw, "creator_base_url"),
		UploadBaseURL:      configString(raw, "upload_base_url"),
		DataGatewayURL:     configString(raw, "data_gateway_url"),
		DataGatewayAPIKey:  configString(raw, "data_gateway_api_key"),
	}
	if raw != nil {
		if _, has := raw["max_qr_refreshes"]; has {
			v := configInt(raw, "max_qr_refreshes", 3)
			cfg.MaxQRRefreshes = &v
		}
	}
	if cfg.SignFormat == "" {
		cfg.SignFormat = "auto"
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = DefaultCryptoConfig().DefaultUserAgent
	}
	if cfg.APIBaseURL == "" {
		cfg.APIBaseURL = defaultAPIBaseURL
	}
	if cfg.WebBaseURL == "" {
		if cfg.APIBaseURL != defaultAPIBaseURL {
			cfg.WebBaseURL = cfg.APIBaseURL
		} else {
			cfg.WebBaseURL = defaultWebBaseURL
		}
	}
	if cfg.SecBaseURL == "" {
		if cfg.APIBaseURL != defaultAPIBaseURL {
			cfg.SecBaseURL = cfg.APIBaseURL
		} else {
			cfg.SecBaseURL = defaultSecBaseURL
		}
	}
	if cfg.CreatorBaseURL == "" {
		cfg.CreatorBaseURL = defaultCreatorBaseURL
	}
	if cfg.UploadBaseURL == "" {
		cfg.UploadBaseURL = defaultUploadBaseURL
	}
	return cfg
}

// QRChallenge represents a QR login challenge from /api/sns/web/v1/login/qrcode/create.
type QRChallenge struct {
	QRID      string
	Code      string
	URL       string
	ExpiresAt time.Time
}

// QRStatus represents a poll result from /api/qrcode/userinfo or /api/sns/web/v1/login/qrcode/status.
type QRStatus struct {
	CodeStatus    int // 0 waiting, 1 scanned, 2 confirmed, 3 expired
	WebSession    string
	SecureSession string
	A1            string
	B1            string
	WebSSK        string
	UserID        string
	Nickname      string
	Cookie        string
}

// UserProfile represents a Xiaohongshu user profile.
type UserProfile struct {
	UserID         string
	RedID          string
	Nickname       string
	Desc           string
	AvatarURL      string
	FollowerCount  int64
	FollowingCount int64
	LikedCount     int64
	CollectedCount int64
	IsFollowing    bool
}

// Note represents a Xiaohongshu image/gallery/video note.
type Note struct {
	NoteID       string
	XSecToken    string
	XSecSource   string
	AuthorID     string
	AuthorName   string
	Kind         string // "normal" | "video"
	Title        string
	Desc         string
	ShareURL     string
	CoverURL     string
	MediaURLs    []string
	Tags         []string
	LikedCount   int64
	CollectCount int64
	CommentCount int64
	ShareCount   int64
	CreatedAt    time.Time
	ScheduledAt  time.Time
	Status       string // "published" | "draft" | "scheduled" | "deleted"
	Liked        bool
	Collected    bool
	Pinned       bool
}

// Comment represents a top-level or sub comment on a note.
type Comment struct {
	CommentID       string
	NoteID          string
	ParentCommentID string
	AuthorID        string
	AuthorName      string
	AuthorAvatarURL string
	Content         string
	LikeCount       int64
	SubCount        int64
	CreatedAt       time.Time
	Pinned          bool
}

// MediaObject represents an uploaded or downloaded media asset.
type MediaObject struct {
	FileID   string
	Token    string
	URL      string
	Filename string
	MimeType string
	Data     []byte
}

// AccountStats holds creator analytics counters.
type AccountStats struct {
	FollowerCount  int64
	FollowingCount int64
	TotalLikes     int64
	TotalCollects  int64
	TotalViews     int64
	NoteCount      int64
}
