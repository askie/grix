package handler

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/askie/grix/backend/internal/agentsync"
	"github.com/askie/grix/backend/internal/agenttoolbar"
	bindingstore "github.com/askie/grix/backend/internal/agenttoolbar/store"
	apiservice "github.com/askie/grix/backend/internal/api/service"
	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/logger"
	appstore "github.com/askie/grix/backend/internal/store"
	wsagentapi "github.com/askie/grix/backend/internal/ws/agentapi"
	"github.com/askie/grix/backend/internal/ws/protocol"
)

func HandleAgentSessionBind(_ HubInterface, conn ConnInterface, pkt *protocol.Packet) {
	userID := conn.GetUserID()
	var payload protocol.AgentSessionBindPayload
	if err := json.Unmarshal(pkt.Payload, &payload); err != nil {
		conn.SendPayload(protocol.CmdAgentSessionBindResp, pkt.Seq, protocol.AgentSessionBindRespPayload{
			Error: "invalid payload",
			Code:  "invalid_payload",
		})
		return
	}

	payload.Cwd = strings.TrimSpace(payload.Cwd)
	payload.AgentSessionID = strings.TrimSpace(payload.AgentSessionID)
	if payload.AgentID == 0 || payload.Cwd == "" {
		conn.SendPayload(protocol.CmdAgentSessionBindResp, pkt.Seq, protocol.AgentSessionBindRespPayload{
			Error: "agent_id and cwd are required",
			Code:  "invalid_payload",
		})
		return
	}
	mgr := wsagentapi.GetGlobal()
	if mgr == nil {
		conn.SendPayload(protocol.CmdAgentSessionBindResp, pkt.Seq, protocol.AgentSessionBindRespPayload{
			Error: "service unavailable",
			Code:  "agent_offline",
		})
		return
	}

	seq := pkt.Seq
	go func() {
		resp := handleAgentSessionBindAsync(userID, payload, mgr)
		conn.SendPayload(protocol.CmdAgentSessionBindResp, seq, resp)
	}()
}

