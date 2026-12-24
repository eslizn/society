package bridge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/pipeline"
	argossec "github.com/argos-io/argos/core/security"
	"github.com/argos-io/argos/core/transport"
	"github.com/argos-io/argos/plugin/codec/mcp"
	httptransport "github.com/argos-io/argos/plugin/transport/http"
	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/plugin/builtin"
	mcpbridge "github.com/eslizn/society/plugin/mcp/bridge"
)

// -----------------------------------------------------------------------------
// Self-contained thread-safe in-memory Store & full-port Provider/Driver fake
// -----------------------------------------------------------------------------

type memStore struct {
	mu         sync.RWMutex
	accounts   map[string]domain.Account
	events     []domain.EventEnvelope
	nextCursor int64
	blobs      map[string][]byte
	blobMeta   map[string]domain.BlobMeta
	plugins    map[string]domain.PluginRecord
	pluginKV   map[string]map[string]storage.PluginKVEntry
	configs    map[string][]storage.ConfigRevision
	idem       map[string]domain.IdempotencyRecord
	nodes      map[string]domain.RemoteNodeInfo
	apiKeys    map[string]storage.APIKeyRecord
	schedules  map[string]storage.ScheduleRecord
	drafts     map[string]domain.ContentDraft
	records    map[string]map[string]storage.RecordEntry
}

func newMemStore() *memStore {
	return &memStore{
		accounts:  make(map[string]domain.Account),
		blobs:     make(map[string][]byte),
		blobMeta:  make(map[string]domain.BlobMeta),
		plugins:   make(map[string]domain.PluginRecord),
		pluginKV:  make(map[string]map[string]storage.PluginKVEntry),
		configs:   make(map[string][]storage.ConfigRevision),
		idem:      make(map[string]domain.IdempotencyRecord),
		nodes:     make(map[string]domain.RemoteNodeInfo),
		apiKeys:   make(map[string]storage.APIKeyRecord),
		schedules: make(map[string]storage.ScheduleRecord),
		drafts:    make(map[string]domain.ContentDraft),
		records:   make(map[string]map[string]storage.RecordEntry),
	}
}

