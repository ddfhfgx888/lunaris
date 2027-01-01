package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"lunaris-cli/internal/agent"
	"lunaris-cli/internal/client"
	"lunaris-cli/internal/config"
	"lunaris-cli/internal/mcp"
	"lunaris-cli/internal/tools"
)

// Anthropic Claude Editorial × OpenCode dark terminal palette
var (
	colTerracotta = lipgloss.Color("#D97757")
	colTerrSoft   = lipgloss.Color("#E8A48C")
	colBgPanel    = lipgloss.Color("#1A1918")
	colBorder     = lipgloss.Color("#33312E")
	colBorderHot  = lipgloss.Color("#D97757")
	colText       = lipgloss.Color("#F4F1EA")
	colMuted      = lipgloss.Color("#9B958B")
	colDim        = lipgloss.Color("#6B665F")
	colGreen      = lipgloss.Color("#7BC47F")
	colRed        = lipgloss.Color("#E57373")
	colAmber      = lipgloss.Color("#E6B86A")
	colBlue       = lipgloss.Color("#7AB8F5")

	stHeader = lipgloss.NewStyle().
			Foreground(colText).
			Background(colBgPanel).
			Padding(0, 1).
			Bold(true)
	stBrand = lipgloss.NewStyle().
		Foreground(colTerracotta).
		Bold(true)
	stBadge = lipgloss.NewStyle().
		Foreground(colText).
		Background(lipgloss.Color("#2C2926")).
		Padding(0, 1)
	stAccentBadge = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#141413")).
			Background(colTerracotta).
			Padding(0, 1).
			Bold(true)
	stSideBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colBorder).
			Padding(0, 1)
	stComposer = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colBorder).
			Padding(0, 1)
	stComposerBusy = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colBorderHot).
			Padding(0, 1)
	stModal = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colTerracotta).
		Padding(1, 2)
	stMuted = lipgloss.NewStyle().Foreground(colMuted)
	stDim   = lipgloss.NewStyle().Foreground(colDim)
	stGreen = lipgloss.NewStyle().Foreground(colGreen)
	stRed   = lipgloss.NewStyle().Foreground(colRed)
	stAmber = lipgloss.NewStyle().Foreground(colAmber)
)

const lunarisLogo = `
  ██╗     ██╗   ██╗███╗   ██╗ █████╗ ██████╗ ██╗███████╗
  ██║     ██║   ██║████╗  ██║██╔══██╗██╔══██╗██║██╔════╝
  ██║     ██║   ██║██╔██╗ ██║███████║██████╔╝██║███████╗
  ██║     ██║   ██║██║╚██╗██║██╔══██║██╔══██╗██║╚════██║
  ███████╗╚██████╔╝██║ ╚████║██║  ██║██║  ██║██║███████║
  ╚══════╝ ╚═════╝ ╚═╝  ╚═══╝╚═╝  ╚═╝╚═╝  ╚═╝╚═╝╚══════╝`

type screenMode int

const (
	screenLogin screenMode = iota
	screenWorkspace
)

type modalKind int

const (
	modalNone modalKind = iota
	modalModel
	modalSession
	modalMode
	modalThinking
	modalDiff
	modalHelp
)

type loginStep int

const (
	loginDevicePending loginStep = iota
	loginEditHost
	loginEditToken
)

// Messages for Bubble Tea event loop
type (
	deviceCodeMsg struct {
		resp *client.DeviceCodeResp
		err  error
	}
	devicePollTickMsg struct{}
	devicePollResMsg  struct {
		done     bool
		slowDown bool
		err      error
	}
	bootstrapDataMsg struct {
		acct   *client.AccountInfo
		models []client.ModelInfo
		git    tools.GitSummary
		err    error
	}
	gitRefreshMsg struct{ git tools.GitSummary }
	agentEvMsg    struct {
		ev        agent.Event
		completed *config.Session
	}
	approvalMsg struct {
		ev    agent.Event
		reply chan agent.ApprovalDecision
	}
	compactDoneMsg struct {
		msg string
		err error
	}
	toastClearMsg struct{ id int }
)

// Model is the root Bubble Tea state machine for Lunaris Code TUI.
type Model struct {
	cli    *client.Client
	engine *agent.Engine
	mcpMgr *mcp.Manager
	cwd    string

	screen      screenMode
	loginStep   loginStep
	deviceResp  *client.DeviceCodeResp
	pollSec     int
	loginErr    string
	loginNotice string
	hostInput   textinput.Model
	tokenInput  textinput.Model

	width, height int
	showSidebar   bool
	modal         modalKind
	modalIdx      int
	diffText      string

	account *client.AccountInfo
	models  []client.ModelInfo
	skills  []config.SkillDoc
	git     tools.GitSummary
	session *config.Session
	recent  []*config.Session

	vp       viewport.Model
	composer textarea.Model
	spin     spinner.Model

	busy          bool
	turnCancel    context.CancelFunc
	evCh          chan tea.Msg
	streamReason  *strings.Builder
	streamText    *strings.Builder
	liveTools     []config.ToolCallRecord
	pendingAsk    *approvalMsg
	toast         string
	toastID       int
	forceLogin    bool
	browserOpened bool
}

func NewModel(cli *client.Client, mcpMgr *mcp.Manager, cwd string, forceLogin bool) Model {
	ta := textarea.New()
	ta.Placeholder = "输入开发任务、@文件 或 /命令（Enter 发送 · Alt+Enter 换行 · Ctrl+B 切换侧栏）"
	ta.Prompt = "› "
	ta.SetHeight(3)
	ta.ShowLineNumbers = false
	ta.Focus()

	hi := textinput.New()
	hi.Placeholder = config.DefaultHost
	hi.SetValue(cli.Config().Host)
	hi.CharLimit = 200

	ti := textinput.New()
	ti.Placeholder = "粘贴 lxa-... 代理令牌或 API Key"
	ti.EchoMode = textinput.EchoPassword
	ti.CharLimit = 256

	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	sp.Style = lipgloss.NewStyle().Foreground(colTerracotta)

	cfg := cli.Config()
	screen := screenWorkspace
	if forceLogin || !cfg.HasSession() {
		screen = screenLogin
	}
	sess := config.NewSession(cwd, cfg.Model, cfg.Permission, cfg.Thinking)
	recent := config.ListSessions(12)

	return Model{
		cli:          cli,
		engine:       agent.New(cli, mcpMgr),
		streamReason: new(strings.Builder), streamText: new(strings.Builder),
		mcpMgr:      mcpMgr,
		cwd:         cwd,
		screen:      screen,
		pollSec:     5,
		hostInput:   hi,
		tokenInput:  ti,
		showSidebar: true,
		skills:      config.DiscoverSkills(cwd),
		session:     sess,
		recent:      recent,
		vp:          viewport.New(80, 20),
		composer:    ta,
		spin:        sp,
		evCh:        make(chan tea.Msg, 128),
		forceLogin:  forceLogin,
	}
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.spin.Tick, textarea.Blink}
	if m.screen == screenLogin {
		cmds = append(cmds, m.startDeviceAuthCmd())
	} else {
		cmds = append(cmds, m.loadBootstrapCmd())
	}
	return tea.Batch(cmds...)
}

