package handler

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/askie/grix/backend/internal/api/service"
	"github.com/askie/grix/backend/internal/customercoach"
	"github.com/askie/grix/backend/internal/model"
	jwtpkg "github.com/askie/grix/backend/internal/pkg/jwt"
	"github.com/askie/grix/backend/internal/pkg/logger"
	"github.com/askie/grix/backend/internal/security"
	"github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/syncstream"
	"github.com/askie/grix/backend/internal/ws/protocol"
)

func HandleAuth(hub HubInterface, conn ConnInterface, pkt *protocol.Packet) {
	var payload protocol.AuthPayload
	if err := json.Unmarshal(pkt.Payload, &payload); err != nil {
		logger.L.Warnf("auth payload parse error: %v", err)
		return
	}

	deviceID := strings.TrimSpace(payload.DeviceID)
	platform := strings.TrimSpace(payload.Platform)
	failure := authFailureContext{deviceID: deviceID, platform: platform}

	claims, err := jwtpkg.ValidateAccessToken(payload.Token)
	if err != nil {
		sendAuthFailure(conn, pkt.Seq, protocol.AuthCodeFatal, "凭证已失效，请重新登录", "invalid_access_token: "+err.Error(), failure)
		return
	}
	failure.userID = claims.UserID
	failure.sid = strings.TrimSpace(claims.SessionID)
	if security.IsAccessTokenRevoked(claims.ID) {
		sendAuthFailure(conn, pkt.Seq, protocol.AuthCodeFatal, "凭证已失效，请重新登录", "access_token_revoked", failure)
		return
	}
	if err := security.EnsureUserActive(claims.UserID); err != nil {
		if errors.Is(err, security.ErrUserDisabled) || errors.Is(err, security.ErrUserNotFound) {
			sendAuthFailure(conn, pkt.Seq, protocol.AuthCodeFatal, "用户已被禁用", "user_inactive: "+err.Error(), failure)
			return
		}
		// 存储层故障。账号本身没问题，不能报成"被禁用"——那会让客户端清掉会话。
		logger.L.Warnf("auth user status check failed user=%d err=%v", claims.UserID, err)
		sendAuthRetryable(conn, pkt.Seq)
		return
	}
	if security.IsLoginSessionRevoked(claims.UserID, claims.SessionID) {
		sendAuthFailure(conn, pkt.Seq, protocol.AuthCodeFatal, "凭证已失效，请重新登录", "login_session_revoked", failure)
		return
	}

	if deviceID == "" || platform == "" {
		// 缺设备身份：刷新 token 修不好（刷新接口不校验设备），用独立的码让客户端回登录页。
		sendAuthFailure(conn, pkt.Seq, protocol.AuthCodeDeviceSessionMismatch, "用户身份不匹配", "device_identity_missing", failure)
		return
	}

	sid := failure.sid
	if sid == "" {
		sendAuthFailure(conn, pkt.Seq, protocol.AuthCodeFatal, "凭证已失效，请重新登录", "session_id_missing", failure)
		return
	}
	if err := service.EnsureLoginDeviceSessionReady(claims.UserID, sid, deviceID, platform); err != nil {
		code, msg, ok := loginDeviceSessionFailure(err)
		if !ok {
			// 剩下的都是存储层故障。旧实现在这里兜底成"鉴权失败"，客户端无从分辨，
			// 数据库抖一下就会把在线用户当成凭证失效处理。
			logger.L.Warnf("login device session check failed user=%d sid=%s device=%s err=%v", claims.UserID, sid, deviceID, err)
			sendAuthRetryable(conn, pkt.Seq)
			return
		}
		sendAuthFailure(conn, pkt.Seq, code, msg, "login_device_session: "+err.Error(), failure)
		return
	}
	if err := service.TouchLoginDeviceSession(claims.UserID, sid); err != nil {
		logger.L.Warnf("touch login device session failed user=%d sid=%s err=%v", claims.UserID, sid, err)
	}

	activeSync, capabilities := negotiateSyncProtocol(payload.Capabilities)
	if selectable, ok := conn.(interface{ SetSyncMode(string) bool }); ok && !selectable.SetSyncMode(activeSync) {
		sendAuthFailure(conn, pkt.Seq, protocol.AuthCodeFatal, "同步协议协商失败", "sync_mode_rejected: "+activeSync, failure)
		return
	}
	conn.SetAuth(claims.UserID, sid, deviceID, platform)
	hub.Register(conn)

	latestInboxSeq := loadLatestInboxSeq(claims.UserID)
	conn.SendPayload(protocol.CmdAuthAck, pkt.Seq, protocol.AuthAckPayload{
		Code:           0,
		UserID:         claims.UserID,
		LatestInboxSeq: latestInboxSeq,
		Msg:            "鉴权成功",
		Capabilities:   capabilities,
		ActiveSync:     activeSync,
	})
	PushStoredAgentStates(conn)
	PushStoredAgentDeliveryStatuses(conn)
	go func(userID int64) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := customercoach.TriggerOnUserOpen(ctx, userID, "ws_auth"); err != nil {
			logger.L.Warnf("customer coach trigger failed user=%d source=ws_auth err=%v", userID, err)
		}
	}(claims.UserID)
}

