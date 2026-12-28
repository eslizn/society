package mock

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

type authWatcher struct {
	ch   chan domain.AuthChallenge
	done chan struct{}
	once sync.Once
}

func (w *authWatcher) close() {
	w.once.Do(func() {
		close(w.done)
		close(w.ch)
	})
}

type authSession struct {
	challenge domain.AuthChallenge
	watchers  map[*authWatcher]struct{}
}

type mediaItem struct {
	meta domain.BlobMeta
	data []byte
}

type pinKey struct {
	targetID  string
	messageID string
}

type reactionKey struct {
	subjectKind string
	subjectID   string
	reaction    string
}

// Driver is the stateful in-memory AccountDriver for mock.memory implementing
// all 9 Society v2 optional ports plus simulation helpers.
type Driver struct {
	mu sync.RWMutex

	desc          provider.ProviderDescriptor
	ports         map[Port]bool
	cfg           provider.AccountConfig
	host          provider.HostServices
	now           func() time.Time
	requireAuth   bool
	webhookSecret string

	started      bool
	status       domain.AccountStatus
	statusMsg    string
	events       chan domain.EventEnvelope
	eventsClosed bool

	seq uint64

	// Stateful domain data.
	authSessions map[string]*authSession
	targets      map[string]domain.Target
	contacts     map[string]domain.Contact
	rooms        map[string]domain.Room
	roomMembers  map[string]map[string]domain.RoomMember
	roomBanned   map[string]map[string]bool
	messages     map[string][]domain.Message
	lastRead     map[string]string
	pinnedMsgs   map[pinKey]bool
	drafts       map[string]domain.ContentDraft
	publications map[string]domain.Publication
	comments     map[string]domain.Comment
	reactions    map[reactionKey]bool
	media        map[string]mediaItem

	// Extended port state (Ports #10–#14).
	ownProfile     domain.OwnProfile
	textStatus     domain.TextStatus
	typingState    map[string]provider.SetTypingResult
	translations   map[string]domain.MessageTranslation
	transcripts    map[string]domain.MessageTranscript
	contactLabels  []domain.ContactLabel
	friendRequests map[string]domain.FriendRequest
	subscriptions  map[string]domain.Subscription
	collections    map[string]domain.CollectionItem
	payments       map[string]domain.PaymentItem
}

// Compile-time checks for AccountDriver and all 14 optional ports.
var (
	_ provider.AccountDriver      = (*Driver)(nil)
	_ provider.AuthPort           = (*Driver)(nil)
	_ provider.MessagingPort      = (*Driver)(nil)
	_ provider.DirectoryPort      = (*Driver)(nil)
	_ provider.RoomModerationPort = (*Driver)(nil)
	_ provider.PublishingPort     = (*Driver)(nil)
	_ provider.EngagementPort     = (*Driver)(nil)
	_ provider.MediaPort          = (*Driver)(nil)
	_ provider.AnalyticsPort      = (*Driver)(nil)
	_ provider.WebhookInboundPort = (*Driver)(nil)
	_ provider.ProfilePort        = (*Driver)(nil)
	_ provider.ConversationPort   = (*Driver)(nil)
	_ provider.FeedPort           = (*Driver)(nil)
	_ provider.CollectionPort     = (*Driver)(nil)
	_ provider.PaymentPort        = (*Driver)(nil)
)

