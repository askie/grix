package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/testutil"
)

func seedSessionListAllEntry(
	t *testing.T,
	db *testutil.TestDB,
	userID int64,
	sessionID string,
	sessionType int16,
	lastActiveAt time.Time,
) {
	t.Helper()

	session := model.Session{
		SessionID:   sessionID,
		OwnerID:     userID,
		SessionType: sessionType,
		GroupName:   sessionID,
	}
	if sessionType == 1 {
		session.GroupName = ""
	}
	if err := db.DB.Create(&session).Error; err != nil {
		t.Fatalf("create session %s error: %v", sessionID, err)
	}

	member := model.SessionMember{
		SessionID:    sessionID,
		MemberID:     userID,
		MemberType:   1,
		Role:         3,
		LastActiveAt: lastActiveAt,
		JoinedAt:     lastActiveAt,
	}
	if err := db.DB.Create(&member).Error; err != nil {
		t.Fatalf("create session member %s error: %v", sessionID, err)
	}
}

func sessionIDsOf(items []SessionSearchItem) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.SessionID)
	}
	return ids
}

func assertNoDuplicateSessionIDs(t *testing.T, ids []string) {
	t.Helper()
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			t.Fatalf("duplicate session_id across pages: %s", id)
		}
		seen[id] = struct{}{}
	}
}

// TestSessionListAllOffsetPagination 覆盖普通 offset 分页：两页不重叠，合起来是全集。
func TestSessionListAllOffsetPagination(t *testing.T) {
	testDB, cleanup := setupSessionTest(t)
	defer cleanup()

	const (
		userID = int64(32001)
		total  = 25
		limit  = 20
	)
	base := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < total; i++ {
		seedSessionListAllEntry(t, testDB, userID, fmt.Sprintf("s_page_%02d", i), model.SessionTypeGroup, base.Add(-time.Duration(i)*time.Minute))
	}

	first, err := SessionListAll(userID, limit, 0, 0)
	if err != nil {
		t.Fatalf("SessionListAll(first page) error = %v", err)
	}
	if !first.HasMore {
		t.Fatalf("first page has_more = false, want true")
	}
	if len(first.List) != limit {
		t.Fatalf("first page len = %d, want %d", len(first.List), limit)
	}
	if first.NextOffset != limit {
		t.Fatalf("first page next_offset = %d, want %d", first.NextOffset, limit)
	}

	second, err := SessionListAll(userID, limit, limit, 0)
	if err != nil {
		t.Fatalf("SessionListAll(second page) error = %v", err)
	}
	if second.HasMore {
		t.Fatalf("second page has_more = true, want false")
	}
	if len(second.List) != total-limit {
		t.Fatalf("second page len = %d, want %d", len(second.List), total-limit)
	}
	if second.NextOffset != 0 {
		t.Fatalf("second page next_offset = %d, want 0", second.NextOffset)
	}

	all := append(sessionIDsOf(first.List), sessionIDsOf(second.List)...)
	assertNoDuplicateSessionIDs(t, all)
	if len(all) != total {
		t.Fatalf("union len = %d, want %d", len(all), total)
	}
}

