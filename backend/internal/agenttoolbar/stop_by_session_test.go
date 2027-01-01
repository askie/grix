package agenttoolbar_test

import (
	"context"
	"testing"
	"time"

	"github.com/askie/grix/backend/internal/agenttoolbar/agents/claude"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/codex"
	"github.com/askie/grix/backend/internal/agenttoolbar/agents/hermes"
	"github.com/askie/grix/backend/internal/agenttoolbar/core"
	"github.com/askie/grix/backend/internal/agenttoolbar/notifier"
	toolprotocol "github.com/askie/grix/backend/internal/agenttoolbar/protocol"
	toolruntime "github.com/askie/grix/backend/internal/agenttoolbar/runtime"
	"github.com/askie/grix/backend/internal/model"
)

type stopBySessionResolver struct {
	input core.BuildInput
}

func (r stopBySessionResolver) Resolve(context.Context, int64, string, int64) (core.BuildInput, error) {
	return r.input, nil
}

type stopBySessionRegistry struct {
	pkg core.Package
}

func (r stopBySessionRegistry) Resolve(core.MatchContext) core.Package { return r.pkg }

type stopBySessionCache struct {
	snapshot toolprotocol.Snapshot
}

func (c *stopBySessionCache) LoadSnapshot(context.Context, int64, string, int64) (toolprotocol.Snapshot, bool, error) {
	return c.snapshot, true, nil
}

func (c *stopBySessionCache) SaveSnapshot(_ context.Context, _ int64, snapshot toolprotocol.Snapshot) (toolprotocol.Snapshot, bool, error) {
	if snapshot.Revision == 0 {
		snapshot.Revision = 1
	}
	c.snapshot = snapshot
	return snapshot, false, nil
}

func (c *stopBySessionCache) DeleteSnapshot(context.Context, int64, string, int64) error { return nil }
func (c *stopBySessionCache) ListIndexedSessions(context.Context, int64, int64) ([]string, error) {
	return nil, nil
}
func (c *stopBySessionCache) ReserveContextWarm(context.Context, int64, int64, string, time.Duration) (bool, error) {
	return false, nil
}
func (c *stopBySessionCache) ReserveRateLimitFetch(context.Context, int64, string, time.Duration) (bool, error) {
	return false, nil
}
func (c *stopBySessionCache) ReserveAction(context.Context, int64, string, int64, string) (bool, core.ActionAck, error) {
	return true, core.ActionAck{}, nil
}
func (c *stopBySessionCache) CompleteAction(context.Context, int64, string, int64, string, core.ActionAck) error {
	return nil
}

type stopBySessionNotifier struct{}

func (stopBySessionNotifier) Sync(context.Context, int64, toolprotocol.Snapshot) error { return nil }

// 手打 /stop 走 StopOutputBySession 后，必须落到各 agent 包 stop_output 分支原本的
// 停止实现上：Claude 等走 Executor.StopOutput（下发 event_stop），Hermes 走
// Executor.SendStopText（先 /stop 文本再 event_stop）。
func TestStopOutputBySessionUsesAgentStopPath(t *testing.T) {
	cases := []struct {
		name        string
		clientType  string
		pkg         core.Package
		stopViaText bool
	}{
		{name: "claude", clientType: model.AgentClientTypeClaude, pkg: claude.New()},
		{name: "hermes", clientType: model.AgentClientTypeHermes, pkg: hermes.New(), stopViaText: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			executor := &packageTestExecutor{}
			svc := core.NewService(
				stopBySessionResolver{input: core.BuildInput{
					OwnerID: 1001,
					Session: core.SessionInfo{SessionID: "sess-1"},
					Agent: core.AgentInfo{
						AgentID:      9001,
						OwnerID:      1001,
						ProviderType: model.AgentProviderAPI,
						ClientType:   tc.clientType,
					},
					Runtime: toolruntime.Profile{Online: true, LocalActions: []string{"session_control"}},
					Binding: core.BindingInfo{Cwd: "/workspace/project"},
					Run: toolruntime.RunState{
						HasActiveRun: true,
						RunID:        "run-1",
						CanStop:      true,
						State:        "streaming",
					},
				}},
				stopBySessionRegistry{pkg: tc.pkg},
				&stopBySessionCache{},
				stopBySessionNotifier{},
				executor,
			)

			ack, err := svc.StopOutputBySession(context.Background(), 1001, "sess-1", 9001, "slash_stop:9001:7001")
			if err != nil {
				t.Fatalf("StopOutputBySession() err = %v", err)
			}
			if !ack.Accepted {
				t.Fatalf("ack = %+v, want accepted", ack)
			}

			got := executor.stopRequests
			other := executor.stopTextRequests
			if tc.stopViaText {
				got, other = executor.stopTextRequests, executor.stopRequests
			}
			if len(got) != 1 {
				t.Fatalf("stop dispatches = %d, want 1 (stopViaText=%v)", len(got), tc.stopViaText)
			}
			if len(other) != 0 {
				t.Fatalf("unexpected dispatches on the other stop path = %d, want 0", len(other))
			}
			if got[0].RunID != "run-1" || got[0].SessionID != "sess-1" || got[0].AgentID != 9001 || got[0].OwnerID != 1001 {
				t.Fatalf("stop request = %+v, want the active run of sess-1/agent 9001", got[0])
			}
		})
	}
}

