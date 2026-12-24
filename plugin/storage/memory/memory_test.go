package memory_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/plugin/storage/memory"
)

func TestPingAndClose(t *testing.T) {
	ctx := context.Background()
	st := memory.New()

	if err := st.Ping(ctx); err != nil {
		t.Fatalf("Ping on open store: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("second Close should be idempotent: %v", err)
	}
	if err := st.Ping(ctx); !errors.Is(err, domain.ErrAccountNotReady) {
		t.Fatalf("Ping after Close = %v, want ErrAccountNotReady", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := memory.New().Ping(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("Ping with canceled ctx = %v, want context.Canceled", err)
	}
}

func TestAccountStoreCRUDAndIsolation(t *testing.T) {
	ctx := context.Background()
	st := memory.New()

	if err := st.CreateAccount(ctx, domain.Account{}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("empty AccountID = %v, want ErrInvalidArgument", err)
	}

	rep := capability.NewReport(capability.MessagingSend)
	acc1 := domain.Account{
		AccountID:    "acc-1",
		ProviderID:   "mock.memory",
		Platform:     "mock",
		DisplayName:  "Alice",
		Status:       domain.AccountStatusOnline,
		WriteEnabled: true,
		NodeID:       "node-a",
		Labels:       map[string]string{"env": "dev"},
		Config:       map[string]any{"api_token": "enc:1"},
		Capabilities: &rep,
		Extras:       domain.Extras{"mock.tier": "pro"},
	}
	if err := st.CreateAccount(ctx, acc1); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := st.CreateAccount(ctx, acc1); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("duplicate CreateAccount = %v, want ErrAlreadyExists", err)
	}

	// Mutating original maps must not affect stored state.
	acc1.Labels["env"] = "mutated"
	acc1.Config["api_token"] = "mutated"
	acc1.Extras["mock.tier"] = "mutated"

	got, err := st.GetAccount(ctx, "acc-1")
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}
	if got.Labels["env"] != "dev" || got.Config["api_token"] != "enc:1" || got.Extras["mock.tier"] != "pro" {
		t.Fatalf("stored account mutated externally: %+v", got)
	}

	// Update account.
	got.DisplayName = "Alice Updated"
	got.Status = domain.AccountStatusStopped
	if err := st.UpdateAccount(ctx, got); err != nil {
		t.Fatalf("UpdateAccount: %v", err)
	}
	if err := st.UpdateAccount(ctx, domain.Account{AccountID: "missing"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("UpdateAccount missing = %v, want ErrNotFound", err)
	}

	// Second account for filtering.
	acc2 := domain.Account{
		AccountID:  "acc-2",
		ProviderID: "telegram.bot",
		Platform:   "telegram",
		Status:     domain.AccountStatusOnline,
		NodeID:     "node-b",
	}
	if err := st.CreateAccount(ctx, acc2); err != nil {
		t.Fatalf("CreateAccount acc-2: %v", err)
	}

	all, err := st.ListAccounts(ctx, storage.AccountFilter{})
	if err != nil || len(all) != 2 || all[0].AccountID != "acc-1" || all[1].AccountID != "acc-2" {
		t.Fatalf("ListAccounts all = %+v, err=%v", all, err)
	}
	byPlatform, _ := st.ListAccounts(ctx, storage.AccountFilter{Platform: "telegram"})
	if len(byPlatform) != 1 || byPlatform[0].AccountID != "acc-2" {
		t.Fatalf("ListAccounts platform = %+v", byPlatform)
	}
	byProvider, _ := st.ListAccounts(ctx, storage.AccountFilter{ProviderID: "mock.memory"})
	if len(byProvider) != 1 || byProvider[0].AccountID != "acc-1" {
		t.Fatalf("ListAccounts provider = %+v", byProvider)
	}
	byStatus, _ := st.ListAccounts(ctx, storage.AccountFilter{Status: domain.AccountStatusStopped})
	if len(byStatus) != 1 || byStatus[0].AccountID != "acc-1" {
		t.Fatalf("ListAccounts status = %+v", byStatus)
	}
	byNode, _ := st.ListAccounts(ctx, storage.AccountFilter{NodeID: "node-b"})
	if len(byNode) != 1 || byNode[0].AccountID != "acc-2" {
		t.Fatalf("ListAccounts node = %+v", byNode)
	}

	if err := st.DeleteAccount(ctx, "acc-1"); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}
	if err := st.DeleteAccount(ctx, "acc-1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("DeleteAccount again = %v, want ErrNotFound", err)
	}
	if _, err := st.GetAccount(ctx, "acc-1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetAccount after delete = %v, want ErrNotFound", err)
	}
}

