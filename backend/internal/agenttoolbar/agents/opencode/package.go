package opencode

import (
	"context"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/askie/grix/backend/internal/agenttoolbar/agents/shared"
	"github.com/askie/grix/backend/internal/agenttoolbar/core"
	toolprotocol "github.com/askie/grix/backend/internal/agenttoolbar/protocol"
	"github.com/askie/grix/backend/internal/model"
)

type Package struct{}

func New() *Package            { return &Package{} }
func (p *Package) Key() string { return model.AgentClientTypeOpenCode }
func (p *Package) Match(ctx core.MatchContext) bool {
	return ctx.Agent.ClientType == model.AgentClientTypeOpenCode
}

func (p *Package) Build(_ context.Context, in core.BuildInput) (toolprotocol.Snapshot, error) {
	if !hasOpenCodeSessionBinding(in.Binding) {
		return toolprotocol.Snapshot{
			Visible: false,
			Items:   []toolprotocol.Item{},
		}, nil
	}

	sessionDisabled := !in.Runtime.Online || !in.Runtime.HasLocalAction("session_control")
	sessionTooltip := ""
	switch {
	case !in.Runtime.Online:
		sessionTooltip = "OpenCode 当前离线"
	case !in.Runtime.HasLocalAction("session_control"):
		sessionTooltip = "当前插件未声明 session_control"
	case strings.TrimSpace(in.Binding.Cwd) != "":
		sessionTooltip = in.Binding.Cwd
	}

	badge := ""
	if cwd := strings.TrimSpace(in.Binding.Cwd); cwd != "" {
		badge = shared.PathBase(cwd)
	} else if worker := strings.TrimSpace(in.Binding.WorkerStatus); worker == "session_expired" {
		badge = "会话已过期"
	} else if worker != "" {
		badge = worker
	} else if in.Runtime.Online {
		badge = "在线"
	} else {
		badge = "离线"
	}

	usageDisabled := !in.Runtime.Online || !in.Runtime.HasLocalAction("get_session_usage")

	canStop := in.Run.HasActiveRun && in.Run.CanStop
	runState := strings.TrimSpace(in.Run.State)
	showStopOutput := in.Run.HasActiveRun && (in.Run.CanStop || runState == "stopping")

	modelOptions := shared.ParseMetaOptions(in.Binding.Meta, "available_models")
	currentModelID := shared.MetaString(in.Binding.Meta, "model_id")
	modeOptions := shared.ParseMetaOptions(in.Binding.Meta, "available_modes")
	currentModeID := shared.MetaString(in.Binding.Meta, "mode_id")

	items := []toolprotocol.Item{}

	if showStopOutput {
		items = append(items, toolprotocol.Item{
			ItemID:   "stop_output",
			GroupID:  "run_control",
			Kind:     toolprotocol.ItemKindButton,
			ActionID: "stop_output",
			Icon:     "stop",
			Variant:  "danger",
			Disabled: !canStop,
			Tooltip:  stopOutputTooltip(runState),
			Loading:  runState == "stopping",
			Selected: runState == "stopping",
		})
	}

	items = append(items, toolprotocol.Item{
		ItemID:      "session_control",
		GroupID:     "session_control",
		Kind:        toolprotocol.ItemKindSelect,
		ActionID:    "session_control",
		Icon:        "status",
		Variant:     "secondary",
		Disabled:    sessionDisabled,
		Tooltip:     sessionTooltip,
		BadgeText:   badge,
		Placeholder: "选择 OpenCode 会话操作",
		Options: []toolprotocol.Option{
			{OptionID: "status", Label: "查看状态"},
			{OptionID: "stop", Label: "停止会话"},
			{OptionID: "unbind", Label: "解绑"},
			{
				OptionID: "usage",
				Label:    "查看用量",
				Disabled: usageDisabled,
			},
		},
	})

	if len(modelOptions) > 0 || currentModelID != "" {
		modelSelect := shared.ModelSelect("OpenCode")
		modelSelect.Value = currentModelID
		modelSelect.Badge = shared.OptionLabel(currentModelID, modelOptions)
		modelSelect.Options = modelOptions
		items = append(items, shared.BuildSelect(in, modelSelect))
	}

	if effortSelect, ok := EffortSelect(in); ok {
		items = append(items, shared.BuildSelect(in, effortSelect))
	}

	if len(modeOptions) > 0 {
		modeSelect := shared.ModeSelect("OpenCode")
		modeSelect.Noun = "运行模式"
		modeSelect.Placeholder = "选择运行模式"
		modeSelect.Value = currentModeID
		modeSelect.Badge = shared.OptionLabel(currentModeID, modeOptions)
		modeSelect.Options = modeOptions
		items = append(items, shared.BuildSelect(in, modeSelect))
	}

	// 5H 留在额度组。7D 与月度跟在上下文压缩环后面：客户端按 group_id 聚合成一行，
	// 同组后出现的项会接在该行已有按钮之后。provider_quota 为空时不渲染占位。
	var quotaAfterContext []toolprotocol.Item
	if quota := shared.ParseProviderQuota(in.Binding.Meta); quota != nil {
		hasRateLimitsAction := in.Runtime.Online && in.Runtime.HasLocalAction("get_rate_limits")
		for _, item := range shared.BuildProviderQuotaItems(quota, hasRateLimitsAction) {
			if openCodeQuotaItemFollowsContext(item.ItemID) {
				item.GroupID = "session_control"
				quotaAfterContext = append(quotaAfterContext, item)
				continue
			}
			items = append(items, item)
		}
	}
	if item := buildOpenCodeContextWindowItem(in); item != nil {
		items = append(items, *item)
	}
	items = append(items, quotaAfterContext...)

	if len(in.Runtime.Skills) > 0 {
		items = append(items, shared.BuildSkillsItem(in.Runtime.Skills))
	}

	if item, ok := shared.BuildSlashCommandsItem("opencode"); ok {
		items = append([]toolprotocol.Item{item}, items...)
	}

	return toolprotocol.Snapshot{
		Visible: true,
		Items:   items,
	}, nil
}

