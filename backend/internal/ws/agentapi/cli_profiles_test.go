package agentapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/askie/grix/backend/internal/agentadapter"
	"github.com/askie/grix/backend/internal/agentadapter/acp"
	toolbar "github.com/askie/grix/backend/internal/agenttoolbar/agents/acp"
	"github.com/askie/grix/backend/internal/agenttoolbar/core"
	toolstore "github.com/askie/grix/backend/internal/agenttoolbar/store"
	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/logger"
	"github.com/askie/grix/backend/internal/pkg/testutil"
	appstore "github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/ws/protocol"
)

func TestRestrictedCLIProfilesBeforeInterceptor(t *testing.T) {
	logger.Init()
	mgr := NewManager("", 0, nil, nil, nil, nil)
	defer mgr.Shutdown()
	mgr.putConnForTest(&agentConn{agentID: 42, ownerID: 9, isPrimary: true, clientType: "kilo", adapterID: "kilo/base"})
	intercepted := false
	mgr.delegateEventInterceptors = nil
	mgr.registerDelegateEventInterceptor("approval", "", func(DelegateEventPayload) bool { intercepted = true; return true })
	if mgr.PushDelegateEvent(DelegateEventPayload{AgentID: 42, OwnerID: 9, SenderID: 9, SessionType: 2, Content: "approve"}) || intercepted {
		t.Fatal("group reply reached approval interceptor")
	}
}

func TestRestrictedCLIProfiles(t *testing.T) {
	logger.Init()
	reg := agentadapter.NewRegistry()
	reg.Register(acp.NewAdapter())
	for _, p := range model.CLIProfiles() {
		reg.Register(acp.NewProfile(p.ID))
	}
	for _, p := range model.CLIProfiles() {
		t.Run(p.ID, func(t *testing.T) {
			if !model.IsValidAgentClientType(p.ID) || !model.IsProprietaryAgentClientType(p.ID) || !isOwnerVisibilityAdapter(p.ID+"/base") {
				t.Fatal("registration")
			}
			meta := agentadapter.AgentClientMeta{ClientType: p.ID, HostType: "acp", AdapterHint: "acp/base", Capabilities: []string{"stream_chunk", "local_action_v1"}}
			selected := agentadapter.SelectByMeta(reg, meta)
			if selected == nil || selected.AdapterID != p.ID+"/base" || selected.Degraded {
				t.Fatal("wrong adapter")
			}
			wire := &agentConn{clientType: p.ID, adapterID: selected.AdapterID, adapter: selected.Adapter}
			cmd, payload := wire.resolveDelegateOutbound(DelegateEventPayload{AgentID: 42, OwnerID: 9, SenderID: 9, SessionType: 1, Content: "test", SessionID: "chat", TerminalCommitToken: "fence"})
			raw, err := json.Marshal(payload)
			var got map[string]any
			if err != nil || json.Unmarshal(raw, &got) != nil || cmd != "event_msg" || got["owner_id"] != "9" || got["sender_id"] != "9" || got["session_type"] != float64(1) || got["terminal_commit_token"] != "fence" {
				t.Fatalf("unexpected event wire %s", raw)
			}
			meta.Capabilities = nil
			if !agentadapter.SelectByMeta(reg, meta).Degraded {
				t.Fatal("missing capabilities")
			}
			meta.ClientType = "acp"
			meta.AdapterHint = p.ID + "/base"
			if agentadapter.SelectByMeta(reg, meta) != nil {
				t.Fatal("foreign hint")
			}
			conn := &agentConn{ownerID: 9, clientType: p.ID, adapterID: selected.AdapterID}
			if normalizeToolbarProviderKey(conn) != p.Provider || dispatchProviderKey(p.ID) != p.Provider {
				t.Fatal("wrong provider")
			}
			id := extractToolbarBindingID(conn, map[string]any{"acpSessionId": "acp", "amp_thread_id": "amp", "zcode_session_id": "zcode"})
			if p.Provider == "acp" || p.Provider == "amp" || p.Provider == "zcode" {
				if id != p.Provider {
					t.Fatal(id)
				}
			} else if id != "" {
				t.Fatal(id)
			}
			for _, event := range []DelegateEventPayload{{SessionType: 1, SenderID: 8, OwnerID: 9}, {SessionType: 2, SenderID: 9, OwnerID: 9}, {SessionType: 1, SenderID: 9, OwnerID: 8}} {
				if new(Manager).dispatchDelegateEventWithAttempt(conn, event, 1) {
					t.Fatal("unexpected guest or group dispatch")
				}
			}
			pkg := toolbar.ProfilePackage{Profile: p}
			var in core.BuildInput
			in.Binding.Cwd = "/project"
			in.Runtime.Online = true
			in.Runtime.LocalActions = []string{"session_control", "set_mode", "set_model", "set_reasoning_effort"}
			in.Binding.Meta = map[string]any{"available_efforts": []any{"high", "high", nil}, "reasoning_effort": "high", "available_modes": []any{map[string]any{"id": "plan"}, map[string]any{"id": "auto"}}, "available_models": []any{map[string]any{"id": "p/m/variant"}}}
			snapshot, err := pkg.Build(context.Background(), in)
			if err != nil || !snapshot.OmitListSessionsButton || !snapshot.Visible {
				t.Fatal(err)
			}
			items := map[string]string{}
			for _, item := range snapshot.Items {
				if len(item.Options) > 0 {
					items[item.ActionID] = item.Options[0].OptionID
				}
				if item.ActionID == "select_mode" && len(item.Options) != 1 {
					t.Fatal("unsafe mode")
				}
			}
			supported := p.ID != "continue" && p.ID != "rovodev"
			if (items["select_mode"] == "plan") != (p.ID == "kilo") || items["select_model"] != "p/m/variant" || (items["select_reasoning_effort"] == "high") != supported {
				t.Fatal(items)
			}
			in.Run.HasActiveRun = true
			in.Run.CanStop = true
			snapshot, _ = pkg.Build(context.Background(), in)
			if len(snapshot.Items) != 2 || snapshot.Items[0].ActionID != "stop_output" {
				t.Fatal(snapshot.Items)
			}
		})
	}
}

