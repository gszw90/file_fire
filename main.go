// Command file-fire runs the temporary file sharing server: one process,
// a config file and a writable data directory.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"file_fire/internal/config"
	"file_fire/internal/gen"
	"file_fire/internal/websocket"
)

func main() {
	if err := run(); err != nil {
		slog.Error("file-fire stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "config.yaml", "path to the YAML config file")
	flag.Parse()
	if flag.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", flag.Args())
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	cfg, err := config.Load(*configPath)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("config %s not found; copy default.config.yaml to create it", *configPath)
	}
	if err != nil {
		return err
	}
	web, err := frontendFS()
	if err != nil {
		return fmt.Errorf("load frontend: %w", err)
	}
	// Exclusive data dir → migrations → recovery; only then listen.
	app, cleanup, err := gen.NewApp(cfg, websocket.Options{}, web)
	if err != nil {
		return err
	}
	defer cleanup()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGKILL, syscall.SIGQUIT)
	defer stop()
	return app.Run(ctx)
}
