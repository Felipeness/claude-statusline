package statusline

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// RenderCtx carrega tudo que um component precisa pra renderizar.
type RenderCtx struct {
	In      *Input       // stdin do Claude Code
	History *HistoryData // do daemon (pode ser nil — fallback graceful)
	Theme   *Theme
	Now     time.Time
}

// Segment é a unidade de output do component: texto + cores que serão
// resolvidas pelo renderer (plain / powerline / capsule).
type Segment struct {
	Name string // component name (pra debug e per-component theming)
	Text string
	FG   Color
	BG   Color
	Bold bool
}

// Empty marca segments vazios pra serem dropados sem aparecer.
func (s Segment) Empty() bool { return strings.TrimSpace(s.Text) == "" }

// Component é a interface que todos componentes implementam.
type Component interface {
	Name() string
	Render(c *RenderCtx, opts ComponentOpts) Segment
}

// ComponentMeta descreve um component pra UI (catálogo do Studio).
type ComponentMeta struct {
	Name         string `json:"name"`
	Label        string `json:"label"`
	Category     string `json:"category"` // path|git|model|context|cost|limits|history|system|gateway
	Description  string `json:"description"`
	NeedsHist    bool   `json:"needs_history"` // true → só funciona com daemon up
	HasWarnAt    bool   `json:"has_warn_at"`   // true → aceita warn_at/critical_at
	NeedsGateway bool   `json:"needs_gateway"` // true → só funciona com LLM Gateway configurado
}

// componentMetas catalogo manual — fonte de verdade pra UI.
var componentMetas = map[string]ComponentMeta{
	"cwd":            {Name: "cwd", Label: "Pasta atual", Category: "path", Description: "Caminho da pasta encurtado com ~"},
	"git":            {Name: "git", Label: "Git branch", Category: "git", Description: "Branch + dirty marker (✱) + ahead/behind"},
	"model":          {Name: "model", Label: "Modelo", Category: "model", Description: "Display name do modelo atual"},
	"context_pct":    {Name: "context_pct", Label: "Context %", Category: "context", Description: "Bar + percentual com cor por severity", HasWarnAt: true},
	"cost_session":   {Name: "cost_session", Label: "Cost session", Category: "cost", Description: "$ atual com badge vs p90 (se daemon up)", HasWarnAt: true},
	"burn_rate":      {Name: "burn_rate", Label: "Burn rate", Category: "cost", Description: "Tokens/min — requer daemon", NeedsHist: true, HasWarnAt: true},
	"cost_today":     {Name: "cost_today", Label: "Cost hoje", Category: "cost", Description: "Soma do dia inteiro — requer daemon", NeedsHist: true},
	"cost_month":     {Name: "cost_month", Label: "Cost mês", Category: "cost", Description: "Acumulado + projeção — requer daemon", NeedsHist: true},
	"context_tokens": {Name: "context_tokens", Label: "Context tokens", Category: "context", Description: "Tokens usados / tamanho da janela (227.0k/1.0M)"},
	"effort":         {Name: "effort", Label: "Esforço", Category: "model", Description: "Nível de esforço de raciocínio da sessão (esforço medium)"},
	"session_time":   {Name: "session_time", Label: "Tempo de sessão", Category: "system", Description: "Tempo de uso da sessão atual (sessão 1h23m)"},
	"rate_5h":        {Name: "rate_5h", Label: "Rate 5h", Category: "limits", Description: "Bar + % do bloco de 5h + hora do reset e quanto falta", HasWarnAt: true},
	"rate_7d":        {Name: "rate_7d", Label: "Rate 7d", Category: "limits", Description: "Bar + % do bloco semanal + dia/hora do reset e quanto falta", HasWarnAt: true},
	"session_block":  {Name: "session_block", Label: "Session block", Category: "limits", Description: "Bar grande + reset countdown destacado pro bloco de 5h", HasWarnAt: true},
	"ticket":         {Name: "ticket", Label: "Ticket", Category: "git", Description: "Auto-extrai TICKET-NNNN da branch"},
	"cluster":        {Name: "cluster", Label: "Cluster AI", Category: "history", Description: "Label do cluster AI desse projeto — requer daemon", NeedsHist: true},
	"vim_mode":       {Name: "vim_mode", Label: "Vim mode", Category: "system", Description: "NORMAL/INSERT (se vim ativado)"},
	"lines_changed":  {Name: "lines_changed", Label: "Linhas +/-", Category: "git", Description: "Linhas adicionadas/removidas na session"},
	"time":           {Name: "time", Label: "Hora", Category: "system", Description: "hh:mm atual"},
	"mcp_status":     {Name: "mcp_status", Label: "MCP status", Category: "system", Description: "Status dos MCP servers (placeholder)"},
	"auth_mode":      {Name: "auth_mode", Label: "Modo auth", Category: "system", Description: "Chip [Gateway]/[OAuth]/[API key] indicando a auth ativa da sessão", HasWarnAt: true},
	"gateway_budget": {Name: "gateway_budget", Label: "Budget gateway", Category: "gateway", Description: "R$ gasto / R$ limite (%) no LLM Gateway, 🚫 quando bloqueado — requer gateway", NeedsGateway: true, HasWarnAt: true},
	"gateway_tokens": {Name: "gateway_tokens", Label: "Tokens período", Category: "gateway", Description: "Tokens processados no período atual (todas as sessões) — requer gateway", NeedsGateway: true},
	"gateway_reset":  {Name: "gateway_reset", Label: "Reset budget", Category: "gateway", Description: "Data em que o budget zera (reset dd/mm) — requer gateway", NeedsGateway: true},
	"tokens_in":      {Name: "tokens_in", Label: "Tokens in", Category: "context", Description: "Tokens de entrada da sessão (In: 3)"},
	"tokens_out":     {Name: "tokens_out", Label: "Tokens out", Category: "context", Description: "Tokens de saída da sessão (Out: 436)"},
	"tokens_total":   {Name: "tokens_total", Label: "Tokens total", Category: "context", Description: "In + Out da sessão (Total: 439)"},
	"tokens_cache":   {Name: "tokens_cache", Label: "Tokens cache", Category: "context", Description: "Tokens lidos do prompt cache (Cache: 38.6k), some quando 0"},
}

