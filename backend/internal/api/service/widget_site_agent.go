package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/logger"
	"github.com/askie/grix/backend/internal/store"
)

// ErrWidgetSiteAgentInvalid 表示站点指定的 agent 不存在、不可用、无权使用或类型不符。
var ErrWidgetSiteAgentInvalid = errors.New("widget site agent invalid")

// ErrWidgetSiteTextAgentRequired 表示站点既没指定文字 agent，账号也没有可用的默认文字 agent。
var ErrWidgetSiteTextAgentRequired = errors.New("widget site text agent required")

// widgetSiteVoiceOff 是 voice_agent_id 的保留值：站点明确不设置语音客服，也不继承账号默认。
const widgetSiteVoiceOff int64 = 0

// resolveWidgetSiteTextAgent 计算站点文字 agent 的新值。文字接待不允许落空：
// 选择跟随账号默认时，账号必须已有可用的默认文字 agent。
func resolveWidgetSiteTextAgent(ownerID int64, current *int64, update OptionalStringUpdate) (*int64, error) {
	next, err := resolveWidgetSiteAgentUpdate(ownerID, current, update, validateWidgetSiteTextAgent)
	if err != nil || !update.Set || next != nil {
		return next, err
	}
	defaultID, ok, err := loadUserAutoDelegateAgentID(ownerID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrWidgetSiteTextAgentRequired
	}
	if err := validateAutoDelegateAgent(ownerID, defaultID); err != nil {
		if isAgentSelectionError(err) {
			return nil, ErrWidgetSiteTextAgentRequired
		}
		return nil, err
	}
	return nil, nil
}

// resolveWidgetSiteVoiceAgent 计算站点语音 agent 的新值："0" 不设置，空串跟随账号默认。
func resolveWidgetSiteVoiceAgent(ownerID int64, current *int64, update OptionalStringUpdate) (*int64, error) {
	if update.Set && update.Value != nil && strings.TrimSpace(*update.Value) == "0" {
		off := widgetSiteVoiceOff
		return &off, nil
	}
	return resolveWidgetSiteAgentUpdate(ownerID, current, update, validateVoiceAutoDelegateAgent)
}

// resolveWidgetSiteAgentUpdate 计算站点 agent 字段的新值：未携带保留原值，null/空串清空。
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
// 站点指定的 agent 失效时不回退账号默认，避免访客被不相干的 agent 接待。
func ensureWidgetSiteAutoDelegate(site *model.WidgetSite, sessionID string, visitorID int64) {
	if site.TextAgentID == nil {
		ensureAutoDelegateForSessionMember(sessionID, visitorID, site.OwnerUserID)
		return
	}
	if err := validateWidgetSiteTextAgent(site.OwnerUserID, *site.TextAgentID); err != nil {
		logger.L.Warnf("skip widget site text agent site=%d session=%s agent=%d: %v",
			site.ID, sessionID, *site.TextAgentID, err)
		return
	}
	startAutoDelegateIfAbsent(sessionID, site.OwnerUserID, *site.TextAgentID)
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
			if agentID == widgetSiteVoiceOff {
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
