package cbsstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/argos-io/argos/core/config"
	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/storage"
)

func TestPage1DDLBudgetAndSchemaInspection(t *testing.T) {
	t.Parallel()

	ddlBytes := SchemaDDLBytes()
	if ddlBytes >= MaxPage1DDLBytes {
		t.Fatalf("SchemaDDLBytes() = %d, MUST be strictly < %d", ddlBytes, MaxPage1DDLBytes)
	}
	if ddlBytes >= 2000 {
		t.Fatalf("SchemaDDLBytes() = %d, expected compact target < 2000 bytes", ddlBytes)
	}
	t.Logf("SchemaDDLBytes = %d bytes (budget < %d)", ddlBytes, MaxPage1DDLBytes)

	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:): %v", err)
	}
	defer s.Close()

	// Verify idempotent re-migration succeeds.
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}

	// Inspect real CBS sqlite_schema SQL length and verify exact 6 tables.
	sqlBytes, objCount, err := s.InspectSQLiteSchema(ctx)
	if err != nil {
		t.Fatalf("InspectSQLiteSchema: %v", err)
	}
	t.Logf("CBS sqlite_schema sqlBytes = %d, non-null SQL objects = %d", sqlBytes, objCount)
	if sqlBytes <= 0 || sqlBytes >= MaxPage1DDLBytes {
		t.Fatalf("sqlite_schema SQL bytes = %d, expected in (0, %d)", sqlBytes, MaxPage1DDLBytes)
	}

	var tableNames []string
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type = 'table' ORDER BY name ASC`)
	if err != nil {
		t.Fatalf("query sqlite_schema tables: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tableNames = append(tableNames, name)
	}
	wantTables := []string{"accounts", "blobs", "configs", "events", "meta", "records"}
	if strings.Join(tableNames, ",") != strings.Join(wantTables, ",") {
		t.Fatalf("tables = %v, want exactly %v", tableNames, wantTables)
	}

	info, err := s.Info(ctx)
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if info.Driver != DriverName || info.BackendKind != "memory" || info.RedactedDSN != ":memory:" {
		t.Fatalf("unexpected BackendInfo: %+v", info)
	}
	if info.SchemaVersion != CurrentSchemaVersion || info.DDLBytes != ddlBytes || info.SQLiteSchemaBytes != sqlBytes || info.Page1BudgetBytes != MaxPage1DDLBytes {
		t.Fatalf("unexpected BackendInfo schema metadata: %+v", info)
	}
}

func TestClassifyAndRedactDSN(t *testing.T) {
	t.Parallel()

	kind, red := ClassifyAndRedactDSN(":memory:")
	if kind != "memory" || red != ":memory:" {
		t.Fatalf("memory DSN: kind=%q red=%q", kind, red)
	}

	kind, red = ClassifyAndRedactDSN("/tmp/society.db")
	if kind != "local-file" || red != "/tmp/society.db" {
		t.Fatalf("local DSN: kind=%q red=%q", kind, red)
	}

	kind, red = ClassifyAndRedactDSN("s3://akid:supersecret@s3.us-east-1.amazonaws.com/bucket?db=society.db&access_token=tok123&api_key=k999")
	if kind != "cbs-container" {
		t.Fatalf("s3 DSN kind=%q, want cbs-container", kind)
	}
	for _, secret := range []string{"supersecret", "tok123", "k999"} {
		if strings.Contains(red, secret) {
			t.Fatalf("secret %q leaked in redacted DSN: %s", secret, red)
		}
	}
	if !strings.Contains(red, "REDACTED") {
		t.Fatalf("expected REDACTED marker in %s", red)
	}
}

func TestFileReopenPersistenceAllStores(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "nested", "society.db")

	s, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open(%s): %v", dbPath, err)
	}

	now := time.Date(2026, 12, 24, 10, 0, 0, 123456000, time.UTC)

	capRep := capability.NewReport(capability.RuntimeBotAPI, capability.MessagingSend)
	// 1. AccountStore
	acc := domain.Account{
		AccountID:     "acc-tg-1",
		ProviderID:    "telegram.bot",
		Platform:      "telegram",
		DisplayName:   "Support Bot",
		Handle:        "@support_bot",
		Status:        domain.AccountStatusOnline,
		StatusMessage: "ready",
		WriteEnabled:  true,
		Cooldown:      5 * time.Second,
		NodeID:        "node-hk-1",
		Labels:        map[string]string{"env": "prod"},
		Config:        map[string]any{"token": "enc:v1:abc", "timeout_sec": float64(30)},
		Capabilities:  &capRep,
		CreatedAt:     now,
		UpdatedAt:     now,
		Extras:        domain.Extras{"telegram.bot_id": float64(42)},
	}
	if err := s.CreateAccount(ctx, acc); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := s.CreateAccount(ctx, acc); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("duplicate CreateAccount: got %v, want ErrAlreadyExists", err)
	}
	acc.StatusMessage = "healthy"
	acc.UpdatedAt = now.Add(time.Minute)
	if err := s.UpdateAccount(ctx, acc); err != nil {
		t.Fatalf("UpdateAccount: %v", err)
	}
	if err := s.UpdateAccount(ctx, domain.Account{AccountID: "missing"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("UpdateAccount missing: got %v, want ErrNotFound", err)
	}

	// 2. ConfigStore
	rev1, err := s.SetConfig(ctx, "hub.listen_addr", `":8080"`, "admin", now)
	if err != nil || rev1.Revision != 1 {
		t.Fatalf("SetConfig rev1: rev=%+v err=%v", rev1, err)
	}
	rev2, err := s.SetConfig(ctx, "hub.listen_addr", `":9090"`, "ops", now.Add(time.Second))
	if err != nil || rev2.Revision != 2 || rev2.UpdatedBy != "ops" {
		t.Fatalf("SetConfig rev2: rev=%+v err=%v", rev2, err)
	}

	// 3. EventStore
	ev1, err := s.AppendEvent(ctx, domain.EventEnvelope{
		EventID:   "ev-1",
		Topic:     "inbound.message",
		AccountID: "acc-tg-1",
		Platform:  "telegram",
		TargetID:  "chat-1",
		Timestamp: now,
		Message: &domain.Message{
			MessageID: "m-1",
			AccountID: "acc-tg-1",
			TargetID:  "chat-1",
			Kind:      domain.MessageKindText,
			Text:      "hello society",
		},
	})
	if err != nil || ev1.Cursor != 1 {
		t.Fatalf("AppendEvent 1: ev=%+v err=%v", ev1, err)
	}
	ev2, err := s.AppendEvent(ctx, domain.EventEnvelope{
		EventID:   "ev-2",
		Topic:     "account.status",
		AccountID: "acc-tg-1",
		Platform:  "telegram",
		Timestamp: now.Add(time.Second),
	})
	if err != nil || ev2.Cursor != 2 {
		t.Fatalf("AppendEvent 2: ev=%+v err=%v", ev2, err)
	}

	// 4. BlobStore
	blobBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff}
	blobMeta, dedup, err := s.PutBlob(ctx, domain.BlobMeta{
		MimeType:  "image/png",
		Filename:  "avatar.png",
		AccountID: "acc-tg-1",
		CreatedAt: now,
		Extras:    domain.Extras{"media.width": float64(128)},
	}, blobBytes)
	if err != nil || dedup || blobMeta.SizeBytes != int64(len(blobBytes)) {
		t.Fatalf("PutBlob: meta=%+v dedup=%v err=%v", blobMeta, dedup, err)
	}

	// 5. PluginStore & PluginKVStore
	plug := domain.PluginRecord{
		PluginID:         "auto-greeter",
		Name:             "Auto Greeter",
		Version:          "1.0.0",
		Kind:             domain.PluginKindJS,
		Enabled:          true,
		SubscribedTopics: []string{"inbound.message"},
		Permissions:      []domain.PluginPermission{domain.PluginPermissionReadEvents, domain.PluginPermissionKVStorage},
		AllowedHosts:     []string{"api.example.com"},
		SourceCode:       `export function apply(ctx) {}`,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := s.SavePlugin(ctx, plug); err != nil {
		t.Fatalf("SavePlugin: %v", err)
	}
	if _, err := s.SetPluginKV(ctx, "auto-greeter", "user:1", `{"greeted":true}`, now); err != nil {
		t.Fatalf("SetPluginKV: %v", err)
	}
	if _, err := s.SetPluginKV(ctx, "other-plugin", "user:1", `{"greeted":false}`, now); err != nil {
		t.Fatalf("SetPluginKV other: %v", err)
	}

	// 6. IdempotencyStore
	if err := s.PutIdempotency(ctx, domain.IdempotencyRecord{
		Key:          "send:acc-tg-1:idem-1",
		AccountID:    "acc-tg-1",
		Operation:    "send_message",
		RequestHash:  "hash-abc",
		ResponseJSON: `{"message_id":"m-99"}`,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("PutIdempotency: %v", err)
	}

	// 7. RemoteNodeStore
	if err := s.UpsertRemoteNode(ctx, domain.RemoteNodeInfo{
		NodeID:          "node-hk-1",
		Name:            "HK RPA Worker",
		Version:         "2.0.0",
		Status:          domain.BridgeNodeStatusOnline,
		Platforms:       []string{"wechat", "xhs"},
		ProviderIDs:     []string{"wechat.personal"},
		ConnectedAt:     now,
		LastHeartbeatAt: now,
	}); err != nil {
		t.Fatalf("UpsertRemoteNode: %v", err)
	}

	// 8. APIKeyStore
	if err := s.SaveAPIKey(ctx, storage.APIKeyRecord{
		KeyID:     "key-1",
		Name:      "CLI Admin",
		KeyHash:   "sha256-deadbeef",
		Scopes:    []string{"admin"},
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("SaveAPIKey: %v", err)
	}

	// 9. ScheduleStore
	if err := s.SaveSchedule(ctx, storage.ScheduleRecord{
		ScheduleID:  "sched-1",
		AccountID:   "acc-tg-1",
		Kind:        "publish",
		RunAt:       now.Add(10 * time.Minute),
		PayloadJSON: `{"title":"Morning Post"}`,
		Status:      "pending",
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("SaveSchedule: %v", err)
	}

	// 10. DraftStore
	if err := s.SaveDraft(ctx, domain.ContentDraft{
		DraftID:   "draft-1",
		AccountID: "acc-tg-1",
		Platform:  "telegram",
		Kind:      domain.ContentKindPost,
		Title:     "Draft Title",
		Body:      "Draft Body",
		Tags:      []string{"news", "go"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}

	// 11. RecordStore
	if err := s.PutRecord(ctx, "audit", "entry-001", `{"action":"login"}`, now); err != nil {
		t.Fatalf("PutRecord: %v", err)
	}

	// Verify Info stats before closing.
	info, err := s.Info(ctx)
	if err != nil {
		t.Fatalf("Info before close: %v", err)
	}
	if info.Stats.Accounts != 1 || info.Stats.ConfigKeys != 1 || info.Stats.Events != 2 ||
		info.Stats.Blobs != 1 || info.Stats.Plugins != 1 || info.Stats.PluginKV != 2 ||
		info.Stats.Idempotency != 1 || info.Stats.RemoteNodes != 1 || info.Stats.APIKeys != 1 ||
		info.Stats.Schedules != 1 || info.Stats.Drafts != 1 || info.Stats.Records != 1 {
		t.Fatalf("unexpected stats before close: %+v", info.Stats)
	}

	// Close and REOPEN the same local .db file!
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Reopen(%s): %v", dbPath, err)
	}
	defer s2.Close()

	if err := s2.Ping(ctx); err != nil {
		t.Fatalf("Ping after reopen: %v", err)
	}

	// Verify Account persisted
	gotAcc, err := s2.GetAccount(ctx, "acc-tg-1")
	if err != nil {
		t.Fatalf("GetAccount after reopen: %v", err)
	}
	if gotAcc.DisplayName != "Support Bot" || gotAcc.StatusMessage != "healthy" || !gotAcc.WriteEnabled ||
		gotAcc.NodeID != "node-hk-1" || gotAcc.Config["token"] != "enc:v1:abc" || gotAcc.Capabilities == nil {
		t.Fatalf("reopened account mismatch: %+v", gotAcc)
	}
	accs, err := s2.ListAccounts(ctx, storage.AccountFilter{Platform: "telegram", NodeID: "node-hk-1"})
	if err != nil || len(accs) != 1 {
		t.Fatalf("ListAccounts filtered: len=%d err=%v", len(accs), err)
	}

	// Verify Config persisted
	gotCfg, err := s2.GetConfig(ctx, "hub.listen_addr")
	if err != nil || gotCfg.Revision != 2 || gotCfg.ValueJSON != `":9090"` || gotCfg.UpdatedBy != "ops" {
		t.Fatalf("GetConfig after reopen: %+v err=%v", gotCfg, err)
	}
	hist, err := s2.ListConfigHistory(ctx, "hub.listen_addr", 0)
	if err != nil || len(hist) != 2 || hist[0].Revision != 2 || hist[1].Revision != 1 {
		t.Fatalf("ListConfigHistory after reopen: %+v err=%v", hist, err)
	}

	// Verify Events + monotonic cursor persisted
	earliest, err := s2.EarliestCursor(ctx)
	if err != nil || earliest != 1 {
		t.Fatalf("EarliestCursor after reopen: %d err=%v", earliest, err)
	}
	latest, err := s2.LatestCursor(ctx)
	if err != nil || latest != 2 {
		t.Fatalf("LatestCursor after reopen: %d err=%v", latest, err)
	}
	ev3, err := s2.AppendEvent(ctx, domain.EventEnvelope{EventID: "ev-3", Topic: "inbound.message", AccountID: "acc-tg-1", Platform: "telegram"})
	if err != nil || ev3.Cursor != 3 {
		t.Fatalf("AppendEvent after reopen: ev=%+v err=%v", ev3, err)
	}
	evs, err := s2.ListEventsAfter(ctx, 0, storage.EventFilter{Topics: []string{"inbound.message"}}, 10)
	if err != nil || len(evs) != 2 || evs[0].Message == nil || evs[0].Message.Text != "hello society" {
		t.Fatalf("ListEventsAfter after reopen: %+v err=%v", evs, err)
	}

	// Verify Blob persisted
	rc, gotMeta, err := s2.GetBlob(ctx, blobMeta.BlobSHA256)
	if err != nil {
		t.Fatalf("GetBlob after reopen: %v", err)
	}
	rawBlob, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(rawBlob, blobBytes) || gotMeta.Filename != "avatar.png" || gotMeta.AccountID != "acc-tg-1" || gotMeta.MimeType != "image/png" {
		t.Fatalf("reopened blob mismatch: meta=%+v bytes=%x", gotMeta, rawBlob)
	}

	// Verify Plugin + PluginKV persisted and isolated
	gotPlug, err := s2.GetPlugin(ctx, "auto-greeter")
	if err != nil || gotPlug.SourceCode != plug.SourceCode || !gotPlug.Enabled {
		t.Fatalf("GetPlugin after reopen: %+v err=%v", gotPlug, err)
	}
	enabledTrue := true
	plugs, err := s2.ListPlugins(ctx, storage.PluginFilter{Kind: domain.PluginKindJS, Enabled: &enabledTrue})
	if err != nil || len(plugs) != 1 {
		t.Fatalf("ListPlugins after reopen: len=%d err=%v", len(plugs), err)
	}
	kv, err := s2.GetPluginKV(ctx, "auto-greeter", "user:1")
	if err != nil || kv.ValueJSON != `{"greeted":true}` {
		t.Fatalf("GetPluginKV after reopen: %+v err=%v", kv, err)
	}
	if err := s2.PurgePluginKV(ctx, "auto-greeter"); err != nil {
		t.Fatalf("PurgePluginKV: %v", err)
	}
	if _, err := s2.GetPluginKV(ctx, "auto-greeter", "user:1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after PurgePluginKV, got %v", err)
	}
	// Other plugin's KV must remain untouched!
	if kvOther, err := s2.GetPluginKV(ctx, "other-plugin", "user:1"); err != nil || kvOther.ValueJSON != `{"greeted":false}` {
		t.Fatalf("other-plugin KV affected by purge: %+v err=%v", kvOther, err)
	}

	// Verify Idempotency persisted
	idem, err := s2.GetIdempotency(ctx, "send:acc-tg-1:idem-1", now.Add(time.Hour))
	if err != nil || idem.RequestHash != "hash-abc" || idem.ResponseJSON != `{"message_id":"m-99"}` {
		t.Fatalf("GetIdempotency after reopen: %+v err=%v", idem, err)
	}

	// Verify RemoteNode persisted
	nodes, err := s2.ListRemoteNodes(ctx, storage.RemoteNodeFilter{Status: domain.BridgeNodeStatusOnline, Platform: "wechat"})
	if err != nil || len(nodes) != 1 || nodes[0].NodeID != "node-hk-1" {
		t.Fatalf("ListRemoteNodes after reopen: %+v err=%v", nodes, err)
	}

	// Verify APIKey persisted + hash lookup
	gotKey, err := s2.GetAPIKeyByHash(ctx, "sha256-deadbeef")
	if err != nil || gotKey.KeyID != "key-1" || gotKey.Name != "CLI Admin" {
		t.Fatalf("GetAPIKeyByHash after reopen: %+v err=%v", gotKey, err)
	}

	// Verify Schedule + ListDueSchedules
	dueEarly, err := s2.ListDueSchedules(ctx, now.Add(5*time.Minute), 10)
	if err != nil || len(dueEarly) != 0 {
		t.Fatalf("ListDueSchedules before run_at: %+v err=%v", dueEarly, err)
	}
	dueNow, err := s2.ListDueSchedules(ctx, now.Add(10*time.Minute), 10)
	if err != nil || len(dueNow) != 1 || dueNow[0].ScheduleID != "sched-1" {
		t.Fatalf("ListDueSchedules at run_at: %+v err=%v", dueNow, err)
	}

	// Verify Draft persisted
	gotDraft, err := s2.GetDraft(ctx, "acc-tg-1", "draft-1")
	if err != nil || gotDraft.Title != "Draft Title" || len(gotDraft.Tags) != 2 {
		t.Fatalf("GetDraft after reopen: %+v err=%v", gotDraft, err)
	}
	drafts, err := s2.ListDrafts(ctx, "acc-tg-1")
	if err != nil || len(drafts) != 1 {
		t.Fatalf("ListDrafts after reopen: %+v err=%v", drafts, err)
	}

	// Verify Generic Record persisted
	gotRec, err := s2.GetRecord(ctx, "audit", "entry-001")
	if err != nil || gotRec.PayloadJSON != `{"action":"login"}` {
		t.Fatalf("GetRecord after reopen: %+v err=%v", gotRec, err)
	}
	recs, err := s2.ListRecords(ctx, "audit", "entry-", 5)
	if err != nil || len(recs) != 1 {
		t.Fatalf("ListRecords after reopen: %+v err=%v", recs, err)
	}

	// Verify DeleteAccount
	if err := s2.DeleteAccount(ctx, "acc-tg-1"); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}
	if err := s2.DeleteAccount(ctx, "acc-tg-1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("second DeleteAccount: got %v, want ErrNotFound", err)
	}
}

func TestConfig20VersionHistoryPruning(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	base := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for i := 1; i <= 25; i++ {
		rev, err := s.SetConfig(ctx, "rate.limit", fmt.Sprintf("%d", i), "tester", base.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatalf("SetConfig %d: %v", i, err)
		}
		if rev.Revision != int64(i) {
			t.Fatalf("SetConfig %d rev = %d", i, rev.Revision)
		}
	}

	cur, err := s.GetConfig(ctx, "rate.limit")
	if err != nil || cur.Revision != 25 || cur.ValueJSON != "25" {
		t.Fatalf("GetConfig: %+v err=%v", cur, err)
	}

	hist, err := s.ListConfigHistory(ctx, "rate.limit", 0)
	if err != nil {
		t.Fatalf("ListConfigHistory: %v", err)
	}
	if len(hist) != MaxConfigHistory {
		t.Fatalf("len(ListConfigHistory) = %d, want %d", len(hist), MaxConfigHistory)
	}
	if hist[0].Revision != 25 || hist[len(hist)-1].Revision != 6 {
		t.Fatalf("history revision range = [%d..%d], want [25..6]", hist[0].Revision, hist[len(hist)-1].Revision)
	}

	top5, err := s.ListConfigHistory(ctx, "rate.limit", 5)
	if err != nil || len(top5) != 5 || top5[0].Revision != 25 || top5[4].Revision != 21 {
		t.Fatalf("ListConfigHistory limit=5: %+v err=%v", top5, err)
	}

	var activeCnt, histCnt int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM configs WHERE path = 'rate.limit' AND cur = 1`).Scan(&activeCnt); err != nil {
		t.Fatalf("count active: %v", err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM configs WHERE path = 'rate.limit' AND cur = 0`).Scan(&histCnt); err != nil {
		t.Fatalf("count historical: %v", err)
	}
	if activeCnt != 1 || histCnt != MaxConfigHistory-1 {
		t.Fatalf("row counts active=%d historical=%d, want 1 and %d", activeCnt, histCnt, MaxConfigHistory-1)
	}

	if err := s.DeleteConfig(ctx, "rate.limit"); err != nil {
		t.Fatalf("DeleteConfig: %v", err)
	}
	if _, err := s.GetConfig(ctx, "rate.limit"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetConfig after delete: got %v, want ErrNotFound", err)
	}
}

func TestEventCursorsPruningAndExpiry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	if earliest, err := s.EarliestCursor(ctx); err != nil || earliest != 0 {
		t.Fatalf("empty EarliestCursor: %d err=%v", earliest, err)
	}
	if latest, err := s.LatestCursor(ctx); err != nil || latest != 0 {
		t.Fatalf("empty LatestCursor: %d err=%v", latest, err)
	}

	for i := 1; i <= 10; i++ {
		platform := "telegram"
		if i%2 == 0 {
			platform = "x"
		}
		ev, err := s.AppendEvent(ctx, domain.EventEnvelope{
			EventID:   fmt.Sprintf("ev-%d", i),
			Topic:     "inbound.message",
			AccountID: fmt.Sprintf("acc-%d", i%3),
			Platform:  platform,
		})
		if err != nil || ev.Cursor != int64(i) {
			t.Fatalf("AppendEvent %d: cursor=%d err=%v", i, ev.Cursor, err)
		}
	}

	// Prune cursors < 6 (deletes 1..5, retains 6..10).
	pruned, err := s.PruneEventsBefore(ctx, 6)
	if err != nil || pruned != 5 {
		t.Fatalf("PruneEventsBefore(6): pruned=%d err=%v", pruned, err)
	}
	if earliest, err := s.EarliestCursor(ctx); err != nil || earliest != 6 {
		t.Fatalf("EarliestCursor after prune: %d err=%v", earliest, err)
	}
	if latest, err := s.LatestCursor(ctx); err != nil || latest != 10 {
		t.Fatalf("LatestCursor after prune: %d err=%v", latest, err)
	}

	// Requesting cursor 4 (< 6-1) MUST return domain.ErrCursorExpired!
	_, err = s.ListEventsAfter(ctx, 4, storage.EventFilter{}, 100)
	if !errors.Is(err, domain.ErrCursorExpired) {
		t.Fatalf("ListEventsAfter(4): got %v, want domain.ErrCursorExpired", err)
	}
	if de, ok := domain.AsDomainError(err); !ok || de.Details["earliest_cursor"] != int64(6) {
		t.Fatalf("expected earliest_cursor=6 in DomainError details, got %+v", de)
	}

	// Requesting cursor 5 (== earliest-1) succeeds with no gap (cursors 6..10).
	evs, err := s.ListEventsAfter(ctx, 5, storage.EventFilter{}, 100)
	if err != nil || len(evs) != 5 || evs[0].Cursor != 6 || evs[4].Cursor != 10 {
		t.Fatalf("ListEventsAfter(5): len=%d err=%v", len(evs), err)
	}

	// Filter by platform and limit.
	xEvs, err := s.ListEventsAfter(ctx, 0, storage.EventFilter{Platforms: []string{"x"}}, 2)
	if err != nil || len(xEvs) != 2 || xEvs[0].Cursor != 6 || xEvs[1].Cursor != 8 {
		t.Fatalf("ListEventsAfter filtered x limit=2: %+v err=%v", xEvs, err)
	}

	// Prune ALL retained events; LatestCursor stays 10 and next append gets cursor 11.
	prunedAll, err := s.PruneEventsBefore(ctx, 11)
	if err != nil || prunedAll != 5 {
		t.Fatalf("PruneEventsBefore(11): pruned=%d err=%v", prunedAll, err)
	}
	if earliest, err := s.EarliestCursor(ctx); err != nil || earliest != 0 {
		t.Fatalf("EarliestCursor after full prune: %d err=%v", earliest, err)
	}
	if latest, err := s.LatestCursor(ctx); err != nil || latest != 10 {
		t.Fatalf("LatestCursor after full prune: %d err=%v", latest, err)
	}
	ev11, err := s.AppendEvent(ctx, domain.EventEnvelope{EventID: "ev-11", Topic: "inbound.message"})
	if err != nil || ev11.Cursor != 11 {
		t.Fatalf("AppendEvent after full prune: cursor=%d err=%v", ev11.Cursor, err)
	}
}

func TestBlobDedupAndValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	payload := []byte("society-v2-content-addressed-blob")
	m1, dedup1, err := s.PutBlob(ctx, domain.BlobMeta{MimeType: "text/plain", Filename: "note.txt"}, payload)
	if err != nil || dedup1 {
		t.Fatalf("PutBlob 1: meta=%+v dedup=%v err=%v", m1, dedup1, err)
	}

	// Second upload of identical bytes deduplicates and preserves original metadata.
	m2, dedup2, err := s.PutBlob(ctx, domain.BlobMeta{MimeType: "application/octet-stream", Filename: "dup.bin"}, payload)
	if err != nil || !dedup2 || m2.BlobSHA256 != m1.BlobSHA256 || m2.Filename != "note.txt" {
		t.Fatalf("PutBlob 2 dedup: meta=%+v dedup=%v err=%v", m2, dedup2, err)
	}

	// Wrong expected SHA-256 fails cleanly with ErrInvalidArgument.
	if _, _, err := s.PutBlob(ctx, domain.BlobMeta{BlobSHA256: strings.Repeat("0", 64)}, payload); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("PutBlob mismatched sha: got %v, want ErrInvalidArgument", err)
	}

	// Empty blob works cleanly.
	emptyMeta, emptyDedup, err := s.PutBlob(ctx, domain.BlobMeta{MimeType: "application/octet-stream"}, nil)
	if err != nil || emptyDedup || emptyMeta.SizeBytes != 0 {
		t.Fatalf("PutBlob empty: meta=%+v dedup=%v err=%v", emptyMeta, emptyDedup, err)
	}
	rc, _, err := s.GetBlob(ctx, emptyMeta.BlobSHA256)
	if err != nil {
		t.Fatalf("GetBlob empty: %v", err)
	}
	rawEmpty, _ := io.ReadAll(rc)
	_ = rc.Close()
	if len(rawEmpty) != 0 {
		t.Fatalf("expected 0 bytes, got %d", len(rawEmpty))
	}

	// GetBlobMeta & DeleteBlob
	metaOnly, err := s.GetBlobMeta(ctx, m1.BlobSHA256)
	if err != nil || metaOnly.SizeBytes != int64(len(payload)) || metaOnly.Filename != "note.txt" {
		t.Fatalf("GetBlobMeta: %+v err=%v", metaOnly, err)
	}
	if err := s.DeleteBlob(ctx, m1.BlobSHA256); err != nil {
		t.Fatalf("DeleteBlob: %v", err)
	}
	if _, err := s.GetBlobMeta(ctx, m1.BlobSHA256); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetBlobMeta after delete: got %v, want ErrNotFound", err)
	}
}

func TestIdempotency24hTTLAndConflictDetection(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)

	// Default 24h TTL when ExpiresAt is zero.
	if err := s.PutIdempotency(ctx, domain.IdempotencyRecord{
		Key:          "send:acc1:k1",
		AccountID:    "acc1",
		Operation:    "send",
		RequestHash:  "hash-1",
		ResponseJSON: `{"ok":1}`,
		CreatedAt:    t0,
	}); err != nil {
		t.Fatalf("PutIdempotency: %v", err)
	}

	// Same key + different RequestHash within TTL -> ErrIdempotencyConflict.
	if err := s.PutIdempotency(ctx, domain.IdempotencyRecord{
		Key:          "send:acc1:k1",
		AccountID:    "acc1",
		Operation:    "send",
		RequestHash:  "hash-DIFFERENT",
		ResponseJSON: `{"ok":2}`,
		CreatedAt:    t0.Add(time.Hour),
	}); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Fatalf("PutIdempotency conflict: got %v, want ErrIdempotencyConflict", err)
	}

	// Same key + same RequestHash within TTL -> ErrAlreadyExists.
	if err := s.PutIdempotency(ctx, domain.IdempotencyRecord{
		Key:          "send:acc1:k1",
		AccountID:    "acc1",
		Operation:    "send",
		RequestHash:  "hash-1",
		ResponseJSON: `{"ok":1}`,
		CreatedAt:    t0.Add(time.Hour),
	}); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("PutIdempotency duplicate same hash: got %v, want ErrAlreadyExists", err)
	}

	// Readable before 24h, expired at 24h.
	got, err := s.GetIdempotency(ctx, "send:acc1:k1", t0.Add(23*time.Hour+59*time.Minute))
	if err != nil || got.ResponseJSON != `{"ok":1}` {
		t.Fatalf("GetIdempotency before 24h: %+v err=%v", got, err)
	}
	if _, err := s.GetIdempotency(ctx, "send:acc1:k1", t0.Add(24*time.Hour)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetIdempotency at 24h: got %v, want ErrNotFound", err)
	}

	// Put another key created at t0+12h (expires at t0+36h), then prune at t0+25h.
	if err := s.PutIdempotency(ctx, domain.IdempotencyRecord{
		Key:          "send:acc1:k2",
		AccountID:    "acc1",
		Operation:    "send",
		RequestHash:  "hash-2",
		ResponseJSON: `{"ok":2}`,
		CreatedAt:    t0.Add(12 * time.Hour),
	}); err != nil {
		t.Fatalf("PutIdempotency k2: %v", err)
	}
	pruned, err := s.PruneExpiredIdempotency(ctx, t0.Add(25*time.Hour))
	if err != nil || pruned != 1 {
		t.Fatalf("PruneExpiredIdempotency: pruned=%d err=%v", pruned, err)
	}
	if _, err := s.GetIdempotency(ctx, "send:acc1:k2", t0.Add(25*time.Hour)); err != nil {
		t.Fatalf("k2 should still be active at t0+25h: %v", err)
	}

	// Reusing expired key k1 after expiry succeeds cleanly.
	if err := s.PutIdempotency(ctx, domain.IdempotencyRecord{
		Key:          "send:acc1:k1",
		AccountID:    "acc1",
		Operation:    "send",
		RequestHash:  "hash-new",
		ResponseJSON: `{"ok":3}`,
		CreatedAt:    t0.Add(25 * time.Hour),
	}); err != nil {
		t.Fatalf("PutIdempotency reuse after expiry: %v", err)
	}
}

func TestConcurrentRaceSafety(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	const workers = 8
	const iters = 15

	var wg sync.WaitGroup
	errCh := make(chan error, workers*iters)

	for w := range workers {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range iters {
				if _, err := s.AppendEvent(ctx, domain.EventEnvelope{
					EventID:   fmt.Sprintf("w%d-e%d", worker, i),
					Topic:     "concurrent.test",
					AccountID: fmt.Sprintf("acc-%d", worker),
				}); err != nil {
					errCh <- fmt.Errorf("AppendEvent: %w", err)
					return
				}
				if _, err := s.SetConfig(ctx, fmt.Sprintf("cfg.%d", worker), fmt.Sprintf("%d", i), "race", time.Now().UTC()); err != nil {
					errCh <- fmt.Errorf("SetConfig: %w", err)
					return
				}
				if _, _, err := s.PutBlob(ctx, domain.BlobMeta{MimeType: "text/plain"}, []byte(fmt.Sprintf("blob-%d-%d", worker, i%3))); err != nil {
					errCh <- fmt.Errorf("PutBlob: %w", err)
					return
				}
				if _, err := s.SetPluginKV(ctx, fmt.Sprintf("p-%d", worker), fmt.Sprintf("k-%d", i), `{"v":1}`, time.Now().UTC()); err != nil {
					errCh <- fmt.Errorf("SetPluginKV: %w", err)
					return
				}
				if err := s.PutRecord(ctx, "race", fmt.Sprintf("w%d-i%d", worker, i), `{"ok":true}`, time.Now().UTC()); err != nil {
					errCh <- fmt.Errorf("PutRecord: %w", err)
					return
				}
				if i%5 == 0 {
					if _, err := s.Info(ctx); err != nil {
						errCh <- fmt.Errorf("Info: %w", err)
						return
					}
				}
			}
		}(w)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent error: %v", err)
	}

	latest, err := s.LatestCursor(ctx)
	if err != nil || latest != workers*iters {
		t.Fatalf("LatestCursor = %d, want %d (err=%v)", latest, workers*iters, err)
	}
}

func TestDescriptorAndHydrateArgosConfig(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	desc := Descriptor(":memory:")
	inst, err := desc.New(ctx, nil, nil)
	if err != nil {
		t.Fatalf("Descriptor.New: %v", err)
	}
	st, ok := inst.(*Store)
	if !ok {
		t.Fatalf("expected *Store, got %T", inst)
	}
	defer func() { _ = st.Stop(ctx) }()

	if _, err := st.SetConfig(ctx, "server.port", `8088`, "test", time.Now().UTC()); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
	if _, err := st.SetConfig(ctx, "server.debug", `true`, "test", time.Now().UTC()); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
	if _, err := st.SetConfig(ctx, "server.name", `"society-hub"`, "test", time.Now().UTC()); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
	if _, err := st.SetConfig(ctx, "server.complex", `{"nested":true}`, "test", time.Now().UTC()); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}

	cfgStore := config.NewStore()
	if err := HydrateArgosConfig(ctx, st, cfgStore); err != nil {
		t.Fatalf("HydrateArgosConfig: %v", err)
	}
	dec := cfgStore.Sub("server")
	if got := dec.Int("port", 0); got != 8088 {
		t.Fatalf("hydrated server.port = %d, want 8088", got)
	}
	if got := dec.Bool("debug", false); !got {
		t.Fatalf("hydrated server.debug = false, want true")
	}
	if got := dec.String("name", ""); got != "society-hub" {
		t.Fatalf("hydrated server.name = %q, want society-hub", got)
	}
}

func TestRecordsCRUDAndDeletes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	if len(SchemaStatements()) != 9 {
		t.Fatalf("expected 9 compact DDL statements (6 tables + 3 indexes), got %d", len(SchemaStatements()))
	}

	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	now := time.Now().UTC()

	// Config prefix list
	if _, err := s.SetConfig(ctx, "ui.theme", `"dark"`, "u", now); err != nil {
		t.Fatalf("SetConfig ui.theme: %v", err)
	}
	if _, err := s.SetConfig(ctx, "bridge.port", `9000`, "u", now); err != nil {
		t.Fatalf("SetConfig bridge.port: %v", err)
	}
	uiCfgs, err := s.ListConfig(ctx, "ui.")
	if err != nil || len(uiCfgs) != 1 || uiCfgs[0].Key != "ui.theme" {
		t.Fatalf("ListConfig(ui.): %+v err=%v", uiCfgs, err)
	}

	// Plugin delete
	if err := s.SavePlugin(ctx, domain.PluginRecord{PluginID: "p1", Name: "P1", Kind: domain.PluginKindJS}); err != nil {
		t.Fatalf("SavePlugin: %v", err)
	}
	if err := s.DeletePlugin(ctx, "p1"); err != nil {
		t.Fatalf("DeletePlugin: %v", err)
	}
	if _, err := s.GetPlugin(ctx, "p1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetPlugin after delete: got %v, want ErrNotFound", err)
	}

	// PluginKV list with prefix/limit & delete
	if _, err := s.SetPluginKV(ctx, "p2", "a:1", `"v1"`, now); err != nil {
		t.Fatalf("SetPluginKV a:1: %v", err)
	}
	if _, err := s.SetPluginKV(ctx, "p2", "a:2", `"v2"`, now); err != nil {
		t.Fatalf("SetPluginKV a:2: %v", err)
	}
	if _, err := s.SetPluginKV(ctx, "p2", "b:1", `"v3"`, now); err != nil {
		t.Fatalf("SetPluginKV b:1: %v", err)
	}
	kvs, err := s.ListPluginKV(ctx, "p2", "a:", 1)
	if err != nil || len(kvs) != 1 || kvs[0].Key != "a:1" {
		t.Fatalf("ListPluginKV(a:, 1): %+v err=%v", kvs, err)
	}
	if err := s.DeletePluginKV(ctx, "p2", "a:1"); err != nil {
		t.Fatalf("DeletePluginKV: %v", err)
	}
	if _, err := s.GetPluginKV(ctx, "p2", "a:1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetPluginKV after delete: got %v, want ErrNotFound", err)
	}

	// RemoteNode get & delete
	if err := s.UpsertRemoteNode(ctx, domain.RemoteNodeInfo{NodeID: "n1", Status: domain.BridgeNodeStatusOnline}); err != nil {
		t.Fatalf("UpsertRemoteNode: %v", err)
	}
	if n, err := s.GetRemoteNode(ctx, "n1"); err != nil || n.NodeID != "n1" {
		t.Fatalf("GetRemoteNode: %+v err=%v", n, err)
	}
	if err := s.DeleteRemoteNode(ctx, "n1"); err != nil {
		t.Fatalf("DeleteRemoteNode: %v", err)
	}
	if _, err := s.GetRemoteNode(ctx, "n1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetRemoteNode after delete: got %v, want ErrNotFound", err)
	}

	// APIKey get, list, delete
	if err := s.SaveAPIKey(ctx, storage.APIKeyRecord{KeyID: "k1", KeyHash: "h1", Revoked: true}); err != nil {
		t.Fatalf("SaveAPIKey: %v", err)
	}
	if k, err := s.GetAPIKey(ctx, "k1"); err != nil || !k.Revoked {
		t.Fatalf("GetAPIKey: %+v err=%v", k, err)
	}
	if keys, err := s.ListAPIKeys(ctx); err != nil || len(keys) != 1 {
		t.Fatalf("ListAPIKeys: %+v err=%v", keys, err)
	}
	if err := s.DeleteAPIKey(ctx, "k1"); err != nil {
		t.Fatalf("DeleteAPIKey: %v", err)
	}
	if _, err := s.GetAPIKeyByHash(ctx, "h1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetAPIKeyByHash after delete: got %v, want ErrNotFound", err)
	}

	// Schedule get, list, delete
	if err := s.SaveSchedule(ctx, storage.ScheduleRecord{ScheduleID: "s1", AccountID: "acc1", Status: "pending", RunAt: now}); err != nil {
		t.Fatalf("SaveSchedule: %v", err)
	}
	if sc, err := s.GetSchedule(ctx, "s1"); err != nil || sc.ScheduleID != "s1" {
		t.Fatalf("GetSchedule: %+v err=%v", sc, err)
	}
	if scs, err := s.ListSchedules(ctx, "acc1"); err != nil || len(scs) != 1 {
		t.Fatalf("ListSchedules: %+v err=%v", scs, err)
	}
	if err := s.DeleteSchedule(ctx, "s1"); err != nil {
		t.Fatalf("DeleteSchedule: %v", err)
	}
	if _, err := s.GetSchedule(ctx, "s1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetSchedule after delete: got %v, want ErrNotFound", err)
	}

	// Draft delete
	if err := s.SaveDraft(ctx, domain.ContentDraft{AccountID: "acc1", DraftID: "d1", Title: "T"}); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	if err := s.DeleteDraft(ctx, "acc1", "d1"); err != nil {
		t.Fatalf("DeleteDraft: %v", err)
	}
	if _, err := s.GetDraft(ctx, "acc1", "d1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetDraft after delete: got %v, want ErrNotFound", err)
	}

	// Generic record delete
	if err := s.PutRecord(ctx, "ns", "r1", `{"x":1}`, now); err != nil {
		t.Fatalf("PutRecord: %v", err)
	}
	if err := s.DeleteRecord(ctx, "ns", "r1"); err != nil {
		t.Fatalf("DeleteRecord: %v", err)
	}
	if _, err := s.GetRecord(ctx, "ns", "r1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetRecord after delete: got %v, want ErrNotFound", err)
	}
}

