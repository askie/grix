package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/askie/grix/backend/internal/agentreceive"
	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/logger"
	"github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/ws/protocol"
	"github.com/redis/go-redis/v9"
)

// ErrWidgetSiteAgentInvalid 表示站点指定的 agent 不存在、不可用、无权使用或类型不符。
var ErrWidgetSiteAgentInvalid = errors.New("widget site agent invalid")

// widgetSiteAgentOff 是 text_agent_id / voice_agent_id 的保留值：站点明确不设置该 agent，
// 也不继承账号默认。文字不设置时由 owner 人工接待，语音不设置时关闭语音客服。
const widgetSiteAgentOff int64 = 0

// resolveWidgetSiteAgentUpdate 计算站点 agent 字段的新值：未携带保留原值，null/空串跟随账号默认，"0" 不设置。
// 值未变化时不重新校验，避免已失效的 agent 挡住站点其他字段的编辑。
func resolveWidgetSiteAgentUpdate(
	ownerID int64,
	current *int64,
	update OptionalStringUpdate,
	validate func(userID, agentID int64) error,
) (*int64, error) {
	if !update.Set {
		return current, nil
	}
	if update.Value != nil && strings.TrimSpace(*update.Value) == "0" {
		off := widgetSiteAgentOff
		return &off, nil
	}
	next, err := parseAutoDelegateAgentID(update.Value)
	if err != nil {
		return nil, ErrWidgetSiteAgentInvalid
	}
	if next == nil || (current != nil && *current == *next) {
		return next, nil
	}
	if err := validate(ownerID, *next); err != nil {
		if isAgentSelectionError(err) {
			return nil, ErrWidgetSiteAgentInvalid
		}
		return nil, err
	}
	return next, nil
}

func isAgentSelectionError(err error) bool {
	return errors.Is(err, ErrUserSettingsAutoAgentNotFound) ||
		errors.Is(err, ErrUserSettingsAutoAgentUnavailable) ||
		errors.Is(err, ErrUserSettingsAutoAgentNotOwned) ||
		errors.Is(err, ErrUserSettingsVoiceAgentNotVoice)
}

// validateWidgetSiteTextAgent 在账号级托管校验之上排除语音大模型。
func validateWidgetSiteTextAgent(userID, agentID int64) error {
	if err := validateAutoDelegateAgent(userID, agentID); err != nil {
		return err
	}
	var agent model.Agent
	if err := store.DB.Select("id", "provider_type").First(&agent, agentID).Error; err != nil {
		return err
	}
	if agent.ProviderType == model.AgentProviderVoice {
		return ErrWidgetSiteAgentInvalid
	}
	return nil
}

// ensureWidgetSiteAutoDelegate 为访客会话登记文字托管：站点指定优先，未指定跟随账号默认。
// 站点明确不设置时不登记，并撤下此前自动登记的 agent，由 owner 人工接待；指定的 agent 失效时不回退账号默认，避免访客被不相干的 agent 接待。
// owner 在该会话手动停止过托管（切换为人工）时也不登记，否则访客刷新页面或续期令牌就会切回 agent。
func ensureWidgetSiteAutoDelegate(site *model.WidgetSite, sessionID string, visitorID int64) {
	if ownerStoppedDelegate(sessionID, site.OwnerUserID) {
		return
	}
	if site.TextAgentID == nil {
		ensureAutoDelegateForSessionMember(sessionID, visitorID, site.OwnerUserID)
		return
	}
	if *site.TextAgentID == widgetSiteAgentOff {
		stopWidgetAutoDelegates(site.OwnerUserID, []model.WidgetSession{{SessionID: sessionID, VisitorID: visitorID}})
		return
	}
	if err := validateWidgetSiteTextAgent(site.OwnerUserID, *site.TextAgentID); err != nil {
		logger.L.Warnf("skip widget site text agent site=%d session=%s agent=%d: %v",
			site.ID, sessionID, *site.TextAgentID, err)
		return
	}
	startAutoDelegateIfAbsent(sessionID, site.OwnerUserID, *site.TextAgentID)
}

