package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/orangeboyChen/nutrition-mcp/internal/diary"
	"github.com/orangeboyChen/nutrition-mcp/internal/server"
)

func value(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func run() error {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println("nutrition-mcp 0.1.0")
		return nil
	}
	username, password := os.Getenv("UPSTREAM_USERNAME"), os.Getenv("UPSTREAM_PASSWORD")
	const zone = "Asia/Shanghai"
	path := os.Getenv("SESSION_DB_PATH")
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return errors.New("set SESSION_DB_PATH to a writable file location")
		}
		path = filepath.Join(dir, "nutrition-mcp", "session.db")
	}
	client, err := diary.New(diary.Config{
		SessionDB: path, Username: username, Password: password,
		DeviceToken: os.Getenv("UPSTREAM_DEVICE_TOKEN"),
		HeadersJSON: os.Getenv("UPSTREAM_HEADERS_JSON"),
	})
	if err != nil {
		return err
	}
	defer client.Close()
	s := server.New(client, zone)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	bearer := os.Getenv("MCP_BEARER_TOKEN")
	if bearer != "" && bearer == password {
		return errors.New("use a separate MCP bearer key")
	}
	handler, err := server.HTTP(s, bearer)
	if err != nil {
		return err
	}
	httpServer := &http.Server{Addr: value("LISTEN_ADDR", "127.0.0.1:8080"), Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 75 * time.Second, WriteTimeout: 80 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10}
	done := make(chan error, 1)
	go func() { done <- httpServer.ListenAndServe() }()
	slog.Info("nutrition-mcp started", "transport", "http", "address", httpServer.Addr)
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("HTTP listener failed: %w", err)
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return httpServer.Shutdown(shutdown)
	}
}

func main() {
	if err := run(); err != nil {
		slog.Error("nutrition-mcp stopped", "error", err)
		os.Exit(1)
	}
}
