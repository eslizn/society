// Package remote registers the Tier-2 Remote RPA platform drivers
// (Xiaohongshu, Douyin, WeChat Channels) executed asynchronously by external
// Playwright / desktop agent nodes over the Remote Executor API.
package remote

import (
	"context"
	"errors"
	"time"

	"app/capabilities"
	"app/connectors"
	"app/i18n"
	"app/models"
)

func init() {
	Register()
}

// Register installs all Tier-2 Remote RPA drivers into the global registry.
func Register() {
	connectors.Register(Driver{platform: models.PlatformXiaohongshu})
	connectors.Register(Driver{platform: models.PlatformDouyin})
	connectors.Register(Driver{platform: models.PlatformWeChatChannels})
}

// Driver implements connectors.Driver for platforms without open posting APIs
// that delegate execution and event scraping to external RPA executor nodes.
type Driver struct {
	platform string
}

func (d Driver) Meta() connectors.PlatformMeta {
	switch d.platform {
	case models.PlatformDouyin:
		return connectors.PlatformMeta{
			Key:         models.PlatformDouyin,
			Label:       "Douyin",
			Description: "Short video and carousel publishing, comment/DM engagement, and creator metrics via isolated external RPA executor node.",
			Icon:        "film",
			Tier:        connectors.TierRemoteRPA,
			Category:    "social",
			Integrated:  true,
			AuthOptions: rpaAuthOptions(),
		}
	case models.PlatformWeChatChannels:
		return connectors.PlatformMeta{
			Key:         models.PlatformWeChatChannels,
			Label:       "WeChat Channels",
			Description: "Short video drafts and publishing via external RPA executor node with QR session renewal.",
			Icon:        "film",
			Tier:        connectors.TierRemoteRPA,
			Category:    "social",
			Integrated:  true,
			AuthOptions: rpaAuthOptions(),
		}
	default:
		return connectors.PlatformMeta{
			Key:         models.PlatformXiaohongshu,
			Label:       "Xiaohongshu (XHS)",
			Description: "Image, video, and note draft/publishing plus comment monitoring and analytics via isolated external RPA executor node.",
			Icon:        "photo",
			Tier:        connectors.TierRemoteRPA,
			Category:    "social",
			Integrated:  true,
			AuthOptions: rpaAuthOptions(),
		}
	}
}

func rpaAuthOptions() []connectors.AuthOption {
	return []connectors.AuthOption{
		{
			AccountType: models.AccountTypeCreator,
			AuthType:    models.AuthTypeQRSession,
			Label:       "Creator / Account (QR via Executor Node)",
			Description: "Launch a browser QR session on a bound Playwright executor node and sync encrypted cookies back automatically.",
			Available:   true,
		},
		{
			AccountType: models.AccountTypeCreator,
			AuthType:    models.AuthTypeCookieRPA,
			Label:       "Cookie / Playwright StorageState",
			Description: "Connect directly using an exported browser Cookie header or Playwright storageState JSON.",
			Available:   true,
		},
	}
}

