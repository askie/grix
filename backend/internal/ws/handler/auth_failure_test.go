package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/askie/grix/backend/internal/api/service"
	"github.com/askie/grix/backend/internal/model"
	jwtpkg "github.com/askie/grix/backend/internal/pkg/jwt"
	"github.com/askie/grix/backend/internal/pkg/logger"
	"github.com/askie/grix/backend/internal/pkg/testutil"
	"github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/ws/protocol"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestAuthCodeDeviceSessionMismatchIsDistinct(t *testing.T) {
	if protocol.AuthCodeDeviceSessionMismatch != 10004 {
		t.Fatalf("AuthCodeDeviceSessionMismatch = %d, want 10004", protocol.AuthCodeDeviceSessionMismatch)
	}
	for _, other := range []int{protocol.AuthCodeOK, protocol.AuthCodeFatal, protocol.ReAuthCodeFatal, protocol.AuthCodeRetryable} {
		if other == protocol.AuthCodeDeviceSessionMismatch {
			t.Fatalf("AuthCodeDeviceSessionMismatch collides with existing auth code %d", other)
		}
	}
}

func TestLoginDeviceSessionFailureMapping(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode int
		wantOK   bool
	}{
		{"not found stays fatal", service.ErrLoginDeviceSessionNotFound, protocol.AuthCodeFatal, true},
		{"mismatch", service.ErrLoginDeviceSessionMismatch, protocol.AuthCodeDeviceSessionMismatch, true},
		{"wrapped mismatch", fmt.Errorf("tx: %w", service.ErrLoginDeviceSessionMismatch), protocol.AuthCodeDeviceSessionMismatch, true},
		{"session id required", service.ErrLoginDeviceSessionIDRequired, protocol.AuthCodeDeviceSessionMismatch, true},
		{"device id missing", service.ErrLoginDeviceSessionDeviceIDMiss, protocol.AuthCodeDeviceSessionMismatch, true},
		{"platform missing", service.ErrLoginDeviceSessionPlatformMiss, protocol.AuthCodeDeviceSessionMismatch, true},
		{"storage fault is not terminal", errors.New("connection refused"), 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, msg, ok := loginDeviceSessionFailure(tc.err)
			if ok != tc.wantOK || code != tc.wantCode {
				t.Fatalf("loginDeviceSessionFailure(%v) = (%d, %q, %v), want (%d, _, %v)", tc.err, code, msg, ok, tc.wantCode, tc.wantOK)
			}
			if ok && msg == "" {
				t.Fatal("terminal failure must carry a message")
			}
		})
	}
}

func observeAuthLogs(t *testing.T) *observer.ObservedLogs {
	t.Helper()
	core, logs := observer.New(zapcore.WarnLevel)
	previous := logger.L
	logger.L = zap.New(core).Sugar()
	t.Cleanup(func() { logger.L = previous })
	return logs
}

func runRejectedAuth(t *testing.T, token, deviceID, platform string) protocol.AuthAckPayload {
	t.Helper()
	payloadBytes, _ := json.Marshal(protocol.AuthPayload{Token: token, DeviceID: deviceID, Platform: platform})
	conn := &MockConn{}
	HandleAuth(&MockHub{nodeID: "test-node"}, conn, &protocol.Packet{Cmd: protocol.CmdAuth, Seq: 1, Payload: payloadBytes})
	if conn.IsAuthed() {
		t.Fatal("connection must not be authenticated")
	}
	ack, ok := conn.lastPayload.(protocol.AuthAckPayload)
	if !ok {
		t.Fatalf("expected AuthAckPayload, got %T", conn.lastPayload)
	}
	return ack
}

func TestHandleAuthFailureBranchesLogWithoutToken(t *testing.T) {
	testDB := testutil.NewTestDB()
	defer testDB.Close()
	store.DB = testDB.DB
	store.RDB = nil
	if err := store.DB.Create(&model.User{
		ID:       23456,
		Username: "wsauthlog",
		Email:    "wsauthlog@example.com",
		Nickname: "wsauthlog",
		Status:   model.UserStatusActive,
	}).Error; err != nil {
		t.Fatalf("seed user error: %v", err)
	}
	const sessionID = "ws-auth-log-session"
	if err := service.RegisterLoginDeviceSession(23456, sessionID, "device-bound", "ios"); err != nil {
		t.Fatalf("RegisterLoginDeviceSession() error = %v", err)
	}
	token, _, err := jwtpkg.GenerateAccessTokenWithSession(23456, sessionID)
	if err != nil {
		t.Fatalf("GenerateAccessTokenWithSession() error = %v", err)
	}

	cases := []struct {
		name       string
		token      string
		deviceID   string
		platform   string
		wantCode   int
		wantReason string
		wantFields []string
	}{
		{
			name:       "invalid token",
			token:      "not-a-jwt-secret-material",
			deviceID:   "device-x",
			platform:   "android",
			wantCode:   protocol.AuthCodeFatal,
			wantReason: "reason=invalid_access_token",
			wantFields: []string{"user=0", "device=device-x", "platform=android"},
		},
		{
			name:       "device identity missing",
			token:      token,
			deviceID:   "",
			platform:   "ios",
			wantCode:   protocol.AuthCodeDeviceSessionMismatch,
			wantReason: "reason=device_identity_missing",
			wantFields: []string{"user=23456", "sid=" + sessionID, "platform=ios"},
		},
		{
			name:       "device session mismatch",
			token:      token,
			deviceID:   "device-regenerated",
			platform:   "ios",
			wantCode:   protocol.AuthCodeDeviceSessionMismatch,
			wantReason: "reason=login_device_session: device session mismatch",
			wantFields: []string{"user=23456", "sid=" + sessionID, "device=device-regenerated", "platform=ios"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := observeAuthLogs(t)
			ack := runRejectedAuth(t, tc.token, tc.deviceID, tc.platform)
			if ack.Code != tc.wantCode {
				t.Fatalf("auth_ack code = %d, want %d (msg=%q)", ack.Code, tc.wantCode, ack.Msg)
			}
			entries := logs.FilterMessageSnippet("ws auth rejected").All()
			if len(entries) != 1 {
				t.Fatalf("expected exactly one rejection log, got %d: %v", len(entries), logs.All())
			}
			entry := entries[0]
			if entry.Level != zapcore.WarnLevel {
				t.Fatalf("rejection log level = %s, want warn", entry.Level)
			}
			wants := append([]string{fmt.Sprintf("code=%d", tc.wantCode), tc.wantReason}, tc.wantFields...)
			for _, want := range wants {
				if !strings.Contains(entry.Message, want) {
					t.Fatalf("rejection log %q missing %q", entry.Message, want)
				}
			}
			if strings.Contains(entry.Message, tc.token) {
				t.Fatalf("rejection log leaked the token: %q", entry.Message)
			}
		})
	}
}
