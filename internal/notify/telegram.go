package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// TelegramConfig is a decrypted Telegram configuration.
type TelegramConfig struct {
	BotToken string
	ChatIDs  []string
	Proxy    string
	// APIBase overrides https://api.telegram.org (tests).
	APIBase string
}

// MaxTelegramLen is Telegram's message limit (we keep some margin).
const MaxTelegramLen = 3900

func (cfg TelegramConfig) client(timeout time.Duration) (*http.Client, string, error) {
	if cfg.BotToken == "" || len(cfg.ChatIDs) == 0 {
		return nil, "", errors.New("Telegram 未配置 Bot Token 或 Chat ID")
	}
	tr := &http.Transport{Proxy: nil, TLSHandshakeTimeout: 10 * time.Second}
	if cfg.Proxy != "" {
		u, err := url.Parse(cfg.Proxy)
		if err != nil {
			return nil, "", fmt.Errorf("代理地址无效: %w", err)
		}
		tr.Proxy = http.ProxyURL(u)
	}
	base := cfg.APIBase
	if base == "" {
		base = "https://api.telegram.org"
	}
	return &http.Client{Timeout: timeout, Transport: tr}, base, nil
}

// SendTelegram sends an HTML-formatted message to every chat, splitting long
// messages on line boundaries.
func SendTelegram(cfg TelegramConfig, html string) error {
	client, base, err := cfg.client(20 * time.Second)
	if err != nil {
		return err
	}
	var errs []error
	for _, chat := range cfg.ChatIDs {
		for _, part := range SplitMessage(html, MaxTelegramLen) {
			if err := sendTG(client, base, cfg.BotToken, chat, part); err != nil {
				errs = append(errs, fmt.Errorf("chat %s: %w", chat, err))
				break
			}
		}
	}
	return errors.Join(errs...)
}

// MaxCaptionLen is Telegram's photo caption limit (with some margin).
const MaxCaptionLen = 1000

// SendTelegramPhotos sends PNG images to every chat: one image as a photo,
// several as albums (up to 10 per album). The HTML caption is attached to the
// first image.
func SendTelegramPhotos(cfg TelegramConfig, photos [][]byte, caption string) error {
	if len(photos) == 0 {
		return errors.New("没有要发送的图片")
	}
	client, base, err := cfg.client(90 * time.Second)
	if err != nil {
		return err
	}
	if len(caption) > MaxCaptionLen {
		caption = SplitMessage(caption, MaxCaptionLen)[0]
	}
	var errs []error
	for _, chat := range cfg.ChatIDs {
		if len(photos) == 1 {
			if err := sendTGPhoto(client, base, cfg.BotToken, chat, photos[0], caption); err != nil {
				errs = append(errs, fmt.Errorf("chat %s: %w", chat, err))
			}
			continue
		}
		for i := 0; i < len(photos); i += 10 {
			c := ""
			if i == 0 {
				c = caption
			}
			if err := sendTGAlbum(client, base, cfg.BotToken, chat, photos[i:min(i+10, len(photos))], c); err != nil {
				errs = append(errs, fmt.Errorf("chat %s: %w", chat, err))
				break
			}
		}
	}
	return errors.Join(errs...)
}

func sendTGPhoto(client *http.Client, base, token, chat string, png []byte, caption string) error {
	return postTG(client, base, token, "sendPhoto", func() (io.Reader, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("chat_id", chat)
		if caption != "" {
			_ = mw.WriteField("caption", caption)
			_ = mw.WriteField("parse_mode", "HTML")
		}
		fw, _ := mw.CreateFormFile("photo", "snapshot.png")
		_, _ = fw.Write(png)
		_ = mw.Close()
		return &buf, mw.FormDataContentType()
	})
}

// sendTGAlbum sends 2–10 images as one album (sendMediaGroup).
func sendTGAlbum(client *http.Client, base, token, chat string, pngs [][]byte, caption string) error {
	media := make([]map[string]string, len(pngs))
	for i := range pngs {
		media[i] = map[string]string{"type": "photo", "media": fmt.Sprintf("attach://p%d", i)}
	}
	if caption != "" {
		media[0]["caption"], media[0]["parse_mode"] = caption, "HTML"
	}
	mj, _ := json.Marshal(media)
	return postTG(client, base, token, "sendMediaGroup", func() (io.Reader, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("chat_id", chat)
		_ = mw.WriteField("media", string(mj))
		for i, p := range pngs {
			fw, _ := mw.CreateFormFile(fmt.Sprintf("p%d", i), fmt.Sprintf("snapshot-%d.png", i+1))
			_, _ = fw.Write(p)
		}
		_ = mw.Close()
		return &buf, mw.FormDataContentType()
	})
}

func sendTG(client *http.Client, base, token, chat, text string) error {
	body, _ := json.Marshal(map[string]any{
		"chat_id": chat, "text": text, "parse_mode": "HTML", "disable_web_page_preview": true,
	})
	return postTG(client, base, token, "sendMessage", func() (io.Reader, string) {
		return bytes.NewReader(body), "application/json"
	})
}

// postTG calls a Bot API method with retries; body is rebuilt for every attempt.
func postTG(client *http.Client, base, token, method string, body func() (io.Reader, string)) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		rd, ctype := body()
		resp, err := client.Post(base+"/bot"+token+"/"+method, ctype, rd)
		if err != nil {
			// never leak the token in errors
			lastErr = errors.New(strings.ReplaceAll(err.Error(), token, "<token>"))
			time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
		var tr struct {
			Description string `json:"description"`
			Parameters  struct {
				RetryAfter int `json:"retry_after"`
			} `json:"parameters"`
		}
		_ = json.Unmarshal(data, &tr)
		lastErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode, tr.Description)
		if resp.StatusCode == http.StatusTooManyRequests && tr.Parameters.RetryAfter > 0 && tr.Parameters.RetryAfter <= 30 {
			time.Sleep(time.Duration(tr.Parameters.RetryAfter) * time.Second)
			continue
		}
		if resp.StatusCode < 500 {
			return lastErr
		}
		time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
	}
	return lastErr
}

// SplitMessage splits s into chunks of at most n bytes on line boundaries.
func SplitMessage(s string, n int) []string {
	if len(s) <= n {
		return []string{s}
	}
	var out []string
	var cur strings.Builder
	for _, line := range strings.SplitAfter(s, "\n") {
		for len(line) > n { // pathological long line
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			cut := n
			for cut > 0 && (line[cut]&0xC0) == 0x80 { // don't split UTF-8 sequences
				cut--
			}
			out = append(out, line[:cut])
			line = line[cut:]
		}
		if cur.Len()+len(line) > n {
			out = append(out, cur.String())
			cur.Reset()
		}
		cur.WriteString(line)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// EscapeHTML escapes text for Telegram's HTML parse mode.
func EscapeHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}
