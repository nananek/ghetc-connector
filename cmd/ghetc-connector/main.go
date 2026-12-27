package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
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

	"golang.org/x/crypto/bcrypt"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/audit"
	"github.com/nananek/ghetc-connector/internal/config"
	"github.com/nananek/ghetc-connector/internal/discord"
	"github.com/nananek/ghetc-connector/internal/forge"
	"github.com/nananek/ghetc-connector/internal/gitproxy"
	"github.com/nananek/ghetc-connector/internal/httpserver"
	"github.com/nananek/ghetc-connector/internal/mcpserver"
	"github.com/nananek/ghetc-connector/internal/mcptoken"
	"github.com/nananek/ghetc-connector/internal/web"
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
		case "hash-password":
			return runHashPassword(args[1:])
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
	fmt.Fprintln(w, "  ghetc-connector hash-password < password.txt")
	fmt.Fprintln(w, "  ghetc-connector version")
	fmt.Fprintln(w, "  GHETC_CONFIG may be used instead of --config.")
}

func runHashPassword(args []string) error {
	fs := flag.NewFlagSet("hash-password", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 4096+2))
	if err != nil {
		return fmt.Errorf("read password: %w", err)
	}
	if len(data) > 4096 {
		return fmt.Errorf("password is too long")
	}
	password := strings.TrimRight(string(data), "\r\n")
	if password == "" {
		return fmt.Errorf("password is empty")
	}
	if strings.ContainsAny(password, "\r\n") {
		return fmt.Errorf("password must be a single line")
	}
	if len([]byte(password)) > 72 {
		return fmt.Errorf("password must be at most 72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	fmt.Println(string(hash))
	return nil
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
	configPath := fs.String("config", "", "path to config.yml (default: GHETC_CONFIG or /etc/ghetc-connector/config.yml)")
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
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}

	auditLog, err := audit.Open(filepath.Join(cfg.StateDir, "audit.jsonl"))
	if err != nil {
		return fmt.Errorf("open audit log: %w", err)
	}
	defer auditLog.Close()

	tokenStore, err := mcptoken.Open(filepath.Join(cfg.StateDir, "mcp_tokens.json"))
	if err != nil {
		return fmt.Errorf("open token store: %w", err)
	}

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
		client, err := discord.NewClient(cfg.Discord.BaseURL, cfg.Discord.Token)
		if err != nil {
			return err
		}
		allowed := make([]string, len(cfg.Discord.AllowedUserIDs))
		for i, id := range cfg.Discord.AllowedUserIDs {
			allowed[i] = id.String()
		}
		// A failed Discord post does not cancel the request: it remains
		// available in the Web approval console until decided or expired.
		discordSvc = discord.NewService(client, cfg.Discord.ChannelID.String(), queue, allowed, nil,
			log.New(os.Stderr, "ghetc-connector: discord: ", log.LstdFlags))
		discordSvc.Start(ctx)
		defer discordSvc.Close()
	}

	webSvc, err := web.New(cfg.Web.Username, cfg.Web.PasswordHash, tokenStore, queue, auditLog, slogger)
	if err != nil {
		return err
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

	svc := mcpserver.New(registry, queue, auditLog, true, logger, mcpserver.WithPublicURL(cfg.PublicURL))
	mcpServer := svc.NewServer(version)
	gitProxy := gitproxy.New(gitproxy.Config{
		Registry: registry,
		Tokens:   tokenStore,
		Queue:    queue,
		Audit:    auditLog,
		Logger:   slogger,
	})
	handler := httpserver.New(mcpServer, tokenStore, webSvc, slogger, 15*time.Second, httpserver.WithGitProxy(gitProxy))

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
	names := make([]string, 0, len(cfg.Remote))
	for name := range cfg.Remote {
		names = append(names, name)
	}
	sort.Strings(names)
	providers := make([]forge.Provider, 0, len(names))
	for _, name := range names {
		pc := cfg.Remote[name]
		clientCfg := forge.ClientConfig{
			Name: name, Label: pc.Name, Kind: pc.Type, URL: pc.URL, BaseURL: pc.BaseURL, Token: pc.Token, AllowedRepos: pc.AllowedRepos,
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
