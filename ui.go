package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const recentFileLimit = 50

type uiResult struct {
	items  []mediaFile
	query  string
	note   string
	list   bool
	reload bool
	err    error
}

type gateUI struct {
	ctx    context.Context
	client *client
	dir    string
	input  textinput.Model

	width, height int
	items         []mediaFile
	selected, top int
	query, note   string

	mode       uiMode
	choice     int
	uploadPath string

	cancel context.CancelFunc
	work   sync.WaitGroup
}

func (c *client) uiCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "ui",
		Short: "Открыть файлы и передачу в терминале",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
				return errors.New("agate ui нужен терминал (для SSH используй ssh -t)")
			}
			dir, err := downloadDir()
			if err != nil {
				return err
			}
			// Разовый пароль вводится до того, как Bubble Tea займёт терминал.
			if c.ask != "" {
				if _, err := c.access(cmd); err != nil {
					return err
				}
			}

			ctx, cancel := context.WithCancel(cmd.Context())
			input := textinput.New()
			input.Prompt = "› "
			input.CharLimit = 4096
			input.SetWidth(74)
			m := &gateUI{ctx: ctx, client: c, dir: dir, input: input, width: 80, height: 24}
			defer func() {
				cancel()
				m.work.Wait()
			}()

			p := tea.NewProgram(m,
				tea.WithContext(ctx),
				tea.WithInput(os.Stdin),
				tea.WithOutput(cmd.OutOrStdout()),
			)
			_, err = p.Run()
			return err
		},
	}
}

func (m *gateUI) Init() tea.Cmd {
	return m.load("", "")
}

func (m *gateUI) start(note string, run func(context.Context) uiResult) tea.Cmd {
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancel = cancel
	m.note = note

	result := make(chan uiResult, 1)
	m.work.Add(1)
	go func() {
		defer m.work.Done()
		result <- run(ctx)
	}()
	return func() tea.Msg { return <-result }
}

func (m *gateUI) load(query, after string) tea.Cmd {
	return m.start("Читаю список файлов…", func(ctx context.Context) uiResult {
		cmd := &cobra.Command{}
		cmd.SetContext(ctx)
		token, err := m.client.access(cmd)
		if err != nil {
			return uiResult{err: err}
		}
		items, err := m.client.list(ctx, token, query, recentFileLimit, 0)
		return uiResult{items: items, query: query, note: after, list: true, err: err}
	})
}

func (m *gateUI) upload(path string, ttl time.Duration) tea.Cmd {
	return m.start("Загружаю и жду обработки…", func(ctx context.Context) uiResult {
		_, err := runUITransfer(ctx, m.client.putCommand(), "--ttl", ttl.String(), "--", path)
		return uiResult{note: "Загружено · " + filepath.Base(path), reload: true, err: err}
	})
}

func (m *gateUI) download() tea.Cmd {
	if len(m.items) == 0 {
		m.note = "Выбирать пока нечего."
		return nil
	}
	file := m.items[m.selected]
	if file.Status != "uploaded" {
		m.note = "Файл пока недоступен · " + uiFileStatus(file.Status)
		return nil
	}
	return m.start("Скачиваю · "+file.Name, func(ctx context.Context) uiResult {
		out, err := runUITransfer(ctx, m.client.getCommand(), "--", file.ID)
		return uiResult{note: out, err: err}
	})
}

func runUITransfer(ctx context.Context, cmd *cobra.Command, args ...string) (string, error) {
	var out bytes.Buffer
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true

	err := cmd.ExecuteContext(ctx)
	return strings.TrimSpace(out.String()), err
}

