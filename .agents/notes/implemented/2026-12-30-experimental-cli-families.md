# 实验 CLI 的部署和绑定边界

## Context

兼容相同的 Grix 消息格式不代表原生会话、权限或工具栏兼容。自动开放新注册类型会让未实测的 CLI 进入已有部署。

## Decision

`backend/internal/model/cli_profile.go` 维护显式开启的品牌。`agent_client_types.enabled` 缺省或为空时仅开放原有稳定类型。新品牌鉴权要求主连接、已启用及匹配的健康适配器。审批拦截前及普通事件下发时限制主人私聊，禁止其他 Agent 派发。以品牌确定 provider。历史导入只允许主人显式选择连接器当前列出的未绑定记录，原生 ID 和工作区必须唯一匹配。工具栏只提供当前状态允许的操作。

共享创建、建群、邀请入群和私聊转群均在事务中锁定 Agent 并校验品牌。REST 和主连接认证跨越主人私聊权限边界前，主人须撤销有效共享。转入试点类型前须先移出群聊。历史共享可由主人查询和撤销，不再授权登录或使用，也不向连接器分发。共享连接不得改写品牌。管理后台逐项启用试点，关闭后已连接的会话在下次认证时受限。

实验品牌只把对应传输的首次缺绑定结构转换为目录卡。授权回传必须命中该会话的 permission 索引，避免通用授权回退丢失粒度。ZCode 仅允许单次和拒绝，ACP 授权还须由连接器核实原生选项。

实验品牌的目录卡 open 使用 90 秒动作预算，覆盖连接器 60 秒冷启动及清理，跨节点同步延长等待。接收端保留额外 5 秒用于结果路由。超过最终期限的回执不再改写过期动作，独立的绑定状态更新仍可生效。单轮任务保留已有 ready、busy、stopped 枚举，附加 onDemand 表示有有效绑定时按需启动。

Flutter 系统探测页用同一份服务端允许列表过滤手动安装品牌。列表缺失或品牌未启用时隐藏相应条目，避免离线默认开放。品牌图标由 App 内置。是否支持安装由当前主机目录决定。手机请求 `verify_profiles: true` 时只额外检查有最低版本或子命令要求的 CLI。手动安装条目展示未满足的要求，支持安装的旧版本由用户显式选择升级。远程创建、直接添加和安装均在后端检查部署开关。

桌面端读取连接器写出的本机端口。创建后若未发送添加请求或连接器明确拒绝，按刚创建的 ID 回滚。手机由后端进行相同补偿。Agent、默认私聊、成员事件及主 Agent 初始权限在同一事务内创建。删除时同步提交默认私聊删除和授权撤销，提交后再发通知。补偿失败返回 `rollback_failed`。

手机创建时传 UUID 格式的 `request_id`，表示可处理 `binding_pending`。服务端用 Redis 按主人、通道和请求保留 24 小时的结果。数字 0 表示占位，正整数兼容旧版 Agent ID。核实启动回执或在线状态后写入 `confirmed:<ID>`，后续离线不撤销确认。明确失败写入 `failed:<错误码>`，不保存错误正文或密钥。重复请求只查询，不再创建。旧客户端遇到未决结果时收到 `binding_unknown`。

创建回包丢失时用 `binding_status` 读回原 ID 和确认状态。明确失败返回 `binding_failed`，清理失败保留 `rollback_failed`。手机仅保留按账号和通道隔离的请求编号、分页位置和过期时间。每次轮查最多五条，已确认或明确失败后清除，不自动跳转。状态未知或已过期时提示用户核对列表。

两端等待连接器超时后自动重发一次原始添加请求。仍不确定时按原 ID 核对在线状态，允许用户在当前流程内再尝试一次。若原始凭据不可用，仅复查状态。未确认前不自动配置中转、打开会话、删除或重建。

模型和推理由已声明的动作及当前绑定清单共同决定。服务端以回读结果更新会话投影，空档位移除旧值。单轮 CLI 标注下次调用时传参。跨会话偏好由连接器按品牌和 Agent ID 维护。

实验 CLI 的回合状态沿用 metadata_only，避免每轮修改聊天里的目录卡。只对当前已有且目录一致的绑定更新运行状态。解绑后迟到的运行状态不能重建目录。

