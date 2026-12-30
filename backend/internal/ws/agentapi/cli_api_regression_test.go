package agentapi

import (
	"context"
	toolstore "github.com/askie/grix/backend/internal/agenttoolbar/store"
	"testing"
)

func TestCLIRegressionMultipleRebind(t *testing.T) {
	defer setupUnbindFeedbackTest(t)()
	ctx := context.Background()
	m := &Manager{}
	conn := &agentConn{agentID: 99, clientType: "kiro"}
	for _, which := range []string{"A", "B", "none"} {
		t.Run(which, func(t *testing.T) {
			pending := toolstore.BindingRecord{AgentID: 99, SessionID: which, ProviderKey: "acp", BindingID: "native-" + which, Cwd: "/ws", Status: "pending", WorkerStatus: "pending"}
			reserve := func() {
				ok, err := toolstore.ReserveACPImport(ctx, pending)
				if !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			card := func(id, status string) bool {
				cwd := "/ws"
				if status == "stopped" {
					cwd = ""
				}
				return m.persistBindingUpdate(conn, which, cwd, status, map[string]any{"cli_binding_id": id, "acp_session_id": pending.BindingID}, false)
			}
			for _, id := range []string{"A", "B"} {
				reserve()
				if !card(id, "ready") || !card(id, "stopped") {
					t.Fatal("bad fixture")
				}
			}
			reserve()
			stale := which != "none" && card(which, "ready")
			valid := card("C", "ready")
			if stale || !valid {
				t.Fatalf("stale accepted=%v, current accepted=%v", stale, valid)
			}
		})
	}
}
func TestCLIRegressionManualPending(t *testing.T) {
	defer setupUnbindFeedbackTest(t)()
	ctx := context.Background()
	m := &Manager{}
	conn := &agentConn{agentID: 99, clientType: "kilo"}
	row := toolstore.BindingRecord{AgentID: 99, SessionID: "chat", ProviderKey: "acp", BindingID: "native", Cwd: "/ws", Status: "active", WorkerStatus: "ready", Meta: map[string]any{"cli_binding_id": "old"}}
	if err := toolstore.UpsertBinding(ctx, row); err != nil {
		t.Fatal(err)
	}
	if !m.persistBindingUpdate(conn, "chat", "", "stopped", map[string]any{"cli_binding_id": "old"}, false) {
		t.Fatal("unbind")
	}
	pending := row
	pending.Status, pending.WorkerStatus = "pending", "pending"
	pending.Meta = map[string]any{"requested_cwd": "/ws", "agent_session_id": "native"}
	if err := toolstore.UpsertBinding(ctx, pending); err != nil {
		t.Fatal(err)
	}
	stale := m.persistBindingUpdate(conn, "chat", "/ws", "ready", map[string]any{"cli_binding_id": "old", "acp_session_id": "native"}, false)
	current := m.persistBindingUpdate(conn, "chat", "/ws", "ready", map[string]any{"cli_binding_id": "new", "acp_session_id": "native"}, false)
	if stale || !current {
		t.Fatalf("stale accepted=%v, current accepted=%v", stale, current)
	}
}