func (m Model) startDeviceAuthCmd() tea.Cmd {
	cli := m.cli
	return func() tea.Msg {
		resp, err := cli.StartDeviceAuth(context.Background())
		return deviceCodeMsg{resp: resp, err: err}
	}
}

func (m Model) schedulePollCmd(sec int) tea.Cmd {
	if sec < 2 {
		sec = 2
	}
	return tea.Tick(time.Duration(sec)*time.Second, func(time.Time) tea.Msg {
		return devicePollTickMsg{}
	})
}

func (m Model) pollOnceCmd(deviceCode string) tea.Cmd {
	cli := m.cli
	return func() tea.Msg {
		done, slow, err := cli.PollDeviceToken(context.Background(), deviceCode)
		return devicePollResMsg{done: done, slowDown: slow, err: err}
	}
}

func (m Model) loadBootstrapCmd() tea.Cmd {
	cli := m.cli
	cwd := m.cwd
	return func() tea.Msg {
		ctx := context.Background()
		acct, acctErr := cli.Account(ctx)
		models, modErr := cli.Models(ctx)
		git := tools.ReadGitSummary(ctx, cwd)
		var err error
		if modErr != nil {
			err = modErr
		} else if acctErr != nil && !strings.Contains(acctErr.Error(), "404") {
			err = acctErr
		}
		return bootstrapDataMsg{acct: acct, models: models, git: git, err: err}
	}
}

func (m Model) refreshGitCmd() tea.Cmd {
	cwd := m.cwd
	return func() tea.Msg {
		return gitRefreshMsg{git: tools.ReadGitSummary(context.Background(), cwd)}
	}
}

func waitEventCmd(ch <-chan tea.Msg) tea.Cmd {
	return func() tea.Msg { return <-ch }
}

func (m *Model) showToast(msg string) tea.Cmd {
	m.toastID++
	id := m.toastID
	m.toast = msg
	return tea.Tick(4*time.Second, func(time.Time) tea.Msg { return toastClearMsg{id: id} })
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.syncLayout()
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case toastClearMsg:
		if msg.id == m.toastID {
			m.toast = ""
		}
		return m, nil

	case deviceCodeMsg:
		if msg.err != nil {
			m.loginErr = msg.err.Error()
			return m, nil
		}
		m.loginErr = ""
		m.deviceResp = msg.resp
		m.pollSec = max(3, msg.resp.Interval)
		if !m.browserOpened {
			m.browserOpened = true
			if err := client.OpenBrowser(msg.resp.VerificationURIComplete); err == nil {
				m.loginNotice = "已自动打开浏览器授权页，请在浏览器确认登录"
			} else {
				m.loginNotice = "请手动复制下方链接到浏览器打开并完成授权"
			}
		}
		return m, m.schedulePollCmd(m.pollSec)

	case devicePollTickMsg:
		if m.screen != screenLogin || m.deviceResp == nil || m.loginStep != loginDevicePending {
			return m, nil
		}
		return m, m.pollOnceCmd(m.deviceResp.DeviceCode)

	case devicePollResMsg:
		if m.screen != screenLogin {
			return m, nil
		}
		if msg.err != nil {
			m.loginErr = msg.err.Error()
			return m, nil
		}
		if msg.done {
			m.screen = screenWorkspace
			m.deviceResp = nil
			m.loginErr = ""
			m.syncLayout()
			return m, tea.Batch(m.loadBootstrapCmd(), m.showToast("✓ 登录成功，欢迎回到 Lunaris Code"))
		}
		if msg.slowDown {
			m.pollSec += 3
		}
		return m, m.schedulePollCmd(m.pollSec)

	case bootstrapDataMsg:
		m.git = msg.git
		if msg.acct != nil {
			m.account = msg.acct
		}
		if len(msg.models) > 0 {
			m.models = msg.models
			if m.session.Model == "" {
				m.session.Model = msg.models[0].ID
				cfg := m.cli.Config()
				cfg.Model = m.session.Model
				m.cli.SetConfig(cfg)
				_ = config.SaveAuth(cfg)
			}
		}
		if msg.err != nil {
			if strings.Contains(msg.err.Error(), "401") || strings.Contains(msg.err.Error(), "过期") || strings.Contains(msg.err.Error(), "无效") {
				m.screen = screenLogin
				m.loginStep = loginDevicePending
				m.loginErr = "凭证已失效，请重新登录"
				m.browserOpened = false
				return m, m.startDeviceAuthCmd()
			}
			cmds = append(cmds, m.showToast("连接提示："+msg.err.Error()))
		}
		m.refreshViewport(false)
		return m, tea.Batch(cmds...)

	case gitRefreshMsg:
		m.git = msg.git
		return m, nil

	case compactDoneMsg:
		m.busy = false
		if msg.err != nil {
			cmds = append(cmds, m.showToast("压缩失败："+msg.err.Error()))
		} else {
			cmds = append(cmds, m.showToast("✓ "+msg.msg))
		}
		m.refreshViewport(true)
		return m, tea.Batch(cmds...)

	case approvalMsg:
		m.pendingAsk = &msg
		m.refreshViewport(true)
		return m, waitEventCmd(m.evCh)

	case agentEvMsg:
		ev := msg.ev
		switch ev.Type {
		case agent.EvReasoning:
			m.streamReason.WriteString(ev.Delta)
		case agent.EvText:
			m.streamText.WriteString(ev.Delta)
		case agent.EvToolStart:
			m.liveTools = append(m.liveTools, config.ToolCallRecord{
				ID: ev.CallID, Name: ev.Name, Args: ev.Args, Summary: ev.Summary, Diff: ev.Diff, Status: "running",
			})
		case agent.EvToolDone:
			for i := range m.liveTools {
				if m.liveTools[i].ID == ev.CallID {
					m.liveTools[i].Output = ev.Output
					m.liveTools[i].Error = ev.Error
					if ev.Error != "" {
						m.liveTools[i].Status = "error"
					} else {
						m.liveTools[i].Status = "done"
					}
				}
			}
		case agent.EvError:
			cmds = append(cmds, m.showToast("错误："+ev.Error))
		case agent.EvDone:
			if m.turnCancel != nil {
				m.turnCancel()
				m.turnCancel = nil
			}
			if msg.completed != nil {
				m.session = msg.completed
			}
			m.busy = false
			m.pendingAsk = nil
			m.streamReason.Reset()
			m.streamText.Reset()
			m.liveTools = nil
			m.recent = config.ListSessions(12)
			m.refreshViewport(true)
			cmds = append(cmds, m.refreshGitCmd(), m.loadBootstrapCmd())
			return m, tea.Batch(cmds...)
		}
		m.refreshViewport(true)
		return m, tea.Batch(append(cmds, waitEventCmd(m.evCh))...)

	case tea.KeyMsg:
		if m.screen == screenLogin {
			return m.handleLoginKey(msg)
		}
		return m.handleWorkspaceKey(msg)

	case tea.MouseMsg:
		if m.screen == screenWorkspace && m.modal == modalNone {
			var cmd tea.Cmd
			m.vp, cmd = m.vp.Update(msg)
			return m, cmd
		}
	}

	if m.screen == screenWorkspace && m.modal == modalNone && m.pendingAsk == nil {
		var cmd tea.Cmd
		m.composer, cmd = m.composer.Update(msg)
		cmds = append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}

