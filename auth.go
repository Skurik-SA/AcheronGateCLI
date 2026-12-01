package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zalando/go-keyring"
	"golang.org/x/term"
)

const keyringService = "AcheronGateCLI"

type tokenPair struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
}

func (c *client) postAuth(ctx context.Context, action, access string, fields map[string]string, out any) error {
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	u := c.base.JoinPath("api", "v1", "auth", action)
	return c.call(ctx, http.MethodPost, u, access, "application/json", bytes.NewReader(data), int64(len(data)), out)
}

func (c *client) signIn(cmd *cobra.Command, login string) (tokenPair, error) {
	var pair tokenPair
	password, err := readPassword(cmd.ErrOrStderr())
	if err != nil {
		return pair, err
	}

	err = c.postAuth(cmd.Context(), "login", "", map[string]string{
		"login": login, "password": password,
	}, &pair)
	if isStatus(err, http.StatusUnauthorized) {
		return pair, errors.New("сервер отклонил логин или пароль")
	}
	if err != nil {
		return pair, err
	}
	return pair, pair.validate()
}

func readPassword(out io.Writer) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("для ввода пароля нужен терминал (при SSH используй ssh -t)")
	}
	state, err := term.MakeRaw(fd)
	if err != nil {
		return "", err
	}
	defer term.Restore(fd, state)

	rw := struct {
		io.Reader
		io.Writer
	}{os.Stdin, out}
	return term.NewTerminal(rw, "").ReadPassword("Пароль: ")
}

func (p tokenPair) validate() error {
	if p.Access == "" || p.Refresh == "" {
		return errors.New("API вернул неполную пару токенов")
	}
	return nil
}

func (c *client) revoke(ctx context.Context, pair tokenPair) error {
	err := c.postAuth(ctx, "logout", pair.Access, map[string]string{"refresh_token": pair.Refresh}, nil)
	if isStatus(err, http.StatusUnauthorized) {
		return nil
	}
	return err
}

func (c *client) saved() (tokenPair, error) {
	var pair tokenPair
	value, err := keyring.Get(keyringService, c.base.String())
	if err != nil {
		return pair, err
	}
	if !strings.HasPrefix(value, "{") {
		return tokenPair{Refresh: value}, nil // Токен из первой версии.
	}
	err = json.Unmarshal([]byte(value), &pair)
	return pair, err
}

func (c *client) save(pair tokenPair) error {
	value, err := json.Marshal(pair)
	if err != nil {
		return err
	}
	return keyring.Set(keyringService, c.base.String(), string(value))
}

func (c *client) forget() error {
	err := keyring.Delete(keyringService, c.base.String())
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// exp нужен для оценки срока кэша. Подпись проверяет сервер.
func accessFresh(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var claims struct{ Exp int64 }
	return json.Unmarshal(data, &claims) == nil &&
		time.Until(time.Unix(claims.Exp, 0)) > 45*time.Second
}

func (c *client) access(cmd *cobra.Command) (string, error) {
	if c.ask != "" {
		if c.once.Access != "" {
			if !accessFresh(c.once.Access) {
				return "", errors.New("разовая сессия закончилась, запусти команду заново")
			}
			return c.once.Access, nil
		}
		pair, err := c.signIn(cmd, c.ask)
		if err == nil {
			c.once = pair
		}
		return pair.Access, err
	}
	unlock, err := lockSession(cmd.Context())
	if err != nil {
		return "", err
	}
	defer unlock()

	pair, err := c.saved()
	if errors.Is(err, keyring.ErrNotFound) {
		return "", errors.New("сначала выполни agate login <логин>")
	}
	if err != nil {
		return "", fmt.Errorf("не удалось прочитать сессию: %w (для разового входа есть --ask-password)", err)
	}
	if accessFresh(pair.Access) {
		return pair.Access, nil
	}
	if pair.Refresh == "" {
		return "", errors.New("сессия закончилась, выполни agate login <логин>")
	}

	// Старый refresh нельзя отправлять повторно, даже если ответ потеряется.
	if err := c.forget(); err != nil {
		return "", fmt.Errorf("не удалось убрать старый токен: %w", err)
	}
	var next tokenPair
	err = c.postAuth(cmd.Context(), "refresh", "", map[string]string{"refresh_token": pair.Refresh}, &next)
	if err != nil {
		return "", fmt.Errorf("не удалось обновить сессию, выполни agate login <логин>: %w", err)
	}
	if err := next.validate(); err != nil {
		return "", err
	}
	if err := c.save(next); err != nil {
		c.once = next
		return "", fmt.Errorf("не удалось сохранить обновлённую сессию: %w", err)
	}
	return next.Access, nil
}

func lockSession(ctx context.Context) (func(), error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(cache, "AcheronGateCLI")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "session.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	wait, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		locked, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if locked {
			return func() { f.Close() }, nil
		}
		select {
		case <-wait.Done():
			f.Close()
			return nil, fmt.Errorf("сессия занята: %w", wait.Err())
		case <-tick.C:
		}
	}
}

func (c *client) loginCommand() *cobra.Command {
	return &cobra.Command{
		Use: "login <логин>", Short: "Сохранить сеанс", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			pair, err := c.signIn(cmd, args[0])
			if err != nil {
				return err
			}
			unlock, err := lockSession(cmd.Context())
			if err != nil {
				c.once = pair
				return err
			}
			defer unlock()
			old, readErr := c.saved()
			if err := c.save(pair); err != nil {
				c.once = pair
				return fmt.Errorf("не удалось сохранить сессию: %w", err)
			}
			if readErr == nil && old.Refresh != "" {
				if err := c.revoke(cmd.Context(), old); err != nil {
					fmt.Fprintln(cmd.ErrOrStderr(), "Предыдущую сессию отозвать не удалось:", err)
				}
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "Вход выполнен.")
			return err
		},
	}
}

func (c *client) logoutCommand() *cobra.Command {
	var local bool
	cmd := &cobra.Command{
		Use: "logout", Short: "Закрыть сеанс и удалить токен", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			unlock, err := lockSession(cmd.Context())
			if err != nil {
				return err
			}
			defer unlock()
			if !local {
				pair, err := c.saved()
				if err != nil && !errors.Is(err, keyring.ErrNotFound) {
					return err
				}
				if pair.Refresh != "" {
					if err := c.revoke(cmd.Context(), pair); err != nil {
						return fmt.Errorf("отзыв сессии: %w", err)
					}
				}
			}
			if err := c.forget(); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "Локальная сессия удалена.")
			return err
		},
	}
	cmd.Flags().BoolVar(&local, "local", false, "Удалить токен на этом устройстве без обращения к API")
	return cmd
}