func negotiateSyncProtocol(clientCapabilities []string) (string, []string) {
	if !syncstream.Enabled() {
		return "v1", nil
	}
	serverCapabilities := []string{"sync_v2"}
	for _, capability := range clientCapabilities {
		if strings.TrimSpace(capability) == "sync_v2" {
			return "v2", serverCapabilities
		}
	}
	return "v1", serverCapabilities
}

// loginDeviceSessionFailure 把设备会话校验的终态错误映射成 auth_ack 的 code 和文案。
// ok=false 表示不是终态错误（存储层故障），调用方应回可重试码。
//
// 会话绑定的设备和上报的不一致、或缺设备身份，刷新 token 都修不好（RefreshToken 不校验
// 设备），所以单独用 AuthCodeDeviceSessionMismatch，客户端据此直接回登录页，
// 不再走「刷新 → 重连 → 再失败」的死循环。
func loginDeviceSessionFailure(err error) (code int, msg string, ok bool) {
	switch {
	case errors.Is(err, service.ErrLoginDeviceSessionNotFound):
		return protocol.AuthCodeFatal, "凭证已失效，请重新登录", true
	case errors.Is(err, service.ErrLoginDeviceSessionMismatch),
		errors.Is(err, service.ErrLoginDeviceSessionIDRequired),
		errors.Is(err, service.ErrLoginDeviceSessionDeviceIDMiss),
		errors.Is(err, service.ErrLoginDeviceSessionPlatformMiss):
		return protocol.AuthCodeDeviceSessionMismatch, "用户身份不匹配", true
	}
	return 0, "", false
}

// authFailureContext 是鉴权失败日志里的身份字段。绝不放 token。
type authFailureContext struct {
	userID   int64
	sid      string
	deviceID string
	platform string
}

// sendAuthFailure 终态失败：凭证或账号本身的问题，重连不可能自愈。
// 每次都打一条 warn，线上排查「一直连接中」这类问题时能看到是哪一步、为什么被拒。
func sendAuthFailure(conn ConnInterface, seq int64, code int, msg, reason string, failure authFailureContext) {
	logger.L.Warnf(
		"ws auth rejected code=%d reason=%s user=%d sid=%s device=%s platform=%s",
		code, reason, failure.userID, failure.sid, failure.deviceID, failure.platform,
	)
	conn.SendPayload(protocol.CmdAuthAck, seq, protocol.AuthAckPayload{
		Code: code,
		Msg:  msg,
	})
}

// sendAuthRetryable 服务端自己暂时不可用，凭证没问题。客户端保留会话继续重连。
func sendAuthRetryable(conn ConnInterface, seq int64) {
	conn.SendPayload(protocol.CmdAuthAck, seq, protocol.AuthAckPayload{
		Code: protocol.AuthCodeRetryable,
		Msg:  "服务暂时不可用，请稍后重试",
	})
}

func loadLatestInboxSeq(userID int64) int64 {
	if userID <= 0 || store.DB == nil {
		return 0
	}

	var latestSeq int64
	if err := store.DB.Model(&model.UserInbox{}).
		Select("COALESCE(MAX(inbox_seq), 0)").
		Where("user_id = ?", userID).
		Scan(&latestSeq).Error; err != nil {
		logger.L.Warnf("load latest inbox seq failed user=%d err=%v", userID, err)
		return 0
	}
	if latestSeq < 0 {
		return 0
	}
	return latestSeq
}
