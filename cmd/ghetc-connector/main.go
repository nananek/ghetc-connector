package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/audit"
	"github.com/nananek/ghetc-connector/internal/config"
	"github.com/nananek/ghetc-connector/internal/discord"
	"github.com/nananek/ghetc-connector/internal/forge"
	"github.com/nananek/ghetc-connector/internal/httpserver"
	"github.com/nananek/ghetc-connector/internal/mcpserver"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "ghetc-connector: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "serve":
			return runServe(args[1:])
		case "healthcheck":
			return runHealthcheck(args[1:])
		case "version":
			fmt.Println(version)
			return nil
		case "help", "-h", "--help":
			printUsage(os.Stdout)
			return nil
		}
	}
	return runServe(args)
}

func printUsage(w *os.File) {
	fmt.Fprintln(w, "usage:")
	fmt.Fprintln(w, "  ghetc-connector serve [--config PATH]")
	fmt.Fprintln(w, "  ghetc-connector healthcheck [--url URL]")
	fmt.Fprintln(w, "  ghetc-connector version")
	fmt.Fprintln(w, "  GHETC_CONFIG may be used instead of --config.")
}

func runHealthcheck(args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	url := fs.String("url", "http://127.0.0.1:8080/healthz", "health endpoint URL")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(*url)
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: HTTP %d", resp.StatusCode)
	}
	return nil
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to config.json (default: GHETC_CONFIG or /etc/ghetc-connector/config.json)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if *configPath == "" {
		*configPath = config.DefaultPath()
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	token, err := config.ReadBearerToken(cfg.BearerTokenFile)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}

	auditLog, err := audit.Open(filepath.Join(cfg.StateDir, "audit.jsonl"))
	if err != nil {
		return fmt.Errorf("open audit log: %w", err)
	}
	defer auditLog.Close()

	providers, err := buildProviders(cfg)
	if err != nil {
		return err
	}
	registry, err := forge.NewRegistry(providers)
	if err != nil {
		return err
	}

	logger := log.New(os.Stderr, "ghetc-connector: ", log.LstdFlags)
	slogger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	var (
		discordSvc *discord.Service
		queue      *approval.Queue
	)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	queue = approval.New(approval.Options{
		MaxPending:      cfg.MaxPending,
		ApprovalTimeout: time.Duration(cfg.ApprovalTimeoutSec) * time.Second,
		Audit:           auditLog,
		OnAuditError:    func(err error) { logger.Printf("audit log: %v", err) },
		OnNewPending: func(entry approval.Entry) {
			if discordSvc != nil {
				discordSvc.OnPending(entry)
			}
		},
		OnResolved: func(entry approval.Entry, res approval.Resolution) {
			if discordSvc != nil {
				discordSvc.OnResolved(entry, res)
			}
		},
	})

	if cfg.Discord.Enabled() {
		token, err := config.ReadSecretFile(cfg.Discord.TokenFile, "discord bot token")
		if err != nil {
			return err
		}
		client, err := discord.NewClient(cfg.Discord.BaseURL, token)
		if err != nil {
			return err
		}
		discordSvc = discord.NewService(client, cfg.Discord.ChannelID, queue, cfg.Discord.AllowedUserIDs,
			func(id string) { queue.Cancel(id) }, log.New(os.Stderr, "ghetc-connector: discord: ", log.LstdFlags))
		discordSvc.Start(ctx)
		defer discordSvc.Close()
	}

	expiryDone := make(chan struct{})
	go func() {
		defer close(expiryDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				queue.Expire()
			}
		}
	}()

	svc := mcpserver.New(registry, queue, auditLog, discordSvc != nil, logger)
	mcpServer := svc.NewServer(version)
	handler := httpserver.New(mcpServer, token, slogger, 15*time.Second)
	token = ""

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
		ErrorLog:          log.New(os.Stderr, "ghetc-connector: http: ", log.LstdFlags),
	}

	logger.Printf("listening on %s; providers=%s; discord_approval=%v; approval_timeout=%ds",
		cfg.ListenAddr, strings.Join(registry.Names(), ","), discordSvc != nil, cfg.ApprovalTimeoutSec)

	errCh := make(chan error, 1)
	go func() {
		errCh <- httpServer.ListenAndServe()
	}()

	var serveErr error
	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr = fmt.Errorf("http server: %w", err)
		}
	case <-ctx.Done():
		logger.Printf("shutting down")
	}
	stop()
	queue.Shutdown()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		_ = httpServer.Close()
	}
	<-expiryDone
	if discordSvc != nil {
		discordSvc.Close()
	}
	if serveErr != nil {
		return serveErr
	}
	return nil
}

func buildProviders(cfg *config.Config) ([]forge.Provider, error) {
	names := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	providers := make([]forge.Provider, 0, len(names))
	for _, name := range names {
		pc := cfg.Providers[name]
		token, err := config.ReadSecretFile(pc.TokenFile, fmt.Sprintf("provider %s token", name))
		if err != nil {
			return nil, err
		}
		clientCfg := forge.ClientConfig{
			Name: name, Kind: pc.Type, BaseURL: pc.BaseURL, Token: token, AllowedRepos: pc.AllowedRepos,
		}
		switch pc.Type {
		case "github":
			p, err := forge.NewGitHub(clientCfg)
			if err != nil {
				return nil, err
			}
			providers = append(providers, p)
		case "gitea":
			p, err := forge.NewGitea(clientCfg)
			if err != nil {
				return nil, err
			}
			providers = append(providers, p)
		default:
			return nil, fmt.Errorf("provider %s: unsupported type %q", name, pc.Type)
		}
	}
	return providers, nil
}
