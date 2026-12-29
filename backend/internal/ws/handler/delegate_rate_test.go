package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/store"
	wsagentapi "github.com/askie/grix/backend/internal/ws/agentapi"
)

// 访客连发的每一条都必须真正驱动 agent；控制命令必须以普通文本到达；刷屏有上限。
func TestCheckDelegatesVisitorBurstReachesAgent(t *testing.T) {
	cleanup := setupSendMsgTest(t)
	defer cleanup()
	const (
		sessionID = "session-visitor-burst"
		ownerID   = int64(8901)
		visitorID = int64(8902)
		agentID   = int64(9981)
	)
	prevManager := wsagentapi.GetGlobal()
	wsagentapi.SetGlobal(nil)
	defer wsagentapi.SetGlobal(prevManager)

	for _, row := range []any{
		&model.Agent{ID: agentID, AgentName: "burst-agent", OwnerID: ownerID, ProviderType: model.AgentProviderAPI, AgentClientType: model.AgentClientTypeClaude, Status: model.AgentStatusActive},
		&model.Session{SessionID: sessionID, OwnerID: ownerID, SessionType: 1},
		&model.SessionMember{SessionID: sessionID, MemberID: ownerID, MemberType: 1},
		&model.SessionMember{SessionID: sessionID, MemberID: visitorID, MemberType: 1},
	} {
		if err := store.DB.Create(row).Error; err != nil {
			t.Fatalf("seed %T: %v", row, err)
		}
	}
	ctx := context.Background()
	if err := store.RDB.HSet(ctx, fmt.Sprintf("im:delegate:%s:%d", sessionID, ownerID),
		"agent_id", fmt.Sprint(agentID), "max_consecutive_replies", "10").Err(); err != nil {
		t.Fatalf("seed delegate: %v", err)
	}

	hub := &sendMsgMockHub{nodeID: "node-a", conns: map[int64][]ConnInterface{}}
	send := func(i int, content string) {
		checkDelegates(hub, ctx, sessionID, visitorID, 1, 1, int64(990000+i), 0, 1, content, nil, delegateTriggerMeta{}, nil, nil, false)
	}
	send(0, "你好")
	send(1, "地图打不开怎么办")
	send(2, "/grix open /Users")
	for i := 3; i < delegatePrivateHumanRateLimit+2; i++ {
		send(i, "刷屏")
	}

	raw, err := store.RDB.LRange(ctx, fmt.Sprintf("im:agent_api:queued_events:%d", agentID), 0, -1).Result()
	if err != nil {
		t.Fatalf("load queue: %v", err)
	}
	processed := 0
	for _, item := range raw {
		var evt wsagentapi.DelegateEventPayload
		if err := json.Unmarshal([]byte(item), &evt); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		if strings.HasPrefix(strings.TrimSpace(evt.Content), "/grix") {
			t.Fatalf("visitor command reached the agent unescaped: %q", evt.Content)
		}
		if !evt.IsRecordOnly() {
			processed++
		} else if evt.MsgID < 990000+delegatePrivateHumanRateLimit {
			t.Fatalf("message %d within the limit was not processed", evt.MsgID)
		}
	}
	if processed != delegatePrivateHumanRateLimit {
		t.Fatalf("processed=%d want=%d", processed, delegatePrivateHumanRateLimit)
	}
	ttl, err := store.RDB.TTL(ctx, fmt.Sprintf("im:delegate:rate:human_window:%s:%d", sessionID, ownerID)).Result()
	if err != nil || ttl <= 0 {
		t.Fatalf("rate window must expire: ttl=%v err=%v", ttl, err)
	}
}
