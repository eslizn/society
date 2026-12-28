package xiaohongshupersonal

import "time"

// Credentials holds hot-injectable cookie and fingerprint fields for xiaohongshu.personal_web.
type Credentials struct {
	Cookie     string
	WebSession string
	A1         string
	B1         string
}

// Config captures explicit settings for xiaohongshu.personal_web (zero env reads).
type Config struct {
	Cookie               string
	A1                   string
	WebSession           string
	B1                   string
	SignFormat           string // "auto" | "xys" | "xyw"
	UserAgent            string
	WatchUsers           []string
	PollInterval         time.Duration
	APIBaseURL           string
	CreatorBaseURL       string
	UploadBaseURL        string
	DataGatewayURL       string
	DataGatewayAPIKey    string
	UseInMemoryTransport bool
}

const (
	defaultAPIBaseURL     = "https://edith.xiaohongshu.com"
	defaultCreatorBaseURL = "https://creator.xiaohongshu.com"
	defaultUploadBaseURL  = "https://ros-upload.xiaohongshu.com"
)

func parseConfig(raw map[string]any) Config {
	pollSec := configInt(raw, "poll_interval_seconds", 0)
	if pollSec < 0 {
		pollSec = 0
	}
	cfg := Config{
		Cookie:               configString(raw, "cookie"),
		A1:                   configString(raw, "a1"),
		WebSession:           configString(raw, "web_session"),
		B1:                   configString(raw, "b1"),
		SignFormat:           configString(raw, "sign_format"),
		UserAgent:            configString(raw, "user_agent"),
		WatchUsers:           configStringSlice(raw, "watch_users"),
		PollInterval:         time.Duration(pollSec) * time.Second,
		APIBaseURL:           configString(raw, "api_base_url"),
		CreatorBaseURL:       configString(raw, "creator_base_url"),
		UploadBaseURL:        configString(raw, "upload_base_url"),
		DataGatewayURL:       configString(raw, "data_gateway_url"),
		DataGatewayAPIKey:    configString(raw, "data_gateway_api_key"),
		UseInMemoryTransport: configBool(raw, "use_in_memory_transport", false),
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

// QRStatus represents a poll result from /api/sns/web/v1/login/qrcode/status.
type QRStatus struct {
	CodeStatus int // 0 waiting, 1 scanned, 2 confirmed, 3 expired
	WebSession string
	UserID     string
	Nickname   string
	Cookie     string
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