func (p *Package) HandleAction(_ context.Context, in core.ActionInput) (toolprotocol.ActionResult, error) {
	switch strings.TrimSpace(in.Request.ActionID) {
	case "stop_output":
		return handleStopOutput(in)
	case "session_control":
		return handleSessionControl(in)
	case "get_session_usage":
		return handleGetSessionUsage(in)
	case "get_rate_limits":
		return handleGetRateLimits(in)
	case "select_model":
		return handleSelectModel(in)
	case "select_reasoning_effort":
		return HandleSelectReasoningEffort(in)
	case "select_mode":
		return handleSelectMode(in)
	default:
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "invalid_action",
			Message: "工具栏动作无效",
		}, nil
	}
}

func handleSessionControl(in core.ActionInput) (toolprotocol.ActionResult, error) {
	verb := strings.TrimSpace(in.Request.OptionID)
	log.Printf("[opencode:session_control] START verb=%q agentID=%d sessionID=%s ownerID=%d",
		verb, in.BuildInput.Agent.AgentID, in.BuildInput.Session.SessionID, in.BuildInput.OwnerID)

	switch verb {
	case "usage":
		return handleGetSessionUsage(in)
	case "status", "stop", "unbind":
	default:
		log.Printf("[opencode:session_control] REJECT invalid verb=%q", verb)
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "invalid_option",
			Message: "工具栏选项无效",
		}, nil
	}
	if !in.BuildInput.Runtime.Online {
		log.Printf("[opencode:session_control] REJECT agent offline")
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "agent_offline",
			Message: "当前 agent 不在线",
		}, nil
	}
	if !in.BuildInput.Runtime.HasLocalAction("session_control") {
		log.Printf("[opencode:session_control] REJECT local_action unavailable, declared actions: %v",
			in.BuildInput.Runtime.LocalActions)
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "local_action_unavailable",
			Message: "当前 agent 未声明 session_control",
		}, nil
	}

	log.Printf("[opencode:session_control] DISPATCH verb=%q timeout=60s", verb)
	startTime := time.Now()

	if err := in.Executor.DispatchLocalAction(context.Background(), core.LocalActionRequest{
		OwnerID:    in.BuildInput.OwnerID,
		AgentID:    in.BuildInput.Agent.AgentID,
		SessionID:  in.BuildInput.Session.SessionID,
		ActionType: "session_control",
		Params: map[string]any{
			"session_id": in.BuildInput.Session.SessionID,
			"verb":       verb,
		},
		TimeoutMs: 60_000,
	}); err != nil {
		elapsed := time.Since(startTime)
		log.Printf("[opencode:session_control] FAILED verb=%q elapsed=%v error=%v", verb, elapsed, err)
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "dispatch_failed",
			Message: err.Error(),
		}, nil
	}

	elapsed := time.Since(startTime)
	log.Printf("[opencode:session_control] SUCCESS verb=%q elapsed=%v", verb, elapsed)

	return toolprotocol.ActionResult{
		Outcome: toolprotocol.ActionOutcomeAcceptedNoStateChange,
		Code:    "accepted",
		Message: "已提交会话操作",
	}, nil
}

