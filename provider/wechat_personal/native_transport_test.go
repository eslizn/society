package wechatpersonal

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/provider/wechat_personal/internal/client"
	"github.com/eslizn/society/provider/wechat_personal/internal/driver"
	"github.com/eslizn/society/provider/wechat_personal/internal/model"
	"github.com/eslizn/society/provider/wechat_personal/internal/state/msgxml"
	"github.com/eslizn/society/provider/wechat_personal/internal/storage/credential"
	"github.com/eslizn/society/testing/societytest"
)

type fakeLoginAttempt struct {
	mu       sync.Mutex
	qrPNG    []byte
	statuses []driver.LoginStatus
	idx      int
	session  driver.AccountSession
	closed   bool
}

func (a *fakeLoginAttempt) Challenge() driver.LoginChallenge {
	return driver.LoginChallenge{QRCode: a.qrPNG, ExpiresAt: time.Now().Add(2 * time.Minute)}
}

func (a *fakeLoginAttempt) Poll(context.Context) (driver.LoginStatus, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.statuses) == 0 {
		return driver.LoginPending, nil
	}
	st := a.statuses[a.idx]
	if a.idx < len(a.statuses)-1 {
		a.idx++
	}
	return st, nil
}

func (a *fakeLoginAttempt) Complete(context.Context) (driver.AccountSession, error) {
	return a.session, nil
}

func (a *fakeLoginAttempt) Close() {
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
}

type fakeLoginService struct {
	mu       sync.Mutex
	attempts []*fakeLoginAttempt
	starts   int
}

func (s *fakeLoginService) Start(context.Context, string) (driver.LoginAttempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.starts
	s.starts++
	if idx >= len(s.attempts) {
		idx = len(s.attempts) - 1
	}
	return s.attempts[idx], nil
}

type fakeNativeSession struct {
	mu sync.Mutex

	ownUsername string
	syncCursor  driver.SyncCursor
	syncBatches []driver.SyncBatch
	syncIdx     int
	pushCh      chan driver.PushNotification

	seq        int
	contacts   map[string]driver.SyncContact
	rooms      map[string]driver.RoomRoster
	details    map[string]driver.GroupDetail
	labels     []driver.ContactLabel
	nextLblID  uint32
	userLabels map[string][]uint32
	tickets    map[string]bool

	sentTexts    []string
	sentSources  []string
	sentImages   int
	sentVideos   int
	sentVoices   []uint32
	sentFiles    int
	sentApps     []string
	sentCards    []string
	sentLocs     []driver.LocationInput
	forwardedXML []string
	recalled     []driver.RecallRequest
	acceptedReq  []string
	addedFriends []string
	searched     []string
	aliases      map[string]string
	roomQR       driver.RoomQRCodeResult
	loggedOut    bool
	closed       bool
}

var (
	_ driver.AccountSession   = (*fakeNativeSession)(nil)
	_ driver.PushSession      = (*fakeNativeSession)(nil)
	_ driver.InventorySession = (*fakeNativeSession)(nil)
	_ driver.MediaSession     = (*fakeNativeSession)(nil)
	_ driver.ExtendedSession  = (*fakeNativeSession)(nil)
)

func newFakeNativeSession() *fakeNativeSession {
	qrPNG, _ := qrcode.Encode("https://weixin.qq.com/g/fake-room-qr", qrcode.Medium, 256)
	return &fakeNativeSession{
		ownUsername: "wxid_self",
		pushCh:      make(chan driver.PushNotification, 8),
		contacts: map[string]driver.SyncContact{
			"wxid_self":  {Username: "wxid_self", Nickname: "SelfBot", Alias: "self_alias", SmallAvatarURL: "https://cdn.example/self.jpg", BitMask: 1, BitVal: 1},
			"wxid_alice": {Username: "wxid_alice", Nickname: "Alice", SmallAvatarURL: "https://cdn.example/alice.jpg", BitMask: 1, BitVal: 1},
			"wxid_bob":   {Username: "wxid_bob", Nickname: "Bob", BitMask: 1, BitVal: 1},
		},
		rooms: map[string]driver.RoomRoster{
			"123456@chatroom": {
				RoomID:           "123456@chatroom",
				Owner:            "wxid_self",
				AdminIDs:         []string{"wxid_alice"},
				HasAdminIDs:      true,
				FullMemberIDs:    []string{"wxid_self", "wxid_alice"},
				HasFullMemberIDs: true,
				Members: []driver.RoomMemberInfo{
					{Username: "wxid_self", Nickname: "SelfBot"},
					{Username: "wxid_alice", Nickname: "Alice", RoomDisplayName: "Ali"},
				},
			},
		},
		details: map[string]driver.GroupDetail{
			"123456@chatroom": {GroupID: "123456@chatroom", Announcement: "Welcome", Editor: "wxid_self", PublishedAt: 1700000000},
		},
		labels:     []driver.ContactLabel{{ID: 1, Name: "Friends"}},
		nextLblID:  2,
		userLabels: map[string][]uint32{"wxid_alice": {1}},
		tickets:    map[string]bool{},
		aliases:    map[string]string{},
		roomQR:     driver.RoomQRCodeResult{Image: qrPNG},
	}
}

func (s *fakeNativeSession) nextSvrID() *string {
	s.seq++
	v := "90000" + string(rune('0'+s.seq%10))
	if s.seq >= 10 {
		v = "900" + intToStr(s.seq)
	}
	return &v
}