// Metas devolve o catálogo de components em ordem alfabética.
func Metas() []ComponentMeta {
	out := make([]ComponentMeta, 0, len(componentMetas))
	for _, m := range componentMetas {
		out = append(out, m)
	}
	// ordena por categoria depois nome pra UI ficar previsível.
	sortMetas(out)
	return out
}

func sortMetas(out []ComponentMeta) {
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			less := out[j].Category < out[j-1].Category ||
				(out[j].Category == out[j-1].Category && out[j].Name < out[j-1].Name)
			if !less {
				break
			}
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
}

// registry global, populado nos init() dos arquivos de cada component.
var registry = map[string]Component{}

// Register adiciona um component ao registry. Chamado nos init() abaixo.
func Register(c Component) { registry[c.Name()] = c }

// Get devolve um component por nome (nil se não existe).
func Get(name string) Component { return registry[name] }

// AllNames lista todos components registrados (ordem não-determinística;
// usar pra catálogo na UI/preview).
func AllNames() []string {
	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	return out
}

// helper: encurta path home com ~ + corta com … se passar de maxLen.
func shortenPath(p string, maxLen int) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home) {
		p = "~" + strings.TrimPrefix(p, home)
	}
	if maxLen > 0 && len(p) > maxLen {
		// mantém o final (último diretório é o mais relevante)
		p = "…" + p[len(p)-(maxLen-1):]
	}
	return p
}