func handleGetSessionUsage(in core.ActionInput) (toolprotocol.ActionResult, error) {
	if !in.BuildInput.Runtime.Online {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "agent_offline",
			Message: "当前 agent 不在线",
		}, nil
	}
	if !in.BuildInput.Runtime.HasLocalAction("get_session_usage") {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "local_action_unavailable",
			Message: "当前 agent 未声明 get_session_usage",
		}, nil
	}
	if err := in.Executor.DispatchLocalAction(context.Background(), core.LocalActionRequest{
		OwnerID:    in.BuildInput.OwnerID,
		AgentID:    in.BuildInput.Agent.AgentID,
		SessionID:  in.BuildInput.Session.SessionID,
		ActionType: "get_session_usage",
		Params: map[string]any{
			"session_id": in.BuildInput.Session.SessionID,
		},
		TimeoutMs: 20_000,
	}); err != nil {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "dispatch_failed",
			Message: err.Error(),
		}, nil
	}
	return toolprotocol.ActionResult{
		Outcome: toolprotocol.ActionOutcomeAcceptedNoStateChange,
		Code:    "accepted",
		Message: "已提交用量查询请求",
	}, nil
}

func handleGetRateLimits(in core.ActionInput) (toolprotocol.ActionResult, error) {
	if !in.BuildInput.Runtime.Online {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "agent_offline",
			Message: "当前 agent 不在线",
		}, nil
	}
	if !in.BuildInput.Runtime.HasLocalAction("get_rate_limits") {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "local_action_unavailable",
			Message: "当前 agent 未声明 get_rate_limits",
		}, nil
	}
	return dispatchLocalAction(in, "get_rate_limits", map[string]any{
		"session_id": in.BuildInput.Session.SessionID,
	}, 20_000, "已提交用量查询请求")
}

// ── 会话上下文压缩剩余渲染 ──

const openCodeContextWarningThreshold = 80.0

type openCodeContextWindow struct {
	UsedPercentage      float64
	RemainingPercentage float64
	HasRemaining        bool
}

func parseOpenCodeContextWindow(meta map[string]any) openCodeContextWindow {
	if meta == nil {
		return openCodeContextWindow{}
	}
	raw, ok := meta["context_window"]
	if !ok || raw == nil {
		return openCodeContextWindow{}
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return openCodeContextWindow{}
	}
	return openCodeContextWindow{
		UsedPercentage:      parseNumber(obj["usedPercentage"]),
		RemainingPercentage: parseNumber(obj["remainingPercentage"]),
		HasRemaining:        obj["remainingPercentage"] != nil,
	}
}

func openCodeQuotaItemFollowsContext(itemID string) bool {
	switch itemID {
	case "provider_quota_weekly_limit", "provider_quota_monthly":
		return true
	default:
		return false
	}
}

func buildOpenCodeContextWindowItem(in core.BuildInput) *toolprotocol.Item {
	ctx := parseOpenCodeContextWindow(in.Binding.Meta)
	if ctx.UsedPercentage <= 0 && ctx.RemainingPercentage <= 0 {
		return nil
	}
	percent := math.Min(100, math.Max(0, ctx.UsedPercentage))
	detail := ""
	if ctx.HasRemaining {
		detail = fmt.Sprintf("剩余 %.1f%%", ctx.RemainingPercentage)
	}
	variant := "secondary"
	if percent >= openCodeContextWarningThreshold {
		variant = "warning"
	}
	return &toolprotocol.Item{
		ItemID:         "context_window",
		GroupID:        "session_control",
		Kind:           toolprotocol.ItemKindProgress,
		ActionID:       "context_window",
		Variant:        variant,
		Percent:        percent,
		CenterText:     shared.PercentCenterText(percent),
		ProgressDesc:   "会话上下文",
		ProgressDetail: detail,
	}
}

