package agentapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/askie/grix/backend/internal/pkg/logger"
	"github.com/askie/grix/backend/internal/store"
	"github.com/redis/go-redis/v9"
)

// 队列快照镜像：事件队列的唯一权威在 agent 连接器侧（谁在跑、谁在排队），
// 连接器每次队列变化都会上报 queue_snapshot。服务端把最近一次快照按
// owner+session+agent 存成 Redis 只读镜像（跨节点可读），停止按钮与工具栏
// "当前任务"解析优先从镜像取 running 事件，避免服务端自记的
// "最新注册 run 指针"（runBySX）与真实队列脱节导致停错目标。
//
// 群聊里多个 Agent 共用一个 session：镜像与 idle 标记必须按 agent 隔离，
// 否则一个 Agent 的空快照会把整个会话标成 idle、覆盖另一个 Agent 的镜像。

const queueSnapshotMirrorTTL = 48 * time.Hour

// queueIdleTTL marks "this agent's event queue was authoritatively drained".
// While set, stale in-memory/durable run projections and composing ticks for
// that agent are ignored so server-side controls cannot outlive an empty task queue.
const queueIdleTTL = 48 * time.Hour

type queueSnapshotMirror struct {
	AgentID   int64                     `json:"agent_id"`
	Running   []string                  `json:"running"`
	Queued    []string                  `json:"queued"`
	Items     []queueSnapshotMirrorItem `json:"items,omitempty"`
	UpdatedAt int64                     `json:"updated_at"`
}

type queueSnapshotMirrorItem struct {
	ExecutionRole         string `json:"execution_role,omitempty"`
	ExecutionOwnerEventID string `json:"execution_owner_event_id,omitempty"`
	EventID               string `json:"event_id"`
	State                 string `json:"state"`
	Position              int    `json:"position"`
	ContentPreview        string `json:"content_preview"`
	ContentSHA256         string `json:"content_sha256,omitempty"`
	Held                  bool   `json:"held"`
	HeldReason            string `json:"held_reason"`
}

func queueIdleKey(ownerID int64, sessionID string, agentID int64) string {
	sessionID = strings.TrimSpace(sessionID)
	if agentID > 0 {
		return fmt.Sprintf("im:agent_api:queue_idle:%d:%s:%d", ownerID, sessionID, agentID)
	}
	return queueIdleKeyLegacy(ownerID, sessionID)
}

func queueIdleKeyLegacy(ownerID int64, sessionID string) string {
	return fmt.Sprintf("im:agent_api:queue_idle:%d:%s", ownerID, strings.TrimSpace(sessionID))
}

