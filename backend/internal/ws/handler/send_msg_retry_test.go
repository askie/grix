package handler

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

func TestRunSendMsgTransactionRetryPolicy(t *testing.T) {
	cases := []struct {
		name      string
		failure   error
		wantCalls int
		wantErr   bool
	}{
		{
			name:      "deadlock retries once then succeeds",
			failure:   &pgconn.PgError{Code: "40P01", Message: "deadlock detected"},
			wantCalls: 2,
		},
		{
			name:      "serialization failure retries once then succeeds",
			failure:   &pgconn.PgError{Code: "40001", Message: "could not serialize access"},
			wantCalls: 2,
		},
		{
			name:      "non retryable error returns immediately",
			failure:   errors.New("connection reset"),
			wantCalls: 1,
			wantErr:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cleanup := setupSendMsgTest(t)
			defer cleanup()

			calls := 0
			err := runSendMsgTransaction(func(tx *gorm.DB) error {
				calls++
				if calls == 1 {
					return tc.failure
				}
				return nil
			})
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if calls != tc.wantCalls {
				t.Fatalf("calls=%d want=%d", calls, tc.wantCalls)
			}
		})
	}
}

func TestRunSendMsgTransactionStopsAfterSingleReplay(t *testing.T) {
	cleanup := setupSendMsgTest(t)
	defer cleanup()

	calls := 0
	deadlock := &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}
	err := runSendMsgTransaction(func(tx *gorm.DB) error {
		calls++
		return deadlock
	})
	if err == nil {
		t.Fatal("expected the replay to surface the second failure")
	}
	if !errors.As(err, new(*pgconn.PgError)) {
		t.Fatalf("err=%v want *pgconn.PgError", err)
	}
	if calls != sendMsgTxRetryLimit+1 {
		t.Fatalf("calls=%d want=%d", calls, sendMsgTxRetryLimit+1)
	}
}
