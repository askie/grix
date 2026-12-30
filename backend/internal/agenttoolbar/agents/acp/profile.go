package acp

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/askie/grix/backend/internal/agenttoolbar/agents/shared"
	"github.com/askie/grix/backend/internal/agenttoolbar/core"
	toolprotocol "github.com/askie/grix/backend/internal/agenttoolbar/protocol"
	"github.com/askie/grix/backend/internal/model"
)

// ProfilePackage exposes only the actions with connector-side confirmation.
type ProfilePackage struct{ Profile model.CLIProfile }

func (p ProfilePackage) Key() string                      { return p.Profile.ID }
func (p ProfilePackage) Match(ctx core.MatchContext) bool { return ctx.Agent.ClientType == p.Key() }

func (p ProfilePackage) Build(_ context.Context, in core.BuildInput) (toolprotocol.Snapshot, error) {
	enabled := slices.Contains(in.Runtime.Capabilities, "cli_sessions_v1") && in.Runtime.HasLocalAction("session_control")
	snap := toolprotocol.Snapshot{OmitListSessionsButton: !enabled}
	if enabled {
		if item, ok := shared.BuildSlashCommandsItem(p.Key()); ok {
			for i := range item.Commands {
				item.Commands[i].Source = "cli"
			}
			if strings.TrimSpace(in.Binding.Cwd) != "" && in.Runtime.Online && slices.Contains(in.Runtime.Capabilities, "cli_inspect_v1") {
				item.Commands = append(item.Commands,
					toolprotocol.CommandItem{ID: "/models", Name: "/models", Exec: "/models", Source: "cli", Description: "查看当前会话可用模型和推理等级"},
					toolprotocol.CommandItem{ID: "/tokens", Name: "/tokens", Exec: "/tokens", Source: "cli", Description: "查看当前会话可用的 Token 统计"},
				)
			}
			if strings.TrimSpace(in.Binding.Cwd) != "" && in.Runtime.Online && slices.Contains(in.Runtime.Capabilities, "cli_settings_view_v1") {
				item.Commands = append(item.Commands, toolprotocol.CommandItem{ID: "/settings", Name: "/settings", Exec: "/settings", Source: "cli", Description: "查看当前选择、本会话保存的参数和新会话默认值"})
			}
			if p.Profile.Provider == "acp" && !in.Run.HasActiveRun && in.Runtime.Online {
				for _, name := range []string{"help", "context", "diff", "usage", "compact", "review"} {
					if cliCommandAvailable(in.Binding.Meta["cli_commands"], name) {
						item.Commands = append(item.Commands, toolprotocol.CommandItem{ID: "/" + name, Name: "/" + name, Exec: "/" + name, Source: "cli", Description: p.Profile.Name})
					}
				}
			}
			snap.Items = append(snap.Items, item)
			snap.Visible = true
		}
	}
	if strings.TrimSpace(in.Binding.Cwd) == "" {
		return snap, nil
	}
	snap.Visible = true
	if in.Run.HasActiveRun && (in.Run.CanStop || in.Run.State == "stopping") {
		snap.Items = append(snap.Items, toolprotocol.Item{
			ItemID: "stop_output", ActionID: "stop_output", Kind: toolprotocol.ItemKindButton,
			GroupID: "run_control", Icon: "stop", Variant: "danger", Disabled: !in.Run.CanStop,
			Loading: in.Run.State == "stopping", Tooltip: stopOutputTooltip(in.Run.State),
		})
	}
	snap.Items = append(snap.Items, toolprotocol.Item{
		ItemID: "session_control", ActionID: "session_control", GroupID: "session_control",
		Icon: "status", Kind: toolprotocol.ItemKindSelect, BadgeText: shared.PathBase(in.Binding.Cwd),
		Disabled: !in.Runtime.Online || !in.Runtime.HasLocalAction("session_control"),
		Options:  []toolprotocol.Option{{OptionID: "status", Label: "查看状态"}, {OptionID: "unbind", Label: "解绑", Disabled: in.Run.HasActiveRun}},
	})
	if (p.Profile.Provider == "acp" || p.Profile.Provider == "zcode") && in.Runtime.Online {
		if item, ok := cliContextWindow(in.Binding.Meta); ok {
			snap.Items = append(snap.Items, item)
		}
	}
	if in.Run.HasActiveRun || !in.Runtime.Online {
		return snap, nil
	}
	if p.Key() == "kilo" && in.Runtime.HasLocalAction("set_mode") {
		s := shared.ModeSelect(p.Profile.Name)
		for _, o := range shared.ParseMetaOptions(in.Binding.Meta, "available_modes") {
			if o.OptionID == "code" || o.OptionID == "plan" {
				s.Options = append(s.Options, o)
			}
		}
		if len(s.Options) > 0 {
			s.Value = shared.MetaString(in.Binding.Meta, "mode_id")
			s.Badge = shared.OptionLabel(s.Value, s.Options)
			snap.Items = append(snap.Items, shared.BuildSelect(in, s))
		}
	}
	if in.Runtime.HasLocalAction("set_model") {
		s := shared.ModelSelect(p.Profile.Name)
		s.Options = shared.ParseMetaOptions(in.Binding.Meta, "available_models")
		if len(s.Options) > 0 {
			s.Value = shared.MetaString(in.Binding.Meta, "model_id")
			s.Badge = shared.OptionLabel(s.Value, s.Options)
			snap.Items = append(snap.Items, shared.BuildSelect(in, s))
		}
	}
	if p.supportsEffort() && in.Runtime.HasLocalAction("set_reasoning_effort") {
		s := shared.SelectSpec{
			ItemID: "select_reasoning_effort", ActionID: "select_reasoning_effort", GroupID: "effort_control",
			Icon: "spark", Placeholder: "推理力度", Agent: p.Profile.Name, Noun: "推理力度",
			LocalAction: "set_reasoning_effort", ReadyTooltip: "切换推理力度",
		}
		current := shared.MetaString(in.Binding.Meta, "reasoning_effort")
		values := []string{}
		switch raw := in.Binding.Meta["available_efforts"].(type) {
		case []any:
			for _, v := range raw {
				if label, ok := v.(string); ok {
					values = append(values, label)
				}
			}
		case []string:
			values = raw
		}
		seen := map[string]bool{}
		for _, value := range values {
			id := strings.TrimSpace(value)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			s.Options = append(s.Options, toolprotocol.Option{OptionID: id, Label: id})
			if id == current {
				s.Value = id
				s.Label = id
			}
		}
		if len(s.Options) > 0 {
			snap.Items = append(snap.Items, shared.BuildSelect(in, s))
		}
	}
	return snap, nil
}