// IsAgentQueueIdle reports whether the latest authoritative queue_snapshot
// for this owner+session+agent was empty. Agents that never emit queue_snapshot
// never set this flag, so their run and composing paths are unchanged.
//
// Does not fall back to the legacy session-only idle key: that key may have been
// set by a different agent in a group chat and would falsely idle this agent.
func IsAgentQueueIdle(ctx context.Context, ownerID int64, sessionID string, agentID int64) bool {
	if store.RDB == nil || ownerID <= 0 || agentID <= 0 {
		return false
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	n, err := store.RDB.Exists(ctx, queueIdleKey(ownerID, sessionID, agentID)).Result()
	return err == nil && n > 0
}

func markSessionQueueIdle(ctx context.Context, ownerID int64, sessionID string, agentID int64) {
	if store.RDB == nil || ownerID <= 0 || agentID <= 0 {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := store.RDB.Set(ctx, queueIdleKey(ownerID, sessionID, agentID), "1", queueIdleTTL).Err(); err != nil {
		logger.L.Warnf("queue idle mark failed owner=%d session=%s agent=%d err=%v", ownerID, sessionID, agentID, err)
	}
	// Heal legacy session-scoped idle so it cannot keep idling other agents.
	if err := store.RDB.Del(ctx, queueIdleKeyLegacy(ownerID, sessionID)).Err(); err != nil {
		logger.L.Warnf("queue idle legacy clear failed owner=%d session=%s err=%v", ownerID, sessionID, err)
	}
}

func clearSessionQueueIdle(ctx context.Context, ownerID int64, sessionID string, agentID int64) {
	if store.RDB == nil || ownerID <= 0 {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	keys := make([]string, 0, 2)
	if agentID > 0 {
		keys = append(keys, queueIdleKey(ownerID, sessionID, agentID))
	}
	keys = append(keys, queueIdleKeyLegacy(ownerID, sessionID))
	if err := store.RDB.Del(ctx, keys...).Err(); err != nil {
		logger.L.Warnf("queue idle clear failed owner=%d session=%s agent=%d err=%v", ownerID, sessionID, agentID, err)
	}
}

// queueSnapshotInbound 只解析镜像所需字段；其余字段原样透传给前端，不在此关心。
// 同时兼容 "running"/"queued" 结构与 "items"/"events"/"queue" 通用事件列表结构，
// 避免 connector 使用通用列表时服务端镜像错误为空，导致停止目标解析与前端队列状态脱节。
type queueSnapshotInbound struct {
	SessionID    string                     `json:"session_id"`
	Running      []string                   `json:"running"`
	RunningItems []queueSnapshotInboundItem `json:"running_items"`
	Queued       []queueSnapshotInboundItem `json:"queued"`
	Items        []queueSnapshotInboundItem `json:"items"`
	Events       []queueSnapshotInboundItem `json:"events"`
	Queue        []queueSnapshotInboundItem `json:"queue"`
}

type queueSnapshotInboundItem struct {
	ExecutionRole         string `json:"execution_role,omitempty"`
	ExecutionOwnerEventID string `json:"execution_owner_event_id,omitempty"`
	EventID               string `json:"event_id"`
	State                 string `json:"state"`
	Position              int    `json:"position"`
	QueuePosition         int    `json:"queue_position"`
	ContentPreview        string `json:"content_preview"`
	Content               string `json:"content"`
	Title                 string `json:"title"`
	Summary               string `json:"summary"`
	Held                  bool   `json:"held"`
	HeldReason            string `json:"held_reason"`
}

func queueSnapshotMirrorKey(ownerID int64, sessionID string, agentID int64) string {
	sessionID = strings.TrimSpace(sessionID)
	if agentID > 0 {
		return fmt.Sprintf("im:agent_api:queue_snapshot:%d:%s:%d", ownerID, sessionID, agentID)
	}
	return queueSnapshotMirrorKeyLegacy(ownerID, sessionID)
}

func queueSnapshotMirrorKeyLegacy(ownerID int64, sessionID string) string {
	return fmt.Sprintf("im:agent_api:queue_snapshot:%d:%s", ownerID, strings.TrimSpace(sessionID))
}

// storeQueueSnapshotMirror 收到 agent 上报的 queue_snapshot 时更新镜像。
// 空快照也保留最新 items/updated_at 供 agent_invoke 确认；旧读取方仍将其视作无镜像。
// 返回空闲会话 ID 供调用方立即清 composing。
func storeQueueSnapshotMirror(ctx context.Context, ownerID int64, agentID int64, payload json.RawMessage) (string, bool) {
	if store.RDB == nil || ownerID <= 0 || agentID <= 0 {
		return "", false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var snap queueSnapshotInbound
	if err := json.Unmarshal(payload, &snap); err != nil {
		logger.L.Warnf("queue_snapshot mirror decode failed owner=%d err=%v", ownerID, err)
		return "", false
	}
	sessionID := strings.TrimSpace(snap.SessionID)
	if sessionID == "" {
		return "", false
	}

	// 合并 "running"/"queued" 与通用 "items"/"events"/"queue" 列表，
	// 保证使用通用事件列表的 connector 也能正确落镜像。
	genericItems := append(append(snap.Items, snap.Events...), snap.Queue...)
	items := make([]queueSnapshotMirrorItem, 0, len(genericItems)+len(snap.Running)+len(snap.Queued))
	for _, item := range genericItems {
		id := strings.TrimSpace(item.EventID)
		state := strings.TrimSpace(item.State)
		if id == "" || (state != "running" && state != "queued") {
			continue
		}
		position := item.QueuePosition
		if position == 0 {
			position = item.Position
		}
		items = append(items, queueSnapshotMirrorItem{
			EventID:               id,
			State:                 state,
			ExecutionRole:         item.ExecutionRole,
			ExecutionOwnerEventID: item.ExecutionOwnerEventID,
			Position:              position,
			ContentPreview:        truncateQueueContentPreview(item.ContentPreview),
			ContentSHA256:         queueSnapshotContentSHA256(item.Content),
			Held:                  item.Held,
			HeldReason:            item.HeldReason,
		})
	}

	runningDetails := make(map[string]queueSnapshotInboundItem, len(snap.RunningItems))
	for _, item := range snap.RunningItems {
		if id := strings.TrimSpace(item.EventID); id != "" {
			runningDetails[id] = item
		}
	}
	running := make([]string, 0, len(snap.Running))
	for _, id := range snap.Running {
		if id = strings.TrimSpace(id); id != "" {
			running = append(running, id)
			items = append(items, queueSnapshotMirrorItem{
				EventID:               id,
				State:                 "running",
				ExecutionRole:         runningDetails[id].ExecutionRole,
				ExecutionOwnerEventID: runningDetails[id].ExecutionOwnerEventID,
				ContentPreview:        queueSnapshotDetailedPreview(runningDetails[id]),
				ContentSHA256:         queueSnapshotContentSHA256(runningDetails[id].Content),
			})
		}
	}
	queued := make([]string, 0, len(snap.Queued))
	for _, item := range snap.Queued {
		if id := strings.TrimSpace(item.EventID); id != "" {
			queued = append(queued, id)
			items = append(items, queueSnapshotMirrorItem{
				EventID:        id,
				State:          "queued",
				ExecutionRole:  item.ExecutionRole,
				Position:       item.Position,
				ContentPreview: queueSnapshotDetailedPreview(item),
				ContentSHA256:  queueSnapshotContentSHA256(item.Content),
				Held:           item.Held,
				HeldReason:     item.HeldReason,
			})
		}
	}
	for _, item := range genericItems {
		id := strings.TrimSpace(item.EventID)
		if id == "" {
			continue
		}
		switch strings.TrimSpace(item.State) {
		case "running":
			running = append(running, id)
		case "queued":
			queued = append(queued, id)
		}
	}

	logger.L.Debugf(
		"[queue-debug] storeQueueSnapshotMirror owner=%d session=%s agent=%d running=%d queued=%d payload_bytes=%d",
		ownerID, sessionID, agentID, len(running), len(queued), len(payload),
	)

	key := queueSnapshotMirrorKey(ownerID, sessionID, agentID)
	legacyKey := queueSnapshotMirrorKeyLegacy(ownerID, sessionID)
	empty := len(running) == 0 && len(queued) == 0
	if empty {
		markSessionQueueIdle(ctx, ownerID, sessionID, agentID)
	} else {
		clearSessionQueueIdle(ctx, ownerID, sessionID, agentID)
	}
	mirror := queueSnapshotMirror{
		AgentID:   agentID,
		Running:   running,
		Queued:    queued,
		Items:     items,
		UpdatedAt: time.Now().UnixMilli(),
	}
	raw, err := json.Marshal(mirror)
	if err != nil {
		logger.L.Warnf("queue_snapshot mirror encode failed owner=%d session=%s err=%v", ownerID, sessionID, err)
		return "", false
	}
	if err := store.RDB.Set(ctx, key, raw, queueSnapshotMirrorTTL).Err(); err != nil {
		logger.L.Warnf("queue_snapshot mirror store failed owner=%d session=%s agent=%d err=%v", ownerID, sessionID, agentID, err)
	}
	// Drop legacy session-scoped mirror so another agent's older snapshot
	// cannot win lookups that still fall back to the old key.
	_ = store.RDB.Del(ctx, legacyKey).Err()
	if empty {
		return sessionID, true
	}
	return "", false
}

func queueSnapshotDetailedPreview(item queueSnapshotInboundItem) string {
	preview := item.ContentPreview
	if preview == "" {
		preview = item.Title
	}
	if preview == "" {
		preview = item.Summary
	}
	return truncateQueueContentPreview(preview)
}

func queueSnapshotContentSHA256(content string) string {
	if content == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func truncateQueueContentPreview(content string) string {
	runes := []rune(content)
	if len(runes) > 200 {
		return string(runes[:200])
	}
	return content
}

// loadQueueSnapshotMirror 保持旧读取方语义：空快照与不存在或读取失败一样返回 nil。
func loadQueueSnapshotMirror(ctx context.Context, ownerID int64, sessionID string, agentID int64) *queueSnapshotMirror {
	mirror := loadLatestQueueSnapshotMirror(ctx, ownerID, sessionID, agentID)
	if mirror == nil || len(mirror.Running) == 0 && len(mirror.Queued) == 0 {
		return nil
	}
	return mirror
}

// loadLatestQueueSnapshotMirror 供 agent_invoke 读取包括空队列在内的最新权威快照。
// agentID>0 时读 agent 作用域 key，读不到再尝试 legacy session key（仅当
// 镜像 agent 匹配或未标注时采用，避免群聊串线）。
func loadLatestQueueSnapshotMirror(ctx context.Context, ownerID int64, sessionID string, agentID int64) *queueSnapshotMirror {
	if store.RDB == nil || ownerID <= 0 {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if agentID > 0 {
		if mirror := loadQueueSnapshotMirrorAt(ctx, queueSnapshotMirrorKey(ownerID, sessionID, agentID)); mirror != nil {
			return mirror
		}
		legacy := loadQueueSnapshotMirrorAt(ctx, queueSnapshotMirrorKeyLegacy(ownerID, sessionID))
		if legacy == nil {
			return nil
		}
		if legacy.AgentID == 0 || legacy.AgentID == agentID {
			return legacy
		}
		return nil
	}
	return loadQueueSnapshotMirrorAt(ctx, queueSnapshotMirrorKeyLegacy(ownerID, sessionID))
}

func loadQueueSnapshotMirrorAt(ctx context.Context, key string) *queueSnapshotMirror {
	raw, err := store.RDB.Get(ctx, key).Result()
	if err == redis.Nil {
		return nil
	}
	if err != nil {
		logger.L.Warnf("queue_snapshot mirror load failed key=%s err=%v", key, err)
		return nil
	}
	var mirror queueSnapshotMirror
	if err := json.Unmarshal([]byte(raw), &mirror); err != nil {
		logger.L.Warnf("queue_snapshot mirror decode failed key=%s err=%v", key, err)
		return nil
	}
	return &mirror
}

// QueueHasOnlyWaiting prevents both the latest-registered and composing fallbacks
// from treating a paused queue as an active turn.
func QueueHasOnlyWaiting(ownerID int64, sessionID string, agentID int64) bool {
	mirror := loadQueueSnapshotMirror(context.Background(), ownerID, sessionID, agentID)
	return mirror != nil && len(mirror.Running) == 0 && len(mirror.Queued) > 0
}

func (mirror *queueSnapshotMirror) acceptsTurnStop(eventID string) bool {
	if mirror == nil {
		return true
	}
	shared := false
	for _, item := range mirror.Items {
		if item.ExecutionRole == "" {
			continue
		}
		shared = true
		if item.EventID == eventID {
			return item.ExecutionRole == "owner" && item.ExecutionOwnerEventID == eventID && item.State == "running"
		}
	}
	return !shared
}

func queueAllowsOutputStop(ownerID int64, sessionID string, agentID int64, eventID string) bool {
	ctx := context.Background()
	if IsAgentQueueIdle(ctx, ownerID, sessionID, agentID) {
		return false
	}
	return loadQueueSnapshotMirror(ctx, ownerID, sessionID, agentID).acceptsTurnStop(eventID)
}

// resolveRunFromQueueMirror 按队列快照镜像解析"正在运行"的 run。
// 依序尝试镜像 running 列表：优先本节点内存 run（状态最准），
// 其次 durable 只读快照（跨节点场景）。解析不到时返回 nil，
// 由调用方走旧逻辑兜底——覆盖镜像里的自驱虚拟项（selfdrive_*，
// 不对应真实 run）与镜像过期尾巴。
func (m *Manager) resolveRunFromQueueMirror(ownerID int64, sessionID string, agentID int64) *ActiveRunSnapshot {
	mirror := loadQueueSnapshotMirror(context.Background(), ownerID, sessionID, agentID)
	if mirror == nil {
		return nil
	}
	for _, eventID := range mirror.Running {
		if !mirror.acceptsTurnStop(eventID) {
			continue
		}
		eventID = strings.TrimSpace(eventID)
		if eventID == "" {
			continue
		}
		m.runsMu.Lock()
		run := m.runs[eventID]
		if run != nil && run.OwnerID == ownerID && run.SessionID == sessionID {
			if agentID > 0 && run.AgentID > 0 && run.AgentID != agentID {
				m.runsMu.Unlock()
				continue
			}
			cp := *run
			m.runsMu.Unlock()
			return snapshotActiveRun(&cp)
		}
		m.runsMu.Unlock()
		if snap := m.lookupDurableRunByEvent(eventID, ownerID, sessionID); snap != nil {
			if agentID > 0 && snap.AgentID > 0 && snap.AgentID != agentID {
				continue
			}
			return snap
		}
	}
	return nil
}
