package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	apiservice "github.com/askie/grix/backend/internal/api/service"
	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/logger"
	"github.com/askie/grix/backend/internal/store"
	"github.com/askie/grix/backend/internal/systemsetting"
	wsagentapi "github.com/askie/grix/backend/internal/ws/agentapi"
	"github.com/askie/grix/backend/internal/ws/protocol"
	"github.com/google/uuid"
)

// 连接器管理指令：手机端没有本机 127 admin API，改用一台在线 agent 当通道，
// 由后端转成 connector_admin local_action 下发到该 agent 所在的 connector。
const (
	connectorAdminOpListInstallable = "list_installable"
	connectorAdminOpInstall         = "install"
	connectorAdminOpInstallProgress = "install_progress"
	connectorAdminOpAddAgent        = "add_agent"
	connectorAdminOpProbe           = "probe"
	// create_agent 由后端组合完成：先建 Agent 行拿 api_key，再下发 add_agent。
	connectorAdminOpCreateAgent   = "create_agent"
	connectorAdminOpBindingStatus = "binding_status"
)

// 写操作限频：同一主人每分钟最多这么多次装/建。读操作（列表/进度/探测）不限。
const (
	connectorAdminWriteRateWindow = time.Minute
	connectorAdminWriteRateLimit  = 10
)

// connectorAdminDispatch 是「下发给连接器并等回执」的唯一出口。做成变量是为了让
// 测试能注入连接器回执，覆盖"连接器受理了但业务失败（ok=false）"这条分支——
// 那条分支必须把刚建的 Agent 行回滚掉，而真连接是起不出来的。
var connectorAdminDispatch = func(
	mgr *wsagentapi.Manager,
	agentID, ownerID int64,
	op string,
	args map[string]any,
) (*wsagentapi.ConnectorAdminResult, error) {
	return mgr.SendConnectorAdminActionAndWait(agentID, ownerID, op, args)
}

var connectorAdminReadOps = map[string]bool{
	connectorAdminOpListInstallable: true,
	connectorAdminOpInstallProgress: true,
	connectorAdminOpProbe:           true,
	connectorAdminOpBindingStatus:   true,
}

var connectorAdminWriteOps = map[string]bool{
	connectorAdminOpInstall:     true,
	connectorAdminOpAddAgent:    true,
	connectorAdminOpCreateAgent: true,
}

// HandleAgentConnectorAdmin 处理 agent_connector_admin。
//
// 鉴权：请求者必须是该 agent 的主人本人；被共享者一律 forbidden。下发用
// SendConnectorAdminActionAndWait(agentID, ownerID=userID)，只落主连接，
// 不会落到共享连接上。
func HandleAgentConnectorAdmin(_ HubInterface, conn ConnInterface, pkt *protocol.Packet) {
	userID := conn.GetUserID()

	var payload protocol.AgentConnectorAdminPayload
	if err := json.Unmarshal(pkt.Payload, &payload); err != nil {
		respondConnectorAdmin(conn, pkt.Seq, protocol.AgentConnectorAdminRespPayload{
			Error:     "invalid payload",
			ErrorCode: "invalid_payload",
		})
		return
	}

	op := strings.TrimSpace(payload.Op)
	if payload.AgentID == 0 || op == "" {
		respondConnectorAdmin(conn, pkt.Seq, protocol.AgentConnectorAdminRespPayload{
			Error:     "agent_id and op are required",
			ErrorCode: "invalid_payload",
		})
		return
	}
	if !connectorAdminReadOps[op] && !connectorAdminWriteOps[op] {
		respondConnectorAdmin(conn, pkt.Seq, protocol.AgentConnectorAdminRespPayload{
			Error:     "unknown op",
			ErrorCode: "invalid_payload",
		})
		return
	}

	// 只有主人本人可以用自己的 agent 当管理通道：被共享者拿到的是别人机器的
	// 安装/创建权限，必须挡死。AgentGet 对非主人返回 forbidden。
	agent, ec := apiservice.AgentGet(userID, payload.AgentID)
	if ec != nil || agent == nil {
		logger.L.Warnf("[connector-admin] forbidden user=%d agent=%d op=%s", userID, payload.AgentID, op)
		respondConnectorAdmin(conn, pkt.Seq, protocol.AgentConnectorAdminRespPayload{
			Error:     "forbidden",
			ErrorCode: "forbidden",
		})
		return
	}

	if op == connectorAdminOpBindingStatus {
		respondConnectorAdmin(conn, pkt.Seq, lookupConnectorBinding(userID, payload.AgentID, payload.Args))
		return
	}
	if connectorAdminWriteOps[op] {
		if !allowConnectorAdminWrite(userID) {
			respondConnectorAdmin(conn, pkt.Seq, protocol.AgentConnectorAdminRespPayload{
				Error:     "too many requests",
				ErrorCode: "rate_limited",
			})
			return
		}
		logger.L.Infof("[connector-admin] audit write user=%d channel_agent=%d op=%s args=%s",
			userID, payload.AgentID, op, connectorAdminAuditArgs(payload.Args))
	}

	mgr := wsagentapi.GetGlobal()
	if mgr == nil {
		respondConnectorAdmin(conn, pkt.Seq, protocol.AgentConnectorAdminRespPayload{
			Error:     "service unavailable",
			ErrorCode: "unavailable",
		})
		return
	}

	// 单次等回执最长 18s，创建超时可重试一次，必须离开读泵。
	seq := pkt.Seq
	go func() {
		var resp protocol.AgentConnectorAdminRespPayload
		if op == connectorAdminOpCreateAgent {
			resp = runConnectorAdminCreateAgent(mgr, userID, payload.AgentID, payload.Args)
		} else {
			resp = runConnectorAdminPassthrough(mgr, userID, payload.AgentID, op, payload.Args)
		}
		respondConnectorAdmin(conn, seq, resp)
	}()
}

