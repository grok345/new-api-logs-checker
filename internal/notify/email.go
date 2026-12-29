// Package notify sends email (SMTP) and Telegram messages.
package notify

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// SMTPConfig is a decrypted SMTP configuration.
type SMTPConfig struct {
	Host     string
	Port     int
	Security string // ssl | starttls | none
	Username string
	Password string
	From     string
	FromName string
}

// Email is one HTML message.
type Email struct {
	To      []string
	Subject string
	HTML    string
}

// SendEmail delivers msg, retrying up to attempts times.
func SendEmail(cfg SMTPConfig, msg Email, attempts int) error {
	if attempts < 1 {
		attempts = 1
	}
	var err error
	for i := 0; i < attempts; i++ {
		if err = sendOnce(cfg, msg); err == nil {
			return nil
		}
		if i < attempts-1 {
			time.Sleep(time.Duration(5*(i+1)) * time.Second)
		}
	}
	return err
}

func sendOnce(cfg SMTPConfig, msg Email) error {
	if cfg.Host == "" || cfg.Port == 0 {
		return errors.New("SMTP 未配置")
	}
	if len(msg.To) == 0 {
		return errors.New("没有收件人")
	}
	from := cfg.From
	if from == "" {
		from = cfg.Username
	}
	if _, err := mail.ParseAddress(from); err != nil {
		return fmt.Errorf("发件人地址无效: %w", err)
	}
	for _, to := range msg.To {
		if _, err := mail.ParseAddress(to); err != nil {
			return fmt.Errorf("收件人地址无效 %q: %w", to, err)
		}
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	tlsCfg := &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
	dialer := &net.Dialer{Timeout: 15 * time.Second}

	var c *smtp.Client
	switch cfg.Security {
	case "ssl":
		conn, err := tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
		if err != nil {
			return fmt.Errorf("连接 SMTP 失败: %w", err)
		}
		_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
		if c, err = smtp.NewClient(conn, cfg.Host); err != nil {
			conn.Close()
			return err
		}
	default:
		conn, err := dialer.Dial("tcp", addr)
		if err != nil {
			return fmt.Errorf("连接 SMTP 失败: %w", err)
		}
		_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
		if c, err = smtp.NewClient(conn, cfg.Host); err != nil {
			conn.Close()
			return err
		}
		if cfg.Security == "starttls" {
			if err := c.StartTLS(tlsCfg); err != nil {
				c.Close()
				return fmt.Errorf("STARTTLS 失败: %w", err)
			}
		}
	}
	defer c.Close()
	if cfg.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)); err != nil {
			return fmt.Errorf("SMTP 认证失败（163/QQ 等需填写客户端授权码）: %w", err)
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	for _, to := range msg.To {
		if err := c.Rcpt(to); err != nil {
			return fmt.Errorf("收件人 %s 被拒绝: %w", to, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(buildMIME(from, cfg.FromName, msg)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func buildMIME(from, fromName string, msg Email) []byte {
	var b bytes.Buffer
	fromHdr := from
	if fromName != "" {
		fromHdr = (&mail.Address{Name: fromName, Address: from}).String()
	}
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	domain := "localhost"
	if i := strings.LastIndexByte(from, '@'); i >= 0 {
		domain = from[i+1:]
	}
	hdr := [][2]string{
		{"From", fromHdr},
		{"To", strings.Join(msg.To, ", ")},
		{"Subject", mime.BEncoding.Encode("UTF-8", msg.Subject)},
		{"Date", time.Now().Format(time.RFC1123Z)},
		{"Message-ID", "<" + hex.EncodeToString(id) + "@" + domain + ">"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/html; charset=UTF-8"},
		{"Content-Transfer-Encoding", "base64"},
	}
	for _, h := range hdr {
		fmt.Fprintf(&b, "%s: %s\r\n", h[0], h[1])
	}
	b.WriteString("\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(msg.HTML))
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return b.Bytes()
}