func intToStr(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func (s *fakeNativeSession) OwnUsername() string { return s.ownUsername }

func (s *fakeNativeSession) SendText(_ context.Context, _, content string, opts driver.SendOptions) (driver.SendReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sentTexts = append(s.sentTexts, content)
	s.sentSources = append(s.sentSources, opts.Source)
	return driver.SendReceipt{Accepted: true, ServerMessageID: s.nextSvrID(), ReturnedDestinationMatches: true, ReturnedClientIDMatches: true}, nil
}

func (s *fakeNativeSession) SendApp(_ context.Context, _, content string, _ driver.SendOptions) (driver.AppSendReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sentApps = append(s.sentApps, content)
	return driver.AppSendReceipt{Accepted: true, ServerMessageID: s.nextSvrID(), ClientIDMatches: true}, nil
}

func (s *fakeNativeSession) SendFile(_ context.Context, _, fileName string, _ []byte, _ driver.SendOptions) (driver.FileSendReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sentFiles++
	xmlBody := `<appmsg appid="" sdkver="0"><title>` + fileName + `</title><type>6</type><appattach><cdnattachurl>fake-url</cdnattachurl></appattach></appmsg>`
	return driver.FileSendReceipt{AppSendReceipt: driver.AppSendReceipt{Accepted: true, ServerMessageID: s.nextSvrID(), ClientIDMatches: true}, Content: xmlBody}, nil
}

func (s *fakeNativeSession) SendImage(_ context.Context, _, _ string, _ []byte, _ driver.SendOptions) (driver.ImageSendReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sentImages++
	xmlBody := `<msg><img aeskey="0123456789abcdef0123456789abcdef" cdnmidimgurl="fake-img"/></msg>`
	return driver.ImageSendReceipt{AppSendReceipt: driver.AppSendReceipt{Accepted: true, ServerMessageID: s.nextSvrID(), ClientIDMatches: true}, Content: xmlBody}, nil
}

func (s *fakeNativeSession) Recall(_ context.Context, req driver.RecallRequest) (driver.RecallReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recalled = append(s.recalled, req)
	return driver.RecallReceipt{Accepted: true}, nil
}

func (s *fakeNativeSession) CreateRoom(_ context.Context, members []string, name string) (driver.RoomMutationReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rid := "999999@chatroom"
	s.rooms[rid] = driver.RoomRoster{RoomID: rid, Owner: s.ownUsername, FullMemberIDs: append(append([]string(nil), members...), s.ownUsername), HasFullMemberIDs: true}
	s.contacts[rid] = driver.SyncContact{Username: rid, Nickname: name, ChatRoomOwner: s.ownUsername}
	return driver.RoomMutationReceipt{Accepted: true, RoomID: rid}, nil
}

func (s *fakeNativeSession) AddRoomMembers(_ context.Context, _ string, _ []string) (driver.RoomMutationReceipt, error) {
	return driver.RoomMutationReceipt{Accepted: true}, nil
}
func (s *fakeNativeSession) RemoveRoomMembers(_ context.Context, _ string, _ []string) (driver.RoomMutationReceipt, error) {
	return driver.RoomMutationReceipt{Accepted: true}, nil
}
func (s *fakeNativeSession) RenameRoom(_ context.Context, _, _ string) (driver.RoomMutationReceipt, error) {
	return driver.RoomMutationReceipt{Accepted: true}, nil
}
func (s *fakeNativeSession) LeaveRoom(_ context.Context, _ string) (driver.RoomMutationReceipt, error) {
	return driver.RoomMutationReceipt{Accepted: true}, nil
}
func (s *fakeNativeSession) ClearRoomAnnouncement(_ context.Context, roomID string) (driver.RoomMutationReceipt, error) {
	s.mu.Lock()
	s.details[roomID] = driver.GroupDetail{GroupID: roomID, Announcement: ""}
	s.mu.Unlock()
	return driver.RoomMutationReceipt{Accepted: true}, nil
}
func (s *fakeNativeSession) SearchFriend(_ context.Context, query string) (driver.FriendSearchResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.searched = append(s.searched, query)
	s.tickets[query] = true
	return driver.FriendSearchResult{Username: query}, nil
}
func (s *fakeNativeSession) AddFriend(_ context.Context, username, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.tickets[username] {
		return driver.ErrFriendSearchRequired
	}
	s.addedFriends = append(s.addedFriends, username)
	return nil
}
func (s *fakeNativeSession) AcceptFriend(_ context.Context, username, ticket string, _ uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acceptedReq = append(s.acceptedReq, username+":"+ticket)
	return nil
}
func (s *fakeNativeSession) SetContactAlias(_ context.Context, contactID, alias string) (driver.ContactMutationReceipt, error) {
	s.mu.Lock()
	s.aliases[contactID] = alias
	s.mu.Unlock()
	return driver.ContactMutationReceipt{Accepted: true}, nil
}
func (s *fakeNativeSession) Sync(_ context.Context, cursor driver.SyncCursor) (driver.SyncBatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.syncIdx >= len(s.syncBatches) {
		return driver.SyncBatch{Cursor: cursor}, nil
	}
	b := s.syncBatches[s.syncIdx]
	s.syncIdx++
	return b, nil
}
func (s *fakeNativeSession) LoadSyncCursor(context.Context) (driver.SyncCursor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append(driver.SyncCursor(nil), s.syncCursor...), nil
}
func (s *fakeNativeSession) SaveSyncCursor(_ context.Context, cursor driver.SyncCursor) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncCursor = append(driver.SyncCursor(nil), cursor...)
	return nil
}
func (s *fakeNativeSession) Logout(context.Context) error {
	s.mu.Lock()
	s.loggedOut = true
	s.mu.Unlock()
	return nil
}
func (s *fakeNativeSession) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return nil
}

func (s *fakeNativeSession) PollPush(ctx context.Context) (driver.PushNotification, bool, error) {
	select {
	case n := <-s.pushCh:
		return n, true, nil
	case <-ctx.Done():
		return driver.PushNotification{}, false, ctx.Err()
	}
}
func (s *fakeNativeSession) Keepalive(context.Context) error { return nil }

func (s *fakeNativeSession) InitContacts(_ context.Context, _, _ uint32) (driver.InitContactPage, error) {
	return driver.InitContactPage{
		ContactSequence: 1,
		RoomSequence:    1,
		Usernames:       []string{"wxid_self", "wxid_alice", "wxid_bob", "123456@chatroom"},
	}, nil
}
func (s *fakeNativeSession) LookupContacts(_ context.Context, usernames []string) ([]driver.SyncContact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []driver.SyncContact
	for _, u := range usernames {
		if c, ok := s.contacts[u]; ok {
			out = append(out, c)
		}
	}
	return out, nil
}
func (s *fakeNativeSession) LookupRoom(_ context.Context, roomID string, _ uint32) (driver.RoomRoster, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.rooms[roomID]; ok {
		return r, nil
	}
	return driver.RoomRoster{}, model.ErrNotCached
}
func (s *fakeNativeSession) GroupDetail(_ context.Context, roomID string) (driver.GroupDetail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.details[roomID]; ok {
		return d, nil
	}
	return driver.GroupDetail{GroupID: roomID}, nil
}
func (s *fakeNativeSession) FetchAvatar(_ context.Context, username, _ string) (driver.AvatarData, error) {
	return driver.AvatarData{Bytes: []byte("avatar:" + username), MediaType: "image/jpeg"}, nil
}

func (s *fakeNativeSession) DownloadImage(_ context.Context, _ string, q model.ImageQuality) (model.CachedBytes, error) {
	return model.CachedBytes{Bytes: []byte("img-q-" + intToStr(int(q))), MediaType: "image/jpeg"}, nil
}
func (s *fakeNativeSession) DownloadFile(_ context.Context, _ string) (model.CachedBytes, error) {
	return model.CachedBytes{Bytes: []byte("file-bytes"), MediaType: "application/octet-stream", FileName: "doc.pdf"}, nil
}
func (s *fakeNativeSession) DownloadVideo(_ context.Context, _ string) (model.CachedBytes, error) {
	return model.CachedBytes{Bytes: []byte("video-bytes"), MediaType: "video/mp4"}, nil
}
func (s *fakeNativeSession) DownloadVoice(_ context.Context, _, _ string) (model.CachedBytes, error) {
	return model.CachedBytes{Bytes: []byte("#!SILK_V3fake"), MediaType: "audio/silk"}, nil
}
func (s *fakeNativeSession) SendVideo(_ context.Context, _, _ string, _ []byte, _ driver.SendOptions) (driver.VideoSendReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sentVideos++
	return driver.VideoSendReceipt{AppSendReceipt: driver.AppSendReceipt{Accepted: true, ServerMessageID: s.nextSvrID(), ClientIDMatches: true}, Content: `<msg><videomsg/></msg>`}, nil
}
func (s *fakeNativeSession) SendVoice(_ context.Context, _ string, _ []byte, durMS uint32, _ driver.SendOptions) (driver.VoiceSendReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sentVoices = append(s.sentVoices, durMS)
	return driver.VoiceSendReceipt{AppSendReceipt: driver.AppSendReceipt{Accepted: true, ServerMessageID: s.nextSvrID(), ClientIDMatches: true}, Content: `<msg><voicemsg/></msg>`}, nil
}

