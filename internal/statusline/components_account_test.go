package statusline

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAccountRendersOrganizationOrPersonal(t *testing.T) {
	theme := GetTheme("graphite")
	cases := []struct {
		name     string
		contents string // "" = arquivo inexistente
		wantText string
		wantFG   Color
	}{
		{"conta de empresa mostra a organizacao", `{"oauthAccount":{"organizationName":"Familhão"}}`, "Familhão", theme.SegOf("account").FG},
		{"conta individual vira pessoal", `{"oauthAccount":{"organizationName":"eu@gmail.com's Organization"}}`, "pessoal", theme.Status.OK},
		{"sem login oauth some", `{"numStartups":3}`, "", Color{}},
		{"organizacao vazia some", `{"oauthAccount":{"organizationName":"  "}}`, "", Color{}},
		{"json invalido some", `{nao e json`, "", Color{}},
		{"sem arquivo some", "", "", Color{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.contents != "" {
				if err := os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(tc.contents), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("CLAUDE_CONFIG_DIR", dir)

			ctx := &RenderCtx{In: &Input{}, Theme: theme, Now: time.Now()}
			seg := Get("account").Render(ctx, ComponentOpts{})

			if seg.Text != tc.wantText {
				t.Fatalf("text = %q, want %q", seg.Text, tc.wantText)
			}
			if tc.wantText != "" && (seg.FG != tc.wantFG || !seg.Bold) {
				t.Fatalf("got %+v, want fg %+v bold", seg, tc.wantFG)
			}
		})
	}
}

func TestClaudeConfigFileFollowsConfigDir(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/tmp/perfil")
	if got := claudeConfigFile(); got != "/tmp/perfil/.claude.json" {
		t.Fatalf("com CLAUDE_CONFIG_DIR: got %q", got)
	}

	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("sem home")
	}
	if got := claudeConfigFile(); got != filepath.Join(home, ".claude.json") {
		t.Fatalf("sem CLAUDE_CONFIG_DIR: got %q", got)
	}
}
