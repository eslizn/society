package connectsdk_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/argos-io/argos/core/server"
	httptransport "github.com/argos-io/argos/plugin/transport/http"
	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
	connectrpc "github.com/eslizn/society/plugin/rpc/connect"
	"github.com/eslizn/society/sdk"
	connectsdk "github.com/eslizn/society/sdk/connect"
)

// -----------------------------------------------------------------------------
// Tiny self-contained in-package test doubles (zero external storage/mock deps)
// -----------------------------------------------------------------------------

type isoClock struct {
	mu  sync.Mutex
	now time.Time
}

func newIsoClock() *isoClock {
	return &isoClock{now: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)}
}

func (c *isoClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *isoClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type isoStore struct {
	mu       sync.RWMutex
	accounts map[string]domain.Account
	events   []domain.EventEnvelope
	nextCur  int64
	earliest int64
	blobs    map[string]struct {
		meta domain.BlobMeta
		data []byte
	}
	plugins  map[string]domain.PluginRecord
	pluginKV map[string]map[string]storage.PluginKVEntry
	idem     map[string]domain.IdempotencyRecord
	nodes    map[string]domain.RemoteNodeInfo
	drafts   map[string]domain.ContentDraft
}

func newIsoStore() *isoStore {
	return &isoStore{
		accounts: make(map[string]domain.Account),
		blobs: make(map[string]struct {
			meta domain.BlobMeta
			data []byte
		}),
		plugins:  make(map[string]domain.PluginRecord),
		pluginKV: make(map[string]map[string]storage.PluginKVEntry),
		idem:     make(map[string]domain.IdempotencyRecord),
		nodes:    make(map[string]domain.RemoteNodeInfo),
		drafts:   make(map[string]domain.ContentDraft),
	}
}

var _ storage.Store = (*isoStore)(nil)

func (s *isoStore) CreateAccount(_ context.Context, acc domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[acc.AccountID]; ok {
		return domain.ErrAlreadyExists
	}
	s.accounts[acc.AccountID] = acc
	return nil
}
func (s *isoStore) GetAccount(_ context.Context, id string) (domain.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.accounts[id]
	if !ok {
		return domain.Account{}, domain.WrapError(domain.ErrNotFound, "account not found")
	}
	return a, nil
}
func (s *isoStore) UpdateAccount(_ context.Context, acc domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accounts[acc.AccountID] = acc
	return nil
}
func (s *isoStore) DeleteAccount(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[id]; !ok {
		return domain.ErrNotFound
	}
	delete(s.accounts, id)
	return nil
}
func (s *isoStore) ListAccounts(_ context.Context, f storage.AccountFilter) ([]domain.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Account
	for _, a := range s.accounts {
		if f.Platform != "" && a.Platform != f.Platform {
			continue
		}
		if f.ProviderID != "" && a.ProviderID != f.ProviderID {
			continue
		}
		if f.Status != "" && a.Status != f.Status {
			continue
		}
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b domain.Account) int { return strings.Compare(a.AccountID, b.AccountID) })
	return out, nil
}
func (s *isoStore) AppendEvent(_ context.Context, ev domain.EventEnvelope) (domain.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextCur++
	ev.Cursor = s.nextCur
	if s.earliest == 0 {
		s.earliest = ev.Cursor
	}
	s.events = append(s.events, ev)
	return ev, nil
}
func (s *isoStore) ListEventsAfter(_ context.Context, after int64, filter storage.EventFilter, limit int) ([]domain.EventEnvelope, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if after > 0 && s.earliest > 1 && after < s.earliest-1 {
		return nil, domain.WrapError(domain.ErrCursorExpired, "cursor expired")
	}
	var out []domain.EventEnvelope
	for _, ev := range s.events {
		if ev.Cursor <= after || !filter.Matches(ev) {
			continue
		}
		out = append(out, ev)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}
func (s *isoStore) EarliestCursor(_ context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.earliest, nil
}
func (s *isoStore) LatestCursor(_ context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.nextCur, nil
}
func (s *isoStore) PruneEventsBefore(_ context.Context, minCursor int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.events[:0]
	var n int64
	for _, ev := range s.events {
		if ev.Cursor < minCursor {
			n++
			continue
		}
		kept = append(kept, ev)
	}
	s.events = kept
	if len(s.events) > 0 {
		s.earliest = s.events[0].Cursor
	} else if minCursor > s.earliest {
		s.earliest = minCursor
	}
	return n, nil
}
func (s *isoStore) PutBlob(_ context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.blobs[meta.BlobSHA256]; ok {
		return e.meta, true, nil
	}
	s.blobs[meta.BlobSHA256] = struct {
		meta domain.BlobMeta
		data []byte
	}{meta: meta, data: slices.Clone(data)}
	return meta, false, nil
}
func (s *isoStore) GetBlob(_ context.Context, sha string) (io.ReadCloser, domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.blobs[sha]
	if !ok {
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, "blob not found")
	}
	return io.NopCloser(bytes.NewReader(slices.Clone(e.data))), e.meta, nil
}
func (s *isoStore) GetBlobMeta(_ context.Context, sha string) (domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.blobs[sha]
	if !ok {
		return domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, "blob not found")
	}
	return e.meta, nil
}
func (s *isoStore) DeleteBlob(_ context.Context, sha string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, sha)
	return nil
}
func (s *isoStore) SavePlugin(_ context.Context, rec domain.PluginRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plugins[rec.PluginID] = rec
	return nil
}
func (s *isoStore) GetPlugin(_ context.Context, id string) (domain.PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.plugins[id]
	if !ok {
		return domain.PluginRecord{}, domain.WrapError(domain.ErrNotFound, "plugin not found")
	}
	return p, nil
}
func (s *isoStore) DeletePlugin(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.plugins[id]; !ok {
		return domain.ErrNotFound
	}
	delete(s.plugins, id)
	return nil
}
func (s *isoStore) ListPlugins(_ context.Context, f storage.PluginFilter) ([]domain.PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.PluginRecord
	for _, p := range s.plugins {
		if f.Kind != "" && p.Kind != f.Kind {
			continue
		}
		if f.Enabled != nil && p.Enabled != *f.Enabled {
			continue
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b domain.PluginRecord) int { return strings.Compare(a.PluginID, b.PluginID) })
	return out, nil
}
func (s *isoStore) GetPluginKV(_ context.Context, pid, key string) (storage.PluginKVEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if m := s.pluginKV[pid]; m != nil {
		if e, ok := m[key]; ok {
			return e, nil
		}
	}
	return storage.PluginKVEntry{}, domain.ErrNotFound
}
func (s *isoStore) SetPluginKV(_ context.Context, pid, key, val string, now time.Time) (storage.PluginKVEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pluginKV[pid] == nil {
		s.pluginKV[pid] = make(map[string]storage.PluginKVEntry)
	}
	e := storage.PluginKVEntry{PluginID: pid, Key: key, ValueJSON: val, UpdatedAt: now}
	s.pluginKV[pid][key] = e
	return e, nil
}
func (s *isoStore) DeletePluginKV(_ context.Context, pid, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.pluginKV[pid]; m != nil {
		delete(m, key)
	}
	return nil
}
func (s *isoStore) ListPluginKV(_ context.Context, pid, prefix string, _ int) ([]storage.PluginKVEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []storage.PluginKVEntry
	for k, e := range s.pluginKV[pid] {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b storage.PluginKVEntry) int { return strings.Compare(a.Key, b.Key) })
	return out, nil
}
func (s *isoStore) PurgePluginKV(_ context.Context, pid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pluginKV, pid)
	return nil
}
func (s *isoStore) GetConfig(_ context.Context, _ string) (storage.ConfigRevision, error) {
	return storage.ConfigRevision{}, domain.ErrNotFound
}
func (s *isoStore) SetConfig(_ context.Context, key, val, by string, now time.Time) (storage.ConfigRevision, error) {
	return storage.ConfigRevision{Key: key, ValueJSON: val, Revision: 1, UpdatedBy: by, UpdatedAt: now}, nil
}
func (s *isoStore) DeleteConfig(_ context.Context, _ string) error { return nil }
func (s *isoStore) ListConfig(_ context.Context, _ string) ([]storage.ConfigRevision, error) {
	return nil, nil
}
func (s *isoStore) ListConfigHistory(_ context.Context, _ string, _ int) ([]storage.ConfigRevision, error) {
	return nil, nil
}
func (s *isoStore) GetIdempotency(_ context.Context, key string, now time.Time) (domain.IdempotencyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.idem[key]
	if !ok || r.IsExpired(now) {
		return domain.IdempotencyRecord{}, domain.ErrNotFound
	}
	return r, nil
}
func (s *isoStore) PutIdempotency(_ context.Context, rec domain.IdempotencyRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idem[rec.Key] = rec
	return nil
}
func (s *isoStore) PruneExpiredIdempotency(_ context.Context, _ time.Time) (int64, error) { return 0, nil }
func (s *isoStore) UpsertRemoteNode(_ context.Context, node domain.RemoteNodeInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nodes[node.NodeID] = node
	return nil
}
func (s *isoStore) GetRemoteNode(_ context.Context, id string) (domain.RemoteNodeInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, ok := s.nodes[id]
	if !ok {
		return domain.RemoteNodeInfo{}, domain.WrapError(domain.ErrNotFound, "node not found")
	}
	return n, nil
}
func (s *isoStore) DeleteRemoteNode(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.nodes, id)
	return nil
}
func (s *isoStore) ListRemoteNodes(_ context.Context, _ storage.RemoteNodeFilter) ([]domain.RemoteNodeInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.RemoteNodeInfo, 0, len(s.nodes))
	for _, n := range s.nodes {
		out = append(out, n)
	}
	return out, nil
}
func (s *isoStore) SaveAPIKey(_ context.Context, _ storage.APIKeyRecord) error { return nil }
func (s *isoStore) GetAPIKey(_ context.Context, _ string) (storage.APIKeyRecord, error) {
	return storage.APIKeyRecord{}, domain.ErrNotFound
}
func (s *isoStore) GetAPIKeyByHash(_ context.Context, _ string) (storage.APIKeyRecord, error) {
	return storage.APIKeyRecord{}, domain.ErrNotFound
}
func (s *isoStore) DeleteAPIKey(_ context.Context, _ string) error             { return nil }
func (s *isoStore) ListAPIKeys(_ context.Context) ([]storage.APIKeyRecord, error) { return nil, nil }
func (s *isoStore) SaveSchedule(_ context.Context, _ storage.ScheduleRecord) error { return nil }
func (s *isoStore) GetSchedule(_ context.Context, _ string) (storage.ScheduleRecord, error) {
	return storage.ScheduleRecord{}, domain.ErrNotFound
}
func (s *isoStore) DeleteSchedule(_ context.Context, _ string) error { return nil }
func (s *isoStore) ListSchedules(_ context.Context, _ string) ([]storage.ScheduleRecord, error) {
	return nil, nil
}
func (s *isoStore) ListDueSchedules(_ context.Context, _ time.Time, _ int) ([]storage.ScheduleRecord, error) {
	return nil, nil
}
func (s *isoStore) SaveDraft(_ context.Context, d domain.ContentDraft) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drafts[d.DraftID] = d
	return nil
}
func (s *isoStore) GetDraft(_ context.Context, _, id string) (domain.ContentDraft, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.drafts[id]
	if !ok {
		return domain.ContentDraft{}, domain.ErrNotFound
	}
	return d, nil
}
func (s *isoStore) DeleteDraft(_ context.Context, _, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.drafts, id)
	return nil
}
func (s *isoStore) ListDrafts(_ context.Context, _ string) ([]domain.ContentDraft, error) {
	return nil, nil
}
func (s *isoStore) PutRecord(_ context.Context, _, _, _ string, _ time.Time) error { return nil }
func (s *isoStore) GetRecord(_ context.Context, _, _ string) (storage.RecordEntry, error) {
	return storage.RecordEntry{}, domain.ErrNotFound
}
func (s *isoStore) DeleteRecord(_ context.Context, _, _ string) error { return nil }
func (s *isoStore) ListRecords(_ context.Context, _, _ string, _ int) ([]storage.RecordEntry, error) {
	return nil, nil
}
func (s *isoStore) Ping(_ context.Context) error { return nil }
func (s *isoStore) Close() error                 { return nil }