func TestEventStoreCursorsFilteringAndPruning(t *testing.T) {
	ctx := context.Background()
	st := memory.New()

	earliest, err := st.EarliestCursor(ctx)
	if err != nil || earliest != 0 {
		t.Fatalf("empty EarliestCursor = %d, %v; want 0", earliest, err)
	}
	latest, err := st.LatestCursor(ctx)
	if err != nil || latest != 0 {
		t.Fatalf("empty LatestCursor = %d, %v; want 0", latest, err)
	}

	for i := 1; i <= 5; i++ {
		accID := "acc-1"
		platform := "mock"
		topic := "event.inbound.message"
		if i%2 == 0 {
			accID = "acc-2"
			platform = "telegram"
			topic = "event.system"
		}
		ev, err := st.AppendEvent(ctx, domain.EventEnvelope{
			EventID:   fmt.Sprintf("ev-%d", i),
			AccountID: accID,
			Platform:  platform,
			Topic:     topic,
			Message:   &domain.Message{MessageID: fmt.Sprintf("m-%d", i), Text: "hi"},
		})
		if err != nil {
			t.Fatalf("AppendEvent %d: %v", i, err)
		}
		if ev.Cursor != int64(i) {
			t.Fatalf("cursor = %d, want %d", ev.Cursor, i)
		}
	}

	earliest, _ = st.EarliestCursor(ctx)
	latest, _ = st.LatestCursor(ctx)
	if earliest != 1 || latest != 5 {
		t.Fatalf("cursors = [%d, %d], want [1, 5]", earliest, latest)
	}

	// Filter + limit test.
	evs, err := st.ListEventsAfter(ctx, 0, storage.EventFilter{AccountIDs: []string{"acc-1"}}, 2)
	if err != nil || len(evs) != 2 || evs[0].Cursor != 1 || evs[1].Cursor != 3 {
		t.Fatalf("filtered ListEventsAfter = %+v, err=%v", evs, err)
	}

	// Prune cursors < 4 -> retains [4, 5], earliest = 4, latest = 5.
	pruned, err := st.PruneEventsBefore(ctx, 4)
	if err != nil || pruned != 3 {
		t.Fatalf("PruneEventsBefore(4) = %d, %v; want 3", pruned, err)
	}
	earliest, _ = st.EarliestCursor(ctx)
	latest, _ = st.LatestCursor(ctx)
	if earliest != 4 || latest != 5 {
		t.Fatalf("after prune cursors = [%d, %d], want [4, 5]", earliest, latest)
	}

	// Cursor 2 < earliest-1 (3) => ErrCursorExpired with earliest_cursor detail.
	_, err = st.ListEventsAfter(ctx, 2, storage.EventFilter{}, 10)
	if !errors.Is(err, domain.ErrCursorExpired) {
		t.Fatalf("ListEventsAfter(2) = %v, want ErrCursorExpired", err)
	}
	if de, ok := domain.AsDomainError(err); !ok || de.Details["earliest_cursor"] != int64(4) {
		t.Fatalf("expected earliest_cursor=4 detail, got %+v", de)
	}

	// Cursor 3 == earliest-1 => valid, returns [4, 5] without gaps.
	evs, err = st.ListEventsAfter(ctx, 3, storage.EventFilter{}, 10)
	if err != nil || len(evs) != 2 || evs[0].Cursor != 4 || evs[1].Cursor != 5 {
		t.Fatalf("ListEventsAfter(3) = %+v, err=%v", evs, err)
	}

	// Cursor 0 always replays from earliest retained event.
	evs, err = st.ListEventsAfter(ctx, 0, storage.EventFilter{}, 10)
	if err != nil || len(evs) != 2 || evs[0].Cursor != 4 {
		t.Fatalf("ListEventsAfter(0) = %+v, err=%v", evs, err)
	}

	// Prune everything (< 10) -> store empty, latest still 5, cursor 2 still expired, cursor 5 caught up.
	pruned, err = st.PruneEventsBefore(ctx, 10)
	if err != nil || pruned != 2 {
		t.Fatalf("PruneEventsBefore(10) = %d, %v; want 2", pruned, err)
	}
	earliest, _ = st.EarliestCursor(ctx)
	if earliest != 0 {
		t.Fatalf("EarliestCursor after full prune = %d, want 0", earliest)
	}
	if _, err := st.ListEventsAfter(ctx, 2, storage.EventFilter{}, 10); !errors.Is(err, domain.ErrCursorExpired) {
		t.Fatalf("ListEventsAfter(2) after full prune = %v, want ErrCursorExpired", err)
	}
	if caughtUp, err := st.ListEventsAfter(ctx, 5, storage.EventFilter{}, 10); err != nil || len(caughtUp) != 0 {
		t.Fatalf("ListEventsAfter(5) after full prune = %+v, %v", caughtUp, err)
	}
}