func (m Model) handleLoginKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if k == "ctrl+c" {
		return m, tea.Quit
	}
	switch m.loginStep {
	case loginEditHost:
		if k == "esc" {
			m.loginStep = loginDevicePending
			return m, nil
		}
		if k == "enter" {
			h, err := client.ValidateHost(m.hostInput.Value())
			if err != nil {
				m.loginErr = err.Error()
				return m, nil
			}
			cfg := m.cli.Config()
			if cfg.Host != h {
				cfg = config.AuthConfig{Host: h, Permission: "ask", Brand: "Lunaris"}
			}
			m.cli.SetConfig(cfg)
			_ = config.SaveAuth(cfg)
			m.loginStep = loginDevicePending
			m.deviceResp = nil
			m.loginErr = ""
			m.browserOpened = false
			return m, m.startDeviceAuthCmd()
		}
		var cmd tea.Cmd
		m.hostInput, cmd = m.hostInput.Update(msg)
		return m, cmd

	case loginEditToken:
		if k == "esc" {
			m.loginStep = loginDevicePending
			return m, nil
		}
		if k == "enter" {
			tok := strings.TrimSpace(m.tokenInput.Value())
			if tok == "" {
				m.loginErr = "请输入有效的令牌"
				return m, nil
			}
			cfg := m.cli.Config()
			cfg = config.AuthConfig{Host: cfg.Host, AccessToken: tok, Permission: "ask", Brand: "Lunaris"}
			m.cli.SetConfig(cfg)
			_ = config.SaveAuth(cfg)
			m.screen = screenWorkspace
			m.loginStep = loginDevicePending
			m.loginErr = ""
			m.syncLayout()
			return m, tea.Batch(m.loadBootstrapCmd(), m.showToast("✓ 已使用令牌登录"))
		}
		var cmd tea.Cmd
		m.tokenInput, cmd = m.tokenInput.Update(msg)
		return m, cmd

	default:
		switch strings.ToLower(k) {
		case "o":
			if m.deviceResp != nil {
				_ = client.OpenBrowser(m.deviceResp.VerificationURIComplete)
				m.loginNotice = "已重新唤起浏览器授权页"
			}
		case "r":
			m.deviceResp = nil
			m.loginErr = ""
			m.browserOpened = false
			return m, m.startDeviceAuthCmd()
		case "h":
			m.loginStep = loginEditHost
			m.hostInput.SetValue(m.cli.Config().Host)
			m.hostInput.Focus()
			return m, textinput.Blink
		case "t":
			m.loginStep = loginEditToken
			m.tokenInput.SetValue("")
			m.tokenInput.Focus()
			return m, textinput.Blink
		case "q":
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m Model) handleWorkspaceKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if k == "ctrl+c" {
		if m.busy && m.turnCancel != nil {
			m.turnCancel()
			return m, m.showToast("已中止当前生成")
		}
		return m, tea.Quit
	}

	// Inline tool approval takes priority
	if m.pendingAsk != nil {
		switch strings.ToLower(k) {
		case "y", "enter":
			ask := m.pendingAsk
			m.pendingAsk = nil
			ask.reply <- agent.DecisionAllowOnce
			m.refreshViewport(true)
			return m, nil
		case "a":
			ask := m.pendingAsk
			m.pendingAsk = nil
			ask.reply <- agent.DecisionAllowSession
			m.refreshViewport(true)
			return m, m.showToast("本会话普通写入与命令将自动放行（高危操作仍拦截）")
		case "n", "esc":
			ask := m.pendingAsk
			m.pendingAsk = nil
			ask.reply <- agent.DecisionDeny
			m.refreshViewport(true)
			return m, m.showToast("已拒绝该工具调用")
		}
		return m, nil
	}

	// Modal overlays
	if m.modal != modalNone {
		return m.handleModalKey(msg)
	}

	switch k {
	case "ctrl+b":
		m.showSidebar = !m.showSidebar
		m.syncLayout()
		return m, nil
	case "esc":
		if m.busy && m.turnCancel != nil {
			m.turnCancel()
			return m, m.showToast("已中止当前回复")
		}
		return m, nil
	case "pgup":
		m.vp.ViewUp()
		return m, nil
	case "pgdown":
		m.vp.ViewDown()
		return m, nil
	case "alt+enter":
		m.composer.InsertString("\n")
		return m, nil
	case "enter":
		if m.busy {
			return m, nil
		}
		raw := strings.TrimSpace(m.composer.Value())
		if raw == "" {
			return m, nil
		}
		m.composer.Reset()
		if strings.HasPrefix(raw, "/") {
			return m.handleSlashCommand(raw)
		}
		return m.startTurn(raw)
	}

	var cmd tea.Cmd
	m.composer, cmd = m.composer.Update(msg)
	return m, cmd
}