// Full-featured driver supporting all 8 RPC-exposed ports (with PublishVideo explicitly disabled
// so we can verify ErrUnsupportedCapability + Remediation round-tripping).
type isoFactory struct{}

func (isoFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:        "iso.memory",
		Platform:    "iso",
		DisplayName: "Isomorphism Test Provider",
		Version:     "2.0.0",
		StaticCaps: capability.NewSet(
			capability.AuthQR,
			capability.MessagingSend, capability.MessagingReply, capability.MessagingRecall,
			capability.MessagingEdit, capability.MessagingForward, capability.MessagingHistory, capability.MessagingMarkRead,
			capability.DirectoryTargets, capability.DirectoryContacts, capability.DirectoryAlias, capability.DirectorySync,
			capability.RoomRead, capability.RoomMembers, capability.RoomTopic, capability.RoomAnnounce,
			capability.RoomModerate, capability.RoomPin, capability.RoomFriendship,
			capability.PublishText, capability.PublishVideo, capability.PublishDraft, capability.PublishSchedule, capability.PublishDelete,
			capability.EngageCommentsRead, capability.EngageCommentsReply, capability.EngageCommentsDelete,
			capability.EngageCommentsPin, capability.EngageReaction,
			capability.MediaUpload, capability.MediaDownload,
			capability.AnalyticsAccount, capability.AnalyticsContent,
		),
		ConfigSchema: json.RawMessage(`{"type":"object","properties":{"api_secret":{"type":"string","secret":true}}}`),
	}
}