func newDriver(
	desc provider.ProviderDescriptor,
	ports map[Port]bool,
	factoryRequireAuth bool,
	seedData bool,
	cfg provider.AccountConfig,
	host provider.HostServices,
) *Driver {
	nowFn := host.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if cfg.AccountID == "" {
		cfg.AccountID = "mock-account"
	}
	if cfg.DisplayName == "" {
		cfg.DisplayName = "Mock Bot"
	}
	if cfg.Platform == "" {
		cfg.Platform = desc.Platform
	}

	reqAuth := factoryRequireAuth
	if v, ok := cfg.Config["require_auth"].(bool); ok {
		reqAuth = v
	}
	webhookSecret, _ := cfg.Config["webhook_secret"].(string)

	d := &Driver{
		desc:           desc,
		ports:          maps.Clone(ports),
		cfg:            cfg,
		host:           host,
		now:            nowFn,
		requireAuth:    reqAuth,
		webhookSecret:  webhookSecret,
		status:         domain.AccountStatusStopped,
		statusMsg:      "stopped",
		events:         make(chan domain.EventEnvelope, 128),
		authSessions:   make(map[string]*authSession),
		targets:        make(map[string]domain.Target),
		contacts:       make(map[string]domain.Contact),
		rooms:          make(map[string]domain.Room),
		roomMembers:    make(map[string]map[string]domain.RoomMember),
		roomBanned:     make(map[string]map[string]bool),
		messages:       make(map[string][]domain.Message),
		lastRead:       make(map[string]string),
		pinnedMsgs:     make(map[pinKey]bool),
		drafts:         make(map[string]domain.ContentDraft),
		publications:   make(map[string]domain.Publication),
		comments:       make(map[string]domain.Comment),
		reactions:      make(map[reactionKey]bool),
		media:          make(map[string]mediaItem),
		typingState:    make(map[string]provider.SetTypingResult),
		translations:   make(map[string]domain.MessageTranslation),
		transcripts:    make(map[string]domain.MessageTranscript),
		friendRequests: make(map[string]domain.FriendRequest),
		subscriptions:  make(map[string]domain.Subscription),
		collections:    make(map[string]domain.CollectionItem),
		payments:       make(map[string]domain.PaymentItem),
		ownProfile: domain.OwnProfile{
			AccountID:   cfg.AccountID,
			Platform:    desc.Platform,
			UserID:      cfg.AccountID,
			Handle:      cfg.Handle,
			DisplayName: cfg.DisplayName,
			SyncedAt:    nowFn(),
		},
	}

	if seedData {
		d.seedFixtures()
	}
	return d
}