// helper: formata bar de progresso unicode (0-100).
func progressBar(pct float64, width int) string {
	if width <= 0 {
		width = 8
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := int(pct / 100.0 * float64(width))
	return strings.Repeat("▓", filled) + strings.Repeat("░", width-filled)
}

// =============================================================================
// CWD — caminho da pasta atual, encurtado.
// =============================================================================

type cwdComp struct{}

func (cwdComp) Name() string { return "cwd" }
func (cwdComp) Render(c *RenderCtx, _ ComponentOpts) Segment {
	dir := c.In.Workspace.CurrentDir
	if dir == "" {
		dir = c.In.CWD
	}
	if dir == "" {
		return Segment{}
	}
	short := shortenPath(dir, 40)
	seg := c.Theme.SegOf("cwd")
	return Segment{Name: "cwd", Text: short, FG: seg.FG, BG: seg.BG}
}

// =============================================================================
// Git — branch + dirty marker + ahead/behind. Usa info do worktree do stdin
// quando disponível, fallback pra git CLI no diretório.
// =============================================================================

type gitComp struct{}

func (gitComp) Name() string { return "git" }
func (gitComp) Render(c *RenderCtx, _ ComponentOpts) Segment {
	branch := ""
	if c.In.Worktree != nil && c.In.Worktree.Branch != "" {
		branch = c.In.Worktree.Branch
	}
	dir := c.In.Workspace.CurrentDir
	if dir == "" {
		dir = c.In.CWD
	}
	if branch == "" && dir != "" {
		branch = gitBranch(dir)
	}
	if branch == "" {
		return Segment{}
	}
	dirty := dir != "" && gitDirty(dir)
	ahead, behind := gitAheadBehind(dir)

	var b strings.Builder
	b.WriteString(branch)
	if dirty {
		b.WriteString("✱")
	}
	if ahead > 0 {
		fmt.Fprintf(&b, "↑%d", ahead)
	}
	if behind > 0 {
		fmt.Fprintf(&b, "↓%d", behind)
	}
	seg := c.Theme.SegOf("git")
	return Segment{Name: "git", Text: b.String(), FG: seg.FG, BG: seg.BG}
}

func gitBranch(dir string) string {
	if dir == "" || !isGitRepo(dir) {
		return ""
	}
	out, err := runGit(dir, 2*time.Second, "branch", "--show-current")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func gitDirty(dir string) bool {
	if dir == "" || !isGitRepo(dir) {
		return false
	}
	out, _ := runGit(dir, 2*time.Second, "status", "--porcelain")
	return strings.TrimSpace(out) != ""
}

func gitAheadBehind(dir string) (ahead, behind int) {
	if dir == "" || !isGitRepo(dir) {
		return 0, 0
	}
	out, err := runGit(dir, 2*time.Second, "rev-list", "--left-right", "--count", "@{u}...HEAD")
	if err != nil {
		return 0, 0
	}
	parts := strings.Fields(out)
	if len(parts) != 2 {
		return 0, 0
	}
	fmt.Sscanf(parts[0], "%d", &behind)
	fmt.Sscanf(parts[1], "%d", &ahead)
	return ahead, behind
}

func isGitRepo(dir string) bool {
	cur := dir
	for cur != "" {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			// raiz alcancada (/ no Unix, C:\ no Windows) — filepath.Dir
			// e idempotente em raizes
			return false
		}
		cur = parent
	}
	return false
}

// gitCommand monta um git read-only quanto a locks: sem GIT_OPTIONAL_LOCKS=0,
// um `git status` morto por timeout deixa .git/index.lock orfao.
func gitCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	return cmd
}

func runGit(dir string, timeout time.Duration, args ...string) (string, error) {
	// CommandContext mata o processo com seguranca quando o prazo estoura —
	// sem a race do Kill manual, em que cmd.Process ainda era nil se o git
	// nao tinha nascido (startup lento no Windows) e o Kill batia em ponteiro nulo.
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := gitCommand(ctx, dir, args...).Output()
	if ctx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("git timeout after %s", timeout)
	}
	return string(out), err
}

// =============================================================================
// Model — display name do modelo atual.
// =============================================================================

type modelComp struct{}

func (modelComp) Name() string { return "model" }
func (modelComp) Render(c *RenderCtx, _ ComponentOpts) Segment {
	name := c.In.Model.DisplayName
	if name == "" {
		name = c.In.Model.ID
	}
	if name == "" {
		return Segment{}
	}
	seg := c.Theme.SegOf("model")
	return Segment{Name: "model", Text: name, FG: seg.FG, BG: seg.BG}
}

