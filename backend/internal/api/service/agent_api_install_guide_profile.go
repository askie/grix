package service

import (
	"fmt"

	"github.com/askie/grix/backend/internal/model"
)

// Product documentation is also available to owners on manual-only hosts.
// The running connector's install catalog determines one-click support.
var profileSetupURLs = map[string]string{
	"kilo":         "https://kilo.ai/docs/code-with-ai/platforms/cli",
	"mimo":         "https://github.com/XiaomiMiMo/awesome-mimo-agent/blob/main/docs/mimo_code.md",
	"autohand":     "https://github.com/autohandai/code-cli",
	"vibe":         "https://github.com/mistralai/mistral-vibe",
	"goose":        "https://goose-docs.ai/docs/getting-started/installation/",
	"auggie":       "https://docs.augmentcode.com/cli/overview",
	"cline":        "https://docs.cline.bot/getting-started/installing-cline",
	"devin":        "https://docs.devin.ai/cli/index",
	"droid":        "https://docs.factory.com/droid-cli/quickstart",
	"prime-agent":  "https://github.com/PrimeIntellect-ai/prime-agent",
	"jcode":        "https://github.com/1jehuang/jcode",
	"ante":         "https://github.com/AntigmaLabs/ante",
	"muse":         "https://dev.meta.ai/products/muse-code",
	"zcode":        "https://github.com/zai-org/ZCode",
	"amp":          "https://ampcode.com/news/npm-package-changes",
	"command-code": "https://commandcode.ai/docs/quickstart",
	"openclaude":   "https://github.com/Twigpine/openclaude",
	"continue":     "https://docs.continue.dev/cli/quickstart",
	"aider":        "https://aider.chat/docs/install.html",
	"rovodev":      "https://support.atlassian.com/rovo/docs/install-and-run-rovo-dev-cli-on-your-device/",
}

// Command is a human-readable reference (sometimes several commands and
// version constraints), never a shell command or an adapter override.
func cliProfileGuide(p model.CLIProfile) agentAPIInstallGuideDef {
	intro, task := localizedGuideText{}, localizedGuideText{}
	for lang, text := range profileGuideTexts {
		intro[lang] = p.Name + " · " + text.notice + "\n" + p.Command
		task[lang] = fmt.Sprintf("%s\n%s\n\n%s\n%s\n\n%s\n%s\n\n%s\n%s",
			intro[lang], profileSetupURLs[p.ID], text.check, connectorInstallCommand,
			text.merge, connectorConfigEntry(p.ID), text.verify,
			`GET http://127.0.0.1:19580/api/agents  (~/.grix/data/admin-port)
"agentId":"{{agent_id}}" + "clientType":"`+p.ID+`" + "wsConnected":true`)
	}
	return agentAPIInstallGuideDef{
		Type: p.ID, Label: zhEn(p.Name, p.Name), Intro: intro, ContentMode: AgentAPIInstallGuideModeText,
		ContentTemplate: zhEn(connectorInstallCommand, connectorInstallCommand), CopyTemplate: task,
	}
}