func (d Driver) ResolveCapabilities(in capabilities.ResolveInput) capabilities.Resolution {
	tr := func(s string) string { return i18n.TextL(in.Locale, s) }
	account := in.Account
	target := in.Target
	node := in.ExecutorNode

	caps := capabilities.Set{
		capabilities.RuntimeRemoteRPA: true,
	}
	missing := map[capabilities.Cap]string{}
	notes := []string{}

	if target != nil {
		switch target.EffectiveTargetKind() {
		case models.TargetKindSocialDraftBox:
			caps[capabilities.TargetSocialDraftBox] = true
		case models.TargetKindSocialCollection:
			caps[capabilities.TargetSocialCollection] = true
		default:
			caps[capabilities.TargetSocialFeed] = true
		}
	}

	allActiveCaps := []capabilities.Cap{
		capabilities.PublishText,
		capabilities.PublishImage,
		capabilities.PublishGallery,
		capabilities.PublishVideo,
		capabilities.PublishDraft,
		capabilities.EngageReadComments,
		capabilities.EngageReplyComment,
		capabilities.EngageKeywordAutoReply,
		capabilities.RelayReadFeed,
		capabilities.AnalyticsAccount,
		capabilities.AnalyticsPost,
	}
	if d.platform == models.PlatformDouyin || d.platform == models.PlatformWeChatChannels {
		allActiveCaps = append(allActiveCaps, capabilities.EngageReadDM, capabilities.EngageReplyDM)
	}

	authBroken := account.Status == models.AccountStatusAuthRequired || account.Status == models.AccountStatusRevoked
	hasNode := account.ExecutorNodeID != nil && *account.ExecutorNodeID > 0 && node != nil
	nodeSupports := hasNode && node.SupportsPlatform(d.platform)
	nodeLive := hasNode && node.IsLive(in.Now)

	chips := []capabilities.SummaryChip{
		{Label: tr("Remote RPA"), Color: "warning"},
	}

	switch {
	case !hasNode:
		reason := tr("Bind an online RPA executor node in Settings to activate publishing and automation.")
		for _, c := range allActiveCaps {
			missing[c] = reason
		}
		notes = append(notes, reason)
		chips = append(chips, capabilities.SummaryChip{Label: tr("No executor node"), Color: "danger"})
	case !nodeSupports:
		reason := tr("Bound executor node does not advertise support for this platform.")
		for _, c := range allActiveCaps {
			missing[c] = reason
		}
		notes = append(notes, reason)
		chips = append(chips, capabilities.SummaryChip{Label: tr("Platform unsupported by node"), Color: "danger"})
	case !nodeLive:
		reason := tr("Bound executor node is offline or heartbeat expired; restart the Playwright worker.")
		for _, c := range allActiveCaps {
			missing[c] = reason
		}
		notes = append(notes, reason)
		chips = append(chips, capabilities.SummaryChip{Label: tr("Node offline"), Color: "danger"})
	case authBroken:
		reason := tr("RPA session or cookies expired. Re-scan QR code or update cookies in Settings.")
		for _, c := range allActiveCaps {
			missing[c] = reason
		}
		notes = append(notes, reason)
		chips = append(chips, capabilities.SummaryChip{Label: tr("Re-auth required"), Color: "danger"})
	default:
		chips = append(chips, capabilities.SummaryChip{Label: tr("Node online"), Color: "success"})

		// Read & analytics capabilities are available once the node is online and session valid.
		caps[capabilities.EngageReadComments] = true
		caps[capabilities.RelayReadFeed] = true
		caps[capabilities.AnalyticsAccount] = true
		caps[capabilities.AnalyticsPost] = true
		if d.platform == models.PlatformDouyin || d.platform == models.PlatformWeChatChannels {
			caps[capabilities.EngageReadDM] = true
		}

		if !account.WriteEnabled {
			reason := tr("Account is in Read-only Safe Mode. Enable active sending in Settings before publishing or replying.")
			for _, writeCap := range []capabilities.Cap{
				capabilities.PublishText,
				capabilities.PublishImage,
				capabilities.PublishGallery,
				capabilities.PublishVideo,
				capabilities.PublishDraft,
				capabilities.EngageReplyComment,
				capabilities.EngageReplyDM,
				capabilities.EngageKeywordAutoReply,
			} {
				if writeCap == capabilities.EngageReplyDM && d.platform == models.PlatformXiaohongshu {
					continue
				}
				missing[writeCap] = reason
			}
			notes = append(notes, reason)
			chips = append(chips, capabilities.SummaryChip{Label: tr("Read-only safe mode"), Color: "warning"})
		} else {
			caps[capabilities.PublishText] = true
			caps[capabilities.PublishImage] = true
			caps[capabilities.PublishDraft] = true
			caps[capabilities.PublishVideo] = true
			if d.platform != models.PlatformWeChatChannels {
				caps[capabilities.PublishGallery] = true
			}
			caps[capabilities.EngageReplyComment] = true
			if d.platform == models.PlatformDouyin || d.platform == models.PlatformWeChatChannels {
				caps[capabilities.EngageReplyDM] = true
				caps[capabilities.EngageKeywordAutoReply] = true
			}
			chips = append(chips, capabilities.SummaryChip{Label: tr("RPA write unlocked"), Color: "success"})
		}

		if d.platform == models.PlatformXiaohongshu {
			missing[capabilities.EngageReadDM] = tr("Direct message automation is disabled on Xiaohongshu RPA by default; use comment replies.")
			missing[capabilities.EngageReplyDM] = tr("Direct message automation is disabled on Xiaohongshu RPA by default; use comment replies.")
		}
	}

	return capabilities.Resolution{
		Caps:           caps,
		MissingReasons: missing,
		Notes:          notes,
		SummaryChips:   chips,
	}
}

func (d Driver) Execute(_ context.Context, _ connectors.ExecRequest) (connectors.ExecResult, error) {
	return connectors.ExecResult{}, &connectors.RetryLaterError{
		Delay: 30 * time.Second,
		Err:   errors.New("remote RPA task must be claimed by an executor node via /api/executors/tasks/claim"),
	}
}