func runConnectorAdminPassthrough(
	mgr *wsagentapi.Manager,
	userID, agentID int64,
	op string,
	args map[string]any,
) protocol.AgentConnectorAdminRespPayload {
	// Recheck opt-in on the write path even when the app cached an older catalog.
	if op == connectorAdminOpInstall || op == connectorAdminOpAddAgent {
		key := "agent_type"
		if op == connectorAdminOpAddAgent {
			key = "client_type"
		}
		target := strings.TrimSpace(connectorAdminArgString(args, key))
		if target == "" {
			return protocol.AgentConnectorAdminRespPayload{Error: key + " is required", ErrorCode: "invalid_payload"}
		}
		if p, optIn := model.LookupCLIProfile(target); optIn {
			enabled, err := systemsetting.IsAgentClientTypeEnabled(p.ID)
			if err != nil || !enabled {
				return protocol.AgentConnectorAdminRespPayload{Error: "agent type is not enabled", ErrorCode: "forbidden"}
			}
			if op == connectorAdminOpInstall {
				upgrade, _ := args["upgrade"].(bool)
				args = map[string]any{"agent_type": p.ID}
				if upgrade {
					args["upgrade"] = true
				}
			} else {
				args[key] = p.ID
			}
		}
	}
	result, err := connectorAdminDispatch(mgr, agentID, userID, op, args)
	if err != nil {
		return connectorAdminErrorResp(err)
	}
	if result == nil {
		return protocol.AgentConnectorAdminRespPayload{Error: "Missing connector response", ErrorCode: "binding_unknown"}
	}
	if result.ErrorCode != "" || result.Error != "" {
		return protocol.AgentConnectorAdminRespPayload{
			Error:     result.Error,
			ErrorCode: result.ErrorCode,
		}
	}
	if op == connectorAdminOpAddAgent {
		if !confirmedAdd(result, args) {
			return protocol.AgentConnectorAdminRespPayload{Error: "Binding not confirmed", ErrorCode: "binding_unknown"}
		}
		confirmConnectorBinding(bindingRequestKey(userID, agentID, args), connectorAdminArgString(args, "agent_id"))
	}
	return protocol.AgentConnectorAdminRespPayload{Result: result.Result}
}

// Older connectors return the name and started flag without an ID.
func confirmedAdd(result *wsagentapi.ConnectorAdminResult, args map[string]any) bool {
	if result == nil || result.ErrorCode != "" || result.Error != "" {
		return false
	}
	ack, ok := result.Result.(map[string]any)
	name := connectorAdminArgString(args, "name")
	if !ok || name == "" || ack["started"] != true || ack["name"] != name {
		return false
	}
	id, present := ack["agent_id"]
	return !present || (id != "" && id == connectorAdminArgString(args, "agent_id"))
}

