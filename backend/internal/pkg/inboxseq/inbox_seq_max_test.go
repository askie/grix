package inboxseq

import (
	"context"
	"testing"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/testutil"
)

func TestLoadCurrentMaxByUserTxPerUserMax(t *testing.T) {
	testDB := testutil.NewTestDB()
	defer testDB.Close()

	for i, row := range []model.UserInbox{
		{UserID: 3001, InboxSeq: 2, SessionID: "s"},
		{UserID: 3001, InboxSeq: 7, SessionID: "s"},
		{UserID: 3002, InboxSeq: 5, SessionID: "s"},
		{UserID: 3999, InboxSeq: 99, SessionID: "s"},
	} {
		row.MsgID = int64(9100 + i)
		if err := testDB.DB.Create(&row).Error; err != nil {
			t.Fatalf("seed user_inbox: %v", err)
		}
	}

	got, err := loadCurrentMaxByUserTx(context.Background(), testDB.DB, []int64{3001, 3002, 3003})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]int64{3001: 7, 3002: 5, 3003: 0}
	if len(got) != len(want) {
		t.Fatalf("got=%v want=%v", got, want)
	}
	for userID, seq := range want {
		if got[userID] != seq {
			t.Fatalf("user %d: got=%d want=%d", userID, got[userID], seq)
		}
	}
}
