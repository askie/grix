package agentapi

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/askie/grix/backend/internal/agentadapter/acp"
	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/logger"
	"github.com/askie/grix/backend/internal/ws/protocol"
)

func TestCanServeConversationAuditRequiresCompleteDeclaredSurface(t *testing.T) {
	mgr := NewManager("", 0, nil, nil, nil, nil)
	defer mgr.Shutdown()
	conn := auditConn(91001, 81001, false)
	conn.capabilities = []string{"local_action_v1", "audit_replay_v2"}
	conn.localActions = append([]string(nil), auditReplayLocalActions...)
	mgr.putConnForTest(conn)

	if !mgr.CanServeConversationAudit(conn.agentID, conn.ownerID) {
		t.Fatal("complete audit replay declaration must be accepted")
	}
	conn.localActions = conn.localActions[:2]
	if mgr.CanServeConversationAudit(conn.agentID, conn.ownerID) {
		t.Fatal("partial local action declaration must be rejected")
	}
	conn.localActions = append([]string(nil), auditReplayLocalActions...)
	conn.capabilities = []string{"local_action_v1"}
	if mgr.CanServeConversationAudit(conn.agentID, conn.ownerID) {
		t.Fatal("missing audit_replay_v2 capability must be rejected")
	}
}

func TestManualCLIAuditReplaySurface(t *testing.T) {
	logger.Init()
	for _, profile := range model.CLIProfiles() {
		t.Run(profile.ID, func(t *testing.T) {
			mgr := NewManager("", 0, nil, nil, nil, nil)
			defer mgr.Shutdown()
			conn := auditConn(91001, 81001, true)
			conn.clientType = profile.ID
			conn.adapterID = profile.ID + "/base"
			conn.adapter = acp.NewProfile(profile.ID)
			conn.capabilities = []string{"stream_chunk", "local_action_v1", "audit_replay_v2"}
			conn.localActions = []string{"session_control", "audit_get_manifest", "audit_list_spans", "audit_list_tool_calls", "audit_get_content_chunk"}
			mgr.putConnForTest(conn)
			if !mgr.CanServeConversationAudit(conn.agentID, conn.ownerID) {
				t.Fatal("missing replay")
			}
			for _, action := range auditReplayLocalActions {
				checkCLIReplayQuery(t, mgr, conn, action)
			}
			conn.localActions = conn.localActions[:1]
			if mgr.CanServeConversationAudit(conn.agentID, conn.ownerID) {
				t.Fatal("old connector accepted")
			}
		})
	}
}

func checkCLIReplayQuery(t *testing.T, mgr *Manager, conn *agentConn, action string) {
	t.Helper()
	params := map[string]any{"session_id": "chat", "turn_id": "turn", "audit_id": "audit", "content_id": "body"}
	done := make(chan error, 1)
	go func() {
		result, err := mgr.SendAuditActionAndWait(conn.agentID, conn.ownerID, "chat", action, params)
		body, _ := result.Result.(map[string]any)
		if err == nil && (result.Status != "ok" || body["response_for"] != action) {
			err = fmt.Errorf("mismatched audit response: %+v", result)
		}
		done <- err
	}()
	timeout := time.After(2 * time.Second)
	for {
		select {
		case raw := <-conn.send:
			var pkt protocol.Packet
			if err := json.Unmarshal(raw, &pkt); err != nil {
				t.Fatal(err)
			}
			if pkt.Cmd != protocol.CmdLocalAction {
				continue
			}
			var request protocol.LocalActionPayload
			if json.Unmarshal(pkt.Payload, &request) != nil || request.ActionType != action || request.Params["session_id"] != "chat" || request.Params["turn_id"] != "turn" || request.Params["audit_id"] != "audit" {
				t.Fatalf("unexpected %s request: %+v", action, request)
			}
			mgr.handleLocalActionResult(conn, makePacket(t, protocol.CmdLocalActionResult, 2, map[string]any{
				"action_id": request.ActionID, "status": "ok", "result": map[string]any{"revision": 1, "response_for": action},
			}))
		case err := <-done:
			if err != nil {
				t.Fatalf("%s: %v", action, err)
			}
			return
		case <-timeout:
			t.Fatalf("no completion for %s", action)
		}
	}
}
