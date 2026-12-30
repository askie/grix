package orchestrator

import (
	"context"
	"github.com/askie/grix/backend/internal/agentsync"
	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/snowflake"
	"github.com/askie/grix/backend/internal/pkg/testutil"
	"github.com/askie/grix/backend/internal/store"
	wsagentapi "github.com/askie/grix/backend/internal/ws/agentapi"
	"testing"
	"time"
)

type unbindDuringPageClient struct{ calls int }

func (c *unbindDuringPageClient) SendSessionHistorySyncActionAndWait(agent, owner int64, sid, actor, cwd, provider, native, cursor string, limit int, run string) (*wsagentapi.SessionHistorySyncResponse, error) {
	c.calls++
	err := store.DB.Model(&model.AgentSessionBinding{}).Where("agent_id = ? AND session_id = ?", agent, sid).Updates(map[string]any{"status": "unbound", "binding_id": "", "cwd": ""}).Error
	if err != nil {
		return nil, err
	}
	return &wsagentapi.SessionHistorySyncResponse{Messages: []agentsync.NativeMessage{{NativeMessageID: "m1", Role: "user", Content: "stale", CreatedAt: time.Now().UTC().Add(-time.Hour)}}, NextCursor: "eof", SyncRunID: run}, nil
}
func TestCLIRegressionPendingSync(t *testing.T) {
	for _, tc := range []string{"manual-pending", "acp-pending", "versioned"} {
		t.Run(tc, func(t *testing.T) {
			db := testutil.NewTestDB()
			defer db.Close()
			oldDB, oldRDB := store.DB, store.RDB
			defer func() { store.DB, store.RDB = oldDB, oldRDB }()
			store.DB, store.RDB = db.DB, nil
			if err := snowflake.Init(1); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			meta := []byte(`{"agent_session_id":"native","requested_cwd":"/workspace"}`)
			if tc == "acp-pending" {
				meta = []byte(`{"requires_cli_binding_id":true}`)
			}
			if tc == "versioned" {
				meta = []byte(`{"cli_binding_id":"A"}`)
			}
			ident := agentsync.SyncIdentity{AgentID: 8100, OwnerID: 7100, SessionID: "cli-history", ProviderKey: "command-code", BindingID: "native", SyncRunID: "initial"}
			now := time.Now().UTC()
			if err := store.DB.Create(&model.Session{SessionID: ident.SessionID, OwnerID: ident.OwnerID, SessionType: model.SessionTypeDirect}).Error; err != nil {
				t.Fatal(err)
			}
			if err := store.DB.Create(&[]model.SessionMember{
				{SessionID: ident.SessionID, MemberID: ident.OwnerID, MemberType: 1, Role: 3, JoinedAt: now, LastActiveAt: now},
				{SessionID: ident.SessionID, MemberID: ident.AgentID, MemberType: 2, Role: 1, JoinedAt: now, LastActiveAt: now},
			}).Error; err != nil {
				t.Fatal(err)
			}
			if err := store.DB.Create(&model.AgentSessionBinding{
				AgentID: ident.AgentID, SessionID: ident.SessionID, ProviderKey: ident.ProviderKey, BindingID: ident.BindingID, Cwd: "/workspace", Status: "pending",
				MetaJSON: meta,
			}).Error; err != nil {
				t.Fatal(err)
			}
			if err := agentsync.Queue(ctx, ident); err != nil {
				t.Fatal(err)
			}
			client := &unbindDuringPageClient{}
			previous := historySyncClientProvider
			historySyncClientProvider = func() historySyncClient { return client }
			defer func() { historySyncClientProvider = previous }()
			n, err := SyncBoundSessionHistory(ctx, ident.OwnerID, ident.SessionID)
			var count int64
			if e := store.DB.Model(&model.Message{}).Where("session_id = ?", ident.SessionID).Count(&count).Error; e != nil {
				t.Fatal(e)
			}
			if count != 0 || n != 0 || tc != "versioned" && client.calls != 0 || tc == "versioned" && (err == nil || client.calls != 1) {
				t.Fatalf("requests=%d imported=%d persisted=%d err=%v", client.calls, n, count, err)
			}
		})
	}
}
