package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

type uiMode uint8

const (
	uiBrowse uiMode = iota
	uiLifetime
	uiConfirmRemove
	uiSettings
	uiHelp
)

var lifetimes = [...]struct {
	label string
	ttl   time.Duration
}{
	{"1 час", defaultUploadTTL},
	{"6 часов", 6 * time.Hour},
	{"24 часа", 24 * time.Hour},
	{"7 дней", 7 * 24 * time.Hour},
	{"бессрочно", 0},
}

func normalizeUIPath(path string) (string, error) {
	if len(path) >= 2 {
		first, last := path[0], path[len(path)-1]
		if first == last && (first == '\'' || first == '"') {
			return expandHome(path[1 : len(path)-1])
		}
	}

	path, err := expandHome(path)
	if err != nil {
		return "", err
	}

	// Сначала пробуем путь как есть. Имя может содержать настоящий слэш.
	if filepath.Separator != '\\' && strings.Contains(path, `\ `) {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			path = strings.ReplaceAll(path, `\ `, " ")
		}
	}
	return path, nil
}

func (m *gateUI) chooseLifetime(path string) tea.Cmd {
	path, err := normalizeUIPath(path)
	if err != nil {
		m.note = err.Error()
		return nil
	}
	if path == "" {
		return m.openInput("/put ")
	}
	m.uploadPath, m.choice, m.mode = path, 0, uiLifetime
	return nil
}

func (m *gateUI) askRemove() tea.Cmd {
	if len(m.items) == 0 {
		m.note = "Выбери файл для удаления."
		return nil
	}
	file := m.items[m.selected]
	if file.Status == "pending" || file.Status == "processing" {
		m.note = "Дождись окончания обработки перед удалением."
		return nil
	}
	m.mode = uiConfirmRemove
	return nil
}

func (m *gateUI) remove() tea.Cmd {
	file, query := m.items[m.selected], m.query
	return m.start("Удаляю · "+file.Name, func(ctx context.Context) uiResult {
		out, err := runUITransfer(ctx, m.client.removeCommand(), "--", file.ID)
		return uiResult{query: query, note: out, reload: true, err: err}
	})
}

func (m *gateUI) modeKey(key string) tea.Cmd {
	if key == "esc" {
		m.mode, m.uploadPath = uiBrowse, ""
		return nil
	}
	switch m.mode {
	case uiLifetime:
		switch key {
		case "left", "up", "k":
			m.choice = max(0, m.choice-1)
		case "right", "down", "j":
			m.choice = min(len(lifetimes)-1, m.choice+1)
		case "enter":
			path, ttl := m.uploadPath, lifetimes[m.choice].ttl
			m.mode, m.uploadPath = uiBrowse, ""
			return m.upload(path, ttl)
		}
	case uiConfirmRemove:
		switch key {
		case "y":
			m.mode = uiBrowse
			return m.remove()
		case "n":
			m.mode = uiBrowse
		}
	case uiSettings:
		switch key {
		case "1":
			return m.openInput("/server " + m.client.base.String())
		case "2":
			return m.openInput("/dir " + m.dir)
		}
	}
	return nil
}

func (m *gateUI) changeServer(address string) tea.Cmd {
	if address == "" {
		return m.openInput("/server " + m.client.base.String())
	}
	u, err := rememberServer(address)
	if err != nil {
		m.note = err.Error()
		return nil
	}
	if u.String() == m.client.base.String() {
		m.note = "Адрес сохранён."
		return nil
	}
	if m.client.once.Refresh != "" {
		m.note = "Адрес сохранён. Открой agate ui заново для входа на новый сервер."
		return nil
	}

	m.client.base = u
	m.replaceList("", nil)
	m.mode = uiBrowse
	return m.load("", "Адрес сохранён · "+u.Host)
}

func (m *gateUI) changeDirectory(path string) tea.Cmd {
	if path == "" {
		return m.openInput("/dir " + m.dir)
	}
	path, err := normalizeUIPath(path)
	if err != nil {
		m.note = err.Error()
		return nil
	}
	dir, err := setDownloadDir(path)
	if err != nil {
		m.note = err.Error()
		return nil
	}
	m.dir = dir
	m.note = "Папка сохранена · " + dir
	return nil
}

func (m *gateUI) transferClipboard(action string) tea.Cmd {
	var message string
	switch action {
	case "put":
		message = "Отправляю текст…"
	case "get":
		message = "Получаю текст…"
	default:
		m.note = "Команды буфера · /clip put и /clip get"
		return nil
	}
	return m.start(message, func(ctx context.Context) uiResult {
		out, err := runUITransfer(ctx, m.client.clipCommand(), action)
		return uiResult{note: out, err: err}
	})
}

func (m *gateUI) menuLines() []string {
	switch m.mode {
	case uiSettings:
		return []string{
			uiTitle.Render("НАСТРОЙКИ"),
			uiKey("1", "Сервер · ") + uiClean(m.client.base.String()),
			uiKey("2", "Папка скачивания · ") + uiClean(m.dir),
		}
	case uiHelp:
		return []string{
			uiTitle.Render("ПОМОЩЬ"),
			uiKey("↑↓ / PgUp / PgDn", "Выбрать файл"),
			uiKey("Enter", "Скачать выбранный файл в сохранённую папку"),
			uiKey("u", "Ввести путь и выбрать срок хранения"),
			uiKey("s / r", "Поиск / обновление"),
			uiKey("d", "Удалить выбранный файл после подтверждения"),
			uiKey("g", "Изменить сервер или папку скачивания"),
			uiKey("/clip put, /clip get", "Передать текст через буфер обмена"),
			uiKey("/", "Ввести команду"),
			uiKey("Ctrl+C / q", "Отменить операцию / выйти"),
		}
	}
	return nil
}

func (m *gateUI) lifetimeLine(width int) string {
	if width < 58 {
		return uiTitle.Render(fmt.Sprintf(" ‹  %s  ›", lifetimes[m.choice].label))
	}
	options := make([]string, 0, len(lifetimes))
	for i, option := range lifetimes {
		style := uiCommand
		if i == m.choice {
			style = uiPrimary
		}
		options = append(options, style.Render(" "+option.label+" "))
	}
	return strings.Join(options, " ")
}

func (m *gateUI) modeFooter(width int) []string {
	switch m.mode {
	case uiLifetime:
		return []string{
			uiClean("Срок хранения · " + filepath.Base(m.uploadPath)),
			m.lifetimeLine(width),
			uiKey("←→", "выбрать") + "   " + uiKey("Enter", "загрузить") + "   " + uiKey("Esc", "отмена"),
		}
	case uiConfirmRemove:
		return []string{
			uiClean("Удалить · " + m.items[m.selected].Name),
			uiFailed.Render("Файл будет удалён из хранилища."),
			uiKey("y", "удалить") + "   " + uiKey("Esc", "отмена"),
		}
	case uiSettings, uiHelp:
		return []string{uiClean(m.note), "", uiKey("Esc", "к списку файлов")}
	}
	return nil
}

func uiMediaType(file mediaFile) string {
	if file.MIME == "" {
		return "—"
	}
	return uiClean(file.MIME)
}

func uiCreatedAt(file mediaFile) string {
	if file.Created.IsZero() {
		return "—"
	}
	return file.Created.Local().Format("02.01.2006 15:04")
}

func (m *gateUI) compactMetadata() string {
	if len(m.items) == 0 {
		return ""
	}
	file := m.items[m.selected]
	return uiMuted.Render(uiMediaType(file) + " · " + uiCreatedAt(file))
}
