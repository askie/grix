package agentapi

import (
	"context"
	"time"

	toolruntime "github.com/askie/grix/backend/internal/agenttoolbar/runtime"
	toolstore "github.com/askie/grix/backend/internal/agenttoolbar/store"
	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/pkg/logger"
)

const acpHistoryCapability = "acp_history_v1"

// Check the owner's current connector before creating a chat or reserving an import.
// The dispatch node rechecks the capability in case the connection changed.
func (m *Manager) ACPHistorySupport(agentID, ownerID int64, brand string) (online, supported bool) {
	if agentID <= 0 || ownerID <= 0 || !model.HasDiskACPHistory(brand) {
		return false, false
	}
	if conn := m.lookupConnForOwner(agentID, ownerID); conn != nil && m.isAgentConnectionAuthoritative(conn) {
		return true, conn.clientType == brand && hasDeclaredName(conn.capabilities, acpHistoryCapability)
	}
	p, ok, err := toolruntime.LoadProfileForOwner(context.Background(), agentID, ownerID)
	online = err == nil && ok && p.AgentID == agentID && p.OwnerID == ownerID && p.Online && p.LeaseUntil > time.Now().UnixMilli()
	return online, online && p.ClientType == brand && hasDeclaredName(p.Capabilities, acpHistoryCapability)
}

func acceptsNativeReplacement(brand, provider string) bool {
	switch brand {
	case model.AgentClientTypeCodex, model.AgentClientTypeOpenCode, model.AgentClientTypeDeveco:
		return provider == brand
	case model.AgentClientTypeCursor:
		return provider == brand || provider == "acp"
	default:
		return brand != model.AgentClientTypeHermes && model.IsLegacyACPClient(brand) && (provider == "acp" || provider == brand)
	}
}

// Reconcile only a live, unversioned binding. Never create a row, change a
// workspace, or replay cached worker/settings metadata on reconnect.
func (m *Manager) syncBinding(conn *agentConn, sid, cwd, status string, meta map[string]any, metadataOnly bool) bool {
	if cwd == "" || metadataOnly && !conn.isPrimary || !metadataOnly && status != "ready" || !m.isAgentConnectionAuthoritative(conn) {
		return false
	}
	restore := toolbarMetaString(meta, "outcome") == "binding_restored"
	if restore && (!metadataOnly || !model.HasDiskACPHistory(conn.clientType) || !hasDeclaredName(conn.capabilities, acpHistoryCapability)) {
		return false
	}
	applied, err := toolstore.ChangeBinding(context.Background(), conn.agentID, sid, false, func(row *toolstore.BindingRecord) bool {
		if row.Cwd != cwd || row.Status != "" && row.Status != "active" || row.Meta["requires_cli_binding_id"] == true ||
			toolbarMetaString(row.Meta, "cli_binding_id", "retired_cli_binding_id") != "" || row.Meta["plain_acp_binding"] == true {
			return false
		}
		stored := toolbarMetaString(row.Meta, "agent_session_id")
		if stored != "" && stored != row.BindingID {
			return false
		}
		if restore {
			generation := toolbarMetaString(meta, "cli_binding_id")
			if row.ProviderKey != "acp" || generation == "" || row.Retired(generation) || stored == "" ||
				stored != toolbarMetaString(meta, "acp_session_id") {
				return false
			}
			row.Meta["cli_binding_id"] = generation
			row.Meta["requires_cli_binding_id"] = true
			return true
		}
		previous, next := toolbarMetaString(meta, "previous_session_id"), toolbarMetaString(meta, "recreated_session_id")
		if !acceptsNativeReplacement(conn.clientType, row.ProviderKey) || previous == "" || next == "" || previous == next ||
			row.BindingID != "" && row.BindingID != next && row.BindingID != previous && !(metadataOnly && priorNativeID(meta, previous, row.BindingID)) {
			return false
		}
		if row.BindingID != "" && row.BindingID != next {
			if row.Meta == nil {
				row.Meta = map[string]any{}
			}
			original := row.BindingID
			row.BindingID = next
			row.Meta["agent_session_id"] = next
			for _, key := range []string{"acp_session_id", "thread_id", "codex_thread_id", "opencode_session_id", "cursor_chat_id"} {
				if row.Meta[key] == original {
					row.Meta[key] = next
				}
			}
		} else if metadataOnly {
			return false
		}
		if !metadataOnly {
			row.WorkerStatus = status
			normalizeSettingsStateMeta(meta, row.Meta, time.Now())
			row.Meta = mergeToolbarMeta(row.Meta, meta)
		}
		return true
	})
	if err != nil {
		logger.L.Warnf("binding sync failed agent=%d session=%s err=%v", conn.agentID, sid, err)
	}
	return applied
}

// An offline connector can replace a session more than once. The ordered
// list starts with the immediate predecessor and is scoped to one workspace.
func priorNativeID(meta map[string]any, previous, stored string) bool {
	ids, ok := meta["previous_session_ids"].([]any)
	if !ok || len(ids) < 2 || len(ids) > 8 || ids[0] != previous {
		return false
	}
	for _, id := range ids[1:] {
		if id == stored {
			return true
		}
	}
	return false
}