func (s *fakeNativeSession) SetRoomAnnouncement(_ context.Context, roomID, text string) (driver.RoomMutationReceipt, error) {
	s.mu.Lock()
	s.details[roomID] = driver.GroupDetail{GroupID: roomID, Announcement: text}
	s.mu.Unlock()
	return driver.RoomMutationReceipt{Accepted: true}, nil
}
func (s *fakeNativeSession) RoomQRCode(_ context.Context, _ string) (driver.RoomQRCodeResult, error) {
	return s.roomQR, nil
}
func (s *fakeNativeSession) SendContactCard(_ context.Context, _, contactID string, _ driver.SendOptions) (driver.SendReceipt, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sentCards = append(s.sentCards, contactID)
	return driver.SendReceipt{Accepted: true, ServerMessageID: s.nextSvrID(), ReturnedDestinationMatches: true, ReturnedClientIDMatches: true}, `<msg username="` + contactID + `" nickname="Card"/>`, nil
}
func (s *fakeNativeSession) SendLocation(_ context.Context, _ string, loc driver.LocationInput, _ driver.SendOptions) (driver.SendReceipt, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sentLocs = append(s.sentLocs, loc)
	return driver.SendReceipt{Accepted: true, ServerMessageID: s.nextSvrID(), ReturnedDestinationMatches: true, ReturnedClientIDMatches: true}, `<msg><location x="31.2" y="121.4"/></msg>`, nil
}
func (s *fakeNativeSession) ForwardAppMessage(_ context.Context, _, rawXML string, _ driver.SendOptions) (driver.AppSendReceipt, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forwardedXML = append(s.forwardedXML, rawXML)
	return driver.AppSendReceipt{Accepted: true, ServerMessageID: s.nextSvrID(), ClientIDMatches: true}, rawXML, nil
}
func (s *fakeNativeSession) ListContactLabels(context.Context) ([]driver.ContactLabel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]driver.ContactLabel(nil), s.labels...), nil
}
func (s *fakeNativeSession) ContactLabelIDs(_ context.Context, contactID string) ([]uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uint32(nil), s.userLabels[contactID]...), nil
}
func (s *fakeNativeSession) AddContactLabel(_ context.Context, name string) (driver.ContactLabel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.labels {
		if l.Name == name {
			return driver.ContactLabel{}, errors.New("duplicate label")
		}
	}
	l := driver.ContactLabel{ID: s.nextLblID, Name: name}
	s.nextLblID++
	s.labels = append(s.labels, l)
	return l, nil
}
func (s *fakeNativeSession) DeleteContactLabel(_ context.Context, labelID uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, l := range s.labels {
		if l.ID == labelID {
			s.labels = append(s.labels[:i], s.labels[i+1:]...)
			return nil
		}
	}
	return model.ErrNotCached
}
func (s *fakeNativeSession) SetContactLabels(_ context.Context, contactID string, labelIDs []uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userLabels[contactID] = append([]uint32(nil), labelIDs...)
	return nil
}

type fakeVoiceTranscoder struct {
	calls int
}

func (v *fakeVoiceTranscoder) EncodeSILK(context.Context, string, []byte) ([]byte, uint32, error) {
	v.calls++
	return []byte("#!SILK_V3transcoded"), 3200, nil
}

func newStartedNativeDriver(t *testing.T, sess *fakeNativeSession, opts NativeTransportOptions) (*Driver, *NativeTransport) {
	t.Helper()
	if opts.SyncInterval == 0 {
		opts.SyncInterval = 50 * time.Millisecond
	}
	tr, err := NewNativeTransport(NativeTransportConfig{
		AccountID:              "wx-native-test",
		NativeTransportOptions: opts,
		initialSession:         sess,
		loginService:           &fakeLoginService{attempts: []*fakeLoginAttempt{{session: sess}}},
	})
	if err != nil {
		t.Fatalf("NewNativeTransport: %v", err)
	}
	f := NewFactory(WithTransportFactory(func(provider.AccountConfig) *NativeTransport { return tr }))
	drv := newDriver(provider.AccountConfig{
		AccountID:    "wx-native-test",
		ProviderType: ProviderType,
		Platform:     Platform,
	}, provider.HostServices{}, tr, f.Descriptor())
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Driver.Start: %v", err)
	}
	t.Cleanup(func() { _ = drv.Stop(context.Background()) })
	return drv, tr
}

func TestNativeWeChatPersonalTCK(t *testing.T) {
	sess := newFakeNativeSession()
	tckQR, _ := qrcode.Encode("https://login.weixin.qq.com/l/tck-qr", qrcode.Medium, 256)
	tr, err := NewNativeTransport(NativeTransportConfig{
		AccountID: "wx-tck",
		NativeTransportOptions: NativeTransportOptions{
			DisablePersistence: true,
			DisableSync:        true,
		},
		initialSession: sess,
		loginService:   &fakeLoginService{attempts: []*fakeLoginAttempt{{qrPNG: tckQR, session: sess}}},
	})
	if err != nil {
		t.Fatalf("NewNativeTransport: %v", err)
	}
	caps, err := tr.GetCapabilities(context.Background())
	if err != nil {
		t.Fatalf("GetCapabilities: %v", err)
	}
	active := 0
	for _, ok := range caps.Capabilities {
		if ok {
			active++
		}
	}
	if active != 27 {
		t.Fatalf("expected 27 active native caps, got active=%d (%+v)", active, caps.Capabilities)
	}

	f := NewFactory(WithTransportFactory(func(provider.AccountConfig) *NativeTransport {
		s := newFakeNativeSession()
		nt, _ := NewNativeTransport(NativeTransportConfig{
			AccountID:              "wx-tck",
			NativeTransportOptions: NativeTransportOptions{DisablePersistence: true, DisableSync: true},
			initialSession:         s,
			loginService:           &fakeLoginService{attempts: []*fakeLoginAttempt{{qrPNG: tckQR, session: s}}},
		})
		return nt
	}))
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory:       f,
		TargetSubject: domain.ConversationSubject("wxid_alice"),
		RoomSubject:   domain.RoomSubject("123456@chatroom"),
		UserSubject:   domain.UserSubject("wxid_alice"),
	})
}

func TestNativeQRLoginAndAutoRefresh(t *testing.T) {
	qr1, _ := qrcode.Encode("https://login.weixin.qq.com/l/attempt1", qrcode.Medium, 256)
	qr2, _ := qrcode.Encode("https://login.weixin.qq.com/l/attempt2", qrcode.Medium, 256)
	sess := newFakeNativeSession()
	ls := &fakeLoginService{
		attempts: []*fakeLoginAttempt{
			{qrPNG: qr1, statuses: []driver.LoginStatus{driver.LoginExpired}},
			{qrPNG: qr2, statuses: []driver.LoginStatus{driver.LoginScanned, driver.LoginApproved}, session: sess},
		},
	}
	tr, err := NewNativeTransport(NativeTransportConfig{
		AccountID:              "wx-qr",
		NativeTransportOptions: NativeTransportOptions{DisablePersistence: true, DisableSync: true, MaxQRRefreshes: 2},
		loginService:           ls,
	})
	if err != nil {
		t.Fatalf("NewNativeTransport: %v", err)
	}
	f := NewFactory(WithTransportFactory(func(provider.AccountConfig) *NativeTransport { return tr }))
	drv := newDriver(provider.AccountConfig{AccountID: "wx-qr", ProviderType: ProviderType, Platform: Platform}, provider.HostServices{}, tr, f.Descriptor())
	drv.pollInterval = 10 * time.Millisecond
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(context.Background()) }()

	if drv.Health(context.Background()).Status != domain.AccountStatusAuthRequired {
		t.Fatalf("expected auth_required before login, got %+v", drv.Health(context.Background()))
	}
	chal, err := drv.StartAuth(context.Background(), provider.StartAuthRequest{Method: "qr"})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	if chal.QRCodeURL != "https://login.weixin.qq.com/l/attempt1" {
		t.Fatalf("unexpected decoded QR URL: %q", chal.QRCodeURL)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ch, err := drv.WatchAuth(ctx, chal.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	var gotRefreshed, gotConfirm, gotCompleted bool
	for frame := range ch {
		switch frame.Kind {
		case domain.AuthStepKindQRCode:
			if frame.QRCodeURL == "https://login.weixin.qq.com/l/attempt2" {
				gotRefreshed = true
			}
		case domain.AuthStepKindConfirmDevice:
			gotConfirm = true
		case domain.AuthStepKindCompleted:
			gotCompleted = true
		}
	}
	if !gotRefreshed || !gotConfirm || !gotCompleted {
		t.Fatalf("expected refreshed+confirm+completed, got refreshed=%v confirm=%v completed=%v", gotRefreshed, gotConfirm, gotCompleted)
	}
	if drv.Health(context.Background()).Status != domain.AccountStatusOnline {
		t.Fatalf("expected driver online after login")
	}
}

func TestNativeEncryptedSessionRecovery(t *testing.T) {
	// Reject invalid encryption_key.
	f := NewFactory()
	if _, err := f.NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "wx-bad-key",
		Config:    map[string]any{"encryption_key": "not-a-valid-key"},
	}, provider.HostServices{}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bad encryption_key, got %v", err)
	}

	// Valid 32-byte key + memory store saves & decrypts AccountState cleanly.
	key := bytes.Repeat([]byte{0x42}, credential.KeyBytes)
	kp, err := StaticKeyProvider(key)
	if err != nil {
		t.Fatalf("StaticKeyProvider: %v", err)
	}
	mem := NewNativeMemoryStore()
	cs, err := credential.OpenStore(mem, kp)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer func() { _ = cs.Close() }()
	dev, err := client.NewDeviceProfile(DefaultDeviceType())
	if err != nil {
		t.Fatalf("NewDeviceProfile: %v", err)
	}
	state := &client.AccountState{
		Schema:      1,
		Device:      *dev,
		UIN:         123456,
		OwnUsername: "wxid_recovered",
		SessionKey:  bytes.Repeat([]byte{0x11}, 16),
		LongHost:    "long.weixin.qq.com",
		ShortHost:   "short.weixin.qq.com",
	}
	if err := cs.Save(context.Background(), state); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := cs.Load(context.Background())
	if err != nil || loaded == nil || loaded.OwnUsername != "wxid_recovered" {
		t.Fatalf("Load mismatch: loaded=%+v err=%v", loaded, err)
	}
	// Verify factory accepts hex-encoded 32-byte key.
	if drv, err := f.NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "wx-hex-key",
		Config:    map[string]any{"encryption_key": hex.EncodeToString(key), "disable_persistence": true},
	}, provider.HostServices{}); err != nil || drv == nil {
		t.Fatalf("expected valid hex encryption_key to succeed, got drv=%v err=%v", drv, err)
	}
}