func (m Model) handleModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if k == "esc" || k == "q" {
		m.modal = modalNone
		return m, nil
	}
	switch m.modal {
	case modalModel:
		if len(m.models) == 0 {
			return m, nil
		}
		if k == "up" || k == "k" {
			m.modalIdx = (m.modalIdx - 1 + len(m.models)) % len(m.models)
		} else if k == "down" || k == "j" {
			m.modalIdx = (m.modalIdx + 1) % len(m.models)
		} else if k == "enter" {
			picked := m.models[m.modalIdx]
			m.session.Model = picked.ID
			cfg := m.cli.Config()
			cfg.Model = picked.ID
			m.cli.SetConfig(cfg)
			_ = config.SaveAuth(cfg)
			_ = config.SaveSession(m.session)
			m.modal = modalNone
			return m, m.showToast("✓ 已切换模型：" + picked.Name)
		}
	case modalSession:
		if len(m.recent) == 0 {
			return m, nil
		}
		if k == "up" || k == "k" {
			m.modalIdx = (m.modalIdx - 1 + len(m.recent)) % len(m.recent)
		} else if k == "down" || k == "j" {
			m.modalIdx = (m.modalIdx + 1) % len(m.recent)
		} else if k == "enter" {
			if loaded, err := config.LoadSession(m.recent[m.modalIdx].ID); err == nil {
				if loaded.Cwd != m.cwd {
					return m, m.showToast("请在原工作目录恢复会话：" + loaded.Cwd)
				}
				m.session = loaded
				m.modal = modalNone
				m.refreshViewport(true)
				return m, m.showToast("✓ 已切换会话：" + loaded.Title)
			}
		} else if k == "d" {
			delID := m.recent[m.modalIdx].ID
			_ = config.DeleteSession(delID)
			m.recent = config.ListSessions(12)
			if m.modalIdx >= len(m.recent) && m.modalIdx > 0 {
				m.modalIdx--
			}
		}
	case modalMode:
		modes := []string{"plan", "ask", "auto", "turbo"}
		if k == "up" || k == "k" {
			m.modalIdx = (m.modalIdx - 1 + len(modes)) % len(modes)
		} else if k == "down" || k == "j" {
			m.modalIdx = (m.modalIdx + 1) % len(modes)
		} else if k == "enter" {
			picked := modes[m.modalIdx]
			m.session.Permission = picked
			cfg := m.cli.Config()
			cfg.Permission = picked
			m.cli.SetConfig(cfg)
			_ = config.SaveAuth(cfg)
			_ = config.SaveSession(m.session)
			m.modal = modalNone
			return m, m.showToast("✓ 权限模式已切换为：" + strings.ToUpper(picked))
		}
	case modalThinking:
		lvls := []string{"none", "low", "medium", "high", "max"}
		if k == "up" || k == "k" {
			m.modalIdx = (m.modalIdx - 1 + len(lvls)) % len(lvls)
		} else if k == "down" || k == "j" {
			m.modalIdx = (m.modalIdx + 1) % len(lvls)
		} else if k == "enter" {
			picked := lvls[m.modalIdx]
			m.session.Thinking = picked
			cfg := m.cli.Config()
			cfg.Thinking = picked
			m.cli.SetConfig(cfg)
			_ = config.SaveAuth(cfg)
			_ = config.SaveSession(m.session)
			m.modal = modalNone
			return m, m.showToast("✓ 推理强度已切换为：" + picked)
		}
	}
	return m, nil
}

func (m Model) handleSlashCommand(raw string) (tea.Model, tea.Cmd) {
	fields := strings.Fields(raw)
	cmd := strings.ToLower(fields[0])
	arg := strings.TrimSpace(strings.TrimPrefix(raw, fields[0]))

	switch cmd {
	case "/exit", "/quit":
		return m, tea.Quit
	case "/new":
		cfg := m.cli.Config()
		m.session = config.NewSession(m.cwd, m.session.Model, cfg.Permission, cfg.Thinking)
		m.recent = config.ListSessions(12)
		m.refreshViewport(true)
		return m, m.showToast("✓ 已新建空白会话")
	case "/model", "/models":
		if arg != "" {
			m.session.Model = arg
			cfg := m.cli.Config()
			cfg.Model = arg
			m.cli.SetConfig(cfg)
			_ = config.SaveAuth(cfg)
			return m, m.showToast("✓ 已切换模型：" + arg)
		}
		m.modal = modalModel
		m.modalIdx = 0
		for i, mo := range m.models {
			if mo.ID == m.session.Model {
				m.modalIdx = i
			}
		}
		return m, nil
	case "/session", "/sessions":
		m.recent = config.ListSessions(12)
		m.modal = modalSession
		m.modalIdx = 0
		return m, nil
	case "/mode":
		if arg == "plan" || arg == "ask" || arg == "auto" || arg == "turbo" {
			m.session.Permission = arg
			cfg := m.cli.Config()
			cfg.Permission = arg
			m.cli.SetConfig(cfg)
			_ = config.SaveAuth(cfg)
			return m, m.showToast("✓ 权限模式已切换为：" + strings.ToUpper(arg))
		}
		m.modal = modalMode
		m.modalIdx = 1
		return m, nil
	case "/thinking":
		m.modal = modalThinking
		m.modalIdx = 2
		return m, nil
	case "/diff":
		d := tools.ReadGitDiff(context.Background(), m.cwd)
		if strings.TrimSpace(d) == "" {
			return m, m.showToast("当前 Git 工作区无未提交变更")
		}
		m.diffText = d
		m.modal = modalDiff
		return m, nil
	case "/usage":
		return m, tea.Batch(m.loadBootstrapCmd(), m.showToast("已刷新 5h/7d 配额与账号状态"))
	case "/skill", "/skills":
		m.skills = config.DiscoverSkills(m.cwd)
		if len(m.skills) == 0 {
			return m, m.showToast("未发现 SKILL.md（可放于 .agents/skills/ 或 ~/.lunaris/skills/）")
		}
		names := make([]string, len(m.skills))
		for i, s := range m.skills {
			names[i] = s.Name
		}
		return m, m.showToast("已加载技能：" + strings.Join(names, ", "))
	case "/mcp":
		if agent.HasOpenCode() {
			var names []string
			for k := range config.LoadMCPConfigs(m.cwd) {
				names = append(names, k)
			}
			if len(names) > 0 {
				return m, m.showToast("OpenCode MCP：" + strings.Join(names, ", "))
			}
		}
		sts := m.mcpMgr.Statuses()
		if len(sts) == 0 {
			return m, m.showToast("请在 ~/.lunaris/mcp.json 配置 MCP 服务")
		}
		var parts []string
		for _, s := range sts {
			if s.Connected {
				parts = append(parts, fmt.Sprintf("%s(%d工具)", s.Name, s.ToolCount))
			} else {
				parts = append(parts, fmt.Sprintf("%s(离线)", s.Name))
			}
		}
		return m, m.showToast("MCP：" + strings.Join(parts, " · "))
	case "/compact":
		m.busy = true
		sess := m.session
		eng := m.engine
		return m, func() tea.Msg {
			msg, err := eng.Compact(context.Background(), sess)
			return compactDoneMsg{msg: msg, err: err}
		}
	case "/sidebar":
		m.showSidebar = !m.showSidebar
		m.syncLayout()
		return m, nil
	case "/login":
		m.screen = screenLogin
		m.loginStep = loginDevicePending
		m.deviceResp = nil
		m.loginErr = ""
		m.browserOpened = false
		return m, m.startDeviceAuthCmd()
	case "/logout":
		_ = m.cli.Revoke(context.Background())
		m.account = nil
		m.screen = screenLogin
		m.loginStep = loginDevicePending
		m.deviceResp = nil
		m.loginErr = ""
		m.browserOpened = false
		return m, m.startDeviceAuthCmd()
	case "/help":
		m.modal = modalHelp
		return m, nil
	default:
		return m, m.showToast("未知命令：" + cmd + "（输入 /help 查看所有命令）")
	}
}

