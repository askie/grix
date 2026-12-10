package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/agentscope"
	"github.com/askie/grix/backend/internal/pkg/testutil"
)

func seedAgentSessionSearchPaginationData(
	t *testing.T,
	db *testutil.TestDB,
	ownerID int64,
	total int,
) {
	t.Helper()

	base := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < total; i++ {
		sessionID := fmt.Sprintf("s_agent_page_%02d", i)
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

func TestAgentSessionSearchPagination(t *testing.T) {
	r, testDB, cleanup := setupAgentSessionHandlerTest(t)
	defer cleanup()

	const (
		ownerID = int64(21032)
		agentID = int64(31032)
		apiKey  = "ak_test_session_search_pagination"
		total   = 25
		limit   = 20
	)
	seedAgentAPIAuthData(t, testDB, ownerID, agentID, apiKey)
	seedAgentSessionScope(t, testDB, agentID, agentscope.ScopeSessionSearch)
	seedAgentSessionSearchPaginationData(t, testDB, ownerID, total)

	fetch := func(t *testing.T, query string) agentSessionSearchResp {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, "/agent-api/sessions/search"+query, nil)
		req.Header.Set("Authorization", "Bearer "+apiKey)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body: %s", query, w.Code, w.Body.String())
		}
		var resp agentSessionSearchResp
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal %s error: %v", query, err)
		}
		if resp.Code != 0 {
			t.Fatalf("GET %s code = %d, msg: %s", query, resp.Code, resp.Msg)
		}
		return resp
	}

	page1 := fetch(t, fmt.Sprintf("?limit=%d&page=1", limit))
	offset0 := fetch(t, fmt.Sprintf("?limit=%d&offset=0", limit))
	page2 := fetch(t, fmt.Sprintf("?limit=%d&page=2", limit))
	offset20 := fetch(t, fmt.Sprintf("?limit=%d&offset=%d", limit, limit))

	if len(page1.Data.List) != limit || !page1.Data.HasMore {
		t.Fatalf("page=1: len=%d has_more=%v, want len=%d has_more=true", len(page1.Data.List), page1.Data.HasMore, limit)
	}
	if page1.Data.NextOffset != limit {
		t.Fatalf("page=1 next_offset = %d, want %d", page1.Data.NextOffset, limit)
	}
	if len(page2.Data.List) != total-limit || page2.Data.HasMore {
		t.Fatalf("page=2: len=%d has_more=%v, want len=%d has_more=false", len(page2.Data.List), page2.Data.HasMore, total-limit)
	}
	if page2.Data.NextOffset != 0 {
		t.Fatalf("page=2 next_offset = %d, want 0", page2.Data.NextOffset)
	}

	idsOf := func(resp agentSessionSearchResp) []string {
		ids := make([]string, 0, len(resp.Data.List))
		for _, item := range resp.Data.List {
			ids = append(ids, item.SessionID)
		}
		return ids
	}
	assertSameSessionIDs(t, "page=1 vs offset=0", idsOf(page1), idsOf(offset0))
	assertSameSessionIDs(t, "page=2 vs offset=20", idsOf(page2), idsOf(offset20))

	seen := make(map[string]struct{}, total)
	for _, id := range append(idsOf(page1), idsOf(page2)...) {
		if _, ok := seen[id]; ok {
			t.Fatalf("duplicate session_id across page=1/page=2: %s", id)
		}
		seen[id] = struct{}{}
	}
	if len(seen) != total {
		t.Fatalf("union size = %d, want %d", len(seen), total)
	}

	// offset 显式存在时优先，page 被忽略。
	offsetWins := fetch(t, fmt.Sprintf("?limit=%d&offset=0&page=2", limit))
	assertSameSessionIDs(t, "offset=0&page=2 vs page=1", idsOf(offsetWins), idsOf(page1))
}

func assertSameSessionIDs(t *testing.T, label string, got, want []string) {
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