// =============================================================================
// Context % — bar + percentual com cor por severity.
// =============================================================================

type contextPctComp struct{}

func (contextPctComp) Name() string { return "context_pct" }
func (contextPctComp) Render(c *RenderCtx, opts ComponentOpts) Segment {
	pct := c.In.Context.UsedPercentage
	if pct == 0 {
		return Segment{}
	}
	sev := Classify(pct, opts.WarnAt, opts.CriticalAt)
	bar := progressBar(pct, 6)
	text := fmt.Sprintf("%s%s %.0f%%", opts.LabelPrefix, bar, pct)
	seg := c.Theme.SegOf("context_pct")
	fg := seg.FG
	if sev != SevOK {
		fg = c.Theme.SeverityFG(sev)
	}
	return Segment{Name: "context_pct", Text: text, FG: fg, BG: seg.BG}
}

// =============================================================================
// Cost session — $ atual, com badge vs p90 quando histórico disponível.
// =============================================================================

type costSessionComp struct{}

func (costSessionComp) Name() string { return "cost_session" }
func (costSessionComp) Render(c *RenderCtx, opts ComponentOpts) Segment {
	cost := c.In.Cost.TotalCostUSD
	if cost == 0 && c.History != nil {
		cost = c.History.Session.CostUSD
	}
	if cost == 0 {
		return Segment{}
	}
	text := fmt.Sprintf("%s$%.2f", opts.LabelPrefix, cost)
	sev := SevOK
	if c.History != nil && c.History.Project.P90Cost > 0 {
		ratio := cost / c.History.Project.P90Cost
		sev = Classify(ratio, opts.WarnAt, opts.CriticalAt)
		if sev != SevOK {
			text = fmt.Sprintf("%s$%.2f (%.1f×p90)", opts.LabelPrefix, cost, ratio)
		}
	}
	seg := c.Theme.SegOf("cost_session")
	fg := seg.FG
	if sev != SevOK {
		fg = c.Theme.SeverityFG(sev)
	}
	return Segment{Name: "cost_session", Text: text, FG: fg, BG: seg.BG}
}

// =============================================================================
// Burn rate — tokens/min, do daemon (stdin não tem essa info).
// =============================================================================

type burnRateComp struct{}

func (burnRateComp) Name() string { return "burn_rate" }
func (burnRateComp) Render(c *RenderCtx, opts ComponentOpts) Segment {
	if c.History == nil || c.History.Session.BurnRateTPM == 0 {
		return Segment{}
	}
	tpm := c.History.Session.BurnRateTPM
	sev := Classify(tpm, opts.WarnAt, opts.CriticalAt)
	arrow := ""
	if tpm > 1000 {
		arrow = "⬆"
	}
	text := fmt.Sprintf("%.0f t/m%s", tpm, arrow)
	seg := c.Theme.SegOf("burn_rate")
	fg := seg.FG
	if sev != SevOK {
		fg = c.Theme.SeverityFG(sev)
	}
	return Segment{Name: "burn_rate", Text: text, FG: fg, BG: seg.BG}
}

// =============================================================================
// Cost today — soma do dia, do daemon.
// =============================================================================

type costTodayComp struct{}

func (costTodayComp) Name() string { return "cost_today" }
func (costTodayComp) Render(c *RenderCtx, _ ComponentOpts) Segment {
	if c.History == nil || c.History.Daily.CostUSD == 0 {
		return Segment{}
	}
	text := fmt.Sprintf("today $%.2f", c.History.Daily.CostUSD)
	seg := c.Theme.SegOf("cost_today")
	if seg.FG.Empty() {
		seg = c.Theme.Default
	}
	return Segment{Name: "cost_today", Text: text, FG: seg.FG, BG: seg.BG}
}

// =============================================================================
// Cost month — accum + projeção.
// =============================================================================

type costMonthComp struct{}