func (m Model) startTurn(userText string) (tea.Model, tea.Cmd) {
	if m.session.Model == "" && len(m.models) > 0 {
		m.session.Model = m.models[0].ID
	}
	if m.session.Model == "" {
		return m, m.showToast("当前没有可用模型，请先按 /model 检查或确认站点配置")
	}
	if m.account != nil && !m.account.AutoApprovalAllowed && (m.session.Permission == "auto" || m.session.Permission == "turbo") {
		m.session.Permission = "ask"
	}
	m.busy = true
	m.streamReason.Reset()
	m.streamText.Reset()
	m.liveTools = nil
	ctx, cancel := context.WithCancel(context.Background())
	m.turnCancel = cancel
	snapshot := *m.session
	snapshot.Messages = append([]config.Message(nil), m.session.Messages...)
	sess := &snapshot
	eng := m.engine
	brand := m.cli.Config().Brand
	skills := m.skills
	evCh := m.evCh

	go func() {
		_ = eng.RunTurn(ctx, sess, userText, brand, skills, func(ev agent.Event) {
			msg := agentEvMsg{ev: ev}
			if ev.Type == agent.EvDone {
				msg.completed = sess
			}
			evCh <- msg
		}, func(actx context.Context, ev agent.Event) agent.ApprovalDecision {
			reply := make(chan agent.ApprovalDecision, 1)
			evCh <- approvalMsg{ev: ev, reply: reply}
			select {
			case <-actx.Done():
				return agent.DecisionDeny
			case d := <-reply:
				return d
			}
		})
	}()

	m.refreshViewport(true)
	return m, waitEventCmd(evCh)
}

func (m *Model) mainWidth() int {
	if m.width <= 0 {
		return 80
	}
	if m.sidebarVisible() {
		return max(44, m.width-m.sidebarWidth()-3)
	}
	return max(44, m.width-2)
}

func (m *Model) sidebarWidth() int {
	if m.width >= 136 {
		return 34
	}
	return 28
}

func (m *Model) sidebarVisible() bool {
	return m.showSidebar && m.width >= 96
}

func (m *Model) syncLayout() {
	mw := m.mainWidth()
	composerH := 5
	headerH := 2
	footerH := 1
	vpH := max(6, m.height-headerH-composerH-footerH-2)
	m.vp.Width = mw - 2
	m.vp.Height = vpH
	m.composer.SetWidth(mw - 4)
	m.refreshViewport(false)
}

func (m *Model) refreshViewport(scrollBottom bool) {
	w := max(40, m.vp.Width)
	var sb strings.Builder

	if len(m.session.Messages) == 0 && !m.busy {
		sb.WriteString(m.renderWelcomeCard(w))
	} else {
		for _, msg := range m.session.Messages {
			switch msg.Role {
			case "user":
				hdr := lipgloss.NewStyle().Foreground(colBlue).Bold(true).Render("● 你")
				sb.WriteString(hdr + "\n")
				sb.WriteString(wrapText(msg.Content, w-2) + "\n\n")
			case "assistant":
				hdr := stBrand.Render("✦ " + m.cli.Config().Brand)
				sb.WriteString(hdr + "\n")
				if msg.Reasoning != "" {
					rLines := strings.Split(strings.TrimSpace(msg.Reasoning), "\n")
					preview := rLines[0]
					if len([]rune(preview)) > w-12 {
						preview = string([]rune(preview)[:w-12]) + "…"
					}
					sb.WriteString(stDim.Render(fmt.Sprintf("  ▸ 思考过程 (%d 行): %s", len(rLines), preview)) + "\n")
				}
				if strings.TrimSpace(msg.Content) != "" {
					sb.WriteString(renderRichText(msg.Content, w-2) + "\n")
				}
				for _, tc := range msg.ToolCalls {
					sb.WriteString(renderToolCard(tc, w-2) + "\n")
				}
				sb.WriteByte('\n')
			}
		}
	}

	// Live streaming section
	if m.busy {
		sb.WriteString(stBrand.Render(m.spin.View()+" "+m.cli.Config().Brand+" 思考与执行中…") + "\n")
		if m.streamReason.Len() > 0 {
			rs := strings.TrimSpace(m.streamReason.String())
			rLines := strings.Split(rs, "\n")
			last := rLines[len(rLines)-1]
			sb.WriteString(stDim.Render("  ▸ 思考："+wrapText(last, w-10)) + "\n")
		}
		if m.streamText.Len() > 0 {
			sb.WriteString(renderRichText(m.streamText.String(), w-2) + "\n")
		}
		for _, tc := range m.liveTools {
			sb.WriteString(renderToolCard(tc, w-2) + "\n")
		}
	}

	m.vp.SetContent(sb.String())
	if scrollBottom {
		m.vp.GotoBottom()
	}
}