func handleAgentSessionBindAsync(userID int64, payload protocol.AgentSessionBindPayload, mgr *wsagentapi.Manager) protocol.AgentSessionBindRespPayload {
	ctx := context.Background()
	agent, err := loadOwnedAgentForSessionBind(payload.AgentID, userID)
	if err != nil {
		return bindError(classifySessionBindCreateError(err), err)
	}
	providerKey, valid := sessionBindProvider(agent.AgentClientType, payload.ProviderKey)
	if !valid {
		return bindError("invalid_agent_session", errors.New("session provider does not match agent"))
	}
	profile, restricted := model.LookupCLIProfile(agent.AgentClientType)
	plainACP := payload.AgentSessionID == "" && model.IsLegacyACPClient(agent.AgentClientType)
	acpImport := model.HasDiskACPHistory(agent.AgentClientType) && payload.AgentSessionID != ""
	if acpImport {
		online, supported := mgr.ACPHistorySupport(payload.AgentID, userID, agent.AgentClientType)
		if !online {
			return bindError("agent_offline", errors.New("agent offline"))
		}
		if !supported {
			return bindError("connector_upgrade_required", errors.New("Upgrade the connector to import ACP history"))
		}
	}
	var sessionID string
	staleImport := false
	isNew := false
	if payload.AgentSessionID != "" {
		record, found, err := bindingstore.LoadBindingByProvider(ctx, payload.AgentID, providerKey, payload.AgentSessionID)
		if err != nil {
			return bindError("session_create_failed", err)
		}
		if found && strings.TrimSpace(record.SessionID) != "" {
			// 复用前校验会话仍然存活：会话在 App 侧被删除后绑定记录不会随删,
			// 无条件复用会把用户带进已删除的会话。死会话走新建分支重新导入。
			candidate := strings.TrimSpace(record.SessionID)
			if bindSessionAlive(candidate, userID) {
				if (restricted || acpImport) && record.Cwd != payload.Cwd {
					return bindError("invalid_cwd", errors.New("CLI workspace differs from the existing binding"))
				}
				sessionID = candidate
			} else {
				staleImport = true
			}
		}
	}

	if restricted && payload.AgentSessionID != "" {
		sessions, listErr := mgr.SendSessionListActionAndWait(payload.AgentID, userID, "", strconv.FormatInt(userID, 10))
		if listErr != nil || !listedCLISession(sessions, payload.AgentSessionID, payload.Cwd) && !listedBoundCLI(sessions, sessionID, payload.AgentSessionID, payload.Cwd) {
			return bindError("session_import_unsupported", errors.New("Select a listed native session in its original workspace"))
		}
	}
	if staleImport {
		// Validate discovery before clearing the deleted chat's native deduplication rows.
		if err := agentsync.ClearImportArtifacts(ctx, payload.AgentID, providerKey, payload.AgentSessionID, ""); err != nil {
			return bindError("session_create_failed", err)
		}
	}
	if sessionID == "" {
		directSuffix := providerKey + ":new:" + strconv.FormatInt(time.Now().UnixNano(), 10)
		if payload.AgentSessionID != "" {
			directSuffix = providerKey + ":" + payload.AgentSessionID
		}
		created, err := apiservice.SessionCreateForAgentBinding(userID, payload.AgentID, directSuffix, payload.Title)
		if err != nil {
			return bindError(classifySessionBindCreateError(err), err)
		}
		sessionID = created.SessionID
		isNew = created.IsNew
	}

	pending := bindingstore.BindingRecord{
		AgentID:      payload.AgentID,
		SessionID:    sessionID,
		ProviderKey:  providerKey,
		BindingID:    payload.AgentSessionID,
		Cwd:          payload.Cwd,
		Status:       "pending",
		WorkerStatus: "pending",
		Meta: map[string]any{
			"title":            strings.TrimSpace(payload.Title),
			"requested_cwd":    payload.Cwd,
			"agent_session_id": payload.AgentSessionID,
		},
	}
	versionedImport := acpImport || restricted && payload.AgentSessionID != ""
	if versionedImport {
		if ok, err := bindingstore.ReserveCLIImport(ctx, pending); err != nil {
			return bindError("session_create_failed", err)
		} else if !ok {
			return bindError("invalid_agent_session", errors.New("existing workspace differs from this import"))
		}
	} else if err := bindingstore.UpsertBinding(ctx, pending); err != nil {
		logger.L.Warnf("agent_session_bind: pending upsert failed agent=%d session=%s provider=%s binding=%s err=%v",
			payload.AgentID, sessionID, providerKey, payload.AgentSessionID, err)
		if payload.AgentSessionID != "" {
			if record, found, loadErr := bindingstore.LoadBindingByProvider(ctx, payload.AgentID, providerKey, payload.AgentSessionID); loadErr == nil && found {
				sessionID = record.SessionID
			} else {
				return bindError("session_create_failed", err)
			}
		} else {
			return bindError("session_create_failed", err)
		}
	}
	// 导入已有 provider 会话时显式登记一次性导入意图。这行状态记录是历史同步
	// 的唯一门禁:没有它的绑定(普通聊天/新建会话)永不导入;它一旦 completed,
	// 增量同步永久停止,后续轮次由 live 通道负责,避免把 live 消息重复导一遍。
	if payload.AgentSessionID != "" {
		seedImportIntentIfAbsent(ctx, agentsync.SyncIdentity{
			AgentID:     payload.AgentID,
			OwnerID:     userID,
			SessionID:   sessionID,
			ProviderKey: providerKey,
			BindingID:   payload.AgentSessionID,
			SyncRunID:   agentsync.NewSyncRunID(),
		})
	}

	actorID := strconv.FormatInt(userID, 10)
	// 按请求者 userID 作为 owner 精确路由（agent 共享多连接物理隔离）。
	bindResp, err := mgr.SendSessionBindActionAndWait(payload.AgentID, userID, sessionID, actorID, payload.Cwd, providerKey, payload.AgentSessionID)
	recordFailure := func(status string, cause error) {
		if versionedImport || plainACP {
			_, _ = bindingstore.ChangeBinding(ctx, payload.AgentID, sessionID, false, func(row *bindingstore.BindingRecord) bool {
				alreadyFailed := plainACP && row.WorkerStatus == "failed" && status == "failed"
				if row.ProviderKey != providerKey || row.Status != "pending" || (row.WorkerStatus != "pending" && !alreadyFailed) ||
					row.Cwd != payload.Cwd || row.BindingID != payload.AgentSessionID || row.Meta["cli_binding_id"] != nil ||
					plainACP && (row.Meta["requires_cli_binding_id"] == true || row.Meta["retired_cli_binding_id"] != nil) {
					return false
				}
				if row.Meta == nil {
					row.Meta = map[string]any{}
				}
				row.Status, row.WorkerStatus = status, status
				row.Meta["error"] = cause.Error()
				return true
			})
			return
		}
		failed := pending
		failed.SessionID = sessionID
		failed.Status, failed.WorkerStatus = status, status
		delete(failed.Meta, "requested_cwd")
		failed.Meta["error"] = cause.Error()
		if restricted {
			_, _ = bindingstore.FinishPendingBinding(ctx, failed)
		} else {
			_ = bindingstore.UpsertBinding(ctx, failed)
		}
	}
	if err != nil {
		code := classifySessionBindActionError(err)
		status := "failed"
		if code == "binding_pending" || code == "timeout" {
			status = "pending"
		}
		recordFailure(status, err)
		if status == "pending" {
			refreshToolbarAfterBind(ctx, userID, sessionID)
		}
		return protocol.AgentSessionBindRespPayload{
			Error:     err.Error(),
			Code:      code,
			SessionID: sessionID,
			Status:    status,
		}
	}

	bindingID := firstTrimmed(bindResp.BindingID, bindResp.AgentSessionID, payload.AgentSessionID)
	generation, _ := bindResp.Binding["cli_binding_id"].(string)
	if payload.AgentSessionID != "" && (bindingID != payload.AgentSessionID ||
		bindResp.ProviderKey != "" && bindResp.ProviderKey != providerKey ||
		versionedImport && strings.TrimSpace(generation) == "" ||
		(restricted || acpImport) && (bindResp.AgentSessionID != payload.AgentSessionID || bindResp.Cwd != payload.Cwd || bindResp.ProviderKey != providerKey)) {
		err := errors.New("connector did not confirm requested agent session")
		recordFailure("failed", err)
		return bindError("unsupported", err)
	}
	if restricted {
		providerKey = profile.Provider
		if payload.AgentSessionID == "" && providerKey != "acp" && providerKey != "zcode" {
			// Opening a workspace alone does not select a native thread.
			bindingID = ""
		}
	} else {
		providerKey = sanitizeReportedProviderKey(bindResp.ProviderKey, providerKey, payload.AgentID, sessionID)
	}
	cwd := firstTrimmed(bindResp.Cwd, payload.Cwd)
	workerStatus := firstTrimmed(bindResp.WorkerStatus, "ready")
	binding := map[string]interface{}{
		"providerKey":    providerKey,
		"bindingId":      bindingID,
		"agentSessionId": bindingID,
		"cwd":            cwd,
		"workerStatus":   workerStatus,
	}
	if !restricted && bindResp.Binding != nil {
		for k, v := range bindResp.Binding {
			binding[k] = v
		}
	}
	// The connector can publish a ready card (including models and modes)
	// before it returns the open ack. Preserve that metadata.
	meta := map[string]any{"title": strings.TrimSpace(payload.Title), "agent_session_id": bindingID}
	if (restricted || acpImport) && generation != "" {
		meta["cli_binding_id"] = generation
	}
	confirmed := bindingstore.BindingRecord{
		AgentID:      payload.AgentID,
		SessionID:    sessionID,
		ProviderKey:  providerKey,
		BindingID:    bindingID,
		Cwd:          cwd,
		Status:       "active",
		WorkerStatus: workerStatus,
		Meta:         meta,
	}
	if versionedImport {
		if err := confirmACPImport(ctx, confirmed); err != nil {
			return bindError("session_create_failed", err)
		}
	} else if restricted {
		if err := confirmCLIAppBinding(ctx, confirmed); err != nil {
			return bindError("session_create_failed", err)
		}
	} else if plainACP {
		if err := confirmPlainACP(ctx, &confirmed, payload.Cwd); err != nil {
			return bindError("session_create_failed", err)
		}
		binding["workerStatus"] = confirmed.WorkerStatus
	} else if err := bindingstore.UpsertBinding(ctx, confirmed); err != nil {
		return bindError("session_create_failed", err)
	}
	refreshToolbarAfterBind(ctx, userID, sessionID)
	return protocol.AgentSessionBindRespPayload{
		SessionID: sessionID,
		IsNew:     isNew,
		Status:    "active",
		Binding:   binding,
	}
}

