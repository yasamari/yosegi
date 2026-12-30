package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/yasamari/yosegi/internal/cache"
	"github.com/yasamari/yosegi/internal/config"
	"github.com/yasamari/yosegi/internal/jikkyo"
	"github.com/yasamari/yosegi/internal/merger"
	"github.com/yasamari/yosegi/internal/recording"
	"github.com/yasamari/yosegi/internal/server"
	"github.com/yasamari/yosegi/internal/syobocal"
)

func main() {
	configPath := flag.String("config", "", "Path to TOML configuration file")
	listenOverride := flag.String("listen", "", "Override server.listen_address")
	debugOverride := flag.Bool("debug-endpoint", false, "Enable /api/debug/merge/{jk_id}")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}
	if *listenOverride != "" {
		cfg.Server.ListenAddress = *listenOverride
	}
	if *debugOverride {
		cfg.Server.EnableDebugEndpoint = true
	}

	logger := newLogger(cfg.Server.LogLevel)

	store, err := cache.Open(cfg.Cache.Path, cfg.Cache.MaxSizeMB)
	if err != nil {
		logger.Error("failed to open cache", "path", cfg.Cache.Path, "error", err)
		os.Exit(1)
	}
	defer func() {
		if cerr := store.Close(); cerr != nil {
			logger.Warn("failed to close cache cleanly", "error", cerr)
		}
	}()

	jkClient := jikkyo.NewClient(cfg.Upstream, cfg.Cache, store)
	scClient := syobocal.NewClient(cfg.Syobocal, cfg.Cache, store)
	mapper := syobocal.NewChannelMapper(cfg.Syobocal.ChannelMapOverrides)
	m := merger.New(cfg, jkClient, scClient, mapper, logger)
	if len(cfg.Recording.Dirs) > 0 {
		m.SetRecordingIndex(recording.NewIndex(cfg.Recording.Dirs, cfg.Recording.RescanInterval.Duration))
	}
	srv := server.New(cfg, m, logger)

	httpServer := &http.Server{
		Addr:         cfg.Server.ListenAddress,
		Handler:      srv.Handler(),
		ReadTimeout:  cfg.Server.ReadTimeout.Duration,
		WriteTimeout: cfg.Server.WriteTimeout.Duration,
		IdleTimeout:  60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting yosegi server",
			"listen", cfg.Server.ListenAddress,
			"upstream", cfg.Upstream.BaseURL,
			"broadcast_scope", cfg.Merge.BroadcastScope,
			"cache_path", cfg.Cache.Path,
		)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		logger.Info("received shutdown signal", "signal", sig.String())
	case err := <-errCh:
		logger.Error("server error", "error", err)
		os.Exit(1)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
		os.Exit(1)
	}
	logger.Info("yosegi server stopped")
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}