func (m Model) renderWelcomeCard(w int) string {
	brand := m.cli.Config().Brand
	var sb strings.Builder
	sb.WriteString(lipgloss.NewStyle().Foreground(colTerracotta).Bold(true).Render(lunarisLogo) + "\n\n")
	sb.WriteString(lipgloss.NewStyle().Foreground(colText).Bold(true).Render(
		fmt.Sprintf("  ✦ 欢迎使用 %s Code CLI v%s（OpenCode 引擎）", brand, config.Version),
	) + "\n")
	sb.WriteString(stMuted.Render(fmt.Sprintf("  工作目录：%s  ·  Git 分支：%s", m.cwd, m.git.Branch)) + "\n\n")
	tips := []string{
		"  • 直接输入需求，支持 @文件名 引用代码文件（如：帮我重构 @main.go）",
		"  • /model 切换模型   ·  /mode 切换权限（PLAN / ASK / AUTO / TURBO）",
		"  • /session 切换会话 ·  /diff 查看代码变更 ·  /usage 刷新配额 ·  Ctrl+B 开关侧栏",
		"  • 与 Lunaris 桌面端共享 ~/.lunaris 会话历史",
	}
	for _, t := range tips {
		sb.WriteString(stDim.Render(t) + "\n")
	}
	return sb.String()
}

func (m Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return "正在初始化 Lunaris Code TUI…"
	}
	if m.screen == screenLogin {
		return m.renderLoginView()
	}
	return m.renderWorkspaceView()
}

func (m Model) renderLoginView() string {
	var body strings.Builder
	body.WriteString(lipgloss.NewStyle().Foreground(colTerracotta).Bold(true).Render(lunarisLogo) + "\n\n")
	body.WriteString(lipgloss.NewStyle().Foreground(colText).Bold(true).Render("  Lunaris Code CLI · 终端 AI 编程工作台") + "\n")
	body.WriteString(stMuted.Render("  当前站点："+m.cli.Config().Host) + "\n\n")

	switch m.loginStep {
	case loginEditHost:
		body.WriteString("  请输入 Lunaris 站点地址（HTTPS）：\n\n")
		body.WriteString("  " + m.hostInput.View() + "\n\n")
		body.WriteString(stDim.Render("  Enter 确认保存 · Esc 返回"))
	case loginEditToken:
		body.WriteString("  粘贴已有代理令牌（lxa-…）或 API Key：\n\n")
		body.WriteString("  " + m.tokenInput.View() + "\n\n")
		body.WriteString(stDim.Render("  Enter 确认登录 · Esc 返回"))
	default:
		if m.deviceResp == nil {
			body.WriteString("  " + m.spin.View() + " 正在向站点申请设备授权码…\n")
		} else {
			codeBox := lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(colTerracotta).
				Foreground(colText).
				Bold(true).
				Padding(0, 3).
				Render(m.deviceResp.UserCode)
			body.WriteString("  " + m.spin.View() + " 等待浏览器确认登录授权…\n\n")
			body.WriteString("  授权验证码：\n  " + codeBox + "\n\n")
			body.WriteString("  授权链接（可直接点击或复制）：\n")
			body.WriteString("  " + lipgloss.NewStyle().Foreground(colBlue).Underline(true).Render(m.deviceResp.VerificationURIComplete) + "\n\n")
			if m.loginNotice != "" {
				body.WriteString("  " + stGreen.Render(m.loginNotice) + "\n\n")
			}
		}
		body.WriteString(stDim.Render("  [O] 重新打开浏览器   [R] 刷新验证码   [H] 切换站点   [T] 粘贴令牌   [Q] 退出"))
	}
	if m.loginErr != "" {
		body.WriteString("\n\n  " + stRed.Render("✗ "+m.loginErr))
	}

	card := stModal.Width(min(78, max(54, m.width-6))).Render(body.String())
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card)
}

func (m Model) renderWorkspaceView() string {
	// 1. Top Header Bar
	brand := stBrand.Render("✦ " + strings.ToUpper(m.cli.Config().Brand))
	modelLbl := m.session.Model
	if modelLbl == "" {
		modelLbl = "未选模型"
	}
	modeBadge := stAccentBadge.Render(strings.ToUpper(m.session.Permission))
	thinkLbl := m.session.Thinking
	if thinkLbl == "" {
		thinkLbl = "auto"
	}
	dirBase := filepath.Base(m.cwd)
	leftHdr := fmt.Sprintf("%s  %s  %s  %s",
		brand,
		stBadge.Render(modelLbl+" · "+thinkLbl),
		modeBadge,
		stMuted.Render("⎇ "+m.git.Branch+"  "+dirBase),
	)
	rightHdr := stDim.Render("Ctrl+B 侧栏 · /help 帮助")
	gap := max(1, m.width-lipgloss.Width(leftHdr)-lipgloss.Width(rightHdr)-2)
	header := stHeader.Width(m.width).Render(leftHdr + strings.Repeat(" ", gap) + rightHdr)

	// 2. Main Pane (Viewport + Optional Inline Approval + Composer)
	mw := m.mainWidth()
	var mainParts []string
	mainParts = append(mainParts, m.vp.View())

	if m.pendingAsk != nil {
		ask := m.pendingAsk.ev
		var ab strings.Builder
		riskTag := stAmber.Render("⚠ 需要确认操作")
		if ask.Risk == tools.RiskHigh {
			riskTag = stRed.Render("⛔ 高危操作拦截：" + ask.Reason)
		}
		fmt.Fprintf(&ab, "%s  %s · %s\n", riskTag, lipgloss.NewStyle().Bold(true).Render(ask.Label), ask.Summary)
		if ask.Diff != "" {
			ab.WriteString(renderDiff(ask.Diff, mw-8) + "\n")
		}
		ab.WriteString(stAccentBadge.Render(" Y 允许一次 ") + "  " + stBadge.Render(" A 本会话允许 ") + "  " + stBadge.Render(" N 拒绝 "))
		mainParts = append(mainParts, lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colTerracotta).
			Width(mw-2).
			Padding(0, 1).
			Render(ab.String()))
	} else {
		box := stComposer
		if m.busy {
			box = stComposerBusy
		}
		mainParts = append(mainParts, box.Width(mw-2).Render(m.composer.View()))
	}
	mainCol := lipgloss.JoinVertical(lipgloss.Left, mainParts...)

	// 3. Body = Main + Collapsible Right Sidebar
	var body string
	if m.sidebarVisible() {
		side := m.renderSidebar(m.sidebarWidth(), max(10, m.height-3))
		body = lipgloss.JoinHorizontal(lipgloss.Top, mainCol, " ", side)
	} else {
		body = mainCol
	}

	// 4. Footer Status Line
	statusLeft := stDim.Render(fmt.Sprintf(" %s · OpenCode Engine v%s · %s", m.cli.Config().Host, config.Version, m.session.Title))
	if m.toast != "" {
		statusLeft = " " + lipgloss.NewStyle().Foreground(colTerrSoft).Render(m.toast)
	}
	footer := lipgloss.NewStyle().Width(m.width).Render(statusLeft)

	base := lipgloss.JoinVertical(lipgloss.Left, header, body, footer)
	if m.modal != modalNone {
		return m.renderModalOverlay()
	}
	return base
}

