package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/backend"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/config"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/discovery"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/ipp"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/mdns"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/metrics"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/queue"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/store"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/web"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	baseCfg := config.Default()
	baseCfg.ApplyEnv()

	log := newLogger(baseCfg.LogLevel, baseCfg.LogFormat)
	slog.SetDefault(log)

	st, err := store.Open(baseCfg)
	if err != nil {
		log.Error("failed to initialize data store", "dir", baseCfg.DataDir, "err", err)
		os.Exit(1)
	}
	cfg := st.GetConfig()
	log = newLogger(cfg.LogLevel, cfg.LogFormat)
	slog.SetDefault(log)

	reg := &metrics.Registry{}
	reg.PrintersGauge.Store(int64(len(cfg.Printers)))

	beClient := backend.NewClient()
	jobQueue, err := queue.New(log, st, reg, beClient)
	if err != nil {
		log.Error("failed to initialize persistent print queue", "err", err)
		os.Exit(1)
	}
	scanner := discovery.NewScanner(log, st, reg)
	advertiser := mdns.NewAdvertiser(log, st.GetConfig)
	ippSrv := ipp.NewServer(log, st, reg, jobQueue)
	webSrv := web.NewServer(log, st, reg, scanner, advertiser, beClient, jobQueue, web.BuildInfo{
		Version: version,
		Commit:  commit,
		Date:    date,
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	jobQueue.Start(ctx)
	go scanner.Run(ctx)
	go advertiser.Run(ctx)

	ippHTTP := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.IPPPort),
		Handler:           ippSrv,
		ReadHeaderTimeout: 15 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	webHTTP := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.HTTPPort),
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	errCh := make(chan error, 2)
	go func() {
		log.Info("IPP/AirPrint server listening", "addr", ippHTTP.Addr)
		if err := ippHTTP.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("ipp server: %w", err)
		}
	}()
	go func() {
		log.Info("Web UI & API listening", "addr", webHTTP.Addr, "auth_enabled", cfg.Auth.Enabled)
		if err := webHTTP.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("web server: %w", err)
		}
	}()

	if !cfg.Auth.Enabled {
		log.Warn("Web UI authentication is disabled (recommended only inside a trusted LAN)")
	}

	select {
	case <-ctx.Done():
		log.Info("shutting down gracefully")
	case err := <-errCh:
		log.Error("server error", "err", err)
		stop()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = ippHTTP.Shutdown(shutdownCtx)
	_ = webHTTP.Shutdown(shutdownCtx)
	jobQueue.Wait()
}

func newLogger(level, format string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: lvl}
	if format == "text" {
		return slog.New(slog.NewTextHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, opts))
}
