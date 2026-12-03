package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

type client struct {
	base *url.URL
	http *http.Client
	ask  string
	once tokenPair
}

type httpError struct {
	status int
}

func (e httpError) Error() string {
	return fmt.Sprintf("HTTP %d (%s)", e.status, http.StatusText(e.status))
}

func isStatus(err error, status int) bool {
	var e httpError
	return errors.As(err, &e) && e.status == status
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	c := &client{http: &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 2 * time.Minute,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}

	cobra.EnableCommandSorting = false
	root := newRoot(c)
	err := root.ExecuteContext(ctx)

	if c.once.Refresh != "" {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if revokeErr := c.revoke(cleanup, c.once); revokeErr != nil {
			fmt.Fprintln(os.Stderr, "agate: не удалось закрыть разовую сессию на сервере:", revokeErr)
		}
		cancel()
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "agate:", err)
		os.Exit(1)
	}
}

func newRoot(c *client) *cobra.Command {
	var serverOverride string
	setup := setupCommand()
	directory := directoryCommand()

	root := &cobra.Command{
		Use:           "agate",
		Short:         "Перенос файлов через AcheronGate",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if cmd == setup || cmd == directory {
				return nil
			}

			address := serverOverride
			var err error
			if !cmd.Flags().Changed("server") {
				address, err = configuredServer()
				if err != nil {
					return err
				}
			}
			c.base, err = parseServer(address)
			return err
		},
	}
	root.PersistentFlags().StringVar(&serverOverride, "server", "", "Адрес API для этой команды")
	root.PersistentFlags().StringVar(&c.ask, "ask-password", "", "Логин для разового входа без хранилища ключей")

	root.AddCommand(setup, directory)
	root.AddCommand(&cobra.Command{
		Use: "health", Short: "Проверить API", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var state struct{ Status string }
			if err := c.get(cmd.Context(), "health", nil, "", &state); err != nil {
				return err
			}
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "API:", state.Status)
			return err
		},
	}, c.loginCommand(), c.logoutCommand(), c.listCommand(), c.putCommand(), c.getCommand())
	root.AddCommand(c.removeCommand(), c.uiCommand(), c.clipCommand())
	describeCommands(root)

	return root
}

func parseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Fragment != "" {
		return nil, errors.New("некорректный URL")
	}
	host := strings.ToLower(u.Hostname())
	loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, errors.New("для удалённого адреса нужен HTTPS")
	}
	return u, nil
}

func (c *client) get(ctx context.Context, path string, query url.Values, token string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	u := c.base.JoinPath(path)
	u.RawQuery = query.Encode()
	return c.call(ctx, http.MethodGet, u, token, "", nil, 0, out)
}

func (c *client) call(ctx context.Context, method string, u *url.URL, token, kind string, body io.Reader, size int64, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("запрос к API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return httpError{resp.StatusCode}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}
