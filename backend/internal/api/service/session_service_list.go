package service

import (
	"errors"
	"strings"
	"time"

	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/logger"
	"github.com/askie/grix/backend/internal/store"
	"gorm.io/gorm"
)

const syncBootstrapPageLimit = 200

func SessionList(userID int64, limit, offset int) (*SessionListResp, error) {
	return sessionList(userID, limit, offset, false)
}

func SessionListWithSyncHead(userID int64, limit, offset int) (*SessionListResp, error) {
	return sessionList(userID, limit, offset, true)
}

// SessionBootstrapPage enumerates one user's memberships by the immutable,
// sequence-backed bootstrap_id rather than the mutable pin/activity order used
// by SessionList. New memberships only append after an existing keyset cursor.
func SessionBootstrapPage(
	userID int64,
	limit int,
	afterBootstrapID int64,
	fixedHeadCursor *int64,
) (*SessionListResp, error) {
	if limit <= 0 || limit > syncBootstrapPageLimit {
		limit = syncBootstrapPageLimit
	}
	cursor := time.Now().Unix()

	var headCursor int64
	firstPage := fixedHeadCursor == nil && afterBootstrapID == 0
	if fixedHeadCursor != nil {
		headCursor = *fixedHeadCursor
	} else {
		var syncHead model.UserSyncHead
		if err := store.DB.Where("user_id = ?", userID).First(&syncHead).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		headCursor = syncHead.HeadCursor
	}

	query := sessionMemberListQuery(userID).Order("bootstrap_id ASC")
	if afterBootstrapID > 0 {
		query = query.Where("bootstrap_id > ?", afterBootstrapID)
	}
	var members []model.SessionMember
	if err := query.Limit(limit + 1).Find(&members).Error; err != nil {
		return nil, err
	}

	hasMore := len(members) > limit
	if hasMore {
		members = members[:limit]
	}
	list, err := buildSessionItems(userID, members)
	if err != nil {
		return nil, err
	}
	if firstPage {
		if err := bootstrapRecentMessagesAttacher(userID, list); err != nil {
			logger.L.Warnf("attach bootstrap recent messages failed user=%d sessions=%d err=%v", userID, len(list), err)
		}
	}

	var nextCursor int64
	if hasMore && len(members) > 0 {
		nextCursor = members[len(members)-1].BootstrapID
	}
	return &SessionListResp{
		HasMore:         hasMore,
		List:            list,
		Cursor:          cursor,
		SyncHeadCursor:  headCursor,
		BootstrapCursor: nextCursor,
	}, nil
}