func (f isoFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	return &isoDriver{
		desc:      f.Descriptor(),
		accountID: cfg.AccountID,
		host:      host,
		events:    make(chan domain.EventEnvelope, 16),
		msgs:      make(map[string]domain.Message),
		pubs:      make(map[string]domain.Publication),
		comments:  make(map[string]domain.Comment),
	}, nil
}

type isoDriver struct {
	desc      provider.ProviderDescriptor
	accountID string
	host      provider.HostServices
	events    chan domain.EventEnvelope

	mu       sync.Mutex
	seq      int
	msgs     map[string]domain.Message
	pubs     map[string]domain.Publication
	comments map[string]domain.Comment
}

func (d *isoDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *isoDriver) Start(_ context.Context) error           { return nil }
func (d *isoDriver) Stop(_ context.Context) error            { return nil }
func (d *isoDriver) Health(_ context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline, CheckedAt: d.host.Now()}
}
func (d *isoDriver) ResolveCapabilities(_ context.Context) capability.Report {
	rep := capability.NewReport(d.desc.StaticCaps.Slice()...)
	rep.Disable(capability.PublishVideo, i18n.S("Video upload quota exhausted"))
	return rep
}
func (d *isoDriver) Events() <-chan domain.EventEnvelope { return d.events }

func (d *isoDriver) StartAuth(_ context.Context, _ provider.StartAuthRequest) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{SessionID: "auth-1", AccountID: d.accountID, Kind: domain.AuthStepKindQRCode, QRCodeURL: "https://iso.test/qr"}, nil
}
func (d *isoDriver) SubmitAuth(_ context.Context, sub domain.AuthSubmission) (domain.AuthChallenge, error) {
	return domain.AuthChallenge{SessionID: sub.SessionID, AccountID: d.accountID, Kind: domain.AuthStepKindCompleted}, nil
}
func (d *isoDriver) WatchAuth(_ context.Context, sid string) (<-chan domain.AuthChallenge, error) {
	ch := make(chan domain.AuthChallenge, 2)
	ch <- domain.AuthChallenge{SessionID: sid, AccountID: d.accountID, Kind: domain.AuthStepKindQRCode}
	ch <- domain.AuthChallenge{SessionID: sid, AccountID: d.accountID, Kind: domain.AuthStepKindCompleted}
	close(ch)
	return ch, nil
}
func (d *isoDriver) Logout(_ context.Context) error { return nil }

