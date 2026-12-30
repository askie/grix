package agentslashcmd

import "github.com/askie/grix/backend/internal/model"

// These commands are implemented by the connector, including for single-turn
// agents. Never assume a command from an interactive TUI also works over RPC.
func init() {
	for _, p := range model.CLIProfiles() {
		Register(p.ID, []SlashCommand{
			{Name: "/status", Description: "查看当前会话状态"},
			{Name: "/sessions", Description: "列出本机可用的会话"},
			{Name: "/stop", Description: "停止当前正在进行的输出"},
		})
	}
	registerDescriptionI18n(map[string]map[string]string{
		"列出本机可用的会话": {"en": "List available local sessions", "ja": "ローカルのセッションを一覧表示", "ko": "로컬 세션 목록 표시", "de": "Lokale Sitzungen auflisten", "fr": "Lister les sessions locales", "es": "Mostrar las sesiones locales", "pt": "Listar sessões locais", "ru": "Показать локальные сеансы", "ar": "عرض الجلسات المحلية", "hi": "स्थानीय सत्रों की सूची देखें"},
	})
}