// A new chat has no native ID until open completes. Ready and busy cards can
// arrive before that acknowledgement. Merge only into the original reservation.
func confirmPlainACP(ctx context.Context, ack *bindingstore.BindingRecord, requested string) error {
	applied, err := bindingstore.ChangeBinding(ctx, ack.AgentID, ack.SessionID, false, func(row *bindingstore.BindingRecord) bool {
		if row.Status != "pending" || row.ProviderKey != "acp" || ack.ProviderKey != row.ProviderKey ||
			row.Cwd == "" || (row.Cwd != requested && row.Cwd != ack.Cwd) ||
			(row.BindingID != "" && row.BindingID != ack.BindingID) ||
			row.Meta["requires_cli_binding_id"] == true || row.Meta["cli_binding_id"] != nil ||
			row.Meta["retired_cli_binding_id"] != nil || row.WorkerStatus == "stopped" || row.WorkerStatus == "failed" {
			return false
		}
		if row.Meta == nil {
			row.Meta = map[string]any{}
		}
		for key, value := range ack.Meta {
			if value != "" {
				row.Meta[key] = value
			}
		}
		delete(row.Meta, "requested_cwd")
		delete(row.Meta, "error")
		row.Status, row.BindingID, row.Cwd = "active", ack.BindingID, ack.Cwd
		if row.WorkerStatus == "pending" || row.WorkerStatus == "" || row.WorkerStatus == "starting" {
			row.WorkerStatus = ack.WorkerStatus
		}
		ack.WorkerStatus = row.WorkerStatus
		return true
	})
	if err != nil {
		return err
	}
	if !applied {
		return errors.New("ACP workspace changed during open")
	}
	return nil
}