func (d *isoDriver) SendMessage(_ context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	m := domain.Message{
		MessageID:  fmt.Sprintf("msg-%d", d.seq),
		AccountID:  d.accountID,
		Platform:   d.desc.Platform,
		TargetID:   req.TargetID,
		TargetKind: req.TargetKind,
		Kind:       req.Kind,
		Text:       req.Text,
		Media:      req.Media,
		IsOutgoing: true,
		Timestamp:  d.host.Now(),
		Extras:     req.Extras.Clone(),
	}
	d.msgs[m.MessageID] = m
	return m, nil
}
func (d *isoDriver) ReplyMessage(ctx context.Context, req provider.ReplyMessageRequest) (domain.Message, error) {
	m, err := d.SendMessage(ctx, provider.SendMessageRequest{
		TargetID: req.TargetID, TargetKind: req.TargetKind, Kind: req.Kind, Text: req.Text, Media: req.Media, Extras: req.Extras,
	})
	m.ReplyToMessageID = req.ReplyToMessageID
	return m, err
}
func (d *isoDriver) RecallMessage(_ context.Context, req provider.RecallMessageRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	m, ok := d.msgs[req.MessageID]
	if !ok {
		return domain.WrapError(domain.ErrNotFound, "message not found")
	}
	m.IsRecalled = true
	d.msgs[req.MessageID] = m
	return nil
}
func (d *isoDriver) EditMessage(_ context.Context, req provider.EditMessageRequest) (domain.Message, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	m, ok := d.msgs[req.MessageID]
	if !ok {
		return domain.Message{}, domain.WrapError(domain.ErrNotFound, "message not found")
	}
	m.Text = req.Text
	m.IsEdited = true
	m.EditedAt = d.host.Now()
	d.msgs[req.MessageID] = m
	return m, nil
}
func (d *isoDriver) ForwardMessage(ctx context.Context, req provider.ForwardMessageRequest) ([]domain.Message, error) {
	out := make([]domain.Message, 0, len(req.DestinationTargetIDs))
	for _, dst := range req.DestinationTargetIDs {
		m, err := d.SendMessage(ctx, provider.SendMessageRequest{TargetID: dst, Kind: domain.MessageKindText, Text: req.Comment})
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}
func (d *isoDriver) ListMessages(_ context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []domain.Message
	for _, m := range d.msgs {
		if req.TargetID == "" || m.TargetID == req.TargetID {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b domain.Message) int { return strings.Compare(a.MessageID, b.MessageID) })
	return provider.ListMessagesResult{Messages: out}, nil
}
func (d *isoDriver) MarkRead(_ context.Context, _ provider.MarkReadRequest) error { return nil }

func (d *isoDriver) ListTargets(_ context.Context, _ provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	return provider.ListTargetsResult{Targets: []domain.Target{{TargetID: "room-1", AccountID: d.accountID, Kind: domain.TargetKindRoom, Name: "Lobby"}}}, nil
}
func (d *isoDriver) GetContact(_ context.Context, id string) (domain.Contact, error) {
	return domain.Contact{ContactID: id, AccountID: d.accountID, Name: "Bob"}, nil
}
func (d *isoDriver) SearchContacts(_ context.Context, _ provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	return provider.SearchContactsResult{Contacts: []domain.Contact{{ContactID: "u-bob", Name: "Bob"}}}, nil
}
func (d *isoDriver) SetContactAlias(_ context.Context, id, alias string) (domain.Contact, error) {
	return domain.Contact{ContactID: id, AccountID: d.accountID, Alias: alias}, nil
}
func (d *isoDriver) SyncDirectory(_ context.Context, _ provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	return provider.SyncDirectoryResult{ContactsSynced: 2, TargetsSynced: 1, SyncedAt: d.host.Now()}, nil
}
func (d *isoDriver) HandleFriendship(_ context.Context, req provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	c := domain.Contact{ContactID: req.ContactID, IsFriend: req.Action == domain.FriendshipActionAccept}
	return provider.HandleFriendshipResult{Handled: true, Contact: &c}, nil
}

func (d *isoDriver) GetRoom(_ context.Context, id string) (domain.Room, error) {
	return domain.Room{RoomID: id, AccountID: d.accountID, Topic: "Lobby"}, nil
}
func (d *isoDriver) ListRoomMembers(_ context.Context, req provider.ListRoomMembersRequest) (provider.ListRoomMembersResult, error) {
	return provider.ListRoomMembersResult{Members: []domain.RoomMember{{MemberID: "u-bob", RoomID: req.RoomID, Name: "Bob"}}}, nil
}
func (d *isoDriver) AddRoomMembers(_ context.Context, req provider.AddRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	return provider.RoomMembersMutationResult{SucceededIDs: req.MemberIDs}, nil
}
func (d *isoDriver) RemoveRoomMembers(_ context.Context, req provider.RemoveRoomMembersRequest) (provider.RoomMembersMutationResult, error) {
	return provider.RoomMembersMutationResult{SucceededIDs: req.MemberIDs}, nil
}
func (d *isoDriver) SetRoomTopic(_ context.Context, id, topic string) (domain.Room, error) {
	return domain.Room{RoomID: id, AccountID: d.accountID, Topic: topic}, nil
}
func (d *isoDriver) SetRoomAnnounce(_ context.Context, id, ann string) (domain.Room, error) {
	return domain.Room{RoomID: id, AccountID: d.accountID, Announcement: ann}, nil
}
func (d *isoDriver) RestrictMember(_ context.Context, req provider.RestrictMemberRequest) (provider.RestrictMemberResult, error) {
	return provider.RestrictMemberResult{Applied: true, ExpiresAt: d.host.Now().Add(req.Duration)}, nil
}
func (d *isoDriver) PinMessage(_ context.Context, req provider.PinMessageRequest) (bool, error) {
	return req.Pinned, nil
}

func (d *isoDriver) PublishContent(_ context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	p := domain.Publication{
		PublicationID: fmt.Sprintf("pub-%d", d.seq),
		AccountID:     d.accountID,
		Platform:      d.desc.Platform,
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		Title:         req.Title,
		Body:          req.Body,
		Tags:          req.Tags,
		PublishedAt:   d.host.Now(),
		CreatedAt:     d.host.Now(),
		Extras:        req.Extras.Clone(),
	}
	d.pubs[p.PublicationID] = p
	return p, nil
}
func (d *isoDriver) SaveDraft(_ context.Context, req provider.SaveDraftRequest) (domain.ContentDraft, error) {
	id := req.DraftID
	if id == "" {
		id = "draft-1"
	}
	return domain.ContentDraft{DraftID: id, AccountID: d.accountID, Kind: req.Kind, Title: req.Title, Body: req.Body}, nil
}
func (d *isoDriver) SchedulePublish(_ context.Context, req provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{PublicationID: "pub-sched", AccountID: d.accountID, Kind: req.Kind, Status: domain.PublishStatusScheduled, ScheduledAt: req.ScheduledAt}, nil
}
func (d *isoDriver) GetPublishStatus(_ context.Context, pubID string) (domain.Publication, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.pubs[pubID]
	if !ok {
		return domain.Publication{}, domain.WrapError(domain.ErrNotFound, "publication not found")
	}
	return p, nil
}
func (d *isoDriver) DeletePublication(_ context.Context, req provider.DeletePublicationRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.pubs, req.PublicationID)
	return nil
}

func (d *isoDriver) ListComments(_ context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []domain.Comment
	for _, c := range d.comments {
		if c.ContentID == req.ContentID {
			out = append(out, c)
		}
	}
	return provider.ListCommentsResult{Comments: out}, nil
}
func (d *isoDriver) ReplyComment(_ context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	c := domain.Comment{
		CommentID: fmt.Sprintf("cmt-%d", d.seq),
		AccountID: d.accountID,
		ContentID: req.ContentID,
		Text:      req.Text,
		CreatedAt: d.host.Now(),
		Extras:    req.Extras.Clone(),
	}
	d.comments[c.CommentID] = c
	return c, nil
}
func (d *isoDriver) DeleteComment(_ context.Context, req provider.DeleteCommentRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.comments, req.CommentID)
	return nil
}
func (d *isoDriver) PinComment(_ context.Context, req provider.PinCommentRequest) (domain.Comment, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.comments[req.CommentID]
	if !ok {
		return domain.Comment{}, domain.WrapError(domain.ErrNotFound, "comment not found")
	}
	c.Pinned = req.Pinned
	d.comments[req.CommentID] = c
	return c, nil
}
func (d *isoDriver) SetReaction(_ context.Context, req provider.SetReactionRequest) (bool, error) {
	return req.Active, nil
}

func (d *isoDriver) GetAccountMetrics(_ context.Context, _ provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	return domain.MetricSnapshot{
		SubjectID:  d.accountID,
		AccountID:  d.accountID,
		CapturedAt: d.host.Now(),
		Counters:   map[string]float64{"followers": 1200},
	}, nil
}
func (d *isoDriver) GetContentMetrics(_ context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	return domain.MetricSnapshot{
		SubjectID:  req.ContentID,
		AccountID:  d.accountID,
		CapturedAt: d.host.Now(),
		Counters:   map[string]float64{"views": 3500},
	}, nil
}

