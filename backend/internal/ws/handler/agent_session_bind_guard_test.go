package handler

import (
	"context"
	"testing"
	"time"

	"github.com/askie/grix/backend/internal/agentsync"
	toolruntime "github.com/askie/grix/backend/internal/agenttoolbar/runtime"
	bindingstore "github.com/askie/grix/backend/internal/agenttoolbar/store"
	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/snowflake"
	"github.com/askie/grix/backend/internal/pkg/testutil"
	"github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/ws/agentapi"
	"github.com/askie/grix/backend/internal/ws/protocol"
)

// 守卫:绑定复用前必须确认会话存活。已删除/他人所有的会话一旦被复用,
// 用户会被带进一个打不开的死会话,对应的 provider 会话也永远无法重新导入。
func TestBindSessionAliveRejectsDeletedOrForeignSession(t *testing.T) {
	testDB := testutil.NewTestDB()
	defer testDB.Close()
	store.DB = testDB.DB
	store.RDB = nil

	ownerID := int64(9101)
	if err := testDB.DB.Create(&model.Session{
		SessionID: "bind-alive", OwnerID: ownerID, SessionType: model.SessionTypeDirect,
	}).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := testDB.DB.Create(&model.Session{
		SessionID: "bind-deleted", OwnerID: ownerID, SessionType: model.SessionTypeDirect, IsDeleted: true,
	}).Error; err != nil {
		t.Fatalf("create deleted session: %v", err)
	}

	if !bindSessionAlive("bind-alive", ownerID) {
		t.Fatal("alive owned session should be reusable")
	}
	if bindSessionAlive("bind-deleted", ownerID) {
		t.Fatal("deleted session must not be reused")
	}
	if bindSessionAlive("bind-alive", ownerID+1) {
		t.Fatal("session owned by someone else must not be reused")
	}
	if bindSessionAlive("bind-missing", ownerID) {
		t.Fatal("missing session must not be reused")
	}
}

// 守卫:导入意图只在状态行缺失时播种。绑定重试若把已有状态重置回
// queued/cursor 0,重导区间会包含首次导入后新增的 live 轮次,产生重复消息。
func TestSeedImportIntentIfAbsentDoesNotResetExistingState(t *testing.T) {
	testDB := testutil.NewTestDB()
	defer testDB.Close()
	store.DB = testDB.DB
	store.RDB = nil
	if err := snowflake.Init(1); err != nil {
		t.Fatalf("init snowflake: %v", err)
	}

	ctx := context.Background()
	ident := agentsync.SyncIdentity{
		AgentID: 9201, OwnerID: 9202, SessionID: "seed-intent-session",
		ProviderKey: "codex", BindingID: "thread-1", SyncRunID: agentsync.NewSyncRunID(),
	}

	seedImportIntentIfAbsent(ctx, ident)
	state, found, err := agentsync.LoadState(ctx, ident)
	if err != nil || !found {
		t.Fatalf("state after first seed: found=%v err=%v", found, err)
	}
	if state.Status != model.AgentSessionSyncStatusQueued {
		t.Fatalf("first seed status=%s want=queued", state.Status)
	}

	// 模拟导入已完成后的一次绑定重试:状态必须保持 completed,不得回退。
	if err := agentsync.MarkCompleted(ctx, ident, "cursor-end", 5); err != nil {
		t.Fatalf("mark completed: %v", err)
	}
	seedImportIntentIfAbsent(ctx, ident)
	state, found, err = agentsync.LoadState(ctx, ident)
	if err != nil || !found {
		t.Fatalf("state after retry seed: found=%v err=%v", found, err)
	}
	if state.Status != model.AgentSessionSyncStatusCompleted || state.Cursor != "cursor-end" {
		t.Fatalf("retry seed must not reset state, got status=%s cursor=%s", state.Status, state.Cursor)
	}
}