func confirmACPImport(ctx context.Context, confirmed bindingstore.BindingRecord) error {
	applied, err := bindingstore.ChangeBinding(ctx, confirmed.AgentID, confirmed.SessionID, false, func(current *bindingstore.BindingRecord) bool {
		if current.Status == "unbound" || current.Status == "deleted" || confirmed.ProviderKey != current.ProviderKey || current.BindingID != confirmed.BindingID || current.Cwd != confirmed.Cwd {
			return false
		}
		id, _ := confirmed.Meta["cli_binding_id"].(string)
		previous, _ := current.Meta["cli_binding_id"].(string)

		if strings.TrimSpace(id) == "" || previous != "" && previous != id || current.Retired(id) {
			return false
		}
		if current.Meta == nil {
			current.Meta = map[string]any{}
		}
		for k, v := range confirmed.Meta {
			if k == "title" && v == "" {
				continue
			}
			current.Meta[k] = v
		}
		delete(current.Meta, "requested_cwd")
		delete(current.Meta, "error")
		current.Status = "active"
		if current.WorkerStatus == "pending" || current.WorkerStatus == "" {
			current.WorkerStatus = confirmed.WorkerStatus
		}
		return true
	})
	if err != nil {
		return err
	}
	if !applied {
		return errors.New("ACP workspace changed during binding")
	}
	return nil
}

func confirmCLIAppBinding(ctx context.Context, confirmed bindingstore.BindingRecord) error {
	written, err := bindingstore.FinishPendingBinding(ctx, confirmed)
	if err != nil || written {
		return err
	}
	// A ready card may arrive before this reply. Do not replace its model
	// snapshot, native ID or worker state, even if the path is unchanged.
	current, found, err := bindingstore.LoadBinding(ctx, confirmed.AgentID, confirmed.SessionID)
	if err != nil {
		return err
	}
	id, _ := confirmed.Meta["cli_binding_id"].(string)
	currentID, _ := current.Meta["cli_binding_id"].(string)
	if !found || current.ProviderKey != confirmed.ProviderKey || current.Cwd != confirmed.Cwd || currentID != id ||
		confirmed.BindingID != "" && confirmed.BindingID != current.BindingID {
		return errors.New("CLI workspace changed during binding")
	}
	return nil
}

// refreshToolbarAfterBind pushes a fresh agent toolbar snapshot to the user
// right after a session bind, so the toolbar shows up without re-entering the
// session. The other binding-write paths (update_binding_card from the
// connector, toolbar local-action results) already refresh on write; the
// user-initiated bind path was the one gap.
func refreshToolbarAfterBind(ctx context.Context, userID int64, sessionID string) {
	svc := agenttoolbar.GetGlobal()
	if svc == nil || userID <= 0 || strings.TrimSpace(sessionID) == "" {
		return
	}
	_ = svc.RefreshSession(ctx, userID, sessionID, "session_bind")
}

func bindError(code string, err error) protocol.AgentSessionBindRespPayload {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	return protocol.AgentSessionBindRespPayload{Error: msg, Code: code}
}

func classifySessionBindCreateError(err error) string {
	switch {
	case errors.Is(err, apiservice.ErrMemberAgentNotFound):
		return "agent_not_found"
	case errors.Is(err, apiservice.ErrMemberAgentNotOwned), errors.Is(err, apiservice.ErrMemberAgentUnavailable):
		return "agent_not_found"
	default:
		return "session_create_failed"
	}
}