type isoScriptRT struct{}

func (isoScriptRT) Validate(_ context.Context, rec domain.PluginRecord) (script.ValidationResult, error) {
	if strings.Contains(rec.SourceCode, "BAD") {
		return script.ValidationResult{Valid: false, Diagnostics: []script.Diagnostic{{Severity: "error", Message: "bad syntax"}}}, nil
	}
	return script.ValidationResult{Valid: true}, nil
}
func (isoScriptRT) Load(_ context.Context, _ *scope.Scope, _ domain.PluginRecord, _ script.HostAPI) (scope.DisposeFunc, error) {
	return func() {}, nil
}
func (isoScriptRT) Unload(_ context.Context, _ string) error                   { return nil }
func (isoScriptRT) State(_ string) (script.PluginRuntimeState, bool)           { return script.PluginRuntimeState{}, false }
func (isoScriptRT) ListStates() []script.PluginRuntimeState                    { return nil }
func (isoScriptRT) Logs(pid, _ string, _ int64, _ int) []script.LogEntry       { return []script.LogEntry{{Seq: 1, PluginID: pid, Level: "info", Message: "ok"}} }
func (isoScriptRT) Close(_ context.Context) error                              { return nil }

// -----------------------------------------------------------------------------
// Shared Dual-Stack Isomorphism Test Harness
// -----------------------------------------------------------------------------

type isoHarness struct {
	eng   *engine.Engine
	store *isoStore
	clock *isoClock
}