// A lost WS response must be recoverable without guessing by agent name.
// Persist only scoped IDs and sanitized outcomes, never credentials or connector messages.
func bindingRequestKey(userID, channelAgentID int64, args map[string]any) string {
	id, err := uuid.Parse(connectorAdminArgString(args, "request_id"))
	if err != nil || id == uuid.Nil {
		return ""
	}
	return fmt.Sprintf("im:connector_admin:binding:%d:%d:%s", userID, channelAgentID, id.String())
}

const bindingTTL = 24 * time.Hour

// Preserve the expiry and never promote a different or rejected request.
// A plain positive ID is the rolling-upgrade representation of a pending add.
func confirmConnectorBinding(key, id string) {
	if key == "" || store.RDB == nil {
		return
	}
	if n, err := strconv.ParseInt(id, 10, 64); err != nil || n <= 0 {
		return
	}
	const promote = `if redis.call("get",KEYS[1])==ARGV[1] then
        return redis.call("set",KEYS[1],"confirmed:"..ARGV[1],"KEEPTTL")
    end return 0`
	if err := store.RDB.Eval(context.Background(), promote, []string{key}, id).Err(); err != nil {
		logger.L.Warnf("[connector-admin] binding confirmation unavailable agent=%s", id)
	}
}

func recordBindingFailure(key string, failure protocol.AgentConnectorAdminRespPayload) protocol.AgentConnectorAdminRespPayload {
	if key == "" {
		return failure
	}
	code := failure.ErrorCode
	switch code {
	case "rollback_failed", "unavailable", "internal_error", "unsupported", "offline", "forbidden", "invalid_params", "remote_admin_disabled", "remote_admin_unavailable", "unsupported_op":
	default:
		if _, err := strconv.ParseUint(code, 10, 32); err != nil {
			code = "binding_failed"
		}
	}
	if err := store.RDB.Set(context.Background(), key, "failed:"+code, bindingTTL).Err(); err != nil {
		logger.L.Warnf("[connector-admin] binding rejection tracking unavailable")
	}
	return failure
}

func lookupConnectorBinding(userID, channelAgentID int64, args map[string]any) protocol.AgentConnectorAdminRespPayload {
	return readConnectorBinding(userID, bindingRequestKey(userID, channelAgentID, args), false)
}

func readConnectorBinding(userID int64, key string, replay bool) protocol.AgentConnectorAdminRespPayload {
	unknown := protocol.AgentConnectorAdminRespPayload{Error: "Binding not confirmed", ErrorCode: "binding_unknown"}
	if key == "" || store.RDB == nil {
		return unknown
	}
	value, err := store.RDB.Get(context.Background(), key).Result()
	if err != nil {
		return unknown
	}
	if code, failed := strings.CutPrefix(value, "failed:"); failed {
		if !replay && code != "rollback_failed" {
			code = "binding_failed"
		}
		return protocol.AgentConnectorAdminRespPayload{Error: "Agent binding failed", ErrorCode: code}
	}
	raw, confirmed := strings.CutPrefix(value, "confirmed:")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return unknown
	}
	agent, ec := apiservice.AgentGet(userID, id)
	if ec != nil || agent == nil {
		return unknown
	}
	if !confirmed && agent.Online {
		confirmConnectorBinding(key, raw)
		confirmed = true
	}
	return protocol.AgentConnectorAdminRespPayload{Result: map[string]any{
		"agent_id": raw, "agent_name": agent.AgentName,
		"client_type": agent.AgentClientType, "binding_pending": !confirmed,
	}}
}

var zeroClawAlias = regexp.MustCompile("^[a-z0-9]+(_[a-z0-9]+)?$")