func (s *memStore) CreateAccount(_ context.Context, acc domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.accounts[acc.AccountID]; exists {
		return domain.ErrAlreadyExists
	}
	s.accounts[acc.AccountID] = acc
	return nil
}
func (s *memStore) GetAccount(_ context.Context, id string) (domain.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	acc, ok := s.accounts[id]
	if !ok {
		return domain.Account{}, domain.ErrNotFound
	}
	return acc, nil
}
func (s *memStore) UpdateAccount(_ context.Context, acc domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[acc.AccountID]; !ok {
		return domain.ErrNotFound
	}
	s.accounts[acc.AccountID] = acc
	return nil
}
func (s *memStore) DeleteAccount(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.accounts, id)
	return nil
}
func (s *memStore) ListAccounts(_ context.Context, filter storage.AccountFilter) ([]domain.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Account
	for _, acc := range s.accounts {
		if filter.Platform != "" && acc.Platform != filter.Platform {
			continue
		}
		if filter.ProviderID != "" && acc.ProviderID != filter.ProviderID {
			continue
		}
		if filter.Status != "" && acc.Status != filter.Status {
			continue
		}
		if filter.NodeID != "" && acc.NodeID != filter.NodeID {
			continue
		}
		out = append(out, acc)
	}
	slices.SortFunc(out, func(a, b domain.Account) int { return strings.Compare(a.AccountID, b.AccountID) })
	return out, nil
}
func (s *memStore) AppendEvent(_ context.Context, ev domain.EventEnvelope) (domain.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextCursor++
	ev.Cursor = s.nextCursor
	s.events = append(s.events, ev)
	return ev, nil
}
func (s *memStore) ListEventsAfter(_ context.Context, after int64, filter storage.EventFilter, limit int) ([]domain.EventEnvelope, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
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
func (s *memStore) EarliestCursor(_ context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.events) == 0 {
		return 0, nil
	}
	return s.events[0].Cursor, nil
}
func (s *memStore) LatestCursor(_ context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.nextCursor, nil
}
func (s *memStore) PruneEventsBefore(_ context.Context, _ int64) (int64, error) { return 0, nil }
func (s *memStore) PutBlob(_ context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobs[meta.BlobSHA256] = bytes.Clone(data)
	s.blobMeta[meta.BlobSHA256] = meta
	return meta, false, nil
}
func (s *memStore) GetBlob(_ context.Context, sha string) (io.ReadCloser, domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	data, ok := s.blobs[sha]
	if !ok {
		return nil, domain.BlobMeta{}, domain.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), s.blobMeta[sha], nil
}
func (s *memStore) GetBlobMeta(_ context.Context, sha string) (domain.BlobMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	meta, ok := s.blobMeta[sha]
	if !ok {
		return domain.BlobMeta{}, domain.ErrNotFound
	}
	return meta, nil
}
func (s *memStore) DeleteBlob(_ context.Context, sha string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, sha)
	delete(s.blobMeta, sha)
	return nil
}
func (s *memStore) SavePlugin(_ context.Context, rec domain.PluginRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plugins[rec.PluginID] = rec
	return nil
}
func (s *memStore) GetPlugin(_ context.Context, id string) (domain.PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.plugins[id]
	if !ok {
		return domain.PluginRecord{}, domain.ErrNotFound
	}
	return rec, nil
}
func (s *memStore) DeletePlugin(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.plugins, id)
	return nil
}
func (s *memStore) ListPlugins(_ context.Context, filter storage.PluginFilter) ([]domain.PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.PluginRecord
	for _, rec := range s.plugins {
		if filter.Kind != "" && rec.Kind != filter.Kind {
			continue
		}
		if filter.Enabled != nil && rec.Enabled != *filter.Enabled {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}
func (s *memStore) GetPluginKV(_ context.Context, _, _ string) (storage.PluginKVEntry, error) {
	return storage.PluginKVEntry{}, domain.ErrNotFound
}
func (s *memStore) SetPluginKV(_ context.Context, p, k, v string, now time.Time) (storage.PluginKVEntry, error) {
	return storage.PluginKVEntry{PluginID: p, Key: k, ValueJSON: v, UpdatedAt: now}, nil
}
func (s *memStore) DeletePluginKV(_ context.Context, _, _ string) error { return nil }
func (s *memStore) ListPluginKV(_ context.Context, _, _ string, _ int) ([]storage.PluginKVEntry, error) {
	return nil, nil
}
func (s *memStore) PurgePluginKV(_ context.Context, _ string) error { return nil }
func (s *memStore) GetConfig(_ context.Context, _ string) (storage.ConfigRevision, error) {
	return storage.ConfigRevision{}, domain.ErrNotFound
}
func (s *memStore) SetConfig(_ context.Context, k, v, by string, now time.Time) (storage.ConfigRevision, error) {
	return storage.ConfigRevision{Key: k, ValueJSON: v, UpdatedBy: by, UpdatedAt: now}, nil
}
func (s *memStore) DeleteConfig(_ context.Context, _ string) error { return nil }
func (s *memStore) ListConfig(_ context.Context, _ string) ([]storage.ConfigRevision, error) {
	return nil, nil
}
func (s *memStore) ListConfigHistory(_ context.Context, _ string, _ int) ([]storage.ConfigRevision, error) {
	return nil, nil
}
func (s *memStore) GetIdempotency(_ context.Context, key string, now time.Time) (domain.IdempotencyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.idem[key]
	if !ok || rec.IsExpired(now) {
		return domain.IdempotencyRecord{}, domain.ErrNotFound
	}
	return rec, nil
}
func (s *memStore) PutIdempotency(_ context.Context, rec domain.IdempotencyRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idem[rec.Key] = rec
	return nil
}
func (s *memStore) PruneExpiredIdempotency(_ context.Context, _ time.Time) (int64, error) { return 0, nil }
func (s *memStore) UpsertRemoteNode(_ context.Context, _ domain.RemoteNodeInfo) error      { return nil }
func (s *memStore) GetRemoteNode(_ context.Context, _ string) (domain.RemoteNodeInfo, error) {
	return domain.RemoteNodeInfo{}, domain.ErrNotFound
}
func (s *memStore) DeleteRemoteNode(_ context.Context, _ string) error { return nil }
func (s *memStore) ListRemoteNodes(_ context.Context, _ storage.RemoteNodeFilter) ([]domain.RemoteNodeInfo, error) {
	return nil, nil
}
func (s *memStore) SaveAPIKey(_ context.Context, _ storage.APIKeyRecord) error { return nil }
func (s *memStore) GetAPIKey(_ context.Context, _ string) (storage.APIKeyRecord, error) {
	return storage.APIKeyRecord{}, domain.ErrNotFound
}
func (s *memStore) GetAPIKeyByHash(_ context.Context, _ string) (storage.APIKeyRecord, error) {
	return storage.APIKeyRecord{}, domain.ErrNotFound
}
func (s *memStore) DeleteAPIKey(_ context.Context, _ string) error                   { return nil }
func (s *memStore) ListAPIKeys(_ context.Context) ([]storage.APIKeyRecord, error)    { return nil, nil }
func (s *memStore) SaveSchedule(_ context.Context, _ storage.ScheduleRecord) error   { return nil }
func (s *memStore) GetSchedule(_ context.Context, _ string) (storage.ScheduleRecord, error) {
	return storage.ScheduleRecord{}, domain.ErrNotFound
}
func (s *memStore) DeleteSchedule(_ context.Context, _ string) error { return nil }
func (s *memStore) ListSchedules(_ context.Context, _ string) ([]storage.ScheduleRecord, error) {
	return nil, nil
}
func (s *memStore) ListDueSchedules(_ context.Context, _ time.Time, _ int) ([]storage.ScheduleRecord, error) {
	return nil, nil
}
func (s *memStore) SaveDraft(_ context.Context, _ domain.ContentDraft) error { return nil }
func (s *memStore) GetDraft(_ context.Context, _, _ string) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.ErrNotFound
}
func (s *memStore) DeleteDraft(_ context.Context, _, _ string) error { return nil }
func (s *memStore) ListDrafts(_ context.Context, _ string) ([]domain.ContentDraft, error) {
	return nil, nil
}
func (s *memStore) PutRecord(_ context.Context, _, _, _ string, _ time.Time) error { return nil }
func (s *memStore) GetRecord(_ context.Context, _, _ string) (storage.RecordEntry, error) {
	return storage.RecordEntry{}, domain.ErrNotFound
}
func (s *memStore) DeleteRecord(_ context.Context, _, _ string) error { return nil }
func (s *memStore) ListRecords(_ context.Context, _, _ string, _ int) ([]storage.RecordEntry, error) {
	return nil, nil
}
func (s *memStore) Ping(_ context.Context) error { return nil }
func (s *memStore) Close() error                 { return nil }

var _ storage.Store = (*memStore)(nil)

type mockFactory struct {
	mu      sync.Mutex
	drivers map[string]*mockDriver
}

func newMockFactory() *mockFactory {
	return &mockFactory{drivers: make(map[string]*mockDriver)}
}

func (f *mockFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:        "mock.memory",
		Platform:    "mock",
		DisplayName: "Mock Memory",
		StaticCaps: capability.NewSet(
			capability.MessagingSend,
			capability.MessagingReply,
			capability.MessagingHistory,
			capability.DirectoryTargets,
			capability.PublishText,
			capability.PublishDelete,
			capability.EngageCommentsRead,
			capability.EngageCommentsReply,
			capability.EngageCommentsDelete,
			capability.AnalyticsAccount,
		),
	}
}

