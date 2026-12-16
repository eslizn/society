package mtproto

import (
	"fmt"
	"strings"

	"github.com/gotd/td/tg"

	"app/models"
	"app/modules"
)

const (
	EventKindMessage      = "message"
	EventKindChannelPost  = "channel_post"
	EventKindMemberJoined = "member_joined"
)

// IncomingEvent is a normalized inbound MTProto event handed off to actions.
type IncomingEvent struct {
	Kind                string
	AccountID           int64
	ChatID              int64
	ChatType            string
	MessageID           int64
	SenderID            int64
	SenderName          string
	Text                string
	Caption             string
	MediaKind           string
	HasProtectedContent bool
	SourceChatID        *int64
	SourceUsername      *string
	SourceMessageID     *int64
	JoinedNames         []string
}

// DownloadableMedia describes a Telegram media object ready to be streamed by
// gotd's downloader inside the bounded media bridge.
type DownloadableMedia struct {
	Location  tg.InputFileLocationClass
	MediaKind string
	Filename  string
	Size      int64
	Protected bool
}

// EventFromMessage converts a gotd *tg.Message into a normalized IncomingEvent.
func EventFromMessage(account *models.Account, msg *tg.Message, entities tg.Entities) (IncomingEvent, bool) {
	if account == nil || msg == nil {
		return IncomingEvent{}, false
	}

	chatID, chatType, ok := resolveMessagePeer(msg.PeerID, entities)
	if !ok {
		return IncomingEvent{}, false
	}

	kind := EventKindMessage
	if chatType == models.ChatTypeChannel {
		kind = EventKindChannelPost
	}

	var senderID int64
	var senderName string
	if from, hasFrom := msg.GetFromID(); hasFrom {
		if userPeer, ok := from.(*tg.PeerUser); ok {
			senderID = userPeer.UserID
			if u, exists := entities.Users[userPeer.UserID]; exists {
				senderName = strings.TrimSpace(strings.TrimSpace(u.FirstName) + " " + strings.TrimSpace(u.LastName))
				if senderName == "" {
					senderName = u.Username
				}
			}
		}
	} else if chatType == models.ChatTypePrivate && !msg.Out {
		senderID = chatID
	}

	mediaKind := detectMediaKind(msg.Media)
	text := ""
	caption := ""
	if mediaKind != "" {
		caption = msg.Message
	} else {
		text = msg.Message
	}

	evt := IncomingEvent{
		Kind:                kind,
		AccountID:           account.ID,
		ChatID:              chatID,
		ChatType:            chatType,
		MessageID:           int64(msg.ID),
		SenderID:            senderID,
		SenderName:          senderName,
		Text:                text,
		Caption:             caption,
		MediaKind:           mediaKind,
		HasProtectedContent: msg.Noforwards,
	}

	if fwd, hasFwd := msg.GetFwdFrom(); hasFwd {
		if fwd.ChannelPost > 0 {
			evt.SourceMessageID = new(int64(fwd.ChannelPost))
		}
		if fwdPeer, ok := fwd.GetFromID(); ok {
			if chPeer, ok := fwdPeer.(*tg.PeerChannel); ok {
				evt.SourceChatID = new(BotAPIChannelID(chPeer.ChannelID))
				if ch, exists := entities.Channels[chPeer.ChannelID]; exists && ch.Username != "" {
					evt.SourceUsername = new(ch.Username)
				}
			}
		}
	}

	return evt, true
}

// EventFromServiceMessage maps Telegram group join service messages to
// IncomingEvent for Chat Guard welcome messages.
func EventFromServiceMessage(account *models.Account, msg *tg.MessageService, entities tg.Entities) (IncomingEvent, bool) {
	if account == nil || msg == nil {
		return IncomingEvent{}, false
	}

	chatID, chatType, ok := resolveMessagePeer(msg.PeerID, entities)
	if !ok || (chatType != models.ChatTypeGroup && chatType != models.ChatTypeSupergroup) {
		return IncomingEvent{}, false
	}

	var names []string
	switch action := msg.Action.(type) {
	case *tg.MessageActionChatAddUser:
		for _, uid := range action.Users {
			if uid == account.TelegramID {
				continue
			}
			names = append(names, userDisplayName(uid, entities))
		}
	case *tg.MessageActionChatJoinedByLink:
		if from, ok := msg.GetFromID(); ok {
			if up, ok := from.(*tg.PeerUser); ok && up.UserID != account.TelegramID {
				names = append(names, userDisplayName(up.UserID, entities))
			}
		}
	default:
		return IncomingEvent{}, false
	}

	if len(names) == 0 {
		return IncomingEvent{}, false
	}

	return IncomingEvent{
		Kind:        EventKindMemberJoined,
		AccountID:   account.ID,
		ChatID:      chatID,
		ChatType:    chatType,
		MessageID:   int64(msg.ID),
		JoinedNames: names,
	}, true
}