func TestCLIProfileBindingCards(t *testing.T) {
	for _, p := range model.CLIProfiles() {
		channel := p.Provider
		if channel != "acp" && channel != "zcode" {
			channel = "oneshot"
		}
		for _, ch := range []string{channel, "wrong"} {
			raw := fmt.Sprintf(`{"session_id":"s","content":"Session binding missing.","extra":{"channel_data":{"%s":{"sessionBinding":{"status":"missing","reason":"binding_missing","error_code":"session_binding_missing"}}}}}`, ch)
			e, err := acp.NewProfile(p.ID).NormalizeInbound(context.Background(), []byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(e.Content, "grix://card/agent_open_session") != (ch == channel) {
				t.Fatalf("%s/%s: %s", p.ID, ch, e.Content)
			}
			if ch == channel {
				owners := ownerVisibleToForAdapterCard(p.ID+"/base", e.Content, e.Extra, 19)
				if len(owners) != 1 || owners[0] != 19 || strings.Contains(e.Content, "Session binding missing.") {
					t.Fatal(p.ID, e.Content)
				}
			}
		}
	}
}

func TestCLIProfileBindingRedelivery(t *testing.T) {
	defer setupApprovalCardRouteTest(t)()
	sender := &mockSendMessageHandler{result: &SendMessageResult{MsgID: 91200, InboxSeq: 1, CreatedAt: time.Now().UnixMilli()}}
	mgr := NewManager("", 30*time.Second, sender.handle, nil, nil, nil)
	defer mgr.Shutdown()
	conn := &agentConn{agentID: 9996, ownerID: 1000, isPrimary: true, clientType: "amp", adapterID: "amp/base", adapter: acp.NewProfile("amp"), send: make(chan []byte, 8)}
	mgr.putConnForTest(conn)
	var edit EditMsgPayload
	mgr.editMsgFn = func(_ context.Context, _, _ int64, p EditMsgPayload) error { edit = p; return nil }
	pkt := makePacket(t, protocol.CmdSendMsg, 1, SendMsgPayload{
		SessionID: "chat", ClientMsgID: "bind-1", MsgType: 1, Content: "Session binding missing.",
		Extra: json.RawMessage(`{"channel_data":{"oneshot":{"sessionBinding":{"status":"missing","reason":"binding_missing","error_code":"session_binding_missing"}}}}`),
	})
	mgr.handleSendMsg(conn, pkt)
	mgr.handleSendMsg(conn, pkt)
	if len(sender.calls) != 1 || edit.MsgID != 91200 || len(sender.calls[0].VisibleTo) != 1 || sender.calls[0].VisibleTo[0] != conn.ownerID {
		t.Fatalf("binding card not reused: sends=%d edit=%d", len(sender.calls), edit.MsgID)
	}
	id := extractOpenSessionCardInstanceID(sender.calls[0].Content)
	if id == "" || extractOpenSessionCardInstanceID(edit.Content) != id {
		t.Fatal("lost binding card identity on retry")
	}
}

func TestZCodeApprovalRoundTrip(t *testing.T) {
	defer setupApprovalCardRouteTest(t)()
	sender := &mockSendMessageHandler{result: &SendMessageResult{MsgID: 91000, InboxSeq: 1, CreatedAt: time.Now().UnixMilli()}}
	mgr := NewManager("", 30*time.Second, sender.handle, nil, nil, nil)
	defer mgr.Shutdown()
	conn := &agentConn{agentID: 9994, ownerID: 1000, clientID: "test", isPrimary: true, adapterID: "zcode/base", adapter: acp.NewProfile("zcode"), clientType: "zcode", capabilities: []string{"local_action_v1"}, localActions: []string{"permission_approve", "permission_reject", "claude_interaction_reply"}, send: make(chan []byte, 8)}
	mgr.putConnForTest(conn)
	ctx := context.Background()
	raw := []byte(`{"session_id":"s","content":"Permission required","extra":{"channel_data":{"execApproval":{"approvalId":"a","approvalSlug":"tool","allowedDecisions":["allow-once","deny"]},"grix":{"execApproval":{"approval_command_id":"a","command":"tool","host":"zcode","approval_type":"permission"}}}}}`)
	e, err := conn.adapter.NormalizeInbound(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	card, err := url.QueryUnescape(e.Content)
	if err != nil || !strings.Contains(card, `"allowed_decisions":["allow-once","deny"]`) {
		t.Fatal(card)
	}
	kind := extractApprovalCardType(e.Extra)
	if kind != "permission" {
		t.Fatal(kind)
	}
	for i, tc := range []struct {
		decision, action string
		missingIndex     bool
	}{
		{"allow-once", "permission_approve", false},
		{"deny", "permission_reject", false},
		{"allow-always", "", false},
		{"allow", "", false},
		{"allow-once", "", true},
	} {
		session := fmt.Sprintf("s%d", i)
		if !tc.missingIndex {
			mgr.handleSendMsg(conn, makePacket(t, protocol.CmdSendMsg, 1, SendMsgPayload{
				SessionID: session, ClientMsgID: "card-" + session, MsgType: 1, Content: "Permission required", Extra: e.Extra,
			}))
			if len(conn.send) != 1 || loadApprovalCardType(ctx, conn.agentID, session, "a") != "permission" {
				t.Fatal("missing approval index")
			}
			<-conn.send // send_ack
		}
		evt := DelegateEventPayload{EventID: session, SessionType: 1, EventType: "user_chat", AgentID: conn.agentID, OwnerID: conn.ownerID, SessionID: session, MsgID: 18889990001 + int64(i), SenderID: conn.ownerID, Content: "[[exec-approval-resolution|approval_id=a|approval_command_id=a|decision=" + tc.decision + "]]"}
		if !mgr.PushDelegateEvent(evt) {
			t.Fatal("not intercepted")
		}
		if tc.action == "" {
			if len(conn.send) != 0 {
				t.Fatal("unexpected approval", tc.decision)
			}
			continue
		}
		select {
		case data := <-conn.send:
			var pkt protocol.Packet
			var action protocol.LocalActionPayload
			if json.Unmarshal(data, &pkt) != nil || json.Unmarshal(pkt.Payload, &action) != nil || action.ActionType != tc.action || action.Params["decision"] != tc.decision || action.Params["session_id"] != session {
				t.Fatal(string(data))
			}
		case <-time.After(time.Second):
			t.Fatal("missing action")
		}
	}
}

func TestCLIProfileBindingColdStart(t *testing.T) {
	defer setupApprovalCardRouteTest(t)()
	sender := &mockSendMessageHandler{result: &SendMessageResult{MsgID: 91000, InboxSeq: 1, CreatedAt: time.Now().UnixMilli()}}
	mgr := NewManager("", 30*time.Second, sender.handle, nil, nil, nil)
	defer mgr.Shutdown()
	conn := &agentConn{agentID: 9994, ownerID: 1000, clientID: "test", isPrimary: true, adapterID: "zcode/base", adapter: acp.NewProfile("zcode"), clientType: "zcode", capabilities: []string{"local_action_v1"}, localActions: []string{"session_control"}, send: make(chan []byte, 8)}
	mgr.putConnForTest(conn)
	evt := DelegateEventPayload{EventID: "open", SessionType: 1, EventType: "user_chat", AgentID: conn.agentID, OwnerID: conn.ownerID, SessionID: "s", MsgID: 812, SenderID: conn.ownerID, Content: "grix://open/session?cwd=%2Fworkspace%2Fcard"}
	if !mgr.PushDelegateEvent(evt) || len(conn.send) != 1 {
		t.Fatal("no action")
	}
	var pkt protocol.Packet
	var a protocol.LocalActionPayload
	if json.Unmarshal(<-conn.send, &pkt) != nil || json.Unmarshal(pkt.Payload, &a) != nil || a.ActionType != "session_control" || a.TimeoutMs != 90000 {
		t.Fatal(a)
	}
	p := mgr.pendingLocalActions[a.ActionID]
	if p == nil || p.timeoutMs != a.TimeoutMs || forwardWait(a) != 90*time.Second {
		t.Fatal(p)
	}
	if forwardWait(protocol.LocalActionPayload{ActionType: "file_list", TimeoutMs: 90000}) != 20*time.Second {
		t.Fatal("unrelated timeout changed")
	}
	mgr.timeoutPendingLocalAction(a.ActionID)
	if len(sender.calls) != 1 {
		t.Fatal("expected warning", len(sender.calls))
	}
	mgr.handleLocalActionResult(conn, makePacket(t, protocol.CmdLocalActionResult, 2, map[string]any{"action_id": a.ActionID, "status": "ok", "result": map[string]any{"outcome": "opened", "cwd": "/workspace/card"}}))
	if len(sender.calls) != 1 || len(conn.send) != 1 {
		t.Fatal("late action", len(sender.calls), len(conn.send))
	}
}

func TestCLIProfileBindingStatusOnDemand(t *testing.T) {
	defer setupApprovalCardRouteTest(t)()
	for _, state := range []string{"ready", "busy", "stopped"} {
		reply := buildSessionControlResultReply(&pendingLocalAction{ownerID: 1000, sessionID: "s", referenceID: "status"}, protocol.LocalActionResultPayload{Status: "ok", Result: map[string]any{"outcome": "status", "binding": map[string]any{"cwd": "/work", "onDemand": true, "workerStatus": state}}}, inferProviderReplyConfig("amp/base"))
		raw, err := url.QueryUnescape(reply.content)
		if err != nil || raw == "" || (strings.Contains(raw, "按需启动") || strings.Contains(raw, "on demand")) != (state == "ready") {
			t.Fatal(state, raw, err)
		}
	}
}

type profileExecutor struct {
	core.Executor
	calls []core.LocalActionRequest
}

func (e *profileExecutor) DispatchLocalAction(_ context.Context, req core.LocalActionRequest) error {
	e.calls = append(e.calls, req)
	return nil
}

func TestProfileSettingsDispatchAndProjection(t *testing.T) {
	db := testutil.NewTestDB()
	defer db.Close()
	prev := appstore.DB
	appstore.DB = db.DB
	defer func() { appstore.DB = prev }()
	mgr := NewManager("", 30*time.Second, nil, nil, nil, nil)
	defer mgr.Shutdown()
	for i, p := range model.CLIProfiles() {
		t.Run(p.ID, func(t *testing.T) {
			conn := &agentConn{agentID: int64(700 + i), ownerID: 19, clientType: p.ID, adapterID: p.ID + "/base"}
			metadata := map[string]any{"available_models": []any{map[string]any{"id": "v/a"}, map[string]any{"id": "v/b"}}, "model_id": "v/a", "available_efforts": []any{"low", "high"}, "effort": "low", "reasoning_effort": "low"}
			mgr.persistBindingFromCard(conn, "chat", "/project", "ready", metadata)
			exec := &profileExecutor{}
			pkg := toolbar.ProfilePackage{Profile: p}
			in := core.ActionInput{Executor: exec}
			in.BuildInput.Session.SessionID = "chat"
			in.BuildInput.Binding.Cwd = "/project"
			in.BuildInput.Runtime.Online = true
			in.BuildInput.Runtime.LocalActions = []string{"set_model", "set_reasoning_effort"}
			in.BuildInput.Binding.Meta = metadata
			in.Request.ActionID = "select_reasoning_effort"
			in.Request.OptionID = "forged"
			if _, err := pkg.HandleAction(context.Background(), in); err != nil || len(exec.calls) != 0 {
				t.Fatal("forged option")
			}
			in.Request.OptionID = "high"
			if _, err := pkg.HandleAction(context.Background(), in); err != nil {
				t.Fatal(err)
			}
			if p.ID == "continue" || p.ID == "rovodev" {
				if len(exec.calls) != 0 {
					t.Fatal("unsupported effort")
				}
			} else if len(exec.calls) != 1 || exec.calls[0].Params["reasoning_effort"] != "high" || exec.calls[0].ActionType != "set_reasoning_effort" {
				t.Fatal(exec.calls)
			}
			in.Request.ActionID = "select_model"
			in.Request.OptionID = "v/b"
			if _, err := pkg.HandleAction(context.Background(), in); err != nil || len(exec.calls) == 0 {
				t.Fatal(err)
			}
			last := exec.calls[len(exec.calls)-1]
			if last.ActionType != "set_model" || last.Params["model_id"] != "v/b" || forwardWait(protocol.LocalActionPayload{ActionType: last.ActionType, TimeoutMs: last.TimeoutMs}) != 90*time.Second {
				t.Fatal(last)
			}
			pending := &pendingLocalAction{kind: last.ActionType, sessionID: "chat", agentID: conn.agentID, ownerID: 19, referenceID: "v/b"}
			result := protocol.LocalActionResultPayload{Status: "failed", Result: map[string]any{"model_id": "v/b", "available_efforts": []any{}, "reasoning_effort": ""}}
			mgr.persistToolbarBinding(conn, pending, result)
			record, ok, err := toolstore.LoadBinding(context.Background(), conn.agentID, "chat")
			if !ok || err != nil || record.Meta["model_id"] != "v/a" {
				t.Fatal(record, err)
			}
			result.Status = "ok"
			mgr.persistToolbarBinding(conn, pending, result)
			record, ok, err = toolstore.LoadBinding(context.Background(), conn.agentID, "chat")
			if !ok || err != nil || record.Meta["model_id"] != "v/b" || record.Meta["effort"] != "" || record.Meta["reasoning_effort"] != "" || hasToolbarMetaValue(record.Meta["available_efforts"]) {
				t.Fatal(record, err)
			}
		})
	}
}

func TestCLIProfileWorkerStatusUpdates(t *testing.T) {
	defer setupApprovalCardRouteTest(t)()
	sender := &mockSendMessageHandler{}
	mgr := NewManager("", 30*time.Second, sender.handle, nil, nil, nil)
	defer mgr.Shutdown()
	ctx := context.Background()
	for i, p := range model.CLIProfiles() {
		t.Run(p.ID, func(t *testing.T) {
			conn := &agentConn{agentID: int64(1700 + i), ownerID: 19, clientType: p.ID, adapterID: p.ID + "/base", send: make(chan []byte, 8)}
			if err := toolstore.UpsertBinding(ctx, toolstore.BindingRecord{
				AgentID: conn.agentID, SessionID: "chat", ProviderKey: p.Provider, Cwd: "/alias",
				Status: "pending", WorkerStatus: "pending", Meta: map[string]any{"title": "app"},
			}); err != nil {
				t.Fatal(err)
			}
			mgr.persistBindingFromCard(conn, "chat", "/project", "ready", map[string]any{"model_id": "model", "cli_binding_id": "old"})
			initial, _, err := toolstore.LoadBinding(ctx, conn.agentID, "chat")
			if err != nil || initial.Status != "active" || initial.Meta["title"] != "app" || initial.Cwd != "/project" {
				t.Fatal("canonical workspace not applied", initial, err)
			}
			meta := map[string]any{"cli_binding_id": "old", "acp_session_id": "acp", "zcode_session_id": "zcode", "amp_thread_id": "amp"}
			update := func(cwd, state, expectedCwd, expectedState string) {
				t.Helper()
				mgr.handleUpdateBindingCard(conn, makePacket(t, protocol.CmdUpdateBindingCard, 1, map[string]any{
					"session_id": "chat", "cwd": cwd, "worker_status": state, "metadata_only": true, "meta": meta,
				}))
				row, ok, err := toolstore.LoadBinding(ctx, conn.agentID, "chat")
				if err != nil || !ok || row.Cwd != expectedCwd || row.WorkerStatus != expectedState || (expectedCwd != "" && row.Meta["model_id"] != "model") || len(sender.calls) > 0 {
					t.Fatal(row, err, len(sender.calls))
				}
				if expectedCwd == "" && (row.BindingID != "" || row.Meta["model_id"] != nil || row.Meta["cli_binding_id"] != nil) {
					t.Fatal("unbound projection retained", row)
				}
				if expectedCwd != "" && (p.Provider == "acp" || p.ID == "amp" || p.ID == "zcode") && row.BindingID == "" {
					t.Fatal("native session lost")
				}
			}
			update("/project", "busy", "/project", "busy")
			update("/old", "ready", "/project", "busy")
			update("/project", "ready", "/project", "ready")
			pending := &pendingLocalAction{kind: "session_control", sessionID: "chat", agentID: conn.agentID, ownerID: 19}
			unbind := protocol.LocalActionResultPayload{Status: "ok", Result: map[string]any{"outcome": "unbound", "cli_binding_id": "old"}}
			if i%2 == 0 {
				mgr.persistBindingFromCard(conn, "chat", "", "stopped", meta)
			} else {
				mgr.persistToolbarBinding(conn, pending, unbind)
			}
			mgr.persistBindingFromCard(conn, "chat", "/project", "ready", meta)
			update("/project", "busy", "", "stopped")
			mgr.persistBindingFromCard(conn, "chat", "/project", "ready", map[string]any{
				"cli_binding_id": "new", "model_id": "new-model", "currentModelId": "new-model", "mode_id": "plan",
				"available_modes": []any{"plan"},
			})
			mgr.persistToolbarBinding(conn, pending, unbind)
			mgr.persistToolbarBinding(conn, pending, protocol.LocalActionResultPayload{Status: "ok", Result: map[string]any{"cli_binding_id": "old", "model_id": "stale"}})
			for _, status := range []string{"busy", "stopped"} {
				cwd := "/project"
				if status == "stopped" {
					cwd = ""
				}
				mgr.handleUpdateBindingCard(conn, makePacket(t, protocol.CmdUpdateBindingCard, 2, map[string]any{
					"session_id": "chat", "cwd": cwd, "worker_status": status, "metadata_only": status == "busy", "meta": meta,
				}))
			}
			row, _, err := toolstore.LoadBinding(ctx, conn.agentID, "chat")
			if err != nil || row.Cwd != "/project" || row.WorkerStatus != "ready" || row.BindingID != "" || row.Meta["model_id"] != "new-model" || len(sender.calls) > 0 {
				t.Fatal("old generation overwrote new binding", row, err)
			}
			mgr.persistBindingUpdate(conn, "chat", "/project", "ready", map[string]any{
				"cli_binding_id": "new", "model_id": "", "currentModelId": "", "mode_id": "", "available_modes": []any{},
			}, true)
			row, _, err = toolstore.LoadBinding(ctx, conn.agentID, "chat")
			if err != nil || row.Meta["model_id"] != nil || row.Meta["currentModelId"] != nil || row.Meta["mode_id"] != nil || hasToolbarMetaValue(row.Meta["available_modes"]) {
				t.Fatal("unconfirmed selection still visible", row, err)
			}
		})
	}
}

func TestCLIHistoryAndCommands(t *testing.T) {
	for _, p := range model.CLIProfiles() {
		pkg := toolbar.ProfilePackage{Profile: p}
		var in core.BuildInput
		in.Runtime.Online = true
		in.Runtime.Capabilities = []string{"cli_sessions_v1"}
		in.Runtime.LocalActions = []string{"session_control"}
		snap, err := pkg.Build(context.Background(), in)
		if err != nil || !snap.Visible || snap.OmitListSessionsButton || len(snap.Items) != 1 || len(snap.Items[0].Commands) != 3 {
			t.Fatal(p.ID, snap, err)
		}
		for i, name := range []string{"/status", "/sessions", "/stop"} {
			c := snap.Items[0].Commands[i]
			if c.Exec != name || c.Source != "cli" {
				t.Fatal(p.ID, c)
			}
		}
		in.Binding.Cwd = "/project"
		in.Binding.Meta = map[string]any{"cli_commands": []any{"review", "review", "shell", "install"}}
		snap, _ = pkg.Build(context.Background(), in)
		n := 3
		if p.Provider == "acp" {
			n++
		}
		if got := snap.Items[0].Commands; len(got) != n || n == 4 && got[3].Exec != "/review" {
			t.Fatal(p.ID, got)
		}
		in.Run.HasActiveRun = true
		snap, _ = pkg.Build(context.Background(), in)
		if len(snap.Items[0].Commands) != 3 {
			t.Fatal(p.ID, snap)
		}
		in.Runtime.Capabilities = append(in.Runtime.Capabilities, "cli_inspect_v1")
		snap, _ = pkg.Build(context.Background(), in)
		if cmds := snap.Items[0].Commands; len(cmds) != 5 || cmds[3].Exec != "/models" || cmds[4].Exec != "/tokens" {
			t.Fatal(p.ID, cmds)
		}
		in.Runtime.Capabilities = append(in.Runtime.Capabilities, "cli_settings_view_v1")
		snap, _ = pkg.Build(context.Background(), in)
		if cmds := snap.Items[0].Commands; len(cmds) != 6 || cmds[5].Exec != "/settings" || cmds[5].Source != "cli" {
			t.Fatal(p.ID, cmds)
		}
		cwd := in.Binding.Cwd
		in.Binding.Cwd = " "
		snap, _ = pkg.Build(context.Background(), in)
		if len(snap.Items[0].Commands) != 3 {
			t.Fatal(p.ID, "unbound inspection")
		}
		in.Binding.Cwd = cwd
		in.Runtime.Online = false
		snap, _ = pkg.Build(context.Background(), in)
		if len(snap.Items[0].Commands) != 3 {
			t.Fatal(p.ID, "offline inspection")
		}
	}
}

func TestCLICommandRemovalOnEmptyUpdate(t *testing.T) {
	record := toolstore.BindingRecord{Cwd: "/workspace", Meta: map[string]any{"cli_commands": []any{"review"}, "cli_binding_id": "a"}}
	if prepareCLIProjection(&record, map[string]any{"cli_commands": []any{}, "cli_binding_id": "b"}, false, false) || record.Meta["cli_commands"] == nil {
		t.Fatal("foreign update")
	}
	if !prepareCLIProjection(&record, map[string]any{"cli_commands": []any{}, "cli_binding_id": "a"}, false, false) || record.Meta["cli_commands"] != nil {
		t.Fatal("stale commands retained")
	}
}

func TestCLITaskThreadAfterFirstResponse(t *testing.T) {
	defer setupApprovalCardRouteTest(t)()
	mgr := NewManager("", 30*time.Second, nil, nil, nil, nil)
	defer mgr.Shutdown()
	for i, name := range []string{"amp", "command-code", "openclaude", "rovodev", "continue", "aider"} {
		conn := &agentConn{agentID: int64(9200 + i), ownerID: 19, clientType: name, adapterID: name + "/base"}
		key := "cli_task_session_id"
		if name == "amp" {
			key = "amp_thread_id"
		}
		update := func(native, generation string, small bool) bool {
			return mgr.persistBindingUpdate(conn, "chat", "/project", "ready", map[string]any{"cli_binding_id": generation, key: native}, small)
		}
		if !update("", "one", false) || !update("first", "one", true) || update("other", "one", true) || update("other", "two", true) {
			t.Fatal(name, "unexpected session transition")
		}
		row, ok, err := toolstore.LoadBinding(context.Background(), conn.agentID, "chat")
		if err != nil || !ok || row.BindingID != "first" || row.Meta["agent_session_id"] != "first" {
			t.Fatal(name, row, err)
		}
	}
}

func TestCLICommandVisibleOutputBeforeTerminal(t *testing.T) {
	handler := &mockStreamChunkHandler{}
	mgr := NewManager("", 30*time.Second, nil, handler.handle, nil, nil)
	defer mgr.Shutdown()
	for i, p := range model.CLIProfiles() {
		conn := &agentConn{agentID: int64(3100 + i), ownerID: 200, clientID: "test", clientType: p.ID, adapterID: p.ID + "/base", send: make(chan []byte, 64)}
		for _, text := range []string{"Sessions (1)", "Status: alive=true", "Local output stopped."} {
			id := fmt.Sprintf("cli-%d", len(handler.calls))
			registerStreamChunkOwnership(t, mgr, id, "chat", conn.agentID, conn.ownerID)
			start := len(handler.calls)
			for j, delta := range []string{text, ""} {
				payload := AgentStreamChunkPayload{EventID: id, SessionID: "chat", DeltaContent: delta, ChunkSeq: int64(j + 1), IsFinish: j == 1, ClientMsgID: id}
				mgr.handleClientStreamChunk(conn, makePacket(t, "client_stream_chunk", int64(j+1), payload))
			}
			if len(handler.calls) != start+2 || handler.calls[start].DeltaContent != text || !handler.calls[start+1].IsFinish {
				t.Fatal(p.ID, id, "not delivered")
			}
			var status protocol.AgentDeliveryStatusPayload
			applyEventResultDeliveryStatus(&status, EventResultPayload{Status: "responded", Msg: "not visible"})
			if status.Msg != "" || status.Status != protocol.AgentDeliveryStatusResponded {
				t.Fatal(status)
			}
		}
	}
}

func TestCLIProfileContextWindow(t *testing.T) {
	for _, p := range model.CLIProfiles() {
		pkg := toolbar.ProfilePackage{Profile: p}
		var input core.BuildInput
		input.Binding.Cwd = "/workspace"
		input.Runtime.Online = true
		input.Run.HasActiveRun = true
		for _, used := range []any{float64(90), 0, nil, "87", -1, 101, 1.5} {
			input.Binding.Meta = map[string]any{"context_window": map[string]any{"size": 100, "used": used}}
			snap, err := pkg.Build(context.Background(), input)
			if err != nil {
				t.Fatal(err)
			}
			visible := false
			for _, item := range snap.Items {
				if item.ItemID != "context_window" {
					continue
				}
				visible = true
				if !item.Disabled || item.LocalAction != "" || used == float64(90) && (item.Percent != 90 || item.Variant != "warning") {
					t.Fatal(p.ID, item)
				}
			}
			if visible != ((p.Provider == "acp" || p.Provider == "zcode") && (used == float64(90) || used == 0)) {
				t.Fatal(p.ID, used, visible)
			}
		}
	}
}