func parseNumber(v any) float64 {
	switch value := v.(type) {
	case float64:
		return value
	case float32:
		return float64(value)
	case int:
		return float64(value)
	case int64:
		return float64(value)
	case int32:
		return float64(value)
	case uint64:
		return float64(value)
	case uint32:
		return float64(value)
	case string:
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return 0
		}
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

func handleSelectModel(in core.ActionInput) (toolprotocol.ActionResult, error) {
	modelID := strings.TrimSpace(in.Request.OptionID)
	if modelID == "" {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "invalid_option",
			Message: "未选择模型",
		}, nil
	}
	if !in.BuildInput.Runtime.Online {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "agent_offline",
			Message: "当前 agent 不在线",
		}, nil
	}
	if !in.BuildInput.Runtime.HasLocalAction("set_model") {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "local_action_unavailable",
			Message: "当前 agent 未声明 set_model",
		}, nil
	}
	modelOptions := shared.ParseMetaOptions(in.BuildInput.Binding.Meta, "available_models")
	return dispatchLocalAction(in, "set_model", map[string]any{
		"session_id":    in.BuildInput.Session.SessionID,
		"model_id":      modelID,
		"display_label": shared.OptionLabel(modelID, modelOptions),
	}, 15_000, "已切换模型")
}

func handleSelectMode(in core.ActionInput) (toolprotocol.ActionResult, error) {
	modeID := strings.TrimSpace(in.Request.OptionID)
	if modeID == "" {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "invalid_option",
			Message: "未选择运行模式",
		}, nil
	}
	if !in.BuildInput.Runtime.Online {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "agent_offline",
			Message: "当前 agent 不在线",
		}, nil
	}
	if !in.BuildInput.Runtime.HasLocalAction("set_mode") {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "local_action_unavailable",
			Message: "当前 agent 未声明 set_mode",
		}, nil
	}
	modeOptions := shared.ParseMetaOptions(in.BuildInput.Binding.Meta, "available_modes")
	return dispatchLocalAction(in, "set_mode", map[string]any{
		"session_id":    in.BuildInput.Session.SessionID,
		"mode_id":       modeID,
		"display_label": shared.OptionLabel(modeID, modeOptions),
	}, 15_000, "已切换运行模式")
}

// HandleSelectReasoningEffort validates the current menu before dispatch.
func HandleSelectReasoningEffort(in core.ActionInput) (toolprotocol.ActionResult, error) {
	effort := strings.TrimSpace(in.Request.OptionID)
	if effort == "" {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "invalid_option",
			Message: "未选择推理力度",
		}, nil
	}
	effortSelect, ok := EffortSelect(in.BuildInput)
	if !ok || shared.BuildSelect(in.BuildInput, effortSelect).Disabled {
		message := shared.BuildSelect(in.BuildInput, effortSelect).Tooltip
		if !ok {
			message = "当前模型不支持调整推理力度"
		}
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "action_unavailable",
			Message: message,
		}, nil
	}
	displayLabel := ""
	for _, option := range effortSelect.Options {
		if option.OptionID == effort {
			displayLabel = option.Label
			break
		}
	}
	if displayLabel == "" {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "invalid_option",
			Message: "工具栏选项无效",
		}, nil
	}
	return dispatchLocalAction(in, "set_reasoning_effort", map[string]any{
		"session_id":       in.BuildInput.Session.SessionID,
		"reasoning_effort": effort,
		"effort":           effort,
		"display_label":    displayLabel,
	}, 15_000, "已提交推理力度切换请求")
}

