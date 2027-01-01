package claude

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/askie/grix/backend/internal/agenttoolbar/agents/shared"
	"github.com/askie/grix/backend/internal/agenttoolbar/core"
	toolprotocol "github.com/askie/grix/backend/internal/agenttoolbar/protocol"
	"github.com/askie/grix/backend/internal/model"
)

type Package struct{}

type claudeModelOption struct {
	ID    string
	Label string
}

const (
	claudeModeApproval = "approval"
	claudeModeFullAuto = "full_auto"
)

var claudeModeOptions = []toolprotocol.Option{
	{OptionID: claudeModeFullAuto, Label: "全自动"},
	{OptionID: claudeModeApproval, Label: "审批"},
}

func New() *Package            { return &Package{} }
func (p *Package) Key() string { return model.AgentClientTypeClaude }
func (p *Package) Match(ctx core.MatchContext) bool {
	return ctx.Agent.ClientType == model.AgentClientTypeClaude
}
func (p *Package) Build(ctx context.Context, in core.BuildInput) (toolprotocol.Snapshot, error) {
	if !hasClaudeSessionBinding(in.Binding) {
		return toolprotocol.Snapshot{
			Visible: false,
			Items:   []toolprotocol.Item{},
		}, nil
	}

	items := make([]toolprotocol.Item, 0, 5)

	runState := strings.TrimSpace(in.Run.State)
	showStopOutput := in.Run.HasActiveRun && (in.Run.CanStop || runState == "stopping")
	if showStopOutput {
		items = append(items, toolprotocol.Item{
			ItemID:   "stop_output",
			GroupID:  "run_control",
			Kind:     toolprotocol.ItemKindButton,
			ActionID: "stop_output",
			Icon:     "stop",
			Variant:  "danger",
			Disabled: !in.Run.CanStop,
			Tooltip:  claudeStopOutputTooltip(runState),
			Loading:  runState == "stopping",
			Selected: runState == "stopping",
		})
	}

	sessionDisabled := !in.Runtime.Online || !in.Runtime.HasLocalAction("session_control")
	sessionTooltip := "Claude 会话操作"
	switch {
	case !in.Runtime.Online:
		sessionTooltip = "Claude 当前离线"
	case !in.Runtime.HasLocalAction("session_control"):
		sessionTooltip = "当前插件未声明 session_control"
	case strings.TrimSpace(in.Binding.Cwd) != "":
		sessionTooltip = "Claude 会话操作\n工作目录: " + strings.TrimSpace(in.Binding.Cwd)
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

	modelSelect := claudeModelSelect(in)
	modeID := normalizeClaudeModeID(metaString(in.Binding.Meta, "mode_id"))
	modeSelect := shared.ModeSelect("Claude")
	modeSelect.ReadyTooltip = "切换 Claude 执行模式并重启会话"
	modeSelect.UndeclaredTooltip = "当前插件未声明 set_mode，请升级并重启 grix-connector"
	modeSelect.Value = modeID
	modeSelect.Badge = claudeModeDisplayLabel(modeID)
	modeSelect.Options = claudeModeOptions
	usageDisabled := !in.Runtime.Online || !in.Runtime.HasLocalAction("get_session_usage")
	sessionOpts := []toolprotocol.Option{
		{OptionID: "status", Label: "查看状态"},
		{OptionID: "restart", Label: "重启会话"},
		{OptionID: "unbind", Label: "解绑"},
		{
			OptionID: "usage",
			Label:    "查看用量",
			Disabled: usageDisabled,
		},
	}

	items = append(items,
		toolprotocol.Item{
			ItemID:      "session_control",
			GroupID:     "session_control",
			Kind:        toolprotocol.ItemKindSelect,
			ActionID:    "session_control",
			Icon:        "status",
			Variant:     "secondary",
			Disabled:    sessionDisabled,
			Tooltip:     sessionTooltip,
			BadgeText:   badge,
			Placeholder: "",
			Options:     sessionOpts,
		},
	)

	rateLimitItems := buildClaudeRateLimitItems(in)
	if len(rateLimitItems) > 0 {
		items = append(items, rateLimitItems...)
	}

	items = append(items, shared.BuildSelect(in, modelSelect))

	if effortSelect, ok := claudeEffortSelect(in); ok {
		items = append(items, shared.BuildSelect(in, effortSelect))
	}

	items = append(items, shared.BuildSelect(in, modeSelect), buildClaudeContextCompactProgressItem(in))

	if len(in.Runtime.Skills) > 0 {
		items = append(items, shared.BuildSkillsItem(in.Runtime.Skills))
	}

	if item, ok := shared.BuildSlashCommandsItem("claude"); ok {
		items = append([]toolprotocol.Item{item}, items...)
	}

	if claudeSettingsBusy(in) {
		for i, item := range items {
			if isSetting(item.ActionID) {
				items[i].Disabled = true
				items[i].Tooltip = "Claude 正在运行，请完成后再切换"
			}
		}
	}
	return toolprotocol.Snapshot{
		Visible: true,
		Items:   items,
	}, nil
}
func isSetting(action string) bool {
	switch strings.TrimSpace(action) {
	case "select_model", "select_mode", "select_reasoning_effort":
		return true
	}
	return false
}
func claudeSettingsBusy(in core.BuildInput) bool {
	return in.Run.HasActiveRun || strings.TrimSpace(in.Binding.WorkerStatus) == "busy"
}

func (p *Package) HandleAction(ctx context.Context, in core.ActionInput) (toolprotocol.ActionResult, error) {
	if claudeSettingsBusy(in.BuildInput) && isSetting(in.Request.ActionID) {
		return toolprotocol.ActionResult{Outcome: toolprotocol.ActionOutcomeRejected, Code: "agent_busy", Message: "Claude 正在运行，请完成后再切换"}, nil
	}
	switch strings.TrimSpace(in.Request.ActionID) {
	case "stop_output":
		return handleStopOutput(in)
	case "session_control":
		return handleSessionControl(in)
	case "get_session_usage":
		return handleGetSessionUsage(in)
	case "get_rate_limits", "provider_quota_five_hour", "provider_quota_weekly_limit", "provider_quota_balance":
		return handleGetRateLimits(in)
	case "select_model":
		return handleClaudeSelectModel(in)
	case "select_reasoning_effort":
		return handleClaudeSelectReasoningEffort(in)
	case "select_mode":
		return handleSelectMode(in)
	case "thread_compact":
		return handleClaudeCompactThread(in)
	default:
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "invalid_action",
			Message: "工具栏动作无效",
		}, nil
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

func handleSessionControl(in core.ActionInput) (toolprotocol.ActionResult, error) {
	optionID := strings.TrimSpace(in.Request.OptionID)

	switch optionID {
	case "status", "restart", "stop", "unbind":
	case "usage":
		return handleGetSessionUsage(in)
	default:
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "invalid_option",
			Message: "工具栏选项无效",
		}, nil
	}
	if !in.BuildInput.Runtime.Online {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "agent_offline",
			Message: "当前 agent 不在线",
		}, nil
	}
	if !in.BuildInput.Runtime.HasLocalAction("session_control") {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "local_action_unavailable",
			Message: "当前 agent 未声明 session_control",
		}, nil
	}
	params := map[string]any{
		"session_id": in.BuildInput.Session.SessionID,
		"verb":       optionID,
	}
	timeoutMs := 15_000
	msg := "已提交会话操作"
	if optionID == "restart" {
		params["display_label"] = "重启"
		timeoutMs = 30_000
		msg = "已提交重启请求"
	}
	return dispatchLocalAction(in, "session_control", params, timeoutMs, msg)
}