func (d *Driver) seedFixtures() {
	now := d.now()
	alice := domain.Contact{
		ContactID: "contact-alice",
		AccountID: d.cfg.AccountID,
		Platform:  d.desc.Platform,
		Name:      "Alice",
		Handle:    "@alice",
		IsFriend:  true,
		UpdatedAt: now,
	}
	bob := domain.Contact{
		ContactID: "contact-bob",
		AccountID: d.cfg.AccountID,
		Platform:  d.desc.Platform,
		Name:      "Bob",
		Handle:    "@bob",
		IsFriend:  true,
		UpdatedAt: now,
	}
	d.contacts[alice.ContactID] = alice
	d.contacts[bob.ContactID] = bob

	d.targets["target-alice"] = domain.Target{
		TargetID:       "target-alice",
		AccountID:      d.cfg.AccountID,
		Platform:       d.desc.Platform,
		Kind:           domain.TargetKindUser,
		Name:           "Alice",
		LastActivityAt: now,
	}
	d.targets["target-bob"] = domain.Target{
		TargetID:       "target-bob",
		AccountID:      d.cfg.AccountID,
		Platform:       d.desc.Platform,
		Kind:           domain.TargetKindUser,
		Name:           "Bob",
		LastActivityAt: now,
	}
	d.targets["room-general"] = domain.Target{
		TargetID:       "room-general",
		AccountID:      d.cfg.AccountID,
		Platform:       d.desc.Platform,
		Kind:           domain.TargetKindRoom,
		Name:           "General",
		MemberCount:    2,
		LastActivityAt: now,
	}

	d.rooms["room-general"] = domain.Room{
		RoomID:       "room-general",
		AccountID:    d.cfg.AccountID,
		Platform:     d.desc.Platform,
		Topic:        "General",
		Announcement: "Welcome to Society mock room",
		OwnerID:      d.cfg.AccountID,
		MemberCount:  2,
		CreatedAt:    now,
	}
	d.roomMembers["room-general"] = map[string]domain.RoomMember{
		alice.ContactID: {
			MemberID: alice.ContactID,
			RoomID:   "room-general",
			Name:     alice.Name,
			Role:     "member",
			JoinedAt: now,
		},
		bob.ContactID: {
			MemberID: bob.ContactID,
			RoomID:   "room-general",
			Name:     bob.Name,
			Role:     "member",
			JoinedAt: now,
		},
	}
	d.roomBanned["room-general"] = make(map[string]bool)

	// Extended port seed fixtures.
	d.contactLabels = []domain.ContactLabel{
		{LabelID: "lbl-friends", Name: "Friends", SortOrder: 1},
		{LabelID: "lbl-work", Name: "Work", SortOrder: 2},
	}
	d.friendRequests["fr-charlie"] = domain.FriendRequest{
		RequestID:   "fr-charlie",
		AccountID:   d.cfg.AccountID,
		Platform:    d.desc.Platform,
		PeerID:      "contact-charlie",
		DisplayName: "Charlie",
		Direction:   "incoming",
		Greeting:    "Hi, let's connect!",
		State:       "pending",
		Actionable:  true,
		Version:     "v1",
		UpdatedAt:   now,
	}
	d.publications["moment-1"] = domain.Publication{
		PublicationID: "moment-1",
		AccountID:     d.cfg.AccountID,
		Platform:      d.desc.Platform,
		Kind:          domain.ContentKindMoment,
		Status:        domain.PublishStatusPublished,
		Title:         "Mock Moment",
		Body:          "Hello from the seeded mock feed",
		PublishedAt:   now,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	d.subscriptions["sub-society"] = domain.Subscription{
		SubscriptionID: "sub-society",
		AccountID:      d.cfg.AccountID,
		Platform:       d.desc.Platform,
		Name:           "Society Official",
		Handle:         "@society_official",
		Description:    "Official Society updates",
		Kind:           "subscription",
		Verified:       true,
		MenuJSON:       `[{"key":"latest","label":"Latest"}]`,
	}
	d.collections["col-1"] = domain.CollectionItem{
		ItemID:     "col-1",
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		Kind:       "note",
		Title:      "Seeded Note",
		Text:       "Remember to review Society v2 contracts",
		SourceName: "Alice",
		Tags:       []string{"society"},
		Starred:    true,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	d.payments["pay-transfer-1"] = domain.PaymentItem{
		PaymentID:  "pay-transfer-1",
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		MessageID:  "msg-pay-transfer-1",
		TargetID:   "target-alice",
		Kind:       "transfer",
		Direction:  "received",
		Status:     "pending",
		AmountText: "88.00",
		Currency:   "CNY",
		Memo:       "Coffee",
		SenderID:   alice.ContactID,
		ReceiverID: d.cfg.AccountID,
		CreatedAt:  now,
		ExpiresAt:  now.Add(24 * time.Hour),
	}
	d.payments["pay-redpacket-1"] = domain.PaymentItem{
		PaymentID:  "pay-redpacket-1",
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		MessageID:  "msg-pay-redpacket-1",
		TargetID:   "room-general",
		Kind:       "red_packet",
		Direction:  "received",
		Status:     "unopened",
		AmountText: "10.00",
		Currency:   "CNY",
		Memo:       "Best wishes",
		SenderID:   bob.ContactID,
		CreatedAt:  now,
		ExpiresAt:  now.Add(24 * time.Hour),
	}
}

func (d *Driver) nextID(prefix string) string {
	d.seq++
	return fmt.Sprintf("%s-%d", prefix, d.seq)
}

// Descriptor returns the provider descriptor.
func (d *Driver) Descriptor() provider.ProviderDescriptor {
	return d.desc
}

// Start transitions the mock driver to Online (or AuthRequired if require_auth is set).
// Calling Start on an already started driver is idempotent.
func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started {
		return nil
	}
	if d.eventsClosed || d.events == nil {
		d.events = make(chan domain.EventEnvelope, 128)
		d.eventsClosed = false
	}
	d.started = true
	if d.requireAuth {
		d.status = domain.AccountStatusAuthRequired
		d.statusMsg = "interactive authentication required"
	} else {
		d.status = domain.AccountStatusOnline
		d.statusMsg = "online"
	}
	return nil
}

// Stop gracefully stops the mock driver and closes active auth watchers and event channel.
// Calling Stop on an already stopped driver is idempotent.
func (d *Driver) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		d.status = domain.AccountStatusStopped
		d.statusMsg = "stopped"
		return nil
	}
	d.started = false
	d.status = domain.AccountStatusStopped
	d.statusMsg = "stopped"

	for _, sess := range d.authSessions {
		for w := range sess.watchers {
			w.close()
		}
		clear(sess.watchers)
	}
	if !d.eventsClosed && d.events != nil {
		close(d.events)
		d.eventsClosed = true
	}
	return nil
}