// TestSessionListAllFiltersSessionTypeInSQL 覆盖按 session_type 过滤时分页仍返回满页：
// 过滤必须在 SQL 中完成，不能先 Limit/Offset 再在内存里丢弃。
func TestSessionListAllFiltersSessionTypeInSQL(t *testing.T) {
	testDB, cleanup := setupSessionTest(t)
	defer cleanup()

	const (
		userID       = int64(32002)
		groupTotal   = 18
		privateTotal = 12
		limit        = 5
	)
	base := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < groupTotal; i++ {
		seedSessionListAllEntry(t, testDB, userID, fmt.Sprintf("s_group_%02d", i), model.SessionTypeGroup, base.Add(-time.Duration(i)*2*time.Minute))
	}
	for i := 0; i < privateTotal; i++ {
		seedSessionListAllEntry(t, testDB, userID, fmt.Sprintf("s_private_%02d", i), 1, base.Add(-time.Duration(i)*2*time.Minute-time.Minute))
	}

	cases := []struct {
		sessionType int16
		total       int
	}{
		{sessionType: model.SessionTypeGroup, total: groupTotal},
		{sessionType: 1, total: privateTotal},
	}
	for _, tc := range cases {
		var (
			got     []string
			offset  int
			pages   int
			hasMore bool
		)
		for {
			resp, err := SessionListAll(userID, limit, offset, tc.sessionType)
			if err != nil {
				t.Fatalf("SessionListAll(type=%d offset=%d) error = %v", tc.sessionType, offset, err)
			}
			pages++
			for _, item := range resp.List {
				if item.SessionType != tc.sessionType {
					t.Fatalf("type=%d page returned session_type=%d (%s)", tc.sessionType, item.SessionType, item.SessionID)
				}
			}
			if resp.HasMore && len(resp.List) != limit {
				t.Fatalf("type=%d non-last page len = %d, want full page %d", tc.sessionType, len(resp.List), limit)
			}
			if !resp.HasMore && len(resp.List) > limit {
				t.Fatalf("type=%d last page len = %d, want <= %d", tc.sessionType, len(resp.List), limit)
			}
			got = append(got, sessionIDsOf(resp.List)...)
			hasMore = resp.HasMore
			offset += len(resp.List)
			if !hasMore || len(resp.List) == 0 {
				break
			}
		}

		wantPages := tc.total / limit
		if tc.total%limit != 0 {
			wantPages++
		}
		if pages != wantPages {
			t.Fatalf("type=%d pages = %d, want %d", tc.sessionType, pages, wantPages)
		}
		assertNoDuplicateSessionIDs(t, got)
		if len(got) != tc.total {
			t.Fatalf("type=%d union len = %d, want %d", tc.sessionType, len(got), tc.total)
		}
		lastPageResp, err := SessionListAll(userID, limit, (wantPages-1)*limit, tc.sessionType)
		if err != nil {
			t.Fatalf("SessionListAll(type=%d last page) error = %v", tc.sessionType, err)
		}
		if lastPageResp.HasMore {
			t.Fatalf("type=%d last page has_more = true, want false", tc.sessionType)
		}
	}
}

// TestSessionListAllPaginationStableOnTies 覆盖 last_active_at 并列时分页不重复/不漏行。
func TestSessionListAllPaginationStableOnTies(t *testing.T) {
	testDB, cleanup := setupSessionTest(t)
	defer cleanup()

	const (
		userID = int64(32003)
		total  = 25
		limit  = 10
	)
	tied := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	for i := 0; i < total; i++ {
		seedSessionListAllEntry(t, testDB, userID, fmt.Sprintf("s_tied_%02d", i), model.SessionTypeGroup, tied)
	}

	var (
		got    []string
		offset int
	)
	for {
		resp, err := SessionListAll(userID, limit, offset, 0)
		if err != nil {
			t.Fatalf("SessionListAll(offset=%d) error = %v", offset, err)
		}
		got = append(got, sessionIDsOf(resp.List)...)
		offset += len(resp.List)
		if !resp.HasMore || len(resp.List) == 0 {
			break
		}
	}
	assertNoDuplicateSessionIDs(t, got)
	if len(got) != total {
		t.Fatalf("union len = %d, want %d", len(got), total)
	}

	// 同样的分页重复请求必须返回同样的顺序（稳定排序）。
	again, err := SessionListAll(userID, limit, 0, 0)
	if err != nil {
		t.Fatalf("SessionListAll(repeat) error = %v", err)
	}
	firstIDs := got[:limit]
	for i, id := range sessionIDsOf(again.List) {
		if id != firstIDs[i] {
			t.Fatalf("repeat page order changed at %d: got %s, want %s", i, id, firstIDs[i])
		}
	}
}