func (f *mockFactory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	d := &mockDriver{
		desc:      f.Descriptor(),
		accountID: cfg.AccountID,
		platform:  cfg.Platform,
		host:      host,
		eventsCh:  make(chan domain.EventEnvelope, 8),
		targets: []domain.Target{
			{TargetID: "room-general", AccountID: cfg.AccountID, Platform: cfg.Platform, Kind: domain.TargetKindRoom, Name: "General"},
		},
		messages: []domain.Message{
			{MessageID: "m-1", AccountID: cfg.AccountID, TargetID: "room-general", Kind: domain.MessageKindText, Text: "hello from history"},
		},
		comments: []domain.Comment{
			{CommentID: "c-1", AccountID: cfg.AccountID, ContentID: "post-1", AuthorName: "Alice", Text: "great post!"},
		},
	}
	f.mu.Lock()
	f.drivers[cfg.AccountID] = d
	f.mu.Unlock()
	return d, nil
}

func (f *mockFactory) driver(id string) *mockDriver {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.drivers[id]
}

type mockDriver struct {
	desc      provider.ProviderDescriptor
	accountID string
	platform  string
	host      provider.HostServices
	eventsCh  chan domain.EventEnvelope

	mu         sync.Mutex
	targets    []domain.Target
	messages   []domain.Message
	comments   []domain.Comment
	sentCount  int
	pubCount   int
	delPubIDs  []string
	delCmtIDs  []string
}

func (d *mockDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d *mockDriver) Start(context.Context) error             { return nil }
func (d *mockDriver) Stop(context.Context) error              { return nil }
func (d *mockDriver) Health(context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline}
}
func (d *mockDriver) ResolveCapabilities(context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}
func (d *mockDriver) Events() <-chan domain.EventEnvelope { return d.eventsCh }

