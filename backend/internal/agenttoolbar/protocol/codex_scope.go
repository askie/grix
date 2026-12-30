package protocol

import "strings"

const codexToolbar = "agent-toolbar:codex:v1"

// Older Flutter clients recognize the Codex queue dialog by exact toolbar ID.
// They echo item IDs verbatim, so carry the same opaque scope there instead.
func WireToolbarID(id string) string {
	if strings.HasPrefix(id, codexToolbar+":b.") || strings.HasPrefix(id, codexToolbar+":r.") {
		return codexToolbar
	}
	return id
}

func WireItemID(toolbarID, itemID string) string {
	if WireToolbarID(toolbarID) == toolbarID {
		return itemID
	}
	switch itemID {
	case "list_sessions", "browse_files", "show_queue", "skills", "slash_commands":
		return itemID
	}
	scope := strings.TrimPrefix(toolbarID, codexToolbar)
	if itemID != "stop_output" && itemID != "session_control" {
		scope, _, _ = strings.Cut(scope, ":r.")
	}
	if scope == "" {
		return itemID
	}
	return itemID + "~" + scope
}

// Keep accepting snapshots issued before the wire projection changed. A
// missing scope still fails the regular binding/run comparison.
func RestoreCodexScope(req ActionRequest) ActionRequest {
	if req.ToolbarID == codexToolbar {
		if item, suffix, ok := strings.Cut(req.ItemID, "~"); ok && (strings.HasPrefix(suffix, ":b.") || strings.HasPrefix(suffix, ":r.")) {
			req.ItemID, req.ToolbarID = item, codexToolbar+suffix
		}
	}
	return req
}
