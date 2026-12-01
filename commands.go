package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func downloadConfigPath() (string, error) {
	server, err := serverConfigPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(server), "download-dir"), nil
}

func downloadDir() (string, error) {
	path, err := downloadConfigPath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return os.Getwd()
	}
	if err != nil {
		return "", fmt.Errorf("прочитать папку скачивания: %w", err)
	}
	dir := strings.TrimSuffix(string(data), "\n")
	if dir == "" {
		return os.Getwd()
	}
	return dir, nil
}

func expandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") &&
		!(os.PathSeparator == '\\' && strings.HasPrefix(path, "~\\")) {
		return path, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}

func setDownloadDir(input string) (string, error) {
	if input == "" {
		return "", errors.New("укажи папку скачивания")
	}
	path, err := downloadConfigPath()
	if err != nil {
		return "", err
	}
	dir, err := expandHome(input)
	if err != nil {
		return "", err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("открыть или создать папку скачивания: %w", err)
	}
	if err := saveSetting(path, dir); err != nil {
		return "", fmt.Errorf("сохранить папку скачивания: %w", err)
	}
	return dir, nil
}

func directoryCommand() *cobra.Command {
	var reset bool
	cmd := &cobra.Command{
		Use:   "dir [папка]",
		Short: "Показать или сменить папку скачивания",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if reset {
				if len(args) != 0 {
					return errors.New("--reset используется без пути")
				}
				path, err := downloadConfigPath()
				if err != nil {
					return err
				}
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}

			var dir string
			var err error
			if len(args) == 1 {
				dir, err = setDownloadDir(args[0])
			} else {
				dir, err = downloadDir()
			}
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), dir)
			return err
		},
	}
	cmd.Flags().BoolVar(&reset, "reset", false, "Вернуться к текущей папке запуска")
	return cmd
}

func (c *client) removeCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "rm <ID>",
		Short: "Удалить файл из хранилища",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if !uuid.MatchString(id) {
				return errors.New("ожидается UUID файла из agate ls")
			}
			token, err := c.access(cmd)
			if err != nil {
				return err
			}

			path := mediaPath + "/file/" + id
			var file mediaFile
			if err := c.get(cmd.Context(), path, nil, token, &file); err != nil {
				return fmt.Errorf("прочитать состояние файла: %w", err)
			}
			if file.Status == "pending" || file.Status == "processing" {
				return errors.New("дождись окончания обработки перед удалением")
			}

			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			if err := c.call(ctx, http.MethodDelete, c.base.JoinPath(path), token, "", nil, 0, nil); err != nil {
				return fmt.Errorf("удалить файл: %w", err)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Удалён файл %q (%s)\n", file.Name, id)
			return err
		},
	}
}

func describeCommands(root *cobra.Command) {
	root.Long = "AcheronGate переносит файлы между устройствами через личное хранилище.\n" +
		"Один раз задай адрес через agate setup и войди через agate login.\n" +
		"Для интерактивного режима открой agate ui. Подробности доступны через agate <команда> --help."
	root.Example = "  agate put ./video.mp4\n  agate get --latest\n  agate ui"
	root.AddGroup(
		&cobra.Group{ID: "files", Title: "Файлы и интерфейс"},
		&cobra.Group{ID: "setup", Title: "Настройка и сессия"},
	)

	help := map[string]struct{ group, long, example string }{
		"put": {"files", "Загружает один приватный файл и ждёт его готовности. " +
			"Срок по умолчанию — час. Используй --ttl 0 для бессрочного хранения. " +
			"--no-wait возвращает ID сразу после приёма файла API.",
			"  agate put ./video.mp4\n  agate put ./video.mp4 --ttl 24h\n  agate put ./archive.zip --ttl 0"},
		"get": {"files", "Скачивает оригинал по UUID из agate ls или через --latest. " +
			"Без -o берёт папку из agate dir и исходное имя файла. " +
			"-o задаёт полный путь для этой загрузки. Существующий файл защищён от перезаписи.",
			"  agate get --latest\n  agate get --latest -o ./copy.mp4"},
		"ls": {"files", "Показывает последние файлы с UUID, размером, статусом и сроком хранения. " +
			"Используй --search для поиска и --limit с --offset для просмотра следующих страниц.",
			"  agate ls --search video\n  agate ls --limit 20 --offset 20"},
		"rm": {"files", "Удаляет файл и его превью из хранилища по UUID из agate ls. " +
			"Для файла в очереди дождись окончания обработки.",
			"  agate rm 550e8400-e29b-41d4-a716-446655440000"},
		"ui": {"files", "Открывает интерактивный список файлов. Enter скачивает, u загружает, " +
			"d удаляет с подтверждением, g открывает настройки, ? открывает помощь.",
			"  agate ui\n  agate ui --ask-password ТВОЙ_ЛОГИН"},
		"setup": {"setup", "Запоминает базовый адрес сервера на устройстве. " +
			"Для удалённого API укажи HTTPS. Используй --server для разового выбора адреса.",
			"  agate setup https://gate.example.com\n  agate setup http://127.0.0.1:8000"},
		"dir": {"setup", "Без аргумента показывает папку скачивания. С путём сохраняет её в настройках " +
			"для get и ui. --reset возвращает скачивание в папку запуска.",
			"  agate dir\n  agate dir \"./Мои загрузки\"\n  agate dir --reset"},
		"login": {"setup", "Запрашивает пароль и сохраняет сессию для текущего сервера " +
			"в системном хранилище ключей.", "  agate login ТВОЙ_ЛОГИН"},
		"logout": {"setup", "Отзывает сессию сервера и удаляет запись с устройства. " +
			"При недоступном API --local удаляет запись на устройстве.", "  agate logout\n  agate logout --local"},
		"health": {"setup", "Проверяет доступность настроенного API без входа.", "  agate health"},
	}
	for _, cmd := range root.Commands() {
		if entry, ok := help[cmd.Name()]; ok {
			cmd.GroupID, cmd.Long, cmd.Example = entry.group, entry.long, entry.example
		}
	}
}