func (d *mockDriver) SendMessage(_ context.Context, req provider.SendMessageRequest) (domain.Message, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sentCount++
	msg := domain.Message{
		MessageID:  fmt.Sprintf("sent-%d", d.sentCount),
		AccountID:  d.accountID,
		Platform:   d.platform,
		TargetID:   req.TargetID,
		Kind:       req.Kind,
		Text:       req.Text,
		IsOutgoing: true,
		Timestamp:  d.host.Now(),
	}
	d.messages = append(d.messages, msg)
	return msg, nil
}
func (d *mockDriver) ReplyMessage(context.Context, provider.ReplyMessageRequest) (domain.Message, error) {
	return domain.Message{}, domain.ErrUnsupportedCapability
}
func (d *mockDriver) RecallMessage(context.Context, provider.RecallMessageRequest) error {
	return domain.ErrUnsupportedCapability
}
func (d *mockDriver) EditMessage(context.Context, provider.EditMessageRequest) (domain.Message, error) {
	return domain.Message{}, domain.ErrUnsupportedCapability
}
func (d *mockDriver) ForwardMessage(context.Context, provider.ForwardMessageRequest) ([]domain.Message, error) {
	return nil, domain.ErrUnsupportedCapability
}
func (d *mockDriver) ListMessages(_ context.Context, req provider.ListMessagesRequest) (provider.ListMessagesResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []domain.Message
	for _, m := range d.messages {
		if req.TargetID == "" || m.TargetID == req.TargetID {
			out = append(out, m)
		}
	}
	return provider.ListMessagesResult{Messages: out}, nil
}
func (d *mockDriver) MarkRead(context.Context, provider.MarkReadRequest) error {
	return domain.ErrUnsupportedCapability
}
func (d *mockDriver) ListTargets(_ context.Context, _ provider.ListTargetsRequest) (provider.ListTargetsResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return provider.ListTargetsResult{Targets: slices.Clone(d.targets)}, nil
}
func (d *mockDriver) GetContact(context.Context, string) (domain.Contact, error) {
	return domain.Contact{}, domain.ErrUnsupportedCapability
}
func (d *mockDriver) SearchContacts(context.Context, provider.SearchContactsRequest) (provider.SearchContactsResult, error) {
	return provider.SearchContactsResult{}, domain.ErrUnsupportedCapability
}
func (d *mockDriver) SetContactAlias(context.Context, string, string) (domain.Contact, error) {
	return domain.Contact{}, domain.ErrUnsupportedCapability
}
func (d *mockDriver) SyncDirectory(context.Context, provider.SyncDirectoryRequest) (provider.SyncDirectoryResult, error) {
	return provider.SyncDirectoryResult{}, domain.ErrUnsupportedCapability
}
func (d *mockDriver) HandleFriendship(context.Context, provider.HandleFriendshipRequest) (provider.HandleFriendshipResult, error) {
	return provider.HandleFriendshipResult{}, domain.ErrUnsupportedCapability
}
func (d *mockDriver) PublishContent(_ context.Context, req provider.PublishContentRequest) (domain.Publication, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pubCount++
	return domain.Publication{
		PublicationID: fmt.Sprintf("pub-%d", d.pubCount),
		AccountID:     d.accountID,
		Platform:      d.platform,
		Kind:          req.Kind,
		Status:        domain.PublishStatusPublished,
		Title:         req.Title,
		Body:          req.Body,
		PublishedAt:   d.host.Now(),
	}, nil
}
func (d *mockDriver) SaveDraft(context.Context, provider.SaveDraftRequest) (domain.ContentDraft, error) {
	return domain.ContentDraft{}, domain.ErrUnsupportedCapability
}
func (d *mockDriver) SchedulePublish(context.Context, provider.SchedulePublishRequest) (domain.Publication, error) {
	return domain.Publication{}, domain.ErrUnsupportedCapability
}
func (d *mockDriver) GetPublishStatus(context.Context, string) (domain.Publication, error) {
	return domain.Publication{}, domain.ErrUnsupportedCapability
}
func (d *mockDriver) DeletePublication(_ context.Context, req provider.DeletePublicationRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.delPubIDs = append(d.delPubIDs, req.PublicationID)
	return nil
}
func (d *mockDriver) ListComments(_ context.Context, req provider.ListCommentsRequest) (provider.ListCommentsResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []domain.Comment
	for _, c := range d.comments {
		if req.ContentID == "" || c.ContentID == req.ContentID {
			out = append(out, c)
		}
	}
	return provider.ListCommentsResult{Comments: out}, nil
}
func (d *mockDriver) ReplyComment(_ context.Context, req provider.ReplyCommentRequest) (domain.Comment, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := domain.Comment{
		CommentID:       fmt.Sprintf("c-reply-%d", len(d.comments)+1),
		AccountID:       d.accountID,
		Platform:        d.platform,
		ContentID:       req.ContentID,
		ParentCommentID: req.ParentCommentID,
		Text:            req.Text,
		CreatedAt:       d.host.Now(),
	}
	d.comments = append(d.comments, c)
	return c, nil
}
func (d *mockDriver) DeleteComment(_ context.Context, req provider.DeleteCommentRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.delCmtIDs = append(d.delCmtIDs, req.CommentID)
	return nil
}
func (d *mockDriver) PinComment(context.Context, provider.PinCommentRequest) (domain.Comment, error) {
	return domain.Comment{}, domain.ErrUnsupportedCapability
}
func (d *mockDriver) SetReaction(context.Context, provider.SetReactionRequest) (bool, error) {
	return false, domain.ErrUnsupportedCapability
}
func (d *mockDriver) GetAccountMetrics(_ context.Context, _ provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	return domain.MetricSnapshot{
		SubjectID:  d.accountID,
		AccountID:  d.accountID,
		Platform:   d.platform,
		CapturedAt: d.host.Now(),
		Counters:   map[string]float64{"followers": 1234, "impressions": 9876},
	}, nil
}
func (d *mockDriver) GetContentMetrics(context.Context, provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	return domain.MetricSnapshot{}, domain.ErrUnsupportedCapability
}

// -----------------------------------------------------------------------------
// Raw Streamable HTTP JSON-RPC helper
// -----------------------------------------------------------------------------

type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    any    `json:"data,omitempty"`
	} `json:"error,omitempty"`
}

type toolCallResult struct {
	IsError           bool `json:"isError"`
	StructuredContent map[string]any `json:"structuredContent"`
	Content           []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

func postMCP(t *testing.T, url, sessionID, principalHeader string, payload map[string]any) (*http.Response, rpcResp) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if sessionID != "" {
		req.Header.Set(mcp.HeaderMCPSessionID, sessionID)
	}
	if principalHeader != "" {
		req.Header.Set("X-Test-Principal", principalHeader)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /mcp: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	var parsed rpcResp
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &parsed); err != nil {
			t.Fatalf("unmarshal JSON-RPC response (%s): %v", string(body), err)
		}
	}
	return resp, parsed
}

func callTool(t *testing.T, url, sessionID, principalHeader, toolName string, args map[string]any) (rpcResp, toolCallResult) {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	_, rpc := postMCP(t, url, sessionID, principalHeader, map[string]any{
		"jsonrpc": "2.0",
		"id":      100,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      toolName,
			"arguments": args,
		},
	})
	var res toolCallResult
	if len(rpc.Result) > 0 {
		if err := json.Unmarshal(rpc.Result, &res); err != nil {
			t.Fatalf("unmarshal toolCallResult (%s): %v", string(rpc.Result), err)
		}
	}
	return rpc, res
}