func sessionList(userID int64, limit, offset int, includeSyncHead bool) (*SessionListResp, error) {
	if limit <= 0 {
		limit = 50
	} else if limit > 10000 {
		limit = 10000
	}
	if offset < 0 {
		offset = 0
	}
	cursor := time.Now().Unix()
	// Read the v2 head from the primary before the snapshot query. Mutations
	// committed after this point are replayed from SyncHeadCursor; mutations
	// already published are visible to the following READ COMMITTED query.
	var syncHead model.UserSyncHead
	if includeSyncHead {
		if err := store.DB.Where("user_id = ?", userID).First(&syncHead).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	var members []model.SessionMember
	err := applySessionListOrder(sessionMemberListQuery(userID)).
		Limit(limit + 1).Offset(offset).
		Find(&members).Error
	if err != nil {
		return nil, err
	}

	hasMore := len(members) > limit
	if hasMore {
		members = members[:limit]
	}

	list, err := buildSessionItems(userID, members)
	if err != nil {
		return nil, err
	}
	if includeSyncHead {
		// recent_messages 是 best-effort 附加：端侧 _applySyncV2BootstrapRecentMessages
		// 自行 try/catch 吞错。附加查询的临时故障不应把整个 bootstrap 打成 5xx
		// （端侧会断开重连循环），降级为 warn 日志、返回无 recent_messages 的列表。
		if err := bootstrapRecentMessagesAttacher(userID, list); err != nil {
			logger.L.Warnf("attach bootstrap recent messages failed user=%d sessions=%d err=%v", userID, len(list), err)
		}
	}

	return &SessionListResp{HasMore: hasMore, List: list, Cursor: cursor, SyncHeadCursor: syncHead.HeadCursor}, nil
}

func SessionSync(userID int64, since int64, limit int) (*SessionSyncResp, error) {
	cursor := time.Now().Unix()

	// since 为秒级游标，last_active_at 与 deleted_at 用 ">" 比较时，同一秒内发生的
	// 多条变更可能被跨调用漏掉。回退 1 秒做重叠拉取兜住同秒边界；客户端按 session_id
	// 幂等 upsert，重复返回的会话无副作用。
	effectiveSince := since
	if effectiveSince > 0 {
		effectiveSince--
	}
	sinceTime := time.Unix(effectiveSince, 0)

	var members []model.SessionMember
	err := applySessionListOrder(sessionMemberListQuery(userID).Where(
		"last_active_at > ?",
		sinceTime,
	)).
		Limit(limit + 1).
		Find(&members).Error
	if err != nil {
		return nil, err
	}

	hasMore := len(members) > limit
	if hasMore {
		members = members[:limit]
	}

	list, err := buildSessionItems(userID, members)
	if err != nil {
		return nil, err
	}

	deletedSessionIDs, err := loadDeletedSessionIDs(userID, sinceTime)
	if err != nil {
		return nil, err
	}

	return &SessionSyncResp{
		HasMore:           hasMore,
		List:              list,
		DeletedSessionIDs: deletedSessionIDs,
		Cursor:            cursor,
	}, nil
}

// SessionListAll 返回 owner 的所有会话，可按 sessionType 过滤（0 = 不过滤，1 = 私聊，2 = 群聊）。
func SessionListAll(userID int64, limit, offset int, sessionType int16) (*SessionSearchResp, error) {
	if limit <= 0 {
		limit = sessionSearchDefaultLimit
	}
	if offset < 0 {
		offset = 0
	}

	// session_type / 可见性必须下推到 SQL：buildSessionItems 会丢弃已删除会话和
	// 被禁言的群，若先 Limit/Offset 再在内存过滤，每页会不足 limit 条，offset 也会
	// 和过滤后的结果错位。
	query := applyStableSessionListOrder(sessionMemberListQuery(userID)).
		Where("sessions.is_deleted = false AND (sessions.session_type <> ? OR sessions.moderation_status = ?)",
			model.SessionTypeGroup, model.SessionModerationStatusActive)
	if sessionType != 0 {
		query = query.Where("sessions.session_type = ?", sessionType)
	}

	var members []model.SessionMember
	if err := query.
		Limit(limit + 1).Offset(offset).
		Find(&members).Error; err != nil {
		return nil, err
	}

	hasMore := len(members) > limit
	if hasMore {
		members = members[:limit]
	}

	items, err := buildSessionItems(userID, members)
	if err != nil {
		return nil, err
	}

	allItems := make([]SessionSearchItem, 0, len(items))
	for _, item := range items {
		if sessionType != 0 && item.SessionType != sessionType {
			continue
		}
		allItems = append(allItems, SessionSearchItem{
			SessionID:   item.SessionID,
			Title:       item.Title,
			SessionType: item.SessionType,
		})
	}

	var nextOffset int
	if hasMore {
		nextOffset = offset + len(allItems)
	}
	return &SessionSearchResp{HasMore: hasMore, List: allItems, NextOffset: nextOffset}, nil
}

// SessionSearch 按关键词搜索会话，可按 sessionType 过滤（0 = 不过滤，1 = 私聊，2 = 群聊）。
func SessionSearch(userID int64, keyword string, limit, offset int, sessionType int16) (*SessionSearchResp, error) {
	searchKeyword := buildSessionSearchKeyword(keyword)
	if searchKeyword.lowered == "" {
		return &SessionSearchResp{List: []SessionSearchItem{}}, nil
	}

	var members []model.SessionMember
	if err := applyStableSessionListOrder(sessionMemberListQuery(userID)).
		Find(&members).Error; err != nil {
		return nil, err
	}

	items, err := buildSessionItems(userID, members)
	if err != nil {
		return nil, err
	}

	matched := make([]SessionSearchItem, 0, len(items))
	for _, item := range items {
		if sessionType != 0 && item.SessionType != sessionType {
			continue
		}
		if !sessionSearchMatchesKeyword(item.SessionID, item.Title, searchKeyword) {
			continue
		}
		matched = append(matched, SessionSearchItem{
			SessionID:   item.SessionID,
			Title:       item.Title,
			SessionType: item.SessionType,
		})
	}

	return buildSessionSearchResp(rankSessionSearchItems(matched, searchKeyword), limit, offset), nil
}

// SessionSearchByID 按 session_id 精确查找，可按 sessionType 过滤（0 = 不过滤，1 = 私聊，2 = 群聊）。
func SessionSearchByID(userID int64, sessionID string, limit, offset int, sessionType int16) (*SessionSearchResp, error) {
	normalizedSessionID := strings.TrimSpace(sessionID)
	if normalizedSessionID == "" {
		return &SessionSearchResp{List: []SessionSearchItem{}}, nil
	}

	var members []model.SessionMember
	if err := applyStableSessionListOrder(sessionMemberListQuery(userID).Where("session_members.session_id = ?", normalizedSessionID)).
		Find(&members).Error; err != nil {
		return nil, err
	}

	items, err := buildSessionItems(userID, members)
	if err != nil {
		return nil, err
	}

	matched := make([]SessionSearchItem, 0, len(items))
	for _, item := range items {
		if sessionType != 0 && item.SessionType != sessionType {
			continue
		}
		matched = append(matched, SessionSearchItem{
			SessionID:   item.SessionID,
			Title:       item.Title,
			SessionType: item.SessionType,
		})
	}

	return buildSessionSearchResp(matched, limit, offset), nil
}

// SessionSearchByPeer 按对方账户精确定位当前用户与 peer 的私聊会话（走 direct_key，不依赖标题）。
// 没有会话时返回空列表；不会自动创建会话。
func SessionSearchByPeer(userID, peerID int64) (*SessionSearchResp, error) {
	if userID <= 0 || peerID <= 0 || userID == peerID {
		return &SessionSearchResp{List: []SessionSearchItem{}}, nil
	}
	directKey := buildDirectKey(userID, peerID, 1)

	var sessionIDs []string
	if err := store.DB.Model(&model.Session{}).
		Where("direct_key = ? AND session_type = 1 AND is_deleted = false", directKey).
		Order("updated_at DESC").
		Pluck("session_id", &sessionIDs).Error; err != nil {
		return nil, err
	}
	if len(sessionIDs) == 0 {
		return &SessionSearchResp{List: []SessionSearchItem{}}, nil
	}

	var members []model.SessionMember
	if err := applySessionListOrder(sessionMemberListQuery(userID).Where("session_id IN ?", sessionIDs)).
		Find(&members).Error; err != nil {
		return nil, err
	}
	items, err := buildSessionItems(userID, members)
	if err != nil {
		return nil, err
	}
	matched := make([]SessionSearchItem, 0, len(items))
	for _, item := range items {
		matched = append(matched, SessionSearchItem{
			SessionID:   item.SessionID,
			Title:       item.Title,
			SessionType: item.SessionType,
		})
	}
	return buildSessionSearchResp(matched, len(matched), 0), nil
}

func buildSessionSearchResp(items []SessionSearchItem, limit, offset int) *SessionSearchResp {
	if limit <= 0 {
		limit = sessionSearchDefaultLimit
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= len(items) {
		return &SessionSearchResp{List: []SessionSearchItem{}}
	}

	end := offset + limit
	hasMore := end < len(items)
	if end > len(items) {
		end = len(items)
	}
	resp := &SessionSearchResp{HasMore: hasMore, List: items[offset:end]}
	if hasMore {
		resp.NextOffset = end
	}
	return resp
}

func sessionMemberListQuery(userID int64) *gorm.DB {
	return store.DB.Where("member_id = ? AND member_type = 1", userID)
}

// applyStableSessionListOrder 用于 agent 的会话检索（SessionListAll / SessionSearch /
// SessionSearchByID）。agent 翻页期间会话还会继续收消息，ws/agentmsg 分支会更新
// session_members.last_active_at，置顶状态也可能变化；若按活跃度或置顶排序，行位置会
// 在两次请求之间移动，后面的 offset 整体错位，导致下一页重复上一页的内容。
// 这里改用不随消息变化的键：sessions.created_at（创建后不再修改）+ session_id（唯一）。
// App 端会话列表仍走 applySessionListOrder，行为保持不变。
func applyStableSessionListOrder(query *gorm.DB) *gorm.DB {
	return query.
		Joins("JOIN sessions ON sessions.session_id = session_members.session_id").
		Order("sessions.created_at DESC").
		Order("session_members.session_id ASC")
}

func applySessionListOrder(query *gorm.DB) *gorm.DB {
	return query.
		Order("is_pinned DESC").
		Order("CASE WHEN pinned_at IS NULL THEN 1 ELSE 0 END ASC").
		Order("pinned_at DESC").
		Order("last_active_at DESC").
		// session_id 是成员范围内的唯一键，保证并列时排序稳定，分页不重复/不漏行。
		Order("session_id ASC")
}