// EffortSelect uses model-specific variants shared by OpenCode and DevEco.
func EffortSelect(in core.BuildInput) (shared.SelectSpec, bool) {
	options := buildOpenCodeEffortOptions(in.Binding.Meta)
	current := shared.MetaString(in.Binding.Meta, "reasoning_effort")
	if current == "" {
		current = shared.MetaString(in.Binding.Meta, "effort")
	}
	agent := "OpenCode"
	if in.Agent.ClientType == model.AgentClientTypeDeveco {
		agent = "DevEco Code"
	}
	label := "推理力度"
	selected := ""
	for _, option := range options {
		if option.OptionID == current {
			label = option.Label
			selected = current
			break
		}
	}
	return shared.SelectSpec{
		ItemID:              "select_reasoning_effort",
		GroupID:             "effort_control",
		ActionID:            "select_reasoning_effort",
		Icon:                "spark",
		Placeholder:         "推理力度",
		Agent:               agent,
		Noun:                "推理力度",
		LocalAction:         "set_reasoning_effort",
		WaitForOptions:      true,
		ReadyTooltip:        "切换推理力度",
		UndeclaredTooltip:   "当前插件未声明 set_reasoning_effort，请升级并重启 grix-connector",
		EmptyOptionsTooltip: "当前模型不支持调整推理力度",
		Label:               label,
		Value:               selected,
		Badge:               label,
		Options:             options,
	}, len(options) > 0
}

func buildOpenCodeEffortOptions(meta map[string]any) []toolprotocol.Option {
	raw, ok := meta["available_efforts"]
	if !ok || raw == nil {
		return nil
	}
	var efforts []any
	switch typed := raw.(type) {
	case []any:
		efforts = typed
	case []string:
		efforts = make([]any, len(typed))
		for i, effort := range typed {
			efforts[i] = effort
		}
	default:
		return nil
	}
	options := make([]toolprotocol.Option, 0, len(efforts))
	seen := make(map[string]struct{}, len(efforts))
	for _, rawEffort := range efforts {
		effort, ok := rawEffort.(string)
		effort = strings.TrimSpace(effort)
		if !ok || effort == "" {
			continue
		}
		if _, exists := seen[effort]; exists {
			continue
		}
		seen[effort] = struct{}{}
		options = append(options, toolprotocol.Option{OptionID: effort, Label: openCodeEffortDisplayLabel(effort)})
	}
	return options
}

func openCodeEffortDisplayLabel(effort string) string {
	switch strings.ToLower(effort) {
	case "off", "none":
		return "无"
	case "minimal":
		return "极低"
	case "low":
		return "低"
	case "medium":
		return "中"
	case "high":
		return "高"
	case "xhigh":
		return "极高"
	case "max":
		return "最大"
	case "ultra":
		return "极限"
	default:
		return effort
	}
}

func handleStopOutput(in core.ActionInput) (toolprotocol.ActionResult, error) {
	if !in.BuildInput.Run.HasActiveRun || !in.BuildInput.Run.CanStop {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "stop_unavailable",
			Message: "当前没有可停止的输出",
		}, nil
	}
	if err := in.Executor.StopOutput(context.Background(), core.StopOutputRequest{
		OwnerID:   in.BuildInput.OwnerID,
		SessionID: in.BuildInput.Session.SessionID,
		AgentID:   in.BuildInput.Agent.AgentID,
		RunID:     in.BuildInput.Run.RunID,
	}); err != nil {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "stop_failed",
			Message: err.Error(),
		}, nil
	}
	return toolprotocol.ActionResult{
		Outcome: toolprotocol.ActionOutcomeAcceptedWithImmediateRefresh,
		Code:    "accepted",
		Message: "已提交停止请求",
	}, nil
}

func dispatchLocalAction(in core.ActionInput, actionType string, params map[string]any, timeoutMs int, message string) (toolprotocol.ActionResult, error) {
	if err := in.Executor.DispatchLocalAction(context.Background(), core.LocalActionRequest{
		OwnerID:    in.BuildInput.OwnerID,
		AgentID:    in.BuildInput.Agent.AgentID,
		SessionID:  in.BuildInput.Session.SessionID,
		ActionType: actionType,
		Params:     params,
		TimeoutMs:  timeoutMs,
	}); err != nil {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "dispatch_failed",
			Message: err.Error(),
		}, nil
	}
	return toolprotocol.ActionResult{
		Outcome: toolprotocol.ActionOutcomeAcceptedWithImmediateRefresh,
		Code:    "accepted",
		Message: message,
	}, nil
}

func stopOutputTooltip(runState string) string {
	if strings.TrimSpace(runState) == "stopping" {
		return "正在停止当前输出"
	}
	return "停止当前输出"
}

func hasOpenCodeSessionBinding(binding core.BindingInfo) bool {
	return strings.TrimSpace(binding.BindingID) != "" ||
		strings.TrimSpace(binding.Cwd) != ""
}
