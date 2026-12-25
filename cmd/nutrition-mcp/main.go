package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/orangeboyChen/nutrition-mcp/internal/diary"
	"github.com/orangeboyChen/nutrition-mcp/internal/server"
	"github.com/orangeboyChen/nutrition-mcp/internal/session"
)

func value(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func run() error {
	if len(os.Args) > 1 && os.Args[1] == "import-session" {
		return importSession(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println("nutrition-mcp 0.1.0")
		return nil
	}
	transport := value("MCP_TRANSPORT", "http")
	if transport != "http" && transport != "stdio" {
		return errors.New("MCP_TRANSPORT must be http or stdio")
	}
	var source session.Source
	token, file := os.Getenv("UPSTREAM_TOKEN"), os.Getenv("UPSTREAM_TOKEN_FILE")
	if (token == "") == (file == "") {
		return errors.New("configure exactly one of UPSTREAM_TOKEN and UPSTREAM_TOKEN_FILE")
	}
	if file != "" {
		source = session.File(file)
	} else {
		source = session.Static(token)
	}
	if _, err := source(); err != nil {
		return err
	}
	zone := value("TIME_ZONE", "Asia/Shanghai")
	client, err := diary.New(diary.Config{BaseURL: os.Getenv("UPSTREAM_BASE_URL"), Token: source, TimeZone: zone, AppVersion: os.Getenv("UPSTREAM_APP_VERSION"), AppDevice: os.Getenv("UPSTREAM_APP_DEVICE"), UserAgent: os.Getenv("UPSTREAM_USER_AGENT")})
	if err != nil {
		return err
	}
	s := server.New(client, zone)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if transport == "stdio" {
		return s.Run(ctx, &mcp.StdioTransport{})
	}
	bearer := os.Getenv("MCP_BEARER_TOKEN")
	if bearer != "" && bearer == token {
		return errors.New("MCP and upstream tokens must be different")
	}
	if loaded, err := source(); err == nil && loaded == bearer {
		return errors.New("MCP and upstream tokens must be different")
	}
	handler, err := server.HTTP(s, bearer)
	if err != nil {
		return err
	}
	httpServer := &http.Server{Addr: value("LISTEN_ADDR", "127.0.0.1:8080"), Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 75 * time.Second, WriteTimeout: 80 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10}
	done := make(chan error, 1)
	go func() { done <- httpServer.ListenAndServe() }()
	slog.Info("nutrition-mcp started", "transport", "http")
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return errors.New("HTTP listener failed")
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return httpServer.Shutdown(shutdown)
	}
}

func importSession(args []string) error {
	f := flag.NewFlagSet("import-session", flag.ContinueOnError)
	capture := f.String("stream", "", "Local Stream text capture from your own account")
	output := f.String("output", "", "New private token file (mode 0600)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *capture == "" || *output == "" {
		return errors.New("import-session requires --stream and --output")
	}
	base, err := diary.ParseBase(os.Getenv("UPSTREAM_BASE_URL"))
	if err != nil {
		return err
	}
	info, err := os.Stat(*capture)
	if err != nil || info.Size() > 4<<20 {
		return errors.New("cannot read capture, or capture exceeds 4 MiB")
	}
	b, err := os.ReadFile(*capture)
	if err != nil {
		return errors.New("cannot read capture")
	}
	token, err := session.FromStream(b, base.Host)
	if err != nil {
		return err
	}
	if err := session.WriteNew(*output, token); err != nil {
		return err
	}
	fmt.Println("Session imported into a new private token file. No login request was sent.")
	return nil
}

func main() {
	if err := run(); err != nil {
		slog.Error("nutrition-mcp stopped", "error", err)
		os.Exit(1)
	}
}