func newIsoHarness(t *testing.T) *isoHarness {
	t.Helper()
	clk := newIsoClock()
	st := newIsoStore()
	eng, err := engine.New(engine.Options{
		Store:                    st,
		ScriptRuntime:            isoScriptRT{},
		BaseURL:                  "https://iso.example.test",
		Now:                      clk.Now,
		DefaultHeartbeatInterval: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Shutdown(context.Background()) })
	if _, err := eng.RegisterProvider(nil, isoFactory{}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	_ = st.UpsertRemoteNode(context.Background(), domain.RemoteNodeInfo{
		NodeID:    "node-eu-1",
		Name:      "EU Worker",
		Status:    domain.BridgeNodeStatusOnline,
		Platforms: []string{"iso"},
	})
	return &isoHarness{eng: eng, store: st, clock: clk}
}

func runDualStackSuite(t *testing.T, cli *sdk.Client, h *isoHarness) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Providers & Remote Nodes
	provs, err := cli.Providers().List(ctx, engine.ProviderFilter{})
	if err != nil || len(provs) != 1 || provs[0].Type != "iso.memory" {
		t.Fatalf("Providers().List: %+v err=%v", provs, err)
	}
	pInfo, err := cli.Providers().Get(ctx, "iso.memory")
	if err != nil || pInfo.Platform != "iso" {
		t.Fatalf("Providers().Get: %+v err=%v", pInfo, err)
	}
	nodes, err := cli.Providers().ListRemoteNodes(ctx, storage.RemoteNodeFilter{})
	if err != nil || len(nodes) != 1 || nodes[0].NodeID != "node-eu-1" {
		t.Fatalf("ListRemoteNodes: %+v err=%v", nodes, err)
	}

	// 2. Accounts CRUD + Secret Masking + Capabilities + Guardrail Domain Errors
	acc, err := cli.Accounts().Create(ctx, engine.CreateAccountRequest{
		AccountID:    "acc-iso",
		ProviderID:   "iso.memory",
		DisplayName:  "Iso Bot",
		WriteEnabled: false,
		Cooldown:     5 * time.Second,
		Config:       map[string]any{"api_secret": "top-secret-xyz"},
		Extras:       domain.Extras{"iso.tier": "pro"},
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if acc.Config["api_secret"] != "***" {
		t.Fatalf("expected masked api_secret, got %+v", acc.Config)
	}
	if v, ok := acc.Extras.GetString("iso.tier"); !ok || v != "pro" {
		t.Fatalf("expected extras iso.tier=pro, got %+v", acc.Extras)
	}

	handle, err := cli.Account(ctx, "acc-iso")
	if err != nil {
		t.Fatalf("Account: %v", err)
	}
	if err := handle.Start(ctx); err != nil {
		t.Fatalf("handle.Start: %v", err)
	}

	// Verify WriteDisabled domain error round-trip (sentinel + Remediation!)
	msgCli, ok := handle.Messaging()
	if !ok {
		t.Fatal("expected Messaging() true while read-only")
	}
	_, err = msgCli.SendText(ctx, "room-1", "blocked")
	if !errors.Is(err, domain.ErrWriteDisabled) {
		t.Fatalf("expected domain.ErrWriteDisabled, got %v", err)
	}
	if de, ok := domain.AsDomainError(err); !ok || de.Remediation == "" {
		t.Fatalf("expected DomainError with Remediation, got %+v", err)
	}

	// Enable writes & send message + verify idempotency replay & conflict + CooldownActive round-trip!
	if err := handle.SetWriteEnabled(ctx, true, "enabled"); err != nil {
		t.Fatalf("SetWriteEnabled: %v", err)
	}
	m1, err := msgCli.SendMessage(ctx, provider.SendMessageRequest{
		IdempotencyKey: "k-msg-1",
		TargetID:       "room-1",
		TargetKind:     domain.TargetKindRoom,
		Kind:           domain.MessageKindText,
		Text:           "hello dual stack",
		Extras:         domain.Extras{"iso.trace": "t1"},
	})
	if err != nil || m1.Text != "hello dual stack" {
		t.Fatalf("SendMessage: %+v err=%v", m1, err)
	}
	// Idempotency replay returns identical message even while cooldown is active?
	// Wait: cooldown guard runs before idempotency, so first verify CooldownActive!
	_, err = msgCli.SendText(ctx, "room-1", "during cooldown")
	if !errors.Is(err, domain.ErrCooldownActive) {
		t.Fatalf("expected domain.ErrCooldownActive, got %v", err)
	}
	if !domain.IsRetryable(err) || domain.RetryAfterOf(err) <= 0 {
		t.Fatalf("expected Retryable=true and RetryAfter>0 on ErrCooldownActive, got retryable=%v after=%v",
			domain.IsRetryable(err), domain.RetryAfterOf(err))
	}

	// Clear cooldown to run rest of operations smoothly
	if err := handle.SetCooldown(ctx, 0); err != nil {
		t.Fatalf("SetCooldown(0): %v", err)
	}

	// Idempotency replay & conflict round-trip
	m1Replay, err := msgCli.SendMessage(ctx, provider.SendMessageRequest{
		IdempotencyKey: "k-msg-1",
		TargetID:       "room-1",
		TargetKind:     domain.TargetKindRoom,
		Kind:           domain.MessageKindText,
		Text:           "hello dual stack",
		Extras:         domain.Extras{"iso.trace": "t1"},
	})
	if err != nil || m1Replay.MessageID != m1.MessageID {
		t.Fatalf("idempotency replay mismatch: got %+v want %s err=%v", m1Replay, m1.MessageID, err)
	}
	_, err = msgCli.SendMessage(ctx, provider.SendMessageRequest{
		IdempotencyKey: "k-msg-1",
		TargetID:       "room-1",
		TargetKind:     domain.TargetKindRoom,
		Kind:           domain.MessageKindText,
		Text:           "DIFFERENT PAYLOAD",
	})
	if !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("expected domain.ErrIdempotencyConflict, got %v", err)
	}

	// Edit, Reply, Forward, List, MarkRead, Recall
	edited, err := msgCli.EditMessage(ctx, provider.EditMessageRequest{TargetID: "room-1", MessageID: m1.MessageID, Text: "edited text"})
	if err != nil || !edited.IsEdited || edited.Text != "edited text" {
		t.Fatalf("EditMessage: %+v err=%v", edited, err)
	}
	reply, err := msgCli.ReplyMessage(ctx, provider.ReplyMessageRequest{TargetID: "room-1", ReplyToMessageID: m1.MessageID, Kind: domain.MessageKindText, Text: "reply"})
	if err != nil || reply.ReplyToMessageID != m1.MessageID {
		t.Fatalf("ReplyMessage: %+v err=%v", reply, err)
	}
	fwds, err := msgCli.ForwardMessage(ctx, provider.ForwardMessageRequest{SourceTargetID: "room-1", MessageID: m1.MessageID, DestinationTargetIDs: []string{"room-2"}, Comment: "fyi"})
	if err != nil || len(fwds) != 1 {
		t.Fatalf("ForwardMessage: %+v err=%v", fwds, err)
	}
	hist, err := msgCli.ListMessages(ctx, provider.ListMessagesRequest{TargetID: "room-1"})
	if err != nil || len(hist.Messages) < 2 {
		t.Fatalf("ListMessages: %+v err=%v", hist, err)
	}
	if err := msgCli.MarkRead(ctx, provider.MarkReadRequest{TargetID: "room-1", UpToMessageID: m1.MessageID}); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	if err := msgCli.RecallMessage(ctx, provider.RecallMessageRequest{TargetID: "room-1", MessageID: m1.MessageID}); err != nil {
		t.Fatalf("RecallMessage: %v", err)
	}

	// 3. Directory & RoomModeration
	dirCli, ok := handle.Directory()
	if !ok {
		t.Fatal("expected Directory() true")
	}
	if _, err := dirCli.SetContactAlias(ctx, "u-bob", "Bobby"); err != nil {
		t.Fatalf("SetContactAlias: %v", err)
	}
	if syncRes, err := dirCli.SyncDirectory(ctx, provider.SyncDirectoryRequest{IncludeContacts: true, IncludeRooms: true}); err != nil || syncRes.ContactsSynced != 2 {
		t.Fatalf("SyncDirectory: %+v err=%v", syncRes, err)
	}
	if frRes, err := dirCli.HandleFriendship(ctx, provider.HandleFriendshipRequest{ContactID: "u-bob", Action: domain.FriendshipActionAccept}); err != nil || !frRes.Handled {
		t.Fatalf("HandleFriendship: %+v err=%v", frRes, err)
	}

	roomCli, ok := handle.RoomModeration()
	if !ok {
		t.Fatal("expected RoomModeration() true")
	}
	if rm, err := roomCli.SetRoomTopic(ctx, "room-1", "Engineering"); err != nil || rm.Topic != "Engineering" {
		t.Fatalf("SetRoomTopic: %+v err=%v", rm, err)
	}
	if pinned, err := roomCli.PinMessage(ctx, provider.PinMessageRequest{TargetID: "room-1", MessageID: reply.MessageID, Pinned: true}); err != nil || !pinned {
		t.Fatalf("PinMessage: %v err=%v", pinned, err)
	}

	// 4. Publishing + UnsupportedCapability round-trip (PublishVideo disabled!)
	pubCli, ok := handle.Publishing()
	if !ok {
		t.Fatal("expected Publishing() true")
	}
	draft, err := pubCli.SaveDraft(ctx, provider.SaveDraftRequest{Kind: domain.ContentKindPost, Title: "Draft", Body: "WIP"})
	if err != nil || draft.DraftID == "" {
		t.Fatalf("SaveDraft: %+v err=%v", draft, err)
	}
	pub, err := pubCli.PublishContent(ctx, provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Title: "Launch",
		Body:  "Society v2 is live!",
		Tags:  []string{"golang", "connectrpc"},
	})
	if err != nil || pub.Status != domain.PublishStatusPublished {
		t.Fatalf("PublishContent: %+v err=%v", pub, err)
	}
	if gotPub, err := pubCli.GetPublishStatus(ctx, pub.PublicationID); err != nil || gotPub.PublicationID != pub.PublicationID {
		t.Fatalf("GetPublishStatus: %+v err=%v", gotPub, err)
	}
	// Disabled capability -> ErrUnsupportedCapability + Remediation
	_, err = pubCli.PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindVideo, Title: "Vid"})
	if !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected domain.ErrUnsupportedCapability for disabled video publish, got %v", err)
	}
	if de, ok := domain.AsDomainError(err); !ok || de.Remediation == "" {
		t.Fatalf("expected Remediation on ErrUnsupportedCapability, got %+v", err)
	}

	// 5. Engagement & Analytics
	engCli, ok := handle.Engagement()
	if !ok {
		t.Fatal("expected Engagement() true")
	}
	cmt, err := engCli.ReplyComment(ctx, provider.ReplyCommentRequest{ContentID: pub.PublicationID, Text: "Great post!"})
	if err != nil || cmt.Text != "Great post!" {
		t.Fatalf("ReplyComment: %+v err=%v", cmt, err)
	}
	pinnedCmt, err := engCli.PinComment(ctx, provider.PinCommentRequest{ContentID: pub.PublicationID, CommentID: cmt.CommentID, Pinned: true})
	if err != nil || !pinnedCmt.Pinned {
		t.Fatalf("PinComment: %+v err=%v", pinnedCmt, err)
	}
	if active, err := engCli.SetReaction(ctx, provider.SetReactionRequest{SubjectID: pub.PublicationID, SubjectKind: "content", Reaction: "like", Active: true}); err != nil || !active {
		t.Fatalf("SetReaction: %v err=%v", active, err)
	}
	anaCli, ok := handle.Analytics()
	if !ok {
		t.Fatal("expected Analytics() true")
	}
	if snap, err := anaCli.GetAccountMetrics(ctx, provider.GetAccountMetricsRequest{}); err != nil || snap.Counters["followers"] != 1200 {
		t.Fatalf("GetAccountMetrics: %+v err=%v", snap, err)
	}
	if snap, err := anaCli.GetContentMetrics(ctx, provider.GetContentMetricsRequest{ContentID: pub.PublicationID}); err != nil || snap.Counters["views"] != 3500 {
		t.Fatalf("GetContentMetrics: %+v err=%v", snap, err)
	}

	// 6. Auth (StartAuth, SubmitAuth, WatchAuth ServerStream)
	authCli, ok := handle.Auth()
	if !ok {
		t.Fatal("expected Auth() true")
	}
	step, err := authCli.StartAuth(ctx, provider.StartAuthRequest{Method: "qr"})
	if err != nil || step.Kind != domain.AuthStepKindQRCode {
		t.Fatalf("StartAuth: %+v err=%v", step, err)
	}
	watchCh, err := authCli.WatchAuth(ctx, step.SessionID)
	if err != nil {
		t.Fatalf("WatchAuth: %v", err)
	}
	var watched []domain.AuthStepKind
	for s := range watchCh {
		watched = append(watched, s.Kind)
	}
	if len(watched) != 2 || watched[1] != domain.AuthStepKindCompleted {
		t.Fatalf("unexpected WatchAuth stream: %v", watched)
	}

	// 7. Streaming Blobs (UploadBlob + Deduplication + DownloadBlob + GetBlobMeta + CreateSignedURL)
	bigPayload := bytes.Repeat([]byte("dual-stack-blob-data-"), 5000) // ~105 KiB -> multi-chunk!
	sum := sha256.Sum256(bigPayload)
	wantDigest := hex.EncodeToString(sum[:])

	upMeta, dedup, err := cli.UploadBlob(ctx, domain.BlobMeta{
		Filename:   "asset.bin",
		MimeType:   "application/octet-stream",
		BlobSHA256: wantDigest,
		SizeBytes:  int64(len(bigPayload)),
		AccountID:  "acc-iso",
	}, bytes.NewReader(bigPayload))
	if err != nil || dedup || upMeta.BlobSHA256 != wantDigest {
		t.Fatalf("UploadBlob 1st: meta=%+v dedup=%v err=%v", upMeta, dedup, err)
	}
	_, dedup2, err := cli.UploadBlob(ctx, domain.BlobMeta{Filename: "asset.bin"}, bytes.NewReader(bigPayload))
	if err != nil || !dedup2 {
		t.Fatalf("UploadBlob 2nd expected deduplicated=true, got dedup=%v err=%v", dedup2, err)
	}

	dlRC, dlMeta, err := cli.DownloadBlob(ctx, wantDigest)
	if err != nil {
		t.Fatalf("DownloadBlob: %v", err)
	}
	gotPayload, readErr := io.ReadAll(dlRC)
	_ = dlRC.Close()
	if readErr != nil || dlMeta.Filename != "asset.bin" || !bytes.Equal(gotPayload, bigPayload) {
		t.Fatalf("DownloadBlob mismatch: meta=%+v len=%d err=%v", dlMeta, len(gotPayload), readErr)
	}
	metaOnly, err := cli.GetBlobMeta(ctx, wantDigest)
	if err != nil || metaOnly.SizeBytes != int64(len(bigPayload)) {
		t.Fatalf("GetBlobMeta: %+v err=%v", metaOnly, err)
	}
	signedURL, expAt, err := cli.CreateSignedURL(ctx, wantDigest, 2*time.Minute)
	if err != nil || !strings.HasPrefix(signedURL, "https://iso.example.test/media/signed/") || expAt.IsZero() {
		t.Fatalf("CreateSignedURL: url=%q exp=%v err=%v", signedURL, expAt, err)
	}

	// NotFound domain error round-trip on missing blob
	if _, err := cli.GetBlobMeta(ctx, strings.Repeat("0", 64)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected domain.ErrNotFound for missing blob, got %v", err)
	}

	// 8. Event subscription + CURSOR_EXPIRED + HEARTBEAT
	for i := 0; i < 3; i++ {
		_, _ = h.eng.IngestEvent(ctx, domain.EventEnvelope{Topic: engine.TopicSystem.Name(), AccountID: "acc-iso", Platform: "iso"})
	}
	latestCur, _ := h.store.LatestCursor(ctx)
	_, _ = h.store.PruneEventsBefore(ctx, latestCur)

	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	frames, err := cli.SubscribeEvents(subCtx, storage.EventFilter{AccountIDs: []string{"acc-iso"}}, 1,
		sdk.WithHeartbeatInterval(30*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("SubscribeEvents: %v", err)
	}
	var sawExpired, sawReplay, sawHB bool
	for !(sawExpired && sawReplay && sawHB) {
		select {
		case f, ok := <-frames:
			if !ok {
				t.Fatalf("SubscribeEvents closed early: expired=%v replay=%v hb=%v", sawExpired, sawReplay, sawHB)
			}
			if f.Control != nil {
				switch f.Control.Kind {
				case domain.EventControlKindCursorExpired:
					sawExpired = true
				case domain.EventControlKindReplayComplete:
					sawReplay = true
				case domain.EventControlKindHeartbeat:
					sawHB = true
				}
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for control frames: expired=%v replay=%v hb=%v", sawExpired, sawReplay, sawHB)
		}
	}
	subCancel()

	// 9. Plugins CRUD + Validate + Logs + KV
	badVal, err := cli.Plugins().Validate(ctx, domain.PluginRecord{Name: "bad", Kind: domain.PluginKindJS, SourceCode: "BAD"})
	if err != nil || badVal.Valid || len(badVal.Diagnostics) == 0 {
		t.Fatalf("Plugins().Validate bad: %+v err=%v", badVal, err)
	}
	savedPlg, err := cli.Plugins().Save(ctx, domain.PluginRecord{
		PluginID:     "iso-bot",
		Name:         "Iso Bot",
		Kind:         domain.PluginKindJS,
		Enabled:      true,
		Permissions:  []domain.PluginPermission{domain.PluginPermissionReadEvents, domain.PluginPermissionHTTPOutbound},
		AllowedHosts: []string{"api.example.com"},
		SourceCode:   "function main() {}",
	})
	if err != nil || savedPlg.PluginID != "iso-bot" || !slices.Equal(savedPlg.AllowedHosts, []string{"api.example.com"}) {
		t.Fatalf("Plugins().Save: %+v err=%v", savedPlg, err)
	}
	if _, err := cli.Plugins().SetKV(ctx, "iso-bot", "state", `{"ok":true}`); err != nil {
		t.Fatalf("SetKV: %v", err)
	}
	if kvs, err := cli.Plugins().ListKV(ctx, "iso-bot", "", 10); err != nil || len(kvs) != 1 {
		t.Fatalf("ListKV: %+v err=%v", kvs, err)
	}
	if logs, err := cli.Plugins().Logs(ctx, "iso-bot", "", 0, 10); err != nil || len(logs) != 1 {
		t.Fatalf("Logs: %+v err=%v", logs, err)
	}
	if err := cli.Plugins().Delete(ctx, "iso-bot", true); err != nil {
		t.Fatalf("DeletePlugin: %v", err)
	}
}

func TestDualStackIsomorphismLocalAndConnectSDK(t *testing.T) {
	t.Parallel()

	t.Run("local", func(t *testing.T) {
		t.Parallel()
		h := newIsoHarness(t)
		cli := sdk.NewLocal(h.eng)
		defer cli.Close(context.Background())
		runDualStackSuite(t, cli, h)
	})

	t.Run("connect_remote", func(t *testing.T) {
		t.Parallel()
		h := newIsoHarness(t)

		tr, err := httptransport.Listen("127.0.0.1:0")
		if err != nil {
			t.Fatalf("httptransport.Listen: %v", err)
		}
		srv, err := connectrpc.NewServer(
			h.eng,
			connectrpc.WithAuth(connectrpc.AuthConfig{
				StaticKeys:  []connectrpc.StaticAPIKey{{KeyID: "sdk-key", Token: "secret-sdk-key", Scopes: []string{"*"}}},
				RequireAuth: true,
				Now:         h.clock.Now,
			}),
			connectrpc.WithServerOptions(server.WithTransports(tr)),
		)
		if err != nil {
			_ = tr.Close(context.Background())
			t.Fatalf("connectrpc.NewServer: %v", err)
		}

		srvCtx, srvCancel := context.WithCancel(context.Background())
		serveDone := make(chan struct{})
		go func() {
			defer close(serveDone)
			_ = srv.Serve(srvCtx)
		}()
		t.Cleanup(func() {
			drainCtx, drainCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer drainCancel()
			_ = srv.Drain(drainCtx)
			srvCancel()
			<-serveDone
		})

		endpoint := "http://" + tr.Addr()

		// First verify wrong API key fails with domain.ErrPermissionDenied
		badCli, err := connectsdk.Dial(context.Background(), endpoint, connectsdk.WithAPIKey("wrong-key"))
		if err != nil {
			t.Fatalf("Dial badCli: %v", err)
		}
		if _, err := badCli.Providers().List(context.Background(), engine.ProviderFilter{}); !errors.Is(err, domain.ErrPermissionDenied) {
			t.Fatalf("expected domain.ErrPermissionDenied on wrong API key, got %v", err)
		}
		_ = badCli.Close(context.Background())

		// Dial with valid API key, custom timeout, custom headers, and chunk size
		cli, err := connectsdk.Dial(
			context.Background(),
			endpoint,
			connectsdk.WithAPIKey("secret-sdk-key"),
			connectsdk.WithTimeout(5*time.Second),
			connectsdk.WithHeaders(map[string]string{"x-client-app": "isomorphism-test"}),
			connectsdk.WithUploadChunkSize(16*1024),
		)
		if err != nil {
			t.Fatalf("connectsdk.Dial: %v", err)
		}
		defer cli.Close(context.Background())

		runDualStackSuite(t, cli, h)
	})

	t.Run("connect_with_custom_http_client", func(t *testing.T) {
		t.Parallel()
		h := newIsoHarness(t)

		tr, err := httptransport.Listen("127.0.0.1:0")
		if err != nil {
			t.Fatalf("httptransport.Listen: %v", err)
		}
		srv, err := connectrpc.NewServer(h.eng, connectrpc.WithServerOptions(server.WithTransports(tr)))
		if err != nil {
			_ = tr.Close(context.Background())
			t.Fatalf("connectrpc.NewServer: %v", err)
		}
		srvCtx, srvCancel := context.WithCancel(context.Background())
		serveDone := make(chan struct{})
		go func() {
			defer close(serveDone)
			_ = srv.Serve(srvCtx)
		}()
		t.Cleanup(func() {
			drainCtx, drainCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer drainCancel()
			_ = srv.Drain(drainCtx)
			srvCancel()
			<-serveDone
		})

		customHC := &http.Client{
			Transport: &http.Transport{
				Proxy:              nil,
				DisableCompression: true,
			},
		}
		cli, err := connectsdk.Dial(
			context.Background(),
			"http://"+tr.Addr(),
			connectsdk.WithHTTPClient(customHC),
			connectsdk.WithTimeout(5*time.Second),
		)
		if err != nil {
			t.Fatalf("Dial with custom http.Client: %v", err)
		}
		defer cli.Close(context.Background())

		provs, err := cli.Providers().List(context.Background(), engine.ProviderFilter{})
		if err != nil || len(provs) != 1 {
			t.Fatalf("ListProviders via custom http.Client: %+v err=%v", provs, err)
		}
	})
}