func handleClaudeSelectModel(in core.ActionInput) (toolprotocol.ActionResult, error) {
	modelID := strings.TrimSpace(in.Request.OptionID)
	if modelID == "" {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "invalid_option",
			Message: "未选择模型",
		}, nil
	}
	if item := shared.BuildSelect(in.BuildInput, claudeModelSelect(in.BuildInput)); item.Disabled {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "action_unavailable",
			Message: item.Tooltip,
		}, nil
	}
	return dispatchLocalAction(in, "set_model", map[string]any{
		"session_id": in.BuildInput.Session.SessionID,
		"model_id":   modelID,
	}, 15_000, "已提交模型切换请求")
}

func handleClaudeSelectReasoningEffort(in core.ActionInput) (toolprotocol.ActionResult, error) {
	effort := strings.ToLower(strings.TrimSpace(in.Request.OptionID))
	if effort == "" {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "invalid_option",
			Message: "未选择推理力度",
		}, nil
	}
	effortOptions := buildClaudeEffortOptions(in.BuildInput.Binding.Meta)
	effortSelect, _ := claudeEffortSelect(in.BuildInput)
	if item := shared.BuildSelect(in.BuildInput, effortSelect); item.Disabled {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "action_unavailable",
			Message: item.Tooltip,
		}, nil
	}
	if !hasClaudeEffortOption(effort, effortOptions) {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "invalid_option",
			Message: "工具栏选项无效",
		}, nil
	}

	// effort 是 Claude 的 canonical 参数；reasoning_effort 保留给旧 connector。
	// auto 由 connector 解释为清除覆盖并回到模型默认，不在 aibot 侧保存业务状态。
	return dispatchLocalAction(in, "set_reasoning_effort", map[string]any{
		"session_id":       in.BuildInput.Session.SessionID,
		"effort":           effort,
		"reasoning_effort": effort,
	}, 15_000, "已提交推理力度切换请求")
}

