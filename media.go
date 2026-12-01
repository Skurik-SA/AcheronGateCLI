package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

const mediaPath = "api/v1/media"
const defaultUploadTTL = time.Hour

type mediaFile struct {
	ID      string     `json:"id"`
	Name    string     `json:"original_filename"`
	MIME    string     `json:"mime_type"`
	Created time.Time  `json:"created_at"`
	Size    int64      `json:"file_size_bytes"`
	Status  string     `json:"status"`
	SHA256  string     `json:"checksum_sha256"`
	Expires *time.Time `json:"expires_at"`
}

var uuid = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func (c *client) list(ctx context.Context, token, search string, limit, offset int) ([]mediaFile, error) {
	query := url.Values{"limit": {strconv.Itoa(limit)}, "offset": {strconv.Itoa(offset)}}
	if search != "" {
		query.Set("search", search)
	}
	var result struct{ Items []mediaFile }
	err := c.get(ctx, mediaPath+"/files", query, token, &result)
	return result.Items, err
}

func (c *client) listCommand() *cobra.Command {
	var search string
	var limit, offset int
	cmd := &cobra.Command{
		Use: "ls", Short: "Показать последние файлы", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			token, err := c.access(cmd)
			if err != nil {
				return err
			}
			items, err := c.list(cmd.Context(), token, search, limit, offset)
			if err != nil {
				return err
			}
			if len(items) == 0 {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "Файлов нет.")
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tФАЙЛ\tБАЙТ\tСТАТУС\tХРАНИТСЯ ДО")
			for _, item := range items {
				expires := "бессрочно"
				if item.Expires != nil {
					expires = item.Expires.Local().Format("02.01.2006 15:04 MST")
				}
				fmt.Fprintf(w, "%s\t%q\t%d\t%s\t%s\n", item.ID, item.Name, item.Size, item.Status, expires)
			}
			return w.Flush()
		},
	}
	cmd.Flags().StringVar(&search, "search", "", "Поиск по хранилищу")
	cmd.Flags().IntVar(&limit, "limit", 20, "Число файлов (1–100)")
	cmd.Flags().IntVar(&offset, "offset", 0, "Сколько файлов пропустить")
	return cmd
}

func (c *client) putCommand() *cobra.Command {
	var ttl time.Duration
	var noWait bool
	cmd := &cobra.Command{
		Use: "put <файл>", Short: "Загрузить приватный файл", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if ttl < 0 {
				return errors.New("укажи положительный --ttl или 0 для бессрочного хранения")
			}
			info, err := os.Stat(args[0])
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return errors.New("укажи обычный файл")
			}
			f, err := os.Open(args[0])
			if err != nil {
				return err
			}
			defer f.Close()

			token, err := c.access(cmd)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Отправляю %q…\n", info.Name())
			file, err := c.upload(cmd.Context(), f, info, token, ttl)
			if err != nil {
				return err
			}
			if !uuid.MatchString(file.ID) {
				return errors.New("API вернул некорректный ID файла")
			}
			fmt.Fprintln(cmd.OutOrStdout(), file.ID)
			if noWait {
				return nil
			}
			fmt.Fprintln(cmd.ErrOrStderr(), "Жду, пока файл станет доступен…")
			if err := c.waitForFile(cmd.Context(), token, file); err != nil {
				return fmt.Errorf("проверка готовности файла %s: %w", file.ID, err)
			}
			_, err = fmt.Fprintln(cmd.ErrOrStderr(), "Файл готов к скачиванию.")
			return err
		},
	}
	cmd.Flags().DurationVar(&ttl, "ttl", defaultUploadTTL, "Срок хранения (1h, 24h, 168h или 0 — бессрочно)")
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "Вернуть ID сразу после приёма файла API")
	return cmd
}

