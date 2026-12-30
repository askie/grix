package agentapi

import (
	"context"
	"encoding/json"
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
	modes, present := next["available_modes"].([]any)
	if next["model_id"] != nil || next["currentModelId"] != nil || next["mode_id"] != nil || next["models"] != nil || !present || len(modes) != 0 || next["effort"] != "" || next["requires_cli_binding_id"] != true {
		t.Fatal(next)
	}
}

func TestDiskACPPlainReopen(t *testing.T) {
	defer setupUnbindFeedbackTest(t)()
	ctx := context.Background()
	m := &Manager{}
	for _, brand := range []string{"qwen", "kiro", "kimi", "gemini", "copilot", "qodercli", "qoderclicn", "dim"} {
		t.Run(brand, func(t *testing.T) {
			conn := &agentConn{agentID: 99, clientType: brand}
			sid := brand
			row := toolstore.BindingRecord{AgentID: 99, SessionID: sid, ProviderKey: "acp", BindingID: "native", Cwd: "/old", Status: "active", WorkerStatus: "busy", Meta: map[string]any{"cli_binding_id": "A", "requires_cli_binding_id": true}}
			if err := toolstore.UpsertBinding(ctx, row); err != nil {
				t.Fatal(err)
			}
			card := func(cwd, status string, meta map[string]any, small bool) bool {
				return m.persistBindingUpdate(conn, sid, cwd, status, meta, small)
			}
			load := func() toolstore.BindingRecord {
				got, found, err := toolstore.LoadBinding(ctx, 99, sid)
				if !found || err != nil {
					t.Fatal(found, err)
				}
				return got
			}
			quota := map[string]any{"cli_binding_id": "A", "acp_session_id": "native", "provider_quota": map[string]any{"remaining": 72}}
			if !card("/old", "ready", quota, true) || load().WorkerStatus != "busy" || load().Meta["provider_quota"] == nil {
				t.Fatal("lost quota or worker state")
			}
			if !card("", "stopped", map[string]any{"cli_binding_id": "A"}, false) {
				t.Fatal("unbind")
			}
			open := protocol.LocalActionPayload{ActionType: "session_control", Params: map[string]any{"verb": "open", "session_id": sid, "cwd": "/new"}}
			if err := prepareACPReopen(conn, &open); err != nil || open.Params["acp_reopen_after"] != "A" {
				t.Fatal(err, open)
			}
			ready := map[string]any{"acp_reopen_after": "A", "cli_binding_id": "B", "acp_session_id": "other", "outcome": "binding_ready"}
			if card("/new", "ready", ready, true) || card("/old", "ready", quota, false) || card("/new", "ready", nil, false) ||
				card("/new", "ready", map[string]any{"acp_reopen_after": "X", "cli_binding_id": "B", "acp_session_id": "other", "outcome": "binding_ready"}, false) {
				t.Fatal("stale resurrection")
			}
			ack := func() {
				m.persistToolbarBinding(conn, &pendingLocalAction{agentID: 99, sessionID: sid, kind: "session_control", referenceID: "open"}, protocol.LocalActionResultPayload{Status: "ok", Result: map[string]any{
					"outcome": "opened", "binding": map[string]any{"aibotSessionId": sid, "providerKey": "acp", "cwd": "/new", "workerStatus": "ready", "agentSessionId": "other", "cli_binding_id": "B", "acp_reopen_after": "A"},
				}})
			}
			if brand == "qwen" {
				ack()
			} else if !card("/new", "ready", ready, false) {
				t.Fatal("ready")
			}
			got := load()
			if got.Cwd != "/new" || got.Status != "active" || got.BindingID != "other" || got.Meta["cli_binding_id"] != "B" || !got.Retired("A") {
				t.Fatal(got)
			}
			if !card("/new", "busy", map[string]any{"cli_binding_id": "B", "acp_session_id": "other"}, false) {
				t.Fatal("busy")
			}
			ack()
			if !card("/new", "ready", ready, false) || load().WorkerStatus != "busy" || card("/old", "ready", quota, false) || card("/new", "ready", nil, false) {
				t.Fatal("replay")
			}
			if !card("/new", "ready", map[string]any{"cli_binding_id": "B", "acp_session_id": "renewed", "previous_session_id": "other", "recreated_session_id": "renewed", "outcome": "binding_recreated"}, false) || card("/new", "ready", ready, false) {
				t.Fatal("native recovery")
			}
			if !card("", "stopped", map[string]any{"cli_binding_id": "B"}, false) {
				t.Fatal("unbind again")
			}
			ack()
			ready["cli_binding_id"] = "C"
			if card("/new", "ready", ready, false) || load().Status != "unbound" {
				t.Fatal("old reopen after second unbind")
			}
			ready["acp_reopen_after"] = "B"
			if !card("/new", "ready", ready, false) || !load().Retired("A") || !load().Retired("B") {
				t.Fatal("second reopen")
			}
		})
	}
}

