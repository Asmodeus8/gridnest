package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/Asmodeus8/gridnest/hub/internal/api"
	"github.com/Asmodeus8/gridnest/hub/internal/broker"
	"github.com/Asmodeus8/gridnest/hub/internal/config"
	"github.com/Asmodeus8/gridnest/hub/internal/hub"
	"github.com/Asmodeus8/gridnest/hub/internal/store"
	"github.com/Asmodeus8/gridnest/hub/web"
)

var version = "dev"

func main() {
	cfgPath := flag.String("config", "/etc/gridnest/gridnest.yaml", "config file")
	dataDir := flag.String("data", "/var/lib/gridnest", "data directory")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(*cfgPath, *dataDir, log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(cfgPath, dataDir string, log *slog.Logger) error {
	cfg, err := config.Read(cfgPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(dataDir, "gridnest.db"))
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	b, err := broker.New(cfg.MQTTListen, cfg.MQTTUsers, log)
	if err != nil {
		return err
	}
	h := hub.New(cfg, st, b, log)
	h.Restore(ctx)
	if err := b.Subscribe("gridnest/#", h.Handle); err != nil {
		return err
	}
	go func() {
		if err := b.Serve(); err != nil {
			log.Error("mqtt", "err", err)
			stop()
		}
	}()
	go h.Run(ctx)

	srv := &http.Server{
		Addr:              cfg.HTTPListen,
		Handler:           api.New(cfg, h, st, web.FS(), filepath.Join(dataDir, "firmware"), version).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http", "err", err)
			stop()
		}
	}()
	log.Info("gridnest up", "version", version, "http", cfg.HTTPListen, "mqtt", cfg.MQTTListen, "loads", len(cfg.Loads))

	<-ctx.Done()
	shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(shut)
	b.Close()
	return nil
}
