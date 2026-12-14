package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/testutil"
)

// seedStableSearchEntry 以显式 created_at 建会话，便于断言排序完全确定。
func seedStableSearchEntry(
	t *testing.T,
	db *testutil.TestDB,
	userID int64,
	sessionID string,
	createdAt time.Time,
	lastActiveAt time.Time,
) {
	t.Helper()

	session := model.Session{
		SessionID:   sessionID,
		OwnerID:     userID,
		SessionType: model.SessionTypeGroup,
		GroupName:   sessionID,
		CreatedAt:   createdAt,
		UpdatedAt:   lastActiveAt,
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
		JoinedAt:     createdAt,
	}
	if err := db.DB.Create(&member).Error; err != nil {
		t.Fatalf("create session member %s error: %v", sessionID, err)
	}
}

func bumpMemberActivity(t *testing.T, db *testutil.TestDB, userID int64, sessionID string, at time.Time) {
	t.Helper()
	if err := db.DB.Model(&model.SessionMember{}).
		Where("session_id = ? AND member_id = ?", sessionID, userID).
		Update("last_active_at", at).Error; err != nil {
		t.Fatalf("bump last_active_at for %s error: %v", sessionID, err)
	}
}

func pinMember(t *testing.T, db *testutil.TestDB, userID int64, sessionID string, at time.Time) {
	t.Helper()
	if err := db.DB.Model(&model.SessionMember{}).
		Where("session_id = ? AND member_id = ?", sessionID, userID).
		Updates(map[string]interface{}{"is_pinned": true, "pinned_at": at}).Error; err != nil {
		t.Fatalf("pin %s error: %v", sessionID, err)
	}
}

func assertSameSessionIDs(t *testing.T, got, want []string, context string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s len = %d, want %d (got=%v want=%v)", context, len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s order changed at %d: got %s, want %s", context, i, got[i], want[i])
		}
	}
}

// TestSessionListAllPaginationStableWhileActivityChanges 复现线上问题：取完 page1 后，
// page2 里的会话收到新消息（last_active_at 变成 now）、另一个会话被置顶；接着取
// page2/page3，三页必须没有交集且并集等于全集。旧实现按 last_active_at/置顶排序，
// 行位置在两次请求之间移动，page2 会重复 page1 的尾部、page3 与 page2 相同。
func TestSessionListAllPaginationStableWhileActivityChanges(t *testing.T) {
	testDB, cleanup := setupSessionTest(t)
	defer cleanup()

	const (
		userID = int64(32101)
		total  = 25
		limit  = 10
	)
	base := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Second)
	for i := 0; i < total; i++ {
		createdAt := base.Add(time.Duration(i) * time.Minute)
		seedStableSearchEntry(t, testDB, userID, fmt.Sprintf("s_stable_%02d", i), createdAt, createdAt)
	}

	page1, err := SessionListAll(userID, limit, 0, 0)
	if err != nil {
		t.Fatalf("SessionListAll(page1) error = %v", err)
	}
	if len(page1.List) != limit || !page1.HasMore {
		t.Fatalf("page1 len = %d has_more = %v, want %d/true", len(page1.List), page1.HasMore, limit)
	}
	baseline2, err := SessionListAll(userID, limit, limit, 0)
	if err != nil {
		t.Fatalf("SessionListAll(baseline page2) error = %v", err)
	}
	baseline3, err := SessionListAll(userID, limit, 2*limit, 0)
	if err != nil {
		t.Fatalf("SessionListAll(baseline page3) error = %v", err)
	}

	// 翻页期间会话继续变动：page2 的会话收到新消息，page1 的会话被置顶。
	now := time.Now().UTC()
	if len(baseline2.List) == 0 {
		t.Fatalf("baseline page2 is empty")
	}
	bumpMemberActivity(t, testDB, userID, baseline2.List[0].SessionID, now)
	pinMember(t, testDB, userID, page1.List[0].SessionID, now)

	page2, err := SessionListAll(userID, limit, page1.NextOffset, 0)
	if err != nil {
		t.Fatalf("SessionListAll(page2) error = %v", err)
	}
	page3, err := SessionListAll(userID, limit, page2.NextOffset, 0)
	if err != nil {
		t.Fatalf("SessionListAll(page3) error = %v", err)
	}

	assertSameSessionIDs(t, sessionIDsOf(page2.List), sessionIDsOf(baseline2.List), "page2")
	assertSameSessionIDs(t, sessionIDsOf(page3.List), sessionIDsOf(baseline3.List), "page3")

	all := make([]string, 0, total)
	all = append(all, sessionIDsOf(page1.List)...)
	all = append(all, sessionIDsOf(page2.List)...)
	all = append(all, sessionIDsOf(page3.List)...)
	assertNoDuplicateSessionIDs(t, all)
	if len(all) != total {
		t.Fatalf("union len = %d, want %d", len(all), total)
	}
}

// TestSessionSearchPaginationStableWhileActivityChanges 覆盖关键词搜索：搜索先全量
// 取出再排序，同分条目若按入参（活跃度）顺序排，翻页同样会重复；同分改用
// session_id 兜底后顺序确定。
func TestSessionSearchPaginationStableWhileActivityChanges(t *testing.T) {
	testDB, cleanup := setupSessionTest(t)
	defer cleanup()

	const (
		userID  = int64(32102)
		total   = 25
		limit   = 10
		keyword = "stablekw"
	)
	base := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Second)
	for i := 0; i < total; i++ {
		createdAt := base.Add(time.Duration(i) * time.Minute)
		seedStableSearchEntry(t, testDB, userID, fmt.Sprintf("s_%s_%02d", keyword, i), createdAt, createdAt)
	}

	page1, err := SessionSearch(userID, keyword, limit, 0, 0)
	if err != nil {
		t.Fatalf("SessionSearch(page1) error = %v", err)
	}
	if len(page1.List) != limit || !page1.HasMore {
		t.Fatalf("page1 len = %d has_more = %v, want %d/true", len(page1.List), page1.HasMore, limit)
	}
	baseline2, err := SessionSearch(userID, keyword, limit, limit, 0)
	if err != nil {
		t.Fatalf("SessionSearch(baseline page2) error = %v", err)
	}
	baseline3, err := SessionSearch(userID, keyword, limit, 2*limit, 0)
	if err != nil {
		t.Fatalf("SessionSearch(baseline page3) error = %v", err)
	}

	now := time.Now().UTC()
	if len(baseline2.List) == 0 {
		t.Fatalf("baseline page2 is empty")
	}
	bumpMemberActivity(t, testDB, userID, baseline2.List[0].SessionID, now)
	pinMember(t, testDB, userID, page1.List[0].SessionID, now)

	page2, err := SessionSearch(userID, keyword, limit, page1.NextOffset, 0)
	if err != nil {
		t.Fatalf("SessionSearch(page2) error = %v", err)
	}
	page3, err := SessionSearch(userID, keyword, limit, page2.NextOffset, 0)
	if err != nil {
		t.Fatalf("SessionSearch(page3) error = %v", err)
	}

	assertSameSessionIDs(t, sessionIDsOf(page2.List), sessionIDsOf(baseline2.List), "page2")
	assertSameSessionIDs(t, sessionIDsOf(page3.List), sessionIDsOf(baseline3.List), "page3")

	all := make([]string, 0, total)
	all = append(all, sessionIDsOf(page1.List)...)
	all = append(all, sessionIDsOf(page2.List)...)
	all = append(all, sessionIDsOf(page3.List)...)
	assertNoDuplicateSessionIDs(t, all)
	if len(all) != total {
		t.Fatalf("union len = %d, want %d", len(all), total)
	}
}
