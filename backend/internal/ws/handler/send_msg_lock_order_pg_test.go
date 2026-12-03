//go:build pgverify

package handler

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	apiservice "github.com/askie/grix/backend/internal/api/service"
	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/logger"
	"github.com/askie/grix/backend/internal/pkg/testutil"
	"github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/ws/protocol"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// TestSendMsgFirstTextTitleLockOrderPostgres reproduces the lock-order
// inversion between the first-message auto title (user_sync_heads) and inbox
// allocation (per-user transaction lock).
//
// A BEFORE INSERT trigger on user_sync_events sleeps only while the first
// message's title transaction holds the user_sync_heads row lock. That gives
// the concurrent session-Y writer a deterministic window to take its inbox
// lock and then wait for the same sync head. Before the fix the first message
// transaction reaches inbox allocation last and PostgreSQL kills one side with
// SQLSTATE 40P01, which clients see as send_nack 5001.
//
// Run with:
//
//	AIBOT_TEST_PG_DSN="host=/tmp port=5432 user=<user> dbname=<disposable> sslmode=disable" \
//	  go test -tags pgverify -run TestSendMsgFirstTextTitleLockOrderPostgres \
//	  ./internal/ws/handler -v -count=1
func TestSendMsgFirstTextTitleLockOrderPostgres(t *testing.T) {
	iterations := 200
	if raw := strings.TrimSpace(os.Getenv("GRIX_SEND_MSG_LOCK_ITERATIONS")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			t.Fatalf("invalid GRIX_SEND_MSG_LOCK_ITERATIONS=%q", raw)
		}
		iterations = n
	}

	db, cleanupDB := openSendMsgPGTestDB(t)
	defer cleanupDB()

	logger.Init()
	rdb := testutil.NewMockRedis()
	previousDB, previousReadDB, previousRDB := store.DB, store.ReadDB, store.RDB
	previousScheduleContentModeration := scheduleContentModeration
	store.DB, store.ReadDB, store.RDB = db, db, rdb
	scheduleContentModeration = func(apiservice.ContentModerationTask) {}
	defer func() {
		scheduleContentModeration = previousScheduleContentModeration
		apiservice.StopContentModerationWorkers()
		_ = rdb.Close()
		store.DB, store.ReadDB, store.RDB = previousDB, previousReadDB, previousRDB
	}()

	installSendMsgLockProbe(t, db)

	const (
		senderID = int64(9_820_001)
		peerID   = int64(9_820_002)
	)
	baseSession := fmt.Sprintf("pg-lock-%d", time.Now().UnixNano())
	seedSendMsgLockOrderFixtures(t, db, iterations, senderID, peerID, baseSession)

	deadlocksBefore := readPostgresDeadlocks(t, db)
	nack5001 := 0
	firstFailure := ""

	for i := 0; i < iterations; i++ {
		firstSession := fmt.Sprintf("%s-a-%03d", baseSession, i)
		secondSession := fmt.Sprintf("%s-b-%03d", baseSession, i)
		if err := db.Exec("UPDATE grix_sendmsg_lock_probe SET session_id = ?", firstSession).Error; err != nil {
			t.Fatalf("set lock probe session: %v", err)
		}

		firstConn := &sendMsgMockConn{userID: senderID, deviceID: "pg-lock-first"}
		secondConn := &sendMsgMockConn{userID: senderID, deviceID: "pg-lock-second"}
		hub := &sendMsgMockHub{nodeID: "pg-lock-node"}

		firstPacket := makeSendMsgPacket(t, protocol.SendMsgPayload{
			SessionID:   firstSession,
			ClientMsgID: fmt.Sprintf("pg-lock-first-%03d", i),
			MsgType:     1,
			Content:     fmt.Sprintf("first message %d", i),
		})
		secondPacket := makeSendMsgPacket(t, protocol.SendMsgPayload{
			SessionID:   secondSession,
			ClientMsgID: fmt.Sprintf("pg-lock-second-%03d", i),
			MsgType:     1,
			Content:     fmt.Sprintf("follow-up %d", i),
		})

		firstDone := make(chan struct{})
		go func() {
			HandleSendMsg(hub, firstConn, firstPacket)
			close(firstDone)
		}()

		// Wait until the first transaction is sleeping inside the title's
		// user_sync_events insert, i.e. it already holds the sync head lock.
		waitForSendMsgLockProbeSleep(t, db, 5*time.Second)

		secondDone := make(chan struct{})
		go func() {
			HandleSendMsg(hub, secondConn, secondPacket)
			close(secondDone)
		}()

		waitClosed(t, firstDone, 10*time.Second, "first message")
		waitClosed(t, secondDone, 10*time.Second, "second message")

		for name, conn := range map[string]*sendMsgMockConn{
			"first":  firstConn,
			"second": secondConn,
		} {
			if bad := firstSendNack5001(conn.sent); bad != nil {
				nack5001++
				if firstFailure == "" {
					firstFailure = fmt.Sprintf(
						"iteration=%d writer=%s client_msg_id=%s code=%d msg=%q",
						i,
						name,
						bad.ClientMsgID,
						bad.Code,
						bad.Msg,
					)
				}
			}
		}
	}

	// Force the stats collector snapshot to include every deadlock detected in
	// the loop, then compare with the pre-loop counter.
	_ = db.Exec("SELECT pg_stat_force_next_flush()").Error
	deadlocksAfter := readPostgresDeadlocks(t, db)
	deadlocks := deadlocksAfter - deadlocksBefore

	if nack5001 != 0 || deadlocks != 0 {
		t.Fatalf(
			"lock-order regression: iterations=%d send_nack_5001=%d postgres_deadlocks=%d first_failure=%s",
			iterations,
			nack5001,
			deadlocks,
			firstFailure,
		)
	}
	t.Logf(
		"iterations=%d send_nack_5001=0 postgres_deadlocks=0 (deadlock counter %d -> %d)",
		iterations,
		deadlocksBefore,
		deadlocksAfter,
	)
}

