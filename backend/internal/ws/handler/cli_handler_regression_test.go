package handler

import (
	"context"
	"errors"
	"github.com/askie/grix/backend/internal/agentsync"
	bindingstore "github.com/askie/grix/backend/internal/agenttoolbar/store"
	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/snowflake"
	"github.com/askie/grix/backend/internal/pkg/testutil"
	"github.com/askie/grix/backend/internal/store"
	"testing"
	"time"
)

func TestCLIRegressionFailedImportRebind(t *testing.T) {
	db := testutil.NewTestDB()
	old := store.DB
	store.DB = db.DB
	defer func() { store.DB = old; db.Close() }()
	if err := snowflake.Init(1); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id := agentsync.SyncIdentity{AgentID: 42, SessionID: "chat", OwnerID: 7, ProviderKey: "acp", BindingID: "native", SyncRunID: "first"}
	if err := store.DB.Create(&model.Session{SessionID: id.SessionID, OwnerID: id.OwnerID, SessionType: model.SessionTypeDirect}).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := store.DB.Create(&[]model.SessionMember{
		{SessionID: "chat", MemberID: id.OwnerID, MemberType: 1, Role: 3, JoinedAt: now, LastActiveAt: now},
		{SessionID: "chat", MemberID: id.AgentID, MemberType: 2, Role: 1, JoinedAt: now, LastActiveAt: now},
	}).Error; err != nil {
		t.Fatal(err)
	}
	open := func(generation string) {
		pending := bindingstore.BindingRecord{AgentID: 42, SessionID: "chat", ProviderKey: "acp", BindingID: "native", Cwd: "/ws", Status: "pending", WorkerStatus: "pending"}
		if ok, err := bindingstore.ReserveACPImport(ctx, pending); !ok || err != nil {
			t.Fatal(ok, err)
		}
		seedImportIntentIfAbsent(ctx, id)
		pending.Status, pending.WorkerStatus = "active", "ready"
		pending.Meta = map[string]any{"cli_binding_id": generation}
		if err := confirmACPImport(ctx, pending); err != nil {
			t.Fatal(err)
		}
	}
	open("A")
	if err := agentsync.BeginCLIPage(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	n, err := agentsync.ImportPage(ctx, agentsync.ImportPageParams{SyncIdentity: id, Messages: []agentsync.NativeMessage{{NativeMessageID: "m1", Role: "user", Content: "hello", CreatedAt: now}}, CLI: &agentsync.CLIPageCheckpoint{Generation: "A", More: true, NextCursor: "cursor-of-A"}})
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := agentsync.BeginCLIPage(ctx, id, "cursor-of-A"); err != nil {
		t.Fatal(err)
	}
	if err := agentsync.FailCLIPage(ctx, id, "cursor-of-A", errors.New("offline")); err != nil {
		t.Fatal(err)
	}
	open("A")
	if cur, err := agentsync.LoadCursor(ctx, id); err != nil || cur != "cursor-of-A" {
		t.Fatal(cur, err)
	}
	ok, err := bindingstore.UpdateACPImport(ctx, 42, "chat", func(r *bindingstore.BindingRecord) bool {
		r.Cwd, r.BindingID, r.Status, r.WorkerStatus = "", "", "unbound", "stopped"
		r.Meta = map[string]any{"retired_cli_binding_id": "A"}
		return true
	})
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	id.SyncRunID = "second"
	open("B")
	state, _, err := agentsync.LoadState(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if state.Cursor != "resume:QQ:cursor-of-A" || state.Imported != 1 || state.Status != model.AgentSessionSyncStatusQueued {
		t.Fatalf("new generation B still uses %q, status=%s, imported=%d", state.Cursor, state.Status, state.Imported)
	}
}
