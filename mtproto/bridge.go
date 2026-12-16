package mtproto

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"go.laravel.com/model"

	"app/models"
	"app/telegram"
)

var (
	ErrMediaBridgeDisabled = errors.New("media re-upload bridge is disabled (MEDIA_BRIDGE_MAX_MB=0)")
	ErrProtectedContent    = errors.New("source chat or message has protected content (noforwards)")
	ErrMediaTooLarge       = errors.New("media exceeds server MEDIA_BRIDGE_MAX_MB limit")
	ErrMediaMissing        = errors.New("source message has no downloadable media")
)

// FetchedMedia holds metadata about a streamed source attachment.
type FetchedMedia struct {
	MediaKind string
	Filename  string
	Size      int64
}

// MediaFetcher downloads one bounded attachment from an active MTProto session
// into dst, rejecting protected content and sizes above maxBytes.
type MediaFetcher interface {
	FetchMedia(ctx context.Context, sourceTarget *models.AccountTarget, messageID int64, maxBytes int64, dst io.Writer) (FetchedMedia, error)
}

// PersonalWriter sends or deletes messages directly through an active MTProto
// session when account.WriteEnabled == true.
type PersonalWriter interface {
	SendText(ctx context.Context, dest *models.AccountTarget, text string, replyToID int64, silent bool) (int64, error)
	ForwardMessage(ctx context.Context, source, dest *models.AccountTarget, messageID int64, dropAuthor, silent bool) (int64, error)
	DeleteMessage(ctx context.Context, target *models.AccountTarget, messageID int64) error
}

// Bridge enforces single-concurrency bounded streaming media transfer
// (Personal MTProto read -> temp file deleted immediately -> Bot API upload).
type Bridge struct {
	sem chan struct{}
}

func NewBridge() *Bridge {
	return &Bridge{sem: make(chan struct{}, 1)}
}