func TestNativeMessagingMediaAndVoiceTranscoder(t *testing.T) {
	sess := newFakeNativeSession()
	vt := &fakeVoiceTranscoder{}
	drv, tr := newStartedNativeDriver(t, sess, NativeTransportOptions{
		DisablePersistence: true,
		DisableSync:        true,
		VoiceTranscoder:    vt,
	})
	ctx := context.Background()

	// Text with @mentions
	sent, err := drv.SendMessage(ctx, provider.SendMessageRequest{
		Target:     domain.RoomSubject("123456@chatroom"),
		Kind:       domain.MessageKindText,
		Text:       "hello @alice",
		MentionIDs: []string{"wxid_alice"},
	})
	if err != nil || sent.MessageID == "" {
		t.Fatalf("SendMessage text: msg=%+v err=%v", sent, err)
	}
	if len(sess.sentSources) != 1 || !strings.Contains(sess.sentSources[0], "<atuserlist>wxid_alice</atuserlist>") {
		t.Fatalf("expected mention XML source, got %v", sess.sentSources)
	}

	// Image (PNG magic)
	pngBytes := []byte("\x89PNG\r\n\x1a\nfakeimagebytes")
	if _, err := drv.SendMessage(ctx, provider.SendMessageRequest{
		Target: domain.ConversationSubject("wxid_alice"),
		Kind:   domain.MessageKindImage,
		Media:  []domain.MediaRef{{InlineBytes: pngBytes, Filename: "pic.png", MimeType: "image/png"}},
	}); err != nil || sess.sentImages != 1 {
		t.Fatalf("SendMessage image failed: count=%d err=%v", sess.sentImages, err)
	}

	// Video
	if _, err := drv.SendMessage(ctx, provider.SendMessageRequest{
		Target: domain.ConversationSubject("wxid_alice"),
		Kind:   domain.MessageKindVideo,
		Media:  []domain.MediaRef{{InlineBytes: []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'}, Filename: "clip.mp4", MimeType: "video/mp4"}},
	}); err != nil || sess.sentVideos != 1 {
		t.Fatalf("SendMessage video failed: count=%d err=%v", sess.sentVideos, err)
	}

	// Raw SILK voice
	if _, err := drv.SendMessage(ctx, provider.SendMessageRequest{
		Target: domain.ConversationSubject("wxid_alice"),
		Kind:   domain.MessageKindAudio,
		Media:  []domain.MediaRef{{InlineBytes: []byte("#!SILK_V3raw"), Filename: "v.sil", MimeType: "audio/silk"}},
		Extras: domain.Extras{"wechat.duration_ms": 1500},
	}); err != nil || len(sess.sentVoices) != 1 || sess.sentVoices[0] != 1500 {
		t.Fatalf("SendMessage SILK voice failed: voices=%v err=%v", sess.sentVoices, err)
	}

	// Transcoded voice
	if _, err := drv.SendMessage(ctx, provider.SendMessageRequest{
		Target: domain.ConversationSubject("wxid_alice"),
		Kind:   domain.MessageKindAudio,
		Media:  []domain.MediaRef{{InlineBytes: []byte("RIFFfakewave"), Filename: "note.wav", MimeType: "audio/wav"}},
	}); err != nil || vt.calls != 1 || len(sess.sentVoices) != 2 || sess.sentVoices[1] != 3200 {
		t.Fatalf("SendMessage transcoded voice failed: calls=%d voices=%v err=%v", vt.calls, sess.sentVoices, err)
	}

	// File attachment
	fileMsg, err := drv.SendMessage(ctx, provider.SendMessageRequest{
		Target: domain.ConversationSubject("wxid_alice"),
		Kind:   domain.MessageKindFile,
		Media:  []domain.MediaRef{{InlineBytes: []byte("hello pdf"), Filename: "doc.pdf", MimeType: "application/pdf"}},
	})
	if err != nil || sess.sentFiles != 1 {
		t.Fatalf("SendMessage file failed: count=%d err=%v", sess.sentFiles, err)
	}

	// Link card
	if _, err := drv.SendMessage(ctx, provider.SendMessageRequest{
		Target: domain.ConversationSubject("wxid_alice"),
		Kind:   domain.MessageKindLink,
		Extras: domain.Extras{"wechat.url": "https://example.com/a", "wechat.title": "Example", "wechat.description": "Summary"},
	}); err != nil || len(sess.sentApps) != 1 || !strings.Contains(sess.sentApps[0], "https://example.com/a") {
		t.Fatalf("SendMessage link failed: apps=%v err=%v", sess.sentApps, err)
	}

	// Contact card
	if _, err := drv.SendMessage(ctx, provider.SendMessageRequest{
		Target: domain.ConversationSubject("wxid_alice"),
		Kind:   domain.MessageKindContact,
		Extras: domain.Extras{"wechat.contact_id": "wxid_bob"},
	}); err != nil || len(sess.sentCards) != 1 || sess.sentCards[0] != "wxid_bob" {
		t.Fatalf("SendMessage contact card failed: cards=%v err=%v", sess.sentCards, err)
	}

	// Location pin
	if _, err := drv.SendMessage(ctx, provider.SendMessageRequest{
		Target: domain.ConversationSubject("wxid_alice"),
		Kind:   domain.MessageKindLocation,
		Extras: domain.Extras{"wechat.latitude": 31.23, "wechat.longitude": 121.47, "wechat.location_name": "Bund", "wechat.address": "Shanghai", "wechat.location_scale": 16},
	}); err != nil || len(sess.sentLocs) != 1 || sess.sentLocs[0].Scale != 16 {
		t.Fatalf("SendMessage location failed: locs=%v err=%v", sess.sentLocs, err)
	}

	// Recall sent message via InteractionPort.DeleteSubject
	if err := drv.DeleteSubject(ctx, provider.DeleteSubjectRequest{Subject: domain.MessageSubject("123456@chatroom", sent.MessageID)}); err != nil || len(sess.recalled) != 1 {
		t.Fatalf("DeleteSubject(recall) failed: recalled=%v err=%v", sess.recalled, err)
	}

	// Native zero-reupload ForwardAppMessage for type-49 file
	if _, err := drv.ForwardMessage(ctx, provider.ForwardMessageRequest{
		Message:      domain.MessageSubject("wxid_alice", fileMsg.MessageID),
		Destinations: []domain.SubjectRef{domain.ConversationSubject("wxid_bob")},
	}); err != nil || len(sess.forwardedXML) != 1 {
		t.Fatalf("ForwardMessage appmsg failed: fwd=%v err=%v", sess.forwardedXML, err)
	}

	// Subtype-57 quote/refer message must fall back to text instead of ForwardAppMessage.
	referXML := `<msg><appmsg><title>my reply</title><type>57</type><refermsg><type>1</type><svrid>555</svrid><fromusr>wxid_alice</fromusr><content>orig</content></refermsg></appmsg></msg>`
	tr.processSyncMessage(sess.ownUsername, driver.SyncMessage{Peer: "wxid_alice", Type: 49, Text: &referXML, CreatedAt: time.Now(), DedupeKey: "ref-1"})
	page, _ := tr.SearchMessages(ctx, "wxid_alice", "my reply", 10, "")
	if len(page.Items) != 1 {
		t.Fatalf("expected refermsg stored as text, got %+v", page.Items)
	}
	beforeFwd := len(sess.forwardedXML)
	if _, err := drv.ForwardMessage(ctx, provider.ForwardMessageRequest{
		Message:      domain.MessageSubject("wxid_alice", page.Items[0].ID),
		Destinations: []domain.SubjectRef{domain.ConversationSubject("wxid_bob")},
	}); err != nil || len(sess.forwardedXML) != beforeFwd {
		t.Fatalf("expected refermsg forward to fall back to text, fwdCount %d -> %d err=%v", beforeFwd, len(sess.forwardedXML), err)
	}
}

func TestNativeInboundSyncDecoding(t *testing.T) {
	sess := newFakeNativeSession()
	svr := "777888"
	groupText := "wxid_alice:\nhello team"
	imgXML := `<msg><img aeskey="secret_aes_key" cdnmidimgurl="cdn123"/></msg>`
	linkXML := `<msg><appmsg><title>News</title><des>Digest</des><type>5</type><url>https://example.com/news</url></appmsg></msg>`
	locXML := `<msg><location x="39.9" y="116.4" poiname="Beijing" label="Center"/></msg>`
	cardXML := `<msg username="wxid_carol" nickname="Carol"/>`
	friendXML := `<msg fromusername="wxid_new" encryptusername="v3_enc" opcode="2" scene="3" ticket="TOP_SECRET_TICKET" content="hi add me"/>`
	recallXML := `<sysmsg type="revokemsg"><revokemsg><session>wxid_alice</session><newmsgid>777888</newmsgid></revokemsg></sysmsg>`
	notifyXML := `<msg><op><username>123456@chatroom</username></op></msg>`
	now := time.Now().UTC()

	sess.syncBatches = []driver.SyncBatch{{
		Contacts:        []driver.SyncContact{{Username: "wxid_dan", Nickname: "Dan", BitMask: 1, BitVal: 1}},
		DeletedContacts: []string{"wxid_bob"},
		Messages: []driver.SyncMessage{
			{Peer: "123456@chatroom", Type: 1, Text: &groupText, Source: "<msgsource><atuserlist>wxid_self</atuserlist></msgsource>", CreatedAt: now, DedupeKey: "k1"},
			{Peer: "wxid_alice", ServerMessageID: &svr, Type: 3, Text: &imgXML, CreatedAt: now, DedupeKey: "k2"},
			{Peer: "wxid_alice", Type: 49, Text: &linkXML, CreatedAt: now, DedupeKey: "k3"},
			{Peer: "wxid_alice", Type: 48, Text: &locXML, CreatedAt: now, DedupeKey: "k4"},
			{Peer: "wxid_alice", Type: 42, Text: &cardXML, CreatedAt: now, DedupeKey: "k5"},
			{Peer: "fmessage", Type: 37, Text: &friendXML, CreatedAt: now, DedupeKey: "k6"},
			{Peer: "wxid_alice", Type: 10002, Text: &recallXML, CreatedAt: now, DedupeKey: "k7"},
			{Peer: "wxid_alice", Type: 51, Text: &notifyXML, CreatedAt: now, DedupeKey: "k8"},
		},
		Cursor: driver.SyncCursor("c1"),
	}}

	drv, tr := newStartedNativeDriver(t, sess, NativeTransportOptions{DisablePersistence: true, DisableSync: true})
	ctx := context.Background()
	if _, err := tr.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	// Group prefix stripped & mention parsed.
	grpMsgs, err := drv.ListMessages(ctx, provider.ListMessagesRequest{Target: domain.RoomSubject("123456@chatroom")})
	if err != nil || len(grpMsgs.Messages) != 1 || grpMsgs.Messages[0].SenderID != "wxid_alice" || grpMsgs.Messages[0].Text != "hello team" {
		t.Fatalf("unexpected group message: %+v err=%v", grpMsgs, err)
	}
	if len(grpMsgs.Messages[0].MentionIDs) != 1 || grpMsgs.Messages[0].MentionIDs[0] != "wxid_self" {
		t.Fatalf("expected mention wxid_self, got %v", grpMsgs.Messages[0].MentionIDs)
	}

	// Image message must NOT leak raw AES key XML into Text, and recall notice marked it recalled.
	aliceMsgs, _ := drv.ListMessages(ctx, provider.ListMessagesRequest{Target: domain.ConversationSubject("wxid_alice")})
	var sawImgRecalled, sawLink, sawLoc, sawCard bool
	for _, m := range aliceMsgs.Messages {
		if strings.Contains(m.Text, "secret_aes_key") {
			t.Fatalf("raw AES XML leaked into message text: %+v", m)
		}
		switch m.Kind {
		case domain.MessageKindRecalled:
			sawImgRecalled = true
		case domain.MessageKindLink:
			sawLink = m.Extras["wechat.url"] == "https://example.com/news"
		case domain.MessageKindLocation:
			sawLoc = m.Extras["wechat.location_name"] == "Beijing"
		case domain.MessageKindContact:
			sawCard = m.Extras["wechat.contact_id"] == "wxid_carol"
		}
	}
	if !sawImgRecalled || !sawLink || !sawLoc || !sawCard {
		t.Fatalf("missing decoded sync messages: recalled=%v link=%v loc=%v card=%v", sawImgRecalled, sawLink, sawLoc, sawCard)
	}

	// Friend request ticket kept private and accepted cleanly.
	reqs, err := drv.ListRelations(ctx, provider.ListRelationsRequest{Kind: domain.RelationKindFriendRequest})
	if err != nil || len(reqs.Edges) != 1 {
		t.Fatalf("expected 1 friend request, got %+v err=%v", reqs, err)
	}
	if strings.Contains(reqs.Edges[0].Greeting, "TOP_SECRET_TICKET") || strings.Contains(reqs.Edges[0].EdgeID, "TOP_SECRET_TICKET") {
		t.Fatalf("friend request ticket leaked: %+v", reqs.Edges[0])
	}
	if _, err := drv.ActRelation(ctx, provider.ActRelationRequest{
		Action:    domain.RelationActionAccept,
		Target:    reqs.Edges[0].Target,
		RequestID: reqs.Edges[0].EdgeID,
	}); err != nil {
		t.Fatalf("AcceptFriend: %v", err)
	}
	if len(sess.acceptedReq) != 1 || sess.acceptedReq[0] != "wxid_new:TOP_SECRET_TICKET" {
		t.Fatalf("unexpected AcceptFriend call args: %v", sess.acceptedReq)
	}

	// ModContact/DelContact applied.
	if _, err := drv.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.UserSubject("wxid_dan")}); err != nil {
		t.Fatalf("expected wxid_dan from ModContact: %v", err)
	}
	if _, stillCached := tr.inventory.getContact("wxid_bob"); stillCached {
		t.Fatal("expected wxid_bob removed from inventory after DelContact")
	}
	sess.mu.Lock()
	delete(sess.contacts, "wxid_bob")
	sess.mu.Unlock()
	if _, err := drv.GetEntity(ctx, provider.GetEntityRequest{Subject: domain.UserSubject("wxid_bob")}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected wxid_bob deleted, got %v", err)
	}
}