func TestBlobStoreContentAddressAndDedup(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	st := memory.New(memory.WithClock(func() time.Time { return now }))

	payload := []byte("hello society blob")
	sum := sha256.Sum256(payload)
	wantDigest := hex.EncodeToString(sum[:])

	// Mismatched expected digest must fail.
	_, _, err := st.PutBlob(ctx, domain.BlobMeta{BlobSHA256: strings.Repeat("0", 64)}, payload)
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("PutBlob mismatch = %v, want ErrInvalidArgument", err)
	}

	meta, dedup, err := st.PutBlob(ctx, domain.BlobMeta{MimeType: "text/plain", Filename: "a.txt", AccountID: "acc-1"}, payload)
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	if dedup {
		t.Fatalf("expected deduplicated=false on first put")
	}
	if meta.BlobSHA256 != wantDigest || meta.SizeBytes != int64(len(payload)) || !meta.CreatedAt.Equal(now) {
		t.Fatalf("unexpected stored meta: %+v", meta)
	}

	// Second identical put deduplicates.
	meta2, dedup2, err := st.PutBlob(ctx, domain.BlobMeta{MimeType: "application/octet-stream"}, payload)
	if err != nil {
		t.Fatalf("second PutBlob: %v", err)
	}
	if !dedup2 || meta2.Filename != "a.txt" {
		t.Fatalf("expected deduplicated=true returning original meta, got dedup=%v meta=%+v", dedup2, meta2)
	}

	// Case-insensitive lookup works.
	rc, gotMeta, err := st.GetBlob(ctx, strings.ToUpper(wantDigest))
	if err != nil {
		t.Fatalf("GetBlob: %v", err)
	}
	defer rc.Close()
	gotBytes, _ := io.ReadAll(rc)
	if string(gotBytes) != string(payload) || gotMeta.BlobSHA256 != wantDigest {
		t.Fatalf("GetBlob mismatch: %q %+v", gotBytes, gotMeta)
	}

	gotMetaOnly, err := st.GetBlobMeta(ctx, wantDigest)
	if err != nil || gotMetaOnly.SizeBytes != int64(len(payload)) {
		t.Fatalf("GetBlobMeta: %+v, %v", gotMetaOnly, err)
	}

	if err := st.DeleteBlob(ctx, wantDigest); err != nil {
		t.Fatalf("DeleteBlob: %v", err)
	}
	if _, err := st.GetBlobMeta(ctx, wantDigest); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetBlobMeta after delete = %v, want ErrNotFound", err)
	}
}

