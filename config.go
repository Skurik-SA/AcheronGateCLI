package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

const defaultServer = "http://127.0.0.1:8000"

func serverConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "AcheronGateCLI", "server"), nil
}

func configuredServer() (string, error) {
	path, err := serverConfigPath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaultServer, nil
	}
	if err != nil {
		return "", fmt.Errorf("прочитать настройки: %w", err)
	}
	return string(data), nil
}

func parseServer(address string) (*url.URL, error) {
	u, err := parseURL(strings.TrimRight(strings.TrimSpace(address), "/"))
	if err != nil {
		return nil, err
	}
	if u.RawQuery != "" || u.ForceQuery {
		return nil, errors.New("укажи базовый адрес API без параметров запроса")
	}
	return u, nil
}

func setupCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "setup <адрес>",
		Short: "Сохранить адрес сервера на этом устройстве",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			u, err := rememberServer(args[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "Сервер сохранён:", u)
			return err
		},
	}
}

func rememberServer(address string) (*url.URL, error) {
	u, err := parseServer(address)
	if err != nil {
		return nil, err
	}
	path, err := serverConfigPath()
	if err != nil {
		return nil, err
	}
	if err := saveSetting(path, u.String()); err != nil {
		return nil, fmt.Errorf("сохранить адрес: %w", err)
	}
	return u, nil
}

func saveSetting(path, value string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".setting-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()

	if _, err := fmt.Fprintln(f, value); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