实验品牌在已有绑定元数据及动作回执中增加可选的 `cli_binding_id`，对应连接器的一次工作区绑定。原生会话编号不能代替它，因为单轮任务在首轮完成前可能没有原生编号。解绑清除原生编号和设置，保留最近解绑编号，避免迟到的就绪卡恢复旧会话。App 打开回执只允许改写待确认行，避免覆盖先到的就绪卡或后续解绑。

声明 `cli_sessions_v1` 和 `session_control` 才显示会话列表与斜杠菜单。固定命令为 `/status`、`/sessions` 和 `/stop`。在线绑定声明 cli_inspect_v1 后可用 /models 和 /tokens 查看当前进程的快照。另有 cli_settings_view_v1 才显示 /settings，由连接器只读展示当前选择、会话偏好和新会话默认值。额外原生命令只从 ACP 当前绑定的 `cli_commands` 过滤，清空后不得沿用旧值。实验品牌不开放自定义命令。原生历史复用一次性导入和服务端去重，普通工作区打开不登记导入意图。

命令结果由连接器发送聊天正文。成功回执只结算事件，服务端不将回执内容再次发送。单轮任务可在首个成功结果后上报 `amp_thread_id` 或 `cli_task_session_id`，同一工作区绑定不允许更换非空原生 ID。ACP 和 ZCode 绑定的 `context_window` 通过只读进度项显示，缺少可信计数时隐藏。

Kilo、MiMo、Goose、Vibe、ZCode、OpenClaude、Continue 和 Aider 可由主人显式启用中转。签发时要求有效模型，沿用现有原生供应商凭证和回执。手动品牌创建后不自动配置钱包，避免未确认真实网关兼容性时改变默认计费路径。其余品牌维持关闭。

网关响应在结算事务之前开始。显式请求 X-Grix-Receipt 时返回本次请求编号，验收程序另用同一 Key 核对已提交的正费用及非零输出。只允许查询该 Key 自己的单条状态，不返回余额、金额、归属或其他流水。普通客户端不发该头。编号不能替代鉴权。

实验 CLI 的审计沿用主人私聊、功能开关和持久化偏好。服务端打标前同时清除客户端顶层和旧版嵌套审计字段。回放通过既有清单、时间线和正文分块查询，缺少完整读取动作的连接器不能查询。每个品牌的请求和回执关联由 `backend/internal/ws/agentapi/audit_state_test.go` 验证。

携带 `cli_binding_id` 的历史使用按位置生成的原生消息编号。游标失效时重头导入会把新版内容和旧版前缀拼接。按工作区绑定编号、同步任务和上次游标校验每页，将游标、完成状态和消息写入放在同一事务。保留其他提供方的游标重置策略。

## Alternatives

通用 `acp/base` 容易丢失品牌能力差异。任意注册的跨家族提示可能选错服务端实现。单轮任务复用最近线程可能跨聊天读取上下文。

## Consequences

非空列表仍是完整白名单。未增加数据库列、NATS 主题或客户端必填字段。连接器仍负责原生协议，服务端使用既有消息和绑定结构。缺少真实环境验证时保持关闭。

## Verification

`TestConnectorAdminProvisioningAtomicity` 覆盖创建与补偿故障。`TestCLIProfileGroups` 和 `TestCLIProfilePolicyTransitions` 覆盖转群及授权边界。`TestConnectorAdminBindingProof`、`TestConnectorAdminBindingRejectionReplay` 和 `TestConnectorAdminLostResponseLookup` 覆盖丢失回执、版本兼容和查询隔离。Flutter 的 `connector_admin_client_test.dart` 和 `connector_binding_test.dart` 覆盖原 ID 复查和重试。

`backend/internal/ws/handler/agent_connector_admin_test.go` 覆盖部署开关、明确拒绝和回执丢失。Flutter 的 `connector_binding_test.dart` 和 `remote_agent_install_sheet_test.dart` 覆盖端口发现、本机补偿与升级提示。

`backend/internal/ws/agentapi/cli_profiles_test.go` 核对选型、主人私聊、协议字段、绑定键、工具栏、目录卡重投和授权范围。`backend/internal/ws/handler/cli_profiles_test.go` 覆盖 provider 映射。安装指引测试覆盖默认隐藏和显式启用。系统模块的 agent_probe_grouping_test.dart 检查允许列表、现有探测命中、已安装命令和六个按需启动的品牌。