func TestPluginStoreAndPluginKVStore(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	p1 := domain.PluginRecord{PluginID: "p-js", Name: "JS", Kind: domain.PluginKindJS, Enabled: true}
	p2 := domain.PluginRecord{PluginID: "p-builtin", Name: "Builtin", Kind: domain.PluginKindBuiltin, Enabled: false}
	if err := st.SavePlugin(ctx, p1); err != nil {
		t.Fatalf("SavePlugin p1: %v", err)
	}
	if err := st.SavePlugin(ctx, p2); err != nil {
		t.Fatalf("SavePlugin p2: %v", err)
	}

	got, err := st.GetPlugin(ctx, "p-js")
	if err != nil || got.Name != "JS" {
		t.Fatalf("GetPlugin: %+v, %v", got, err)
	}

	enabledTrue := true
	list, err := st.ListPlugins(ctx, storage.PluginFilter{Kind: domain.PluginKindJS, Enabled: &enabledTrue})
	if err != nil || len(list) != 1 || list[0].PluginID != "p-js" {
		t.Fatalf("ListPlugins filtered = %+v, %v", list, err)
	}

	if err := st.DeletePlugin(ctx, "p-builtin"); err != nil {
		t.Fatalf("DeletePlugin: %v", err)
	}
	if _, err := st.GetPlugin(ctx, "p-builtin"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetPlugin deleted = %v, want ErrNotFound", err)
	}

	// PluginKV isolation and prefix listing.
	if _, err := st.SetPluginKV(ctx, "p1", "user:a", `"1"`, now); err != nil {
		t.Fatalf("SetPluginKV: %v", err)
	}
	if _, err := st.SetPluginKV(ctx, "p1", "user:b", `"2"`, now); err != nil {
		t.Fatalf("SetPluginKV: %v", err)
	}
	if _, err := st.SetPluginKV(ctx, "p1", "cfg:x", `"3"`, now); err != nil {
		t.Fatalf("SetPluginKV: %v", err)
	}
	if _, err := st.SetPluginKV(ctx, "p2", "user:a", `"other"`, now); err != nil {
		t.Fatalf("SetPluginKV p2: %v", err)
	}

	kv, err := st.GetPluginKV(ctx, "p1", "user:a")
	if err != nil || kv.ValueJSON != `"1"` {
		t.Fatalf("GetPluginKV = %+v, %v", kv, err)
	}
	items, err := st.ListPluginKV(ctx, "p1", "user:", 1)
	if err != nil || len(items) != 1 || items[0].Key != "user:a" {
		t.Fatalf("ListPluginKV = %+v, %v", items, err)
	}
	if err := st.DeletePluginKV(ctx, "p1", "user:a"); err != nil {
		t.Fatalf("DeletePluginKV: %v", err)
	}
	if err := st.PurgePluginKV(ctx, "p1"); err != nil {
		t.Fatalf("PurgePluginKV: %v", err)
	}
	if left, _ := st.ListPluginKV(ctx, "p1", "", 0); len(left) != 0 {
		t.Fatalf("expected p1 KV purged, got %+v", left)
	}
	if kv2, err := st.GetPluginKV(ctx, "p2", "user:a"); err != nil || kv2.ValueJSON != `"other"` {
		t.Fatalf("p2 KV must remain isolated: %+v, %v", kv2, err)
	}
}

