package model

// CLIProfile describes manual, primary-owner-only connector integrations.
// Provider is the binding namespace, independent of the advertised adapter family.
type CLIProfile struct {
	ID, Name, Command, Provider string
}

var cliProfiles = []CLIProfile{
	{"kilo", "Kilo Code", "kilo acp · kilo auth login", "acp"},
	{"mimo", "Xiaomi MiMo Code", "mimo acp · mimo auth login", "acp"},
	{"autohand", "Autohand Code", "autohand --acp", "acp"},
	{"vibe", "Mistral Vibe", "vibe-acp", "acp"},
	{"goose", "Goose", "goose acp · goose configure · approve", "acp"},
	{"auggie", "Augment Auggie", "auggie --acp (>=1.2.0) · auggie auth login --headless", "acp"},
	{"cline", "Cline CLI", "cline --acp (>=3.0.66) · cline auth", "acp"},
	{"devin", "Devin CLI", "devin acp --process-model in-process · devin auth login · ask", "acp"},
	{"droid", "Factory Droid", "droid exec --output-format acp (>=0.236.0) · /login · normal", "acp"},
	{"prime-agent", "Prime Agent", "prime-agent --mode acp", "acp"},
	{"jcode", "Jcode", "jcode acp (jcode.sh)", "acp"},
	{"ante", "Ante", "ante acp + ante-acp · strict", "acp"},
	{"muse", "Meta Muse", "muse acp · muse login", "acp"},
	{"zcode", "Z.ai ZCode", "zcode app-server --stdio · zcode login", "zcode"},
	{"amp", "Amp", "amp --execute … --stream-json", "amp"},
	{"command-code", "Command Code", "command-code -p … --output-format json", "command-code"},
	{"openclaude", "OpenClaude", "openclaude -p … --output-format stream-json --verbose", "openclaude"},
	{"continue", "Continue CLI", "cn -p … --format json", "continue"},
	{"aider", "Aider", "aider --message … --no-auto-commits", "aider"},
	{"rovodev", "Atlassian Rovo Dev", "acli rovodev run …", "rovodev"},
}

func init() {
	for _, p := range cliProfiles {
		RegisterClientType(p.ID)
	}
}

func CLIProfiles() []CLIProfile { return append([]CLIProfile(nil), cliProfiles...) }

func LookupCLIProfile(id string) (CLIProfile, bool) {
	id = NormalizeAgentClientType(id)
	for _, p := range cliProfiles {
		if p.ID == id {
			return p, true
		}
	}
	return CLIProfile{}, false
}
