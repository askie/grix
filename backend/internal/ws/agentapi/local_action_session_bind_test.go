package agentapi

import (
	"context"
	"testing"
	"time"

	"github.com/askie/grix/backend/internal/ws/protocol"
)

func TestSessionBindLateResultIgnoredAfterPendingRemoval(t *testing.T) {
	sendCalls := 0
	mgr := NewManager("", 30*time.Second, func(context.Context, SendMessageReq) (*SendMessageResult, error) {
		sendCalls++
		return &SendMessageResult{MsgID: 1}, nil
	}, nil, nil, nil)
	defer mgr.Shutdown()

	const (
		actionID = "session_bind:target:session:late-result"
		agentID  = int64(91001)
		ownerID  = int64(82001)
	)
	resultCh := make(chan *sessionBindResponse, 1)
	mgr.storePendingLocalAction(&pendingLocalAction{
		actionID:            actionID,
		kind:                "session_bind",
		agentID:             agentID,
		ownerID:             ownerID,
		sessionID:           "session-late-result",
		actionType:          "session_control",
		sessionBindResultCh: resultCh,
	})
	mgr.deletePendingLocalAction(actionID)

	conn := &agentConn{agentID: agentID, ownerID: ownerID, send: make(chan []byte, 1)}
	mgr.handleLocalActionResult(conn, makePacket(t, protocol.CmdLocalActionResult, 1, protocol.LocalActionResultPayload{
		ActionID: actionID,
		Status:   "ok",
		Result: map[string]interface{}{
			"binding": map[string]interface{}{"provider_key": "opencode", "cwd": "/work/repo", "worker_status": "ready"},
		},
	}))

	select {
	case resp := <-resultCh:
		t.Fatalf("late bind result was accepted after timeout: %+v", resp)
	default:
	}
	if sendCalls != 0 {
		t.Fatalf("late bind result sent %d task messages, want 0", sendCalls)
	}
}