var profileGuideTexts = map[string]struct{ notice, check, merge, verify string }{
	"zh": {
		"实验接入，仅限主人私聊。请在隔离工作区使用，停止输出后外部任务可能继续运行。以下是 CLI 要求，不能整行执行。",
		"核对 CLI、最低版本和辅助程序。缺失时先向我确认，再按上方官方说明安装。由我在本机登录，未登录就暂停。确认 Node.js 18+ 后安装支持该类型的连接器。",
		"按 agent_id 合并到 ~/.grix/config/agents.json 的 agents 数组，文件不存在则创建。保留其他条目，使用内置启动参数。不要输出或提交 api_key。",
		"用 grix-connector status 检查状态，未启动时用 grix-connector start，运行中用 grix-connector reload。按实际端口核对同一条记录的三个字段。连接成功后还需主人私聊验证 CLI。",
	},
	"en": {
		"Experimental, owner DMs only. Use an isolated workspace. External jobs may continue after output stops. CLI requirements below are reference only.",
		"Check the CLI version and helpers. Ask before installing missing prerequisites using the official instructions above. Wait for me to sign in locally. Check Node.js 18+ and install a compatible connector.",
		"Merge by agent_id into the agents array in ~/.grix/config/agents.json. Create if absent, preserve other entries and use built-in launch settings. Never print or commit api_key.",
		"Check grix-connector status. Use grix-connector start if stopped or grix-connector reload if running. Match all three fields on one record at the actual port. The owner must still test the CLI by DM.",
	},
	"ja": {
		"試験機能。所有者の個別チャット専用です。隔離した作業環境を使ってください。出力停止後も外部処理が続く場合があります。以下は CLI の要件です。",
		"CLI のバージョン、補助ツール、ローカルログインを確認し、不足があれば中断して報告します。Node.js 18+ を確認し対応コネクタを導入します。",
		"~/.grix/config/agents.json の agents 配列に agent_id で統合し、なければ作成します。他の項目と既定の起動設定を維持し、api_key を出力・コミットしないでください。",
		"grix-connector status で確認し、停止中は grix-connector start、稼働中は grix-connector reload を実行します。実際のポートで同じ項目の3条件を確認し、所有者が個別チャットで CLI をテストします。",
	},
	"ko": {
		"실험 기능으로 소유자 개인 채팅만 지원합니다. 격리된 작업 공간을 사용하세요. 출력 중지 후에도 외부 작업은 계속될 수 있습니다. 아래는 CLI 요구 사항입니다.",
		"CLI 버전, 보조 도구, 로컬 로그인을 확인하고 누락 시 중단하고 보고하세요. Node.js 18+ 확인 후 호환 커넥터를 설치하세요.",
		"~/.grix/config/agents.json 의 agents 배열에 agent_id 기준으로 병합하고 없으면 생성하세요. 다른 항목과 기본 실행 설정을 유지하고 api_key 를 출력하거나 커밋하지 마세요.",
		"grix-connector status 확인 후 중지 상태면 grix-connector start, 실행 중이면 grix-connector reload 를 사용하세요. 실제 포트에서 같은 항목의 세 필드를 확인한 다음 소유자가 개인 채팅으로 CLI 를 테스트하세요.",
	},
	"de": {
		"Experimentell, nur für private Chats des Eigentümers. Isolierten Arbeitsbereich verwenden. Externe Aufgaben können nach Ausgabestopp weiterlaufen. CLI-Anforderungen zur Orientierung.",
		"CLI-Version, Hilfsprogramme und lokale Anmeldung prüfen. Bei Lücken anhalten und melden. Node.js 18+ prüfen und kompatiblen Connector installieren.",
		"In ~/.grix/config/agents.json nach agent_id in agents einfügen oder aktualisieren. Bei Bedarf Datei anlegen. Andere Einträge und Startvorgaben erhalten. api_key niemals ausgeben oder einchecken.",
		"grix-connector status prüfen. Bei Stillstand grix-connector start, sonst grix-connector reload. Alle drei Felder desselben Eintrags am tatsächlichen Port prüfen. Eigentümer testet CLI im privaten Chat.",
	},
	"fr": {
		"Expérimental, messages privés du propriétaire uniquement. Utiliser un espace isolé. Les tâches externes peuvent continuer après l’arrêt de la sortie. Prérequis CLI à titre indicatif.",
		"Vérifier la version de la CLI, les outils et la connexion locale. Signaler tout manque et s’arrêter. Vérifier Node.js 18+ et installer un connecteur compatible.",
		"Fusionner par agent_id dans le tableau agents de ~/.grix/config/agents.json. Créer le fichier si nécessaire. Conserver les autres entrées et les paramètres de lancement par défaut. Ne jamais afficher ni versionner api_key.",
		"Vérifier grix-connector status. Si arrêté, utiliser grix-connector start, sinon grix-connector reload. Vérifier les trois champs de la même entrée sur le port réel. Le propriétaire teste la CLI par message privé.",
	},
	"es": {
		"Experimental, solo mensajes privados del propietario. Usa un espacio aislado. Las tareas externas pueden continuar al detener la salida. Requisitos de la CLI como referencia.",
		"Verifica la versión de la CLI, las herramientas y la sesión local. Si falta algo, detente y avisa. Comprueba Node.js 18+ e instala un conector compatible.",
		"Integra por agent_id en la lista agents de ~/.grix/config/agents.json. Crea el archivo si falta. Conserva las demás entradas y los ajustes de inicio predeterminados. No imprimas ni subas api_key a Git.",
		"Consulta grix-connector status. Si está detenido usa grix-connector start, en caso contrario grix-connector reload. Verifica los tres campos del mismo registro en el puerto real. El propietario prueba la CLI por mensaje privado.",
	},
	"pt": {
		"Experimental, apenas mensagens privadas do proprietário. Use um espaço isolado. Tarefas externas podem continuar após interromper a saída. Requisitos da CLI para referência.",
		"Confira a versão da CLI, as ferramentas e o login local. Se faltar algo, pare e avise. Verifique o Node.js 18+ e instale um conector compatível.",
		"Mescle por agent_id na lista agents de ~/.grix/config/agents.json. Crie o arquivo se necessário. Preserve as outras entradas e a inicialização padrão. Não exiba nem envie api_key ao Git.",
		"Confira grix-connector status. Se parado, use grix-connector start, caso contrário grix-connector reload. Verifique os três campos no mesmo registro na porta real. O proprietário testa a CLI por mensagem privada.",
	},
	"ru": {
		"Экспериментально, только личные сообщения владельца. Используйте изолированную рабочую папку. Внешние задачи могут продолжаться после остановки вывода. Ниже указаны требования CLI.",
		"Проверьте версию CLI, утилиты и локальный вход. Если чего-то нет, остановитесь и сообщите. Проверьте Node.js 18+ и установите совместимый коннектор.",
		"Обновите или добавьте запись по agent_id в массив agents в ~/.grix/config/agents.json. Создайте файл при необходимости. Сохраните другие записи и стандартные параметры запуска. Не выводите api_key и не добавляйте его в Git.",
		"Проверьте grix-connector status. Для запуска используйте grix-connector start, для работающего процесса grix-connector reload. Сверьте три поля одной записи на фактическом порту. Владелец проверяет CLI личным сообщением.",
	},
	"ar": {
		"تجريبي، للرسائل الخاصة بالمالك فقط. استخدم مساحة معزولة. قد تستمر المهام الخارجية بعد توقف الإخراج. متطلبات CLI التالية للرجوع إليها.",
		"تحقق من إصدار CLI والأدوات وتسجيل الدخول المحلي. توقف وأبلغ عن أي نقص. تحقق من Node.js 18+ وثبّت موصلاً متوافقاً.",
		"ادمج الإدخال حسب agent_id في مصفوفة agents في ~/.grix/config/agents.json وأنشئ الملف إن لزم. احتفظ ببقية الإدخالات وإعدادات التشغيل الافتراضية. لا تطبع api_key أو تضفه إلى Git.",
		"تحقق عبر grix-connector status واستخدم grix-connector start عند التوقف أو grix-connector reload أثناء التشغيل. طابق الحقول الثلاثة في السجل نفسه على المنفذ الفعلي. يختبر المالك CLI برسالة خاصة.",
	},
	"hi": {
		"प्रायोगिक, केवल स्वामी के निजी संदेशों के लिए। अलग कार्यक्षेत्र इस्तेमाल करें। आउटपुट रोकने पर भी बाहरी कार्य जारी रह सकते हैं। नीचे CLI की आवश्यकताएँ दी गई हैं।",
		"CLI संस्करण, सहायक टूल और स्थानीय लॉगिन जाँचें। कुछ कम हो तो रुककर बताएँ। Node.js 18+ जाँचें और संगत कनेक्टर स्थापित करें।",
		"~/.grix/config/agents.json की agents सूची में agent_id से प्रविष्टि जोड़ें या अपडेट करें। ज़रूरत पर फ़ाइल बनाएँ। अन्य प्रविष्टियाँ और डिफ़ॉल्ट लॉन्च सेटिंग रखें। api_key न दिखाएँ और न ही Git में डालें।",
		"grix-connector status जाँचें। बंद होने पर grix-connector start और चालू होने पर grix-connector reload इस्तेमाल करें। वास्तविक पोर्ट पर एक ही रिकॉर्ड के तीनों फ़ील्ड जाँचें। स्वामी निजी संदेश से CLI जाँचें।",
	},
}