func classifySessionBindActionError(err error) string {
	switch {
	case errors.Is(err, wsagentapi.ErrSessionBindAgentOffline):
		return "agent_offline"
	case errors.Is(err, wsagentapi.ErrSessionBindNotSupported):
		return "unsupported"
	case errors.Is(err, wsagentapi.ErrSessionBindTimeout):
		return "binding_pending"
	default:
		msg := strings.ToLower(err.Error())
		switch {
		case strings.Contains(msg, "invalid_agent_session"):
			return "invalid_agent_session"
		case strings.Contains(msg, "session_invalid_cwd"), strings.Contains(msg, "invalid cwd"), strings.Contains(msg, "path"):
			return "invalid_cwd"
		case strings.Contains(msg, "unsupported"):
			return "unsupported"
		default:
			return "session_create_failed"
		}
	}
}

// Flutter omits provider_key. Resolve the provider from the owned agent
// before creating the chat, seeding import state or dispatching open.
func sessionBindProvider(brand, requested string) (string, bool) {
	key := normalizeAgentSessionProviderKey(brand)
	requested = model.NormalizeAgentClientType(requested)
	return key, requested == "" || requested == key || requested == model.NormalizeAgentClientType(brand)
}

func normalizeAgentSessionProviderKey(value string) string {
	if p, ok := model.LookupCLIProfile(value); ok {
		return p.Provider
	}
	switch model.NormalizeAgentClientType(value) {
	case model.AgentClientTypeClaude:
		return "claude"
	case model.AgentClientTypeCodex:
		return "codex"
	case model.AgentClientTypePi:
		return "pi"
	// omp (Oh-My-Pi) reuses the pi adapter/provider bucket verbatim on the
	// connector side (adapterType "pi", session history registered under the
	// shared "pi" provider key — see grix-connector's pi/session-history.ts),
	// so it belongs in the same "pi" bucket here too, not the "acp" default
	// fallback (which would mix omp's rate limiting/session state with every
	// other unclassified ACP client).
	case model.AgentClientTypeOmp:
		return "pi"
	// deveco (Huawei DevEco Code, an opencode fork) registers its own
	// session-history reader under "deveco" on the connector side (a
	// different sqlite db than opencode's), so it needs its own bucket here
	// too rather than falling to "acp" — see grix-connector's
	// adapter/opencode/session-history.ts registerSessionHistoryReader('deveco', ...).
	case model.AgentClientTypeDeveco:
		return "deveco"
	// opencode's own session-history reader is registered under "opencode"
	// (distinct from deveco's "deveco" bucket above, even though both share
	// the connector's opencode REST adapter) — see grix-connector's
	// adapter/opencode/session-history.ts registerSessionHistoryReader('opencode', ...).
	// Falling to the "acp" default here means sync_history for opencode
	// sessions asks the connector for a reader under "acp", which doesn't
	// exist, and the sync fails outright.
	case model.AgentClientTypeOpenCode:
		return "opencode"
	// deepseek's connector adapterType is "deepseek-harness", and that's also
	// the value grix-connector's own providerKeyForAdapter() reports at
	// session-open time; its session-history reader is registered under both
	// "deepseek-harness" (primary) and "deepseek" (alias) in
	// adapter/deepseek-harness/session-history.ts, so either resolves — the
	// primary key is used here to match what the connector actually reports.
	case model.AgentClientTypeDeepSeek:
		return "deepseek-harness"
	case model.AgentClientTypeCodeWhale:
		return "codewhale"
	default:
		return "acp"
	}
}

// seedImportIntentIfAbsent 登记一次性历史导入意图。仅在状态行不存在时播种:
// 绑定重试不得把已有导入重置回 queued/cursor 0,否则重导区间会包含首次导入后
// 新增的 live 轮次,产生重复消息。
func seedImportIntentIfAbsent(ctx context.Context, ident agentsync.SyncIdentity) {
	if _, found, err := agentsync.LoadState(ctx, ident); err != nil {
		logger.L.Warnf("agent_session_bind: load import state failed agent=%d session=%s binding=%s err=%v",
			ident.AgentID, ident.SessionID, ident.BindingID, err)
	} else if !found {
		if err := agentsync.Queue(ctx, ident); err != nil {
			logger.L.Warnf("agent_session_bind: queue history import failed agent=%d session=%s binding=%s err=%v",
				ident.AgentID, ident.SessionID, ident.BindingID, err)
		}
	}
}