func handleSelectMode(in core.ActionInput) (toolprotocol.ActionResult, error) {
	modeID := normalizeClaudeModeID(in.Request.OptionID)
	if modeID == "" {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "invalid_option",
			Message: "未选择模式",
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
	return dispatchLocalAction(in, "set_mode", map[string]any{
		"session_id":    in.BuildInput.Session.SessionID,
		"mode_id":       modeID,
		"display_label": claudeModeDisplayLabel(modeID),
	}, 15_000, "已提交模式切换请求")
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
	return dispatchLocalAction(in, "get_session_usage", map[string]any{
		"session_id": in.BuildInput.Session.SessionID,
	}, 20_000, "已提交用量查询请求")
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
		Outcome: toolprotocol.ActionOutcomeAcceptedNoStateChange,
		Code:    "accepted",
		Message: message,
	}, nil
}

func buildClaudeEffortOptions(meta map[string]any) []claudeModelOption {
	if meta == nil {
		return nil
	}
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

	opts := make([]claudeModelOption, 0, len(efforts))
	seen := make(map[string]struct{}, len(efforts))
	for _, rawEffort := range efforts {
		effort, ok := rawEffort.(string)
		if !ok {
			continue
		}
		effort = strings.ToLower(strings.TrimSpace(effort))
		if effort == "" {
			continue
		}
		if _, exists := seen[effort]; exists {
			continue
		}
		seen[effort] = struct{}{}
		opts = append(opts, claudeModelOption{
			ID:    effort,
			Label: claudeEffortDisplayLabel(effort),
		})
	}
	return opts
}

func claudeCurrentEffort(meta map[string]any) string {
	if meta != nil {
		if _, ok := meta["effort"]; ok {
			return strings.ToLower(strings.TrimSpace(metaString(meta, "effort")))
		}
	}
	return strings.ToLower(strings.TrimSpace(metaString(meta, "reasoning_effort")))
}

func resolveClaudeEffortID(currentEffort string, options []claudeModelOption) string {
	currentEffort = strings.ToLower(strings.TrimSpace(currentEffort))
	for _, option := range options {
		if strings.EqualFold(option.ID, currentEffort) {
			return option.ID
		}
	}
	if len(options) > 0 {
		return options[0].ID
	}
	return ""
}

func resolveClaudeEffortLabel(currentEffort string, options []claudeModelOption) string {
	currentEffort = strings.ToLower(strings.TrimSpace(currentEffort))
	for _, option := range options {
		if strings.EqualFold(option.ID, currentEffort) {
			return option.Label
		}
	}
	if len(options) > 0 {
		return options[0].Label
	}
	return "推理力度"
}

func hasClaudeEffortOption(effort string, options []claudeModelOption) bool {
	for _, option := range options {
		if strings.EqualFold(option.ID, strings.TrimSpace(effort)) {
			return true
		}
	}
	return false
}

func claudeEffortDisplayLabel(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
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
	case "auto":
		return "自动"
	default:
		return strings.TrimSpace(effort)
	}
}

