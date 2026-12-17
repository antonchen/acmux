// Command acmux runs the domain certificate service and IP order relay.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"acmux/internal/server/api"
	"acmux/internal/server/config"
	"acmux/internal/server/dns"
	"acmux/internal/server/ip"
	"acmux/internal/server/store"
	"acmux/internal/server/web"
	"acmux/internal/server/webhook"
	"acmux/internal/server/workflow"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		slog.Error("acmux stopped", "error", err)
		os.Exit(1)
	}
}

func run() (result error) {
	startedAt := time.Now()
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	dataDir := filepath.Join(filepath.Dir(executable), "data")
	path, ok := os.LookupEnv("ACMUX_CONFIG")
	if !ok {
		path = filepath.Join(dataDir, "config.yaml")
	}
	flag.StringVar(&path, "config", path, "server configuration file")
	flag.Parse()
	if path == "" || flag.NArg() != 0 {
		return errors.New("expected --config with a nonempty path")
	}
	cfg, err := config.Load(path, dataDir)
	if err != nil {
		return err
	}
	hook, err := webhook.New(cfg.Webhook)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := store.Open(ctx, cfg.Database)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			result = errors.Join(result, fmt.Errorf("close database: %w", closeErr))
		}
	}()
	if checkErr := store.CheckDirectories(ctx, db, cfg.Directories); checkErr != nil {
		return checkErr
	}
	var hasStorages bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM storages)").Scan(&hasStorages); err != nil {
		return fmt.Errorf("check storage configuration: %w", err)
	}
	if hasStorages {
		if err := cfg.RequireArchive(); err != nil {
			return err
		}
	}
	providers := &dns.Service{DB: db, Resolvers: cfg.DNS.Resolvers}
	engine := workflow.New(db, cfg, providers)
	engine.Webhook = hook
	if err := engine.ReconcileLocal(ctx); err != nil {
		return fmt.Errorf("reconcile local certificates: %w", err)
	}
	service := api.Server{DB: db, Config: cfg, DNS: providers, Engine: engine, StartedAt: startedAt}
	if cfg.ClientToken != "" {
		service.IP = ip.New(ctx, engine)
		defer service.IP.Close()
	}
	var listen net.ListenConfig
	ln, err := listen.Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	handler := service.Handler()
	mux.Handle("/v1", handler)
	mux.Handle("/v1/", handler)
	mux.Handle("/healthz", handler)
	if err := web.Register(mux); err != nil {
		return err
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: time.Minute}
	done := make(chan error, 1)
	jobs := make(chan error, 1)
	go func() { jobs <- engine.Run(ctx) }()
	go func() { done <- srv.Serve(ln) }()
	slog.Info("listening", "address", ln.Addr().String())
	var serveErr, jobErr, shutdownErr error
	select {
	case serveErr = <-done:
		stop()
		jobErr = <-jobs
	case jobErr = <-jobs:
		if ctx.Err() == nil {
			stop()
			shutdownErr = srv.Close()
		} else {
			shutdownErr = shutdownHTTP(srv)
		}
		serveErr = <-done
	case <-ctx.Done():
		shutdownErr = shutdownHTTP(srv)
		serveErr = <-done
		jobErr = <-jobs
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	if errors.Is(jobErr, context.Canceled) {
		jobErr = nil
	}
	if jobErr != nil {
		jobErr = fmt.Errorf("run scheduler: %w", jobErr)
	}
	return errors.Join(serveErr, jobErr, shutdownErr)
}

func shutdownHTTP(srv *http.Server) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		return errors.Join(err, srv.Close())
	}
	return nil
}
