// Package capabilities resolves the live protocol, account, and chat
// permissions available for a given (Account, Target) context.
package capabilities

import (
	"context"

	"go.laravel.com/model"

	"app/i18n"
	"app/models"
	"app/services"
)

type Cap string

const (
	RuntimeBotAPI  Cap = "runtime:bot_api"
	RuntimeMTProto Cap = "runtime:mtproto"

	TargetPrivate Cap = "target:private"
	TargetGroup   Cap = "target:group"
	TargetChannel Cap = "target:channel"

	ReadPrivate Cap = "read:private"
	ReadGroup   Cap = "read:group"
	ReadChannel Cap = "read:channel"
	ReadHistory Cap = "read:history"

	WriteMessage  Cap = "write:message"
	WriteMedia    Cap = "write:media"
	WriteForward  Cap = "write:forward"
	WriteDelete   Cap = "write:delete"
	WriteRestrict Cap = "write:restrict"
	WritePin      Cap = "write:pin"

	RelayViaBotText    Cap = "relay:via_bot_text"
	RelayDirectMedia   Cap = "relay:direct_media"
	RelayReuploadMedia Cap = "relay:reupload_media"
)

type Set map[Cap]bool

// SummaryChip is a user-facing capability badge shown on account and target pages.
type SummaryChip struct {
	Label string `json:"label"`
	Color string `json:"color"`
}

// Context carries the resolved account, optional target, owner-scoped choices,
// active capabilities, and human-readable reasons for missing capabilities.
type Context struct {
	Locale           i18n.Locale
	Account          models.Account
	Target           *models.AccountTarget
	OwnerBots        []models.Account
	OwnerTargets     []models.AccountTarget
	MediaBridgeMaxMB int
	Caps             Set
	MissingReasons   map[Cap]string
	Notes            []string
}

func (c Context) Has(cap Cap) bool {
	return c.Caps[cap]
}

func (c Context) Reason(cap Cap) string {
	if reason := c.MissingReasons[cap]; reason != "" {
		return reason
	}

	return i18n.TextL(c.Locale, "This account or target does not currently have the required permission.")
}

// Summary produces concise capability chips for overview pages.
func (c Context) Summary() []SummaryChip {
	tr := func(s string) string { return i18n.TextL(c.Locale, s) }
	chips := []SummaryChip{}
	if c.Has(RuntimeBotAPI) {
		chips = append(chips, SummaryChip{Label: tr("Bot API"), Color: "info"})
	}
	if c.Has(RuntimeMTProto) {
		chips = append(chips, SummaryChip{Label: tr("MTProto"), Color: "primary"})
	}
	if c.Account.IsPersonal() && !c.Account.WriteEnabled {
		chips = append(chips, SummaryChip{Label: tr("Read-only safe mode"), Color: "warning"})
	} else if c.Has(WriteMessage) {
		chips = append(chips, SummaryChip{Label: tr("Active write"), Color: "success"})
	}
	if c.Has(WriteDelete) {
		chips = append(chips, SummaryChip{Label: tr("Can delete messages"), Color: "success"})
	}
	if c.Has(RelayViaBotText) {
		chips = append(chips, SummaryChip{Label: tr("Bot relay ready"), Color: "info"})
	}

	return chips
}

// Resolve computes capabilities purely from in-memory domain objects (English fallback).
func Resolve(
	account models.Account,
	target *models.AccountTarget,
	ownerBots []models.Account,
	ownerTargets []models.AccountTarget,
	mediaBridgeMaxMB int,
) Context {
	return ResolveForLocale(i18n.LocaleEN, account, target, ownerBots, ownerTargets, mediaBridgeMaxMB)
}

