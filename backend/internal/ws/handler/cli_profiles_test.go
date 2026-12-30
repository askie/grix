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

func TestPlainACPAppBinding(t *testing.T) {
	db := testutil.NewTestDB()
	defer db.Close()
	prev := appstore.DB
	appstore.DB = db.DB
	defer func() { appstore.DB = prev }()
	ctx := context.Background()
	for _, sid := range []string{"pending", "busy", "unbound", "changed", "stopped", "versioned", "moved", "timeout"} {
		t.Run(sid, func(t *testing.T) {
			row := bindingstore.BindingRecord{AgentID: 35, SessionID: sid, ProviderKey: "acp", Cwd: "/alias", Status: "pending", WorkerStatus: "pending", Meta: map[string]any{"requested_cwd": "/alias"}}
			ack := row
			ack.BindingID, ack.Cwd, ack.WorkerStatus, ack.Status = "native", "/real", "ready", "active"
			ack.Meta = map[string]any{"agent_session_id": "native"}
			if sid != "pending" {
				row.WorkerStatus, row.BindingID, row.Cwd = "busy", "native", "/real"
				row.Meta["model_id"] = "selected"
				row.Meta["acp_commands"] = []string{}
			}
			switch sid {
			case "unbound":
				row.Retire("")
			case "changed":
				row.BindingID = "other"
			case "moved":
				row.Cwd = "/other"
			case "stopped":
				row.WorkerStatus = "stopped"
			case "versioned":
				row.Meta["cli_binding_id"] = "v2"
			}
			if err := bindingstore.UpsertBinding(ctx, row); err != nil {
				t.Fatal(err)
			}
			if sid == "timeout" {
				if written, err := bindingstore.FinishPendingBinding(ctx, ack); err != nil || written {
					t.Fatal("timeout overwrote live state", err)
				}
			} else if err := confirmPlainACP(ctx, &ack, "/alias"); (err == nil) != (sid == "pending" || sid == "busy") {
				t.Fatal(err)
			}
			got, _, err := bindingstore.LoadBinding(ctx, 35, sid)
			if err != nil {
				t.Fatal(err)
			}
			if sid == "pending" || sid == "busy" {
				if got.WorkerStatus != ack.WorkerStatus || got.BindingID != "native" || got.Cwd != "/real" || got.Status != "active" || got.Meta["requested_cwd"] != nil {
					t.Fatal(got)
				}
			} else if got.Status != row.Status || got.Cwd != row.Cwd || got.BindingID != row.BindingID {
				t.Fatal(got)
			}
			if row.WorkerStatus == "busy" && (got.WorkerStatus != "busy" || got.Meta["model_id"] != "selected" || got.Meta["acp_commands"] == nil) {
				t.Fatal(got)
			}
		})
	}
}

func TestPlainACPClients(t *testing.T) {
	for _, brand := range []string{"kiro", "qwen", "kimi", "gemini", "copilot", "dim", "qodercli", "qoderclicn", "mcode", "traecli", "codebuddy", "grok", "qwenpaw", "zeroclaw", "reasonix", "hermes", "acp"} {
		if !model.IsLegacyACPClient(brand) || normalizeAgentSessionProviderKey(brand) != "acp" {
			t.Error(brand)
		}
	}
	for _, brand := range []string{"cursor", "agy", "kilo", "claude", "openhuman", "unknown"} {
		if model.IsLegacyACPClient(brand) {
			t.Error(brand)
		}
	}
}
