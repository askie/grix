# 技能操作绑定到刷新时的会话

## Context

一个 Agent 连接可以服务多个工作区。当前连接最后上报的同名技能可能属于另一个项目。相同账号的两台机器也可能有不同的全局启用状态。

## Decision

技能刷新回执按会话返回列表、版本和动作。服务端复核主人身份，只把写动作提供给主人。上传、删除、启用与停用都带回刷新版本，由连接器重新核对。共享连接不参与库广播。主连接间只同步库目录信息，保留本机已核实的同一条目作用域。

## Alternatives

只传技能名无法识别工作区变化。只用工具栏版本也无法识别本地正文被改写。按名称复用启用状态会把同名重建的技能显示成已启用。

## Consequences

混合版本期间可能只能读取。刷新失败后需要用户核对目标再操作。版本不代替权限检查。用户技能写入在 PostgreSQL 事务内按账号串行核对名称，避免大小写或规范化差异造成跨平台冲突。

## Verification

见 `backend/internal/ws/agentapi/skills_update_handler_test.go`、`backend/internal/api/service/user_skill_test.go` 和 `frontend/test/modules/chat/chat_skill_delete_refresh_test.dart`。连接器的 `tests/skill-lifecycle.test.ts` 验证绑定、账号、内容变化及同名重建。
