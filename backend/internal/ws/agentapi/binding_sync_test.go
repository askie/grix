package agentapi

import (
	"context"
	"testing"

	toolstore "github.com/askie/grix/backend/internal/agenttoolbar/store"
	"github.com/askie/grix/backend/internal/ws/protocol"
)

func TestNativeReplacementReconcilesOnlyLiveBinding(t *testing.T) {
	defer setupUnbindFeedbackTest(t)()
	ctx := context.Background()
	m := &Manager{}
	for _, brand := range []string{"gemini", "qwen", "kiro", "kimi", "copilot", "qodercli", "qoderclicn", "dim", "grok", "mcode", "traecli", "codebuddy", "qwenpaw", "zeroclaw", "reasonix", "cursor", "codex", "opencode", "deveco"} {
		t.Run(brand, func(t *testing.T) {
			conn := &agentConn{agentID: 31, clientType: brand, isPrimary: true}
			provider := "acp"
			switch brand {
			case "codex", "opencode", "deveco":
				provider = brand
			}
			row := toolstore.BindingRecord{AgentID: 31, SessionID: brand, ProviderKey: provider, Cwd: "/work", BindingID: "A", Status: "active", WorkerStatus: "busy", Meta: map[string]any{"agent_session_id": "A", "model_id": "saved"}}
			if err := toolstore.UpsertBinding(ctx, row); err != nil {
				t.Fatal(err)
			}
			meta := map[string]any{"outcome": "binding_recreated", "previous_session_id": "B", "recreated_session_id": "C", "model_id": "stale"}
			sync := func(cwd string) bool { return m.persistBindingUpdate(conn, brand, cwd, "", meta, true) }
			if sync("/work") {
				t.Fatal("unknown predecessor accepted")
			}
			meta["previous_session_ids"] = []any{"B", "A"}
			if sync("/wrong") || !sync("/work") || sync("/work") {
				t.Fatal("incorrect compare and swap")
			}
			meta["previous_session_id"] = "A"
			meta["recreated_session_id"] = "B"
			if sync("/work") {
				t.Fatal("late update applied")
			}
			got, ok, err := toolstore.LoadBinding(ctx, 31, brand)
			if err != nil || !ok || got.BindingID != "C" || got.Meta["agent_session_id"] != "C" || got.Meta["model_id"] != "saved" || got.WorkerStatus != "busy" {
				t.Fatal(got, err)
			}
		})
	}
}

func TestUpgradeACPHistory(t *testing.T) {
	defer setupUnbindFeedbackTest(t)()
	ctx := context.Background()
	for _, brand := range []string{"gemini", "qwen", "kiro", "kimi", "copilot", "qodercli", "qoderclicn", "dim"} {
		t.Run(brand, func(t *testing.T) {
			conn := &agentConn{agentID: 31, ownerID: 2, isPrimary: true, clientType: brand}
			m := &Manager{conns: map[int64]map[int64]*agentConn{31: {2: conn}}}
			open := protocol.LocalActionPayload{ActionType: "session_control", Params: map[string]any{"verb": "open", "agent_session_id": "native"}}
			if online, ok := m.ACPHistorySupport(31, 2, brand); !online || ok || prepareACPReopen(conn, &open) == nil {
				t.Fatal("old connector accepted")
			}
			conn.capabilities = []string{acpHistoryCapability}
			if _, ok := m.ACPHistorySupport(31, 2, brand); !ok || prepareACPReopen(conn, &open) != nil {
				t.Fatal("upgrade not detected")
			}
			if _, ok := m.ACPHistorySupport(31, 3, brand); ok {
				t.Fatal("foreign owner")
			}
			gen := map[string]any{"outcome": "binding_restored", "cli_binding_id": "gen", "acp_session_id": brand, "model_id": "wrong"}
			sync := func(sid, cwd string) bool { return m.persistBindingUpdate(conn, sid, cwd, "", gen, true) }
			if sync(brand, "/work") {
				t.Fatal("created missing row")
			}
			for _, status := range []string{"failed", "pending", "deleted", "unbound", "active"} {
				sid := brand + status
				row := toolstore.BindingRecord{AgentID: 31, SessionID: sid, ProviderKey: "acp", BindingID: sid, Cwd: "/work", Status: status, WorkerStatus: "busy", Meta: map[string]any{"agent_session_id": sid, "model_id": "keep"}}
				if err := toolstore.UpsertBinding(ctx, row); err != nil {
					t.Fatal(err)
				}
				if sync(sid, "/work") {
					t.Fatal("wrong native")
				}
				gen["acp_session_id"] = sid
				if sync(sid, "/other") || sync(sid, "/work") != (status == "active") {
					t.Fatal(status)
				}
				if status != "active" {
					continue
				}
				gen["cli_binding_id"] = "other"
				if sync(sid, "/work") || m.persistBindingUpdate(conn, sid, "/work", "ready", map[string]any{"outcome": "binding_recreated", "previous_session_id": sid, "recreated_session_id": "different"}, false) {
					t.Fatal("overwrote generation")
				}
				got, _, err := toolstore.LoadBinding(ctx, 31, sid)
				if err != nil || got.BindingID != sid || got.Meta["cli_binding_id"] != "gen" || got.Meta["requires_cli_binding_id"] != true || got.Meta["model_id"] != "keep" || got.WorkerStatus != "busy" {
					t.Fatal(got, err)
				}
			}
		})
	}
}
