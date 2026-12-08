package statusline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// =============================================================================
// account — conta do Claude Code logada na sessão: nome da organização
// (ex: "Familhão") ou "pessoal". Serve pra quem alterna perfis com
// CLAUDE_CONFIG_DIR e precisa saber, de relance, em qual conta está.
// =============================================================================

// personalOrgSuffix é como a Anthropic nomeia a organização de uma conta
// individual: "<email>'s Organization".
const personalOrgSuffix = "'s Organization"

const personalAccountLabel = "pessoal"

type accountComp struct{}

func (accountComp) Name() string { return "account" }

func (accountComp) Render(c *RenderCtx, _ ComponentOpts) Segment {
	org, ok := loggedInOrganization(claudeConfigFile())
	if !ok {
		return Segment{}
	}
	seg := c.Theme.SegOf("account")
	if isPersonalOrganization(org) {
		return Segment{Name: "account", Text: personalAccountLabel, FG: c.Theme.Status.OK, BG: seg.BG, Bold: true}
	}
	return Segment{Name: "account", Text: org, FG: seg.FG, BG: seg.BG, Bold: true}
}

// claudeConfigFile segue a mesma regra do Claude Code: com CLAUDE_CONFIG_DIR
// o .claude.json mora dentro dele; sem, fica na home. O statusline é processo
// filho do Claude Code, então herda a variável da sessão.
func claudeConfigFile() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".claude.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude.json")
}

// loggedInOrganization devolve o nome da organização da conta OAuth.
// ok=false quando não há arquivo, JSON válido ou login OAuth (API key, gateway).
func loggedInOrganization(configFile string) (string, bool) {
	raw, err := os.ReadFile(configFile)
	if err != nil {
		return "", false
	}
	var cfg struct {
		OAuthAccount *struct {
			OrganizationName string `json:"organizationName"`
		} `json:"oauthAccount"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil || cfg.OAuthAccount == nil {
		return "", false
	}
	org := strings.TrimSpace(cfg.OAuthAccount.OrganizationName)
	return org, org != ""
}

func isPersonalOrganization(org string) bool {
	return strings.HasSuffix(org, personalOrgSuffix)
}

func init() {
	Register(accountComp{})
}