func TestACPQuotaResultScope(t *testing.T) {
	defer setupUnbindFeedbackTest(t)()
	ctx := context.Background()
	for _, sid := range []string{"same", "rebound", "unbound", "request", "missing", "native", "cwd", "empty-context"} {
		t.Run(sid, func(t *testing.T) {
			row := toolstore.BindingRecord{AgentID: 99, SessionID: sid, ProviderKey: "acp", BindingID: "native", Cwd: "/new", Status: "active", WorkerStatus: "busy", Meta: map[string]any{"cli_binding_id": "B", "requires_cli_binding_id": true, "context_window": map[string]any{"usedPercentage": 17}}}
			scope := bindingScope(&row)
			pending := &pendingLocalAction{agentID: 99, sessionID: sid, kind: "get_rate_limits", quotaBinding: &scope}
			result := map[string]any{"adapterType": "acp", "cli_binding_id": "B", "acp_session_id": "native", "cwd": "/new", "contextWindow": map[string]any{"usedPercentage": 73}, "providerQuota": map[string]any{"success": true}}
			switch sid {
			case "rebound":
				result["cli_binding_id"] = "A"
			case "request":
				scope.generation = "A"
			case "missing":
				delete(result, "cli_binding_id")
			case "native":
				result["acp_session_id"] = "other"
			case "cwd":
				result["cwd"] = "/old"
			case "unbound":
				row.Retire("B")
			case "empty-context":
				result["contextWindow"] = nil
			}
			if err := toolstore.UpsertBinding(ctx, row); err != nil {
				t.Fatal(err)
			}
			(&Manager{}).persistRateLimitsResult(pending, protocol.LocalActionResultPayload{Status: "ok", Result: result})
			got, _, err := toolstore.LoadBinding(ctx, 99, sid)
			if err != nil || got.Status != row.Status || got.WorkerStatus != row.WorkerStatus || got.BindingID != row.BindingID {
				t.Fatal(got, err)
			}
			if (got.Meta["provider_quota"] != nil) != (sid == "same" || sid == "empty-context") {
				t.Fatal(got.Meta)
			}
			if sid != "unbound" {
				pct := float64(17)
				if sid == "same" {
					pct = 73
				}
				if got.Meta["context_window"].(map[string]any)["usedPercentage"] != pct {
					t.Fatal(got.Meta)
				}
			}
		})
	}
}