func TestNativeContactLabelsAndRoomOperations(t *testing.T) {
	sess := newFakeNativeSession()
	drv, _ := newStartedNativeDriver(t, sess, NativeTransportOptions{DisablePersistence: true, DisableSync: true})
	ctx := context.Background()

	// Label CRUD
	lbl, err := drv.CreateTag(ctx, provider.CreateTagRequest{Scope: domain.TagScopeContact, Name: "VIP"})
	if err != nil || lbl.TagID == "" {
		t.Fatalf("CreateTag: lbl=%+v err=%v", lbl, err)
	}

	// UpdateEntity merges existing labels, auto-creates missing label name, and removes specified ID.
	updated, err := drv.UpdateEntity(ctx, provider.UpdateEntityRequest{
		Subject: domain.UserSubject("wxid_alice"),
		Extras: domain.Extras{
			"wechat.label_names":        []string{"VIP", "AutoTag"},
			"wechat.auto_create_labels": true,
			"wechat.remove_label_ids":   []string{"1"},
		},
	})
	if err != nil {
		t.Fatalf("UpdateEntity label merge: %v", err)
	}
	if len(updated.Tags) != 2 {
		t.Fatalf("expected 2 merged tags (VIP, AutoTag), got %v", updated.Tags)
	}

	tags, err := drv.ListTags(ctx, domain.TagScopeContact)
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}
	autoTagID := ""
	for _, tg := range tags {
		if tg.Name == "AutoTag" {
			autoTagID = tg.TagID
		}
	}
	if autoTagID == "" {
		t.Fatalf("AutoTag not found in %+v", tags)
	}
	if err := drv.DeleteTag(ctx, provider.DeleteTagRequest{Scope: domain.TagScopeContact, TagID: autoTagID}); err != nil {
		t.Fatalf("DeleteTag: %v", err)
	}

	// Friend request auto-search retry on ErrFriendSearchRequired
	if _, err := drv.ActRelation(ctx, provider.ActRelationRequest{
		Action:   domain.RelationActionRequest,
		Target:   domain.UserSubject("wxid_stranger"),
		Greeting: "hi",
	}); err != nil {
		t.Fatalf("ActRelation request with auto-search: %v", err)
	}
	if len(sess.searched) != 1 || len(sess.addedFriends) != 1 || sess.addedFriends[0] != "wxid_stranger" {
		t.Fatalf("expected auto search+add, searched=%v added=%v", sess.searched, sess.addedFriends)
	}

	// Room create, members, topic, announce set + clear, GetEntity(IncludeQRCode), leave.
	rm, err := drv.CreateRoom(ctx, provider.CreateRoomRequest{Topic: "New Room", MemberIDs: []string{"wxid_alice"}})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	if _, err := drv.MutateRoomMembers(ctx, provider.MutateRoomMembersRequest{Room: rm.Subject, Action: domain.MemberMutationAdd, MemberIDs: []string{"wxid_bob"}}); err != nil {
		t.Fatalf("MutateRoomMembers(add): %v", err)
	}
	if _, err := drv.MutateRoomMembers(ctx, provider.MutateRoomMembersRequest{Room: rm.Subject, Action: domain.MemberMutationRemove, MemberIDs: []string{"wxid_bob"}}); err != nil {
		t.Fatalf("MutateRoomMembers(remove): %v", err)
	}
	topic := "Renamed"
	if _, err := drv.UpdateEntity(ctx, provider.UpdateEntityRequest{Subject: rm.Subject, Topic: &topic}); err != nil {
		t.Fatalf("UpdateEntity(topic): %v", err)
	}
	rule := "Rule 1"
	if _, err := drv.UpdateEntity(ctx, provider.UpdateEntityRequest{Subject: rm.Subject, Announcement: &rule}); err != nil {
		t.Fatalf("UpdateEntity(announce set): %v", err)
	}
	empty := ""
	cleared, err := drv.UpdateEntity(ctx, provider.UpdateEntityRequest{Subject: rm.Subject, Announcement: &empty})
	if err != nil || cleared.Room == nil || cleared.Room.Announcement != "" {
		t.Fatalf("UpdateEntity(announce clear): room=%+v err=%v", cleared, err)
	}
	entQR, err := drv.GetEntity(ctx, provider.GetEntityRequest{Subject: rm.Subject, IncludeQRCode: true})
	if err != nil || entQR.QRCode == nil || len(entQR.QRCode.PNG) == 0 || entQR.QRCode.URL != "https://weixin.qq.com/g/fake-room-qr" {
		t.Fatalf("GetEntity(IncludeQRCode): ent=%+v err=%v", entQR, err)
	}
	if err := drv.LeaveRoom(ctx, provider.LeaveRoomRequest{Room: rm.Subject}); err != nil {
		t.Fatalf("LeaveRoom: %v", err)
	}
}

