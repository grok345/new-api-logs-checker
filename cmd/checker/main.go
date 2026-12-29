// Command checker is the new-api-logs-checker server: a read-only channel
// inspection console for new-api.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // allow TZ=Area/City in minimal images

	"github.com/grok345/new-api-logs-checker/internal/app"
	"github.com/grok345/new-api-logs-checker/internal/config"
	"github.com/grok345/new-api-logs-checker/internal/server"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "-v", "--version", "version":
			fmt.Println(version)
			return
		case "healthcheck":
			os.Exit(healthcheck())
		}
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "配置错误:", err)
		os.Exit(2)
	}
	level := slog.LevelInfo
	switch strings.ToLower(cfg.LogLevel) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	if tz := os.Getenv("TZ"); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			timeutil.Loc = loc
		} else {
			log.Warn("invalid TZ, using local", "tz", tz, "err", err)
		}
	}
	server.Version = version

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a, err := app.New(ctx, cfg, log)
	if err != nil {
		log.Error("start failed", "err", err)
		os.Exit(1)
	}
	defer a.Close()

	auth, boot, err := server.NewAuth(ctx, a.Store, cfg)
	if err != nil {
		log.Error("auth init failed", "err", err)
		os.Exit(1)
	}
	// bind first: a port conflict must fail before any background work starts
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Error("listen failed", "addr", cfg.Listen, "err", err)
		os.Exit(1)
	}
	banner(boot, cfg.Listen)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); a.Run(ctx) }()

	srv := server.New(a, auth)
	log.Info("listening", "addr", cfg.Listen, "version", version, "tz", timeutil.Loc.String())
	if err := srv.Serve(ctx, ln); err != nil {
		log.Error("http server failed", "err", err)
		stop()
	}
	wg.Wait()
	log.Info("bye")
}

func banner(b server.Bootstrap, listen string) {
	line := strings.Repeat("=", 64)
	fmt.Println(line)
	fmt.Println(" new-api-logs-checker 控制台")
	fmt.Printf(" 访问路径 : %s   （监听 %s）\n", b.BasePath, listen)
	if b.GeneratedPassword != "" {
		fmt.Printf(" 初始密码 : %s\n", b.GeneratedPassword)
		fmt.Println(" ⚠ 密码只显示这一次，请登录后在「设置」中修改")
	}
	fmt.Println(line)
}

// healthcheck is used by the Docker HEALTHCHECK (the image has no curl).
func healthcheck() int {
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8090"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