// bindSessionAlive reports whether the aibot session recorded on an existing
// binding can still be reused: it must belong to the requester and not be
// deleted app-side.
func bindSessionAlive(sessionID string, userID int64) bool {
	sessionID = strings.TrimSpace(sessionID)
	if appstore.DB == nil || sessionID == "" || userID <= 0 {
		return false
	}
	var count int64
	if err := appstore.DB.Model(&model.Session{}).
		Where("session_id = ? AND owner_id = ? AND is_deleted = false", sessionID, userID).
		Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}

func loadOwnedAgentForSessionBind(agentID int64, userID int64) (model.Agent, error) {
	var agent model.Agent
	if appstore.DB == nil || agentID <= 0 {
		return agent, apiservice.ErrMemberAgentNotFound
	}
	if err := appstore.DB.Select("id", "owner_id", "status", "agent_client_type").
		Where("id = ?", agentID).
		First(&agent).Error; err != nil {
		return agent, apiservice.ErrMemberAgentNotFound
	}
	if agent.OwnerID != userID {
		return agent, apiservice.ErrMemberAgentNotOwned
	}
	if agent.Status != 1 {
		return agent, apiservice.ErrMemberAgentUnavailable
	}
	return agent, nil
}

func init() {
	for _, p := range model.CLIProfiles() {
		agentSessionBindProviderKeyWhitelist[p.Provider] = true
	}
}

// agentSessionBindProviderKeyWhitelist is the exact set of values
// normalizeAgentSessionProviderKey can produce. sanitizeReportedProviderKey
// uses it to decide whether to trust the connector's own open-ack
// provider_key report (bindResp.ProviderKey) over the backend's already
// computed value.
var agentSessionBindProviderKeyWhitelist = map[string]bool{
	"claude": true, "codex": true, "pi": true, "deveco": true,
	"opencode": true, "deepseek-harness": true, "codewhale": true, "acp": true,
}

// agentSessionBindProviderKeyMaxLen matches AgentSessionBinding.ProviderKey's
// varchar(32) column.
const agentSessionBindProviderKeyMaxLen = 32

// sanitizeReportedProviderKey decides the final provider_key for the "active"
// binding write. The connector's own open-ack report is normally preferred
// over the backend's computed value (some adapters, like opencode's family,
// derive their bucket from the actual spawned command rather than the static
// client_type — see grix-connector's session-identity.ts
// providerKeyForAdapter()), but an unrecognized or oversized value is
// rejected in favor of the backend's own computation instead of being
// written through unchecked: a misbehaving or out-of-date connector build
// could otherwise put an arbitrary string into
// agent_session_bindings.provider_key, corrupting the sync_history/
// direct_key bucketing this whole column exists for.
func sanitizeReportedProviderKey(reported, computed string, agentID int64, sessionID string) string {
	reported = strings.TrimSpace(reported)
	if reported == "" {
		return computed
	}
	if len(reported) > agentSessionBindProviderKeyMaxLen || !agentSessionBindProviderKeyWhitelist[reported] {
		logger.L.Warnf("agent_session_bind: connector reported unrecognized provider_key %q agent=%d session=%s, keeping computed value %q",
			reported, agentID, sessionID, computed)
		return computed
	}
	return reported
}

func firstTrimmed(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func listedCLISession(rows []map[string]any, id, cwd string) bool {
	if id == "" || id == "__continue__" || len(id) > 255 || cwd == "" {
		return false
	}
	found := false
	for _, row := range rows {
		if row["agentSessionId"] != id {
			continue
		}
		if found || row["cwd"] != cwd || row["importable"] != true || row["aibotSessionId"] != nil && row["aibotSessionId"] != "" {
			return false
		}
		found = true
	}
	return found
}

// A lost open reply can be retried only for the same live, owned chat found
// by provider and native ID. The connector rechecks the transcript and owner.
func listedBoundCLI(rows []map[string]any, sessionID, id, cwd string) bool {
	if sessionID == "" || id == "" || id == "__continue__" || len(id) > 255 || cwd == "" {
		return false
	}
	found := false
	for _, row := range rows {
		if row["aibotSessionId"] != sessionID {
			if row["agentSessionId"] == id {
				return false
			}
			continue
		}
		if found || row["cwd"] != cwd || row["importable"] != false || row["agentSessionId"] != nil && row["agentSessionId"] != id {
			return false
		}
		found = true
	}
	return found
}
