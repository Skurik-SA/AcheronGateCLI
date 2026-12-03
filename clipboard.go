package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/atotto/clipboard"
	"github.com/spf13/cobra"
)

const clipboardPath = "api/v1/clipboard"
const clipboardLimit = 256 * 1024

func (c *client) clipCommand() *cobra.Command {
	command := &cobra.Command{
		Use:     "clip",
		Short:   "Перенести текст из буфера обмена",
		Long:    "Отправляет и получает текст между устройствами с одним сервером и аккаунтом. Последний отправленный текст доступен в течение часа.",
		Example: "  agate clip put\n  agate clip get",
		Args:    cobra.NoArgs,
		GroupID: "files",
	}
	command.AddCommand(&cobra.Command{
		Use:   "put",
		Short: "Отправить текст из буфера этого устройства",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			text, err := clipboard.ReadAll()
			if err != nil {
				return fmt.Errorf("прочитать системный буфер: %w", err)
			}
			if text == "" {
				return errors.New("скопируй текст в буфер обмена")
			}
			if len(text) > clipboardLimit {
				return errors.New("текст превышает лимит 256 КиБ")
			}
			if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
				return errors.New("буфер должен содержать текст UTF-8")
			}

			token, err := c.access(cmd)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 15*time.Second)
			defer cancel()
			err = c.call(ctx, http.MethodPut, c.base.JoinPath(clipboardPath), token,
				"text/plain; charset=utf-8", strings.NewReader(text), int64(len(text)), nil)
			if err != nil {
				return fmt.Errorf("отправить текст: %w", err)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "Текст отправлен.")
			return err
		},
	}, &cobra.Command{
		Use:   "get",
		Short: "Скопировать полученный текст в буфер этого устройства",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			token, err := c.access(cmd)
			if err != nil {
				return err
			}
			var result struct {
				Text *string `json:"text"`
			}
			if err := c.get(cmd.Context(), clipboardPath, nil, token, &result); err != nil {
				return fmt.Errorf("получить текст: %w", err)
			}
			if result.Text == nil || *result.Text == "" {
				return errors.New("на сервере сейчас нет текста для получения")
			}
			if err := clipboard.WriteAll(*result.Text); err != nil {
				return fmt.Errorf("записать в системный буфер: %w", err)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "Текст скопирован в буфер обмена.")
			return err
		},
	})
	return command
}