func (m Model) renderSidebar(w, h int) string {
	iw := max(18, w-4)
	var sb strings.Builder

	secTitle := func(t string) string {
		return lipgloss.NewStyle().Foreground(colTerrSoft).Bold(true).Render("◆ " + t)
	}

	// Section 1: Account & Clean Percentage Quota
	sb.WriteString(secTitle("账号与配额") + "\n")
	email := m.cli.Config().Email
	plan := m.cli.Config().Plan
	if m.account != nil {
		if m.account.Email != "" {
			email = m.account.Email
		}
		if m.account.Plan != "" {
			plan = m.account.Plan
		}
	}
	if email == "" {
		email = "已授权设备"
	}
	if plan == "" {
		plan = "Member"
	}
	sb.WriteString(truncateStr(email, iw) + "\n")
	sb.WriteString(stBadge.Render(plan) + "\n")
	if m.account != nil && m.account.Quota.Limited {
		sb.WriteString(renderQuotaLine("5h", m.account.Quota.W5, iw) + "\n")
		sb.WriteString(renderQuotaLine("7d", m.account.Quota.W7, iw) + "\n")
	} else {
		sb.WriteString(stDim.Render("配额：按套餐/正常可用") + "\n")
	}
	sb.WriteByte('\n')

	// Section 2: Sessions
	sb.WriteString(secTitle("会话 (/session)") + "\n")
	sb.WriteString(stGreen.Render("▸ "+truncateStr(m.session.Title, iw-2)) + "\n")
	shown := 0
	for _, s := range m.recent {
		if s.ID == m.session.ID {
			continue
		}
		sb.WriteString(stDim.Render("  "+truncateStr(s.Title, iw-2)) + "\n")
		shown++
		if shown >= 3 {
			break
		}
	}
	sb.WriteByte('\n')

	// Section 3: Git & Modified Files
	sb.WriteString(secTitle(fmt.Sprintf("变更文件 (%d)", len(m.git.Files))) + "\n")
	if len(m.git.Files) == 0 {
		sb.WriteString(stDim.Render("工作区干净") + "\n")
	} else {
		for i, f := range m.git.Files {
			if i >= 5 {
				sb.WriteString(stDim.Render(fmt.Sprintf("… 另有 %d 个文件", len(m.git.Files)-5)) + "\n")
				break
			}
			sb.WriteString(stAmber.Render(f.Status) + " " + stMuted.Render(truncateStr(f.Path, iw-4)) + "\n")
		}
	}
	sb.WriteByte('\n')

	// Section 4: Extensions (Skills & MCP)
	sb.WriteString(secTitle("扩展与技能") + "\n")
	sb.WriteString(stMuted.Render(fmt.Sprintf("Skills: %d  ·  MCP: %d", len(m.skills), len(config.LoadMCPConfigs(m.cwd)))) + "\n")
	if len(m.skills) > 0 {
		for i, sk := range m.skills {
			if i >= 3 {
				break
			}
			sb.WriteString(stDim.Render("  • "+truncateStr(sk.Name, iw-4)) + "\n")
		}
	}
	sb.WriteByte('\n')

	// Section 5: Quick Slash Commands
	sb.WriteString(secTitle("快捷命令") + "\n")
	for _, c := range []string{"/model  切换模型", "/mode   权限模式", "/diff   查看变更", "/compact 压缩上下文", "/logout 切换账号"} {
		sb.WriteString(stDim.Render(truncateStr(c, iw)) + "\n")
	}

	return stSideBox.Width(w).Height(h).Render(sb.String())
}

func (m Model) renderModalOverlay() string {
	var sb strings.Builder
	switch m.modal {
	case modalModel:
		sb.WriteString(stBrand.Render("✦ 选择模型（↑/↓ 选择 · Enter 确认 · Esc 取消）") + "\n\n")
		for i, mo := range m.models {
			if i > 18 {
				sb.WriteString(stDim.Render(fmt.Sprintf("… 共 %d 个模型，可直接输入 /model <id>", len(m.models))) + "\n")
				break
			}
			cur := "  "
			line := fmt.Sprintf("%s  (%s)", mo.Name, mo.ID)
			if i == m.modalIdx {
				cur = stBrand.Render("▸ ")
				line = lipgloss.NewStyle().Bold(true).Foreground(colText).Render(line)
			} else {
				line = stMuted.Render(line)
			}
			sb.WriteString(cur + line + "\n")
		}
	case modalSession:
		sb.WriteString(stBrand.Render("✦ 历史会话（↑/↓ 选择 · Enter 恢复 · D 删除 · Esc 返回）") + "\n\n")
		if len(m.recent) == 0 {
			sb.WriteString(stMuted.Render("暂无历史会话"))
		}
		for i, s := range m.recent {
			cur := "  "
			line := fmt.Sprintf("%s  [%s · %d条]", truncateStr(s.Title, 32), s.UpdatedAt.Format("01-02 15:04"), len(s.Messages))
			if i == m.modalIdx {
				cur = stBrand.Render("▸ ")
				line = lipgloss.NewStyle().Bold(true).Foreground(colText).Render(line)
			} else {
				line = stMuted.Render(line)
			}
			sb.WriteString(cur + line + "\n")
		}
	case modalMode:
		sb.WriteString(stBrand.Render("✦ 选择权限模式（↑/↓ · Enter 确认 · Esc 返回）") + "\n\n")
		items := [][2]string{
			{"PLAN", "只读计划模式：仅分析代码与输出方案，不修改任何文件"},
			{"ASK", "逐次确认模式（推荐）：写入与执行命令前展示 Diff 审批"},
			{"AUTO", "自动放行模式：常规工作区编辑自动执行，高危命令仍拦截"},
			{"TURBO", "全速模式：高效连续执行，删除与敏感/高危命令仍拦截"},
		}
		for i, it := range items {
			cur := "  "
			line := fmt.Sprintf("%-6s %s", it[0], it[1])
			if i == m.modalIdx {
				cur = stBrand.Render("▸ ")
				line = lipgloss.NewStyle().Bold(true).Foreground(colText).Render(line)
			} else {
				line = stMuted.Render(line)
			}
			sb.WriteString(cur + line + "\n")
		}
	case modalThinking:
		sb.WriteString(stBrand.Render("✦ 选择推理强度（↑/↓ · Enter 确认 · Esc 返回）") + "\n\n")
		for i, l := range []string{"none（关闭）", "low（轻量）", "medium（均衡）", "high（深度）", "max（极限）"} {
			cur := "  "
			if i == m.modalIdx {
				cur = stBrand.Render("▸ ")
				l = lipgloss.NewStyle().Bold(true).Foreground(colText).Render(l)
			} else {
				l = stMuted.Render(l)
			}
			sb.WriteString(cur + l + "\n")
		}
	case modalDiff:
		sb.WriteString(stBrand.Render("✦ Git 工作区变更（Esc / Q 返回）") + "\n\n")
		sb.WriteString(renderDiff(m.diffText, min(92, m.width-12)))
	case modalHelp:
		sb.WriteString(stBrand.Render("✦ Lunaris Code CLI 快捷键与命令（Esc / Q 返回）") + "\n\n")
		lines := []string{
			"/model [id]    打开模型选择器或直接切换模型",
			"/mode [name]   切换权限模式（plan / ask / auto / turbo）",
			"/thinking      切换推理强度（none / low / medium / high / max）",
			"/session       浏览、恢复或删除本地持久化会话",
			"/new           创建新会话",
			"/diff          查看当前 Git 变更差异",
			"/usage         刷新 5 小时 / 7 天剩余配额百分比",
			"/skill         刷新并查看已加载的 SKILL.md",
			"/mcp           查看已连接的 MCP 服务与工具数量",
			"/compact       压缩历史上下文，释放 Token 占用",
			"/login /logout 切换或注销当前 Lunaris 账号",
			"Ctrl+B         折叠/展开右侧栏   ·   Alt+Enter  换行",
			"Esc / Ctrl+C   中止当前流式生成   ·   PgUp/PgDn  滚动对话",
		}
		sb.WriteString(strings.Join(lines, "\n"))
	}
	card := stModal.Width(min(96, max(54, m.width-8))).Render(sb.String())
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card)
}

