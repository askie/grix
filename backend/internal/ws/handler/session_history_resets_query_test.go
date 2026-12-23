package handler

import (
	"encoding/json"
	"testing"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/ws/protocol"
)

// Clients lift local delete marks that are missing from this list, so a failed
// query (null) must stay distinguishable from a user without resets ([]).
func TestSessionHistoryResetsQueryDistinguishesFailureFromEmpty(t *testing.T) {
	db := setupSyncV2DB(t)
	if err := db.AutoMigrate(&model.SessionHistoryReset{}); err != nil {
		t.Fatal(err)
	}
	query := func() string {
		conn := &syncV2TestConn{userID: 7301}
		HandleSessionHistoryResetsQuery(nil, conn, &protocol.Packet{Cmd: protocol.CmdSessionHistoryResetsQuery, Seq: 9})
		if len(conn.sent) != 1 || conn.sent[0].Seq != 9 {
			t.Fatalf("expected one reply echoing seq 9, got %+v", conn.sent)
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(conn.sent[0].Payload, &payload); err != nil {
			t.Fatal(err)
		}
		return string(payload["resets"])
	}

	if got := query(); got != "[]" {
		t.Fatalf("empty list: got %s, want []", got)
	}
	if err := store.DB.Migrator().DropTable(&model.SessionHistoryReset{}); err != nil {
		t.Fatal(err)
	}
	if got := query(); got != "null" {
		t.Fatalf("failed query: got %s, want null", got)
	}
}