// Health returns the current health status of the driver.
func (d *Driver) Health(ctx context.Context) provider.HealthReport {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return provider.HealthReport{
		Status:    d.status,
		Message:   d.statusMsg,
		CheckedAt: d.now(),
		Latency:   time.Millisecond,
		Details: map[string]any{
			"account_id": d.cfg.AccountID,
			"provider":   d.desc.Type,
			"started":    d.started,
		},
	}
}

// ResolveCapabilities computes the dual-layer Static vs Active capability report.
func (d *Driver) ResolveCapabilities(ctx context.Context) capability.Report {
	d.mu.RLock()
	status := d.status
	static := d.desc.StaticCaps.Clone()
	d.mu.RUnlock()

	rep := capability.Report{
		StaticCaps:      static,
		ActiveCaps:      capability.NewSet(),
		DisabledReasons: make(map[capability.Cap]i18n.Text),
	}

	switch status {
	case domain.AccountStatusOnline, domain.AccountStatusDegraded:
		rep.ActiveCaps = static.Clone()
	case domain.AccountStatusAuthRequired, domain.AccountStatusLoggedOut:
		reason := i18n.Text{
			Key:     "mock.capability.auth_required",
			Literal: "Account requires authentication",
		}
		for _, c := range static.Slice() {
			cat := capability.Category(c)
			if cat == "runtime" || cat == "auth" || c == capability.WebhookInbound {
				rep.ActiveCaps.Add(c)
			} else {
				rep.Disable(c, reason)
			}
		}
	default:
		reason := i18n.Text{
			Key:     "mock.capability.stopped",
			Literal: "Account is stopped",
		}
		for _, c := range static.Slice() {
			rep.Disable(c, reason)
		}
	}

	// Build concise category summary chips.
	seenCat := make(map[string]bool)
	for _, c := range static.Slice() {
		cat := capability.Category(c)
		if cat == "runtime" || seenCat[cat] {
			continue
		}
		seenCat[cat] = true
		enabled := false
		for _, ac := range rep.ActiveCaps.Slice() {
			if capability.Category(ac) == cat {
				enabled = true
				break
			}
		}
		tone := "success"
		if !enabled {
			tone = "neutral"
		}
		rep.SummaryChips = append(rep.SummaryChips, capability.SummaryChip{
			Key:      "mock.cat." + cat,
			Label:    i18n.Text{Key: "capability.category." + cat, Literal: cat},
			Enabled:  enabled,
			Tone:     tone,
			Category: cat,
		})
	}
	return rep
}

// Events returns the driver's inbound event stream channel.
func (d *Driver) Events() <-chan domain.EventEnvelope {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.events
}

func (d *Driver) requireOnlineLocked() error {
	if !d.started || d.status == domain.AccountStatusStopped || d.status == domain.AccountStatusError {
		return domain.WrapError(domain.ErrAccountNotReady, fmt.Sprintf("mock account %q is not running (status=%s)", d.cfg.AccountID, d.status))
	}
	if d.status == domain.AccountStatusAuthRequired || d.status == domain.AccountStatusLoggedOut {
		return domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("mock account %q requires authentication", d.cfg.AccountID))
	}
	return nil
}

func (d *Driver) emitEventLocked(ev domain.EventEnvelope) {
	if d.eventsClosed || d.events == nil {
		return
	}
	if ev.EventID == "" {
		ev.EventID = d.nextID("evt")
	}
	if ev.AccountID == "" {
		ev.AccountID = d.cfg.AccountID
	}
	if ev.Platform == "" {
		ev.Platform = d.desc.Platform
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = d.now()
	}
	select {
	case d.events <- ev:
	default:
	}
}

// SimulateInboundMessage injects a simulated incoming chat message into targetID
// and emits an event.inbound.message EventEnvelope on Events().
func (d *Driver) SimulateInboundMessage(ctx context.Context, targetID, senderID, senderName, text string) (domain.Message, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Message{}, ctx.Err()
	}
	if targetID == "" {
		return domain.Message{}, domain.WrapError(domain.ErrInvalidArgument, "target_id must not be empty")
	}
	if senderID == "" {
		senderID = "user-sim"
	}
	if senderName == "" {
		senderName = senderID
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	tgt, ok := d.targets[targetID]
	if !ok {
		tgt = domain.Target{
			TargetID:  targetID,
			AccountID: d.cfg.AccountID,
			Platform:  d.desc.Platform,
			Kind:      domain.TargetKindUser,
			Name:      senderName,
		}
	}
	tgt.UnreadCount++
	tgt.LastActivityAt = now
	d.targets[targetID] = tgt

	msg := domain.Message{
		MessageID:  d.nextID("msg"),
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		TargetID:   targetID,
		TargetKind: tgt.Kind,
		SenderID:   senderID,
		SenderName: senderName,
		Kind:       domain.MessageKindText,
		Text:       text,
		IsOutgoing: false,
		Timestamp:  now,
	}
	d.messages[targetID] = append(d.messages[targetID], msg)

	msgCopy := cloneMsg(msg)
	d.emitEventLocked(domain.EventEnvelope{
		Topic:    "event.inbound.message",
		TargetID: targetID,
		Message:  &msgCopy,
	})
	return cloneMsg(msg), nil
}