func (costMonthComp) Name() string { return "cost_month" }
func (costMonthComp) Render(c *RenderCtx, _ ComponentOpts) Segment {
	if c.History == nil || c.History.Monthly.Accumulated == 0 {
		return Segment{}
	}
	text := fmt.Sprintf("month $%.2f→$%.2f", c.History.Monthly.Accumulated, c.History.Monthly.Projection)
	seg := c.Theme.SegOf("cost_month")
	if seg.FG.Empty() {
		seg = c.Theme.Default
	}
	return Segment{Name: "cost_month", Text: text, FG: seg.FG, BG: seg.BG}
}

// =============================================================================
// Rate limits 5h / 7d — % + countdown pro reset.
// =============================================================================

// rateWindowComp é o molde de rate_5h e rate_7d: label + bar + % + quando
// a janela zera. window escolhe qual janela do stdin o chip mostra.
type rateWindowComp struct {
	name   string
	label  string
	window func(*RateLimits) *RateLimitWindow
}

func (r rateWindowComp) Name() string { return r.name }
func (r rateWindowComp) Render(c *RenderCtx, opts ComponentOpts) Segment {
	if c.In.RateLimits == nil {
		return Segment{}
	}
	w := r.window(c.In.RateLimits)
	if w == nil || (w.UsedPercentage == 0 && w.ResetsAt == 0) {
		return Segment{}
	}
	text := fmt.Sprintf("%s%s %s %.0f%%%s", opts.LabelPrefix, r.label,
		progressBar(w.UsedPercentage, 6), w.UsedPercentage, resetSuffix(w.ResetsAt, c.now()))
	seg := c.Theme.SegOf(r.name)
	fg := seg.FG
	if sev := Classify(w.UsedPercentage, opts.WarnAt, opts.CriticalAt); sev != SevOK {
		fg = c.Theme.SeverityFG(sev)
	}
	return Segment{Name: r.name, Text: text, FG: fg, BG: seg.BG}
}

func (c *RenderCtx) now() time.Time {
	if c.Now.IsZero() {
		return time.Now()
	}
	return c.Now
}

var weekdaysPT = [...]string{"dom", "seg", "ter", "qua", "qui", "sex", "sáb"}

// resetSuffix descreve quando a janela zera: " reseta qua 23:00 (em 3h21m)".
// O dia da semana some quando o reset cai hoje; vazio se o reset não veio
// ou já passou.
func resetSuffix(resetsAt int64, now time.Time) string {
	if resetsAt == 0 {
		return ""
	}
	at := time.Unix(resetsAt, 0).In(now.Location())
	left := at.Sub(now)
	if left <= 0 {
		return ""
	}
	clock := at.Format("15:04")
	if at.Format(time.DateOnly) != now.Format(time.DateOnly) {
		clock = weekdaysPT[at.Weekday()] + " " + clock
	}
	return fmt.Sprintf(" reseta %s (em %s)", clock, humanDur(left))
}

// session_block é um component "rico" pra mostrar o bloco atual de 5h
// (a "sessão" do Claude Code do ponto de vista do limite Pro/Max). Combina:
//   - bar visual: ▓▓▓▓░░ 73%
//   - countdown grande: 2h12m → reset
//
// Usa as mesmas thresholds do rate_5h. Útil pra quem quer destacar o
// bloco como elemento principal — o rate_5h normal é mais compacto.
type sessionBlockComp struct{}

func (sessionBlockComp) Name() string { return "session_block" }
func (sessionBlockComp) Render(c *RenderCtx, opts ComponentOpts) Segment {
	if c.In.RateLimits == nil || c.In.RateLimits.FiveHour == nil {
		return Segment{}
	}
	w := c.In.RateLimits.FiveHour
	if w.UsedPercentage == 0 && w.ResetsAt == 0 {
		return Segment{}
	}
	sev := Classify(w.UsedPercentage, opts.WarnAt, opts.CriticalAt)
	bar := progressBar(w.UsedPercentage, 8)
	text := fmt.Sprintf("session %s %.0f%%", bar, w.UsedPercentage)
	if w.ResetsAt > 0 {
		left := time.Until(time.Unix(w.ResetsAt, 0))
		if left > 0 {
			text += fmt.Sprintf(" → %s", humanDur(left))
		}
	}
	seg := c.Theme.SegOf("session_block")
	if seg.FG.Empty() {
		seg = c.Theme.SegOf("rate_5h")
	}
	fg := seg.FG
	if sev != SevOK {
		fg = c.Theme.SeverityFG(sev)
	}
	return Segment{Name: "session_block", Text: text, FG: fg, BG: seg.BG}
}