// ResolveForLocale computes capabilities purely from in-memory domain objects for locale.
func ResolveForLocale(
	locale i18n.Locale,
	account models.Account,
	target *models.AccountTarget,
	ownerBots []models.Account,
	ownerTargets []models.AccountTarget,
	mediaBridgeMaxMB int,
) Context {
	tr := func(s string) string { return i18n.TextL(locale, s) }
	caps := Set{}
	missing := map[Cap]string{}
	notes := []string{}

	hasEnabledBot := false
	for _, bot := range ownerBots {
		if bot.IsBot() && bot.Enabled {
			hasEnabledBot = true
			break
		}
	}

	if target != nil {
		switch target.ChatType {
		case models.ChatTypePrivate:
			caps[TargetPrivate] = true
		case models.ChatTypeGroup, models.ChatTypeSupergroup:
			caps[TargetGroup] = true
		case models.ChatTypeChannel:
			caps[TargetChannel] = true
		}
	}

	if account.IsBot() {
		caps[RuntimeBotAPI] = true
		caps[ReadPrivate] = true
		caps[ReadGroup] = true
		caps[ReadChannel] = true

		if target == nil {
			caps[WriteMessage] = true
			caps[WriteMedia] = true
			caps[WriteForward] = true
			caps[RelayDirectMedia] = true
			if hasEnabledBot {
				caps[RelayViaBotText] = true
			}
		} else {
			perms := target.Permissions()
			switch {
			case target.IsPrivate():
				caps[WriteMessage] = true
				caps[WriteMedia] = true
				caps[WriteForward] = true
				caps[RelayDirectMedia] = true
			case target.IsChannel():
				if target.IsAdmin() && perms.CanPostMessages {
					caps[WriteMessage] = true
					caps[WriteMedia] = true
					caps[WriteForward] = true
					caps[RelayDirectMedia] = true
				} else {
					reason := tr("Promote the bot to channel administrator with Post Messages permission.")
					missing[WriteMessage] = reason
					missing[WriteMedia] = reason
					missing[WriteForward] = reason
					missing[RelayDirectMedia] = reason
				}
				if target.IsAdmin() && perms.CanDeleteMessages {
					caps[WriteDelete] = true
				} else {
					missing[WriteDelete] = tr("Grant the bot Delete Messages permission in this channel.")
				}
				if target.IsAdmin() && perms.CanPinMessages {
					caps[WritePin] = true
				}
			case target.IsGroup():
				if !target.IsActiveMembership() {
					reason := tr("The bot is no longer an active member of this group.")
					missing[WriteMessage] = reason
					missing[WriteMedia] = reason
					missing[WriteForward] = reason
					missing[RelayDirectMedia] = reason
					missing[WriteDelete] = reason
				} else {
					if target.IsAdmin() || perms.CanSendMessages {
						caps[WriteMessage] = true
						caps[WriteForward] = true
					} else {
						missing[WriteMessage] = tr("Allow the bot to send messages in this group.")
						missing[WriteForward] = tr("Allow the bot to send messages in this group.")
					}
					if target.IsAdmin() || perms.CanSendMedia {
						caps[WriteMedia] = true
						caps[RelayDirectMedia] = true
					} else {
						missing[WriteMedia] = tr("Allow the bot to send media in this group.")
						missing[RelayDirectMedia] = tr("Allow the bot to send media in this group.")
					}
					if target.IsAdmin() && perms.CanDeleteMessages {
						caps[WriteDelete] = true
					} else {
						missing[WriteDelete] = tr("Promote the bot to group administrator with Delete Messages permission.")
					}
					if target.IsAdmin() && perms.CanRestrictMembers {
						caps[WriteRestrict] = true
					} else {
						missing[WriteRestrict] = tr("Promote the bot to group administrator with Ban Users permission.")
					}
					if target.IsAdmin() && perms.CanPinMessages {
						caps[WritePin] = true
					}
					if !target.IsAdmin() && !account.Meta().CanReadAllGroupMessages {
						notes = append(notes, tr("Bot Group Privacy is enabled; non-admin bots only receive commands, replies to the bot, and service messages."))
					}
				}
			}

			if hasEnabledBot {
				caps[RelayViaBotText] = true
			} else {
				missing[RelayViaBotText] = tr("Enable at least one Bot account to relay messages via Bot.")
			}
		}
	} else if account.IsPersonal() {
		caps[RuntimeMTProto] = true
		caps[ReadPrivate] = true
		caps[ReadGroup] = true
		caps[ReadChannel] = true
		caps[ReadHistory] = true

		if !account.WriteEnabled {
			reason := tr("Personal account is in Read-only Safe Mode. Enable active sending in Settings, or relay through a Bot.")
			missing[WriteMessage] = reason
			missing[WriteMedia] = reason
			missing[WriteForward] = reason
			missing[WriteDelete] = reason
			missing[WriteRestrict] = reason
			missing[RelayDirectMedia] = reason
		} else {
			if target == nil || target.IsPrivate() {
				caps[WriteMessage] = true
				caps[WriteMedia] = true
				caps[WriteForward] = true
				caps[RelayDirectMedia] = true
			} else {
				perms := target.Permissions()
				if target.IsChannel() {
					if target.IsAdmin() && perms.CanPostMessages {
						caps[WriteMessage] = true
						caps[WriteMedia] = true
						caps[WriteForward] = true
						caps[RelayDirectMedia] = true
					} else {
						reason := tr("This personal account cannot post to this channel.")
						missing[WriteMessage] = reason
						missing[WriteMedia] = reason
						missing[WriteForward] = reason
						missing[RelayDirectMedia] = reason
					}
				} else if target.IsGroup() && target.IsActiveMembership() {
					if target.IsAdmin() || perms.CanSendMessages {
						caps[WriteMessage] = true
						caps[WriteForward] = true
					}
					if target.IsAdmin() || perms.CanSendMedia {
						caps[WriteMedia] = true
						caps[RelayDirectMedia] = true
					}
				}
				if target.IsAdmin() && perms.CanDeleteMessages {
					caps[WriteDelete] = true
				} else {
					missing[WriteDelete] = tr("Administrator permission to delete messages is required.")
				}
				if target.IsAdmin() && perms.CanRestrictMembers {
					caps[WriteRestrict] = true
				} else {
					missing[WriteRestrict] = tr("Administrator permission to restrict members is required.")
				}
			}
		}

		if hasEnabledBot {
			caps[RelayViaBotText] = true
			switch {
			case mediaBridgeMaxMB <= 0:
				missing[RelayReuploadMedia] = tr("Media bridge re-upload is disabled by server configuration (MEDIA_BRIDGE_MAX_MB=0).")
			case target != nil && target.Permissions().HasProtectedContent:
				missing[RelayReuploadMedia] = tr("Source chat has protected content enabled; media download and re-upload are forbidden.")
			default:
				caps[RelayReuploadMedia] = true
			}
		} else {
			reason := tr("Enable at least one Bot account to relay messages via Bot.")
			missing[RelayViaBotText] = reason
			missing[RelayReuploadMedia] = reason
		}
	}

	return Context{
		Locale:           locale,
		Account:          account,
		Target:           target,
		OwnerBots:        ownerBots,
		OwnerTargets:     ownerTargets,
		MediaBridgeMaxMB: mediaBridgeMaxMB,
		Caps:             caps,
		MissingReasons:   missing,
		Notes:            notes,
	}
}

// LoadContext loads the owner's bots and managed targets and resolves capabilities.
func LoadContext(ctx context.Context, account models.Account, target *models.AccountTarget) (Context, error) {
	ownerAccounts, err := model.Query[models.Account]().
		WhereEq("owner_user_id", account.OwnerUserID).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return Context{}, err
	}

	ownerBots := make([]models.Account, 0, len(ownerAccounts))
	accountIDs := make([]int64, 0, len(ownerAccounts))
	for _, acc := range ownerAccounts {
		accountIDs = append(accountIDs, acc.ID)
		if acc.IsBot() {
			ownerBots = append(ownerBots, acc)
		}
	}

	var ownerTargets []models.AccountTarget
	if len(accountIDs) > 0 {
		ownerTargets, err = model.Query[models.AccountTarget]().
			WhereIn("account_id", accountIDs).
			OrderBy("id").
			Get(ctx)
		if err != nil {
			return Context{}, err
		}
	}

	maxMB := services.DefaultMediaBridgeMaxMB
	if svc := services.From(ctx); svc != nil {
		maxMB = svc.MediaBridgeMaxMB
	}

	return ResolveForLocale(i18n.From(ctx), account, target, ownerBots, ownerTargets, maxMB), nil
}