func TestConfigStore20RevHistoryPruning(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	for i := 1; i <= 25; i++ {
		rev, err := st.SetConfig(ctx, "server.listen", fmt.Sprintf(`":%d"`, 8000+i), "admin", base.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatalf("SetConfig %d: %v", i, err)
		}
		if rev.Revision != int64(i) {
			t.Fatalf("revision = %d, want %d", rev.Revision, i)
		}
	}

	cur, err := st.GetConfig(ctx, "server.listen")
	if err != nil || cur.Revision != 25 || cur.ValueJSON != `":8025"` {
		t.Fatalf("GetConfig = %+v, %v", cur, err)
	}

	hist, err := st.ListConfigHistory(ctx, "server.listen", 0)
	if err != nil {
		t.Fatalf("ListConfigHistory: %v", err)
	}
	if len(hist) != 20 {
		t.Fatalf("history len = %d, want 20 (pruned)", len(hist))
	}
	if hist[0].Revision != 25 || hist[19].Revision != 6 {
		t.Fatalf("expected newest-first [25..6], got [%d..%d]", hist[0].Revision, hist[19].Revision)
	}

	top3, err := st.ListConfigHistory(ctx, "server.listen", 3)
	if err != nil || len(top3) != 3 || top3[0].Revision != 25 || top3[2].Revision != 23 {
		t.Fatalf("ListConfigHistory(3) = %+v, %v", top3, err)
	}

	_, _ = st.SetConfig(ctx, "server.tls", `true`, "admin", base)
	_, _ = st.SetConfig(ctx, "ui.theme", `"dark"`, "admin", base)

	listed, err := st.ListConfig(ctx, "server.")
	if err != nil || len(listed) != 2 || listed[0].Key != "server.listen" || listed[1].Key != "server.tls" {
		t.Fatalf("ListConfig(server.) = %+v, %v", listed, err)
	}

	if err := st.DeleteConfig(ctx, "server.listen"); err != nil {
		t.Fatalf("DeleteConfig: %v", err)
	}
	if _, err := st.GetConfig(ctx, "server.listen"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetConfig after delete = %v, want ErrNotFound", err)
	}
}

func TestIdempotencyStoreTTLAndConflict(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	st := memory.New(memory.WithClock(func() time.Time { return t0 }))

	rec := domain.IdempotencyRecord{
		Key:          "send:acc-1:k1",
		AccountID:    "acc-1",
		Operation:    "SendMessage",
		RequestHash:  "hash-a",
		ResponseJSON: `{"message_id":"m1"}`,
		CreatedAt:    t0,
		// Omit ExpiresAt to verify 24h default TTL.
	}
	if err := st.PutIdempotency(ctx, rec); err != nil {
		t.Fatalf("PutIdempotency: %v", err)
	}

	got, err := st.GetIdempotency(ctx, rec.Key, t0.Add(23*time.Hour))
	if err != nil || got.ResponseJSON != rec.ResponseJSON {
		t.Fatalf("GetIdempotency within TTL = %+v, %v", got, err)
	}
	if !got.ExpiresAt.Equal(t0.Add(domain.DefaultIdempotencyTTL)) {
		t.Fatalf("ExpiresAt = %v, want +24h", got.ExpiresAt)
	}

	// Same key + same hash -> ErrAlreadyExists.
	if err := st.PutIdempotency(ctx, rec); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("duplicate same hash = %v, want ErrAlreadyExists", err)
	}

	// Same key + different hash -> ErrIdempotencyConflict.
	conflict := rec
	conflict.RequestHash = "hash-b"
	if err := st.PutIdempotency(ctx, conflict); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("different hash = %v, want ErrIdempotencyConflict", err)
	}

	// Expired at t0 + 24h.
	if _, err := st.GetIdempotency(ctx, rec.Key, t0.Add(24*time.Hour)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetIdempotency at expiry = %v, want ErrNotFound", err)
	}

	// Re-using key after expiration succeeds.
	reused := conflict
	reused.CreatedAt = t0.Add(25 * time.Hour)
	reused.ExpiresAt = reused.CreatedAt.Add(time.Hour)
	if err := st.PutIdempotency(ctx, reused); err != nil {
		t.Fatalf("PutIdempotency after expiry = %v", err)
	}

	pruned, err := st.PruneExpiredIdempotency(ctx, t0.Add(27*time.Hour))
	if err != nil || pruned != 1 {
		t.Fatalf("PruneExpiredIdempotency = %d, %v; want 1", pruned, err)
	}
}