// handOverWidgetSiteToOwner 站点改为不设置文字 agent 后，把已有访客会话一并交还 owner 人工接待。
func handOverWidgetSiteToOwner(site *model.WidgetSite) {
	var sessions []model.WidgetSession
	if err := store.DB.Select("session_id", "visitor_id").
		Where("site_id = ? AND status = ?", site.ID, model.WidgetSessionStatusActive).
		Find(&sessions).Error; err != nil {
		logger.L.Warnf("load widget sessions for owner handover failed site=%d: %v", site.ID, err)
		return
	}
	stopWidgetAutoDelegates(site.OwnerUserID, sessions)
}

// stopWidgetAutoDelegates 停止访客会话里自动登记的文字托管，并通知 owner 与访客。
// owner 手动开启或改选过的托管是会话级选择，优先于站点设置，不停止。
func stopWidgetAutoDelegates(ownerID int64, sessions []model.WidgetSession) {
	if store.RDB == nil {
		return
	}
	ctx := context.Background()
	const batchSize = 500
	for start := 0; start < len(sessions); start += batchSize {
		batch := sessions[start:min(start+batchSize, len(sessions))]
		pipe := store.RDB.Pipeline()
		bound := make([]*redis.StringCmd, len(batch))
		for i, session := range batch {
			bound[i] = pipe.HGet(ctx, fmt.Sprintf("im:delegate:%s:%d", session.SessionID, ownerID), "agent_id")
		}
		if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
			logger.L.Warnf("load widget delegates failed owner=%d: %v", ownerID, err)
			return
		}
		for i, session := range batch {
			agentID, err := bound[i].Int64()
			if err != nil || agentID <= 0 || lastDelegateAction(session.SessionID, ownerID) != "auto_start" {
				continue
			}
			stopWidgetAutoDelegate(ctx, ownerID, session, agentID)
		}
	}
}

func stopWidgetAutoDelegate(ctx context.Context, ownerID int64, session model.WidgetSession, agentID int64) {
	// 先取消进行中的回复，与 owner 手动停止一致
	publishDelegateStopSignal(session.SessionID, ownerID)
	if err := store.RDB.Del(ctx,
		fmt.Sprintf("im:delegate:%s:%d", session.SessionID, ownerID),
		fmt.Sprintf("im:delegate:streak:%s:%d", session.SessionID, ownerID),
	).Err(); err != nil {
		logger.L.Warnf("stop widget auto delegate failed session=%s owner=%d: %v", session.SessionID, ownerID, err)
		return
	}
	_ = agentreceive.ClearBuffer(ctx, session.SessionID, 1, ownerID)
	// 记为 auto_stop 而非 stop：站点以后重新选 agent 时仍可自动接待
	if err := store.DB.Create(&model.DelegationLog{
		SessionID: session.SessionID, UserID: ownerID, AgentID: agentID, Action: "auto_stop",
	}).Error; err != nil {
		logger.L.Warnf("create auto delegate stop log failed session=%s owner=%d: %v", session.SessionID, ownerID, err)
	}
	pushRealtimeEvent(ownerID, protocol.CmdDelegateAck, protocol.DelegateAckPayload{
		SessionID: session.SessionID, AgentID: agentID, Active: false,
	})
	pushRealtimeEvent(session.VisitorID, protocol.CmdWidgetReceptionChanged, protocol.WidgetReceptionChangedPayload{
		SessionID: session.SessionID, AIReception: false,
	})
}

func publishDelegateStopSignal(sessionID string, ownerID int64) {
	if store.JS == nil {
		return
	}
	data, _ := json.Marshal(map[string]any{
		"cmd":        "delegate_stop",
		"session_id": sessionID,
		"owner_id":   ownerID,
		"user_id":    ownerID,
	})
	if _, err := store.JS.Publish(fmt.Sprintf("ai.request.%s", sessionID), data); err != nil {
		logger.L.Warnf("publish delegate stop signal failed session=%s owner=%d: %v", sessionID, ownerID, err)
	}
}

// ownerStoppedDelegate 判断 owner 对该会话的最近一次托管操作是否为停止。
func ownerStoppedDelegate(sessionID string, ownerID int64) bool {
	return lastDelegateAction(sessionID, ownerID) == "stop"
}