// SimulateComment injects a simulated comment on contentID and emits an
// event.engagement EventEnvelope on Events().
func (d *Driver) SimulateComment(ctx context.Context, contentID, authorID, authorName, text string) (domain.Comment, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.Comment{}, ctx.Err()
	}
	if contentID == "" || text == "" {
		return domain.Comment{}, domain.WrapError(domain.ErrInvalidArgument, "content_id and text must not be empty")
	}
	if authorID == "" {
		authorID = "commenter-sim"
	}
	if authorName == "" {
		authorName = authorID
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	c := domain.Comment{
		CommentID:  d.nextID("cmt"),
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		ContentID:  contentID,
		AuthorID:   authorID,
		AuthorName: authorName,
		Text:       text,
		CreatedAt:  d.now(),
	}
	d.comments[c.CommentID] = c

	cCopy := cloneCmt(c)
	d.emitEventLocked(domain.EventEnvelope{
		Topic:   "event.engagement",
		Comment: &cCopy,
	})
	return cloneCmt(c), nil
}

// paginate slices items using integer offset PageToken and PageSize.
func paginate[T any](items []T, pageSize int32, pageToken string) ([]T, string, error) {
	offset := 0
	if pageToken != "" {
		n, err := strconv.Atoi(pageToken)
		if err != nil || n < 0 {
			return nil, "", domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid page_token %q", pageToken))
		}
		offset = n
	}
	if offset >= len(items) {
		return nil, "", nil
	}
	limit := int(pageSize)
	if limit <= 0 {
		limit = 50
	}
	end := offset + limit
	var next string
	if end < len(items) {
		next = strconv.Itoa(end)
	} else {
		end = len(items)
	}
	return items[offset:end], next, nil
}

func cloneMsg(m domain.Message) domain.Message {
	out := m
	if len(m.Media) > 0 {
		out.Media = make([]domain.MediaRef, len(m.Media))
		for i, ref := range m.Media {
			out.Media[i] = ref.Clone()
		}
	}
	out.MentionIDs = slices.Clone(m.MentionIDs)
	out.Extras = m.Extras.Clone()
	return out
}

func cloneCmt(c domain.Comment) domain.Comment {
	out := c
	if len(c.Media) > 0 {
		out.Media = make([]domain.MediaRef, len(c.Media))
		for i, ref := range c.Media {
			out.Media[i] = ref.Clone()
		}
	}
	out.Extras = c.Extras.Clone()
	return out
}

func clonePub(p domain.Publication) domain.Publication {
	out := p
	if len(p.Media) > 0 {
		out.Media = make([]domain.MediaRef, len(p.Media))
		for i, ref := range p.Media {
			out.Media[i] = ref.Clone()
		}
	}
	if p.Cover != nil {
		cp := p.Cover.Clone()
		out.Cover = &cp
	}
	out.Tags = slices.Clone(p.Tags)
	out.Extras = p.Extras.Clone()
	return out
}

func cloneDraftVal(d domain.ContentDraft) domain.ContentDraft {
	out := d
	if len(d.Media) > 0 {
		out.Media = make([]domain.MediaRef, len(d.Media))
		for i, ref := range d.Media {
			out.Media[i] = ref.Clone()
		}
	}
	if d.Cover != nil {
		cp := d.Cover.Clone()
		out.Cover = &cp
	}
	out.Tags = slices.Clone(d.Tags)
	out.Extras = d.Extras.Clone()
	return out
}

func cloneContact(c domain.Contact) domain.Contact {
	out := c
	out.Tags = slices.Clone(c.Tags)
	out.Extras = c.Extras.Clone()
	return out
}
