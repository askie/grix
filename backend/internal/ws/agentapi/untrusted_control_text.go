package agentapi

import (
	"strings"

	"github.com/askie/grix/backend/internal/pkg/logger"
)

// untrustedControlTextPrefix 把非主人发来的控制文本改写成引用形式。
//
// 不能用空白字符：连接器解析命令前会先 trim，前导空格/换行等于没加（已安装的旧版
// 连接器都是如此）。这里的 ">" 不会被 trim，且不匹配任何命令或指令 URI 的规则，
// 所以不依赖连接器升级就能生效；agent 仍能看到访客原话。
const untrustedControlTextPrefix = "> "

// isNonOwnerSender 判断事件是否由主人以外的人发出，与审批裁决
// （tryHandleExecApprovalCommand）同一口径。
func isNonOwnerSender(evt DelegateEventPayload) bool {
	return !evt.Command && evt.SenderID > 0 && evt.OwnerID > 0 && evt.SenderID != evt.OwnerID
}

// isControlText 判断正文是否会被后端拦截器、连接器或 agent CLI 当作控制指令。
func isControlText(content string) bool {
	// JS 的 trim 会去掉 BOM（U+FEFF），Go 的不会；先删掉，两边口径才一致。
	text := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(content, "\ufeff", "")))
	// 斜杠开头：/grix 会话控制，以及各 CLI 自有的 /model、/clear、/approve 等。
	if strings.HasPrefix(text, "/") {
		return true
	}
	// OpenClaw 插件的 exec 命令不带斜杠也认。
	if fields := strings.Fields(text); len(fields) > 2 && fields[0] == "grix" && fields[1] == "exec" {
		return true
	}
	// 连接器匹配卡片 URI 前会去掉所有空白，这里同样去掉再比，避免插空格绕过。
	compact := strings.Join(strings.Fields(text), "")
	return strings.HasPrefix(compact, "grix://") || strings.HasPrefix(compact, "[[exec-approval-resolution|")
}

// NeutralizeDelegatedControlText 让托管代答里非主人发来的控制文本退化成普通消息。
//
// 托管不走访问门禁，对端可以是任何访客，因此没有会话控制权。群里直接 @agent 的成员
// 不在此列：他们已由主人在访问门禁里批准，保留原有的目录绑定与命令能力。
//
// 审批类指令例外：可处理事件交给拦截器整条吞掉（既有行为）；record_only 事件不经过
// 拦截器，必须在这里改写，否则会原样到达连接器。
func NeutralizeDelegatedControlText(evt *DelegateEventPayload) {
	if evt == nil || !isNonOwnerSender(*evt) || !isControlText(evt.Content) {
		return
	}
	if !evt.IsRecordOnly() && parseExecApprovalCommand(evt.Content).matched {
		return
	}
	logger.L.Warnf(
		"control text from non-owner neutralized session=%s agent=%d sender=%d owner=%d msg_id=%d",
		evt.SessionID, evt.AgentID, evt.SenderID, evt.OwnerID, evt.MsgID,
	)
	evt.Content = untrustedControlTextPrefix + strings.TrimSpace(evt.Content)
}