func openSendMsgPGTestDB(t *testing.T) (*gorm.DB, func()) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("AIBOT_TEST_PG_DSN"))
	if dsn == "" {
		t.Skip("AIBOT_TEST_PG_DSN not set")
	}
	schema := fmt.Sprintf("sendmsg_lock_%d", time.Now().UnixNano())
	admin, err := gorm.Open(
		postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}),
		&gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)},
	)
	if err != nil {
		t.Skipf("postgres unavailable: %v", err)
	}
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatalf("create test schema: %v", err)
	}
	scoped, err := gorm.Open(
		postgres.New(postgres.Config{
			DSN:                  pgDSNWithSearchPath(dsn, schema),
			PreferSimpleProtocol: true,
		}),
		&gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)},
	)
	if err != nil {
		_ = admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		t.Fatalf("open scoped postgres: %v", err)
	}
	if err := store.AutoMigrateWithDB(scoped); err != nil {
		_ = admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		t.Fatalf("migrate test schema: %v", err)
	}
	cleanup := func() {
		if sqlDB, err := scoped.DB(); err == nil {
			_ = sqlDB.Close()
		}
		_ = admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		if sqlDB, err := admin.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}
	return scoped, cleanup
}

func pgDSNWithSearchPath(dsn, schema string) string {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		if parsed, err := url.Parse(dsn); err == nil {
			query := parsed.Query()
			query.Set("search_path", schema)
			parsed.RawQuery = query.Encode()
			return parsed.String()
		}
	}
	return dsn + " search_path=" + schema
}

func installSendMsgLockProbe(t *testing.T, db *gorm.DB) {
	t.Helper()
	statements := []string{
		`CREATE TABLE grix_sendmsg_lock_probe (
			session_id text PRIMARY KEY,
			delay_ms integer NOT NULL DEFAULT 150
		)`,
		`INSERT INTO grix_sendmsg_lock_probe (session_id, delay_ms) VALUES ('', 150)`,
		`CREATE FUNCTION grix_sendmsg_lock_delay() RETURNS trigger
		LANGUAGE plpgsql AS $$
		DECLARE
			probe_session text;
			probe_delay_ms integer;
		BEGIN
			SELECT session_id, delay_ms INTO probe_session, probe_delay_ms
			FROM grix_sendmsg_lock_probe LIMIT 1;
			IF probe_session IS NOT NULL
				AND NEW.entity_id = probe_session
				AND current_setting('grix.lock_delay_done', true) IS DISTINCT FROM '1' THEN
				PERFORM set_config('grix.lock_delay_done', '1', true);
				PERFORM pg_sleep(probe_delay_ms / 1000.0);
			END IF;
			RETURN NEW;
		END $$`,
		`CREATE TRIGGER grix_sendmsg_lock_delay
		BEFORE INSERT ON user_sync_events
		FOR EACH ROW EXECUTE FUNCTION grix_sendmsg_lock_delay()`,
	}
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatalf("install lock probe: %v", err)
		}
	}
}