func TestNativeMediaDownloadAndAvatar(t *testing.T) {
	sess := newFakeNativeSession()
	drv, tr := newStartedNativeDriver(t, sess, NativeTransportOptions{DisablePersistence: true, DisableSync: true})
	ctx := context.Background()

	// Staged upload download
	up, err := drv.UploadMedia(ctx, provider.UploadMediaRequest{Ref: domain.MediaRef{InlineBytes: []byte("staged"), Filename: "a.txt", MimeType: "text/plain"}})
	if err != nil {
		t.Fatalf("UploadMedia: %v", err)
	}
	if err := up.Validate(); err != nil {
		t.Fatalf("UploadMedia returned invalid MediaRef %+v: %v", up, err)
	}
	if up.RemoteURL != "" || up.ProviderMediaID == "" {
		t.Fatalf("expected single-state ProviderMediaID MediaRef, got %+v", up)
	}
	rc, _, err := drv.DownloadMedia(ctx, up)
	if err != nil {
		t.Fatalf("DownloadMedia staged: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "staged" {
		t.Fatalf("unexpected staged payload: %q", string(got))
	}

	// Avatar download via Engine-valid ProviderMediaID
	avatarRef := domain.MediaRef{ProviderMediaID: "native_avatar_wxid_alice"}
	if err := avatarRef.Validate(); err != nil {
		t.Fatalf("avatar ProviderMediaID ref invalid: %v", err)
	}
	rc, _, err = drv.DownloadMedia(ctx, avatarRef)
	if err != nil {
		t.Fatalf("DownloadMedia avatar via ProviderMediaID: %v", err)
	}
	got, _ = io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "avatar:wxid_alice" {
		t.Fatalf("unexpected avatar bytes: %q", string(got))
	}

	// Avatar download via legacy wechat://avatar/
	rc, _, err = drv.DownloadMedia(ctx, domain.MediaRef{RemoteURL: "wechat://avatar/wxid_alice"})
	if err != nil {
		t.Fatalf("DownloadMedia avatar: %v", err)
	}
	got, _ = io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "avatar:wxid_alice" {
		t.Fatalf("unexpected avatar bytes: %q", string(got))
	}

	// Chatroom avatar hydration populates room avatar URL via LookupContacts.
	sess.mu.Lock()
	sess.contacts["777888@chatroom"] = driver.SyncContact{
		Username:       "777888@chatroom",
		Nickname:       "Test Room",
		SmallAvatarURL: "https://wx.qlogo.cn/room777.jpg",
	}
	sess.mu.Unlock()
	rc, _, err = drv.DownloadMedia(ctx, domain.MediaRef{ProviderMediaID: "native_avatar_777888@chatroom"})
	if err != nil {
		t.Fatalf("DownloadMedia room avatar: %v", err)
	}
	got, _ = io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "avatar:777888@chatroom" {
		t.Fatalf("unexpected room avatar bytes: %q", string(got))
	}
	if roomAv := tr.inventory.avatarURL("777888@chatroom"); roomAv != "https://wx.qlogo.cn/room777.jpg" {
		t.Fatalf("expected hydrated room avatar URL, got %q", roomAv)
	}

	// Inbound CDN image download with wechat.image_quality and single-state MediaRef
	imgXML := `<msg><img aeskey="k" cdnmidimgurl="u"/></msg>`
	nm, ok := tr.processSyncMessage(sess.ownUsername, driver.SyncMessage{Peer: "wxid_alice", Type: 3, Text: &imgXML, CreatedAt: time.Now(), DedupeKey: "img-dl-1"})
	if !ok {
		t.Fatal("failed to insert sync image")
	}
	domMsg := drv.toDomainMessage(nm)
	if len(domMsg.Media) != 1 {
		t.Fatalf("expected 1 media ref, got %d", len(domMsg.Media))
	}
	if err := domMsg.Media[0].Validate(); err != nil {
		t.Fatalf("inbound media ref failed Validate(): %+v: %v", domMsg.Media[0], err)
	}
	rc, _, err = drv.DownloadMedia(ctx, domain.MediaRef{
		RemoteURL: nm.MediaURL,
		Extras:    domain.Extras{"wechat.media_id": nm.MediaID, "wechat.image_quality": "original"},
	})
	if err != nil {
		t.Fatalf("DownloadMedia image original: %v", err)
	}
	got, _ = io.ReadAll(rc)
	_ = rc.Close()
	want := "img-q-" + intToStr(int(model.ImageQualityOriginal))
	if string(got) != want {
		t.Fatalf("expected %q, got %q", want, string(got))
	}
}

func TestNativeClientOptionsEmptyPinsStayNil(t *testing.T) {
	sess := newFakeNativeSession()
	for _, tc := range []struct {
		name string
		pins []NativeLoginPin
	}{
		{"nil", nil},
		{"empty_non_nil", []NativeLoginPin{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, tr := newStartedNativeDriver(t, sess, NativeTransportOptions{
				DisablePersistence: true,
				DisableSync:        true,
				Pins:               tc.pins,
			})
			if got := tr.clientOptions().Pins; got != nil {
				t.Fatalf("expected nil clientOptions().Pins for %s input, got %#v", tc.name, got)
			}
		})
	}
}

func TestNativeSelfEntityAutoHydratesAvatar(t *testing.T) {
	sess := newFakeNativeSession()
	drv, _ := newStartedNativeDriver(t, sess, NativeTransportOptions{
		DisablePersistence: true,
		DisableSync:        true,
		DisableBootstrap:   true,
	})
	ent, err := drv.GetEntity(context.Background(), provider.GetEntityRequest{
		Subject: domain.SelfSubject(),
		Refresh: false,
	})
	if err != nil {
		t.Fatalf("GetEntity(Self): %v", err)
	}
	if ent.Name != "SelfBot" {
		t.Fatalf("expected hydrated nickname SelfBot, got %q", ent.Name)
	}
	if ent.AvatarURL != "wechat://avatar/wxid_self" {
		t.Fatalf("expected AvatarURL wechat://avatar/wxid_self, got %q", ent.AvatarURL)
	}
}

func TestNativeErrorMapping(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		want      error
		checkMeta func(t *testing.T, err error)
	}{
		{"stopped", driver.ErrSessionStopped, domain.ErrAuthRequired, nil},
		{"login expired", client.ErrLoginExpired, domain.ErrAuthRequired, nil},
		{"lan unsupported", client.ErrLANChallengeUnsupported, domain.ErrUnsupportedCapability, nil},
		{"lan error", &client.LANError{Reason: "timeout"}, domain.ErrAuthRequired, nil},
		{"friend ticket", driver.ErrFriendSearchRequired, domain.ErrInvalidArgument, nil},
		{"not cached", model.ErrNotCached, domain.ErrNotFound, nil},
		{"media upload", driver.ErrMediaUpload, domain.ErrUpstreamTemporary, nil},
		{"resource limit", msgxml.ErrResourceLimit, domain.ErrPayloadTooLarge, nil},
		{"service auth", &driver.ServiceRejected{Service: "newsync", Code: -100}, domain.ErrAuthRequired, nil},
		{"service rate", &driver.ServiceRejected{Service: "newsendmsg", Code: -24}, domain.ErrRateLimited, nil},
		{"service perm", &client.ServiceRejected{Service: "oplog", Code: -120}, domain.ErrPermissionDenied, nil},
		{"service other", &driver.ServiceRejected{Service: "sendapp", Code: -999}, domain.ErrUpstreamTemporary, func(t *testing.T, err error) {
			de, ok := domain.AsDomainError(err)
			if !ok || de.Retryable {
				t.Fatalf("expected non-retryable DomainError, got %+v", de)
			}
		}},
		{"uncertain mutation", uncertainNativeError("send_text", errors.New("eof")), domain.ErrUpstreamTemporary, func(t *testing.T, err error) {
			de, ok := domain.AsDomainError(err)
			if !ok || de.Retryable || de.Details["needs_review"] != true {
				t.Fatalf("expected non-retryable needs_review DomainError, got %+v", de)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mapNativeError(tc.err)
			if !errors.Is(got, tc.want) {
				t.Fatalf("mapNativeError(%v) = %v, want %v", tc.err, got, tc.want)
			}
			if tc.checkMeta != nil {
				tc.checkMeta(t, got)
			}
		})
	}
}

func TestNativeSyncPopulatesSenderName(t *testing.T) {
	sess := newFakeNativeSession()
	_, tr := newStartedNativeDriver(t, sess, NativeTransportOptions{
		DisablePersistence: true,
		DisableSync:        true,
		DisableBootstrap:   true,
	})
	self := sess.ownUsername
	tr.inventory.upsertContact(driver.SyncContact{
		Username: self,
		Nickname: "我的昵称",
	})
	tr.inventory.upsertContact(driver.SyncContact{
		Username: "wxid_alice",
		Nickname: "Alice Nick",
	})
	tr.inventory.upsertContact(driver.SyncContact{
		Username: "wxid_bob",
		Nickname: "Bob Nick",
		Remark:   "鲍勃备注",
	})
	tr.inventory.upsertContact(driver.SyncContact{
		Username: "wxid_carol",
		Nickname: "Carol Nick",
		Remark:   "卡罗尔备注",
	})
	tr.inventory.applyRoomRoster(driver.RoomRoster{
		RoomID: "12345@chatroom",
		Members: []driver.RoomMemberInfo{
			{Username: "wxid_alice", Nickname: "Alice RoomNick", RoomDisplayName: "爱丽丝群名片"},
			{Username: "wxid_bob", Nickname: "Bob RoomNick"},
		},
		HasFullMemberIDs: true,
		FullMemberIDs:    []string{"wxid_alice", "wxid_bob", "wxid_carol"},
	})

	txt := "hello"
	dmNick, ok := tr.processSyncMessage(self, driver.SyncMessage{
		Peer:      "wxid_alice",
		Type:      1,
		Text:      &txt,
		CreatedAt: time.Now(),
		DedupeKey: "sn-dm-nick",
	})
	if !ok || dmNick.SenderID != "wxid_alice" || dmNick.SenderName != "Alice Nick" {
		t.Fatalf("DM nickname mismatch: ok=%v senderID=%q senderName=%q", ok, dmNick.SenderID, dmNick.SenderName)
	}

	dmRemark, ok := tr.processSyncMessage(self, driver.SyncMessage{
		Peer:      "wxid_bob",
		Type:      1,
		Text:      &txt,
		CreatedAt: time.Now(),
		DedupeKey: "sn-dm-remark",
	})
	if !ok || dmRemark.SenderName != "鲍勃备注" {
		t.Fatalf("DM remark mismatch: ok=%v senderName=%q", ok, dmRemark.SenderName)
	}

	groupTextAlias := "wxid_alice:\nhi group"
	grpAlias, ok := tr.processSyncMessage(self, driver.SyncMessage{
		Peer:      "12345@chatroom",
		Type:      1,
		Text:      &groupTextAlias,
		CreatedAt: time.Now(),
		DedupeKey: "sn-grp-alias",
	})
	if !ok || grpAlias.SenderName != "爱丽丝群名片" {
		t.Fatalf("group RoomDisplayName mismatch: ok=%v senderName=%q", ok, grpAlias.SenderName)
	}

	groupTextRemark := "wxid_bob:\nhi group"
	grpRemark, ok := tr.processSyncMessage(self, driver.SyncMessage{
		Peer:      "12345@chatroom",
		Type:      1,
		Text:      &groupTextRemark,
		CreatedAt: time.Now(),
		DedupeKey: "sn-grp-remark",
	})
	if !ok || grpRemark.SenderName != "鲍勃备注" {
		t.Fatalf("group contact Remark fallback mismatch: ok=%v senderName=%q", ok, grpRemark.SenderName)
	}

	groupTextNick := "wxid_carol:\nhi group"
	grpNick, ok := tr.processSyncMessage(self, driver.SyncMessage{
		Peer:      "12345@chatroom",
		Type:      1,
		Text:      &groupTextNick,
		CreatedAt: time.Now(),
		DedupeKey: "sn-grp-nick",
	})
	if !ok || grpNick.SenderName != "卡罗尔备注" {
		t.Fatalf("group carol remark fallback mismatch: ok=%v senderName=%q", ok, grpNick.SenderName)
	}

	fhOut, ok := tr.processSyncMessage(self, driver.SyncMessage{
		Peer:      "filehelper",
		SenderID:  &self,
		Outgoing:  true,
		Type:      1,
		Text:      &txt,
		CreatedAt: time.Now(),
		DedupeKey: "sn-fh-out",
	})
	if !ok || fhOut.SenderName != "我的昵称" {
		t.Fatalf("filehelper outgoing SenderName mismatch: ok=%v senderName=%q", ok, fhOut.SenderName)
	}

	fhIn, ok := tr.processSyncMessage(self, driver.SyncMessage{
		Peer:      "filehelper",
		Type:      1,
		Text:      &txt,
		CreatedAt: time.Now(),
		DedupeKey: "sn-fh-in",
	})
	if !ok || fhIn.SenderID != "filehelper" || fhIn.SenderName != "文件传输助手" {
		t.Fatalf("filehelper incoming SenderName mismatch: ok=%v senderID=%q senderName=%q", ok, fhIn.SenderID, fhIn.SenderName)
	}

	unknown, ok := tr.processSyncMessage(self, driver.SyncMessage{
		Peer:      "wxid_unknown",
		Type:      1,
		Text:      &txt,
		CreatedAt: time.Now(),
		DedupeKey: "sn-unknown",
	})
	if !ok || unknown.SenderID != "wxid_unknown" || unknown.SenderName != "" {
		t.Fatalf("unknown contact should not leak raw wxid as SenderName: ok=%v senderID=%q senderName=%q", ok, unknown.SenderID, unknown.SenderName)
	}
}

func TestNativeWave2Fixes(t *testing.T) {
	ctx := context.Background()

	// 1. Failed Start stays Stopped with 0 active caps.
	badStore, err := NewNativeLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewNativeLocalStore: %v", err)
	}
	badTr, err := NewNativeTransport(NativeTransportConfig{
		AccountID: "wx-bad-start",
		NativeTransportOptions: NativeTransportOptions{
			Store: badStore,
		},
	})
	if err != nil {
		t.Fatalf("NewNativeTransport(bad): %v", err)
	}
	badDrv := newDriver(provider.AccountConfig{AccountID: "wx-bad-start"}, provider.HostServices{}, badTr, NewFactory().Descriptor())
	if err := badDrv.Start(ctx); err == nil {
		t.Fatalf("expected Start failure without KeyProvider for custom Store")
	}
	if badDrv.Health(ctx).Status != domain.AccountStatusStopped || badDrv.ResolveCapabilities(ctx).ActiveCaps.Len() != 0 {
		t.Fatalf("failed Start must stay Stopped with 0 active caps: health=%+v caps=%d", badDrv.Health(ctx), badDrv.ResolveCapabilities(ctx).ActiveCaps.Len())
	}

	// 2. Post-Stop StartAuth rejection and StartLogin rejection on closed transport.
	sess := newFakeNativeSession()
	tr, err := NewNativeTransport(NativeTransportConfig{
		AccountID:              "wx-wave2",
		NativeTransportOptions: NativeTransportOptions{DisablePersistence: true, DisableSync: true},
		initialSession:         sess,
		loginService:           &fakeLoginService{attempts: []*fakeLoginAttempt{{session: sess}}},
	})
	if err != nil {
		t.Fatalf("NewNativeTransport: %v", err)
	}
	drv := newDriver(provider.AccountConfig{AccountID: "wx-wave2"}, provider.HostServices{}, tr, NewFactory().Descriptor())
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// 3. ListEntities(SubjectSelf) returns self entity.
	selfList, err := drv.ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSelf})
	if err != nil || len(selfList.Entities) != 1 || selfList.Entities[0].Subject.Kind != domain.SubjectSelf {
		t.Fatalf("ListEntities(SubjectSelf) unexpected: %+v %v", selfList, err)
	}

	// 4. UpdateEntity(SubjectUser) returns ErrUnsupportedCapability for unsupported fields.
	bio := "hello"
	flag := true
	cases := []struct {
		name string
		req  provider.UpdateEntityRequest
	}{
		{"bio", provider.UpdateEntityRequest{Subject: domain.UserSubject("wxid_alice"), Bio: &bio}},
		{"blocked", provider.UpdateEntityRequest{Subject: domain.UserSubject("wxid_alice"), Blocked: &flag}},
		{"starred", provider.UpdateEntityRequest{Subject: domain.UserSubject("wxid_alice"), Starred: &flag}},
		{"chats_only", provider.UpdateEntityRequest{Subject: domain.UserSubject("wxid_alice"), ChatsOnly: &flag}},
		{"hide_my_feed", provider.UpdateEntityRequest{Subject: domain.UserSubject("wxid_alice"), HideMyFeed: &flag}},
		{"hide_their_feed", provider.UpdateEntityRequest{Subject: domain.UserSubject("wxid_alice"), HideTheirFeed: &flag}},
	}
	for _, tc := range cases {
		if _, err := drv.UpdateEntity(ctx, tc.req); !errors.Is(err, domain.ErrUnsupportedCapability) {
			t.Fatalf("UpdateEntity(%s) err = %v, want ErrUnsupportedCapability", tc.name, err)
		}
	}

	// 5. Stop driver -> StartAuth/GetAuth/WatchAuth/CancelAuth/Logout and StartLogin rejected.
	if err := drv.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := drv.StartAuth(ctx, provider.StartAuthRequest{}); !errors.Is(err, domain.ErrAccountNotReady) {
		t.Fatalf("StartAuth after Stop err = %v, want ErrAccountNotReady", err)
	}
	if _, err := drv.GetAuth(ctx, "op-1"); !errors.Is(err, domain.ErrAccountNotReady) {
		t.Fatalf("GetAuth after Stop err = %v, want ErrAccountNotReady", err)
	}
	if _, err := drv.WatchAuth(ctx, "op-1"); !errors.Is(err, domain.ErrAccountNotReady) {
		t.Fatalf("WatchAuth after Stop err = %v, want ErrAccountNotReady", err)
	}
	if err := drv.CancelAuth(ctx, "op-1"); !errors.Is(err, domain.ErrAccountNotReady) {
		t.Fatalf("CancelAuth after Stop err = %v, want ErrAccountNotReady", err)
	}
	if err := drv.Logout(ctx); !errors.Is(err, domain.ErrAccountNotReady) {
		t.Fatalf("Logout after Stop err = %v, want ErrAccountNotReady", err)
	}
	if _, err := tr.StartLogin(ctx, LoginRequest{}); !errors.Is(err, domain.ErrAccountNotReady) {
		t.Fatalf("StartLogin after Close err = %v, want ErrAccountNotReady", err)
	}

	// 6. Removed unbacked extra schemas are absent from descriptor.
	for _, sc := range NewFactory().Descriptor().ExtraSchemas {
		if sc.Key == "wechat.pat_target" || sc.Key == "wechat.group_note" {
			t.Fatalf("unexpected unbacked extra schema: %s", sc.Key)
		}
	}

	// 7. mapNativeError preserves context.Canceled and context.DeadlineExceeded.
	if err := mapNativeError(context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("mapNativeError(Canceled) = %v, want context.Canceled", err)
	}
	if err := mapNativeError(context.DeadlineExceeded); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("mapNativeError(DeadlineExceeded) = %v, want context.DeadlineExceeded", err)
	}
}