// lastDelegateAction 返回该会话最近一次文字托管操作：手动为 start/update/stop，自动为 auto_start/auto_stop。
func lastDelegateAction(sessionID string, ownerID int64) string {
	var logs []model.DelegationLog
	if err := store.DB.Select("action").
		Where("session_id = ? AND user_id = ?", sessionID, ownerID).
		Order("created_at DESC, id DESC").
		Limit(1).
		Find(&logs).Error; err != nil {
		logger.L.Warnf("load last delegation action failed session=%s user=%d: %v", sessionID, ownerID, err)
		return ""
	}
	if len(logs) == 0 {
		return ""
	}
	return logs[0].Action
}

// WidgetTextAgentID 返回访客会话当前接待文字的 agent；0 为人工接待。
func WidgetTextAgentID(ownerID int64, sessionID string) int64 {
	if store.RDB == nil {
		return 0
	}
	agentID, err := store.RDB.HGet(context.Background(), fmt.Sprintf("im:delegate:%s:%d", sessionID, ownerID), "agent_id").Int64()
	if err != nil || agentID < 0 {
		return 0
	}
	return agentID
}

// WidgetAgentProfiles 返回接待过该访客会话的 agent 的公开资料，供访客页面给历史回复标注来源。
func WidgetAgentProfiles(ownerID int64, sessionID string, currentAgentID int64) []protocol.WidgetAgentProfile {
	var ids []int64
	if err := store.DB.Model(&model.DelegationLog{}).
		Where("session_id = ? AND user_id = ? AND agent_id > 0", sessionID, ownerID).
		Distinct().Pluck("agent_id", &ids).Error; err != nil {
		logger.L.Warnf("load widget session agents failed session=%s: %v", sessionID, err)
	}
	if currentAgentID > 0 {
		ids = append(ids, currentAgentID)
	}
	if len(ids) == 0 {
		return nil
	}
	var agents []model.Agent
	if err := store.DB.Select("id", "agent_name", "avatar_url").Where("id IN ?", ids).Order("id").Find(&agents).Error; err != nil {
		logger.L.Warnf("load widget agent profiles failed session=%s: %v", sessionID, err)
		return nil
	}
	profiles := make([]protocol.WidgetAgentProfile, 0, len(agents))
	for _, agent := range agents {
		profiles = append(profiles, protocol.WidgetAgentProfile{ID: agent.ID, Name: agent.AgentName, AvatarURL: agent.AvatarURL})
	}
	return profiles
}

// VoiceDelegateKey 是会话级语音托管的 redis key（与文字 im:delegate 解耦）。
func VoiceDelegateKey(sessionID string, userID int64) string {
	return fmt.Sprintf("im:voice_delegate:%s:%d", sessionID, userID)
}

// ResolveSessionVoiceAgentID 解析 userID 在该会话的语音托管 agent，优先级：
// 会话级手动指定 > 访客会话所属站点指定 > 账号级默认。
// 站点明确不设置语音、或指定的 agent 已失效时返回 false，不回退账号默认。
func ResolveSessionVoiceAgentID(userID int64, sessionID string) (int64, bool) {
	sessionID = strings.TrimSpace(sessionID)
	if store.RDB != nil && sessionID != "" {
		if v, err := store.RDB.HGet(context.Background(), VoiceDelegateKey(sessionID, userID), "agent_id").Int64(); err == nil && v > 0 {
			return v, true
		}
	}
	if store.DB != nil && sessionID != "" {
		var sites []model.WidgetSite
		if err := store.DB.Table("widget_sites AS s").
			Select("s.id", "s.voice_agent_id").
			Joins("JOIN widget_sessions AS ws ON ws.site_id = s.id").
			Where("ws.session_id = ? AND ws.owner_user_id = ?", sessionID, userID).
			Limit(1).
			Find(&sites).Error; err != nil {
			logger.L.Warnf("load widget site voice agent failed session=%s user=%d: %v", sessionID, userID, err)
			return 0, false
		}
		if len(sites) > 0 && sites[0].VoiceAgentID != nil {
			agentID := *sites[0].VoiceAgentID
			if agentID == widgetSiteAgentOff {
				return 0, false
			}
			if err := validateVoiceAutoDelegateAgent(userID, agentID); err != nil {
				logger.L.Warnf("widget site voice agent unavailable site=%d session=%s agent=%d: %v",
					sites[0].ID, sessionID, agentID, err)
				return 0, false
			}
			return agentID, true
		}
	}
	return LoadUserVoiceAutoDelegateAgentID(userID)
}