func TestAuxiliaryStores(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	// RemoteNodeStore
	n1 := domain.RemoteNodeInfo{NodeID: "n1", Status: domain.BridgeNodeStatusOnline, Platforms: []string{"wechat", "xhs"}}
	n2 := domain.RemoteNodeInfo{NodeID: "n2", Status: domain.BridgeNodeStatusOffline, Platforms: []string{"tiktok"}}
	_ = st.UpsertRemoteNode(ctx, n1)
	_ = st.UpsertRemoteNode(ctx, n2)
	nodes, err := st.ListRemoteNodes(ctx, storage.RemoteNodeFilter{Status: domain.BridgeNodeStatusOnline, Platform: "wechat"})
	if err != nil || len(nodes) != 1 || nodes[0].NodeID != "n1" {
		t.Fatalf("ListRemoteNodes = %+v, %v", nodes, err)
	}
	if got, err := st.GetRemoteNode(ctx, "n1"); err != nil || got.NodeID != "n1" {
		t.Fatalf("GetRemoteNode = %+v, %v", got, err)
	}
	_ = st.DeleteRemoteNode(ctx, "n1")
	if _, err := st.GetRemoteNode(ctx, "n1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetRemoteNode deleted = %v", err)
	}

	// APIKeyStore
	k1 := storage.APIKeyRecord{KeyID: "k1", Name: "bridge", KeyHash: "sha256-aaa", Scopes: []string{"bridge"}, CreatedAt: now}
	_ = st.SaveAPIKey(ctx, k1)
	if got, err := st.GetAPIKey(ctx, "k1"); err != nil || got.Name != "bridge" {
		t.Fatalf("GetAPIKey = %+v, %v", got, err)
	}
	if got, err := st.GetAPIKeyByHash(ctx, "sha256-aaa"); err != nil || got.KeyID != "k1" {
		t.Fatalf("GetAPIKeyByHash = %+v, %v", got, err)
	}
	if keys, _ := st.ListAPIKeys(ctx); len(keys) != 1 {
		t.Fatalf("ListAPIKeys = %+v", keys)
	}
	_ = st.DeleteAPIKey(ctx, "k1")
	if _, err := st.GetAPIKeyByHash(ctx, "sha256-aaa"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetAPIKeyByHash after delete = %v", err)
	}

	// ScheduleStore
	_ = st.SaveSchedule(ctx, storage.ScheduleRecord{ScheduleID: "s2", AccountID: "acc-1", Kind: "publish", RunAt: now.Add(-1 * time.Minute), Status: "pending"})
	_ = st.SaveSchedule(ctx, storage.ScheduleRecord{ScheduleID: "s1", AccountID: "acc-1", Kind: "publish", RunAt: now.Add(-5 * time.Minute), Status: "pending"})
	_ = st.SaveSchedule(ctx, storage.ScheduleRecord{ScheduleID: "s3", AccountID: "acc-2", Kind: "publish", RunAt: now.Add(5 * time.Minute), Status: "pending"})
	_ = st.SaveSchedule(ctx, storage.ScheduleRecord{ScheduleID: "s4", AccountID: "acc-1", Kind: "publish", RunAt: now.Add(-10 * time.Minute), Status: "completed"})

	due, err := st.ListDueSchedules(ctx, now, 10)
	if err != nil || len(due) != 2 || due[0].ScheduleID != "s1" || due[1].ScheduleID != "s2" {
		t.Fatalf("ListDueSchedules = %+v, %v", due, err)
	}
	byAcc, err := st.ListSchedules(ctx, "acc-1")
	if err != nil || len(byAcc) != 3 {
		t.Fatalf("ListSchedules(acc-1) = %+v, %v", byAcc, err)
	}
	if got, err := st.GetSchedule(ctx, "s1"); err != nil || got.ScheduleID != "s1" {
		t.Fatalf("GetSchedule = %+v, %v", got, err)
	}
	_ = st.DeleteSchedule(ctx, "s1")

	// DraftStore
	_ = st.SaveDraft(ctx, domain.ContentDraft{AccountID: "acc-1", DraftID: "d1", Kind: domain.ContentKindPost, Title: "Hello"})
	_ = st.SaveDraft(ctx, domain.ContentDraft{AccountID: "acc-2", DraftID: "d1", Kind: domain.ContentKindPost, Title: "Other"})
	if d, err := st.GetDraft(ctx, "acc-1", "d1"); err != nil || d.Title != "Hello" {
		t.Fatalf("GetDraft = %+v, %v", d, err)
	}
	if ds, _ := st.ListDrafts(ctx, "acc-1"); len(ds) != 1 {
		t.Fatalf("ListDrafts(acc-1) = %+v", ds)
	}
	_ = st.DeleteDraft(ctx, "acc-1", "d1")
	if _, err := st.GetDraft(ctx, "acc-1", "d1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetDraft after delete = %v", err)
	}

	// RecordStore
	_ = st.PutRecord(ctx, "ns1", "item:a", `{"x":1}`, now)
	_ = st.PutRecord(ctx, "ns1", "item:b", `{"x":2}`, now)
	_ = st.PutRecord(ctx, "ns2", "item:a", `{"x":3}`, now)
	if r, err := st.GetRecord(ctx, "ns1", "item:a"); err != nil || r.PayloadJSON != `{"x":1}` {
		t.Fatalf("GetRecord = %+v, %v", r, err)
	}
	recs, err := st.ListRecords(ctx, "ns1", "item:", 1)
	if err != nil || len(recs) != 1 || recs[0].ID != "item:a" {
		t.Fatalf("ListRecords = %+v, %v", recs, err)
	}
	_ = st.DeleteRecord(ctx, "ns1", "item:a")
	if _, err := st.GetRecord(ctx, "ns1", "item:a"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetRecord deleted = %v", err)
	}
}