func renderQuotaLine(label string, w client.QuotaWindow, maxW int) string {
	if w.Unlimited {
		return fmt.Sprintf("%s %s", stMuted.Render(label), stGreen.Render("无限制"))
	}
	rem := int(w.RemainingPct + 0.5)
	barW := max(8, maxW-15)
	filled := int(float64(barW) * (100 - w.RemainingPct) / 100.0)
	if filled < 0 {
		filled = 0
	}
	if filled > barW {
		filled = barW
	}
	bar := lipgloss.NewStyle().Foreground(colTerracotta).Render(strings.Repeat("━", filled)) +
		stDim.Render(strings.Repeat("─", barW-filled))
	boost := ""
	if w.BoostPercent > 0 {
		mult := 1.0 + float64(w.BoostPercent)/100.0
		boost = " " + lipgloss.NewStyle().Foreground(colTerrSoft).Render(fmt.Sprintf("%.0f×", mult))
	}
	return fmt.Sprintf("%s %s %3d%%%s", stMuted.Render(label), bar, rem, boost)
}

func renderToolCard(tc config.ToolCallRecord, w int) string {
	icon := stAmber.Render("◌")
	if tc.Status == "done" {
		icon = stGreen.Render("✓")
	} else if tc.Status == "error" || tc.Status == "denied" {
		icon = stRed.Render("✗")
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "  %s %s %s", icon, lipgloss.NewStyle().Bold(true).Render(tools.LabelOf(tc.Name)), stMuted.Render(truncateStr(tc.Summary, max(20, w-16))))
	if tc.Diff != "" {
		sb.WriteByte('\n')
		sb.WriteString(renderDiff(tc.Diff, w-4))
	}
	if tc.Error != "" {
		sb.WriteString("\n    " + stRed.Render(truncateStr(tc.Error, max(20, w-8))))
	}
	return sb.String()
}

func renderDiff(diff string, w int) string {
	lines := strings.Split(diff, "\n")
	var out []string
	for i, l := range lines {
		if i >= 28 {
			out = append(out, stDim.Render(fmt.Sprintf("    … 另有 %d 行差异", len(lines)-28)))
			break
		}
		l = truncateStr(l, max(24, w))
		switch {
		case strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++"):
			out = append(out, "    "+stGreen.Render(l))
		case strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---"):
			out = append(out, "    "+stRed.Render(l))
		default:
			out = append(out, "    "+stDim.Render(l))
		}
	}
	return strings.Join(out, "\n")
}

func renderRichText(s string, w int) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []string
	inCode := false
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			inCode = !inCode
			if inCode {
				lang := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "```"))
				out = append(out, stDim.Render("  ┌── "+lang))
			} else {
				out = append(out, stDim.Render("  └──"))
			}
			continue
		}
		if inCode {
			out = append(out, "  "+stDim.Render("│ ")+lipgloss.NewStyle().Foreground(colAmber).Render(truncateStr(l, max(20, w-4))))
		} else if strings.HasPrefix(l, "# ") || strings.HasPrefix(l, "## ") || strings.HasPrefix(l, "### ") {
			out = append(out, lipgloss.NewStyle().Foreground(colTerrSoft).Bold(true).Render(wrapText(l, w)))
		} else {
			out = append(out, wrapText(l, w))
		}
	}
	return strings.Join(out, "\n")
}

func wrapText(s string, w int) string {
	if w < 16 {
		return s
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		runes := []rune(para)
		if len(runes) == 0 {
			out = append(out, "")
			continue
		}
		for len(runes) > w {
			out = append(out, string(runes[:w]))
			runes = runes[w:]
		}
		out = append(out, string(runes))
	}
	return strings.Join(out, "\n")
}

func truncateStr(s string, maxR int) string {
	r := []rune(strings.ReplaceAll(s, "\n", " "))
	if maxR <= 1 || len(r) <= maxR {
		return string(r)
	}
	return string(r[:maxR-1]) + "…"
}

// Run launches the full-screen Bubble Tea TUI.
func Run(cli *client.Client, mcpMgr *mcp.Manager, cwd string, forceLogin bool) error {
	m := NewModel(cli, mcpMgr, cwd, forceLogin)
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err := p.Run()
	return err
}