// -----------------------------------------------------------------------------
// End-to-end Streamable HTTP MCP Bridge Tests
// -----------------------------------------------------------------------------

func TestMCPBridgeEndToEnd(t *testing.T) {
	t.Parallel()

	store := newMemStore()
	nowMu := sync.Mutex{}
	nowVal := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return nowVal
	}

	eng, err := engine.New(engine.Options{
		Store: store,
		Now:   nowFn,
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Shutdown(context.Background()) })

	fac := newMockFactory()
	if _, err := eng.RegisterProvider(nil, fac); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	// Create writable account and read-only account.
	ctx := context.Background()
	for _, spec := range []struct {
		id    string
		write bool
	}{
		{"acc-write", true},
		{"acc-ro", false},
	} {
		if _, err := eng.CreateAccount(ctx, engine.CreateAccountRequest{
			AccountID:    spec.id,
			ProviderID:   "mock.memory",
			DisplayName:  spec.id,
			WriteEnabled: spec.write,
		}); err != nil {
			t.Fatalf("CreateAccount(%s): %v", spec.id, err)
		}
		if _, err := eng.StartAccount(ctx, spec.id); err != nil {
			t.Fatalf("StartAccount(%s): %v", spec.id, err)
		}
	}

	// Register a persisted JS plugin and default builtin registry for list_plugins.
	if err := store.SavePlugin(ctx, domain.PluginRecord{
		PluginID:   "js.welcome",
		Name:       "Welcome Bot",
		Kind:       domain.PluginKindJS,
		Enabled:    true,
		SourceCode: "SECRET_SOURCE_SHOULD_NOT_LEAK",
	}); err != nil {
		t.Fatalf("SavePlugin: %v", err)
	}
	builtinReg, err := builtin.DefaultRegistry(eng.RootScope().Child("builtin"), eng)
	if err != nil {
		t.Fatalf("DefaultRegistry: %v", err)
	}
	if err := builtinReg.Enable(builtin.ComplianceFilterID, nil); err != nil {
		t.Fatalf("Enable compliance_filter: %v", err)
	}

	// Auth filter for testing PrincipalAgent vs PrincipalHuman via X-Test-Principal header.
	authFilter := pipeline.FilterSpec{
		Name:     "test-principal-auth",
		Priority: pipeline.PriorityAuthN,
		Stages:   []pipeline.Stage{pipeline.StageServer},
		Interceptor: pipeline.FuncInterceptor{
			Unary: func(next pipeline.Handler) pipeline.Handler {
				return func(ctx context.Context, req *message.Envelope) (*message.Envelope, error) {
					if req != nil {
						switch req.Meta.Get("x-test-principal") {
						case "human":
							ctx = argossec.WithIdentity(ctx, &argossec.Identity{
								Subject: "operator-1",
								Type:    argossec.PrincipalHuman,
							})
						case "agent":
							ctx = argossec.WithIdentity(ctx, &argossec.Identity{
								Subject: "llm-agent-1",
								Type:    argossec.PrincipalAgent,
							})
						}
					}
					return next(ctx, req)
				}
			},
		},
	}

	// Configurable ApprovalHook for PrincipalAgent destructive calls.
	var allowDestructive atomic.Bool
	var hookCalls atomic.Int32
	var lastHookTool atomic.Value

	httpSrv, err := httptransport.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("httptransport.Listen: %v", err)
	}
	t.Cleanup(func() { _ = httpSrv.Close(context.Background()) })

	br, err := mcpbridge.NewBridge(mcpbridge.Options{
		Engine:          eng,
		BuiltinRegistry: builtinReg,
		Transports:      []transport.ServerTransport{httpSrv},
		ExtraFilters:    []pipeline.FilterSpec{authFilter},
		ServerName:      "society-test-mcp",
		ServerVersion:   "2.0.0-test",
		ApprovalHook: func(_ context.Context, toolName string, args map[string]any) error {
			hookCalls.Add(1)
			lastHookTool.Store(toolName)
			if !allowDestructive.Load() {
				return errors.New("human approval denied")
			}
			if _, ok := args["account_id"]; !ok {
				return errors.New("missing account_id in approval args")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}

	srvCtx, cancelSrv := context.WithCancel(t.Context())
	defer cancelSrv()
	go func() { _ = br.Serve(srvCtx) }()

	mcpURL := "http://" + httpSrv.Addr() + "/mcp"

	// 1. initialize
	httpResp, initRPC := postMCP(t, mcpURL, "", "agent", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": mcp.MCPProtocolVersion},
	})
	if httpResp.StatusCode != http.StatusOK || initRPC.Error != nil {
		t.Fatalf("initialize failed: status=%d err=%+v", httpResp.StatusCode, initRPC.Error)
	}
	sessionID := httpResp.Header.Get("Mcp-Session-Id")
	if sessionID == "" {
		t.Fatalf("expected Mcp-Session-Id header from initialize")
	}
	var initBody map[string]any
	if err := json.Unmarshal(initRPC.Result, &initBody); err != nil {
		t.Fatalf("unmarshal initialize result: %v", err)
	}
	srvInfo := initBody["serverInfo"].(map[string]any)
	if srvInfo["name"] != "society-test-mcp" {
		t.Fatalf("unexpected serverInfo: %+v", srvInfo)
	}

	// 2. tools/list — verify all projected tools & destructive vs readOnly annotations.
	_, listRPC := postMCP(t, mcpURL, sessionID, "agent", map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
		"params":  map[string]any{},
	})
	if listRPC.Error != nil {
		t.Fatalf("tools/list failed: %+v", listRPC.Error)
	}
	var listBody struct {
		Tools []mcp.ToolDefinition `json:"tools"`
	}
	if err := json.Unmarshal(listRPC.Result, &listBody); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	byName := make(map[string]mcp.ToolDefinition, len(listBody.Tools))
	for _, td := range listBody.Tools {
		byName[td.Name] = td
	}

	readOnlyTools := []string{
		"list_providers", "list_accounts", "get_capabilities", "list_targets",
		"list_messages", "list_comments", "get_account_metrics", "list_plugins",
	}
	for _, name := range readOnlyTools {
		td, ok := byName[name]
		if !ok {
			t.Fatalf("missing read-only tool %q in tools/list", name)
		}
		if !td.Annotations.ReadOnlyHint || td.Annotations.DestructiveHint {
			t.Errorf("tool %q annotations wrong: %+v", name, td.Annotations)
		}
	}

	destructiveTools := []string{
		"send_message", "publish_content", "delete_publication", "reply_comment", "delete_comment",
	}
	for _, name := range destructiveTools {
		td, ok := byName[name]
		if !ok {
			t.Fatalf("missing destructive tool %q in tools/list", name)
		}
		if td.Annotations.ReadOnlyHint || !td.Annotations.DestructiveHint {
			t.Errorf("tool %q should be destructive: %+v", name, td.Annotations)
		}
	}

	// 3. Read-only tools/call (must NOT trigger ApprovalHook!).
	_, providersRes := callTool(t, mcpURL, sessionID, "agent", "list_providers", nil)
	if providersRes.IsError || len(providersRes.StructuredContent["providers"].([]any)) != 1 {
		t.Fatalf("list_providers unexpected result: %+v", providersRes)
	}

	_, accountsRes := callTool(t, mcpURL, sessionID, "agent", "list_accounts", nil)
	if accountsRes.IsError || len(accountsRes.StructuredContent["accounts"].([]any)) != 2 {
		t.Fatalf("list_accounts unexpected result: %+v", accountsRes)
	}

	_, capRORes := callTool(t, mcpURL, sessionID, "agent", "get_capabilities", map[string]any{"account_id": "acc-ro"})
	if capRORes.IsError {
		t.Fatalf("get_capabilities(acc-ro) failed: %+v", capRORes)
	}
	if reasons, ok := capRORes.StructuredContent["disabled_reasons"].(map[string]any); !ok || reasons[string(capability.MessagingSend)] == nil {
		t.Fatalf("expected messaging.send disabled reason for read-only acc-ro, got %+v", capRORes.StructuredContent)
	}

	_, targetsRes := callTool(t, mcpURL, sessionID, "agent", "list_targets", map[string]any{"account_id": "acc-write"})
	if targetsRes.IsError || len(targetsRes.StructuredContent["targets"].([]any)) != 1 {
		t.Fatalf("list_targets failed: %+v", targetsRes)
	}

	_, msgsRes := callTool(t, mcpURL, sessionID, "agent", "list_messages", map[string]any{"account_id": "acc-write", "target_id": "room-general"})
	if msgsRes.IsError || len(msgsRes.StructuredContent["messages"].([]any)) != 1 {
		t.Fatalf("list_messages failed: %+v", msgsRes)
	}

	_, commentsRes := callTool(t, mcpURL, sessionID, "agent", "list_comments", map[string]any{"account_id": "acc-write", "content_id": "post-1"})
	if commentsRes.IsError || len(commentsRes.StructuredContent["comments"].([]any)) != 1 {
		t.Fatalf("list_comments failed: %+v", commentsRes)
	}

	_, metricsRes := callTool(t, mcpURL, sessionID, "agent", "get_account_metrics", map[string]any{"account_id": "acc-write"})
	if metricsRes.IsError {
		t.Fatalf("get_account_metrics failed: %+v", metricsRes)
	}

	_, pluginsRes := callTool(t, mcpURL, sessionID, "agent", "list_plugins", nil)
	if pluginsRes.IsError {
		t.Fatalf("list_plugins failed: %+v", pluginsRes)
	}
	if strings.Contains(pluginsRes.Content[0].Text, "SECRET_SOURCE_SHOULD_NOT_LEAK") {
		t.Fatalf("list_plugins leaked plugin source code!")
	}
	if len(pluginsRes.StructuredContent["plugins"].([]any)) != 6 { // 1 JS + 5 builtins
		t.Fatalf("expected 6 combined plugins, got %+v", pluginsRes.StructuredContent["plugins"])
	}

	if hookCalls.Load() != 0 {
		t.Fatalf("read-only tools must not invoke ApprovalHook, got %d calls", hookCalls.Load())
	}

	// 4. Destructive tool call by PrincipalAgent -> REJECTED by ApprovalHook.
	allowDestructive.Store(false)
	_, deniedRes := callTool(t, mcpURL, sessionID, "agent", "send_message", map[string]any{
		"account_id": "acc-write",
		"target_id":  "room-general",
		"text":       "should be blocked by approval hook",
	})
	if !deniedRes.IsError {
		t.Fatalf("expected send_message to be denied by ApprovalHook, got %+v", deniedRes)
	}
	if deniedRes.StructuredContent["code"] != "permission_denied" {
		t.Fatalf("expected permission_denied code, got %+v", deniedRes.StructuredContent)
	}
	if hookCalls.Load() != 1 || lastHookTool.Load() != "send_message" {
		t.Fatalf("expected ApprovalHook called once for send_message, got calls=%d last=%v", hookCalls.Load(), lastHookTool.Load())
	}
	if fac.driver("acc-write").sentCount != 0 {
		t.Fatalf("driver must not execute send_message when ApprovalHook rejects")
	}

	// 5. Destructive tool call by PrincipalAgent -> APPROVED by ApprovalHook.
	allowDestructive.Store(true)
	_, approvedRes := callTool(t, mcpURL, sessionID, "agent", "send_message", map[string]any{
		"account_id": "acc-write",
		"target_id":  "room-general",
		"text":       "approved agent message",
	})
	if approvedRes.IsError {
		t.Fatalf("expected approved send_message to succeed, got %+v", approvedRes)
	}
	if fac.driver("acc-write").sentCount != 1 {
		t.Fatalf("expected 1 sent message, got %d", fac.driver("acc-write").sentCount)
	}

	// Test publish_content, reply_comment, delete_publication, delete_comment while approved.
	_, pubRes := callTool(t, mcpURL, sessionID, "agent", "publish_content", map[string]any{
		"account_id": "acc-write",
		"title":      "MCP Post",
		"body":       "Hello from MCP",
	})
	if pubRes.IsError {
		t.Fatalf("publish_content failed: %+v", pubRes)
	}
	_, repRes := callTool(t, mcpURL, sessionID, "agent", "reply_comment", map[string]any{
		"account_id": "acc-write",
		"content_id": "post-1",
		"text":       "Thanks!",
	})
	if repRes.IsError {
		t.Fatalf("reply_comment failed: %+v", repRes)
	}
	_, delPubRes := callTool(t, mcpURL, sessionID, "agent", "delete_publication", map[string]any{
		"account_id":     "acc-write",
		"publication_id": "pub-1",
	})
	if delPubRes.IsError {
		t.Fatalf("delete_publication failed: %+v", delPubRes)
	}
	_, delCmtRes := callTool(t, mcpURL, sessionID, "agent", "delete_comment", map[string]any{
		"account_id": "acc-write",
		"content_id": "post-1",
		"comment_id": "c-1",
	})
	if delCmtRes.IsError {
		t.Fatalf("delete_comment failed: %+v", delCmtRes)
	}

	// 6. PrincipalHuman bypasses PrincipalAgent ApprovalHook even when hook denies agents.
	allowDestructive.Store(false)
	beforeHumanCalls := hookCalls.Load()
	_, humanRes := callTool(t, mcpURL, sessionID, "human", "send_message", map[string]any{
		"account_id": "acc-write",
		"target_id":  "room-general",
		"text":       "direct human operator message",
	})
	if humanRes.IsError {
		t.Fatalf("expected PrincipalHuman send_message to succeed, got %+v", humanRes)
	}
	if hookCalls.Load() != beforeHumanCalls {
		t.Fatalf("PrincipalHuman must not trigger PrincipalAgent ApprovalHook")
	}

	// 7. Engine bottom-line guardrails CANNOT be bypassed via MCP even when ApprovalHook approves!
	allowDestructive.Store(true)
	// 7a. Read-only account (write_enabled=false) -> failed_precondition.
	_, roWriteRes := callTool(t, mcpURL, sessionID, "agent", "send_message", map[string]any{
		"account_id": "acc-ro",
		"target_id":  "room-general",
		"text":       "must fail write disabled",
	})
	if !roWriteRes.IsError || roWriteRes.StructuredContent["code"] != "failed_precondition" {
		t.Fatalf("expected failed_precondition for read-only account, got %+v", roWriteRes)
	}

	// 7b. Cooldown active -> resource_exhausted.
	if _, err := eng.SetCooldown(ctx, "acc-write", 5*time.Minute); err != nil {
		t.Fatalf("SetCooldown: %v", err)
	}
	// First write triggers cooldown window.
	_, firstCoolRes := callTool(t, mcpURL, sessionID, "agent", "send_message", map[string]any{
		"account_id": "acc-write",
		"target_id":  "room-general",
		"text":       "starts cooldown",
	})
	if firstCoolRes.IsError {
		t.Fatalf("first write before cooldown failed: %+v", firstCoolRes)
	}
	// Immediate second write must fail with resource_exhausted (ErrCooldownActive).
	_, secondCoolRes := callTool(t, mcpURL, sessionID, "agent", "send_message", map[string]any{
		"account_id": "acc-write",
		"target_id":  "room-general",
		"text":       "blocked by cooldown",
	})
	if !secondCoolRes.IsError || secondCoolRes.StructuredContent["code"] != "resource_exhausted" {
		t.Fatalf("expected resource_exhausted during cooldown, got %+v", secondCoolRes)
	}

	// 8. Live SetEnabled(false) / SetEnabled(true) toggle!
	br.SetEnabled(false)
	if br.Enabled() {
		t.Fatalf("expected Enabled() == false")
	}
	_, disabledList := postMCP(t, mcpURL, sessionID, "agent", map[string]any{
		"jsonrpc": "2.0",
		"id":      50,
		"method":  "tools/list",
		"params":  map[string]any{},
	})
	if disabledList.Error == nil {
		t.Fatalf("expected tools/list to fail when bridge is disabled, got result=%s", string(disabledList.Result))
	}
	_, disabledCall := callTool(t, mcpURL, sessionID, "agent", "list_providers", nil)
	if !disabledCall.IsError || disabledCall.StructuredContent["code"] != "failed_precondition" {
		t.Fatalf("expected failed_precondition on tools/call when disabled, got %+v", disabledCall)
	}

	// Re-enable -> immediately serves requests again.
	br.SetEnabled(true)
	if !br.Enabled() {
		t.Fatalf("expected Enabled() == true")
	}
	_, reenabledRes := callTool(t, mcpURL, sessionID, "agent", "list_providers", nil)
	if reenabledRes.IsError {
		t.Fatalf("expected list_providers to succeed after SetEnabled(true), got %+v", reenabledRes)
	}

	// 9. Concurrent -race traffic check across read calls and live toggle reads.
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 4 {
				_, res := callTool(t, mcpURL, sessionID, "agent", "list_accounts", nil)
				if res.IsError {
					t.Errorf("concurrent list_accounts failed: %+v", res)
				}
			}
		}()
	}
	wg.Wait()
}