func TestStoreConcurrentRaceSafety(t *testing.T) {
	ctx := context.Background()
	st := memory.New()

	var wg sync.WaitGroup
	const workers = 16
	const iters = 40

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				accID := fmt.Sprintf("acc-%d-%d", id, i)
				_ = st.CreateAccount(ctx, domain.Account{
					AccountID:  accID,
					ProviderID: "mock.memory",
					Platform:   "mock",
					Labels:     map[string]string{"w": fmt.Sprint(id)},
				})
				_, _ = st.GetAccount(ctx, accID)
				_, _ = st.ListAccounts(ctx, storage.AccountFilter{Platform: "mock"})

				_, _ = st.AppendEvent(ctx, domain.EventEnvelope{
					AccountID: accID,
					Platform:  "mock",
					Topic:     "event.system",
				})
				_, _ = st.ListEventsAfter(ctx, 0, storage.EventFilter{}, 10)
				_, _ = st.LatestCursor(ctx)

				_, _, _ = st.PutBlob(ctx, domain.BlobMeta{MimeType: "text/plain"}, []byte(fmt.Sprintf("blob-%d-%d", id, i%5)))
				_, _ = st.SetConfig(ctx, fmt.Sprintf("k.%d", id%3), fmt.Sprintf(`%d`, i), "tester", time.Now())
				_, _ = st.ListConfigHistory(ctx, fmt.Sprintf("k.%d", id%3), 5)
				_, _ = st.SetPluginKV(ctx, "p1", fmt.Sprintf("k-%d-%d", id, i), `"v"`, time.Now())
				_ = st.PutIdempotency(ctx, domain.IdempotencyRecord{
					Key:         fmt.Sprintf("idem-%d-%d", id, i),
					RequestHash: "h",
				})
				_ = st.PutRecord(ctx, "audit", fmt.Sprintf("r-%d-%d", id, i), `{}`, time.Now())
			}
		}(w)
	}
	wg.Wait()

	latest, err := st.LatestCursor(ctx)
	if err != nil || latest != workers*iters {
		t.Fatalf("LatestCursor = %d, %v; want %d", latest, err, workers*iters)
	}
}

func TestMemoryStoreIntegratesWithCoreEngine(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	eng, err := engine.New(engine.Options{Store: st})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer func() { _ = eng.Shutdown(ctx) }()

	meta, dedup, err := eng.UploadBlob(ctx, domain.BlobMeta{MimeType: "text/plain"}, []byte("engine-blob"))
	if err != nil || dedup || meta.BlobSHA256 == "" {
		t.Fatalf("UploadBlob = %+v, dedup=%v, err=%v", meta, dedup, err)
	}
}
