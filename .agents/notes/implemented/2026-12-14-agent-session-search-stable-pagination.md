# Agent 会话检索使用稳定排序分页

## Context

Agent 通过 REST `/v1/agent-api/sessions/search` 或 WS `session_search` 分页遍历会话时，会话仍在持续收消息：`ws/agentmsg` 分支会更新 `session_members.last_active_at`，用户也可能改变置顶状态。若分页排序依赖这些可变字段，行位置会在两次请求之间移动，后续 `offset` 整体错位，导致下一页重复上一页、末页与上一页相同。关键词搜索先全量取出再在内存排序，同分条目按入参顺序（即活跃度顺序）排列，问题相同。

## Decision

- 仅 agent 检索路径（`SessionListAll` / `SessionSearch` / `SessionSearchByID`）使用 `applyStableSessionListOrder`：`sessions.created_at DESC, session_id ASC`，两个键都不会随消息、置顶、未读变化。
- App 会话列表与同步（`SessionList`、`SessionListWithSyncHead`、`SessionSync`、`SessionSearchByPeer`）继续使用 `applySessionListOrder`（置顶优先 + `last_active_at DESC`），客户端展示行为不变。
- `rankSessionSearchItems` 同分时按 `session_id` 升序兜底，保证搜索结果顺序确定。
- `page`（1 起）/`offset`/`next_offset` 语义保持不变：显式 `offset` 优先，`page > 1` 时才换算 offset。

## Alternatives

- 统一改成稳定排序：会改变 App 列表的置顶优先与最近活跃排前，属于用户可见变更，超出本次范围。
- 用 keyset（游标）分页：更彻底，但需要新增响应字段与客户端配合，agent 侧改动量大。
- 在稳定排序上保留置顶优先：置顶状态变化同样会使位置移动，无法解决根因。

## Consequences

- Agent 检索结果不再按最近活跃排序，而是按会话创建时间倒序；同一会话在翻页期间位置固定。
- 分页期间新建的会话仍会出现在第一页之前，已被遍历过的 offset 不受影响（会话不会被删改导致位移的常见场景）。
- 查询多一个 `sessions` join；原 `SessionListAll` 的可见性/类型过滤改为 join 上的条件，语义等价。

## Verification

- `backend/internal/api/service/session_service_search_stability_test.go`：`TestSessionListAllPaginationStableWhileActivityChanges` 与 `TestSessionSearchPaginationStableWhileActivityChanges`，翻页中途修改 `last_active_at`、置顶后三页无交集且并集等于全集。
- `go test ./internal/api/... ./internal/ws/agentapi/...`