// ExecuteReuploadMedia streams a single attachment within maxMB from the source
// MTProto account into an ephemeral temp file (always removed via defer) and
// uploads it through the executor Bot's Bot API.
func (b *Bridge) ExecuteReuploadMedia(
	ctx context.Context,
	tgClient *telegram.Client,
	maxMB int,
	fetcher MediaFetcher,
	botToken string,
	destChatID int64,
	sourceTarget *models.AccountTarget,
	messageID int64,
	caption string,
	silent bool,
) (int64, error) {
	if maxMB <= 0 {
		return 0, ErrMediaBridgeDisabled
	}
	if sourceTarget == nil {
		return 0, ErrMediaMissing
	}
	if sourceTarget.Permissions().HasProtectedContent {
		return 0, ErrProtectedContent
	}

	select {
	case b.sem <- struct{}{}:
		defer func() { <-b.sem }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}

	maxBytes := int64(maxMB) * 1024 * 1024

	tmp, err := os.CreateTemp("", "tg-bridge-*")
	if err != nil {
		return 0, fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	defer tmp.Close()

	lw := &boundedWriter{w: tmp, limit: maxBytes}
	fetched, err := fetcher.FetchMedia(ctx, sourceTarget, messageID, maxBytes, lw)
	if err != nil {
		return 0, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("rewind temp file: %w", err)
	}

	return tgClient.SendMediaStream(ctx, botToken, destChatID, fetched.MediaKind, fetched.Filename, tmp, caption, silent)
}

type boundedWriter struct {
	w       io.Writer
	limit   int64
	written int64
}

func (b *boundedWriter) Write(p []byte) (int, error) {
	if b.written+int64(len(p)) > b.limit {
		return 0, ErrMediaTooLarge
	}
	n, err := b.w.Write(p)
	b.written += int64(n)

	return n, err
}

// GotdMediaFetcher implements MediaFetcher using a live gotd *tg.Client.
type GotdMediaFetcher struct {
	api *tg.Client
	dl  *downloader.Downloader
}

func NewGotdMediaFetcher(api *tg.Client) *GotdMediaFetcher {
	return &GotdMediaFetcher{
		api: api,
		dl:  downloader.NewDownloader(),
	}
}

func (f *GotdMediaFetcher) FetchMedia(
	ctx context.Context,
	sourceTarget *models.AccountTarget,
	messageID int64,
	maxBytes int64,
	dst io.Writer,
) (FetchedMedia, error) {
	msg, err := fetchMTProtoMessage(ctx, f.api, sourceTarget, messageID)
	if err != nil {
		return FetchedMedia{}, err
	}
	if msg.Noforwards {
		return FetchedMedia{}, ErrProtectedContent
	}

	media, ok := ExtractDownloadableMedia(msg)
	if !ok {
		return FetchedMedia{}, ErrMediaMissing
	}
	if media.Protected {
		return FetchedMedia{}, ErrProtectedContent
	}
	if media.Size > 0 && media.Size > maxBytes {
		return FetchedMedia{}, ErrMediaTooLarge
	}

	if _, err := f.dl.Download(f.api, media.Location).Stream(ctx, dst); err != nil {
		return FetchedMedia{}, err
	}

	return FetchedMedia{
		MediaKind: media.MediaKind,
		Filename:  media.Filename,
		Size:      media.Size,
	}, nil
}

func fetchMTProtoMessage(ctx context.Context, api *tg.Client, target *models.AccountTarget, messageID int64) (*tg.Message, error) {
	if target == nil || messageID <= 0 {
		return nil, ErrMediaMissing
	}

	var resp tg.MessagesMessagesClass
	var err error
	if rawChanID, isChan := RawChannelID(target.TelegramChatID); isChan {
		if target.AccessHash == nil {
			return nil, errors.New("missing channel access_hash for MTProto fetch")
		}
		resp, err = api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
			Channel: &tg.InputChannel{ChannelID: rawChanID, AccessHash: *target.AccessHash},
			ID:      []tg.InputMessageClass{&tg.InputMessageID{ID: int(messageID)}},
		})
	} else {
		resp, err = api.MessagesGetMessages(ctx, []tg.InputMessageClass{&tg.InputMessageID{ID: int(messageID)}})
	}
	if err != nil {
		return nil, err
	}

	var msgs []tg.MessageClass
	switch r := resp.(type) {
	case *tg.MessagesMessages:
		msgs = r.Messages
	case *tg.MessagesMessagesSlice:
		msgs = r.Messages
	case *tg.MessagesChannelMessages:
		msgs = r.Messages
	}

	for _, raw := range msgs {
		if msg, ok := raw.(*tg.Message); ok && int64(msg.ID) == messageID {
			return msg, nil
		}
	}

	return nil, ErrMediaMissing
}

// GotdPersonalWriter implements PersonalWriter on top of a live gotd *tg.Client.
type GotdPersonalWriter struct {
	api *tg.Client
}

func NewGotdPersonalWriter(api *tg.Client) *GotdPersonalWriter {
	return &GotdPersonalWriter{api: api}
}

func inputPeerForTarget(target *models.AccountTarget) (tg.InputPeerClass, error) {
	if target == nil {
		return nil, errors.New("target is required")
	}
	if rawChanID, isChan := RawChannelID(target.TelegramChatID); isChan {
		if target.AccessHash == nil {
			return nil, errors.New("missing channel access_hash")
		}

		return &tg.InputPeerChannel{ChannelID: rawChanID, AccessHash: *target.AccessHash}, nil
	}
	if target.TelegramChatID < 0 {
		return &tg.InputPeerChat{ChatID: -target.TelegramChatID}, nil
	}
	if target.AccessHash == nil {
		return nil, errors.New("missing user access_hash")
	}

	return &tg.InputPeerUser{UserID: target.TelegramChatID, AccessHash: *target.AccessHash}, nil
}

func randomInt64() int64 {
	var b [8]byte
	_, _ = rand.Read(b[:])

	return int64(binary.LittleEndian.Uint64(b[:]))
}