// runConnectorAdminCreateAgent 由后端组合「建 Agent 行 → 下发 add_agent」。
// 明确拒绝才回滚。回执丢失时保留同一 Agent ID，避免误删已落盘的绑定。
func runConnectorAdminCreateAgent(
	mgr *wsagentapi.Manager,
	userID, channelAgentID int64,
	args map[string]any,
) protocol.AgentConnectorAdminRespPayload {
	agentName := strings.TrimSpace(connectorAdminArgString(args, "agent_name"))
	if agentName == "" {
		return protocol.AgentConnectorAdminRespPayload{
			Error:     "agent_name is required",
			ErrorCode: "invalid_payload",
		}
	}
	clientType := strings.ToLower(strings.TrimSpace(connectorAdminArgString(args, "client_type")))
	if clientType == "openclaw" {
		return protocol.AgentConnectorAdminRespPayload{Error: "OpenClaw requires plugin setup", ErrorCode: "unsupported"}
	}
	alias := strings.TrimSpace(connectorAdminArgString(args, "agent_alias"))
	if clientType == "zeroclaw" && !zeroClawAlias.MatchString(alias) {
		return protocol.AgentConnectorAdminRespPayload{Error: "Select an existing ZeroClaw alias", ErrorCode: "invalid_payload"}
	}

	// request_id also signals that the app understands binding_pending.
	requestKey := bindingRequestKey(userID, channelAgentID, args)
	if _, present := args["request_id"]; present {
		if requestKey == "" {
			return protocol.AgentConnectorAdminRespPayload{Error: "invalid request_id", ErrorCode: "invalid_payload"}
		}
		if store.RDB == nil {
			return protocol.AgentConnectorAdminRespPayload{Error: "Binding tracking unavailable", ErrorCode: "unavailable"}
		}
		reserved, err := store.RDB.SetNX(context.Background(), requestKey, "0", bindingTTL).Result()
		if err != nil {
			return protocol.AgentConnectorAdminRespPayload{Error: "Binding tracking unavailable", ErrorCode: "unavailable"}
		}
		if !reserved {
			return readConnectorBinding(userID, requestKey, true)
		}
	}
	created, ec := apiservice.AgentCreateAPIForOwner(userID, agentName, "", "", "", clientType, false)
	if ec != nil {
		return recordBindingFailure(requestKey, protocol.AgentConnectorAdminRespPayload{
			Error: ec.Msg, ErrorCode: strconv.Itoa(ec.BizCode),
		})
	}

	rollback := func(rejection protocol.AgentConnectorAdminRespPayload) protocol.AgentConnectorAdminRespPayload {
		return recordBindingFailure(requestKey, rollbackConnectorAdminAgent(userID, created.ID, rejection))
	}
	if requestKey != "" {
		if err := store.RDB.Set(context.Background(), requestKey, created.ID, bindingTTL).Err(); err != nil {
			return rollback(protocol.AgentConnectorAdminRespPayload{Error: "Binding tracking unavailable", ErrorCode: "unavailable"})
		}
	}
	wsURL := strings.TrimSpace(created.APIEndpoint)
	if wsURL == "" {
		// 服务端没配 agent-api 域名时连接器无从下手，不留孤儿行。
		return rollback(protocol.AgentConnectorAdminRespPayload{
			Error:     "agent api endpoint is not configured",
			ErrorCode: "unavailable",
		})
	}

	addArgs := map[string]any{
		"name":        created.AgentName,
		"ws_url":      wsURL,
		"agent_id":    strconv.FormatInt(created.ID, 10),
		"api_key":     created.APIKey,
		"client_type": created.AgentClientType,
	}
	if clientType == "zeroclaw" {
		addArgs["agent_alias"] = alias
	}
	result, err := connectorAdminDispatch(mgr, channelAgentID, userID, connectorAdminOpAddAgent, addArgs)
	if errors.Is(err, wsagentapi.ErrConnectorAdminTimeout) || (result != nil && result.ErrorCode == wsagentapi.ConnectorAdminErrTimeout) {
		// Retry the exact add, never the create. Older connectors may reject a
		// duplicate even after persisting the first request, so keep it on error.
		result, err = connectorAdminDispatch(mgr, channelAgentID, userID, connectorAdminOpAddAgent, addArgs)
	} else if err != nil {
		return rollback(connectorAdminErrorResp(err))
	} else if result != nil && result.ErrorCode != "binding_unknown" && (result.ErrorCode != "" || result.Error != "") {
		return rollback(protocol.AgentConnectorAdminRespPayload{
			Error:     result.Error,
			ErrorCode: result.ErrorCode,
		})
	}

	logger.L.Infof("[connector-admin] audit created agent user=%d channel_agent=%d new_agent=%d client_type=%s",
		userID, channelAgentID, created.ID, clientType)

	pending := err != nil || !confirmedAdd(result, addArgs)
	if !pending {
		confirmConnectorBinding(requestKey, connectorAdminArgString(addArgs, "agent_id"))
	}
	if pending && requestKey == "" {
		// Pre-negotiation clients treat every result object as success.
		return protocol.AgentConnectorAdminRespPayload{Error: "Binding not confirmed. Check the agent list before retrying.", ErrorCode: "binding_unknown"}
	}
	// 只回客户端本来就能从 REST 创建接口拿到的字段。
	return protocol.AgentConnectorAdminRespPayload{Result: map[string]any{
		"binding_pending": pending,
		"agent_id":        strconv.FormatInt(created.ID, 10),
		"agent_name":      created.AgentName,
		"api_key":         created.APIKey,
		"api_key_hint":    created.APIKeyHint,
		"api_endpoint":    created.APIEndpoint,
		"client_type":     created.AgentClientType,
		"session_id":      created.SessionID,
	}}
}