func seedSendMsgLockOrderFixtures(
	t *testing.T,
	db *gorm.DB,
	iterations int,
	senderID int64,
	peerID int64,
	baseSession string,
) {
	t.Helper()
	now := time.Now().UTC()
	friends := []model.Friend{
		{ID: now.UnixNano(), UserID: senderID, FriendID: peerID, CreatedAt: now},
		{ID: now.UnixNano() + 1, UserID: peerID, FriendID: senderID, CreatedAt: now},
	}
	if err := db.Create(&friends).Error; err != nil {
		t.Fatalf("seed friends: %v", err)
	}

	for i := 0; i < iterations; i++ {
		firstSession := fmt.Sprintf("%s-a-%03d", baseSession, i)
		secondSession := fmt.Sprintf("%s-b-%03d", baseSession, i)
		sessions := []model.Session{
			{SessionID: firstSession, OwnerID: senderID, SessionType: model.SessionTypeDirect, CreatedAt: now, UpdatedAt: now},
			{SessionID: secondSession, OwnerID: senderID, SessionType: model.SessionTypeDirect, CreatedAt: now, UpdatedAt: now},
		}
		if err := db.Create(&sessions).Error; err != nil {
			t.Fatalf("seed sessions iteration %d: %v", i, err)
		}
		members := []model.SessionMember{
			{SessionID: firstSession, MemberID: senderID, MemberType: 1, JoinedAt: now},
			{SessionID: firstSession, MemberID: peerID, MemberType: 1, JoinedAt: now},
			{SessionID: secondSession, MemberID: senderID, MemberType: 1, JoinedAt: now},
			{SessionID: secondSession, MemberID: peerID, MemberType: 1, JoinedAt: now},
		}
		if err := db.Create(&members).Error; err != nil {
			t.Fatalf("seed members iteration %d: %v", i, err)
		}
		// Session Y must already contain a human text message so the concurrent
		// writer follows the normal send path instead of auto-title path.
		prior := model.Message{
			MsgID:      now.UnixNano() + int64(i) + 10,
			SessionID:  secondSession,
			SenderID:   senderID,
			SenderType: 1,
			MsgType:    1,
			Content:    "seed text",
			CreatedAt:  now.Add(-time.Minute),
		}
		if err := db.Create(&prior).Error; err != nil {
			t.Fatalf("seed prior message iteration %d: %v", i, err)
		}
	}
}

func waitForSendMsgLockProbeSleep(t *testing.T, db *gorm.DB, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var count int64
		err := db.Raw(`
			SELECT count(*)
			FROM pg_stat_activity
			WHERE datname = current_database()
			  AND pid <> pg_backend_pid()
			  AND state = 'active'
			  AND wait_event = 'PgSleep'
			  AND query LIKE '%user_sync_events%'
		`).Scan(&count).Error
		if err != nil {
			t.Fatalf("inspect pg_stat_activity: %v", err)
		}
		if count > 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("first-message transaction did not reach the title sync-head probe within %s", timeout)
}

func waitClosed(t *testing.T, done <-chan struct{}, timeout time.Duration, label string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatalf("%s handler did not finish within %s", label, timeout)
	}
}

func firstSendNack5001(sent []sentPayload) *protocol.SendNackPayload {
	for _, item := range sent {
		if item.cmd != protocol.CmdSendNack {
			continue
		}
		nack, ok := item.payload.(protocol.SendNackPayload)
		if ok && nack.Code == 5001 {
			return &nack
		}
	}
	return nil
}

func readPostgresDeadlocks(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	if err := db.Raw(
		"SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()",
	).Scan(&count).Error; err != nil {
		t.Fatalf("read pg_stat_database.deadlocks: %v", err)
	}
	return count
}