func (c *client) upload(ctx context.Context, f *os.File, info os.FileInfo, token string, ttl time.Duration) (mediaFile, error) {
	var result mediaFile
	kind := mime.TypeByExtension(strings.ToLower(filepath.Ext(info.Name())))
	if kind == "" {
		var sample [512]byte
		n, err := io.ReadFull(f, sample[:])
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return result, err
		}
		kind = http.DetectContentType(sample[:n])
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return result, err
		}
	}
	if contentType, _, err := mime.ParseMediaType(kind); err == nil {
		kind = contentType
	}

	// Multipart обрамление небольшое. Сам файл читается потоком.
	var framing bytes.Buffer
	w := multipart.NewWriter(&framing)
	if err := w.WriteField("visibility", "private"); err != nil {
		return result, err
	}
	if ttl > 0 {
		deadline := time.Now().UTC().Add(ttl).Format(time.RFC3339Nano)
		if err := w.WriteField("expires_at", deadline); err != nil {
			return result, err
		}
	}
	escaped := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\r", "%0D", "\n", "%0A").Replace(info.Name())
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", `form-data; name="file"; filename="`+escaped+`"`)
	header.Set("Content-Type", kind)
	if _, err := w.CreatePart(header); err != nil {
		return result, err
	}
	at := framing.Len()
	if err := w.Close(); err != nil {
		return result, err
	}
	b := framing.Bytes()
	body := io.MultiReader(bytes.NewReader(b[:at]), io.LimitReader(f, info.Size()), bytes.NewReader(b[at:]))
	size := int64(len(b)) + info.Size()
	u := c.base.JoinPath(mediaPath, "upload")
	err := c.call(ctx, http.MethodPost, u, token, w.FormDataContentType(), body, size, &result)
	return result, err
}

func (c *client) waitForFile(ctx context.Context, token string, file mediaFile) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()

	path := mediaPath + "/file/" + file.ID
	for {
		switch file.Status {
		case "uploaded":
			return nil
		case "failed":
			return errors.New("обработчик загрузки вернул статус failed")
		case "pending", "processing":
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
			}
			if err := c.get(ctx, path, nil, token, &file); err != nil {
				return err
			}
		default:
			return fmt.Errorf("неожиданный статус %q", file.Status)
		}
	}
}

func (c *client) getCommand() *cobra.Command {
	var output string
	var latest bool
	cmd := &cobra.Command{
		Use: "get [ID]", Short: "Скачать оригинал", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if latest == (len(args) == 1) {
				return errors.New("укажи ID файла или --latest")
			}
			token, err := c.access(cmd)
			if err != nil {
				return err
			}
			var file mediaFile
			if latest {
				items, err := c.list(cmd.Context(), token, "", 1, 0)
				if err != nil {
					return err
				}
				if len(items) == 0 {
					return errors.New("в хранилище нет файлов")
				}
				file = items[0]
			} else {
				if !uuid.MatchString(args[0]) {
					return errors.New("ожидается UUID файла из agate ls")
				}
				if err := c.get(cmd.Context(), mediaPath+"/file/"+args[0], nil, token, &file); err != nil {
					return err
				}
			}
			if !uuid.MatchString(file.ID) || file.Size < 0 {
				return errors.New("API вернул некорректные данные файла")
			}
			if file.Status != "uploaded" {
				return fmt.Errorf("файл пока недоступен для скачивания (%q)", file.Status)
			}

			target := output
			if target == "" {
				if !filepath.IsLocal(file.Name) || strings.ContainsAny(file.Name, "/\\\r\n") {
					return errors.New("для этого файла укажи безопасное имя с -o")
				}
				dir, err := downloadDir()
				if err != nil {
					return err
				}
				target = filepath.Join(dir, file.Name)
			}
			var link struct{ URL string }
			if err := c.get(cmd.Context(), mediaPath+"/file/"+file.ID+"/download_url", nil, token, &link); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Скачиваю %q…\n", file.Name)
			if err := c.download(cmd.Context(), link.URL, target, file); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Сохранено: %q\n", target)
			return err
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "Путь для скачанного файла")
	cmd.Flags().BoolVar(&latest, "latest", false, "Скачать самый свежий файл")
	return cmd
}

func (c *client) download(ctx context.Context, rawURL, target string, file mediaFile) error {
	if _, err := parseURL(rawURL); err != nil {
		return fmt.Errorf("ссылка хранилища: %w", err)
	}
	if _, err := os.Lstat(target); err == nil {
		return fmt.Errorf("файл %q уже существует, выбери другое имя через -o", target)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return errors.New("не удалось подготовить запрос к хранилищу")
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("не удалось подключиться к хранилищу")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("хранилище вернуло HTTP %d", resp.StatusCode)
	}

	tmp, err := os.CreateTemp(filepath.Dir(target), ".agate-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hash), resp.Body)
	if err != nil {
		return err
	}
	if n != file.Size || (file.SHA256 != "" && !strings.EqualFold(file.SHA256, fmt.Sprintf("%x", hash.Sum(nil)))) {
		return errors.New("размер или SHA-256 файла не совпадает с данными API")
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Link публикует готовый файл и атомарно отказывает, если имя занято.
	if err := os.Link(tmp.Name(), target); err != nil {
		return fmt.Errorf("не удалось сохранить %q: %w", target, err)
	}
	return nil
}