func (m *gateUI) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.SetWidth(max(1, m.width-6))
		m.keepSelectionVisible()
	case uiResult:
		m.cancel()
		m.cancel = nil
		if errors.Is(msg.err, context.Canceled) {
			m.note = "Операция отменена."
			return m, nil
		}
		if msg.err != nil {
			m.note = msg.err.Error()
			return m, nil
		}
		if msg.list {
			m.replaceList(msg.query, msg.items)
		}
		if msg.reload {
			return m, m.load(msg.query, msg.note)
		}
		m.note = msg.note
	case tea.KeyPressMsg:
		return m, m.key(msg)
	default:
		if m.input.Focused() {
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

func (m *gateUI) key(key tea.KeyPressMsg) tea.Cmd {
	if key.String() == "ctrl+c" {
		if m.cancel != nil {
			m.cancel()
			m.note = "Отменяю…"
			return nil
		}
		return tea.Quit
	}
	if m.cancel != nil {
		return nil
	}

	if m.input.Focused() {
		switch key.String() {
		case "esc":
			m.input.Blur()
			return nil
		case "enter":
			line := m.input.Value()
			m.input.Blur()
			return m.submit(line)
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(key)
			return cmd
		}
	}
	if m.mode != uiBrowse {
		return m.modeKey(key.String())
	}

	switch key.String() {
	case "q":
		return tea.Quit
	case "/", ":":
		return m.openInput("/")
	case "u":
		return m.openInput("/put ")
	case "s":
		return m.openInput("/find ")
	case "d", "delete":
		return m.askRemove()
	case "g":
		m.mode = uiSettings
	case "?":
		m.mode = uiHelp
	case "r":
		return m.load(m.query, "")
	case "enter":
		return m.download()
	case "up", "k":
		m.selected--
	case "down", "j":
		m.selected++
	case "pgup":
		m.selected -= m.rows()
	case "pgdown":
		m.selected += m.rows()
	}
	m.keepSelectionVisible()
	return nil
}

func (m *gateUI) openInput(value string) tea.Cmd {
	m.input.SetValue(value)
	m.input.CursorEnd()
	return m.input.Focus()
}

func (m *gateUI) submit(line string) tea.Cmd {
	command, argument, _ := strings.Cut(strings.TrimSpace(line), " ")
	argument = strings.TrimSpace(argument)

	switch command {
	case "/put":
		return m.chooseLifetime(argument)
	case "/find":
		return m.load(argument, "")
	case "/ls":
		return m.load("", "")
	case "/get":
		return m.download()
	case "/clip":
		return m.transferClipboard(argument)
	case "/rm":
		return m.askRemove()
	case "/server":
		return m.changeServer(argument)
	case "/dir":
		return m.changeDirectory(argument)
	case "/settings":
		m.mode = uiSettings
	case "/help":
		m.mode = uiHelp
	case "/quit":
		return tea.Quit
	default:
		m.note = "Открой /help для списка действий."
		return nil
	}
	return nil
}

func (m *gateUI) replaceList(query string, items []mediaFile) {
	var id string
	if query == m.query && len(m.items) != 0 {
		id = m.items[m.selected].ID
	}

	m.items, m.query = items, query
	m.selected, m.top = 0, 0
	for i, file := range items {
		if file.ID == id {
			m.selected = i
			break
		}
	}
	m.keepSelectionVisible()
}

func (m *gateUI) rows() int {
	if m.wide() {
		return max(1, m.height-7)
	}
	return max(1, m.height-9)
}

func (m *gateUI) wide() bool {
	return m.width >= 86 && m.height >= 16
}

func (m *gateUI) keepSelectionVisible() {
	m.selected = max(0, min(m.selected, len(m.items)-1))
	lastTop := max(0, len(m.items)-m.rows())
	m.top = min(m.top, lastTop)
	m.top = max(m.selected-m.rows()+1, min(m.top, m.selected))
}

var (
	uiBG           = lipgloss.Color("#0C0C0D")
	uiFG           = lipgloss.Color("#EFEFF1")
	uiViolet       = lipgloss.Color("#AF79F5")
	uiTitle        = lipgloss.NewStyle().Foreground(uiFG).Bold(true)
	uiMuted        = lipgloss.NewStyle().Foreground(lipgloss.Color("#A6A6AC"))
	uiRule         = lipgloss.NewStyle().Foreground(lipgloss.Color("#303034"))
	uiAccent       = uiTitle
	uiLogo         = uiTitle.Foreground(uiViolet).Background(lipgloss.Color("#202022"))
	uiSelected     = uiTitle.Background(lipgloss.Color("#222224"))
	uiSelectedEdge = uiSelected.Foreground(uiViolet)
	uiCommand      = uiTitle.Background(lipgloss.Color("#18181A"))
	uiPrimary      = uiTitle.Foreground(uiBG).Background(uiFG)
	uiReady        = lipgloss.NewStyle().Foreground(lipgloss.Color("#6FD9A2"))
	uiWaiting      = lipgloss.NewStyle().Foreground(lipgloss.Color("#E8B26F"))
	uiFailed       = lipgloss.NewStyle().Foreground(lipgloss.Color("#EF8393"))
)

func (m *gateUI) View() tea.View {
	view := tea.NewView(m.renderScreen())
	view.AltScreen = true
	view.WindowTitle = "AcheronGate"
	view.BackgroundColor = uiBG
	view.ForegroundColor = uiFG
	if m.cancel != nil {
		view.ProgressBar = tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
	}
	return view
}

func (m *gateUI) renderScreen() string {
	if m.width < 36 || m.height < 10 {
		title := uiFit(uiAccent.Render("AcheronGate"), m.width)
		if m.height < 2 {
			return title
		}
		message := "Увеличь окно · q выход"
		if m.cancel != nil {
			message = "Ctrl+C · отменить"
		}
		return title + "\n" + uiFit(message, m.width)
	}

	width := m.width - 3
	rule := uiRule.Render(strings.Repeat("─", width))
	brand := uiLogo.Render(" A ") + " " + uiTitle.Render("AcheronGate")
	server := uiFit(m.client.base.Host, width/2)
	lines := []string{uiPair(brand, uiMuted.Render(server), width), rule}

	if menu := m.menuLines(); len(menu) != 0 {
		for i := range m.height - 6 {
			if i < len(menu) {
				lines = append(lines, menu[i])
			} else {
				lines = append(lines, "")
			}
		}
	} else if m.wide() {
		detailWidth := min(34, width/3)
		listWidth := width - detailWidth - 3
		list := m.fileRows(listWidth)
		details := m.detailRows(detailWidth)
		divider := " " + uiRule.Render("│") + " "
		for i, row := range list {
			detail := ""
			if i < len(details) {
				detail = details[i]
			}
			lines = append(lines, uiPad(row, listWidth)+divider+detail)
		}
	} else {
		lines = append(lines, m.fileRows(width)...)
		lines = append(lines, m.compactDetails(), m.compactMetadata())
	}

	lines = append(lines, rule)
	lines = append(lines, m.footer(width)...)
	for i, line := range lines {
		lines[i] = " " + uiFit(line, width)
	}
	return strings.Join(lines, "\n")
}

func (m *gateUI) fileRows(width int) []string {
	heading := "ПОСЛЕДНИЕ ФАЙЛЫ"
	if m.query != "" {
		heading = "ПОИСК · " + uiClean(m.query)
	}

	count := ""
	if len(m.items) > 0 {
		count = fmt.Sprintf("%d–%d / %d", m.top+1, min(m.top+m.rows(), len(m.items)), len(m.items))
	}
	lines := []string{uiPair(uiAccent.Render(heading), uiMuted.Render(count), width)}
	for i := m.top; i < m.top+m.rows(); i++ {
		if i >= len(m.items) {
			line := ""
			if i == 0 && m.note == "" {
				line = uiMuted.Render("  Файлов нет")
			}
			lines = append(lines, line)
			continue
		}

		file := m.items[i]
		name := uiClean(file.Name)
		size := uiSize(file.Size) + " "
		if i == m.selected {
			row := uiPair(" "+name, size, width-1)
			lines = append(lines, uiSelectedEdge.Render("▌")+uiSelected.Render(uiPad(row, width-1)))
		} else {
			state := uiStatusStyle(file.Status).Render("•")
			lines = append(lines, uiPair(state+" "+name, uiMuted.Render(size), width))
		}
	}
	return lines
}

func (m *gateUI) detailRows(width int) []string {
	lines := []string{uiAccent.Render("ВЫБРАННЫЙ ФАЙЛ")}
	if len(m.items) == 0 {
		return lines
	}
	file := m.items[m.selected]

	// Длинное имя видно в две строки. Остальные поля остаются на месте.
	name := strings.Split(ansi.Hardwrap(uiClean(file.Name), width, true), "\n")
	lines = append(lines, "", uiTitle.Render(uiFit(name[0], width)))
	if len(name) > 1 {
		lines = append(lines, uiTitle.Render(uiFit(strings.Join(name[1:], ""), width)))
	} else {
		lines = append(lines, "")
	}
	lines = append(lines,
		uiStatusStyle(file.Status).Render("● "+uiFileStatus(file.Status)),
		"",
		uiPair(uiMuted.Render("Размер"), uiSize(file.Size), width),
		uiPair(uiMuted.Render("Срок"), uiExpiry(file), width),
		uiMuted.Render("Тип · ")+uiMediaType(file),
		uiMuted.Render("Загружен · ")+uiCreatedAt(file),
	)
	return lines
}

func (m *gateUI) compactDetails() string {
	if len(m.items) == 0 {
		return ""
	}
	file := m.items[m.selected]
	return uiStatusStyle(file.Status).Render("● "+uiFileStatus(file.Status)) +
		uiMuted.Render("  ·  Хранится "+uiExpiry(file))
}

func (m *gateUI) footer(width int) []string {
	if m.cancel == nil && !m.input.Focused() {
		if lines := m.modeFooter(width); lines != nil {
			return lines
		}
	}
	note := m.note
	if note == "" {
		note = "Скачивание → " + m.dir
	}
	shortcuts := strings.Join([]string{
		uiKey("↑↓", "выбор"), uiKey("↵", "скачать"),
		uiKey("d", "удалить"), uiKey("g", "настройки"), uiKey("?", "помощь"), uiKey("q", "выход"),
	}, "   ")
	upload := " u  Загрузить "
	command := uiPrimary.Render(upload) + "  " +
		uiCommand.Render(uiPad(" /  Команды", width-ansi.StringWidth(upload)-2))

	switch {
	case m.cancel != nil:
		shortcuts = "Ctrl+C отменить"
		command = uiCommand.Render(uiPad(" "+uiClean(note), width))
		return []string{"", command, uiAccent.Render(shortcuts)}
	case m.input.Focused():
		note = "/put   /find   /get   /rm   /clip   /ls   /settings   /help"
		command = " " + m.input.View()
		shortcuts = uiKey("Enter", "выполнить") + "   " + uiKey("Esc", "закрыть")
	}

	return []string{
		uiMuted.Render(uiFit(uiClean(note), width)),
		command,
		uiFit(shortcuts, width),
	}
}

func uiKey(key, label string) string {
	return uiAccent.Render(key) + " " + uiMuted.Render(label)
}

func uiStatusStyle(status string) lipgloss.Style {
	switch status {
	case "uploaded":
		return uiReady
	case "pending", "processing":
		return uiWaiting
	case "failed":
		return uiFailed
	default:
		return uiMuted
	}
}

func uiExpiry(file mediaFile) string {
	if file.Expires == nil {
		return "бессрочно"
	}
	return "до " + file.Expires.Local().Format("02.01.2006 · 15:04")
}

func uiPair(left, right string, width int) string {
	if right == "" {
		return uiFit(left, width)
	}
	room := width - ansi.StringWidth(right)
	if room < 4 {
		return uiFit(left, width)
	}
	return uiPad(uiFit(left, room-2), room) + right
}

func uiFit(s string, width int) string {
	if width < 1 {
		return ""
	}
	return ansi.Truncate(s, width, "…")
}

func uiPad(s string, width int) string {
	s = uiFit(s, width)
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

func uiFileStatus(status string) string {
	switch status {
	case "uploaded":
		return "готов"
	case "pending":
		return "в очереди"
	case "processing":
		return "обработка"
	case "failed":
		return "ошибка загрузки"
	default:
		return uiClean(status)
	}
}

func uiClean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func uiSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d Б", n)
	}
	size := float64(n) / 1024
	for _, unit := range []string{"КиБ", "МиБ", "ГиБ", "ТиБ"} {
		if size < 1024 || unit == "ТиБ" {
			return fmt.Sprintf("%.1f %s", size, unit)
		}
		size /= 1024
	}
	return ""
}