// ExtractDownloadableMedia inspects a gotd *tg.Message and extracts its
// download location, media kind, filename, and byte size (when advertised).
func ExtractDownloadableMedia(msg *tg.Message) (DownloadableMedia, bool) {
	if msg == nil || msg.Media == nil {
		return DownloadableMedia{}, false
	}

	switch media := msg.Media.(type) {
	case *tg.MessageMediaPhoto:
		rawPhoto, ok := media.GetPhoto()
		if !ok {
			return DownloadableMedia{}, false
		}
		photo, ok := rawPhoto.(*tg.Photo)
		if !ok {
			return DownloadableMedia{}, false
		}
		thumbType, size := largestPhotoSize(photo.Sizes)
		if thumbType == "" {
			return DownloadableMedia{}, false
		}

		return DownloadableMedia{
			Location: &tg.InputPhotoFileLocation{
				ID:            photo.ID,
				AccessHash:    photo.AccessHash,
				FileReference: photo.FileReference,
				ThumbSize:     thumbType,
			},
			MediaKind: modules.KindPhoto,
			Filename:  fmt.Sprintf("photo_%d.jpg", photo.ID),
			Size:      size,
			Protected: msg.Noforwards,
		}, true

	case *tg.MessageMediaDocument:
		rawDoc, ok := media.GetDocument()
		if !ok {
			return DownloadableMedia{}, false
		}
		doc, ok := rawDoc.(*tg.Document)
		if !ok {
			return DownloadableMedia{}, false
		}
		kind, filename := classifyDocument(doc)

		return DownloadableMedia{
			Location: &tg.InputDocumentFileLocation{
				ID:            doc.ID,
				AccessHash:    doc.AccessHash,
				FileReference: doc.FileReference,
			},
			MediaKind: kind,
			Filename:  filename,
			Size:      doc.Size,
			Protected: msg.Noforwards,
		}, true

	default:
		return DownloadableMedia{}, false
	}
}

func resolveMessagePeer(peer tg.PeerClass, entities tg.Entities) (int64, string, bool) {
	switch p := peer.(type) {
	case *tg.PeerChannel:
		chatType := models.ChatTypeChannel
		if ch, exists := entities.Channels[p.ChannelID]; exists && ch.Megagroup {
			chatType = models.ChatTypeSupergroup
		}

		return BotAPIChannelID(p.ChannelID), chatType, true
	case *tg.PeerChat:
		return -p.ChatID, models.ChatTypeGroup, true
	case *tg.PeerUser:
		return p.UserID, models.ChatTypePrivate, true
	default:
		return 0, "", false
	}
}

func detectMediaKind(media tg.MessageMediaClass) string {
	switch typed := media.(type) {
	case *tg.MessageMediaPhoto:
		return modules.KindPhoto
	case *tg.MessageMediaDocument:
		if rawDoc, ok := typed.GetDocument(); ok {
			if doc, ok := rawDoc.(*tg.Document); ok {
				kind, _ := classifyDocument(doc)
				return kind
			}
		}

		return modules.KindDocument
	default:
		return ""
	}
}

func classifyDocument(doc *tg.Document) (kind string, filename string) {
	kind = modules.KindDocument
	for _, attr := range doc.Attributes {
		switch a := attr.(type) {
		case *tg.DocumentAttributeFilename:
			if strings.TrimSpace(a.FileName) != "" {
				filename = strings.TrimSpace(a.FileName)
			}
		case *tg.DocumentAttributeVideo:
			kind = modules.KindVideo
		case *tg.DocumentAttributeAudio:
			if !a.Voice {
				kind = modules.KindAudio
			}
		}
	}
	if filename == "" {
		switch kind {
		case modules.KindVideo:
			filename = fmt.Sprintf("video_%d.mp4", doc.ID)
		case modules.KindAudio:
			filename = fmt.Sprintf("audio_%d.mp3", doc.ID)
		default:
			filename = fmt.Sprintf("file_%d.bin", doc.ID)
		}
	}

	return kind, filename
}

func largestPhotoSize(sizes []tg.PhotoSizeClass) (string, int64) {
	bestType := ""
	var bestSize int64 = -1

	for _, raw := range sizes {
		switch s := raw.(type) {
		case *tg.PhotoSize:
			if int64(s.Size) > bestSize {
				bestSize = int64(s.Size)
				bestType = s.Type
			}
		case *tg.PhotoSizeProgressive:
			var maxBytes int64
			for _, v := range s.Sizes {
				if int64(v) > maxBytes {
					maxBytes = int64(v)
				}
			}
			if maxBytes > bestSize {
				bestSize = maxBytes
				bestType = s.Type
			}
		}
	}

	return bestType, max(bestSize, 0)
}

func userDisplayName(uid int64, entities tg.Entities) string {
	if u, ok := entities.Users[uid]; ok {
		name := strings.TrimSpace(strings.TrimSpace(u.FirstName) + " " + strings.TrimSpace(u.LastName))
		if name != "" {
			return name
		}
		if u.Username != "" {
			return "@" + u.Username
		}
	}

	return fmt.Sprintf("User %d", uid)
}