func toClaudeProtocolOptions(options []claudeModelOption) []toolprotocol.Option {
	out := make([]toolprotocol.Option, 0, len(options))
	for _, option := range options {
		out = append(out, toolprotocol.Option{
			OptionID: option.ID,
			Label:    option.Label,
		})
	}
	return out
}

func normalizeClaudeModeID(value string) string {
	switch strings.TrimSpace(strings.ToLower(value)) {
	case "approval":
		return claudeModeApproval
	default:
		return claudeModeFullAuto
	}
}

func claudeModeDisplayLabel(modeID string) string {
	if normalizeClaudeModeID(modeID) == claudeModeFullAuto {
		return "全自动"
	}
	return "审批"
}

func metaString(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	value, ok := meta[key]
	if !ok || value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("%v", value))
}

func claudeStopOutputTooltip(runState string) string {
	if strings.TrimSpace(runState) == "stopping" {
		return "正在停止当前输出"
	}
	return "停止当前输出"
}

func hasClaudeSessionBinding(binding core.BindingInfo) bool {
	return strings.TrimSpace(binding.BindingID) != "" ||
		strings.TrimSpace(binding.Cwd) != ""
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

type claudeRateLimitWindow struct {
	UsedPercentage float64
	ResetsAt       int64
}

type claudeModelScopedRateLimit struct {
	DisplayName    string
	UsedPercentage float64
	ResetsAt       int64
}

func buildClaudeRateLimitItems(in core.BuildInput) []toolprotocol.Item {
	if !in.Runtime.Online || !in.Runtime.HasLocalAction("get_rate_limits") {
		return nil
	}
	var items []toolprotocol.Item
	// 官方 5H/7D 窗口、modelScoped、credits、extra_limits、provider_quota 各自独立渲染：
	// 中转模式下 connector 只发 provider_quota 余额、不发 rate_limits,
	// 不能用 rate_limits 缺失把其余几项一起门禁掉。
	if limits := parseClaudeRateLimits(in.Binding.Meta); limits != nil {
		// 用量为 0 的 5H/7D 限额不渲染。
		if fh, ok := limits["fiveHour"]; ok && fh.ResetsAt > 0 && fh.UsedPercentage != 0 {
			items = append(items, buildClaudeRateLimitProgressItem("rate_limit_5h", "rate_limits", "5H", "rate_limit_5h_usage", fh.UsedPercentage, fh.ResetsAt, 300))
		}
		if sd, ok := limits["sevenDay"]; ok && sd.ResetsAt > 0 && sd.UsedPercentage != 0 {
			items = append(items, buildClaudeRateLimitProgressItem("rate_limit_7d", "rate_limits", "7D", "rate_limit_7d_usage", sd.UsedPercentage, sd.ResetsAt, 10080))
		}
	}
	if modelScoped := parseClaudeModelScopedRateLimits(in.Binding.Meta); len(modelScoped) > 0 {
		seenIDs := make(map[string]int, len(modelScoped))
		for i, ms := range modelScoped {
			if ms.ResetsAt <= 0 || ms.UsedPercentage == 0 {
				continue
			}
			slug := modelScopedSlug(ms.DisplayName, i)
			baseID := "rate_limit_model_" + slug
			itemID := baseID
			if count := seenIDs[baseID]; count > 0 {
				itemID = fmt.Sprintf("%s_%d", baseID, count)
			}
			seenIDs[baseID]++
			centerText := modelScopedCenterText(ms.DisplayName)
			desc := fmt.Sprintf("%s 周限额", ms.DisplayName)
			items = append(items, buildClaudeRateLimitProgressItem(
				itemID, "rate_limits", centerText, desc, ms.UsedPercentage, ms.ResetsAt, 10080,
			))
		}
	}

	// provider_quota —— 中转(Grix 网关)余额等,与 deepseek/kimi 等 agent 同一通道。
	items = append(items, shared.BuildProviderQuotaItems(shared.ParseProviderQuota(in.Binding.Meta), true)...)

	// Credits — agent-agnostic key from meta["credits"]
	if credits := shared.ParseCredits(in.Binding.Meta); credits != nil && credits.ShouldShow() {
		items = append(items, buildClaudeCreditsItem(credits))
	}

	// Extra limits — agent-agnostic key from meta["extra_limits"]
	if extras := shared.ParseExtraLimits(in.Binding.Meta); len(extras) > 0 {
		for i, extra := range extras {
			if extra.Label == "" || extra.UsedPercent == 0 {
				continue
			}
			itemID := fmt.Sprintf("rate_limit_extra_%d", i)
			centerText := shared.PercentCenterText(extra.UsedPercent)
			items = append(items, buildClaudeRateLimitProgressItem(
				itemID, "rate_limits", centerText, extra.Label, extra.UsedPercent, 0, extra.WindowMinutes,
			))
			items[len(items)-1].ProgressDetail = strings.TrimSpace(extra.ResetsAt)
		}
	}

	return items
}

func buildClaudeCreditsItem(credits *shared.CreditsInfo) toolprotocol.Item {
	centerText := ""
	detail := ""
	if credits.Unlimited {
		centerText = "∞"
		detail = "无限额度"
	} else if credits.Balance != nil {
		centerText = fmt.Sprintf("%.1f", *credits.Balance)
		detail = fmt.Sprintf("剩余 %.1f", *credits.Balance)
	}
	return toolprotocol.Item{
		ItemID:         "account_credits",
		GroupID:        "rate_limits",
		Kind:           toolprotocol.ItemKindProgress,
		ActionID:       "get_rate_limits",
		Variant:        "secondary",
		Percent:        0,
		CenterText:     centerText,
		ProgressDesc:   "账户额度",
		ProgressDetail: detail,
		LocalAction:    "get_rate_limits",
	}
}

func buildClaudeRateLimitProgressItem(itemID, groupID, centerText, descPrefix string, percent float64, resetsAt int64, windowMinutes float64) toolprotocol.Item {
	progressDetail := ""
	if resetsAt > 0 {
		progressDetail = fmt.Sprintf("%d", resetsAt)
	}
	return toolprotocol.Item{
		ItemID:                itemID,
		GroupID:               groupID,
		Kind:                  toolprotocol.ItemKindProgress,
		ActionID:              "get_rate_limits",
		Variant:               "secondary",
		Percent:               percent,
		CenterText:            centerText,
		ProgressDesc:          descPrefix,
		ProgressDetail:        progressDetail,
		ProgressWindowMinutes: windowMinutes,
		LocalAction:           "get_rate_limits",
	}
}

func parseClaudeRateLimits(meta map[string]any) map[string]claudeRateLimitWindow {
	if meta == nil {
		return nil
	}
	raw, ok := meta["rate_limits"]
	if !ok || raw == nil {
		return nil
	}
	limitsMap, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if parseNumber(limitsMap["sampledAt"]) <= 0 {
		return nil
	}
	result := make(map[string]claudeRateLimitWindow, 2)
	for _, key := range []string{"fiveHour", "sevenDay"} {
		entry := nestedMap(limitsMap, key, toSnakeCaseKey(key))
		if len(entry) == 0 {
			continue
		}
		pct := parseNumber(entry["usedPercentage"])
		if pct <= 0 {
			pct = parseNumber(entry["used_percent"])
		}
		if pct <= 0 {
			pct = parseNumber(entry["used_percentage"])
		}
		resetsAt := parseNumber(entry["resetsAt"])
		if resetsAt <= 0 {
			resetsAt = parseNumber(entry["resets_at"])
		}
		if resetsAt <= 0 {
			continue
		}
		result[key] = claudeRateLimitWindow{
			UsedPercentage: pct,
			ResetsAt:       int64(resetsAt),
		}
	}
	return result
}

func parseClaudeModelScopedRateLimits(meta map[string]any) []claudeModelScopedRateLimit {
	if meta == nil {
		return nil
	}
	raw, ok := meta["rate_limits"]
	if !ok || raw == nil {
		return nil
	}
	limitsMap, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if parseNumber(limitsMap["sampledAt"]) <= 0 {
		return nil
	}
	rawScoped := limitsMap["modelScoped"]
	if rawScoped == nil {
		rawScoped = limitsMap["model_scoped"]
	}
	list, ok := rawScoped.([]any)
	if !ok || len(list) == 0 {
		return nil
	}
	out := make([]claudeModelScopedRateLimit, 0, len(list))
	for _, rawItem := range list {
		entry, ok := rawItem.(map[string]any)
		if !ok || len(entry) == 0 {
			continue
		}
		displayName := strings.TrimSpace(firstNonEmptyString(entry["displayName"], entry["display_name"]))
		if displayName == "" {
			continue
		}
		pct := parseNumber(entry["usedPercentage"])
		if pct <= 0 {
			pct = parseNumber(entry["used_percentage"])
		}
		if pct <= 0 {
			pct = parseNumber(entry["usedPercent"])
		}
		if pct <= 0 {
			pct = parseNumber(entry["utilization"])
		}
		resetsAt := parseClaudeResetTime(entry["resetsAt"])
		if resetsAt <= 0 {
			resetsAt = parseClaudeResetTime(entry["resets_at"])
		}
		if resetsAt <= 0 || pct <= 0 {
			continue
		}
		out = append(out, claudeModelScopedRateLimit{
			DisplayName:    displayName,
			UsedPercentage: pct,
			ResetsAt:       resetsAt,
		})
	}
	return out
}

func parseClaudeResetTime(v any) int64 {
	if v == nil {
		return 0
	}
	if num := parseNumber(v); num > 0 {
		if num >= 1_000_000_000_000 {
			return int64(num / 1000)
		}
		return int64(num)
	}
	s, ok := v.(string)
	if !ok {
		return 0
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, trimmed); err == nil && parsed.Unix() > 0 {
			return parsed.Unix()
		}
	}
	return 0
}