func humanDur(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	h := int(d.Hours())
	if h >= 24 {
		return fmt.Sprintf("%dd%dh", h/24, h%24)
	}
	m := int(d.Minutes()) % 60
	if m == 0 {
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh%dm", h, m)
}

// =============================================================================
// Effort / session time / context tokens — direto do stdin.
// =============================================================================

type effortComp struct{}

func (effortComp) Name() string { return "effort" }
func (effortComp) Render(c *RenderCtx, opts ComponentOpts) Segment {
	if c.In.Effort == nil || c.In.Effort.Level == "" {
		return Segment{}
	}
	seg := c.Theme.SegOf("effort")
	return Segment{Name: "effort", Text: opts.LabelPrefix + "esforço " + c.In.Effort.Level, FG: seg.FG, BG: seg.BG}
}

type sessionTimeComp struct{}

func (sessionTimeComp) Name() string { return "session_time" }
func (sessionTimeComp) Render(c *RenderCtx, opts ComponentOpts) Segment {
	if c.In.Cost.TotalDurationMS <= 0 {
		return Segment{}
	}
	elapsed := time.Duration(c.In.Cost.TotalDurationMS) * time.Millisecond
	seg := c.Theme.SegOf("session_time")
	return Segment{Name: "session_time", Text: opts.LabelPrefix + "sessão " + humanDur(elapsed), FG: seg.FG, BG: seg.BG}
}

type contextTokensComp struct{}

func (contextTokensComp) Name() string { return "context_tokens" }
func (contextTokensComp) Render(c *RenderCtx, opts ComponentOpts) Segment {
	size := c.In.Context.ContextWindowSize
	if size <= 0 {
		return Segment{}
	}
	text := opts.LabelPrefix + FormatTokens(int64(c.In.Context.TotalInputTokens)) + "/" + FormatTokens(int64(size))
	return Segment{Name: "context_tokens", Text: text, FG: c.Theme.Muted}
}

// =============================================================================
// Ticket — auto-extrai TICKET-NNNN da branch (Jira/Linear style).
// =============================================================================

var ticketRE = regexp.MustCompile(`([A-Z]{2,8}-\d{1,6})`)

type ticketComp struct{}

func (ticketComp) Name() string { return "ticket" }
func (ticketComp) Render(c *RenderCtx, _ ComponentOpts) Segment {
	branch := ""
	if c.In.Worktree != nil {
		branch = c.In.Worktree.Branch
	}
	if branch == "" {
		dir := c.In.Workspace.CurrentDir
		if dir == "" {
			dir = c.In.CWD
		}
		branch = gitBranch(dir)
	}
	m := ticketRE.FindString(branch)
	if m == "" && c.History != nil {
		m = c.History.Project.Ticket
	}
	if m == "" {
		return Segment{}
	}
	seg := c.Theme.SegOf("ticket")
	return Segment{Name: "ticket", Text: m, FG: seg.FG, BG: seg.BG}
}

// =============================================================================
// Cluster — label do cluster AI desse projeto/session, do daemon.
// =============================================================================

type clusterComp struct{}

func (clusterComp) Name() string { return "cluster" }
func (clusterComp) Render(c *RenderCtx, _ ComponentOpts) Segment {
	if c.History == nil || c.History.Project.ClusterName == "" {
		return Segment{}
	}
	seg := c.Theme.SegOf("cluster")
	return Segment{Name: "cluster", Text: "~" + c.History.Project.ClusterName, FG: seg.FG, BG: seg.BG}
}

// =============================================================================
// Vim mode — NORMAL/INSERT.
// =============================================================================

type vimComp struct{}

func (vimComp) Name() string { return "vim_mode" }
func (vimComp) Render(c *RenderCtx, _ ComponentOpts) Segment {
	if c.In.Vim == nil || c.In.Vim.Mode == "" {
		return Segment{}
	}
	seg := c.Theme.SegOf("vim_mode")
	return Segment{Name: "vim_mode", Text: c.In.Vim.Mode, FG: seg.FG, BG: seg.BG, Bold: true}
}

// =============================================================================
// Lines changed — +X/-Y do stdin.
// =============================================================================

type linesChangedComp struct{}

func (linesChangedComp) Name() string { return "lines_changed" }
func (linesChangedComp) Render(c *RenderCtx, _ ComponentOpts) Segment {
	added := c.In.Cost.TotalLinesAdded
	removed := c.In.Cost.TotalLinesRemoved
	if added == 0 && removed == 0 {
		return Segment{}
	}
	text := fmt.Sprintf("+%d/-%d", added, removed)
	seg := c.Theme.Default
	return Segment{Name: "lines_changed", Text: text, FG: seg.FG, BG: seg.BG}
}

// =============================================================================
// Time — hh:mm.
// =============================================================================

type timeComp struct{}

func (timeComp) Name() string { return "time" }
func (timeComp) Render(c *RenderCtx, _ ComponentOpts) Segment {
	t := c.Now
	if t.IsZero() {
		t = time.Now()
	}
	return Segment{Name: "time", Text: t.Format("15:04"), FG: c.Theme.Muted}
}

// =============================================================================
// MCP status — count de servers conectados (placeholder até integrarmos).
// =============================================================================

type mcpComp struct{}

func (mcpComp) Name() string { return "mcp_status" }
func (mcpComp) Render(c *RenderCtx, _ ComponentOpts) Segment {
	// TODO: integrar com `claude mcp list` ou stdin quando disponível.
	return Segment{}
}

// =============================================================================
// auth_mode — chip [Gateway] (LLM Gateway da empresa), [OAuth] ou [API key] (amarelo).
// =============================================================================

type authModeComp struct{}

func (authModeComp) Name() string { return "auth_mode" }
func (authModeComp) Render(c *RenderCtx, opts ComponentOpts) Segment {
	// AuthMode e populado pelo cmdRender em main (detectAuthMode) com base
	// no stdin ORIGINAL antes do probe encher rate_limits. Fallback antigo
	// pra binarios que nao setam AuthMode.
	mode := c.In.AuthMode
	if mode == "" {
		if os.Getenv("ANTHROPIC_API_KEY") != "" {
			mode = "api_key"
		} else if c.In.RateLimits == nil ||
			(c.In.RateLimits.FiveHour == nil && c.In.RateLimits.SevenDay == nil) {
			mode = "api_key"
		} else {
			mode = "oauth"
		}
	}
	text, sev := "[OAuth]", SevOK
	switch mode {
	case "gateway":
		text = "[Gateway]"
	case "api_key":
		text, sev = "[API key]", SevWarn
	}
	seg := c.Theme.SegOf("auth_mode")
	fg := seg.FG
	if sev != SevOK {
		fg = c.Theme.SeverityFG(sev)
	}
	return Segment{Name: "auth_mode", Text: text, FG: fg, BG: seg.BG, Bold: true}
}

// =============================================================================
// init — registro de tudo.
// =============================================================================

func init() {
	Register(cwdComp{})
	Register(gitComp{})
	Register(modelComp{})
	Register(contextPctComp{})
	Register(costSessionComp{})
	Register(burnRateComp{})
	Register(costTodayComp{})
	Register(costMonthComp{})
	Register(rateWindowComp{name: "rate_5h", label: "5h", window: func(r *RateLimits) *RateLimitWindow { return r.FiveHour }})
	Register(rateWindowComp{name: "rate_7d", label: "semana", window: func(r *RateLimits) *RateLimitWindow { return r.SevenDay }})
	Register(effortComp{})
	Register(sessionTimeComp{})
	Register(contextTokensComp{})
	Register(sessionBlockComp{})
	Register(ticketComp{})
	Register(clusterComp{})
	Register(vimComp{})
	Register(linesChangedComp{})
	Register(timeComp{})
	Register(mcpComp{})
	Register(authModeComp{})
}
