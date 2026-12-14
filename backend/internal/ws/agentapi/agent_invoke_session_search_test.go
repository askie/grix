package agentapi

import (
	"fmt"
	"testing"
	"time"

	"github.com/askie/grix/backend/internal/api/service"
	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/testutil"
)

func seedDispatchSessionSearchPaginationData(
	t *testing.T,
	db *testutil.TestDB,
	ownerID int64,
	total int,
) {
	t.Helper()

	base := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < total; i++ {
		sessionID := fmt.Sprintf("s_dispatch_page_%02d", i)
		session := model.Session{
			SessionID:   sessionID,
			OwnerID:     ownerID,
			SessionType: model.SessionTypeGroup,
			GroupName:   sessionID,
		}
		if err := db.DB.Create(&session).Error; err != nil {
			t.Fatalf("create session %s error: %v", sessionID, err)
		}
		lastActiveAt := base.Add(-time.Duration(i) * time.Minute)
		member := model.SessionMember{
			SessionID:    sessionID,
			MemberID:     ownerID,
			MemberType:   1,
			Role:         3,
			LastActiveAt: lastActiveAt,
			JoinedAt:     lastActiveAt,
		}
		if err := db.DB.Create(&member).Error; err != nil {
			t.Fatalf("create session member %s error: %v", sessionID, err)
		}
	}
}

func dispatchSessionSearchPageIDs(
	t *testing.T,
	ownerID int64,
	params map[string]interface{},
) []string {
	t.Helper()

	data, code, msg := dispatchSessionSearch(ownerID, params)
	if code != 0 {
		t.Fatalf("dispatchSessionSearch() code = %d, msg = %s", code, msg)
	}
	resp, ok := data.(*service.SessionSearchResp)
	if !ok {
		t.Fatalf("dispatchSessionSearch() data type = %T", data)
	}
	ids := make([]string, 0, len(resp.List))
	for _, item := range resp.List {
		ids = append(ids, item.SessionID)
	}
	if !resp.HasMore && resp.NextOffset != 0 {
		t.Fatalf("has_more=false but next_offset=%d", resp.NextOffset)
	}
	return ids
}

// TestDispatchSessionSearchSupportsPage 覆盖 agent 侧 session_search 的 page 参数：
// page=2 等价于 offset=20，显式 offset 优先于 page。
func TestDispatchSessionSearchSupportsPage(t *testing.T) {
	testDB, cleanup := setupAgentInvokeDispatchTest(t)
	defer cleanup()

	const (
		ownerID = int64(32011)
		total   = 25
		limit   = 20
	)
	seedDispatchSessionSearchPaginationData(t, testDB, ownerID, total)

	page1 := dispatchSessionSearchPageIDs(t, ownerID, map[string]interface{}{
		"limit": float64(limit),
		"page":  float64(1),
	})
	offset0 := dispatchSessionSearchPageIDs(t, ownerID, map[string]interface{}{
		"limit":  float64(limit),
		"offset": float64(0),
	})
	page2 := dispatchSessionSearchPageIDs(t, ownerID, map[string]interface{}{
		"limit": float64(limit),
		"page":  float64(2),
	})
	offset20 := dispatchSessionSearchPageIDs(t, ownerID, map[string]interface{}{
		"limit":  float64(limit),
		"offset": float64(limit),
	})

	if len(page1) != limit {
		t.Fatalf("page=1 len = %d, want %d", len(page1), limit)
	}
	if len(page2) != total-limit {
		t.Fatalf("page=2 len = %d, want %d", len(page2), total-limit)
	}
	assertDispatchSessionIDsEqual(t, "page=1 vs offset=0", page1, offset0)
	assertDispatchSessionIDsEqual(t, "page=2 vs offset=20", page2, offset20)

	offsetWins := dispatchSessionSearchPageIDs(t, ownerID, map[string]interface{}{
		"limit":  float64(limit),
		"offset": float64(0),
		"page":   float64(2),
	})
	assertDispatchSessionIDsEqual(t, "offset=0&page=2 vs page=1", offsetWins, page1)
}

func assertDispatchSessionIDsEqual(t *testing.T, label string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: len = %d, want %d", label, len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s: index %d = %s, want %s", label, i, got[i], want[i])
		}
	}
}