func firstNonEmptyString(values ...any) string {
	for _, v := range values {
		if s, ok := v.(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func modelScopedSlug(displayName string, index int) string {
	var b strings.Builder
	lastUnderscore := false
	for _, r := range strings.ToLower(strings.TrimSpace(displayName)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastUnderscore = false
		} else if !lastUnderscore && b.Len() > 0 {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	slug := strings.TrimSuffix(b.String(), "_")
	if slug == "" {
		return strconv.Itoa(index)
	}
	return slug
}

func modelScopedCenterText(displayName string) string {
	trimmed := strings.TrimSpace(displayName)
	if trimmed == "" {
		return "M"
	}
	runes := []rune(strings.ToUpper(trimmed))
	if len(runes) <= 2 {
		return string(runes)
	}
	return string(runes[:1])
}

func nestedMap(root map[string]any, keys ...string) map[string]any {
	for _, key := range keys {
		entry, ok := root[key].(map[string]any)
		if !ok {
			continue
		}
		return entry
	}
	return nil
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

func toSnakeCaseKey(camel string) string {
	if camel == "" {
		return ""
	}
	var b strings.Builder
	for i, r := range camel {
		if i > 0 && r >= 'A' && r <= 'Z' {
			b.WriteByte('_')
		}
		if r >= 'A' && r <= 'Z' {
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func canClaudeCompactThread(in core.BuildInput) bool {
	return in.Runtime.Online && in.Runtime.HasLocalAction("thread_compact")
}

func claudeCompactTooltip(in core.BuildInput) string {
	switch {
	case !in.Runtime.Online:
		return "Claude 当前离线"
	case !in.Runtime.HasLocalAction("thread_compact"):
		return "当前插件未声明 thread_compact"
	default:
		return "压缩当前会话上下文"
	}
}

func handleClaudeCompactThread(in core.ActionInput) (toolprotocol.ActionResult, error) {
	if !canClaudeCompactThread(in.BuildInput) {
		return toolprotocol.ActionResult{
			Outcome: toolprotocol.ActionOutcomeRejected,
			Code:    "action_unavailable",
			Message: claudeCompactTooltip(in.BuildInput),
		}, nil
	}
	return dispatchLocalAction(in, "thread_compact", map[string]any{
		"session_id": in.BuildInput.Session.SessionID,
		"actor_id":   in.BuildInput.OwnerID,
	}, claudeCompactTimeoutMs, "已提交压缩请求")
}

// claudeCompactTimeoutMs 要盖住连接器的压缩绝对上限。
// 连接器满 10 分钟仍未完成就判失败，随后最多再等 60 秒重启才把结果送回。
// 登记本地动作时还会再加 5 秒。留 12 分钟，让失败回执先到，避免卡片先写成「压缩超时」。
const claudeCompactTimeoutMs = 12 * 60 * 1000

const claudeContextWarningThreshold = 80.0

type claudeContextWindow struct {
	UsedPercentage      float64
	RemainingPercentage float64
	HasRemaining        bool
}

func parseClaudeContextWindow(meta map[string]any) claudeContextWindow {
	if meta == nil {
		return claudeContextWindow{}
	}
	raw, ok := meta["context_window"]
	if !ok || raw == nil {
		return claudeContextWindow{}
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return claudeContextWindow{}
	}
	return claudeContextWindow{
		UsedPercentage:      parseNumber(obj["usedPercentage"]),
		RemainingPercentage: parseNumber(obj["remainingPercentage"]),
		HasRemaining:        obj["remainingPercentage"] != nil,
	}
}

func buildClaudeContextCompactProgressItem(in core.BuildInput) toolprotocol.Item {
	ctx := parseClaudeContextWindow(in.Binding.Meta)
	percent := ctx.UsedPercentage
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	detail := ""
	if ctx.HasRemaining {
		detail = fmt.Sprintf("剩余 %.1f%%", ctx.RemainingPercentage)
	}
	variant := "secondary"
	if percent >= claudeContextWarningThreshold {
		variant = "warning"
	}
	return toolprotocol.Item{
		ItemID:         "thread_compact",
		GroupID:        "session_control",
		Kind:           toolprotocol.ItemKindProgress,
		ActionID:       "thread_compact",
		Variant:        variant,
		Percent:        percent,
		CenterText:     shared.PercentCenterText(percent),
		ProgressDesc:   "会话上下文",
		ProgressDetail: detail,
		Tooltip:        claudeCompactTooltip(in),
		Disabled:       !canClaudeCompactThread(in),
		LocalAction:    "thread_compact",
	}
}

// claudeModelSelect 组装模型选择器：Value 是模型 id，Label 是显示名（缺值回落清单第一项）。
func claudeModelSelect(in core.BuildInput) shared.SelectSpec {
	options := shared.ParseMetaOptions(in.Binding.Meta, "available_models")
	currentModelID := metaString(in.Binding.Meta, "model_id")
	label := shared.OptionLabel(currentModelID, options)
	if label == "" && len(options) > 0 {
		label = options[0].Label
	}
	if label == "" {
		label = "模型"
	}
	spec := shared.ModelSelect("Claude")
	spec.Placeholder = "模型"
	spec.ReadyTooltip = "切换 Claude 模型（重启会话生效）"
	spec.UndeclaredTooltip = "当前插件未声明 set_model，请升级并重启 grix-connector"
	spec.Label = label
	spec.Value = currentModelID
	spec.Options = options
	return spec
}

// claudeEffortSelect 组装推理力度选择器；当前模型未上报 available_efforts 时返回 ok=false（不展示）。
func claudeEffortSelect(in core.BuildInput) (shared.SelectSpec, bool) {
	effortOptions := buildClaudeEffortOptions(in.Binding.Meta)
	currentEffortID := resolveClaudeEffortID(claudeCurrentEffort(in.Binding.Meta), effortOptions)
	spec := shared.SelectSpec{
		ItemID:              "select_reasoning_effort",
		GroupID:             "effort_control",
		ActionID:            "select_reasoning_effort",
		Icon:                "spark",
		Placeholder:         "推理力度",
		Agent:               "Claude",
		Noun:                "推理力度",
		LocalAction:         "set_reasoning_effort",
		WaitForOptions:      true,
		ReadyTooltip:        "切换推理力度",
		UndeclaredTooltip:   "当前插件未声明 set_reasoning_effort，请升级并重启 grix-connector",
		EmptyOptionsTooltip: "当前模型不支持调整推理力度",
		Label:               resolveClaudeEffortLabel(currentEffortID, effortOptions),
		Value:               currentEffortID,
		Options:             toClaudeProtocolOptions(effortOptions),
	}
	return spec, len(effortOptions) > 0
}