func TestACPQuotaDispatch(t *testing.T) {
	defer setupUnbindFeedbackTest(t)()
	mgr, conn := newQuotaReminderManager(t)
	row := toolstore.BindingRecord{AgentID: conn.agentID, SessionID: "quota-chat", ProviderKey: "acp", BindingID: "native", Cwd: "/new", Status: "active", WorkerStatus: "busy", Meta: map[string]any{"cli_binding_id": "B"}}
	if err := toolstore.UpsertBinding(context.Background(), row); err != nil {
		t.Fatal(err)
	}
	req := ToolbarLocalActionRequest{ActionID: "quota-check", ActionType: "get_rate_limits", AgentID: conn.agentID, OwnerID: conn.ownerID, SessionID: row.SessionID, Params: map[string]any{"session_id": row.SessionID}}
	if !mgr.DispatchToolbarLocalAction(req) {
		t.Fatal("dispatch failed")
	}
	if len(req.Params) != 1 {
		t.Fatal("mutated caller params")
	}
	pending := mgr.takePendingLocalAction(req.ActionID)
	if pending == nil || pending.quotaBinding == nil || *pending.quotaBinding != bindingScope(&row) {
		t.Fatal("missing request scope")
	}
	select {
	case data := <-conn.send:
		var pkt protocol.Packet
		var action protocol.LocalActionPayload
		if err := json.Unmarshal(data, &pkt); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(pkt.Payload, &action); err != nil {
			t.Fatal(err)
		}
		if action.Params["session_id"] != row.SessionID || action.Params["cli_binding_id"] != "B" || action.Params["acp_session_id"] != "native" || action.Params["cwd"] != row.Cwd {
			t.Fatal(action.Params)
		}
	default:
		t.Fatal("missing action")
	}
}

func TestPlainACPMetadataKeepsBusy(t *testing.T) {
	defer setupUnbindFeedbackTest(t)()
	m := &Manager{}
	for _, brand := range []string{"kiro", "mcode", "traecli", "codebuddy", "grok", "qwenpaw", "zeroclaw", "reasonix", "hermes", "acp"} {
		conn := &agentConn{agentID: 99, clientType: brand}
		if !m.persistBindingUpdate(conn, brand, "/dir", "busy", map[string]any{"model_id": "chosen"}, false) ||
			!m.persistBindingUpdate(conn, brand, "/dir", "ready", map[string]any{"acp_commands": []string{}}, true) {
			t.Fatal(brand)
		}
		row, ok, err := toolstore.LoadBinding(context.Background(), 99, brand)
		if err != nil || !ok || row.WorkerStatus != "busy" || row.Meta["model_id"] != "chosen" || row.Meta["acp_commands"] == nil {
			t.Fatal(brand, row, err)
		}
	}
}

func TestUnbindDropsCatalogAndRejectsLateAck(t *testing.T) {
	defer setupUnbindFeedbackTest(t)()
	ctx := context.Background()
	m := &Manager{}
	for _, brand := range []string{"qwen", "codebuddy", "claude", "codex"} {
		conn := &agentConn{agentID: 99, clientType: brand}
		row := toolstore.BindingRecord{AgentID: 99, SessionID: brand, Cwd: "/old", BindingID: "native", Status: "active", Meta: map[string]any{"available_models": []any{"A"}}}
		if err := toolstore.UpsertBinding(ctx, row); err != nil {
			t.Fatal(err)
		}
		pending := &pendingLocalAction{kind: "session_control", referenceID: "unbind", agentID: 99, sessionID: brand, toolbarBinding: &toolbarBindingScope{cwd: "/old", native: "native"}}
		m.persistBindingFromCard(conn, brand, "", "stopped", nil)
		got, _, err := toolstore.LoadBinding(ctx, 99, brand)
		if err != nil || got.Status != "unbound" || got.BindingID != "" || len(got.Meta) > 0 {
			t.Fatal(brand, got, err)
		}
		m.persistBindingFromCard(conn, brand, "/new", "ready", nil)
		m.persistToolbarBinding(conn, pending, protocol.LocalActionResultPayload{Status: "ok", Result: map[string]any{"outcome": "unbound"}})
		got, _, err = toolstore.LoadBinding(ctx, 99, brand)
		if err != nil || got.Cwd != "/new" || got.Status != "active" {
			t.Fatal(brand, got, err)
		}
	}
}
