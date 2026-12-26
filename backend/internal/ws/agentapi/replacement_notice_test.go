package agentapi

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/askie/grix/backend/internal/pkg/testutil"
	"github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/ws/protocol"
)

func TestReplacementNotice(t *testing.T) {
	for _, tc := range []struct {
		name     string
		wantKick bool
	}{
		{"local", true}, {"refresh", true}, {"delivery", true}, {"inactive", false}, {"missing", false}, {"same_epoch", false}, {"hermes", false}, {"redis_error", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prevDB, prevRedis := store.DB, store.RDB
			store.DB, store.RDB = nil, testutil.NewMockRedis()
			defer func() { _ = store.RDB.Close(); store.DB, store.RDB = prevDB, prevRedis }()
			m := NewManager("", 30*time.Second, nil, nil, nil, nil)
			m.SetNodeID("old")
			defer m.Shutdown()
			client, c := dialAgentConnPair(t)
			c.agentID, c.ownerID, c.connectionEpoch, c.clientType = 123, 456, 11, "claude"
			if tc.name == "hermes" {
				c.clientType = "hermes"
			}
			if !m.attachConn(c) {
				t.Fatal("initial attach")
			}
			defer func() { c.close(); c.wg.Wait() }()
			c.spawn(func() { c.writePump(time.Minute) })
			key := agentConnectionAuthorityKey(c.agentID, c.ownerID)
			ctx := context.Background()
			switch tc.name {
			case "local":
				next := authorityTestConn(c.agentID, c.ownerID, 12, 0, "claude")
				if !m.attachConn(next) {
					t.Fatal("local replacement")
				}
			default:
				epoch, active := 12, "1"
				if tc.name == "inactive" {
					active = "0"
				}
				if tc.name == "same_epoch" {
					epoch = 11
				}
				if err := store.RDB.HSet(ctx, key, "node_id", "new", "connection_epoch", epoch, "active", active).Err(); err != nil {
					t.Fatal(err)
				}
				if tc.name == "missing" {
					store.RDB.Del(ctx, key)
				}
				if tc.name == "redis_error" {
					store.RDB.Set(ctx, key, "wrong-type", 0)
				}
				if tc.name == "refresh" || tc.name == "redis_error" || tc.name == "inactive" {
					if m.refreshAgentLease(c) {
						t.Fatal("unexpected refresh")
					}
				} else if m.ensureAgentConnectionAuthoritative(c) {
					t.Fatal("unexpected authority")
				}
			}
			_ = client.SetReadDeadline(time.Now().Add(time.Second))
			var packet protocol.Packet
			err := client.ReadJSON(&packet)
			if !tc.wantKick {
				if err == nil || !c.closed.Load() {
					t.Fatalf("expected ordinary close, got %+v err=%v", packet, err)
				}
				return
			}
			var payload struct{ Reason string }
			if err != nil || packet.Cmd != protocol.CmdKicked || json.Unmarshal(packet.Payload, &payload) != nil || payload.Reason != "replaced_by_new_connection" {
				t.Fatalf("expected kicked replacement, got %+v err=%v", packet, err)
			}
			if _, _, err := client.ReadMessage(); err == nil {
				t.Fatal("unexpected additional frame")
			}
		})
	}
}

func TestReplacementNoticeBypassesFullQueue(t *testing.T) {
	client, c := dialAgentConnPair(t)
	for i := 0; i < cap(c.send); i++ {
		c.send <- []byte(`{"cmd":"stale"}`)
	}
	finished := make(chan struct{})
	go func() { defer close(finished); c.closeWithReplacement(true) }()
	<-c.done
	c.spawn(func() { c.writePump(time.Minute) })
	defer c.wg.Wait()
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	var packet protocol.Packet
	if err := client.ReadJSON(&packet); err != nil || packet.Cmd != protocol.CmdKicked {
		t.Fatalf("expected kick first, got %+v err=%v", packet, err)
	}
	<-finished
}