type minimalFactory struct{}

func (minimalFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:        "minimal.readonly",
		Platform:    "minimal",
		DisplayName: "Minimal Driver",
		StaticCaps:  capability.NewSet(capability.RuntimeOfficialAPI),
	}
}

func (minimalFactory) NewDriver(_ context.Context, _ provider.AccountConfig, _ provider.HostServices) (provider.AccountDriver, error) {
	return minimalDriver{desc: minimalFactory{}.Descriptor()}, nil
}

type minimalDriver struct{ desc provider.ProviderDescriptor }

func (d minimalDriver) Descriptor() provider.ProviderDescriptor { return d.desc }
func (d minimalDriver) Start(context.Context) error             { return nil }
func (d minimalDriver) Stop(context.Context) error              { return nil }
func (d minimalDriver) Health(context.Context) provider.HealthReport {
	return provider.HealthReport{Status: domain.AccountStatusOnline}
}
func (d minimalDriver) ResolveCapabilities(context.Context) capability.Report {
	return capability.NewReport(d.desc.StaticCaps.Slice()...)
}
func (d minimalDriver) Events() <-chan domain.EventEnvelope { return nil }

func TestMCPBridgeUnsupportedCapabilityAndStartDisabled(t *testing.T) {
	t.Parallel()

	store := newMemStore()
	eng, err := engine.New(engine.Options{Store: store})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Shutdown(context.Background()) })

	if _, err := eng.RegisterProvider(nil, minimalFactory{}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	ctx := context.Background()
	if _, err := eng.CreateAccount(ctx, engine.CreateAccountRequest{
		AccountID:    "acc-min",
		ProviderID:   "minimal.readonly",
		WriteEnabled: true,
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := eng.StartAccount(ctx, "acc-min"); err != nil {
		t.Fatalf("StartAccount: %v", err)
	}

	httpSrv, err := httptransport.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	t.Cleanup(func() { _ = httpSrv.Close(context.Background()) })

	br, err := mcpbridge.NewBridge(mcpbridge.Options{
		Engine:        eng,
		Transports:    []transport.ServerTransport{httpSrv},
		StartDisabled: true,
	})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	if br.Enabled() {
		t.Fatalf("expected bridge to start disabled")
	}

	srvCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = br.Serve(srvCtx) }()

	mcpURL := "http://" + httpSrv.Addr() + "/mcp"

	// initialize fails with HTTP 503 while StartDisabled is true.
	httpResp, initRPC := postMCP(t, mcpURL, "", "agent", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": mcp.MCPProtocolVersion},
	})
	if httpResp.StatusCode != http.StatusServiceUnavailable || initRPC.Error == nil {
		t.Fatalf("expected HTTP 503 JSON-RPC error while disabled, got status=%d err=%+v", httpResp.StatusCode, initRPC.Error)
	}

	// Enable bridge -> initialize succeeds and unsupported capability maps to unimplemented.
	br.SetEnabled(true)
	httpResp, initRPC = postMCP(t, mcpURL, "", "agent", map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": mcp.MCPProtocolVersion},
	})
	if httpResp.StatusCode != http.StatusOK || initRPC.Error != nil {
		t.Fatalf("initialize after enable failed: status=%d err=%+v", httpResp.StatusCode, initRPC.Error)
	}
	sid := httpResp.Header.Get("Mcp-Session-Id")

	_, unimplRes := callTool(t, mcpURL, sid, "agent", "get_account_metrics", map[string]any{
		"account_id": "acc-min",
	})
	if !unimplRes.IsError || unimplRes.StructuredContent["code"] != "unimplemented" {
		t.Fatalf("expected unimplemented error for unsupported AnalyticsPort, got %+v", unimplRes)
	}
}

