package douyinpersonal

import "time"

// WebCredentials holds hot-injectable cookie and anti-forgery ticket fields for douyin.personal_web.
type WebCredentials struct {
	Cookie                    string
	MSToken                   string
	TTWID                     string
	WebID                     string
	SecUID                    string
	BDTicketGuardClientData   string
	BDTicketGuardREEPublicKey string
	SessionDTrait             string
}

// WebConfig captures explicit connection and credential settings for douyin.personal_web.
type WebConfig struct {
	Cookie                    string
	MSToken                   string
	TTWID                     string
	WebID                     string
	UserAgent                 string
	SecUID                    string
	BDTicketGuardClientData   string
	BDTicketGuardREEPublicKey string
	SessionDTrait             string
	WatchUsers                []string
	PollInterval              time.Duration
	APIBaseURL                string
	CreatorBaseURL            string
	PassportBaseURL           string
	IMBaseURL                 string
	ImageXBaseURL             string
	VODBaseURL                string
	UseInMemoryTransport      bool
}

const (
	defaultWebAPIBaseURL      = "https://www.douyin.com"
	defaultWebCreatorBaseURL  = "https://creator.douyin.com"
	defaultWebPassportBaseURL = "https://sso.douyin.com"
	defaultWebIMBaseURL       = "https://imapi.snssdk.com"
	defaultWebImageXBaseURL   = "https://imagex.bytedanceapi.com"
	defaultWebVODBaseURL      = "https://vod.bytedanceapi.com"
)

func parseWebConfig(raw map[string]any) WebConfig {
	pollSec := configInt(raw, "poll_interval_seconds", 0)
	if pollSec < 0 {
		pollSec = 0
	}
	cfg := WebConfig{
		Cookie:                    configString(raw, "cookie"),
		MSToken:                   configString(raw, "ms_token"),
		TTWID:                     configString(raw, "ttwid"),
		WebID:                     configString(raw, "web_id"),
		UserAgent:                 configString(raw, "user_agent"),
		SecUID:                    configString(raw, "sec_uid"),
		BDTicketGuardClientData:   configString(raw, "bd_ticket_guard_client_data"),
		BDTicketGuardREEPublicKey: configString(raw, "bd_ticket_guard_ree_public_key"),
		SessionDTrait:             configString(raw, "session_dtrait"),
		WatchUsers:                configStringSlice(raw, "watch_users"),
		PollInterval:              time.Duration(pollSec) * time.Second,
		APIBaseURL:                configString(raw, "api_base_url"),
		CreatorBaseURL:            configString(raw, "creator_base_url"),
		PassportBaseURL:           configString(raw, "passport_base_url"),
		IMBaseURL:                 configString(raw, "im_base_url"),
		ImageXBaseURL:             configString(raw, "imagex_base_url"),
		VODBaseURL:                configString(raw, "vod_base_url"),
		UseInMemoryTransport:      configBool(raw, "use_in_memory_transport", false),
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = abogusDefaultChromeUA
	}
	if cfg.APIBaseURL == "" {
		cfg.APIBaseURL = defaultWebAPIBaseURL
	}
	if cfg.CreatorBaseURL == "" {
		cfg.CreatorBaseURL = defaultWebCreatorBaseURL
	}
	if cfg.PassportBaseURL == "" {
		cfg.PassportBaseURL = defaultWebPassportBaseURL
	}
	if cfg.IMBaseURL == "" {
		cfg.IMBaseURL = defaultWebIMBaseURL
	}
	if cfg.ImageXBaseURL == "" {
		cfg.ImageXBaseURL = defaultWebImageXBaseURL
	}
	if cfg.VODBaseURL == "" {
		cfg.VODBaseURL = defaultWebVODBaseURL
	}
	return cfg
}

// WebQRChallenge represents the payload returned by /passport/web/get_qrcode/.
type WebQRChallenge struct {
	Token     string
	QRCodeURL string
	QRCodePNG []byte
	ExpiresAt time.Time
}

// WebQRStatus represents the result of /passport/web/check_qrconnect/.
type WebQRStatus struct {
	Status     string // "new" | "scanned" | "confirmed" | "expired"
	Cookie     string
	SecUID     string
	UserID     string
	Nickname   string
	AvatarURL  string
	StatusDesc string
}

// WebUserProfile represents a Douyin user or creator account profile.
type WebUserProfile struct {
	UID            string
	SecUID         string
	ShortID        string
	Nickname       string
	Signature      string
	AvatarURL      string
	FollowerCount  int64
	FollowingCount int64
	TotalFavorited int64
	AwemeCount     int64
	Verified       bool
	IsFollowing    bool
}

// WebConversation represents an IM conversation target.
type WebConversation struct {
	ConversationID      string
	ConversationShortID string
	PeerUID             string
	PeerSecUID          string
	Name                string
	AvatarURL           string
	UnreadCount         int32
	UpdatedAt           time.Time
}

// WebIMMessage represents a Douyin private message.
type WebIMMessage struct {
	MessageID      string
	ConversationID string
	SenderID       string
	SenderName     string
	Kind           string // "text" | "image" | "video" | "share_aweme"
	Text           string
	MediaURL       string
	ShareAwemeID   string
	ReplyToID      string
	IsOutgoing     bool
	Timestamp      time.Time
}

// WebAweme represents a Douyin video or image-gallery work item.
type WebAweme struct {
	AwemeID      string
	AuthorID     string
	AuthorSecUID string
	AuthorName   string
	Kind         string // "video" | "gallery" | "image"
	Title        string
	Desc         string
	ShareURL     string
	CoverURL     string
	MediaURLs    []string
	Tags         []string
	DiggCount    int64
	CommentCount int64
	ShareCount   int64
	CollectCount int64
	PlayCount    int64
	CreatedAt    time.Time
	ScheduledAt  time.Time
	Status       string // "published" | "draft" | "scheduled" | "deleted"
	Liked        bool
	Collected    bool
	Pinned       bool
}

// WebComment represents a top-level or nested Douyin comment.
type WebComment struct {
	CommentID       string
	AwemeID         string
	ParentCommentID string
	AuthorID        string
	AuthorName      string
	AuthorAvatarURL string
	Text            string
	DiggCount       int64
	ReplyCount      int64
	CreatedAt       time.Time
	Pinned          bool
}

// WebCollectionFolder represents a Douyin favorites folder.
type WebCollectionFolder struct {
	FolderID  string
	Name      string
	ItemCount int64
}

// WebMediaObject represents an uploaded or fetched media asset.
type WebMediaObject struct {
	URI      string
	URL      string
	Filename string
	MimeType string
	Data     []byte
}

// WebUploadSTS holds Volcengine temporary upload credentials returned by
// /web/api/media/upload/auth/v5/.
type WebUploadSTS struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	SpaceName       string
}
