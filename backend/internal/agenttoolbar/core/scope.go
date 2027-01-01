package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	toolprotocol "github.com/askie/grix/backend/internal/agenttoolbar/protocol"
	"github.com/askie/grix/backend/internal/model"
)

// Flutter echoes toolbar_id even across a confirmation dialog. Codex uses
// the echoed item ID on the wire. Never send native IDs or workspace paths to the app.
func scopedToolbarID(base string, in BuildInput) string {
	b := in.Binding
	generation, _ := b.Meta["cli_binding_id"].(string)
	if b.Cwd != "" || b.BindingID != "" || generation != "" {
		base += ":b." + scopeDigest(in.Session.SessionID, in.Agent.AgentID, b.ProviderKey, b.Cwd, b.BindingID, generation)
	}
	if in.Run.HasActiveRun {
		base += ":r." + scopeDigest(in.Session.SessionID, in.Agent.AgentID, in.Run.RunID, in.Run.ComposingRef)
	}
	return base
}

func scopeDigest(values ...any) string {
	data, _ := json.Marshal(values)
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum[:16])
}

func sameActionScope(req toolprotocol.ActionRequest, current string) bool {
	old := strings.TrimSpace(req.ToolbarID)
	verb := strings.TrimSpace(req.OptionID)
	action := strings.TrimSpace(req.ActionID)
	if isStopOutputAction(req) || action == "thread_compact" ||
		action == "session_control" && (verb == "stop" || verb == "restart" || verb == "unbind") {
		return old == current
	}
	// Starting or finishing a turn does not by itself invalidate other choices.
	old, _, _ = strings.Cut(old, ":r.")
	current, _, _ = strings.Cut(current, ":r.")
	return old == current
}

// Carry the verified binding through the dispatch delay. Only workspace
// operations on a locally bound session need this optional connector guard.
type bindingExecutor struct {
	Executor
	binding BindingInfo
}

func (e bindingExecutor) DispatchLocalAction(ctx context.Context, req LocalActionRequest) error {
	b := e.binding
	if req.ActionType == "session_control" || strings.HasPrefix(req.ActionType, "set_") ||
		strings.HasPrefix(req.ActionType, "dsh_") || req.ActionType == "create_profile" || req.ActionType == "thread_compact" {
		generation, _ := b.Meta["cli_binding_id"].(string)
		req.Params = maps.Clone(req.Params)
		if req.Params == nil {
			req.Params = map[string]any{}
		}
		req.Params["session_id"] = req.SessionID
		req.Params["toolbar_binding"] = map[string]any{"cwd": b.Cwd, "cli_binding_id": generation, "native_id": b.BindingID}
	}
	return e.Executor.DispatchLocalAction(ctx, req)
}

func scopedExecutor(exec Executor, in BuildInput) Executor {
	b := in.Binding
	if exec == nil || b.Cwd == "" || in.Agent.ClientType == model.AgentClientTypeHermes || in.Agent.ClientType == model.AgentClientTypeOpenClaw {
		return exec
	}
	scoped := bindingExecutor{exec, b}
	if sender, ok := exec.(CommandTextSender); ok {
		return struct {
			bindingExecutor
			CommandTextSender
		}{scoped, sender}
	}
	return scoped
}