func TestToolbarScopeFollowsBindingAndStopTarget(t *testing.T) {
	ctx := context.Background()
	in := selectGoldenInput("claude", selectGoldenScenario{online: true, actions: []string{"session_control", "thread_compact"}, meta: map[string]any{"cli_binding_id": "v1"}})
	r := &stopBySessionResolver{input: in}
	exec := &packageTestExecutor{}
	svc := core.NewService(r, stopBySessionRegistry{pkg: claude.New()}, &stopBySessionCache{}, stopBySessionNotifier{}, exec)
	get := func() toolprotocol.Snapshot {
		snap, err := svc.GetSnapshot(ctx, 7, "sess-1", 11)
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	click := func(s toolprotocol.Snapshot, id, event, opt string, want bool) {
		req := toolprotocol.ActionRequest{SessionID: "sess-1", TargetAgentID: 11, ToolbarID: s.ToolbarID, Revision: s.Revision, ItemID: id, ActionID: id, OptionID: opt, Event: event, ClientActionID: "click"}
		ack, err := svc.HandleAction(ctx, 7, req)
		if err != nil || ack.Accepted != want || !want && ack.Code != "toolbar_mismatch" {
			t.Fatalf("%s %v %+v", id, err, ack)
		}
	}
	first := get()
	r.input.Binding.Meta["cli_binding_id"] = "v2"
	click(first, "session_control", "select", "unbind", false)
	current := get()
	click(current, "session_control", "select", "unbind", true)
	if len(exec.localActions) != 1 || exec.localActions[0].Params["toolbar_binding"].(map[string]any)["cli_binding_id"] != "v2" {
		t.Fatal(exec.localActions)
	}
	r.input.Run = toolruntime.RunState{HasActiveRun: true, CanStop: true, RunID: "one"}
	click(current, "session_control", "select", "unbind", false)
	click(current, "thread_compact", "click", "", false)
	first = get()
	compact, ok := first.FindItem("thread_compact")
	if !ok || !compact.Disabled {
		t.Fatal("busy compact enabled")
	}
	menu, _ := first.FindItem("session_control")
	for _, opt := range menu.Options {
		if opt.OptionID == "unbind" && !opt.Disabled {
			t.Fatal("busy unbind enabled")
		}
	}
	r.input.Run.RunID = "two"
	click(first, "stop_output", "click", "", false)
	click(get(), "stop_output", "click", "", true)
	if len(exec.stopRequests) != 1 || exec.stopRequests[0].RunID != "two" {
		t.Fatal(exec.stopRequests)
	}
}

func TestLegacyCodexQueueDialogKeepsScope(t *testing.T) {
	ctx := context.Background()
	in := selectGoldenInput("codex", selectGoldenScenario{online: true, actions: []string{"session_control"}})
	in.Binding.Cwd = "/work"
	in.Run = toolruntime.RunState{HasActiveRun: true, CanStop: true, RunID: "one"}
	r := &stopBySessionResolver{input: in}
	exec := &packageTestExecutor{}
	svc := core.NewService(r, stopBySessionRegistry{pkg: codex.New()}, &stopBySessionCache{}, stopBySessionNotifier{}, exec)
	get := func(action string) toolprotocol.ActionRequest {
		snap, err := svc.GetSnapshot(ctx, 7, "sess-1", 11)
		if err != nil {
			t.Fatal(err)
		}
		wire := notifier.ToWireSnapshot(snap)
		if wire.ToolbarID != "agent-toolbar:codex:v1" {
			t.Fatal(wire.ToolbarID)
		}
		for _, item := range wire.Items {
			if item.ActionID == action {
				return toolprotocol.ActionRequest{SessionID: "sess-1", TargetAgentID: 11, ToolbarID: wire.ToolbarID, Revision: snap.Revision, ItemID: item.ItemID, ActionID: action, Event: "click", ClientActionID: action}
			}
		}
		t.Fatalf("missing %s", action)
		return toolprotocol.ActionRequest{}
	}
	check := func(req toolprotocol.ActionRequest, ok bool) {
		ack, err := svc.HandleAction(ctx, 7, req)
		if err != nil || ack.Accepted != ok || !ok && ack.Code != "toolbar_mismatch" {
			t.Fatalf("%+v %+v %v", req, ack, err)
		}
	}
	stale := get("stop_output")
	r.input.Run.RunID = "two"
	check(stale, false)
	bare := get("stop_output")
	bare.ItemID = "stop_output"
	check(bare, false)
	unbind := get("session_control")
	unbind.Event, unbind.OptionID = "select", "unbind"
	r.input.Binding.Cwd = "/other"
	check(unbind, false)
	check(get("stop_output"), true)
	if len(exec.stopRequests) != 1 || exec.stopRequests[0].RunID != "two" {
		t.Fatal(exec.stopRequests)
	}
}