func TestConfirmACPImportKeepsReadyState(t *testing.T) {
	db := testutil.NewTestDB()
	old := store.DB
	store.DB = db.DB
	defer func() { store.DB = old; db.Close() }()
	ctx := context.Background()
	ack := bindingstore.BindingRecord{AgentID: 42, SessionID: "chat", ProviderKey: "acp", BindingID: "native", Cwd: "/work", Status: "active", WorkerStatus: "ready", Meta: map[string]any{"cli_binding_id": "current", "agent_session_id": "native"}}
	for _, worker := range []string{"pending", "ready", "busy"} {
		before := ack
		before.Status = "pending"
		before.WorkerStatus = worker
		before.Meta = map[string]any{"requested_cwd": "/work", "title": "original", "acp_commands": []string{}, "available_models": []string{"A"}}
		if worker == "busy" {
			before.Meta["cli_binding_id"] = "current"
		}
		if err := bindingstore.UpsertBinding(ctx, before); err != nil {
			t.Fatal(err)
		}
		if err := confirmACPImport(ctx, ack); err != nil {
			t.Fatal(err)
		}
		if err := confirmACPImport(ctx, ack); err != nil {
			t.Fatal(err)
		}
		got, ok, err := bindingstore.LoadBinding(ctx, 42, "chat")
		if err != nil || !ok || got.Status != "active" || got.Meta["cli_binding_id"] != "current" || got.Meta["acp_commands"] == nil || got.Meta["available_models"] == nil || got.Meta["requested_cwd"] != nil || got.Meta["title"] != "original" || worker == "busy" && got.WorkerStatus != "busy" {
			t.Fatalf("%+v err=%v", got, err)
		}
	}
	for _, stale := range []string{"cwd", "id", "generation", "unbound"} {
		row := ack
		switch stale {
		case "cwd":
			row.Cwd = "/other"
		case "id":
			row.BindingID = "other"
		case "generation":
			row.Meta = map[string]any{"cli_binding_id": "next"}
		case "unbound":
			row.Cwd = ""
			row.Status = "unbound"
		}
		if err := bindingstore.UpsertBinding(ctx, row); err != nil {
			t.Fatal(err)
		}
		if err := confirmACPImport(ctx, ack); err == nil {
			t.Fatalf("accepted stale %s", stale)
		}
	}
}

func TestDiskImportNeedsCapabilityBeforeReservation(t *testing.T) {
	db := testutil.NewTestDB()
	defer db.Close()
	oldDB, oldRedis := store.DB, store.RDB
	store.DB, store.RDB = db.DB, testutil.NewMockRedis()
	defer func() { _ = store.RDB.Close(); store.DB, store.RDB = oldDB, oldRedis }()
	ctx := context.Background()
	m := &agentapi.Manager{}
	for i, brand := range []string{"gemini", "qwen", "kiro", "kimi", "copilot", "qodercli", "qoderclicn", "dim"} {
		aid := int64(70 + i)
		if err := db.DB.Create(&model.Agent{ID: aid, OwnerID: 1, Status: 1, AgentClientType: brand, ProviderType: 3, AgentName: brand}).Error; err != nil {
			t.Fatal(err)
		}
		req := protocol.AgentSessionBindPayload{AgentID: aid, Cwd: "/work", AgentSessionID: "native"}
		if res := handleAgentSessionBindAsync(1, req, m); res.Code != "agent_offline" {
			t.Fatal(res)
		}
		profile := toolruntime.Profile{AgentID: aid, OwnerID: 1, ClientType: brand, Online: true, LeaseUntil: time.Now().Add(time.Minute).UnixMilli()}
		if err := toolruntime.StoreProfileForOwner(ctx, profile, time.Minute); err != nil {
			t.Fatal(err)
		}
		if res := handleAgentSessionBindAsync(1, req, m); res.Code != "connector_upgrade_required" || res.SessionID != "" {
			t.Fatal(res)
		}
		profile.Capabilities = []string{"acp_history_v1"}
		if err := toolruntime.StoreProfileForOwner(ctx, profile, time.Minute); err != nil {
			t.Fatal(err)
		}
		if _, ok := m.ACPHistorySupport(aid, 1, brand); !ok {
			t.Fatal(brand)
		}
	}
	for _, v := range []any{&model.Session{}, &model.AgentSessionBinding{}, &model.AgentSessionSyncState{}} {
		var count int64
		if err := db.DB.Model(v).Count(&count).Error; err != nil || count != 0 {
			t.Fatal(count, err)
		}
	}
}

func TestOnlyMatchingFailedACPEntryCanRetry(t *testing.T) {
	db := testutil.NewTestDB()
	defer db.Close()
	old := store.DB
	store.DB = db.DB
	defer func() { store.DB = old }()
	entries := []map[string]any{}
	for _, id := range []string{"failed", "active", "other", "pending"} {
		status := id
		if id == "other" {
			status = "failed"
		}
		row := bindingstore.BindingRecord{AgentID: 11, SessionID: id, ProviderKey: "acp", BindingID: id, Cwd: "/work", Status: status, Meta: map[string]any{"requires_cli_binding_id": true, "agent_session_id": id}}
		if err := bindingstore.UpsertBinding(context.Background(), row); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, map[string]any{"agentType": "qwen", "aibotSessionId": id, "agentSessionId": id, "cwd": "/work"})
	}
	entries[2]["cwd"] = "/elsewhere"
	exposeFailedACPImports(11, entries)
	for i, e := range entries {
		if (e["aibotSessionId"] == nil) != (i == 0) {
			t.Fatal(entries)
		}
	}
}