func (w *GotdPersonalWriter) SendText(ctx context.Context, dest *models.AccountTarget, text string, replyToID int64, silent bool) (int64, error) {
	peer, err := inputPeerForTarget(dest)
	if err != nil {
		return 0, err
	}

	req := &tg.MessagesSendMessageRequest{
		Peer:     peer,
		Message:  text,
		RandomID: randomInt64(),
		Silent:   silent,
	}
	if replyToID > 0 {
		req.ReplyTo = &tg.InputReplyToMessage{ReplyToMsgID: int(replyToID)}
	}

	updates, err := w.api.MessagesSendMessage(ctx, req)
	if err != nil {
		return 0, err
	}

	return extractSentMessageID(updates), nil
}

func (w *GotdPersonalWriter) ForwardMessage(ctx context.Context, source, dest *models.AccountTarget, messageID int64, dropAuthor, silent bool) (int64, error) {
	fromPeer, err := inputPeerForTarget(source)
	if err != nil {
		return 0, err
	}
	toPeer, err := inputPeerForTarget(dest)
	if err != nil {
		return 0, err
	}

	updates, err := w.api.MessagesForwardMessages(ctx, &tg.MessagesForwardMessagesRequest{
		FromPeer:   fromPeer,
		ToPeer:     toPeer,
		ID:         []int{int(messageID)},
		RandomID:   []int64{randomInt64()},
		DropAuthor: dropAuthor,
		Silent:     silent,
	})
	if err != nil {
		return 0, err
	}

	return extractSentMessageID(updates), nil
}

func (w *GotdPersonalWriter) DeleteMessage(ctx context.Context, target *models.AccountTarget, messageID int64) error {
	if target == nil {
		return errors.New("target is required")
	}
	if rawChanID, isChan := RawChannelID(target.TelegramChatID); isChan {
		if target.AccessHash == nil {
			return errors.New("missing channel access_hash")
		}
		_, err := w.api.ChannelsDeleteMessages(ctx, &tg.ChannelsDeleteMessagesRequest{
			Channel: &tg.InputChannel{ChannelID: rawChanID, AccessHash: *target.AccessHash},
			ID:      []int{int(messageID)},
		})

		return err
	}

	_, err := w.api.MessagesDeleteMessages(ctx, &tg.MessagesDeleteMessagesRequest{
		Revoke: true,
		ID:     []int{int(messageID)},
	})

	return err
}

func extractSentMessageID(updates tg.UpdatesClass) int64 {
	switch u := updates.(type) {
	case *tg.UpdateShortSentMessage:
		return int64(u.ID)
	case *tg.Updates:
		for _, upd := range u.Updates {
			if id := sentIDFromUpdate(upd); id > 0 {
				return id
			}
		}
	case *tg.UpdatesCombined:
		for _, upd := range u.Updates {
			if id := sentIDFromUpdate(upd); id > 0 {
				return id
			}
		}
	}

	return 0
}

func sentIDFromUpdate(upd tg.UpdateClass) int64 {
	switch typed := upd.(type) {
	case *tg.UpdateMessageID:
		return int64(typed.ID)
	case *tg.UpdateNewMessage:
		if m, ok := typed.Message.(*tg.Message); ok {
			return int64(m.ID)
		}
	case *tg.UpdateNewChannelMessage:
		if m, ok := typed.Message.(*tg.Message); ok {
			return int64(m.ID)
		}
	}

	return 0
}

// FloodWaitDuration extracts a Telegram FloodWait retry duration from an
// MTProto RPC error, if present.
func FloodWaitDuration(err error) (time.Duration, bool) {
	if d, ok := tgerr.AsFloodWait(err); ok {
		if d < time.Second {
			d = time.Second
		}

		return d, true
	}

	return 0, false
}

// IsExplicitRPCError reports whether err is a definitive Telegram MTProto RPC
// error (as opposed to a dropped network connection whose outcome is unknown).
func IsExplicitRPCError(err error) bool {
	_, ok := tgerr.As(err)

	return ok
}

// LookupTargetByChat loads an AccountTarget by (accountID, telegramChatID).
func LookupTargetByChat(ctx context.Context, accountID, chatID int64) (*models.AccountTarget, error) {
	rows, err := model.Query[models.AccountTarget]().
		WhereEq("account_id", accountID).
		WhereEq("telegram_chat_id", chatID).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}

	return &rows[0], nil
}
