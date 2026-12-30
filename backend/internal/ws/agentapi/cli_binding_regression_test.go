package agentapi

import (
	"context"
	toolstore "github.com/askie/grix/backend/internal/agenttoolbar/store"
	"github.com/askie/grix/backend/internal/ws/protocol"
	"testing"
)

func TestCLIRegressionIdentity(t *testing.T) {
	defer setupUnbindFeedbackTest(t)()
	ctx := context.Background()
	m := &Manager{}
	conn := &agentConn{agentID: 99, clientType: "kiro"}
	for _, tc := range []string{"offline-model", "stop", "ready", "versioned-stale", "versioned-current"} {
		t.Run(tc, func(t *testing.T) {
			row := toolstore.BindingRecord{AgentID: 99, SessionID: tc, ProviderKey: "acp", BindingID: "new-native", Cwd: "/new", Status: "active", WorkerStatus: "busy", Meta: map[string]any{"requires_cli_binding_id": true, "cli_binding_id": "new", "model_id": "B"}}
			if err := toolstore.UpsertBinding(ctx, row); err != nil {
				t.Fatal(err)
			}
			kind := "set_model"
			result := map[string]any{"outcome": "model_set_pending", "sessionAlive": false, "modelId": "A", "model_id": "A"}
			switch tc {
			case "stop":
				kind = "session_control"
				result = map[string]any{"outcome": "stopped", "binding": map[string]any{"aibotSessionId": tc, "cwd": "/old", "workerStatus": "stopped"}}
			case "versioned-stale", "versioned-current":
				result["cli_binding_id"] = "old"
				result["acp_session_id"] = "new-native"
				result["cwd"] = "/new"
				if tc == "versioned-current" {
					result["cli_binding_id"] = "new"
				}
			}
			if tc == "ready" {
				m.persistBindingUpdate(conn, tc, "/old", "ready", map[string]any{"model_id": "A"}, false)
			} else {
				m.persistToolbarBinding(conn, &pendingLocalAction{agentID: 99, sessionID: tc, kind: kind}, protocol.LocalActionResultPayload{Status: "ok", Result: result})
			}
			read, _, err := toolstore.LoadBinding(ctx, 99, tc)
			if err != nil {
				t.Fatal(err)
			}
			expected := "B"
			if tc == "versioned-current" {
				expected = "A"
			}
			if read.Cwd != "/new" || read.WorkerStatus != "busy" || read.Meta["model_id"] != expected {
				t.Fatalf("cwd=%s status=%s worker=%s model=%v generation=%v", read.Cwd, read.Status, read.WorkerStatus, read.Meta["model_id"], read.Meta["cli_binding_id"])
			}
		})
	}
}

func TestCLIRegressionWithdrawnSelectors(t *testing.T) {
	old := map[string]any{"model_id": "old", "currentModelId": "old", "mode_id": "old", "available_modes": []any{"old"}, "models": []any{"old"}, "effort": "high", "requires_cli_binding_id": true}
	next := mergeToolbarMeta(old, map[string]any{"acp_commands": nil, "available_models": []any{}, "available_modes": []any{}, "effort": "", "requires_cli_binding_id": false})
	if next["model_id"] != nil || next["currentModelId"] != nil || next["mode_id"] != nil || next["models"] != nil || next["available_modes"] != nil || next["effort"] != "" || next["requires_cli_binding_id"] != true {
		t.Fatal(next)
	}
}
