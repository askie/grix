package handler

import (
	"context"
	"testing"

	bindingstore "github.com/askie/grix/backend/internal/agenttoolbar/store"
	"github.com/askie/grix/backend/internal/pkg/testutil"
	appstore "github.com/askie/grix/backend/internal/store"

	"github.com/askie/grix/backend/internal/model"
)

func TestCLIProviderBindings(t *testing.T) {
	for _, p := range model.CLIProfiles() {
		if got := normalizeAgentSessionProviderKey(p.ID); got != p.Provider || !agentSessionBindProviderKeyWhitelist[got] || len(got) > 32 {
			t.Errorf("%s: %s", p.ID, got)
		}
	}
}

func TestCLIAppBindingReplyDoesNotOverwriteWorker(t *testing.T) {
	db := testutil.NewTestDB()
	defer db.Close()
	prev := appstore.DB
	appstore.DB = db.DB
	defer func() { appstore.DB = prev }()
	ctx := context.Background()
	row := bindingstore.BindingRecord{AgentID: 35, SessionID: "cli", ProviderKey: "acp", Status: "pending", WorkerStatus: "pending", Cwd: "/alias"}
	save := func() {
		t.Helper()
		if err := bindingstore.UpsertBinding(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	save()
	ack := row
	ack.Status, ack.WorkerStatus, ack.Cwd, ack.BindingID = "active", "ready", "/real", "native"
	ack.Meta = map[string]any{"cli_binding_id": "first"}
	if err := confirmCLIAppBinding(ctx, ack); err != nil {
		t.Fatal(err)
	}
	got, _, err := bindingstore.LoadBinding(ctx, 35, "cli")
	if err != nil || got.Cwd != "/real" || got.BindingID != "native" || got.Meta["cli_binding_id"] != "first" {
		t.Fatal(got, err)
	}
	row = ack
	row.Meta = map[string]any{"cli_binding_id": "first", "model_id": "selected"}
	row.WorkerStatus = "busy"
	save()
	if err := confirmCLIAppBinding(ctx, ack); err != nil {
		t.Fatal(err)
	}
	if updated, err := bindingstore.FinishPendingBinding(ctx, ack); updated || err != nil {
		t.Fatal(updated, err)
	}
	got, _, err = bindingstore.LoadBinding(ctx, 35, "cli")
	if err != nil || got.WorkerStatus != "busy" || got.Meta["model_id"] != "selected" {
		t.Fatal(got, err)
	}
	row.Meta["cli_binding_id"] = "second"
	save()
	if err := confirmCLIAppBinding(ctx, ack); err == nil {
		t.Fatal("stale open confirmed after rebind")
	}
	row.Status, row.Cwd = "unbound", ""
	save()
	if err := confirmCLIAppBinding(ctx, ack); err == nil {
		t.Fatal("stale open confirmed after unbind")
	}
}