func (p ProfilePackage) supportsEffort() bool {
	switch p.Profile.Provider {
	case "acp", "zcode", "amp", "command-code", "openclaude", "aider":
		return true
	}
	return false
}

func (p ProfilePackage) HandleAction(ctx context.Context, in core.ActionInput) (toolprotocol.ActionResult, error) {
	if in.Request.ActionID == "stop_output" {
		return handleStopOutput(in)
	}
	snap, _ := p.Build(ctx, in.BuildInput)
	for _, item := range snap.Items {
		if item.ActionID != in.Request.ActionID || item.Disabled {
			continue
		}
		for _, o := range item.Options {
			if o.OptionID != in.Request.OptionID || o.Disabled {
				continue
			}
			params := map[string]any{"session_id": in.BuildInput.Session.SessionID}
			action := "session_control"
			switch item.ActionID {
			case "session_control":
				params["verb"] = o.OptionID
			case "select_model":
				action = "set_model"
				params["model_id"] = o.OptionID
			case "select_reasoning_effort":
				action = "set_reasoning_effort"
				params["reasoning_effort"] = o.OptionID
				params["effort"] = o.OptionID
			case "select_mode":
				action = "set_mode"
				params["mode_id"] = o.OptionID
			default:
				continue
			}
			timeout := 15000
			if action != "session_control" {
				timeout = 90000 // an idle slot may first have to restore its workspace
				params["display_label"] = o.Label
			}
			return dispatch(in, action, params, timeout, toolprotocol.ActionOutcomeAcceptedNoStateChange, "已提交请求")
		}
	}
	return rejected("invalid_option", "工具栏选项无效"), nil
}

func cliCommandAvailable(raw any, name string) bool {
	switch values := raw.(type) {
	case []string:
		return slices.Contains(values, name)
	case []any:
		for _, value := range values {
			if value == name {
				return true
			}
		}
	}
	return false
}

// Derive the display from counts in the same session snapshot. Never infer
// token counts from a percentage, or treat context usage as account quota.
func cliContextWindow(meta map[string]any) (toolprotocol.Item, bool) {
	raw, _ := meta["context_window"].(map[string]any)
	count := func(key string) (float64, bool) {
		switch raw[key].(type) {
		case float64, float32, int, int64:
			n := shared.MetaFloat64(raw, key)
			return n, n >= 0 && n < 1<<53 && n == math.Trunc(n)
		}
		return 0, false
	}
	used, u := count("used")
	size, s := count("size")
	if !u || !s || size <= 0 || used > size {
		return toolprotocol.Item{}, false
	}
	pct := used / size * 100
	variant := "secondary"
	if pct >= 85 {
		variant = "warning"
	}
	return toolprotocol.Item{
		ItemID: "context_window", GroupID: "session_control", Kind: toolprotocol.ItemKindProgress,
		ActionID: "context_window", Variant: variant, Percent: pct, CenterText: shared.PercentCenterText(pct),
		ProgressDesc: "会话上下文", ProgressDetail: fmt.Sprintf("%.0f / %.0f tokens", used, size),
		Tooltip: "会话上下文用量（只读）", Disabled: true,
	}, true
}