func rollbackConnectorAdminAgent(userID, agentID int64, rejection protocol.AgentConnectorAdminRespPayload) protocol.AgentConnectorAdminRespPayload {
	logger.L.Warnf("[connector-admin] rollback created agent user=%d agent=%d code=%s", userID, agentID, rejection.ErrorCode)
	if ec := apiservice.AgentDelete(userID, agentID); ec != nil {
		logger.L.Errorf("[connector-admin] rollback failed user=%d agent=%d biz=%d", userID, agentID, ec.BizCode)
		return protocol.AgentConnectorAdminRespPayload{
			Error:     "Binding rejected and cleanup failed. Check the existing agent before retrying.",
			ErrorCode: "rollback_failed",
			Result:    map[string]any{"agent_id": strconv.FormatInt(agentID, 10)},
		}
	}
	return rejection
}

func connectorAdminErrorResp(err error) protocol.AgentConnectorAdminRespPayload {
	switch {
	case errors.Is(err, wsagentapi.ErrConnectorAdminUnsupported):
		return protocol.AgentConnectorAdminRespPayload{
			Error:     err.Error(),
			ErrorCode: wsagentapi.ConnectorAdminErrUnsupported,
		}
	case errors.Is(err, wsagentapi.ErrConnectorAdminAgentOffline):
		return protocol.AgentConnectorAdminRespPayload{
			Error:     err.Error(),
			ErrorCode: wsagentapi.ConnectorAdminErrOffline,
		}
	case errors.Is(err, wsagentapi.ErrConnectorAdminTimeout):
		return protocol.AgentConnectorAdminRespPayload{
			Error:     err.Error(),
			ErrorCode: wsagentapi.ConnectorAdminErrTimeout,
		}
	default:
		return protocol.AgentConnectorAdminRespPayload{
			Error:     err.Error(),
			ErrorCode: wsagentapi.ConnectorAdminErrFailed,
		}
	}
}

func respondConnectorAdmin(conn ConnInterface, seq int64, resp protocol.AgentConnectorAdminRespPayload) {
	conn.SendPayload(protocol.CmdAgentConnectorAdminResp, seq, resp)
}

// allowConnectorAdminWrite 按主人维度给写操作限频。Redis 不可用时放行——限频是
// 防滥用，不是安全边界，鉴权已经在上面做过了。
func allowConnectorAdminWrite(userID int64) bool {
	if store.RDB == nil || userID <= 0 {
		return true
	}
	ctx := context.Background()
	key := fmt.Sprintf("im:connector_admin:rate:%d", userID)
	count, err := store.RDB.Incr(ctx, key).Result()
	if err != nil {
		return true
	}
	if count == 1 {
		store.RDB.Expire(ctx, key, connectorAdminWriteRateWindow)
	}
	return count <= connectorAdminWriteRateLimit
}

// connectorAdminAuditArgs 只把审计需要的字段写进日志，绝不落 api_key 之类的秘密。
func connectorAdminAuditArgs(args map[string]any) string {
	if len(args) == 0 {
		return "{}"
	}
	safe := make(map[string]any, len(args))
	for _, key := range []string{"agent_type", "agent_name", "client_type", "name"} {
		if value, ok := args[key]; ok {
			safe[key] = value
		}
	}
	encoded, err := json.Marshal(safe)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func connectorAdminArgString(args map[string]any, key string) string {
	if len(args) == 0 {
		return ""
	}
	value, _ := args[key].(string)
	return value
}
