package handler

import (
	"context"
	"fmt"
	"time"

	"github.com/askie/grix/backend/internal/pkg/logger"
	"github.com/askie/grix/backend/internal/store"
	"github.com/redis/go-redis/v9"
)

// 私聊托管（含网站客服）里访客习惯把一个问题拆成几条连发。固定 3s 锁会让后续几条
// 只以 record_only 下发，连接器直接丢弃，agent 永远看不到。这里改成窗口计数：正常
// 连发逐条触发，由 agent 侧队列串行处理；上限只用来挡刷屏。
const (
	delegatePrivateHumanRateWindow = time.Minute
	delegatePrivateHumanRateLimit  = 20
)

// allowDelegateTrigger 判断一条消息现在能否触发托管 agent。redis 出错时拒绝（与原 SETNX 一致）。
func allowDelegateTrigger(ctx context.Context, sessionID string, ownerID int64, sessionType int16, voice, delegateOrigin bool) bool {
	if delegateOrigin {
		key := fmt.Sprintf("im:delegate:rate:auto:%s:%d", sessionID, ownerID)
		ok, _ := store.RDB.SetNX(ctx, key, 1, delegateAutoRateTTL).Result()
		return ok
	}
	key := fmt.Sprintf("im:delegate:rate:human:%s:%d", sessionID, ownerID)
	if voice || sessionType != 1 {
		ttl := delegateHumanRateTTL
		if voice {
			// 语音转写节奏：ASR debounce 已聚合句子，相邻两段表达可短于常规阈值
			ttl = delegateVoiceRateTTL
		}
		ok, _ := store.RDB.SetNX(ctx, key, 1, ttl).Result()
		return ok
	}

	// 窗口计数用独立 key，滚动发布期间不与旧节点的 3s 锁互相干扰。SETNX 带 TTL 与
	// INCR 放进同一事务，不会留下没有过期时间的计数。
	key = fmt.Sprintf("im:delegate:rate:human_window:%s:%d", sessionID, ownerID)
	var count *redis.IntCmd
	if _, err := store.RDB.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.SetNX(ctx, key, 0, delegatePrivateHumanRateWindow)
		count = pipe.Incr(ctx, key)
		return nil
	}); err != nil {
		logger.L.Warnf("delegate rate check failed session=%s owner=%d: %v", sessionID, ownerID, err)
		return false
	}
	return count.Val() <= delegatePrivateHumanRateLimit
}
